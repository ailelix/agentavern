package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

type toolSpec struct {
	Name        string
	Description string
	Schema      string
}

func snapshotTools(tools []llm.Tool) []toolSpec {
	out := make([]toolSpec, len(tools))
	for i, t := range tools {
		out[i] = toolSpec{
			Name:        t.Name,
			Description: t.Description,
			Schema:      string(t.Schema),
		}
	}
	return out
}

func assertToolListsIdentical(t *testing.T, label string, got, want []llm.Tool) {
	t.Helper()
	gotSpec := snapshotTools(got)
	wantSpec := snapshotTools(want)
	if !reflect.DeepEqual(gotSpec, wantSpec) {
		t.Fatalf("%s: tool list mismatch\n got: %+v\nwant: %+v", label, gotSpec, wantSpec)
	}
}

func newTestWorkingState(t *testing.T) *WorkingState {
	t.Helper()
	schema := state.Schema{
		Root: &state.Node{
			Type: "object",
			Properties: map[string]*state.Node{
				"hp": {Type: "number"},
			},
		},
	}
	data, err := state.ParseJSON([]byte(`{"hp":10}`))
	if err != nil {
		t.Fatalf("ParseJSON: %v", err)
	}
	return NewWorkingState(data, schema, nil)
}

func TestUnifiedToolListOrderAndConfigToggles(t *testing.T) {
	baseOrder := []string{
		"lore_search", "lore_read", "history_search", "history_read", "dice_roll",
		"read_draft", "edit_draft", "commit_draft",
	}
	stateNames := []string{"state_get", "state_patch"}
	webNames := []string{"wiki_search", "web_search", "web_fetch"}

	cases := []struct {
		name     string
		hasState bool
		hasWeb   bool
		want     []string
	}{
		{name: "none", want: baseOrder},
		{name: "state only", hasState: true, want: append(append([]string{}, baseOrder...), stateNames...)},
		{name: "web only", hasWeb: true, want: append(append([]string{}, baseOrder...), webNames...)},
		{name: "state and web", hasState: true, hasWeb: true, want: append(append(append([]string{}, baseOrder...), stateNames...), webNames...)},
	}

	phases := []Phase{"", "unknown", PhaseMain, PhaseReview, PhasePolish, PhaseFix, PhaseExtract}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var baseline []toolSpec
			for _, phase := range phases {
				for _, canPatch := range []bool{false, true} {
					tb := &Toolbox{
						Phase:         phase,
						CanPatchState: canPatch,
					}
					if tc.hasState {
						tb.State = newTestWorkingState(t)
					}
					if tc.hasWeb {
						tb.Web = &fakeWebTools{}
					}
					tools := tb.Tools()
					names := make([]string, len(tools))
					for i, tl := range tools {
						names[i] = tl.Name
					}
					if !reflect.DeepEqual(names, tc.want) {
						t.Fatalf("phase=%q canPatch=%v: names=%v, want=%v", phase, canPatch, names, tc.want)
					}
					specs := snapshotTools(tools)
					if baseline == nil {
						baseline = specs
					} else if !reflect.DeepEqual(specs, baseline) {
						t.Fatalf("phase=%q canPatch=%v: tool specs differ from baseline\n got: %+v\nwant: %+v", phase, canPatch, specs, baseline)
					}
				}
			}
		})
	}
}

