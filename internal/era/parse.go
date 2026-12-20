// Package era parses and applies ERA / ERA-Heron variable commands against AgenTavern state.
package era

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ailelix/AgenTavern/internal/state"
)

// Command represents a single parsed ERA instruction payload.
type Command struct {
	Kind string          // "insert" | "edit" | "delete" | "patch"
	Body json.RawMessage // insert/edit/delete is an object; patch is an operation array
}

// Issue reports a parse, unsupported, or runtime problem encountered while handling ERA commands.
type Issue struct {
	Kind   string // "insert" | "edit" | "delete" | "patch" | "parse" | "unsupported"
	Path   string // dot-separated path, or empty when not path-specific
	Reason string // human-readable Chinese reason
}

var thinkTagNames = []string{"think", "thinking"}

var commandTags = map[string]string{
	"variableinsert": "insert",
	"variableedit":   "edit",
	"variabledelete": "delete",
	"variablepatch":  "patch",
}

// HasCommands reports whether text contains any ERA variable command block outside thinking blocks.
func HasCommands(text string) bool {
	masked := maskThinking(text)
	i := 0
	for i < len(masked) {
		lt := strings.IndexByte(masked[i:], '<')
		if lt < 0 {
			return false
		}
		start := i + lt
		name, endTag, isClose, selfClose, ok := parseTag(masked, start)
		if !ok || isClose || selfClose {
			i = start + 1
			continue
		}
		if _, isCmd := commandTags[name]; isCmd {
			if closeStart := findClosingTag(masked, endTag, name); closeStart >= 0 {
				return true
			}
		}
		i = endTag
	}
	return false
}

// ParseCommands extracts ERA variable command blocks from text in appearance order
// after masking <think> / <thinking> blocks.
func ParseCommands(text string) ([]Command, []Issue) {
	masked := maskThinking(text)
	var cmds []Command
	var issues []Issue

	i := 0
	for i < len(masked) {
		lt := strings.IndexByte(masked[i:], '<')
		if lt < 0 {
			break
		}
		start := i + lt
		name, endTag, isClose, selfClose, ok := parseTag(masked, start)
		if !ok || isClose {
			i = start + 1
			continue
		}
		if name == "erafcall" {
			issues = append(issues, Issue{Kind: "unsupported", Reason: "工具调用暂不支持"})
			if selfClose {
				i = endTag
				continue
			}
			if _, closeEnd := findClosingTagSpan(masked, endTag, name); closeEnd >= 0 {
				i = closeEnd
				continue
			}
			i = endTag
			continue
		}
		kind, isCmd := commandTags[name]
		if !isCmd || selfClose {
			i = endTag
			continue
		}
		closeStart, closeEnd := findClosingTagSpan(masked, endTag, name)
		if closeStart < 0 {
			issues = append(issues, Issue{Kind: "parse", Reason: "指令块缺少闭合标签"})
			i = endTag
			continue
		}
		rawBody := masked[endTag:closeStart]
		parsed, parseIssues := parseBlockBody(kind, rawBody)
		cmds = append(cmds, parsed...)
		issues = append(issues, parseIssues...)
		i = closeEnd
	}
	return cmds, issues
}

func maskThinking(text string) string {
	var out strings.Builder
	out.Grow(len(text))
	depth := 0
	i := 0
	for i < len(text) {
		lt := strings.IndexByte(text[i:], '<')
		if lt < 0 {
			if depth == 0 {
				out.WriteString(text[i:])
			}
			break
		}
		if depth == 0 {
			out.WriteString(text[i : i+lt])
		}
		start := i + lt
		name, endTag, isClose, selfClose, ok := parseTag(text, start)
		if !ok || !isThinkTag(name) {
			if depth == 0 {
				out.WriteByte('<')
			}
			i = start + 1
			continue
		}
		if selfClose {
			if depth == 0 {
				out.WriteByte(' ')
			}
			i = endTag
			continue
		}
		if isClose {
			if depth > 0 {
				depth--
				if depth == 0 {
					out.WriteByte(' ')
				}
			} else {
				// Orphan closing tag: everything from start of text up to here is thinking.
				out.Reset()
				out.WriteByte(' ')
			}
			i = endTag
			continue
		}
		depth++
		i = endTag
	}
	return out.String()
}

func isThinkTag(name string) bool {
	for _, t := range thinkTagNames {
		if name == t {
			return true
		}
	}
	return false
}

