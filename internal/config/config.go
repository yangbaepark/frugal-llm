package config

import (
	"fmt"
	"os"
	"strings"

	"frugal-llm/internal/adapter"
	"frugal-llm/internal/logger"

	"gopkg.in/yaml.v3"
)

const EnvPrefix = "FRUGAL_LLM_"

// LLMClassifierConfig configures parameters specific to LLM-based prompt classification.
type LLMClassifierConfig struct {
	Provider           string   `yaml:"provider,omitempty"`
	Model              string   `yaml:"model,omitempty"`
	TimeoutMS          int      `yaml:"timeout_ms,omitempty"`
	MaxPromptChars     int      `yaml:"max_prompt_chars,omitempty"`
	Temperature        *float64 `yaml:"temperature,omitempty"`
	MaxTokens          int      `yaml:"max_tokens,omitempty"`
	PromptTemplatePath string   `yaml:"prompt_template_path,omitempty"`
}

// SystemOneClassifierConfig configures parameters specific to System One / Jev / Kev decision engines.
type SystemOneClassifierConfig struct {
	BaseURL             string  `yaml:"base_url,omitempty"`             // e.g. "https://api.typesafe.ai/v1" or "http://localhost:8009/v1"
	Endpoint            string  `yaml:"endpoint,omitempty"`             // Alias for base_url
	APIKey              string  `yaml:"api_key,omitempty"`              // Optional API key / Bearer token
	Model               string  `yaml:"model,omitempty"`                // e.g. "jev-latest", "kev-latest", "kev-4b", "open-jev-9b"
	TimeoutMS           int     `yaml:"timeout_ms,omitempty"`           // Timeout in milliseconds (default: 3000ms)
	MaxPromptChars      int     `yaml:"max_prompt_chars,omitempty"`     // Max chars to extract from prompt (default: 4000)
	ConfidenceThreshold float64 `yaml:"confidence_threshold,omitempty"` // Minimum confidence (0.0 to 1.0) required to accept decision; otherwise fall back
	Instructions        string  `yaml:"instructions,omitempty"`         // Custom instructions for the choice routing question
}

// IsActive checks whether the System One classifier has required credentials/endpoints to be active.
func (cfg SystemOneClassifierConfig) IsActive() bool {
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = strings.TrimSpace(cfg.Endpoint)
	}
	if baseURL == "" {
		return false
	}
	isLocal := strings.Contains(baseURL, "localhost") || strings.Contains(baseURL, "127.0.0.1") || strings.Contains(baseURL, "0.0.0.0")
	if !isLocal && strings.TrimSpace(cfg.APIKey) == "" {
		return false
	}
	return true
}

// ClassifierConfig represents a generic classifier entry embedding common metadata and type-specific configurations.
type ClassifierConfig struct {
	Name string `yaml:"name"` // Generic metadata: "system-one-classifier", "llm-classifier", "regex-classifier"
	Type string `yaml:"type"` // Generic metadata: "system-one", "llm", "regex"

	// Shared / inlined YAML fields
	Provider            string   `yaml:"provider,omitempty"`
	Model               string   `yaml:"model,omitempty"`
	TimeoutMS           int      `yaml:"timeout_ms,omitempty"`
	MaxPromptChars      int      `yaml:"max_prompt_chars,omitempty"`
	Temperature         *float64 `yaml:"temperature,omitempty"`
	MaxTokens           int      `yaml:"max_tokens,omitempty"`
	PromptTemplatePath  string   `yaml:"prompt_template_path,omitempty"`
	BaseURL             string   `yaml:"base_url,omitempty"`
	Endpoint            string   `yaml:"endpoint,omitempty"`
	APIKey              string   `yaml:"api_key,omitempty"`
	ConfidenceThreshold float64  `yaml:"confidence_threshold,omitempty"`
	Instructions        string   `yaml:"instructions,omitempty"`

	// Populated typed sub-configs for router execution
	LLM       LLMClassifierConfig       `yaml:"-"`
	SystemOne SystemOneClassifierConfig `yaml:"-"`
}

// DynamicRoutingConfig holds settings for dynamic provider/model selection and prioritized classifiers pipeline.
type DynamicRoutingConfig struct {
	TriggerMode       string             `yaml:"trigger_mode"` // "always", "alias_only", "alias_or_unprefixed"
	AutoAliases       []string           `yaml:"auto_aliases"`
	SessionTTL        int                `yaml:"session_ttl,omitempty"`         // Sliding TTL for Responses sessions in seconds (default: 7200)
	SessionMaxEntries int                `yaml:"session_max_entries,omitempty"` // Max entries in LRU session cache (default: 10000)
	Classifiers       []ClassifierConfig `yaml:"classifiers"`
}

