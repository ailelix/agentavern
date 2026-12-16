package userprofile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/ailelix/AgenTavern/internal/store"
)

func openAgentTestStore(t *testing.T) (*store.Store, *gorm.DB) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "userprofile.db")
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
	return store.New(db), db
}

func findTool(t *testing.T, tools []llm.Tool, name string) llm.Tool {
	t.Helper()
	for _, tl := range tools {
		if tl.Name == name {
			return tl
		}
	}
	t.Fatalf("tool %q not found", name)
	return llm.Tool{}
}

func TestRunAgentEditsAndMarks(t *testing.T) {
	ctx := context.Background()
	st, db := openAgentTestStore(t)

	ch := &model.Character{Name: "Iris", FirstMes: "Hello"}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chatObj := &model.Chat{CharacterID: ch.ID, Title: "Story 1"}
	_ = st.CreateChat(ctx, chatObj)
	m0 := &model.Message{ChatID: chatObj.ID, Role: "assistant", Content: "开场白", Status: "committed"}
	_ = st.AppendMessage(ctx, m0)
	m1 := &model.Message{ChatID: chatObj.ID, ParentID: &m0.ID, Role: "user", Content: "慢慢来，别着急推进", Status: "committed"}
	_ = st.AppendMessage(ctx, m1)

	sig1 := &model.UserSignal{Kind: "user_message", ChatID: chatObj.ID, CharacterID: ch.ID, MessageID: m1.ID}
	sig2 := &model.UserSignal{Kind: "fix", ChatID: chatObj.ID, CharacterID: ch.ID, MessageID: m0.ID, Text: "节奏再慢一点"}
	_ = st.AddUserSignal(ctx, sig1)
	_ = st.AddUserSignal(ctx, sig2)

	var seenEvidence string
	fakeRun := func(ctx context.Context, _ *llm.Target, req llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		// Verify signal list formatting in user message.
		if len(req.Messages) < 2 {
			t.Fatalf("expected system + user messages, got %d", len(req.Messages))
		}
		userMsg := req.Messages[1].Parts[0].Text
		if !strings.Contains(userMsg, "卡「Iris」") || !strings.Contains(userMsg, "节奏再慢一点") {
			t.Errorf("unexpected user prompt:\n%s", userMsg)
		}

		sigRead := findTool(t, tools, "signal_read")
		out, err := sigRead.Execute(ctx, json.RawMessage(fmt.Sprintf(`{"id":%d}`, sig1.ID)))
		if err != nil {
			t.Fatalf("signal_read error: %v", err)
		}
		seenEvidence = out

		profEdit := findTool(t, tools, "profile_edit")
		editOut, err := profEdit.Execute(ctx, json.RawMessage(`{"old":"## 偏好\n\n## 雷点","new":"## 偏好\n- 慢热 〔依据：用户要求慢推进〕\n\n## 雷点"}`))
		if err != nil {
			t.Fatalf("profile_edit Go error: %v", err)
		}
		if editOut != "ok" {
			t.Fatalf("profile_edit output = %q, want ok", editOut)
		}

		evCh := make(chan llm.Event, 2)
		evCh <- llm.Event{Kind: llm.EventDone, Usage: model.TokenUsage{Input: 100, Output: 50}, Finish: "stop"}
		close(evCh)
		return evCh, nil
	}

	processed, err := RunAgent(ctx, AgentInput{
		Store:       st,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Run:         fakeRun,
		Target:      &llm.Target{Model: "gpt-test"},
		ProfileName: "BG",
		MaxSteps:    8,
	})
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if processed != 2 {
		t.Fatalf("processed = %d, want 2", processed)
	}
	if !strings.Contains(seenEvidence, "慢慢来，别着急推进") {
		t.Fatalf("signal_read missing user message content: %q", seenEvidence)
	}

	prof, err := st.GetUserProfile(ctx)
	if err != nil {
		t.Fatalf("GetUserProfile: %v", err)
	}
	if !strings.Contains(string(prof.Content), "慢热") {
		t.Fatalf("profile not updated: %q", prof.Content)
	}
	if prof.LastRunAt == nil {
		t.Fatal("expected LastRunAt updated")
	}

	cnt, _ := st.CountUnprocessedSignals(ctx)
	if cnt != 0 {
		t.Fatalf("expected 0 unprocessed signals, got %d", cnt)
	}

	var run model.AgentRun
	if err := db.Where("kind = ?", "user_profile").First(&run).Error; err != nil {
		t.Fatalf("expected AgentRun with kind=user_profile: %v", err)
	}
	if run.ChatID != 0 || run.Status != "done" || run.Model != "gpt-test" {
		t.Fatalf("unexpected AgentRun: %+v", run)
	}
}

