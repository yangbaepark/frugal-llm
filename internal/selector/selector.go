package selector

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"text/template"
	"time"

	"frugal-llm/internal/config"
	"frugal-llm/internal/logger"
	"frugal-llm/internal/model"
)

// ClassificationExecutor defines the interface for running classification LLM prompts.
type ClassificationExecutor interface {
	ExecuteInternal(ctx context.Context, modelName string, prompt string, temperature *float64, maxTokens int) (string, error)
}

const defaultClassifierPromptTmpl = `You are an AI routing classifier. DO NOT answer the user's prompt.
Your ONLY task is to analyze the user's prompt and select the EXACT candidate provider and model (formatted as "provider/model") that is most cost-efficient and capable for the prompt's subject matter and complexity.

AVAILABLE PROVIDERS & MODELS:
{{range $p := .Providers}}Provider: "{{$p.Name}}" (Type: {{$p.Type}})
{{range $m := $p.Models}}  - Target: "{{$p.Name}}/{{$m.Name}}"
    Cost Factor: {{if $m.CostFactor}}{{$m.CostFactor}}{{else}}$${{end}}
    Description: {{$m.Description}}
{{end}}
{{end}}
CRITICAL INSTRUCTIONS:
1. Do NOT attempt to answer, solve, or fulfill the user's prompt.
2. Select the most cost-efficient provider/model target that satisfies the prompt's complexity requirements. Do NOT select a high-cost tier unless the prompt genuinely requires high-precision reasoning or domain expertise.
3. Respond ONLY with the exact Target identifier string (e.g. "provider/model").
4. Do NOT include any markdown formatting, quotes, explanation, or punctuation.

USER PROMPT TO CLASSIFY:
"""
{{.UserPrompt}}
"""`

// ProviderGroup represents a provider instance and its supported models for template rendering.
type ProviderGroup struct {
	Name   string
	Type   string
	Models []config.ModelInfo
}

// PromptData is the data structure passed to the Go prompt template.
type PromptData struct {
	Providers  []ProviderGroup
	UserPrompt string
}

// DynamicSelector manages LLM-based and System One classification for model selection.
type DynamicSelector struct {
	cfg             config.DynamicRoutingConfig
	providers       []ProviderGroup
	targetsMap      map[string]string // maps lower-case target strings to canonical "provider/model"
	targetKeys      []string          // lower-case target keys sorted by descending length for deterministic partial matching
	aliasesMap      map[string]bool
	activeProviders map[string]bool
	executor        ClassificationExecutor
	promptTmpl      *template.Template
	httpClient      *http.Client
	sessionStore    *SessionStore
}

// NewDynamicSelector initializes dynamic routing rules and builds candidate provider model pools.
func NewDynamicSelector(cfg config.DynamicRoutingConfig, providerConfigs map[string]config.ProviderConfig, exec ClassificationExecutor) *DynamicSelector {
	aliasesMap := make(map[string]bool)
	for _, alias := range cfg.AutoAliases {
		aliasesMap[strings.ToLower(alias)] = true
	}

	activeProviders := make(map[string]bool)
	var providerGroups []ProviderGroup
	targetsMap := make(map[string]string)
	var targetKeys []string

	var providerNames []string
	for pName := range providerConfigs {
		providerNames = append(providerNames, pName)
	}
	sort.Strings(providerNames)

	for _, pName := range providerNames {
		pConfig := providerConfigs[pName]
		activeProviders[strings.ToLower(pName)] = true
		if len(pConfig.Models) > 0 {
			group := ProviderGroup{
				Name:   pName,
				Type:   pConfig.Type,
				Models: pConfig.Models,
			}
			providerGroups = append(providerGroups, group)
			for _, m := range pConfig.Models {
				canonical := FormatTargetModel(pName, m.Name)
				lowerKey := strings.ToLower(canonical)
				if _, exists := targetsMap[lowerKey]; !exists {
					targetKeys = append(targetKeys, lowerKey)
				}
				targetsMap[lowerKey] = canonical
			}
		}
	}

	sort.Slice(targetKeys, func(i, j int) bool {
		if len(targetKeys[i]) != len(targetKeys[j]) {
			return len(targetKeys[i]) > len(targetKeys[j])
		}
		return targetKeys[i] < targetKeys[j]
	})

	var tmpl *template.Template
	tmplPath := ""
	for _, c := range cfg.Classifiers {
		if strings.ToLower(c.Type) == "llm" && c.LLM.PromptTemplatePath != "" {
			tmplPath = c.LLM.PromptTemplatePath
			break
		}
	}

	if tmplPath != "" {
		if _, err := os.Stat(tmplPath); err == nil {
			t, err := template.ParseFiles(tmplPath)
			if err == nil {
				tmpl = t
				logger.Infof("Loaded classifier prompt template from '%s'", tmplPath)
			} else {
				logger.Warnf("Failed to parse template at '%s': %v. Falling back to built-in template.", tmplPath, err)
			}
		}
	}

	if tmpl == nil {
		t, err := template.New("default_classifier").Parse(defaultClassifierPromptTmpl)
		if err != nil {
			log.Fatalf("Fatal error parsing default classifier prompt template: %v", err)
		}
		tmpl = t
	}

	ttl := time.Duration(cfg.SessionTTL) * time.Second
	if ttl <= 0 {
		ttl = 2 * time.Hour
	}
	maxEntries := cfg.SessionMaxEntries
	if maxEntries <= 0 {
		maxEntries = 10000
	}

	return &DynamicSelector{
		cfg:             cfg,
		providers:       providerGroups,
		targetsMap:      targetsMap,
		targetKeys:      targetKeys,
		aliasesMap:      aliasesMap,
		activeProviders: activeProviders,
		executor:        exec,
		promptTmpl:      tmpl,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
		sessionStore: NewSessionStore(ttl, maxEntries),
	}
}

