package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/ejs"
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
	if !resp1.HasRenderEntries {
		t.Fatalf("expected HasRenderEntries=true, got false")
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

	// 1. Default dry_run (nil) with save=false does not persist.
	r0, err := svc.RenderPT(ctx, chatRec.ID, PTRenderRequest{
		EvalCode: `<% var s = incvar('score', 5, 'chat'); %><%= s %>|<%= extraVal %>`,
		ExtraContext: map[string]any{
			"extraVal": "ok",
		},
	})
	if err != nil || r0.Error != "" {
		t.Fatalf("eval default dry_run (save=false) failed: err=%v resp=%+v", err, r0)
	}
	if r0.EvalResult != "6|ok" {
		t.Fatalf("EvalResult = %q, want 6|ok", r0.EvalResult)
	}
	if got := readScore(); got != 1 {
		t.Fatalf("expected default dry_run not to persist score, got %v", got)
	}

	// 2. Explicit dry_run=true overrides save=true and never persists.
	trueVal := true
	r1, err := svc.RenderPT(ctx, chatRec.ID, PTRenderRequest{
		EvalCode: `<% var s = incvar('score', 5, 'chat'); %><%= s %>|<%= extraVal %>`,
		ExtraContext: map[string]any{
			"extraVal": "ok",
		},
		DryRun: &trueVal,
		Save:   true,
	})
	if err != nil || r1.Error != "" {
		t.Fatalf("eval explicit dry_run=true failed: err=%v resp=%+v", err, r1)
	}
	if r1.EvalResult != "6|ok" {
		t.Fatalf("EvalResult = %q, want 6|ok", r1.EvalResult)
	}
	if got := readScore(); got != 1 {
		t.Fatalf("expected explicit dry_run=true not to persist score, got %v", got)
	}

	// 3. Explicit dry_run=false and save=false still does not persist.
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

	// 4. Omitted dry_run with save=true defaults to dry_run=false and persists dirty vars (compat-contracts.md §2.5).
	r3, err := svc.RenderPT(ctx, chatRec.ID, PTRenderRequest{
		EvalCode: `<% var s = incvar('score', 4, 'chat'); %><%= s %>`,
		Save:     true,
	})
	if err != nil || r3.Error != "" {
		t.Fatalf("eval omitted dry_run + save=true failed: err=%v resp=%+v", err, r3)
	}
	if r3.EvalResult != "5" {
		t.Fatalf("EvalResult = %q, want 5", r3.EvalResult)
	}
	if got := readScore(); got != 5 {
		t.Fatalf("expected persisted score 5 when dry_run omitted & save=true, got %v", got)
	}

	// 5. Explicit dry_run=false and save=true persists dirty vars.
	r4, err := svc.RenderPT(ctx, chatRec.ID, PTRenderRequest{
		EvalCode: `<% var s = incvar('score', 5, 'chat'); %><%= s %>`,
		DryRun:   &falseVal,
		Save:     true,
	})
	if err != nil || r4.Error != "" {
		t.Fatalf("eval save=true failed: err=%v resp=%+v", err, r4)
	}
	if r4.EvalResult != "10" {
		t.Fatalf("EvalResult = %q, want 10", r4.EvalResult)
	}
	if got := readScore(); got != 10 {
		t.Fatalf("expected persisted score 10, got %v", got)
	}
}

