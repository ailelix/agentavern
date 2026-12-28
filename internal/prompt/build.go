package prompt

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/macro"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/tokens"
)

//go:embed builtin.md
var builtinPrompt string

// StartNewChatPrompt is the fixed user message prepended when a conversation begins with an assistant greeting.
// Changing this constant breaks prompt prefix caching.
const StartNewChatPrompt = "[Start a new chat]"

// ScriptInject carries a runtime prompt injection from front-end card scripts (injectPrompts).
// In main chat Build, regardless of the caller's position/depth, it stays inside ④ Tail
// (never spliced into mid-history, preserving ADR-0003 KV cache) and is deterministically
// sorted within Tail by (positionRank, depth, order); should_scan is intentionally not implemented.
type ScriptInject struct {
	Role     string `json:"role"`
	Content  string `json:"content"`
	Position string `json:"position,omitempty"`
	Depth    int    `json:"depth,omitempty"`
	Order    int    `json:"order,omitempty"`
}

type flatInject struct {
	text     string
	position string
	depth    int
	order    int
	seq      int
}

func injectPositionRank(pos string) int {
	switch strings.ToLower(strings.TrimSpace(pos)) {
	case "before", "before_char", "before_prompt", "top":
		return 0
	case "after", "after_char", "after_prompt":
		return 1
	case "", "in_chat", "chat", "none", "at_depth", "depth":
		return 2
	default:
		return 3
	}
}

