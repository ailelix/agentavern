package memory_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
)

func TestSelectMemoryVersionScenarios(t *testing.T) {
	// Build a 10-turn branch (20 messages), each message ~1000 CJK tokens (1000 chars).
	makeBranch := func(n int) []model.Message {
		out := make([]model.Message, 0, n*2)
		for i := 0; i < n; i++ {
			idU := uint64(i*2 + 1)
			idA := uint64(i*2 + 2)
			out = append(out,
				model.Message{ID: idU, Role: "user", Content: model.LongText(strings.Repeat("问", 1000))},
				model.Message{ID: idA, Role: "assistant", Content: model.LongText(strings.Repeat("答", 1000))},
			)
		}
		return out
	}

	branch := makeBranch(10) // total raw = 20,000 tokens
	mv1 := &model.MemoryVersion{ID: 1, AnchorMessageID: branch[7].ID, Abstract: "v1"}
	mv2 := &model.MemoryVersion{ID: 2, AnchorMessageID: branch[13].ID, Abstract: "v2"}
	branch[7].MemoryVersionID = &mv1.ID
	branch[13].MemoryVersionID = &mv2.ID
	committed := []*model.MemoryVersion{mv1, mv2}

	ratios := memory.Ratios{Compact: 0.65, Keep: 0.35} // midpoint = 0.50
	fixedFor := func(mv *model.MemoryVersion) int {
		if mv == nil {
			return 0
		}
		return 1000
	}

	// 1. Delete before mv2 anchor (only mv1 remains on branch) -> falls back to mv1.
	shortBefore := branch[:10] // 10,000 tokens, mv1 at index 7 (raw after mv1 = 2,000)
	prevID2 := mv2.ID
	resBefore := memory.SelectMemoryVersion(memory.SelectVersionInput{
		Branch:         shortBefore,
		Committed:      []*model.MemoryVersion{mv1},
		Model:          "m",
		ContextWindow:  10000, // compact=6500, midpoint=5000, keep=3500
		Ratios:         ratios,
		AnchorRun:      &model.AgentRun{Model: "m", MemoryVersionID: &prevID2},
		AnchorUserIdx:  -1,
		FixedTokensFor: fixedFor,
	})
	if resBefore.Memory == nil || resBefore.Memory.ID != mv1.ID {
		t.Fatalf("delete before anchor: got %+v, want mv1", resBefore.Memory)
	}

	// 2. Delete just after mv2 anchor (15,000 raw, mv2 covers 14,000 -> T=2000 < midpoint=5000).
	// Wait: with window=10,000 -> nil=15k(>5k), mv1=1000+8000=9k(>5k) -> keep mv2!
	// With window=20,000 (midpoint=10,000) -> mv1=1000+8000=9000 <= 10000 -> expands back to mv1!
	justAfter := branch[:16] // 16,000 raw; after mv1 (idx 7) = 8,000; after mv2 (idx 13) = 2,000
	resAfter := memory.SelectMemoryVersion(memory.SelectVersionInput{
		Branch:         justAfter,
		Committed:      committed,
		Model:          "m",
		ContextWindow:  20000, // midpoint=10,000
		Ratios:         ratios,
		AnchorRun:      &model.AgentRun{Model: "m", MemoryVersionID: &prevID2},
		AnchorUserIdx:  -1,
		FixedTokensFor: fixedFor,
	})
	if resAfter.Memory == nil || resAfter.Memory.ID != mv1.ID {
		t.Fatalf("delete just after anchor: got %+v, want expand to mv1", resAfter.Memory)
	}

	// 3. Switch to larger model (W=50,000, midpoint=25,000): nil (20,000) <= 25,000 -> expands to nil!
	resLarge := memory.SelectMemoryVersion(memory.SelectVersionInput{
		Branch:         branch,
		Committed:      committed,
		Model:          "big",
		ContextWindow:  50000,
		Ratios:         ratios,
		AnchorRun:      &model.AgentRun{Model: "small", MemoryVersionID: &prevID2},
		AnchorUserIdx:  -1,
		FixedTokensFor: fixedFor,
	})
	if resLarge.Memory != nil {
		t.Fatalf("switch to larger model: got mv=%d, want nil (full verbatim)", resLarge.Memory.ID)
	}

	// 4. Switch to smaller model (W=15,000, compact=9750): starting at mv1 (T=1000+12000=13000 > 9750) -> advances to mv2 (T=7000 <= 9750).
	prevID1 := mv1.ID
	resSmall := memory.SelectMemoryVersion(memory.SelectVersionInput{
		Branch:         branch,
		Committed:      committed,
		Model:          "small",
		ContextWindow:  15000,
		Ratios:         ratios,
		AnchorRun:      &model.AgentRun{Model: "big", MemoryVersionID: &prevID1},
		AnchorUserIdx:  -1,
		FixedTokensFor: fixedFor,
	})
	if resSmall.Memory == nil || resSmall.Memory.ID != mv2.ID {
		t.Fatalf("switch to smaller model: got %+v, want mv2", resSmall.Memory)
	}

	// 5. Switch small -> back to large (W=50,000) recovers nil (raw history preserved).
	resBack := memory.SelectMemoryVersion(memory.SelectVersionInput{
		Branch:         branch,
		Committed:      committed,
		Model:          "big",
		ContextWindow:  50000,
		Ratios:         ratios,
		AnchorRun:      &model.AgentRun{Model: "small", MemoryVersionID: &prevID2},
		AnchorUserIdx:  -1,
		FixedTokensFor: fixedFor,
	})
	if resBack.Memory != nil {
		t.Fatalf("switch back to large: got mv=%d, want nil", resBack.Memory.ID)
	}

	// 6. Hysteresis: when current T is in [midpoint, compactTrigger] (e.g. 50%-65%), keep current version (no ping-pong).
	// For mv1 on branch (13,000 tokens), W=22,000 -> midpoint=11,000, compact=14,300 -> 13,000 stays on mv1!
	resHyst := memory.SelectMemoryVersion(memory.SelectVersionInput{
		Branch:         branch,
		Committed:      committed,
		Model:          "m",
		ContextWindow:  22000,
		Ratios:         ratios,
		AnchorRun:      &model.AgentRun{Model: "m", MemoryVersionID: &prevID1},
		AnchorUserIdx:  -1,
		FixedTokensFor: fixedFor,
	})
	if resHyst.Memory == nil || resHyst.Memory.ID != mv1.ID || resHyst.Changed {
		t.Fatalf("hysteresis band: got mv=%+v changed=%v, want unchanged mv1", resHyst.Memory, resHyst.Changed)
	}
}

