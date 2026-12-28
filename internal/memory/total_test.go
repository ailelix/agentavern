package memory_test

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
)

func TestReserveAndAvailableTokens(t *testing.T) {
	// Default output cap (8k) when unset (0) + 10% of W.
	if got := memory.ReserveTokens(100_000, 0); got != 18_000 {
		t.Fatalf("ReserveTokens(100k, 0) = %d, want 18000", got)
	}
	if got := memory.AvailableTokens(100_000, 0); got != 82_000 {
		t.Fatalf("AvailableTokens(100k, 0) = %d, want 82000", got)
	}
	// Output cap > 8k is capped at 8k.
	if got := memory.ReserveTokens(64_000, 32_000); got != 14_400 {
		t.Fatalf("ReserveTokens(64k, 32k) = %d, want 14400", got)
	}
	// Output cap < 8k uses the smaller value.
	if got := memory.ReserveTokens(64_000, 2_000); got != 8_400 {
		t.Fatalf("ReserveTokens(64k, 2k) = %d, want 8400", got)
	}
}

func TestClampCalibrationFactor(t *testing.T) {
	cases := []struct {
		in   float64
		want float64
	}{
		{0, 1.0},
		{-2.0, 1.0},
		{math.NaN(), 1.0},
		{math.Inf(1), 1.0},
		{0.2, 0.5},
		{0.85, 0.85},
		{1.25, 1.25},
		{3.0, 1.5},
	}
	for _, tc := range cases {
		if got := memory.ClampCalibrationFactor(tc.in); got != tc.want {
			t.Fatalf("ClampCalibrationFactor(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestThoughtSignatureEstimationByProvider(t *testing.T) {
	sig := strings.Repeat("S", 4000) // ~1000 tokens
	te, _ := json.Marshal(llm.ToolEvents{
		Steps: []llm.ToolStep{{
			Calls: []llm.ToolCall{{
				ID:               "c1",
				Name:             "state_patch",
				Input:            json.RawMessage(`{"ops":[]}`),
				ThoughtSignature: sig,
			}},
			Results: []llm.ToolResult{{
				CallID: "c1",
				Name:   "state_patch",
				Output: "ok",
			}},
		}},
	})
	msg := model.Message{Role: "assistant", Content: "你好", ToolEvents: model.LongText(te)}

	orTarget := &llm.Target{Source: model.SourceOpenRouter, Model: "google/gemini-2.5-pro"}
	gemTarget := &llm.Target{Source: model.SourceCustomGemini, Model: "gemini-2.5-pro"}
	vertexGem := &llm.Target{Source: model.SourceVertex, Model: "gemini-2.5-pro"}
	vertexClaude := &llm.Target{Source: model.SourceVertex, Model: "claude-sonnet-4"}

	if llm.SendsThoughtSignature(orTarget) {
		t.Fatalf("OpenRouter must not report SendsThoughtSignature=true")
	}
	if !llm.SendsThoughtSignature(gemTarget) || !llm.SendsThoughtSignature(vertexGem) {
		t.Fatalf("native Google/Vertex Gemini must report SendsThoughtSignature=true")
	}
	if llm.SendsThoughtSignature(vertexClaude) {
		t.Fatalf("Vertex Claude must not report SendsThoughtSignature=true")
	}

	orEst := memory.EstimateMessageTokensWithOptions(msg, memory.EstimateOptions{
		IncludeThoughtSignature: llm.SendsThoughtSignature(orTarget),
	})
	gemEst := memory.EstimateMessageTokensWithOptions(msg, memory.EstimateOptions{
		IncludeThoughtSignature: llm.SendsThoughtSignature(gemTarget),
	})
	if orEst >= 100 {
		t.Fatalf("OpenRouter estimate inflated by signature: got %d, want < 100", orEst)
	}
	if gemEst-orEst < 900 {
		t.Fatalf("native Google estimate did not count signature: orEst=%d gemEst=%d", orEst, gemEst)
	}
}

func TestTotalTokensAnchorDeleteAndModelSwitch(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	msgs := seedCompactionChain(t, st, db, chatObj, 3)

	// Record turn runs with first_prompt_tokens on turn 1 and turn 2.
	u1, a1 := msgs[0], msgs[1]
	u2, a2 := msgs[2], msgs[3]

	run1 := &model.AgentRun{
		ChatID:            chatObj.ID,
		MessageID:         &u1.ID,
		Kind:              "turn",
		Status:            "done",
		Model:             "model-a",
		FirstPromptTokens: 1200,
		CreatedAt:         a1.CreatedAt,
	}
	run2 := &model.AgentRun{
		ChatID:            chatObj.ID,
		MessageID:         &u2.ID,
		Kind:              "turn",
		Status:            "done",
		Model:             "model-a",
		FirstPromptTokens: 2500,
		CreatedAt:         a2.CreatedAt,
	}
	if err := db.Create(run1).Error; err != nil {
		t.Fatalf("create run1: %v", err)
	}
	if err := db.Create(run2).Error; err != nil {
		t.Fatalf("create run2: %v", err)
	}

	leaf := msgs[len(msgs)-1].ID
	branch, err := st.Branch(ctx, leaf)
	if err != nil {
		t.Fatalf("Branch: %v", err)
	}

	// 1. Same model uses run2's FirstPromptTokens + delta after u2 + pending user input.
	anchor, userIdx, err := st.LatestTurnRunOnBranch(ctx, chatObj.ID, branch)
	if err != nil || anchor == nil || anchor.ID != run2.ID {
		t.Fatalf("LatestTurnRunOnBranch = (%v, %d, %v), want run2 (%d)", anchor, userIdx, err, run2.ID)
	}
	pending := "新问题文本"
	gotSame := memory.EstimateTotalTokens(memory.TotalTokensInput{
		Branch:          branch,
		Model:           "model-a",
		FixedTokens:     99999, // ignored on A.1 path
		PendingUserText: pending,
		Calibration:     1.0,
		AnchorRun:       anchor,
		AnchorUserIdx:   userIdx,
	})
	wantDelta := memory.EstimateMessagesTokens(branch[userIdx+1:]) + memory.EstimateTokens(pending)
	if !gotSame.UsedActual || gotSame.Total != 2500+wantDelta {
		t.Fatalf("same model T = %+v, want UsedActual=true Total=%d", gotSame, 2500+wantDelta)
	}

	// 2. Model switch falls back to full calibrated estimate.
	gotSwitch := memory.EstimateTotalTokens(memory.TotalTokensInput{
		Branch:          branch,
		Model:           "model-b",
		FixedTokens:     500,
		PendingUserText: pending,
		Calibration:     1.2,
		AnchorRun:       anchor,
		AnchorUserIdx:   userIdx,
	})
	wantFull := int(math.Round(float64(500+memory.EstimateMessagesTokens(branch)+memory.EstimateTokens(pending)) * 1.2))
	if gotSwitch.UsedActual || gotSwitch.Total != wantFull {
		t.Fatalf("model switch T = %+v, want UsedActual=false Total=%d", gotSwitch, wantFull)
	}

	// 3. Deleting floor u2 subtree removes run2 and naturally falls back to run1.
	if _, _, err := st.DeleteMessageSubtree(ctx, u2); err != nil {
		t.Fatalf("DeleteMessageSubtree: %v", err)
	}
	branchAfter, err := st.Branch(ctx, a1.ID)
	if err != nil {
		t.Fatalf("Branch after delete: %v", err)
	}
	anchor2, userIdx2, err := st.LatestTurnRunOnBranch(ctx, chatObj.ID, branchAfter)
	if err != nil || anchor2 == nil || anchor2.ID != run1.ID {
		t.Fatalf("after delete LatestTurnRunOnBranch = (%v, %d, %v), want run1 (%d)", anchor2, userIdx2, err, run1.ID)
	}
	gotAfterDel := memory.EstimateTotalTokens(memory.TotalTokensInput{
		Branch:          branchAfter,
		Model:           "model-a",
		PendingUserText: pending,
		Calibration:     1.0,
		AnchorRun:       anchor2,
		AnchorUserIdx:   userIdx2,
	})
	wantAfterDel := 1200 + memory.EstimateMessagesTokens(branchAfter[userIdx2+1:]) + memory.EstimateTokens(pending)
	if !gotAfterDel.UsedActual || gotAfterDel.Total != wantAfterDel {
		t.Fatalf("after delete T = %+v, want UsedActual=true Total=%d", gotAfterDel, wantAfterDel)
	}
}

func TestCompactionFixedAboveKeepLineTerminates(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	seedCompactionChain(t, st, db, chatObj, 3)

	var calls atomic.Int32
	c := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		n := calls.Add(1)
		if n > 5 {
			t.Fatalf("compaction did not terminate when fixed > keep (%d calls)", n)
		}
		return streamTextOnce(fixedMemoryJSON("fixed-gt-keep", 0, 1))
	})
	c.Target = &llm.Target{Model: "fake-mem"}
	c.ChatModel = "fake-chat"
	c.ContextWindow = 1000
	c.Ratios = memory.Ratios{Compact: 0.65, Keep: 0.35}
	c.FixedTokens = 500 // > keep (350)

	if err := c.MaybeCompact(ctx, chatObj.ID); err != nil {
		t.Fatalf("MaybeCompact: %v", err)
	}
	if calls.Load() == 0 || calls.Load() > 2 {
		t.Fatalf("expected bounded compaction calls (1..2) leaving last turn verbatim, got %d", calls.Load())
	}

	// Verify at least the last complete turn remains outside the active memory window.
	ch, _ := st.GetChat(ctx, chatObj.ID)
	branch, _ := st.Branch(ctx, *ch.CurrentLeafID)
	mv, err := st.LatestMemoryOnBranch(ctx, *ch.CurrentLeafID)
	if err != nil {
		t.Fatalf("LatestMemoryOnBranch: %v", err)
	}
	raw := memory.RawWindow(branch, mv)
	if len(raw) < 2 {
		t.Fatalf("expected at least last complete turn (2 msgs) kept verbatim, got %d", len(raw))
	}
	assertNoOrphanMemoryVersions(t, db, chatObj.ID)
}

func TestCompactionRecordsModelCostSourceAndDuration(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	seedCompactionChain(t, st, db, chatObj, 4)

	inPrice, outPrice := 1.0, 2.0
	c := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, 3)
		go func() {
			defer close(ch)
			ch <- llm.Event{Kind: llm.EventText, Text: fixedMemoryJSON("costed", 0, 1)}
			ch <- llm.Event{Kind: llm.EventStepEnd, Step: 1, Usage: model.TokenUsage{Input: 1000, Output: 500}}
			ch <- llm.Event{Kind: llm.EventDone, Usage: model.TokenUsage{Input: 1000, Output: 500}}
		}()
		return ch, nil
	})
	c.Target = &llm.Target{
		Model: "comp-model-x",
		Pricing: &llm.Pricing{
			Input:  &inPrice,
			Output: &outPrice,
		},
	}
	c.KeepTokens, c.ChunkTokens = 200, 150

	if err := c.MaybeCompact(ctx, chatObj.ID); err != nil {
		t.Fatalf("MaybeCompact: %v", err)
	}

	var run model.AgentRun
	if err := db.Where("chat_id = ? AND kind = ? AND status = ?", chatObj.ID, "compaction", "done").First(&run).Error; err != nil {
		t.Fatalf("load compaction run: %v", err)
	}
	if run.Model != "comp-model-x" {
		t.Fatalf("Model = %q, want comp-model-x", run.Model)
	}
	wantCost := (1000*1.0 + 500*2.0) / 1e6
	if run.CostUSD == nil || math.Abs(*run.CostUSD-wantCost) > 1e-12 {
		t.Fatalf("CostUSD = %v, want %v", run.CostUSD, wantCost)
	}
	if run.CostSource != llm.CostSourceEstimated {
		t.Fatalf("CostSource = %q, want %q", run.CostSource, llm.CostSourceEstimated)
	}
}

