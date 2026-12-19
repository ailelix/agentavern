package macro

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/ailelix/AgenTavern/internal/dice"
)

var chineseWeekdays = [...]string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}

func isStaticMacro(name string) bool {
	switch name {
	case "char", "user", "model", "newline", "noop", "original",
		"description", "personality", "scenario", "persona",
		"mesexamples", "mesexamplesraw", "charprompt", "charjailbreak", "charinstruction":
		return true
	default:
		return false
	}
}

func (c *evalContext) evalTag(inner string, depth int) string {
	raw := "{{" + inner + "}}"
	name, arg, hasArg, kind := parseMacroTag(inner)
	if name == "" {
		return raw
	}

	if c.opts.StaticOnly && !isStaticMacro(name) {
		return raw
	}
	if c.opts.DynamicOnly && isStaticMacro(name) {
		return raw
	}

	switch name {
	// Static scalar macros
	case "char":
		if hasArg {
			return raw
		}
		if c.engine.env.Char != "" {
			return c.engine.env.Char
		}
		return raw
	case "user":
		if hasArg {
			return raw
		}
		if c.engine.env.User != "" {
			return c.engine.env.User
		}
		return raw
	case "model":
		if hasArg {
			return raw
		}
		return c.engine.env.Model
	case "newline":
		if hasArg {
			return raw
		}
		return "\n"
	case "noop":
		if hasArg {
			return raw
		}
		return ""
	case "original":
		if hasArg {
			return raw
		}
		return c.engine.env.Original

	// Static character / persona multiline fields
	case "description":
		return c.expandField("description", c.engine.env.Description, hasArg, raw, depth)
	case "personality":
		return c.expandField("personality", c.engine.env.Personality, hasArg, raw, depth)
	case "scenario":
		return c.expandField("scenario", c.engine.env.Scenario, hasArg, raw, depth)
	case "persona":
		return c.expandField("persona", c.engine.env.Persona, hasArg, raw, depth)
	case "mesexamples":
		return c.expandField("mesexamples", c.engine.env.MesExamples, hasArg, raw, depth)
	case "mesexamplesraw":
		return c.expandField("mesexamplesraw", c.engine.env.MesExamples, hasArg, raw, depth)
	case "charprompt":
		return c.expandField("charprompt", c.engine.env.CharPrompt, hasArg, raw, depth)
	case "charjailbreak":
		return c.expandField("charjailbreak", c.engine.env.CharJailbreak, hasArg, raw, depth)
	case "charinstruction":
		return c.expandField("charinstruction", c.engine.env.CharJailbreak, hasArg, raw, depth)

	// Pure string helper
	case "reverse":
		if !hasArg {
			return raw
		}
		runes := []rune(arg)
		for i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {
			runes[i], runes[j] = runes[j], runes[i]
		}
		return string(runes)

	// Local variable macros
	case "setvar":
		if !hasArg {
			return raw
		}
		key, val, ok := splitKeyVal(arg, kind)
		if !ok || key == "" {
			return raw
		}
		c.engine.setLocal(key, val)
		return ""
	case "getvar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		return c.getLocalOrExternal(key)
	case "var":
		if !hasArg {
			return raw
		}
		key, val, ok := splitKeyVal(arg, kind)
		if key == "" {
			return raw
		}
		if ok {
			c.engine.setLocal(key, val)
			return ""
		}
		return c.getLocalOrExternal(key)
	case "addvar":
		if !hasArg {
			return raw
		}
		key, delta, ok := splitKeyVal(arg, kind)
		if !ok || key == "" {
			return raw
		}
		c.engine.setLocal(key, addVarValues(c.engine.getLocal(key), delta))
		return ""
	case "incvar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		next := stepNumericVar(c.engine.getLocal(key), 1)
		c.engine.setLocal(key, next)
		return next
	case "decvar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		next := stepNumericVar(c.engine.getLocal(key), -1)
		c.engine.setLocal(key, next)
		return next
	case "flushvar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		c.engine.flushLocal(key)
		return ""

	// Global variable macros
	case "setglobalvar":
		if !hasArg {
			return raw
		}
		key, val, ok := splitKeyVal(arg, kind)
		if !ok || key == "" {
			return raw
		}
		c.engine.setGlobal(key, val)
		return ""
	case "getglobalvar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		return c.engine.getGlobal(key)
	case "addglobalvar":
		if !hasArg {
			return raw
		}
		key, delta, ok := splitKeyVal(arg, kind)
		if !ok || key == "" {
			return raw
		}
		cur := c.engine.getGlobal(key)
		c.engine.setGlobal(key, addVarValues(cur, delta))
		return ""
	case "incglobalvar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		next := stepNumericVar(c.engine.getGlobal(key), 1)
		c.engine.setGlobal(key, next)
		return next
	case "decglobalvar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		next := stepNumericVar(c.engine.getGlobal(key), -1)
		c.engine.setGlobal(key, next)
		return next
	case "flushglobalvar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		c.engine.flushGlobal(key)
		return ""

	// Deterministic chat-seeded choice (Volatile = false)
	case "pick":
		if !hasArg {
			return raw
		}
		items := splitMacroList(arg)
		if len(items) == 0 {
			return raw
		}
		key := fmt.Sprintf("%s#%d", c.opts.Source, c.pickIdx)
		c.pickIdx++
		if len(items) == 1 {
			return items[0]
		}
		return items[pickIndex(len(items), c.engine.env.ChatID, key)]

	// Volatile random & dice
	case "random":
		if !hasArg {
			return raw
		}
		items := splitMacroList(arg)
		if len(items) == 0 {
			return raw
		}
		c.volatile = true
		if len(items) == 1 {
			return items[0]
		}
		return items[c.engine.randInt(len(items))]
	case "roll":
		expr := strings.TrimSpace(arg)
		if !hasArg || expr == "" {
			return raw
		}
		res, err := dice.Eval(expr, dice.DefaultMaxCount, dice.MacroMaxSides, c.engine.randInt)
		if err != nil {
			return raw
		}
		c.volatile = true
		return strconv.Itoa(res.Total)

	// Volatile time & date macros
	case "time", "date", "weekday", "isotime", "isodate":
		if hasArg {
			return raw
		}
		c.volatile = true
		return evalNow(c.engine.now, name)
	case "time_utc":
		offset := 0.0
		if hasArg {
			parsed, err := strconv.ParseFloat(strings.TrimSpace(arg), 64)
			if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < -24 || parsed > 24 {
				return raw
			}
			offset = parsed
		}
		c.volatile = true
		return evalTimeUTC(c.engine.now, offset)

	// Volatile message context macros
	case "lastmessage":
		if hasArg {
			return raw
		}
		c.volatile = true
		return evalLast(c.engine.env.Messages, "message")
	case "lastusermessage":
		if hasArg {
			return raw
		}
		c.volatile = true
		return evalLast(c.engine.env.Messages, "user")
	case "lastcharmessage":
		if hasArg {
			return raw
		}
		c.volatile = true
		return evalLast(c.engine.env.Messages, "char")
	case "lastmessageid":
		if hasArg {
			return raw
		}
		c.volatile = true
		return evalLast(c.engine.env.Messages, "id")
	case "input":
		if hasArg {
			return raw
		}
		c.volatile = true
		if c.engine.env.Input != "" {
			return c.engine.env.Input
		}
		return evalLast(c.engine.env.Messages, "input")

	// Volatile scoped variable macros (ST / MVU)
	case "get_message_variable":
		return c.evalScopedVar("message", arg, hasArg, false, raw)
	case "get_chat_variable":
		return c.evalScopedVar("chat", arg, hasArg, false, raw)
	case "get_character_variable":
		return c.evalScopedVar("character", arg, hasArg, false, raw)
	case "get_global_variable":
		return c.evalScopedVar("global", arg, hasArg, false, raw)
	case "format_message_variable":
		return c.evalScopedVar("message", arg, hasArg, true, raw)
	case "format_chat_variable":
		return c.evalScopedVar("chat", arg, hasArg, true, raw)
	case "format_character_variable":
		return c.evalScopedVar("character", arg, hasArg, true, raw)
	case "format_global_variable":
		return c.evalScopedVar("global", arg, hasArg, true, raw)

	default:
		if !hasArg {
			if offset, ok := parseTimeUTCName(name); ok {
				c.volatile = true
				return evalTimeUTC(c.engine.now, offset)
			}
		}
		return raw
	}
}

