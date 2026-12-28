package chat

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
)

func TestMVUStateLifecycleIntegration(t *testing.T) {
	ctx := context.Background()

	dsn := filepath.Join(t.TempDir(), "mvu_chat.db")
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
	mainProv := &model.Provider{
		Name:    "MainProv",
		Source:  model.SourceCustomOpenAIChat,
		Secrets: model.ProviderSecrets{APIKey: "sk-main"},
	}
	bgProv := &model.Provider{
		Name:    "BGProv",
		Source:  model.SourceCustomOpenAIChat,
		Secrets: model.ProviderSecrets{APIKey: "sk-bg"},
	}
	if err := st.CreateProvider(ctx, mainProv); err != nil {
		t.Fatalf("CreateProvider main: %v", err)
	}
	if err := st.CreateProvider(ctx, bgProv); err != nil {
		t.Fatalf("CreateProvider bg: %v", err)
	}
	mainProf := &model.ModelProfile{Name: "Main", ProviderID: mainProv.ID, ModelID: "gpt-main"}
	bgProf := &model.ModelProfile{Name: "BG", ProviderID: bgProv.ID, ModelID: "gpt-bg"}
	if err := st.CreateProfile(ctx, mainProf); err != nil {
		t.Fatalf("CreateProfile main: %v", err)
	}
	if err := st.CreateProfile(ctx, bgProf); err != nil {
		t.Fatalf("CreateProfile bg: %v", err)
	}
	if err := st.PutSetting(ctx, store.SettingDefaultProfile, strconv.FormatUint(mainProf.ID, 10)); err != nil {
		t.Fatalf("PutSetting main: %v", err)
	}

	cardBytes, err := os.ReadFile(filepath.Join("..", "importer", "testdata", "mvu_card.json"))
	if err != nil {
		t.Fatalf("read mvu_card.json: %v", err)
	}
	res, err := importer.New(st, nil, nil).ImportFile(ctx, "mvu_card.json", cardBytes)
	if err != nil {
		t.Fatalf("ImportFile: %v", err)
	}

	svc := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))

	// 1. Create chat and swipe floor 0 to the alt greeting: overrides applied and <UpdateVariable> stripped.
	chatObj, err := svc.CreateChat(ctx, res.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	selectGreeting(t, st, chatObj, 1)
	if chatObj.CurrentLeafID == nil {
		t.Fatalf("expected greeting leaf message")
	}
	greetMsg, err := st.GetMessage(ctx, *chatObj.CurrentLeafID)
	if err != nil {
		t.Fatalf("GetMessage greeting: %v", err)
	}
	if strings.Contains(string(greetMsg.Content), "<UpdateVariable>") || !strings.Contains(string(greetMsg.Content), "Good afternoon.") {
		t.Fatalf("unexpected greeting content: %q", greetMsg.Content)
	}
	if greetMsg.StateSnapshotID == nil {
		t.Fatalf("expected initial StateSnapshotID on greeting message")
	}
	greetSnap, err := st.GetSnapshotByID(ctx, *greetMsg.StateSnapshotID)
	if err != nil {
		t.Fatalf("GetSnapshotByID greeting: %v", err)
	}
	assertTuple(t, greetSnap.Data, "好感度", float64(20), "对user的好感度")
	assertTuple(t, greetSnap.Data, "日期", "03月16日", "当前日期")

	// 2. Main turn executes state_patch(好感度 -> 35), creating new snapshot keeping description.
	var sawTailState bool
	svc.run = func(ctx context.Context, _ *llm.Target, req llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		tail := lastUserTailText(req)
		sawTailState = strings.Contains(tail, "【当前状态】") &&
			strings.Contains(tail, "好感度: 20") &&
			strings.Contains(tail, "【状态更新规则】")

		var patchTool llm.Tool
		for _, tl := range tools {
			if tl.Name == "state_patch" {
				patchTool = tl
			}
		}
		if patchTool.Name == "" {
			t.Fatalf("expected state_patch in main turn tools")
		}
		patchIn := json.RawMessage(`{"ops":[{"op":"set","path":"好感度","value":35}]}`)
		out, err := patchTool.Execute(ctx, patchIn)
		if err != nil {
			t.Fatalf("state_patch execute: %v", err)
		}

		ch := make(chan llm.Event, 4)
		go func() {
			defer close(ch)
			ch <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "tc_1", Name: "state_patch", Input: patchIn}}
			ch <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "tc_1", Name: "state_patch", Output: out}}
			ch <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true}
			ch <- llm.Event{Kind: llm.EventText, Step: 2, Text: "She smiles warmly."}
			ch <- llm.Event{Kind: llm.EventStepEnd, Step: 2, HadToolCalls: false}
			ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return ch, nil
	}

	evCh, err := svc.Send(ctx, chatObj.ID, "How are you?")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	assistantMsg1 := drainDoneMessage(t, evCh)
	if !sawTailState {
		t.Fatalf("expected tail to include initial state view and update rules")
	}
	if assistantMsg1.ParentID == nil {
		t.Fatalf("expected assistantMsg1 ParentID")
	}
	userMsg1, err := st.GetMessage(ctx, *assistantMsg1.ParentID)
	if err != nil {
		t.Fatalf("load userMsg1: %v", err)
	}
	if userMsg1.StateSnapshotID == nil || *userMsg1.StateSnapshotID != *greetMsg.StateSnapshotID {
		t.Fatalf("expected userMsg1 to reuse greeting snapshot %d, got %v", *greetMsg.StateSnapshotID, userMsg1.StateSnapshotID)
	}
	if assistantMsg1.StateSnapshotID == nil || *assistantMsg1.StateSnapshotID == *userMsg1.StateSnapshotID {
		t.Fatalf("expected assistantMsg1 to create new snapshot, got %v (user=%v)", assistantMsg1.StateSnapshotID, userMsg1.StateSnapshotID)
	}
	if !strings.Contains(string(assistantMsg1.ToolEvents), "state_patch") {
		t.Fatalf("expected ToolEvents to retain state_patch: %q", assistantMsg1.ToolEvents)
	}
	snap1, err := st.GetSnapshotByID(ctx, *assistantMsg1.StateSnapshotID)
	if err != nil {
		t.Fatalf("GetSnapshotByID snap1: %v", err)
	}
	assertTuple(t, snap1.Data, "好感度", float64(35), "对user的好感度")

	// 3. Regenerate rolls back to userMsg1's snapshot (20) and reuses userMsg1.StateSnapshotID when unpatched.
	var regenSawRolledBack bool
	svc.run = func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		regenSawRolledBack = strings.Contains(lastUserTailText(req), "好感度: 20")
		ch := make(chan llm.Event, 2)
		go func() {
			defer close(ch)
			ch <- llm.Event{Kind: llm.EventText, Text: "Alternative calm reply."}
			ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return ch, nil
	}
	regenCh, err := svc.Regenerate(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("Regenerate: %v", err)
	}
	assistantSwipe2 := drainDoneMessage(t, regenCh)
	if !regenSawRolledBack {
		t.Fatalf("expected Regenerate to roll back state to 好感度: 20")
	}
	if assistantSwipe2.StateSnapshotID == nil || *assistantSwipe2.StateSnapshotID != *userMsg1.StateSnapshotID {
		t.Fatalf("expected unpatched swipe to reuse user snapshot %d, got %v", *userMsg1.StateSnapshotID, assistantSwipe2.StateSnapshotID)
	}

	// 4a. Enable background state_extract with reused snapshot -> creates new snapshot via bg profile.
	enableExt := true
	if err := st.UpdateProfile(ctx, mainProf.ID, store.ProfilePatch{StateExtractorEnabled: &enableExt}); err != nil {
		t.Fatalf("enable extractor: %v", err)
	}
	if err := st.PutSetting(ctx, store.SettingBackgroundProviderID, strconv.FormatUint(bgProf.ProviderID, 10)); err != nil {
		t.Fatalf("set bg provider: %v", err)
	}
	if err := st.PutSetting(ctx, store.SettingBackgroundModel, bgProf.ModelID); err != nil {
		t.Fatalf("set bg model: %v", err)
	}

	var extractorUsedBGConn bool
	svc.run = func(ctx context.Context, target *llm.Target, req llm.Request, tools []llm.Tool, maxSteps int, _ string) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, 2)
		if len(tools) == 2 && maxSteps == 4 {
			extractorUsedBGConn = target.Model == bgProf.ModelID
			var patchTool llm.Tool
			for _, tl := range tools {
				if tl.Name == "state_patch" {
					patchTool = tl
				}
			}
			_, err := patchTool.Execute(ctx, json.RawMessage(`{"ops":[{"op":"add","path":"好感度","value":7}]}`))
			if err != nil {
				t.Fatalf("extractor state_patch: %v", err)
			}
			go func() {
				defer close(ch)
				ch <- llm.Event{Kind: llm.EventText, Text: "已补充好感度"}
				ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
			}()
			return ch, nil
		}
		go func() {
			defer close(ch)
			ch <- llm.Event{Kind: llm.EventText, Text: "We walked in the garden."}
			ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return ch, nil
	}

	send2Ch, err := svc.Send(ctx, chatObj.ID, "Walk together?")
	if err != nil {
		t.Fatalf("Send 2: %v", err)
	}
	assistantMsg2 := drainDoneMessage(t, send2Ch)
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := svc.WaitJobs(waitCtx, chatObj.ID); err != nil {
		t.Fatalf("WaitJobs: %v", err)
	}
	if !extractorUsedBGConn {
		t.Fatalf("expected extractor to use background profile %d", bgProf.ID)
	}

	updatedMsg2, err := st.GetMessage(ctx, assistantMsg2.ID)
	if err != nil {
		t.Fatalf("reload assistantMsg2: %v", err)
	}
	if updatedMsg2.StateSnapshotID == nil || *updatedMsg2.StateSnapshotID == *userMsg1.StateSnapshotID {
		t.Fatalf("expected extractor to create dedicated snapshot for assistantMsg2, got %v", updatedMsg2.StateSnapshotID)
	}
	snap2, err := st.GetSnapshotByID(ctx, *updatedMsg2.StateSnapshotID)
	if err != nil {
		t.Fatalf("GetSnapshotByID snap2: %v", err)
	}
	assertTuple(t, snap2.Data, "好感度", float64(27), "对user的好感度")

	var extractRuns int64
	db.Model(&model.AgentRun{}).Where("chat_id = ? AND kind = ? AND status = ?", chatObj.ID, "state_extract", "done").Count(&extractRuns)
	if extractRuns != 1 {
		t.Fatalf("expected 1 completed state_extract AgentRun, got %d", extractRuns)
	}

	// 4b. When main turn already owns a snapshot (patched +3 -> 30), extractor (+2 -> 32) overwrites it in place.
	svc.run = func(ctx context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, maxSteps int, _ string) (<-chan llm.Event, error) {
		var patchTool llm.Tool
		for _, tl := range tools {
			if tl.Name == "state_patch" {
				patchTool = tl
			}
		}
		delta := `{"ops":[{"op":"add","path":"好感度","value":3}]}`
		if len(tools) == 2 && maxSteps == 4 {
			delta = `{"ops":[{"op":"add","path":"好感度","value":2}]}`
		}
		if _, err := patchTool.Execute(ctx, json.RawMessage(delta)); err != nil {
			t.Fatalf("patch execute: %v", err)
		}
		ch := make(chan llm.Event, 2)
		go func() {
			defer close(ch)
			ch <- llm.Event{Kind: llm.EventText, Text: "ok"}
			ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return ch, nil
	}

	send3Ch, err := svc.Send(ctx, chatObj.ID, "One more round")
	if err != nil {
		t.Fatalf("Send 3: %v", err)
	}
	assistantMsg3 := drainDoneMessage(t, send3Ch)
	origSnapID3 := *assistantMsg3.StateSnapshotID
	if err := svc.WaitJobs(waitCtx, chatObj.ID); err != nil {
		t.Fatalf("WaitJobs 3: %v", err)
	}
	reloadedMsg3, err := st.GetMessage(ctx, assistantMsg3.ID)
	if err != nil {
		t.Fatalf("reload assistantMsg3: %v", err)
	}
	if reloadedMsg3.StateSnapshotID == nil || *reloadedMsg3.StateSnapshotID != origSnapID3 {
		t.Fatalf("expected extractor to overwrite existing snapshot %d, got %v", origSnapID3, reloadedMsg3.StateSnapshotID)
	}
	snap3, err := st.GetSnapshotByID(ctx, origSnapID3)
	if err != nil {
		t.Fatalf("GetSnapshotByID snap3: %v", err)
	}
	assertTuple(t, snap3.Data, "好感度", float64(32), "对user的好感度")
}

