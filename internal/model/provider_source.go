package model

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Canonical ProviderSource values.
const (
	SourceCustomOpenAIChat      = "custom_openai_chat"
	SourceCustomOpenAIResponses = "custom_openai_responses"
	SourceCustomAnthropic       = "custom_anthropic"
	SourceCustomGemini          = "custom_gemini"
	SourceBedrock               = "bedrock"
	SourceAzure                 = "azure"
	SourceVertex                = "vertex"
	SourceMistral               = "mistral"
	SourceXAI                   = "xai"
	SourceDeepSeek              = "deepseek"
	SourceMiniMax               = "minimax"
	SourceCohere                = "cohere"
	SourceGroq                  = "groq"
	SourcePerplexity            = "perplexity"
	SourceOpenRouter            = "openrouter"
	SourceCloudflare            = "cloudflare"
)

// ProviderConfig holds non-secret provider-specific configuration.
type ProviderConfig struct {
	// MiniMax: "intl" (default) | "cn"
	Station string `json:"station,omitempty"`
	// AWS Bedrock: region (default "us-east-1"), auth_mode ("iam" default | "bearer"), access_key_id
	Region      string `json:"region,omitempty"`
	AuthMode    string `json:"auth_mode,omitempty"`
	AccessKeyID string `json:"access_key_id,omitempty"`
	// Azure: legacy deployment-based URL mode + api_version (default "2025-03-01-preview")
	DeploymentURLs bool   `json:"deployment_urls,omitempty"`
	APIVersion     string `json:"api_version,omitempty"`
	// Vertex AI: project, location (default "us-central1"); uses AuthMode ("service_account" default | "adc")
	Project  string `json:"project,omitempty"`
	Location string `json:"location,omitempty"`
	// Cloudflare Workers AI
	AccountID string `json:"account_id,omitempty"`
}

// ProviderSecrets holds sensitive credential fields for a Provider.
type ProviderSecrets struct {
	APIKey             string `json:"api_key,omitempty"`
	SecretAccessKey    string `json:"secret_access_key,omitempty"`
	SessionToken       string `json:"session_token,omitempty"`
	BearerToken        string `json:"bearer_token,omitempty"`
	ServiceAccountJSON string `json:"service_account_json,omitempty"`
}

