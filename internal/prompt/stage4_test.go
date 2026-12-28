package prompt_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/state"
)

func TestStatePatchCompactReplayAndPairedPruning(t *testing.T) {
	okJSON, _ := json.Marshal([]state.OpResult{
		{Op: state.PatchOp{Op: "add", Path: "好感度", Value: json.RawMessage(`5`)}, OK: true, Message: "VERY_LONG_DB_DETAILS_OK"},
	})
	mixedJSON, _ := json.Marshal([]state.OpResult{
		{Op: state.PatchOp{Op: "add", Path: "金币", Value: json.RawMessage(`10`)}, OK: true, Message: "GOLD_OK"},
		{Op: state.PatchOp{Op: "set", Path: "不存在", Value: json.RawMessage(`1`)}, OK: false, Message: "path missing"},
	})
	teOld, _ := json.Marshal(llm.ToolEvents{
		Steps: []llm.ToolStep{
			{
				Calls:   []llm.ToolCall{{ID: "p-only", Name: "state_patch", Input: json.RawMessage(`{"ops":[]}`)}},
				Results: []llm.ToolResult{{CallID: "p-only", Name: "state_patch", Output: string(okJSON)}},
			},
			{
				Calls: []llm.ToolCall{
					{ID: "l-1", Name: "lore_read", Input: json.RawMessage(`{"id":7}`)},
					{ID: "p-mix", Name: "state_patch", Input: json.RawMessage(`{"ops":[]}`)},
				},
				Results: []llm.ToolResult{
					{CallID: "l-1", Name: "lore_read", Output: "LORE_7_BODY"},
					{CallID: "p-mix", Name: "state_patch", Output: string(okJSON)},
				},
			},
		},
	})
	teNew, _ := json.Marshal(llm.ToolEvents{
		Steps: []llm.ToolStep{{
			Calls:   []llm.ToolCall{{ID: "p-new", Name: "state_patch", Input: json.RawMessage(`{"ops":[]}`)}},
			Results: []llm.ToolResult{{CallID: "p-new", Name: "state_patch", Output: string(mixedJSON)}},
		}},
	})

	branch := []model.Message{
		{ID: 1, Role: "user", Content: "u1"},
		{ID: 2, Role: "assistant", Content: "a1", ToolEvents: model.LongText(teOld), StatePatchPruneAnchor: true},
		{ID: 3, Role: "user", Content: "u2"},
		{ID: 4, Role: "assistant", Content: "a2", ToolEvents: model.LongText(teNew)},
		{ID: 5, Role: "user", Content: "u3"},
	}

	built, err := prompt.Build(prompt.Input{
		Character:               &model.Character{Name: "Alice"},
		Branch:                  branch,
		FloorByMsgID:            prompt.FloorMap(branch),
		StatePatchPruneAnchorID: 2,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	// Verify DB ToolEvents string is untouched.
	if !strings.Contains(string(branch[1].ToolEvents), "VERY_LONG_DB_DETAILS_OK") {
		t.Fatalf("DB ToolEvents was mutated!")
	}

	var calls, results []string
	var resultOutputs []string
	for _, m := range built.Request.Messages {
		for _, p := range m.Parts {
			if p.ToolCall != nil {
				calls = append(calls, p.ToolCall.ID)
			}
			if p.ToolResult != nil {
				results = append(results, p.ToolResult.CallID)
				resultOutputs = append(resultOutputs, p.ToolResult.Output)
			}
		}
	}
	// Pure old state_patch step dropped; mixed step keeps only l-1; new step keeps p-new compacted.
	if strings.Join(calls, ",") != "l-1,p-new" {
		t.Fatalf("replayed calls = %v, want [l-1 p-new]", calls)
	}
	if strings.Join(results, ",") != "l-1,p-new" {
		t.Fatalf("replayed results = %v, want [l-1 p-new]", results)
	}
	if resultOutputs[0] != "LORE_7_BODY" {
		t.Fatalf("lore_read output = %q, want LORE_7_BODY", resultOutputs[0])
	}
	if !strings.Contains(resultOutputs[1], "失败") || !strings.Contains(resultOutputs[1], "path missing") || strings.Contains(resultOutputs[1], "GOLD_OK") {
		t.Fatalf("new state_patch compact output = %q", resultOutputs[1])
	}

	// Consecutive turn prefix must remain byte-for-byte identical when prune boundary doesn't move.
	branchNext := append(append([]model.Message(nil), branch...),
		model.Message{ID: 6, Role: "assistant", Content: "a3"},
		model.Message{ID: 7, Role: "user", Content: "u4"},
	)
	builtNext, err := prompt.Build(prompt.Input{
		Character:               &model.Character{Name: "Alice"},
		Branch:                  branchNext,
		FloorByMsgID:            prompt.FloorMap(branchNext),
		StatePatchPruneAnchorID: 2,
	})
	if err != nil {
		t.Fatalf("Build next: %v", err)
	}
	// Compare all messages strictly before the old tail-attached user message (which had CacheBreak + ④).
	prefixCount := len(built.Request.Messages) - 1
	b1, _ := json.Marshal(built.Request.Messages[:prefixCount])
	b2, _ := json.Marshal(builtNext.Request.Messages[:prefixCount])
	if !bytes.Equal(b1, b2) {
		t.Fatalf("history prefix changed across consecutive turns:\nprev=%s\nnext=%s", b1, b2)
	}
}

func TestFloorNumberingAndRangeNote(t *testing.T) {
	ch := &model.Character{Name: "Alice"}
	rx := []model.RegexScript{
		{Name: "user_re", FindRegex: "^raw$", ReplaceString: "CLEANED", Placement: []int{1}, PromptOnly: true},
	}

	// Case 1: greeting #0, hidden #2, user #1, assistant #3, user #4, consecutive user #5 (no summary).
	branch := []model.Message{
		{ID: 10, Role: "assistant", Content: "greeting"},
		{ID: 11, Role: "user", Content: "first {{char}}"},
		{ID: 12, Role: "assistant", Content: "hidden reply", IsHidden: true},
		{ID: 13, Role: "assistant", Content: "visible reply"},
		{ID: 14, Role: "user", Content: "raw"},
		{ID: 15, Role: "user", Content: "follow-up"},
	}
	built, err := prompt.Build(prompt.Input{
		Character:    ch,
		Regex:        rx,
		Branch:       branch,
		FloorByMsgID: prompt.FloorMap(branch),
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	// Messages: [0]=system, [1]=StartNewChatPrompt, [2]=greeting#0, [3]=user#1, [4]=asst#3, [5]=user#4, [6]=user#5 (+④)
	if built.Request.Messages[1].Parts[0].Text != prompt.StartNewChatPrompt {
		t.Fatalf("StartNewChatPrompt must have no floor prefix: %q", built.Request.Messages[1].Parts[0].Text)
	}
	if built.Request.Messages[2].Parts[0].Text != "greeting" {
		t.Fatalf("assistant greeting must have no floor prefix: %q", built.Request.Messages[2].Parts[0].Text)
	}
	if built.Request.Messages[3].Parts[0].Text != "[上一条回复 #0，本条 #1]\nfirst Alice" {
		t.Fatalf("user #1 = %q", built.Request.Messages[3].Parts[0].Text)
	}
	if built.Request.Messages[4].Parts[0].Text != "visible reply" {
		t.Fatalf("assistant #3 must have no floor prefix: %q", built.Request.Messages[4].Parts[0].Text)
	}
	// Regex ran before floor label was prepended!
	if built.Request.Messages[5].Parts[0].Text != "[上一条回复 #3，本条 #4]\nCLEANED" {
		t.Fatalf("user #4 = %q, want regex applied before floor label", built.Request.Messages[5].Parts[0].Text)
	}
	// Consecutive user message has no preceding assistant right before it.
	if built.Request.Messages[6].Parts[0].Text != "[本条 #5]\nfollow-up" {
		t.Fatalf("user #5 = %q, want [本条 #5]", built.Request.Messages[6].Parts[0].Text)
	}
	// DB content untouched.
	if branch[4].Content != "raw" || branch[1].Content != "first {{char}}" {
		t.Fatalf("DB Content was mutated")
	}
	wantRange := "现在是第 5 楼。#0–#4 的原文都在上文，没有更早的内容，不需要搜索历史。"
	if !strings.Contains(built.Tail, wantRange) {
		t.Fatalf("Tail = %q, want %q", built.Tail, wantRange)
	}

	// Case 2: with active summary anchored at #3 (ID 13), raw window starts at #4.
	mv := &model.MemoryVersion{ID: 99, AnchorMessageID: 13, Abstract: "sum"}
	builtSum, err := prompt.Build(prompt.Input{
		Character:    ch,
		Branch:       branch[4:],
		FloorByMsgID: prompt.FloorMap(branch),
		Memory:       mv,
	})
	if err != nil {
		t.Fatalf("Build with summary: %v", err)
	}
	if builtSum.Request.Messages[1].Parts[0].Text != "[本条 #4]\nraw" {
		t.Fatalf("first user after summary = %q, want [本条 #4]", builtSum.Request.Messages[1].Parts[0].Text)
	}
	wantSumRange := "现在是第 5 楼。#0–#3 已整理成摘要，#4 起原文在上文。只有需要 #3 及以前的细节时才用 history_search / history_read。"
	if !strings.Contains(builtSum.Tail, wantSumRange) {
		t.Fatalf("Tail with summary = %q, want %q", builtSum.Tail, wantSumRange)
	}

	// Built-in prompt must not unconditionally claim earlier plot is summarized.
	if strings.Contains(built.Prefix, "较早的剧情已整理进【摘要】") {
		t.Fatalf("builtin prompt still unconditionally claims earlier plot is summarized")
	}
}
