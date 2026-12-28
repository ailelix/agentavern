package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
)

func setupTurnTest(t *testing.T) (*store.Store, *gorm.DB, *model.Character, []model.LoreEntry, *model.Chat, *llm.Target) {
	t.Helper()
	ctx := context.Background()

	dsn := filepath.Join(t.TempDir(), "turn.db")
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

	st := store.New(db)
	g := &store.CharacterGraph{
		Character: &model.Character{Name: "Alice", FirstMes: "Hello."},
		Lorebook:  &model.Lorebook{Name: "World"},
		LoreEntries: []model.LoreEntry{
			{Title: "Clocktower", Keys: []string{"clocktower"}, Content: "Silver clocktower.", Enabled: true, Zone: "search", Order: 1},
			{Title: "Harbor", Keys: []string{"harbor"}, Content: "Busy harbor.", Enabled: true, Zone: "search", Order: 2},
		},
	}
	if err := st.CreateCharacterGraph(ctx, g); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chat := &model.Chat{CharacterID: g.Character.ID, Title: "Test"}
	if err := st.CreateChat(ctx, chat); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	target := &llm.Target{
		Source:  model.SourceCustomOpenAIChat,
		Secrets: model.ProviderSecrets{APIKey: "sk-test"},
		Model:   "gpt-test",
	}
	return st, db, g.Character, g.LoreEntries, chat, target
}

func TestTurnScratchAndToolEvents(t *testing.T) {
	ctx := context.Background()
	st, db, ch, lore, chat, conn := setupTurnTest(t)
	lore[1].Content = strings.Repeat("海", 600)

	userMsg := &model.Message{ChatID: chat.ID, Role: "user", Content: "Tell me about the harbor.", Status: "committed"}
	if err := st.AppendMessage(ctx, userMsg); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	// Note: pass no keyword hits by testing a query without matching keyword, e.g. modify user text for lore_search only.
	userMsg2 := &model.Message{ChatID: chat.ID, Role: "user", Content: "Tell me more.", Status: "committed"}
	if err := st.AppendMessage(ctx, userMsg2); err != nil {
		t.Fatalf("AppendMessage 2: %v", err)
	}
	branch, _ := st.Branch(ctx, userMsg2.ID)

	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 8)
		go func() {
			defer close(out)
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Let me check..."}
			callIn := json.RawMessage(`{"query":"harbor"}`)
			out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "c1", Name: "lore_search", Input: callIn}}
			resText, err := tools[0].Execute(context.Background(), callIn)
			out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "c1", Name: "lore_search", Output: resText, IsError: err != nil}}
			readIn, _ := json.Marshal(struct {
				ID uint64 `json:"id"`
			}{ID: lore[1].ID})
			out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "c2", Name: "lore_read", Input: readIn}}
			readText, readErr := tools[1].Execute(context.Background(), readIn)
			out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "c2", Name: "lore_read", Output: readText, IsError: readErr != nil}}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true, Text: "Let me check..."}
			out <- llm.Event{Kind: llm.EventText, Step: 2, Text: "Final narrative."}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 2, HadToolCalls: false, Text: "Final narrative."}
			out <- llm.Event{Kind: llm.EventDone, Usage: model.TokenUsage{Input: 10, Output: 5}}
		}()
		return out, nil
	}

	var events []Event
	RunTurn(ctx, TurnInput{
		Store:       st,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:       fakeRun,
		Chat:        chat,
		Character:   ch,
		Lore:        lore,
		Branch:      branch,
		Target:      conn,
		ProfileName: "TestProfile",
		Model:       conn.Model,
		ParentMsgID: userMsg2.ID,
		MaxSteps:    6,
	}, func(ev Event) { events = append(events, ev) })

	var doneMsg *model.Message
	var sawScratch bool
	for _, ev := range events {
		if ev.Kind == "scratch" && ev.Text == "Let me check..." {
			sawScratch = true
		}
		if ev.Kind == "done" {
			doneMsg = ev.Message
		}
	}
	if !sawScratch || doneMsg == nil {
		t.Fatalf("missing scratch or done event: sawScratch=%v done=%+v", sawScratch, doneMsg)
	}
	if doneMsg.Content != "Final narrative." || doneMsg.Scratch != "Let me check..." {
		t.Fatalf("unexpected persisted msg: content=%q scratch=%q", doneMsg.Content, doneMsg.Scratch)
	}
	var te llm.ToolEvents
	if err := json.Unmarshal([]byte(doneMsg.ToolEvents), &te); err != nil {
		t.Fatalf("unmarshal ToolEvents: %v", err)
	}
	if len(te.Steps) != 1 || len(te.Steps[0].Calls) != 2 || te.Steps[0].Calls[0].Name != "lore_search" {
		t.Fatalf("unexpected ToolEvents: %+v", te)
	}

	var run model.AgentRun
	if err := db.Where("kind = ? AND message_id = ?", "turn", userMsg2.ID).First(&run).Error; err != nil {
		t.Fatalf("query turn AgentRun: %v", err)
	}
	if run.ProfileName != "TestProfile" || run.Model != "gpt-test" || run.DurationMs < 0 {
		t.Fatalf("expected ProfileName, Model, DurationMs on AgentRun, got %+v", run)
	}
	var runSteps turnRunSteps
	if err := json.Unmarshal([]byte(run.Steps), &runSteps); err != nil {
		t.Fatalf("unmarshal AgentRun.Steps: %v", err)
	}
	if len(runSteps.Steps) != 2 || len(runSteps.Steps[0].Calls) != 2 {
		t.Fatalf("expected 2 steps with 2 calls in step 1, got %+v", runSteps)
	}
	readCall := runSteps.Steps[0].Calls[1]
	if readCall.Name != "lore_read" || !strings.HasSuffix(readCall.Output, "…") || len([]rune(readCall.Output)) != callOutputMaxRunes+1 {
		t.Fatalf("expected truncated lore_read output (%d runes + …), got len=%d output=%q", callOutputMaxRunes, len([]rune(readCall.Output)), readCall.Output)
	}
}

