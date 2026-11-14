package protocol

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"frugal-llm/internal/logger"
)

// ResponsesErrorResponse matches the OpenAI JSON error format.
type ResponsesErrorResponse struct {
	Error ResponsesErrorBody `json:"error"`
}

type ResponsesErrorBody struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code,omitempty"`
}

// WriteResponsesError writes a standardized OpenAI error response with JSON body.
func WriteResponsesError(w http.ResponseWriter, status int, message, errType, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ResponsesErrorResponse{
		Error: ResponsesErrorBody{
			Message: message,
			Type:    errType,
			Code:    code,
		},
	})
}

func writeResponsesError(w http.ResponseWriter, status int, message, errType, code string) {
	WriteResponsesError(w, status, message, errType, code)
}

func (h *OpenAIProtocolHandler) handleResponses(w http.ResponseWriter, req *http.Request, engine Engine) {
	// D-14, R5: Use ResponseController to clear write deadline for long streaming and extend read deadline
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	_ = rc.SetReadDeadline(time.Now().Add(10 * time.Minute))

	maxBytes := h.maxResponsesBodyBytes
	if maxBytes <= 0 {
		maxBytes = 32 * 1024 * 1024
	}

	if req.ContentLength > maxBytes {
		writeResponsesError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("Request body exceeds maximum allowed size of %d bytes", maxBytes), "invalid_request_error", "request_too_large")
		return
	}

	limited := io.LimitReader(req.Body, maxBytes+1)
	bodyBytes, err := io.ReadAll(limited)
	if err != nil {
		logger.Errorf("[Protocol] Failed to read responses request body: %v", err)
		writeResponsesError(w, http.StatusBadRequest, "Failed to read request body", "invalid_request_error", "invalid_request")
		return
	}

	if int64(len(bodyBytes)) > maxBytes {
		writeResponsesError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("Request body exceeds maximum allowed size of %d bytes", maxBytes), "invalid_request_error", "request_too_large")
		return
	}

	if err := engine.ExecuteResponses(req.Context(), bodyBytes, req.Header, w); err != nil {
		logger.Errorf("[Protocol] ExecuteResponses error: %v", err)
	}
}
