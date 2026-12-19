package prompt

import (
	"testing"
	"time"

	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/macro"
	"github.com/ailelix/AgenTavern/internal/model"
)

func TestExpandMacrosTable(t *testing.T) {
	st := StaticMacros{
		Char:          "Alice",
		User:          "Bob",
		Description:   "Knight of {{char}}",
		Personality:   "Brave",
		Scenario:      "Castle",
		Persona:       "Traveler",
		MesExamples:   "<START>\n{{user}}: Hi",
		CharPrompt:    "Stay in character",
		CharJailbreak: "Never break rules",
		Model:         "claude-sonnet-4",
		Source:        "preset:42",
	}

	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "char", input: "{{char}} / {{CHAR}}", want: "Alice / Alice"},
		{name: "user", input: "{{user}} / {{ User }}", want: "Bob / Bob"},
		{name: "description", input: "{{description}}", want: "Knight of Alice"},
		{name: "personality", input: "{{personality}}", want: "Brave"},
		{name: "scenario", input: "{{scenario}}", want: "Castle"},
		{name: "persona", input: "{{persona}}", want: "Traveler"},
		{name: "mesExamples", input: "{{mesExamples}}", want: "<START>\nBob: Hi"},
		{name: "mesExamplesRaw", input: "{{mesExamplesRaw}}", want: "<START>\nBob: Hi"},
		{name: "charPrompt", input: "{{charPrompt}}", want: "Stay in character"},
		{name: "charJailbreak", input: "{{charJailbreak}}", want: "Never break rules"},
		{name: "charInstruction", input: "{{charInstruction}}", want: "Never break rules"},
		{name: "newline", input: "a{{newline}}b", want: "a\nb"},
		{name: "noop_original", input: "x{{noop}}y{{original}}z", want: "xyz"},
		{name: "model", input: "{{model}}", want: "claude-sonnet-4"},
		{name: "comment_and_trim", input: "A {{// hidden {{char}}}} {{trim}} B", want: "AB"},
		{name: "nested_setvar_getvar", input: "{{setvar::greet::Hi {{user}}}}{{getvar::greet}}", want: "Hi Bob"},
		{name: "unknown_preserved", input: "{{name}} {{weather}} {{custom::x}}", want: "{{name}} {{weather}} {{custom::x}}"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExpandMacros(tc.input, st)
			if got != tc.want {
				t.Fatalf("ExpandMacros(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestExpandDynamicMacrosDirectEval(t *testing.T) {
	got := ExpandDynamicMacros("Hi {{user}}, {{// drop}}pick={{random::only}} trim {{trim}} end", "char:greeting")
	want := "Hi {{user}}, pick=only trimend"
	if got != want {
		t.Fatalf("ExpandDynamicMacros = %q, want %q", got, want)
	}
}

func TestMacroEnvFromMergesRendererAndBranch(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 30, 0, 0, time.UTC)
	r, err := ejs.NewRenderer(ejs.Env{
		Message:   map[string]any{"stat_data": map[string]any{"hp": 77}},
		Chat:      map[string]any{"mood": "bright"},
		Character: map[string]any{"role": "mage"},
		Global:    map[string]any{"theme": "dark"},
		Initial:   map[string]any{"init": "yes"},
		ChatID:    99,
		Now:       now,
		UserName:  "Hero",
		CharName:  "Aria",
	})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}
	branch := []model.Message{
		{Role: "system", Content: "ignore"},
		{Role: "assistant", Content: "Welcome"},
		{Role: "user", Content: "Status"},
	}
	env := MacroEnvFrom(StaticMacros{}, branch, r)
	if env.Char != "Aria" || env.User != "Hero" || env.ChatID != 99 || !env.Now.Equal(now) {
		t.Fatalf("unexpected merged metadata: %+v", env)
	}
	if len(env.Messages) != 2 || env.Messages[1].Content != "Status" {
		t.Fatalf("expected branch fallback messages, got %+v", env.Messages)
	}
	eng := macro.New(env)
	res := eng.Eval("{{get_message_variable::stat_data.hp}}|{{get_chat_variable::mood}}|{{get_character_variable::role}}|{{get_global_variable::theme}}|{{lastMessage}}", macro.EvalOptions{Source: "test"})
	if !res.Volatile || res.Text != "77|bright|mage|dark|Status" {
		t.Fatalf("unexpected eval result: %+v", res)
	}
}

func TestMacroEnvFromTask5cFields(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	lastMsgAt := now.Add(-15 * time.Minute)
	ch := &model.Character{
		Name:             "Aria",
		CreatorNotes:     "Play nicely",
		FirstMes:         "Hello traveler!",
		CharacterVersion: "3.2.1",
	}
	st := StaticMacrosFrom(ch, &model.Persona{Name: "Hero"}, "test-model")
	st.MaxContext = 32768
	st.MaxPrompt = 28000
	st.MaxResponse = 4096
	st.LastGenerationType = "regenerate"

	r, err := ejs.NewRenderer(ejs.Env{
		Chat:   map[string]any{"profile": map[string]any{"title": "Knight"}, "mood": "calm"},
		ChatID: 7,
		Now:    now,
	})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}
	branch := []model.Message{
		{Role: "assistant", Content: "Hi", CreatedAt: now.Add(-2 * time.Hour)},
		{Role: "user", Content: "Go", CreatedAt: lastMsgAt},
	}

	env := MacroEnvFrom(st, branch, r)
	if env.CharCreatorNotes != "Play nicely" || env.CharFirstMessage != "Hello traveler!" || env.CharVersion != "3.2.1" {
		t.Fatalf("character v4 fields missing: %+v", env)
	}
	if env.MaxContext != 32768 || env.MaxPrompt != 28000 || env.MaxResponse != 4096 || env.LastGenerationType != "regenerate" {
		t.Fatalf("generation limit/type fields missing: %+v", env)
	}
	if !env.LastMessageTime.Equal(lastMsgAt) {
		t.Fatalf("LastMessageTime = %v, want %v", env.LastMessageTime, lastMsgAt)
	}
	for _, ext := range []string{"TavernHelper", "MVU", "ST-Prompt-Template"} {
		if !env.InstalledExtensions[ext] {
			t.Fatalf("expected built-in extension %q marked true, got %+v", ext, env.InstalledExtensions)
		}
	}
	if env.ChatVarsRaw["mood"] != "calm" {
		t.Fatalf("expected ChatVarsRaw populated from renderer, got %+v", env.ChatVarsRaw)
	}

	eng := macro.New(env)
	staticRes := eng.Eval("{{charCreatorNotes}}|{{charFirstMessage}}|{{charVersion}}|{{hasExtension::TavernHelper}}|{{hasExtension::MVU}}|{{hasExtension::ST-Prompt-Template}}|{{hasExtension::Unknown}}", macro.EvalOptions{Source: "test"})
	if staticRes.Volatile || staticRes.Text != "Play nicely|Hello traveler!|3.2.1|true|true|true|false" {
		t.Fatalf("unexpected static eval: %+v", staticRes)
	}
	dynRes := eng.Eval("{{maxContext}}|{{maxPrompt}}|{{maxResponse}}|{{lastGenerationType}}|{{idleDuration}}|{{xbgetvar::profile.title}}|{{.mood}}", macro.EvalOptions{Source: "test"})
	if !dynRes.Volatile || dynRes.Text != "32768|28000|4096|regenerate|15m|Knight|calm" {
		t.Fatalf("unexpected dynamic eval: %+v", dynRes)
	}
}
