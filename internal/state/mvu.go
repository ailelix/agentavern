package state

import (
	"encoding/json"
	"errors"
	"fmt"
)

const arrayExtensibleMarker = "$__META_EXTENSIBLE__$"

// FromMVU converts an ordered MVU [InitVar] value into cleaned data (without $meta or
// $__META_EXTENSIBLE__$) and its inferred state Schema.
func FromMVU(data *OrderedValue) (clean *OrderedValue, schema Schema, err error) {
	if data == nil {
		return nil, Schema{}, errors.New("nil MVU data")
	}
	cleanVal, rootNode, err := convertMVU(data, false, false)
	if err != nil {
		return nil, Schema{}, err
	}
	return cleanVal, Schema{Root: rootNode}, nil
}

// Infer derives a type-only Schema from ordinary (non-MVU) data without tuple detection.
func Infer(data *OrderedValue) Schema {
	if data == nil {
		return Schema{Root: &Node{Type: "object"}}
	}
	return Schema{Root: inferPlain(data)}
}

func inferPlain(v *OrderedValue) *Node {
	if v == nil {
		return &Node{Type: "null"}
	}
	switch v.Kind {
	case KindNull:
		return &Node{Type: "null"}
	case KindBool:
		return &Node{Type: "boolean"}
	case KindNumber:
		return &Node{Type: "number"}
	case KindString:
		return &Node{Type: "string"}
	case KindArray:
		n := &Node{Type: "array"}
		if len(v.Array) > 0 {
			n.Items = inferPlain(v.Array[0])
		}
		return n
	case KindObject:
		n := &Node{
			Type:       "object",
			Properties: make(map[string]*Node, len(v.Fields)),
			Order:      make([]string, 0, len(v.Fields)),
		}
		for _, f := range v.Fields {
			n.Order = append(n.Order, f.Key)
			n.Properties[f.Key] = inferPlain(f.Value)
		}
		return n
	default:
		return &Node{Type: "any"}
	}
}

// MergeInferred merges newly discovered paths from val into existing without clobbering
// existing descriptions, rules, min/max/enum constraints, or Extensible flags.
func MergeInferred(existing Schema, val *OrderedValue) Schema {
	if val == nil {
		return existing
	}
	inferred := inferPlain(val)
	return Schema{Root: mergeNode(existing.Root, inferred)}
}

// MergeSchemas returns the union of two schemas: paths only in extra are added, and
// existing keeps its metadata wherever both define a path. Inputs are not modified.
func MergeSchemas(existing, extra Schema) Schema {
	existing, extra = existing.Clone(), extra.Clone()
	return Schema{Root: mergeNode(existing.Root, extra.Root)}
}

func mergeNode(dst, src *Node) *Node {
	if src == nil {
		return dst
	}
	if dst == nil {
		return src
	}
	if dst.Type == "" {
		dst.Type = src.Type
	}
	if !dst.Locked && src.Locked {
		dst.Locked = true
	}
	if dst.NoDelete == "" && src.NoDelete != "" {
		dst.NoDelete = src.NoDelete
	}
	if dst.Type == "object" && src.Type == "object" {
		if dst.Properties == nil {
			dst.Properties = make(map[string]*Node, len(src.Properties))
		}
		seen := make(map[string]bool, len(dst.Order))
		for _, k := range dst.Order {
			seen[k] = true
		}
		for _, k := range src.Order {
			childSrc := src.Properties[k]
			if existingChild, ok := dst.Properties[k]; ok {
				dst.Properties[k] = mergeNode(existingChild, childSrc)
			} else {
				dst.Properties[k] = childSrc
				if !seen[k] {
					dst.Order = append(dst.Order, k)
					seen[k] = true
				}
			}
		}
	}
	if dst.Type == "array" && src.Type == "array" && src.Items != nil {
		dst.Items = mergeNode(dst.Items, src.Items)
	}
	return dst
}

