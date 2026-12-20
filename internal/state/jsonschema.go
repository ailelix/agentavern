package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
)

// FromJSONSchema converts a JSON Schema document (such as Zod v4 z.toJSONSchema output)
// into a state Schema tree.
func FromJSONSchema(raw json.RawMessage) (Schema, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return Schema{}, errors.New("空的 JSON Schema")
	}
	ov, err := ParseJSON(trimmed)
	if err != nil {
		return Schema{}, fmt.Errorf("解析 JSON Schema 失败: %w", err)
	}
	if ov == nil || ov.Kind != KindObject {
		return Schema{}, errors.New("JSON Schema 根节点必须是对象")
	}
	root := parseJSONSchemaNode(ov)
	return Schema{Root: root}, nil
}

func parseJSONSchemaNode(ov *OrderedValue) *Node {
	if ov == nil || ov.Kind != KindObject {
		return &Node{Type: "any"}
	}

	node := &Node{}
	if desc, ok := getStringProp(ov, "description"); ok {
		node.Description = desc
	}

	// Collect enum or const constraints.
	if constVal, ok := ov.Get("const"); ok {
		node.Enum = []any{orderedToGoValue(constVal)}
	} else if enumVal, ok := ov.Get("enum"); ok && enumVal.Kind == KindArray {
		vals := make([]any, 0, len(enumVal.Array))
		for _, item := range enumVal.Array {
			vals = append(vals, orderedToGoValue(item))
		}
		node.Enum = vals
	}

	// Handle anyOf / oneOf unions before inspecting primary type.
	if handled := parseUnionBranches(ov, node); handled {
		return node
	}

	node.Type = resolveJSONSchemaType(ov)

	// Numeric bounds (Draft 2020-12 and Draft-07 compatible).
	if minV, ok := getNumberProp(ov, "minimum"); ok {
		node.Min = &minV
	} else if exMinV, ok := getNumberProp(ov, "exclusiveMinimum"); ok {
		node.Min = &exMinV
	}
	if maxV, ok := getNumberProp(ov, "maximum"); ok {
		node.Max = &maxV
	} else if exMaxV, ok := getNumberProp(ov, "exclusiveMaximum"); ok {
		node.Max = &exMaxV
	}

	// Object properties & additionalProperties.
	if propsVal, ok := ov.Get("properties"); ok && propsVal.Kind == KindObject {
		node.Type = "object"
		node.Properties = make(map[string]*Node, len(propsVal.Fields))
		node.Order = make([]string, 0, len(propsVal.Fields))
		for _, f := range propsVal.Fields {
			node.Properties[f.Key] = parseJSONSchemaNode(f.Value)
			node.Order = append(node.Order, f.Key)
		}
	}
	if reqVal, ok := ov.Get("required"); ok && reqVal.Kind == KindArray {
		for _, r := range reqVal.Array {
			if r.Kind == KindString {
				node.Required = append(node.Required, r.Str)
			}
		}
	}
	if addProps, ok := ov.Get("additionalProperties"); ok {
		if addProps.Kind == KindBool {
			node.Extensible = addProps.Bool
		} else if addProps.Kind == KindObject {
			node.Extensible = true
		}
	}

	// Array items / prefixItems.
	if node.Type == "array" {
		if itemsVal, ok := ov.Get("items"); ok {
			if itemsVal.Kind == KindObject {
				node.Items = parseJSONSchemaNode(itemsVal)
				node.Extensible = true
			} else if itemsVal.Kind == KindArray && len(itemsVal.Array) > 0 {
				node.Items = parseJSONSchemaNode(itemsVal.Array[0])
			}
		} else if prefixVal, ok := ov.Get("prefixItems"); ok && prefixVal.Kind == KindArray && len(prefixVal.Array) > 0 {
			node.Items = parseJSONSchemaNode(prefixVal.Array[0])
		} else {
			node.Extensible = true
		}
	}

	if node.Type == "" {
		if len(node.Enum) > 0 {
			node.Type = inferTypeFromEnum(node.Enum)
		} else {
			node.Type = "any"
		}
	}
	return node
}

func parseUnionBranches(ov *OrderedValue, dst *Node) bool {
	var branches []*OrderedValue
	if anyOf, ok := ov.Get("anyOf"); ok && anyOf.Kind == KindArray {
		branches = anyOf.Array
	} else if oneOf, ok := ov.Get("oneOf"); ok && oneOf.Kind == KindArray {
		branches = oneOf.Array
	}
	if len(branches) == 0 {
		return false
	}

	var nonNull []*OrderedValue
	var literalEnum []any
	allLiterals := true
	for _, b := range branches {
		if b == nil || b.Kind != KindObject {
			allLiterals = false
			continue
		}
		if t, ok := getStringProp(b, "type"); ok && t == "null" {
			allLiterals = false
			continue
		}
		nonNull = append(nonNull, b)
		if c, ok := b.Get("const"); ok {
			literalEnum = append(literalEnum, orderedToGoValue(c))
		} else if e, ok := b.Get("enum"); ok && e.Kind == KindArray {
			for _, it := range e.Array {
				literalEnum = append(literalEnum, orderedToGoValue(it))
			}
		} else {
			allLiterals = false
		}
	}

	if allLiterals && len(literalEnum) > 0 {
		dst.Enum = literalEnum
		dst.Type = inferTypeFromEnum(literalEnum)
		return true
	}
	if len(nonNull) == 1 {
		parsed := parseJSONSchemaNode(nonNull[0])
		if dst.Description != "" && parsed.Description == "" {
			parsed.Description = dst.Description
		}
		*dst = *parsed
		return true
	}
	return false
}