func TestTurnMaxStepsFallback(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)

	userMsg := &model.Message{ChatID: chat.ID, Role: "user", Content: "Go.", Status: "committed"}
	_ = st.AppendMessage(ctx, userMsg)
	branch, _ := st.Branch(ctx, userMsg.ID)

	calls := 0
	var gotFallbackToolChoice string
	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, toolChoice string) (<-chan llm.Event, error) {
		calls++
		out := make(chan llm.Event, 4)
		go func(idx int, tc string) {
			defer close(out)
			if idx == 1 {
				out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "c1", Name: "dice_roll", Input: json.RawMessage(`{"expr":"1d6"}`)}}
				out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "c1", Name: "dice_roll", Output: "4"}}
				out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true}
				out <- llm.Event{Kind: llm.EventDone, Usage: model.TokenUsage{Output: 3}}
				return
			}
			gotFallbackToolChoice = tc
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Fallback draft."}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false, Text: "Fallback draft."}
			out <- llm.Event{Kind: llm.EventDone, Usage: model.TokenUsage{Output: 4}}
		}(calls, toolChoice)
		return out, nil
	}

	var doneMsg *model.Message
	RunTurn(ctx, TurnInput{
		Store:       st,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:       fakeRun,
		Chat:        chat,
		Character:   ch,
		Lore:        lore,
		Branch:      branch,
		Target:      conn,
		ParentMsgID: userMsg.ID,
		MaxSteps:    1,
	}, func(ev Event) {
		if ev.Kind == "done" {
			doneMsg = ev.Message
		}
	})

	if calls != 2 || gotFallbackToolChoice != "none" {
		t.Fatalf("expected 2 calls with fallback toolChoice=none, got calls=%d tc=%q", calls, gotFallbackToolChoice)
	}
	if doneMsg == nil || doneMsg.Content != "Fallback draft." {
		t.Fatalf("unexpected fallback message: %+v", doneMsg)
	}
}

func TestTurnKeywordStepZeroAndNoReloadNextTurn(t *testing.T) {
	ctx := context.Background()
	st, db, ch, lore, chat, conn := setupTurnTest(t)

	u1 := &model.Message{ChatID: chat.ID, Role: "user", Content: "Meet at the clocktower.", Status: "committed"}
	_ = st.AppendMessage(ctx, u1)
	b1, _ := st.Branch(ctx, u1.ID)

	var firstReq llm.Request
	fakeRun := func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		firstReq = req
		out := make(chan llm.Event, 4)
		out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "At the clocktower..."}
		out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false, Text: "At the clocktower..."}
		out <- llm.Event{Kind: llm.EventDone}
		close(out)
		return out, nil
	}

	var a1 *model.Message
	RunTurn(ctx, TurnInput{
		Store:       st,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:       fakeRun,
		Chat:        chat,
		Character:   ch,
		Lore:        lore,
		Branch:      b1,
		Target:      conn,
		ParentMsgID: u1.ID,
	}, func(ev Event) {
		if ev.Kind == "done" {
			a1 = ev.Message
		}
	})

	if a1 == nil {
		t.Fatal("expected first assistant message")
	}
	var te llm.ToolEvents
	if err := json.Unmarshal([]byte(a1.ToolEvents), &te); err != nil {
		t.Fatalf("unmarshal ToolEvents: %v", err)
	}
	if len(te.Steps) != 1 || te.Steps[0].Calls[0].Name != "lore_read" || !strings.HasPrefix(te.Steps[0].Calls[0].ID, "kw_") {
		t.Fatalf("expected keyword pseudo-call at step 0, got %+v", te)
	}
	// First request must also contain the synthetic keyword tool_call + tool_result.
	var sawToolResultInReq1 bool
	for _, m := range firstReq.Messages {
		if m.Role == "tool" && len(m.Parts) == 1 && m.Parts[0].ToolResult != nil {
			sawToolResultInReq1 = true
		}
	}
	if !sawToolResultInReq1 {
		t.Fatalf("expected keyword tool result in turn 1 request")
	}

	var run1 model.AgentRun
	if err := db.Where("kind = ? AND message_id = ?", "turn", u1.ID).First(&run1).Error; err != nil {
		t.Fatalf("query turn 1 AgentRun: %v", err)
	}
	var run1Steps turnRunSteps
	if err := json.Unmarshal([]byte(run1.Steps), &run1Steps); err != nil {
		t.Fatalf("unmarshal turn 1 AgentRun.Steps: %v", err)
	}
	if len(run1Steps.Steps) < 2 || !run1Steps.Steps[0].Pseudo || run1Steps.Steps[0].Step != 0 || len(run1Steps.Steps[0].Calls) != 1 {
		t.Fatalf("expected step 0 pseudo call in AgentRun.Steps, got %+v", run1Steps.Steps)
	}

	// Turn 2 mentions "clocktower" again: must replay step 0 from a1 and NOT add another kw_ step.
	u2 := &model.Message{ChatID: chat.ID, ParentID: &a1.ID, Role: "user", Content: "The clocktower chimes.", Status: "committed"}
	_ = st.AppendMessage(ctx, u2)
	b2, _ := st.Branch(ctx, u2.ID)

	var secondReq llm.Request
	var a2 *model.Message
	RunTurn(ctx, TurnInput{
		Store:       st,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Chat:        chat,
		Character:   ch,
		Lore:        lore,
		Branch:      b2,
		Target:      conn,
		ParentMsgID: u2.ID,
		RunFn: func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
			secondReq = req
			out := make(chan llm.Event, 4)
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "It rings loudly."}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false, Text: "It rings loudly."}
			out <- llm.Event{Kind: llm.EventDone}
			close(out)
			return out, nil
		},
	}, func(ev Event) {
		if ev.Kind == "done" {
			a2 = ev.Message
		}
	})

	if a2.ToolEvents != "" {
		t.Fatalf("expected clocktower NOT reloaded on turn 2, got ToolEvents=%q", a2.ToolEvents)
	}
	// secondReq must still replay the clocktower tool_call/tool_result from a1.
	kwReplayCount := 0
	for _, m := range secondReq.Messages {
		for _, p := range m.Parts {
			if p.ToolCall != nil && strings.HasPrefix(p.ToolCall.ID, "kw_") {
				kwReplayCount++
			}
		}
	}
	if kwReplayCount != 1 {
		t.Fatalf("expected clocktower pseudo-call replayed once in turn 2 request, got %d", kwReplayCount)
	}
}

