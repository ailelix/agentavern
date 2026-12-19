package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
)

func TestScopedVariablesAndOptimisticLocking(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	// Absent returns ("{}", 0, nil).
	raw, rev, err := s.GetScopedVariables(ctx, "extension", 0, "ext-a")
	if err != nil {
		t.Fatalf("GetScopedVariables absent: %v", err)
	}
	if string(raw) != "{}" || rev != 0 {
		t.Fatalf("expected ({}, 0), got (%s, %d)", raw, rev)
	}

	// Expecting revision 1 when absent fails with ErrRevisionConflict.
	rev1 := int64(1)
	if _, err := s.PutScopedVariables(ctx, "extension", 0, "ext-a", json.RawMessage(`{"x":1}`), &rev1); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict on absent row with expected=1, got %v", err)
	}

	// Expecting revision 0 when absent creates row with revision 1.
	rev0 := int64(0)
	gotRev, err := s.PutScopedVariables(ctx, "extension", 0, "ext-a", json.RawMessage(`{"x":1}`), &rev0)
	if err != nil || gotRev != 1 {
		t.Fatalf("expected create rev=1, got rev=%d err=%v", gotRev, err)
	}

	// Distinct scope_key is completely isolated.
	gotRevB, err := s.PutScopedVariables(ctx, "extension", 0, "ext-b", json.RawMessage(`{"y":2}`), nil)
	if err != nil || gotRevB != 1 {
		t.Fatalf("expected ext-b rev=1, got rev=%d err=%v", gotRevB, err)
	}

	// Stale revision fails with ErrRevisionConflict.
	if _, err := s.PutScopedVariables(ctx, "extension", 0, "ext-a", json.RawMessage(`{"x":2}`), &rev0); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict on stale expected=0, got %v", err)
	}

	// Matching revision updates and increments revision to 2.
	gotRev, err = s.PutScopedVariables(ctx, "extension", 0, "ext-a", json.RawMessage(`{"x":2}`), &rev1)
	if err != nil || gotRev != 2 {
		t.Fatalf("expected update rev=2, got rev=%d err=%v", gotRev, err)
	}

	raw, rev, err = s.GetScopedVariables(ctx, "extension", 0, "ext-a")
	if err != nil || rev != 2 || string(raw) != `{"x":2}` {
		t.Fatalf("unexpected ext-a after update: (%s, %d, %v)", raw, rev, err)
	}

	// Backwards-compatible GetVariables / PutVariables use scope_key="".
	if err := s.PutVariables(ctx, "global", 0, json.RawMessage(`{"g":true}`)); err != nil {
		t.Fatalf("PutVariables: %v", err)
	}
	gRaw, err := s.GetVariables(ctx, "global", 0)
	if err != nil || string(gRaw) != `{"g":true}` {
		t.Fatalf("GetVariables: (%s, %v)", gRaw, err)
	}
	_, gRev, err := s.GetScopedVariables(ctx, "global", 0, "")
	if err != nil || gRev != 1 {
		t.Fatalf("expected global scope_key='' rev=1, got %d err=%v", gRev, err)
	}
}

