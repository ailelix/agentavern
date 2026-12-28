package agent

import (
	"encoding/json"
	"maps"
	"sort"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/tokens"
)

// ContextBreakdown captures the per-category input token allocation for a turn's final draft request.
type ContextBreakdown struct {
	PromptTokens          int64            `json:"prompt_tokens"`
	EstimatedPromptTokens int64            `json:"estimated_prompt_tokens,omitempty"`
	Exact                 bool             `json:"exact"`
	Categories            map[string]int64 `json:"categories"`
	Requests              int              `json:"requests"`
	ReviewUsage           model.TokenUsage `json:"review_usage"`
}

// allocate distributes total tokens across prompt.SectionKeys proportionally to units
// using the largest-remainder method so that the resulting values sum exactly to total.
func allocate(units prompt.Sections, total int64) map[string]int64 {
	out := make(map[string]int64, len(prompt.SectionKeys))
	for _, k := range prompt.SectionKeys {
		out[k] = 0
	}

	var unitSum int64
	for _, k := range prompt.SectionKeys {
		if u := units[k]; u > 0 {
			unitSum += int64(u)
		}
	}
	if unitSum <= 0 || total <= 0 {
		return out
	}

	type remainder struct {
		key   string
		rem   int64
		order int
	}
	rems := make([]remainder, 0, len(prompt.SectionKeys))
	var allocated int64
	for idx, k := range prompt.SectionKeys {
		u := int64(units[k])
		if u <= 0 {
			continue
		}
		num := u * total
		floor := num / unitSum
		out[k] = floor
		allocated += floor
		rems = append(rems, remainder{key: k, rem: num % unitSum, order: idx})
	}

	leftover := total - allocated
	sort.Slice(rems, func(i, j int) bool {
		if rems[i].rem != rems[j].rem {
			return rems[i].rem > rems[j].rem
		}
		return rems[i].order < rems[j].order
	})
	for i := 0; i < int(leftover) && i < len(rems); i++ {
		out[rems[i].key]++
	}
	return out
}

func estimateToolsUnits(mainTools []llm.Tool, loopTranscript []llm.Message) int {
	total := 0
	for _, t := range mainTools {
		total += tokens.Estimate(t.Name + t.Description + string(t.Schema))
	}
	for _, m := range loopTranscript {
		for _, p := range m.Parts {
			if p.Text != "" {
				total += tokens.Estimate(p.Text)
			}
			if p.ToolCall != nil {
				total += tokens.Estimate(p.ToolCall.Name + string(p.ToolCall.Input))
			}
			if p.ToolResult != nil {
				total += tokens.Estimate(p.ToolResult.Output)
			}
		}
	}
	return total
}

func buildContextBreakdownJSON(
	sections prompt.Sections,
	mainTools []llm.Tool,
	loopTranscript []llm.Message,
	draftUsage model.TokenUsage,
	stepSummaries []stepSummary,
	reviewUsage model.TokenUsage,
) model.LongText {
	units := make(prompt.Sections, len(prompt.SectionKeys))
	if sections != nil {
		maps.Copy(units, sections)
	}
	if toolsUnits := estimateToolsUnits(mainTools, loopTranscript); toolsUnits > 0 {
		units["tools"] += toolsUnits
	}

	total := draftUsage.Input + draftUsage.CacheRead + draftUsage.CacheWrite
	exact := true
	if total <= 0 {
		exact = false
		for _, k := range prompt.SectionKeys {
			if u := units[k]; u > 0 {
				total += int64(u)
			}
		}
	}

	requests := 0
	for _, s := range stepSummaries {
		if !s.Pseudo {
			requests++
		}
	}

	var estimatedFirst int64
	for _, k := range prompt.SectionKeys {
		if u := sections[k]; u > 0 {
			estimatedFirst += int64(u)
		}
	}
	for _, t := range mainTools {
		estimatedFirst += int64(tokens.Estimate(t.Name + t.Description + string(t.Schema)))
	}

	bd := ContextBreakdown{
		PromptTokens:          total,
		EstimatedPromptTokens: estimatedFirst,
		Exact:                 exact,
		Categories:            allocate(units, total),
		Requests:              requests,
		ReviewUsage:           reviewUsage,
	}
	b, err := json.Marshal(bd)
	if err != nil {
		return ""
	}
	return model.LongText(b)
}
