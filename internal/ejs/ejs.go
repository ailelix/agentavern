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
	"time"

	"github.com/dop251/goja"
	"gopkg.in/yaml.v3"

	"github.com/ailelix/AgenTavern/internal/dice"
	"github.com/ailelix/AgenTavern/internal/state"
)

//go:embed lodash.min.js
var lodashJS string

const (
	renderTimeout  = 200 * time.Millisecond
	maxOutputBytes = 64 * 1024
)

// ErrOutputLimitExceeded is returned when rendered EJS output exceeds 64KB.
var ErrOutputLimitExceeded = errors.New("ejs: output exceeds 64KB limit")

// EnvMessage is a minimal branch message view exposed to EJS macro helpers.
type EnvMessage struct {
	Role    string
	Content string
}

// Env supplies isolated variable namespaces and turn metadata for EJS template rendering.
type Env struct {
	Message   map[string]any // message-level namespace (e.g. {"stat_data": stateRoot})
	Chat      map[string]any // chat-level variables
	Global    map[string]any // global-level variables
	Character map[string]any // character-level variables
	Messages  []EnvMessage   // current branch messages in original text, ending with this turn's user message
	ChatID    uint64         // seed for deterministic __pick
	Now       time.Time      // injected clock; defaults to time.Now() when zero
}

// Renderer executes EJS templates inside a single goja runtime.
// Create at most one Renderer per turn.
type Renderer struct {
	mu        sync.Mutex
	vm        *goja.Runtime
	log       *slog.Logger
	loggedSet bool
}

