package memory_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

func mustMarshalToolEvents(t *testing.T, steps ...llm.ToolStep) model.LongText {
	t.Helper()
	b, err := json.Marshal(llm.ToolEvents{Steps: steps})
	if err != nil {
		t.Fatalf("marshal ToolEvents: %v", err)
	}
	return model.LongText(b)
}

func TestCompactStatePatchResult(t *testing.T) {
	okJSON, _ := json.Marshal([]state.OpResult{
		{Op: state.PatchOp{Op: "add", Path: "理.好感度", Value: json.RawMessage(`5`)}, OK: true, Message: strings.Repeat("详细变更说明", 50)},
		{Op: state.PatchOp{Op: "set", Path: "理.心情", Value: json.RawMessage(`"开心"`)}, OK: true, Message: "updated"},
	})
	if got := memory.CompactStatePatchResult(string(okJSON), false); got != "成功" {
		t.Fatalf("all OK = %q, want 成功", got)
	}

	mixedJSON, _ := json.Marshal([]state.OpResult{
		{Op: state.PatchOp{Op: "add", Path: "理.好感度", Value: json.RawMessage(`5`)}, OK: true, Message: "ok details omitted"},
		{Op: state.PatchOp{Op: "set", Path: "不存在.字段", Value: json.RawMessage(`1`)}, OK: false, Message: "path not found"},
	})
	gotMixed := memory.CompactStatePatchResult(string(mixedJSON), false)
	if !strings.Contains(gotMixed, "失败") || !strings.Contains(gotMixed, "set 不存在.字段") || !strings.Contains(gotMixed, "path not found") {
		t.Fatalf("mixed result = %q, want failed item and reason", gotMixed)
	}
	if strings.Contains(gotMixed, "好感度") || strings.Contains(gotMixed, "ok details") {
		t.Fatalf("mixed result leaked succeeded op: %q", gotMixed)
	}

	if got := memory.CompactStatePatchResult("ops 不能为空", true); got != "ops 不能为空" {
		t.Fatalf("isError = %q, want original error message", got)
	}
	if got := memory.CompactStatePatchResult("", true); got != "失败" {
		t.Fatalf("empty isError = %q, want 失败", got)
	}
	if got := memory.CompactStatePatchResult("[]", false); got != "成功" {
		t.Fatalf("empty array = %q, want 成功", got)
	}
}

func TestFilterToolStepForReplayAndEstimation(t *testing.T) {
	bigOK, _ := json.Marshal([]state.OpResult{
		{Op: state.PatchOp{Op: "set", Path: "状态.长文本", Value: json.RawMessage(`"x"`)}, OK: true, Message: strings.Repeat("冗长结果", 200)},
	})
	mixedStep := llm.ToolStep{
		Calls: []llm.ToolCall{
			{ID: "c-lore", Name: "lore_read", Input: json.RawMessage(`{"id":1}`)},
			{ID: "c-patch", Name: "state_patch", Input: json.RawMessage(`{"ops":[{"op":"set","path":"a","value":"` + strings.Repeat("值", 200) + `"}]}`)},
		},
		Results: []llm.ToolResult{
			{CallID: "c-lore", Name: "lore_read", Output: "LORE_BODY"},
			{CallID: "c-patch", Name: "state_patch", Output: string(bigOK)},
		},
	}

	// Unpruned: both kept, state_patch result compacted to "成功".
	unpruned := memory.FilterToolStepForReplay(mixedStep, false)
	if unpruned == nil || len(unpruned.Calls) != 2 || len(unpruned.Results) != 2 {
		t.Fatalf("unpruned = %+v, want 2 calls and 2 results", unpruned)
	}
	if unpruned.Results[1].Output != "成功" || unpruned.Results[0].Output != "LORE_BODY" {
		t.Fatalf("unpruned results = %+v", unpruned.Results)
	}

	// Pruned: only lore_read remains paired.
	pruned := memory.FilterToolStepForReplay(mixedStep, true)
	if pruned == nil || len(pruned.Calls) != 1 || len(pruned.Results) != 1 {
		t.Fatalf("pruned = %+v, want 1 call and 1 result", pruned)
	}
	if pruned.Calls[0].ID != "c-lore" || pruned.Results[0].CallID != "c-lore" {
		t.Fatalf("pruned kept wrong tool: %+v", pruned)
	}

	// Pure state_patch step is omitted entirely when pruned.
	purePatch := llm.ToolStep{
		Calls:   []llm.ToolCall{{ID: "p1", Name: "state_patch", Input: json.RawMessage(`{"ops":[]}`)}},
		Results: []llm.ToolResult{{CallID: "p1", Name: "state_patch", Output: string(bigOK)}},
	}
	if got := memory.FilterToolStepForReplay(purePatch, true); got != nil {
		t.Fatalf("pure state_patch when pruned = %+v, want nil", got)
	}

	// Token estimation reflects compact replay and pruning.
	m := model.Message{ID: 10, Role: "assistant", Content: "回复", ToolEvents: mustMarshalToolEvents(t, mixedStep)}
	estUnpruned := memory.EstimateMessageTokensForPrune(m, memory.EstimateOptions{}, false)
	estPruned := memory.EstimateMessageTokensForPrune(m, memory.EstimateOptions{}, true)
	rawLen := memory.EstimateTokens(string(m.ToolEvents))
	if estUnpruned >= rawLen {
		t.Fatalf("unpruned estimate %d should be smaller than raw ToolEvents %d due to compact result", estUnpruned, rawLen)
	}
	if estPruned >= estUnpruned {
		t.Fatalf("pruned estimate %d should be smaller than unpruned %d", estPruned, estUnpruned)
	}

	// EstimateTotalTokens must fall back to A.2 when StatePatchPruneAnchorID changed.
	branch := []model.Message{
		{ID: 1, Role: "user", Content: "u1"},
		{ID: 2, Role: "assistant", Content: "a1", StatePatchPruneAnchor: true},
		{ID: 3, Role: "user", Content: "u2"},
	}
	oldAnchor := uint64(0)
	resSame := memory.EstimateTotalTokens(memory.TotalTokensInput{
		Branch:        branch,
		Model:         "m1",
		FixedTokens:   500,
		EstimateOpts:  memory.EstimateOptions{StatePatchPruneAnchorID: 0},
		AnchorRun:     &model.AgentRun{Model: "m1", FirstPromptTokens: 1234, StatePatchPruneAnchorID: &oldAnchor},
		AnchorUserIdx: 0,
	})
	if !resSame.UsedActual {
		t.Fatalf("expected UsedActual=true when prune anchor matches")
	}
	resChanged := memory.EstimateTotalTokens(memory.TotalTokensInput{
		Branch:        branch,
		Model:         "m1",
		FixedTokens:   500,
		EstimateOpts:  memory.EstimateOptions{StatePatchPruneAnchorID: 2},
		AnchorRun:     &model.AgentRun{Model: "m1", FirstPromptTokens: 1234, StatePatchPruneAnchorID: &oldAnchor},
		AnchorUserIdx: 0,
	})
	if resChanged.UsedActual {
		t.Fatalf("expected UsedActual=false when prune anchor moved")
	}
}

