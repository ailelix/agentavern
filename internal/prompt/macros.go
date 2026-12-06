package prompt

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/ailelix/AgenTavern/internal/macro"
	"github.com/ailelix/AgenTavern/internal/model"
)

var reAnyMacro = regexp.MustCompile(`(?s)\{\{([^{}]*)\}\}`)

// StaticMacros holds chat-invariant values for static macro substitution and
// the segment source identifier used to seed deterministic {{pick}} macros.
type StaticMacros struct {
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
	Source        string
}

// StaticMacrosFrom constructs StaticMacros from a character, optional persona, and model name.
func StaticMacrosFrom(ch *model.Character, p *model.Persona, modelName string) StaticMacros {
	userName := "User"
	personaDesc := ""
	if p != nil {
		if p.Name != "" {
			userName = p.Name
		}
		personaDesc = p.Description
	}
	st := StaticMacros{
		User:    userName,
		Persona: personaDesc,
		Model:   modelName,
	}
	if ch != nil {
		st.Char = ch.Name
		st.Description = ch.Description
		st.Personality = ch.Personality
		st.Scenario = ch.Scenario
		st.MesExamples = ch.MesExample
		st.CharPrompt = ch.SystemPrompt
		st.CharJailbreak = ch.PostHistoryInstructions
	}
	return st
}

// IsSupportedMacro reports whether the macro name (case-insensitive) is handled by ExpandMacros.
func IsSupportedMacro(name string) bool {
	return macro.IsSupported(name)
}

// ExpandMacros replaces static macros with their values and rewrites dynamic macros into EJS calls.
func ExpandMacros(text string, st StaticMacros) string {
	if text == "" {
		return ""
	}
	out := ExpandStaticMacros(text, st)
	return rewriteDynamicMacros(out, st.Source)
}

// ExpandDynamicMacros rewrites only dynamic macros into EJS calls while preserving all static macros verbatim.
func ExpandDynamicMacros(text, source string) string {
	if text == "" {
		return ""
	}
	return rewriteDynamicMacros(text, source)
}

// ExpandStaticMacros replaces only static macros while preserving dynamic and unknown macros.
func ExpandStaticMacros(text string, st StaticMacros) string {
	if text == "" {
		return ""
	}
	// Pass 1a: expand character/persona field macros once so any {{char}}/{{user}} inside them
	// will be resolved in Pass 1b without risking recursion on self-referential fields.
	out := reAnyMacro.ReplaceAllStringFunc(text, func(raw string) string {
		inner := raw[2 : len(raw)-2]
		name, _, hasArg := parseMacroTag(inner)
		if hasArg {
			return raw
		}
		switch name {
		case "description":
			return st.Description
		case "personality":
			return st.Personality
		case "scenario":
			return st.Scenario
		case "persona":
			return st.Persona
		case "mesexamples", "mesexamplesraw":
			return st.MesExamples
		case "charprompt":
			return st.CharPrompt
		case "charjailbreak", "charinstruction":
			return st.CharJailbreak
		default:
			return raw
		}
	})

	// Pass 1b: expand scalar static macros.
	return reAnyMacro.ReplaceAllStringFunc(out, func(raw string) string {
		inner := raw[2 : len(raw)-2]
		name, _, hasArg := parseMacroTag(inner)
		if hasArg {
			return raw
		}
		switch name {
		case "char":
			if st.Char != "" {
				return st.Char
			}
			return raw
		case "user":
			if st.User != "" {
				return st.User
			}
			return raw
		case "newline":
			return "\n"
		case "noop", "original":
			return ""
		case "model":
			return st.Model
		default:
			return raw
		}
	})
}