func assertTuple(t *testing.T, rawJSON model.LongText, key string, wantVal any, wantDesc string) {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &m); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	arr, ok := m[key].([]any)
	if !ok || len(arr) != 2 {
		t.Fatalf("expected 2-tuple for %q, got %#v", key, m[key])
	}
	if arr[0] != wantVal || arr[1] != wantDesc {
		t.Fatalf("key %q = [%v, %v], want [%v, %v]", key, arr[0], arr[1], wantVal, wantDesc)
	}
}

func lastUserTailText(req llm.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" && len(req.Messages[i].Parts) >= 2 {
			return req.Messages[i].Parts[len(req.Messages[i].Parts)-1].Text
		}
	}
	return ""
}

func drainDoneMessage(t *testing.T, sub *Subscription) *model.Message {
	t.Helper()
	var msg *model.Message
	for ev := range sub.C {
		if ev.Kind == "error" {
			t.Fatalf("unexpected turn error: %v", ev.Err)
		}
		if ev.Kind == "done" {
			msg = ev.Message
		}
	}
	if msg == nil {
		t.Fatalf("missing done message")
	}
	return msg
}

func TestCreateChatGreetingEJSRendered(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	ch := &model.Character{
		Name:     "RendererChar",
		FirstMes: "Hello",
		AltGreetings: []string{
			`Favor=<%= getvar("stat_data.好感度")[0] %>, weather=<%= getvar("weather", {defaults:"sunny"}) %>`,
		},
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{
		Character: ch,
		StateTemplate: &model.StateTemplate{
			Schema: state.Schema{
				Root: &state.Node{
					Type: "object",
					Properties: map[string]*state.Node{
						"好感度": {Type: "number", Described: true, Description: "favor"},
					},
				},
			},
			Initial: `{"好感度":[10,"favor"]}`,
			GreetingOverrides: map[int][]state.PatchOp{
				1: {{Op: "set", Path: "好感度", Value: json.RawMessage("45")}},
			},
		},
	}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	chatObj, err := svc.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	selectGreeting(t, st, chatObj, 1)
	msg, err := st.GetMessage(ctx, *chatObj.CurrentLeafID)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if string(msg.Content) != "Favor=45, weather=sunny" {
		t.Fatalf("expected rendered greeting in DB, got %q", msg.Content)
	}

	// Dynamic macros in greeting (e.g. {{random::optA::optB}}) evaluate on CreateChat while {{user}} stays verbatim.
	chDyn := &model.Character{
		Name:     "DynGreetChar",
		FirstMes: "Hi {{user}}, pick={{random::optA::optB}}",
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: chDyn}); err != nil {
		t.Fatalf("CreateCharacterGraph dyn: %v", err)
	}
	chatDyn, err := svc.CreateChat(ctx, chDyn.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat dyn: %v", err)
	}
	msgDyn, err := st.GetMessage(ctx, *chatDyn.CurrentLeafID)
	if err != nil {
		t.Fatalf("GetMessage dyn: %v", err)
	}
	gotDyn := string(msgDyn.Content)
	if !strings.HasPrefix(gotDyn, "Hi {{user}}, pick=") || (!strings.HasSuffix(gotDyn, "optA") && !strings.HasSuffix(gotDyn, "optB")) {
		t.Fatalf("expected {{user}} preserved and {{random}} evaluated in DB greeting, got %q", gotDyn)
	}
}