// NewRenderer creates a Renderer preloaded with lodash 4.17.21 and variable helpers.
// Any mutations via setvar/incvar/decvar affect only the in-memory copy held by this Renderer.
func NewRenderer(env Env) (*Renderer, error) {
	vm := goja.New()
	if _, err := vm.RunString(lodashJS); err != nil {
		return nil, fmt.Errorf("ejs: load lodash: %w", err)
	}

	r := &Renderer{
		vm:  vm,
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

	now := env.Now
	if now.IsZero() {
		now = time.Now()
	}

	if err := vm.Set("__msgJSON", string(msgJSON)); err != nil {
		return nil, err
	}
	if err := vm.Set("__chatJSON", string(chatJSON)); err != nil {
		return nil, err
	}
	if err := vm.Set("__charJSON", string(charJSON)); err != nil {
		return nil, err
	}
	if err := vm.Set("__globalJSON", string(globalJSON)); err != nil {
		return nil, err
	}
	if err := vm.Set("__randInt", func(n int) int {
		if n <= 1 {
			return 0
		}
		return rand.IntN(n)
	}); err != nil {
		return nil, err
	}
	if err := vm.Set("__pickIdx", func(n int, key string) int {
		if n <= 1 {
			return 0
		}
		return pickIndex(n, env.ChatID, key)
	}); err != nil {
		return nil, err
	}
	if err := vm.Set("__roll", func(expr string) (int, error) {
		res, err := dice.Eval(expr, dice.DefaultMaxCount, dice.MacroMaxSides, nil)
		if err != nil {
			return 0, err
		}
		return res.Total, nil
	}); err != nil {
		return nil, err
	}
	if err := vm.Set("__last", func(kind string) string {
		return evalLast(env.Messages, kind)
	}); err != nil {
		return nil, err
	}
	if err := vm.Set("__now", func(kind string) string {
		return evalNow(now, kind)
	}); err != nil {
		return nil, err
	}
	if err := vm.Set("__toYAML", func(rawJSON string) (string, error) {
		ov, err := state.ParseJSON([]byte(rawJSON))
		if err != nil {
			return "", err
		}
		b, err := yaml.Marshal(ov.ToYAMLNode())
		if err != nil {
			return "", err
		}
		return strings.TrimRight(string(b), "\n"), nil
	}); err != nil {
		return nil, err
	}
	if err := vm.Set("__onVarWrite", func(op, path string) {
		if !r.loggedSet {
			r.loggedSet = true
			r.log.Debug("ejs variable write is ephemeral (not persisted)", "op", op, "path", path)
		}
	}); err != nil {
		return nil, err
	}

	if _, err := vm.RunString(runtimeHelpersJS); err != nil {
		return nil, fmt.Errorf("ejs: init runtime helpers: %w", err)
	}

	return r, nil
}

// Render compiles and executes tpl within a 200ms execution timeout and 64KB output limit.
func (r *Renderer) Render(tpl string) (string, error) {
	if r == nil || r.vm == nil {
		return "", errors.New("ejs: nil renderer")
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	fnSrc, err := Compile(tpl)
	if err != nil {
		return "", err
	}

	var out strings.Builder
	var limitErr error

	appendStr := func(s string) {
		if s == "" || limitErr != nil {
			return
		}
		if out.Len()+len(s) > maxOutputBytes {
			limitErr = ErrOutputLimitExceeded
			r.vm.Interrupt(ErrOutputLimitExceeded)
			return
		}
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

	timer := time.AfterFunc(renderTimeout, func() {
		r.vm.Interrupt("ejs: render timeout (200ms)")
	})
	defer func() {
		timer.Stop()
		r.vm.ClearInterrupt()
	}()

	fnVal, err := r.vm.RunString(fnSrc)
	if err != nil {
		if limitErr != nil {
			return "", limitErr
		}
		return "", fmt.Errorf("ejs: compile error: %w", err)
	}
	fn, ok := goja.AssertFunction(fnVal)
	if !ok {
		return "", errors.New("ejs: compiled template is not a function")
	}

	_, err = fn(goja.Undefined(), r.vm.ToValue(appendCall), r.vm.ToValue(escapeCall), r.vm.ToValue(printCall))
	if limitErr != nil {
		return "", limitErr
	}
	if err != nil {
		return "", fmt.Errorf("ejs: runtime error: %w", err)
	}
	return out.String(), nil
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

const runtimeHelpersJS = `
var __message = JSON.parse(__msgJSON);
var __chat = JSON.parse(__chatJSON);
var __character = JSON.parse(__charJSON);
var __global = JSON.parse(__globalJSON);
var __MISSING = {};

function __selectNamespace(opts) {
	if (opts && opts.scope === 'chat') {
		return __chat;
	}
	if (opts && opts.scope === 'character') {
		return __character;
	}
	if (opts && opts.scope === 'global') {
		return __global;
	}
	return __message;
}

function __selectScopeObj(scope) {
	switch (scope) {
	case 'message':
		return __message;
	case 'chat':
		return __chat;
	case 'character':
		return __character;
	case 'global':
		return __global;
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

function getvar(path, opts) {
	if (path === undefined || path === null || path === '') {
		return opts && 'defaults' in opts ? opts.defaults : undefined;
	}
	if (opts && opts.scope) {
		var sv = _.get(__selectNamespace(opts), path, __MISSING);
		if (sv !== __MISSING) {
			return sv;
		}
		return 'defaults' in opts ? opts.defaults : undefined;
	}
	var scopes = [__message, __chat, __character, __global];
	for (var i = 0; i < scopes.length; i++) {
		var val = _.get(scopes[i], path, __MISSING);
		if (val !== __MISSING) {
			return val;
		}
	}
	if (opts && 'defaults' in opts) {
		return opts.defaults;
	}
	return undefined;
}

function setvar(path, value, opts) {
	__onVarWrite('setvar', String(path));
	var ns = __selectNamespace(opts);
	_.set(ns, path, value);
	return value;
}

function incvar(path, delta, opts) {
	__onVarWrite('incvar', String(path));
	var d = delta === undefined ? 1 : Number(delta);
	var cur = Number(getvar(path, opts));
	if (isNaN(cur)) cur = 0;
	var next = cur + d;
	_.set(__selectNamespace(opts), path, next);
	return next;
}

function decvar(path, delta, opts) {
	__onVarWrite('decvar', String(path));
	var d = delta === undefined ? 1 : Number(delta);
	var cur = Number(getvar(path, opts));
	if (isNaN(cur)) cur = 0;
	var next = cur - d;
	_.set(__selectNamespace(opts), path, next);
	return next;
}
`