func TestSplitTextForBudgetAndOversizedMessageFold(t *testing.T) {
	// SplitTextForBudget must stay valid UTF-8 and respect paragraph boundaries.
	para := strings.Repeat("段", 200)
	full := para + "\n\n" + para + "\n\n" + para
	parts := memory.SplitTextForBudget(full, 250)
	if len(parts) < 3 {
		t.Fatalf("expected >= 3 split parts, got %d", len(parts))
	}
	var joined strings.Builder
	for _, p := range parts {
		if !utf8.ValidString(p) {
			t.Fatalf("split produced invalid UTF-8")
		}
		joined.WriteString(p)
	}
	if joined.String() != full {
		t.Fatalf("rejoined text differs from original")
	}

	// Oversized single message is split and folded sequentially before committing on anchor.
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	cur, _ := st.GetChat(ctx, chatObj.ID)
	bigText := strings.Repeat("长", 900)
	u1 := &model.Message{ChatID: chatObj.ID, ParentID: cur.CurrentLeafID, Role: "user", Content: model.LongText(bigText), Status: "committed"}
	_ = st.AppendMessage(ctx, u1)
	a1 := &model.Message{ChatID: chatObj.ID, ParentID: &u1.ID, Role: "assistant", Content: "短回复", Status: "committed"}
	_ = st.AppendMessage(ctx, a1)
	// Keep last complete turn verbatim.
	u2 := &model.Message{ChatID: chatObj.ID, ParentID: &a1.ID, Role: "user", Content: "最新问题", Status: "committed"}
	_ = st.AppendMessage(ctx, u2)
	a2 := &model.Message{ChatID: chatObj.ID, ParentID: &u2.ID, Role: "assistant", Content: "最新回复", Status: "committed"}
	_ = st.AppendMessage(ctx, a2)

	var calls atomic.Int32
	c := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		n := calls.Add(1)
		return streamTextOnce(fixedMemoryJSON(fmt.Sprintf("folded-%d", n), 0, 1))
	})
	c.Target = &llm.Target{Model: "small-bg"}
	c.SystemPrompt = "s"
	c.ChatModel = "big-chat"
	c.ContextWindow = 2000
	c.Ratios = memory.Ratios{Compact: 0.65, Keep: 0.35}
	// Budget: 2000 - (500 + 200) - ~50 - ~512 ≈ ~738 -> wait: set maxOut=100, window=1500 -> reserve=250, budget≈680.
	c.CompactorContextWindow = 1400
	c.CompactorMaxOutputTokens = 100

	if _, err := c.CompactToTarget(ctx, chatObj.ID, 100); err != nil {
		t.Fatalf("CompactToTarget: %v", err)
	}
	if calls.Load() < 3 {
		t.Fatalf("expected greeting + split oversized message (>=3 calls), got %d", calls.Load())
	}
	var mvCnt int64
	db.Model(&model.MemoryVersion{}).Where("chat_id = ?", chatObj.ID).Count(&mvCnt)
	if mvCnt != 2 {
		t.Fatalf("expected 2 committed MemoryVersions (greeting, then folded oversized chunk), got %d", mvCnt)
	}
	assertNoOrphanMemoryVersions(t, db, chatObj.ID)
}

