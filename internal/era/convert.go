package era

import (
	"encoding/json"

	"github.com/ailelix/AgenTavern/internal/state"
)

// ConvertInitial strips $meta and $template keys from raw ERA data and produces
// clean OrderedValue data plus a state.Schema. All objects and arrays default to
// Extensible = true unless restricted by $meta.unInsertAble.
func ConvertInitial(raw *state.OrderedValue) (*state.OrderedValue, state.Schema) {
	if raw == nil {
		return state.NewObject(), state.Schema{Root: &state.Node{Type: "object", Extensible: true}}
	}
	clean, node := convertNode(raw, false)
	if node == nil {
		node = &state.Node{Type: "object", Extensible: true}
	}
	return clean, state.Schema{Root: node}
}

func convertNode(v *state.OrderedValue, ancestorNoInsertAll bool) (*state.OrderedValue, *state.Node) {
	if v == nil {
		return state.NewNull(), &state.Node{Type: "null"}
	}
	switch v.Kind {
	case state.KindNull:
		return state.NewNull(), &state.Node{Type: "null"}
	case state.KindBool:
		return state.NewBool(v.Bool), &state.Node{Type: "boolean"}
	case state.KindNumber:
		return state.NewNumber(v.Number), &state.Node{Type: "number"}
	case state.KindString:
		return state.NewString(v.Str), &state.Node{Type: "string"}
	case state.KindArray:
		out := state.NewArray()
		out.Array = make([]*state.OrderedValue, len(v.Array))
		var itemNode *state.Node
		for i, el := range v.Array {
			cel, en := convertNode(el, ancestorNoInsertAll)
			out.Array[i] = cel
			if itemNode == nil {
				itemNode = en
			}
		}
		return out, &state.Node{
			Type:       "array",
			Extensible: !ancestorNoInsertAll,
			Items:      itemNode,
		}
	case state.KindObject:
		out := state.NewObject()
		n := &state.Node{
			Type:       "object",
			Extensible: !ancestorNoInsertAll,
			Properties: make(map[string]*state.Node, len(v.Fields)),
			Order:      make([]string, 0, len(v.Fields)),
		}
		nextNoInsertAll := ancestorNoInsertAll
		if metaVal, ok := v.Get("$meta"); ok && metaVal.Kind == state.KindObject {
			if applyMetaToNode(n, metaVal, false) {
				nextNoInsertAll = true
			}
		}
		if tplVal, ok := v.Get("$template"); ok {
			if rawTpl, err := tplVal.MarshalJSON(); err == nil {
				n.Template = json.RawMessage(rawTpl)
			}
		}
		for _, f := range v.Fields {
			if f.Key == "$meta" || f.Key == "$template" {
				continue
			}
			cval, cnode := convertNode(f.Value, nextNoInsertAll)
			out.Set(f.Key, cval)
			n.Order = append(n.Order, f.Key)
			n.Properties[f.Key] = cnode
		}
		return out, n
	default:
		return state.NewNull(), &state.Node{Type: "any"}
	}
}

// applyMetaToNode applies $meta constraints onto n.
// When onlyIfUnset is true (used by <VariableInsert>), existing constraints are preserved.
// Returns true if unInsertAble == "all" was set.
func applyMetaToNode(n *state.Node, meta *state.OrderedValue, onlyIfUnset bool) bool {
	if n == nil || meta == nil || meta.Kind != state.KindObject {
		return false
	}
	noInsertAll := false
	if u, ok := meta.Get("updatable"); ok && u.Kind == state.KindBool {
		if !onlyIfUnset {
			n.Locked = !u.Bool
		} else if !n.Locked && !u.Bool {
			n.Locked = true
		}
	}
	if nec, ok := meta.Get("necessary"); ok && nec.Kind == state.KindString {
		switch nec.Str {
		case "self", "children", "all":
			if !onlyIfUnset || n.NoDelete == "" {
				n.NoDelete = nec.Str
			}
		}
	}
	if ui, ok := meta.Get("unInsertAble"); ok && ui.Kind == state.KindString {
		switch ui.Str {
		case "self":
			if !onlyIfUnset || n.Extensible {
				n.Extensible = false
			}
		case "all":
			if !onlyIfUnset || n.Extensible {
				n.Extensible = false
				setSubtreeExtensible(n, false)
				noInsertAll = true
			}
		}
	}
	return noInsertAll
}

func setSubtreeExtensible(n *state.Node, ext bool) {
	if n == nil {
		return
	}
	if n.Type == "object" || n.Type == "array" {
		n.Extensible = ext
	}
	for _, child := range n.Properties {
		setSubtreeExtensible(child, ext)
	}
	if n.Items != nil {
		setSubtreeExtensible(n.Items, ext)
	}
}

func ensureERAExtensibleDefaults(n *state.Node) {
	if n == nil {
		return
	}
	if (n.Type == "object" || n.Type == "array") && !n.Extensible {
		n.Extensible = true
	}
	for _, child := range n.Properties {
		ensureERAExtensibleDefaults(child)
	}
	if n.Items != nil {
		ensureERAExtensibleDefaults(n.Items)
	}
}