func TestFallbackTruncationDoesNotModifyDB(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	// Build two older turns before the final turn, without triggering compaction.
	u1 := &model.Message{ChatID: chatObj.ID, ParentID: chatObj.CurrentLeafID, Role: "user", Content: model.LongText(strings.Repeat("古", 120)), Status: "committed"}
	_ = st.AppendMessage(ctx, u1)
	a1 := &model.Message{ChatID: chatObj.ID, ParentID: &u1.ID, Role: "assistant", Content: model.LongText(strings.Repeat("早", 120)), Status: "committed"}
	_ = st.AppendMessage(ctx, a1)

	// Measure base context size (prefix + greeting + current turn) by overriding the chat model's
	// context window tighter than total with u1+a1, forcing u1+a1 to be dropped temporarily from ③.
	profs, _ := st.ListProfiles(ctx)
	ctxWindow := 300
	for _, p := range profs {
		if _, err := st.PatchProviderModel(ctx, p.ProviderID, p.ModelID, store.ProviderModelPatch{Context: &ctxWindow}); err != nil {
			t.Fatalf("PatchProviderModel: %v", err)
		}
	}

	var calls int
	svc.run = func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		calls++
		ch := make(chan llm.Event, 2)
		go func() {
			defer close(ch)
			ch <- llm.Event{Kind: llm.EventText, Text: "Short answer."}
			ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return ch, nil
	}

	evCh, err := svc.Send(ctx, chatObj.ID, "最新问题")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	var gotErr error
	for ev := range evCh.C {
		if ev.Kind == "error" {
			gotErr = ev.Err
		}
	}
	_ = svc.WaitJobs(ctx, chatObj.ID)

	if calls != 0 {
		t.Fatalf("expected 0 LLM calls when fixed portion exceeds window, got %d", calls)
	}
	if gotErr == nil || !strings.Contains(gotErr.Error(), "请换上下文更大的模型") {
		t.Fatalf("expected unfittable-fixed Chinese error, got %v", gotErr)
	}

	// Database still holds every turn intact (including the preserved user message).
	chAfter, _ := st.GetChat(ctx, chatObj.ID)
	branch, err := st.Branch(ctx, *chAfter.CurrentLeafID)
	if err != nil {
		t.Fatalf("Branch: %v", err)
	}
	if len(branch) != 4 {
		t.Fatalf("expected all 4 messages preserved in DB branch, got %d", len(branch))
	}
}

