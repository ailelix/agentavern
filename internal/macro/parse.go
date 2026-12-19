package macro

import (
	"strings"
	"unicode"
)

const (
	maxDepth       = 16
	maxOutputBytes = 1 << 20 // 1 MiB safety limit per Eval call
)

type sepKind int

const (
	sepNone sepKind = iota
	sepColon
	sepDoubleColon
	sepSpace
)

type evalFrame struct {
	buf      []byte
	trimNext bool
}

func (f *evalFrame) write(s string) {
	if s == "" {
		return
	}
	if f.trimNext {
		s = trimLeadingMacroWS(s)
		if s == "" {
			return
		}
		f.trimNext = false
	}
	remaining := maxOutputBytes - len(f.buf)
	if remaining <= 0 {
		return
	}
	if len(s) > remaining {
		s = s[:remaining]
	}
	f.buf = append(f.buf, s...)
}

func (f *evalFrame) trimTrailing() {
	end := len(f.buf)
	for end > 0 && isMacroWS(f.buf[end-1]) {
		end--
	}
	f.buf = f.buf[:end]
}

func isMacroWS(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func trimLeadingMacroWS(s string) string {
	i := 0
	for i < len(s) && isMacroWS(s[i]) {
		i++
	}
	return s[i:]
}

// skipEJS returns the index right after the closing "%>" of an EJS tag starting at i.
// If the tag is unclosed, it returns len(s).
// Escaped "<%%" is returned as (i+3, false) so callers treat it as literal text.
func skipEJS(s string, i int) (next int, isTag bool) {
	if strings.HasPrefix(s[i:], "<%%") {
		return i + 3, false
	}
	end := strings.Index(s[i+2:], "%>")
	if end < 0 {
		return len(s), true
	}
	return i + 2 + end + 2, true
}

// isCommentOpen reports whether s[i:] (starting at "{{") opens a {{// ...}} comment.
func isCommentOpen(s string, i int) bool {
	j := i + 2
	for j < len(s) && isMacroWS(s[j]) {
		j++
	}
	return strings.HasPrefix(s[j:], "//")
}

// scanCommentEnd returns the index right after the matching "}}" of a comment starting at i.
// Nested "{{" / "}}" pairs inside the comment are depth-matched.
func scanCommentEnd(s string, i int) (end int, closed bool) {
	depth := 1
	j := i + 2
	for j < len(s) {
		if j+1 < len(s) {
			if s[j] == '{' && s[j+1] == '{' {
				depth++
				j += 2
				continue
			}
			if s[j] == '}' && s[j+1] == '}' {
				depth--
				j += 2
				if depth == 0 {
					return j, true
				}
				continue
			}
		}
		j++
	}
	return len(s), false
}

// Scan returns the lowercase names of all macros found in text.
// It skips <% ... %> EJS blocks, escaped \{{ / \}}, and {{// ...}} comments,
// and captures nested macro names accurately.
func Scan(text string) []string {
	if text == "" {
		return nil
	}
	var names []string
	var stack []int // start index right after "{{"
	n := len(text)
	for i := 0; i < n; {
		// Skip EJS blocks
		if i+1 < n && text[i] == '<' && text[i+1] == '%' {
			next, _ := skipEJS(text, i)
			i = next
			continue
		}
		// Skip escaped braces
		if text[i] == '\\' && i+2 < n && ((text[i+1] == '{' && text[i+2] == '{') || (text[i+1] == '}' && text[i+2] == '}')) {
			i += 3
			continue
		}
		// Opening "{{"
		if i+1 < n && text[i] == '{' && text[i+1] == '{' {
			if isCommentOpen(text, i) {
				end, _ := scanCommentEnd(text, i)
				i = end
				continue
			}
			stack = append(stack, i+2)
			i += 2
			continue
		}
		// Closing "}}"
		if i+1 < n && text[i] == '}' && text[i+1] == '}' {
			if len(stack) > 0 {
				start := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				inner := text[start:i]
				if name, _, _, _ := parseMacroTag(inner); name != "" {
					names = append(names, name)
				}
			}
			i += 2
			continue
		}
		i++
	}
	return names
}

type evalContext struct {
	engine       *Engine
	opts         EvalOptions
	volatile     bool
	pickIdx      int
	activeFields map[string]bool
}

func (c *evalContext) evalText(text string, depth int) string {
	if text == "" || depth > maxDepth {
		return text
	}
	stack := []evalFrame{{}}
	overflow := 0
	n := len(text)
	i := 0
	for i < n {
		// Skip <% ... %> EJS blocks verbatim
		if i+1 < n && text[i] == '<' && text[i+1] == '%' {
			next, _ := skipEJS(text, i)
			stack[len(stack)-1].write(text[i:next])
			i = next
			continue
		}
		// Backslash-escaped macro delimiters: \{{ -> {{, \}} -> }}
		if text[i] == '\\' && i+2 < n {
			if text[i+1] == '{' && text[i+2] == '{' {
				stack[len(stack)-1].write("{{")
				i += 3
				continue
			}
			if text[i+1] == '}' && text[i+2] == '}' {
				stack[len(stack)-1].write("}}")
				i += 3
				continue
			}
		}
		// Opening "{{"
		if i+1 < n && text[i] == '{' && text[i+1] == '{' {
			if isCommentOpen(text, i) {
				end, closed := scanCommentEnd(text, i)
				if !closed || c.opts.StaticOnly {
					stack[len(stack)-1].write(text[i:end])
				}
				i = end
				continue
			}
			if overflow > 0 || len(stack)-1+depth >= maxDepth {
				overflow++
				stack[len(stack)-1].write("{{")
				i += 2
				continue
			}
			stack = append(stack, evalFrame{})
			i += 2
			continue
		}
		// Closing "}}"
		if i+1 < n && text[i] == '}' && text[i+1] == '}' {
			if overflow > 0 {
				overflow--
				stack[len(stack)-1].write("}}")
				i += 2
				continue
			}
			if len(stack) > 1 {
				inner := string(stack[len(stack)-1].buf)
				stack = stack[:len(stack)-1]
				parent := &stack[len(stack)-1]
				if c.isTrimTag(inner) {
					if c.opts.StaticOnly {
						parent.write("{{" + inner + "}}")
					} else {
						parent.trimTrailing()
						parent.trimNext = true
					}
					i += 2
					continue
				}
				parent.write(c.evalTag(inner, depth+len(stack)))
				i += 2
				continue
			}
			stack[0].write("}}")
			i += 2
			continue
		}
		// Batch plain text slice up to the next interesting character
		start := i
		i++
		for i < n && text[i] != '{' && text[i] != '}' && text[i] != '<' && text[i] != '\\' {
			i++
		}
		stack[len(stack)-1].write(text[start:i])
	}

	// Fold any unclosed frames back into their parent with literal "{{"
	for len(stack) > 1 {
		inner := string(stack[len(stack)-1].buf)
		stack = stack[:len(stack)-1]
		stack[len(stack)-1].write("{{")
		stack[len(stack)-1].write(inner)
	}
	return string(stack[0].buf)
}

func (c *evalContext) isTrimTag(inner string) bool {
	name, _, hasArg, _ := parseMacroTag(inner)
	return name == "trim" && !hasArg
}

func parseMacroTag(inner string) (name, arg string, hasArg bool, kind sepKind) {
	trimmed := strings.TrimLeftFunc(inner, unicode.IsSpace)
	if trimmed == "" {
		return "", "", false, sepNone
	}
	if strings.HasPrefix(trimmed, "//") {
		return "//", trimmed[2:], true, sepNone
	}

	end := len(trimmed)
	kind = sepNone
	if idx := strings.Index(trimmed, "::"); idx >= 0 && idx < end {
		end = idx
		kind = sepDoubleColon
	}
	if idx := strings.IndexByte(trimmed, ':'); idx >= 0 && idx < end {
		end = idx
		kind = sepColon
	}
	for i, r := range trimmed[:end] {
		if unicode.IsSpace(r) {
			end = i
			kind = sepSpace
			break
		}
	}

	name = strings.ToLower(trimmed[:end])
	switch kind {
	case sepDoubleColon:
		return name, trimmed[end+2:], true, sepDoubleColon
	case sepColon:
		return name, trimmed[end+1:], true, sepColon
	case sepSpace:
		rest := strings.TrimLeftFunc(trimmed[end:], unicode.IsSpace)
		if rest == "" {
			return name, "", false, sepNone
		}
		if strings.HasPrefix(rest, "::") {
			return name, rest[2:], true, sepDoubleColon
		}
		if strings.HasPrefix(rest, ":") {
			return name, rest[1:], true, sepColon
		}
		return name, rest, true, sepSpace
	default:
		return name, "", false, sepNone
	}
}

// splitMacroList splits list arguments for {{random}} and {{pick}}.
// If raw contains an unescaped "::", it splits on "::" (unescaping "\::").
// Otherwise it splits on "," (unescaping "\," and "\\") and trims whitespace around each item.
func splitMacroList(raw string) []string {
	if raw == "" {
		return nil
	}
	if hasUnescapedDoubleColon(raw) {
		return splitUnescapedDoubleColon(raw)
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

func hasUnescapedDoubleColon(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '\\' && i+2 < len(s) && s[i+1] == ':' && s[i+2] == ':' {
			i += 2
			continue
		}
		if s[i] == ':' && s[i+1] == ':' {
			return true
		}
	}
	return false
}

func splitUnescapedDoubleColon(s string) []string {
	var out []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+2 < len(s) && s[i+1] == ':' && s[i+2] == ':' {
			cur.WriteString("::")
			i += 2
			continue
		}
		if i+1 < len(s) && s[i] == ':' && s[i+1] == ':' {
			out = append(out, cur.String())
			cur.Reset()
			i++
			continue
		}
		cur.WriteByte(s[i])
	}
	out = append(out, cur.String())
	return out
}

// splitFirstDoubleColon splits s on the first unescaped "::", keeping any subsequent "::" in value.
func splitFirstDoubleColon(s string) (key, val string, ok bool) {
	var keyBuf strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+2 < len(s) && s[i+1] == ':' && s[i+2] == ':' {
			keyBuf.WriteString("::")
			i += 2
			continue
		}
		if i+1 < len(s) && s[i] == ':' && s[i+1] == ':' {
			return keyBuf.String(), s[i+2:], true
		}
		keyBuf.WriteByte(s[i])
	}
	return s, "", false
}