func (c *evalContext) expandField(name, val string, hasArg bool, raw string, depth int) string {
	if hasArg {
		return raw
	}
	if val == "" {
		return ""
	}
	// Canonicalize alias names so self-reference guards work across aliases.
	canon := name
	switch name {
	case "mesexamplesraw":
		canon = "mesexamples"
	case "charinstruction":
		canon = "charjailbreak"
	}
	if c.activeFields[canon] || depth >= maxDepth {
		return raw
	}
	c.activeFields[canon] = true
	defer delete(c.activeFields, canon)
	return c.evalText(val, depth)
}

func (c *evalContext) getLocalOrExternal(key string) string {
	if val, ok := c.engine.local[key]; ok {
		return val
	}
	if c.engine.localFlushed[key] {
		return ""
	}
	c.volatile = true
	if val, ok := c.engine.lookupExternalVar(key); ok {
		return formatVarValue(val)
	}
	return ""
}

func (e *Engine) getLocal(key string) string {
	if val, ok := e.local[key]; ok {
		return val
	}
	if e.localFlushed[key] {
		return ""
	}
	if val, ok := lookupNamespace(e.env.Vars.Chat, key); ok {
		return formatVarValue(val)
	}
	return ""
}

func (e *Engine) getGlobal(key string) string {
	if val, ok := e.globalOverlay[key]; ok {
		return val
	}
	if e.globalFlushed[key] {
		return ""
	}
	if val, ok := lookupNamespace(e.env.Vars.Global, key); ok {
		return formatVarValue(val)
	}
	return ""
}

func (c *evalContext) evalScopedVar(scope, arg string, hasArg, asYAML bool, raw string) string {
	path := strings.TrimSpace(arg)
	if !hasArg || path == "" {
		return raw
	}
	c.volatile = true
	val, ok := lookupNamespace(c.engine.scopeMap(scope), path)
	if !ok {
		return ""
	}
	if asYAML {
		return formatVarYAML(val)
	}
	return formatVarValue(val)
}

func capValue(s string) string {
	if len(s) > maxOutputBytes {
		return s[:maxOutputBytes]
	}
	return s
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

func evalLast(msgs []Message, kind string) string {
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

func evalTimeUTC(now time.Time, offsetHours float64) string {
	secs := int(math.Round(offsetHours * 3600))
	zone := time.FixedZone("UTC", secs)
	return now.In(zone).Format("15:04")
}