func TestC1PruneStopsWithoutLLMCallAndDeleteRevertsAnchor(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	cur, _ := st.GetChat(ctx, chatObj.ID)
	parent := cur.CurrentLeafID

	bigPatchInput := json.RawMessage(`{"ops":[{"op":"set","path":"记录","value":"` + strings.Repeat("旧状态数据", 200) + `"}]}`)
	bigPatchOK, _ := json.Marshal([]state.OpResult{{Op: state.PatchOp{Op: "set", Path: "记录"}, OK: true}})

	// Create 12 complete turns; turns 0 and 1 (older than last 10) carry huge state_patch calls.
	var msgs []*model.Message
	for i := 0; i < 12; i++ {
		u := &model.Message{ChatID: chatObj.ID, ParentID: parent, Role: "user", Content: "问", Status: "committed"}
		if err := st.AppendMessage(ctx, u); err != nil {
			t.Fatalf("append u%d: %v", i, err)
		}
		var te model.LongText
		if i < 2 {
			te = mustMarshalToolEvents(t, llm.ToolStep{
				Calls:   []llm.ToolCall{{ID: "p", Name: "state_patch", Input: bigPatchInput}},
				Results: []llm.ToolResult{{CallID: "p", Name: "state_patch", Output: string(bigPatchOK)}},
			})
		}
		a := &model.Message{ChatID: chatObj.ID, ParentID: &u.ID, Role: "assistant", Content: "答", ToolEvents: te, Status: "committed"}
		if err := st.AppendMessage(ctx, a); err != nil {
			t.Fatalf("append a%d: %v", i, err)
		}
		msgs = append(msgs, u, a)
		parent = &a.ID
	}

	// Unpruned raw ≈ 2000+ tokens (over 65% of 2500 = 1625); pruned raw ≈ < 100 tokens (under 50% = 1250).
	var llmCalls atomic.Int32
	c := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		llmCalls.Add(1)
		return streamTextOnce(fixedMemoryJSON("should-not-run", 0, 1))
	})
	c.Target = &llm.Target{Model: "fake-bg"}
	c.ChatModel = "fake-chat"
	c.ContextWindow = 2500
	c.Ratios = memory.Ratios{Compact: 0.65, Keep: 0.35}
	c.FixedTokens = 100

	if err := c.MaybeCompact(ctx, chatObj.ID); err != nil {
		t.Fatalf("MaybeCompact: %v", err)
	}
	if llmCalls.Load() != 0 {
		t.Fatalf("expected 0 LLM calls when state_patch pruning drops T below midpoint, got %d", llmCalls.Load())
	}

	branch, _ := st.Branch(ctx, *parent)
	anchor := memory.LatestStatePatchPruneAnchorOnBranch(branch)
	if anchor == nil {
		t.Fatalf("expected StatePatchPruneAnchor to be marked on branch")
	}
	// Anchor must be immediately before the last 10 turns (i.e. assistant of turn 1 = msgs[3]).
	if *anchor != msgs[3].ID {
		t.Fatalf("anchor = %d, want %d (assistant of turn 1)", *anchor, msgs[3].ID)
	}

	// MarkStatePatchPruneAnchor rejects a message not on active branch.
	offBranch := &model.Message{ChatID: chatObj.ID, ParentID: &msgs[0].ID, Role: "assistant", Content: "side", Status: "committed"}
	_ = db.Create(offBranch).Error
	if marked, err := st.MarkStatePatchPruneAnchor(ctx, chatObj.ID, offBranch.ID); err != nil || marked {
		t.Fatalf("MarkStatePatchPruneAnchor off-branch = (%v, %v), want (false, nil)", marked, err)
	}

	// Deleting floors past the anchor naturally reverts LatestStatePatchPruneAnchorOnBranch to nil.
	shortBranch, _ := st.Branch(ctx, msgs[2].ID)
	if got := memory.LatestStatePatchPruneAnchorOnBranch(shortBranch); got != nil {
		t.Fatalf("expected nil prune anchor after truncating before anchor, got %d", *got)
	}
}
