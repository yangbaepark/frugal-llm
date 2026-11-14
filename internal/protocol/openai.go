package protocol

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"frugal-llm/internal/logger"
	"frugal-llm/internal/model"
)

type OpenAIProtocolHandler struct {
	maxResponsesBodyBytes int64
}

func NewOpenAIProtocolHandler(maxResponsesBodyBytes ...int64) *OpenAIProtocolHandler {
	var maxBytes int64 = 32 * 1024 * 1024
	if len(maxResponsesBodyBytes) > 0 && maxResponsesBodyBytes[0] > 0 {
		maxBytes = maxResponsesBodyBytes[0]
	}
	return &OpenAIProtocolHandler{
		maxResponsesBodyBytes: maxBytes,
	}
}

func (h *OpenAIProtocolHandler) Name() string {
	return "OpenAI-v1"
}

func (h *OpenAIProtocolHandler) RegisterRoutes(mux *http.ServeMux, engine Engine) {
	responsesEndpoints := []string{
		"/v1/responses",
		"/responses",
		"/api/v1/responses",
	}
	for _, path := range responsesEndpoints {
		p := path
		mux.HandleFunc(p, func(w http.ResponseWriter, req *http.Request) {
			if req.Method != http.MethodPost {
				writeResponsesError(w, http.StatusMethodNotAllowed, "Method not allowed", "invalid_request_error", "method_not_allowed")
				return
			}
			h.handleResponses(w, req, engine)
		})
		// Register ID prefix handler (e.g. /v1/responses/{id}) -> 501 for GET/DELETE, 405 for others
		mux.HandleFunc(p+"/", func(w http.ResponseWriter, req *http.Request) {
			if req.Method == http.MethodGet || req.Method == http.MethodDelete {
				writeResponsesError(w, http.StatusNotImplemented, "Responses retrieval and deletion are not supported", "not_implemented", "not_implemented")
				return
			}
			writeResponsesError(w, http.StatusMethodNotAllowed, "Method not allowed", "invalid_request_error", "method_not_allowed")
		})
	}

	chatEndpoints := []string{
		"/v1/chat/completions",
		"/chat/completions",
		"/api/v0/chat/completions",
		"/api/v1/chat/completions",
	}
	for _, path := range chatEndpoints {
		mux.HandleFunc(path, func(w http.ResponseWriter, req *http.Request) {
			if req.Method != http.MethodPost {
				writeResponsesError(w, http.StatusMethodNotAllowed, "Method not allowed", "invalid_request_error", "method_not_allowed")
				return
			}
			h.handleOpenAIChat(w, req, engine)
		})
	}

	modelEndpoints := []string{
		"/v1/models",
		"/models",
		"/api/v0/models",
		"/api/v1/models",
	}
	for _, path := range modelEndpoints {
		mux.HandleFunc(path, func(w http.ResponseWriter, req *http.Request) {
			if req.Method != http.MethodGet {
				writeResponsesError(w, http.StatusMethodNotAllowed, "Method not allowed", "invalid_request_error", "method_not_allowed")
				return
			}
			models := engine.ListModels()
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{
				"object": "list",
				"data":   models,
			})
		})
	}
}

func (h *OpenAIProtocolHandler) handleOpenAIChat(w http.ResponseWriter, req *http.Request, engine Engine) {
	maxBytes := h.maxResponsesBodyBytes
	if maxBytes <= 0 {
		maxBytes = 32 * 1024 * 1024
	}

	limitedReader := io.LimitReader(req.Body, maxBytes+1)
	bodyBytes, err := io.ReadAll(limitedReader)
	if err != nil {
		logger.Errorf("[Protocol] Failed to read request body: %v", err)
		writeResponsesError(w, http.StatusBadRequest, "Failed to read request body", "invalid_request_error", "read_error")
		return
	}
	if int64(len(bodyBytes)) > maxBytes {
		logger.Warnf("[Protocol] Chat request body exceeds limit of %d bytes", maxBytes)
		writeResponsesError(w, http.StatusRequestEntityTooLarge, "Request body exceeds maximum allowed size", "invalid_request_error", "payload_too_large")
		return
	}

	logger.Debugf("[Protocol] Received OpenAI chat completion payload (%d bytes)", len(bodyBytes))

	var chatReq model.ChatCompletionRequest
	if err := json.Unmarshal(bodyBytes, &chatReq); err != nil {
		logger.Errorf("[Protocol] Failed to unmarshal JSON payload: %v", err)
		writeResponsesError(w, http.StatusBadRequest, "Invalid JSON payload", "invalid_request_error", "invalid_json")
		return
	}

	logger.Debugf("[Protocol] Parsed chat request: Model='%s', MessagesCount=%d, Stream=%v", chatReq.Model, len(chatReq.Messages), chatReq.Stream)

	if chatReq.Stream {
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Time{})
		if err := engine.ExecuteStream(req.Context(), &chatReq, w); err != nil {
			logger.Errorf("[Protocol] ExecuteStream error: %v", err)
			if w.Header().Get("Content-Type") == "" {
				writeResponsesError(w, http.StatusInternalServerError, err.Error(), "server_error", "stream_error")
			}
		}
		return
	}

	resp, err := engine.Execute(req.Context(), &chatReq)
	if err != nil {
		logger.Errorf("[Protocol] Execute error: %v", err)
		writeResponsesError(w, http.StatusInternalServerError, err.Error(), "server_error", "execution_error")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}