func TestPerModelCalibrationFallsBackAcrossChats(t *testing.T) {
	ctx := context.Background()
	st, db, chat1 := setupMemoryTest(t)

	chat2 := &model.Chat{CharacterID: chat1.CharacterID, Title: "other chat"}
	if err := st.CreateChat(ctx, chat2); err != nil {
		t.Fatalf("CreateChat chat2: %v", err)
	}

	// Chat 1 has a calibrated run for model-z with ratio 1.25 (1250 / 1000).
	if err := db.Create(&model.AgentRun{
		ChatID:            chat1.ID,
		Kind:              "turn",
		Status:            "done",
		Model:             "model-z",
		FirstPromptTokens: 1250,
		ContextBreakdown:  `{"estimated_prompt_tokens":1000}`,
	}).Error; err != nil {
		t.Fatalf("create chat1 run: %v", err)
	}

	// Chat 2 has no runs yet, so it falls back to model-z's global calibration.
	runs, err := st.RecentTurnRunsForModel(ctx, chat2.ID, "model-z", 5)
	if err != nil {
		t.Fatalf("RecentTurnRunsForModel chat2: %v", err)
	}
	if cal := memory.CalibrationFactorFromRuns(runs); math.Abs(cal-1.25) > 1e-9 {
		t.Fatalf("chat2 fallback calibration = %v, want 1.25", cal)
	}

	// Once chat 2 has its own calibrated run for model-z (ratio 0.8), it prefers chat 2's run.
	if err := db.Create(&model.AgentRun{
		ChatID:            chat2.ID,
		Kind:              "turn",
		Status:            "done",
		Model:             "model-z",
		FirstPromptTokens: 800,
		ContextBreakdown:  `{"estimated_prompt_tokens":1000}`,
	}).Error; err != nil {
		t.Fatalf("create chat2 run: %v", err)
	}
	runs2, err := st.RecentTurnRunsForModel(ctx, chat2.ID, "model-z", 5)
	if err != nil {
		t.Fatalf("RecentTurnRunsForModel chat2 local: %v", err)
	}
	if cal := memory.CalibrationFactorFromRuns(runs2); math.Abs(cal-0.8) > 1e-9 {
		t.Fatalf("chat2 local calibration = %v, want 0.8", cal)
	}
}