func TestTurnWithReviewEditAndCommit(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)

	u := &model.Message{ChatID: chat.ID, Role: "user", Content: "Hi.", Status: "committed"}
	_ = st.AppendMessage(ctx, u)
	branch, _ := st.Branch(ctx, u.ID)

	phase := 0
	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		phase++
		out := make(chan llm.Event, 8)
		go func(p int) {
			defer close(out)
			if p == 1 {
				out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Initial rough draft."}
				out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false, Text: "Initial rough draft."}
				out <- llm.Event{Kind: llm.EventDone}
				return
			}
			// Review phase: call edit_draft then commit_draft.
			var editTool, commitTool llm.Tool
			for _, tl := range tools {
				if tl.Name == "edit_draft" {
					editTool = tl
				}
				if tl.Name == "commit_draft" {
					commitTool = tl
				}
			}
			editIn := json.RawMessage(`{"old":"rough","new":"polished"}`)
			out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "r1", Name: "edit_draft", Input: editIn}}
			editOut, _ := editTool.Execute(context.Background(), editIn)
			out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "r1", Name: "edit_draft", Output: editOut}}

			commitIn := json.RawMessage(`{}`)
			out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "r2", Name: "commit_draft", Input: commitIn}}
			commitOut, _ := commitTool.Execute(context.Background(), commitIn)
			out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "r2", Name: "commit_draft", Output: commitOut}}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true}
			out <- llm.Event{Kind: llm.EventDone}
		}(phase)
		return out, nil
	}

	var sawDraftEdit bool
	var doneMsg *model.Message
	RunTurn(ctx, TurnInput{
		Store:         st,
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:         fakeRun,
		Chat:          chat,
		Character:     ch,
		Lore:          lore,
		Branch:        branch,
		Target:        conn,
		ParentMsgID:   u.ID,
		ReviewEnabled: true,
	}, func(ev Event) {
		if ev.Kind == "draft_edit" && ev.Old == "rough" && ev.New == "polished" {
			sawDraftEdit = true
		}
		if ev.Kind == "done" {
			doneMsg = ev.Message
		}
	})

	if !sawDraftEdit || doneMsg == nil {
		t.Fatalf("expected draft_edit and done: sawDraftEdit=%v done=%+v", sawDraftEdit, doneMsg)
	}
	if doneMsg.Content != "Initial polished draft." {
		t.Fatalf("Content = %q, want Initial polished draft.", doneMsg.Content)
	}
	if doneMsg.ToolEvents != "" {
		t.Fatalf("review tool calls must NOT be saved in ToolEvents, got %q", doneMsg.ToolEvents)
	}
}

func TestRunPolishInPlaceAndRecordsOriginal(t *testing.T) {
	ctx := context.Background()
	st, db, ch, lore, chat, conn := setupTurnTest(t)

	u := &model.Message{ChatID: chat.ID, Role: "user", Content: "Hi.", Status: "committed"}
	_ = st.AppendMessage(ctx, u)
	a := &model.Message{ChatID: chat.ID, ParentID: &u.ID, Role: "assistant", Content: "Original draft line.", Status: "committed"}
	_ = st.AppendMessage(ctx, a)
	branch, _ := st.Branch(ctx, a.ID)

	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 6)
		go func() {
			defer close(out)
			var editTool, commitTool llm.Tool
			for _, tl := range tools {
				if tl.Name == "edit_draft" {
					editTool = tl
				}
				if tl.Name == "commit_draft" {
					commitTool = tl
				}
			}
			in := json.RawMessage(`{"old":"Original","new":"Refined"}`)
			_, _ = editTool.Execute(context.Background(), in)
			_, _ = commitTool.Execute(context.Background(), json.RawMessage(`{}`))
			out <- llm.Event{Kind: llm.EventDone, Usage: model.TokenUsage{Output: 12}}
		}()
		return out, nil
	}

	var doneMsg *model.Message
	RunPolish(ctx, PolishInput{
		Store:     st,
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:     fakeRun,
		Chat:      chat,
		Character: ch,
		Lore:      lore,
		Branch:    branch,
		Target:    conn,
		TargetMsg: a,
	}, func(ev Event) {
		if ev.Kind == "done" {
			doneMsg = ev.Message
		}
	})

	if doneMsg == nil || doneMsg.Content != "Refined draft line." {
		t.Fatalf("unexpected polish result: %+v", doneMsg)
	}

	// Verify updated in place (no new swipe created).
	swipes, _ := st.Children(ctx, &u.ID, chat.ID)
	if len(swipes) != 1 || swipes[0].Content != "Refined draft line." {
		t.Fatalf("expected in-place update without extra swipe, got %+v", swipes)
	}

	var run model.AgentRun
	if err := db.Where("kind = ? AND message_id = ?", "polish", a.ID).First(&run).Error; err != nil {
		t.Fatalf("query polish AgentRun: %v", err)
	}
	if !strings.Contains(string(run.Steps), "Original draft line.") || !strings.Contains(string(run.Steps), "Refined") {
		t.Fatalf("expected original and edits in AgentRun.Steps, got %q", run.Steps)
	}
}

// A fix that answers with a whole new body instead of edit_draft calls replaces the message;
// a short tool-free remark does not.
func TestRunPolishFixAcceptsFullRewrite(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)

	u := &model.Message{ChatID: chat.ID, Role: "user", Content: "Hi.", Status: "committed"}
	_ = st.AppendMessage(ctx, u)
	a := &model.Message{ChatID: chat.ID, ParentID: &u.ID, Role: "assistant", Content: "The three women arrive at the ship.", Status: "committed"}
	_ = st.AppendMessage(ctx, a)
	branch, _ := st.Branch(ctx, a.ID)

	for _, tc := range []struct{ reply, want string }{
		{"Only the empty meadow greets you.", "Only the empty meadow greets you."},
		{"好的", "The three women arrive at the ship."},
	} {
		var userPrompt string
		fakeRun := func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
			last := req.Messages[len(req.Messages)-1]
			userPrompt = last.Parts[len(last.Parts)-1].Text
			out := make(chan llm.Event, 4)
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: tc.reply}
			out <- llm.Event{Kind: llm.EventDone}
			close(out)
			return out, nil
		}
		var doneMsg *model.Message
		RunPolish(ctx, PolishInput{
			Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), RunFn: fakeRun,
			Chat: chat, Character: ch, Lore: lore, Branch: branch, Target: conn, TargetMsg: a,
			Mode: "fix", Instruction: "nobody has arrived yet",
		}, func(ev Event) {
			if ev.Kind == "done" {
				doneMsg = ev.Message
			}
		})
		if doneMsg == nil || string(doneMsg.Content) != tc.want {
			t.Fatalf("reply %q: got %+v, want content %q", tc.reply, doneMsg, tc.want)
		}
		if !strings.Contains(userPrompt, "修改意见：nobody has arrived yet") || !strings.Contains(userPrompt, "edit_draft") {
			t.Fatalf("fix prompt missing instruction or tool hint: %q", userPrompt)
		}
	}
}

// Sanity check that prompt.Build accepts keyword placeholder branch directly.
var _ = prompt.Build

