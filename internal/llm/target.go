package llm

import (
	"errors"
	"slices"
	"sort"
	"strings"

	"github.com/ailelix/AgenTavern/internal/model"
)

// Pricing stores per-million-token USD prices copied from the model catalog.
type Pricing struct {
	Input      *float64 `json:"input"`
	Output     *float64 `json:"output"`
	Reasoning  *float64 `json:"reasoning"`
	CacheRead  *float64 `json:"cache_read"`
	CacheWrite *float64 `json:"cache_write"`
}

// Target is the resolved, database-free LLM invocation target passed to Run and Stream.
type Target struct {
	Source          string
	BaseURL         string
	Config          model.ProviderConfig
	Secrets         model.ProviderSecrets
	Model           string
	Temperature     *float64
	TopP            *float64
	MaxOutputTokens *int
	ReasoningEffort string
	ServiceTier     string
	Dialect         string // "" | "deepseek" (for custom_openai_chat relays)
	Pricing         *Pricing
}

// SecretValues returns all non-empty secret strings on t for error redaction.
func (t *Target) SecretValues() []string {
	if t == nil {
		return nil
	}
	return t.Secrets.Values()
}

// SendsThoughtSignature reports whether requests to t serialize persisted thought_signature
// fields on tool calls. In goai v0.11.0, only native Google/Gemini paths send thoughtSignature;
// OpenRouter and other OpenAI-compatible/Anthropic paths omit it.
func SendsThoughtSignature(t *Target) bool {
	if t == nil {
		return false
	}
	switch t.Source {
	case model.SourceCustomGemini:
		return true
	case model.SourceVertex:
		lower := strings.ToLower(strings.TrimSpace(t.Model))
		return strings.HasPrefix(lower, "gemini") || strings.HasPrefix(lower, "google/gemini")
	default:
		return false
	}
}

// SanitizeString replaces every non-empty secret in secrets with "[REDACTED]" in msg.
func SanitizeString(msg string, secrets ...string) string {
	if msg == "" || len(secrets) == 0 {
		return msg
	}
	filtered := make([]string, 0, len(secrets))
	for _, s := range secrets {
		if s != "" {
			filtered = append(filtered, s)
		}
	}
	if len(filtered) == 0 {
		return msg
	}
	// Redact longer secrets first so composite secrets (e.g. ServiceAccountJSON)
	// are replaced cleanly before any embedded substring (e.g. private_key).
	sort.SliceStable(filtered, func(i, j int) bool {
		return len(filtered[i]) > len(filtered[j])
	})
	for _, s := range filtered {
		if strings.Contains(msg, s) {
			msg = strings.ReplaceAll(msg, s, "[REDACTED]")
		}
	}
	return msg
}

// SanitizeError returns err with any secret values replaced by "[REDACTED]".
func SanitizeError(err error, secrets ...string) error {
	if err == nil || len(secrets) == 0 {
		return err
	}
	orig := err.Error()
	redacted := SanitizeString(orig, secrets...)
	if redacted == orig {
		return err
	}
	return errors.New(redacted)
}

// Resolve builds a Target from a Provider, ModelProfile, and optional CatalogModel.
func Resolve(p *model.Provider, prof *model.ModelProfile, cm *model.CatalogModel) *Target {
	if p == nil || prof == nil {
		return nil
	}
	t := &Target{
		Source:          p.Source,
		BaseURL:         p.BaseURL,
		Config:          p.Config,
		Secrets:         p.Secrets,
		Model:           prof.ModelID,
		Temperature:     copyFloatPtr(prof.Temperature),
		TopP:            copyFloatPtr(prof.TopP),
		MaxOutputTokens: copyIntPtr(prof.MaxOutputTokens),
		ReasoningEffort: prof.ReasoningEffort,
		ServiceTier:     prof.ServiceTier,
	}
	if cm == nil {
		return t
	}
	if cm.InterleavedField == "reasoning_content" && p.Source == model.SourceCustomOpenAIChat {
		t.Dialect = "deepseek"
	}
	if !cm.Temperature {
		t.Temperature = nil
	}
	if cm.Output > 0 && t.MaxOutputTokens != nil && *t.MaxOutputTokens > cm.Output {
		capped := cm.Output
		t.MaxOutputTokens = &capped
	}
	// A catalog without reasoning options says nothing either way, so a manual choice stands.
	if t.ReasoningEffort != "" && len(cm.ReasoningOptions) > 0 && !slices.Contains(cm.ReasoningOptions, t.ReasoningEffort) {
		t.ReasoningEffort = ""
	}
	if cm.CostInput != nil || cm.CostOutput != nil || cm.CostReasoning != nil || cm.CostCacheRead != nil || cm.CostCacheWrite != nil {
		t.Pricing = &Pricing{
			Input:      copyFloatPtr(cm.CostInput),
			Output:     copyFloatPtr(cm.CostOutput),
			Reasoning:  copyFloatPtr(cm.CostReasoning),
			CacheRead:  copyFloatPtr(cm.CostCacheRead),
			CacheWrite: copyFloatPtr(cm.CostCacheWrite),
		}
	}
	return t
}

// ResolveModel is Resolve with the user's per-model overrides (pm, may be nil) applied over the
// catalog entry (cm, may be nil). Without a catalog entry only the output cap and prices
// are taken from pm, so capability checks (temperature, reasoning effort) stay permissive.
func ResolveModel(p *model.Provider, prof *model.ModelProfile, cm *model.CatalogModel, pm *model.ProviderModel) *Target {
	if p == nil || prof == nil {
		return nil
	}
	if cm != nil {
		return Resolve(p, prof, pm.Effective(cm, prof.ModelID))
	}
	t := Resolve(p, prof, nil)
	if pm == nil {
		return t
	}
	eff := pm.Effective(nil, prof.ModelID)
	if eff.Output > 0 && t.MaxOutputTokens != nil && *t.MaxOutputTokens > eff.Output {
		capped := eff.Output
		t.MaxOutputTokens = &capped
	}
	if eff.CostInput != nil || eff.CostOutput != nil || eff.CostCacheRead != nil || eff.CostCacheWrite != nil {
		t.Pricing = &Pricing{
			Input:      copyFloatPtr(eff.CostInput),
			Output:     copyFloatPtr(eff.CostOutput),
			CacheRead:  copyFloatPtr(eff.CostCacheRead),
			CacheWrite: copyFloatPtr(eff.CostCacheWrite),
		}
	}
	return t
}

func copyFloatPtr(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func copyIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}
