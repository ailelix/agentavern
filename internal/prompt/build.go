package prompt

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
)

//go:embed builtin.md
var builtinPrompt string

// StartNewChatPrompt is the fixed user message prepended when a conversation begins with an assistant greeting.
// Changing this constant breaks prompt prefix caching.
const StartNewChatPrompt = "[Start a new chat]"

// Input supplies all persisted entities needed to assemble a four-layer LLM request.
type Input struct {
	Character    *model.Character
	Persona      *model.Persona
	Preset       []model.PresetEntry
	Lore         []model.LoreEntry
	LorebookName string
	Regex        []model.RegexScript
	Branch       []model.Message
	Memory       *model.MemoryVersion
	StateView    string
	Model        string
	Render       func(tpl string) (string, error)
	Renderer     *ejs.Renderer
	PT           *PTRuntime
}

type dynamicSegment struct {
	label       string
	raw         string
	hasEJS      bool
	preRendered bool
}

type resolvedLore struct {
	entry     model.LoreEntry
	pt        PTMeta
	preText   string
	hasPre    bool
	forceTail bool
}

// Built holds the assembled LLM request along with rendered Prefix and Tail strings for inspection/testing.
type Built struct {
	Request llm.Request
	Prefix  string
	Tail    string
}

// Build assembles the four-layer prompt:
//
//	① Stable Prefix (system part 0, CacheBreak=true)
//	② Memory Abstract/Summary (system part 1 when non-nil, CacheBreak=true)
//	③ Append-only Conversation History (last user part has CacheBreak=true)
//	④ Volatile Tail (appended as second part on last user message, CacheBreak=false)
func Build(in Input) (Built, error) {
	if in.Character == nil {
		return Built{}, errors.New("prompt: character is nil")
	}

	if in.Render == nil && in.Renderer != nil {
		in.Render = in.Renderer.Render
	}

	baseMacros := StaticMacrosFrom(in.Character, in.Persona, in.Model)
	macros := Macros{
		Char: baseMacros.Char,
		User: baseMacros.User,
	}

	rt := in.PT
	if rt == nil && in.Renderer != nil {
		rt = NewPTRuntime(in.Renderer, in.LorebookName, in.Lore, baseMacros)
		rt.RunPreload()
		_ = rt.RunPreprocessing()
	}

	loreBuckets := classifyLore(in, rt)
	prefix, dynamicFromPrefix := buildPrefix(in, loreBuckets, baseMacros)
	tail := buildTail(in, loreBuckets, dynamicFromPrefix, baseMacros)

	sysParts := make([]llm.Part, 0, 2)
	if prefix != "" {
		sysParts = append(sysParts, llm.Part{Text: prefix, CacheBreak: true})
	}
	if memText := formatMemory(in.Memory); memText != "" {
		sysParts = append(sysParts, llm.Part{Text: memText, CacheBreak: true})
	}

	convMsgs, err := buildHistory(in.Branch, in.Regex, macros, baseMacros)
	if err != nil {
		return Built{}, err
	}

	// Mark breakpoint at the end of ③ (before ④).
	lastIdx := len(convMsgs) - 1
	lastParts := convMsgs[lastIdx].Parts
	lastParts[len(lastParts)-1].CacheBreak = true
	if tail != "" {
		if convMsgs[lastIdx].Role == "user" {
			convMsgs[lastIdx].Parts = append(convMsgs[lastIdx].Parts, llm.Part{
				Text:       tail,
				CacheBreak: false,
			})
		} else {
			// When ③ ends with a synthetic keyword tool-result message, attach ④ as a final user message
			// because OpenAI Chat/Responses ignore text parts on tool-role messages.
			convMsgs = append(convMsgs, llm.Message{
				Role:  "user",
				Parts: []llm.Part{{Text: tail, CacheBreak: false}},
			})
		}
	}

	reqMsgs := make([]llm.Message, 0, 1+len(convMsgs))
	if len(sysParts) > 0 {
		reqMsgs = append(reqMsgs, llm.Message{
			Role:  "system",
			Parts: sysParts,
		})
	}
	reqMsgs = append(reqMsgs, convMsgs...)

	return Built{
		Request: llm.Request{Messages: reqMsgs},
		Prefix:  prefix,
		Tail:    tail,
	}, nil
}

