package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
)

func TestRenderPTOption3BatchDryRunAndCache(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	lb := &model.Lorebook{Name: "RenderBook"}
	entries := []model.LoreEntry{
		{
			Title:   "[RENDER:BEFORE] Header",
			Zone:    "prefix",
			Enabled: true,
			Order:   1,
			Content: "@@iframe StatusCard\n@@message_formatting\n<% var n = incvar('counter', 1, 'chat'); %><header>id=<%= message_id %> user=<%= is_user %> sys=<%= is_system %> last=<%= is_last %> n=<%= n %></header>",
		},
		{
			Title:   "Footer",
			Zone:    "tail",
			Enabled: false, // enabled via @@invert_enabled
			Order:   2,
			Content: "@@invert_enabled\n@@render_after\n<footer>after=<%= message_id %></footer>",
		},
		{
			Title:   "NormalPromptEntry",
			Zone:    "prefix",
			Enabled: true,
			Order:   3,
			Content: "MUST_NOT_APPEAR_IN_RENDER",
		},
	}
	if err := st.CreateLorebook(ctx, lb, entries); err != nil {
		t.Fatalf("CreateLorebook: %v", err)
	}

	ch := &model.Character{Name: "Alice", LorebookID: &lb.ID}
	if err := st.CreateCharacter(ctx, ch); err != nil {
		t.Fatalf("CreateCharacter: %v", err)
	}
	chatRec, err := svc.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	// Seed chat variables.
	if err := st.PutVariables(ctx, "chat", chatRec.ID, json.RawMessage(`{"counter":10}`)); err != nil {
		t.Fatalf("PutVariables: %v", err)
	}

	m1 := &model.Message{ChatID: chatRec.ID, Role: "user", Content: "hi <% setvar('pwn', 'yes'); %><%= 'EVIL' %>"}
	if err := st.AppendMessage(ctx, m1); err != nil {
		t.Fatalf("AppendMessage m1: %v", err)
	}
	m2 := &model.Message{ChatID: chatRec.ID, ParentID: &m1.ID, Role: "assistant", Content: "yo <% setvar('pwn', 'yes'); incvar('counter', 1, 'chat'); %>"}
	if err := st.AppendMessage(ctx, m2); err != nil {
		t.Fatalf("AppendMessage m2: %v", err)
	}

	cache := NewPTRenderCache(2)
	req := PTRenderRequest{
		Items: []PTRenderItemRequest{
			{MessageID: m1.ID, ContentHash: "h1"},
			{MessageID: m2.ID, ContentHash: "h2"},
		},
	}

	// First render executes card-author [RENDER] entries across both floors in ONE VM with DryRun=true.
	resp1, err := svc.RenderPTWithCache(ctx, chatRec.ID, req, cache)
	if err != nil {
		t.Fatalf("RenderPTWithCache 1: %v", err)
	}
	if len(resp1.Results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(resp1.Results))
	}
	r0, r1 := resp1.Results[0], resp1.Results[1]
	if !r0.IsIframe || !r0.MessageFormatting {
		t.Fatalf("expected IsIframe & MessageFormatting true, got %+v", r0)
	}
	if !strings.Contains(r0.Before, "id=0 user=true sys=false last=false") || !strings.Contains(r0.After, "after=0") {
		t.Fatalf("unexpected floor 0 render: %+v", r0)
	}
	if !strings.Contains(r1.Before, "id=1 user=false sys=false last=true") || !strings.Contains(r1.After, "after=1") {
		t.Fatalf("unexpected floor 1 render: %+v", r1)
	}
	if strings.Contains(r0.Before+r0.After+r1.Before+r1.After, "EVIL") || strings.Contains(r0.Before+r0.After, "MUST_NOT_APPEAR_IN_RENDER") {
		t.Fatalf("LLM content or non-render lore leaked: %+v", resp1.Results)
	}

	// DryRun guarantee: DB variables must be completely untouched (no incvar persistence, no LLM pwn).
	rawVars, _, err := st.GetScopedVariables(ctx, "chat", chatRec.ID, "")
	if err != nil {
		t.Fatalf("GetScopedVariables: %v", err)
	}
	var afterVars map[string]any
	if err := json.Unmarshal(rawVars, &afterVars); err != nil {
		t.Fatalf("unmarshal vars: %v", err)
	}
	if afterVars["counter"] != float64(10) || afterVars["pwn"] != nil {
		t.Fatalf("batch render mutated DB vars: %+v", afterVars)
	}

	// Second call hits LRU cache -> identical output and still no DB mutation.
	resp2, err := svc.RenderPTWithCache(ctx, chatRec.ID, req, cache)
	if err != nil {
		t.Fatalf("RenderPTWithCache 2: %v", err)
	}
	if resp2.Results[0].Before != r0.Before || resp2.Results[1].Before != r1.Before {
		t.Fatalf("expected LRU cache hit to return identical output:\n1: %+v\n2: %+v", resp1.Results, resp2.Results)
	}

	// Updating chat variable bumps chatVarRevision -> invalidates LRU cache automatically.
	if err := st.PutVariables(ctx, "chat", chatRec.ID, json.RawMessage(`{"counter":99}`)); err != nil {
		t.Fatalf("PutVariables bump: %v", err)
	}
	resp3, err := svc.RenderPTWithCache(ctx, chatRec.ID, req, cache)
	if err != nil {
		t.Fatalf("RenderPTWithCache 3: %v", err)
	}
	if !strings.Contains(resp3.Results[0].Before, "n=100") {
		t.Fatalf("expected revision change to invalidate LRU cache (n=100), got %+v", resp3.Results[0])
	}

	// refresh_world_info clears chat cache explicitly.
	reqRefresh := req
	reqRefresh.RefreshWorldInfo = true
	if _, err := svc.RenderPTWithCache(ctx, chatRec.ID, reqRefresh, cache); err != nil {
		t.Fatalf("RenderPTWithCache refresh: %v", err)
	}

	// Verify LRU capacity eviction.
	for i := 0; i < 4; i++ {
		cache.set(ptRenderCacheKey{chatID: chatRec.ID, messageID: uint64(100 + i), contentHash: fmt.Sprintf("x%d", i)}, PTRenderItemResult{})
	}
	if cache.ll.Len() != 2 {
		t.Fatalf("expected LRU cache bounded to 2, got %d", cache.ll.Len())
	}
}

