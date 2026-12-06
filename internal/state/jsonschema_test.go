package state

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFromJSONSchema(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		wantErr   bool
		checkFunc func(t *testing.T, sc Schema)
	}{
		{
			name: "object with bounds, enum, required, additionalProperties",
			raw: `{
				"type": "object",
				"properties": {
					"hp": { "type": "number", "minimum": 0, "maximum": 100 },
					"mood": { "type": "string", "enum": ["calm", "angry", "happy"] },
					"tags": { "type": "array", "items": { "type": "string" } }
				},
				"required": ["hp", "mood"],
				"additionalProperties": false
			}`,
			checkFunc: func(t *testing.T, sc Schema) {
				if sc.Root == nil || sc.Root.Type != "object" {
					t.Fatalf("expected object root, got %#v", sc.Root)
				}
				if sc.Root.Extensible {
					t.Fatalf("expected Extensible=false")
				}
				if len(sc.Root.Order) != 3 || sc.Root.Order[0] != "hp" {
					t.Fatalf("unexpected order: %v", sc.Root.Order)
				}
				hp := sc.Root.Properties["hp"]
				if hp == nil || hp.Min == nil || *hp.Min != 0 || hp.Max == nil || *hp.Max != 100 {
					t.Fatalf("unexpected hp bounds: %#v", hp)
				}
				mood := sc.Root.Properties["mood"]
				if mood == nil || len(mood.Enum) != 3 || mood.Enum[1] != "angry" {
					t.Fatalf("unexpected mood enum: %#v", mood)
				}
				tags := sc.Root.Properties["tags"]
				if tags == nil || tags.Type != "array" || !tags.Extensible || tags.Items == nil || tags.Items.Type != "string" {
					t.Fatalf("unexpected tags array: %#v", tags)
				}
			},
		},
		{
			name:    "invalid root fails",
			raw:     `[1, 2]`,
			wantErr: true,
		},
		{
			name: "nullable union and literal union",
			raw: `{
				"type": "object",
				"properties": {
					"rank": { "anyOf": [{"const": "S"}, {"const": "A"}] },
					"note": { "anyOf": [{"type": "string"}, {"type": "null"}] }
				}
			}`,
			checkFunc: func(t *testing.T, sc Schema) {
				rank := sc.Root.Properties["rank"]
				if rank == nil || rank.Type != "string" || len(rank.Enum) != 2 {
					t.Fatalf("unexpected rank enum: %#v", rank)
				}
				note := sc.Root.Properties["note"]
				if note == nil || note.Type != "string" {
					t.Fatalf("unexpected nullable note type: %#v", note)
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sc, err := FromJSONSchema(json.RawMessage(tc.raw))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			tc.checkFunc(t, sc)
		})
	}
}

func TestMergeSchemaPreservingMeta(t *testing.T) {
	existing := Schema{
		Root: &Node{
			Type:  "object",
			Order: []string{"hp", "status"},
			Properties: map[string]*Node{
				"hp":     {Type: "number", Described: true, Description: "当前生命", Rule: "0~100"},
				"status": {Type: "string", Description: "状态"},
			},
		},
	}
	exact, err := FromJSONSchema(json.RawMessage(`{
		"type": "object",
		"properties": {
			"status": { "type": "string", "enum": ["normal", "injured"] },
			"hp": { "type": "number", "minimum": 0, "maximum": 100 }
		},
		"additionalProperties": false
	}`))
	if err != nil {
		t.Fatalf("FromJSONSchema error: %v", err)
	}

	merged := MergeSchemaPreservingMeta(existing, exact)
	hp := merged.Root.Properties["hp"]
	if !hp.Described || hp.Rule != "0~100" || hp.Description != "当前生命" {
		t.Fatalf("expected metadata preserved on hp: %#v", hp)
	}
	if hp.Min == nil || *hp.Min != 0 || hp.Max == nil || *hp.Max != 100 {
		t.Fatalf("expected bounds on hp: %#v", hp)
	}
	if merged.Root.Order[0] != "hp" {
		t.Fatalf("expected existing key order preserved, got %v", merged.Root.Order)
	}
}

func TestApplyMinMaxEnumConstraints(t *testing.T) {
	minVal := 0.0
	maxVal := 100.0
	sc := Schema{
		Root: &Node{
			Type: "object",
			Properties: map[string]*Node{
				"hp":   {Type: "number", Min: &minVal, Max: &maxVal, Described: true},
				"mood": {Type: "string", Enum: []any{"calm", "happy"}},
			},
		},
	}
	data, err := ParseJSON([]byte(`{"hp":[50,"HP"],"mood":"calm"}`))
	if err != nil {
		t.Fatalf("ParseJSON error: %v", err)
	}

	ops := []PatchOp{
		{Op: "set", Path: "hp", Value: json.RawMessage(`150`)},
		{Op: "add", Path: "hp", Value: json.RawMessage(`-200`)},
		{Op: "set", Path: "mood", Value: json.RawMessage(`"invalid"`)},
	}

	nextData, _, results := Apply(data, sc, ops)
	if !results[0].OK || !strings.Contains(results[0].Message, "截断") {
		t.Fatalf("expected set clamp OK+note, got %#v", results[0])
	}
	if !results[1].OK || !strings.Contains(results[1].Message, "截断") {
		t.Fatalf("expected add clamp OK+note, got %#v", results[1])
	}
	if results[2].OK {
		t.Fatalf("expected enum rejection, got OK: %#v", results[2])
	}

	hpVal, _, err := GetAt(nextData, sc, "hp")
	if err != nil || hpVal.Number != "0" {
		t.Fatalf("expected hp clamped to 0, got %#v (err=%v)", hpVal, err)
	}
	moodVal, _, err := GetAt(nextData, sc, "mood")
	if err != nil || moodVal.Str != "calm" {
		t.Fatalf("expected mood unchanged as calm, got %#v (err=%v)", moodVal, err)
	}
}
