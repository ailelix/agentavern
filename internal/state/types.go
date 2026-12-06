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
	Required    []string         `json:"required,omitempty"`
	Template    json.RawMessage  `json:"template,omitempty"` // MVU $meta.template preserved verbatim
	Properties  map[string]*Node `json:"properties,omitempty"`
	Order       []string         `json:"order,omitempty"` // original object key order
	Items       *Node            `json:"items,omitempty"` // element schema for arrays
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