// selectGreeting swipes floor 0 to the idx-th greeting (in creation order) and updates chatObj.
func selectGreeting(t *testing.T, st *store.Store, chatObj *model.Chat, idx int) {
	t.Helper()
	ctx := context.Background()
	roots, err := st.Children(ctx, nil, chatObj.ID)
	if err != nil {
		t.Fatalf("Children: %v", err)
	}
	if idx >= len(roots) {
		t.Fatalf("greeting %d not found, chat has %d", idx, len(roots))
	}
	id := roots[idx].ID
	if err := st.SetCurrentLeaf(ctx, chatObj.ID, &id); err != nil {
		t.Fatalf("SetCurrentLeaf: %v", err)
	}
	chatObj.CurrentLeafID = &id
}

func TestCreateChatAddsEveryGreetingAsFloorZeroSwipe(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	ch := &model.Character{
		Name:         "SwipeGreetChar",
		FirstMes:     "first",
		AltGreetings: []string{"second", "", "fourth"},
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{
		Character: ch,
		StateTemplate: &model.StateTemplate{
			Schema: state.Schema{Root: &state.Node{
				Type:       "object",
				Extensible: true,
				Order:      []string{"好感度"},
				Properties: map[string]*state.Node{"好感度": {Type: "number"}},
			}},
			Initial: `{"好感度":10}`,
			GreetingOverrides: map[int][]state.PatchOp{
				3: {
					{Op: "set", Path: "好感度", Value: json.RawMessage("45")},
					{Op: "set", Path: "心情", Value: json.RawMessage(`"好"`)},
				},
			},
		},
	}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	chatObj, err := svc.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	roots, err := st.Children(ctx, nil, chatObj.ID)
	if err != nil {
		t.Fatalf("Children: %v", err)
	}
	var got []string
	for _, m := range roots {
		got = append(got, string(m.Content))
	}
	if strings.Join(got, "|") != "first|second|fourth" {
		t.Fatalf("floor-0 swipes = %q, want first|second|fourth (empty greeting skipped)", got)
	}
	persisted, err := st.GetChat(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if chatObj.CurrentLeafID == nil || persisted.CurrentLeafID == nil ||
		*chatObj.CurrentLeafID != roots[0].ID || *persisted.CurrentLeafID != roots[0].ID {
		t.Fatalf("expected first greeting selected, got %v / %v", chatObj.CurrentLeafID, persisted.CurrentLeafID)
	}

	snapOf := func(m model.Message) string {
		t.Helper()
		if m.StateSnapshotID == nil {
			t.Fatalf("greeting %d has no snapshot", m.ID)
		}
		snap, err := st.GetSnapshotByID(ctx, *m.StateSnapshotID)
		if err != nil {
			t.Fatalf("GetSnapshotByID: %v", err)
		}
		return string(snap.Data)
	}
	if got := snapOf(roots[0]); got != `{"好感度":10}` {
		t.Fatalf("first greeting state = %s", got)
	}
	if got := snapOf(roots[2]); !strings.Contains(got, `"好感度":45`) || !strings.Contains(got, `"心情":"好"`) {
		t.Fatalf("fourth greeting state = %s, want its overrides applied", got)
	}

	ss, err := st.GetStateSchema(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("GetStateSchema: %v", err)
	}
	if ss.Schema.Root == nil || ss.Schema.Root.Properties["好感度"] == nil || ss.Schema.Root.Properties["心情"] == nil {
		t.Fatalf("chat schema should union every greeting's paths, got %+v", ss.Schema.Root)
	}
}

func setupMVUCardForBackendResolve(t *testing.T, ctx context.Context) (*Service, *store.Store, *model.Chat) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "mvu_resolve.db")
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
	prov := &model.Provider{
		Name:    "MainProv",
		Source:  model.SourceCustomOpenAIChat,
		Secrets: model.ProviderSecrets{APIKey: "sk-main"},
	}
	if err := st.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	prof := &model.ModelProfile{Name: "Main", ProviderID: prov.ID, ModelID: "gpt-main"}
	if err := st.CreateProfile(ctx, prof); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := st.PutSetting(ctx, store.SettingDefaultProfile, strconv.FormatUint(prof.ID, 10)); err != nil {
		t.Fatalf("PutSetting: %v", err)
	}
	ch := &model.Character{
		Name:     "Silver",
		FirstMes: "Hello.",
		Report:   model.ImportReport{MVU: &model.MVUReport{Signals: []string{"mvu"}}},
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{
		Character: ch,
		StateTemplate: &model.StateTemplate{
			Schema: state.Schema{
				Root: &state.Node{
					Type:  "object",
					Order: []string{"好感度"},
					Properties: map[string]*state.Node{
						"好感度": {Type: "number"},
					},
				},
			},
			Initial: model.LongText(`{"好感度":0}`),
		},
	}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	svc := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	chatObj, err := svc.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	return svc, st, chatObj
}

func TestResolvePendingMVUWithoutBrowser(t *testing.T) {
	ctx := context.Background()
	svc, st, chatObj := setupMVUCardForBackendResolve(t, ctx)

	stubSimpleReply(svc, "She nodded.\n<UpdateVariable>\n_.add('好感度', 5);\n</UpdateVariable>")

	// Turn 1
	ev1, err := svc.Send(ctx, chatObj.ID, "turn 1")
	if err != nil {
		t.Fatalf("Send 1: %v", err)
	}
	m1, err := drainChatEvents(t, ev1)
	if err != nil || m1 == nil {
		t.Fatalf("turn 1 failed: msg=%v err=%v", m1, err)
	}
	_ = svc.WaitJobs(ctx, chatObj.ID)

	// Turn 2 (no browser commits m1)
	ev2, err := svc.Send(ctx, chatObj.ID, "turn 2")
	if err != nil {
		t.Fatalf("Send 2: %v", err)
	}
	m2, err := drainChatEvents(t, ev2)
	if err != nil || m2 == nil {
		t.Fatalf("turn 2 failed: msg=%v err=%v", m2, err)
	}
	_ = svc.WaitJobs(ctx, chatObj.ID)

	// Verify turn 2 startTurn already resolved m1 via backend, leaving m2 pending.
	g, err := st.GetMessage(ctx, m1.ID)
	if err != nil {
		t.Fatalf("GetMessage m1: %v", err)
	}
	if !strings.Contains(string(g.Extra), `"status":"applied"`) || !strings.Contains(string(g.Extra), `"by":"backend"`) {
		t.Fatalf("expected turn 2 to resolve m1 via backend, got extra=%s", g.Extra)
	}

	// Turn 3 resolves m2 (should be 10).
	ev3, err := svc.Send(ctx, chatObj.ID, "turn 3")
	if err != nil {
		t.Fatalf("Send 3: %v", err)
	}
	m3, err := drainChatEvents(t, ev3)
	if err != nil || m3 == nil {
		t.Fatalf("turn 3 failed: msg=%v err=%v", m3, err)
	}
	_ = svc.WaitJobs(ctx, chatObj.ID)

	checkAffection := func(msgID uint64, want float64) {
		t.Helper()
		m, err := st.GetMessage(ctx, msgID)
		if err != nil {
			t.Fatalf("GetMessage %d: %v", msgID, err)
		}
		var extra map[string]map[string]any
		if err := json.Unmarshal([]byte(m.Extra), &extra); err != nil {
			t.Fatalf("unmarshal extra %d: %v (%s)", msgID, err, m.Extra)
		}
		if extra["mvu"]["status"] != "applied" || extra["mvu"]["by"] != "backend" {
			t.Fatalf("msg %d extra.mvu = %+v, want applied by backend", msgID, extra["mvu"])
		}
		if m.StateSnapshotID == nil {
			t.Fatalf("msg %d has nil StateSnapshotID", msgID)
		}
		snap, err := st.GetSnapshotByID(ctx, *m.StateSnapshotID)
		if err != nil {
			t.Fatalf("GetSnapshotByID %d: %v", *m.StateSnapshotID, err)
		}
		var data map[string]any
		if err := json.Unmarshal([]byte(snap.Data), &data); err != nil {
			t.Fatalf("unmarshal snap %d: %v", snap.ID, err)
		}
		if data["好感度"] != want {
			t.Fatalf("msg %d 好感度 = %v, want %v (snap=%s)", msgID, data["好感度"], want, snap.Data)
		}
	}

	checkAffection(m1.ID, 5)
	checkAffection(m2.ID, 10)
}

func TestResolvePendingMVUTwoConsecutiveAndUnparsed(t *testing.T) {
	ctx := context.Background()
	svc, st, chatObj := setupMVUCardForBackendResolve(t, ctx)

	roots, err := st.Children(ctx, nil, chatObj.ID)
	if err != nil || len(roots) == 0 {
		t.Fatalf("Children: %v len=%d", err, len(roots))
	}
	baseSnapID := roots[0].StateSnapshotID

	pendingExtra := model.LongText(`{"mvu":{"status":"pending","content_hash":"h1"}}`)
	u1 := &model.Message{ChatID: chatObj.ID, ParentID: &roots[0].ID, Role: "user", Content: "u1", Status: "committed", StateSnapshotID: baseSnapID}
	_ = st.AppendMessage(ctx, u1)
	a1 := &model.Message{ChatID: chatObj.ID, ParentID: &u1.ID, Role: "assistant", Content: "<UpdateVariable>_.add('好感度', 5);</UpdateVariable>", Status: "committed", StateSnapshotID: baseSnapID, Extra: pendingExtra}
	_ = st.AppendMessage(ctx, a1)
	u2 := &model.Message{ChatID: chatObj.ID, ParentID: &a1.ID, Role: "user", Content: "u2", Status: "committed", StateSnapshotID: baseSnapID}
	_ = st.AppendMessage(ctx, u2)
	a2 := &model.Message{ChatID: chatObj.ID, ParentID: &u2.ID, Role: "assistant", Content: "<UpdateVariable>_.add('好感度', 5);</UpdateVariable>", Status: "committed", StateSnapshotID: baseSnapID, Extra: pendingExtra}
	_ = st.AppendMessage(ctx, a2)
	a3 := &model.Message{ChatID: chatObj.ID, ParentID: &a2.ID, Role: "assistant", Content: "<UpdateVariable>not valid ops</UpdateVariable>", Status: "committed", StateSnapshotID: baseSnapID, Extra: pendingExtra}
	_ = st.AppendMessage(ctx, a3)

	tc, err := svc.loadTurnContext(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("loadTurnContext: %v", err)
	}
	if err := svc.resolvePendingMVU(ctx, tc, a3.ID); err != nil {
		t.Fatalf("resolvePendingMVU: %v", err)
	}

	assertSnapAffection := func(msgID uint64, want float64, wantStatus string) {
		t.Helper()
		m, err := st.GetMessage(ctx, msgID)
		if err != nil {
			t.Fatalf("GetMessage %d: %v", msgID, err)
		}
		if wantStatus != "" && !strings.Contains(string(m.Extra), `"status":"`+wantStatus+`"`) {
			t.Fatalf("msg %d extra = %s, want status %s", msgID, m.Extra, wantStatus)
		}
		snap, err := st.GetSnapshotByID(ctx, *m.StateSnapshotID)
		if err != nil {
			t.Fatalf("GetSnapshotByID: %v", err)
		}
		var data map[string]any
		_ = json.Unmarshal([]byte(snap.Data), &data)
		if data["好感度"] != want {
			t.Fatalf("msg %d 好感度 = %v, want %v", msgID, data["好感度"], want)
		}
	}

	assertSnapAffection(a1.ID, 5, "applied")
	assertSnapAffection(u2.ID, 5, "")
	assertSnapAffection(a2.ID, 10, "applied")
	assertSnapAffection(a3.ID, 10, "unparsed")
}

func TestResolvePendingMVUSkipsAlreadyApplied(t *testing.T) {
	ctx := context.Background()
	svc, st, chatObj := setupMVUCardForBackendResolve(t, ctx)

	stubSimpleReply(svc, "She nodded.\n<UpdateVariable>\n_.add('好感度', 5);\n</UpdateVariable>")
	ev1, err := svc.Send(ctx, chatObj.ID, "turn 1")
	if err != nil {
		t.Fatalf("Send 1: %v", err)
	}
	m1, err := drainChatEvents(t, ev1)
	if err != nil || m1 == nil {
		t.Fatalf("turn 1 failed: msg=%v err=%v", m1, err)
	}
	_ = svc.WaitJobs(ctx, chatObj.ID)

	// Simulate frontend already committing m1 with 好感度=99.
	frontendSnap := &model.StateSnapshot{ChatID: chatObj.ID, MessageID: m1.ID, Data: `{"好感度":99}`}
	if err := st.SaveSnapshot(ctx, frontendSnap); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	if err := st.UpdateMessageSnapshot(ctx, m1.ID, &frontendSnap.ID); err != nil {
		t.Fatalf("UpdateMessageSnapshot: %v", err)
	}
	appliedExtra := model.LongText(`{"mvu":{"status":"applied","content_hash":"frontend"}}`)
	if _, err := st.UpdateMessageMeta(ctx, m1.ID, nil, nil, &appliedExtra); err != nil {
		t.Fatalf("UpdateMessageMeta: %v", err)
	}

	tc, err := svc.loadTurnContext(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("loadTurnContext: %v", err)
	}
	if err := svc.resolvePendingMVU(ctx, tc, m1.ID); err != nil {
		t.Fatalf("resolvePendingMVU: %v", err)
	}

	got, err := st.GetMessage(ctx, m1.ID)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if got.StateSnapshotID == nil || *got.StateSnapshotID != frontendSnap.ID {
		t.Fatalf("expected frontend snapshot %d preserved, got %v", frontendSnap.ID, got.StateSnapshotID)
	}
	if string(got.Extra) != string(appliedExtra) {
		t.Fatalf("expected extra %s preserved, got %s", appliedExtra, got.Extra)
	}
}

func setupERACardForRuntime(t *testing.T, ctx context.Context) (*Service, *store.Store, *model.Chat) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "era_chat.db")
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
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	im := importer.New(st, nil, log)
	raw, err := os.ReadFile(filepath.Join("..", "importer", "testdata", "era_sample.json"))
	if err != nil {
		t.Fatalf("read era_sample.json: %v", err)
	}
	res, err := im.ImportFile(ctx, "era_sample.json", raw)
	if err != nil {
		t.Fatalf("ImportFile: %v", err)
	}
	prov := &model.Provider{Name: "Fake", Source: "custom_openai_completions", BaseURL: "http://example.invalid"}
	if err := st.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	prof := &model.ModelProfile{Name: "Main", ProviderID: prov.ID, ModelID: "gpt-main"}
	if err := st.CreateProfile(ctx, prof); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := st.PutSetting(ctx, store.SettingDefaultProfile, strconv.FormatUint(prof.ID, 10)); err != nil {
		t.Fatalf("PutSetting: %v", err)
	}
	svc := New(st, log)
	chatObj, err := svc.CreateChat(ctx, res.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	return svc, st, chatObj
}

