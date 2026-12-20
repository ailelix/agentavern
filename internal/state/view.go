package state

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	viewMaxDescRunes = 60
	viewTruncatedMsg = "完整内容用 state_get 查看"
)

type viewEntry struct {
	segments []string
	line     string
}

// View renders state data into a compact, human- and LLM-readable summary.
// When maxChars > 0 and the rendered text exceeds maxChars runes, it folds
// the deepest nested subtrees into "path: {…}" until fitting or no nested
// containers remain, appending a hint to inspect full values via state_get.
func View(data *OrderedValue, schema Schema, maxChars int) string {
	if data == nil {
		return ""
	}
	var entries []viewEntry
	collectViewEntries(data, schema.Root, nil, false, &entries)
	if len(entries) == 0 {
		return ""
	}

	if maxChars <= 0 {
		return joinViewEntries(entries, false)
	}

	full := joinViewEntries(entries, false)
	if utf8.RuneCountInString(full) <= maxChars {
		return full
	}

	entries, folded := foldViewEntries(entries, maxChars)
	return joinViewEntries(entries, folded)
}

func joinViewEntries(entries []viewEntry, folded bool) string {
	lines := make([]string, 0, len(entries)+1)
	for _, e := range entries {
		lines = append(lines, e.line)
	}
	if folded {
		lines = append(lines, viewTruncatedMsg)
	}
	return strings.Join(lines, "\n")
}

func collectViewEntries(val *OrderedValue, node *Node, path []string, parentLocked bool, out *[]viewEntry) {
	if val == nil {
		return
	}
	locked := parentLocked || (node != nil && node.Locked)

	if isDescribedTuple(val, node) {
		tupleVal, desc := splitDescribedTuple(val, node)
		line := formatViewLine(formatPath(path), formatJSONValue(unwrapInnerForDisplay(tupleVal, node)), desc, node != nil && node.Extensible, locked)
		*out = append(*out, viewEntry{segments: append([]string(nil), path...), line: line})
		return
	}

	switch val.Kind {
	case KindObject:
		keys := orderedFieldKeys(val, node)
		if len(keys) == 0 {
			if len(path) > 0 {
				*out = append(*out, viewEntry{
					segments: append([]string(nil), path...),
					line:     formatViewLine(formatPath(path), "{}", nodeDescription(node), node != nil && node.Extensible, locked),
				})
			}
			return
		}
		for _, k := range keys {
			if k == "$meta" {
				continue
			}
			fv, ok := val.Get(k)
			if !ok {
				continue
			}
			var childNode *Node
			if node != nil && node.Properties != nil {
				childNode = node.Properties[k]
			}
			nextPath := append(append([]string(nil), path...), k)
			collectViewEntries(fv, childNode, nextPath, locked, out)
		}

	case KindArray:
		var itemNode *Node
		if node != nil {
			itemNode = node.Items
		}
		if len(val.Array) > 0 && arrayHasStructuredElements(val.Array, itemNode) {
			for i, elem := range val.Array {
				nextPath := append(append([]string(nil), path...), fmt.Sprintf("[%d]", i))
				collectViewEntries(elem, itemNode, nextPath, locked, out)
			}
			return
		}
		if len(path) > 0 {
			*out = append(*out, viewEntry{
				segments: append([]string(nil), path...),
				line:     formatViewLine(formatPath(path), formatJSONValue(unwrapForDisplay(val, node)), nodeDescription(node), node != nil && node.Extensible, locked),
			})
		}

	default:
		if len(path) == 0 {
			return
		}
		*out = append(*out, viewEntry{
			segments: append([]string(nil), path...),
			line:     formatViewLine(formatPath(path), formatJSONValue(val), nodeDescription(node), node != nil && node.Extensible, locked),
		})
	}
}

func isDescribedTuple(val *OrderedValue, node *Node) bool {
	if val == nil || val.Kind != KindArray {
		return false
	}
	if node != nil && node.Described {
		return len(val.Array) >= 1
	}
	return false
}

func splitDescribedTuple(val *OrderedValue, node *Node) (*OrderedValue, string) {
	inner := val.Array[0]
	desc := ""
	if len(val.Array) >= 2 && val.Array[1] != nil && val.Array[1].Kind == KindString {
		desc = val.Array[1].Str
	}
	if desc == "" && node != nil {
		desc = node.Description
	}
	return inner, desc
}

// Unwrap returns a deep copy of val with any described [value, description] tuples unwrapped.
func Unwrap(val *OrderedValue, node *Node) *OrderedValue {
	return unwrapForDisplay(val, node)
}

// UnwrapInner unwraps nested tuples inside val without unwrapping val itself
// (for values already returned by GetAt).
func UnwrapInner(val *OrderedValue, node *Node) *OrderedValue {
	return unwrapInnerForDisplay(val, node)
}

func unwrapForDisplay(val *OrderedValue, node *Node) *OrderedValue {
	if val == nil {
		return nil
	}
	if isDescribedTuple(val, node) {
		inner, _ := splitDescribedTuple(val, node)
		return unwrapInnerForDisplay(inner, node)
	}
	return unwrapInnerForDisplay(val, node)
}

