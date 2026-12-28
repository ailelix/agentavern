package memory_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func seedCompactionChain(t *testing.T, st *store.Store, db *gorm.DB, chatObj *model.Chat, turns int) []*model.Message {
	t.Helper()
	ctx := context.Background()
	cur, err := st.GetChat(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	parent := cur.CurrentLeafID
	var msgs []*model.Message
	for i := 0; i < turns; i++ {
		u := &model.Message{
			ChatID:   chatObj.ID,
			ParentID: parent,
			Role:     "user",
			Content:  model.LongText(strings.Repeat("问", 100)),
			Status:   "committed",
		}
		if err := db.Create(u).Error; err != nil {
			t.Fatalf("create user %d: %v", i, err)
		}
		a := &model.Message{
			ChatID:   chatObj.ID,
			ParentID: &u.ID,
			Role:     "assistant",
			Content:  model.LongText(strings.Repeat("答", 100)),
			Status:   "committed",
		}
		if err := db.Create(a).Error; err != nil {
			t.Fatalf("create assistant %d: %v", i, err)
		}
		parent = &a.ID
		msgs = append(msgs, u, a)
	}
	if err := st.SetCurrentLeaf(ctx, chatObj.ID, parent); err != nil {
		t.Fatalf("SetCurrentLeaf: %v", err)
	}
	return msgs
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func assertNoOrphanMemoryVersions(t *testing.T, db *gorm.DB, chatID uint64) {
	t.Helper()
	var orphans int64
	if err := db.Raw(`
		SELECT COUNT(*) FROM memory_versions mv
		WHERE mv.chat_id = ?
		  AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.memory_version_id = mv.id)
	`, chatID).Scan(&orphans).Error; err != nil {
		t.Fatalf("query orphan memory versions: %v", err)
	}
	if orphans != 0 {
		t.Fatalf("expected 0 orphan memory_versions, got %d", orphans)
	}
}

func TestLatestMemorySeparatesMissingMessageFromNoMemory(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	msgs := seedCompactionChain(t, st, db, chatObj, 2)
	leaf := msgs[len(msgs)-1].ID

	// Existing branch with no memory -> gorm.ErrRecordNotFound (not ErrMessageNotFound).
	_, err := st.LatestMemoryOnBranch(ctx, leaf)
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expected gorm.ErrRecordNotFound for empty memory, got %v", err)
	}
	if errors.Is(err, store.ErrMessageNotFound) {
		t.Fatalf("empty memory must not match ErrMessageNotFound, got %v", err)
	}

	// Missing leaf message -> ErrMessageNotFound (not gorm.ErrRecordNotFound).
	if err := db.Delete(&model.Message{}, leaf).Error; err != nil {
		t.Fatalf("delete leaf: %v", err)
	}
	_, err = st.LatestMemoryOnBranch(ctx, leaf)
	if !errors.Is(err, store.ErrMessageNotFound) {
		t.Fatalf("expected ErrMessageNotFound for deleted leaf, got %v", err)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("deleted leaf must not match gorm.ErrRecordNotFound, got %v", err)
	}

	// Same contract for LatestAnyMemoryOnBranch when an ancestor is missing.
	parentID := *msgs[len(msgs)-1].ParentID
	grandParentID := *msgs[len(msgs)-2].ParentID
	if err := db.Delete(&model.Message{}, grandParentID).Error; err != nil {
		t.Fatalf("delete ancestor: %v", err)
	}
	_, err = st.LatestAnyMemoryOnBranch(ctx, parentID)
	if !errors.Is(err, store.ErrMessageNotFound) {
		t.Fatalf("expected ErrMessageNotFound for missing ancestor, got %v", err)
	}
}

func TestCompactionLeafDeletedMidRun(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	msgs := seedCompactionChain(t, st, db, chatObj, 20)
	leaf := msgs[len(msgs)-1].ID

	var calls atomic.Int32
	c := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		n := calls.Add(1)
		if n == 1 {
			if err := db.Delete(&model.Message{}, leaf).Error; err != nil {
				t.Fatalf("delete leaf mid-run: %v", err)
			}
		}
		if n > 5 {
			t.Fatalf("compaction looped after leaf deletion (%d calls)", n)
		}
		return streamTextOnce(fixedMemoryJSON("stale", 0, 1))
	})
	c.Target = &llm.Target{Model: "fake-mem"}
	c.KeepTokens, c.ChunkTokens = 1000, 600

	if err := c.MaybeCompact(ctx, chatObj.ID); err != nil {
		t.Fatalf("MaybeCompact should finish cleanly after leaf delete, got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 LLM call, got %d", calls.Load())
	}
	var mvCnt int64
	db.Model(&model.MemoryVersion{}).Where("chat_id = ?", chatObj.ID).Count(&mvCnt)
	if mvCnt != 0 {
		t.Fatalf("expected 0 memory_versions after leaf delete, got %d", mvCnt)
	}
	assertNoOrphanMemoryVersions(t, db, chatObj.ID)
}

