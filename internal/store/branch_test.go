package store

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

func TestBranchChatCopiesPath(t *testing.T) {
	ctx := context.Background()
	s, db := openTestStore(t)

	prov := &model.Provider{Name: "P", Source: model.SourceCustomOpenAIChat, Secrets: model.ProviderSecrets{APIKey: "sk-1"}}
	_ = s.CreateProvider(ctx, prov)
	prof := &model.ModelProfile{Name: "Prof", ProviderID: prov.ID, ModelID: "gpt-test"}
	_ = s.CreateProfile(ctx, prof)
	pers := &model.Persona{Name: "Player"}
	_ = s.CreatePersona(ctx, pers)
	lb := &model.Lorebook{Name: "WorldBook"}
	_ = s.CreateLorebook(ctx, lb, []model.LoreEntry{{Title: "T", Content: "C", Enabled: true, Zone: "prefix"}})

	ch := &model.Character{Name: "Iris", FirstMes: "Greeting"}
	_ = s.CreateCharacterGraph(ctx, &CharacterGraph{Character: ch})

	chatObj := &model.Chat{
		CharacterID: ch.ID,
		PersonaID:   &pers.ID,
		ProfileID:   &prof.ID,
		Title:       "Main Story",
	}
	if err := s.CreateChat(ctx, chatObj); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	if err := s.SetChatLorebooks(ctx, chatObj.ID, []uint64{lb.ID}); err != nil {
		t.Fatalf("SetChatLorebooks: %v", err)
	}
	if err := s.SaveStateSchema(ctx, &model.StateSchema{
		ChatID: chatObj.ID,
		Schema: state.Schema{Root: &state.Node{Type: "object"}},
	}); err != nil {
		t.Fatalf("SaveStateSchema: %v", err)
	}
	if err := s.PutVariables(ctx, "chat", chatObj.ID, json.RawMessage(`{"a":1}`)); err != nil {
		t.Fatalf("PutVariables: %v", err)
	}

	// Build 5-message path: m0 -> m1 -> m2 -> m3 -> m4.
	m0 := &model.Message{ChatID: chatObj.ID, Role: "assistant", Content: "m0", Status: "committed"}
	_ = s.AppendMessage(ctx, m0)
	m1 := &model.Message{ChatID: chatObj.ID, ParentID: &m0.ID, Role: "user", Content: "m1", Status: "committed"}
	_ = s.AppendMessage(ctx, m1)
	m2 := &model.Message{ChatID: chatObj.ID, ParentID: &m1.ID, Role: "assistant", Content: "m2", Status: "committed"}
	_ = s.AppendMessage(ctx, m2)
	m3 := &model.Message{ChatID: chatObj.ID, ParentID: &m2.ID, Role: "user", Content: "m3", Status: "committed"}
	_ = s.AppendMessage(ctx, m3)
	m4 := &model.Message{ChatID: chatObj.ID, ParentID: &m3.ID, Role: "assistant", Content: "m4", Status: "committed"}
	_ = s.AppendMessage(ctx, m4)

	// Memory version anchored on 2nd message (m1).
	mv := &model.MemoryVersion{
		ChatID:          chatObj.ID,
		AnchorMessageID: m1.ID,
		Pending:         true,
		Abstract:        "early abstract",
	}
	_ = s.SaveMemoryVersion(ctx, mv)
	_ = s.UpdateMessageMemoryVersion(ctx, m1.ID, &mv.ID)

	// State snapshot on 3rd message (m2), reused on m3.
	snap := &model.StateSnapshot{
		ChatID:    chatObj.ID,
		MessageID: m2.ID,
		Data:      `{"hp":99}`,
	}
	_ = s.SaveSnapshot(ctx, snap)
	_ = s.UpdateMessageSnapshot(ctx, m2.ID, &snap.ID)
	_ = s.UpdateMessageSnapshot(ctx, m3.ID, &snap.ID)

	// Extra snapshot + memory + AgentRun on m4 (must NOT be copied when branching from m3).
	snap4 := &model.StateSnapshot{ChatID: chatObj.ID, MessageID: m4.ID, Data: `{"hp":50}`}
	_ = s.SaveSnapshot(ctx, snap4)
	_ = s.UpdateMessageSnapshot(ctx, m4.ID, &snap4.ID)
	mv4 := &model.MemoryVersion{ChatID: chatObj.ID, AnchorMessageID: m4.ID, Abstract: "late abstract"}
	_ = s.SaveMemoryVersion(ctx, mv4)
	_ = s.UpdateMessageMemoryVersion(ctx, m4.ID, &mv4.ID)
	_ = s.CreateAgentRun(ctx, &model.AgentRun{ChatID: chatObj.ID, MessageID: &m2.ID, Kind: "turn", Status: "done"})

	// Branch from 4th message (m3).
	branched, err := s.BranchChat(ctx, m3.ID)
	if err != nil {
		t.Fatalf("BranchChat: %v", err)
	}
	if branched.ID == chatObj.ID {
		t.Fatal("branched chat must have a new ID")
	}
	if branched.CharacterID != ch.ID ||
		branched.PersonaID == nil || *branched.PersonaID != pers.ID ||
		branched.ProfileID == nil || *branched.ProfileID != prof.ID {
		t.Fatalf("branched metadata mismatch: %+v", branched)
	}
	if !strings.HasPrefix(branched.Title, "Main Story（分支自 #") {
		t.Fatalf("unexpected branched title: %q", branched.Title)
	}
	if branched.CurrentLeafID == nil {
		t.Fatal("expected non-nil CurrentLeafID")
	}

	newBranch, err := s.Branch(ctx, *branched.CurrentLeafID)
	if err != nil {
		t.Fatalf("Branch(newLeaf): %v", err)
	}
	if len(newBranch) != 4 {
		t.Fatalf("expected 4 messages in branched chat, got %d", len(newBranch))
	}
	wantContents := []string{"m0", "m1", "m2", "m3"}
	for i, want := range wantContents {
		if string(newBranch[i].Content) != want {
			t.Fatalf("newBranch[%d].Content = %q, want %q", i, newBranch[i].Content, want)
		}
		if i == 0 && newBranch[i].ParentID != nil {
			t.Fatalf("root ParentID should be nil")
		}
		if i > 0 && (newBranch[i].ParentID == nil || *newBranch[i].ParentID != newBranch[i-1].ID) {
			t.Fatalf("broken parent chain at index %d", i)
		}
	}

	// Verify copied memory version & new ID.
	if newBranch[1].MemoryVersionID == nil || *newBranch[1].MemoryVersionID == mv.ID {
		t.Fatalf("expected new MemoryVersionID on msg 1, got %v (orig=%d)", newBranch[1].MemoryVersionID, mv.ID)
	}
	copiedMV, err := s.LatestAnyMemoryOnBranch(ctx, *branched.CurrentLeafID)
	if err != nil || copiedMV.ID != *newBranch[1].MemoryVersionID || copiedMV.Abstract != "early abstract" || !copiedMV.Pending {
		t.Fatalf("unexpected copied memory version: %+v, err=%v", copiedMV, err)
	}

	// Verify copied snapshot & new ID.
	if newBranch[2].StateSnapshotID == nil || *newBranch[2].StateSnapshotID == snap.ID {
		t.Fatalf("expected new StateSnapshotID on msg 2, got %v (orig=%d)", newBranch[2].StateSnapshotID, snap.ID)
	}
	if newBranch[3].StateSnapshotID == nil || *newBranch[3].StateSnapshotID != *newBranch[2].StateSnapshotID {
		t.Fatalf("expected msg 3 to share copied snapshot %v, got %v", newBranch[2].StateSnapshotID, newBranch[3].StateSnapshotID)
	}
	copiedSnap, err := s.GetSnapshotByID(ctx, *newBranch[2].StateSnapshotID)
	if err != nil || copiedSnap.Data != `{"hp":99}` || copiedSnap.ChatID != branched.ID {
		t.Fatalf("unexpected copied snapshot: %+v, err=%v", copiedSnap, err)
	}

	// Verify schema, lorebook bindings, and chat variables copied; no AgentRuns copied.
	if _, err := s.GetStateSchema(ctx, branched.ID); err != nil {
		t.Fatalf("expected copied state schema: %v", err)
	}
	books, err := s.ChatLorebooks(ctx, branched.ID)
	if err != nil || len(books) != 1 || books[0].ID != lb.ID {
		t.Fatalf("expected copied lorebook binding, got %+v (err=%v)", books, err)
	}
	varsRaw, err := s.GetVariables(ctx, "chat", branched.ID)
	if err != nil || string(varsRaw) != `{"a":1}` {
		t.Fatalf("expected copied chat variables {\"a\":1}, got %s (err=%v)", varsRaw, err)
	}
	var runCount int64
	db.Model(&model.AgentRun{}).Where("chat_id = ?", branched.ID).Count(&runCount)
	if runCount != 0 {
		t.Fatalf("expected 0 AgentRuns on branched chat, got %d", runCount)
	}

	// Verify original chat untouched.
	origReloaded, _ := s.GetChat(ctx, chatObj.ID)
	origBranch, _ := s.Branch(ctx, *origReloaded.CurrentLeafID)
	if len(origBranch) != 5 {
		t.Fatalf("original chat branch altered, len=%d", len(origBranch))
	}
}
