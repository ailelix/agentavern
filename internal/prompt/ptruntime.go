package prompt

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/dlclark/regexp2"
	"github.com/dop251/goja"

	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/macro"
	"github.com/ailelix/AgenTavern/internal/model"
)

const (
	maxGetWIDepth  = 5
	maxPresetDepth = 10
)

// LoreSource returns the stable source identifier used for macro/pick seeding.
func LoreSource(le model.LoreEntry) string {
	if le.ID > 0 {
		return fmt.Sprintf("lore:%d", le.ID)
	}
	return "lore:" + le.Title
}

// PrepareLoreTemplateWithEngine strips PT decorators (preserving Body), evaluates macros
// using eng, and wraps @@private blocks when the entry contains EJS.
func PrepareLoreTemplateWithEngine(e model.LoreEntry, pt PTMeta, eng *macro.Engine) (expanded string, volatile bool, isEJS bool) {
	if eng == nil {
		eng = macro.New(macro.Env{})
	}
	res := eng.Eval(pt.Body, macro.EvalOptions{Source: LoreSource(e)})
	expanded = res.Text
	volatile = res.Volatile
	isEJS = e.HasEJS || hasEJS(expanded)
	if pt.Private && isEJS {
		expanded = "<% { %>" + expanded + "<% } %>"
	}
	return expanded, volatile, isEJS
}

// PrepareLoreTemplate strips PT decorators (preserving Body), wraps @@private blocks when EJS,
// and expands static/dynamic macros.
func PrepareLoreTemplate(e model.LoreEntry, pt PTMeta, macros StaticMacros) (expanded string, isEJS bool) {
	eng := macro.New(MacroEnvFrom(macros, nil, nil))
	expanded, _, isEJS = PrepareLoreTemplateWithEngine(e, pt, eng)
	return expanded, isEJS
}

// PTStickyInject represents a sticky injectPrompt entry persisted in chat variables (__pt_injects__).
type PTStickyInject struct {
	Key       string `json:"key"`
	UID       string `json:"uid,omitempty"`
	Prompt    string `json:"prompt"`
	Order     int    `json:"order"`
	Remaining int    `json:"remaining"`
}

type ptTurnInject struct {
	Key    string
	UID    string
	Prompt string
	Order  int
	Sticky int
	Seq    int
}

// PTInjectItem represents an active injectPrompt payload with optional placement metadata
// for deterministic sorting inside ④ Tail.
type PTInjectItem struct {
	Prompt   string
	Position string
	Depth    int
	Order    int
}

// PTTempRegexInfo exposes registered activateRegex metadata (stage/depth/sticky) for inspection.
type PTTempRegexInfo struct {
	UUID     string
	Stage    string
	MinDepth *int
	MaxDepth *int
	Sticky   int
	Order    int
}

type ptTempRegex struct {
	UUID     string
	re       *regexp2.Regexp
	replace  string
	repFn    goja.Callable
	global   bool
	order    int
	seq      int
	stage    string // "basic" | "generate" | "message" | "html" ("" defaults to "generate")
	minDepth *int
	maxDepth *int
	sticky   int
}

func (r ptTempRegex) matchesDepth(depth int) bool {
	if r.minDepth != nil && depth < *r.minDepth {
		return false
	}
	if r.maxDepth != nil && depth > *r.maxDepth {
		return false
	}
	return true
}

func (r ptTempRegex) matchesTailStage() bool {
	return r.stage == "" || r.stage == "generate" || r.stage == "basic"
}

func (r ptTempRegex) matchesRenderStage() bool {
	return r.stage == "message" || r.stage == "html" || r.stage == "basic"
}

// PTRuntime coordinates per-turn PT execution: preload, preprocessing, @@if evaluation,
// getwi, activewi, injectPrompt (with sticky), and activateRegex on a single ejs.Renderer.
type PTRuntime struct {
	Renderer *ejs.Renderer
	Books    map[uint64]string
	Lore     []model.LoreEntry
	Preset   []model.PresetEntry
	Macros   StaticMacros
	macroEng *macro.Engine

	metas            []PTMeta
	wiDepth          int
	presetDepth      int
	bookStack        []uint64
	preloaded        bool
	preprocessed     bool
	preRendered      map[uint64]string
	activatedIDs     []uint64
	activatedSet     map[uint64]bool
	ifCache          map[int]bool
	pulledInjectKeys map[string]bool

	carriedSticky []PTStickyInject
	turnInjects   []ptTurnInject
	tempRegexes   []ptTempRegex
}

// NewPTRuntime constructs a PTRuntime and registers getwi/activewi helpers on renderer.
// books maps lorebook ID to lorebook name for book-scoped getwi/activewi lookups.
func NewPTRuntime(renderer *ejs.Renderer, books map[uint64]string, lore []model.LoreEntry, macros StaticMacros) *PTRuntime {
	metas := make([]PTMeta, len(lore))
	for i, e := range lore {
		metas[i] = ParsePT(e.Title, e.Content)
	}
	rt := &PTRuntime{
		Renderer:         renderer,
		Books:            books,
		Lore:             lore,
		Macros:           macros,
		metas:            metas,
		preRendered:      make(map[uint64]string),
		activatedSet:     make(map[uint64]bool),
		ifCache:          make(map[int]bool),
		pulledInjectKeys: make(map[string]bool),
	}
	if renderer != nil {
		rt.attach()
	}
	return rt
}

// SetPreset attaches the active preset entries so getpreset/getPresetPrompt can expand macros and EJS.
func (rt *PTRuntime) SetPreset(preset []model.PresetEntry) {
	if rt == nil {
		return
	}
	rt.Preset = preset
}

// SetMacroEngine replaces the macro.Engine used by PTRuntime when evaluating lore templates.
func (rt *PTRuntime) SetMacroEngine(eng *macro.Engine) {
	if rt == nil {
		return
	}
	rt.macroEng = eng
}

// MacroEngine returns the PTRuntime's macro.Engine, lazily initializing one from
// rt.Macros and rt.Renderer.Env() if unset.
func (rt *PTRuntime) MacroEngine() *macro.Engine {
	if rt == nil {
		return nil
	}
	if rt.macroEng == nil {
		rt.macroEng = macro.New(MacroEnvFrom(rt.Macros, nil, rt.Renderer))
	}
	return rt.macroEng
}

