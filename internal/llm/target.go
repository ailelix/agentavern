package llm

import (
	"slices"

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
	Type            string // openai_chat | openai_responses | anthropic | gemini
	BaseURL         string
	APIKey          string
	Model           string
	Temperature     *float64
	TopP            *float64
	MaxOutputTokens *int
	ReasoningEffort string
	Dialect         string // "" | "deepseek"
	Pricing         *Pricing
}

// Resolve builds a Target from a Provider, ModelProfile, and optional CatalogModel.
func Resolve(p *model.Provider, prof *model.ModelProfile, cm *model.CatalogModel) *Target {
	if p == nil || prof == nil {
		return nil
	}
	t := &Target{
		Type:            p.Type,
		BaseURL:         p.BaseURL,
		APIKey:          p.APIKey,
		Model:           prof.ModelID,
		Temperature:     copyFloatPtr(prof.Temperature),
		TopP:            copyFloatPtr(prof.TopP),
		MaxOutputTokens: copyIntPtr(prof.MaxOutputTokens),
		ReasoningEffort: prof.ReasoningEffort,
	}
	if cm == nil {
		return t
	}
	if cm.InterleavedField == "reasoning_content" && p.Type == "openai_chat" {
		t.Dialect = "deepseek"
	}
	if !cm.Temperature {
		t.Temperature = nil
	}
	if cm.Output > 0 && t.MaxOutputTokens != nil && *t.MaxOutputTokens > cm.Output {
		capped := cm.Output
		t.MaxOutputTokens = &capped
	}
	if t.ReasoningEffort != "" && !slices.Contains(cm.ReasoningOptions, t.ReasoningEffort) {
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