// parseTag parses an HTML/XML-style tag starting at text[pos] == '<'.
func parseTag(text string, pos int) (name string, end int, isClose bool, selfClose bool, ok bool) {
	if pos >= len(text) || text[pos] != '<' {
		return "", pos, false, false, false
	}
	j := pos + 1
	if j >= len(text) {
		return "", pos, false, false, false
	}
	if text[j] == '/' {
		isClose = true
		j++
	}
	nameStart := j
	for j < len(text) {
		c := text[j]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			j++
			continue
		}
		break
	}
	if j == nameStart {
		return "", pos, false, false, false
	}
	name = strings.ToLower(text[nameStart:j])
	if j < len(text) {
		c := text[j]
		if c != '>' && c != '/' && !isASCIIWhitespace(c) {
			return "", pos, false, false, false
		}
	}
	var quote byte
	for j < len(text) {
		c := text[j]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			j++
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			j++
			continue
		}
		if c == '>' {
			k := j - 1
			for k > nameStart && isASCIIWhitespace(text[k]) {
				k--
			}
			if !isClose && text[k] == '/' {
				selfClose = true
			}
			return name, j + 1, isClose, selfClose, true
		}
		j++
	}
	return "", pos, false, false, false
}

func isASCIIWhitespace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

func findClosingTag(text string, from int, target string) int {
	cs, _ := findClosingTagSpan(text, from, target)
	return cs
}

func findClosingTagSpan(text string, from int, target string) (start, end int) {
	i := from
	for i < len(text) {
		lt := strings.IndexByte(text[i:], '<')
		if lt < 0 {
			return -1, -1
		}
		pos := i + lt
		name, tagEnd, isClose, _, ok := parseTag(text, pos)
		if ok && isClose && name == target {
			return pos, tagEnd
		}
		i = pos + 1
	}
	return -1, -1
}

func parseBlockBody(kind, raw string) ([]Command, []Issue) {
	cleaned := stripCodeFences(raw)
	cleaned = dropComments(cleaned)
	cleaned = normalizeFullwidth(cleaned)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return nil, []Issue{{Kind: "parse", Reason: "指令块内容为空"}}
	}

	chunks := splitTopLevelJSON(cleaned)
	if len(chunks) == 0 {
		return nil, []Issue{{Kind: "parse", Reason: "无法解析指令块"}}
	}

	var cmds []Command
	var issues []Issue
	for _, chunk := range chunks {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		val, err := parseRelaxedJSON(chunk, kind == "patch")
		if err != nil {
			issues = append(issues, Issue{Kind: "parse", Reason: "JSON 解析失败：" + err.Error()})
			continue
		}
		if kind == "patch" {
			if val.Kind != state.KindArray {
				issues = append(issues, Issue{Kind: "parse", Reason: "VariablePatch 内容必须是数组"})
				continue
			}
		} else {
			if val.Kind != state.KindObject {
				issues = append(issues, Issue{Kind: "parse", Reason: "指令内容必须是对象"})
				continue
			}
		}
		b, err := val.MarshalJSON()
		if err != nil {
			issues = append(issues, Issue{Kind: "parse", Reason: "JSON 序列化失败：" + err.Error()})
			continue
		}
		cmds = append(cmds, Command{Kind: kind, Body: json.RawMessage(b)})
	}
	return cmds, issues
}

