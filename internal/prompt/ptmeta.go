package prompt

import (
	"strconv"
	"strings"
)

// PTGenerate describes [GENERATE:*] / @@generate_* placement metadata.
type PTGenerate struct {
	Mode     string // "" | "before" | "after" | "index" | "regex"
	Index    int
	Position string // "before" | "after"
	Regex    string
}

// PTInject describes parsed @INJECT parameters.
type PTInject struct {
	Mode     string // "pos" | "target" | "regex"
	Pos      int
	Target   string // "user" | "assistant" | "system"
	Index    int    // 1-based, negative from end; defaults to 1
	At       string // "before" | "after" (defaults to "before")
	Role     string // "user" | "assistant" | "system" (defaults to "system")
	Regex    string
	Order    int
	HasOrder bool
}

// PTRender captures structured render-phase metadata for [RENDER:*], @@render_*,
// @@iframe, and @@message_formatting entries. These entries are excluded from
// prompt generation and consumed by the batch render extractor.
type PTRender struct {
	Before            bool
	After             bool
	Iframe            bool
	IframeTitle       string
	MessageFormatting bool
	InvertEnabled     bool
}

// PTMeta holds all Prompt Template decorators and title prefixes parsed from a lore entry.
type PTMeta struct {
	Body              string
	Activate          bool
	DontActivate      bool
	IfExpr            string
	Preprocess        bool
	GenerateBefore    bool
	GenerateAfter     bool
	RenderBefore      bool
	RenderAfter       bool
	Iframe            bool
	IframeTitle       string
	MessageFormatting bool
	InvertEnabled     bool
	Preload           bool
	OnlyPreload       bool
	DontPreload       bool
	Private           bool
	Initial           bool
	AlwaysEnabled     bool
	Generate          PTGenerate
	Render            bool
	RenderSpec        *PTRender
	Inject            *PTInject
}

// IsEnabled reports whether a lore entry is effectively enabled given PT modifiers
// (@@always_enabled takes precedence, otherwise @@invert_enabled flips entryEnabled).
func (m PTMeta) IsEnabled(entryEnabled bool) bool {
	if m.AlwaysEnabled {
		return true
	}
	if m.InvertEnabled {
		return !entryEnabled
	}
	return entryEnabled
}

// ParsePT parses Prompt Template decorators at the top of content and title prefixes on title.
func ParsePT(title, content string) PTMeta {
	var meta PTMeta
	meta.Body = parseDecorators(content, &meta)
	parseTitlePrefix(title, &meta)
	if meta.Generate.Mode == "" {
		switch {
		case meta.GenerateBefore:
			meta.Generate.Mode = "before"
		case meta.GenerateAfter:
			meta.Generate.Mode = "after"
		}
	}
	if meta.Render {
		meta.RenderSpec = &PTRender{
			Before:            meta.RenderBefore,
			After:             meta.RenderAfter,
			Iframe:            meta.Iframe,
			IframeTitle:       meta.IframeTitle,
			MessageFormatting: meta.MessageFormatting,
			InvertEnabled:     meta.InvertEnabled,
		}
	}
	return meta
}

func parseDecorators(content string, meta *PTMeta) string {
	pos := 0
	n := len(content)
	for pos < n {
		lineStart := pos
		nl := strings.IndexByte(content[pos:], '\n')
		var line string
		var nextPos int
		if nl >= 0 {
			line = content[pos : pos+nl]
			nextPos = pos + nl + 1
		} else {
			line = content[pos:]
			nextPos = n
		}
		trimmedCR := strings.TrimSuffix(line, "\r")

		if strings.HasPrefix(trimmedCR, "@@@") {
			// Escape line: drop one leading '@' and end decorator header.
			return line[1:] + content[pos+len(line):]
		}
		if !strings.HasPrefix(trimmedCR, "@@") {
			return content[lineStart:]
		}

		rest := trimmedCR[2:]
		name, arg := rest, ""
		if sp := strings.IndexByte(rest, ' '); sp >= 0 {
			name = rest[:sp]
			arg = rest[sp+1:]
		}
		switch strings.ToLower(name) {
		case "activate":
			meta.Activate = true
		case "dont_activate":
			meta.DontActivate = true
		case "if":
			meta.IfExpr = strings.TrimSpace(arg)
		case "preprocessing":
			meta.Preprocess = true
		case "generate_before":
			meta.GenerateBefore = true
		case "generate_after":
			meta.GenerateAfter = true
		case "render_before":
			meta.RenderBefore = true
			meta.Render = true
		case "render_after":
			meta.RenderAfter = true
			meta.Render = true
		case "iframe":
			meta.Iframe = true
			meta.IframeTitle = strings.TrimSpace(arg)
			meta.Render = true
		case "message_formatting":
			meta.MessageFormatting = true
			meta.Render = true
		case "preload":
			meta.Preload = true
		case "only_preload":
			meta.OnlyPreload = true
		case "dont_preload":
			meta.DontPreload = true
		case "private":
			meta.Private = true
		case "initial_variables":
			meta.Initial = true
		case "always_enabled":
			meta.AlwaysEnabled = true
		case "invert_enabled":
			meta.InvertEnabled = true
		default:
			// Unrecognized @@xxx lines are discarded per PT spec.
		}
		pos = nextPos
	}
	return ""
}

