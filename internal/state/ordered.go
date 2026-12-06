package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ValueKind identifies the JSON type of an OrderedValue.
type ValueKind int

const (
	KindNull ValueKind = iota
	KindBool
	KindNumber
	KindString
	KindArray
	KindObject
)

// OrderedField is a key/value pair in an ordered JSON object.
type OrderedField struct {
	Key   string
	Value *OrderedValue
}

// OrderedValue represents a JSON/YAML value while preserving object key insertion order.
type OrderedValue struct {
	Kind   ValueKind
	Bool   bool
	Number string
	Str    string
	Array  []*OrderedValue
	Fields []OrderedField
}

// NewNull returns a null OrderedValue.
func NewNull() *OrderedValue { return &OrderedValue{Kind: KindNull} }

// NewBool returns a boolean OrderedValue.
func NewBool(b bool) *OrderedValue { return &OrderedValue{Kind: KindBool, Bool: b} }

// NewNumber returns a numeric OrderedValue from its canonical JSON number text.
func NewNumber(n string) *OrderedValue { return &OrderedValue{Kind: KindNumber, Number: n} }

// NewString returns a string OrderedValue.
func NewString(s string) *OrderedValue { return &OrderedValue{Kind: KindString, Str: s} }

// NewArray returns an array OrderedValue.
func NewArray(items ...*OrderedValue) *OrderedValue {
	if items == nil {
		items = []*OrderedValue{}
	}
	return &OrderedValue{Kind: KindArray, Array: items}
}

// NewObject returns an empty object OrderedValue.
func NewObject() *OrderedValue { return &OrderedValue{Kind: KindObject} }

// Get returns the value for key in an object OrderedValue.
func (v *OrderedValue) Get(key string) (*OrderedValue, bool) {
	if v == nil || v.Kind != KindObject {
		return nil, false
	}
	for _, f := range v.Fields {
		if f.Key == key {
			return f.Value, true
		}
	}
	return nil, false
}

// Set inserts or replaces key in an object OrderedValue, preserving existing key position.
func (v *OrderedValue) Set(key string, val *OrderedValue) {
	if v == nil || v.Kind != KindObject {
		return
	}
	for i := range v.Fields {
		if v.Fields[i].Key == key {
			v.Fields[i].Value = val
			return
		}
	}
	v.Fields = append(v.Fields, OrderedField{Key: key, Value: val})
}

// Delete removes key from an object OrderedValue if present.
func (v *OrderedValue) Delete(key string) {
	if v == nil || v.Kind != KindObject {
		return
	}
	for i := range v.Fields {
		if v.Fields[i].Key == key {
			v.Fields = append(v.Fields[:i], v.Fields[i+1:]...)
			return
		}
	}
}

// Clone returns a deep copy of v.
func (v *OrderedValue) Clone() *OrderedValue {
	if v == nil {
		return nil
	}
	out := &OrderedValue{
		Kind:   v.Kind,
		Bool:   v.Bool,
		Number: v.Number,
		Str:    v.Str,
	}
	if v.Kind == KindArray {
		out.Array = make([]*OrderedValue, len(v.Array))
		for i, el := range v.Array {
			out.Array[i] = el.Clone()
		}
	} else if v.Kind == KindObject {
		out.Fields = make([]OrderedField, len(v.Fields))
		for i, f := range v.Fields {
			out.Fields[i] = OrderedField{Key: f.Key, Value: f.Value.Clone()}
		}
	}
	return out
}