type loreBuckets struct {
	prefixBefore []resolvedLore
	prefixAfter  []resolvedLore
	tail         []resolvedLore
	genBefore    []resolvedLore
	genAfter     []resolvedLore
}

func classifyLore(in Input, rt *PTRuntime) loreBuckets {
	var b loreBuckets
	for i, e := range in.Lore {
		var pt PTMeta
		if rt != nil {
			pt = rt.MetaAt(i)
		} else {
			pt = ParsePT(e.Title, e.Content)
		}
		if pt.Render || pt.Initial || pt.OnlyPreload || pt.DontActivate {
			continue
		}
		if pt.Inject != nil || pt.Generate.Mode == "index" || pt.Generate.Mode == "regex" {
			continue
		}
		if !(e.Enabled || pt.AlwaysEnabled) {
			continue
		}
		constant := e.Constant || pt.Activate
		isGenEdge := pt.GenerateBefore || pt.GenerateAfter
		if !constant && !(isGenEdge && rt != nil && rt.IsActivated(e.ID)) {
			continue
		}
		if pt.IfExpr != "" {
			if rt == nil || !rt.EvalIf(i) {
				continue
			}
		}

		rl := resolvedLore{
			entry:     e,
			pt:        pt,
			forceTail: pt.IfExpr != "" || pt.Preprocess,
		}
		if pt.Preprocess && rt != nil {
			if pre, ok := rt.PreprocessedOutput(e.ID); ok {
				rl.preText = pre
				rl.hasPre = true
			}
		}

		if pt.GenerateBefore {
			b.genBefore = append(b.genBefore, rl)
			continue
		}
		if pt.GenerateAfter {
			b.genAfter = append(b.genAfter, rl)
			continue
		}

		zone := e.Zone
		if pt.Activate && zone == "search" {
			if e.Position == 0 || e.Position == 1 {
				zone = "prefix"
			} else {
				zone = "tail"
			}
		}
		switch zone {
		case "prefix":
			if e.Position == 1 {
				b.prefixAfter = append(b.prefixAfter, rl)
			} else {
				b.prefixBefore = append(b.prefixBefore, rl)
			}
		case "tail":
			b.tail = append(b.tail, rl)
		}
	}

	sortByOrderID := func(s []resolvedLore) {
		sort.SliceStable(s, func(i, j int) bool {
			if s[i].entry.Order != s[j].entry.Order {
				return s[i].entry.Order < s[j].entry.Order
			}
			return s[i].entry.ID < s[j].entry.ID
		})
	}
	sortByOrderID(b.prefixBefore)
	sortByOrderID(b.prefixAfter)
	sortByOrderID(b.genBefore)
	sortByOrderID(b.genAfter)
	sort.SliceStable(b.tail, func(i, j int) bool {
		if b.tail[i].entry.Position != b.tail[j].entry.Position {
			return b.tail[i].entry.Position < b.tail[j].entry.Position
		}
		if b.tail[i].entry.Order != b.tail[j].entry.Order {
			return b.tail[i].entry.Order < b.tail[j].entry.Order
		}
		return b.tail[i].entry.ID < b.tail[j].entry.ID
	})
	return b
}

func presetSource(e model.PresetEntry) string {
	if e.ID > 0 {
		return fmt.Sprintf("preset:%d", e.ID)
	}
	if e.Name != "" {
		return "preset:" + e.Name
	}
	return "preset:" + e.Identifier
}