func unwrapInnerForDisplay(val *OrderedValue, node *Node) *OrderedValue {
	if val == nil {
		return nil
	}
	switch val.Kind {
	case KindObject:
		out := &OrderedValue{Kind: KindObject}
		for _, f := range val.Fields {
			if f.Key == "$meta" {
				continue
			}
			var childNode *Node
			if node != nil && node.Properties != nil {
				childNode = node.Properties[f.Key]
			}
			out.Set(f.Key, unwrapForDisplay(f.Value, childNode))
		}
		return out
	case KindArray:
		out := &OrderedValue{Kind: KindArray, Array: make([]*OrderedValue, len(val.Array))}
		var itemNode *Node
		if node != nil {
			itemNode = node.Items
		}
		for i, elem := range val.Array {
			out.Array[i] = unwrapForDisplay(elem, itemNode)
		}
		return out
	default:
		return val.Clone()
	}
}

func orderedFieldKeys(val *OrderedValue, node *Node) []string {
	keys := make([]string, 0, len(val.Fields))
	seen := make(map[string]bool, len(val.Fields))
	if node != nil {
		for _, k := range node.Order {
			if _, ok := val.Get(k); ok && !seen[k] {
				keys = append(keys, k)
				seen[k] = true
			}
		}
	}
	for _, f := range val.Fields {
		if !seen[f.Key] {
			keys = append(keys, f.Key)
			seen[f.Key] = true
		}
	}
	return keys
}

func arrayHasStructuredElements(elems []*OrderedValue, itemNode *Node) bool {
	if itemNode != nil && (itemNode.Type == "object" || itemNode.Described) {
		return true
	}
	for _, e := range elems {
		if e != nil && (e.Kind == KindObject || e.Kind == KindArray) {
			return true
		}
	}
	return false
}

func nodeDescription(node *Node) string {
	if node == nil {
		return ""
	}
	return node.Description
}

func formatPath(segments []string) string {
	var b strings.Builder
	for i, seg := range segments {
		if strings.HasPrefix(seg, "[") && strings.HasSuffix(seg, "]") {
			b.WriteString(seg)
			continue
		}
		if i > 0 {
			b.WriteByte('.')
		}
		if needsBracketKey(seg) {
			b.WriteString(fmt.Sprintf("[%q]", seg))
		} else {
			b.WriteString(seg)
		}
	}
	return b.String()
}

func needsBracketKey(seg string) bool {
	return seg == "" || strings.ContainsAny(seg, ".[]\"'")
}

func formatJSONValue(v *OrderedValue) string {
	if v == nil {
		return "null"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

func formatViewLine(path, valText, desc string, extensible, locked bool) string {
	label := path
	if locked {
		label += "（只读）"
	}
	base := label + ": " + valText
	desc = collapseWhitespace(desc)
	desc = truncateRunes(desc, viewMaxDescRunes)

	var note string
	if desc != "" {
		note = desc
	}
	if extensible {
		note += "（可增删）"
	}
	if note == "" {
		return base
	}
	return base + "  # " + note
}

func collapseWhitespace(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(s)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

func foldViewEntries(entries []viewEntry, maxChars int) ([]viewEntry, bool) {
	current := make([]viewEntry, len(entries))
	copy(current, entries)
	folded := false

	for utf8.RuneCountInString(joinViewEntries(current, folded)) > maxChars {
		maxDepth := 0
		for _, e := range current {
			if len(e.segments) > maxDepth {
				maxDepth = len(e.segments)
			}
		}
		if maxDepth < 2 {
			break
		}

		// Find parent prefix at maxDepth-1 whose folding saves the most runes.
		type candidate struct {
			prefix    []string
			prefixKey string
			saved     int
			firstIdx  int
		}
		byKey := make(map[string]*candidate)
		for i, e := range current {
			if len(e.segments) != maxDepth {
				continue
			}
			prefix := e.segments[:maxDepth-1]
			pk := formatPath(prefix)
			c, ok := byKey[pk]
			if !ok {
				c = &candidate{
					prefix:    append([]string(nil), prefix...),
					prefixKey: pk,
					firstIdx:  i,
				}
				byKey[pk] = c
			}
			c.saved += utf8.RuneCountInString(e.line) + 1
		}

		var best *candidate
		for _, c := range byKey {
			foldedLineLen := utf8.RuneCountInString(c.prefixKey+": {…}") + 1
			netSaved := c.saved - foldedLineLen
			if best == nil || netSaved > best.saved || (netSaved == best.saved && c.firstIdx > best.firstIdx) {
				best = &candidate{
					prefix:    c.prefix,
					prefixKey: c.prefixKey,
					saved:     netSaved,
					firstIdx:  c.firstIdx,
				}
			}
		}
		if best == nil {
			break
		}

		next := make([]viewEntry, 0, len(current))
		inserted := false
		for _, e := range current {
			if hasSegmentPrefix(e.segments, best.prefix) {
				if !inserted {
					next = append(next, viewEntry{
						segments: best.prefix,
						line:     best.prefixKey + ": {…}",
					})
					inserted = true
				}
				continue
			}
			next = append(next, e)
		}
		current = next
		folded = true
	}

	return current, folded
}

func hasSegmentPrefix(segs, prefix []string) bool {
	if len(segs) < len(prefix) {
		return false
	}
	for i := range prefix {
		if segs[i] != prefix[i] {
			return false
		}
	}
	return true
}
