package ejs

import (
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dop251/goja"
	"gopkg.in/yaml.v3"

	"github.com/ailelix/AgenTavern/internal/dice"
	"github.com/ailelix/AgenTavern/internal/state"
)

//go:embed lodash.min.js
var lodashJS string

const (
	renderTimeout        = 200 * time.Millisecond
	maxOutputBytes       = 64 * 1024
	maxEvalTemplateDepth = 10
)

// ErrOutputLimitExceeded is returned when rendered EJS output exceeds 64KB.
var ErrOutputLimitExceeded = errors.New("ejs: output exceeds 64KB limit")

// ErrEvalDepthExceeded is returned when evalTemplate/getpreset recursion exceeds maxEvalTemplateDepth.
var ErrEvalDepthExceeded = errors.New("ejs: max template recursion depth exceeded")

// EnvMessage is a minimal branch message view exposed to EJS macro and PT helpers.
type EnvMessage struct {
	Role    string
	Content string
}

// EnvCharData holds a read-only character card metadata snapshot for getchar/getChara/getCharData.
type EnvCharData struct {
	Name                    string   `json:"name"`
	Description             string   `json:"description"`
	Personality             string   `json:"personality"`
	Scenario                string   `json:"scenario"`
	FirstMes                string   `json:"first_mes"`
	MesExample              string   `json:"mes_example"`
	SystemPrompt            string   `json:"system_prompt"`
	PostHistoryInstructions string   `json:"post_history_instructions"`
	CreatorNotes            string   `json:"creator_notes"`
	Tags                    []string `json:"tags"`
}

// EnvPresetEntry holds a preset prompt entry exposed to getpreset/getPresetPrompt.
type EnvPresetEntry struct {
	Identifier string `json:"identifier"`
	Name       string `json:"name"`
	Content    string `json:"content"`
	Enabled    bool   `json:"enabled"`
	HasEJS     bool   `json:"has_ejs"`
}

// DirtyVarSnapshot holds cloned JSON maps for only the variable scopes mutated during this turn.
type DirtyVarSnapshot struct {
	Global       map[string]any
	Chat         map[string]any
	Message      map[string]any
	GlobalDirty  bool
	ChatDirty    bool
	MessageDirty bool
}

// Env supplies isolated variable namespaces and turn metadata for EJS template rendering.
type Env struct {
	Message   map[string]any   // message-level namespace (e.g. {"stat_data": stateRoot})
	Chat      map[string]any   // chat-level variables
	Character map[string]any   // character-level variables
	Global    map[string]any   // global-level variables
	Initial   map[string]any   // initial variables (e.g. from InitialVariables / StateTemplate)
	Messages  []EnvMessage     // current branch messages in original text, ending with this turn's user message
	ChatID    uint64           // seed for deterministic __pick
	Now       time.Time        // injected clock; defaults to time.Now() when zero
	UserName  string           // SillyTavern.name1 (defaults to "User")
	CharName  string           // SillyTavern.name2
	CharData  *EnvCharData     // optional character card snapshot for getchar/getChara/getCharData
	Preset    []EnvPresetEntry // optional preset prompt entries for getpreset/getPresetPrompt
}

type renderBudget struct {
	totalBytes int
	limitErr   error
}

// Renderer executes EJS templates inside a single goja runtime.
// Create at most one Renderer per turn.
type Renderer struct {
	mu           sync.Mutex
	vm           *goja.Runtime
	env          Env
	log          *slog.Logger
	errCount     atomic.Int64
	inVM         atomic.Bool
	budget       *renderBudget
	evalDepth    int
	nestedCall   bool
	dirtyGlobal  bool
	dirtyChat    bool
	dirtyMessage bool
}

func cloneEnv(env Env) Env {
	out := env
	out.Message = cloneAnyMap(env.Message)
	out.Chat = cloneAnyMap(env.Chat)
	out.Character = cloneAnyMap(env.Character)
	out.Global = cloneAnyMap(env.Global)
	out.Initial = cloneAnyMap(env.Initial)
	if env.Messages != nil {
		out.Messages = make([]EnvMessage, len(env.Messages))
		copy(out.Messages, env.Messages)
	}
	if env.CharData != nil {
		cd := *env.CharData
		if env.CharData.Tags != nil {
			cd.Tags = make([]string, len(env.CharData.Tags))
			copy(cd.Tags, env.CharData.Tags)
		}
		out.CharData = &cd
	}
	if env.Preset != nil {
		out.Preset = make([]EnvPresetEntry, len(env.Preset))
		copy(out.Preset, env.Preset)
	}
	return out
}

func cloneAnyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// NewRenderer creates a Renderer preloaded with lodash 4.17.21 and PT/macro helpers.
// Variable mutations via setvar/incvar/decvar/delvar/insvar (when dryRun is not true) are
// isolated to this Renderer's VM copy and tracked via DirtyVars() for caller-managed persistence.
func NewRenderer(env Env) (*Renderer, error) {
	vm := goja.New()
	if _, err := vm.RunString(lodashJS); err != nil {
		return nil, fmt.Errorf("ejs: load lodash: %w", err)
	}

	r := &Renderer{
		vm:  vm,
		env: cloneEnv(env),
		log: slog.Default(),
	}

	msgJSON, err := marshalNamespace(env.Message)
	if err != nil {
		return nil, fmt.Errorf("ejs: marshal message env: %w", err)
	}
	chatJSON, err := marshalNamespace(env.Chat)
	if err != nil {
		return nil, fmt.Errorf("ejs: marshal chat env: %w", err)
	}
	charJSON, err := marshalNamespace(env.Character)
	if err != nil {
		return nil, fmt.Errorf("ejs: marshal character env: %w", err)
	}
	globalJSON, err := marshalNamespace(env.Global)
	if err != nil {
		return nil, fmt.Errorf("ejs: marshal global env: %w", err)
	}
	initialJSON, err := marshalNamespace(env.Initial)
	if err != nil {
		return nil, fmt.Errorf("ejs: marshal initial env: %w", err)
	}

	type jsMsg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	jsMsgs := make([]jsMsg, len(env.Messages))
	for i, m := range env.Messages {
		jsMsgs[i] = jsMsg{Role: m.Role, Content: m.Content}
	}
	msgsJSON, err := json.Marshal(jsMsgs)
	if err != nil {
		return nil, fmt.Errorf("ejs: marshal messages env: %w", err)
	}

	charData := EnvCharData{
		Name: env.CharName,
		Tags: []string{},
	}
	if env.CharData != nil {
		charData = *r.env.CharData
		if charData.Tags == nil {
			charData.Tags = []string{}
		}
	}
	charDataJSON, err := json.Marshal(charData)
	if err != nil {
		return nil, fmt.Errorf("ejs: marshal char data env: %w", err)
	}

	userName := env.UserName
	if userName == "" {
		userName = "User"
	}

	now := env.Now
	if now.IsZero() {
		now = time.Now()
	}

	sets := []struct {
		name string
		val  any
	}{
		{"__msgJSON", string(msgJSON)},
		{"__chatJSON", string(chatJSON)},
		{"__charJSON", string(charJSON)},
		{"__globalJSON", string(globalJSON)},
		{"__initialJSON", string(initialJSON)},
		{"__messagesJSON", string(msgsJSON)},
		{"__charDataJSON", string(charDataJSON)},
		{"__userName", userName},
		{"__charName", env.CharName},
		{"__randInt", func(n int) int {
			if n <= 1 {
				return 0
			}
			return rand.IntN(n)
		}},
		{"__pickIdx", func(n int, key string) int {
			if n <= 1 {
				return 0
			}
			return pickIndex(n, env.ChatID, key)
		}},
		{"__roll", func(expr string) (int, error) {
			res, err := dice.Eval(expr, dice.DefaultMaxCount, dice.MacroMaxSides, nil)
			if err != nil {
				return 0, err
			}
			return res.Total, nil
		}},
		{"__last", func(kind string) string {
			return evalLast(env.Messages, kind)
		}},
		{"__now", func(kind string) string {
			return evalNow(now, kind)
		}},
		{"__toYAML", func(rawJSON string) (string, error) {
			ov, err := state.ParseJSON([]byte(rawJSON))
			if err != nil {
				return "", err
			}
			b, err := yaml.Marshal(ov.ToYAMLNode())
			if err != nil {
				return "", err
			}
			return strings.TrimRight(string(b), "\n"), nil
		}},
		{"__parseFallbackJSON", func(raw string) (string, bool) {
			return parseFallbackJSONOrYAML(raw)
		}},
		{"__onVarWrite", func(op, scope, path string) {
			r.markDirty(scope)
			r.log.Debug("ejs variable write", "op", op, "scope", scope, "path", path)
		}},
		{"__evalTemplateGo", func(code string, locals map[string]any) (string, error) {
			return r.evalTemplateLocked(code, locals)
		}},
		{"__getpresetGo", func(idOrName string) (string, error) {
			return r.evalGetPresetLocked(idOrName)
		}},
	}
	for _, s := range sets {
		if err := vm.Set(s.name, s.val); err != nil {
			return nil, err
		}
	}

	if _, err := vm.RunString(runtimeHelpersJS); err != nil {
		return nil, fmt.Errorf("ejs: init runtime helpers: %w", err)
	}

	return r, nil
}

// Env returns a copy of the Env snapshot supplied to NewRenderer.
// When r is nil, it returns the zero Env.
func (r *Renderer) Env() Env {
	if r == nil {
		return Env{}
	}
	return cloneEnv(r.env)
}

