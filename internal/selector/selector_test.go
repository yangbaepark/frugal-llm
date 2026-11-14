package selector

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"frugal-llm/internal/config"
	"frugal-llm/internal/model"
)

type mockExecutor struct {
	lastPrompt string
	response   string
	err        error
}

func (m *mockExecutor) ExecuteInternal(ctx context.Context, modelName string, prompt string, temperature *float64, maxTokens int) (string, error) {
	m.lastPrompt = prompt
	return m.response, m.err
}

func testProviders() map[string]config.ProviderConfig {
	return map[string]config.ProviderConfig{
		"openai": {
			Name: "openai",
			Type: "openai",
			Models: []config.ModelInfo{
				{Name: "gpt-5.6-sol", Description: "Legal precision model"},
				{Name: "gpt-5.6-terra", Description: "Ultra-fast casual chat model"},
			},
		},
		"anthropic": {
			Name: "anthropic",
			Type: "anthropic",
			Models: []config.ModelInfo{
				{Name: "claude-sonnet-5", Description: "Balanced coding model"},
			},
		},
	}
}

func testConfig() config.DynamicRoutingConfig {
	return config.DynamicRoutingConfig{
		TriggerMode: "always",
		AutoAliases: []string{"auto", "frugal-router"},
		Classifiers: []config.ClassifierConfig{
			{
				Name: "llm-classifier",
				Type: "llm",
				LLM: config.LLMClassifierConfig{
					Provider:           "openai",
					Model:              "gpt-5.6-sol",
					TimeoutMS:          1000,
					PromptTemplatePath: "../../templates/classifier_prompt.tmpl",
				},
			},
		},
	}
}

func TestShouldSelect(t *testing.T) {
	cfg := testConfig()
	sel := NewDynamicSelector(cfg, testProviders(), nil)

	if !sel.ShouldSelect("auto") {
		t.Errorf("Expected 'auto' to trigger dynamic selection")
	}

	if !sel.ShouldSelect("frugal-router") {
		t.Errorf("Expected 'frugal-router' to trigger dynamic selection")
	}

	if !sel.ShouldSelect("gpt-4o") {
		t.Errorf("Expected 'gpt-4o' to trigger dynamic selection under 'always' mode")
	}
}

func TestLLMClassifierTemplateAndSelection(t *testing.T) {
	cfg := testConfig()
	exec := &mockExecutor{response: "openai/gpt-5.6-sol"}
	sel := NewDynamicSelector(cfg, testProviders(), exec)

	req := &model.ChatCompletionRequest{
		Messages: []model.ChatMessage{{Role: "user", Content: "Should I sign an NDA before pitching my startup?"}},
	}

	gotModel, reason := sel.SelectModel(context.Background(), req)
	if gotModel != "openai/gpt-5.6-sol" {
		t.Errorf("Expected LLM classifier to route to 'openai/gpt-5.6-sol', got %v", gotModel)
	}
	if reason != "LLM Classifier: openai/gpt-5.6-sol" {
		t.Errorf("Expected reason 'LLM Classifier: openai/gpt-5.6-sol', got %v", reason)
	}

	// Verify template prompt content
	if !strings.Contains(exec.lastPrompt, "Provider: \"openai\" (Type: openai)") {
		t.Errorf("Prompt template missing provider header")
	}
	if !strings.Contains(exec.lastPrompt, "Target: \"openai/gpt-5.6-sol\"") {
		t.Errorf("Prompt template missing target model entry")
	}
	if !strings.Contains(exec.lastPrompt, "Should I sign an NDA before pitching my startup?") {
		t.Errorf("Prompt template missing user prompt")
	}
}

func TestClassifierFallbackOnFailure(t *testing.T) {
	cfg := testConfig()
	exec := &mockExecutor{err: fmt.Errorf("network timeout")}
	sel := NewDynamicSelector(cfg, testProviders(), exec)

	req := &model.ChatCompletionRequest{
		Messages: []model.ChatMessage{{Role: "user", Content: "Unrecognized topic prompt"}},
	}

	gotModel, reason := sel.SelectModel(context.Background(), req)
	if gotModel != "" {
		t.Errorf("Expected empty model on classifier failure, got %v", gotModel)
	}
	if !strings.Contains(reason, "all classifiers failed") {
		t.Errorf("Expected fail-fast reason, got %v", reason)
	}
}

