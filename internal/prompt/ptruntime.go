package prompt

import (
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"

	"github.com/dlclark/regexp2"

	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/model"
)

const maxGetWIDepth = 5

// LoreSource returns the stable source identifier used for macro/pick seeding.
func LoreSource(le model.LoreEntry) string {
	if le.ID > 0 {
		return fmt.Sprintf("lore:%d", le.ID)
	}
	return "lore:" + le.Title
}

// PrepareLoreTemplate strips PT decorators (preserving Body), wraps @@private blocks when EJS,
// and expands static/dynamic macros.
func PrepareLoreTemplate(e model.LoreEntry, pt PTMeta, macros StaticMacros) (expanded string, isEJS bool) {
	macros.Source = LoreSource(e)
	expanded = ExpandMacros(pt.Body, macros)
	isEJS = e.HasEJS || hasEJS(expanded)
	if pt.Private && isEJS {
		expanded = "<% { %>" + expanded + "<% } %>"
	}
	return expanded, isEJS
}

// PTRuntime coordinates per-turn PT execution: preload, preprocessing, @@if evaluation,
// getwi, and activewi tracking on a single ejs.Renderer.
type PTRuntime struct {
	Renderer     *ejs.Renderer
	LorebookName string
	Lore         []model.LoreEntry
	Macros       StaticMacros

	metas        []PTMeta
	wiDepth      int
	preloaded    bool
	preprocessed bool
	preRendered  map[uint64]string
	activatedIDs []uint64
	activatedSet map[uint64]bool
	ifCache      map[int]bool
}

// NewPTRuntime constructs a PTRuntime and registers getwi/activewi helpers on renderer.
func NewPTRuntime(renderer *ejs.Renderer, lorebookName string, lore []model.LoreEntry, macros StaticMacros) *PTRuntime {
	metas := make([]PTMeta, len(lore))
	for i, e := range lore {
		metas[i] = ParsePT(e.Title, e.Content)
	}
	rt := &PTRuntime{
		Renderer:     renderer,
		LorebookName: lorebookName,
		Lore:         lore,
		Macros:       macros,
		metas:        metas,
		preRendered:  make(map[uint64]string),
		activatedSet: make(map[uint64]bool),
		ifCache:      make(map[int]bool),
	}
	if renderer != nil {
		rt.attach()
	}
	return rt
}

func (rt *PTRuntime) attach() {
	_ = rt.Renderer.SetGlobal("__getwiGo", func(book, kind, strVal string, numVal int, flags string, data map[string]any) string {
		return rt.evalGetWI(book, kind, strVal, numVal, flags, data)
	})
	_ = rt.Renderer.SetGlobal("__activewiGo", func(book, kind, strVal string, numVal int, flags string) any {
		return rt.evalActiveWI(book, kind, strVal, numVal, flags)
	})
	_ = rt.Renderer.RunSetup(ptRuntimeSetupJS)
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
		if !(e.Enabled || pt.AlwaysEnabled) {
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
		expanded, isEJS := PrepareLoreTemplate(e, rt.metas[i], rt.Macros)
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
		if !(e.Enabled || pt.AlwaysEnabled) {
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
		expanded, isEJS := PrepareLoreTemplate(e, rt.metas[i], rt.Macros)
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

func (rt *PTRuntime) findLoreEntry(book, kind, strVal string, numVal int, flags string) (int, bool) {
	if book != "" && rt.LorebookName != "" && book != rt.LorebookName {
		return -1, false
	}
	switch kind {
	case "uid":
		for i, e := range rt.Lore {
			if e.SourceUID == numVal {
				return i, true
			}
		}
		if numVal > 0 {
			for i, e := range rt.Lore {
				if e.ID == uint64(numVal) {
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
			matched, err := re.MatchString(e.Title)
			if err == nil && matched {
				return i, true
			}
		}
	default: // "title"
		for i, e := range rt.Lore {
			if e.Title == strVal {
				return i, true
			}
		}
	}
	return -1, false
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
	defer func() { rt.wiDepth-- }()

	expanded, isEJS := PrepareLoreTemplate(e, pt, rt.Macros)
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

func (rt *PTRuntime) evalActiveWI(book, kind, strVal string, numVal int, flags string) any {
	idx, ok := rt.findLoreEntry(book, kind, strVal, numVal, flags)
	if !ok {
		return nil
	}
	e := rt.Lore[idx]
	pt := rt.metas[idx]
	if pt.DontActivate || pt.Render || pt.Initial || pt.OnlyPreload {
		return nil
	}
	if e.ID > 0 {
		rt.MarkActivated(e.ID)
	}
	return map[string]any{
		"uid":     e.SourceUID,
		"comment": e.Title,
		"content": pt.Body,
	}
}

const ptRuntimeSetupJS = `
async function getwi() {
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

async function activewi() {
	var book = '', target = arguments[0];
	if (arguments.length === 2) {
		if (typeof arguments[1] !== 'boolean') {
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
	return __activewiGo(book, kind, strVal, numVal, flags);
}
var activateWorldInfo = activewi;
`