func resolveJSONSchemaType(ov *OrderedValue) string {
	tVal, ok := ov.Get("type")
	if !ok || tVal == nil {
		return ""
	}
	switch tVal.Kind {
	case KindString:
		return mapJSONType(tVal.Str)
	case KindArray:
		var mapped []string
		for _, item := range tVal.Array {
			if item.Kind == KindString && item.Str != "null" {
				mapped = append(mapped, mapJSONType(item.Str))
			}
		}
		if len(mapped) == 1 {
			return mapped[0]
		}
		if len(mapped) == 0 {
			return "null"
		}
		return "any"
	default:
		return ""
	}
}

func mapJSONType(t string) string {
	switch t {
	case "integer", "number":
		return "number"
	case "string", "boolean", "null", "array", "object":
		return t
	default:
		return "any"
	}
}

func inferTypeFromEnum(vals []any) string {
	if len(vals) == 0 {
		return "any"
	}
	switch vals[0].(type) {
	case string:
		return "string"
	case float64, int, int64:
		return "number"
	case bool:
		return "boolean"
	case nil:
		return "null"
	default:
		return "any"
	}
}

func getStringProp(ov *OrderedValue, key string) (string, bool) {
	v, ok := ov.Get(key)
	if !ok || v == nil || v.Kind != KindString {
		return "", false
	}
	return v.Str, true
}

func getNumberProp(ov *OrderedValue, key string) (float64, bool) {
	v, ok := ov.Get(key)
	if !ok || v == nil {
		return 0, false
	}
	f, ok := toNumber(v)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func orderedToGoValue(v *OrderedValue) any {
	if v == nil {
		return nil
	}
	switch v.Kind {
	case KindNull:
		return nil
	case KindBool:
		return v.Bool
	case KindNumber:
		if f, ok := toNumber(v); ok {
			return f
		}
		return v.Number
	case KindString:
		return v.Str
	case KindArray:
		out := make([]any, len(v.Array))
		for i, item := range v.Array {
			out[i] = orderedToGoValue(item)
		}
		return out
	case KindObject:
		out := make(map[string]any, len(v.Fields))
		for _, f := range v.Fields {
			out[f.Key] = orderedToGoValue(f.Value)
		}
		return out
	default:
		return nil
	}
}

// MergeSchemaPreservingMeta applies exact JSON Schema constraints/types on top of an
// existing state schema while preserving MVU metadata (Described, Description, Rule,
// Template, and key Order).
func MergeSchemaPreservingMeta(existing Schema, exact Schema) Schema {
	if existing.Root == nil {
		return exact.Clone()
	}
	if exact.Root == nil {
		return existing.Clone()
	}
	return Schema{Root: mergeSchemaNode(existing.Root, exact.Root)}
}

func mergeSchemaNode(ex *Node, exa *Node) *Node {
	if exa == nil {
		return ex.Clone()
	}
	if ex == nil {
		return exa.Clone()
	}

	// If existing node is a Described tuple ([value, desc]) and Zod modeled it as a tuple
	// (array with first item schema in Items), lift the inner value constraints.
	if ex.Described && ex.Type != "array" && exa.Type == "array" && exa.Items != nil {
		cp := exa.Items.Clone()
		cp.Described = true
		if cp.Description == "" {
			cp.Description = ex.Description
		}
		if cp.Rule == "" {
			cp.Rule = ex.Rule
		}
		if len(cp.Template) == 0 && len(ex.Template) > 0 {
			cp.Template = append(json.RawMessage(nil), ex.Template...)
		}
		if ex.Locked {
			cp.Locked = true
		}
		if cp.NoDelete == "" && ex.NoDelete != "" {
			cp.NoDelete = ex.NoDelete
		}
		return cp
	}

	cp := exa.Clone()
	if ex.Described {
		cp.Described = true
	}
	if cp.Description == "" {
		cp.Description = ex.Description
	}
	if cp.Rule == "" {
		cp.Rule = ex.Rule
	}
	if len(cp.Template) == 0 && len(ex.Template) > 0 {
		cp.Template = append(json.RawMessage(nil), ex.Template...)
	}
	if ex.Locked {
		cp.Locked = true
	}
	if cp.NoDelete == "" && ex.NoDelete != "" {
		cp.NoDelete = ex.NoDelete
	}

	if cp.Type == "object" {
		if ex.Properties != nil && cp.Properties != nil {
			mergedProps := make(map[string]*Node, len(cp.Properties))
			mergedOrder := make([]string, 0, len(cp.Properties))
			for _, k := range ex.Order {
				if subExa, ok := cp.Properties[k]; ok {
					mergedProps[k] = mergeSchemaNode(ex.Properties[k], subExa)
					mergedOrder = append(mergedOrder, k)
				}
			}
			for _, k := range cp.Order {
				if _, already := mergedProps[k]; !already {
					subEx := ex.Properties[k]
					mergedProps[k] = mergeSchemaNode(subEx, cp.Properties[k])
					mergedOrder = append(mergedOrder, k)
				}
			}
			for k, subExa := range cp.Properties {
				if _, already := mergedProps[k]; !already {
					mergedProps[k] = mergeSchemaNode(ex.Properties[k], subExa)
					if !slices.Contains(mergedOrder, k) {
						mergedOrder = append(mergedOrder, k)
					}
				}
			}
			cp.Properties = mergedProps
			cp.Order = mergedOrder
		}
	}

	if cp.Type == "array" && ex.Items != nil && cp.Items != nil {
		cp.Items = mergeSchemaNode(ex.Items, cp.Items)
	}

	return cp
}