func TestCompactionMessageEditedMidRun(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	msgs := seedCompactionChain(t, st, db, chatObj, 6)
	targetMsg := msgs[0]

	var calls atomic.Int32
	c := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		if calls.Add(1) == 1 {
			if err := st.UpdateMessageContent(ctx, targetMsg.ID, model.LongText(strings.Repeat("改", 100))); err != nil {
				t.Fatalf("edit message mid-run: %v", err)
			}
		}
		return streamTextOnce(fixedMemoryJSON("stale-edit", 0, 1))
	})
	c.Target = &llm.Target{Model: "fake-mem"}
	c.KeepTokens, c.ChunkTokens = 300, 200

	if err := c.MaybeCompact(ctx, chatObj.ID); err != nil {
		t.Fatalf("MaybeCompact: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 LLM call, got %d", calls.Load())
	}
	var mvCnt int64
	db.Model(&model.MemoryVersion{}).Where("chat_id = ?", chatObj.ID).Count(&mvCnt)
	if mvCnt != 0 {
		t.Fatalf("expected 0 stale memory_versions after edit, got %d", mvCnt)
	}
	assertNoOrphanMemoryVersions(t, db, chatObj.ID)
}

func TestCompactionSwipeSwitchedMidRun(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	msgs := seedCompactionChain(t, st, db, chatObj, 6)

	// Create an alternate swipe branch under the first user message (before the compaction anchor).
	alt := &model.Message{
		ChatID:   chatObj.ID,
		ParentID: &msgs[0].ID,
		Role:     "assistant",
		Content:  "另一条分歧回复",
		Status:   "committed",
	}
	if err := db.Create(alt).Error; err != nil {
		t.Fatalf("create alt swipe: %v", err)
	}

	var calls atomic.Int32
	c := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		if calls.Add(1) == 1 {
			if err := st.SetCurrentLeaf(ctx, chatObj.ID, &alt.ID); err != nil {
				t.Fatalf("switch swipe mid-run: %v", err)
			}
		}
		return streamTextOnce(fixedMemoryJSON("stale-swipe", 0, 1))
	})
	c.Target = &llm.Target{Model: "fake-mem"}
	c.KeepTokens, c.ChunkTokens = 300, 200

	if err := c.MaybeCompact(ctx, chatObj.ID); err != nil {
		t.Fatalf("MaybeCompact: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 LLM call, got %d", calls.Load())
	}
	var mvCnt int64
	db.Model(&model.MemoryVersion{}).Where("chat_id = ?", chatObj.ID).Count(&mvCnt)
	if mvCnt != 0 {
		t.Fatalf("expected 0 stale memory_versions after swipe switch, got %d", mvCnt)
	}
	assertNoOrphanMemoryVersions(t, db, chatObj.ID)
}