func TestTurnLoreInContextAndOutsideRawWindow(t *testing.T) {
	ctx := context.Background()
	st, _, ch, baseLore, chat, conn := setupTurnTest(t)

	// Add a constant prefix entry to verify constant prefix entries are also marked in-context.
	prefixEntry := model.LoreEntry{
		ID:         999,
		LorebookID: baseLore[0].LorebookID,
		Title:      "World Rules",
		Content:    "Always active prefix rule.",
		Enabled:    true,
		Constant:   true,
		Zone:       "prefix",
		Order:      0,
	}
	lore := append(baseLore, prefixEntry)

	marshalRead := func(id uint64) model.LongText {
		in, _ := json.Marshal(struct {
			ID uint64 `json:"id"`
		}{ID: id})
		b, _ := json.Marshal(llm.ToolEvents{
			Steps: []llm.ToolStep{{
				Calls: []llm.ToolCall{{
					ID:    "read_call",
					Name:  "lore_read",
					Input: in,
				}},
			}},
		})
		return model.LongText(b)
	}

	// Old turn (outside raw window) loaded baseLore[0].ID ("Clocktower").
	u0 := &model.Message{ChatID: chat.ID, Role: "user", Content: "Old turn.", Status: "committed"}
	_ = st.AppendMessage(ctx, u0)
	a0 := &model.Message{ChatID: chat.ID, ParentID: &u0.ID, Role: "assistant", Content: "Old reply.", ToolEvents: marshalRead(baseLore[0].ID), Status: "committed"}
	_ = st.AppendMessage(ctx, a0)

	// Recent turn (inside raw window) loaded baseLore[1].ID ("Harbor").
	u1 := &model.Message{ChatID: chat.ID, ParentID: &a0.ID, Role: "user", Content: "Recent turn.", Status: "committed"}
	_ = st.AppendMessage(ctx, u1)
	a1 := &model.Message{ChatID: chat.ID, ParentID: &u1.ID, Role: "assistant", Content: "Recent reply.", ToolEvents: marshalRead(baseLore[1].ID), Status: "committed"}
	_ = st.AppendMessage(ctx, a1)

	u2 := &model.Message{ChatID: chat.ID, ParentID: &a1.ID, Role: "user", Content: "Next turn.", Status: "committed"}
	_ = st.AppendMessage(ctx, u2)

	fullBranch, _ := st.Branch(ctx, u2.ID)
	promptBranch := fullBranch[2:] // excludes u0, a0

	var readWinOut, readPrefixOut, readOutOfWin1, readOutOfWin2 string
	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 4)
		go func() {
			defer close(out)
			var readTool llm.Tool
			for _, tl := range tools {
				if tl.Name == "lore_read" {
					readTool = tl
					break
				}
			}
			marshalID := func(id uint64) json.RawMessage {
				b, _ := json.Marshal(struct {
					ID uint64 `json:"id"`
				}{ID: id})
				return b
			}
			readWinOut, _ = readTool.Execute(context.Background(), marshalID(lore[1].ID))
			readPrefixOut, _ = readTool.Execute(context.Background(), marshalID(lore[2].ID))
			readOutOfWin1, _ = readTool.Execute(context.Background(), marshalID(lore[0].ID))
			readOutOfWin2, _ = readTool.Execute(context.Background(), marshalID(lore[0].ID))

			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Done."}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false, Text: "Done."}
			out <- llm.Event{Kind: llm.EventDone}
		}()
		return out, nil
	}

	RunTurn(ctx, TurnInput{
		Store:        st,
		Log:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:        fakeRun,
		Chat:         chat,
		Character:    ch,
		Lore:         lore,
		Branch:       fullBranch,
		PromptBranch: promptBranch,
		Target:       conn,
		ParentMsgID:  u2.ID,
	}, func(Event) {})

	if !strings.Contains(readWinOut, "已在上文中，无需重复读取") {
		t.Fatalf("expected in-window lore_read to return notice, got %q", readWinOut)
	}
	if !strings.Contains(readPrefixOut, "已在上文中，无需重复读取") {
		t.Fatalf("expected constant prefix lore_read to return notice, got %q", readPrefixOut)
	}
	if readOutOfWin1 != "Silver clocktower." {
		t.Fatalf("expected out-of-window lore_read to return full content, got %q", readOutOfWin1)
	}
	if !strings.Contains(readOutOfWin2, "已在上文中，无需重复读取") {
		t.Fatalf("expected second read of same entry in same turn to return notice, got %q", readOutOfWin2)
	}
}

func TestTurnStripsInlineThinkingTags(t *testing.T) {
	ctx := context.Background()
	st, db, ch, lore, chat, conn := setupTurnTest(t)

	u1 := &model.Message{ChatID: chat.ID, Role: "user", Content: "Begin.", Status: "committed"}
	_ = st.AppendMessage(ctx, u1)
	branch, _ := st.Branch(ctx, u1.ID)

	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 4)
		raw := "先在内部想一下。<｜end▁of▁thinking｜>\n\n真正的正文回复。"
		out <- llm.Event{Kind: llm.EventText, Step: 1, Text: raw}
		out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false, Text: raw}
		out <- llm.Event{Kind: llm.EventDone}
		close(out)
		return out, nil
	}

	var doneMsg *model.Message
	RunTurn(ctx, TurnInput{
		Store:       st,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:       fakeRun,
		Chat:        chat,
		Character:   ch,
		Lore:        lore,
		Branch:      branch,
		Target:      conn,
		ParentMsgID: u1.ID,
	}, func(ev Event) {
		if ev.Kind == "done" {
			doneMsg = ev.Message
		}
	})

	if doneMsg == nil {
		t.Fatalf("expected done message")
	}
	if string(doneMsg.Content) != "真正的正文回复。" {
		t.Fatalf("stored content = %q, want %q", doneMsg.Content, "真正的正文回复。")
	}

	var run model.AgentRun
	if err := db.Order("id DESC").First(&run).Error; err != nil {
		t.Fatalf("load AgentRun: %v", err)
	}
	var steps turnRunSteps
	if err := json.Unmarshal([]byte(run.Steps), &steps); err != nil {
		t.Fatalf("unmarshal AgentRun.Steps: %v", err)
	}
	if steps.Reasoning != "先在内部想一下。" {
		t.Fatalf("AgentRun reasoning = %q, want %q", steps.Reasoning, "先在内部想一下。")
	}
}