func (rt *PTRuntime) attach() {
	_ = rt.Renderer.SetGlobal("__getwiGo", func(book, kind, strVal string, numVal int, flags string, data map[string]any) string {
		return rt.evalGetWI(book, kind, strVal, numVal, flags, data)
	})
	_ = rt.Renderer.SetGlobal("__activewiGo", func(book, kind, strVal string, numVal int, flags string, force bool) any {
		return rt.evalActiveWI(book, kind, strVal, numVal, flags, force)
	})
	_ = rt.Renderer.SetGlobal("__getWorldInfoDataGo", func(book, kind, strVal string, numVal int, flags string) any {
		return rt.evalGetWIData(book, kind, strVal, numVal, flags)
	})
	_ = rt.Renderer.SetGlobal("__getWorldInfoActivatedDataGo", func() []map[string]any {
		return rt.evalGetActivatedWIData()
	})
	_ = rt.Renderer.SetGlobal("__getEnabledWorldInfoEntriesGo", func(book string) []map[string]any {
		return rt.evalGetEnabledWIEntries(book)
	})
	_ = rt.Renderer.SetGlobal("__activateWorldInfoByKeywordsGo", func(text string, opts map[string]any) []map[string]any {
		return rt.evalActivateWIByKeywords(text, opts)
	})
	_ = rt.Renderer.SetGlobal("__selectActivatedEntriesGo", func(entries any, opts map[string]any) []map[string]any {
		return rt.evalSelectActivatedEntries(entries, opts)
	})
	_ = rt.Renderer.SetGlobal("__getpresetGo", func(idOrName string) (string, error) {
		return rt.evalGetPreset(idOrName)
	})
	_ = rt.Renderer.SetGlobal("__injectPromptGo", func(key, content string, order, sticky int, uid string) {
		rt.addTurnInject(key, content, order, sticky, uid)
	})
	_ = rt.Renderer.SetGlobal("__getInjectedGo", func(key string) []string {
		return rt.getInjectedForKey(key)
	})
	_ = rt.Renderer.SetGlobal("__hasInjectedGo", func(key string) bool {
		return rt.hasInjectedForKey(key)
	})
	_ = rt.Renderer.SetGlobal("__activateRegexGo", func(call goja.FunctionCall) goja.Value {
		rt.registerTempRegex(call)
		return goja.Undefined()
	})
	_ = rt.Renderer.RunSetup(ptRuntimeSetupJS)
}

// LoadStickyFromVars parses persisted __pt_injects__ from chat variables.
func (rt *PTRuntime) LoadStickyFromVars(chatVars map[string]any) {
	if rt == nil || len(chatVars) == 0 {
		return
	}
	raw, ok := chatVars["__pt_injects__"]
	if !ok || raw == nil {
		return
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return
	}
	var list []PTStickyInject
	if err := json.Unmarshal(b, &list); err != nil {
		return
	}
	rt.carriedSticky = nil
	for _, it := range list {
		if it.Remaining > 0 && it.Prompt != "" {
			rt.carriedSticky = append(rt.carriedSticky, it)
		}
	}
}

func (rt *PTRuntime) addTurnInject(key, content string, order, sticky int, uid string) {
	if rt == nil {
		return
	}
	rt.turnInjects = append(rt.turnInjects, ptTurnInject{
		Key:    key,
		UID:    uid,
		Prompt: content,
		Order:  order,
		Sticky: sticky,
		Seq:    len(rt.turnInjects),
	})
}

func injectIdentity(key, uid string, seq int) string {
	if uid != "" {
		return key + "\x00uid:" + uid
	}
	return fmt.Sprintf("%s\x00seq:%d", key, seq)
}

func (rt *PTRuntime) effectiveInjects() []ptTurnInject {
	if rt == nil {
		return nil
	}
	byKeyUID := make(map[string]int)
	var out []ptTurnInject

	for i, s := range rt.carriedSticky {
		if s.Remaining <= 0 || strings.TrimSpace(s.Prompt) == "" {
			continue
		}
		item := ptTurnInject{
			Key:    s.Key,
			UID:    s.UID,
			Prompt: s.Prompt,
			Order:  s.Order,
			Seq:    i,
		}
		if s.UID != "" {
			byKeyUID[s.Key+"\x00"+s.UID] = len(out)
		}
		out = append(out, item)
	}

	offset := len(rt.carriedSticky)
	for _, inj := range rt.turnInjects {
		if strings.TrimSpace(inj.Prompt) == "" {
			continue
		}
		inj.Seq += offset
		if inj.UID != "" {
			k := inj.Key + "\x00" + inj.UID
			if prevIdx, exists := byKeyUID[k]; exists {
				out[prevIdx] = inj
				continue
			}
			byKeyUID[k] = len(out)
		}
		out = append(out, inj)
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].Seq < out[j].Seq
	})
	return out
}

func (rt *PTRuntime) hasInjectedForKey(key string) bool {
	for _, inj := range rt.effectiveInjects() {
		if inj.Key == key {
			return true
		}
	}
	return false
}

func (rt *PTRuntime) getInjectedForKey(key string) []string {
	var out []string
	for _, inj := range rt.effectiveInjects() {
		if inj.Key == key {
			out = append(out, inj.Prompt)
		}
	}
	if len(out) > 0 && rt.pulledInjectKeys != nil {
		rt.pulledInjectKeys[key] = true
	}
	return out
}

// TailInjectPrompts returns unconsumed active injectPrompt payloads ordered by Order for ④.
// Keys explicitly pulled via getPromptsInjected(key) during this turn are omitted to avoid duplication.
func (rt *PTRuntime) TailInjectPrompts() []string {
	items := rt.TailInjectItems()
	if len(items) == 0 {
		return nil
	}
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Prompt
	}
	return out
}