func TestMessageCompatVarsAndBranchCopy(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	ch := &model.Character{Name: "Char", FirstMes: "Hi"}
	if err := s.CreateCharacterGraph(ctx, &CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chatObj := &model.Chat{CharacterID: ch.ID, Title: "T"}
	if err := s.CreateChat(ctx, chatObj); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	m0 := &model.Message{ChatID: chatObj.ID, Role: "assistant", Content: "m0", Status: "committed"}
	if err := s.AppendMessage(ctx, m0); err != nil {
		t.Fatalf("AppendMessage m0: %v", err)
	}
	if _, err := s.PutScopedVariables(ctx, "chat", chatObj.ID, "", json.RawMessage(`{"base":1}`), nil); err != nil {
		t.Fatalf("PutScopedVariables chat base: %v", err)
	}
	if _, err := s.PutScopedVariables(ctx, "chat", chatObj.ID, "extra", json.RawMessage(`{"k":"v"}`), nil); err != nil {
		t.Fatalf("PutScopedVariables chat extra: %v", err)
	}

	raw, err := s.GetMessageCompatVars(ctx, m0.ID)
	if err != nil || string(raw) != "{}" {
		t.Fatalf("expected empty compat vars {}, got %s (err=%v)", raw, err)
	}

	if err := s.PutMessageCompatVars(ctx, m0.ID, json.RawMessage(`{"pt_flag":true,"stat":5}`)); err != nil {
		t.Fatalf("PutMessageCompatVars: %v", err)
	}
	raw, err = s.GetMessageCompatVars(ctx, m0.ID)
	if err != nil || string(raw) != `{"pt_flag":true,"stat":5}` {
		t.Fatalf("unexpected compat vars: %s (err=%v)", raw, err)
	}

	// Updating message content must preserve CompatVars.
	if err := s.UpdateMessageContent(ctx, m0.ID, "m0 edited"); err != nil {
		t.Fatalf("UpdateMessageContent: %v", err)
	}
	raw, err = s.GetMessageCompatVars(ctx, m0.ID)
	if err != nil || string(raw) != `{"pt_flag":true,"stat":5}` {
		t.Fatalf("expected compat vars preserved after edit, got %s (err=%v)", raw, err)
	}

	// BranchChat must copy CompatVars and all chat ScopedVariables (with revision reset to 1).
	branched, err := s.BranchChat(ctx, m0.ID)
	if err != nil {
		t.Fatalf("BranchChat: %v", err)
	}
	brMsgs, err := s.Branch(ctx, *branched.CurrentLeafID)
	if err != nil || len(brMsgs) != 1 {
		t.Fatalf("Branch: %+v err=%v", brMsgs, err)
	}
	if string(brMsgs[0].CompatVars) != `{"pt_flag":true,"stat":5}` {
		t.Fatalf("expected copied CompatVars on branch, got %s", brMsgs[0].CompatVars)
	}
	bRaw, bRev, err := s.GetScopedVariables(ctx, "chat", branched.ID, "extra")
	if err != nil || string(bRaw) != `{"k":"v"}` || bRev != 1 {
		t.Fatalf("expected copied chat extra scoped var rev=1, got (%s, %d, %v)", bRaw, bRev, err)
	}
}

func TestUpdateLoreEntryPersistsPositionSourceUIDAndSTConfig(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	lb := &model.Lorebook{Name: "Book"}
	entry := model.LoreEntry{
		SourceUID: 1,
		Title:     "Entry",
		Content:   "Body",
		Enabled:   true,
		Zone:      "search",
		Position:  0,
	}
	if err := s.CreateLorebook(ctx, lb, []model.LoreEntry{entry}); err != nil {
		t.Fatalf("CreateLorebook: %v", err)
	}
	entries, err := s.ListLoreEntries(ctx, lb.ID)
	if err != nil || len(entries) != 1 {
		t.Fatalf("ListLoreEntries: %+v err=%v", entries, err)
	}

	depth := 3
	prob := 75
	useRegex := true
	delayRec := 2
	target := entries[0]
	target.Position = 4
	target.SourceUID = 99
	target.STConfig = &model.LoreSTConfig{
		Depth:               &depth,
		Probability:         &prob,
		UseRegex:            &useRegex,
		DelayUntilRecursion: &delayRec,
		Group:               "grp",
		Extra:               map[string]any{"vendor": "ok"},
	}
	if err := s.UpdateLoreEntry(ctx, &target); err != nil {
		t.Fatalf("UpdateLoreEntry: %v", err)
	}

	reloaded, err := s.GetLoreEntry(ctx, target.ID)
	if err != nil {
		t.Fatalf("GetLoreEntry: %v", err)
	}
	if reloaded.Position != 4 || reloaded.SourceUID != 99 {
		t.Fatalf("expected position=4 source_uid=99, got position=%d source_uid=%d", reloaded.Position, reloaded.SourceUID)
	}
	if reloaded.STConfig == nil || reloaded.STConfig.Depth == nil || *reloaded.STConfig.Depth != 3 ||
		reloaded.STConfig.Probability == nil || *reloaded.STConfig.Probability != 75 ||
		reloaded.STConfig.UseRegex == nil || !*reloaded.STConfig.UseRegex ||
		reloaded.STConfig.DelayUntilRecursion == nil || *reloaded.STConfig.DelayUntilRecursion != 2 ||
		reloaded.STConfig.Group != "grp" || reloaded.STConfig.Extra["vendor"] != "ok" {
		t.Fatalf("unexpected STConfig after UpdateLoreEntry: %+v", reloaded.STConfig)
	}

	// Clearing STConfig to nil persists cleanly.
	reloaded.STConfig = nil
	if err := s.UpdateLoreEntry(ctx, reloaded); err != nil {
		t.Fatalf("UpdateLoreEntry clear STConfig: %v", err)
	}
	cleared, err := s.GetLoreEntry(ctx, target.ID)
	if err != nil {
		t.Fatalf("GetLoreEntry cleared: %v", err)
	}
	if cleared.STConfig != nil {
		t.Fatalf("expected nil STConfig after clear, got %+v", cleared.STConfig)
	}
}
