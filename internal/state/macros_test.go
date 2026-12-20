package state

import (
	"encoding/json"
	"testing"
)

func TestSubstituteMacros(t *testing.T) {
	raw := `{"人物":{"user":{"姓名":"{{user}}","导师":"{{CHAR}}","备注":"$1 {{USER}}"},"{{user}}_extra":{"hp":[100,"{{user}}的生命"]}},"list":[{"name":"{{user}}"}]}`
	v, err := ParseJSON([]byte(raw))
	if err != nil {
		t.Fatalf("ParseJSON: %v", err)
	}

	got := SubstituteMacros(v, "Ailelix", "赛琉弥斯")
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	chars := m["人物"].(map[string]any)
	userObj := chars["user"].(map[string]any)
	if userObj["姓名"] != "Ailelix" {
		t.Fatalf("expected Ailelix, got %v", userObj["姓名"])
	}
	if userObj["导师"] != "赛琉弥斯" {
		t.Fatalf("expected 赛琉弥斯, got %v", userObj["导师"])
	}
	if userObj["备注"] != "$1 Ailelix" {
		t.Fatalf("expected $1 Ailelix, got %v", userObj["备注"])
	}
	extra, ok := chars["Ailelix_extra"].(map[string]any)
	if !ok {
		t.Fatalf("expected Ailelix_extra key, got keys: %v", chars)
	}
	hp := extra["hp"].([]any)
	if hp[1] != "Ailelix的生命" {
		t.Fatalf("expected Ailelix的生命, got %v", hp[1])
	}

	// Schema substitution
	sc := Schema{
		Root: &Node{
			Type:     "object",
			Order:    []string{"{{user}}"},
			Required: []string{"{{user}}"},
			Properties: map[string]*Node{
				"{{user}}": {
					Type:        "string",
					Description: "{{user}}与{{char}}",
					Enum:        []any{"{{user}}", "other"},
				},
			},
		},
	}
	gotSc := SubstituteSchemaMacros(sc, "Ailelix", "赛琉弥斯")
	if gotSc.Root.Order[0] != "Ailelix" || gotSc.Root.Required[0] != "Ailelix" {
		t.Fatalf("schema order/required not substituted: %+v", gotSc.Root)
	}
	prop := gotSc.Root.Properties["Ailelix"]
	if prop == nil || prop.Description != "Ailelix与赛琉弥斯" || prop.Enum[0] != "Ailelix" {
		t.Fatalf("schema property not substituted: %+v", prop)
	}
}