func TestRenderPTEvalCodeDryRunAndSave(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	ch := &model.Character{Name: "Alice"}
	if err := st.CreateCharacter(ctx, ch); err != nil {
		t.Fatalf("CreateCharacter: %v", err)
	}
	chatRec, err := svc.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	if err := st.PutVariables(ctx, "chat", chatRec.ID, json.RawMessage(`{"score":1}`)); err != nil {
		t.Fatalf("PutVariables: %v", err)
	}

	readScore := func() float64 {
		raw, _, err := st.GetScopedVariables(ctx, "chat", chatRec.ID, "")
		if err != nil {
			t.Fatalf("GetScopedVariables: %v", err)
		}
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		v, _ := m["score"].(float64)
		return v
	}

	// 1. Default dry_run (nil) never persists even when save=true.
	r1, err := svc.RenderPT(ctx, chatRec.ID, PTRenderRequest{
		EvalCode: `<% var s = incvar('score', 5, 'chat'); %><%= s %>|<%= extraVal %>`,
		ExtraContext: map[string]any{
			"extraVal": "ok",
		},
		Save: true,
	})
	if err != nil || r1.Error != "" {
		t.Fatalf("eval default dry_run failed: err=%v resp=%+v", err, r1)
	}
	if r1.EvalResult != "6|ok" {
		t.Fatalf("EvalResult = %q, want 6|ok", r1.EvalResult)
	}
	if got := readScore(); got != 1 {
		t.Fatalf("expected default dry_run not to persist score, got %v", got)
	}

	// 2. Explicit dry_run=false and save=false still does not persist.
	falseVal := false
	r2, err := svc.RenderPT(ctx, chatRec.ID, PTRenderRequest{
		EvalCode: `<% incvar('score', 5, 'chat'); %>`,
		DryRun:   &falseVal,
		Save:     false,
	})
	if err != nil || r2.Error != "" {
		t.Fatalf("eval save=false failed: err=%v resp=%+v", err, r2)
	}
	if got := readScore(); got != 1 {
		t.Fatalf("expected save=false not to persist score, got %v", got)
	}

	// 3. Explicit dry_run=false and save=true persists dirty vars.
	r3, err := svc.RenderPT(ctx, chatRec.ID, PTRenderRequest{
		EvalCode: `<% var s = incvar('score', 9, 'chat'); %><%= s %>`,
		DryRun:   &falseVal,
		Save:     true,
	})
	if err != nil || r3.Error != "" {
		t.Fatalf("eval save=true failed: err=%v resp=%+v", err, r3)
	}
	if r3.EvalResult != "10" {
		t.Fatalf("EvalResult = %q, want 10", r3.EvalResult)
	}
	if got := readScore(); got != 10 {
		t.Fatalf("expected persisted score 10, got %v", got)
	}
}
