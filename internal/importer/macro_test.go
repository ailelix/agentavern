package importer

import (
	"slices"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/importer/st"
)

func TestFoldPresetAndMacros(t *testing.T) {
	cases := []struct {
		name            string
		entries         []st.PresetEntry
		wantContents    []string
		wantHasEJS      []bool
		wantUnsupported []string
	}{
		{
			name: "multiline_setvar_and_colon_value",
			entries: []st.PresetEntry{
				{Name: "vars", Enabled: true, Content: "{{setvar::rule::line1\na::b}}{{getvar::rule}}"},
			},
			wantContents: []string{"line1\na::b"},
			wantHasEJS:   []bool{false},
		},
		{
			name: "set_then_get_across_entries",
			entries: []st.PresetEntry{
				{Name: "setter", Enabled: true, Content: "{{setvar::tone::warm}}"},
				{Name: "reader", Enabled: true, Content: "Use {{getvar::tone}}."},
			},
			wantContents: []string{"", "Use warm."},
			wantHasEJS:   []bool{false, false},
		},
		{
			name: "unknown_getvar_becomes_ejs",
			entries: []st.PresetEntry{
				{Name: "dyn", Enabled: true, Content: "HP: {{getvar::stat_data.hp}}"},
			},
			wantContents: []string{`HP: <%- getvar("stat_data.hp") %>`},
			wantHasEJS:   []bool{true},
		},
		{
			name: "strip_comments_and_trim",
			entries: []st.PresetEntry{
				{Name: "clean", Enabled: true, Content: "hello{{// multi\nline comment}}   {{trim}}  world"},
			},
			wantContents: []string{"helloworld"},
			wantHasEJS:   []bool{false},
		},
		{
			name: "preserve_macros_and_report_unknown",
			entries: []st.PresetEntry{
				{Name: "p1", Enabled: true, Content: "{{user}} meets {{char}} and rolls {{random::a::b}} {{roll 1d6}} {{unknown_macro}}."},
			},
			wantContents:    []string{"{{user}} meets {{char}} and rolls {{random::a::b}} {{roll 1d6}} {{unknown_macro}}."},
			wantHasEJS:      []bool{false},
			wantUnsupported: []string{"unknown_macro"},
		},
		{
			name: "disabled_entry_folds_getvar_without_polluting_enabled",
			entries: []st.PresetEntry{
				{Name: "enabled_reader", Enabled: true, Content: "val={{getvar::secret}}"},
				{Name: "disabled_setter", Enabled: false, Content: "{{setvar::secret::hidden}}{{setvar::k::v}}val={{getvar::k}}"},
			},
			wantContents: []string{`val=<%- getvar("secret") %>`, "val=v"},
			wantHasEJS:   []bool{true, false},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, unsup := FoldPreset(tc.entries)
			if len(out) != len(tc.wantContents) {
				t.Fatalf("entry count = %d, want %d", len(out), len(tc.wantContents))
			}
			for i := range out {
				if out[i].Content != tc.wantContents[i] {
					t.Errorf("entry[%d].Content = %q, want %q", i, out[i].Content, tc.wantContents[i])
				}
				if out[i].HasEJS != tc.wantHasEJS[i] {
					t.Errorf("entry[%d].HasEJS = %v, want %v", i, out[i].HasEJS, tc.wantHasEJS[i])
				}
			}
			var gotUnsup []string
			for _, h := range unsup {
				if !strings.HasPrefix(h.Location, "预设条目:") {
					t.Errorf("unexpected location format: %q", h.Location)
				}
				gotUnsup = append(gotUnsup, h.Macro)
			}
			if !slices.Equal(gotUnsup, tc.wantUnsupported) {
				t.Errorf("unsupported = %v, want %v", gotUnsup, tc.wantUnsupported)
			}
		})
	}
}

func TestProcessTextMacros(t *testing.T) {
	out, hasEJS, unsup := ProcessTextMacros("世界书:规则", "Hi {{user}}, {{char}} hp={{getvar::hp}} {{roll 1d20}} {{custom_macro}}")
	if !hasEJS {
		t.Fatalf("expected hasEJS=true")
	}
	if out != `Hi {{user}}, {{char}} hp=<%- getvar("hp") %> {{roll 1d20}} {{custom_macro}}` {
		t.Fatalf("unexpected out: %q", out)
	}
	if len(unsup) != 1 || unsup[0].Location != "世界书:规则" || unsup[0].Macro != "custom_macro" {
		t.Fatalf("unexpected unsupported hits: %+v", unsup)
	}
}
