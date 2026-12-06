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
	return ScanKeywordsWithPT(branch, lore, macros, render, nil)
}

// ScanKeywordsWithPT executes PT preprocessing, scans keywords (including preprocessing output),
// evaluates @@if, and merges activewi activations into a synthetic lore_read ToolStep.
func ScanKeywordsWithPT(branch []model.Message, lore []model.LoreEntry, macros prompt.StaticMacros, render func(string) (string, error), ptRT *prompt.PTRuntime) *llm.ToolStep {
	if len(branch) == 0 || len(lore) == 0 {
		return nil
	}

	var preText string
	if ptRT != nil {
		ptRT.RunPreload()
		preText = ptRT.RunPreprocessing()
	}

	lastMsg := branch[len(branch)-1]
	var scanBuf strings.Builder
	if len(branch) >= 2 && branch[len(branch)-2].Role == "assistant" {
		scanBuf.WriteString(string(branch[len(branch)-2].Content))
		scanBuf.WriteByte('\n')
	}
	scanBuf.WriteString(string(lastMsg.Content))
	if strings.TrimSpace(preText) != "" {
		scanBuf.WriteByte('\n')
		scanBuf.WriteString(preText)
	}
	scanText := strings.ToLower(scanBuf.String())

	alreadyLoaded := CollectLoadedLoreIDs(branch)

	var matched []model.LoreEntry
	matchedIDs := make(map[uint64]bool)

	if strings.TrimSpace(scanText) != "" {
		for i, e := range lore {
			pt := ptMetaFor(ptRT, i, e)
			if pt.Render || pt.Initial || pt.OnlyPreload || pt.DontActivate || pt.Activate || e.Constant {
				continue
			}
			if pt.Inject != nil || pt.Generate.Mode == "index" || pt.Generate.Mode == "regex" {
				continue
			}
			if !(e.Enabled || pt.AlwaysEnabled) || e.Zone != "search" {
				continue
			}
			if alreadyLoaded[e.ID] {
				continue
			}
			if !anyKeyHit(scanText, e.Keys) {
				continue
			}
			if pt.IfExpr != "" && (ptRT == nil || !ptRT.EvalIf(i)) {
				continue
			}
			if pt.GenerateBefore || pt.GenerateAfter {
				if ptRT != nil && e.ID > 0 {
					ptRT.MarkActivated(e.ID)
				}
				continue
			}
			matched = append(matched, e)
			if e.ID > 0 {
				matchedIDs[e.ID] = true
			}
		}
		sort.SliceStable(matched, func(i, j int) bool {
			if matched[i].Order != matched[j].Order {
				return matched[i].Order < matched[j].Order
			}
			return matched[i].ID < matched[j].ID
		})
		if len(matched) > maxKeywordHits {
			matched = matched[:maxKeywordHits]
			matchedIDs = make(map[uint64]bool, len(matched))
			for _, m := range matched {
				if m.ID > 0 {
					matchedIDs[m.ID] = true
				}
			}
		}
	}

	if ptRT != nil {
		for _, id := range ptRT.ActivatedIDs() {
			if alreadyLoaded[id] || matchedIDs[id] {
				continue
			}
			for i, e := range lore {
				if e.ID != id {
					continue
				}
				pt := ptMetaFor(ptRT, i, e)
				if pt.DontActivate || pt.Render || pt.Initial || pt.OnlyPreload || pt.GenerateBefore || pt.GenerateAfter {
					break
				}
				if pt.IfExpr != "" && !ptRT.EvalIf(i) {
					break
				}
				matched = append(matched, e)
				matchedIDs[id] = true
				break
			}
		}
	}

	if len(matched) == 0 {
		return nil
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

func ptMetaFor(rt *prompt.PTRuntime, idx int, e model.LoreEntry) prompt.PTMeta {
	if rt != nil {
		return rt.MetaAt(idx)
	}
	return prompt.ParsePT(e.Title, e.Content)
}

func renderLoreEntryWithMacros(e model.LoreEntry, macros prompt.StaticMacros, render func(string) (string, error), annotateUnrendered bool) string {
	pt := prompt.ParsePT(e.Title, e.Content)
	out, isEJS := prompt.PrepareLoreTemplate(e, pt, macros)
	if !isEJS {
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
