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
			name: "multiline_setvar_and_colon_value_preserved",
			entries: []st.PresetEntry{
				{Name: "vars", Enabled: true, Content: "{{setvar::rule::line1\na::b}}{{getvar::rule}}"},
			},
			wantContents: []string{"{{setvar::rule::line1\na::b}}{{getvar::rule}}"},
			wantHasEJS:   []bool{false},
		},
		{
			name: "set_and_get_preserved_across_entries",
			entries: []st.PresetEntry{
				{Name: "setter", Enabled: true, Content: "{{setvar::tone::warm}}"},
				{Name: "reader", Enabled: true, Content: "Use {{getvar::tone}}."},
			},
			wantContents: []string{"{{setvar::tone::warm}}", "Use {{getvar::tone}}."},
			wantHasEJS:   []bool{false, false},
		},
		{
			name: "pure_getvar_has_ejs_false",
			entries: []st.PresetEntry{
				{Name: "dyn", Enabled: true, Content: "HP: {{getvar::stat_data.hp}}"},
			},
			wantContents: []string{"HP: {{getvar::stat_data.hp}}"},
			wantHasEJS:   []bool{false},
		},
		{
			name: "genuine_ejs_sets_has_ejs_true",
			entries: []st.PresetEntry{
				{Name: "ejs_entry", Enabled: true, Content: "Val: <%- getvar('x') %> {{getvar::y}}"},
			},
			wantContents: []string{"Val: <%- getvar('x') %> {{getvar::y}}"},
			wantHasEJS:   []bool{true},
		},
		{
			name: "marker_entry_cleared",
			entries: []st.PresetEntry{
				{Name: "marker", Marker: true, Enabled: true, Content: "<% 1 %>{{unknown}}"},
			},
			wantContents: []string{""},
			wantHasEJS:   []bool{false},
		},
		{
			name: "preserve_comments_and_trim",
			entries: []st.PresetEntry{
				{Name: "clean", Enabled: true, Content: "hello{{// multi\nline comment}}   {{trim}}  world"},
			},
			wantContents: []string{"hello{{// multi\nline comment}}   {{trim}}  world"},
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
			name: "disabled_entry_preserved_without_folding",
			entries: []st.PresetEntry{
				{Name: "enabled_reader", Enabled: true, Content: "val={{getvar::secret}}"},
				{Name: "disabled_setter", Enabled: false, Content: "{{setvar::secret::hidden}}{{setvar::k::v}}val={{getvar::k}}"},
			},
			wantContents: []string{"val={{getvar::secret}}", "{{setvar::secret::hidden}}{{setvar::k::v}}val={{getvar::k}}"},
			wantHasEJS:   []bool{false, false},
		},
		{
			name: "nested_unknown_reported_and_comments_ejs_ignored",
			entries: []st.PresetEntry{
				{
					Name:    "nested",
					Enabled: true,
					Content: `{{setvar::a::{{nested_bad}}}}{{// {{ignored_in_comment}} }}<% {{ignored_in_ejs}} %>\{{ignored_escaped}}`,
				},
			},
			wantContents:    []string{`{{setvar::a::{{nested_bad}}}}{{// {{ignored_in_comment}} }}<% {{ignored_in_ejs}} %>\{{ignored_escaped}}`},
			wantHasEJS:      []bool{true},
			wantUnsupported: []string{"nested_bad"},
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

func TestScanMacrosDelegatesToMacroPackage(t *testing.T) {
	input := `{{setvar::x::{{inner_custom}}}}{{// {{comment_fake}} }}<% const o = "{{ejs_fake}}"; %>\{{escaped_fake}} {{user}}`
	got := ScanMacros(input)
	want := []string{"inner_custom", "setvar", "user"}
	if !slices.Equal(got, want) {
		t.Fatalf("ScanMacros = %v, want %v", got, want)
	}
}

func TestProcessTextMacros(t *testing.T) {
	raw := "Hi {{user}}, {{char}} hp={{getvar::hp}} {{roll 1d20}} {{custom_macro}}"
	out, hasEJS, unsup := ProcessTextMacros("世界书:规则", raw)
	if hasEJS {
		t.Fatalf("expected hasEJS=false for pure getvar text")
	}
	if out != raw {
		t.Fatalf("unexpected out: %q, want %q", out, raw)
	}
	if len(unsup) != 1 || unsup[0].Location != "世界书:规则" || unsup[0].Macro != "custom_macro" {
		t.Fatalf("unexpected unsupported hits: %+v", unsup)
	}

	ejsRaw := "Hi <% const x = '{{ejs_ignored}}'; %>{{// {{comment_ignored}} }}{{setvar::k::{{nested_unknown}}}}"
	out2, hasEJS2, unsup2 := ProcessTextMacros("世界书:EJS", ejsRaw)
	if !hasEJS2 {
		t.Fatalf("expected hasEJS=true when text contains <%%")
	}
	if out2 != ejsRaw {
		t.Fatalf("unexpected out2: %q, want %q", out2, ejsRaw)
	}
	if len(unsup2) != 1 || unsup2[0].Location != "世界书:EJS" || unsup2[0].Macro != "nested_unknown" {
		t.Fatalf("unexpected unsupported hits for ejsRaw: %+v", unsup2)
	}
}