func TestCompactionMessageHiddenMidRun(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	msgs := seedCompactionChain(t, st, db, chatObj, 6)
	hidden := true

	var calls atomic.Int32
	c := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		if calls.Add(1) == 1 {
			if _, err := st.UpdateMessageMeta(ctx, msgs[1].ID, nil, &hidden, nil); err != nil {
				t.Fatalf("hide message mid-run: %v", err)
			}
		}
		return streamTextOnce(fixedMemoryJSON("stale-hide", 0, 1))
	})
	c.Target = &llm.Target{Model: "fake-mem"}
	c.KeepTokens, c.ChunkTokens = 300, 200

	if err := c.MaybeCompact(ctx, chatObj.ID); err != nil {
		t.Fatalf("MaybeCompact: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 LLM call, got %d", calls.Load())
	}
	var mvCnt int64
	db.Model(&model.MemoryVersion{}).Where("chat_id = ?", chatObj.ID).Count(&mvCnt)
	if mvCnt != 0 {
		t.Fatalf("expected 0 stale memory_versions after hide, got %d", mvCnt)
	}
	assertNoOrphanMemoryVersions(t, db, chatObj.ID)
}

func TestCompactionChatDeletedMidRun(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	seedCompactionChain(t, st, db, chatObj, 6)

	var calls atomic.Int32
	c := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		if calls.Add(1) == 1 {
			if err := st.DeleteChat(ctx, chatObj.ID); err != nil {
				t.Fatalf("delete chat mid-run: %v", err)
			}
		}
		return streamTextOnce(fixedMemoryJSON("stale-chat-del", 0, 1))
	})
	c.Target = &llm.Target{Model: "fake-mem"}
	c.KeepTokens, c.ChunkTokens = 300, 200

	if err := c.MaybeCompact(ctx, chatObj.ID); err != nil {
		t.Fatalf("MaybeCompact after chat delete should not error, got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 LLM call, got %d", calls.Load())
	}
	var mvCnt int64
	db.Model(&model.MemoryVersion{}).Where("chat_id = ?", chatObj.ID).Count(&mvCnt)
	if mvCnt != 0 {
		t.Fatalf("expected 0 orphan memory_versions after chat delete, got %d", mvCnt)
	}
}

func TestEveryReplyPendingSaveAndPromoteDiscardOnChange(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	_ = st.PutSetting(ctx, store.SettingMemoryUpdateMode, "every_reply")
	msgs := seedCompactionChain(t, st, db, chatObj, 4)
	lastAsst := msgs[len(msgs)-1]

	// 1. Edit last assistant while pending memory_update is in flight -> pending row discarded.
	var calls atomic.Int32
	c := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		calls.Add(1)
		if err := st.UpdateMessageContent(ctx, lastAsst.ID, model.LongText("已修改的回复内容")); err != nil {
			t.Fatalf("edit assistant mid-update: %v", err)
		}
		return streamTextOnce(fixedMemoryJSON("stale-pending", 0, 1))
	})
	c.Target = &llm.Target{Model: "fake-mem"}
	c.KeepTokens, c.ChunkTokens = 2000, 2000

	if err := c.ProcessAfterTurn(ctx, chatObj.ID, lastAsst.ID); err != nil {
		t.Fatalf("ProcessAfterTurn: %v", err)
	}
	var mvCnt int64
	db.Model(&model.MemoryVersion{}).Where("chat_id = ?", chatObj.ID).Count(&mvCnt)
	if mvCnt != 0 {
		t.Fatalf("expected 0 pending memory_versions after edit mid-flight, got %d", mvCnt)
	}
	assertNoOrphanMemoryVersions(t, db, chatObj.ID)

	// 2. Promotion check discards cleanly if anchor is no longer on the active branch.
	pending := &model.MemoryVersion{
		ChatID:          chatObj.ID,
		AnchorMessageID: lastAsst.ID,
		Pending:         true,
		Abstract:        "pending-v1",
	}
	if err := st.SaveMemoryVersion(ctx, pending); err != nil {
		t.Fatalf("SaveMemoryVersion: %v", err)
	}
	if err := st.UpdateMessageMemoryVersion(ctx, lastAsst.ID, &pending.ID); err != nil {
		t.Fatalf("UpdateMessageMemoryVersion: %v", err)
	}
	committed, err := st.SaveAndLinkMemoryVersion(ctx, &model.MemoryVersion{
		ChatID:   chatObj.ID,
		Pending:  false,
		Abstract: "promoted",
	}, store.MemoryCommitCheck{
		AnchorMsgID:       999999,
		SourcePendingMVID: &pending.ID,
	})
	if err != nil {
		t.Fatalf("SaveAndLinkMemoryVersion: %v", err)
	}
	if committed {
		t.Fatalf("expected promotion to be discarded for missing anchor")
	}
	assertNoOrphanMemoryVersions(t, db, chatObj.ID)
}

