package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

func openTestStore(t *testing.T) (*Store, *gorm.DB) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "store.db")
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if sqlDB, err := db.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	if err := model.Migrate(db); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return New(db), db
}

func TestBranchAndChildren(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	ch := &model.Character{Name: "TestChar"}
	if err := s.CreateCharacterGraph(ctx, &CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chat := &model.Chat{CharacterID: ch.ID, Title: "Chat 1"}
	if err := s.CreateChat(ctx, chat); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	u1 := &model.Message{ChatID: chat.ID, Role: "user", Content: "u1", Status: "committed"}
	if err := s.AppendMessage(ctx, u1); err != nil {
		t.Fatalf("Append u1: %v", err)
	}
	a1 := &model.Message{ChatID: chat.ID, ParentID: &u1.ID, Role: "assistant", Content: "a1", Status: "committed"}
	if err := s.AppendMessage(ctx, a1); err != nil {
		t.Fatalf("Append a1: %v", err)
	}
	u2 := &model.Message{ChatID: chat.ID, ParentID: &a1.ID, Role: "user", Content: "u2", Status: "committed"}
	if err := s.AppendMessage(ctx, u2); err != nil {
		t.Fatalf("Append u2: %v", err)
	}
	a2 := &model.Message{ChatID: chat.ID, ParentID: &u2.ID, Role: "assistant", Content: "a2-swipe1", Status: "committed"}
	if err := s.AppendMessage(ctx, a2); err != nil {
		t.Fatalf("Append a2: %v", err)
	}

	// Add a swipe under u2.
	a2Swipe := &model.Message{ChatID: chat.ID, ParentID: &u2.ID, Role: "assistant", Content: "a2-swipe2", Status: "committed"}
	if err := s.AppendMessage(ctx, a2Swipe); err != nil {
		t.Fatalf("Append a2Swipe: %v", err)
	}

	children, err := s.Children(ctx, &u2.ID, chat.ID)
	if err != nil {
		t.Fatalf("Children: %v", err)
	}
	if len(children) != 2 {
		t.Fatalf("expected 2 children (swipes), got %d", len(children))
	}
	if children[0].ID != a2.ID || children[1].ID != a2Swipe.ID {
		t.Fatalf("unexpected children order: %+v", children)
	}

	branch2, err := s.Branch(ctx, a2Swipe.ID)
	if err != nil {
		t.Fatalf("Branch(a2Swipe): %v", err)
	}
	if len(branch2) != 4 || branch2[0].ID != u1.ID || branch2[3].ID != a2Swipe.ID {
		t.Fatalf("unexpected branch2: %+v", branch2)
	}

	// Switch leaf back to a2 and verify Branch.
	if err := s.SetCurrentLeaf(ctx, chat.ID, &a2.ID); err != nil {
		t.Fatalf("SetCurrentLeaf: %v", err)
	}
	branch1, err := s.Branch(ctx, a2.ID)
	if err != nil {
		t.Fatalf("Branch(a2): %v", err)
	}
	if len(branch1) != 4 || branch1[3].Content != "a2-swipe1" {
		t.Fatalf("unexpected branch1: %+v", branch1)
	}
}

func TestConnectionKeyURLBinding(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	const secret = "sk-super-secret-value-123"
	conn := &model.Connection{
		Name:     "Primary",
		Provider: "openai_chat",
		BaseURL:  "https://api.example.com/v1",
		APIKey:   secret,
		Model:    "gpt-test",
	}
	if err := s.CreateConnection(ctx, conn); err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}

	// Changing only BaseURL without APIKey must fail.
	newURL := "https://evil.example.com/v1"
	err := s.UpdateConnection(ctx, conn.ID, ConnectionPatch{BaseURL: &newURL})
	if !errors.Is(err, ErrKeyRequiredForURLChange) {
		t.Fatalf("expected ErrKeyRequiredForURLChange, got %v", err)
	}

	// Changing BaseURL with a new APIKey must succeed.
	newKey := "sk-new-secret-456"
	if err := s.UpdateConnection(ctx, conn.ID, ConnectionPatch{BaseURL: &newURL, APIKey: &newKey}); err != nil {
		t.Fatalf("UpdateConnection with key: %v", err)
	}

	views, err := s.ListConnections(ctx)
	if err != nil {
		t.Fatalf("ListConnections: %v", err)
	}
	if len(views) != 1 || !views[0].HasKey || views[0].BaseURL != newURL {
		t.Fatalf("unexpected connection views: %+v", views)
	}

	raw, err := json.Marshal(views)
	if err != nil {
		t.Fatalf("json.Marshal(views): %v", err)
	}
	if strings.Contains(string(raw), secret) || strings.Contains(string(raw), newKey) {
		t.Fatalf("serialized connections leaked API key: %s", raw)
	}

	fullConn, err := s.ConnectionWithKey(ctx, conn.ID)
	if err != nil || fullConn.APIKey != newKey {
		t.Fatalf("ConnectionWithKey: got key=%q err=%v, want %q", fullConn.APIKey, err, newKey)
	}
}