func convertMVU(v *OrderedValue, inheritedRecursiveExt bool, parentExplicitExt bool) (*OrderedValue, *Node, error) {
	if v == nil {
		return NewNull(), &Node{Type: "null"}, nil
	}
	switch v.Kind {
	case KindNull:
		return NewNull(), &Node{Type: "null"}, nil
	case KindBool:
		return NewBool(v.Bool), &Node{Type: "boolean"}, nil
	case KindNumber:
		return NewNumber(v.Number), &Node{Type: "number"}, nil
	case KindString:
		return NewString(v.Str), &Node{Type: "string"}, nil
	case KindArray:
		if isMVUTuple(v, parentExplicitExt) {
			cleanInner, innerNode, err := convertMVU(v.Array[0], inheritedRecursiveExt, parentExplicitExt)
			if err != nil {
				return nil, nil, err
			}
			innerNode.Described = true
			innerNode.Description = v.Array[1].Str
			return NewArray(cleanInner, NewString(v.Array[1].Str)), innerNode, nil
		}

		var hasMarker bool
		cleaned := make([]*OrderedValue, 0, len(v.Array))
		var firstNode *Node
		for _, el := range v.Array {
			if el.Kind == KindString && el.Str == arrayExtensibleMarker {
				hasMarker = true
				continue
			}
			cleanEl, elNode, err := convertMVU(el, inheritedRecursiveExt, false)
			if err != nil {
				return nil, nil, err
			}
			if firstNode == nil {
				firstNode = elNode
			}
			cleaned = append(cleaned, cleanEl)
		}
		n := &Node{
			Type:       "array",
			Extensible: hasMarker || inheritedRecursiveExt,
			Items:      firstNode,
		}
		return NewArray(cleaned...), n, nil

	case KindObject:
		metaVal, hasMeta := v.Get("$meta")
		hasExplicitExt := false
		explicitExt := false
		hasExplicitRec := false
		explicitRec := false
		var required []string
		var template json.RawMessage

		if hasMeta && metaVal.Kind == KindObject {
			if extV, ok := metaVal.Get("extensible"); ok && extV.Kind == KindBool {
				hasExplicitExt = true
				explicitExt = extV.Bool
			}
			if recV, ok := metaVal.Get("recursiveExtensible"); ok && recV.Kind == KindBool {
				hasExplicitRec = true
				explicitRec = recV.Bool
			}
			if reqV, ok := metaVal.Get("required"); ok && reqV.Kind == KindArray {
				for _, item := range reqV.Array {
					if item.Kind == KindString {
						required = append(required, item.Str)
					}
				}
			}
			if tplV, ok := metaVal.Get("template"); ok {
				raw, err := tplV.MarshalJSON()
				if err != nil {
					return nil, nil, fmt.Errorf("marshal $meta.template: %w", err)
				}
				template = raw
			}
		}

		nodeExt := false
		if hasExplicitExt {
			nodeExt = explicitExt
		} else if inheritedRecursiveExt || (hasExplicitRec && explicitRec) {
			nodeExt = true
		}

		nextInherited := inheritedRecursiveExt
		if hasExplicitExt && !explicitExt {
			nextInherited = false
		}
		if hasExplicitRec {
			nextInherited = explicitRec
		}

		objExplicitExt := hasExplicitExt && explicitExt

		cleanObj := NewObject()
		n := &Node{
			Type:       "object",
			Extensible: nodeExt,
			Required:   required,
			Template:   template,
			Properties: make(map[string]*Node, len(v.Fields)),
			Order:      make([]string, 0, len(v.Fields)),
		}

		for _, f := range v.Fields {
			if f.Key == "$meta" {
				continue
			}
			cleanChild, childNode, err := convertMVU(f.Value, nextInherited, objExplicitExt)
			if err != nil {
				return nil, nil, err
			}
			cleanObj.Set(f.Key, cleanChild)
			n.Order = append(n.Order, f.Key)
			n.Properties[f.Key] = childNode
		}
		return cleanObj, n, nil

	default:
		return nil, nil, fmt.Errorf("unknown OrderedValue kind %d", v.Kind)
	}
}

func isMVUTuple(arr *OrderedValue, parentExplicitExt bool) bool {
	if arr == nil || arr.Kind != KindArray || len(arr.Array) != 2 {
		return false
	}
	second := arr.Array[1]
	if second == nil || second.Kind != KindString || second.Str == arrayExtensibleMarker {
		return false
	}
	first := arr.Array[0]
	if first == nil {
		return true
	}
	if first.Kind == KindString {
		if first.Str == arrayExtensibleMarker {
			return false
		}
		return !parentExplicitExt
	}
	return true
}