// SetLocalVars injects local variables produced by preset {{setvar}} macros into the
// JS runtime's fallback table (__macroLocal). They are consulted by getvar(key, opts)
// only when no explicit scope is provided and the key is absent from primary scopes.
func (r *Renderer) SetLocalVars(vars map[string]string) error {
	if r == nil || r.vm == nil {
		return errors.New("ejs: nil renderer")
	}
	var raw []byte
	var err error
	if len(vars) == 0 {
		raw = []byte("{}")
	} else {
		raw, err = json.Marshal(vars)
		if err != nil {
			return fmt.Errorf("ejs: marshal macro local vars: %w", err)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.vm.Set("__macroLocalJSON", string(raw)); err != nil {
		return err
	}
	_, err = r.vm.RunString("var __macroLocal = JSON.parse(__macroLocalJSON);")
	return err
}

// SetGlobal registers a Go value or function on the renderer's global JS object during setup.
func (r *Renderer) SetGlobal(name string, val any) error {
	if r == nil || r.vm == nil {
		return errors.New("ejs: nil renderer")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.vm.Set(name, val)
}

// RunSetup executes initialization JS during setup (e.g. registering global aliases).
func (r *Renderer) RunSetup(js string) error {
	if r == nil || r.vm == nil {
		return errors.New("ejs: nil renderer")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, err := r.vm.RunString(js)
	return err
}

// ToValue converts a Go value into a goja.Value for registered host callbacks.
func (r *Renderer) ToValue(v any) goja.Value {
	if r == nil || r.vm == nil {
		return goja.Undefined()
	}
	return r.vm.ToValue(v)
}

// ErrorCount returns the total number of render or evaluation errors recorded by this Renderer.
func (r *Renderer) ErrorCount() int {
	if r == nil {
		return 0
	}
	return int(r.errCount.Load())
}

func normalizeDirtyScope(scope string) string {
	switch scope {
	case "global":
		return "global"
	case "local", "chat":
		return "chat"
	case "message":
		return "message"
	default:
		return ""
	}
}

func (r *Renderer) markDirty(scope string) {
	switch normalizeDirtyScope(scope) {
	case "global":
		r.dirtyGlobal = true
	case "chat":
		r.dirtyChat = true
	case "message":
		r.dirtyMessage = true
	}
}

// DirtyVars extracts cloned JSON maps from the Goja VM for only the persistent scopes
// mutated during this turn (global, chat, message).
func (r *Renderer) DirtyVars() DirtyVarSnapshot {
	if r == nil || r.vm == nil {
		return DirtyVarSnapshot{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	var snap DirtyVarSnapshot
	if r.dirtyGlobal {
		if m, ok := r.exportScopeLocked("__global"); ok {
			snap.Global = m
			snap.GlobalDirty = true
		}
	}
	if r.dirtyChat {
		if m, ok := r.exportScopeLocked("__chat"); ok {
			snap.Chat = m
			snap.ChatDirty = true
		}
	}
	if r.dirtyMessage {
		if m, ok := r.exportScopeLocked("__message"); ok {
			snap.Message = m
			snap.MessageDirty = true
		}
	}
	return snap
}

func (r *Renderer) exportScopeLocked(varName string) (map[string]any, bool) {
	val, err := r.vm.RunString("JSON.stringify(" + varName + " || {})")
	if err != nil || val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return nil, false
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(val.String()), &out); err != nil {
		r.log.Warn("ejs: unmarshal dirty scope failed", "var", varName, "err", err)
		return nil, false
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, true
}

// RecordMacroWrite forwards a literal-key macro mutation (e.g. {{setvar}} -> "chat",
// {{setglobalvar}} -> "global") into the VM scope and marks that scope dirty.
func (r *Renderer) RecordMacroWrite(scope, key, value string) {
	if r == nil || r.vm == nil || key == "" {
		return
	}
	norm := normalizeDirtyScope(scope)
	if norm == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.markDirty(norm)
	if fnVal := r.vm.Get("__applyMacroWrite"); fnVal != nil {
		if fn, ok := goja.AssertFunction(fnVal); ok {
			_, _ = fn(goja.Undefined(), r.vm.ToValue(norm), r.vm.ToValue(key), r.vm.ToValue(value))
		}
	}
}

// RecordMacroDelete forwards a literal-key macro deletion (e.g. {{flushvar}} -> "chat",
// {{flushglobalvar}} -> "global") into the VM scope and marks that scope dirty.
func (r *Renderer) RecordMacroDelete(scope, key string) {
	if r == nil || r.vm == nil || key == "" {
		return
	}
	norm := normalizeDirtyScope(scope)
	if norm == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.markDirty(norm)
	if fnVal := r.vm.Get("__applyMacroDelete"); fnVal != nil {
		if fn, ok := goja.AssertFunction(fnVal); ok {
			_, _ = fn(goja.Undefined(), r.vm.ToValue(norm), r.vm.ToValue(key))
		}
	}
}

func (r *Renderer) evalTemplateLocked(code string, locals map[string]any) (string, error) {
	if r.evalDepth >= maxEvalTemplateDepth {
		r.errCount.Add(1)
		return "", ErrEvalDepthExceeded
	}
	r.evalDepth++
	defer func() { r.evalDepth-- }()
	return r.renderLocked(code, locals)
}

func (r *Renderer) evalGetPresetLocked(idOrName string) (string, error) {
	if idOrName == "" {
		return "", nil
	}
	var matched *EnvPresetEntry
	for i := range r.env.Preset {
		if r.env.Preset[i].Identifier == idOrName {
			matched = &r.env.Preset[i]
			break
		}
	}
	if matched == nil {
		for i := range r.env.Preset {
			if r.env.Preset[i].Name == idOrName {
				matched = &r.env.Preset[i]
				break
			}
		}
	}
	if matched == nil || matched.Content == "" {
		return "", nil
	}
	if matched.HasEJS || strings.Contains(matched.Content, "<%") {
		return r.evalTemplateLocked(matched.Content, nil)
	}
	return matched.Content, nil
}

// Render compiles and executes tpl within a 200ms execution timeout and 64KB output limit.
func (r *Renderer) Render(tpl string) (string, error) {
	if r == nil || r.vm == nil {
		return "", errors.New("ejs: nil renderer")
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	budget := &renderBudget{}
	r.budget = budget
	r.inVM.Store(true)
	timer := time.AfterFunc(renderTimeout, func() {
		r.vm.Interrupt("ejs: render timeout (200ms)")
	})
	defer func() {
		timer.Stop()
		r.vm.ClearInterrupt()
		r.inVM.Store(false)
		r.budget = nil
	}()

	return r.renderLocked(tpl, nil)
}

// RenderNested executes tpl with optional local variables while sharing the active outer
// Render/EvalBool call's lock, timeout, and 64KB output budget. When called outside an active
// VM invocation, it behaves like Render with locals.
func (r *Renderer) RenderNested(tpl string, locals map[string]any) (string, error) {
	if r == nil || r.vm == nil {
		return "", errors.New("ejs: nil renderer")
	}
	if r.inVM.Load() {
		prevNested := r.nestedCall
		r.nestedCall = true
		defer func() { r.nestedCall = prevNested }()
		return r.renderLocked(tpl, locals)
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	budget := &renderBudget{}
	r.budget = budget
	r.inVM.Store(true)
	timer := time.AfterFunc(renderTimeout, func() {
		r.vm.Interrupt("ejs: render timeout (200ms)")
	})
	defer func() {
		timer.Stop()
		r.vm.ClearInterrupt()
		r.inVM.Store(false)
		r.budget = nil
	}()
	return r.renderLocked(tpl, locals)
}

// EvalBool evaluates a single-line JavaScript expression (such as @@if expr) as a boolean.
func (r *Renderer) EvalBool(expr string) (bool, error) {
	if r == nil || r.vm == nil {
		return false, errors.New("ejs: nil renderer")
	}
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return true, nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	budget := &renderBudget{}
	r.budget = budget
	r.inVM.Store(true)
	timer := time.AfterFunc(renderTimeout, func() {
		r.vm.Interrupt("ejs: eval timeout (200ms)")
	})
	defer func() {
		timer.Stop()
		r.vm.ClearInterrupt()
		r.inVM.Store(false)
		r.budget = nil
	}()

	src := "(async function() { return Boolean(" + trimmed + "\n); })()"
	val, err := r.vm.RunString(src)
	if err != nil {
		r.errCount.Add(1)
		return false, fmt.Errorf("ejs: eval bool error: %w", err)
	}
	resolved, err := unwrapPromise(val)
	if err != nil {
		r.errCount.Add(1)
		return false, fmt.Errorf("ejs: eval bool error: %w", err)
	}
	if resolved == nil || goja.IsUndefined(resolved) || goja.IsNull(resolved) {
		return false, nil
	}
	return resolved.ToBoolean(), nil
}

func (r *Renderer) renderLocked(tpl string, locals map[string]any) (string, error) {
	fnSrc, err := Compile(tpl)
	if err != nil {
		r.errCount.Add(1)
		return "", err
	}
	if r.evalDepth > 0 || r.nestedCall {
		fnSrc = makeSyncCompiledJS(fnSrc)
	}

	budget := r.budget
	if budget == nil {
		budget = &renderBudget{}
	}

	var out strings.Builder
	appendStr := func(s string) {
		if s == "" || budget.limitErr != nil {
			return
		}
		if budget.totalBytes+len(s) > maxOutputBytes {
			budget.limitErr = ErrOutputLimitExceeded
			r.vm.Interrupt(ErrOutputLimitExceeded)
			return
		}
		budget.totalBytes += len(s)
		out.WriteString(s)
	}

	appendCall := func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return goja.Undefined()
		}
		v := call.Arguments[0]
		if goja.IsUndefined(v) || goja.IsNull(v) {
			return goja.Undefined()
		}
		appendStr(v.String())
		return goja.Undefined()
	}

	escapeCall := func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return r.vm.ToValue("")
		}
		v := call.Arguments[0]
		if goja.IsUndefined(v) || goja.IsNull(v) {
			return r.vm.ToValue("")
		}
		return r.vm.ToValue(escapeHTML(v.String()))
	}

	printCall := func(call goja.FunctionCall) goja.Value {
		for _, arg := range call.Arguments {
			if goja.IsUndefined(arg) || goja.IsNull(arg) {
				continue
			}
			appendStr(arg.String())
		}
		return goja.Undefined()
	}

	fnVal, err := r.vm.RunString(fnSrc)
	if err != nil {
		if budget.limitErr != nil {
			r.errCount.Add(1)
			return "", budget.limitErr
		}
		r.errCount.Add(1)
		return "", fmt.Errorf("ejs: compile error: %w", err)
	}
	fn, ok := goja.AssertFunction(fnVal)
	if !ok {
		r.errCount.Add(1)
		return "", errors.New("ejs: compiled template is not a function")
	}

	var localsVal goja.Value = goja.Undefined()
	if len(locals) > 0 {
		localsVal = r.vm.ToValue(locals)
	}

	resVal, err := fn(goja.Undefined(), r.vm.ToValue(appendCall), r.vm.ToValue(escapeCall), r.vm.ToValue(printCall), localsVal)
	if budget.limitErr != nil {
		r.errCount.Add(1)
		return "", budget.limitErr
	}
	if err != nil {
		r.errCount.Add(1)
		return "", fmt.Errorf("ejs: runtime error: %w", err)
	}
	if _, err := unwrapPromise(resVal); err != nil {
		r.errCount.Add(1)
		return "", fmt.Errorf("ejs: runtime error: %w", err)
	}
	return out.String(), nil
}

func unwrapPromise(val goja.Value) (goja.Value, error) {
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return val, nil
	}
	p, ok := val.Export().(*goja.Promise)
	if !ok {
		return val, nil
	}
	switch p.State() {
	case goja.PromiseStateFulfilled:
		return p.Result(), nil
	case goja.PromiseStateRejected:
		res := p.Result()
		if res != nil {
			return nil, errors.New(res.String())
		}
		return nil, errors.New("promise rejected")
	default:
		return nil, errors.New("async promise remained pending")
	}
}

func marshalNamespace(m map[string]any) ([]byte, error) {
	if len(m) == 0 {
		return []byte("{}"), nil
	}
	return json.Marshal(m)
}

func escapeHTML(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&#39;")
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func pickIndex(n int, chatID uint64, key string) int {
	h := fnv.New64a()
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], chatID)
	_, _ = h.Write(buf[:])
	_, _ = h.Write([]byte(key))
	seed := h.Sum64()
	rng := rand.New(rand.NewPCG(seed, 0x9e3779b97f4a7c15))
	return rng.IntN(n)
}

func evalLast(msgs []EnvMessage, kind string) string {
	switch kind {
	case "message":
		if len(msgs) == 0 {
			return ""
		}
		return msgs[len(msgs)-1].Content
	case "user":
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "user" {
				return msgs[i].Content
			}
		}
		return ""
	case "char":
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "assistant" {
				return msgs[i].Content
			}
		}
		return ""
	case "id":
		if len(msgs) == 0 {
			return ""
		}
		return strconv.Itoa(len(msgs) - 1)
	case "input":
		if len(msgs) > 0 && msgs[len(msgs)-1].Role == "user" {
			return msgs[len(msgs)-1].Content
		}
		return ""
	default:
		return ""
	}
}