func parseTitlePrefix(title string, meta *PTMeta) {
	t := strings.TrimSpace(title)
	if t == "" {
		return
	}
	upper := strings.ToUpper(t)

	switch {
	case strings.HasPrefix(upper, "[GENERATE:BEFORE]"):
		meta.Generate.Mode = "before"
		meta.GenerateBefore = true
	case strings.HasPrefix(upper, "[GENERATE:AFTER]"):
		meta.Generate.Mode = "after"
		meta.GenerateAfter = true
	case strings.HasPrefix(upper, "[GENERATE:REGEX:"):
		rest := t[len("[GENERATE:REGEX:"):]
		if closeIdx := strings.LastIndexByte(rest, ']'); closeIdx >= 0 {
			meta.Generate.Mode = "regex"
			meta.Generate.Regex = rest[:closeIdx]
		}
	case strings.HasPrefix(upper, "[GENERATE:"):
		if closeIdx := strings.IndexByte(t, ']'); closeIdx > len("[GENERATE:") {
			inner := t[len("[GENERATE:"):closeIdx]
			parts := strings.Split(inner, ":")
			if len(parts) == 2 {
				if idx, err := strconv.Atoi(strings.TrimSpace(parts[0])); err == nil {
					pos := strings.ToLower(strings.TrimSpace(parts[1]))
					if pos == "before" || pos == "after" {
						meta.Generate.Mode = "index"
						meta.Generate.Index = idx
						meta.Generate.Position = pos
					}
				}
			}
		}
	case strings.HasPrefix(upper, "[RENDER:BEFORE]"):
		meta.Render = true
		meta.RenderBefore = true
	case strings.HasPrefix(upper, "[RENDER:AFTER]"):
		meta.Render = true
		meta.RenderAfter = true
	case strings.HasPrefix(upper, "[INITIALVARIABLES]"):
		meta.Initial = true
	case strings.HasPrefix(upper, "[PREPROCESSING]"):
		meta.Preprocess = true
	case strings.HasPrefix(upper, "@INJECT"):
		if inj := parseInjectDirective(t[len("@INJECT"):]); inj != nil {
			meta.Inject = inj
		}
	}
}

func parseInjectDirective(raw string) *PTInject {
	kv := splitInjectKV(raw)
	if len(kv) == 0 {
		return nil
	}

	inj := &PTInject{
		Index: 1,
		At:    "before",
		Role:  "system",
	}

	if role, ok := kv["role"]; ok {
		r := strings.ToLower(strings.TrimSpace(role))
		if r == "user" || r == "assistant" || r == "system" {
			inj.Role = r
		}
	}
	if at, ok := kv["at"]; ok {
		a := strings.ToLower(strings.TrimSpace(at))
		if a == "before" || a == "after" {
			inj.At = a
		}
	}
	if ord, ok := kv["order"]; ok {
		if n, err := strconv.Atoi(strings.TrimSpace(ord)); err == nil {
			inj.Order = n
			inj.HasOrder = true
		}
	}

	switch {
	case kv["pos"] != "":
		n, err := strconv.Atoi(strings.TrimSpace(kv["pos"]))
		if err != nil {
			return nil
		}
		inj.Mode = "pos"
		inj.Pos = n
	case kv["target"] != "":
		tgt := strings.ToLower(strings.TrimSpace(kv["target"]))
		if tgt != "user" && tgt != "assistant" && tgt != "system" {
			return nil
		}
		inj.Mode = "target"
		inj.Target = tgt
		if idxStr, ok := kv["index"]; ok && strings.TrimSpace(idxStr) != "" {
			if n, err := strconv.Atoi(strings.TrimSpace(idxStr)); err == nil {
				inj.Index = n
			}
		}
	case kv["regex"] != "":
		inj.Mode = "regex"
		inj.Regex = kv["regex"]
	default:
		return nil
	}
	return inj
}

func splitInjectKV(raw string) map[string]string {
	out := make(map[string]string)
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}

	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] == ',' || s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		eq := strings.IndexByte(s[i:], '=')
		if eq < 0 {
			break
		}
		key := strings.ToLower(strings.TrimSpace(s[i : i+eq]))
		i += eq + 1
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= n {
			out[key] = ""
			break
		}
		var val string
		if s[i] == '\'' || s[i] == '"' {
			q := s[i]
			i++
			start := i
			var b strings.Builder
			for i < n {
				if s[i] == '\\' && i+1 < n && s[i+1] == q {
					b.WriteByte(q)
					i += 2
					continue
				}
				if s[i] == q {
					i++
					break
				}
				b.WriteByte(s[i])
				i++
			}
			if b.Len() > 0 {
				val = b.String()
			} else if i > start {
				val = ""
			}
		} else {
			start := i
			for i < n && s[i] != ',' {
				i++
			}
			val = strings.TrimSpace(s[start:i])
		}
		out[key] = val
	}
	return out
}
