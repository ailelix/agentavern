package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

func TestTurnRecordsFirstPromptTokensMemoryIDAndCostSource(t *testing.T) {
	ctx := context.Background()
	st, db, ch, lore, chat, conn := setupTurnTest(t)

	inP, outP := 1.0, 2.0
	conn.Pricing = &llm.Pricing{Input: &inP, Output: &outP}

	greet := &model.Message{ChatID: chat.ID, Role: "assistant", Content: "Hi!", Status: "committed"}
	if err := st.AppendMessage(ctx, greet); err != nil {
		t.Fatalf("AppendMessage greet: %v", err)
	}
	mv := &model.MemoryVersion{ChatID: chat.ID, AnchorMessageID: greet.ID, Abstract: "earlier summary"}
	if err := st.SaveMemoryVersion(ctx, mv); err != nil {
		t.Fatalf("SaveMemoryVersion: %v", err)
	}
	if err := st.UpdateMessageMemoryVersion(ctx, greet.ID, &mv.ID); err != nil {
		t.Fatalf("UpdateMessageMemoryVersion: %v", err)
	}

	userMsg := &model.Message{ChatID: chat.ID, ParentID: &greet.ID, Role: "user", Content: "Continue.", Status: "committed"}
	if err := st.AppendMessage(ctx, userMsg); err != nil {
		t.Fatalf("AppendMessage user: %v", err)
	}
	branch, _ := st.Branch(ctx, userMsg.ID)

	step1Cost := 0.01
	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 8)
		go func() {
			defer close(out)
			callIn := json.RawMessage(`{"query":"harbor"}`)
			out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "c1", Name: "lore_search", Input: callIn}}
			resText, err := tools[0].Execute(context.Background(), callIn)
			out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "c1", Name: "lore_search", Output: resText, IsError: err != nil}}
			// Step 1: 120 uncached + 380 cached = 500 first prompt tokens; upstream cost present.
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true, Usage: model.TokenUsage{Input: 120, CacheRead: 380}, CostUSD: &step1Cost}
			// Step 2: larger prompt (should NOT replace first_prompt_tokens); no upstream cost -> estimated.
			out <- llm.Event{Kind: llm.EventText, Step: 2, Text: "Final answer."}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 2, HadToolCalls: false, Text: "Final answer.", Usage: model.TokenUsage{Input: 1000, Output: 500}}
			out <- llm.Event{Kind: llm.EventDone, Usage: model.TokenUsage{Input: 1120, CacheRead: 380, Output: 500}}
		}()
		return out, nil
	}

	RunTurn(ctx, TurnInput{
		Store:       st,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:       fakeRun,
		Chat:        chat,
		Character:   ch,
		Lore:        lore,
		Branch:      branch,
		Memory:      mv,
		Target:      conn,
		Model:       conn.Model,
		ParentMsgID: userMsg.ID,
		MaxSteps:    4,
	}, func(Event) {})

	var run model.AgentRun
	if err := db.Where("kind = ? AND message_id = ?", "turn", userMsg.ID).First(&run).Error; err != nil {
		t.Fatalf("query turn run: %v", err)
	}
	if run.FirstPromptTokens != 500 {
		t.Fatalf("FirstPromptTokens = %d, want 500 (120 + 380)", run.FirstPromptTokens)
	}
	if run.MemoryVersionID == nil || *run.MemoryVersionID != mv.ID {
		t.Fatalf("MemoryVersionID = %v, want %d", run.MemoryVersionID, mv.ID)
	}
	if run.CostSource != llm.CostSourceMixed {
		t.Fatalf("CostSource = %q, want %q", run.CostSource, llm.CostSourceMixed)
	}
	wantTotal := 0.01 + (1000*1.0+500*2.0)/1e6
	if run.CostUSD == nil || math.Abs(*run.CostUSD-wantTotal) > 1e-12 {
		t.Fatalf("CostUSD = %v, want %v", run.CostUSD, wantTotal)
	}
	var bd ContextBreakdown
	if err := json.Unmarshal([]byte(run.ContextBreakdown), &bd); err != nil {
		t.Fatalf("unmarshal breakdown: %v", err)
	}
	if bd.EstimatedPromptTokens <= 0 {
		t.Fatalf("EstimatedPromptTokens = %d, want > 0", bd.EstimatedPromptTokens)
	}
}

