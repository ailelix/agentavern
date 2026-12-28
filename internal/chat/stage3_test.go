package chat

import (
	"context"
	"encoding/json"
	"errors"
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

func TestOnOverflowCompactWhenEstimatedBelowTarget(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	profs, _ := st.ListProfiles(ctx)
	seedModelOverride(t, st, profs[0].ProviderID, profs[0].ModelID, 200_000, 4_000)

	// Append 2 complete turns; estimated T is tiny (far below keepTarget = 70k).
	parent := chatObj.CurrentLeafID
	for i := 0; i < 2; i++ {
		u := &model.Message{ChatID: chatObj.ID, ParentID: parent, Role: "user", Content: model.LongText("short user"), Status: "committed"}
		_ = st.AppendMessage(ctx, u)
		a := &model.Message{ChatID: chatObj.ID, ParentID: &u.ID, Role: "assistant", Content: model.LongText("short reply"), Status: "committed"}
		_ = st.AppendMessage(ctx, a)
		parent = &a.ID
	}

	var mainCalls, compactCalls atomic.Int32
	svc.SetRunFunc(func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 2)
		if len(tools) == 0 {
			compactCalls.Add(1)
			doc, _ := json.Marshal(memory.Document{Abstract: "overflow-forced-summary"})
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: string(doc)}
			out <- llm.Event{Kind: llm.EventDone}
		} else if mainCalls.Add(1) == 1 {
			out <- llm.Event{Kind: llm.EventError, Err: errors.New("prompt is too long: maximum context length exceeded")}
		} else {
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Retried reply ok"}
			out <- llm.Event{Kind: llm.EventDone}
		}
		close(out)
		return out, nil
	})

	sub, err := svc.Send(ctx, chatObj.ID, "Trigger overflow")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	sawCompacting, sawDone := false, false
	for ev := range sub.C {
		if ev.Kind == "compacting" {
			sawCompacting = true
		}
		if ev.Kind == "done" {
			sawDone = true
		}
		if ev.Kind == "error" {
			t.Fatalf("unexpected error: %v", ev.Err)
		}
	}
	if !sawCompacting || !sawDone {
		t.Fatalf("sawCompacting=%v sawDone=%v, want both true", sawCompacting, sawDone)
	}
	if compactCalls.Load() != 1 {
		t.Fatalf("compactCalls = %d, want 1", compactCalls.Load())
	}
	if mainCalls.Load() != 2 {
		t.Fatalf("mainCalls = %d, want 2", mainCalls.Load())
	}
	chAfter, _ := st.GetChat(ctx, chatObj.ID)
	mv, err := st.LatestMemoryOnBranch(ctx, *chAfter.CurrentLeafID)
	if err != nil || mv.Abstract != "overflow-forced-summary" {
		t.Fatalf("LatestMemoryOnBranch = (%v, %v), want overflow-forced-summary", mv, err)
	}
}

func TestRegeneratePreSendCompactionUsesParentBranch(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	profs, _ := st.ListProfiles(ctx)
	seedModelOverride(t, st, profs[0].ProviderID, profs[0].ModelID, 25_000, 4_000)

	// History along parent branch: ~20k tokens (exceeds Med available 18.5k).
	parent := chatObj.CurrentLeafID
	for i := 0; i < 5; i++ {
		u := &model.Message{ChatID: chatObj.ID, ParentID: parent, Role: "user", Content: model.LongText(strings.Repeat("问", 2000)), Status: "committed"}
		_ = st.AppendMessage(ctx, u)
		a := &model.Message{ChatID: chatObj.ID, ParentID: &u.ID, Role: "assistant", Content: model.LongText(strings.Repeat("答", 2000)), Status: "committed"}
		_ = st.AppendMessage(ctx, a)
		parent = &a.ID
	}
	lastUser := &model.Message{ChatID: chatObj.ID, ParentID: parent, Role: "user", Content: "Regen prompt", Status: "committed"}
	_ = st.AppendMessage(ctx, lastUser)
	// Old swipe being replaced contains a unique sentinel that must NEVER be seen by compaction.
	oldSwipe := &model.Message{ChatID: chatObj.ID, ParentID: &lastUser.ID, Role: "assistant", Content: model.LongText("OLD_SWIPE_SENTINEL_" + strings.Repeat("旧", 5000)), Status: "committed"}
	_ = st.AppendMessage(ctx, oldSwipe)

	var sawSentinel atomic.Bool
	var compactCalls atomic.Int32
	svc.SetRunFunc(func(_ context.Context, _ *llm.Target, req llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 2)
		if len(tools) == 0 {
			compactCalls.Add(1)
			for _, m := range req.Messages {
				for _, p := range m.Parts {
					if strings.Contains(p.Text, "OLD_SWIPE_SENTINEL_") {
						sawSentinel.Store(true)
					}
				}
			}
			doc, _ := json.Marshal(memory.Document{Abstract: "regen-parent-summary"})
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: string(doc)}
		} else {
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "New swipe reply"}
		}
		out <- llm.Event{Kind: llm.EventDone}
		close(out)
		return out, nil
	})

	sub, err := svc.Regenerate(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("Regenerate: %v", err)
	}
	sawDone := false
	for ev := range sub.C {
		if ev.Kind == "done" {
			sawDone = true
		}
		if ev.Kind == "error" {
			t.Fatalf("unexpected error on regenerate: %v", ev.Err)
		}
	}
	if !sawDone {
		t.Fatalf("regenerate did not emit done")
	}
	if compactCalls.Load() < 1 {
		t.Fatalf("expected pre-send compaction during regenerate, got %d calls", compactCalls.Load())
	}
	if sawSentinel.Load() {
		t.Fatalf("compaction during regenerate included the old assistant swipe being replaced")
	}
}
