// Package state defines structured story state schemas, MVU conversion, and patch operations.
package state

import "encoding/json"

// Node describes a single value in the state tree schema.
type Node struct {
	Type        string           `json:"type"`                  // object | array | string | number | boolean | null | any
	Described   bool             `json:"described,omitempty"`   // true when stored as a [value, description] tuple
	Description string           `json:"description,omitempty"` // tuple description or rule note
	Rule        string           `json:"rule,omitempty"`        // update rule text extracted from lorebook
	Extensible  bool             `json:"extensible,omitempty"`  // whether keys/elements can be added or removed
	Locked      bool             `json:"locked,omitempty"`      // ERA $meta.updatable: false — node and descendants cannot be modified
	NoDelete    string           `json:"no_delete,omitempty"`   // ERA $meta.necessary: "self" | "children" | "all"
	Required    []string         `json:"required,omitempty"`
	Template    json.RawMessage  `json:"template,omitempty"` // MVU $meta.template preserved verbatim
	Properties  map[string]*Node `json:"properties,omitempty"`
	Order       []string         `json:"order,omitempty"` // original object key order
	Items       *Node            `json:"items,omitempty"` // element schema for arrays
	Min         *float64         `json:"min,omitempty"`
	Max         *float64         `json:"max,omitempty"`
	Enum        []any            `json:"enum,omitempty"`
}

// Schema holds the root node of a state tree schema.
type Schema struct {
	Root *Node `json:"root"`
}

// PatchOp represents an atomic mutation against the state tree.
type PatchOp struct {
	Op    string          `json:"op"` // set | add | assign | remove
	Path  string          `json:"path"`
	Key   json.RawMessage `json:"key,omitempty"`
	Value json.RawMessage `json:"value,omitempty"`
}

// Clone returns a deep copy of Schema.
func (s Schema) Clone() Schema {
	if s.Root == nil {
		return Schema{}
	}
	return Schema{Root: s.Root.Clone()}
}

// Clone returns a deep copy of Node.
func (n *Node) Clone() *Node {
	if n == nil {
		return nil
	}
	cp := *n
	if n.Required != nil {
		cp.Required = append([]string(nil), n.Required...)
	}
	if n.Order != nil {
		cp.Order = append([]string(nil), n.Order...)
	}
	if n.Template != nil {
		cp.Template = append(json.RawMessage(nil), n.Template...)
	}
	if n.Properties != nil {
		cp.Properties = make(map[string]*Node, len(n.Properties))
		for k, v := range n.Properties {
			cp.Properties[k] = v.Clone()
		}
	}
	if n.Items != nil {
		cp.Items = n.Items.Clone()
	}
	if n.Min != nil {
		v := *n.Min
		cp.Min = &v
	}
	if n.Max != nil {
		v := *n.Max
		cp.Max = &v
	}
	if n.Enum != nil {
		cp.Enum = append([]any(nil), n.Enum...)
	}
	return &cp
}
