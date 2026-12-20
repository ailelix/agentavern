package macro

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/ailelix/AgenTavern/internal/state"
)

func (c *evalContext) evalERAPath(path string) string {
	stat, ok := c.engine.env.Vars.Message["stat_data"]
	if !ok || stat == nil {
		return ""
	}
	p := strings.TrimSpace(path)
	if p == "" {
		return ""
	}
	if p == "$ALLDATA" {
		return formatVarValue(stat)
	}
	segs := parseVarPath(p)
	if len(segs) == 0 {
		return ""
	}
	val, found := lookupHierarchicalThenLiteral(stat, segs)
	if !found {
		return ""
	}
	return formatVarValue(val)
}

func lookupHierarchicalThenLiteral(cur any, segs []string) (any, bool) {
	if len(segs) == 0 {
		return cur, true
	}
	// First try stepping one segment (nested hierarchy).
	if next, ok := stepValue(cur, segs[0]); ok {
		if res, found := lookupHierarchicalThenLiteral(next, segs[1:]); found {
			return res, true
		}
	}
	// Fall back to joining segments with '.' to match literal dotted object keys (e.g. "a.b").
	for end := len(segs); end >= 2; end-- {
		joined := strings.Join(segs[:end], ".")
		if next, ok := stepValue(cur, joined); ok {
			if res, found := lookupHierarchicalThenLiteral(next, segs[end:]); found {
				return res, true
			}
		}
	}
	return nil, false
}

func (e *Engine) lookupExternalVar(path string) (any, bool) {
	scopes := []map[string]any{
		e.env.Vars.Message,
		e.env.Vars.Chat,
		e.env.Vars.Character,
		e.env.Vars.Global,
		e.env.Vars.Initial,
	}
	for _, ns := range scopes {
		if v, ok := lookupNamespace(ns, path); ok {
			return v, true
		}
	}
	return nil, false
}

func (e *Engine) scopeMap(scope string) map[string]any {
	switch scope {
	case "message":
		return e.env.Vars.Message
	case "chat":
		return e.env.Vars.Chat
	case "character":
		return e.env.Vars.Character
	case "global":
		return e.env.Vars.Global
	case "initial":
		return e.env.Vars.Initial
	default:
		return nil
	}
}