func TestReviewInstructionWithSkills(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)

	u := &model.Message{ChatID: chat.ID, Role: "user", Content: "Hi.", Status: "committed"}
	_ = st.AppendMessage(ctx, u)
	branch, _ := st.Branch(ctx, u.ID)

	var reqs []llm.Request
	fakeRun := func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		reqs = append(reqs, req)
		idx := len(reqs)
		out := make(chan llm.Event, 4)
		go func() {
			defer close(out)
			if idx == 1 {
				out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Draft."}
				out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false, Text: "Draft."}
			}
			out <- llm.Event{Kind: llm.EventDone}
		}()
		return out, nil
	}

	RunTurn(ctx, TurnInput{
		Store:         st,
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:         fakeRun,
		Chat:          chat,
		Character:     ch,
		Lore:          lore,
		Branch:        branch,
		Target:        conn,
		ParentMsgID:   u.ID,
		ReviewEnabled: true,
		Skills:        []model.Skill{{Name: "humanizer-zh", Content: "X"}},
	}, func(Event) {})

	if len(reqs) < 2 {
		t.Fatalf("expected at least 2 LLM requests (main + review), got %d", len(reqs))
	}
	var mainText strings.Builder
	for _, m := range reqs[0].Messages {
		for _, p := range m.Parts {
			mainText.WriteString(p.Text)
		}
	}
	if !strings.Contains(mainText.String(), "【技能：humanizer-zh】") {
		t.Fatalf("main loop request missing skill block:\n%s", mainText.String())
	}
	lastRevMsg := reqs[1].Messages[len(reqs[1].Messages)-1]
	lastRevText := lastRevMsg.Parts[len(lastRevMsg.Parts)-1].Text
	wantSuffix := "（humanizer-zh）逐句检查文风，不符合的地方用 edit_draft 修改"
	if !strings.HasSuffix(lastRevText, wantSuffix) {
		t.Fatalf("review instruction = %q, want suffix %q", lastRevText, wantSuffix)
	}
}

func TestReviewInstructionWithoutSkills(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)

	u := &model.Message{ChatID: chat.ID, Role: "user", Content: "Hi.", Status: "committed"}
	_ = st.AppendMessage(ctx, u)
	branch, _ := st.Branch(ctx, u.ID)

	var reqs []llm.Request
	fakeRun := func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		reqs = append(reqs, req)
		idx := len(reqs)
		out := make(chan llm.Event, 4)
		go func() {
			defer close(out)
			if idx == 1 {
				out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Draft."}
				out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false, Text: "Draft."}
			}
			out <- llm.Event{Kind: llm.EventDone}
		}()
		return out, nil
	}

	RunTurn(ctx, TurnInput{
		Store:         st,
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:         fakeRun,
		Chat:          chat,
		Character:     ch,
		Lore:          lore,
		Branch:        branch,
		Target:        conn,
		ParentMsgID:   u.ID,
		ReviewEnabled: true,
	}, func(Event) {})

	if len(reqs) < 2 {
		t.Fatalf("expected at least 2 LLM requests, got %d", len(reqs))
	}
	lastRevMsg := reqs[1].Messages[len(reqs[1].Messages)-1]
	lastRevText := lastRevMsg.Parts[len(lastRevMsg.Parts)-1].Text
	if lastRevText != reviewInstruction {
		t.Fatalf("review instruction = %q, want %q", lastRevText, reviewInstruction)
	}
}

func TestWebToolErrorsDoNotFailTurn(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)

	u := &model.Message{ChatID: chat.ID, Role: "user", Content: "查一下资料。", Status: "committed"}
	if err := st.AppendMessage(ctx, u); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	branch, _ := st.Branch(ctx, u.ID)

	webErr := errors.New("network unreachable")
	fakeWeb := &fakeWebTools{
		webFn: func(context.Context, string) (string, error) {
			return "", webErr
		},
	}

	var toolOut string
	var toolIsErr bool
	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 8)
		go func() {
			defer close(out)
			var webTool *llm.Tool
			for i := range tools {
				if tools[i].Name == "web_search" {
					webTool = &tools[i]
					break
				}
			}
			callIn := json.RawMessage(`{"query":"test"}`)
			out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "w1", Name: "web_search", Input: callIn}}
			resText, err := webTool.Execute(context.Background(), callIn)
			toolOut, toolIsErr = resText, err != nil
			out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "w1", Name: "web_search", Output: resText, IsError: err != nil}}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true}
			out <- llm.Event{Kind: llm.EventText, Step: 2, Text: "Recovered reply."}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 2, HadToolCalls: false, Text: "Recovered reply."}
			out <- llm.Event{Kind: llm.EventDone}
		}()
		return out, nil
	}

	var doneMsg *model.Message
	var runErr error
	RunTurn(ctx, TurnInput{
		Store:       st,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:       fakeRun,
		Chat:        chat,
		Character:   ch,
		Lore:        lore,
		Branch:      branch,
		Target:      conn,
		ParentMsgID: u.ID,
		Web:         fakeWeb,
	}, func(ev Event) {
		if ev.Kind == "done" {
			doneMsg = ev.Message
		}
		if ev.Kind == "error" {
			runErr = ev.Err
		}
	})

	if runErr != nil {
		t.Fatalf("turn failed on web tool error: %v", runErr)
	}
	if doneMsg == nil || doneMsg.Content != "Recovered reply." {
		t.Fatalf("unexpected doneMsg: %+v", doneMsg)
	}
	if toolIsErr || !strings.Contains(toolOut, webErr.Error()) {
		t.Fatalf("expected error text result without failing Execute, got out=%q isErr=%v", toolOut, toolIsErr)
	}
}

func TestRetainedWebToolSteps(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)

	u := &model.Message{ChatID: chat.ID, Role: "user", Content: "阿米娅是谁？", Status: "committed"}
	if err := st.AppendMessage(ctx, u); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	branch, _ := st.Branch(ctx, u.ID)

	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 8)
		go func() {
			defer close(out)
			var wikiTool *llm.Tool
			for i := range tools {
				if tools[i].Name == "wiki_search" {
					wikiTool = &tools[i]
					break
				}
			}
			callIn := json.RawMessage(`{"query":"阿米娅"}`)
			out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "wk1", Name: "wiki_search", Input: callIn}}
			resText, err := wikiTool.Execute(context.Background(), callIn)
			out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "wk1", Name: "wiki_search", Output: resText, IsError: err != nil}}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true}
			out <- llm.Event{Kind: llm.EventText, Step: 2, Text: "阿米娅是罗德岛的公开领袖。"}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 2, HadToolCalls: false, Text: "阿米娅是罗德岛的公开领袖。"}
			out <- llm.Event{Kind: llm.EventDone}
		}()
		return out, nil
	}

	var doneMsg *model.Message
	RunTurn(ctx, TurnInput{
		Store:       st,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:       fakeRun,
		Chat:        chat,
		Character:   ch,
		Lore:        lore,
		Branch:      branch,
		Target:      conn,
		ParentMsgID: u.ID,
		Web:         &fakeWebTools{},
	}, func(ev Event) {
		if ev.Kind == "done" {
			doneMsg = ev.Message
		}
	})

	if doneMsg == nil {
		t.Fatal("expected done message")
	}
	var te llm.ToolEvents
	if err := json.Unmarshal([]byte(doneMsg.ToolEvents), &te); err != nil {
		t.Fatalf("unmarshal ToolEvents: %v", err)
	}
	if len(te.Steps) != 1 || len(te.Steps[0].Calls) != 1 || te.Steps[0].Calls[0].Name != "wiki_search" {
		t.Fatalf("expected wiki_search retained in ToolEvents, got %+v", te)
	}
}

