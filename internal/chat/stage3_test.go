package chat

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func seedModelOverride(t *testing.T, st *store.Store, provID uint64, modelID string, ctxWindow, maxOut int) {
	t.Helper()
	if _, err := st.PatchProviderModel(context.Background(), provID, modelID, store.ProviderModelPatch{
		Context: &ctxWindow,
		Output:  &maxOut,
	}); err != nil {
		t.Fatalf("PatchProviderModel: %v", err)
	}
}

func TestSmallModelPreflightThreeOutcomes(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	profs, _ := st.ListProfiles(ctx)
	provID := profs[0].ProviderID

	// Create 3 profiles with large (200k), medium (25k), and tiny (10k) context windows.
	mkProf := func(name, modelID string, win, out int) *model.ModelProfile {
		p := &model.ModelProfile{Name: name, ProviderID: provID, ModelID: modelID}
		if err := st.CreateProfile(ctx, p); err != nil {
			t.Fatalf("CreateProfile %s: %v", name, err)
		}
		seedModelOverride(t, st, provID, modelID, win, out)
		return p
	}
	bigProf := mkProf("Big", "model-big", 200_000, 4_000)
	medProf := mkProf("Med", "model-med", 25_000, 4_000)
	tinyProf := mkProf("Tiny", "model-tiny", 10_000, 4_000)

	// Append enough history (~24,000 CJK tokens across 6 turns) to overflow Med (18.5k available).
	parent := chatObj.CurrentLeafID
	for i := 0; i < 6; i++ {
		u := &model.Message{ChatID: chatObj.ID, ParentID: parent, Role: "user", Content: model.LongText(strings.Repeat("问", 2000)), Status: "committed"}
		_ = st.AppendMessage(ctx, u)
		a := &model.Message{ChatID: chatObj.ID, ParentID: &u.ID, Role: "assistant", Content: model.LongText(strings.Repeat("答", 2000)), Status: "committed"}
		_ = st.AppendMessage(ctx, a)
		parent = &a.ID
	}

	// 1. Preview Big -> "ok"
	pBig, err := svc.PreviewContext(ctx, chatObj.ID, &bigProf.ID)
	if err != nil {
		t.Fatalf("PreviewContext big: %v", err)
	}
	if pBig.Status != "ok" || pBig.EstimatedChunks != 0 {
		t.Fatalf("big preview = %+v, want ok/0", pBig)
	}

	// 2. Preview Med -> "needs_compaction" (fixed ~9k-10k < 18.5k, total > 18.5k)
	pMed, err := svc.PreviewContext(ctx, chatObj.ID, &medProf.ID)
	if err != nil {
		t.Fatalf("PreviewContext med: %v", err)
	}
	if pMed.Status != "needs_compaction" || pMed.EstimatedChunks < 1 {
		t.Fatalf("med preview = %+v, want needs_compaction >=1", pMed)
	}

	// 3. Preview Tiny -> "too_small" (F_min >= 8k + tools/prefix + last turn > available 5k)
	pTiny, err := svc.PreviewContext(ctx, chatObj.ID, &tinyProf.ID)
	if err != nil {
		t.Fatalf("PreviewContext tiny: %v", err)
	}
	if pTiny.Status != "too_small" {
		t.Fatalf("tiny preview = %+v, want too_small", pTiny)
	}

	// 4. Send on Tiny must fail immediately with 0 LLM calls, preserve user message, and return Chinese E.1 wording.
	if err := st.UpdateChat(ctx, chatObj.ID, store.ChatPatch{ProfileID: &tinyProf.ID}); err != nil {
		t.Fatalf("switch to tiny: %v", err)
	}
	var llmCalls atomic.Int32
	svc.SetRunFunc(func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		llmCalls.Add(1)
		out := make(chan llm.Event, 1)
		close(out)
		return out, nil
	})
	sub, err := svc.Send(ctx, chatObj.ID, "Can this fit?")
	if err != nil {
		t.Fatalf("Send returned sync err: %v", err)
	}
	var gotErr error
	for ev := range sub.C {
		if ev.Kind == "error" {
			gotErr = ev.Err
		}
	}
	if llmCalls.Load() != 0 {
		t.Fatalf("expected 0 LLM calls on too_small, got %d", llmCalls.Load())
	}
	if gotErr == nil || !strings.Contains(gotErr.Error(), "请换上下文更大的模型") {
		t.Fatalf("expected E.1 Chinese error, got %v", gotErr)
	}
	// Verify user message was preserved.
	chAfter, _ := st.GetChat(ctx, chatObj.ID)
	leafAfter, _ := st.GetMessage(ctx, *chAfter.CurrentLeafID)
	if leafAfter.Role != "user" || string(leafAfter.Content) != "Can this fit?" {
		t.Fatalf("user message not preserved: %+v", leafAfter)
	}

	// 5. Switch to Med and Send -> emits compacting progress event, saves memory, then produces reply.
	if err := st.UpdateChat(ctx, chatObj.ID, store.ChatPatch{ProfileID: &medProf.ID}); err != nil {
		t.Fatalf("switch to med: %v", err)
	}
	svc.SetRunFunc(func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 2)
		if len(tools) == 0 {
			doc, _ := json.Marshal(memory.Document{Abstract: "pre-send summary"})
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: string(doc)}
		} else {
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Med reply ok"}
		}
		out <- llm.Event{Kind: llm.EventDone}
		close(out)
		return out, nil
	})
	sub2, err := svc.Send(ctx, chatObj.ID, "Retry on medium model")
	if err != nil {
		t.Fatalf("Send med: %v", err)
	}
	sawCompacting, sawDone := false, false
	for ev := range sub2.C {
		if ev.Kind == "compacting" && ev.Step >= 1 {
			sawCompacting = true
		}
		if ev.Kind == "done" {
			sawDone = true
		}
		if ev.Kind == "error" {
			t.Fatalf("unexpected error on med send: %v", ev.Err)
		}
	}
	if !sawCompacting || !sawDone {
		t.Fatalf("med send: sawCompacting=%v sawDone=%v, want both true", sawCompacting, sawDone)
	}
}