func TestCompactToTargetInterruptAndResume(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	seedCompactionChain(t, st, db, chatObj, 8)

	runCtx, cancel := context.WithCancel(ctx)
	var firstCalls atomic.Int32
	c1 := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		n := firstCalls.Add(1)
		if n == 2 {
			cancel()
			return nil, context.Canceled
		}
		return streamTextOnce(fixedMemoryJSON(fmt.Sprintf("chunk-%d", n), 0, 1))
	})
	c1.Target = &llm.Target{Model: "fake-bg"}
	c1.ChatModel = "fake-chat"
	c1.ContextWindow = 1000
	c1.Ratios = memory.Ratios{Compact: 0.65, Keep: 0.35}
	c1.FixedTokens = 100

	chunks1, err := c1.CompactToTarget(runCtx, chatObj.ID, 350)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on interrupt, got %v", err)
	}
	if chunks1 != 1 {
		t.Fatalf("expected chunk 1 persisted before cancel, got %d", chunks1)
	}
	mvAfterFirst, err := st.LatestMemoryOnBranch(ctx, *mustGetLeaf(t, st, chatObj.ID))
	if err != nil {
		t.Fatalf("expected saved memory after interrupted run: %v", err)
	}
	if mvAfterFirst.Abstract != "chunk-1" {
		t.Fatalf("saved abstract = %q, want chunk-1", mvAfterFirst.Abstract)
	}

	// Resume: must NOT re-compact chunk 1; must advance strictly past mvAfterFirst's anchor.
	var secondCalls atomic.Int32
	c2 := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		n := secondCalls.Add(1)
		if n == 1 && !strings.Contains(req.Messages[1].Parts[0].Text, "chunk-1") {
			t.Fatalf("resumed compaction did not start from saved chunk-1")
		}
		return streamTextOnce(fixedMemoryJSON(fmt.Sprintf("resume-%d", n), 0, 1))
	})
	c2.Target = &llm.Target{Model: "fake-bg"}
	c2.ChatModel = "fake-chat"
	c2.ContextWindow = 1000
	c2.Ratios = memory.Ratios{Compact: 0.65, Keep: 0.35}
	c2.FixedTokens = 100

	chunks2, err := c2.CompactToTarget(ctx, chatObj.ID, 350)
	if err != nil {
		t.Fatalf("resumed CompactToTarget failed: %v", err)
	}
	if chunks2 == 0 {
		t.Fatalf("expected resume to compact remaining chunks")
	}
	assertNoOrphanMemoryVersions(t, db, chatObj.ID)
}