func TestFormatTargetModel(t *testing.T) {
	tests := []struct {
		provider string
		model    string
		want     string
	}{
		{provider: "groq", model: "llama3", want: "groq/llama3"},
		{provider: "openrouter", model: "openrouter/free", want: "openrouter/openrouter/free"},
		{provider: "openai", model: "gpt-4o", want: "openai/gpt-4o"},
		{provider: "anthropic", model: "claude-3-5-sonnet", want: "anthropic/claude-3-5-sonnet"},
	}

	for _, tt := range tests {
		got := FormatTargetModel(tt.provider, tt.model)
		if got != tt.want {
			t.Errorf("FormatTargetModel(%q, %q) = %q, want %q", tt.provider, tt.model, got, tt.want)
		}
	}
}

func TestChatMessagesToSegmentsSingleMessageExceedsLimit(t *testing.T) {
	longPrompt := strings.Repeat("A", 3000)
	req := &model.ChatCompletionRequest{
		Messages: []model.ChatMessage{
			{Role: "user", Content: longPrompt},
		},
	}

	maxChars := 1000
	segs := ChatMessagesToSegments(req.Messages)
	extracted := BuildClassificationPrompt(segs, maxChars)

	if !strings.Contains(extracted, "… [truncated] …") {
		t.Errorf("Expected truncated output, got: %s", extracted)
	}

	if utf8.RuneCountInString(extracted) > maxChars {
		t.Errorf("Expected extracted length <= %d, got %d", maxChars, utf8.RuneCountInString(extracted))
	}
}

func TestChatMessagesToSegmentsMultiMessageUnderLimit(t *testing.T) {
	req := &model.ChatCompletionRequest{
		Messages: []model.ChatMessage{
			{Role: "system", Content: "System instructions"},
			{Role: "user", Content: "Initial Goal: Build a Go HTTP router server"},
			{Role: "assistant", Content: "Sure, let's start!"},
			{Role: "user", Content: "Intermediate prompt: Add CORS middleware"},
			{Role: "user", Content: "Latest prompt: Fix routing deadlock in ServeHTTP"},
		},
	}

	segs := ChatMessagesToSegments(req.Messages)
	extracted := BuildClassificationPrompt(segs, 2000)
	if strings.Contains(extracted, "[truncated]") || strings.Contains(extracted, "omitted") {
		t.Errorf("Did not expect any truncation when under limit, got: %s", extracted)
	}
	if !strings.Contains(extracted, "Initial Goal: Build a Go HTTP router server") {
		t.Errorf("Extracted prompt missing initial goal: %s", extracted)
	}
	if !strings.Contains(extracted, "Latest prompt: Fix routing deadlock in ServeHTTP") {
		t.Errorf("Extracted prompt missing latest prompt: %s", extracted)
	}
}

func TestChatMessagesToSegmentsMultiMessageOverLimitLargeInitial(t *testing.T) {
	hugeInitial := strings.Repeat("X", 3000)
	recentPrompt := "Latest request: Fix race condition"
	req := &model.ChatCompletionRequest{
		Messages: []model.ChatMessage{
			{Role: "user", Content: hugeInitial},
			{Role: "assistant", Content: "OK"},
			{Role: "user", Content: recentPrompt},
		},
	}

	maxChars := 1000
	segs := ChatMessagesToSegments(req.Messages)
	extracted := BuildClassificationPrompt(segs, maxChars)

	if !strings.Contains(extracted, "[User]") {
		t.Errorf("Expected [User] header, got: %s", extracted)
	}
	if !strings.Contains(extracted, "Latest request: Fix race condition") {
		t.Errorf("Expected recent prompt to be preserved, got: %s", extracted)
	}
	if utf8.RuneCountInString(extracted) > maxChars {
		t.Errorf("Expected extracted length <= %d, got %d", maxChars, utf8.RuneCountInString(extracted))
	}
}