// IsAutoAlias returns true if modelName is an explicitly configured auto alias.
func (s *DynamicSelector) IsAutoAlias(modelName string) bool {
	return s.aliasesMap[strings.ToLower(strings.TrimSpace(modelName))]
}

// ShouldSelect returns true if dynamic routing should be applied to the requested model.
func (s *DynamicSelector) ShouldSelect(modelName string) bool {
	lower := strings.ToLower(modelName)
	if s.aliasesMap[lower] {
		return true
	}

	switch strings.ToLower(s.cfg.TriggerMode) {
	case "alias_only":
		return s.aliasesMap[lower]
	case "alias_or_unprefixed":
		return !strings.Contains(modelName, "/")
	case "always":
		fallthrough
	default:
		return true
	}
}

// SelectModel evaluates the prompt through the prioritized classifiers pipeline.
func (s *DynamicSelector) SelectModel(ctx context.Context, req *model.ChatCompletionRequest) (string, string) {
	segs := ChatMessagesToSegments(req.Messages)
	return s.SelectModelFromSegments(ctx, segs)
}

// SelectModelFromSegments evaluates segments through the prioritized classifiers pipeline.
func (s *DynamicSelector) SelectModelFromSegments(ctx context.Context, segs []Segment) (string, string) {
	if len(s.cfg.Classifiers) == 0 {
		return "", "no active classifiers configured in dynamic routing pipeline"
	}

	for _, c := range s.cfg.Classifiers {
		switch strings.ToLower(c.Type) {
		case "system-one":
			if !c.SystemOne.IsActive() {
				logger.Debugf("[Classifier] Skipping System One classifier '%s' (inactive: missing API key for remote endpoint '%s')", c.Name, c.SystemOne.BaseURL)
				continue
			}
			prompt := BuildClassificationPrompt(segs, c.SystemOne.MaxPromptChars)
			if prompt == "" {
				continue
			}
			targetModel, err := s.classifyWithSystemOne(ctx, c.SystemOne, prompt)
			if err == nil && targetModel != "" {
				return targetModel, fmt.Sprintf("System One Classifier: %s", targetModel)
			}
			logger.Warnf("System One classification via classifier '%s' failed or below confidence threshold (%v). Trying next pipeline option...", c.Name, err)

		case "llm":
			pName := strings.ToLower(strings.TrimSpace(c.LLM.Provider))
			if s.activeProviders != nil && !s.activeProviders[pName] {
				logger.Debugf("[Classifier] Skipping LLM classifier '%s' (inactive provider '%s')", c.Name, c.LLM.Provider)
				continue
			}
			prompt := BuildClassificationPrompt(segs, c.LLM.MaxPromptChars)
			if prompt == "" {
				continue
			}
			if s.executor != nil {
				targetModel, err := s.classifyWithLLM(ctx, c.LLM, prompt)
				if err == nil && targetModel != "" {
					return targetModel, fmt.Sprintf("LLM Classifier: %s", targetModel)
				}
				logger.Warnf("LLM classification via classifier '%s' failed or timed out (%v). Trying next pipeline option...", c.Name, err)
			}
		}
	}

	// Fail fast when all classifiers are exhausted
	return "", "all classifiers failed or timed out"
}

func (s *DynamicSelector) classifyWithLLM(ctx context.Context, cfg config.LLMClassifierConfig, prompt string) (string, error) {
	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 3 * time.Second
	}

	classCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Render prompt template
	data := PromptData{
		Providers:  s.providers,
		UserPrompt: prompt,
	}

	var buf bytes.Buffer
	if err := s.promptTmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("failed to render classifier prompt template: %w", err)
	}

	classifierModel := FormatTargetModel(cfg.Provider, cfg.Model)
	logger.Debugf("[Classifier] Requesting prompt classification via '%s' (Extracted prompt: %d chars, Rendered template: %d bytes)...", classifierModel, len(prompt), buf.Len())

	rawResp, err := s.executor.ExecuteInternal(classCtx, classifierModel, buf.String(), cfg.Temperature, cfg.MaxTokens)
	if err != nil {
		logger.Warnf("[Classifier] LLM classification request failed: %v", err)
		return "", err
	}

	logger.Debugf("[Classifier] Raw classifier response: '%s'", rawResp)

	cleaned := strings.TrimSpace(strings.ToLower(rawResp))
	// Clean punctuation if model returned quotes or trailing periods
	cleaned = strings.Trim(cleaned, "\"`'.,\n\r")

	// Exact target match
	if target, ok := s.targetsMap[cleaned]; ok {
		logger.Debugf("[Classifier] Successfully matched target: '%s'", target)
		return target, nil
	}

	// Partial target match (longest key first for deterministic prefix disambiguation)
	for _, targetKey := range s.targetKeys {
		if strings.Contains(cleaned, targetKey) {
			canonicalTarget := s.targetsMap[targetKey]
			logger.Debugf("[Classifier] Partial matched target: '%s'", canonicalTarget)
			return canonicalTarget, nil
		}
	}

	logger.Warnf("[Classifier] Unrecognized classifier output: '%s'", rawResp)
	return "", fmt.Errorf("unrecognized classifier output: '%s'", rawResp)
}

// FormatTargetModel formats the provider instance and model into a canonical "provider/model" string.
func FormatTargetModel(provider, modelName string) string {
	return strings.TrimSpace(provider) + "/" + strings.TrimSpace(modelName)
}


