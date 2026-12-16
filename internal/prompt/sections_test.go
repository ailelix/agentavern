package prompt_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/tokens"
)

func TestBuildSections(t *testing.T) {
	toolEvents, err := json.Marshal(llm.ToolEvents{
		Steps: []llm.ToolStep{{
			Calls: []llm.ToolCall{{
				ID:    "call_lore_1",
				Name:  "lore_read",
				Input: json.RawMessage(`{"title":"Tavern"}`),
			}},
			Results: []llm.ToolResult{{
				CallID: "call_lore_1",
				Name:   "lore_read",
				Output: "The tavern sits at the crossroads.",
			}},
		}},
	})
	if err != nil {
		t.Fatalf("marshal tool events: %v", err)
	}

	built, err := prompt.Build(prompt.Input{
		Character: &model.Character{
			Name:        "Alice",
			Description: "A girl.",
		},
		Preset: []model.PresetEntry{
			{
				ID:      1,
				Name:    "Rules",
				Zone:    "before",
				Order:   1,
				Enabled: true,
				Content: "Follow the rules.",
			},
			{
				ID:         2,
				Zone:       "before",
				Order:      2,
				Enabled:    true,
				Marker:     true,
				Identifier: "charDescription",
			},
			{
				ID:         3,
				Zone:       "before",
				Order:      3,
				Enabled:    true,
				Marker:     true,
				Identifier: "worldInfoBefore",
			},
		},
		Lore: []model.LoreEntry{
			{
				ID:       10,
				Title:    "World",
				Zone:     "prefix",
				Position: 0,
				Order:    1,
				Enabled:  true,
				Constant: true,
				Content:  "Magic exists.",
			},
		},
		Memory: &model.MemoryVersion{
			Abstract: "They met at dawn.",
		},
		StateView: "hp=3",
		Branch: []model.Message{
			{
				ID:         1,
				Role:       "assistant",
				Content:    "Welcome traveler.",
				ToolEvents: model.LongText(toolEvents),
			},
			{
				ID:      2,
				Role:    "user",
				Content: "Tell me more.",
			},
		},
	})
	if err != nil {
		t.Fatalf("prompt.Build: %v", err)
	}

	sec := built.Sections
	if sec["system"] <= 0 {
		t.Errorf("system = %d, want > 0", sec["system"])
	}
	if sec["character"] <= 0 {
		t.Errorf("character = %d, want > 0", sec["character"])
	}
	if sec["lore"] <= 0 {
		t.Errorf("lore = %d, want > 0", sec["lore"])
	}
	if sec["memory"] <= 0 {
		t.Errorf("memory = %d, want > 0", sec["memory"])
	}
	if sec["history"] <= 0 {
		t.Errorf("history = %d, want > 0", sec["history"])
	}
	if sec["state"] != tokens.Estimate("hp=3") {
		t.Errorf("state = %d, want %d", sec["state"], tokens.Estimate("hp=3"))
	}
	if sec["tools"] != 0 {
		t.Errorf("tools = %d, want 0", sec["tools"])
	}
	for k := range sec {
		if !slices.Contains(prompt.SectionKeys, k) {
			t.Errorf("unexpected section key %q", k)
		}
	}
}