// Input supplies all persisted entities needed to assemble a four-layer LLM request.
type Input struct {
	Character     *model.Character
	Persona       *model.Persona
	Preset        []model.PresetEntry
	Lore          []model.LoreEntry
	Lorebooks     map[uint64]string
	Regex         []model.RegexScript
	Branch        []model.Message
	Memory        *model.MemoryVersion
	UserProfile   string
	StateView     string
	Model         string
	Render        func(tpl string) (string, error)
	Renderer      *ejs.Renderer
	PT            *PTRuntime
	MacroEnv      *macro.Env
	// FloorByMsgID maps message IDs to their 0-based floor index on the full branch
	// (matching history_read). When nil, floors are derived sequentially from Branch.
	FloorByMsgID map[uint64]int
	// StatePatchPruneAnchorID, when > 0, omits state_patch calls and results in pairs
	// for all messages at or before the anchored message on the full branch.
	StatePatchPruneAnchorID uint64
	ScriptInjects           []ScriptInject
	Skills                  []model.Skill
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

// SectionKeys lists the fixed prompt breakdown categories in display/palette order.
var SectionKeys = []string{"system", "character", "lore", "memory", "history", "state", "tools", "other"}

// Sections maps category keys from SectionKeys to estimated token counts.
type Sections map[string]int

func categoryForLabel(label string) string {
	switch {
	case label == "builtin" || strings.HasPrefix(label, "preset:"):
		return "system"
	case strings.HasPrefix(label, "char:") || strings.HasPrefix(label, "persona:"):
		return "character"
	case strings.HasPrefix(label, "lore:"):
		return "lore"
	default:
		return "other"
	}
}

func (s Sections) add(cat, text string) {
	if s == nil || text == "" {
		return
	}
	if n := tokens.Estimate(text); n > 0 {
		s[cat] += n
	}
}

// Built holds the assembled LLM request along with rendered Prefix and Tail strings for inspection/testing.
type Built struct {
	Request  llm.Request
	Prefix   string
	Tail     string
	Sections Sections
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

	var mEnv macro.Env
	if in.MacroEnv != nil {
		mEnv = *in.MacroEnv
	} else {
		mEnv = MacroEnvFrom(baseMacros, in.Branch, in.Renderer)
	}
	eng := macro.New(mEnv)

	forwardVarWrites := func(writes []macro.VarWrite) {
		if in.Renderer == nil {
			return
		}
		for _, w := range writes {
			if w.Deleted {
				in.Renderer.RecordMacroDelete(w.Scope, w.Key)
			} else {
				in.Renderer.RecordMacroWrite(w.Scope, w.Key, w.Value)
			}
		}
	}

	var syncedWriteSeq int
	syncLocalVars := func() {
		if in.Renderer == nil {
			return
		}
		if err := in.Renderer.SetLocalVars(eng.LocalVars()); err != nil {
			slog.Warn("sync macro local vars to ejs renderer failed", "err", err)
		}
		writes := eng.VarWrites()
		if syncedWriteSeq < len(writes) {
			forwardVarWrites(writes[syncedWriteSeq:])
			syncedWriteSeq = len(writes)
		}
	}

	rt := in.PT
	if rt == nil && in.Renderer != nil {
		rt = NewPTRuntime(in.Renderer, in.Lorebooks, in.Lore, baseMacros)
		rt.SetPreset(in.Preset)
		rt.SetMacroEngine(eng)
		rt.RunPreload()
		_ = rt.RunPreprocessing()
	} else if rt != nil {
		if len(in.Preset) > 0 {
			rt.SetPreset(in.Preset)
		}
		if prevEng := rt.MacroEngine(); prevEng != nil && prevEng != eng {
			forwardVarWrites(prevEng.VarWrites())
		}
		rt.SetMacroEngine(eng)
	}

	sections := make(Sections)
	loreBuckets := classifyLore(in, rt)
	prefix, dynamicFromPrefix := buildPrefix(in, loreBuckets, baseMacros, mEnv, eng, sections)
	syncLocalVars()

	sysParts := make([]llm.Part, 0, 2)
	if prefix != "" {
		sysParts = append(sysParts, llm.Part{Text: prefix, CacheBreak: true})
	}
	upText := strings.TrimSpace(in.UserProfile)
	memText := formatMemory(in.Memory)
	var part2 string
	switch {
	case upText != "" && memText != "":
		part2 = upText + "\n\n" + memText
	case upText != "":
		part2 = upText
	case memText != "":
		part2 = memText
	}
	if part2 != "" {
		sysParts = append(sysParts, llm.Part{Text: part2, CacheBreak: true})
		if upText != "" {
			sections.add("character", upText)
		}
		if memText != "" {
			sections.add("memory", memText)
		}
	}

	floorOf := makeFloorLookup(in)
	pruneFloor := resolvePruneFloor(in)
	convMsgs, err := buildHistory(in.Branch, in.Regex, macros, eng, sections, floorOf, pruneFloor)
	if err != nil {
		return Built{}, err
	}

	// Mark breakpoint at the end of ③ (before ④).
	lastIdx := len(convMsgs) - 1
	lastParts := convMsgs[lastIdx].Parts
	lastParts[len(lastParts)-1].CacheBreak = true

	lastUserConvIdx := -1
	for i := len(convMsgs) - 1; i >= 0; i-- {
		if convMsgs[i].Role == "user" {
			lastUserConvIdx = i
			break
		}
	}

	exactBefore, exactAfter, flatInjects := resolveInjections(in, rt, loreBuckets.injects, len(sysParts) > 0, convMsgs, lastUserConvIdx, eng, syncLocalVars)
	tail := buildTail(in, rt, loreBuckets, dynamicFromPrefix, flatInjects, mEnv, eng, syncLocalVars, sections)
	if sk := FormatSkills(in.Skills); sk != "" {
		if tail == "" {
			tail = sk
		} else {
			tail = tail + "\n\n" + sk
		}
		sections.add("system", sk)
	}
	if rangeNote := formatHistoryRangeNote(in, floorOf); rangeNote != "" {
		if tail == "" {
			tail = rangeNote
		} else {
			tail = tail + "\n\n" + rangeNote
		}
		sections.add("system", rangeNote)
	}
	syncLocalVars()

	if lastUserConvIdx >= 0 && (len(exactBefore) > 0 || len(exactAfter) > 0) {
		origParts := convMsgs[lastUserConvIdx].Parts
		rebuilt := make([]llm.Part, 0, len(exactBefore)+len(origParts)+len(exactAfter))
		for _, txt := range exactBefore {
			rebuilt = append(rebuilt, llm.Part{Text: txt, CacheBreak: false})
			sections.add("lore", txt)
		}
		rebuilt = append(rebuilt, origParts...)
		for _, txt := range exactAfter {
			rebuilt = append(rebuilt, llm.Part{Text: txt, CacheBreak: false})
			sections.add("lore", txt)
		}
		convMsgs[lastUserConvIdx].Parts = rebuilt
	}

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
		Request:  llm.Request{Messages: reqMsgs},
		Prefix:   prefix,
		Tail:     tail,
		Sections: sections,
	}, nil
}

type loreBuckets struct {
	prefixBefore []resolvedLore
	prefixAfter  []resolvedLore
	tail         []resolvedLore
	genBefore    []resolvedLore
	genAfter     []resolvedLore
	injects      []resolvedLore
}