func stripCodeFences(s string) string {
	lines := strings.Split(s, "\n")
	var out []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func dropComments(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '"' || c == '\'' {
			j := skipStringLiteral(s, i)
			out.WriteString(s[i : j+1])
			i = j
			continue
		}
		if strings.HasPrefix(s[i:], "//") {
			if nl := strings.IndexByte(s[i:], '\n'); nl >= 0 {
				i += nl - 1
			} else {
				break
			}
			continue
		}
		if strings.HasPrefix(s[i:], "/*") {
			if end := strings.Index(s[i+2:], "*/"); end >= 0 {
				i += end + 3
			} else {
				break
			}
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

func skipStringLiteral(s string, start int) int {
	q := s[start]
	for j := start + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case q:
			return j
		}
	}
	return len(s) - 1
}

func normalizeFullwidth(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	inQuote := rune(0)
	escaped := false
	for _, r := range s {
		if inQuote != 0 {
			out.WriteRune(r)
			if escaped {
				escaped = false
			} else if r == '\\' {
				escaped = true
			} else if r == inQuote {
				inQuote = 0
			}
			continue
		}
		switch r {
		case '"', '\'':
			inQuote = r
			out.WriteRune(r)
		case '，':
			out.WriteByte(',')
		case '：':
			out.WriteByte(':')
		case '｛':
			out.WriteByte('{')
		case '｝':
			out.WriteByte('}')
		case '［':
			out.WriteByte('[')
		case '］':
			out.WriteByte(']')
		case '“', '”':
			inQuote = '"'
			out.WriteByte('"')
		case '‘', '’':
			inQuote = '\''
			out.WriteByte('\'')
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

func splitTopLevelJSON(s string) []string {
	var chunks []string
	var stack []byte
	start := -1
	inQuote := byte(0)
	escaped := false

	for i := 0; i < len(s); i++ {
		c := s[i]
		if inQuote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == inQuote {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		if c == '{' || c == '[' {
			if len(stack) == 0 {
				start = i
			}
			if c == '{' {
				stack = append(stack, '}')
			} else {
				stack = append(stack, ']')
			}
			continue
		}
		if c == '}' || c == ']' {
			if len(stack) > 0 && stack[len(stack)-1] == c {
				stack = stack[:len(stack)-1]
				if len(stack) == 0 && start >= 0 {
					chunks = append(chunks, s[start:i+1])
					start = -1
				}
			}
			continue
		}
		if len(stack) == 0 && start < 0 {
			r, size := utf8.DecodeRuneInString(s[i:])
			if !unicode.IsSpace(r) {
				// Collect bare/garbage segment so caller records a parse issue.
				end := len(s)
				for k := i + size; k < len(s); k++ {
					if s[k] == '{' || s[k] == '[' {
						end = k
						break
					}
				}
				chunks = append(chunks, s[i:end])
				i = end - 1
			}
		}
	}
	if start >= 0 && len(stack) > 0 {
		var closed strings.Builder
		closed.WriteString(s[start:])
		for i := len(stack) - 1; i >= 0; i-- {
			closed.WriteByte(stack[i])
		}
		chunks = append(chunks, closed.String())
	}
	return chunks
}

func parseRelaxedJSON(raw string, expectArray bool) (*state.OrderedValue, error) {
	cleaned := state.StripJSONComments(raw)
	if v, err := state.ParseJSON([]byte(cleaned)); err == nil {
		return v, nil
	}
	repaired := repairJSON5(cleaned)
	return state.ParseJSON([]byte(repaired))
}

// repairJSON5 converts single-quoted strings and unquoted object keys into strict JSON
// without accepting arbitrary YAML bare-word mappings like {not valid json}.
func repairJSON5(s string) string {
	var out strings.Builder
	out.Grow(len(s) + 16)
	i := 0
	for i < len(s) {
		c := s[i]
		if c == '"' {
			j := skipStringLiteral(s, i)
			out.WriteString(s[i : j+1])
			i = j + 1
			continue
		}
		if c == '\'' {
			out.WriteByte('"')
			i++
			for i < len(s) {
				ch := s[i]
				if ch == '\\' && i+1 < len(s) {
					next := s[i+1]
					if next == '\'' {
						out.WriteByte('\'')
					} else {
						out.WriteByte('\\')
						out.WriteByte(next)
					}
					i += 2
					continue
				}
				if ch == '"' {
					out.WriteString(`\"`)
					i++
					continue
				}
				if ch == '\'' {
					i++
					break
				}
				out.WriteByte(ch)
				i++
			}
			out.WriteByte('"')
			continue
		}
		if c == '{' || c == ',' {
			out.WriteByte(c)
			i++
			wsStart := i
			for i < len(s) && isASCIIWhitespace(s[i]) {
				i++
			}
			out.WriteString(s[wsStart:i])
			if i < len(s) && s[i] != '"' && s[i] != '\'' && s[i] != '}' {
				keyStart := i
				for i < len(s) && isUnquotedKeyChar(s[i]) {
					i++
				}
				keyEnd := i
				wsAfter := i
				for wsAfter < len(s) && isASCIIWhitespace(s[wsAfter]) {
					wsAfter++
				}
				if keyEnd > keyStart && wsAfter < len(s) && s[wsAfter] == ':' {
					out.WriteByte('"')
					out.WriteString(s[keyStart:keyEnd])
					out.WriteByte('"')
					out.WriteString(s[keyEnd:wsAfter])
					i = wsAfter
					continue
				}
				out.WriteString(s[keyStart:keyEnd])
			}
			continue
		}
		out.WriteByte(c)
		i++
	}
	return out.String()
}

func isUnquotedKeyChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '$' || c == '-'
}
