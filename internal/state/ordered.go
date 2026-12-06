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
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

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

// ParseMVUData parses an [InitVar] payload trying comment-stripped JSON5 first, then YAML.
func ParseMVUData(raw string) (*OrderedValue, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("empty MVU data")
	}
	if v, err := ParseJSON5([]byte(trimmed)); err == nil {
		return v, nil
	}
	v, err := ParseYAML([]byte(trimmed))
	if err != nil {
		return nil, err
	}
	if v.Kind != KindObject {
		return nil, fmt.Errorf("expected object at MVU root, got kind %d", v.Kind)
	}
	return v, nil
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

// ParseJSON5 parses JSON5 (comments, trailing commas, single-quoted strings, unquoted keys)
// into an OrderedValue while preserving object key order.
func ParseJSON5(data []byte) (*OrderedValue, error) {
	p := &json5Parser{src: string(data)}
	p.skipSpaceAndComments()
	if p.eof() {
		return nil, errors.New("empty JSON5 input")
	}
	val, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	p.skipSpaceAndComments()
	if !p.eof() {
		return nil, fmt.Errorf("unexpected trailing token at offset %d", p.pos)
	}
	return val, nil
}

type json5Parser struct {
	src string
	pos int
}

func (p *json5Parser) eof() bool { return p.pos >= len(p.src) }

func (p *json5Parser) peek() byte {
	if p.eof() {
		return 0
	}
	return p.src[p.pos]
}

func (p *json5Parser) skipSpaceAndComments() {
	for !p.eof() {
		c := p.src[p.pos]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f' {
			p.pos++
			continue
		}
		if c == '/' && p.pos+1 < len(p.src) {
			next := p.src[p.pos+1]
			if next == '/' {
				p.pos += 2
				for !p.eof() && p.src[p.pos] != '\n' && p.src[p.pos] != '\r' {
					p.pos++
				}
				continue
			}
			if next == '*' {
				p.pos += 2
				for p.pos+1 < len(p.src) && !(p.src[p.pos] == '*' && p.src[p.pos+1] == '/') {
					p.pos++
				}
				if p.pos+1 < len(p.src) {
					p.pos += 2
				} else {
					p.pos = len(p.src)
				}
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(p.src[p.pos:])
		if r == 0xFEFF || unicode.IsSpace(r) {
			p.pos += size
			continue
		}
		break
	}
}

func (p *json5Parser) parseValue() (*OrderedValue, error) {
	p.skipSpaceAndComments()
	if p.eof() {
		return nil, errors.New("unexpected end of JSON5")
	}
	switch p.peek() {
	case '{':
		return p.parseObject()
	case '[':
		return p.parseArray()
	case '"', '\'':
		s, err := p.parseString(p.peek())
		if err != nil {
			return nil, err
		}
		return NewString(s), nil
	case 't':
		if strings.HasPrefix(p.src[p.pos:], "true") && p.boundary(4) {
			p.pos += 4
			return NewBool(true), nil
		}
	case 'f':
		if strings.HasPrefix(p.src[p.pos:], "false") && p.boundary(5) {
			p.pos += 5
			return NewBool(false), nil
		}
	case 'n':
		if strings.HasPrefix(p.src[p.pos:], "null") && p.boundary(4) {
			p.pos += 4
			return NewNull(), nil
		}
	case 'I':
		if strings.HasPrefix(p.src[p.pos:], "Infinity") && p.boundary(8) {
			p.pos += 8
			return NewNull(), nil
		}
	case 'N':
		if strings.HasPrefix(p.src[p.pos:], "NaN") && p.boundary(3) {
			p.pos += 3
			return NewNull(), nil
		}
	case '+', '-', '.':
		return p.parseNumber()
	default:
		if p.peek() >= '0' && p.peek() <= '9' {
			return p.parseNumber()
		}
	}
	return nil, fmt.Errorf("unexpected character %q at offset %d", p.peek(), p.pos)
}

func (p *json5Parser) boundary(offset int) bool {
	if p.pos+offset >= len(p.src) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(p.src[p.pos+offset:])
	return !isIdentPart(r)
}

func (p *json5Parser) parseObject() (*OrderedValue, error) {
	p.pos++ // '{'
	obj := NewObject()
	for {
		p.skipSpaceAndComments()
		if p.eof() {
			return nil, errors.New("unterminated object")
		}
		if p.peek() == '}' {
			p.pos++
			return obj, nil
		}
		var key string
		var err error
		if p.peek() == '"' || p.peek() == '\'' {
			key, err = p.parseString(p.peek())
		} else {
			key, err = p.parseIdentifier()
		}
		if err != nil {
			return nil, err
		}
		p.skipSpaceAndComments()
		if p.eof() || p.peek() != ':' {
			return nil, fmt.Errorf("expected ':' after key %q at offset %d", key, p.pos)
		}
		p.pos++
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		obj.Set(key, val)
		p.skipSpaceAndComments()
		if p.eof() {
			return nil, errors.New("unterminated object")
		}
		if p.peek() == ',' {
			p.pos++
			continue
		}
		if p.peek() == '}' {
			p.pos++
			return obj, nil
		}
		return nil, fmt.Errorf("expected ',' or '}' at offset %d", p.pos)
	}
}

func (p *json5Parser) parseArray() (*OrderedValue, error) {
	p.pos++ // '['
	arr := NewArray()
	for {
		p.skipSpaceAndComments()
		if p.eof() {
			return nil, errors.New("unterminated array")
		}
		if p.peek() == ']' {
			p.pos++
			return arr, nil
		}
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		arr.Array = append(arr.Array, val)
		p.skipSpaceAndComments()
		if p.eof() {
			return nil, errors.New("unterminated array")
		}
		if p.peek() == ',' {
			p.pos++
			continue
		}
		if p.peek() == ']' {
			p.pos++
			return arr, nil
		}
		return nil, fmt.Errorf("expected ',' or ']' at offset %d", p.pos)
	}
}

func (p *json5Parser) parseIdentifier() (string, error) {
	start := p.pos
	r, size := utf8.DecodeRuneInString(p.src[p.pos:])
	if !isIdentStart(r) {
		return "", fmt.Errorf("invalid object key start %q at offset %d", r, p.pos)
	}
	p.pos += size
	for !p.eof() {
		r, size := utf8.DecodeRuneInString(p.src[p.pos:])
		if !isIdentPart(r) {
			break
		}
		p.pos += size
	}
	return p.src[start:p.pos], nil
}

func isIdentStart(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r)
}