func classifyLore(in Input, rt *PTRuntime) loreBuckets {
	var b loreBuckets
	for i, e := range in.Lore {
		if model.MVULoreSuppressed(e.MVURole) {
			continue
		}
		var pt PTMeta
		if rt != nil {
			pt = rt.MetaAt(i)
		} else {
			pt = ParsePT(e.Title, e.Content)
		}
		if pt.Render || pt.Initial || pt.OnlyPreload || pt.DontActivate {
			continue
		}
		if pt.Generate.Mode == "regex" || (pt.Inject != nil && pt.Inject.Mode == "regex") {
			continue
		}
		if !pt.IsEnabled(e.Enabled) {
			continue
		}
		if pt.Generate.Mode == "index" || (pt.Inject != nil && (pt.Inject.Mode == "pos" || pt.Inject.Mode == "target")) {
			if pt.IfExpr != "" && (rt == nil || !rt.EvalIf(i)) {
				continue
			}
			b.injects = append(b.injects, resolvedLore{entry: e, pt: pt})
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

// presetDirectiveRe matches control markers that presets embed for their front-end scripts, such
// as the 小猫之神 console's <<<|catgodml|menu:分组:名称>>>. They are UI metadata, never prompt text.
var presetDirectiveRe = regexp.MustCompile(`<<<\|\s*catgodml\s*\|[^>]*>>>`)

// StripPresetDirectives removes front-end script markers from preset entry content.
func StripPresetDirectives(s string) string {
	if !strings.Contains(s, "<<<|") {
		return s
	}
	return presetDirectiveRe.ReplaceAllString(s, "")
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

func evalWithOriginal(baseEnv macro.Env, eng *macro.Engine, raw, original, label string) macro.Result {
	origEnv := baseEnv
	origEnv.Original = original
	// Preserve any local/global macro variables already set during this Build pass.
	if localVars := eng.LocalVars(); len(localVars) > 0 {
		chatCopy := make(map[string]any, len(baseEnv.Vars.Chat)+len(localVars))
		for k, v := range baseEnv.Vars.Chat {
			chatCopy[k] = v
		}
		for k, v := range localVars {
			chatCopy[k] = v
		}
		origEnv.Vars.Chat = chatCopy
	}
	if globalVars := eng.GlobalVars(); len(globalVars) > 0 {
		globalCopy := make(map[string]any, len(baseEnv.Vars.Global)+len(globalVars))
		for k, v := range baseEnv.Vars.Global {
			globalCopy[k] = v
		}
		for k, v := range globalVars {
			globalCopy[k] = v
		}
		origEnv.Vars.Global = globalCopy
	}
	return macro.New(origEnv).Eval(raw, macro.EvalOptions{Source: label})
}

func expandDefaultOriginal(baseEnv macro.Env, raw, label string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	return macro.New(baseEnv).Eval(raw, macro.EvalOptions{
		Source:     label,
		StaticOnly: true,
	}).Text
}

func buildPrefix(in Input, buckets loreBuckets, baseMacros StaticMacros, mEnv macro.Env, eng *macro.Engine, sections Sections) (string, []dynamicSegment) {
	var segs []string
	var dynamic []dynamicSegment

	appendResult := func(res macro.Result, label string, flaggedEJS bool) {
		if flaggedEJS || hasEJS(res.Text) {
			if in.Render == nil {
				slog.Debug("skipping EJS content in prefix", "source", label)
			} else {
				dynamic = append(dynamic, dynamicSegment{label: label, raw: res.Text, hasEJS: true})
			}
			return
		}
		if res.Volatile {
			if strings.TrimSpace(res.Text) != "" {
				dynamic = append(dynamic, dynamicSegment{label: label, raw: res.Text, preRendered: true})
			}
			return
		}
		if strings.TrimSpace(res.Text) != "" {
			segs = append(segs, res.Text)
			sections.add(categoryForLabel(label), res.Text)
		}
	}

	appendSeg := func(raw string, label string, flaggedEJS bool) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		appendResult(eng.Eval(raw, macro.EvalOptions{Source: label}), label, flaggedEJS)
	}

	appendLore := func(rl resolvedLore) {
		label := LoreSource(rl.entry)
		if rl.hasPre {
			if strings.TrimSpace(rl.preText) != "" {
				dynamic = append(dynamic, dynamicSegment{label: label, raw: rl.preText, preRendered: true})
			}
			return
		}
		expanded, volatile, isEJS := PrepareLoreTemplateWithEngine(rl.entry, rl.pt, eng)
		if strings.TrimSpace(expanded) == "" && !rl.entry.HasEJS {
			return
		}
		if isEJS {
			if in.Render == nil {
				slog.Debug("skipping EJS content in prefix", "source", label)
			} else {
				dynamic = append(dynamic, dynamicSegment{label: label, raw: expanded, hasEJS: true})
			}
			return
		}
		if volatile || rl.forceTail {
			if strings.TrimSpace(expanded) != "" {
				dynamic = append(dynamic, dynamicSegment{label: label, raw: expanded, preRendered: true})
			}
			return
		}
		if strings.TrimSpace(expanded) != "" {
			segs = append(segs, expanded)
			sections.add("lore", expanded)
		}
	}

	var beforeEntries []model.PresetEntry
	presetMainIdx := -1
	if len(in.Preset) > 0 {
		beforeEntries = append([]model.PresetEntry(nil), in.Preset...)
		sort.SliceStable(beforeEntries, func(i, j int) bool {
			return beforeEntries[i].Order < beforeEntries[j].Order
		})
		for i, e := range beforeEntries {
			if e.Zone != "before" || !e.Enabled {
				continue
			}
			if e.Marker && e.Identifier == "chatHistory" {
				break
			}
			if !e.Marker && e.Identifier == "main" && presetMainIdx < 0 {
				presetMainIdx = i
			}
		}
	}

	hasCharSys := strings.TrimSpace(in.Character.SystemPrompt) != ""
	builtinText := strings.TrimSpace(builtinPrompt)

	// C14 CC V2/V3 replacement semantics:
	// - When preset has an enabled "main" entry, Character.SystemPrompt replaces that entry
	//   (unless ForbidOverrides is set), exposing the default main text via {{original}}.
	// - Otherwise, Character.SystemPrompt replaces builtinPrompt, exposing builtinPrompt via {{original}}.
	if hasCharSys && presetMainIdx < 0 {
		origText := expandDefaultOriginal(mEnv, builtinText, "builtin")
		res := evalWithOriginal(mEnv, eng, in.Character.SystemPrompt, origText, "char:system_prompt")
		appendResult(res, "char:system_prompt", false)
	} else {
		appendSeg(builtinText, "builtin", false)
	}

	if len(beforeEntries) > 0 {
		for i, e := range beforeEntries {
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
			if i == presetMainIdx && hasCharSys && !e.ForbidOverrides {
				origText := expandDefaultOriginal(mEnv, StripPresetDirectives(e.Content), presetSource(e))
				res := evalWithOriginal(mEnv, eng, in.Character.SystemPrompt, origText, "char:system_prompt")
				appendResult(res, "char:system_prompt", false)
				continue
			}
			appendSeg(StripPresetDirectives(e.Content), presetSource(e), e.HasEJS)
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

func resolveInjections(
	in Input,
	rt *PTRuntime,
	injects []resolvedLore,
	hasSys bool,
	convMsgs []llm.Message,
	lastUserConvIdx int,
	eng *macro.Engine,
	syncLocalVars func(),
) (exactBefore, exactAfter []string, flattened []flatInject) {
	if len(injects) == 0 {
		return nil, nil, nil
	}

	sortOrder := func(rl resolvedLore) int {
		if rl.pt.Inject != nil && rl.pt.Inject.HasOrder {
			return rl.pt.Inject.Order
		}
		return rl.entry.Order
	}
	sorted := slices.Clone(injects)
	sort.SliceStable(sorted, func(i, j int) bool {
		oi, oj := sortOrder(sorted[i]), sortOrder(sorted[j])
		if oi != oj {
			return oi < oj
		}
		return sorted[i].entry.ID < sorted[j].entry.ID
	})

	sysCount := 0
	if hasSys {
		sysCount = 1
	}
	totalMsgs := sysCount + len(convMsgs)
	latestTotalIdx := -1
	if lastUserConvIdx >= 0 {
		latestTotalIdx = sysCount + lastUserConvIdx
	}
	// When no trailing keyword placeholder exists, last message in prompt IS convMsgs[lastUserConvIdx].
	isLastMsg := func(totalIdx int) bool {
		return latestTotalIdx >= 0 && totalIdx == latestTotalIdx
	}

	roles := make([]string, 0, totalMsgs)
	if hasSys {
		roles = append(roles, "system")
	}
	for _, m := range convMsgs {
		roles = append(roles, m.Role)
	}

	for _, rl := range sorted {
		expanded, _, isEJS := PrepareLoreTemplateWithEngine(rl.entry, rl.pt, eng)
		text := expanded
		if isEJS {
			if in.Render == nil {
				continue
			}
			syncLocalVars()
			out, err := in.Render(expanded)
			if err != nil {
				slog.Warn("ejs render failed in injection", "source", LoreSource(rl.entry), "err", err)
				continue
			}
			text = out
		}
		if strings.TrimSpace(text) == "" {
			continue
		}

		var exact bool
		var at string
		roleLabel := "system"

		if rl.pt.Generate.Mode == "index" {
			idx := rl.pt.Generate.Index
			resolved := idx
			if idx < 0 {
				resolved = totalMsgs + idx
			}
			if isLastMsg(resolved) {
				exact = true
				at = rl.pt.Generate.Position
			}
		} else if inj := rl.pt.Inject; inj != nil {
			roleLabel = inj.Role
			switch inj.Mode {
			case "pos":
				if inj.Pos == -1 || inj.Pos == totalMsgs {
					exact = true
					at = "after"
				}
			case "target":
				var matches []int
				for i, r := range roles {
					if r == inj.Target {
						matches = append(matches, i)
					}
				}
				k := -1
				if inj.Index > 0 {
					k = inj.Index - 1
				} else if inj.Index < 0 {
					k = len(matches) + inj.Index
				}
				if k >= 0 && k < len(matches) && isLastMsg(matches[k]) {
					exact = true
					at = inj.At
				}
			}
		}

		if exact {
			if at == "after" {
				exactAfter = append(exactAfter, text)
			} else {
				exactBefore = append(exactBefore, text)
			}
		} else {
			flattened = append(flattened, flatInject{
				text:     fmt.Sprintf("[%s]\n%s", roleLabel, text),
				position: "in_chat",
				depth:    0,
				order:    sortOrder(rl),
				seq:      len(flattened),
			})
		}
	}
	return exactBefore, exactAfter, flattened
}

func buildTail(in Input, rt *PTRuntime, buckets loreBuckets, dynamicFromPrefix []dynamicSegment, flatInjects []flatInject, mEnv macro.Env, eng *macro.Engine, syncLocalVars func(), sections Sections) string {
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
			syncLocalVars()
			out, err := in.Render(expanded)
			if err != nil {
				slog.Warn("ejs render failed in prompt", "source", label, "err", err)
				return
			}
			text = out
		}
		if strings.TrimSpace(text) != "" {
			segs = append(segs, text)
			sections.add(categoryForLabel(label), text)
		}
	}

	appendSeg := func(raw string, label string, flaggedEJS bool) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		res := eng.Eval(raw, macro.EvalOptions{Source: label})
		appendExpanded(res.Text, label, flaggedEJS)
	}

	appendLore := func(rl resolvedLore) {
		label := LoreSource(rl.entry)
		if rl.hasPre {
			if strings.TrimSpace(rl.preText) != "" {
				segs = append(segs, rl.preText)
				sections.add("lore", rl.preText)
			}
			return
		}
		expanded, _, isEJS := PrepareLoreTemplateWithEngine(rl.entry, rl.pt, eng)
		appendExpanded(expanded, label, isEJS)
	}

	// 0. @@generate_before / [GENERATE:BEFORE] entries at the very beginning of ④.
	for _, rl := range buckets.genBefore {
		appendLore(rl)
	}

	if strings.TrimSpace(in.StateView) != "" {
		segs = append(segs, in.StateView)
		sections.add("state", in.StateView)
	}

	// Dynamic segments relocated from ① in their original ① order.
	for _, d := range dynamicFromPrefix {
		if d.preRendered {
			if strings.TrimSpace(d.raw) != "" {
				segs = append(segs, d.raw)
				sections.add(categoryForLabel(d.label), d.raw)
			}
			continue
		}
		appendExpanded(d.raw, d.label, d.hasEJS)
	}

	// 1. Constant, enabled, Zone=tail lore entries ordered by Position then Order.
	for _, rl := range buckets.tail {
		appendLore(rl)
	}

	// 2. Enabled non-marker preset entries in after zone (with C14 PostHistoryInstructions replacement).
	hasCharPHI := strings.TrimSpace(in.Character.PostHistoryInstructions) != ""
	phiReplaced := false
	if len(in.Preset) > 0 {
		entries := append([]model.PresetEntry(nil), in.Preset...)
		sort.SliceStable(entries, func(i, j int) bool {
			return entries[i].Order < entries[j].Order
		})
		presetPHIIdx := -1
		for i, e := range entries {
			if e.Zone != "after" || !e.Enabled || e.Marker {
				continue
			}
			if (e.Identifier == "jailbreak" || e.Identifier == "postHistoryInstructions") && presetPHIIdx < 0 {
				presetPHIIdx = i
			}
		}
		for i, e := range entries {
			if e.Zone != "after" || !e.Enabled || e.Marker {
				continue
			}
			if i == presetPHIIdx && hasCharPHI {
				phiReplaced = true
				if !e.ForbidOverrides {
					origText := expandDefaultOriginal(mEnv, StripPresetDirectives(e.Content), presetSource(e))
					res := evalWithOriginal(mEnv, eng, in.Character.PostHistoryInstructions, origText, "char:post_history_instructions")
					appendExpanded(res.Text, "char:post_history_instructions", false)
					continue
				}
			}
			appendSeg(StripPresetDirectives(e.Content), presetSource(e), e.HasEJS)
		}
	}

	// 3. Character PostHistoryInstructions (when no preset jailbreak/post-history entry was replaced).
	if !phiReplaced {
		appendSeg(in.Character.PostHistoryInstructions, "char:post_history_instructions", false)
	}

	// 4. Flattened historical @INJECT / [GENERATE:idx], injectPrompt entries, and ScriptInjects.
	// All remain inside ④ Tail (ADR-0003) and are sorted deterministically by (positionRank, depth, order, seq).
	type tailInject struct {
		text     string
		position string
		depth    int
		order    int
		seq      int
		cat      string
	}
	var combined []tailInject
	for _, fi := range flatInjects {
		if strings.TrimSpace(fi.text) == "" {
			continue
		}
		combined = append(combined, tailInject{
			text:     fi.text,
			position: fi.position,
			depth:    fi.depth,
			order:    fi.order,
			seq:      len(combined),
			cat:      "lore",
		})
	}
	if rt != nil {
		for _, item := range rt.TailInjectItems() {
			if strings.TrimSpace(item.Prompt) == "" {
				continue
			}
			combined = append(combined, tailInject{
				text:     item.Prompt,
				position: item.Position,
				depth:    item.Depth,
				order:    item.Order,
				seq:      len(combined),
				cat:      "other",
			})
		}
	}
	for _, inj := range in.ScriptInjects {
		role := strings.TrimSpace(inj.Role)
		if role != "system" && role != "user" && role != "assistant" {
			continue
		}
		if strings.TrimSpace(inj.Content) == "" {
			continue
		}
		combined = append(combined, tailInject{
			text:     fmt.Sprintf("[%s]\n%s", role, inj.Content),
			position: inj.Position,
			depth:    inj.Depth,
			order:    inj.Order,
			seq:      len(combined),
			cat:      "other",
		})
	}
	sort.SliceStable(combined, func(i, j int) bool {
		pi, pj := injectPositionRank(combined[i].position), injectPositionRank(combined[j].position)
		if pi != pj {
			return pi < pj
		}
		if combined[i].depth != combined[j].depth {
			return combined[i].depth < combined[j].depth
		}
		if combined[i].order != combined[j].order {
			return combined[i].order < combined[j].order
		}
		return combined[i].seq < combined[j].seq
	})
	for _, item := range combined {
		segs = append(segs, item.text)
		sections.add(item.cat, item.text)
	}

	// 5. @@generate_after / [GENERATE:AFTER] entries at the end of ④ (before skills appended in Build).
	for _, rl := range buckets.genAfter {
		appendLore(rl)
	}

	out := strings.Join(segs, "\n\n")
	if rt != nil {
		out = rt.ApplyTailRegexes(out)
	}
	return out
}

func formatMemory(m *model.MemoryVersion) string {
	return memory.Format(m)
}

// FloorMap builds a 0-based messageID -> floor index map along branch (matching history_read).
func FloorMap(branch []model.Message) map[uint64]int {
	if len(branch) == 0 {
		return nil
	}
	m := make(map[uint64]int, len(branch))
	for i, msg := range branch {
		if msg.ID > 0 {
			m[msg.ID] = i
		}
	}
	return m
}

func makeFloorLookup(in Input) func(m model.Message, branchIdx int) (int, bool) {
	if in.FloorByMsgID != nil {
		return func(m model.Message, _ int) (int, bool) {
			if m.ID == 0 {
				return 0, false
			}
			f, ok := in.FloorByMsgID[m.ID]
			return f, ok
		}
	}
	return func(m model.Message, branchIdx int) (int, bool) {
		if branchIdx < 0 {
			return 0, false
		}
		return branchIdx, true
	}
}

func resolvePruneFloor(in Input) int {
	if in.StatePatchPruneAnchorID == 0 {
		return -1
	}
	if in.FloorByMsgID != nil {
		if f, ok := in.FloorByMsgID[in.StatePatchPruneAnchorID]; ok {
			return f
		}
		return -1
	}
	for i, m := range in.Branch {
		if m.ID == in.StatePatchPruneAnchorID {
			return i
		}
	}
	return -1
}

func formatHistoryRangeNote(in Input, floorOf func(m model.Message, branchIdx int) (int, bool)) string {
	// Find the trailing real user message floor on Branch.
	currentFloor := -1
	for i := len(in.Branch) - 1; i >= 0; i-- {
		m := in.Branch[i]
		if m.Role != "user" {
			continue
		}
		if f, ok := floorOf(m, i); ok {
			currentFloor = f
			break
		}
	}
	if currentFloor < 0 {
		return ""
	}
	if in.Memory == nil || in.Memory.AnchorMessageID == 0 {
		if currentFloor == 0 {
			return "现在是第 0 楼。前面没有更早的内容，不需要搜索历史。"
		}
		return fmt.Sprintf("现在是第 %d 楼。#0–#%d 的原文都在上文，没有更早的内容，不需要搜索历史。", currentFloor, currentFloor-1)
	}
	anchorFloor := -1
	if in.FloorByMsgID != nil {
		if f, ok := in.FloorByMsgID[in.Memory.AnchorMessageID]; ok {
			anchorFloor = f
		}
	} else {
		for i, m := range in.Branch {
			if m.ID == in.Memory.AnchorMessageID {
				anchorFloor = i
				break
			}
		}
	}
	if anchorFloor < 0 {
		if currentFloor == 0 {
			return "现在是第 0 楼。前面没有更早的内容，不需要搜索历史。"
		}
		return fmt.Sprintf("现在是第 %d 楼。#0–#%d 的原文都在上文，没有更早的内容，不需要搜索历史。", currentFloor, currentFloor-1)
	}
	return fmt.Sprintf("现在是第 %d 楼。#0–#%d 已整理成摘要，#%d 起原文在上文。只有需要 #%d 及以前的细节时才用 history_search / history_read。",
		currentFloor, anchorFloor, anchorFloor+1, anchorFloor)
}

func buildHistory(branch []model.Message, regexes []model.RegexScript, macros Macros, eng *macro.Engine, sections Sections, floorOf func(m model.Message, branchIdx int) (int, bool), pruneFloor int) ([]llm.Message, error) {
	type indexedMsg struct {
		msg       model.Message
		branchIdx int
	}
	var candidates []indexedMsg
	for idx, m := range branch {
		if m.Role == "system" {
			continue
		}
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		candidates = append(candidates, indexedMsg{msg: m, branchIdx: idx})
	}
	if len(candidates) == 0 {
		return nil, errors.New("prompt: branch has no user or assistant messages")
	}

	// Never skip the trailing message (or the user message right before a trailing kw placeholder).
	keepFrom := len(candidates) - 1
	lastCand := candidates[len(candidates)-1].msg
	if lastCand.Role == "assistant" && lastCand.Content == "" && lastCand.ToolEvents != "" && len(candidates) >= 2 {
		keepFrom = len(candidates) - 2
	}
	turns := make([]indexedMsg, 0, len(candidates))
	for i, c := range candidates {
		if c.msg.IsHidden && i < keepFrom {
			continue
		}
		turns = append(turns, c)
	}
	if len(turns) == 0 {
		return nil, errors.New("prompt: branch has no user or assistant messages")
	}

	lastTurn := turns[len(turns)-1].msg
	hasTrailingPlaceholder := lastTurn.Role == "assistant" && lastTurn.Content == "" && lastTurn.ToolEvents != ""
	if lastTurn.Role != "user" && !hasTrailingPlaceholder {
		return nil, errors.New("prompt: last message in branch must be user")
	}
	if hasTrailingPlaceholder && (len(turns) < 2 || turns[len(turns)-2].msg.Role != "user") {
		return nil, errors.New("prompt: placeholder assistant must follow a user message")
	}

	userScripts := Select(regexes, 1, true)
	assistantScripts := Select(regexes, 2, true)

	out := make([]llm.Message, 0, len(turns)+1)
	if turns[0].msg.Role == "assistant" {
		out = append(out, llm.Message{
			Role:  "user",
			Parts: []llm.Part{{Text: StartNewChatPrompt}},
		})
		sections.add("history", StartNewChatPrompt)
	}

	// Exclude the synthetic trailing placeholder from regex depth calculation so user message stays depth 0.
	realCount := len(turns)
	if hasTrailingPlaceholder {
		realCount--
	}

	prevVisibleAssistantFloor := -1
	for i, item := range turns {
		m := item.msg
		curFloor, hasFloor := floorOf(m, item.branchIdx)
		depth := (realCount - 1) - i
		if depth < 0 {
			depth = 0
		}

		pruneStatePatch := pruneFloor >= 0 && hasFloor && m.ID > 0 && curFloor <= pruneFloor
		if m.Role == "assistant" && m.ToolEvents != "" {
			out = appendToolEventsReplay(out, string(m.ToolEvents), sections, pruneStatePatch)
			if m.Content == "" {
				continue
			}
		}

		text := string(m.Content)
		if m.Role == "user" {
			text = ApplyScripts(userScripts, text, depth, macros)
			text = eng.Eval(text, macro.EvalOptions{StaticOnly: true}).Text
			if hasFloor {
				if prevVisibleAssistantFloor >= 0 {
					text = fmt.Sprintf("[上一条回复 #%d，本条 #%d]\n%s", prevVisibleAssistantFloor, curFloor, text)
				} else {
					text = fmt.Sprintf("[本条 #%d]\n%s", curFloor, text)
				}
			}
			prevVisibleAssistantFloor = -1
		} else {
			text, _ = llm.StripThinking(text)
			text = stripEJSTagsOutsideCode(text)
			text = ApplyScripts(assistantScripts, text, depth, macros)
			text = eng.Eval(text, macro.EvalOptions{StaticOnly: true}).Text
			if hasFloor {
				prevVisibleAssistantFloor = curFloor
			}
		}
		out = append(out, llm.Message{
			Role:  m.Role,
			Parts: []llm.Part{{Text: text}},
		})
		sections.add("history", text)
	}
	return out, nil
}

func appendToolEventsReplay(out []llm.Message, raw string, sections Sections, pruneStatePatch bool) []llm.Message {
	var te llm.ToolEvents
	if err := json.Unmarshal([]byte(raw), &te); err != nil {
		slog.Warn("invalid ToolEvents JSON, skipping replay", "err", err)
		return out
	}
	toolEventCat := func(name string) string {
		if strings.HasPrefix(name, "lore_") {
			return "lore"
		}
		return "history"
	}
	for _, step := range te.Steps {
		filtered := memory.FilterToolStepForReplay(step, pruneStatePatch)
		if filtered == nil {
			continue
		}
		if len(filtered.Calls) > 0 {
			parts := make([]llm.Part, len(filtered.Calls))
			for i := range filtered.Calls {
				c := filtered.Calls[i]
				parts[i] = llm.Part{ToolCall: &c}
				sections.add(toolEventCat(c.Name), c.Name+string(c.Input))
			}
			out = append(out, llm.Message{
				Role:  "assistant",
				Parts: parts,
			})
		}
		if len(filtered.Results) > 0 {
			parts := make([]llm.Part, len(filtered.Results))
			for i := range filtered.Results {
				r := filtered.Results[i]
				parts[i] = llm.Part{ToolResult: &r}
				sections.add(toolEventCat(r.Name), r.Output)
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

func stripEJSTagsOutsideCode(s string) string {
	if !strings.Contains(s, "<%") {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	n := len(s)
	i := 0
	for i < n {
		// Fenced code block at start of line.
		if i == 0 || s[i-1] == '\n' {
			j := i
			for j < n && (s[j] == ' ' || s[j] == '\t') {
				j++
			}
			if strings.HasPrefix(s[j:], "```") {
				if nl := strings.IndexByte(s[j+3:], '\n'); nl >= 0 {
					searchFrom := j + 3 + nl + 1
					endIdx := -1
					pos := searchFrom
					for pos < n {
						k := pos
						for k < n && (s[k] == ' ' || s[k] == '\t') {
							k++
						}
						if strings.HasPrefix(s[k:], "```") {
							restStart := k + 3
							restEnd := restStart
							for restEnd < n && s[restEnd] != '\n' {
								restEnd++
							}
							if strings.TrimSpace(s[restStart:restEnd]) == "" {
								endIdx = restEnd
								if endIdx < n && s[endIdx] == '\n' {
									endIdx++
								}
								break
							}
						}
						nextNL := strings.IndexByte(s[pos:], '\n')
						if nextNL < 0 {
							break
						}
						pos += nextNL + 1
					}
					if endIdx < 0 {
						endIdx = n
					}
					out.WriteString(s[i:endIdx])
					i = endIdx
					continue
				}
			}
		}

		// Inline code span on single line.
		if s[i] == '`' {
			endTick := strings.IndexByte(s[i+1:], '`')
			nlIdx := strings.IndexByte(s[i+1:], '\n')
			if endTick >= 0 && (nlIdx < 0 || endTick < nlIdx) {
				end := i + 1 + endTick + 1
				out.WriteString(s[i:end])
				i = end
				continue
			}
		}

		// EJS block outside code.
		if strings.HasPrefix(s[i:], "<%") {
			if closeIdx := strings.Index(s[i+2:], "%>"); closeIdx >= 0 {
				i = i + 2 + closeIdx + 2
				continue
			}
		}

		out.WriteByte(s[i])
		i++
	}
	return out.String()
}
