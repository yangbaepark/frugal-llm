package router

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"frugal-llm/internal/adapter"
	"frugal-llm/internal/logger"
	"frugal-llm/internal/protocol"
	"frugal-llm/internal/selector"
)

// ResponsesErrorPayload aliases protocol.ResponsesErrorResponse for backward compatibility.
type ResponsesErrorPayload = protocol.ResponsesErrorResponse

// WriteResponsesError writes a standardized OpenAI error response with JSON body.
func WriteResponsesError(w http.ResponseWriter, statusCode int, message, errType, code string) {
	protocol.WriteResponsesError(w, statusCode, message, errType, code)
}

// ExecuteResponses implements protocol.Engine for the OpenAI Responses API.
// It handles model routing (session-sticky for auto aliases, direct for explicit models),
// rewrites the model field, forwards the payload to {base_url}/responses, and relays responses byte-for-byte.
func (r *Router) ExecuteResponses(ctx context.Context, body []byte, clientHeaders http.Header, w http.ResponseWriter) error {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawMap); err != nil {
		WriteResponsesError(w, http.StatusBadRequest, "Invalid JSON payload", "invalid_request_error", "invalid_request")
		return nil
	}

	rawInput, hasInput := rawMap["input"]
	if !hasInput {
		WriteResponsesError(w, http.StatusBadRequest, "Input contains no text", "invalid_request_error", "invalid_request")
		return nil
	}
	inputSegs, err := selector.ResponsesInputToSegments("", rawInput)
	if err != nil || len(inputSegs) == 0 {
		WriteResponsesError(w, http.StatusBadRequest, "Input contains no text", "invalid_request_error", "invalid_request")
		return nil
	}

	var modelStr string
	if raw, ok := rawMap["model"]; ok {
		_ = json.Unmarshal(raw, &modelStr)
	}
	modelStr = strings.TrimSpace(modelStr)

	// Check if model should be dynamically selected (auto aliases)
	// Explicit provider/model requests bypass classification and session store (D-17, R3).
	isAuto := r.selector != nil && (r.selector.IsAutoAlias(modelStr) || (!strings.Contains(modelStr, "/") && r.selector.ShouldSelect(modelStr)))
	if isAuto {
		var promptCacheKey string
		if raw, ok := rawMap["prompt_cache_key"]; ok {
			_ = json.Unmarshal(raw, &promptCacheKey)
		}

		var instructions string
		if raw, ok := rawMap["instructions"]; ok {
			_ = json.Unmarshal(raw, &instructions)
		}

		segs := inputSegs
		if strings.TrimSpace(instructions) != "" {
			segs = append([]selector.Segment{{
				Tier:  selector.TierSystem,
				Label: "[System]",
				Text:  strings.TrimSpace(instructions),
			}}, inputSegs...)
		}

		sessionIDHeader := getHeaderCaseInsensitive(clientHeaders, "session_id")
		firstInputText := selector.FirstInputTextFromSegments(inputSegs)
		sessionKey := selector.DeriveSessionKey(promptCacheKey, sessionIDHeader, instructions, firstInputText)

		targetModel, reason, err := r.selector.SelectModelForSession(ctx, sessionKey, segs)
		if err != nil || targetModel == "" {
			logger.Warnf("[Responses] Dynamic session routing failed for model '%s': %v (Reason: %s)", modelStr, err, reason)
			WriteResponsesError(w, http.StatusServiceUnavailable, fmt.Sprintf("Dynamic routing failed: %s", reason), "routing_error", "routing_failed")
			return nil
		}
		logger.Infof("[Proxy Responses] Dynamic session routing '%s' -> '%s' (Reason: %s)", modelStr, targetModel, reason)
		modelStr = targetModel
	}

	// Direct target must be formatted as "provider/model"
	idx := strings.Index(modelStr, "/")
	if idx == -1 {
		WriteResponsesError(w, http.StatusNotFound, fmt.Sprintf("The model '%s' does not exist or you do not have access to it.", modelStr), "invalid_request_error", "model_not_found")
		return nil
	}

	providerPrefix := strings.ToLower(modelStr[:idx])
	actualModel := modelStr[idx+1:]

	pConfig, ok := r.cfg.Providers[providerPrefix]
	if !ok {
		WriteResponsesError(w, http.StatusNotFound, fmt.Sprintf("The model '%s' does not exist or you do not have access to it.", modelStr), "invalid_request_error", "model_not_found")
		return nil
	}

	// Unsupported provider types return local 501
	pType := strings.ToLower(strings.TrimSpace(pConfig.Type))
	switch pType {
	case "anthropic", "bedrock", "ollama", "huggingface":
		WriteResponsesError(w, http.StatusNotImplemented, fmt.Sprintf("Provider '%s' (type: %s) does not support the Responses API", providerPrefix, pType), "not_implemented", "unsupported_provider_type")
		return nil
	case "openai", "azure":
		// Supported
	default:
		WriteResponsesError(w, http.StatusNotImplemented, fmt.Sprintf("Provider '%s' (type: %s) does not support the Responses API", providerPrefix, pType), "not_implemented", "unsupported_provider_type")
		return nil
	}

	// Rewrite model field to provider's model name while preserving all unknown fields
	rawMap["model"] = json.RawMessage(fmt.Sprintf("%q", actualModel))
	rewrittenBody, err := json.Marshal(rawMap)
	if err != nil {
		WriteResponsesError(w, http.StatusBadRequest, "Failed to serialize request payload", "invalid_request_error", "invalid_request")
		return nil
	}

	baseURL := strings.TrimRight(strings.TrimSpace(pConfig.BaseURL), "/")
	targetURL := baseURL + "/responses"

	outReq, err := http.NewRequestWithContext(ctx, "POST", targetURL, bytes.NewReader(rewrittenBody))
	if err != nil {
		WriteResponsesError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to construct outbound request: %v", err), "api_error", "internal_error")
		return nil
	}

	// Request header forwarding allowlist (D-8)
	// Only session_id, OpenAI-Beta, OpenAI-Organization, OpenAI-Project, X-Request-Id,
	// plus Content-Type and provider auth
	outReq.Header.Set("Content-Type", "application/json")

	applyAllowlistedRequestHeaders(clientHeaders, outReq.Header)

	// Outbound authentication
	if provAdapter, ok := r.adapters[providerPrefix]; ok {
		if authProv, ok := provAdapter.(adapter.AuthHeaderProvider); ok {
			for k, v := range authProv.AuthHeaders() {
				outReq.Header.Set(k, v)
			}
		}
	}

	logger.Infof("[Responses] Forwarding request to '%s' (Provider: %s, Model: %s)", targetURL, providerPrefix, actualModel)

	// No retries for Responses API (D-10)
	resp, err := r.httpClient.Do(outReq)
	if err != nil {
		logger.Errorf("[Responses] Provider [%s] unreachable: %v", providerPrefix, err)
		WriteResponsesError(w, http.StatusBadGateway, "Upstream provider unreachable", "api_error", "upstream_unreachable")
		return nil
	}
	defer resp.Body.Close()

	// Response header forwarding allowlist (D-9)
	applyAllowlistedResponseHeaders(resp.Header, w.Header())

	w.WriteHeader(resp.StatusCode)

	// Byte-for-byte stream/body relay (D-16)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return readErr
		}
	}

	return nil
}

func getHeaderCaseInsensitive(h http.Header, name string) string {
	for k, values := range h {
		if strings.EqualFold(k, name) && len(values) > 0 {
			return values[0]
		}
	}
	return ""
}

func applyAllowlistedRequestHeaders(src http.Header, dst http.Header) {
	for k, values := range src {
		if len(values) == 0 {
			continue
		}
		lower := strings.ToLower(k)
		switch lower {
		case "session_id":
			dst["session_id"] = values
		case "openai-beta":
			dst["OpenAI-Beta"] = values
		case "openai-organization":
			dst["OpenAI-Organization"] = values
		case "openai-project":
			dst["OpenAI-Project"] = values
		case "x-request-id":
			dst["X-Request-Id"] = values
		}
	}
}

func applyAllowlistedResponseHeaders(src http.Header, dst http.Header) {
	for k, values := range src {
		if len(values) == 0 {
			continue
		}
		lower := strings.ToLower(k)
		if lower == "content-type" ||
			lower == "retry-after" ||
			lower == "x-request-id" ||
			lower == "request-id" ||
			strings.HasPrefix(lower, "x-ratelimit-") {
			for _, v := range values {
				dst.Add(k, v)
			}
		}
	}
}