func TestLiveToolCallEventUsesReadableLoreSummary(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)
	if len(lore) == 0 {
		t.Fatal("expected lore entries in fixture")
	}
	targetLore := lore[0]
	books := map[uint64]string{targetLore.LorebookID: "测试世界书"}

	u := &model.Message{ChatID: chat.ID, Role: "user", Content: "查一下设定", Status: "committed"}
	if err := st.AppendMessage(ctx, u); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	branch, _ := st.Branch(ctx, u.ID)

	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 8)
		go func() {
			defer close(out)
			callIn, _ := json.Marshal(map[string]any{"ids": []uint64{targetLore.ID}})
			out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "lr1", Name: "lore_read", Input: callIn}}
			out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "lr1", Name: "lore_read", Output: "ok"}}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true}
			out <- llm.Event{Kind: llm.EventText, Step: 2, Text: "已完成"}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 2, HadToolCalls: false, Text: "已完成"}
			out <- llm.Event{Kind: llm.EventDone}
		}()
		return out, nil
	}

	var gotSummary string
	RunTurn(ctx, TurnInput{
		Store:       st,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:       fakeRun,
		Chat:        chat,
		Character:   ch,
		Lore:        lore,
		Lorebooks:   books,
		Branch:      branch,
		Target:      conn,
		ParentMsgID: u.ID,
	}, func(ev Event) {
		if ev.Kind == "tool_call" && ev.Name == "lore_read" {
			gotSummary = ev.Summary
		}
	})

	want := "测试世界书 · " + targetLore.Title
	if gotSummary != want {
		t.Fatalf("live tool_call summary = %q, want %q", gotSummary, want)
	}
}

func toolNames(tools []llm.Tool) map[string]bool {
	out := make(map[string]bool, len(tools))
	for _, tl := range tools {
		out[tl.Name] = true
	}
	return out
}

func TestPolishToolSets(t *testing.T) {
	assertAllowed := func(label string, tb *Toolbox, wantAllowed []string) {
		t.Helper()
		want := make(map[string]bool, len(wantAllowed))
		for _, name := range wantAllowed {
			want[name] = true
		}
		for _, tl := range tb.Tools() {
			var input json.RawMessage = json.RawMessage(`{}`)
			switch tl.Name {
			case "lore_search", "history_search", "wiki_search", "web_search":
				input = json.RawMessage(`{"query":"x"}`)
			case "lore_read":
				input = json.RawMessage(`{"id":1}`)
			case "history_read":
				input = json.RawMessage(`{"from":0,"to":0}`)
			case "dice_roll":
				input = json.RawMessage(`{"expr":"1d6"}`)
			case "edit_draft":
				input = json.RawMessage(`{"old":"a","new":"b"}`)
			case "state_patch":
				input = json.RawMessage(`{"ops":[{"op":"add","path":"hp","value":1}]}`)
			case "web_fetch":
				input = json.RawMessage(`{"url":"https://example.com"}`)
			}
			err := tb.checkPhase(tl.Name)
			if want[tl.Name] && err != nil {
				t.Errorf("%s: tool %s should be allowed, got err=%v", label, tl.Name, err)
			}
			if !want[tl.Name] {
				if err == nil {
					t.Errorf("%s: tool %s should be rejected by gate", label, tl.Name)
				}
				if _, execErr := tl.Execute(context.Background(), input); execErr == nil {
					t.Errorf("%s: executing disallowed tool %s should return error", label, tl.Name)
				}
			}
		}
	}

	assertExactList := func(label string, tools []llm.Tool, want []string) {
		t.Helper()
		got := make([]string, len(tools))
		for i, tl := range tools {
			got[i] = tl.Name
		}
		if len(got) != len(want) {
			t.Fatalf("%s: got %d tools %v, want %d %v", label, len(got), got, len(want), want)
		}
		for i, w := range want {
			if got[i] != w {
				t.Fatalf("%s: tool[%d]=%q, want %q (all=%v)", label, i, got[i], w, got)
			}
		}
	}

	baseList := []string{"lore_search", "lore_read", "history_search", "history_read", "dice_roll", "read_draft", "edit_draft", "commit_draft"}
	stateList := append(append([]string{}, baseList...), "state_get", "state_patch")
	stateWebList := append(append([]string{}, stateList...), "wiki_search", "web_search", "web_fetch")

	polishAllowed := []string{"read_draft", "edit_draft", "commit_draft", "history_search", "history_read", "lore_search", "lore_read"}
	polishWebAllowed := append(append([]string{}, polishAllowed...), "wiki_search", "web_search", "web_fetch")

	// Polish without web (state present: list includes state tools, gate rejects them).
	tbPolishNoWeb := &Toolbox{State: newTestWorkingState(t), Phase: PhasePolish}
	assertExactList("polish no web list", tbPolishNoWeb.Tools(), stateList)
	assertAllowed("polish no web", tbPolishNoWeb, polishAllowed)

	// Fix without state (no state tools in list; dice rejected).
	tbFixNoState := &Toolbox{Phase: PhaseFix, CanPatchState: true}
	assertExactList("fix no state list", tbFixNoState.Tools(), baseList)
	assertAllowed("fix no state", tbFixNoState, polishAllowed)

	// Fix with state read-only (state_patch in list, rejected by gate).
	tbFixRO := &Toolbox{State: newTestWorkingState(t), Phase: PhaseFix, CanPatchState: false}
	assertExactList("fix state read-only list", tbFixRO.Tools(), stateList)
	assertAllowed("fix state read-only", tbFixRO, append(append([]string{}, polishAllowed...), "state_get"))

	// Fix with state writable.
	tbFixRW := &Toolbox{State: newTestWorkingState(t), Phase: PhaseFix, CanPatchState: true}
	assertExactList("fix state writable list", tbFixRW.Tools(), stateList)
	assertAllowed("fix state writable", tbFixRW, append(append([]string{}, polishAllowed...), "state_get", "state_patch"))

	// Polish with state + web.
	tbPolishWeb := &Toolbox{State: newTestWorkingState(t), Web: &fakeWebTools{}, Phase: PhasePolish}
	assertExactList("polish with web list", tbPolishWeb.Tools(), stateWebList)
	assertAllowed("polish with web", tbPolishWeb, polishWebAllowed)

	// Fix with state + web + writable state.
	tbFixWeb := &Toolbox{State: newTestWorkingState(t), Web: &fakeWebTools{}, Phase: PhaseFix, CanPatchState: true}
	assertExactList("fix with web and writable state list", tbFixWeb.Tools(), stateWebList)
	assertAllowed("fix with web and writable state", tbFixWeb, append(append([]string{}, polishWebAllowed...), "state_get", "state_patch"))
}

