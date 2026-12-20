package store

import (
	"context"
	"testing"
	"time"

	"github.com/ailelix/AgenTavern/internal/model"
)

func TestUserProfileRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	p, err := s.GetUserProfile(ctx)
	if err != nil {
		t.Fatalf("GetUserProfile on empty db: %v", err)
	}
	if p == nil || p.Content != "" {
		t.Fatalf("expected empty UserProfile, got %+v", p)
	}

	const body = "## 用户自述\n喜欢慢热\n"
	if err := s.SaveUserProfileContent(ctx, body); err != nil {
		t.Fatalf("SaveUserProfileContent: %v", err)
	}
	p, err = s.GetUserProfile(ctx)
	if err != nil {
		t.Fatalf("GetUserProfile after save: %v", err)
	}
	if string(p.Content) != body {
		t.Fatalf("content = %q, want %q", p.Content, body)
	}

	now := time.Now().UTC().Truncate(time.Second)
	if err := s.TouchUserProfileRun(ctx, now); err != nil {
		t.Fatalf("TouchUserProfileRun: %v", err)
	}
	p, err = s.GetUserProfile(ctx)
	if err != nil {
		t.Fatalf("GetUserProfile after touch: %v", err)
	}
	if p.LastRunAt == nil || !p.LastRunAt.UTC().Truncate(time.Second).Equal(now) {
		t.Fatalf("LastRunAt = %v, want %v", p.LastRunAt, now)
	}
	if string(p.Content) != body {
		t.Fatalf("TouchUserProfileRun overwrote content: got %q", p.Content)
	}
}

func TestSignalsLifecycle(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	if err := s.SaveUserProfileContent(ctx, "## 偏好\n克制\n"); err != nil {
		t.Fatalf("SaveUserProfileContent: %v", err)
	}

	sigs := []*model.UserSignal{
		{Kind: "user_message", ChatID: 1, CharacterID: 10, MessageID: 100},
		{Kind: "swipe_choice", ChatID: 1, CharacterID: 10, MessageID: 101, RejectedIDs: []uint64{102, 103}},
		{Kind: "edit", ChatID: 1, CharacterID: 10, MessageID: 104, Before: "old", After: "new"},
	}
	for _, sig := range sigs {
		if err := s.AddUserSignal(ctx, sig); err != nil {
			t.Fatalf("AddUserSignal(%s): %v", sig.Kind, err)
		}
	}

	cnt, err := s.CountUnprocessedSignals(ctx)
	if err != nil {
		t.Fatalf("CountUnprocessedSignals: %v", err)
	}
	if cnt != 3 {
		t.Fatalf("count = %d, want 3", cnt)
	}

	batch, err := s.ListUnprocessedSignals(ctx, 2)
	if err != nil {
		t.Fatalf("ListUnprocessedSignals: %v", err)
	}
	if len(batch) != 2 {
		t.Fatalf("len(batch) = %d, want 2", len(batch))
	}
	if batch[0].ID != sigs[0].ID || batch[1].ID != sigs[1].ID {
		t.Fatalf("batch IDs = [%d, %d], want [%d, %d]", batch[0].ID, batch[1].ID, sigs[0].ID, sigs[1].ID)
	}
	if len(batch[1].RejectedIDs) != 2 || batch[1].RejectedIDs[0] != 102 || batch[1].RejectedIDs[1] != 103 {
		t.Fatalf("RejectedIDs = %v, want [102 103]", batch[1].RejectedIDs)
	}

	if err := s.MarkSignalsProcessed(ctx, []uint64{batch[0].ID, batch[1].ID}); err != nil {
		t.Fatalf("MarkSignalsProcessed: %v", err)
	}
	cnt, err = s.CountUnprocessedSignals(ctx)
	if err != nil {
		t.Fatalf("CountUnprocessedSignals after mark: %v", err)
	}
	if cnt != 1 {
		t.Fatalf("count = %d, want 1", cnt)
	}

	if err := s.ClearUserProfile(ctx); err != nil {
		t.Fatalf("ClearUserProfile: %v", err)
	}
	cnt, err = s.CountUnprocessedSignals(ctx)
	if err != nil {
		t.Fatalf("CountUnprocessedSignals after clear: %v", err)
	}
	if cnt != 3 {
		t.Fatalf("count after clear = %d, want 3", cnt)
	}
	p, err := s.GetUserProfile(ctx)
	if err != nil {
		t.Fatalf("GetUserProfile after clear: %v", err)
	}
	if p.Content != "" {
		t.Fatalf("content after clear = %q, want empty", p.Content)
	}
}