// ModelInfo defines a supported model under a provider instance with use-case description and cost factor.
type ModelInfo struct {
	Name        string `yaml:"name"`        // Model identifier e.g. "claude-fable-5", "gpt-5.6-sol"
	CostFactor  string `yaml:"cost_factor"` // Relative cost indicator e.g. "$0", "$", "$$", "$$$", "$$$$"
	Description string `yaml:"description"` // Short description of best use-cases & tier
}

// ServerConfig holds server-level configuration settings.
type ServerConfig struct {
	Port                  string `yaml:"port"`
	APIKey                string `yaml:"api_key"`
	LogLevel              string `yaml:"log_level"` // "debug", "info", "warn", "error"
	MaxResponsesBodyBytes int64  `yaml:"max_responses_body_bytes,omitempty"`
}

// ProviderConfig represents configuration for a specific provider instance.
type ProviderConfig struct {
	Name         string                  `yaml:"name"`           // Unique instance identifier e.g. "openai-main", "work-openai", "deepseek"
	Type         string                  `yaml:"type"`           // Protocol type: "openai", "anthropic", "azure", "bedrock", "ollama", "huggingface"
	BaseURL      string                  `yaml:"base_url"`
	APIKey       string                  `yaml:"api_key"`
	TimeoutMS    int                     `yaml:"timeout_ms"`     // Initial HTTP request timeout
	MaxRetries   int                     `yaml:"max_retries"`    // Exponential backoff max retry count
	MaxTimeoutMS int                     `yaml:"max_timeout_ms"` // Cap limit for exponential backoff delay
	Models       []ModelInfo             `yaml:"models"`         // Supported models & use-case descriptions
	Bedrock      *adapter.BedrockOptions `yaml:"bedrock,omitempty"`
}

// RawYAMLConfig matches the YAML file structure.
type RawYAMLConfig struct {
	Server         ServerConfig         `yaml:"server"`
	Providers      []ProviderConfig     `yaml:"providers"`
	DynamicRouting DynamicRoutingConfig `yaml:"dynamic_routing"`
}

// Config is the runtime configuration used by the proxy.
type Config struct {
	Port                  string
	LogLevel              string
	ProxyAPIKey           string
	MaxResponsesBodyBytes int64
	Providers             map[string]ProviderConfig
	DefinedProviders      map[string]bool
	DynamicRouting        DynamicRoutingConfig
}

// LoadConfig attempts to load configuration from YAML file and strictly validates required providers and classifier settings.
func LoadConfig(configPath string) (*Config, error) {
	if configPath == "" {
		configPath = os.Getenv(EnvPrefix + "CONFIG")
	}
	if configPath == "" {
		configPath = "config.yaml"
	}

	cfg, err := loadYAMLConfig(configPath)
	if err != nil {
		return nil, fmt.Errorf("failed to parse configuration file '%s': %w", configPath, err)
	}

	logger.SetLevel(cfg.LogLevel)

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	logger.Infof("Loaded and validated configuration from '%s'", configPath)
	return cfg, nil
}

func loadYAMLConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	// Expand environment variables like ${FRUGAL_LLM_OPENAI_API_KEY} inside YAML file
	expandedData := os.ExpandEnv(string(data))

	var raw RawYAMLConfig
	if err := yaml.Unmarshal([]byte(expandedData), &raw); err != nil {
		return nil, err
	}

	logLevel := strings.ToLower(strings.TrimSpace(raw.Server.LogLevel))
	if logLevel == "" {
		logLevel = "debug"
	}

	maxResponsesBodyBytes := raw.Server.MaxResponsesBodyBytes
	if maxResponsesBodyBytes <= 0 {
		maxResponsesBodyBytes = 32 * 1024 * 1024 // 32MB default
	}

	sessionTTL := raw.DynamicRouting.SessionTTL
	if sessionTTL <= 0 {
		sessionTTL = 7200 // 2 hours default
	}

	sessionMaxEntries := raw.DynamicRouting.SessionMaxEntries
	if sessionMaxEntries <= 0 {
		sessionMaxEntries = 10000 // 10000 entries default
	}

	cfg := &Config{
		Port:                  raw.Server.Port,
		LogLevel:              logLevel,
		ProxyAPIKey:           raw.Server.APIKey,
		MaxResponsesBodyBytes: maxResponsesBodyBytes,
		Providers:             make(map[string]ProviderConfig),
		DefinedProviders:      make(map[string]bool),
		DynamicRouting:        raw.DynamicRouting,
	}
	cfg.DynamicRouting.SessionTTL = sessionTTL
	cfg.DynamicRouting.SessionMaxEntries = sessionMaxEntries

	if cfg.Port == "" {
		cfg.Port = "8080"
	}

	if cfg.DynamicRouting.TriggerMode == "" {
		cfg.DynamicRouting.TriggerMode = "always"
	}
	if len(cfg.DynamicRouting.AutoAliases) == 0 {
		cfg.DynamicRouting.AutoAliases = []string{"auto", "frugal-router"}
	}

	for _, p := range raw.Providers {
		pName := strings.ToLower(strings.TrimSpace(p.Name))
		pType := strings.ToLower(strings.TrimSpace(p.Type))
		if pType == "" {
			pType = "openai"
		}

		baseURL := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
		apiKey := strings.TrimSpace(p.APIKey)

		p.Type = pType
		p.Name = pName
		p.BaseURL = baseURL
		p.APIKey = apiKey

		if p.Type == "bedrock" && p.BaseURL == "" {
			region := adapter.ResolveBedrockRegion(p.Bedrock)
			if region != "" {
				p.BaseURL = fmt.Sprintf("https://bedrock-runtime.%s.amazonaws.com", region)
			}
		}

		cfg.DefinedProviders[pName] = true

		// Check activation via provider adapter implementation
		if !adapter.IsActive(p.Name, p.Type, p.BaseURL, p.APIKey, p.Bedrock) {
			logger.Debugf("Provider instance '%s' skipped (inactive / missing credentials)", pName)
			continue
		}

		cfg.Providers[pName] = p
	}

	var activeClassifiers []ClassifierConfig
	for _, rawCl := range raw.DynamicRouting.Classifiers {
		cl := rawCl
		cl.sync()
		switch strings.ToLower(cl.Type) {
		case "system-one":
			if !cl.SystemOne.IsActive() {
				logger.Debugf("Classifier '%s' skipped (inactive System One / missing credentials)", cl.Name)
				continue
			}
			activeClassifiers = append(activeClassifiers, cl)
		case "llm":
			pName := strings.ToLower(strings.TrimSpace(cl.LLM.Provider))
			if _, active := cfg.Providers[pName]; !active {
				logger.Debugf("Classifier '%s' skipped (inactive provider '%s')", cl.Name, cl.LLM.Provider)
				continue
			}
			activeClassifiers = append(activeClassifiers, cl)
		default:
			activeClassifiers = append(activeClassifiers, cl)
		}
	}
	cfg.DynamicRouting.Classifiers = activeClassifiers

	return cfg, nil
}

func (cl *ClassifierConfig) sync() {
	if cl.Type == "" {
		cl.Type = "llm"
	}
	if cl.Name == "" {
		cl.Name = cl.Type + "-classifier"
	}
	if strings.ToLower(cl.Type) == "system-one" {
		if cl.SystemOne.BaseURL == "" {
			cl.SystemOne.BaseURL = cl.BaseURL
		}
		if cl.SystemOne.BaseURL == "" {
			cl.SystemOne.BaseURL = cl.Endpoint
		}
		if cl.SystemOne.BaseURL == "" {
			cl.SystemOne.BaseURL = cl.SystemOne.Endpoint
		}
		if cl.SystemOne.BaseURL == "" {
			cl.SystemOne.BaseURL = "https://api.typesafe.ai/v1"
		}
		cl.SystemOne.BaseURL = strings.TrimRight(strings.TrimSpace(cl.SystemOne.BaseURL), "/")

		if cl.SystemOne.Model == "" {
			cl.SystemOne.Model = cl.Model
		}
		if cl.SystemOne.Model == "" {
			cl.SystemOne.Model = "jev-latest"
		}
		if cl.SystemOne.TimeoutMS <= 0 {
			cl.SystemOne.TimeoutMS = cl.TimeoutMS
		}
		if cl.SystemOne.TimeoutMS <= 0 {
			cl.SystemOne.TimeoutMS = 3000
		}
		if cl.SystemOne.MaxPromptChars <= 0 {
			cl.SystemOne.MaxPromptChars = cl.MaxPromptChars
		}
		if cl.SystemOne.MaxPromptChars <= 0 {
			cl.SystemOne.MaxPromptChars = 4000
		}
		if cl.SystemOne.ConfidenceThreshold == 0 && cl.ConfidenceThreshold > 0 {
			cl.SystemOne.ConfidenceThreshold = cl.ConfidenceThreshold
		}
		if cl.SystemOne.Instructions == "" {
			cl.SystemOne.Instructions = cl.Instructions
		}
		if cl.SystemOne.Instructions == "" {
			cl.SystemOne.Instructions = "Select the most cost-effective and capable LLM model to fulfill this request."
		}
		if cl.SystemOne.APIKey == "" {
			cl.SystemOne.APIKey = cl.APIKey
		}
	}
	if strings.ToLower(cl.Type) == "llm" {
		if cl.LLM.Provider == "" {
			cl.LLM.Provider = cl.Provider
		}
		if cl.LLM.Model == "" {
			cl.LLM.Model = cl.Model
		}
		if cl.LLM.TimeoutMS <= 0 {
			cl.LLM.TimeoutMS = cl.TimeoutMS
		}
		if cl.LLM.TimeoutMS <= 0 {
			cl.LLM.TimeoutMS = 60000
		}
		if cl.LLM.MaxPromptChars <= 0 {
			cl.LLM.MaxPromptChars = cl.MaxPromptChars
		}
		if cl.LLM.MaxPromptChars <= 0 {
			cl.LLM.MaxPromptChars = 2000
		}
		if cl.LLM.MaxTokens <= 0 {
			cl.LLM.MaxTokens = cl.MaxTokens
		}
		if cl.LLM.MaxTokens <= 0 {
			cl.LLM.MaxTokens = 300
		}
		if cl.LLM.Temperature == nil {
			cl.LLM.Temperature = cl.Temperature
		}
		if cl.LLM.Temperature == nil {
			zeroTemp := 0.0
			cl.LLM.Temperature = &zeroTemp
		}
		if cl.LLM.PromptTemplatePath == "" {
			cl.LLM.PromptTemplatePath = cl.PromptTemplatePath
		}
		if cl.LLM.PromptTemplatePath == "" {
			cl.LLM.PromptTemplatePath = "templates/classifier_prompt.tmpl"
		}
	}
}