func buildPrefix(in Input, buckets loreBuckets, baseMacros StaticMacros) (string, []dynamicSegment) {
	var segs []string
	var dynamic []dynamicSegment

	appendSeg := func(raw string, label string, flaggedEJS bool) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		st := baseMacros
		st.Source = label
		expanded := ExpandMacros(raw, st)
		if flaggedEJS || hasEJS(expanded) {
			if in.Render == nil {
				slog.Debug("skipping EJS content in prefix", "source", label)
			} else {
				dynamic = append(dynamic, dynamicSegment{label: label, raw: expanded, hasEJS: true})
			}
			return
		}
		if strings.TrimSpace(expanded) != "" {
			segs = append(segs, expanded)
		}
	}

	appendLore := func(rl resolvedLore) {
		label := LoreSource(rl.entry)
		if rl.hasPre {
			if strings.TrimSpace(rl.preText) != "" {
				dynamic = append(dynamic, dynamicSegment{label: label, raw: rl.preText, preRendered: true})
			}
			return
		}
		expanded, isEJS := PrepareLoreTemplate(rl.entry, rl.pt, baseMacros)
		if strings.TrimSpace(expanded) == "" && !rl.entry.HasEJS {
			return
		}
		if isEJS || rl.forceTail {
			if in.Render == nil && isEJS {
				slog.Debug("skipping EJS content in prefix", "source", label)
			} else {
				dynamic = append(dynamic, dynamicSegment{label: label, raw: expanded, hasEJS: isEJS})
			}
			return
		}
		if strings.TrimSpace(expanded) != "" {
			segs = append(segs, expanded)
		}
	}

	appendSeg(strings.TrimSpace(builtinPrompt), "builtin", false)
	appendSeg(in.Character.SystemPrompt, "char:system_prompt", false)

	if len(in.Preset) > 0 {
		entries := append([]model.PresetEntry(nil), in.Preset...)
		sort.SliceStable(entries, func(i, j int) bool {
			return entries[i].Order < entries[j].Order
		})
		for _, e := range entries {
			if e.Zone != "before" || !e.Enabled {
				continue
			}
			if e.Marker {
				if e.Identifier == "chatHistory" {
					break
				}
				switch e.Identifier {
				case "personaDescription":
					appendSeg(baseMacros.Persona, "persona:description", false)
				case "charDescription":
					appendSeg(in.Character.Description, "char:description", false)
				case "charPersonality":
					appendSeg(in.Character.Personality, "char:personality", false)
				case "scenario":
					appendSeg(in.Character.Scenario, "char:scenario", false)
				case "dialogueExamples":
					appendSeg(in.Character.MesExample, "char:mes_example", false)
				case "worldInfoBefore":
					for _, rl := range buckets.prefixBefore {
						appendLore(rl)
					}
				case "worldInfoAfter":
					for _, rl := range buckets.prefixAfter {
						appendLore(rl)
					}
				}
				continue
			}
			appendSeg(e.Content, presetSource(e), e.HasEJS)
		}
	} else {
		appendSeg(baseMacros.Persona, "persona:description", false)
		appendSeg(in.Character.Description, "char:description", false)
		appendSeg(in.Character.Personality, "char:personality", false)
		appendSeg(in.Character.Scenario, "char:scenario", false)
		for _, rl := range buckets.prefixBefore {
			appendLore(rl)
		}
		for _, rl := range buckets.prefixAfter {
			appendLore(rl)
		}
		appendSeg(in.Character.MesExample, "char:mes_example", false)
	}

	return strings.Join(segs, "\n\n"), dynamic
}

func buildTail(in Input, buckets loreBuckets, dynamicFromPrefix []dynamicSegment, baseMacros StaticMacros) string {
	var segs []string

	appendExpanded := func(expanded string, label string, flaggedEJS bool) {
		if strings.TrimSpace(expanded) == "" {
			return
		}
		text := expanded
		if flaggedEJS || hasEJS(expanded) {
			if in.Render == nil {
				slog.Debug("skipping EJS content in tail", "source", label)
				return
			}
			out, err := in.Render(expanded)
			if err != nil {
				slog.Warn("ejs render failed in prompt", "source", label, "err", err)
				return
			}
			text = out
		}
		if strings.TrimSpace(text) != "" {
			segs = append(segs, text)
		}
	}

	appendSeg := func(raw string, label string, flaggedEJS bool) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		st := baseMacros
		st.Source = label
		appendExpanded(ExpandMacros(raw, st), label, flaggedEJS)
	}

	appendLore := func(rl resolvedLore) {
		label := LoreSource(rl.entry)
		if rl.hasPre {
			if strings.TrimSpace(rl.preText) != "" {
				segs = append(segs, rl.preText)
			}
			return
		}
		expanded, isEJS := PrepareLoreTemplate(rl.entry, rl.pt, baseMacros)
		appendExpanded(expanded, label, isEJS)
	}

	// 0. @@generate_before / [GENERATE:BEFORE] entries at the very beginning of ④.
	for _, rl := range buckets.genBefore {
		appendLore(rl)
	}

	if strings.TrimSpace(in.StateView) != "" {
		segs = append(segs, in.StateView)
	}

	// Dynamic segments relocated from ① in their original ① order.
	for _, d := range dynamicFromPrefix {
		if d.preRendered {
			if strings.TrimSpace(d.raw) != "" {
				segs = append(segs, d.raw)
			}
			continue
		}
		appendExpanded(d.raw, d.label, d.hasEJS)
	}

	// 1. Constant, enabled, Zone=tail lore entries ordered by Position then Order.
	for _, rl := range buckets.tail {
		appendLore(rl)
	}

	// 2. Enabled non-marker preset entries in after zone.
	if len(in.Preset) > 0 {
		entries := append([]model.PresetEntry(nil), in.Preset...)
		sort.SliceStable(entries, func(i, j int) bool {
			return entries[i].Order < entries[j].Order
		})
		for _, e := range entries {
			if e.Zone != "after" || !e.Enabled || e.Marker {
				continue
			}
			appendSeg(e.Content, presetSource(e), e.HasEJS)
		}
	}

	// 3. Character PostHistoryInstructions.
	appendSeg(in.Character.PostHistoryInstructions, "char:post_history_instructions", false)

	// 4. @@generate_after / [GENERATE:AFTER] entries at the end of ④.
	for _, rl := range buckets.genAfter {
		appendLore(rl)
	}

	return strings.Join(segs, "\n\n")
}

