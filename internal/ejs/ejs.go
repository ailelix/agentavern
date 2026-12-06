package ejs

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
)

//go:embed lodash.min.js
var lodashJS string

const (
	renderTimeout  = 200 * time.Millisecond
	maxOutputBytes = 64 * 1024
)

// ErrOutputLimitExceeded is returned when rendered EJS output exceeds 64KB.
var ErrOutputLimitExceeded = errors.New("ejs: output exceeds 64KB limit")

// Env supplies isolated variable namespaces for EJS template rendering.
type Env struct {
	Message map[string]any // message-level namespace (e.g. {"stat_data": stateRoot})
	Chat    map[string]any // chat-level variables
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

	if err := vm.Set("__msgJSON", string(msgJSON)); err != nil {
		return nil, err
	}
	if err := vm.Set("__chatJSON", string(chatJSON)); err != nil {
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

const runtimeHelpersJS = `
var __message = JSON.parse(__msgJSON);
var __chat = JSON.parse(__chatJSON);
var __MISSING = {};

function __selectNamespace(opts) {
	if (opts && opts.scope === 'chat') {
		return __chat;
	}
	return __message;
}

function getvar(path, opts) {
	if (path === undefined || path === null || path === '') {
		return opts && 'defaults' in opts ? opts.defaults : undefined;
	}
	if (opts && opts.scope === 'chat') {
		var cv = _.get(__chat, path, __MISSING);
		if (cv !== __MISSING) {
			return cv;
		}
		return 'defaults' in opts ? opts.defaults : undefined;
	}
	if (opts && opts.scope === 'message') {
		var mv = _.get(__message, path, __MISSING);
		if (mv !== __MISSING) {
			return mv;
		}
		return 'defaults' in opts ? opts.defaults : undefined;
	}
	var val = _.get(__message, path, __MISSING);
	if (val !== __MISSING) {
		return val;
	}
	val = _.get(__chat, path, __MISSING);
	if (val !== __MISSING) {
		return val;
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