func TestPhaseGateMatrixAndNoSideEffects(t *testing.T) {
	allTools := []string{
		"lore_search", "lore_read", "history_search", "history_read", "dice_roll",
		"read_draft", "edit_draft", "commit_draft",
		"state_get", "state_patch",
		"wiki_search", "web_search", "web_fetch",
	}

	inSet := func(names ...string) map[string]bool {
		m := make(map[string]bool, len(names))
		for _, n := range names {
			m[n] = true
		}
		return m
	}

	mainAllowed := inSet("lore_search", "lore_read", "history_search", "history_read", "dice_roll", "state_get", "state_patch", "wiki_search", "web_search", "web_fetch")
	reviewAllowed := inSet("read_draft", "edit_draft", "commit_draft", "lore_search", "lore_read", "history_search", "history_read")
	polishAllowed := inSet("read_draft", "edit_draft", "commit_draft", "lore_search", "lore_read", "history_search", "history_read", "wiki_search", "web_search", "web_fetch")
	fixROAllowed := inSet("read_draft", "edit_draft", "commit_draft", "lore_search", "lore_read", "history_search", "history_read", "wiki_search", "web_search", "web_fetch", "state_get")
	fixRWAllowed := inSet("read_draft", "edit_draft", "commit_draft", "lore_search", "lore_read", "history_search", "history_read", "wiki_search", "web_search", "web_fetch", "state_get", "state_patch")
	extractAllowed := inSet("state_get", "state_patch")

	wantAllowed := func(phase Phase, canPatch bool, tool string) bool {
		switch phase {
		case PhaseMain:
			return mainAllowed[tool]
		case PhaseReview:
			return reviewAllowed[tool]
		case PhasePolish:
			return polishAllowed[tool]
		case PhaseFix:
			if canPatch {
				return fixRWAllowed[tool]
			}
			return fixROAllowed[tool]
		case PhaseExtract:
			return extractAllowed[tool]
		default:
			return false
		}
	}

	inputs := map[string]json.RawMessage{
		"lore_search":    json.RawMessage(`{"query":"castle"}`),
		"lore_read":      json.RawMessage(`{"id":1}`),
		"history_search": json.RawMessage(`{"query":"hello"}`),
		"history_read":   json.RawMessage(`{"from":0,"to":0}`),
		"dice_roll":      json.RawMessage(`{"expr":"1d6"}`),
		"read_draft":     json.RawMessage(`{}`),
		"edit_draft":     json.RawMessage(`{"old":"original","new":"changed"}`),
		"commit_draft":   json.RawMessage(`{}`),
		"state_get":      json.RawMessage(`{}`),
		"state_patch":    json.RawMessage(`{"ops":[{"op":"add","path":"hp","value":5}]}`),
		"wiki_search":    json.RawMessage(`{"query":"topic"}`),
		"web_search":     json.RawMessage(`{"query":"topic"}`),
		"web_fetch":      json.RawMessage(`{"url":"https://example.com"}`),
	}

	phases := []Phase{"", "bogus", PhaseMain, PhaseReview, PhasePolish, PhaseFix, PhaseExtract}
	for _, phase := range phases {
		for _, canPatch := range []bool{false, true} {
			for _, toolName := range allTools {
				draft := "original text"
				var editCalls atomic.Int32
				var webCalls atomic.Int32
				ws := newTestWorkingState(t)
				tb := &Toolbox{
					Lore:          []model.LoreEntry{{ID: 1, Title: "Castle", Keys: []string{"castle"}, Content: "Stone walls.", Enabled: true}},
					Branch:        []model.Message{{Role: "user", Content: "hello world"}},
					State:         ws,
					Draft:         &draft,
					Phase:         phase,
					CanPatchState: canPatch,
					randIntN:      func(int) int { return 0 },
					OnEdit:        func(string, string) { editCalls.Add(1) },
					Web: &fakeWebTools{
						wikiFn:  func(context.Context, string) (string, error) { webCalls.Add(1); return "wiki", nil },
						webFn:   func(context.Context, string) (string, error) { webCalls.Add(1); return "web", nil },
						fetchFn: func(context.Context, string, int) (string, error) { webCalls.Add(1); return "fetch", nil },
					},
				}

				var target llm.Tool
				for _, tl := range tb.Tools() {
					if tl.Name == toolName {
						target = tl
						break
					}
				}
				if target.Name == "" {
					t.Fatalf("tool %s missing from Toolbox.Tools()", toolName)
				}

				_, err := target.Execute(context.Background(), inputs[toolName])
				allow := wantAllowed(phase, canPatch, toolName)
				if allow && err != nil {
					t.Errorf("phase=%q canPatch=%v tool=%s: expected allowed, got err=%v", phase, canPatch, toolName, err)
				}
				if !allow {
					if err == nil {
						t.Errorf("phase=%q canPatch=%v tool=%s: expected rejection, got nil err", phase, canPatch, toolName)
					} else if strings.TrimSpace(err.Error()) == "" {
						t.Errorf("phase=%q canPatch=%v tool=%s: expected non-empty error message", phase, canPatch, toolName)
					}
					if draft != "original text" {
						t.Errorf("phase=%q canPatch=%v tool=%s: draft mutated on denial: %q", phase, canPatch, toolName, draft)
					}
					if tb.Committed {
						t.Errorf("phase=%q canPatch=%v tool=%s: Committed set true on denial", phase, canPatch, toolName)
					}
					if editCalls.Load() != 0 {
						t.Errorf("phase=%q canPatch=%v tool=%s: OnEdit called %d times on denial", phase, canPatch, toolName, editCalls.Load())
					}
					if ws.Dirty || len(ws.AppliedPatches) != 0 {
						t.Errorf("phase=%q canPatch=%v tool=%s: state mutated on denial (dirty=%v patches=%v)", phase, canPatch, toolName, ws.Dirty, ws.AppliedPatches)
					}
					if webCalls.Load() != 0 {
						t.Errorf("phase=%q canPatch=%v tool=%s: web called %d times on denial", phase, canPatch, toolName, webCalls.Load())
					}
				}
			}
		}
	}
}

