package prompt

import "testing"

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

		{name: "random_double_colon", input: "{{random::a::b}}", want: `<%- __random(["a","b"]) %>`},
		{name: "random_comma", input: "{{random:a,b}}", want: `<%- __random(["a","b"]) %>`},
		{name: "random_double_colon_comma", input: "{{random::a,b,c}}", want: `<%- __random(["a","b","c"]) %>`},
		{name: "random_quotes_backslash", input: `{{random::say "hi"::c\d}}`, want: `<%- __random(["say \"hi\"","c\\d"]) %>`},
		{name: "pick_twice_distinct_seeds", input: "{{pick::a::b}}|{{pick:x,y}}", want: `<%- __pick(["a","b"], "preset:42#0") %>|<%- __pick(["x","y"], "preset:42#1") %>`},
		{name: "roll_variants", input: "{{roll:1d6}}|{{roll::2d6+1}}|{{roll 1d999999}}", want: `<%- __roll("1d6") %>|<%- __roll("2d6+1") %>|<%- __roll("1d999999") %>`},
		{name: "last_macros", input: "{{lastMessage}}|{{lastUserMessage}}|{{lastCharMessage}}|{{lastMessageId}}|{{input}}", want: `<%- __last("message") %>|<%- __last("user") %>|<%- __last("char") %>|<%- __last("id") %>|<%- __last("input") %>`},
		{name: "now_macros", input: "{{time}}|{{date}}|{{weekday}}|{{isotime}}|{{isodate}}", want: `<%- __now("time") %>|<%- __now("date") %>|<%- __now("weekday") %>|<%- __now("isotime") %>|<%- __now("isodate") %>`},
		{name: "getv_scopes", input: "{{get_message_variable::stat_data.hp}}|{{get_chat_variable::a}}|{{get_character_variable:b}}|{{get_global_variable c}}", want: `<%- __getv("message", "stat_data.hp") %>|<%- __getv("chat", "a") %>|<%- __getv("character", "b") %>|<%- __getv("global", "c") %>`},
		{name: "fmtv_scopes", input: "{{format_message_variable::stat_data}}|{{format_chat_variable::a}}|{{format_character_variable::b}}|{{format_global_variable::c}}", want: `<%- __fmtv("message", "stat_data") %>|<%- __fmtv("chat", "a") %>|<%- __fmtv("character", "b") %>|<%- __fmtv("global", "c") %>`},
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
