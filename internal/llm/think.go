package llm

import "strings"

// thinkPair describes a pair of inline chain-of-thought delimiter tags.
type thinkPair struct {
	// opens are literal opening tags (case-insensitive for ASCII).
	opens []string
	// closes are literal closing tags (case-insensitive for ASCII).
	closes []string
	// htmlTag, when non-empty, allows `<tag>` or `<tag ...>` (whitespace + attrs) and `</tag>`.
	htmlTag string
}

var thinkPairs = []thinkPair{
	{
		opens: []string{
			"<｜begin▁of▁thinking｜>",
			"<|begin▁of▁thinking|>",
			"<｜begin_of_thinking｜>",
			"<|begin_of_thinking|>",
		},
		closes: []string{
			"<｜end▁of▁thinking｜>",
			"<|end▁of▁thinking|>",
			"<｜end_of_thinking｜>",
			"<|end_of_thinking|>",
		},
	},
	{htmlTag: "think"},
	{htmlTag: "thinking"},
	{htmlTag: "thought"},
	{
		opens:  []string{"<seed:think>"},
		closes: []string{"</seed:think>"},
	},
}

const maxAttrTagLen = 128

type tagMatchKind int

const (
	tagMatchNone tagMatchKind = iota
	tagMatchPartial
	tagMatchComplete
)

func matchLiteralCI(s, target string) (tagMatchKind, int) {
	if len(s) < len(target) {
		if strings.EqualFold(s, target[:len(s)]) {
			return tagMatchPartial, 0
		}
		return tagMatchNone, 0
	}
	if strings.EqualFold(s[:len(target)], target) {
		return tagMatchComplete, len(target)
	}
	return tagMatchNone, 0
}

func matchHTMLOpenTag(s, tag string) (tagMatchKind, int) {
	prefix := "<" + tag
	if len(s) < len(prefix) {
		if strings.EqualFold(s, prefix[:len(s)]) {
			return tagMatchPartial, 0
		}
		return tagMatchNone, 0
	}
	if !strings.EqualFold(s[:len(prefix)], prefix) {
		return tagMatchNone, 0
	}
	if len(s) == len(prefix) {
		return tagMatchPartial, 0
	}
	next := s[len(prefix)]
	if next == '>' {
		return tagMatchComplete, len(prefix) + 1
	}
	if next != ' ' && next != '\t' && next != '\r' && next != '\n' {
		return tagMatchNone, 0
	}
	limit := min(len(s), maxAttrTagLen)
	for i := len(prefix) + 1; i < limit; i++ {
		if s[i] == '<' {
			return tagMatchNone, 0
		}
		if s[i] == '>' {
			return tagMatchComplete, i + 1
		}
	}
	if len(s) < maxAttrTagLen {
		return tagMatchPartial, 0
	}
	return tagMatchNone, 0
}

func matchHTMLCloseTag(s, tag string) (tagMatchKind, int) {
	return matchLiteralCI(s, "</"+tag+">")
}

func matchOpenThinkTag(s string) (tagMatchKind, int, *thinkPair) {
	partial := false
	for i := range thinkPairs {
		p := &thinkPairs[i]
		if p.htmlTag != "" {
			kind, n := matchHTMLOpenTag(s, p.htmlTag)
			if kind == tagMatchComplete {
				return tagMatchComplete, n, p
			}
			if kind == tagMatchPartial {
				partial = true
			}
			continue
		}
		for _, open := range p.opens {
			kind, n := matchLiteralCI(s, open)
			if kind == tagMatchComplete {
				return tagMatchComplete, n, p
			}
			if kind == tagMatchPartial {
				partial = true
			}
		}
	}
	if partial {
		return tagMatchPartial, 0, nil
	}
	return tagMatchNone, 0, nil
}

func matchCloseThinkTagForPair(s string, p *thinkPair) (tagMatchKind, int) {
	if p.htmlTag != "" {
		return matchHTMLCloseTag(s, p.htmlTag)
	}
	partial := false
	for _, cl := range p.closes {
		kind, n := matchLiteralCI(s, cl)
		if kind == tagMatchComplete {
			return tagMatchComplete, n
		}
		if kind == tagMatchPartial {
			partial = true
		}
	}
	if partial {
		return tagMatchPartial, 0
	}
	return tagMatchNone, 0
}

