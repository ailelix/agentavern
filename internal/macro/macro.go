// Package macro parses, scans, and evaluates SillyTavern and MVU macros in pure Go.
package macro

import (
	"math/rand/v2"
	"strconv"
	"strings"
	"time"
)

var supported = map[string]bool{
	// Static / character / base macros
	"char":            true,
	"user":            true,
	"description":     true,
	"personality":     true,
	"scenario":        true,
	"persona":         true,
	"mesexamples":     true,
	"mesexamplesraw":  true,
	"charprompt":      true,
	"charjailbreak":   true,
	"charinstruction": true,
	"newline":         true,
	"noop":            true,
	"original":        true,
	"model":           true,

	// Comments, whitespace, string utilities
	"//":      true,
	"trim":    true,
	"reverse": true,

	// Local variable macros
	"setvar": true,
	"getvar": true,
	"addvar": true,
	"incvar": true,
	"decvar": true,
	"var":    true,

	// Global variable macros
	"setglobalvar": true,
	"getglobalvar": true,
	"addglobalvar": true,
	"incglobalvar": true,
	"decglobalvar": true,

	// Deterministic chat-seeded choice
	"pick": true,

	// Dynamic / volatile macros
	"random":                    true,
	"roll":                      true,
	"lastmessage":               true,
	"lastusermessage":           true,
	"lastcharmessage":           true,
	"lastmessageid":             true,
	"input":                     true,
	"time":                      true,
	"date":                      true,
	"weekday":                   true,
	"isotime":                   true,
	"isodate":                   true,
	"time_utc":                  true,
	"get_message_variable":      true,
	"get_chat_variable":         true,
	"get_character_variable":    true,
	"get_global_variable":       true,
	"format_message_variable":   true,
	"format_chat_variable":      true,
	"format_character_variable": true,
	"format_global_variable":    true,
}

// IsSupported reports whether the macro name (case-insensitive) is supported.
func IsSupported(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if supported[lower] {
		return true
	}
	_, ok := parseTimeUTCName(lower)
	return ok
}

// parseTimeUTCName parses names of the form "time_utc+8", "time_utc-5", or "time_utc+5.5".
func parseTimeUTCName(lower string) (float64, bool) {
	if !strings.HasPrefix(lower, "time_utc") || len(lower) <= len("time_utc") {
		return 0, false
	}
	rest := lower[len("time_utc"):]
	if rest[0] != '+' && rest[0] != '-' {
		return 0, false
	}
	offset, err := strconv.ParseFloat(rest, 64)
	if err != nil || offset < -24 || offset > 24 {
		return 0, false
	}
	return offset, true
}

// Message is a minimal conversation message view exposed to message macros.
type Message struct {
	Role    string
	Content string
}

// Vars holds read-only variable namespace snapshots for macro evaluation.
type Vars struct {
	Message   map[string]any
	Chat      map[string]any
	Character map[string]any
	Global    map[string]any
	Initial   map[string]any
}

// Env supplies static fields, dynamic turn context, and variable snapshots to an Engine.
type Env struct {
	// Static / character / persona fields
	Char          string
	User          string
	Description   string
	Personality   string
	Scenario      string
	Persona       string
	MesExamples   string
	CharPrompt    string
	CharJailbreak string
	Model         string
	Original      string

	// Dynamic context
	ChatID   uint64
	Now      time.Time
	Messages []Message
	Input    string // defaults to last user message in Messages when empty

	// Variable namespaces (read-only snapshots from chat/character/global/state)
	Vars Vars

	// Optional deterministic RNG hook for tests (defaults to math/rand/v2.IntN)
	RandInt func(n int) int
}

// EvalOptions configures a single Engine.Eval call.
type EvalOptions struct {
	Source      string // e.g. "preset:42", "lore:7", "char:greeting" (seeds {{pick}})
	StaticOnly  bool   // only expand static macros (preserve random/roll/pick/time/message/var/comment/trim)
	DynamicOnly bool   // preserve static macros (char/user/character fields); evaluate dynamic/comment/trim/vars
}

// Result holds the evaluated text and whether any volatile macro or external var lookup occurred.
type Result struct {
	Text     string
	Volatile bool
}

// Engine evaluates SillyTavern macros while preserving per-turn local and global variable overlays.
type Engine struct {
	env           Env
	now           time.Time
	randInt       func(n int) int
	local         map[string]string
	globalOverlay map[string]string
}

// New creates a new macro Engine for a single turn or render session.
func New(env Env) *Engine {
	now := env.Now
	if now.IsZero() {
		now = time.Now()
	}
	rng := env.RandInt
	if rng == nil {
		rng = rand.IntN
	}
	return &Engine{
		env:           env,
		now:           now,
		randInt:       rng,
		local:         make(map[string]string),
		globalOverlay: make(map[string]string),
	}
}

// Eval evaluates all applicable macros in text according to opts.
func (e *Engine) Eval(text string, opts EvalOptions) Result {
	if text == "" {
		return Result{}
	}
	if e == nil {
		return Result{Text: text}
	}
	ctx := &evalContext{
		engine:       e,
		opts:         opts,
		activeFields: make(map[string]bool),
	}
	out := ctx.evalText(text, 0)
	return Result{
		Text:     out,
		Volatile: ctx.volatile,
	}
}

// LocalVars returns a copy of local variables written by setvar/addvar/incvar/decvar/var.
func (e *Engine) LocalVars() map[string]string {
	if e == nil || len(e.local) == 0 {
		return nil
	}
	out := make(map[string]string, len(e.local))
	for k, v := range e.local {
		out[k] = v
	}
	return out
}

// GlobalVars returns a copy of global variables written by *globalvar macros.
func (e *Engine) GlobalVars() map[string]string {
	if e == nil || len(e.globalOverlay) == 0 {
		return nil
	}
	out := make(map[string]string, len(e.globalOverlay))
	for k, v := range e.globalOverlay {
		out[k] = v
	}
	return out
}