func TestClearUserProfileResetsSignals(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	if err := s.SaveUserProfileContent(ctx, "## 偏好\n克制\n"); err != nil {
		t.Fatalf("SaveUserProfileContent: %v", err)
	}
	sigs := []*model.UserSignal{
		{Kind: "user_message", ChatID: 1, CharacterID: 10, MessageID: 200},
		{Kind: "edit", ChatID: 1, CharacterID: 10, MessageID: 201, Before: "a", After: "b"},
		{Kind: "swipe_choice", ChatID: 1, CharacterID: 10, MessageID: 202},
	}
	for _, sig := range sigs {
		if err := s.AddUserSignal(ctx, sig); err != nil {
			t.Fatalf("AddUserSignal(%s): %v", sig.Kind, err)
		}
	}
	if err := s.MarkSignalsProcessed(ctx, []uint64{sigs[0].ID, sigs[1].ID}); err != nil {
		t.Fatalf("MarkSignalsProcessed: %v", err)
	}
	if err := s.ClearUserProfile(ctx); err != nil {
		t.Fatalf("ClearUserProfile: %v", err)
	}

	cnt, err := s.CountUnprocessedSignals(ctx)
	if err != nil {
		t.Fatalf("CountUnprocessedSignals: %v", err)
	}
	if cnt != 3 {
		t.Fatalf("CountUnprocessedSignals = %d, want 3", cnt)
	}
	p, err := s.GetUserProfile(ctx)
	if err != nil {
		t.Fatalf("GetUserProfile: %v", err)
	}
	if p.Content != "" {
		t.Fatalf("GetUserProfile().Content = %q, want empty", p.Content)
	}
	var total int64
	if err := s.db.Model(&model.UserSignal{}).Count(&total).Error; err != nil {
		t.Fatalf("count user_signals: %v", err)
	}
	if total != 3 {
		t.Fatalf("total user_signals = %d, want 3", total)
	}
}

func TestApplyScopeRejectsBadMode(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	ch := &model.Character{Name: "Alice"}
	if err := s.CreateCharacterGraph(ctx, &CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	c := &model.Chat{CharacterID: ch.ID, Title: "Chat 1"}
	if err := s.CreateChat(ctx, c); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	err := s.ApplyUserProfileScope(ctx,
		map[uint64]bool{ch.ID: true},
		map[uint64]string{c.ID: "maybe"},
	)
	if err == nil {
		t.Fatal("expected error for invalid chat mode, got nil")
	}

	gotCh, err := s.GetCharacter(ctx, ch.ID)
	if err != nil {
		t.Fatalf("GetCharacter: %v", err)
	}
	if gotCh.UserProfileEnabled {
		t.Fatal("character UserProfileEnabled should remain false after rollback")
	}
	gotChat, err := s.GetChat(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if gotChat.UserProfileMode != "" {
		t.Fatalf("chat UserProfileMode = %q, want empty after rollback", gotChat.UserProfileMode)
	}

	if err := s.ApplyUserProfileScope(ctx,
		map[uint64]bool{ch.ID: true},
		map[uint64]string{c.ID: "off"},
	); err != nil {
		t.Fatalf("ApplyUserProfileScope valid: %v", err)
	}
	gotCh, _ = s.GetCharacter(ctx, ch.ID)
	gotChat, _ = s.GetChat(ctx, c.ID)
	if !gotCh.UserProfileEnabled || gotChat.UserProfileMode != "off" {
		t.Fatalf("got enabled=%v mode=%q, want true/off", gotCh.UserProfileEnabled, gotChat.UserProfileMode)
	}
}

func TestBranchCopiesProfileFields(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	ch := &model.Character{Name: "Bob"}
	if err := s.CreateCharacterGraph(ctx, &CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	c := &model.Chat{
		CharacterID:         ch.ID,
		Title:               "Original",
		UserProfileMode:     "off",
		UserProfileSnapshot: "S",
	}
	if err := s.CreateChat(ctx, c); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	m0 := &model.Message{ChatID: c.ID, Role: "assistant", Content: "hi", Status: "committed"}
	if err := s.AppendMessage(ctx, m0); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}

	branched, err := s.BranchChat(ctx, m0.ID)
	if err != nil {
		t.Fatalf("BranchChat: %v", err)
	}
	if branched.UserProfileMode != "off" {
		t.Fatalf("branched UserProfileMode = %q, want %q", branched.UserProfileMode, "off")
	}
	if string(branched.UserProfileSnapshot) != "S" {
		t.Fatalf("branched UserProfileSnapshot = %q, want %q", branched.UserProfileSnapshot, "S")
	}

	// Also verify SetChatUserProfileSnapshot.
	if err := s.SetChatUserProfileSnapshot(ctx, branched.ID, "S2"); err != nil {
		t.Fatalf("SetChatUserProfileSnapshot: %v", err)
	}
	got, err := s.GetChat(ctx, branched.ID)
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if string(got.UserProfileSnapshot) != "S2" {
		t.Fatalf("UserProfileSnapshot = %q, want %q", got.UserProfileSnapshot, "S2")
	}
}