func matchAnyCloseThinkTag(s string) (int, *thinkPair, bool) {
	for i := range thinkPairs {
		p := &thinkPairs[i]
		if kind, n := matchCloseThinkTagForPair(s, p); kind == tagMatchComplete {
			return n, p, true
		}
	}
	return 0, nil, false
}

// findCloseForPair returns the byte offset and length of the first closing tag for p in s,
// or (-1, 0) if none is present.
func findCloseForPair(s string, p *thinkPair) (int, int) {
	pos := 0
	for pos < len(s) {
		lt := strings.IndexByte(s[pos:], '<')
		if lt < 0 {
			return -1, 0
		}
		idx := pos + lt
		if kind, n := matchCloseThinkTagForPair(s[idx:], p); kind == tagMatchComplete {
			return idx, n
		}
		pos = idx + 1
	}
	return -1, 0
}

// StripThinking removes inline chain-of-thought blocks (outside fenced/inline code blocks and
// HTML comments) from s and returns the cleaned body alongside the extracted reasoning text.
// It handles paired tags, unclosed trailing blocks, and dangling closing tags (e.g. from prefill).
func StripThinking(s string) (clean string, reasoning string) {
	if !strings.ContainsRune(s, '<') {
		return s, ""
	}

	var out strings.Builder
	var reason strings.Builder
	out.Grow(len(s))

	appendReason := func(chunk string) {
		trimmed := strings.TrimSpace(chunk)
		if trimmed == "" {
			return
		}
		if reason.Len() > 0 {
			reason.WriteString("\n\n")
		}
		reason.WriteString(trimmed)
	}

	skipAfterClose := func(i int) int {
		if strings.TrimSpace(out.String()) == "" {
			out.Reset()
			for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
				i++
			}
			return i
		}
		// If visible text before the block already ended with a newline, consume immediate blank lines
		// left behind by the stripped thinking block.
		if strings.HasSuffix(out.String(), "\n") {
			for i < len(s) && (s[i] == '\r' || s[i] == '\n') {
				i++
			}
		}
		return i
	}

	n := len(s)
	i := 0
	for i < n {
		// Preserve fenced code blocks at start of line.
		if i == 0 || s[i-1] == '\n' {
			if end, ok := scanFencedCodeBlock(s, i); ok {
				out.WriteString(s[i:end])
				i = end
				continue
			}
		}

		// Preserve single-line inline code spans.
		if s[i] == '`' {
			endTick := strings.IndexByte(s[i+1:], '`')
			nlIdx := strings.IndexByte(s[i+1:], '\n')
			if endTick >= 0 && (nlIdx < 0 || endTick < nlIdx) {
				end := i + 1 + endTick + 1
				out.WriteString(s[i:end])
				i = end
				continue
			}
		}

		// Preserve HTML comments verbatim (e.g. `<!-- </think> -->`).
		if strings.HasPrefix(s[i:], "<!--") {
			if closeIdx := strings.Index(s[i+4:], "-->"); closeIdx >= 0 {
				end := i + 4 + closeIdx + 3
				out.WriteString(s[i:end])
				i = end
				continue
			}
		}

		if s[i] == '<' {
			if kind, openLen, pair := matchOpenThinkTag(s[i:]); kind == tagMatchComplete {
				bodyStart := i + openLen
				if relClose, closeLen := findCloseForPair(s[bodyStart:], pair); relClose >= 0 {
					appendReason(s[bodyStart : bodyStart+relClose])
					i = skipAfterClose(bodyStart + relClose + closeLen)
					continue
				}
				// Unclosed thinking block extends to end of text.
				appendReason(s[bodyStart:])
				break
			}

			if closeLen, _, ok := matchAnyCloseThinkTag(s[i:]); ok {
				// Dangling closing tag (e.g. prefill started inside thinking): everything before it was thinking.
				appendReason(out.String())
				out.Reset()
				i = skipAfterClose(i + closeLen)
				continue
			}
		}

		out.WriteByte(s[i])
		i++
	}

	return out.String(), reason.String()
}

