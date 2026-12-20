package state

import (
	"regexp"
	"strings"
)

var (
	reUserMacro = regexp.MustCompile(`(?i)\{\{user\}\}`)
	reCharMacro = regexp.MustCompile(`(?i)\{\{char\}\}`)
)

func replaceMacrosInString(s, userName, charName string) string {
	if s == "" || !strings.Contains(s, "{{") {
		return s
	}
	out := s
	if userName != "" {
		out = reUserMacro.ReplaceAllStringFunc(out, func(string) string { return userName })
	}
	if charName != "" {
		out = reCharMacro.ReplaceAllStringFunc(out, func(string) string { return charName })
	}
	return out
}

// SubstituteMacros returns a deep copy of v with {{user}} and {{char}} replaced
// across all string values and object keys.
func SubstituteMacros(v *OrderedValue, userName, charName string) *OrderedValue {
	if v == nil {
		return nil
	}
	if userName == "" && charName == "" {
		return v.Clone()
	}
	switch v.Kind {
	case KindString:
		return &OrderedValue{
			Kind: KindString,
			Str:  replaceMacrosInString(v.Str, userName, charName),
		}
	case KindArray:
		out := &OrderedValue{
			Kind:  KindArray,
			Array: make([]*OrderedValue, len(v.Array)),
		}
		for i, item := range v.Array {
			out.Array[i] = SubstituteMacros(item, userName, charName)
		}
		return out
	case KindObject:
		out := &OrderedValue{
			Kind:   KindObject,
			Fields: make([]OrderedField, 0, len(v.Fields)),
		}
		for _, f := range v.Fields {
			out.Set(
				replaceMacrosInString(f.Key, userName, charName),
				SubstituteMacros(f.Value, userName, charName),
			)
		}
		return out
	default:
		return v.Clone()
	}
}

// SubstituteSchemaMacros returns a deep copy of sc with {{user}} and {{char}}
// replaced across property keys, order/required lists, descriptions, rules, and string enums.
func SubstituteSchemaMacros(sc Schema, userName, charName string) Schema {
	if sc.Root == nil {
		return Schema{}
	}
	if userName == "" && charName == "" {
		return sc.Clone()
	}
	return Schema{Root: substituteNodeMacros(sc.Root, userName, charName)}
}

func substituteNodeMacros(n *Node, userName, charName string) *Node {
	if n == nil {
		return nil
	}
	cp := n.Clone()
	cp.Description = replaceMacrosInString(cp.Description, userName, charName)
	cp.Rule = replaceMacrosInString(cp.Rule, userName, charName)
	for i, req := range cp.Required {
		cp.Required[i] = replaceMacrosInString(req, userName, charName)
	}
	for i, key := range cp.Order {
		cp.Order[i] = replaceMacrosInString(key, userName, charName)
	}
	for i, ev := range cp.Enum {
		if s, ok := ev.(string); ok {
			cp.Enum[i] = replaceMacrosInString(s, userName, charName)
		}
	}
	if cp.Properties != nil {
		nextProps := make(map[string]*Node, len(cp.Properties))
		for k, child := range cp.Properties {
			nextProps[replaceMacrosInString(k, userName, charName)] = substituteNodeMacros(child, userName, charName)
		}
		cp.Properties = nextProps
	}
	if cp.Items != nil {
		cp.Items = substituteNodeMacros(cp.Items, userName, charName)
	}
	return cp
}