// TailInjectItems returns unconsumed active injectPrompt entries with ordering metadata for ④ Tail.
func (rt *PTRuntime) TailInjectItems() []PTInjectItem {
	injects := rt.effectiveInjects()
	if len(injects) == 0 {
		return nil
	}
	out := make([]PTInjectItem, 0, len(injects))
	for _, inj := range injects {
		if rt.pulledInjectKeys[inj.Key] {
			continue
		}
		out = append(out, PTInjectItem{
			Prompt: inj.Prompt,
			Order:  inj.Order,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// NextStickyInjects computes the updated __pt_injects__ slice to persist after this turn:
// carried items decrement Remaining by 1 (pruned at 0), and newly injected sticky>0 items are recorded.
func (rt *PTRuntime) NextStickyInjects() []PTStickyInject {
	if rt == nil {
		return nil
	}
	var out []PTStickyInject
	byUID := make(map[string]int)

	for _, s := range rt.carriedSticky {
		nextRem := s.Remaining - 1
		if nextRem <= 0 || strings.TrimSpace(s.Prompt) == "" {
			continue
		}
		s.Remaining = nextRem
		if s.UID != "" {
			byUID[s.Key+"\x00"+s.UID] = len(out)
		}
		out = append(out, s)
	}

	for _, inj := range rt.turnInjects {
		if inj.Sticky <= 0 || strings.TrimSpace(inj.Prompt) == "" {
			continue
		}
		entry := PTStickyInject{
			Key:       inj.Key,
			UID:       inj.UID,
			Prompt:    inj.Prompt,
			Order:     inj.Order,
			Remaining: inj.Sticky,
		}
		if inj.UID != "" {
			k := inj.Key + "\x00" + inj.UID
			if idx, ok := byUID[k]; ok {
				out[idx] = entry
				continue
			}
			byUID[k] = len(out)
		}
		out = append(out, entry)
	}
	return out
}

func (rt *PTRuntime) registerTempRegex(call goja.FunctionCall) {
	if len(call.Arguments) < 2 {
		return
	}
	patArg := call.Arguments[0]
	repArg := call.Arguments[1]

	var pattern, flags string
	if patArg != nil && !goja.IsUndefined(patArg) && !goja.IsNull(patArg) {
		if obj, ok := patArg.(*goja.Object); ok && obj.ClassName() == "RegExp" {
			if src := obj.Get("source"); src != nil {
				pattern = src.String()
			}
			if fl := obj.Get("flags"); fl != nil {
				flags = fl.String()
			}
		} else {
			pattern, flags = parseFindRegex(patArg.String())
		}
	}
	if pattern == "" {
		return
	}

	var opts regexp2.RegexOptions
	var global bool
	for i := 0; i < len(flags); i++ {
		switch flags[i] {
		case 'g':
			global = true
		case 'i':
			opts |= regexp2.IgnoreCase
		case 'm':
			opts |= regexp2.Multiline
		case 's':
			opts |= regexp2.Singleline
		}
	}
	re, err := regexp2.Compile(pattern, opts)
	if err != nil {
		slog.Warn("pt activateRegex invalid pattern", "pattern", pattern, "err", err)
		return
	}
	re.MatchTimeout = regexMatchTimeout

	order := 100
	var uuid, stage string
	var minDepth, maxDepth *int
	var sticky int
	if len(call.Arguments) >= 3 && call.Arguments[2] != nil && !goja.IsUndefined(call.Arguments[2]) && !goja.IsNull(call.Arguments[2]) {
		if optsMap, ok := call.Arguments[2].Export().(map[string]any); ok {
			if n, ok := toIntOption(optsMap["order"]); ok {
				order = n
			}
			if u, ok := optsMap["uuid"].(string); ok {
				uuid = u
			}
			if s, ok := optsMap["stage"].(string); ok {
				switch strings.ToLower(strings.TrimSpace(s)) {
				case "basic", "generate", "message", "html":
					stage = strings.ToLower(strings.TrimSpace(s))
				}
			}
			if st, ok := toIntOption(optsMap["sticky"]); ok && st > 0 {
				sticky = st
			}
			if d, ok := optsMap["depth"]; ok && d != nil {
				if n, ok := toIntOption(d); ok {
					minDepth = intPtrVal(n)
					maxDepth = intPtrVal(n)
				} else if dm, ok := d.(map[string]any); ok {
					if n, ok := toIntOption(dm["min"]); ok {
						minDepth = intPtrVal(n)
					}
					if n, ok := toIntOption(dm["max"]); ok {
						maxDepth = intPtrVal(n)
					}
				}
			}
			if n, ok := toIntOption(optsMap["minDepth"]); ok {
				minDepth = intPtrVal(n)
			} else if n, ok := toIntOption(optsMap["min_depth"]); ok {
				minDepth = intPtrVal(n)
			}
			if n, ok := toIntOption(optsMap["maxDepth"]); ok {
				maxDepth = intPtrVal(n)
			} else if n, ok := toIntOption(optsMap["max_depth"]); ok {
				maxDepth = intPtrVal(n)
			}
		}
	}

	var repStr string
	var repFn goja.Callable
	if fn, ok := goja.AssertFunction(repArg); ok {
		repFn = fn
	} else if repArg != nil && !goja.IsUndefined(repArg) && !goja.IsNull(repArg) {
		repStr = repArg.String()
	}

	item := ptTempRegex{
		UUID:     uuid,
		re:       re,
		replace:  repStr,
		repFn:    repFn,
		global:   global,
		order:    order,
		seq:      len(rt.tempRegexes),
		stage:    stage,
		minDepth: minDepth,
		maxDepth: maxDepth,
		sticky:   sticky,
	}
	if uuid != "" {
		for i := range rt.tempRegexes {
			if rt.tempRegexes[i].UUID == uuid {
				item.seq = rt.tempRegexes[i].seq
				rt.tempRegexes[i] = item
				return
			}
		}
	}
	rt.tempRegexes = append(rt.tempRegexes, item)
}

func intPtrVal(v int) *int { return &v }

func toIntOption(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case float32:
		return int(n), true
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

func toBoolOption(v any) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}

// TempRegexes returns a copy of registered activateRegex rule metadata (stage/depth/sticky).
func (rt *PTRuntime) TempRegexes() []PTTempRegexInfo {
	if rt == nil || len(rt.tempRegexes) == 0 {
		return nil
	}
	out := make([]PTTempRegexInfo, len(rt.tempRegexes))
	for i, r := range rt.tempRegexes {
		stage := r.stage
		if stage == "" {
			stage = "generate"
		}
		var minD, maxD *int
		if r.minDepth != nil {
			v := *r.minDepth
			minD = &v
		}
		if r.maxDepth != nil {
			v := *r.maxDepth
			maxD = &v
		}
		out[i] = PTTempRegexInfo{
			UUID:     r.UUID,
			Stage:    stage,
			MinDepth: minD,
			MaxDepth: maxD,
			Sticky:   r.sticky,
			Order:    r.order,
		}
	}
	return out
}

func (rt *PTRuntime) applyTempRegexList(rules []ptTempRegex, text string) string {
	if len(rules) == 0 || text == "" {
		return text
	}
	sort.SliceStable(rules, func(i, j int) bool {
		if rules[i].order != rules[j].order {
			return rules[i].order < rules[j].order
		}
		return rules[i].seq < rules[j].seq
	})

	out := text
	for _, r := range rules {
		count := 1
		if r.global {
			count = -1
		}
		replaced, err := r.re.ReplaceFunc(out, func(m regexp2.Match) string {
			if r.repFn != nil {
				groups := m.Groups()
				args := make([]goja.Value, 0, len(groups))
				for _, g := range groups {
					args = append(args, rt.Renderer.ToValue(g.String()))
				}
				res, fnErr := r.repFn(goja.Undefined(), args...)
				if fnErr != nil || res == nil || goja.IsUndefined(res) || goja.IsNull(res) {
					return m.String()
				}
				return res.String()
			}
			return expandReplacement(r.replace, &m, m.String(), nil)
		}, 0, count)
		if err != nil {
			slog.Warn("pt activateRegex execution failed", "err", err)
			continue
		}
		out = replaced
	}
	return out
}

// ApplyTailRegexes executes temporary activateRegex rules targeting generation/basic stages
// against the assembled ④ Tail text.
func (rt *PTRuntime) ApplyTailRegexes(tail string) string {
	if rt == nil || len(rt.tempRegexes) == 0 || tail == "" {
		return tail
	}
	var rules []ptTempRegex
	for _, r := range rt.tempRegexes {
		if r.matchesTailStage() {
			rules = append(rules, r)
		}
	}
	if len(rules) == 0 {
		return tail
	}
	out := rt.applyTempRegexList(rules, tail)
	slog.Info("pt activateRegex applied to tail", "rules", len(rules))
	return out
}

// ApplyRenderRegexes executes temporary activateRegex rules targeting message/html/basic stages
// whose depth constraint matches depth against rendered output text.
func (rt *PTRuntime) ApplyRenderRegexes(text string, depth int) string {
	if rt == nil || len(rt.tempRegexes) == 0 || text == "" {
		return text
	}
	var rules []ptTempRegex
	for _, r := range rt.tempRegexes {
		if r.matchesRenderStage() && r.matchesDepth(depth) {
			rules = append(rules, r)
		}
	}
	if len(rules) == 0 {
		return text
	}
	return rt.applyTempRegexList(rules, text)
}

// CompileCaseInsensitiveRegex compiles pattern with regexp2.IgnoreCase and 200ms timeout.
func CompileCaseInsensitiveRegex(pattern string) (*regexp2.Regexp, error) {
	re, err := regexp2.Compile(pattern, regexp2.IgnoreCase)
	if err != nil {
		return nil, err
	}
	re.MatchTimeout = regexMatchTimeout
	return re, nil
}

// FormatMatchedRole normalizes message role for PT matched_message_role.
func FormatMatchedRole(role string) string {
	switch role {
	case "user", "assistant", "system":
		return role
	default:
		return strconv.Quote(role)
	}
}

// MetaAt returns the parsed PTMeta for lore[idx].
func (rt *PTRuntime) MetaAt(idx int) PTMeta {
	if idx >= 0 && idx < len(rt.metas) {
		return rt.metas[idx]
	}
	return PTMeta{}
}

// ActivatedIDs returns the entry IDs activated via activewi in call order.
func (rt *PTRuntime) ActivatedIDs() []uint64 {
	if rt == nil {
		return nil
	}
	return slices.Clone(rt.activatedIDs)
}

// IsActivated reports whether entryID was activated by activewi in this turn.
func (rt *PTRuntime) IsActivated(entryID uint64) bool {
	return rt != nil && rt.activatedSet[entryID]
}

// MarkActivated records entryID as activated (for example by keyword/activewi before Build).
func (rt *PTRuntime) MarkActivated(entryID uint64) {
	if rt == nil || entryID == 0 || rt.activatedSet[entryID] {
		return
	}
	rt.activatedSet[entryID] = true
	rt.activatedIDs = append(rt.activatedIDs, entryID)
}

// PreprocessedOutput returns cached @@preprocessing output for entryID if already executed.
func (rt *PTRuntime) PreprocessedOutput(entryID uint64) (string, bool) {
	if rt == nil {
		return "", false
	}
	s, ok := rt.preRendered[entryID]
	return s, ok
}

// EvalIf evaluates and caches @@if for lore[idx]. Entries without @@if return true.
func (rt *PTRuntime) EvalIf(idx int) bool {
	if idx < 0 || idx >= len(rt.metas) {
		return true
	}
	expr := rt.metas[idx].IfExpr
	if expr == "" {
		return true
	}
	if cached, ok := rt.ifCache[idx]; ok {
		return cached
	}
	if rt.Renderer == nil {
		rt.ifCache[idx] = false
		return false
	}
	ok, err := rt.Renderer.EvalBool(expr)
	if err != nil {
		slog.Warn("pt @@if evaluation failed", "title", rt.Lore[idx].Title, "expr", expr, "err", err)
		rt.ifCache[idx] = false
		return false
	}
	rt.ifCache[idx] = ok
	return ok
}

// RunPreload executes @@preload and @@only_preload entries once before other rendering.
func (rt *PTRuntime) RunPreload() {
	if rt == nil || rt.Renderer == nil || rt.preloaded {
		return
	}
	rt.preloaded = true

	var indices []int
	for i, e := range rt.Lore {
		pt := rt.metas[i]
		if pt.DontPreload || pt.Render || pt.Initial {
			continue
		}
		if !(pt.Preload || pt.OnlyPreload) {
			continue
		}
		if !pt.IsEnabled(e.Enabled) {
			continue
		}
		indices = append(indices, i)
	}
	sort.SliceStable(indices, func(a, b int) bool {
		ia, ib := indices[a], indices[b]
		if rt.Lore[ia].Order != rt.Lore[ib].Order {
			return rt.Lore[ia].Order < rt.Lore[ib].Order
		}
		return rt.Lore[ia].ID < rt.Lore[ib].ID
	})

	for _, i := range indices {
		if !rt.EvalIf(i) {
			continue
		}
		e := rt.Lore[i]
		expanded, _, isEJS := PrepareLoreTemplateWithEngine(e, rt.metas[i], rt.MacroEngine())
		if isEJS {
			if _, err := rt.Renderer.Render(expanded); err != nil {
				slog.Warn("pt preload render failed", "title", e.Title, "entry_id", e.ID, "err", err)
			}
		}
	}
}

// RunPreprocessing executes @@preprocessing / [Preprocessing] entries before keyword scanning,
// caches their rendered output for constant entries, and returns the combined text to append
// to the keyword scan buffer.
func (rt *PTRuntime) RunPreprocessing() string {
	if rt == nil || rt.Renderer == nil {
		return ""
	}
	if rt.preprocessed {
		var parts []string
		for _, e := range rt.Lore {
			if s, ok := rt.preRendered[e.ID]; ok && strings.TrimSpace(s) != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	}
	rt.preprocessed = true
	rt.RunPreload()

	var indices []int
	for i, e := range rt.Lore {
		pt := rt.metas[i]
		if !pt.Preprocess || pt.Render || pt.Initial || pt.OnlyPreload || pt.DontActivate {
			continue
		}
		if !pt.IsEnabled(e.Enabled) {
			continue
		}
		indices = append(indices, i)
	}
	sort.SliceStable(indices, func(a, b int) bool {
		ia, ib := indices[a], indices[b]
		if rt.Lore[ia].Order != rt.Lore[ib].Order {
			return rt.Lore[ia].Order < rt.Lore[ib].Order
		}
		return rt.Lore[ia].ID < rt.Lore[ib].ID
	})

	var outputs []string
	for _, i := range indices {
		if !rt.EvalIf(i) {
			continue
		}
		e := rt.Lore[i]
		expanded, _, isEJS := PrepareLoreTemplateWithEngine(e, rt.metas[i], rt.MacroEngine())
		rendered := expanded
		if isEJS {
			out, err := rt.Renderer.Render(expanded)
			if err != nil {
				slog.Warn("pt preprocessing render failed", "title", e.Title, "entry_id", e.ID, "err", err)
				out = ""
			}
			rendered = out
		}
		if e.ID > 0 {
			rt.preRendered[e.ID] = rendered
		}
		if strings.TrimSpace(rendered) != "" {
			outputs = append(outputs, rendered)
		}
	}
	return strings.Join(outputs, "\n")
}

func (rt *PTRuntime) findLoreEntryIn(matchesBook func(model.LoreEntry) bool, kind, strVal string, numVal int, flags string) (int, bool) {
	switch kind {
	case "uid":
		for i, e := range rt.Lore {
			if matchesBook(e) && e.SourceUID == numVal {
				return i, true
			}
		}
		if numVal > 0 {
			for i, e := range rt.Lore {
				if matchesBook(e) && e.ID == uint64(numVal) {
					return i, true
				}
			}
		}
	case "regex":
		var opts regexp2.RegexOptions
		if strings.ContainsRune(flags, 'i') {
			opts |= regexp2.IgnoreCase
		}
		if strings.ContainsRune(flags, 'm') {
			opts |= regexp2.Multiline
		}
		if strings.ContainsRune(flags, 's') {
			opts |= regexp2.Singleline
		}
		re, err := regexp2.Compile(strVal, opts)
		if err != nil {
			slog.Warn("pt invalid regex in getwi/activewi", "pattern", strVal, "err", err)
			return -1, false
		}
		re.MatchTimeout = regexMatchTimeout
		for i, e := range rt.Lore {
			if !matchesBook(e) {
				continue
			}
			matched, err := re.MatchString(e.Title)
			if err == nil && matched {
				return i, true
			}
		}
	default: // "title"
		for i, e := range rt.Lore {
			if matchesBook(e) && e.Title == strVal {
				return i, true
			}
		}
	}
	return -1, false
}

func (rt *PTRuntime) findLoreEntry(book, kind, strVal string, numVal int, flags string) (int, bool) {
	if book != "" {
		return rt.findLoreEntryIn(func(e model.LoreEntry) bool {
			return rt.Books != nil && rt.Books[e.LorebookID] == book
		}, kind, strVal, numVal, flags)
	}
	// During nested getwi rendering, prefer the current lorebook before scanning all bound books.
	if n := len(rt.bookStack); n > 0 {
		curBookID := rt.bookStack[n-1]
		if idx, ok := rt.findLoreEntryIn(func(e model.LoreEntry) bool {
			return e.LorebookID == curBookID
		}, kind, strVal, numVal, flags); ok {
			return idx, true
		}
	}
	return rt.findLoreEntryIn(func(model.LoreEntry) bool {
		return true
	}, kind, strVal, numVal, flags)
}

func loreEntryToWorldInfoData(e model.LoreEntry) map[string]any {
	keys := e.Keys
	if keys == nil {
		keys = []string{}
	}
	secKeys := e.SecondaryKeys
	if secKeys == nil {
		secKeys = []string{}
	}
	m := map[string]any{
		"uid":          e.SourceUID,
		"comment":      e.Title,
		"key":          slices.Clone(keys),
		"keysecondary": slices.Clone(secKeys),
		"content":      e.Content,
		"constant":     e.Constant,
		"disable":      !e.Enabled,
		"enabled":      e.Enabled,
		"order":        e.Order,
		"position":     e.Position,
		"zone":         e.Zone,
		"depth":        4,
		"role":         0,
		"selective":    len(secKeys) > 0,
	}
	if cfg := e.STConfig; cfg != nil {
		if cfg.Depth != nil {
			m["depth"] = *cfg.Depth
		}
		if cfg.Role != nil {
			m["role"] = *cfg.Role
		}
		if cfg.Selective != nil {
			m["selective"] = *cfg.Selective
		}
		if cfg.SelectiveLogic != nil {
			m["selectiveLogic"] = *cfg.SelectiveLogic
		}
		if cfg.Probability != nil {
			m["probability"] = *cfg.Probability
		}
		if cfg.UseProbability != nil {
			m["useProbability"] = *cfg.UseProbability
		}
		if cfg.Group != "" {
			m["group"] = cfg.Group
		}
		if cfg.GroupOverride != nil {
			m["groupOverride"] = *cfg.GroupOverride
		}
		if cfg.GroupWeight != nil {
			m["groupWeight"] = *cfg.GroupWeight
		}
		if cfg.ScanDepth != nil {
			m["scanDepth"] = *cfg.ScanDepth
		}
		if cfg.CaseSensitive != nil {
			m["caseSensitive"] = *cfg.CaseSensitive
		}
		if cfg.MatchWholeWords != nil {
			m["matchWholeWords"] = *cfg.MatchWholeWords
		}
		if cfg.UseRegex != nil {
			m["useRegex"] = *cfg.UseRegex
		}
		if cfg.ExcludeRecursion != nil {
			m["excludeRecursion"] = *cfg.ExcludeRecursion
		}
		if cfg.PreventRecursion != nil {
			m["preventRecursion"] = *cfg.PreventRecursion
		}
		if cfg.DelayUntilRecursion != nil {
			m["delayUntilRecursion"] = *cfg.DelayUntilRecursion
		}
		if cfg.Sticky != nil {
			m["sticky"] = *cfg.Sticky
		}
		if cfg.Cooldown != nil {
			m["cooldown"] = *cfg.Cooldown
		}
		if cfg.Delay != nil {
			m["delay"] = *cfg.Delay
		}
		if cfg.Triggers != nil {
			m["triggers"] = slices.Clone(cfg.Triggers)
		}
		if cfg.OutletName != "" {
			m["outletName"] = cfg.OutletName
		}
		if cfg.IgnoreBudget != nil {
			m["ignoreBudget"] = *cfg.IgnoreBudget
		}
		if cfg.Vectorized != nil {
			m["vectorized"] = *cfg.Vectorized
		}
	}
	return m
}

func (rt *PTRuntime) evalGetWI(book, kind, strVal string, numVal int, flags string, data map[string]any) string {
	if rt.wiDepth >= maxGetWIDepth {
		slog.Warn("pt getwi max recursion depth exceeded", "depth", rt.wiDepth, "target", strVal)
		return ""
	}
	idx, ok := rt.findLoreEntry(book, kind, strVal, numVal, flags)
	if !ok {
		return ""
	}
	e := rt.Lore[idx]
	pt := rt.metas[idx]

	rt.wiDepth++
	rt.bookStack = append(rt.bookStack, e.LorebookID)
	defer func() {
		rt.bookStack = rt.bookStack[:len(rt.bookStack)-1]
		rt.wiDepth--
	}()

	expanded, _, isEJS := PrepareLoreTemplateWithEngine(e, pt, rt.MacroEngine())
	if !isEJS && len(data) == 0 {
		return expanded
	}
	if rt.Renderer == nil {
		return expanded
	}
	out, err := rt.Renderer.RenderNested(expanded, data)
	if err != nil {
		slog.Warn("pt getwi render failed", "title", e.Title, "entry_id", e.ID, "err", err)
		return ""
	}
	return out
}

func (rt *PTRuntime) evalActiveWI(book, kind, strVal string, numVal int, flags string, force bool) any {
	idx, ok := rt.findLoreEntry(book, kind, strVal, numVal, flags)
	if !ok {
		return nil
	}
	e := rt.Lore[idx]
	pt := rt.metas[idx]
	if pt.DontActivate || pt.Render || pt.Initial || pt.OnlyPreload {
		return nil
	}
	if !pt.IsEnabled(e.Enabled) && !force {
		return nil
	}
	if e.ID > 0 {
		rt.MarkActivated(e.ID)
	}
	data := loreEntryToWorldInfoData(e)
	data["content"] = pt.Body
	return data
}

func (rt *PTRuntime) evalGetWIData(book, kind, strVal string, numVal int, flags string) any {
	idx, ok := rt.findLoreEntry(book, kind, strVal, numVal, flags)
	if !ok {
		return nil
	}
	return loreEntryToWorldInfoData(rt.Lore[idx])
}

func (rt *PTRuntime) evalGetActivatedWIData() []map[string]any {
	out := make([]map[string]any, 0, len(rt.activatedIDs))
	if len(rt.activatedIDs) == 0 {
		return out
	}
	byID := make(map[uint64]model.LoreEntry, len(rt.Lore))
	for _, e := range rt.Lore {
		if e.ID > 0 {
			byID[e.ID] = e
		}
	}
	for _, id := range rt.activatedIDs {
		if e, ok := byID[id]; ok {
			out = append(out, loreEntryToWorldInfoData(e))
		}
	}
	return out
}

func (rt *PTRuntime) evalGetEnabledWIEntries(book string) []map[string]any {
	out := make([]map[string]any, 0)
	for _, e := range rt.Lore {
		if !e.Enabled {
			continue
		}
		if book != "" && (rt.Books == nil || rt.Books[e.LorebookID] != book) {
			continue
		}
		out = append(out, loreEntryToWorldInfoData(e))
	}
	return out
}

func (rt *PTRuntime) allowedBookSet(opts map[string]any) map[string]bool {
	if len(opts) == 0 {
		return nil
	}
	var set map[string]bool
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if set == nil {
			set = make(map[string]bool)
		}
		set[name] = true
	}
	if b, ok := opts["book"].(string); ok {
		add(b)
	}
	switch raw := opts["books"].(type) {
	case string:
		add(raw)
	case []string:
		for _, s := range raw {
			add(s)
		}
	case []any:
		for _, item := range raw {
			if s, ok := item.(string); ok {
				add(s)
			}
		}
	}
	return set
}

func matchesAnyPrimaryKey(text, lowerText string, keys []string) bool {
	for _, rawKey := range keys {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			continue
		}
		if strings.HasPrefix(key, "/") && strings.LastIndexByte(key, '/') > 0 {
			pat, flags := parseFindRegex(key)
			var ropts regexp2.RegexOptions
			for i := 0; i < len(flags); i++ {
				switch flags[i] {
				case 'i':
					ropts |= regexp2.IgnoreCase
				case 'm':
					ropts |= regexp2.Multiline
				case 's':
					ropts |= regexp2.Singleline
				}
			}
			re, err := regexp2.Compile(pat, ropts)
			if err != nil {
				continue
			}
			re.MatchTimeout = regexMatchTimeout
			if ok, err := re.MatchString(text); err == nil && ok {
				return true
			}
			continue
		}
		if strings.Contains(lowerText, strings.ToLower(key)) {
			return true
		}
	}
	return false
}

// evalActivateWIByKeywords scans only the current chat's bound rt.Lore (ADR-0004)
// using simple primary keyword matching. Unsupported ST options (selectiveLogic,
// scanDepth, probability, vectorized, triggers, global books) are safely ignored.
func (rt *PTRuntime) evalActivateWIByKeywords(text string, opts map[string]any) []map[string]any {
	out := make([]map[string]any, 0)
	if rt == nil || strings.TrimSpace(text) == "" || len(rt.Lore) == 0 {
		return out
	}
	books := rt.allowedBookSet(opts)
	force, _ := toBoolOption(opts["force"])
	doActivate := true
	if v, ok := toBoolOption(opts["activate"]); ok {
		doActivate = v
	}
	lowerText := strings.ToLower(text)

	var matchedIdx []int
	for i, e := range rt.Lore {
		pt := rt.metas[i]
		if pt.DontActivate || pt.Render || pt.Initial || pt.OnlyPreload || pt.Activate || e.Constant {
			continue
		}
		if !pt.IsEnabled(e.Enabled) && !force {
			continue
		}
		if books != nil && (rt.Books == nil || !books[rt.Books[e.LorebookID]]) {
			continue
		}
		if !matchesAnyPrimaryKey(text, lowerText, e.Keys) {
			continue
		}
		matchedIdx = append(matchedIdx, i)
	}
	sort.SliceStable(matchedIdx, func(a, b int) bool {
		ia, ib := matchedIdx[a], matchedIdx[b]
		if rt.Lore[ia].Order != rt.Lore[ib].Order {
			return rt.Lore[ia].Order < rt.Lore[ib].Order
		}
		return rt.Lore[ia].ID < rt.Lore[ib].ID
	})
	for _, i := range matchedIdx {
		e := rt.Lore[i]
		if doActivate && e.ID > 0 {
			rt.MarkActivated(e.ID)
		}
		data := loreEntryToWorldInfoData(e)
		data["content"] = rt.metas[i].Body
		out = append(out, data)
	}
	return out
}

// evalSelectActivatedEntries resolves candidate entries strictly against the current
// chat's bound rt.Lore (ADR-0004). Unsupported ST extension options are ignored safely.
func (rt *PTRuntime) evalSelectActivatedEntries(entries any, opts map[string]any) []map[string]any {
	out := make([]map[string]any, 0)
	if rt == nil || len(rt.Lore) == 0 {
		return out
	}
	books := rt.allowedBookSet(opts)
	doActivate := true
	if v, ok := toBoolOption(opts["activate"]); ok {
		doActivate = v
	}
	limit := 0
	if n, ok := toIntOption(opts["limit"]); ok && n > 0 {
		limit = n
	} else if n, ok := toIntOption(opts["max"]); ok && n > 0 {
		limit = n
	}

	seen := make(map[int]bool)
	var pickedIdx []int
	addIdx := func(idx int) {
		if idx < 0 || idx >= len(rt.Lore) || seen[idx] {
			return
		}
		e := rt.Lore[idx]
		pt := rt.metas[idx]
		if pt.DontActivate || pt.Render || pt.Initial || pt.OnlyPreload {
			return
		}
		if books != nil && (rt.Books == nil || !books[rt.Books[e.LorebookID]]) {
			return
		}
		seen[idx] = true
		pickedIdx = append(pickedIdx, idx)
	}

	resolveRef := func(ref any) {
		switch v := ref.(type) {
		case string:
			if idx, ok := rt.findLoreEntry("", "title", v, 0, ""); ok {
				addIdx(idx)
			}
		case int, int32, int64, float64:
			if n, ok := toIntOption(v); ok {
				if idx, ok := rt.findLoreEntry("", "uid", "", n, ""); ok {
					addIdx(idx)
				}
			}
		case map[string]any:
			book, _ := v["book"].(string)
			if uid, ok := toIntOption(v["uid"]); ok {
				if idx, ok := rt.findLoreEntry(book, "uid", "", uid, ""); ok {
					addIdx(idx)
					return
				}
			}
			if id, ok := toIntOption(v["id"]); ok && id > 0 {
				for i, e := range rt.Lore {
					if e.ID == uint64(id) {
						addIdx(i)
						return
					}
				}
			}
			if title, ok := v["comment"].(string); ok && title != "" {
				if idx, ok := rt.findLoreEntry(book, "title", title, 0, ""); ok {
					addIdx(idx)
					return
				}
			}
			if title, ok := v["title"].(string); ok && title != "" {
				if idx, ok := rt.findLoreEntry(book, "title", title, 0, ""); ok {
					addIdx(idx)
					return
				}
			}
		}
	}

	switch list := entries.(type) {
	case nil:
		for _, id := range rt.activatedIDs {
			for i, e := range rt.Lore {
				if e.ID == id {
					addIdx(i)
					break
				}
			}
		}
	case []any:
		for _, ref := range list {
			resolveRef(ref)
		}
	case []map[string]any:
		for _, ref := range list {
			resolveRef(ref)
		}
	case []string:
		for _, ref := range list {
			resolveRef(ref)
		}
	default:
		resolveRef(entries)
	}

	sort.SliceStable(pickedIdx, func(a, b int) bool {
		ia, ib := pickedIdx[a], pickedIdx[b]
		if rt.Lore[ia].Order != rt.Lore[ib].Order {
			return rt.Lore[ia].Order < rt.Lore[ib].Order
		}
		return rt.Lore[ia].ID < rt.Lore[ib].ID
	})
	if limit > 0 && len(pickedIdx) > limit {
		pickedIdx = pickedIdx[:limit]
	}
	for _, i := range pickedIdx {
		e := rt.Lore[i]
		if doActivate && e.ID > 0 {
			rt.MarkActivated(e.ID)
		}
		data := loreEntryToWorldInfoData(e)
		data["content"] = rt.metas[i].Body
		out = append(out, data)
	}
	return out
}

func (rt *PTRuntime) evalGetPreset(idOrName string) (string, error) {
	if idOrName == "" {
		return "", nil
	}
	if rt.presetDepth >= maxPresetDepth {
		return "", ejs.ErrEvalDepthExceeded
	}
	var content string
	var flaggedEJS bool
	var source string
	var found bool

	if len(rt.Preset) > 0 {
		for _, p := range rt.Preset {
			if p.Identifier == idOrName {
				content, flaggedEJS, source, found = p.Content, p.HasEJS, presetSource(p), true
				break
			}
		}
		if !found {
			for _, p := range rt.Preset {
				if p.Name == idOrName {
					content, flaggedEJS, source, found = p.Content, p.HasEJS, presetSource(p), true
					break
				}
			}
		}
	} else if rt.Renderer != nil {
		envPreset := rt.Renderer.Env().Preset
		for _, p := range envPreset {
			if p.Identifier == idOrName {
				content, flaggedEJS, source, found = p.Content, p.HasEJS, "preset:"+p.Identifier, true
				break
			}
		}
		if !found {
			for _, p := range envPreset {
				if p.Name == idOrName {
					content, flaggedEJS, source, found = p.Content, p.HasEJS, "preset:"+p.Name, true
					break
				}
			}
		}
	}
	if !found || content == "" {
		return "", nil
	}

	expanded := StripPresetDirectives(content)
	if eng := rt.MacroEngine(); eng != nil {
		expanded = eng.Eval(expanded, macro.EvalOptions{Source: source}).Text
	}
	if (flaggedEJS || hasEJS(expanded)) && rt.Renderer != nil {
		rt.presetDepth++
		defer func() { rt.presetDepth-- }()
		return rt.Renderer.RenderNested(expanded, nil)
	}
	return expanded, nil
}

const ptRuntimeSetupJS = `
function getwi() {
	var book = '', target = arguments[0], data = {};
	if (arguments.length === 2) {
		if (arguments[1] !== null && typeof arguments[1] === 'object' && !(arguments[1] instanceof RegExp) && !Array.isArray(arguments[1])) {
			data = arguments[1];
		} else {
			book = arguments[0] == null ? '' : String(arguments[0]);
			target = arguments[1];
		}
	} else if (arguments.length >= 3) {
		book = arguments[0] == null ? '' : String(arguments[0]);
		target = arguments[1];
		data = arguments[2] || {};
	}
	var kind = 'title', strVal = '', numVal = 0, flags = '';
	if (typeof target === 'number') {
		kind = 'uid'; numVal = target;
	} else if (target instanceof RegExp) {
		kind = 'regex'; strVal = target.source; flags = target.flags || '';
	} else {
		kind = 'title'; strVal = target == null ? '' : String(target);
	}
	return __getwiGo(book, kind, strVal, numVal, flags, data);
}
var getWorldInfo = getwi;

function activewi() {
	var book = '', target = arguments[0], force = false;
	if (arguments.length === 2) {
		if (typeof arguments[1] === 'boolean') {
			force = arguments[1];
		} else {
			book = arguments[0] == null ? '' : String(arguments[0]);
			target = arguments[1];
		}
	} else if (arguments.length >= 3) {
		book = arguments[0] == null ? '' : String(arguments[0]);
		target = arguments[1];
		force = Boolean(arguments[2]);
	}
	var kind = 'title', strVal = '', numVal = 0, flags = '';
	if (typeof target === 'number') {
		kind = 'uid'; numVal = target;
	} else if (target instanceof RegExp) {
		kind = 'regex'; strVal = target.source; flags = target.flags || '';
	} else {
		kind = 'title'; strVal = target == null ? '' : String(target);
	}
	return __activewiGo(book, kind, strVal, numVal, flags, force);
}
var activateWorldInfo = activewi;

function getWorldInfoData() {
	var book = '', target = arguments[0];
	if (arguments.length === 2) {
		if (arguments[1] !== null && typeof arguments[1] === 'object' && !(arguments[1] instanceof RegExp) && !Array.isArray(arguments[1])) {
			// options reserved
		} else {
			book = arguments[0] == null ? '' : String(arguments[0]);
			target = arguments[1];
		}
	} else if (arguments.length >= 3) {
		book = arguments[0] == null ? '' : String(arguments[0]);
		target = arguments[1];
	}
	var kind = 'title', strVal = '', numVal = 0, flags = '';
	if (typeof target === 'number') {
		kind = 'uid'; numVal = target;
	} else if (target instanceof RegExp) {
		kind = 'regex'; strVal = target.source; flags = target.flags || '';
	} else {
		kind = 'title'; strVal = target == null ? '' : String(target);
	}
	return __getWorldInfoDataGo(book, kind, strVal, numVal, flags);
}

function getWorldInfoActivatedData() {
	return __getWorldInfoActivatedDataGo();
}

function getEnabledWorldInfoEntries(book) {
	return __getEnabledWorldInfoEntriesGo(book == null ? '' : String(book));
}

function activateWorldInfoByKeywords(text, opts) {
	return __activateWorldInfoByKeywordsGo(text == null ? '' : String(text), opts || {});
}

function selectActivatedEntries(entries, opts) {
	return __selectActivatedEntriesGo(entries == null ? null : entries, opts || {});
}

function injectPrompt(key, prompt, order, sticky, uid) {
	__injectPromptGo(
		key == null ? '' : String(key),
		prompt == null ? '' : String(prompt),
		order == null ? 100 : Number(order),
		sticky == null ? 0 : Number(sticky),
		uid == null ? '' : String(uid)
	);
}

function getPromptsInjected(key, postprocess) {
	var list = __getInjectedGo(key == null ? '' : String(key));
	var out = Array.isArray(list) ? list.join('\n') : '';
	if (Array.isArray(postprocess)) {
		for (var i = 0; i < postprocess.length; i++) {
			var p = postprocess[i];
			if (!p || p.search === undefined) continue;
			out = out.replace(p.search, p.replace == null ? '' : String(p.replace));
		}
	}
	return out;
}

function hasPromptsInjected(key) {
	return Boolean(__hasInjectedGo(key == null ? '' : String(key)));
}

function activateRegex(pattern, replace, opts) {
	__activateRegexGo(pattern, replace, opts || {});
}
`