// MarshalJSON encodes v as JSON while preserving object key order.
func (v *OrderedValue) MarshalJSON() ([]byte, error) {
	if v == nil {
		return []byte("null"), nil
	}
	var buf bytes.Buffer
	if err := v.writeJSON(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (v *OrderedValue) writeJSON(buf *bytes.Buffer) error {
	switch v.Kind {
	case KindNull:
		buf.WriteString("null")
	case KindBool:
		if v.Bool {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case KindNumber:
		if v.Number == "" {
			buf.WriteByte('0')
		} else {
			buf.WriteString(v.Number)
		}
	case KindString:
		var sbuf bytes.Buffer
		enc := json.NewEncoder(&sbuf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v.Str); err != nil {
			return err
		}
		buf.Write(bytes.TrimSuffix(sbuf.Bytes(), []byte("\n")))
	case KindArray:
		buf.WriteByte('[')
		for i, el := range v.Array {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := el.writeJSON(buf); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case KindObject:
		buf.WriteByte('{')
		for i, f := range v.Fields {
			if i > 0 {
				buf.WriteByte(',')
			}
			var kbuf bytes.Buffer
			enc := json.NewEncoder(&kbuf)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(f.Key); err != nil {
				return err
			}
			buf.Write(bytes.TrimSuffix(kbuf.Bytes(), []byte("\n")))
			buf.WriteByte(':')
			if err := f.Value.writeJSON(buf); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return fmt.Errorf("unknown OrderedValue kind %d", v.Kind)
	}
	return nil
}

// UnmarshalJSON decodes standard JSON into v preserving key order.
func (v *OrderedValue) UnmarshalJSON(data []byte) error {
	parsed, err := ParseJSON(data)
	if err != nil {
		return err
	}
	*v = *parsed
	return nil
}

// ParseJSON decodes standard JSON into an OrderedValue preserving key order.
func ParseJSON(data []byte) (*OrderedValue, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	val, err := decodeJSONValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing data after JSON value")
	}
	return val, nil
}

func decodeJSONValue(dec *json.Decoder) (*OrderedValue, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case nil:
		return NewNull(), nil
	case bool:
		return NewBool(t), nil
	case json.Number:
		return NewNumber(t.String()), nil
	case string:
		return NewString(t), nil
	case json.Delim:
		switch t {
		case '[':
			arr := NewArray()
			for dec.More() {
				el, err := decodeJSONValue(dec)
				if err != nil {
					return nil, err
				}
				arr.Array = append(arr.Array, el)
			}
			end, err := dec.Token()
			if err != nil || end != json.Delim(']') {
				return nil, errors.New("expected ']'")
			}
			return arr, nil
		case '{':
			obj := NewObject()
			for dec.More() {
				ktok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := ktok.(string)
				if !ok {
					return nil, fmt.Errorf("expected string key, got %T", ktok)
				}
				val, err := decodeJSONValue(dec)
				if err != nil {
					return nil, err
				}
				obj.Set(key, val)
			}
			end, err := dec.Token()
			if err != nil || end != json.Delim('}') {
				return nil, errors.New("expected '}'")
			}
			return obj, nil
		default:
			return nil, fmt.Errorf("unexpected delimiter %q", t)
		}
	default:
		return nil, fmt.Errorf("unexpected token %T", tok)
	}
}

// FromYAMLNode converts a yaml.v3 Node into an OrderedValue while preserving mapping key order.
func FromYAMLNode(node *yaml.Node) (*OrderedValue, error) {
	if node == nil {
		return NewNull(), nil
	}
	switch node.Kind {
	case yaml.DocumentNode:
		if len(node.Content) == 0 {
			return NewNull(), nil
		}
		return FromYAMLNode(node.Content[0])
	case yaml.AliasNode:
		if node.Alias == nil {
			return NewNull(), nil
		}
		return FromYAMLNode(node.Alias)
	case yaml.SequenceNode:
		arr := NewArray()
		arr.Array = make([]*OrderedValue, 0, len(node.Content))
		for _, child := range node.Content {
			el, err := FromYAMLNode(child)
			if err != nil {
				return nil, err
			}
			arr.Array = append(arr.Array, el)
		}
		return arr, nil
	case yaml.MappingNode:
		obj := NewObject()
		for i := 0; i+1 < len(node.Content); i += 2 {
			kNode := node.Content[i]
			vNode := node.Content[i+1]
			var key string
			if kNode.Kind == yaml.ScalarNode {
				if err := kNode.Decode(&key); err != nil {
					key = kNode.Value
				}
			} else {
				kv, err := FromYAMLNode(kNode)
				if err != nil {
					return nil, err
				}
				b, _ := kv.MarshalJSON()
				key = string(b)
			}
			val, err := FromYAMLNode(vNode)
			if err != nil {
				return nil, err
			}
			obj.Set(key, val)
		}
		return obj, nil
	case yaml.ScalarNode:
		switch node.Tag {
		case "!!null":
			return NewNull(), nil
		case "!!bool":
			var b bool
			if err := node.Decode(&b); err != nil {
				return nil, err
			}
			return NewBool(b), nil
		case "!!int":
			var i64 int64
			if err := node.Decode(&i64); err == nil {
				return NewNumber(strconv.FormatInt(i64, 10)), nil
			}
			var u64 uint64
			if err := node.Decode(&u64); err == nil {
				return NewNumber(strconv.FormatUint(u64, 10)), nil
			}
			var f float64
			if err := node.Decode(&f); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return NewNumber(strconv.FormatFloat(f, 'g', -1, 64)), nil
			}
			return NewString(node.Value), nil
		case "!!float":
			var f float64
			if err := node.Decode(&f); err == nil {
				if math.IsNaN(f) || math.IsInf(f, 0) {
					return NewNull(), nil
				}
				if json.Valid([]byte(node.Value)) && !strings.HasPrefix(node.Value, "+") && !strings.HasPrefix(node.Value, ".") {
					return NewNumber(node.Value), nil
				}
				return NewNumber(strconv.FormatFloat(f, 'g', -1, 64)), nil
			}
			return NewString(node.Value), nil
		default:
			return NewString(node.Value), nil
		}
	default:
		return nil, fmt.Errorf("unsupported yaml node kind %d", node.Kind)
	}
}

// ToYAMLNode converts v into a yaml.v3 Node while preserving object key insertion order.
func (v *OrderedValue) ToYAMLNode() *yaml.Node {
	if v == nil {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	}
	switch v.Kind {
	case KindNull:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	case KindBool:
		val := "false"
		if v.Bool {
			val = "true"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: val}
	case KindNumber:
		num := v.Number
		if num == "" {
			num = "0"
		}
		tag := "!!int"
		if strings.ContainsAny(num, ".eE") {
			tag = "!!float"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: num}
	case KindString:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v.Str}
	case KindArray:
		n := &yaml.Node{
			Kind:    yaml.SequenceNode,
			Tag:     "!!seq",
			Content: make([]*yaml.Node, len(v.Array)),
		}
		for i, el := range v.Array {
			n.Content[i] = el.ToYAMLNode()
		}
		return n
	case KindObject:
		n := &yaml.Node{
			Kind:    yaml.MappingNode,
			Tag:     "!!map",
			Content: make([]*yaml.Node, 0, len(v.Fields)*2),
		}
		for _, f := range v.Fields {
			n.Content = append(n.Content,
				&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: f.Key},
				f.Value.ToYAMLNode(),
			)
		}
		return n
	default:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	}
}