func TestDeleteCharacterCascade(t *testing.T) {
	ctx := context.Background()
	s, db := openTestStore(t)

	g := &CharacterGraph{
		Character: &model.Character{Name: "CascadeChar"},
		Lorebook:  &model.Lorebook{Name: "EmbeddedLB"},
		LoreEntries: []model.LoreEntry{
			{Title: "E1", Content: "c1", Zone: "prefix", Enabled: true},
		},
		RegexScripts: []model.RegexScript{
			{Name: "R1", FindRegex: "a", ReplaceString: "b"},
		},
		CardScripts: []model.CardScript{
			{Name: "S1", Content: "console.log(1)", Enabled: true, Buttons: json.RawMessage(`[]`), Raw: json.RawMessage(`{}`)},
		},
		StateTemplate: &model.StateTemplate{
			Schema:  state.Schema{Root: &state.Node{Type: "object"}},
			Initial: `{"hp":10}`,
		},
	}
	if err := s.CreateCharacterGraph(ctx, g); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	chat := &model.Chat{CharacterID: g.Character.ID, Title: "Test Chat"}
	if err := s.CreateChat(ctx, chat); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	msg := &model.Message{ChatID: chat.ID, Role: "assistant", Content: "hello", Status: "committed"}
	if err := s.AppendMessage(ctx, msg); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	if err := s.SaveStateSchema(ctx, &model.StateSchema{ChatID: chat.ID, Schema: g.StateTemplate.Schema}); err != nil {
		t.Fatalf("SaveStateSchema: %v", err)
	}
	if err := s.SaveSnapshot(ctx, &model.StateSnapshot{ChatID: chat.ID, MessageID: msg.ID, Data: `{"hp":10}`}); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	if err := s.SaveMemoryVersion(ctx, &model.MemoryVersion{ChatID: chat.ID, AnchorMessageID: msg.ID, Abstract: "abs"}); err != nil {
		t.Fatalf("SaveMemoryVersion: %v", err)
	}
	if err := s.CreateAgentRun(ctx, &model.AgentRun{ChatID: chat.ID, MessageID: &msg.ID, Kind: "turn", Status: "done"}); err != nil {
		t.Fatalf("CreateAgentRun: %v", err)
	}
	if err := s.PutVariables(ctx, "character", g.Character.ID, json.RawMessage(`{"k":"v"}`)); err != nil {
		t.Fatalf("PutVariables character: %v", err)
	}
	if err := s.PutVariables(ctx, "chat", chat.ID, json.RawMessage(`{"c":"1"}`)); err != nil {
		t.Fatalf("PutVariables chat: %v", err)
	}

	if err := s.DeleteCharacter(ctx, g.Character.ID); err != nil {
		t.Fatalf("DeleteCharacter: %v", err)
	}

	tables := []any{
		&model.Character{},
		&model.Lorebook{},
		&model.LoreEntry{},
		&model.RegexScript{},
		&model.CardScript{},
		&model.StateTemplate{},
		&model.Chat{},
		&model.Message{},
		&model.StateSchema{},
		&model.StateSnapshot{},
		&model.MemoryVersion{},
		&model.AgentRun{},
		&model.VariableBag{},
	}
	for _, tbl := range tables {
		var count int64
		if err := db.Model(tbl).Count(&count).Error; err != nil {
			t.Fatalf("count %T: %v", tbl, err)
		}
		if count != 0 {
			t.Fatalf("expected 0 rows in %T after cascade delete, got %d", tbl, count)
		}
	}
}