func TestCompactBranchToTargetForceAtLeastOne(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	seedCompactionChain(t, st, db, chatObj, 4)

	var calls atomic.Int32
	c := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		n := calls.Add(1)
		return streamTextOnce(fixedMemoryJSON(fmt.Sprintf("forced-%d", n), 0, 1))
	})
	c.Target = &llm.Target{Model: "fake-bg"}
	c.ChatModel = "fake-chat"
	// Huge window so estimated T is far below keepTarget.
	c.ContextWindow = 100000
	c.Ratios = memory.Ratios{Compact: 0.65, Keep: 0.35}
	c.FixedTokens = 100

	// Without forceAtLeastOne, 0 chunks are compacted.
	chunks0, err := c.CompactBranchToTarget(ctx, chatObj.ID, 0, 35000, false)
	if err != nil {
		t.Fatalf("CompactBranchToTarget(false): %v", err)
	}
	if chunks0 != 0 || calls.Load() != 0 {
		t.Fatalf("expected 0 chunks without force, got chunks=%d calls=%d", chunks0, calls.Load())
	}

	// With forceAtLeastOne, exactly 1 chunk is compacted despite T <= target.
	chunks1, err := c.CompactBranchToTarget(ctx, chatObj.ID, 0, 35000, true)
	if err != nil {
		t.Fatalf("CompactBranchToTarget(true): %v", err)
	}
	if chunks1 != 1 || calls.Load() != 1 {
		t.Fatalf("expected 1 chunk with force, got chunks=%d calls=%d", chunks1, calls.Load())
	}
	assertNoOrphanMemoryVersions(t, db, chatObj.ID)

	// Single complete turn only (no greeting): forceAtLeastOne must keep it verbatim and compact 0.
	st2, db2, _ := setupMemoryTest(t)
	char2 := &model.Character{Name: "NoGreet"}
	_ = db2.Create(char2).Error
	chat2 := &model.Chat{CharacterID: char2.ID, Title: "no-greet"}
	_ = st2.CreateChat(ctx, chat2)
	u := &model.Message{ChatID: chat2.ID, Role: "user", Content: "only u", Status: "committed"}
	_ = st2.AppendMessage(ctx, u)
	a := &model.Message{ChatID: chat2.ID, ParentID: &u.ID, Role: "assistant", Content: "only a", Status: "committed"}
	_ = st2.AppendMessage(ctx, a)

	var calls2 atomic.Int32
	c2 := memory.NewCompactor(st2, discardLogger(), func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		calls2.Add(1)
		return streamTextOnce(fixedMemoryJSON("should-not-run", 0, 1))
	})
	c2.Target = &llm.Target{Model: "fake-bg"}
	c2.ChatModel = "fake-chat"
	c2.ContextWindow = 100000
	c2.Ratios = memory.Ratios{Compact: 0.65, Keep: 0.35}
	chunksSingle, err := c2.CompactBranchToTarget(ctx, chat2.ID, 0, 35000, true)
	if err != nil {
		t.Fatalf("CompactBranchToTarget single turn: %v", err)
	}
	if chunksSingle != 0 || calls2.Load() != 0 {
		t.Fatalf("expected 0 chunks with only 1 complete turn, got chunks=%d calls=%d", chunksSingle, calls2.Load())
	}
}

func mustGetLeaf(t *testing.T, st storeReader, chatID uint64) *uint64 {
	t.Helper()
	ch, err := st.GetChat(context.Background(), chatID)
	if err != nil || ch.CurrentLeafID == nil {
		t.Fatalf("GetChat leaf: %v %v", ch, err)
	}
	return ch.CurrentLeafID
}

type storeReader interface {
	GetChat(ctx context.Context, id uint64) (*model.Chat, error)
}