var chineseWeekdays = [...]string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}

func evalNow(now time.Time, kind string) string {
	switch kind {
	case "time":
		return now.Format("15:04")
	case "date":
		return fmt.Sprintf("%d年%d月%d日", now.Year(), int(now.Month()), now.Day())
	case "weekday":
		return chineseWeekdays[now.Weekday()]
	case "isotime":
		return now.Format("15:04:05")
	case "isodate":
		return now.Format("2006-01-02")
	default:
		return ""
	}
}

// makeSyncCompiledJS converts a compiled outer (async function...) template into a synchronous
// (function...) for nested Goja calls, where pending Promise microtasks cannot drain re-entrantly.
// Only standalone `await` tokens outside strings/comments/property accesses are stripped.
func makeSyncCompiledJS(src string) string {
	if strings.HasPrefix(src, "(async function") {
		src = "(function" + src[len("(async function"):]
	}
	var out strings.Builder
	out.Grow(len(src))
	isIdentChar := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '$'
	}
	inStr := byte(0)
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inStr != 0 {
			out.WriteByte(c)
			if c == '\\' && i+1 < len(src) {
				i++
				out.WriteByte(src[i])
			} else if c == inStr {
				inStr = 0
			}
			continue
		}
		if c == '"' || c == '\'' || c == '`' {
			inStr = c
			out.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				for i < len(src) && src[i] != '\n' {
					out.WriteByte(src[i])
					i++
				}
				if i < len(src) {
					out.WriteByte('\n')
				}
				continue
			}
			if src[i+1] == '*' {
				out.WriteString("/*")
				i += 2
				for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
					out.WriteByte(src[i])
					i++
				}
				if i+1 < len(src) {
					out.WriteString("*/")
					i++
				}
				continue
			}
		}
		if strings.HasPrefix(src[i:], "await") {
			prevOK := i == 0 || (!isIdentChar(src[i-1]) && src[i-1] != '.')
			afterIdx := i + len("await")
			nextOK := afterIdx < len(src) && !isIdentChar(src[afterIdx])
			if prevOK && nextOK {
				// Skip property key syntax like `{ await: 1 }`.
				j := afterIdx
				for j < len(src) && (src[j] == ' ' || src[j] == '\t' || src[j] == '\r' || src[j] == '\n') {
					j++
				}
				if j < len(src) && src[j] != ':' {
					i = afterIdx - 1
					continue
				}
			}
		}
		out.WriteByte(c)
	}
	return out.String()
}