// Validate ensures that required provider and LLM classifier configurations exist and are valid.
func (c *Config) Validate() error {
	modelsCount := 0

	for pName, p := range c.Providers {
		if strings.TrimSpace(p.BaseURL) == "" {
			return fmt.Errorf("configuration error: provider '%s' base_url cannot be empty", pName)
		}
		if len(p.Models) == 0 {
			return fmt.Errorf("configuration error: provider '%s' has no models configured under 'models:' list", pName)
		}
		modelsCount += len(p.Models)
	}

	if len(c.Providers) == 0 {
		return fmt.Errorf("configuration error: no active provider instances found in configuration (check API key / local base_url environment variables)")
	}
	if modelsCount == 0 {
		return fmt.Errorf("configuration error: no supported models configured under active providers")
	}

	if len(c.DynamicRouting.Classifiers) == 0 {
		return fmt.Errorf("configuration error: no active classifiers found in dynamic routing pipeline (check classifier API key / provider credentials)")
	}

	for i := range c.DynamicRouting.Classifiers {
		cl := &c.DynamicRouting.Classifiers[i]
		cl.sync()
		if strings.ToLower(cl.Type) == "system-one" {
			baseURL := strings.TrimSpace(cl.SystemOne.BaseURL)
			if baseURL == "" {
				baseURL = strings.TrimSpace(cl.SystemOne.Endpoint)
			}
			if baseURL == "" {
				return fmt.Errorf("configuration error: classifier '%s' requires 'base_url' field", cl.Name)
			}
			if cl.SystemOne.ConfidenceThreshold < 0.0 || cl.SystemOne.ConfidenceThreshold > 1.0 {
				return fmt.Errorf("configuration error: classifier '%s' confidence_threshold must be between 0.0 and 1.0", cl.Name)
			}
			if !cl.SystemOne.IsActive() {
				return fmt.Errorf("configuration error: System One classifier '%s' is inactive (missing API key or endpoint)", cl.Name)
			}
		}
		if strings.ToLower(cl.Type) == "llm" {
			if strings.TrimSpace(cl.LLM.Provider) == "" {
				return fmt.Errorf("configuration error: classifier '%s' requires 'provider' field", cl.Name)
			}
			if strings.TrimSpace(cl.LLM.Model) == "" {
				return fmt.Errorf("configuration error: classifier '%s' requires 'model' field", cl.Name)
			}
			pName := strings.ToLower(strings.TrimSpace(cl.LLM.Provider))
			if c.DefinedProviders != nil && !c.DefinedProviders[pName] {
				return fmt.Errorf("configuration error: classifier provider '%s' is not defined in providers list", cl.LLM.Provider)
			}
			pConfig, active := c.Providers[pName]
			if !active {
				return fmt.Errorf("configuration error: classifier '%s' references inactive provider '%s' (missing credentials or endpoint)", cl.Name, cl.LLM.Provider)
			}
			modelFound := false
			for _, m := range pConfig.Models {
				if strings.EqualFold(m.Name, cl.LLM.Model) {
					modelFound = true
					break
				}
			}
			if !modelFound {
				return fmt.Errorf("configuration error: classifier '%s' model '%s' is not listed under provider '%s' models", cl.Name, cl.LLM.Model, cl.LLM.Provider)
			}
		}
	}

	return nil
}
