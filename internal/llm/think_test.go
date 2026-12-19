package llm

import (
	"strings"
	"testing"
)

func TestStripThinking(t *testing.T) {
	cases := []struct {
		name       string
		in         string
		wantClean  string
		wantReason string
	}{
		{
			name:       "deepseek_fullwidth_tokens",
			in:         "<｜begin▁of▁thinking｜>先按任务链拆解。\nStep 1...<｜end▁of▁thinking｜>\n\n正文开始。",
			wantClean:  "正文开始。",
			wantReason: "先按任务链拆解。\nStep 1...",
		},
		{
			name:       "ascii_begin_end_thinking_tokens",
			in:         "<|begin_of_thinking|>plan here<|end_of_thinking|>\nBody text.",
			wantClean:  "Body text.",
			wantReason: "plan here",
		},
		{
			name:       "mixed_pipe_underscore_tokens",
			in:         "<|begin▁of▁thinking|>plan<｜end_of_thinking｜>\nBody.",
			wantClean:  "Body.",
			wantReason: "plan",
		},
		{
			name:       "think_thinking_thought_seed_tags",
			in:         "<think>a</think>\n<THINKING>b</THINKING>\n<thought>c</thought>\n<seed:think>d</seed:think>\nHello",
			wantClean:  "Hello",
			wantReason: "a\n\nb\n\nc\n\nd",
		},
		{
			name:       "think_with_attrs",
			in:         "<think mode=\"deep\">plan</think>\nResult",
			wantClean:  "Result",
			wantReason: "plan",
		},
		{
			name:       "dangling_closing_tag_prefill",
			in:         "我们需要先构思场景。<｜end▁of▁thinking｜>\n\n她推开了门。",
			wantClean:  "她推开了门。",
			wantReason: "我们需要先构思场景。",
		},
		{
			name:       "unclosed_opening_tag",
			in:         "<｜begin▁of▁thinking｜>还在思考就被截断了",
			wantClean:  "",
			wantReason: "还在思考就被截断了",
		},
		{
			name:       "unclosed_trailing_thinking",
			in:         "前半段正文\n<think>后半段思考",
			wantClean:  "前半段正文\n",
			wantReason: "后半段思考",
		},
		{
			name:       "preserves_think_nya_and_html_comment",
			in:         "<think_nya>小猫思考</think_nya>\n<!-- </think> -->\n正文",
			wantClean:  "<think_nya>小猫思考</think_nya>\n<!-- </think> -->\n正文",
			wantReason: "",
		},
		{
			name:       "preserves_fenced_and_inline_code",
			in:         "Inline `<｜begin▁of▁thinking｜>code`.\n```\n<think>in fence</think>\n```\n<think>real</think>\nDone.",
			wantClean:  "Inline `<｜begin▁of▁thinking｜>code`.\n```\n<think>in fence</think>\n```\nDone.",
			wantReason: "real",
		},
		{
			name:       "thinking_in_middle_of_prose",
			in:         "第一段。\n\n<think>中间想一下</think>\n\n第二段。",
			wantClean:  "第一段。\n\n第二段。",
			wantReason: "中间想一下",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clean, reason := StripThinking(tc.in)
			if clean != tc.wantClean {
				t.Errorf("clean = %q, want %q", clean, tc.wantClean)
			}
			if reason != tc.wantReason {
				t.Errorf("reason = %q, want %q", reason, tc.wantReason)
			}
		})
	}
}

func TestThinkSplitterChunkBoundaries(t *testing.T) {
	input := "<｜begin▁of▁thinking｜>第一步思考\n第二步<｜end▁of▁thinking｜>\n\n正文开始。<think>中途想法</think>继续写。"
	wantText := "正文开始。继续写。"
	wantReason := "第一步思考\n第二步中途想法"

	// Test every chunk size from 1 byte (splitting UTF-8 runes and tag boundaries) up to full string.
	for step := 1; step <= 13; step++ {
		sp := NewThinkSplitter()
		var gotText, gotReason strings.Builder
		for i := 0; i < len(input); i += step {
			end := min(i+step, len(input))
			vis, reas := sp.Feed(input[i:end])
			gotText.WriteString(vis)
			gotReason.WriteString(reas)
		}
		vis, reas := sp.Flush()
		gotText.WriteString(vis)
		gotReason.WriteString(reas)

		if gotText.String() != wantText {
			t.Fatalf("chunk=%d: text = %q, want %q", step, gotText.String(), wantText)
		}
		if gotReason.String() != wantReason {
			t.Fatalf("chunk=%d: reason = %q, want %q", step, gotReason.String(), wantReason)
		}
	}
}

func TestThinkSplitterPreservesCodeCommentsAndCustomTags(t *testing.T) {
	input := "<think_nya>猫猫</think_nya>\n<!-- <think>ignored</think> -->\n`<think>inline</think>`\n```\n<｜begin▁of▁thinking｜>fence<｜end▁of▁thinking｜>\n```\n<think>hidden</think>\nFinal"
	sp := NewThinkSplitter()
	var gotText, gotReason strings.Builder
	for i := 0; i < len(input); i += 3 {
		end := min(i+3, len(input))
		vis, reas := sp.Feed(input[i:end])
		gotText.WriteString(vis)
		gotReason.WriteString(reas)
	}
	vis, reas := sp.Flush()
	gotText.WriteString(vis)
	gotReason.WriteString(reas)

	wantText := "<think_nya>猫猫</think_nya>\n<!-- <think>ignored</think> -->\n`<think>inline</think>`\n```\n<｜begin▁of▁thinking｜>fence<｜end▁of▁thinking｜>\n```\n\nFinal"
	if gotText.String() != wantText {
		t.Fatalf("text = %q, want %q", gotText.String(), wantText)
	}
	if gotReason.String() != "hidden" {
		t.Fatalf("reason = %q, want %q", gotReason.String(), "hidden")
	}
}