func parseFallbackJSONOrYAML(raw string) (string, bool) {
	cleaned := strings.TrimSpace(state.StripJSONComments(raw))
	if cleaned == "" {
		return "null", true
	}
	ov, err := state.ParseJSON([]byte(cleaned))
	if err != nil {
		ov, err = state.ParseYAML([]byte(cleaned))
		if err != nil {
			return "", false
		}
	}
	encoded, err := ov.MarshalJSON()
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

const runtimeHelpersJS = `
var __message = JSON.parse(__msgJSON);
var __chat = JSON.parse(__chatJSON);
var __character = JSON.parse(__charJSON);
var __global = JSON.parse(__globalJSON);
var __initial = JSON.parse(__initialJSON);
var __rawMessages = JSON.parse(__messagesJSON);
var __charData = JSON.parse(__charDataJSON);
var __macroLocal = {};
var __MISSING = {};

var variables = _.merge({}, __global, __character, __chat, __message);
var runType = 'generate';
var is_user = false;
var is_system = false;
var userName = __userName;
var charName = __charName;
var defines = {};

var SillyTavern = {
	name1: __userName,
	name2: __charName,
	chat: __rawMessages.map(function(m) {
		return {
			is_user: m.role === 'user',
			is_system: m.role === 'system',
			mes: m.content,
			name: m.role === 'user' ? __userName : __charName
		};
	})
};

var __FLAG_OPTS = { nx: true, xx: true, n: true, nxs: true, xxs: true };
var __SCOPE_OPTS = { global: true, local: true, chat: true, message: true, cache: true, initial: true, character: true };
var __RESULT_OPTS = { old: true, new: true, fullcache: true };

function __normalizeVarOpts(opts, forcedScope) {
	var o = {};
	if (typeof opts === 'boolean') {
		o.dryRun = opts;
	} else if (typeof opts === 'string') {
		if (__FLAG_OPTS[opts]) o.flags = opts;
		else if (__SCOPE_OPTS[opts]) { o.scope = opts; o.inscope = opts; o.outscope = opts; }
		else if (__RESULT_OPTS[opts]) o.results = opts;
	} else if (opts && typeof opts === 'object') {
		o = _.clone(opts);
	}
	if (forcedScope) {
		o.scope = forcedScope;
		o.outscope = forcedScope;
	}
	return o;
}

function __scopeObj(scope) {
	switch (scope) {
	case 'cache':
		return variables;
	case 'message':
		return __message;
	case 'local':
	case 'chat':
		return __chat;
	case 'character':
		return __character;
	case 'global':
		return __global;
	case 'initial':
		return __initial;
	default:
		return variables;
	}
}

function __setScopeObj(scope, obj) {
	switch (scope) {
	case 'cache':
		variables = obj;
		break;
	case 'message':
		__message = obj;
		break;
	case 'local':
	case 'chat':
		__chat = obj;
		break;
	case 'character':
		__character = obj;
		break;
	case 'global':
		__global = obj;
		break;
	case 'initial':
		__initial = obj;
		break;
	}
}

function __selectNamespace(opts) {
	return __scopeObj(opts && opts.scope ? opts.scope : 'message');
}

function __selectScopeObj(scope) {
	switch (scope) {
	case 'message':
		return __message;
	case 'chat':
	case 'local':
		return __chat;
	case 'character':
		return __character;
	case 'global':
		return __global;
	case 'initial':
		return __initial;
	default:
		return undefined;
	}
}

function __lookupScopeVar(scope, path) {
	if (path === undefined || path === null || path === '') {
		return __MISSING;
	}
	var ns = __selectScopeObj(scope);
	if (!ns) {
		return __MISSING;
	}
	return _.get(ns, path, __MISSING);
}

function __random(list) {
	if (!Array.isArray(list) || list.length === 0) {
		return '';
	}
	var item = list[__randInt(list.length)];
	return item === undefined || item === null ? '' : String(item);
}

function __pick(list, key) {
	if (!Array.isArray(list) || list.length === 0) {
		return '';
	}
	var k = key === undefined || key === null ? '' : String(key);
	var item = list[__pickIdx(list.length, k)];
	return item === undefined || item === null ? '' : String(item);
}

function __getv(scope, path) {
	var val = __lookupScopeVar(scope, path);
	if (val === __MISSING || val === undefined) {
		return '';
	}
	if (val !== null && typeof val === 'object') {
		return JSON.stringify(val);
	}
	return String(val);
}

function __fmtv(scope, path) {
	var val = __lookupScopeVar(scope, path);
	if (val === __MISSING || val === undefined) {
		return '';
	}
	return __toYAML(JSON.stringify(val));
}

function getvar(key, opts) {
	var o = __normalizeVarOpts(opts);
	var scope = o.scope || 'cache';
	var ns = __scopeObj(scope);
	if (key === null) {
		return o.clone ? _.cloneDeep(ns) : ns;
	}
	if (key === undefined || key === '') {
		return 'defaults' in o ? o.defaults : undefined;
	}
	var val = _.get(ns, key, __MISSING);
	if (val !== __MISSING) {
		return o.clone ? _.cloneDeep(val) : val;
	}
	if (!o.scope && Object.prototype.hasOwnProperty.call(__macroLocal, key)) {
		return __macroLocal[key];
	}
	if ('defaults' in o) {
		return o.defaults;
	}
	return undefined;
}
function getLocalVar(key, opts) { return getvar(key, __normalizeVarOpts(opts, 'local')); }
function getGlobalVar(key, opts) { return getvar(key, __normalizeVarOpts(opts, 'global')); }
function getMessageVar(key, opts) { return getvar(key, __normalizeVarOpts(opts, 'message')); }

function __guardVarPath(key, index) {
	if (key !== null && key !== undefined) {
		var parts = _.toPath(key);
		for (var i = 0; i < parts.length; i++) {
			__guardUnsafeKey(String(parts[i]));
		}
	}
	if (index !== undefined && index !== null) {
		__guardUnsafeKey(String(index));
	}
}

function __recomputeCacheKey(key) {
	var topKey = _.toPath(key)[0];
	if (topKey === undefined) return;
	if (Object.prototype.hasOwnProperty.call(__message, topKey)) {
		variables[topKey] = _.cloneDeep(__message[topKey]);
	} else if (Object.prototype.hasOwnProperty.call(__chat, topKey)) {
		variables[topKey] = _.cloneDeep(__chat[topKey]);
	} else if (Object.prototype.hasOwnProperty.call(__character, topKey)) {
		variables[topKey] = _.cloneDeep(__character[topKey]);
	} else if (Object.prototype.hasOwnProperty.call(__global, topKey)) {
		variables[topKey] = _.cloneDeep(__global[topKey]);
	} else {
		delete variables[topKey];
	}
}

function __checkVarFlags(flags, key, ns) {
	if (!flags || flags === 'n') return true;
	// Per upstream ST-Prompt-Template: nx/xx inspect merged cache (variables); nxs/xxs inspect target scope (ns).
	var checkObj = (flags === 'nxs' || flags === 'xxs') ? ns : variables;
	var val = key === null ? checkObj : _.get(checkObj, key, __MISSING);
	var exists = val !== __MISSING && val !== undefined;
	if (flags === 'nx' || flags === 'nxs') return !exists;
	if (flags === 'xx' || flags === 'xxs') return exists;
	return true;
}

function __varResult(o, oldVal, newVal) {
	switch (o.results) {
	case 'old':
		return oldVal;
	case 'fullcache':
		return variables;
	default:
		return newVal;
	}
}

function __applyMacroWrite(scope, key, value) {
	__guardVarPath(key);
	var ns = __scopeObj(scope);
	if (!ns) return;
	ns[key] = value;
	if (scope === 'chat') {
		if (!Object.prototype.hasOwnProperty.call(__message, key)) {
			variables[key] = value;
		}
	} else if (scope === 'global') {
		if (!Object.prototype.hasOwnProperty.call(__message, key) && !Object.prototype.hasOwnProperty.call(__chat, key)) {
			variables[key] = value;
		}
	} else if (scope === 'message') {
		variables[key] = value;
	}
}

function __applyMacroDelete(scope, key) {
	__guardVarPath(key);
	var ns = __scopeObj(scope);
	if (!ns) return;
	delete ns[key];
	__recomputeCacheKey(key);
}

function setvar(key, value, opts) {
	__guardVarPath(key);
	var o = __normalizeVarOpts(opts);
	var scope = o.scope || 'message';
	var ns = __scopeObj(scope);
	if (!__checkVarFlags(o.flags, key, ns)) {
		return undefined;
	}
	if (key === null) {
		var oldRoot = _.cloneDeep(ns);
		var nextRoot = o.merge && _.isPlainObject(ns) && _.isPlainObject(value) ? _.merge(_.cloneDeep(ns), value) : value;
		if (!o.dryRun) {
			__onVarWrite('setvar', scope, 'null');
			__setScopeObj(scope, nextRoot);
			if (scope !== 'cache') {
				variables = o.merge && _.isPlainObject(variables) && _.isPlainObject(value) ? _.merge(variables, value) : _.merge({}, variables, value);
			}
		}
		return __varResult(o, oldRoot, nextRoot);
	}
	var oldVal = _.get(ns, key, undefined);
	if (o.merge && _.isPlainObject(oldVal) && _.isPlainObject(value)) {
		var merged = _.merge(_.cloneDeep(oldVal), value);
		if (!o.dryRun) {
			__onVarWrite('setvar', scope, String(key));
			_.set(ns, key, merged);
			if (scope !== 'cache') {
				var curCache = _.get(variables, key, undefined);
				if (_.isPlainObject(curCache)) _.set(variables, key, _.merge(curCache, value));
				else _.set(variables, key, _.cloneDeep(merged));
			}
		}
		return __varResult(o, oldVal, merged);
	}
	if (!o.dryRun) {
		__onVarWrite('setvar', scope, String(key));
		_.set(ns, key, value);
		if (scope !== 'cache') {
			_.set(variables, key, _.cloneDeep(value));
		}
	}
	return __varResult(o, oldVal, value);
}
function setLocalVar(key, value, opts) { return setvar(key, value, __normalizeVarOpts(opts, 'local')); }
function setGlobalVar(key, value, opts) { return setvar(key, value, __normalizeVarOpts(opts, 'global')); }
function setMessageVar(key, value, opts) { return setvar(key, value, __normalizeVarOpts(opts, 'message')); }

function __stepvar(key, delta, sign, opts) {
	__guardVarPath(key);
	var o = __normalizeVarOpts(opts);
	var inscope = o.inscope || o.scope || 'cache';
	var outscope = o.outscope || o.scope || 'message';
	var outNs = __scopeObj(outscope);
	if (!__checkVarFlags(o.flags, key, outNs)) {
		return undefined;
	}
	var d = delta === undefined ? 1 : Number(delta);
	var inNs = __scopeObj(inscope);
	var rawOld = _.get(inNs, key, __MISSING);
	var baseVal = rawOld !== __MISSING ? rawOld : ('defaults' in o ? o.defaults : 0);
	var cur = Number(baseVal);
	if (isNaN(cur)) cur = 0;
	var next = cur + sign * d;
	if (typeof o.min === 'number' && next < o.min) next = o.min;
	if (typeof o.max === 'number' && next > o.max) next = o.max;
	if (!o.dryRun) {
		__onVarWrite(sign > 0 ? 'incvar' : 'decvar', outscope, String(key));
		_.set(outNs, key, next);
		if (outscope !== 'cache') {
			_.set(variables, key, next);
		}
	}
	return __varResult(o, rawOld === __MISSING ? undefined : rawOld, next);
}

function incvar(key, delta, opts) { return __stepvar(key, delta, 1, opts); }
function incLocalVar(key, delta, opts) { return incvar(key, delta, __normalizeVarOpts(opts, 'local')); }
function incGlobalVar(key, delta, opts) { return incvar(key, delta, __normalizeVarOpts(opts, 'global')); }
function incMessageVar(key, delta, opts) { return incvar(key, delta, __normalizeVarOpts(opts, 'message')); }

function decvar(key, delta, opts) { return __stepvar(key, delta, -1, opts); }
function decLocalVar(key, delta, opts) { return decvar(key, delta, __normalizeVarOpts(opts, 'local')); }
function decGlobalVar(key, delta, opts) { return decvar(key, delta, __normalizeVarOpts(opts, 'global')); }
function decMessageVar(key, delta, opts) { return decvar(key, delta, __normalizeVarOpts(opts, 'message')); }

function delvar(key, index, opts) {
	__guardVarPath(key, index);
	var o = __normalizeVarOpts(opts);
	var scope = o.scope || 'message';
	var ns = __scopeObj(scope);
	if (!__checkVarFlags(o.flags, key, ns)) {
		return undefined;
	}
	var applyDel = function(targetNs) {
		if (index === undefined) {
			var existed = _.get(targetNs, key, __MISSING) !== __MISSING;
			var oldAll = existed ? _.get(targetNs, key, undefined) : undefined;
			if (existed) _.unset(targetNs, key);
			return { oldVal: oldAll, newVal: undefined, mutated: existed };
		}
		var cur = _.get(targetNs, key, __MISSING);
		if (cur === __MISSING) return { oldVal: undefined, newVal: undefined, mutated: false };
		var oldCopy = _.cloneDeep(cur);
		if (Array.isArray(cur)) {
			if (typeof index === 'number' || /^\d+$/.test(String(index))) {
				var idx = Number(index);
				if (idx >= 0 && idx < cur.length) cur.splice(idx, 1);
			} else {
				_.pull(cur, index);
			}
			return { oldVal: oldCopy, newVal: cur, mutated: true };
		}
		if (typeof cur === 'string') {
			var nextStr = cur.split(String(index)).join('');
			_.set(targetNs, key, nextStr);
			return { oldVal: oldCopy, newVal: nextStr, mutated: true };
		}
		if (cur && typeof cur === 'object') {
			delete cur[index];
			return { oldVal: oldCopy, newVal: cur, mutated: true };
		}
		return { oldVal: oldCopy, newVal: cur, mutated: false };
	};
	if (o.dryRun) {
		var sim = applyDel(_.cloneDeep(ns));
		return __varResult(o, sim.oldVal, sim.newVal);
	}
	var res = applyDel(ns);
	if (res.mutated) {
		__onVarWrite('delvar', scope, String(key));
		if (scope !== 'cache') {
			if (index === undefined) {
				__recomputeCacheKey(key);
			} else {
				applyDel(variables);
			}
		}
	}
	return __varResult(o, res.oldVal, res.newVal);
}
function delLocalVar(key, index, opts) { return delvar(key, index, __normalizeVarOpts(opts, 'local')); }
function delGlobalVar(key, index, opts) { return delvar(key, index, __normalizeVarOpts(opts, 'global')); }
function delMessageVar(key, index, opts) { return delvar(key, index, __normalizeVarOpts(opts, 'message')); }

function insvar(key, value, index, opts) {
	__guardVarPath(key, index);
	var o = __normalizeVarOpts(opts);
	var scope = o.scope || 'message';
	var ns = __scopeObj(scope);
	if (!__checkVarFlags(o.flags, key, ns)) {
		return undefined;
	}
	var applyIns = function(targetNs) {
		var cur = _.get(targetNs, key, __MISSING);
		if (cur === __MISSING) return { oldVal: undefined, newVal: undefined, mutated: false };
		var oldCopy = _.cloneDeep(cur);
		if (Array.isArray(cur)) {
			if (index === undefined) cur.push(value);
			else cur.splice(Number(index), 0, value);
			return { oldVal: oldCopy, newVal: cur, mutated: true };
		}
		if (typeof cur === 'string') {
			var nextStr = index === undefined ? (cur + String(value)) : (cur.slice(0, Number(index)) + String(value) + cur.slice(Number(index)));
			_.set(targetNs, key, nextStr);
			return { oldVal: oldCopy, newVal: nextStr, mutated: true };
		}
		if (cur && typeof cur === 'object') {
			if (index !== undefined) {
				cur[index] = value;
				return { oldVal: oldCopy, newVal: cur, mutated: true };
			}
			return { oldVal: oldCopy, newVal: cur, mutated: false };
		}
		return { oldVal: oldCopy, newVal: cur, mutated: false };
	};
	if (o.dryRun) {
		var sim = applyIns(_.cloneDeep(ns));
		return __varResult(o, sim.oldVal, sim.newVal);
	}
	var res = applyIns(ns);
	if (res.mutated) {
		__onVarWrite('insvar', scope, String(key));
		if (scope !== 'cache') {
			applyIns(variables);
		}
	}
	return __varResult(o, res.oldVal, res.newVal);
}
function insertLocalVar(key, value, index, opts) { return insvar(key, value, index, __normalizeVarOpts(opts, 'local')); }
function insertGlobalVar(key, value, index, opts) { return insvar(key, value, index, __normalizeVarOpts(opts, 'global')); }
function insertMessageVar(key, value, index, opts) { return insvar(key, value, index, __normalizeVarOpts(opts, 'message')); }

function define(name, value, merge) {
	if (!name) return;
	if (merge && _.isPlainObject(globalThis[name]) && _.isPlainObject(value)) {
		_.merge(globalThis[name], value);
		defines[name] = globalThis[name];
		return;
	}
	globalThis[name] = value;
	if (typeof value === 'function') {
		defines[name] = function() {
			return value.apply(globalThis, arguments);
		};
	} else {
		defines[name] = value;
	}
}

function __wrapChatMessage(m, idx) {
	var s = new String(m.content);
	s.message = m.content;
	s.role = m.role;
	s.message_id = idx;
	return s;
}

function __filterMessagesByRole(role) {
	var out = [];
	for (var i = 0; i < __rawMessages.length; i++) {
		var m = __rawMessages[i];
		if (role && role !== 'any' && m.role !== role) {
			continue;
		}
		out.push(__wrapChatMessage(m, i));
	}
	return out;
}

function getChatMessages() {
	if (arguments.length === 0) {
		return __filterMessagesByRole(undefined);
	}
	if (arguments.length === 1) {
		var count = Number(arguments[0]);
		var all = __filterMessagesByRole(undefined);
		if (isNaN(count) || count === 0) return [];
		if (count < 0) count = -count;
		return count >= all.length ? all : all.slice(all.length - count);
	}
	if (arguments.length === 2 && typeof arguments[1] === 'string') {
		var cnt = Number(arguments[0]);
		var filtered = __filterMessagesByRole(arguments[1]);
		if (isNaN(cnt) || cnt === 0) return [];
		if (cnt < 0) cnt = -cnt;
		return cnt >= filtered.length ? filtered : filtered.slice(filtered.length - cnt);
	}
	var start = Number(arguments[0]);
	var end = Number(arguments[1]);
	var role = arguments.length >= 3 ? arguments[2] : undefined;
	var list = __filterMessagesByRole(role);
	var n = list.length;
	if (n === 0 || isNaN(start) || isNaN(end)) return [];
	if (start < 0) start = n + start;
	if (end < 0) end = n + end;
	if (start < 0) start = 0;
	if (end >= n) end = n - 1;
	if (start > end) return [];
	return list.slice(start, end + 1);
}

function getChatMessage(idx, role) {
	var list = __filterMessagesByRole(role);
	var n = list.length;
	var i = Number(idx);
	if (isNaN(i) || n === 0) return '';
	if (i < 0) i = n + i;
	if (i < 0 || i >= n) return '';
	return String(list[i]);
}

function matchChatMessages(pattern, opts) {
	var o = opts || {};
	var start = (o.start === undefined || o.start === null) ? -2 : Number(o.start);
	var end = (o.end === undefined || o.end === null) ? -1 : Number(o.end);
	var msgs = getChatMessages(start, end, o.role || undefined);
	if (msgs.length === 0) return false;
	var matchOne = function(text, pat) {
		var s = String(text);
		if (pat instanceof RegExp) {
			pat.lastIndex = 0;
			return pat.test(s);
		}
		return s.indexOf(String(pat)) !== -1;
	};
	if (Array.isArray(pattern)) {
		if (pattern.length === 0) return false;
		if (o.and) {
			return pattern.every(function(p) {
				return msgs.some(function(m) { return matchOne(m, p); });
			});
		}
		return pattern.some(function(p) {
			return msgs.some(function(m) { return matchOne(m, p); });
		});
	}
	return msgs.some(function(m) { return matchOne(m, pattern); });
}

function parseJSON(str) {
	if (str === undefined || str === null) return null;
	if (typeof str !== 'string') return str;
	var trimmed = str.trim();
	if (trimmed === '') return null;
	try {
		return JSON.parse(trimmed);
	} catch (e) {
		var res = __parseFallbackJSON(trimmed);
		if (res && res[1]) return JSON.parse(res[0]);
		return null;
	}
}

function __decodePointerSegment(seg) {
	return seg.replace(/~1/g, '/').replace(/~0/g, '~');
}

function __parseJSONPointer(ptr) {
	if (ptr === '' || ptr === undefined || ptr === null) return [];
	if (typeof ptr !== 'string' || ptr.charAt(0) !== '/') {
		throw new Error('jsonPatch: invalid JSON pointer: ' + String(ptr));
	}
	return ptr.slice(1).split('/').map(__decodePointerSegment);
}

function __guardUnsafeKey(key) {
	if (key === '__proto__' || key === 'constructor' || key === 'prototype') {
		throw new Error('jsonPatch: forbidden property name: ' + key);
	}
}

function __parseArrayIndex(seg, len, allowAppend) {
	if (allowAppend && seg === '-') return len;
	if (!/^(0|[1-9]\d*)$/.test(seg)) {
		throw new Error('jsonPatch: invalid array index: ' + seg);
	}
	var idx = Number(seg);
	var max = allowAppend ? len : len - 1;
	if (idx < 0 || idx > max) {
		throw new Error('jsonPatch: array index out of bounds: ' + seg);
	}
	return idx;
}

function __resolveParent(root, segs) {
	var cur = root;
	for (var i = 0; i < segs.length - 1; i++) {
		var seg = segs[i];
		__guardUnsafeKey(seg);
		if (Array.isArray(cur)) {
			var idx = __parseArrayIndex(seg, cur.length, false);
			cur = cur[idx];
		} else if (cur !== null && typeof cur === 'object') {
			if (!Object.prototype.hasOwnProperty.call(cur, seg)) {
				throw new Error('jsonPatch: parent path does not exist: ' + seg);
			}
			cur = cur[seg];
		} else {
			throw new Error('jsonPatch: cannot traverse non-container at segment: ' + seg);
		}
	}
	return cur;
}

function __getAtPointer(root, ptr) {
	var segs = __parseJSONPointer(ptr);
	if (segs.length === 0) return root;
	var parent = __resolveParent(root, segs);
	var key = segs[segs.length - 1];
	__guardUnsafeKey(key);
	if (Array.isArray(parent)) {
		return parent[__parseArrayIndex(key, parent.length, false)];
	}
	if (parent !== null && typeof parent === 'object') {
		if (!Object.prototype.hasOwnProperty.call(parent, key)) {
			throw new Error('jsonPatch: path does not exist: ' + ptr);
		}
		return parent[key];
	}
	throw new Error('jsonPatch: path parent is not a container: ' + ptr);
}

function __addAtPointer(root, ptr, value) {
	var segs = __parseJSONPointer(ptr);
	if (segs.length === 0) return _.cloneDeep(value);
	var parent = __resolveParent(root, segs);
	var key = segs[segs.length - 1];
	__guardUnsafeKey(key);
	if (Array.isArray(parent)) {
		var idx = __parseArrayIndex(key, parent.length, true);
		if (idx === parent.length) parent.push(_.cloneDeep(value));
		else parent.splice(idx, 0, _.cloneDeep(value));
		return root;
	}
	if (parent !== null && typeof parent === 'object') {
		parent[key] = _.cloneDeep(value);
		return root;
	}
	throw new Error('jsonPatch: add parent is not a container: ' + ptr);
}

function __removeAtPointer(root, ptr) {
	var segs = __parseJSONPointer(ptr);
	if (segs.length === 0) {
		throw new Error('jsonPatch: cannot remove root document');
	}
	var parent = __resolveParent(root, segs);
	var key = segs[segs.length - 1];
	__guardUnsafeKey(key);
	if (Array.isArray(parent)) {
		var idx = __parseArrayIndex(key, parent.length, false);
		var removed = parent[idx];
		parent.splice(idx, 1);
		return removed;
	}
	if (parent !== null && typeof parent === 'object') {
		if (!Object.prototype.hasOwnProperty.call(parent, key)) {
			throw new Error('jsonPatch: remove path does not exist: ' + ptr);
		}
		var val = parent[key];
		delete parent[key];
		return val;
	}
	throw new Error('jsonPatch: remove parent is not a container: ' + ptr);
}

function __replaceAtPointer(root, ptr, value) {
	var segs = __parseJSONPointer(ptr);
	if (segs.length === 0) return _.cloneDeep(value);
	var parent = __resolveParent(root, segs);
	var key = segs[segs.length - 1];
	__guardUnsafeKey(key);
	if (Array.isArray(parent)) {
		var idx = __parseArrayIndex(key, parent.length, false);
		parent[idx] = _.cloneDeep(value);
		return root;
	}
	if (parent !== null && typeof parent === 'object') {
		if (!Object.prototype.hasOwnProperty.call(parent, key)) {
			throw new Error('jsonPatch: replace path does not exist: ' + ptr);
		}
		parent[key] = _.cloneDeep(value);
		return root;
	}
	throw new Error('jsonPatch: replace parent is not a container: ' + ptr);
}

function jsonPatch(dest, ops) {
	var doc = _.cloneDeep(dest);
	if (!Array.isArray(ops)) {
		throw new Error('jsonPatch: operations must be an array');
	}
	for (var i = 0; i < ops.length; i++) {
		var op = ops[i];
		if (!op || typeof op !== 'object') {
			throw new Error('jsonPatch: operation must be an object');
		}
		switch (op.op) {
		case 'add':
			doc = __addAtPointer(doc, op.path, op.value);
			break;
		case 'remove':
			__removeAtPointer(doc, op.path);
			break;
		case 'replace':
			doc = __replaceAtPointer(doc, op.path, op.value);
			break;
		case 'move':
			if (typeof op.from !== 'string') {
				throw new Error('jsonPatch: move requires string from');
			}
			if (op.from === op.path) break;
			if (typeof op.path === 'string' && op.path.indexOf(op.from + '/') === 0) {
				throw new Error('jsonPatch: cannot move a value into its own descendant');
			}
			var moved = __removeAtPointer(doc, op.from);
			doc = __addAtPointer(doc, op.path, moved);
			break;
		case 'copy':
			if (typeof op.from !== 'string') {
				throw new Error('jsonPatch: copy requires string from');
			}
			var copied = __getAtPointer(doc, op.from);
			doc = __addAtPointer(doc, op.path, copied);
			break;
		case 'test':
			var actual = __getAtPointer(doc, op.path);
			if (!_.isEqual(actual, op.value)) {
				throw new Error('jsonPatch: test failed at path ' + String(op.path));
			}
			break;
		default:
			throw new Error('jsonPatch: unsupported op: ' + String(op.op));
		}
	}
	return doc;
}

function patchVariables(key, ops, opts) {
	var o = __normalizeVarOpts(opts);
	var readOpts = _.clone(o);
	readOpts.clone = true;
	var cur = getvar(key, readOpts);
	var patched = jsonPatch(cur, ops);
	return setvar(key, patched, o);
}

function evalTemplate(code, extraContext) {
	if (code === undefined || code === null) return '';
	var locals = (extraContext && typeof extraContext === 'object') ? extraContext : null;
	return __evalTemplateGo(String(code), locals);
}

function getchar() {
	return _.cloneDeep(__charData);
}
var getChara = getchar;
var getCharData = getchar;

function getpreset(idOrName) {
	if (idOrName === undefined || idOrName === null) return '';
	return __getpresetGo(String(idOrName));
}
var getPresetPrompt = getpreset;
`