// splitKeyVal splits a two-argument macro payload (e.g. setvar/addvar/var) according to the delimiter kind.
// Any extra "::" after the second delimiter stays intact in value.
func splitKeyVal(arg string, kind sepKind) (key, val string, hasVal bool) {
	switch kind {
	case sepDoubleColon:
		k, v, ok := splitFirstDoubleColon(arg)
		return strings.TrimSpace(k), v, ok
	case sepColon:
		if hasUnescapedDoubleColon(arg) {
			k, v, ok := splitFirstDoubleColon(arg)
			return strings.TrimSpace(k), v, ok
		}
		if idx := strings.IndexByte(arg, ':'); idx >= 0 {
			return strings.TrimSpace(arg[:idx]), arg[idx+1:], true
		}
		return strings.TrimSpace(arg), "", false
	case sepSpace:
		if hasUnescapedDoubleColon(arg) {
			k, v, ok := splitFirstDoubleColon(arg)
			return strings.TrimSpace(k), v, ok
		}
		for i, r := range arg {
			if unicode.IsSpace(r) {
				rest := strings.TrimLeftFunc(arg[i:], unicode.IsSpace)
				return strings.TrimSpace(arg[:i]), rest, true
			}
		}
		return strings.TrimSpace(arg), "", false
	default:
		return strings.TrimSpace(arg), "", false
	}
}
