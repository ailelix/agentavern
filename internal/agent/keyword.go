package agent

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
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
	return ScanKeywordsWithPT(branch, nil, lore, macros, render, nil)
}

// ScanKeywordsWithPT executes PT preprocessing, scans keywords (including preprocessing output),
// evaluates @@if, and merges activewi activations into a synthetic lore_read ToolStep.
// When dedupWindow is non-nil, only ToolEvents inside dedupWindow count as already loaded; nil defaults to branch.
func ScanKeywordsWithPT(branch, dedupWindow []model.Message, lore []model.LoreEntry, macros prompt.StaticMacros, render func(string) (string, error), ptRT *prompt.PTRuntime) *llm.ToolStep {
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

	if dedupWindow == nil {
		dedupWindow = branch
	}
	alreadyLoaded := CollectLoadedLoreIDs(dedupWindow)

	var matched []model.LoreEntry
	matchedIDs := make(map[uint64]bool)
	regexLocals := make(map[uint64]map[string]any)

	type scanCandidate struct {
		index   int
		role    string
		content string
	}
	var regexWindow []scanCandidate
	if len(branch) >= 2 && branch[len(branch)-2].Role == "assistant" {
		regexWindow = append(regexWindow, scanCandidate{
			index:   len(branch) - 2,
			role:    "assistant",
			content: string(branch[len(branch)-2].Content),
		})
	}
	regexWindow = append(regexWindow, scanCandidate{
		index:   len(branch) - 1,
		role:    lastMsg.Role,
		content: string(lastMsg.Content),
	})

	if strings.TrimSpace(scanText) != "" || len(regexWindow) > 0 {
		for i, e := range lore {
			pt := ptMetaFor(ptRT, i, e)
			if pt.Render || pt.Initial || pt.OnlyPreload || pt.DontActivate || pt.Activate || e.Constant {
				continue
			}
			if !(e.Enabled || pt.AlwaysEnabled) {
				continue
			}
			if alreadyLoaded[e.ID] {
				continue
			}

			// Tier-3 regex triggers: [GENERATE:REGEX:pat] or @INJECT regex=pat (case-insensitive).
			var regexPat string
			if pt.Generate.Mode == "regex" {
				regexPat = pt.Generate.Regex
			} else if pt.Inject != nil && pt.Inject.Mode == "regex" {
				regexPat = pt.Inject.Regex
			}
			if regexPat != "" {
				re, err := prompt.CompileCaseInsensitiveRegex(regexPat)
				if err != nil {
					slog.Warn("pt invalid trigger regex", "title", e.Title, "pattern", regexPat, "err", err)
					continue
				}
				var hitCand *scanCandidate
				// Prefer latest matching message in scan window.
				for cIdx := len(regexWindow) - 1; cIdx >= 0; cIdx-- {
					cand := regexWindow[cIdx]
					ok, mErr := re.MatchString(cand.content)
					if mErr == nil && ok {
						hitCand = &cand
						break
					}
				}
				if hitCand == nil {
					continue
				}
				if pt.IfExpr != "" && (ptRT == nil || !ptRT.EvalIf(i)) {
					continue
				}
				matched = append(matched, e)
				if e.ID > 0 {
					matchedIDs[e.ID] = true
					regexLocals[e.ID] = map[string]any{
						"matched_message":       hitCand.content,
						"matched_message_index": hitCand.index,
						"matched_message_role":  hitCand.role,
					}
				}
				continue
			}

			if pt.Inject != nil || pt.Generate.Mode == "index" {
				continue
			}
			if e.Zone != "search" {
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
			Output: renderLoreEntryWithLocals(e, macros, render, ptRT, regexLocals[e.ID], false),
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
	return renderLoreEntryWithLocals(e, macros, render, nil, nil, annotateUnrendered)
}

func renderLoreEntryWithLocals(e model.LoreEntry, macros prompt.StaticMacros, render func(string) (string, error), ptRT *prompt.PTRuntime, locals map[string]any, annotateUnrendered bool) string {
	pt := prompt.ParsePT(e.Title, e.Content)
	var out string
	var isEJS bool
	if ptRT != nil {
		out, _, isEJS = prompt.PrepareLoreTemplateWithEngine(e, pt, ptRT.MacroEngine())
	} else {
		out, isEJS = prompt.PrepareLoreTemplate(e, pt, macros)
	}
	if !isEJS {
		return out
	}
	if len(locals) > 0 && ptRT != nil && ptRT.Renderer != nil {
		rendered, err := ptRT.Renderer.RenderNested(out, locals)
		if err != nil {
			slog.Warn("ejs render failed in lore", "title", e.Title, "entry_id", e.ID, "err", err)
			return ""
		}
		return rendered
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
			collectLoreIDsFromStep(step, loaded)
		}
	}
	return loaded
}

// inContextHintRe matches the lore_read reply for entries already in context (see tools.go).
var inContextHintRe = regexp.MustCompile(`#(\d+)「[^」]*」已在上文中`)

func collectLoreIDsFromStep(step llm.ToolStep, loaded map[uint64]bool) {
	if loaded == nil {
		return
	}
	// A lore_read whose result was only the "已在上文" hint (or an error) does not
	// put the entry's text into context; counting it would keep the entry out
	// after compaction drops the message that held the full text.
	notLoaded := make(map[uint64]bool)
	failed := make(map[string]bool)
	for _, r := range step.Results {
		if r.Name != "lore_read" {
			continue
		}
		if r.IsError {
			failed[r.CallID] = true
			continue
		}
		for _, m := range inContextHintRe.FindAllStringSubmatch(r.Output, -1) {
			if id, err := strconv.ParseUint(m[1], 10, 64); err == nil {
				notLoaded[id] = true
			}
		}
	}
	for _, call := range step.Calls {
		if call.Name != "lore_read" || (call.ID != "" && failed[call.ID]) {
			continue
		}
		var args struct {
			ID  uint64   `json:"id"`
			IDS []uint64 `json:"ids"`
		}
		if err := json.Unmarshal(call.Input, &args); err == nil {
			if args.ID > 0 && !notLoaded[args.ID] {
				loaded[args.ID] = true
			}
			for _, id := range args.IDS {
				if id > 0 && !notLoaded[id] {
					loaded[id] = true
				}
			}
		}
	}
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
