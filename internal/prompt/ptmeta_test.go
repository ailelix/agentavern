package prompt

import (
	"reflect"
	"testing"
)

func TestParsePTDecoratorsAndPrefixes(t *testing.T) {
	cases := []struct {
		name    string
		title   string
		content string
		check   func(t *testing.T, m PTMeta)
	}{
		{
			name:    "all_decorators_and_unknown_dropped",
			title:   "normal",
			content: "@@activate\n@@dont_activate\n@@if getvar('hp') > 10\n@@preprocessing\n@@generate_before\n@@generate_after\n@@render_before\n@@render_after\n@@iframe 折叠标题\n@@message_formatting\n@@preload\n@@only_preload\n@@dont_preload\n@@private\n@@initial_variables\n@@always_enabled\n@@unknown_dec arg\nBody line 1\n@@activate",
			check: func(t *testing.T, m PTMeta) {
				if !m.Activate || !m.DontActivate || m.IfExpr != "getvar('hp') > 10" ||
					!m.Preprocess || !m.GenerateBefore || !m.GenerateAfter ||
					!m.RenderBefore || !m.RenderAfter || !m.Iframe || m.IframeTitle != "折叠标题" ||
					!m.MessageFormatting || !m.Preload || !m.OnlyPreload || !m.DontPreload ||
					!m.Private || !m.Initial || !m.AlwaysEnabled || !m.Render {
					t.Fatalf("missing expected flags: %+v", m)
				}
				if m.Body != "Body line 1\n@@activate" {
					t.Fatalf("Body = %q", m.Body)
				}
			},
		},
		{
			name:    "triple_at_escape_stops_decorators",
			title:   "escape",
			content: "@@private\n@@@activate\n@@dont_activate\nhello",
			check: func(t *testing.T, m PTMeta) {
				if !m.Private || m.Activate || m.DontActivate {
					t.Fatalf("unexpected decorator flags: %+v", m)
				}
				if m.Body != "@@activate\n@@dont_activate\nhello" {
					t.Fatalf("Body = %q", m.Body)
				}
			},
		},
		{
			name:    "blank_line_stops_decorators",
			title:   "blank",
			content: "@@activate\n\n@@dont_activate\nbody",
			check: func(t *testing.T, m PTMeta) {
				if !m.Activate || m.DontActivate {
					t.Fatalf("expected blank line to stop decorator scan: %+v", m)
				}
				if m.Body != "\n@@dont_activate\nbody" {
					t.Fatalf("Body = %q", m.Body)
				}
			},
		},
		{
			name:  "generate_before_after_idx_regex",
			title: "[GENERATE:BEFORE] Head",
			check: func(t *testing.T, m PTMeta) {
				if m.Generate.Mode != "before" || !m.GenerateBefore {
					t.Fatalf("unexpected generate before: %+v", m)
				}
			},
		},
		{
			name:  "generate_after",
			title: "[GENERATE:AFTER] Tail",
			check: func(t *testing.T, m PTMeta) {
				if m.Generate.Mode != "after" || !m.GenerateAfter {
					t.Fatalf("unexpected generate after: %+v", m)
				}
			},
		},
		{
			name:  "generate_index",
			title: "[GENERATE:-1:AFTER] Note",
			check: func(t *testing.T, m PTMeta) {
				want := PTGenerate{Mode: "index", Index: -1, Position: "after"}
				if !reflect.DeepEqual(m.Generate, want) {
					t.Fatalf("Generate = %+v, want %+v", m.Generate, want)
				}
			},
		},
		{
			name:  "generate_regex_with_brackets",
			title: `[GENERATE:REGEX:\b(help|[0-9]+)\b]`,
			check: func(t *testing.T, m PTMeta) {
				want := PTGenerate{Mode: "regex", Regex: `\b(help|[0-9]+)\b`}
				if !reflect.DeepEqual(m.Generate, want) {
					t.Fatalf("Generate = %+v, want %+v", m.Generate, want)
				}
			},
		},
		{
			name:  "render_initial_preprocessing",
			title: "[RENDER:BEFORE] Card",
			check: func(t *testing.T, m PTMeta) {
				if !m.Render || !m.RenderBefore {
					t.Fatalf("expected Render=true, RenderBefore=true: %+v", m)
				}
			},
		},
		{
			name:  "initial_variables_prefix",
			title: "[InitialVariables] State",
			check: func(t *testing.T, m PTMeta) {
				if !m.Initial {
					t.Fatalf("expected Initial=true")
				}
			},
		},
		{
			name:  "preprocessing_prefix",
			title: "[Preprocessing] Loader",
			check: func(t *testing.T, m PTMeta) {
				if !m.Preprocess {
					t.Fatalf("expected Preprocess=true")
				}
			},
		},
		{
			name:  "inject_pos",
			title: "@INJECT pos=-1,role=user,order=5",
			check: func(t *testing.T, m PTMeta) {
				want := &PTInject{Mode: "pos", Pos: -1, Index: 1, At: "before", Role: "user", Order: 5, HasOrder: true}
				if !reflect.DeepEqual(m.Inject, want) {
					t.Fatalf("Inject = %+v, want %+v", m.Inject, want)
				}
			},
		},
		{
			name:  "inject_target",
			title: "@INJECT target=assistant,index=-2,at=after,role=system",
			check: func(t *testing.T, m PTMeta) {
				want := &PTInject{Mode: "target", Target: "assistant", Index: -2, At: "after", Role: "system"}
				if !reflect.DeepEqual(m.Inject, want) {
					t.Fatalf("Inject = %+v, want %+v", m.Inject, want)
				}
			},
		},
		{
			name:  "inject_regex_quoted",
			title: `@INJECT regex='\b(help|帮助)\b',at=before,role=system`,
			check: func(t *testing.T, m PTMeta) {
				want := &PTInject{Mode: "regex", Regex: `\b(help|帮助)\b`, Index: 1, At: "before", Role: "system"}
				if !reflect.DeepEqual(m.Inject, want) {
					t.Fatalf("Inject = %+v, want %+v", m.Inject, want)
				}
			},
		},
		{
			name:    "invert_enabled_and_structured_render_spec",
			title:   "[RENDER:BEFORE] Panel",
			content: "@@invert_enabled\n@@render_after\n@@iframe Stats\n@@message_formatting\n<div>body</div>",
			check: func(t *testing.T, m PTMeta) {
				if !m.InvertEnabled || !m.Render || !m.RenderBefore || !m.RenderAfter || !m.Iframe || !m.MessageFormatting {
					t.Fatalf("missing flags: %+v", m)
				}
				want := &PTRender{
					Before:            true,
					After:             true,
					Iframe:            true,
					IframeTitle:       "Stats",
					MessageFormatting: true,
					InvertEnabled:     true,
				}
				if !reflect.DeepEqual(m.RenderSpec, want) {
					t.Fatalf("RenderSpec = %+v, want %+v", m.RenderSpec, want)
				}
				if !m.IsEnabled(false) || m.IsEnabled(true) {
					t.Fatalf("expected InvertEnabled to flip enabled state")
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParsePT(tc.title, tc.content)
			tc.check(t, got)
		})
	}
}