func TestTurnDoesNotSilentlyDropHistory(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)

	u1 := &model.Message{ChatID: chat.ID, Role: "user", Content: "Turn 1 preserved marker", Status: "committed"}
	_ = st.AppendMessage(ctx, u1)
	a1 := &model.Message{ChatID: chat.ID, ParentID: &u1.ID, Role: "assistant", Content: model.LongText(strings.Repeat("字", 800)), Status: "committed"}
	_ = st.AppendMessage(ctx, a1)
	u2 := &model.Message{ChatID: chat.ID, ParentID: &a1.ID, Role: "user", Content: "Turn 2", Status: "committed"}
	_ = st.AppendMessage(ctx, u2)
	branch, _ := st.Branch(ctx, u2.ID)

	var sawTurn1 bool
	fakeRun := func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		for _, m := range req.Messages {
			for _, p := range m.Parts {
				if strings.Contains(p.Text, "Turn 1 preserved marker") {
					sawTurn1 = true
				}
			}
		}
		out := make(chan llm.Event, 2)
		out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "ok"}
		out <- llm.Event{Kind: llm.EventDone}
		close(out)
		return out, nil
	}
	RunTurn(ctx, TurnInput{
		Store:            st,
		Log:              slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:            fakeRun,
		Chat:             chat,
		Character:        ch,
		Lore:             lore,
		Branch:           branch,
		Target:           conn,
		Model:            conn.Model,
		ParentMsgID:      u2.ID,
		MaxContextTokens: 100, // intentionally tiny; silent truncation must NOT happen
	}, func(Event) {})

	if !sawTurn1 {
		t.Fatalf("RunTurn silently dropped Turn 1 despite ADR-0003")
	}
}

func TestTurnOverflowCompactsAndRetriesOnce(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)

	u1 := &model.Message{ChatID: chat.ID, Role: "user", Content: "Old message", Status: "committed"}
	_ = st.AppendMessage(ctx, u1)
	a1 := &model.Message{ChatID: chat.ID, ParentID: &u1.ID, Role: "assistant", Content: "Old reply", Status: "committed"}
	_ = st.AppendMessage(ctx, a1)
	u2 := &model.Message{ChatID: chat.ID, ParentID: &a1.ID, Role: "user", Content: "New message", Status: "committed"}
	_ = st.AppendMessage(ctx, u2)
	branch, _ := st.Branch(ctx, u2.ID)

	// Case 1: overflow once -> compact -> retry succeeds.
	var calls, compacts int
	var events []Event
	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		calls++
		out := make(chan llm.Event, 2)
		if calls == 1 {
			out <- llm.Event{Kind: llm.EventError, Err: errors.New("context_length_exceeded")}
			close(out)
			return out, nil
		}
		out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Recovered reply"}
		out <- llm.Event{Kind: llm.EventDone}
		close(out)
		return out, nil
	}
	RunTurn(ctx, TurnInput{
		Store:       st,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:       fakeRun,
		Chat:        chat,
		Character:   ch,
		Lore:        lore,
		Branch:      branch,
		Target:      conn,
		Model:       conn.Model,
		ParentMsgID: u2.ID,
		OnOverflowCompact: func(_ context.Context, emit func(Event)) (*model.MemoryVersion, []model.Message, bool, error) {
			compacts++
			emit(Event{Kind: "compacting", Step: 1, Total: 1})
			return &model.MemoryVersion{ID: 99, AnchorMessageID: a1.ID, Abstract: "compact"}, branch[2:], true, nil
		},
	}, func(ev Event) { events = append(events, ev) })

	if calls != 2 || compacts != 1 {
		t.Fatalf("expected calls=2 compacts=1, got calls=%d compacts=%d", calls, compacts)
	}
	sawDone, sawCompact := false, false
	for _, ev := range events {
		if ev.Kind == "done" {
			sawDone = true
		}
		if ev.Kind == "compacting" && ev.Step == 1 {
			sawCompact = true
		}
	}
	if !sawDone || !sawCompact {
		t.Fatalf("sawDone=%v sawCompact=%v, want both true", sawDone, sawCompact)
	}

	// Case 2: retry still overflows -> must NOT loop past 2 attempts.
	calls, compacts = 0, 0
	var sawErr bool
	alwaysOverflow := func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		calls++
		out := make(chan llm.Event, 1)
		out <- llm.Event{Kind: llm.EventError, Err: errors.New("maximum context length exceeded")}
		close(out)
		return out, nil
	}
	RunTurn(ctx, TurnInput{
		Store:       st,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:       alwaysOverflow,
		Chat:        chat,
		Character:   ch,
		Lore:        lore,
		Branch:      branch,
		Target:      conn,
		Model:       conn.Model,
		ParentMsgID: u2.ID,
		OnOverflowCompact: func(_ context.Context, _ func(Event)) (*model.MemoryVersion, []model.Message, bool, error) {
			compacts++
			return &model.MemoryVersion{ID: 100, AnchorMessageID: a1.ID, Abstract: "compact2"}, branch[2:], true, nil
		},
	}, func(ev Event) {
		if ev.Kind == "error" {
			sawErr = true
		}
	})
	if calls != 2 || compacts != 1 || !sawErr {
		t.Fatalf("double overflow: calls=%d compacts=%d sawErr=%v, want 2/1/true", calls, compacts, sawErr)
	}
}