func TestRenderPTPerFloorSnapshotCompatVarsAndPreload(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	lb := &model.Lorebook{Name: "StateBook"}
	entries := []model.LoreEntry{
		{
			Title:   "PreloadHelpers",
			Zone:    "prefix",
			Enabled: true,
			Order:   1,
			Content: "@@preload\n<% define('fmtHp', function(v) { return 'HP=' + v; }); %>",
		},
		{
			Title:   "[RENDER:AFTER] StatusCard",
			Zone:    "tail",
			Enabled: true,
			Order:   2,
			Content: `<%= fmtHp(variables.stat_data ? variables.stat_data.hp : 'none') %>|mood=<%= variables.mood !== undefined ? variables.mood : 'none' %>`,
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

	m1 := &model.Message{ChatID: chatRec.ID, Role: "assistant", Content: "f0", CompatVars: model.LongText(`{"mood":"calm"}`)}
	if err := st.AppendMessage(ctx, m1); err != nil {
		t.Fatalf("AppendMessage m1: %v", err)
	}
	snap1 := &model.StateSnapshot{ChatID: chatRec.ID, MessageID: m1.ID, Data: model.LongText(`{"hp":100}`)}
	if err := st.SaveSnapshot(ctx, snap1); err != nil {
		t.Fatalf("SaveSnapshot snap1: %v", err)
	}
	if err := st.UpdateMessageSnapshot(ctx, m1.ID, &snap1.ID); err != nil {
		t.Fatalf("UpdateMessageSnapshot m1: %v", err)
	}

	m2 := &model.Message{ChatID: chatRec.ID, ParentID: &m1.ID, Role: "assistant", Content: "f1", CompatVars: model.LongText(`{"mood":"hurt"}`)}
	if err := st.AppendMessage(ctx, m2); err != nil {
		t.Fatalf("AppendMessage m2: %v", err)
	}
	snap2 := &model.StateSnapshot{ChatID: chatRec.ID, MessageID: m2.ID, Data: model.LongText(`{"hp":40}`)}
	if err := st.SaveSnapshot(ctx, snap2); err != nil {
		t.Fatalf("SaveSnapshot snap2: %v", err)
	}
	if err := st.UpdateMessageSnapshot(ctx, m2.ID, &snap2.ID); err != nil {
		t.Fatalf("UpdateMessageSnapshot m2: %v", err)
	}

	// m3 inherits both snapshot and compat_vars from m2.
	m3 := &model.Message{ChatID: chatRec.ID, ParentID: &m2.ID, Role: "user", Content: "f2"}
	if err := st.AppendMessage(ctx, m3); err != nil {
		t.Fatalf("AppendMessage m3: %v", err)
	}
	// m4 inherits snapshot from m2, explicitly clears compat_vars with "{}".
	m4 := &model.Message{ChatID: chatRec.ID, ParentID: &m3.ID, Role: "assistant", Content: "f3", CompatVars: model.LongText(`{}`)}
	if err := st.AppendMessage(ctx, m4); err != nil {
		t.Fatalf("AppendMessage m4: %v", err)
	}

	cache := NewPTRenderCache(16)
	resp, err := svc.RenderPTWithCache(ctx, chatRec.ID, PTRenderRequest{
		Items: []PTRenderItemRequest{
			{MessageID: m1.ID, ContentHash: "h1"},
			{MessageID: m2.ID, ContentHash: "h2"},
			{MessageID: m3.ID, ContentHash: "h3"},
			{MessageID: m4.ID, ContentHash: "h4"},
		},
	}, cache)
	if err != nil {
		t.Fatalf("RenderPTWithCache: %v", err)
	}
	want := []string{"HP=100|mood=calm", "HP=40|mood=hurt", "HP=40|mood=hurt", "HP=40|mood=none"}
	for i, w := range want {
		if resp.Results[i].Error != "" {
			t.Fatalf("floor %d unexpected error: %s", i, resp.Results[i].Error)
		}
		if resp.Results[i].After != w {
			t.Fatalf("floor %d After = %q, want %q", i, resp.Results[i].After, w)
		}
	}

	// Append a trailing system message to verify eval_code defaults to latest non-system floor (m4).
	mSys := &model.Message{ChatID: chatRec.ID, ParentID: &m4.ID, Role: "system", Content: "sys", CompatVars: model.LongText(`{"mood":"sys"}`)}
	if err := st.AppendMessage(ctx, mSys); err != nil {
		t.Fatalf("AppendMessage mSys: %v", err)
	}

	// eval_code runs @@preload define() helper and reads target floor stat_data + CompatVars.
	evalLatest, err := svc.RenderPT(ctx, chatRec.ID, PTRenderRequest{
		EvalCode: `<%= fmtHp(variables.stat_data.hp) %>|mood=<%= variables.mood !== undefined ? variables.mood : 'none' %>`,
	})
	if err != nil || evalLatest.Error != "" {
		t.Fatalf("eval latest non-system failed: err=%v resp=%+v", err, evalLatest)
	}
	if evalLatest.EvalResult != "HP=40|mood=none" {
		t.Fatalf("evalLatest = %q, want HP=40|mood=none", evalLatest.EvalResult)
	}

	evalFloor0, err := svc.RenderPT(ctx, chatRec.ID, PTRenderRequest{
		EvalCode: `<%= fmtHp(variables.stat_data.hp) %>|mood=<%= variables.mood %>`,
		ExtraContext: map[string]any{
			"message_id": float64(m1.ID),
		},
	})
	if err != nil || evalFloor0.Error != "" {
		t.Fatalf("eval floor 0 failed: err=%v resp=%+v", err, evalFloor0)
	}
	if evalFloor0.EvalResult != "HP=100|mood=calm" {
		t.Fatalf("evalFloor0 = %q, want HP=100|mood=calm", evalFloor0.EvalResult)
	}

	// Cache invalidates when stateSnapshotID changes on an existing floor.
	snap3 := &model.StateSnapshot{ChatID: chatRec.ID, MessageID: m1.ID, Data: model.LongText(`{"hp":77}`)}
	if err := st.SaveSnapshot(ctx, snap3); err != nil {
		t.Fatalf("SaveSnapshot snap3: %v", err)
	}
	if err := st.UpdateMessageSnapshot(ctx, m1.ID, &snap3.ID); err != nil {
		t.Fatalf("UpdateMessageSnapshot m1->snap3: %v", err)
	}
	respAfterSnap, err := svc.RenderPTWithCache(ctx, chatRec.ID, PTRenderRequest{
		Items: []PTRenderItemRequest{{MessageID: m1.ID, ContentHash: "h1"}},
	}, cache)
	if err != nil || respAfterSnap.Results[0].Error != "" {
		t.Fatalf("RenderPTWithCache after snap update: err=%v resp=%+v", err, respAfterSnap)
	}
	if respAfterSnap.Results[0].After != "HP=77|mood=calm" {
		t.Fatalf("expected snapshot change to invalidate cache (HP=77|mood=calm), got %q", respAfterSnap.Results[0].After)
	}
}

func TestRenderPTHasRenderEntriesWhenIfFalse(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	lb := &model.Lorebook{Name: "CondRenderBook"}
	entries := []model.LoreEntry{
		{
			Title:   "[RENDER:AFTER] Conditional",
			Zone:    "tail",
			Enabled: true,
			Order:   1,
			Content: "@@if false\n<div>hidden</div>",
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
	m1 := &model.Message{ChatID: chatRec.ID, Role: "assistant", Content: "hi"}
	if err := st.AppendMessage(ctx, m1); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}

	resp, err := svc.RenderPT(ctx, chatRec.ID, PTRenderRequest{
		Items: []PTRenderItemRequest{{MessageID: m1.ID, ContentHash: "h1"}},
	})
	if err != nil {
		t.Fatalf("RenderPT: %v", err)
	}
	if !resp.HasRenderEntries {
		t.Fatalf("expected HasRenderEntries=true even when @@if evaluates false")
	}
	if resp.Results[0].Before != "" || resp.Results[0].After != "" {
		t.Fatalf("expected empty before/after when @@if false, got %+v", resp.Results[0])
	}

	// Character without render entries reports HasRenderEntries=false.
	ch2 := &model.Character{Name: "Bob"}
	if err := st.CreateCharacter(ctx, ch2); err != nil {
		t.Fatalf("CreateCharacter Bob: %v", err)
	}
	chatRec2, err := svc.CreateChat(ctx, ch2.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat Bob: %v", err)
	}
	resp2, err := svc.RenderPT(ctx, chatRec2.ID, PTRenderRequest{})
	if err != nil {
		t.Fatalf("RenderPT Bob: %v", err)
	}
	if resp2.HasRenderEntries {
		t.Fatalf("expected HasRenderEntries=false for chat without render entries")
	}
}

func TestRenderPTCacheInvalidationIsLastExtraContextAndMacroIsolation(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	lb := &model.Lorebook{Name: "CacheKeyBook"}
	entries := []model.LoreEntry{
		{
			Title:   "[RENDER:BEFORE] SetMacro",
			Zone:    "prefix",
			Enabled: true,
			Order:   1,
			Content: "@@if message_id === 0\n{{setvar::tmp::leaked}}",
		},
		{
			Title:   "[RENDER:BEFORE] Meta",
			Zone:    "prefix",
			Enabled: true,
			Order:   2,
			Content: `last=<%= is_last %>|swipe=<%= swipe_id %>|tag=<%= typeof tag !== 'undefined' ? tag : 'none' %>|g=<%= getvar('gv', {scope:'global'}) || 'none' %>|c=<%= getvar('cv', {scope:'character'}) || 'none' %>`,
		},
		{
			Title:   "[RENDER:AFTER] ReadMacro",
			Zone:    "tail",
			Enabled: true,
			Order:   3,
			Content: `tmp={{getvar::tmp}}`,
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
	m1 := &model.Message{ChatID: chatRec.ID, Role: "user", Content: "u1"}
	if err := st.AppendMessage(ctx, m1); err != nil {
		t.Fatalf("AppendMessage m1: %v", err)
	}

	cache := NewPTRenderCache(16)
	// Initially m1 is last.
	r1, err := svc.RenderPTWithCache(ctx, chatRec.ID, PTRenderRequest{
		Items:        []PTRenderItemRequest{{MessageID: m1.ID, ContentHash: "h1"}},
		ExtraContext: map[string]any{"tag": "A"},
	}, cache)
	if err != nil || r1.Results[0].Error != "" {
		t.Fatalf("r1 failed: err=%v resp=%+v", err, r1)
	}
	if r1.Results[0].Before != "last=true|swipe=0|tag=A|g=none|c=none" {
		t.Fatalf("r1.Before = %q", r1.Results[0].Before)
	}

	// Changing extra_context invalidates cache key.
	r2, err := svc.RenderPTWithCache(ctx, chatRec.ID, PTRenderRequest{
		Items:        []PTRenderItemRequest{{MessageID: m1.ID, ContentHash: "h1"}},
		ExtraContext: map[string]any{"tag": "B"},
	}, cache)
	if err != nil || r2.Results[0].Error != "" {
		t.Fatalf("r2 failed: err=%v resp=%+v", err, r2)
	}
	if r2.Results[0].Before != "last=true|swipe=0|tag=B|g=none|c=none" {
		t.Fatalf("expected extra_context change to invalidate cache, got %q", r2.Results[0].Before)
	}

	// Updating global var bumps globalVarRev and invalidates cache.
	if err := st.PutVariables(ctx, "global", 0, json.RawMessage(`{"gv":"v2"}`)); err != nil {
		t.Fatalf("PutVariables global: %v", err)
	}
	r3, err := svc.RenderPTWithCache(ctx, chatRec.ID, PTRenderRequest{
		Items:        []PTRenderItemRequest{{MessageID: m1.ID, ContentHash: "h1"}},
		ExtraContext: map[string]any{"tag": "B"},
	}, cache)
	if err != nil || r3.Results[0].Error != "" {
		t.Fatalf("r3 failed: err=%v resp=%+v", err, r3)
	}
	if r3.Results[0].Before != "last=true|swipe=0|tag=B|g=v2|c=none" {
		t.Fatalf("expected global var rev bump to invalidate cache, got %q", r3.Results[0].Before)
	}

	// Also verify character var rev bump invalidates cache.
	if err := st.PutVariables(ctx, "character", ch.ID, json.RawMessage(`{"cv":"c2"}`)); err != nil {
		t.Fatalf("PutVariables character: %v", err)
	}
	r3Char, err := svc.RenderPTWithCache(ctx, chatRec.ID, PTRenderRequest{
		Items:        []PTRenderItemRequest{{MessageID: m1.ID, ContentHash: "h1"}},
		ExtraContext: map[string]any{"tag": "B"},
	}, cache)
	if err != nil || r3Char.Results[0].Error != "" {
		t.Fatalf("r3Char failed: err=%v resp=%+v", err, r3Char)
	}
	if r3Char.Results[0].Before != "last=true|swipe=0|tag=B|g=v2|c=c2" {
		t.Fatalf("expected character var rev bump to invalidate cache, got %q", r3Char.Results[0].Before)
	}

	// Appending m2 flips m1's is_last from true to false -> invalidates cache for m1,
	// and m2 does not inherit m1's {{setvar::tmp::leaked}}.
	m2a := &model.Message{ChatID: chatRec.ID, ParentID: &m1.ID, Role: "assistant", Content: "a1"}
	if err := st.AppendMessage(ctx, m2a); err != nil {
		t.Fatalf("AppendMessage m2a: %v", err)
	}
	m2b := &model.Message{ChatID: chatRec.ID, ParentID: &m1.ID, Role: "assistant", Content: "a2"}
	if err := st.AppendMessage(ctx, m2b); err != nil {
		t.Fatalf("AppendMessage m2b: %v", err)
	}

	r4, err := svc.RenderPTWithCache(ctx, chatRec.ID, PTRenderRequest{
		Items: []PTRenderItemRequest{
			{MessageID: m1.ID, ContentHash: "h1"},
			{MessageID: m2b.ID, ContentHash: "h2b"},
		},
		ExtraContext: map[string]any{"tag": "B"},
	}, cache)
	if err != nil {
		t.Fatalf("r4 failed: %v", err)
	}
	if r4.Results[0].Before != "last=false|swipe=0|tag=B|g=v2|c=c2" {
		t.Fatalf("expected is_last change to invalidate cache for m1, got %q", r4.Results[0].Before)
	}
	if r4.Results[1].Before != "last=true|swipe=1|tag=B|g=v2|c=c2" {
		t.Fatalf("expected swipe_id=1 for second sibling m2b, got %q", r4.Results[1].Before)
	}
	if r4.Results[0].After != "tmp=leaked" {
		t.Fatalf("expected floor 0 to see its own setvar (tmp=leaked), got %q", r4.Results[0].After)
	}
	if strings.Contains(r4.Results[1].After, "leaked") {
		t.Fatalf("macro setvar leaked from floor 0 to floor 1: %q", r4.Results[1].After)
	}

	// Verify exported InvalidatePTRenderCache clears defaultPTRenderCache for chatID.
	defaultPTRenderCache.set(ptRenderCacheKey{chatID: chatRec.ID, messageID: m1.ID, contentHash: "z"}, PTRenderItemResult{})
	InvalidatePTRenderCache(chatRec.ID)
	if _, ok := defaultPTRenderCache.get(ptRenderCacheKey{chatID: chatRec.ID, messageID: m1.ID, contentHash: "z"}); ok {
		t.Fatalf("expected InvalidatePTRenderCache to clear cached entry")
	}
}

func TestPTRenderCacheInvalidationHelpers(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	chat1, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat 1: %v", err)
	}
	chat2, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat 2: %v", err)
	}
	msg1 := &model.Message{ChatID: chat1.ID, Role: "assistant", Content: "hi"}
	if err := st.AppendMessage(ctx, msg1); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}

	k1 := ptRenderCacheKey{chatID: chat1.ID, messageID: msg1.ID, contentHash: "h1"}
	k2 := ptRenderCacheKey{chatID: chat2.ID, messageID: 999, contentHash: "h2"}

	// 1. InvalidateAllPTRenderCache clears all chats.
	defaultPTRenderCache.set(k1, PTRenderItemResult{})
	defaultPTRenderCache.set(k2, PTRenderItemResult{})
	InvalidateAllPTRenderCache()
	if _, ok := defaultPTRenderCache.get(k1); ok {
		t.Fatalf("expected k1 cleared by InvalidateAllPTRenderCache")
	}
	if _, ok := defaultPTRenderCache.get(k2); ok {
		t.Fatalf("expected k2 cleared by InvalidateAllPTRenderCache")
	}

	// 2. persistDirtyVars with ChatDirty clears only chat1.
	defaultPTRenderCache.set(k1, PTRenderItemResult{})
	defaultPTRenderCache.set(k2, PTRenderItemResult{})
	svc.persistDirtyVars(ctx, chat1.ID, msg1, ejs.DirtyVarSnapshot{ChatDirty: true, Chat: map[string]any{"a": 1}})
	if _, ok := defaultPTRenderCache.get(k1); ok {
		t.Fatalf("expected k1 cleared on ChatDirty")
	}
	if _, ok := defaultPTRenderCache.get(k2); !ok {
		t.Fatalf("expected k2 kept on ChatDirty for chat1")
	}

	// 3. persistDirtyVars with MessageDirty clears only chat1.
	defaultPTRenderCache.set(k1, PTRenderItemResult{})
	svc.persistDirtyVars(ctx, chat1.ID, msg1, ejs.DirtyVarSnapshot{MessageDirty: true, Message: map[string]any{"b": 2}})
	if _, ok := defaultPTRenderCache.get(k1); ok {
		t.Fatalf("expected k1 cleared on MessageDirty")
	}
	if _, ok := defaultPTRenderCache.get(k2); !ok {
		t.Fatalf("expected k2 kept on MessageDirty for chat1")
	}

	// 4. persistDirtyVars with GlobalDirty clears all chats.
	defaultPTRenderCache.set(k1, PTRenderItemResult{})
	svc.persistDirtyVars(ctx, chat1.ID, msg1, ejs.DirtyVarSnapshot{GlobalDirty: true, Global: map[string]any{"g": 3}})
	if _, ok := defaultPTRenderCache.get(k1); ok {
		t.Fatalf("expected k1 cleared on GlobalDirty")
	}
	if _, ok := defaultPTRenderCache.get(k2); ok {
		t.Fatalf("expected k2 cleared on GlobalDirty")
	}
}