func TestSystemOneClassifierSuccess(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" && r.URL.Path != "/systemone" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{
			"model": "jev-latest",
			"answers": {
				"route": {
					"type": "choice",
					"choice": "openai/gpt-5.6-sol",
					"confidence": 0.92,
					"probabilities": {
						"openai/gpt-5.6-sol": 0.92,
						"openai/gpt-5.6-terra": 0.08
					}
				}
			},
			"latency_ms": 45
		}`))
	}))
	defer ts.Close()

	cfg := config.DynamicRoutingConfig{
		Classifiers: []config.ClassifierConfig{
			{
				Name: "system-one-classifier",
				Type: "system-one",
				SystemOne: config.SystemOneClassifierConfig{
					BaseURL:             ts.URL + "/v1",
					Model:               "jev-latest",
					ConfidenceThreshold: 0.8,
					TimeoutMS:           1000,
				},
			},
		},
	}

	sel := NewDynamicSelector(cfg, testProviders(), nil)

	req := &model.ChatCompletionRequest{
		Messages: []model.ChatMessage{{Role: "user", Content: "Draft a strict non-disclosure agreement."}},
	}

	gotModel, reason := sel.SelectModel(context.Background(), req)
	if gotModel != "openai/gpt-5.6-sol" {
		t.Errorf("Expected System One classifier to route to 'openai/gpt-5.6-sol', got %v", gotModel)
	}
	if reason != "System One Classifier: openai/gpt-5.6-sol" {
		t.Errorf("Expected reason 'System One Classifier: openai/gpt-5.6-sol', got %v", reason)
	}
}

func TestSystemOneClassifierConfidenceFallbackToLLM(t *testing.T) {
	// System One returns low confidence (0.45 < 0.8 threshold) -> Should fall back to 2nd classifier (LLM)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{
			"model": "jev-latest",
			"answers": {
				"route": {
					"type": "choice",
					"choice": "openai/gpt-5.6-terra",
					"confidence": 0.45,
					"probabilities": {
						"openai/gpt-5.6-terra": 0.45,
						"openai/gpt-5.6-sol": 0.55
					}
				}
			}
		}`))
	}))
	defer ts.Close()

	cfg := config.DynamicRoutingConfig{
		Classifiers: []config.ClassifierConfig{
			{
				Name: "fast-system-one",
				Type: "system-one",
				SystemOne: config.SystemOneClassifierConfig{
					BaseURL:             ts.URL,
					Model:               "jev-latest",
					ConfidenceThreshold: 0.8, // 0.45 is below this
				},
			},
			{
				Name: "secondary-llm",
				Type: "llm",
				LLM: config.LLMClassifierConfig{
					Provider:           "anthropic",
					Model:              "claude-sonnet-5",
					PromptTemplatePath: "../../templates/classifier_prompt.tmpl",
				},
			},
		},
	}

	exec := &mockExecutor{response: "anthropic/claude-sonnet-5"}
	sel := NewDynamicSelector(cfg, testProviders(), exec)

	req := &model.ChatCompletionRequest{
		Messages: []model.ChatMessage{{Role: "user", Content: "Complex prompt with ambiguous domain."}},
	}

	gotModel, reason := sel.SelectModel(context.Background(), req)
	if gotModel != "anthropic/claude-sonnet-5" {
		t.Errorf("Expected fallback to LLM classifier 'anthropic/claude-sonnet-5', got %v", gotModel)
	}
	if reason != "LLM Classifier: anthropic/claude-sonnet-5" {
		t.Errorf("Expected reason 'LLM Classifier: anthropic/claude-sonnet-5', got %v", reason)
	}
}