func TestPolishFixAndExtractRecordModelAndCost(t *testing.T) {
	ctx := context.Background()
	st, db, ch, lore, chat, conn := setupTurnTest(t)

	inP, outP := 2.0, 4.0
	conn.Pricing = &llm.Pricing{Input: &inP, Output: &outP}

	u1 := &model.Message{ChatID: chat.ID, Role: "user", Content: "Hi", Status: "committed"}
	_ = st.AppendMessage(ctx, u1)
	a1 := &model.Message{ChatID: chat.ID, ParentID: &u1.ID, Role: "assistant", Content: "Original long assistant text for polish test.", Status: "committed"}
	_ = st.AppendMessage(ctx, a1)
	branch, _ := st.Branch(ctx, a1.ID)

	upCost := 0.0042
	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 3)
		go func() {
			defer close(out)
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Revised long assistant text for polish test."}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, Text: "Revised long assistant text for polish test.", Usage: model.TokenUsage{Input: 500, Output: 250}, CostUSD: &upCost}
			out <- llm.Event{Kind: llm.EventDone, Usage: model.TokenUsage{Input: 500, Output: 250}, CostUSD: &upCost}
		}()
		return out, nil
	}

	RunPolish(ctx, PolishInput{
		Store:     st,
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:     fakeRun,
		Chat:      chat,
		Character: ch,
		Lore:      lore,
		Branch:    branch,
		Target:    conn,
		TargetMsg: a1,
		Mode:      "polish",
		Model:     conn.Model,
	}, func(Event) {})

	var pRun model.AgentRun
	if err := db.Where("chat_id = ? AND kind = ? AND status = ?", chat.ID, "polish", "done").First(&pRun).Error; err != nil {
		t.Fatalf("load polish run: %v", err)
	}
	if pRun.Model != conn.Model || pRun.CostSource != llm.CostSourceUpstream || pRun.CostUSD == nil || math.Abs(*pRun.CostUSD-upCost) > 1e-12 {
		t.Fatalf("unexpected polish run: model=%q cost=%v src=%q", pRun.Model, pRun.CostUSD, pRun.CostSource)
	}

	// State extract run records model, estimated cost, and cost_source.
	sc := state.Schema{Root: &state.Node{Type: "object", Properties: map[string]*state.Node{"hp": {Type: "number"}}}}
	if err := st.SaveStateSchema(ctx, &model.StateSchema{ChatID: chat.ID, Schema: sc}); err != nil {
		t.Fatalf("SaveStateSchema: %v", err)
	}
	extractRun := func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 2)
		go func() {
			defer close(out)
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, Usage: model.TokenUsage{Input: 1000, Output: 500}}
			out <- llm.Event{Kind: llm.EventDone, Usage: model.TokenUsage{Input: 1000, Output: 500}}
		}()
		return out, nil
	}
	if err := RunStateExtract(ctx, ExtractInput{
		Store:          st,
		Log:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:          extractRun,
		ChatID:         chat.ID,
		AssistantMsgID: a1.ID,
		Target:         conn,
		UserText:       "Hi",
		AssistantText:  "Hello",
	}); err != nil {
		t.Fatalf("RunStateExtract: %v", err)
	}

	var eRun model.AgentRun
	if err := db.Where("chat_id = ? AND kind = ? AND status = ?", chat.ID, "state_extract", "done").First(&eRun).Error; err != nil {
		t.Fatalf("load state_extract run: %v", err)
	}
	wantExt := (1000*2.0 + 500*4.0) / 1e6
	if eRun.Model != conn.Model || eRun.CostSource != llm.CostSourceEstimated || eRun.CostUSD == nil || math.Abs(*eRun.CostUSD-wantExt) > 1e-12 {
		t.Fatalf("unexpected state_extract run: model=%q cost=%v src=%q", eRun.Model, eRun.CostUSD, eRun.CostSource)
	}
}