func scanFencedCodeBlock(s string, lineStart int) (int, bool) {
	n := len(s)
	j := lineStart
	for j < n && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	if !strings.HasPrefix(s[j:], "```") {
		return 0, false
	}
	nl := strings.IndexByte(s[j+3:], '\n')
	if nl < 0 {
		return 0, false
	}
	pos := j + 3 + nl + 1
	for pos < n {
		k := pos
		for k < n && (s[k] == ' ' || s[k] == '\t') {
			k++
		}
		if strings.HasPrefix(s[k:], "```") {
			restStart := k + 3
			restEnd := restStart
			for restEnd < n && s[restEnd] != '\n' {
				restEnd++
			}
			if strings.TrimSpace(s[restStart:restEnd]) == "" {
				end := restEnd
				if end < n && s[end] == '\n' {
					end++
				}
				return end, true
			}
		}
		nextNL := strings.IndexByte(s[pos:], '\n')
		if nextNL < 0 {
			break
		}
		pos += nextNL + 1
	}
	return n, true
}

// ThinkSplitter incrementally splits inline thinking blocks out of a streaming text feed,
// routing thinking content to reasoning while forwarding visible prose with minimal buffering.
type ThinkSplitter struct {
	buf            string
	inThinking     bool
	activePair     *thinkPair
	emittedVisible bool
	trimLeadingWS  bool
	inFence        bool
	inInlineCode   bool
	inComment      bool
	atLineStart    bool
}

// NewThinkSplitter constructs a streaming inline thinking splitter.
func NewThinkSplitter() *ThinkSplitter {
	return &ThinkSplitter{atLineStart: true}
}

// HasBuffered reports whether the splitter currently holds un-flushed bytes.
func (ts *ThinkSplitter) HasBuffered() bool {
	return len(ts.buf) > 0
}