func isIdentPart(r rune) bool {
	return isIdentStart(r) || unicode.IsDigit(r) || r == '-'
}

func (p *json5Parser) parseString(quote byte) (string, error) {
	p.pos++ // opening quote
	var b strings.Builder
	for !p.eof() {
		c := p.src[p.pos]
		if c == quote {
			p.pos++
			return b.String(), nil
		}
		if c == '\\' {
			p.pos++
			if p.eof() {
				return "", errors.New("unterminated escape sequence")
			}
			esc := p.src[p.pos]
			p.pos++
			switch esc {
			case '\'', '"', '\\', '/':
				b.WriteByte(esc)
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'v':
				b.WriteByte('\v')
			case '0':
				b.WriteByte(0)
			case '\n':
				// line continuation
			case '\r':
				if !p.eof() && p.src[p.pos] == '\n' {
					p.pos++
				}
			case 'x':
				if p.pos+2 > len(p.src) {
					return "", errors.New("invalid \\x escape")
				}
				v, err := strconv.ParseUint(p.src[p.pos:p.pos+2], 16, 8)
				if err != nil {
					return "", err
				}
				b.WriteByte(byte(v))
				p.pos += 2
			case 'u':
				if p.pos+4 > len(p.src) {
					return "", errors.New("invalid \\u escape")
				}
				v1, err := strconv.ParseUint(p.src[p.pos:p.pos+4], 16, 16)
				if err != nil {
					return "", err
				}
				p.pos += 4
				r := rune(v1)
				if utf16.IsSurrogate(r) && p.pos+6 <= len(p.src) && p.src[p.pos] == '\\' && p.src[p.pos+1] == 'u' {
					if v2, err := strconv.ParseUint(p.src[p.pos+2:p.pos+6], 16, 16); err == nil {
						r = utf16.DecodeRune(r, rune(v2))
						p.pos += 6
					}
				}
				b.WriteRune(r)
			default:
				b.WriteByte(esc)
			}
			continue
		}
		if c == '\n' || c == '\r' {
			return "", errors.New("unescaped newline in string")
		}
		r, size := utf8.DecodeRuneInString(p.src[p.pos:])
		b.WriteRune(r)
		p.pos += size
	}
	return "", errors.New("unterminated string")
}

func (p *json5Parser) parseNumber() (*OrderedValue, error) {
	start := p.pos
	if p.peek() == '+' || p.peek() == '-' {
		p.pos++
	}
	if strings.HasPrefix(p.src[p.pos:], "Infinity") && p.boundary(8) {
		p.pos += 8
		return NewNull(), nil
	}
	if strings.HasPrefix(p.src[p.pos:], "NaN") && p.boundary(3) {
		p.pos += 3
		return NewNull(), nil
	}
	if strings.HasPrefix(p.src[p.pos:], "0x") || strings.HasPrefix(p.src[p.pos:], "0X") {
		p.pos += 2
		hexStart := p.pos
		for !p.eof() && isHexDigit(p.src[p.pos]) {
			p.pos++
		}
		if p.pos == hexStart {
			return nil, fmt.Errorf("invalid hex number at offset %d", start)
		}
		raw := p.src[start:p.pos]
		n, err := strconv.ParseInt(raw, 0, 64)
		if err != nil {
			return nil, err
		}
		return NewNumber(strconv.FormatInt(n, 10)), nil
	}
	for !p.eof() {
		c := p.src[p.pos]
		if (c >= '0' && c <= '9') || c == '.' || c == 'e' || c == 'E' || c == '+' || c == '-' {
			if (c == '+' || c == '-') && p.pos > start && p.src[p.pos-1] != 'e' && p.src[p.pos-1] != 'E' {
				break
			}
			p.pos++
		} else {
			break
		}
	}
	raw := p.src[start:p.pos]
	norm := strings.TrimPrefix(raw, "+")
	if strings.HasPrefix(norm, ".") {
		norm = "0" + norm
	} else if strings.HasPrefix(norm, "-.") {
		norm = "-0." + norm[2:]
	}
	if strings.HasSuffix(norm, ".") {
		norm = norm[:len(norm)-1]
	}
	if _, err := strconv.ParseFloat(norm, 64); err != nil {
		return nil, fmt.Errorf("invalid number %q: %w", raw, err)
	}
	return NewNumber(norm), nil
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
