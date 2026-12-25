package prompt

import (
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
)

func intPtr(v int) *int { return &v }

func TestRegexApplyTable(t *testing.T) {
	macros := Macros{Char: "Alice", User: "Bob"}

	cases := []struct {
		name   string
		script model.RegexScript
		input  string
		want   string
	}{
		{
			name: "with_g_flag",
			script: model.RegexScript{
				Name:          "global",
				FindRegex:     `/foo/g`,
				ReplaceString: "bar",
			},
			input: "foo one foo two",
			want:  "bar one bar two",
		},
		{
			name: "without_g_flag",
			script: model.RegexScript{
				Name:          "single",
				FindRegex:     `/foo/`,
				ReplaceString: "bar",
			},
			input: "foo one foo two",
			want:  "bar one foo two",
		},
		{
			name: "capture_and_match_and_macros",
			script: model.RegexScript{
				Name:          "capture",
				FindRegex:     `/<say>(.*?)<\/say>/g`,
				ReplaceString: `{{char}}->[{{match}}|$1|$$|{{user}}]`,
			},
			input: "<say>hello</say>",
			want:  "Alice->[<say>hello</say>|hello|$$|Bob]",
		},
		{
			name: "double_dollar_before_group",
			script: model.RegexScript{
				Name:          "price",
				FindRegex:     `/<p>(\d+)<\/p>/g`,
				ReplaceString: `$$1`,
			},
			input: "<p>5</p>",
			want:  "$5",
		},
		{
			// SillyTavern only expands $n, $<name> and {{match}}.
			name: "named_group_and_literal_ampersand",
			script: model.RegexScript{
				Name:          "named",
				FindRegex:     `/(?<word>[a-z]+)/`,
				ReplaceString: `$<word>:$&`,
			},
			input: "test",
			want:  "test:$&",
		},
		{
			name: "lookbehind",
			script: model.RegexScript{
				Name:          "lookbehind",
				FindRegex:     `/(?<=Status:\s*)\w+/g`,
				ReplaceString: "OK",
			},
			input: "Status: PENDING; Other: PENDING",
			want:  "Status: OK; Other: PENDING",
		},
		{
			name: "s_flag_singleline",
			script: model.RegexScript{
				Name:          "dotall",
				FindRegex:     `/<think>.*?<\/think>/gs`,
				ReplaceString: "",
			},
			input: "before<think>line1\nline2</think>after",
			want:  "beforeafter",
		},
		{
			name: "trim_strings",
			script: model.RegexScript{
				Name:          "trim",
				FindRegex:     `/\[(.*?)\]/g`,
				ReplaceString: `($1|{{match}})`,
				TrimStrings:   []string{"NOISE_", "_END"},
			},
			input: "[NOISE_hello_END]",
			want:  "(hello|[hello])",
		},
		{
			name: "substitute_regex_escaped",
			script: model.RegexScript{
				Name:            "sub_escaped",
				FindRegex:       `/{{char}} says/`,
				ReplaceString:   `She says`,
				SubstituteRegex: 2,
			},
			input: "Alice says hi",
			want:  "She says hi",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, ok := CompileRegex(tc.script)
			if !ok {
				t.Fatalf("CompileRegex unexpectedly failed")
			}
			got := r.Apply(tc.input, macros)
			if got != tc.want {
				t.Fatalf("Apply() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRegexSelectOrderMaxDepthAndSkipInvalid(t *testing.T) {
	all := []model.RegexScript{
		{
			Name:          "invalid_skipped",
			Scope:         "global",
			FindRegex:     `/[unclosed/`,
			ReplaceString: "x",
			Placement:     []int{1},
			PromptOnly:    true,
		},
		{
			Name:          "char_rule",
			Scope:         "character",
			Order:         1,
			FindRegex:     `/b/g`,
			ReplaceString: "B",
			Placement:     []int{1},
			PromptOnly:    true,
		},
		{
			Name:          "global_rule",
			Scope:         "global",
			Order:         2,
			FindRegex:     `/a/g`,
			ReplaceString: "A",
			Placement:     []int{1},
			PromptOnly:    true,
		},
		{
			Name:          "prompt_maxdepth_skipped",
			Scope:         "global",
			Order:         1,
			FindRegex:     `/a/g`,
			ReplaceString: "M",
			Placement:     []int{1},
			PromptOnly:    true,
			MaxDepth:      intPtr(1),
		},
		{
			Name:          "preset_rule",
			Scope:         "preset",
			Order:         0,
			FindRegex:     `/A/g`,
			ReplaceString: "X",
			Placement:     []int{1},
			PromptOnly:    true,
		},
		{
			Name:          "disabled_ignored",
			Scope:         "global",
			Disabled:      true,
			FindRegex:     `/X/g`,
			ReplaceString: "Z",
			Placement:     []int{1},
			PromptOnly:    true,
		},
		{
			Name:          "storage_side_ignored_on_prompt",
			Scope:         "global",
			FindRegex:     `/b/g`,
			ReplaceString: "S",
			Placement:     []int{1},
			PromptOnly:    false,
			DisplayOnly:   false,
		},
	}

	promptRules := Select(all, 1, true)
	if len(promptRules) != 3 {
		t.Fatalf("expected 3 compiled prompt-side rules, got %d", len(promptRules))
	}
	if promptRules[0].Name != "global_rule" || promptRules[1].Name != "preset_rule" || promptRules[2].Name != "char_rule" {
		t.Fatalf("unexpected rule order: %v, %v, %v", promptRules[0].Name, promptRules[1].Name, promptRules[2].Name)
	}

	// prompt_maxdepth_skipped must be excluded on promptSide to preserve ADR-0003.
	if got := ApplyScripts(promptRules, "ab", 0, Macros{}); got != "XB" {
		t.Fatalf("depth 0: got %q, want XB", got)
	}
	if got := ApplyScripts(promptRules, "ab", 1, Macros{}); got != "XB" {
		t.Fatalf("depth 1: got %q, want XB", got)
	}
	if got := ApplyScripts(promptRules, "ab", 2, Macros{}); got != "XB" {
		t.Fatalf("depth 2: got %q, want XB", got)
	}

	storageRules := Select(all, 1, false)
	if len(storageRules) != 1 || storageRules[0].Name != "storage_side_ignored_on_prompt" {
		t.Fatalf("unexpected storage-side rules: %+v", storageRules)
	}
}

func TestRegexAppliesAtMinAndMaxDepth(t *testing.T) {
	r, ok := CompileRegex(model.RegexScript{
		Name:          "window",
		FindRegex:     `/foo/g`,
		ReplaceString: "bar",
		MinDepth:      intPtr(1),
		MaxDepth:      intPtr(2),
	})
	if !ok {
		t.Fatalf("CompileRegex failed")
	}
	if r.AppliesAtDepth(0) {
		t.Fatalf("expected depth 0 to be skipped when MinDepth=1")
	}
	if !r.AppliesAtDepth(1) || !r.AppliesAtDepth(2) {
		t.Fatalf("expected depths 1 and 2 to match MinDepth=1, MaxDepth=2")
	}
	if r.AppliesAtDepth(3) {
		t.Fatalf("expected depth 3 to be skipped when MaxDepth=2")
	}
}

func TestRegexSelectPlacementsAndADR0003MinDepth(t *testing.T) {
	supportedPlacements := []int{
		PlacementMDDisplay,
		PlacementUserInput,
		PlacementAIOutput,
		PlacementSlashCommand,
		PlacementWorldInfo,
		PlacementReasoning,
	}
	all := []model.RegexScript{
		{
			Name:          "all_supported",
			Scope:         "global",
			FindRegex:     `/x/g`,
			ReplaceString: "X",
			Placement:     supportedPlacements,
			PromptOnly:    true,
		},
		{
			Name:          "prompt_mindepth_dropped",
			Scope:         "global",
			FindRegex:     `/y/g`,
			ReplaceString: "Y",
			Placement:     supportedPlacements,
			PromptOnly:    true,
			MinDepth:      intPtr(1),
		},
		{
			Name:          "prompt_maxdepth_zero_dropped",
			Scope:         "global",
			FindRegex:     `/w/g`,
			ReplaceString: "W",
			Placement:     supportedPlacements,
			PromptOnly:    true,
			MaxDepth:      intPtr(0),
		},
		{
			Name:          "prompt_maxdepth_pos_dropped",
			Scope:         "global",
			FindRegex:     `/v/g`,
			ReplaceString: "V",
			Placement:     supportedPlacements,
			PromptOnly:    true,
			MaxDepth:      intPtr(3),
		},
		{
			Name:          "nonprompt_maxdepth_kept",
			Scope:         "global",
			FindRegex:     `/m/g`,
			ReplaceString: "M",
			Placement:     supportedPlacements,
			PromptOnly:    false,
			DisplayOnly:   false,
			MaxDepth:      intPtr(2),
		},
		{
			Name:          "unsupported_placement",
			Scope:         "global",
			FindRegex:     `/z/g`,
			ReplaceString: "Z",
			Placement:     []int{4, 99, -1},
			PromptOnly:    true,
		},
	}

	for _, p := range supportedPlacements {
		rules := Select(all, p, true)
		if len(rules) != 1 || rules[0].Name != "all_supported" {
			t.Fatalf("placement %d: got %+v, want [all_supported]", p, rules)
		}
		nonPrompt := Select(all, p, false)
		if len(nonPrompt) != 1 || nonPrompt[0].Name != "nonprompt_maxdepth_kept" {
			t.Fatalf("placement %d non-prompt: got %+v, want [nonprompt_maxdepth_kept]", p, nonPrompt)
		}
		if got := ApplyScripts(nonPrompt, "m", 2, Macros{}); got != "M" {
			t.Fatalf("placement %d non-prompt depth 2: got %q, want M", p, got)
		}
		if got := ApplyScripts(nonPrompt, "m", 3, Macros{}); got != "m" {
			t.Fatalf("placement %d non-prompt depth 3: got %q, want m", p, got)
		}
	}
	for _, p := range []int{-1, 4, 7, 99} {
		if rules := Select(all, p, true); len(rules) != 0 {
			t.Fatalf("unsupported placement %d should return empty, got %+v", p, rules)
		}
	}
}