func lookupNamespace(ns map[string]any, path string) (any, bool) {
	if len(ns) == 0 || path == "" {
		return nil, false
	}
	// Exact literal key match first (matches lodash _.get behavior for dotted keys).
	if v, ok := ns[path]; ok {
		return v, true
	}
	segs := parseVarPath(path)
	if len(segs) == 0 {
		return nil, false
	}
	var cur any = ns
	for _, seg := range segs {
		next, ok := stepValue(cur, seg)
		if !ok {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func stepValue(cur any, seg string) (any, bool) {
	switch v := cur.(type) {
	case *state.OrderedValue:
		if v == nil {
			return nil, false
		}
		switch v.Kind {
		case state.KindObject:
			child, ok := v.Get(seg)
			return child, ok
		case state.KindArray:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(v.Array) {
				return nil, false
			}
			return v.Array[idx], true
		default:
			return nil, false
		}
	case state.OrderedValue:
		return stepValue(&v, seg)
	case map[string]any:
		child, ok := v[seg]
		return child, ok
	case map[string]string:
		child, ok := v[seg]
		return child, ok
	case []any:
		idx, err := strconv.Atoi(seg)
		if err != nil || idx < 0 || idx >= len(v) {
			return nil, false
		}
		return v[idx], true
	case []string:
		idx, err := strconv.Atoi(seg)
		if err != nil || idx < 0 || idx >= len(v) {
			return nil, false
		}
		return v[idx], true
	default:
		return nil, false
	}
}

// parseVarPath parses lodash-style dot and bracket paths such as
// "stat_data.hp", "items[0].name", or `a["b.c"].d`.
func parseVarPath(path string) []string {
	var segs []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			segs = append(segs, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(path); i++ {
		switch path[i] {
		case '.':
			flush()
		case '[':
			flush()
			i++
			if i >= len(path) {
				break
			}
			if path[i] == '\'' || path[i] == '"' {
				q := path[i]
				i++
				for i < len(path) && path[i] != q {
					if path[i] == '\\' && i+1 < len(path) {
						i++
					}
					cur.WriteByte(path[i])
					i++
				}
				if i < len(path) && path[i] == q {
					i++
				}
				for i < len(path) && path[i] != ']' {
					i++
				}
				segs = append(segs, cur.String())
				cur.Reset()
			} else {
				for i < len(path) && path[i] != ']' {
					cur.WriteByte(path[i])
					i++
				}
				segs = append(segs, strings.TrimSpace(cur.String()))
				cur.Reset()
			}
		default:
			cur.WriteByte(path[i])
		}
	}
	flush()
	return segs
}

func formatVarValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case json.Number:
		return x.String()
	case int:
		return strconv.Itoa(x)
	case int8:
		return strconv.FormatInt(int64(x), 10)
	case int16:
		return strconv.FormatInt(int64(x), 10)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case int64:
		return strconv.FormatInt(x, 10)
	case uint:
		return strconv.FormatUint(uint64(x), 10)
	case uint8:
		return strconv.FormatUint(uint64(x), 10)
	case uint16:
		return strconv.FormatUint(uint64(x), 10)
	case uint32:
		return strconv.FormatUint(uint64(x), 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	case float32:
		return formatNumber(float64(x))
	case float64:
		return formatNumber(x)
	case *state.OrderedValue:
		if x == nil {
			return "null"
		}
		switch x.Kind {
		case state.KindNull:
			return "null"
		case state.KindBool:
			if x.Bool {
				return "true"
			}
			return "false"
		case state.KindNumber:
			if x.Number == "" {
				return "0"
			}
			return x.Number
		case state.KindString:
			return x.Str
		default:
			b, err := x.MarshalJSON()
			if err != nil {
				return ""
			}
			return string(b)
		}
	case state.OrderedValue:
		return formatVarValue(&x)
	default:
		return marshalCompactJSON(v)
	}
}

func toOrderedYAMLNode(v any) *yaml.Node {
	var ov *state.OrderedValue
	switch x := v.(type) {
	case *state.OrderedValue:
		ov = x
	case state.OrderedValue:
		ov = &x
	default:
		raw := marshalCompactJSON(v)
		if raw == "" {
			return nil
		}
		parsed, err := state.ParseJSON([]byte(raw))
		if err != nil {
			return nil
		}
		ov = parsed
	}
	if ov == nil {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	}
	return ov.ToYAMLNode()
}

func formatVarYAML(v any) string {
	node := toOrderedYAMLNode(v)
	if node == nil {
		return ""
	}
	b, err := yaml.Marshal(node)
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(b), "\n")
}

func formatVarYAMLIndexed(v any) string {
	node := toOrderedYAMLNode(v)
	if node == nil {
		return ""
	}
	annotateYAMLIndices(node)
	b, err := yaml.Marshal(node)
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(b), "\n")
}

func annotateYAMLIndices(node *yaml.Node) {
	if node == nil {
		return
	}
	switch node.Kind {
	case yaml.SequenceNode:
		for i, item := range node.Content {
			item.HeadComment = fmt.Sprintf("[%d]", i)
			annotateYAMLIndices(item)
		}
	case yaml.MappingNode, yaml.DocumentNode:
		for _, child := range node.Content {
			annotateYAMLIndices(child)
		}
	}
}

func marshalCompactJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return ""
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func formatNumber(f float64) string {
	if math.IsNaN(f) {
		return "NaN"
	}
	if math.IsInf(f, 1) {
		return "Infinity"
	}
	if math.IsInf(f, -1) {
		return "-Infinity"
	}
	if f == 0 {
		return "0"
	}
	if math.Trunc(f) == f && f >= math.MinInt64 && f <= math.MaxInt64 {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func parseIntStrict(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, ".eE") {
		return 0, false
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil
}

func parseFloatStrict(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func addVarValues(cur, delta string) string {
	if cur == "" {
		if dInt, ok := parseIntStrict(delta); ok {
			return strconv.FormatInt(dInt, 10)
		}
		if dFloat, ok := parseFloatStrict(delta); ok {
			return formatNumber(dFloat)
		}
		return delta
	}
	if cInt, ok1 := parseIntStrict(cur); ok1 {
		if dInt, ok2 := parseIntStrict(delta); ok2 {
			// Guard against int64 overflow by promoting to float64 when needed.
			if (dInt > 0 && cInt > math.MaxInt64-dInt) || (dInt < 0 && cInt < math.MinInt64-dInt) {
				return formatNumber(float64(cInt) + float64(dInt))
			}
			return strconv.FormatInt(cInt+dInt, 10)
		}
	}
	if cFloat, ok1 := parseFloatStrict(cur); ok1 {
		if dFloat, ok2 := parseFloatStrict(delta); ok2 {
			return formatNumber(cFloat + dFloat)
		}
	}
	return cur + delta
}

func stepNumericVar(cur string, delta int64) string {
	if cInt, ok := parseIntStrict(cur); ok {
		return strconv.FormatInt(cInt+delta, 10)
	}
	if cFloat, ok := parseFloatStrict(cur); ok {
		return formatNumber(cFloat + float64(delta))
	}
	return strconv.FormatInt(delta, 10)
}