func formatMemory(m *model.MemoryVersion) string {
	return memory.Format(m)
}

func buildHistory(branch []model.Message, regexes []model.RegexScript, macros Macros, baseMacros StaticMacros) ([]llm.Message, error) {
	var turns []model.Message
	for _, m := range branch {
		if m.Role == "system" {
			continue
		}
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		turns = append(turns, m)
	}
	if len(turns) == 0 {
		return nil, errors.New("prompt: branch has no user or assistant messages")
	}

	lastTurn := turns[len(turns)-1]
	hasTrailingPlaceholder := lastTurn.Role == "assistant" && lastTurn.Content == "" && lastTurn.ToolEvents != ""
	if lastTurn.Role != "user" && !hasTrailingPlaceholder {
		return nil, errors.New("prompt: last message in branch must be user")
	}
	if hasTrailingPlaceholder && (len(turns) < 2 || turns[len(turns)-2].Role != "user") {
		return nil, errors.New("prompt: placeholder assistant must follow a user message")
	}

	userScripts := Select(regexes, 1, true)
	assistantScripts := Select(regexes, 2, true)

	out := make([]llm.Message, 0, len(turns)+1)
	if turns[0].Role == "assistant" {
		out = append(out, llm.Message{
			Role:  "user",
			Parts: []llm.Part{{Text: StartNewChatPrompt}},
		})
	}

	// Exclude the synthetic trailing placeholder from regex depth calculation so user message stays depth 0.
	realCount := len(turns)
	if hasTrailingPlaceholder {
		realCount--
	}

	for i, m := range turns {
		depth := (realCount - 1) - i
		if depth < 0 {
			depth = 0
		}

		if m.Role == "assistant" && m.ToolEvents != "" {
			out = appendToolEventsReplay(out, string(m.ToolEvents))
			if m.Content == "" {
				continue
			}
		}

		text := string(m.Content)
		if m.Role == "user" {
			text = ApplyScripts(userScripts, text, depth, macros)
		} else {
			text = ApplyScripts(assistantScripts, text, depth, macros)
		}
		text = ExpandStaticMacros(text, baseMacros)
		out = append(out, llm.Message{
			Role:  m.Role,
			Parts: []llm.Part{{Text: text}},
		})
	}
	return out, nil
}

func appendToolEventsReplay(out []llm.Message, raw string) []llm.Message {
	var te llm.ToolEvents
	if err := json.Unmarshal([]byte(raw), &te); err != nil {
		slog.Warn("invalid ToolEvents JSON, skipping replay", "err", err)
		return out
	}
	for _, step := range te.Steps {
		if len(step.Calls) > 0 {
			parts := make([]llm.Part, len(step.Calls))
			for i := range step.Calls {
				c := step.Calls[i]
				parts[i] = llm.Part{ToolCall: &c}
			}
			out = append(out, llm.Message{
				Role:  "assistant",
				Parts: parts,
			})
		}
		if len(step.Results) > 0 {
			parts := make([]llm.Part, len(step.Results))
			for i := range step.Results {
				r := step.Results[i]
				parts[i] = llm.Part{ToolResult: &r}
			}
			out = append(out, llm.Message{
				Role:  "tool",
				Parts: parts,
			})
		}
	}
	return out
}

func hasEJS(s string) bool {
	return strings.Contains(s, "<%")
}
