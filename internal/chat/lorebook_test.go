package chat

import (
	"context"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func TestChatLoreUnion(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	lb1 := &model.Lorebook{Name: "BookOne"}
	if err := st.CreateLorebook(ctx, lb1, []model.LoreEntry{
		{Title: "E1", Content: "first book entry", Enabled: true, Zone: "prefix", Order: 1},
	}); err != nil {
		t.Fatalf("CreateLorebook 1: %v", err)
	}
	lb2 := &model.Lorebook{Name: "BookTwo"}
	if err := st.CreateLorebook(ctx, lb2, []model.LoreEntry{
		{Title: "E2", Content: "second book entry", Enabled: true, Zone: "prefix", Order: 1},
	}); err != nil {
		t.Fatalf("CreateLorebook 2: %v", err)
	}

	ch := &model.Character{Name: "LoreChar", FirstMes: "Hi.", LorebookID: &lb1.ID}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	chatObj, err := svc.CreateChat(ctx, ch.ID, nil, nil, 0)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	// Character's LorebookID should be bound automatically on CreateChat.
	bound, err := st.ChatLorebooks(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("ChatLorebooks: %v", err)
	}
	if len(bound) != 1 || bound[0].ID != lb1.ID {
		t.Fatalf("expected auto-bound lb1 (%d), got %+v", lb1.ID, bound)
	}

	// Bind both books in reverse order [lb2, lb1].
	if err := st.SetChatLorebooks(ctx, chatObj.ID, []uint64{lb2.ID, lb1.ID}); err != nil {
		t.Fatalf("SetChatLorebooks: %v", err)
	}

	tc, err := svc.loadTurnContext(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("loadTurnContext: %v", err)
	}
	if len(tc.lore) != 2 {
		t.Fatalf("expected 2 merged lore entries, got %d", len(tc.lore))
	}
	if tc.lore[0].Title != "E2" || tc.lore[1].Title != "E1" {
		t.Fatalf("expected binding order [E2, E1], got [%s, %s]", tc.lore[0].Title, tc.lore[1].Title)
	}
}

func TestDeleteLorebookCleansBindings(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	lb := &model.Lorebook{Name: "DoomedBook"}
	if err := st.CreateLorebook(ctx, lb, []model.LoreEntry{
		{Title: "Secret", Content: "secret", Enabled: true, Zone: "prefix", Order: 1},
	}); err != nil {
		t.Fatalf("CreateLorebook: %v", err)
	}

	ch := &model.Character{Name: "CharWithLB", FirstMes: "Hello.", LorebookID: &lb.ID}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chatObj, err := svc.CreateChat(ctx, ch.ID, nil, nil, 0)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	// Delete the lorebook.
	if err := st.DeleteLorebook(ctx, lb.ID); err != nil {
		t.Fatalf("DeleteLorebook: %v", err)
	}

	// Chat binding removed and character LorebookID cleared.
	bound, err := st.ChatLorebooks(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("ChatLorebooks: %v", err)
	}
	if len(bound) != 0 {
		t.Fatalf("expected 0 bindings after DeleteLorebook, got %+v", bound)
	}
	reloadedChar, err := st.GetCharacter(ctx, ch.ID)
	if err != nil {
		t.Fatalf("GetCharacter: %v", err)
	}
	if reloadedChar.LorebookID != nil {
		t.Fatalf("expected character LorebookID nil after DeleteLorebook, got %v", *reloadedChar.LorebookID)
	}

	// Next turn executes cleanly without error.
	svc.run = func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 2)
		go func() {
			defer close(out)
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Still works."}
			out <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return out, nil
	}

	evCh, err := svc.Send(ctx, chatObj.ID, "Hello?")
	if err != nil {
		t.Fatalf("Send after DeleteLorebook: %v", err)
	}
	var gotDone bool
	for ev := range evCh {
		if ev.Kind == "error" {
			t.Fatalf("unexpected error event: %v", ev.Err)
		}
		if ev.Kind == "done" {
			gotDone = true
		}
	}
	if !gotDone {
		t.Fatal("expected done event after DeleteLorebook")
	}
}