func TestStateToolsWorkWithGate(t *testing.T) {
	ws := newTestWorkingState(t)
	unsetTB := &Toolbox{State: ws}
	for _, tl := range unsetTB.StateTools() {
		if _, err := tl.Execute(context.Background(), json.RawMessage(`{"ops":[{"op":"add","path":"hp","value":1}]}`)); err == nil {
			t.Errorf("StateTools %s should fail closed when Phase is unset", tl.Name)
		}
	}
	if ws.Dirty {
		t.Fatal("state mutated when StateTools called with unset Phase")
	}

	extractTB := &Toolbox{State: ws, Phase: PhaseExtract}
	byName := make(map[string]llm.Tool)
	for _, tl := range extractTB.StateTools() {
		if !strings.Contains(tl.Description, "状态提取") {
			t.Errorf("%s description must not tell the extraction agent it is unavailable: %s", tl.Name, tl.Description)
		}
		byName[tl.Name] = tl
	}
	if _, err := byName["state_get"].Execute(context.Background(), json.RawMessage(`{}`)); err != nil {
		t.Fatalf("extract state_get failed: %v", err)
	}
	if _, err := byName["state_patch"].Execute(context.Background(), json.RawMessage(`{"ops":[{"op":"add","path":"hp","value":3}]}`)); err != nil {
		t.Fatalf("extract state_patch failed: %v", err)
	}
	if !ws.Dirty {
		t.Fatal("expected state Dirty after extract state_patch")
	}
}

func TestRunTurnRequestPrefixAndUnifiedToolsWithReviewAndFallback(t *testing.T) {
	type capturedCall struct {
		req        llm.Request
		tools      []llm.Tool
		maxSteps   int
		toolChoice string
	}

	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)
	u := &model.Message{ChatID: chat.ID, Role: "user", Content: "Proceed to the harbor.", Status: "committed"}
	if err := st.AppendMessage(ctx, u); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	branch, _ := st.Branch(ctx, u.ID)
	ws := newTestWorkingState(t)
	web := &fakeWebTools{}

	var calls []capturedCall
	var mainDraftErr, revDiceErr, revStateErr, revWebErr error
	fakeRun := func(_ context.Context, _ *llm.Target, req llm.Request, tools []llm.Tool, maxSteps int, toolChoice string) (<-chan llm.Event, error) {
		idx := len(calls)
		calls = append(calls, capturedCall{
			req:        req,
			tools:      tools,
			maxSteps:   maxSteps,
			toolChoice: toolChoice,
		})
		out := make(chan llm.Event, 8)
		go func() {
			defer close(out)
			byName := make(map[string]llm.Tool, len(tools))
			for _, tl := range tools {
				byName[tl.Name] = tl
			}
			switch idx {
			case 0:
				// Main phase: draft tool must be rejected; exit on tool call to trigger fallback.
				_, mainDraftErr = byName["edit_draft"].Execute(context.Background(), json.RawMessage(`{"old":"x","new":"y"}`))
				callIn := json.RawMessage(`{"query":"harbor"}`)
				out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "c1", Name: "lore_search", Input: callIn}}
				resText, err := byName["lore_search"].Execute(context.Background(), callIn)
				out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "c1", Name: "lore_search", Output: resText, IsError: err != nil}}
				out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true}
				out <- llm.Event{Kind: llm.EventDone}
			case 1:
				// Fallback draft step (toolChoice="none").
				out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Fallback draft body."}
				out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false, Text: "Fallback draft body."}
				out <- llm.Event{Kind: llm.EventDone}
			case 2:
				// Review phase: dice, state_*, web must be rejected; draft tools succeed.
				_, revDiceErr = byName["dice_roll"].Execute(context.Background(), json.RawMessage(`{"expr":"1d6"}`))
				_, revStateErr = byName["state_patch"].Execute(context.Background(), json.RawMessage(`{"ops":[{"op":"add","path":"hp","value":5}]}`))
				_, revWebErr = byName["web_search"].Execute(context.Background(), json.RawMessage(`{"query":"test"}`))
				out <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "r1", Name: "commit_draft", Input: json.RawMessage(`{}`)}}
				resText, err := byName["commit_draft"].Execute(context.Background(), json.RawMessage(`{}`))
				out <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "r1", Name: "commit_draft", Output: resText, IsError: err != nil}}
				out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true}
				out <- llm.Event{Kind: llm.EventDone}
			}
		}()
		return out, nil
	}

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
		MaxSteps:      1,
		ReviewEnabled: true,
		State:         ws,
		Web:           web,
	}, func(ev Event) {
		if ev.Kind == "done" {
			doneMsg = ev.Message
		}
	})

	if doneMsg == nil {
		t.Fatal("expected done event")
	}
	if len(calls) != 3 {
		t.Fatalf("expected 3 RunFn calls (main, fallback, review), got %d", len(calls))
	}
	if calls[1].toolChoice != "none" {
		t.Fatalf("fallback toolChoice = %q, want none", calls[1].toolChoice)
	}
	assertToolListsIdentical(t, "fallback vs main", calls[1].tools, calls[0].tools)
	assertToolListsIdentical(t, "review vs main", calls[2].tools, calls[0].tools)

	mainMsgs := calls[0].req.Messages
	if len(calls[1].req.Messages) < len(mainMsgs) || !reflect.DeepEqual(calls[1].req.Messages[:len(mainMsgs)], mainMsgs) {
		t.Fatalf("fallback messages do not start with exact main messages")
	}
	if len(calls[2].req.Messages) < len(mainMsgs) || !reflect.DeepEqual(calls[2].req.Messages[:len(mainMsgs)], mainMsgs) {
		t.Fatalf("review messages do not start with exact main messages")
	}

	if mainDraftErr == nil || !strings.Contains(mainDraftErr.Error(), "正文生成阶段") {
		t.Fatalf("expected main edit_draft rejection error, got %v", mainDraftErr)
	}
	if revDiceErr == nil || revStateErr == nil || revWebErr == nil {
		t.Fatalf("expected review rejections: dice=%v state=%v web=%v", revDiceErr, revStateErr, revWebErr)
	}
	if ws.Dirty {
		t.Fatal("review rejected state_patch must not dirty state")
	}
}

