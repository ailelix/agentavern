package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
)

func TestAllocateSumsExactly(t *testing.T) {
	got := allocate(prompt.Sections{
		"system":  1,
		"history": 1,
		"lore":    1,
	}, 100)

	var sum int64
	for _, k := range []string{"system", "history", "lore"} {
		v := got[k]
		if v != 33 && v != 34 {
			t.Fatalf("got[%q] = %d, want 33 or 34", k, v)
		}
		sum += v
	}
	if sum != 100 {
		t.Fatalf("sum = %d, want 100 (%v)", sum, got)
	}

	// Also verify zero units produce all zeros.
	zero := allocate(prompt.Sections{}, 50)
	for _, k := range prompt.SectionKeys {
		if zero[k] != 0 {
			t.Fatalf("zero[%q] = %d, want 0", k, zero[k])
		}
	}
}

func TestTurnStoresBreakdown(t *testing.T) {
	t.Run("two step tool loop", func(t *testing.T) {
		ctx := context.Background()
		st, db, ch, lore, chat, conn := setupTurnTest(t)

		userMsg := &model.Message{ChatID: chat.ID, Role: "user", Content: "Tell me more.", Status: "committed"}
		if err := st.AppendMessage(ctx, userMsg); err != nil {
			t.Fatalf("AppendMessage: %v", err)
		}
		branch, _ := st.Branch(ctx, userMsg.ID)

		fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
			out := make(chan llm.Event, 8)
			go func() {
				defer close(out)
				callIn := json.RawMessage(`{"query":"harbor"}`)
				out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "c1", Name: "lore_search", Input: callIn}}
				resText, err := tools[0].Execute(context.Background(), callIn)
				out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "c1", Name: "lore_search", Output: resText, IsError: err != nil}}
				out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true, Usage: model.TokenUsage{Input: 100}}
				out <- llm.Event{Kind: llm.EventText, Step: 2, Text: "Final."}
				out <- llm.Event{Kind: llm.EventStepEnd, Step: 2, HadToolCalls: false, Text: "Final.", Usage: model.TokenUsage{Input: 40, CacheRead: 160}}
				out <- llm.Event{Kind: llm.EventDone, Usage: model.TokenUsage{Input: 140, Output: 10, CacheRead: 160}}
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
			Target:      conn,
			Model:       conn.Model,
			ParentMsgID: userMsg.ID,
			MaxSteps:    4,
		}, func(Event) {})

		var run model.AgentRun
		if err := db.Where("kind = ? AND message_id = ?", "turn", userMsg.ID).First(&run).Error; err != nil {
			t.Fatalf("query turn AgentRun: %v", err)
		}
		var bd ContextBreakdown
		if err := json.Unmarshal([]byte(run.ContextBreakdown), &bd); err != nil {
			t.Fatalf("unmarshal ContextBreakdown %q: %v", run.ContextBreakdown, err)
		}
		if bd.PromptTokens != 200 {
			t.Fatalf("PromptTokens = %d, want 200", bd.PromptTokens)
		}
		if !bd.Exact {
			t.Fatalf("Exact = false, want true")
		}
		var catSum int64
		for _, v := range bd.Categories {
			catSum += v
		}
		if catSum != 200 {
			t.Fatalf("Categories sum = %d, want 200 (%v)", catSum, bd.Categories)
		}
		if bd.Categories["tools"] <= 0 {
			t.Fatalf("Categories[tools] = %d, want > 0", bd.Categories["tools"])
		}
		if bd.Categories["history"] <= 0 {
			t.Fatalf("Categories[history] = %d, want > 0", bd.Categories["history"])
		}
		if bd.Requests != 2 {
			t.Fatalf("Requests = %d, want 2", bd.Requests)
		}
	})

	t.Run("zero usage falls back to estimate", func(t *testing.T) {
		ctx := context.Background()
		st, db, ch, lore, chat, conn := setupTurnTest(t)

		userMsg := &model.Message{ChatID: chat.ID, Role: "user", Content: "Hello there.", Status: "committed"}
		if err := st.AppendMessage(ctx, userMsg); err != nil {
			t.Fatalf("AppendMessage: %v", err)
		}
		branch, _ := st.Branch(ctx, userMsg.ID)

		fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
			out := make(chan llm.Event, 4)
			go func() {
				defer close(out)
				out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Reply."}
				out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false, Text: "Reply."}
				out <- llm.Event{Kind: llm.EventDone}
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
			Target:      conn,
			Model:       conn.Model,
			ParentMsgID: userMsg.ID,
			MaxSteps:    2,
		}, func(Event) {})

		var run model.AgentRun
		if err := db.Where("kind = ? AND message_id = ?", "turn", userMsg.ID).First(&run).Error; err != nil {
			t.Fatalf("query turn AgentRun: %v", err)
		}
		var bd ContextBreakdown
		if err := json.Unmarshal([]byte(run.ContextBreakdown), &bd); err != nil {
			t.Fatalf("unmarshal ContextBreakdown: %v", err)
		}
		if bd.Exact {
			t.Fatalf("Exact = true, want false")
		}
		var catSum int64
		for _, v := range bd.Categories {
			catSum += v
		}
		if bd.PromptTokens <= 0 || bd.PromptTokens != catSum {
			t.Fatalf("PromptTokens = %d, catSum = %d, want > 0 and equal", bd.PromptTokens, catSum)
		}
	})

	t.Run("fallback draft uses fallback usage", func(t *testing.T) {
		ctx := context.Background()
		st, db, ch, lore, chat, conn := setupTurnTest(t)

		userMsg := &model.Message{ChatID: chat.ID, Role: "user", Content: "Fallback please.", Status: "committed"}
		if err := st.AppendMessage(ctx, userMsg); err != nil {
			t.Fatalf("AppendMessage: %v", err)
		}
		branch, _ := st.Branch(ctx, userMsg.ID)

		var calls int
		fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, toolChoice string) (<-chan llm.Event, error) {
			calls++
			callIdx := calls
			out := make(chan llm.Event, 8)
			go func() {
				defer close(out)
				if callIdx == 1 {
					callIn := json.RawMessage(`{"query":"harbor"}`)
					out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "c1", Name: "lore_search", Input: callIn}}
					resText, err := tools[0].Execute(context.Background(), callIn)
					out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "c1", Name: "lore_search", Output: resText, IsError: err != nil}}
					out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true, Usage: model.TokenUsage{Input: 100}}
					out <- llm.Event{Kind: llm.EventDone, Usage: model.TokenUsage{Input: 100, Output: 5}}
					return
				}
				if toolChoice != "none" {
					t.Errorf("fallback call toolChoice = %q, want none", toolChoice)
				}
				out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Fallback draft."}
				out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false, Text: "Fallback draft.", Usage: model.TokenUsage{Input: 77}}
				out <- llm.Event{Kind: llm.EventDone, Usage: model.TokenUsage{Input: 77, Output: 4}}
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
			Target:      conn,
			Model:       conn.Model,
			ParentMsgID: userMsg.ID,
			MaxSteps:    1,
		}, func(Event) {})

		var run model.AgentRun
		if err := db.Where("kind = ? AND message_id = ?", "turn", userMsg.ID).First(&run).Error; err != nil {
			t.Fatalf("query turn AgentRun: %v", err)
		}
		var bd ContextBreakdown
		if err := json.Unmarshal([]byte(run.ContextBreakdown), &bd); err != nil {
			t.Fatalf("unmarshal ContextBreakdown: %v", err)
		}
		if bd.PromptTokens != 77 {
			t.Fatalf("PromptTokens = %d, want 77", bd.PromptTokens)
		}
	})
}
