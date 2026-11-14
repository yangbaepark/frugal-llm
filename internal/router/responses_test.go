package router

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"frugal-llm/internal/config"
)

func TestResponses_PassThroughModelRewriteAndUnknownFields(t *testing.T) {
	var receivedBody []byte
	var receivedPath string
	var receivedAuth string
	var receivedSessionID string
	var receivedCustomHeader string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		receivedAuth = r.Header.Get("Authorization")
		receivedSessionID = r.Header.Get("session_id")
		receivedCustomHeader = r.Header.Get("X-Foo")
		receivedBody, _ = io.ReadAll(r.Body)

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "req-12345")
		w.Header().Set("X-Ratelimit-Remaining", "99")
		w.Header().Set("Server", "mock-server-unallowed")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"id":"resp-1","output":[{"type":"message","content":"hello"}]}`))
	}))
	defer ts.Close()

	cfg := &config.Config{
		Providers: map[string]config.ProviderConfig{
			"mock-openai": {
				Name:    "mock-openai",
				Type:    "openai",
				BaseURL: ts.URL,
				APIKey:  "secret-key-xyz",
			},
		},
		DynamicRouting: config.DynamicRoutingConfig{},
	}
	r := NewRouter(cfg)

	// Body with an unknown extra field and model formatted as provider/model
	inPayload := `{
		"model": "mock-openai/gpt-5.6-sol",
		"input": "test prompt",
		"custom_unknown_field": 42,
		"store": true
	}`

	clientHeaders := make(http.Header)
	clientHeaders.Set("session_id", "my-session-id-1")
	clientHeaders.Set("X-Foo", "should-be-dropped")

	rec := httptest.NewRecorder()
	err := r.ExecuteResponses(context.Background(), []byte(inPayload), clientHeaders, rec)
	if err != nil {
		t.Fatalf("ExecuteResponses failed: %v", err)
	}

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d. Body: %s", rec.Code, rec.Body.String())
	}

	// 1. Upstream path was /responses
	if receivedPath != "/responses" {
		t.Fatalf("expected upstream path /responses, got %s", receivedPath)
	}

	// 2. Outbound auth was set
	if receivedAuth != "Bearer secret-key-xyz" {
		t.Fatalf("expected auth Bearer secret-key-xyz, got %s", receivedAuth)
	}

	// 3. session_id was forwarded, X-Foo was dropped
	if receivedSessionID != "my-session-id-1" {
		t.Fatalf("expected session_id to be forwarded, got %s", receivedSessionID)
	}
	if receivedCustomHeader != "" {
		t.Fatalf("expected X-Foo to be dropped, got %s", receivedCustomHeader)
	}

	// 4. Body had model rewritten to "gpt-5.6-sol", and unknown fields preserved
	var parsedReceived map[string]interface{}
	if err := json.Unmarshal(receivedBody, &parsedReceived); err != nil {
		t.Fatalf("failed to parse received body: %v", err)
	}
	if parsedReceived["model"] != "gpt-5.6-sol" {
		t.Fatalf("expected rewritten model gpt-5.6-sol, got %v", parsedReceived["model"])
	}
	if parsedReceived["custom_unknown_field"] != float64(42) {
		t.Fatalf("expected custom_unknown_field preserved, got %v", parsedReceived["custom_unknown_field"])
	}
	if parsedReceived["store"] != true {
		t.Fatalf("expected store:true preserved, got %v", parsedReceived["store"])
	}

	// 5. Response headers allowlist: X-Request-Id and X-Ratelimit-Remaining present, Server dropped
	if rec.Header().Get("X-Request-Id") != "req-12345" {
		t.Fatalf("expected X-Request-Id header to be relayed")
	}
	if rec.Header().Get("X-Ratelimit-Remaining") != "99" {
		t.Fatalf("expected X-Ratelimit-Remaining header to be relayed")
	}
	if rec.Header().Get("Server") != "" {
		t.Fatalf("expected Server header to be dropped")
	}
}

func TestResponses_SSEByteIdenticalRelay(t *testing.T) {
	ssePayload := "event: response.created\ndata: {\"id\":\"resp-sse-1\"}\n\nevent: response.output_item.added\ndata: {\"item\":{\"type\":\"message\"}}\n\nevent: response.completed\ndata: {}\n\n"

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(ssePayload))
	}))
	defer ts.Close()

	cfg := &config.Config{
		Providers: map[string]config.ProviderConfig{
			"mock-sse": {
				Name:    "mock-sse",
				Type:    "openai",
				BaseURL: ts.URL,
			},
		},
	}
	r := NewRouter(cfg)

	inPayload := `{"model":"mock-sse/stream-model","input":"stream test"}`
	rec := httptest.NewRecorder()
	err := r.ExecuteResponses(context.Background(), []byte(inPayload), http.Header{}, rec)
	if err != nil {
		t.Fatalf("ExecuteResponses failed: %v", err)
	}

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if rec.Body.String() != ssePayload {
		t.Fatalf("expected byte-identical SSE stream.\nGot:\n%s\nWant:\n%s", rec.Body.String(), ssePayload)
	}
}

func TestResponses_UpstreamErrorsRelayedWithNoRetries(t *testing.T) {
	testStatuses := []int{400, 429, 500}

	for _, statusCode := range testStatuses {
		t.Run(http.StatusText(statusCode), func(t *testing.T) {
			var requestCount int32
			errPayload := `{"error":{"message":"upstream error detail","type":"upstream_error"}}`

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&requestCount, 1)
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "10")
				w.WriteHeader(statusCode)
				w.Write([]byte(errPayload))
			}))
			defer ts.Close()

			cfg := &config.Config{
				Providers: map[string]config.ProviderConfig{
					"mock-err": {
						Name:       "mock-err",
						Type:       "openai",
						BaseURL:    ts.URL,
						MaxRetries: 5, // Even with retries configured for chat, responses MUST NOT retry
					},
				},
			}
			r := NewRouter(cfg)

			inPayload := `{"model":"mock-err/some-model","input":"err test"}`
			rec := httptest.NewRecorder()
			err := r.ExecuteResponses(context.Background(), []byte(inPayload), http.Header{}, rec)
			if err != nil {
				t.Fatalf("unexpected ExecuteResponses error: %v", err)
			}

			// Exactly one request (no retries)
			if atomic.LoadInt32(&requestCount) != 1 {
				t.Fatalf("expected exactly 1 upstream request, got %d", atomic.LoadInt32(&requestCount))
			}

			// Same status and body returned
			if rec.Code != statusCode {
				t.Fatalf("expected status %d, got %d", statusCode, rec.Code)
			}
			if rec.Body.String() != errPayload {
				t.Fatalf("expected body %s, got %s", errPayload, rec.Body.String())
			}
			// Allowlisted Retry-After header relayed
			if rec.Header().Get("Retry-After") != "10" {
				t.Fatalf("expected Retry-After to be relayed")
			}
		})
	}
}

func TestResponses_LocalErrors(t *testing.T) {
	cfg := &config.Config{
		Providers: map[string]config.ProviderConfig{
			"mock-anthropic": {
				Name:    "mock-anthropic",
				Type:    "anthropic",
				BaseURL: "http://127.0.0.1:9999",
			},
			"mock-bedrock": {
				Name:    "mock-bedrock",
				Type:    "bedrock",
				BaseURL: "http://127.0.0.1:9999",
			},
			"mock-openai": {
				Name:    "mock-openai",
				Type:    "openai",
				BaseURL: "http://127.0.0.1:54321", // unreachable port
			},
		},
	}
	r := NewRouter(cfg)

	// 1. Unknown provider -> 404 model_not_found
	{
		rec := httptest.NewRecorder()
		inPayload := `{"model":"unknown-provider/model","input":"hi"}`
		_ = r.ExecuteResponses(context.Background(), []byte(inPayload), http.Header{}, rec)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for unknown provider, got %d", rec.Code)
		}
		var errResp ResponsesErrorPayload
		json.Unmarshal(rec.Body.Bytes(), &errResp)
		if errResp.Error.Code != "model_not_found" {
			t.Fatalf("expected code model_not_found, got %s", errResp.Error.Code)
		}
	}

	// 2. Unsupported provider types -> 501
	for _, pName := range []string{"mock-anthropic", "mock-bedrock"} {
		rec := httptest.NewRecorder()
		inPayload := fmt.Sprintf(`{"model":"%s/some-model","input":"hi"}`, pName)
		_ = r.ExecuteResponses(context.Background(), []byte(inPayload), http.Header{}, rec)
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("expected 501 for %s, got %d", pName, rec.Code)
		}
		var errResp ResponsesErrorPayload
		json.Unmarshal(rec.Body.Bytes(), &errResp)
		if errResp.Error.Code != "unsupported_provider_type" {
			t.Fatalf("expected code unsupported_provider_type, got %s", errResp.Error.Code)
		}
	}

	// 3. Upstream unreachable network error -> 502 upstream_unreachable
	{
		rec := httptest.NewRecorder()
		inPayload := `{"model":"mock-openai/model","input":"hi"}`
		_ = r.ExecuteResponses(context.Background(), []byte(inPayload), http.Header{}, rec)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("expected 502 for unreachable upstream, got %d", rec.Code)
		}
		var errResp ResponsesErrorPayload
		json.Unmarshal(rec.Body.Bytes(), &errResp)
		if errResp.Error.Code != "upstream_unreachable" {
			t.Fatalf("expected code upstream_unreachable, got %s", errResp.Error.Code)
		}
	}

	// 4. Input contains no text -> 400 invalid_request
	noTextPayloads := []string{
		`{"model":"mock-openai/model"}`,
		`{"model":"mock-openai/model","input":""}`,
		`{"model":"mock-openai/model","input":"   "}`,
		`{"model":"mock-openai/model","input":[]}`,
		`{"model":"mock-openai/model","input":[{"type":"message"}]}`,
		`{"model":"mock-openai/model","input":[{"type":"message","content":""}]}`,
		`{"model":"mock-openai/model","input":[{"type":"image","image_url":{"url":"data:..."}}]}`,
	}
	for _, payload := range noTextPayloads {
		rec := httptest.NewRecorder()
		_ = r.ExecuteResponses(context.Background(), []byte(payload), http.Header{}, rec)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("payload %s expected 400, got %d. Body: %s", payload, rec.Code, rec.Body.String())
		}
		var errResp ResponsesErrorPayload
		json.Unmarshal(rec.Body.Bytes(), &errResp)
		if errResp.Error.Message != "Input contains no text" {
			t.Fatalf("payload %s expected 'Input contains no text', got %s", payload, errResp.Error.Message)
		}
	}
}

func TestResponses_FollowUpToolTurnsAndStructuredSessionKeys(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"id":"resp-ok"}`))
	}))
	defer ts.Close()

	var classifierCalls int32
	tsClassifier := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&classifierCalls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{
			"model": "jev-latest",
			"answers": {
				"route": {
					"type": "choice",
					"choice": "mock-openai/gpt-5.6-sol",
					"confidence": 0.95
				}
			}
		}`))
	}))
	defer tsClassifier.Close()

	cfg := &config.Config{
		Providers: map[string]config.ProviderConfig{
			"mock-openai": {
				Name:    "mock-openai",
				Type:    "openai",
				BaseURL: ts.URL,
				Models: []config.ModelInfo{
					{Name: "gpt-5.6-sol", Description: "coding"},
				},
			},
		},
		DynamicRouting: config.DynamicRoutingConfig{
			TriggerMode: "always",
			AutoAliases: []string{"auto"},
			Classifiers: []config.ClassifierConfig{
				{
					Name: "system-one",
					Type: "system-one",
					SystemOne: config.SystemOneClassifierConfig{
						BaseURL:             tsClassifier.URL,
						ConfidenceThreshold: 0.8,
					},
				},
			},
		},
	}
	r := NewRouter(cfg)

	// 1. Valid follow-up tool turns (empty function_call_output, custom_tool_call.input, nested local_shell_call.action.command)
	followUpPayloads := []string{
		`{"model":"mock-openai/gpt-5.6-sol","previous_response_id":"resp_1","input":[{"type":"function_call_output","call_id":"c1","output":""}]}`,
		`{"model":"mock-openai/gpt-5.6-sol","previous_response_id":"resp_1","input":[{"type":"custom_tool_call","name":"patch","input":"diff"}]}`,
		`{"model":"mock-openai/gpt-5.6-sol","previous_response_id":"resp_1","input":[{"type":"local_shell_call","action":{"type":"exec","command":["ls","-la"]}}]}`,
	}
	for _, payload := range followUpPayloads {
		rec := httptest.NewRecorder()
		if err := r.ExecuteResponses(context.Background(), []byte(payload), http.Header{}, rec); err != nil {
			t.Fatalf("unexpected error for %s: %v", payload, err)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for valid follow-up turn %s, got %d: %s", payload, rec.Code, rec.Body.String())
		}
	}

	// 2. Two sessions with identical instructions and structured input_text arrays must NOT collide on fallback session key
	sess1 := `{"model":"auto","instructions":"shared instructions","input":[{"type":"message","role":"developer","content":"dev"},{"type":"message","role":"user","content":[{"type":"input_text","text":"session one prompt"}]}]}`
	sess2 := `{"model":"auto","instructions":"shared instructions","input":[{"type":"message","role":"developer","content":"dev"},{"type":"message","role":"user","content":[{"type":"input_text","text":"session two prompt"}]}]}`

	rec1 := httptest.NewRecorder()
	_ = r.ExecuteResponses(context.Background(), []byte(sess1), http.Header{}, rec1)
	rec2 := httptest.NewRecorder()
	_ = r.ExecuteResponses(context.Background(), []byte(sess2), http.Header{}, rec2)

	if atomic.LoadInt32(&classifierCalls) != 2 {
		t.Fatalf("expected 2 distinct session classifications for different structured user inputs, got %d", atomic.LoadInt32(&classifierCalls))
	}
}

func TestResponses_AutoAliasSessionRoutingAndFailure503(t *testing.T) {
	var upstreamCalls int32
	tsUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&upstreamCalls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"id":"resp-auto-1","model":"gpt-5.6-sol"}`))
	}))
	defer tsUpstream.Close()

	var classifierCalls int32
	tsClassifier := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&classifierCalls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{
			"model": "jev-latest",
			"answers": {
				"route": {
					"type": "choice",
					"choice": "target-provider/gpt-5.6-sol",
					"confidence": 0.95
				}
			}
		}`))
	}))
	defer tsClassifier.Close()

	cfg := &config.Config{
		Providers: map[string]config.ProviderConfig{
			"target-provider": {
				Name:    "target-provider",
				Type:    "openai",
				BaseURL: tsUpstream.URL,
				Models: []config.ModelInfo{
					{Name: "gpt-5.6-sol", Description: "legal reasoning"},
				},
			},
		},
		DynamicRouting: config.DynamicRoutingConfig{
			TriggerMode: "always",
			AutoAliases: []string{"auto"},
			Classifiers: []config.ClassifierConfig{
				{
					Name: "system-one",
					Type: "system-one",
					SystemOne: config.SystemOneClassifierConfig{
						BaseURL:             tsClassifier.URL,
						ConfidenceThreshold: 0.8,
					},
				},
			},
		},
	}
	r := NewRouter(cfg)

	// 1. First auto request with prompt_cache_key
	body1 := `{"model":"auto","input":"analyze this contract","prompt_cache_key":"cache-sess-1"}`
	rec1 := httptest.NewRecorder()
	err := r.ExecuteResponses(context.Background(), []byte(body1), http.Header{}, rec1)
	if err != nil {
		t.Fatalf("first auto request failed: %v", err)
	}
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d. Body: %s", rec1.Code, rec1.Body.String())
	}
	if atomic.LoadInt32(&classifierCalls) != 1 {
		t.Fatalf("expected 1 classifier call, got %d", atomic.LoadInt32(&classifierCalls))
	}
	if atomic.LoadInt32(&upstreamCalls) != 1 {
		t.Fatalf("expected 1 upstream call, got %d", atomic.LoadInt32(&upstreamCalls))
	}

	// 2. Second auto request with SAME prompt_cache_key -> session hit, classifier NOT called!
	body2 := `{"model":"auto","input":"second prompt in session","prompt_cache_key":"cache-sess-1"}`
	rec2 := httptest.NewRecorder()
	err = r.ExecuteResponses(context.Background(), []byte(body2), http.Header{}, rec2)
	if err != nil {
		t.Fatalf("second auto request failed: %v", err)
	}
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec2.Code)
	}
	if atomic.LoadInt32(&classifierCalls) != 1 {
		t.Fatalf("expected classifierCalls to remain 1 on session hit, got %d", atomic.LoadInt32(&classifierCalls))
	}
	if atomic.LoadInt32(&upstreamCalls) != 2 {
		t.Fatalf("expected 2 upstream calls, got %d", atomic.LoadInt32(&upstreamCalls))
	}

	// 3. Classifier failure returns 503 routing_failed
	cfgFailing := &config.Config{
		Providers: map[string]config.ProviderConfig{
			"target-provider": {
				Name:    "target-provider",
				Type:    "openai",
				BaseURL: tsUpstream.URL,
			},
		},
		DynamicRouting: config.DynamicRoutingConfig{
			AutoAliases: []string{"auto"},
			Classifiers: []config.ClassifierConfig{}, // No active classifiers -> failure
		},
	}
	rFailing := NewRouter(cfgFailing)
	rec3 := httptest.NewRecorder()
	err = rFailing.ExecuteResponses(context.Background(), []byte(`{"model":"auto","input":"failing"}`), http.Header{}, rec3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rec3.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for classifier failure, got %d. Body: %s", rec3.Code, rec3.Body.String())
	}
	var errResp ResponsesErrorPayload
	json.Unmarshal(rec3.Body.Bytes(), &errResp)
	if errResp.Error.Code != "routing_failed" {
		t.Fatalf("expected error code routing_failed, got %s", errResp.Error.Code)
	}
}