func TestSystemOneClassifierServerErrorFallbackToLLM(t *testing.T) {
	// System One endpoint fails with 500 error -> Fall back to LLM classifier
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"internal server error"}`, http.StatusInternalServerError)
	}))
	defer ts.Close()

	cfg := config.DynamicRoutingConfig{
		Classifiers: []config.ClassifierConfig{
			{
				Name: "system-one-classifier",
				Type: "system-one",
				SystemOne: config.SystemOneClassifierConfig{
					BaseURL:   ts.URL,
					TimeoutMS: 500,
				},
			},
			{
				Name: "backup-llm",
				Type: "llm",
				LLM: config.LLMClassifierConfig{
					Provider:           "openai",
					Model:              "gpt-5.6-sol",
					PromptTemplatePath: "../../templates/classifier_prompt.tmpl",
				},
			},
		},
	}

	exec := &mockExecutor{response: "openai/gpt-5.6-sol"}
	sel := NewDynamicSelector(cfg, testProviders(), exec)

	req := &model.ChatCompletionRequest{
		Messages: []model.ChatMessage{{Role: "user", Content: "Corporate merger clause audit."}},
	}

	gotModel, reason := sel.SelectModel(context.Background(), req)
	if gotModel != "openai/gpt-5.6-sol" {
		t.Errorf("Expected fallback to LLM classifier 'openai/gpt-5.6-sol', got %v", gotModel)
	}
	if reason != "LLM Classifier: openai/gpt-5.6-sol" {
		t.Errorf("Expected reason 'LLM Classifier: openai/gpt-5.6-sol', got %v", reason)
	}
}

func TestSystemOneClassifierAllFailFallbackToDefault(t *testing.T) {
	// Both System One and LLM fail -> Fall back to default fallback model
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "server down", http.StatusBadGateway)
	}))
	defer ts.Close()

	cfg := config.DynamicRoutingConfig{
		Classifiers: []config.ClassifierConfig{
			{
				Name: "system-one-classifier",
				Type: "system-one",
				SystemOne: config.SystemOneClassifierConfig{
					BaseURL:   ts.URL,
					TimeoutMS: 500,
				},
			},
			{
				Name: "backup-llm",
				Type: "llm",
				LLM: config.LLMClassifierConfig{
					Provider:           "openai",
					Model:              "gpt-5.6-sol",
					PromptTemplatePath: "../../templates/classifier_prompt.tmpl",
				},
			},
		},
	}

	exec := &mockExecutor{err: fmt.Errorf("LLM timeout")}
	sel := NewDynamicSelector(cfg, testProviders(), exec)

	req := &model.ChatCompletionRequest{
		Messages: []model.ChatMessage{{Role: "user", Content: "Generic prompt."}},
	}

	gotModel, reason := sel.SelectModel(context.Background(), req)
	if gotModel != "" {
		t.Errorf("Expected empty model on fail fast, got %v", gotModel)
	}
	if !strings.Contains(reason, "all classifiers failed") {
		t.Errorf("Expected fail-fast reason, got %v", reason)
	}
}

func TestPartialTargetMatchPrefersLongestPrefixDeterministically(t *testing.T) {
	providers := map[string]config.ProviderConfig{
		"openai": {
			Name: "openai",
			Type: "openai",
			Models: []config.ModelInfo{
				{Name: "gpt-5", Description: "Base model"},
				{Name: "gpt-5-mini", Description: "Mini model"},
			},
		},
	}
	cfg := config.DynamicRoutingConfig{
		TriggerMode: "always",
		AutoAliases: []string{"auto"},
		Classifiers: []config.ClassifierConfig{
			{
				Name: "llm-classifier",
				Type: "llm",
				LLM: config.LLMClassifierConfig{
					Provider:  "openai",
					Model:     "gpt-5-mini",
					TimeoutMS: 1000,
				},
			},
		},
	}
	// Verbose classifier output containing "openai/gpt-5-mini", which also has "openai/gpt-5" as a prefix.
	exec := &mockExecutor{response: "Selected target: openai/gpt-5-mini"}
	for i := 0; i < 50; i++ {
		sel := NewDynamicSelector(cfg, providers, exec)
		req := &model.ChatCompletionRequest{
			Messages: []model.ChatMessage{{Role: "user", Content: "Quick question"}},
		}
		gotModel, _ := sel.SelectModel(context.Background(), req)
		if gotModel != "openai/gpt-5-mini" {
			t.Fatalf("Iteration %d: expected 'openai/gpt-5-mini', got %q", i, gotModel)
		}
	}
}
