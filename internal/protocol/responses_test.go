package protocol

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"frugal-llm/internal/model"
)

type mockEngine struct {
	lastBody          []byte
	executeResponsesFn func(ctx context.Context, body []byte, clientHeaders http.Header, w http.ResponseWriter) error
}

func (m *mockEngine) Execute(ctx context.Context, req *model.ChatCompletionRequest) (*model.ChatCompletionResponse, error) {
	return nil, nil
}

func (m *mockEngine) ExecuteStream(ctx context.Context, req *model.ChatCompletionRequest, w http.ResponseWriter) error {
	return nil
}

func (m *mockEngine) ExecuteResponses(ctx context.Context, body []byte, clientHeaders http.Header, w http.ResponseWriter) error {
	m.lastBody = body
	if m.executeResponsesFn != nil {
		return m.executeResponsesFn(ctx, body, clientHeaders, w)
	}
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status":"ok"}`))
	return nil
}

func (m *mockEngine) ListModels() []map[string]interface{} {
	return nil
}

func TestResponsesEndpoint_BodyOverCap413(t *testing.T) {
	mux := http.NewServeMux()
	engine := &mockEngine{}
	// Small cap: 100 bytes
	handler := NewOpenAIProtocolHandler(100)
	handler.RegisterRoutes(mux, engine)

	oversizedPayload := `{"model":"auto","input":"` + strings.Repeat("A", 200) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(oversizedPayload))
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 Request Entity Too Large, got %d. Body: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "request_too_large") {
		t.Fatalf("expected request_too_large code in body, got %s", rec.Body.String())
	}
}

func TestResponsesEndpoint_MethodNotAllowed405(t *testing.T) {
	mux := http.NewServeMux()
	engine := &mockEngine{}
	handler := NewOpenAIProtocolHandler()
	handler.RegisterRoutes(mux, engine)

	endpoints := []string{"/v1/responses", "/responses", "/api/v1/responses"}
	for _, ep := range endpoints {
		for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodPatch} {
			req := httptest.NewRequest(method, ep, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("endpoint %s %s expected 405, got %d", method, ep, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "method_not_allowed") {
				t.Fatalf("endpoint %s %s expected method_not_allowed code, got %s", method, ep, rec.Body.String())
			}
		}
	}
}

func TestResponsesEndpoint_IDRetrievalOrDeletion501(t *testing.T) {
	mux := http.NewServeMux()
	engine := &mockEngine{}
	handler := NewOpenAIProtocolHandler()
	handler.RegisterRoutes(mux, engine)

	idEndpoints := []string{
		"/v1/responses/resp_abc123",
		"/responses/resp_abc123",
		"/api/v1/responses/resp_abc123",
	}

	for _, ep := range idEndpoints {
		// GET -> 501
		{
			req := httptest.NewRequest(http.MethodGet, ep, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotImplemented {
				t.Fatalf("GET %s expected 501, got %d", ep, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "not_implemented") {
				t.Fatalf("GET %s expected not_implemented error, got %s", ep, rec.Body.String())
			}
		}
		// DELETE -> 501
		{
			req := httptest.NewRequest(http.MethodDelete, ep, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotImplemented {
				t.Fatalf("DELETE %s expected 501, got %d", ep, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "not_implemented") {
				t.Fatalf("DELETE %s expected not_implemented error, got %s", ep, rec.Body.String())
			}
		}
		// POST or PUT on ID endpoint -> 405
		{
			req := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{}`))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("POST %s expected 405, got %d", ep, rec.Code)
			}
		}
	}
}

func TestResponsesEndpoint_SuccessPassesToEngine(t *testing.T) {
	mux := http.NewServeMux()
	engine := &mockEngine{}
	handler := NewOpenAIProtocolHandler()
	handler.RegisterRoutes(mux, engine)

	validPayload := `{"model":"auto","input":"hello world"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(validPayload))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d. Body: %s", rec.Code, rec.Body.String())
	}
	if string(engine.lastBody) != validPayload {
		t.Fatalf("expected engine to receive %s, got %s", validPayload, string(engine.lastBody))
	}
}

func TestResponsesEndpoint_LongStreamSurvivesServerWriteTimeout(t *testing.T) {
	mux := http.NewServeMux()
	engine := &mockEngine{
		executeResponsesFn: func(ctx context.Context, body []byte, clientHeaders http.Header, w http.ResponseWriter) error {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			// Send first chunk
			w.Write([]byte("event: chunk1\ndata: 1\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
			// Sleep 120ms (longer than server's 60ms WriteTimeout)
			time.Sleep(120 * time.Millisecond)
			w.Write([]byte("event: chunk2\ndata: 2\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		},
	}
	handler := NewOpenAIProtocolHandler()
	handler.RegisterRoutes(mux, engine)

	server := &http.Server{
		Handler:      mux,
		WriteTimeout: 60 * time.Millisecond, // very short timeout
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	defer l.Close()
	go server.Serve(l)
	defer server.Close()

	resp, err := http.Post(fmt.Sprintf("http://%s/v1/responses", l.Addr().String()), "application/json", strings.NewReader(`{"model":"auto","input":"stream test"}`))
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading response stream failed: %v", err)
	}
	if !strings.Contains(string(body), "chunk2") {
		t.Fatalf("stream was cut off before chunk2: %s", string(body))
	}
}