func TestFixPatchesStateAtomically(t *testing.T) {
	ctx := context.Background()
	st, db, ch, lore, chat, conn := setupTurnTest(t)

	schema := state.Schema{
		Root: &state.Node{
			Type: "object",
			Properties: map[string]*state.Node{
				"hp": {Type: "number"},
			},
		},
	}
	initData, _ := state.ParseJSON([]byte(`{"hp":10}`))
	initBytes, _ := json.Marshal(initData)

	u := &model.Message{ChatID: chat.ID, Role: "user", Content: "行动", Status: "committed"}
	if err := st.AppendMessage(ctx, u); err != nil {
		t.Fatalf("AppendMessage u: %v", err)
	}
	oldSnap := &model.StateSnapshot{ChatID: chat.ID, MessageID: u.ID, Data: model.LongText(initBytes)}
	if err := st.SaveSnapshot(ctx, oldSnap); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	if err := st.UpdateMessageSnapshot(ctx, u.ID, &oldSnap.ID); err != nil {
		t.Fatalf("UpdateMessageSnapshot u: %v", err)
	}
	a := &model.Message{
		ChatID:          chat.ID,
		ParentID:        &u.ID,
		Role:            "assistant",
		Content:         "你受到了伤害，但其实应该恢复。",
		Status:          "committed",
		StateSnapshotID: &oldSnap.ID,
	}
	if err := st.AppendMessage(ctx, a); err != nil {
		t.Fatalf("AppendMessage a: %v", err)
	}
	branch, _ := st.Branch(ctx, a.ID)
	ws := NewWorkingState(initData, schema, &oldSnap.ID)

	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 12)
		go func() {
			defer close(out)
			byName := make(map[string]llm.Tool)
			for _, tl := range tools {
				byName[tl.Name] = tl
			}
			editIn := json.RawMessage(`{"old":"但其实应该恢复。","new":"随即得到了治疗。"}`)
			patchIn := json.RawMessage(`{"ops":[{"op":"add","path":"hp","value":5}]}`)
			out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "e1", Name: "edit_draft", Input: editIn}}
			eOut, eErr := byName["edit_draft"].Execute(context.Background(), editIn)
			out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "e1", Name: "edit_draft", Output: eOut, IsError: eErr != nil}}
			out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "p1", Name: "state_patch", Input: patchIn}}
			pOut, pErr := byName["state_patch"].Execute(context.Background(), patchIn)
			out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "p1", Name: "state_patch", Output: pOut, IsError: pErr != nil}}
			out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "c1", Name: "commit_draft", Input: json.RawMessage(`{}`)}}
			cOut, cErr := byName["commit_draft"].Execute(context.Background(), json.RawMessage(`{}`))
			out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "c1", Name: "commit_draft", Output: cOut, IsError: cErr != nil}}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true}
			out <- llm.Event{Kind: llm.EventText, Step: 2, Text: "已修改"}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 2, HadToolCalls: false, Text: "已修改"}
			out <- llm.Event{Kind: llm.EventDone}
		}()
		return out, nil
	}

	var doneMsg *model.Message
	RunPolish(ctx, PolishInput{
		Store:         st,
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:         fakeRun,
		Chat:          chat,
		Character:     ch,
		Lore:          lore,
		Branch:        branch,
		Target:        conn,
		TargetMsg:     a,
		Mode:          "fix",
		Instruction:   "改为得到治疗并加血",
		State:         ws,
		CanPatchState: true,
	}, func(ev Event) {
		if ev.Kind == "done" {
			doneMsg = ev.Message
		}
	})

	if doneMsg == nil {
		t.Fatal("expected done event")
	}
	if string(doneMsg.Content) != "你受到了伤害，随即得到了治疗。" {
		t.Fatalf("unexpected content: %q", doneMsg.Content)
	}
	if doneMsg.StateSnapshotID == nil || *doneMsg.StateSnapshotID == oldSnap.ID {
		t.Fatalf("expected new snapshot ID, got %v (old=%d)", doneMsg.StateSnapshotID, oldSnap.ID)
	}

	// Old snapshot data and parent message reference must remain untouched.
	reloadedOldSnap, err := st.GetSnapshotByID(ctx, oldSnap.ID)
	if err != nil {
		t.Fatalf("GetSnapshotByID old: %v", err)
	}
	if strings.TrimSpace(string(reloadedOldSnap.Data)) != string(initBytes) {
		t.Fatalf("old snapshot mutated: %s", reloadedOldSnap.Data)
	}
	reloadedU, _ := st.GetMessage(ctx, u.ID)
	if reloadedU.StateSnapshotID == nil || *reloadedU.StateSnapshotID != oldSnap.ID {
		t.Fatalf("parent message snapshot changed: %v", reloadedU.StateSnapshotID)
	}
	newSnap, err := st.GetSnapshotByID(ctx, *doneMsg.StateSnapshotID)
	if err != nil {
		t.Fatalf("GetSnapshotByID new: %v", err)
	}
	if !strings.Contains(string(newSnap.Data), `"hp":15`) {
		t.Fatalf("expected hp=15 in new snapshot, got %s", newSnap.Data)
	}

	var run model.AgentRun
	if err := db.Where("chat_id = ? AND kind = ?", chat.ID, "fix").First(&run).Error; err != nil {
		t.Fatalf("load fix run: %v", err)
	}
	var rs polishRunSteps
	if err := json.Unmarshal([]byte(run.Steps), &rs); err != nil {
		t.Fatalf("unmarshal run steps: %v", err)
	}
	if rs.Instruction != "改为得到治疗并加血" {
		t.Fatalf("run instruction = %q", rs.Instruction)
	}
	var sawPatchSummary bool
	for _, s := range rs.Steps {
		for _, c := range s.Calls {
			if c.Name == "state_patch" && c.Summary == "hp +5" {
				sawPatchSummary = true
			}
		}
	}
	if !sawPatchSummary {
		t.Fatalf("expected state_patch summary 'hp +5' in run steps, got %+v", rs.Steps)
	}
}