func rewriteDynamicMacros(text, source string) string {
	pickIdx := 0
	return reAnyMacro.ReplaceAllStringFunc(text, func(raw string) string {
		inner := raw[2 : len(raw)-2]
		name, arg, hasArg := parseMacroTag(inner)
		switch name {
		case "random":
			if !hasArg {
				return raw
			}
			items := splitMacroList(arg)
			if len(items) == 0 {
				return raw
			}
			return fmt.Sprintf("<%%- __random(%s) %%>", encodeJSArg(items))
		case "pick":
			if !hasArg {
				return raw
			}
			items := splitMacroList(arg)
			if len(items) == 0 {
				return raw
			}
			seedKey := fmt.Sprintf("%s#%d", source, pickIdx)
			pickIdx++
			return fmt.Sprintf("<%%- __pick(%s, %s) %%>", encodeJSArg(items), encodeJSArg(seedKey))
		case "roll":
			expr := strings.TrimSpace(arg)
			if !hasArg || expr == "" {
				return raw
			}
			return fmt.Sprintf("<%%- __roll(%s) %%>", encodeJSArg(expr))
		case "lastmessage":
			if hasArg {
				return raw
			}
			return `<%- __last("message") %>`
		case "lastusermessage":
			if hasArg {
				return raw
			}
			return `<%- __last("user") %>`
		case "lastcharmessage":
			if hasArg {
				return raw
			}
			return `<%- __last("char") %>`
		case "lastmessageid":
			if hasArg {
				return raw
			}
			return `<%- __last("id") %>`
		case "input":
			if hasArg {
				return raw
			}
			return `<%- __last("input") %>`
		case "time":
			if hasArg {
				return raw
			}
			return `<%- __now("time") %>`
		case "date":
			if hasArg {
				return raw
			}
			return `<%- __now("date") %>`
		case "weekday":
			if hasArg {
				return raw
			}
			return `<%- __now("weekday") %>`
		case "isotime":
			if hasArg {
				return raw
			}
			return `<%- __now("isotime") %>`
		case "isodate":
			if hasArg {
				return raw
			}
			return `<%- __now("isodate") %>`
		case "get_message_variable":
			return rewriteVarMacro("__getv", "message", arg, hasArg, raw)
		case "get_chat_variable":
			return rewriteVarMacro("__getv", "chat", arg, hasArg, raw)
		case "get_character_variable":
			return rewriteVarMacro("__getv", "character", arg, hasArg, raw)
		case "get_global_variable":
			return rewriteVarMacro("__getv", "global", arg, hasArg, raw)
		case "format_message_variable":
			return rewriteVarMacro("__fmtv", "message", arg, hasArg, raw)
		case "format_chat_variable":
			return rewriteVarMacro("__fmtv", "chat", arg, hasArg, raw)
		case "format_character_variable":
			return rewriteVarMacro("__fmtv", "character", arg, hasArg, raw)
		case "format_global_variable":
			return rewriteVarMacro("__fmtv", "global", arg, hasArg, raw)
		default:
			return raw
		}
	})
}

func rewriteVarMacro(fn, scope, arg string, hasArg bool, raw string) string {
	path := strings.TrimSpace(arg)
	if !hasArg || path == "" {
		return raw
	}
	return fmt.Sprintf("<%%- %s(%s, %s) %%>", fn, encodeJSArg(scope), encodeJSArg(path))
}

func parseMacroTag(inner string) (name, arg string, hasArg bool) {
	trimmed := strings.TrimLeftFunc(inner, unicode.IsSpace)
	if trimmed == "" {
		return "", "", false
	}

	end := len(trimmed)
	sepKind := 0 // 0=none, 1=':', 2='::', 3=space
	if idx := strings.Index(trimmed, "::"); idx >= 0 && idx < end {
		end = idx
		sepKind = 2
	}
	if idx := strings.IndexByte(trimmed, ':'); idx >= 0 && idx < end {
		end = idx
		sepKind = 1
	}
	for i, r := range trimmed[:end] {
		if unicode.IsSpace(r) {
			end = i
			sepKind = 3
			break
		}
	}

	name = strings.ToLower(trimmed[:end])
	switch sepKind {
	case 2:
		return name, trimmed[end+2:], true
	case 1:
		return name, trimmed[end+1:], true
	case 3:
		rest := strings.TrimLeftFunc(trimmed[end:], unicode.IsSpace)
		if rest == "" {
			return name, "", false
		}
		if strings.HasPrefix(rest, "::") {
			return name, rest[2:], true
		}
		if strings.HasPrefix(rest, ":") {
			return name, rest[1:], true
		}
		return name, rest, true
	default:
		return name, "", false
	}
}

func splitMacroList(raw string) []string {
	if raw == "" {
		return nil
	}
	if strings.Contains(raw, "::") {
		return strings.Split(raw, "::")
	}
	var out []string
	var cur strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) && (raw[i+1] == ',' || raw[i+1] == '\\') {
			cur.WriteByte(raw[i+1])
			i++
			continue
		}
		if raw[i] == ',' {
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(raw[i])
	}
	out = append(out, strings.TrimSpace(cur.String()))
	return out
}

func encodeJSArg(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		b, _ := json.Marshal(v)
		return string(b)
	}
	s := strings.TrimSuffix(buf.String(), "\n")
	s = strings.ReplaceAll(s, "\u2028", `\u2028`)
	s = strings.ReplaceAll(s, "\u2029", `\u2029`)
	return s
}