// ParseYAML decodes YAML into an OrderedValue preserving key order.
func ParseYAML(data []byte) (*OrderedValue, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Kind == 0 {
		return NewNull(), nil
	}
	return FromYAMLNode(&doc)
}

// ParseMVUData parses an [InitVar] payload. JSON-like text (starting with
// "{") has comments and trailing commas stripped and goes through
// encoding/json; if it still is not strict JSON (unquoted keys, single
// quotes), the same text is read as a YAML flow mapping. Anything else is
// parsed as YAML.
func ParseMVUData(raw string) (*OrderedValue, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("empty MVU data")
	}
	var v *OrderedValue
	var err error
	if strings.HasPrefix(trimmed, "{") {
		cleaned := StripJSONComments(trimmed)
		if v, err = ParseJSON([]byte(cleaned)); err != nil {
			v, err = ParseYAML([]byte(cleaned))
		}
	} else {
		v, err = ParseYAML([]byte(trimmed))
	}
	if err != nil {
		return nil, err
	}
	if v.Kind != KindObject {
		return nil, fmt.Errorf("expected object at MVU root, got kind %d", v.Kind)
	}
	return v, nil
}

// ParseLoose parses a single JSON-ish value such as a _.set() argument:
// strict JSON first, then YAML (which accepts 'single quotes' and bare words).
func ParseLoose(raw string) (*OrderedValue, error) {
	trimmed := strings.TrimSpace(raw)
	if v, err := ParseJSON([]byte(trimmed)); err == nil {
		return v, nil
	}
	return ParseYAML([]byte(trimmed))
}

// StripJSONComments removes // and /* */ comments, then trailing commas
// before } or ], leaving string literals ("..." or '...') untouched.
func StripJSONComments(s string) string {
	return dropTrailingCommas(dropComments(s))
}

// skipString returns the index of the closing quote of the literal starting at i.
func skipString(s string, i int) int {
	q := s[i]
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case q:
			return j
		}
	}
	return len(s) - 1
}

func dropComments(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '"' || s[i] == '\'':
			j := skipString(s, i)
			out.WriteString(s[i : j+1])
			i = j
		case strings.HasPrefix(s[i:], "//"):
			if nl := strings.IndexByte(s[i:], '\n'); nl >= 0 {
				i += nl - 1 // keep the newline
			} else {
				i = len(s)
			}
		case strings.HasPrefix(s[i:], "/*"):
			if end := strings.Index(s[i+2:], "*/"); end >= 0 {
				i += end + 3
			} else {
				i = len(s)
			}
		default:
			out.WriteByte(s[i])
		}
	}
	return out.String()
}

func dropTrailingCommas(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\'':
			j := skipString(s, i)
			out.WriteString(s[i : j+1])
			i = j
		case ',':
			rest := strings.TrimLeft(s[i+1:], " \t\r\n")
			if rest == "" || rest[0] == '}' || rest[0] == ']' {
				continue
			}
			out.WriteByte(',')
		default:
			out.WriteByte(s[i])
		}
	}
	return out.String()
}

// MergeOrdered deep-merges src onto dst without mutating inputs, preserving key order.
func MergeOrdered(dst, src *OrderedValue) *OrderedValue {
	if dst == nil {
		return src.Clone()
	}
	if src == nil {
		return dst.Clone()
	}
	if dst.Kind == KindObject && src.Kind == KindObject {
		out := dst.Clone()
		for _, f := range src.Fields {
			if existing, ok := out.Get(f.Key); ok && existing.Kind == KindObject && f.Value.Kind == KindObject {
				out.Set(f.Key, MergeOrdered(existing, f.Value))
			} else {
				out.Set(f.Key, f.Value.Clone())
			}
		}
		return out
	}
	return src.Clone()
}