func TestFixFailureKeepsContentAndState(t *testing.T) {
	for _, tc := range []struct {
		name       string
		cancelCtx  bool
		wantStatus string
	}{
		{name: "stream error", wantStatus: "error"},
		{name: "context canceled", cancelCtx: true, wantStatus: "cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			st, db, ch, lore, chat, conn := setupTurnTest(t)
			schema := state.Schema{
				Root: &state.Node{Type: "object", Properties: map[string]*state.Node{"hp": {Type: "number"}}},
			}
			initData, _ := state.ParseJSON([]byte(`{"hp":10}`))
			initBytes, _ := json.Marshal(initData)

			a := &model.Message{ChatID: chat.ID, Role: "assistant", Content: "原始正文", Status: "committed"}
			_ = st.AppendMessage(ctx, a)
			oldSnap := &model.StateSnapshot{ChatID: chat.ID, MessageID: a.ID, Data: model.LongText(initBytes)}
			_ = st.SaveSnapshot(ctx, oldSnap)
			_ = st.UpdateMessageSnapshot(ctx, a.ID, &oldSnap.ID)
			a.StateSnapshotID = &oldSnap.ID
			branch, _ := st.Branch(ctx, a.ID)
			ws := NewWorkingState(initData, schema, &oldSnap.ID)

			fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
				out := make(chan llm.Event, 8)
				go func() {
					defer close(out)
					byName := make(map[string]llm.Tool)
					for _, tl := range tools {
						byName[tl.Name] = tl
					}
					_, _ = byName["edit_draft"].Execute(context.Background(), json.RawMessage(`{"old":"原始正文","new":"已改正文"}`))
					_, _ = byName["state_patch"].Execute(context.Background(), json.RawMessage(`{"ops":[{"op":"add","path":"hp","value":5}]}`))
					if tc.cancelCtx {
						cancel()
						out <- llm.Event{Kind: llm.EventError, Err: context.Canceled}
						return
					}
					out <- llm.Event{Kind: llm.EventError, Err: errors.New("boom")}
				}()
				return out, nil
			}

			RunPolish(ctx, PolishInput{
				Store:         st,
				Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
				RunFn:         fakeRun,
				Chat:          chat,
				Character:     ch,
				Lore:          lore,
				Branch:        branch,
				Target:        conn,
				TargetMsg:     a,
				Mode:          "fix",
				Instruction:   "加血",
				State:         ws,
				CanPatchState: true,
			}, func(Event) {})

			reloaded, _ := st.GetMessage(context.Background(), a.ID)
			if string(reloaded.Content) != "原始正文" {
				t.Fatalf("content changed on failure: %q", reloaded.Content)
			}
			if reloaded.StateSnapshotID == nil || *reloaded.StateSnapshotID != oldSnap.ID {
				t.Fatalf("snapshot ID changed on failure: %v", reloaded.StateSnapshotID)
			}
			var run model.AgentRun
			if err := db.Where("chat_id = ? AND kind = ?", chat.ID, "fix").First(&run).Error; err != nil {
				t.Fatalf("load fix run: %v", err)
			}
			if run.Status != tc.wantStatus {
				t.Fatalf("run status = %q, want %q", run.Status, tc.wantStatus)
			}
		})
	}
}

func TestFixStateOnlyKeepsBody(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)
	schema := state.Schema{
		Root: &state.Node{Type: "object", Properties: map[string]*state.Node{"hp": {Type: "number"}}},
	}
	initData, _ := state.ParseJSON([]byte(`{"hp":10}`))
	initBytes, _ := json.Marshal(initData)

	original := "短短正文"
	a := &model.Message{ChatID: chat.ID, Role: "assistant", Content: model.LongText(original), Status: "committed"}
	_ = st.AppendMessage(ctx, a)
	oldSnap := &model.StateSnapshot{ChatID: chat.ID, MessageID: a.ID, Data: model.LongText(initBytes)}
	_ = st.SaveSnapshot(ctx, oldSnap)
	_ = st.UpdateMessageSnapshot(ctx, a.ID, &oldSnap.ID)
	a.StateSnapshotID = &oldSnap.ID
	branch, _ := st.Branch(ctx, a.ID)
	ws := NewWorkingState(initData, schema, &oldSnap.ID)

	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 8)
		go func() {
			defer close(out)
			var patchTool llm.Tool
			for _, tl := range tools {
				if tl.Name == "state_patch" {
					patchTool = tl
				}
			}
			patchIn := json.RawMessage(`{"ops":[{"op":"add","path":"hp","value":5}]}`)
			out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "p1", Name: "state_patch", Input: patchIn}}
			pOut, pErr := patchTool.Execute(context.Background(), patchIn)
			out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "p1", Name: "state_patch", Output: pOut, IsError: pErr != nil}}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true}
			closing := "好的，我已经帮你把生命值加了 5 点，正文保持不变。"
			out <- llm.Event{Kind: llm.EventText, Step: 2, Text: closing}
			out <- llm.Event{Kind: llm.EventStepEnd, Step: 2, HadToolCalls: false, Text: closing}
			out <- llm.Event{Kind: llm.EventDone}
		}()
		return out, nil
	}

	var doneMsg *model.Message
	RunPolish(ctx, PolishInput{
		Store:         st,
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:         fakeRun,
		Chat:          chat,
		Character:     ch,
		Lore:          lore,
		Branch:        branch,
		Target:        conn,
		TargetMsg:     a,
		Mode:          "fix",
		Instruction:   "只加血",
		State:         ws,
		CanPatchState: true,
	}, func(ev Event) {
		if ev.Kind == "done" {
			doneMsg = ev.Message
		}
	})

	if doneMsg == nil {
		t.Fatal("expected done event")
	}
	if string(doneMsg.Content) != original {
		t.Fatalf("body overwritten by closing remark: %q", doneMsg.Content)
	}
	if doneMsg.StateSnapshotID == nil || *doneMsg.StateSnapshotID == oldSnap.ID {
		t.Fatalf("expected new snapshot ID, got %v", doneMsg.StateSnapshotID)
	}
}