func TestRunPolishAndFixToolListsMatchMain(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)

	u := &model.Message{ChatID: chat.ID, Role: "user", Content: "Hi.", Status: "committed"}
	_ = st.AppendMessage(ctx, u)
	a := &model.Message{ChatID: chat.ID, ParentID: &u.ID, Role: "assistant", Content: "Original body text.", Status: "committed"}
	_ = st.AppendMessage(ctx, a)
	branch, _ := st.Branch(ctx, a.ID)

	web := &fakeWebTools{}
	captureMain := func() []llm.Tool {
		var got []llm.Tool
		RunTurn(ctx, TurnInput{
			Store:       st,
			Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			Chat:        chat,
			Character:   ch,
			Lore:        lore,
			Branch:      branch[:1],
			Target:      conn,
			ParentMsgID: u.ID,
			State:       newTestWorkingState(t),
			Web:         web,
			RunFn: func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
				got = tools
				out := make(chan llm.Event, 4)
				out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "ok"}
				out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false, Text: "ok"}
				out <- llm.Event{Kind: llm.EventDone}
				close(out)
				return out, nil
			},
		}, func(Event) {})
		return got
	}
	mainTools := captureMain()

	for _, tc := range []struct {
		name          string
		mode          string
		inst          string
		canPatchState bool
	}{
		{name: "polish", mode: "polish"},
		{name: "fix leaf writable", mode: "fix", inst: "调整语气", canPatchState: true},
		{name: "fix old floor read-only", mode: "fix", inst: "调整语气", canPatchState: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := newTestWorkingState(t)
			var got []llm.Tool
			var patchErr error
			RunPolish(ctx, PolishInput{
				Store:         st,
				Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
				Chat:          chat,
				Character:     ch,
				Lore:          lore,
				Branch:        branch,
				Target:        conn,
				TargetMsg:     a,
				Mode:          tc.mode,
				Instruction:   tc.inst,
				State:         ws,
				CanPatchState: tc.canPatchState,
				Web:           web,
				RunFn: func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
					got = tools
					for _, tl := range tools {
						if tl.Name == "state_patch" {
							_, patchErr = tl.Execute(context.Background(), json.RawMessage(`{"ops":[{"op":"add","path":"hp","value":5}]}`))
						}
					}
					out := make(chan llm.Event, 4)
					out <- llm.Event{Kind: llm.EventDone}
					close(out)
					return out, nil
				},
			}, func(Event) {})

			assertToolListsIdentical(t, tc.name, got, mainTools)
			if tc.mode == "fix" && tc.canPatchState {
				if patchErr != nil {
					t.Fatalf("expected state_patch allowed on writable fix, got %v", patchErr)
				}
			} else {
				if patchErr == nil {
					t.Fatalf("expected state_patch rejected in %s", tc.name)
				}
				if ws.Dirty {
					t.Fatalf("state dirty after rejected state_patch in %s", tc.name)
				}
			}
		})
	}
}

func TestTimeouts(t *testing.T) {
	if streamTimeout != 30*time.Minute {
		t.Fatalf("streamTimeout = %v, want 30m", streamTimeout)
	}
	if extractTimeout != 10*time.Minute {
		t.Fatalf("extractTimeout = %v, want 10m", extractTimeout)
	}
}
