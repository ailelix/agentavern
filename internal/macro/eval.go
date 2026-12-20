package macro

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ailelix/AgenTavern/internal/dice"
)

var reERAMacro = regexp.MustCompile(`(?i)^\s*era(-withmeta)?\s*:\s*(.+?)\s*$`)

var chineseWeekdays = [...]string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}

func isStaticMacro(name string) bool {
	switch name {
	case "char", "user", "group", "groupnotmuted", "notchar",
		"model", "newline", "space", "noop", "original",
		"description", "personality", "scenario", "persona",
		"mesexamples", "mesexamplesraw", "charprompt", "charjailbreak", "charinstruction",
		"charcreatornotes", "charfirstmessage", "charversion", "ismobile",
		"hasextension", "banned", "outlet":
		return true
	default:
		return false
	}
}

func (c *evalContext) evalTag(inner string, depth int) string {
	raw := "{{" + inner + "}}"
	if m := reERAMacro.FindStringSubmatch(inner); len(m) == 3 {
		if c.opts.StaticOnly {
			return raw
		}
		c.volatile = true
		return c.evalERAPath(m[2])
	}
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
	case "group":
		if hasArg {
			return raw
		}
		return c.engine.env.Group
	case "groupnotmuted":
		if hasArg {
			return raw
		}
		return c.engine.env.GroupNotMuted
	case "notchar":
		if hasArg {
			return raw
		}
		return c.engine.env.NotChar
	case "charversion":
		if hasArg {
			return raw
		}
		return c.engine.env.CharVersion
	case "ismobile":
		if hasArg {
			return raw
		}
		if c.engine.env.IsMobile {
			return "true"
		}
		return "false"
	case "newline":
		if hasArg {
			return raw
		}
		return "\n"
	case "space":
		if !hasArg {
			return " "
		}
		countStr := strings.TrimSpace(arg)
		if countStr == "" {
			return " "
		}
		count, err := strconv.Atoi(countStr)
		if err != nil || count < 0 {
			return raw
		}
		if count > maxOutputBytes {
			count = maxOutputBytes
		}
		return strings.Repeat(" ", count)
	case "noop", "banned", "outlet":
		return ""
	case "comment":
		if !hasArg {
			return raw
		}
		return ""
	case "hasextension":
		if !hasArg {
			return raw
		}
		ext := strings.TrimSpace(arg)
		if ext == "" {
			return raw
		}
		if c.engine.hasExtension(ext) {
			return "true"
		}
		return "false"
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
	case "charcreatornotes":
		return c.expandField("charcreatornotes", c.engine.env.CharCreatorNotes, hasArg, raw, depth)
	case "charfirstmessage":
		return c.expandField("charfirstmessage", c.engine.env.CharFirstMessage, hasArg, raw, depth)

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
		c.setLocalTracked(key, val, c.volatile)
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
			c.setLocalTracked(key, val, c.volatile)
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
		_, inLocal := c.engine.local[key]
		// Reading an unset local falls back to external chat vars; preserve taint if already dirty or eval is volatile.
		dirty := !inLocal || c.engine.localFlushed[key] || c.volatile
		if dirty {
			c.volatile = true
		}
		c.setLocalTracked(key, addVarValues(c.engine.getLocal(key), delta), dirty)
		return ""
	case "incvar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		c.volatile = true
		next := stepNumericVar(c.engine.getLocal(key), 1)
		c.setLocalTracked(key, next, true)
		return next
	case "decvar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		c.volatile = true
		next := stepNumericVar(c.engine.getLocal(key), -1)
		c.setLocalTracked(key, next, true)
		return next
	case "flushvar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		c.volatile = true
		c.engine.flushLocal(key)
		return ""
	case "deletevar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		c.volatile = true
		c.engine.flushLocal(key)
		return ""
	case "hasvar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		c.volatile = true
		if c.engine.hasLocalVar(key) {
			return "true"
		}
		return "false"

	// Global variable macros
	case "setglobalvar":
		if !hasArg {
			return raw
		}
		key, val, ok := splitKeyVal(arg, kind)
		if !ok || key == "" {
			return raw
		}
		c.volatile = true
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
		c.volatile = true
		return c.engine.getGlobal(key)
	case "addglobalvar":
		if !hasArg {
			return raw
		}
		key, delta, ok := splitKeyVal(arg, kind)
		if !ok || key == "" {
			return raw
		}
		c.volatile = true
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
		c.volatile = true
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
		c.volatile = true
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
		c.volatile = true
		c.engine.flushGlobal(key)
		return ""
	case "deleteglobalvar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		c.volatile = true
		c.engine.flushGlobal(key)
		return ""
	case "hasglobalvar":
		if !hasArg {
			return raw
		}
		key := strings.TrimSpace(arg)
		if key == "" {
			return raw
		}
		c.volatile = true
		if c.engine.hasGlobalVar(key) {
			return "true"
		}
		return "false"

	// Volatile LittleWhiteBox chat variable macros
	case "xbgetvar":
		return c.evalXBGetVar(arg, hasArg, xbFmtPlain, raw)
	case "xbgetvar_yaml":
		return c.evalXBGetVar(arg, hasArg, xbFmtYAML, raw)
	case "xbgetvar_yaml_idx":
		return c.evalXBGetVar(arg, hasArg, xbFmtYAMLIdx, raw)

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
	case "idleduration":
		if hasArg {
			return raw
		}
		c.volatile = true
		if c.engine.env.LastMessageTime.IsZero() {
			return ""
		}
		return formatDuration(c.engine.now.Sub(c.engine.env.LastMessageTime))
	case "timediff":
		if !hasArg {
			return raw
		}
		t1Raw, t2Raw, ok := splitKeyVal(arg, kind)
		if !ok || strings.TrimSpace(t1Raw) == "" || strings.TrimSpace(t2Raw) == "" {
			return raw
		}
		c.volatile = true
		t1, ok1 := parseMacroTime(t1Raw, c.engine.now.Location())
		t2, ok2 := parseMacroTime(t2Raw, c.engine.now.Location())
		if !ok1 || !ok2 {
			return ""
		}
		d := t2.Sub(t1)
		if d < 0 {
			d = -d
		}
		return formatDuration(d)
	case "datetimeformat":
		if !hasArg {
			return raw
		}
		c.volatile = true
		return formatMomentTime(c.engine.now, arg)

	// Volatile chat / swipe / limit / state macros
	case "lastswipeid":
		if hasArg {
			return raw
		}
		c.volatile = true
		return strconv.Itoa(c.engine.env.LastSwipeID)
	case "currentswipeid":
		if hasArg {
			return raw
		}
		c.volatile = true
		return strconv.Itoa(c.engine.env.CurrentSwipeID)
	case "firstincludedmessageid":
		if hasArg {
			return raw
		}
		c.volatile = true
		return strconv.Itoa(c.engine.env.FirstIncludedMessageID)
	case "firstdisplayedmessageid":
		if hasArg {
			return raw
		}
		c.volatile = true
		return strconv.Itoa(c.engine.env.FirstDisplayedMessageID)
	case "allchatrange":
		if hasArg {
			return raw
		}
		c.volatile = true
		if len(c.engine.env.Messages) == 0 {
			return ""
		}
		return fmt.Sprintf("0-%d", len(c.engine.env.Messages)-1)
	case "maxprompt":
		if hasArg {
			return raw
		}
		c.volatile = true
		return strconv.Itoa(c.engine.env.MaxPrompt)
	case "maxcontext":
		if hasArg {
			return raw
		}
		c.volatile = true
		return strconv.Itoa(c.engine.env.MaxContext)
	case "maxresponse":
		if hasArg {
			return raw
		}
		c.volatile = true
		return strconv.Itoa(c.engine.env.MaxResponse)
	case "lastgenerationtype":
		if hasArg {
			return raw
		}
		c.volatile = true
		return c.engine.env.LastGenerationType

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

	// ERA empty volatile metadata macros
	case "era-schema", "era-issues", "era-tools", "era-toolresults", "era-exprfns":
		if hasArg {
			return raw
		}
		c.volatile = true
		return ""

	default:
		if !hasArg {
			trimmed := strings.TrimSpace(inner)
			if strings.HasPrefix(trimmed, "#") && len(trimmed) > 1 {
				trimmed = trimmed[1:]
			}
			if isVarShorthandName(trimmed) {
				if trimmed[0] == '.' {
					return c.evalLocalShorthand(trimmed[1:])
				}
				return c.evalGlobalShorthand(trimmed[1:])
			}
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

// setLocalTracked writes key into e.local. Because local is checked before localFlushed
// everywhere, setting localFlushed[key] = true while key remains in local tracks ADR-0003
// volatility taint without changing Engine's struct layout (clean overwrites clear it via setLocal).
func (c *evalContext) setLocalTracked(key, val string, dirty bool) {
	c.engine.setLocal(key, val)
	if dirty {
		c.engine.localFlushed[key] = true
	}
}

func (c *evalContext) getLocalOrExternal(key string) string {
	if val, ok := c.engine.local[key]; ok {
		if c.engine.localFlushed[key] {
			c.volatile = true
		}
		return val
	}
	if c.engine.localFlushed[key] {
		c.volatile = true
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

type xbFormat int

const (
	xbFmtPlain xbFormat = iota
	xbFmtYAML
	xbFmtYAMLIdx
)

func (e *Engine) hasExtension(name string) bool {
	if len(e.env.InstalledExtensions) == 0 {
		return false
	}
	if v, ok := e.env.InstalledExtensions[name]; ok {
		return v
	}
	lower := strings.ToLower(name)
	for k, v := range e.env.InstalledExtensions {
		if strings.ToLower(k) == lower {
			return v
		}
	}
	return false
}

func (e *Engine) hasLocalVar(key string) bool {
	if _, ok := e.local[key]; ok {
		return true
	}
	if e.localFlushed[key] {
		return false
	}
	if _, ok := lookupNamespace(e.env.Vars.Chat, key); ok {
		return true
	}
	_, ok := lookupNamespace(e.env.ChatVarsRaw, key)
	return ok
}

func (e *Engine) hasGlobalVar(key string) bool {
	if _, ok := e.globalOverlay[key]; ok {
		return true
	}
	if e.globalFlushed[key] {
		return false
	}
	_, ok := lookupNamespace(e.env.Vars.Global, key)
	return ok
}

func (c *evalContext) evalLocalShorthand(key string) string {
	c.volatile = true
	if val, ok := c.engine.local[key]; ok {
		return val
	}
	if c.engine.localFlushed[key] {
		return ""
	}
	if val, ok := lookupNamespace(c.engine.env.Vars.Chat, key); ok {
		return formatVarValue(val)
	}
	if val, ok := lookupNamespace(c.engine.env.ChatVarsRaw, key); ok {
		return formatVarValue(val)
	}
	return ""
}

func (c *evalContext) evalGlobalShorthand(key string) string {
	c.volatile = true
	return c.engine.getGlobal(key)
}

func (c *evalContext) evalXBGetVar(arg string, hasArg bool, mode xbFormat, raw string) string {
	path := strings.TrimSpace(arg)
	if !hasArg || path == "" {
		return raw
	}
	c.volatile = true
	var val any
	found := false
	if s, ok := c.engine.local[path]; ok {
		val, found = s, true
	} else if c.engine.localFlushed[path] {
		return ""
	} else if v, ok := lookupNamespace(c.engine.env.ChatVarsRaw, path); ok {
		val, found = v, true
	} else if v, ok := lookupNamespace(c.engine.env.Vars.Chat, path); ok {
		val, found = v, true
	}
	if !found {
		return ""
	}
	switch mode {
	case xbFmtYAML:
		return formatVarYAML(val)
	case xbFmtYAMLIdx:
		return formatVarYAMLIndexed(val)
	default:
		return formatVarValue(val)
	}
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