func TestERAReplyAppliedWithoutStatePatch(t *testing.T) {
	ctx := context.Background()
	svc, st, chatObj := setupERACardForRuntime(t, ctx)

	var calls int
	svc.run = func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		calls++
		ch := make(chan llm.Event, 4)
		go func() {
			defer close(ch)
			ch <- llm.Event{Kind: llm.EventText, Step: 1, Text: "好的\n<VariableEdit>{\"player\":{\"hp\":\"-=10\"}}</VariableEdit>"}
			ch <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false}
			ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return ch, nil
	}

	ev, err := svc.Send(ctx, chatObj.ID, "攻击")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	m, err := drainChatEvents(t, ev)
	if err != nil || m == nil {
		t.Fatalf("turn failed: msg=%v err=%v", m, err)
	}
	_ = svc.WaitJobs(ctx, chatObj.ID)

	got, err := st.GetMessage(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if !strings.Contains(string(got.Extra), `"status":"applied"`) {
		t.Fatalf("expected extra.era.status=applied, got %s", got.Extra)
	}
	if got.StateSnapshotID == nil {
		t.Fatalf("expected snapshot attached to AI message")
	}
	snap, err := st.GetSnapshotByID(ctx, *got.StateSnapshotID)
	if err != nil {
		t.Fatalf("GetSnapshotByID: %v", err)
	}
	parsed, err := state.ParseJSON([]byte(snap.Data))
	if err != nil {
		t.Fatalf("ParseJSON: %v", err)
	}
	hp, _, err := state.GetAt(parsed, state.Infer(parsed), "player.hp")
	if err != nil || hp.Number != "90" {
		t.Fatalf("player.hp = %+v err=%v (data=%s)", hp, err, snap.Data)
	}
	if calls != 1 {
		t.Fatalf("expected only 1 LLM call (no state_extract), got %d", calls)
	}
}