func TestFixedTokensExcludesHistoricalLoreToolEvents(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)

	runOne := func(withLoreHistory bool) int {
		localChat := &model.Chat{CharacterID: ch.ID, Title: "fix-tok"}
		if err := st.CreateChat(ctx, localChat); err != nil {
			t.Fatalf("CreateChat: %v", err)
		}
		u1 := &model.Message{ChatID: localChat.ID, Role: "user", Content: "Turn 1", Status: "committed"}
		_ = st.AppendMessage(ctx, u1)
		var teStr model.LongText
		if withLoreHistory {
			te, _ := json.Marshal(llm.ToolEvents{
				Steps: []llm.ToolStep{{
					Calls:   []llm.ToolCall{{ID: "l1", Name: "lore_read", Input: json.RawMessage(`{"id":1}`)}},
					Results: []llm.ToolResult{{CallID: "l1", Name: "lore_read", Output: strings.Repeat("世界书历史内容", 300)}},
				}},
			})
			teStr = model.LongText(te)
		}
		a1 := &model.Message{ChatID: localChat.ID, ParentID: &u1.ID, Role: "assistant", Content: "Reply 1", ToolEvents: teStr, Status: "committed"}
		_ = st.AppendMessage(ctx, a1)
		u2 := &model.Message{ChatID: localChat.ID, ParentID: &a1.ID, Role: "user", Content: "Turn 2", Status: "committed"}
		_ = st.AppendMessage(ctx, u2)
		branch, _ := st.Branch(ctx, u2.ID)

		var gotFixed int
		fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
			out := make(chan llm.Event, 2)
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "ok"}
			out <- llm.Event{Kind: llm.EventDone}
			close(out)
			return out, nil
		}
		RunTurn(ctx, TurnInput{
			Store:       st,
			Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			RunFn:       fakeRun,
			Chat:        localChat,
			Character:   ch,
			Lore:        lore,
			Branch:      branch,
			Target:      conn,
			Model:       conn.Model,
			ParentMsgID: u2.ID,
			MaxSteps:    2,
			OnCommitted: func(c TurnCommit) {
				gotFixed = c.FixedTokens
			},
		}, func(Event) {})
		return gotFixed
	}

	_ = chat
	baseFixed := runOne(false)
	withLoreFixed := runOne(true)
	if baseFixed <= 0 {
		t.Fatalf("expected positive baseFixed, got %d", baseFixed)
	}
	if withLoreFixed != baseFixed {
		t.Fatalf("historical lore_read polluted FixedTokens: base=%d withLore=%d", baseFixed, withLoreFixed)
	}
}