// Feed consumes the next text delta and returns newly available visible text and reasoning text.
func (ts *ThinkSplitter) Feed(chunk string) (textOut, reasoningOut string) {
	if chunk == "" && len(ts.buf) == 0 {
		return "", ""
	}
	ts.buf += chunk

	var textB, reasonB strings.Builder
	emitText := func(s string) {
		if s == "" {
			return
		}
		textB.WriteString(s)
		if !ts.emittedVisible && strings.TrimSpace(s) != "" {
			ts.emittedVisible = true
		}
		ts.atLineStart = s[len(s)-1] == '\n'
	}

	for len(ts.buf) > 0 {
		if ts.inThinking {
			if pos, closeLen := findCloseForPair(ts.buf, ts.activePair); pos >= 0 {
				reasonB.WriteString(ts.buf[:pos])
				ts.buf = ts.buf[pos+closeLen:]
				ts.inThinking = false
				ts.activePair = nil
				if !ts.emittedVisible {
					ts.trimLeadingWS = true
				}
				continue
			}
			// Keep only a trailing suffix that could be the start of a closing tag.
			hold := partialCloseSuffix(ts.buf, ts.activePair)
			if hold < len(ts.buf) {
				reasonB.WriteString(ts.buf[:len(ts.buf)-hold])
				ts.buf = ts.buf[len(ts.buf)-hold:]
			}
			break
		}

		if ts.trimLeadingWS {
			idx := 0
			for idx < len(ts.buf) && (ts.buf[idx] == ' ' || ts.buf[idx] == '\t' || ts.buf[idx] == '\r' || ts.buf[idx] == '\n') {
				idx++
			}
			ts.buf = ts.buf[idx:]
			if len(ts.buf) == 0 {
				break
			}
			ts.trimLeadingWS = false
		}

		if ts.inComment {
			if idx := strings.Index(ts.buf, "-->"); idx >= 0 {
				emitText(ts.buf[:idx+3])
				ts.buf = ts.buf[idx+3:]
				ts.inComment = false
				continue
			}
			hold := 0
			if strings.HasSuffix(ts.buf, "--") {
				hold = 2
			} else if strings.HasSuffix(ts.buf, "-") {
				hold = 1
			}
			if hold < len(ts.buf) {
				emitText(ts.buf[:len(ts.buf)-hold])
				ts.buf = ts.buf[len(ts.buf)-hold:]
			}
			break
		}

		if ts.inInlineCode {
			idx := strings.IndexAny(ts.buf, "`\n")
			if idx >= 0 {
				emitText(ts.buf[:idx+1])
				ts.buf = ts.buf[idx+1:]
				ts.inInlineCode = false
				continue
			}
			emitText(ts.buf)
			ts.buf = ""
			break
		}

		if ts.inFence {
			if !ts.atLineStart {
				if nl := strings.IndexByte(ts.buf, '\n'); nl >= 0 {
					emitText(ts.buf[:nl+1])
					ts.buf = ts.buf[nl+1:]
					continue
				}
				emitText(ts.buf)
				ts.buf = ""
				break
			}
			// At line start inside a fenced block: check if this line closes the fence.
			nl := strings.IndexByte(ts.buf, '\n')
			if nl < 0 {
				if couldBeFenceLinePrefix(ts.buf) {
					break
				}
				emitText(ts.buf)
				ts.buf = ""
				break
			}
			line := ts.buf[:nl+1]
			if isClosingFenceLine(line) {
				ts.inFence = false
			}
			emitText(line)
			ts.buf = ts.buf[nl+1:]
			continue
		}

		// Normal prose mode: check start-of-line fenced code opening first.
		if ts.atLineStart {
			if nl := strings.IndexByte(ts.buf, '\n'); nl >= 0 {
				line := ts.buf[:nl+1]
				if isOpeningFenceLine(line) {
					emitText(line)
					ts.buf = ts.buf[nl+1:]
					ts.inFence = true
					continue
				}
			} else if couldBeFenceLinePrefix(ts.buf) {
				break
			}
		}

		// Scan forward to the next `<`, `` ` ``, or `\n` (since `\n` restores atLineStart).
		nextIdx := strings.IndexAny(ts.buf, "<`\n")
		if nextIdx < 0 {
			emitText(ts.buf)
			ts.buf = ""
			break
		}
		if nextIdx > 0 {
			emitText(ts.buf[:nextIdx])
			ts.buf = ts.buf[nextIdx:]
		}

		switch ts.buf[0] {
		case '\n':
			emitText("\n")
			ts.buf = ts.buf[1:]
		case '`':
			emitText("`")
			ts.buf = ts.buf[1:]
			ts.inInlineCode = true
		case '<':
			if strings.HasPrefix(ts.buf, "<!--") {
				emitText("<!--")
				ts.buf = ts.buf[4:]
				ts.inComment = true
				continue
			}
			if len(ts.buf) < 4 && strings.HasPrefix("<!--", ts.buf) {
				return textB.String(), reasonB.String()
			}
			kind, openLen, pair := matchOpenThinkTag(ts.buf)
			switch kind {
			case tagMatchComplete:
				ts.buf = ts.buf[openLen:]
				ts.inThinking = true
				ts.activePair = pair
			case tagMatchPartial:
				return textB.String(), reasonB.String()
			default:
				emitText("<")
				ts.buf = ts.buf[1:]
			}
		}
	}

	return textB.String(), reasonB.String()
}

// Flush drains any remaining buffered bytes at the end of a step.
func (ts *ThinkSplitter) Flush() (textOut, reasoningOut string) {
	if ts.buf == "" {
		return "", ""
	}
	rem := ts.buf
	ts.buf = ""
	if ts.inThinking {
		return "", rem
	}
	if ts.trimLeadingWS {
		rem = strings.TrimLeft(rem, " \t\r\n")
		ts.trimLeadingWS = false
	}
	return rem, ""
}

func partialCloseSuffix(s string, p *thinkPair) int {
	// Closing tags all start with '<' and are at most ~32 bytes long.
	start := 0
	if len(s) > 40 {
		start = len(s) - 40
	}
	for i := start; i < len(s); i++ {
		if s[i] != '<' {
			continue
		}
		if kind, _ := matchCloseThinkTagForPair(s[i:], p); kind == tagMatchPartial {
			return len(s) - i
		}
	}
	return 0
}

func couldBeFenceLinePrefix(s string) bool {
	j := 0
	for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	if j == len(s) {
		return true
	}
	rest := s[j:]
	if len(rest) < 3 {
		return strings.HasPrefix("```", rest)
	}
	return strings.HasPrefix(rest, "```")
}

func isOpeningFenceLine(line string) bool {
	trimmed := strings.TrimLeft(line, " \t")
	return strings.HasPrefix(trimmed, "```")
}

func isClosingFenceLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, "```") && strings.TrimSpace(trimmed[3:]) == ""
}