func TestERAReplySkippedWhenStatePatched(t *testing.T) {
	ctx := context.Background()
	svc, st, chatObj := setupERACardForRuntime(t, ctx)

	step := 0
	svc.run = func(callCtx context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		step++
		ch := make(chan llm.Event, 8)
		if step == 1 {
			patchIn := json.RawMessage(`{"ops":[{"op":"set","path":"player.hp","value":77}]}`)
			var out string
			for _, tl := range tools {
				if tl.Name == "state_patch" {
					out, _ = tl.Execute(callCtx, patchIn)
				}
			}
			go func() {
				defer close(ch)
				ch <- llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "tc_1", Name: "state_patch", Input: patchIn}}
				ch <- llm.Event{Kind: llm.EventToolResult, Step: 1, ToolResult: &llm.ToolResult{CallID: "tc_1", Name: "state_patch", Output: out}}
				ch <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true}
				ch <- llm.Event{Kind: llm.EventText, Step: 2, Text: "好的\n<VariableEdit>{\"player\":{\"hp\":\"-=10\"}}</VariableEdit>"}
				ch <- llm.Event{Kind: llm.EventStepEnd, Step: 2, HadToolCalls: false}
				ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
			}()
		} else {
			go func() {
				defer close(ch)
				ch <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false}
				ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
			}()
		}
		return ch, nil
	}

	ev, err := svc.Send(ctx, chatObj.ID, "攻击")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	m, err := drainChatEvents(t, ev)
	if err != nil || m == nil {
		t.Fatalf("turn failed: msg=%v err=%v", m, err)
	}
	_ = svc.WaitJobs(ctx, chatObj.ID)

	got, err := st.GetMessage(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if !strings.Contains(string(got.Extra), `"status":"skipped_state_patch"`) {
		t.Fatalf("expected extra.era.status=skipped_state_patch, got %s", got.Extra)
	}
	snap, err := st.GetSnapshotByID(ctx, *got.StateSnapshotID)
	if err != nil {
		t.Fatalf("GetSnapshotByID: %v", err)
	}
	parsed, _ := state.ParseJSON([]byte(snap.Data))
	hp, _, err := state.GetAt(parsed, state.Infer(parsed), "player.hp")
	if err != nil || hp.Number != "77" {
		t.Fatalf("expected state_patch hp=77 (ERA skipped), got %+v err=%v (data=%s)", hp, err, snap.Data)
	}
}