func TestProfileEditRejectsUserSection(t *testing.T) {
	ctx := context.Background()
	st, _ := openAgentTestStore(t)

	initial := "## 用户自述\n我喜欢冷色调\n\n## 性格画像\n\n## 理解提示\n\n## 偏好\n\n## 雷点\n"
	_ = st.SaveUserProfileContent(ctx, initial)
	_ = st.AddUserSignal(ctx, &model.UserSignal{Kind: "edit", ChatID: 1, CharacterID: 1, MessageID: 1, Before: "a", After: "b"})

	var editReply string
	fakeRun := func(ctx context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		profEdit := findTool(t, tools, "profile_edit")
		out, err := profEdit.Execute(ctx, json.RawMessage(`{"old":"我喜欢冷色调","new":"我喜欢暖色调"}`))
		if err != nil {
			t.Fatalf("profile_edit must return text error not Go error, got %v", err)
		}
		editReply = out

		evCh := make(chan llm.Event, 1)
		evCh <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(evCh)
		return evCh, nil
	}

	if _, err := RunAgent(ctx, AgentInput{
		Store:  st,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Run:    fakeRun,
		Target: &llm.Target{Model: "gpt-test"},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}

	if !strings.Contains(editReply, "「用户自述」只能由用户修改") {
		t.Fatalf("expected user section rejection text, got %q", editReply)
	}
	prof, _ := st.GetUserProfile(ctx)
	if string(prof.Content) != initial {
		t.Fatalf("profile should be unchanged, got %q", prof.Content)
	}
}

func TestSignalReadDeletedMessage(t *testing.T) {
	ctx := context.Background()
	st, _ := openAgentTestStore(t)

	sig := &model.UserSignal{Kind: "user_message", ChatID: 99, CharacterID: 99, MessageID: 99999}
	_ = st.AddUserSignal(ctx, sig)

	var evidence string
	fakeRun := func(ctx context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		sigRead := findTool(t, tools, "signal_read")
		out, err := sigRead.Execute(ctx, json.RawMessage(fmt.Sprintf(`{"id":%d}`, sig.ID)))
		if err != nil {
			t.Fatalf("signal_read on deleted msg returned Go error: %v", err)
		}
		evidence = out

		evCh := make(chan llm.Event, 1)
		evCh <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(evCh)
		return evCh, nil
	}

	processed, err := RunAgent(ctx, AgentInput{
		Store:  st,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Run:    fakeRun,
		Target: &llm.Target{Model: "gpt-test"},
	})
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if processed != 1 {
		t.Fatalf("processed = %d, want 1", processed)
	}
	if !strings.Contains(evidence, "证据已删除") {
		t.Fatalf("expected 证据已删除, got %q", evidence)
	}
	cnt, _ := st.CountUnprocessedSignals(ctx)
	if cnt != 0 {
		t.Fatalf("signal should be marked processed, remaining=%d", cnt)
	}
}

func TestRunAgentFailureKeepsSignals(t *testing.T) {
	ctx := context.Background()
	st, db := openAgentTestStore(t)

	_ = st.AddUserSignal(ctx, &model.UserSignal{Kind: "edit", ChatID: 1, CharacterID: 1, MessageID: 1, Before: "a", After: "b"})

	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		evCh := make(chan llm.Event, 1)
		evCh <- llm.Event{Kind: llm.EventError, Err: errors.New("upstream 500")}
		close(evCh)
		return evCh, nil
	}

	processed, err := RunAgent(ctx, AgentInput{
		Store:  st,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Run:    fakeRun,
		Target: &llm.Target{Model: "gpt-test"},
	})
	if err == nil {
		t.Fatal("expected error from RunAgent, got nil")
	}
	if processed != 0 {
		t.Fatalf("processed = %d, want 0", processed)
	}
	cnt, _ := st.CountUnprocessedSignals(ctx)
	if cnt != 1 {
		t.Fatalf("signal should stay unprocessed after failure, got %d", cnt)
	}
	var run model.AgentRun
	if err := db.Where("kind = ?", "user_profile").First(&run).Error; err != nil {
		t.Fatalf("expected AgentRun recorded: %v", err)
	}
	if run.Status != "error" || !strings.Contains(run.Error, "upstream 500") {
		t.Fatalf("unexpected failed AgentRun: %+v", run)
	}
}