// Values returns all non-empty secret strings (deduplicated) for error redaction.
func (s ProviderSecrets) Values() []string {
	out := make([]string, 0, 7)
	seen := make(map[string]struct{}, 7)
	add := func(v string) {
		if v == "" {
			return
		}
		if _, ok := seen[v]; ok {
			return
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}

	add(s.APIKey)
	add(s.SecretAccessKey)
	add(s.SessionToken)
	add(s.BearerToken)

	if trimmed := strings.TrimSpace(s.ServiceAccountJSON); trimmed != "" {
		add(trimmed)
		var sa struct {
			PrivateKey   string `json:"private_key"`
			PrivateKeyID string `json:"private_key_id"`
		}
		if err := json.Unmarshal([]byte(trimmed), &sa); err == nil {
			add(sa.PrivateKey)
			add(sa.PrivateKeyID)
		}
	}
	return out
}

// SecretFields returns a non-nil slice of configured JSON field names in deterministic order.
func (s ProviderSecrets) SecretFields() []string {
	fields := []string{}
	if s.APIKey != "" {
		fields = append(fields, "api_key")
	}
	if s.SecretAccessKey != "" {
		fields = append(fields, "secret_access_key")
	}
	if s.SessionToken != "" {
		fields = append(fields, "session_token")
	}
	if s.BearerToken != "" {
		fields = append(fields, "bearer_token")
	}
	if s.ServiceAccountJSON != "" {
		fields = append(fields, "service_account_json")
	}
	return fields
}

// HasAny reports whether any secret field is non-empty.
func (s ProviderSecrets) HasAny() bool {
	return s.APIKey != "" ||
		s.SecretAccessKey != "" ||
		s.SessionToken != "" ||
		s.BearerToken != "" ||
		s.ServiceAccountJSON != ""
}

// IsZero reports whether all secret fields are empty.
func (s ProviderSecrets) IsZero() bool {
	return !s.HasAny()
}

// IsValidProviderSource reports whether source is one of the 16 canonical ProviderSource values.
func IsValidProviderSource(source string) bool {
	switch source {
	case SourceCustomOpenAIChat,
		SourceCustomOpenAIResponses,
		SourceCustomAnthropic,
		SourceCustomGemini,
		SourceBedrock,
		SourceAzure,
		SourceVertex,
		SourceMistral,
		SourceXAI,
		SourceDeepSeek,
		SourceMiniMax,
		SourceCohere,
		SourceGroq,
		SourcePerplexity,
		SourceOpenRouter,
		SourceCloudflare:
		return true
	default:
		return false
	}
}

// IsCustomProviderSource reports whether source is one of the 4 custom_* sources.
func IsCustomProviderSource(source string) bool {
	switch source {
	case SourceCustomOpenAIChat,
		SourceCustomOpenAIResponses,
		SourceCustomAnthropic,
		SourceCustomGemini:
		return true
	default:
		return false
	}
}

// SourceAllowsBaseURL reports whether source permits user-specified base URLs.
func SourceAllowsBaseURL(source string) bool {
	if IsCustomProviderSource(source) {
		return true
	}
	switch source {
	case SourceBedrock, SourceAzure, SourceVertex, SourceCloudflare:
		return true
	default:
		return false
	}
}

// SourceRequiresBaseURL reports whether source requires a non-empty base URL.
func SourceRequiresBaseURL(source string) bool {
	return IsCustomProviderSource(source) || source == SourceAzure
}

// SourceSupportsRemoteModels reports whether source supports fetching a remote model list.
func SourceSupportsRemoteModels(source string) bool {
	if IsCustomProviderSource(source) {
		return true
	}
	switch source {
	case SourceMistral,
		SourceXAI,
		SourceDeepSeek,
		SourceCohere,
		SourceGroq,
		SourceOpenRouter:
		return true
	default:
		return false
	}
}

// DefaultBaseURLForSource returns the default base URL for source and cfg, or "" if none applies.
func DefaultBaseURLForSource(source string, cfg ProviderConfig) string {
	switch source {
	case SourceCustomOpenAIChat, SourceCustomOpenAIResponses:
		return "https://api.openai.com/v1"
	case SourceCustomAnthropic:
		return "https://api.anthropic.com"
	case SourceCustomGemini:
		return "https://generativelanguage.googleapis.com"
	case SourceMistral:
		return "https://api.mistral.ai/v1"
	case SourceXAI:
		return "https://api.x.ai/v1"
	case SourceDeepSeek:
		return "https://api.deepseek.com"
	case SourceMiniMax:
		if NormalizeMiniMaxStation(cfg.Station) == "cn" {
			return "https://api.minimaxi.com/anthropic"
		}
		return "https://api.minimax.io/anthropic"
	case SourceCohere:
		return "https://api.cohere.com/v2"
	case SourceGroq:
		return "https://api.groq.com/openai/v1"
	case SourcePerplexity:
		return "https://api.perplexity.ai"
	case SourceOpenRouter:
		return "https://openrouter.ai/api/v1"
	default:
		return ""
	}
}

// LegacyTypeToSource maps a v1 Provider.Type to its canonical v2 ProviderSource and default BaseURL.
func LegacyTypeToSource(oldType string) (source string, defaultBaseURL string) {
	switch strings.TrimSpace(oldType) {
	case "openai_chat":
		source = SourceCustomOpenAIChat
	case "openai_responses":
		source = SourceCustomOpenAIResponses
	case "anthropic":
		source = SourceCustomAnthropic
	case "gemini":
		source = SourceCustomGemini
	default:
		source = SourceCustomOpenAIChat
	}
	return source, DefaultBaseURLForSource(source, ProviderConfig{})
}

// CatalogProviderID maps a canonical source + config to the corresponding models.dev provider ID.
func CatalogProviderID(source string, cfg ProviderConfig) string {
	switch source {
	case SourceBedrock:
		return "amazon-bedrock"
	case SourceAzure:
		return "azure"
	case SourceVertex:
		return "google-vertex"
	case SourceMistral:
		return "mistral"
	case SourceXAI:
		return "xai"
	case SourceDeepSeek:
		return "deepseek"
	case SourceMiniMax:
		if NormalizeMiniMaxStation(cfg.Station) == "cn" {
			return "minimax-cn"
		}
		return "minimax"
	case SourceCohere:
		return "cohere"
	case SourceGroq:
		return "groq"
	case SourcePerplexity:
		return "perplexity"
	case SourceOpenRouter:
		return "openrouter"
	case SourceCloudflare:
		return "cloudflare-workers-ai"
	default:
		return ""
	}
}

// CatalogProviderID returns the models.dev provider ID for this provider, or "" for custom sources.
func (p *Provider) CatalogProviderID() string {
	if p == nil {
		return ""
	}
	return CatalogProviderID(p.Source, p.Config)
}

// NormalizeMiniMaxStation normalizes MiniMax station to "cn" or "intl" (default).
func NormalizeMiniMaxStation(s string) string {
	if strings.ToLower(strings.TrimSpace(s)) == "cn" {
		return "cn"
	}
	return "intl"
}

// NormalizeBedrockAuthMode normalizes AWS Bedrock auth_mode to "bearer" or "iam" (default).
func NormalizeBedrockAuthMode(s string) string {
	if strings.ToLower(strings.TrimSpace(s)) == "bearer" {
		return "bearer"
	}
	return "iam"
}

// NormalizeVertexAuthMode normalizes Vertex AI auth_mode to "adc" or "service_account" (default).
func NormalizeVertexAuthMode(s string) string {
	if strings.ToLower(strings.TrimSpace(s)) == "adc" {
		return "adc"
	}
	return "service_account"
}

// These identifiers are interpolated into upstream hostnames, so they are restricted to
// characters that cannot redirect the request to another host (mirrors goai's own guards).
var (
	awsRegionRE     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	gcpIdentifierRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.:_-]{0,127}$`)
)

// ValidAWSRegion reports whether s is safe to use as an AWS region in a hostname.
func ValidAWSRegion(s string) bool {
	return awsRegionRE.MatchString(s)
}

// ValidGCPIdentifier reports whether s is safe to use as a GCP project or location in a URL.
func ValidGCPIdentifier(s string) bool {
	return gcpIdentifierRE.MatchString(s) && !strings.Contains(s, "..")
}

// ClearableSecretFields lists the secret fields that are optional for source/cfg and may
// therefore be cleared on their own: the api_key of custom relays (keyless endpoints) and
// the session_token of Bedrock IAM. Required credentials are only replaced, never cleared.
func ClearableSecretFields(source string, cfg ProviderConfig) []string {
	switch {
	case IsCustomProviderSource(source):
		return []string{"api_key"}
	case source == SourceBedrock && NormalizeBedrockAuthMode(cfg.AuthMode) == "iam":
		return []string{"session_token"}
	default:
		return nil
	}
}

// Clear empties the secret field with the given JSON name; unknown names are ignored.
func (s *ProviderSecrets) Clear(field string) {
	switch field {
	case "api_key":
		s.APIKey = ""
	case "secret_access_key":
		s.SecretAccessKey = ""
	case "session_token":
		s.SessionToken = ""
	case "bearer_token":
		s.BearerToken = ""
	case "service_account_json":
		s.ServiceAccountJSON = ""
	}
}

// Has reports whether the secret field with the given JSON name is non-empty.
func (s ProviderSecrets) Has(field string) bool {
	c := s
	c.Clear(field)
	return c != s
}
