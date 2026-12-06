// Package ejs compiles and executes Embedded JavaScript (EJS) templates in an isolated goja runtime.
package ejs

import (
	"errors"
	"strconv"
	"strings"
	"unicode"
)

type trimMode int

const (
	trimNone trimMode = iota
	trimOneNewline
	trimAllWhitespace
)

// Compile translates an EJS template into an async JavaScript function expression:
// (async function(__append, __escape, print, __locals) { with (__locals || {}) { ... } }).
func Compile(tpl string) (string, error) {
	tpl = preprocessEscapeEJS(tpl)
	var body strings.Builder
	var lit strings.Builder
	var pendingTrim trimMode

	flushLit := func() {
		if lit.Len() == 0 {
			pendingTrim = trimNone
			return
		}
		s := lit.String()
		lit.Reset()
		s = applyLeadingTrim(s, pendingTrim)
		pendingTrim = trimNone
		if s != "" {
			body.WriteString("__append(")
			body.WriteString(jsStringLiteral(s))
			body.WriteString(");\n")
		}
	}

	i := 0
	n := len(tpl)
	for i < n {
		if strings.HasPrefix(tpl[i:], "<%%") {
			if pendingTrim != trimNone {
				litStr := applyLeadingTrim(lit.String(), pendingTrim)
				lit.Reset()
				lit.WriteString(litStr)
				pendingTrim = trimNone
			}
			lit.WriteString("<%")
			i += 3
			continue
		}

		if strings.HasPrefix(tpl[i:], "%%>") {
			if pendingTrim != trimNone {
				litStr := applyLeadingTrim(lit.String(), pendingTrim)
				lit.Reset()
				lit.WriteString(litStr)
				pendingTrim = trimNone
			}
			lit.WriteString("%>")
			i += 3
			continue
		}

		if strings.HasPrefix(tpl[i:], "<%") {
			trimLeft := false
			tagStart := i + 2
			if tagStart < n && tpl[tagStart] == '_' {
				trimLeft = true
				tagStart++
			}

			// Finalize preceding literal before tag.
			s := applyLeadingTrim(lit.String(), pendingTrim)
			lit.Reset()
			pendingTrim = trimNone
			if trimLeft {
				s = strings.TrimRightFunc(s, unicode.IsSpace)
			}
			if s != "" {
				body.WriteString("__append(")
				body.WriteString(jsStringLiteral(s))
				body.WriteString(");\n")
			}

			if tagStart >= n {
				return "", errors.New("ejs: unclosed tag")
			}

			mode := byte(0)
			switch tpl[tagStart] {
			case '=', '-', '#':
				mode = tpl[tagStart]
				tagStart++
			}

			endIdx, trimRight, ok := findClosingTag(tpl, tagStart)
			if !ok {
				return "", errors.New("ejs: unclosed tag")
			}
			code := tpl[tagStart:endIdx]
			pendingTrim = trimRight
			i = endIdx + 2
			if trimRight != trimNone {
				i = endIdx + 3
			}

			switch mode {
			case '#':
				// Comment tag: emit nothing.
			case '=':
				expr := strings.TrimSpace(code)
				if expr != "" {
					body.WriteString("__append(__escape(")
					body.WriteString(expr)
					body.WriteString("\n));\n")
				}
			case '-':
				expr := strings.TrimSpace(code)
				if expr != "" {
					body.WriteString("__append(")
					body.WriteString(expr)
					body.WriteString("\n);\n")
				}
			default:
				if strings.TrimSpace(code) != "" {
					body.WriteString(code)
					body.WriteByte('\n')
				}
			}
			continue
		}

		lit.WriteByte(tpl[i])
		i++
	}

	flushLit()

	var fn strings.Builder
	fn.WriteString("(async function(__append, __escape, print, __locals) {\nwith (__locals || {}) {\n")
	fn.WriteString(body.String())
	fn.WriteString("}\n})")
	return fn.String(), nil
}

func preprocessEscapeEJS(tpl string) string {
	const openTag = "<#escape-ejs>"
	const closeTag = "<#/escape-ejs>"
	if !strings.Contains(tpl, openTag) {
		return tpl
	}
	var b strings.Builder
	b.Grow(len(tpl))
	pos := 0
	for pos < len(tpl) {
		start := strings.Index(tpl[pos:], openTag)
		if start < 0 {
			b.WriteString(tpl[pos:])
			break
		}
		b.WriteString(tpl[pos : pos+start])
		innerStart := pos + start + len(openTag)
		end := strings.Index(tpl[innerStart:], closeTag)
		if end < 0 {
			b.WriteString(tpl[pos+start:])
			break
		}
		inner := tpl[innerStart : innerStart+end]
		inner = strings.ReplaceAll(inner, "<%", "<%%")
		inner = strings.ReplaceAll(inner, "%>", "%%>")
		b.WriteString(inner)
		pos = innerStart + end + len(closeTag)
	}
	return b.String()
}

func applyLeadingTrim(s string, mode trimMode) string {
	switch mode {
	case trimOneNewline:
		if strings.HasPrefix(s, "\r\n") {
			return s[2:]
		}
		if strings.HasPrefix(s, "\n") || strings.HasPrefix(s, "\r") {
			return s[1:]
		}
		return s
	case trimAllWhitespace:
		return strings.TrimLeftFunc(s, unicode.IsSpace)
	default:
		return s
	}
}

func findClosingTag(tpl string, start int) (codeEnd int, rightTrim trimMode, ok bool) {
	var quote byte
	inLineComment := false
	inBlockComment := false

	for i := start; i < len(tpl); i++ {
		ch := tpl[i]
		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < len(tpl) && tpl[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if quote != 0 {
			if ch == '\\' {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}

		switch ch {
		case '\'', '"', '`':
			quote = ch
		case '/':
			if i+1 < len(tpl) {
				if tpl[i+1] == '/' {
					inLineComment = true
					i++
				} else if tpl[i+1] == '*' {
					inBlockComment = true
					i++
				}
			}
		case '-':
			if i+2 < len(tpl) && tpl[i+1] == '%' && tpl[i+2] == '>' {
				return i, trimOneNewline, true
			}
		case '_':
			if i+2 < len(tpl) && tpl[i+1] == '%' && tpl[i+2] == '>' {
				return i, trimAllWhitespace, true
			}
		case '%':
			if i+1 < len(tpl) && tpl[i+1] == '>' {
				return i, trimNone, true
			}
		}
	}
	return 0, trimNone, false
}

func jsStringLiteral(s string) string {
	q := strconv.Quote(s)
	q = strings.ReplaceAll(q, "\u2028", `\u2028`)
	q = strings.ReplaceAll(q, "\u2029", `\u2029`)
	return q
}