func TestRunAgentBatchLimit(t *testing.T) {
	ctx := context.Background()
	st, _ := openAgentTestStore(t)

	for i := 0; i < 45; i++ {
		_ = st.AddUserSignal(ctx, &model.UserSignal{
			Kind:        "edit",
			ChatID:      1,
			CharacterID: 1,
			MessageID:   uint64(i + 1),
			Before:      "a",
			After:       "b",
		})
	}

	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		evCh := make(chan llm.Event, 1)
		evCh <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(evCh)
		return evCh, nil
	}

	processed, err := RunAgent(ctx, AgentInput{
		Store:  st,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Run:    fakeRun,
		Target: &llm.Target{Model: "gpt-test"},
	})
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if processed != 40 {
		t.Fatalf("processed = %d, want 40", processed)
	}
	cnt, _ := st.CountUnprocessedSignals(ctx)
	if cnt != 5 {
		t.Fatalf("remaining unprocessed = %d, want 5", cnt)
	}
}

func TestProfileEditKeepsUserSaveDuringRun(t *testing.T) {
	ctx := context.Background()
	st, _ := openAgentTestStore(t)
	ch := &model.Character{Name: "Iris", FirstMes: "Hello"}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chatObj := &model.Chat{CharacterID: ch.ID, Title: "Story"}
	_ = st.CreateChat(ctx, chatObj)
	_ = st.AddUserSignal(ctx, &model.UserSignal{Kind: "user_message", ChatID: chatObj.ID, CharacterID: ch.ID})

	fakeRun := func(ctx context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		// The user saves USER.md from the settings modal while the agent is running.
		userDoc := strings.Replace(Template, "## 用户自述\n", "## 用户自述\n我喜欢留白\n", 1)
		if err := st.SaveUserProfileContent(ctx, userDoc); err != nil {
			t.Fatalf("SaveUserProfileContent: %v", err)
		}
		out, _ := findTool(t, tools, "profile_edit").Execute(ctx, json.RawMessage(`{"old":"## 偏好\n","new":"## 偏好\n- 慢热\n"}`))
		if out != "ok" {
			t.Fatalf("profile_edit = %q, want ok", out)
		}
		evCh := make(chan llm.Event, 1)
		evCh <- llm.Event{Kind: llm.EventDone}
		close(evCh)
		return evCh, nil
	}
	if _, err := RunAgent(ctx, AgentInput{Store: st, Run: fakeRun, Target: &llm.Target{Model: "m"}}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	prof, _ := st.GetUserProfile(ctx)
	secs := Sections(string(prof.Content))
	if secs["用户自述"] != "我喜欢留白" || secs["偏好"] != "- 慢热" {
		t.Fatalf("user save lost or edit missing:\n%s", prof.Content)
	}
}

func TestUserMessagesOnlyBatchChats(t *testing.T) {
	ctx := context.Background()
	st, _ := openAgentTestStore(t)
	ch := &model.Character{Name: "Iris", FirstMes: "Hello"}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	inScope := &model.Chat{CharacterID: ch.ID, Title: "in"}
	outScope := &model.Chat{CharacterID: ch.ID, Title: "out"}
	_ = st.CreateChat(ctx, inScope)
	_ = st.CreateChat(ctx, outScope)
	secret := &model.Message{ChatID: outScope.ID, Role: "user", Content: "不该被读到", Status: "committed"}
	_ = st.AppendMessage(ctx, secret)
	_ = st.SetCurrentLeaf(ctx, outScope.ID, &secret.ID)
	_ = st.AddUserSignal(ctx, &model.UserSignal{Kind: "user_message", ChatID: inScope.ID, CharacterID: ch.ID})

	fakeRun := func(ctx context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out, _ := findTool(t, tools, "user_messages").Execute(ctx, json.RawMessage(fmt.Sprintf(`{"chat_id":%d,"from_floor":0,"to_floor":10}`, outScope.ID)))
		if strings.Contains(out, "不该被读到") {
			t.Fatalf("user_messages leaked an out-of-batch chat: %q", out)
		}
		evCh := make(chan llm.Event, 1)
		evCh <- llm.Event{Kind: llm.EventDone}
		close(evCh)
		return evCh, nil
	}
	if _, err := RunAgent(ctx, AgentInput{Store: st, Run: fakeRun, Target: &llm.Target{Model: "m"}}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
}