func TestMVURuleMacroExpansionAcrossCallers(t *testing.T) {
	ctx := context.Background()

	dsn := filepath.Join(t.TempDir(), "mvu_macros.db")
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

	prov := &model.Provider{
		Name:    "MainProv",
		Source:  model.SourceCustomOpenAIChat,
		Secrets: model.ProviderSecrets{APIKey: "sk-main"},
	}
	if err := st.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	prof := &model.ModelProfile{Name: "Main", ProviderID: prov.ID, ModelID: "gpt-main", StateExtractorEnabled: true}
	if err := st.CreateProfile(ctx, prof); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := st.PutSetting(ctx, store.SettingDefaultProfile, strconv.FormatUint(prof.ID, 10)); err != nil {
		t.Fatalf("PutSetting: %v", err)
	}

	persona := &model.Persona{Name: "旅者", IsDefault: true}
	if err := st.CreatePersona(ctx, persona); err != nil {
		t.Fatalf("CreatePersona: %v", err)
	}

	rawRule := "规则：更新 {{user}}.金钱，参考 {{char}} 的商店。{{incvar::mvu_eval_count}}"
	book := &model.Lorebook{Name: "MVU Book"}
	ruleEntry := model.LoreEntry{
		Title:    "[mvu_update]变量更新规则",
		Content:  rawRule,
		Enabled:  true,
		Constant: true,
		MVURole:  "rule",
	}
	if err := st.CreateLorebook(ctx, book, []model.LoreEntry{ruleEntry}); err != nil {
		t.Fatalf("CreateLorebook: %v", err)
	}
	ch := &model.Character{
		Name:       "赛琉弥斯",
		LorebookID: &book.ID,
		Report:     model.ImportReport{MVU: &model.MVUReport{Signals: []string{"lore_initvar_title"}}},
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{
		Character: ch,
		StateTemplate: &model.StateTemplate{
			Schema:  state.Schema{Root: &state.Node{Type: "object"}},
			Initial: `{"旅者":{"金钱":100}}`,
		},
	}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	svc := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	chatObj, err := svc.CreateChat(ctx, ch.ID, &persona.ID, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	var turnTail, extractText, polishTail, compatTail string
	svc.run = func(_ context.Context, _ *llm.Target, req llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, 4)
		tail := lastUserTailText(req)
		isExtract := false
		for _, m := range req.Messages {
			for _, p := range m.Parts {
				if strings.Contains(p.Text, "【本回合开始时状态】") {
					isExtract = true
					extractText = p.Text
				}
			}
		}
		if !isExtract {
			switch {
			case turnTail == "":
				turnTail = tail
			case polishTail == "":
				polishTail = tail
			default:
				compatTail = tail
			}
		}
		go func() {
			defer close(ch)
			ch <- llm.Event{Kind: llm.EventText, Step: 1, Text: "ok"}
			ch <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false}
			ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return ch, nil
	}

	// 1. Normal turn + 2. background state_extract.
	evCh, err := svc.Send(ctx, chatObj.ID, "买苹果")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	assistantMsg := drainDoneMessage(t, evCh)
	_ = svc.WaitJobs(ctx, chatObj.ID)

	checkExpanded := func(name, got string) {
		t.Helper()
		if !strings.Contains(got, "更新 旅者.金钱，参考 赛琉弥斯 的商店。") {
			t.Errorf("%s: expected expanded {{user}}/{{char}}, got:\n%s", name, got)
		}
		if strings.Contains(got, "{{user}}") || strings.Contains(got, "{{char}}") {
			t.Errorf("%s: unexpanded macro leaked:\n%s", name, got)
		}
		if strings.Contains(got, "{{setvar::") || strings.Contains(got, "{{addvar::") {
			t.Errorf("%s: unexpanded var macro leaked:\n%s", name, got)
		}
	}
	checkExpanded("normal turn", turnTail)
	if extractText == "" {
		t.Fatalf("expected state_extract job to run")
	}
	checkExpanded("state_extract", extractText)

	// Side-effecting macro must have evaluated only once across normal turn + state_extract.
	if !strings.Contains(turnTail, "商店。1") {
		t.Errorf("normal turn: expected mvu_eval_count=1, got:\n%s", turnTail)
	}
	if !strings.Contains(extractText, "商店。1") {
		t.Errorf("state_extract: expected reused mvu_eval_count=1 (not re-evaluated), got:\n%s", extractText)
	}

	// 3. Polish.
	polCh, err := svc.Polish(ctx, assistantMsg.ID, "polish", "更流畅")
	if err != nil {
		t.Fatalf("Polish: %v", err)
	}
	_ = drainDoneMessage(t, polCh)
	checkExpanded("polish", polishTail)

	// 4. generate_compat.
	if _, err := svc.Generate(ctx, chatObj.ID, GenerateRequest{Mode: "generate", UserInput: "继续"}); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	checkExpanded("generate_compat", compatTail)

	// Stored lore entry must never be mutated.
	entries, err := st.ListLoreEntries(ctx, book.ID)
	if err != nil {
		t.Fatalf("ListLoreEntries: %v", err)
	}
	if len(entries) != 1 || entries[0].Content != rawRule {
		t.Fatalf("stored lore entry was mutated: %+v", entries)
	}
}

func TestFixOlderFloorCannotPatchState(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	ch := &model.Character{Name: "StateFixChar", FirstMes: "Hello"}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{
		Character: ch,
		StateTemplate: &model.StateTemplate{
			Schema: state.Schema{
				Root: &state.Node{
					Type: "object",
					Properties: map[string]*state.Node{
						"好感度": {Type: "number", Described: true, Description: "favor"},
					},
				},
			},
			Initial: `{"好感度":[10,"favor"]}`,
		},
	}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	chatObj, err := svc.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	u1 := &model.Message{ChatID: chatObj.ID, ParentID: chatObj.CurrentLeafID, Role: "user", Content: "hi", Status: "committed"}
	_ = st.AppendMessage(ctx, u1)
	a1 := &model.Message{ChatID: chatObj.ID, ParentID: &u1.ID, Role: "assistant", Content: "older reply", Status: "committed"}
	_ = st.AppendMessage(ctx, a1)
	u2 := &model.Message{ChatID: chatObj.ID, ParentID: &a1.ID, Role: "user", Content: "next", Status: "committed"}
	_ = st.AppendMessage(ctx, u2)
	a2 := &model.Message{ChatID: chatObj.ID, ParentID: &u2.ID, Role: "assistant", Content: "latest reply", Status: "committed"}
	_ = st.AppendMessage(ctx, a2)

	var seenTools []string
	var getErr, patchErr error
	svc.run = func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		seenTools = nil
		var getTool, patchTool *llm.Tool
		for i := range tools {
			seenTools = append(seenTools, tools[i].Name)
			if tools[i].Name == "state_get" {
				getTool = &tools[i]
			}
			if tools[i].Name == "state_patch" {
				patchTool = &tools[i]
			}
		}
		out := make(chan llm.Event, 2)
		go func() {
			defer close(out)
			if getTool != nil {
				_, getErr = getTool.Execute(context.Background(), []byte(`{}`))
			}
			if patchTool != nil {
				_, patchErr = patchTool.Execute(context.Background(), []byte(`{"ops":[{"op":"add","path":"好感度","value":5}]}`))
			}
			out <- llm.Event{Kind: llm.EventDone}
		}()
		return out, nil
	}

	sub, err := svc.Polish(ctx, a1.ID, "fix", "修改旧楼层")
	if err != nil {
		t.Fatalf("Polish older floor: %v", err)
	}
	done := drainDoneMessage(t, sub)

	var hasGet, hasPatch bool
	for _, name := range seenTools {
		if name == "state_get" {
			hasGet = true
		}
		if name == "state_patch" {
			hasPatch = true
		}
	}
	if !hasGet || !hasPatch {
		t.Fatalf("expected unified tool list containing state_get and state_patch for older floor fix, got tools %v", seenTools)
	}
	if getErr != nil {
		t.Fatalf("expected state_get allowed for older floor fix, got err=%v", getErr)
	}
	if patchErr == nil {
		t.Fatalf("expected state_patch rejected for older floor fix")
	}
	if done.StateSnapshotID != nil {
		t.Fatalf("expected no new state snapshot for older floor fix, got %v", *done.StateSnapshotID)
	}
}