func TestCompactionMaxChunksBound(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	seedCompactionChain(t, st, db, chatObj, memory.MaxChunksPerJob+10)

	var calls atomic.Int32
	c := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		calls.Add(1)
		return streamTextOnce(fixedMemoryJSON("chunk", 0, 1))
	})
	c.Target = &llm.Target{Model: "fake-mem"}
	c.KeepTokens, c.ChunkTokens = 50, 150

	err := c.MaybeCompact(ctx, chatObj.ID)
	if err == nil || !strings.Contains(err.Error(), "max chunks") {
		t.Fatalf("expected max chunks error, got %v", err)
	}
	if int(calls.Load()) != memory.MaxChunksPerJob {
		t.Fatalf("expected exactly %d calls, got %d", memory.MaxChunksPerJob, calls.Load())
	}
	assertNoOrphanMemoryVersions(t, db, chatObj.ID)
}

func TestCompactionConcurrentWritersLeaveNoOrphans(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	if sqlDB, err := db.DB(); err == nil {
		// Match internal/db's single-connection SQLite pool.
		sqlDB.SetMaxOpenConns(1)
	}
	seedCompactionChain(t, st, db, chatObj, 8)

	bothEntered := make(chan struct{})
	release := make(chan struct{})
	var entered atomic.Int32

	makeComp := func(label string) *memory.Compactor {
		c := memory.NewCompactor(st, discardLogger(), func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
			if entered.Add(1) == 2 {
				close(bothEntered)
			}
			select {
			case <-release:
			case <-ctx.Done():
			}
			return streamTextOnce(fixedMemoryJSON(label, 0, 1))
		})
		c.Target = &llm.Target{Model: "fake-mem"}
		c.KeepTokens, c.ChunkTokens = 300, 200
		return c
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		errs[0] = makeComp("worker-a").MaybeCompact(ctx, chatObj.ID)
	}()
	go func() {
		defer wg.Done()
		errs[1] = makeComp("worker-b").MaybeCompact(ctx, chatObj.ID)
	}()
	<-bothEntered
	close(release)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("worker %d err: %v", i, err)
		}
	}
	var mvs []model.MemoryVersion
	if err := db.Where("chat_id = ?", chatObj.ID).Order("id asc").Find(&mvs).Error; err != nil {
		t.Fatalf("query memory_versions: %v", err)
	}
	if len(mvs) == 0 {
		t.Fatalf("expected at least 1 committed memory_version")
	}
	seenAnchor := make(map[uint64]bool, len(mvs))
	for _, mv := range mvs {
		if seenAnchor[mv.AnchorMessageID] {
			t.Fatalf("duplicate memory_version on anchor %d from concurrent race: %+v", mv.AnchorMessageID, mvs)
		}
		seenAnchor[mv.AnchorMessageID] = true
	}
	assertNoOrphanMemoryVersions(t, db, chatObj.ID)
}
