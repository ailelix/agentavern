package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/model"
)

func TestSaveSkillsCreateAndConflict(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	saved, err := s.SaveSkills(ctx, []model.Skill{
		{Name: "a", Description: "desc-a", Content: "body-a"},
	}, false)
	if err != nil {
		t.Fatalf("SaveSkills initial: %v", err)
	}
	if len(saved) != 1 || saved[0].ID == 0 {
		t.Fatalf("unexpected saved skills: %+v", saved)
	}

	_, err = s.SaveSkills(ctx, []model.Skill{
		{Name: "a", Description: "desc-a2", Content: "body-a2"},
	}, false)
	var taken *SkillNameTakenError
	if !errors.As(err, &taken) {
		t.Fatalf("expected *SkillNameTakenError, got %v", err)
	}
	if !slices.Equal(taken.Names, []string{"a"}) {
		t.Fatalf("expected Names=[a], got %v", taken.Names)
	}

	list, err := s.ListSkills(ctx)
	if err != nil {
		t.Fatalf("ListSkills: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 skill in db, got %d", len(list))
	}
}

func TestSaveSkillsReplaceKeepsBindings(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	ch := &model.Character{Name: "C"}
	if err := s.CreateCharacterGraph(ctx, &CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chat := &model.Chat{CharacterID: ch.ID, Title: "Chat"}
	if err := s.CreateChat(ctx, chat); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	orig, err := s.SaveSkills(ctx, []model.Skill{
		{Name: "a", Description: "old", Content: "old-body"},
	}, false)
	if err != nil {
		t.Fatalf("SaveSkills orig: %v", err)
	}
	if err := s.SetChatSkills(ctx, chat.ID, []uint64{orig[0].ID}); err != nil {
		t.Fatalf("SetChatSkills: %v", err)
	}

	replaced, err := s.SaveSkills(ctx, []model.Skill{
		{Name: "a", Description: "new-desc", Content: "new", SourceURL: "https://github.com/o/r"},
	}, true)
	if err != nil {
		t.Fatalf("SaveSkills replace: %v", err)
	}
	if len(replaced) != 1 || replaced[0].ID != orig[0].ID {
		t.Fatalf("expected preserved ID %d, got %+v", orig[0].ID, replaced)
	}

	bound, err := s.ChatSkills(ctx, chat.ID)
	if err != nil {
		t.Fatalf("ChatSkills: %v", err)
	}
	if len(bound) != 1 || bound[0].ID != orig[0].ID || bound[0].Content != "new" {
		t.Fatalf("unexpected bound skills after replace: %+v", bound)
	}
}

func TestDeleteSkillCascadesBindings(t *testing.T) {
	ctx := context.Background()
	s, db := openTestStore(t)

	ch := &model.Character{Name: "C"}
	if err := s.CreateCharacterGraph(ctx, &CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chat := &model.Chat{CharacterID: ch.ID, Title: "Chat"}
	if err := s.CreateChat(ctx, chat); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	saved, err := s.SaveSkills(ctx, []model.Skill{{Name: "a", Content: "body"}}, false)
	if err != nil {
		t.Fatalf("SaveSkills: %v", err)
	}
	if err := s.SetChatSkills(ctx, chat.ID, []uint64{saved[0].ID}); err != nil {
		t.Fatalf("SetChatSkills: %v", err)
	}

	if err := s.DeleteSkill(ctx, saved[0].ID); err != nil {
		t.Fatalf("DeleteSkill: %v", err)
	}

	bound, err := s.ChatSkills(ctx, chat.ID)
	if err != nil {
		t.Fatalf("ChatSkills: %v", err)
	}
	if len(bound) != 0 {
		t.Fatalf("expected no bound skills, got %+v", bound)
	}

	var cnt int64
	if err := db.Model(&model.ChatSkill{}).Count(&cnt).Error; err != nil {
		t.Fatalf("count chat_skills: %v", err)
	}
	if cnt != 0 {
		t.Fatalf("expected 0 chat_skills rows, got %d", cnt)
	}
}

func TestChatSkillsBranchAndDelete(t *testing.T) {
	ctx := context.Background()
	s, db := openTestStore(t)

	ch := &model.Character{Name: "C"}
	if err := s.CreateCharacterGraph(ctx, &CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chat := &model.Chat{CharacterID: ch.ID, Title: "Chat"}
	if err := s.CreateChat(ctx, chat); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	msg := &model.Message{ChatID: chat.ID, Role: "user", Content: "hi", Status: "committed"}
	if err := s.AppendMessage(ctx, msg); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}

	saved, err := s.SaveSkills(ctx, []model.Skill{
		{Name: "a", Content: "body-a"},
		{Name: "b", Content: "body-b"},
	}, false)
	if err != nil {
		t.Fatalf("SaveSkills: %v", err)
	}
	if err := s.SetChatSkills(ctx, chat.ID, []uint64{saved[0].ID, saved[1].ID}); err != nil {
		t.Fatalf("SetChatSkills: %v", err)
	}

	branched, err := s.BranchChat(ctx, msg.ID)
	if err != nil {
		t.Fatalf("BranchChat: %v", err)
	}
	branchedSkills, err := s.ChatSkills(ctx, branched.ID)
	if err != nil {
		t.Fatalf("ChatSkills(branched): %v", err)
	}
	if len(branchedSkills) != 2 || branchedSkills[0].Name != "a" || branchedSkills[1].Name != "b" {
		t.Fatalf("expected branched skills [a, b], got %+v", branchedSkills)
	}

	if err := s.DeleteChat(ctx, chat.ID); err != nil {
		t.Fatalf("DeleteChat: %v", err)
	}
	var origCnt int64
	if err := db.Model(&model.ChatSkill{}).Where("chat_id = ?", chat.ID).Count(&origCnt).Error; err != nil {
		t.Fatalf("count orig chat_skills: %v", err)
	}
	if origCnt != 0 {
		t.Fatalf("expected 0 rows for deleted chat, got %d", origCnt)
	}
	remaining, err := s.ChatSkills(ctx, branched.ID)
	if err != nil {
		t.Fatalf("ChatSkills(branched after delete): %v", err)
	}
	if len(remaining) != 2 || remaining[0].Name != "a" || remaining[1].Name != "b" {
		t.Fatalf("expected branched skills intact, got %+v", remaining)
	}
}

func TestSetChatSkillsUnknownID(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	ch := &model.Character{Name: "C"}
	if err := s.CreateCharacterGraph(ctx, &CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chat := &model.Chat{CharacterID: ch.ID, Title: "Chat"}
	if err := s.CreateChat(ctx, chat); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	saved, err := s.SaveSkills(ctx, []model.Skill{{Name: "a", Content: "body"}}, false)
	if err != nil {
		t.Fatalf("SaveSkills: %v", err)
	}
	if err := s.SetChatSkills(ctx, chat.ID, []uint64{saved[0].ID}); err != nil {
		t.Fatalf("SetChatSkills initial: %v", err)
	}

	err = s.SetChatSkills(ctx, chat.ID, []uint64{saved[0].ID, 99999})
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expected gorm.ErrRecordNotFound, got %v", err)
	}

	bound, err := s.ChatSkills(ctx, chat.ID)
	if err != nil {
		t.Fatalf("ChatSkills: %v", err)
	}
	if len(bound) != 1 || bound[0].ID != saved[0].ID {
		t.Fatalf("expected original binding intact, got %+v", bound)
	}
}
