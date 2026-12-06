package agent

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
)

const maxKeywordHits = 5

// ScanKeywords scans the latest user message and its immediately preceding assistant message
// against enabled, non-constant, search-zone lore entries without EJS rendering.
func ScanKeywords(branch []model.Message, lore []model.LoreEntry) *llm.ToolStep {
	return ScanKeywordsWithRender(branch, lore, nil)
}

// ScanKeywordsWithRender scans the latest user message and its immediately preceding assistant message
// against enabled, non-constant, search-zone lore entries, skipping entries already loaded
// in Branch via ToolEvents, and rendering EJS templates when render is provided.
func ScanKeywordsWithRender(branch []model.Message, lore []model.LoreEntry, render func(string) (string, error)) *llm.ToolStep {
	return ScanKeywordsWithMacros(branch, lore, prompt.StaticMacros{}, render)
}

// ScanKeywordsWithMacros behaves like ScanKeywordsWithRender and expands static/dynamic macros before EJS rendering.
func ScanKeywordsWithMacros(branch []model.Message, lore []model.LoreEntry, macros prompt.StaticMacros, render func(string) (string, error)) *llm.ToolStep {
	if len(branch) == 0 || len(lore) == 0 {
		return nil
	}

	lastMsg := branch[len(branch)-1]
	var scanBuf strings.Builder
	if len(branch) >= 2 && branch[len(branch)-2].Role == "assistant" {
		scanBuf.WriteString(string(branch[len(branch)-2].Content))
		scanBuf.WriteByte('\n')
	}
	scanBuf.WriteString(string(lastMsg.Content))
	scanText := strings.ToLower(scanBuf.String())
	if strings.TrimSpace(scanText) == "" {
		return nil
	}

	alreadyLoaded := CollectLoadedLoreIDs(branch)

	var matched []model.LoreEntry
	for _, e := range lore {
		if !e.Enabled || e.Constant || e.Zone != "search" {
			continue
		}
		if alreadyLoaded[e.ID] {
			continue
		}
		if anyKeyHit(scanText, e.Keys) {
			matched = append(matched, e)
		}
	}
	if len(matched) == 0 {
		return nil
	}

	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].Order != matched[j].Order {
			return matched[i].Order < matched[j].Order
		}
		return matched[i].ID < matched[j].ID
	})
	if len(matched) > maxKeywordHits {
		matched = matched[:maxKeywordHits]
	}

	step := &llm.ToolStep{
		Calls:   make([]llm.ToolCall, 0, len(matched)),
		Results: make([]llm.ToolResult, 0, len(matched)),
	}
	for _, e := range matched {
		callID := fmt.Sprintf("kw_%d_%d", lastMsg.ID, e.ID)
		input, _ := json.Marshal(struct {
			ID uint64 `json:"id"`
		}{ID: e.ID})
		step.Calls = append(step.Calls, llm.ToolCall{
			ID:    callID,
			Name:  "lore_read",
			Input: input,
		})
		step.Results = append(step.Results, llm.ToolResult{
			CallID: callID,
			Name:   "lore_read",
			Output: renderLoreEntryWithMacros(e, macros, render, false),
		})
	}
	return step
}

func renderLoreEntryWithMacros(e model.LoreEntry, macros prompt.StaticMacros, render func(string) (string, error), annotateUnrendered bool) string {
	if e.ID > 0 {
		macros.Source = fmt.Sprintf("lore:%d", e.ID)
	} else {
		macros.Source = "lore:" + e.Title
	}
	out := prompt.ExpandMacros(e.Content, macros)
	if !(e.HasEJS || strings.Contains(out, "<%")) {
		return out
	}
	if render == nil {
		if annotateUnrendered {
			return out + "\n\n（含模板，3c 前未渲染）"
		}
		return out
	}
	rendered, err := render(out)
	if err != nil {
		slog.Warn("ejs render failed in lore", "title", e.Title, "entry_id", e.ID, "err", err)
		return ""
	}
	return rendered
}

// CollectLoadedLoreIDs inspects ToolEvents across branch to find all lore_read entry IDs already in context.
func CollectLoadedLoreIDs(branch []model.Message) map[uint64]bool {
	loaded := make(map[uint64]bool)
	for _, m := range branch {
		if m.ToolEvents == "" {
			continue
		}
		var te llm.ToolEvents
		if err := json.Unmarshal([]byte(m.ToolEvents), &te); err != nil {
			continue
		}
		for _, step := range te.Steps {
			for _, call := range step.Calls {
				if call.Name != "lore_read" {
					continue
				}
				var args struct {
					ID uint64 `json:"id"`
				}
				if err := json.Unmarshal(call.Input, &args); err == nil && args.ID > 0 {
					loaded[args.ID] = true
				}
			}
		}
	}
	return loaded
}

func anyKeyHit(lowerText string, keys []string) bool {
	for _, k := range keys {
		trimmed := strings.TrimSpace(k)
		if trimmed == "" {
			continue
		}
		if strings.Contains(lowerText, strings.ToLower(trimmed)) {
			return true
		}
	}
	return false
}
