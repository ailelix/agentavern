package chat

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/jobs"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func setupChatTest(t *testing.T) (*Service, *store.Store, *gorm.DB, uint64) {
	t.Helper()
	ctx := context.Background()

	dsn := filepath.Join(t.TempDir(), "chat.db")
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
		Name:    "FakeProv",
		Source:  model.SourceCustomOpenAIChat,
		Secrets: model.ProviderSecrets{APIKey: "sk-never-leak"},
	}
	if err := st.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	prof := &model.ModelProfile{Name: "Fake", ProviderID: prov.ID, ModelID: "gpt-test"}
	if err := st.CreateProfile(ctx, prof); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := st.PutSetting(ctx, store.SettingDefaultProfile, strconv.FormatUint(prof.ID, 10)); err != nil {
		t.Fatalf("PutSetting: %v", err)
	}

	ch := &model.Character{
		Name:         "Alice",
		Description:  "A helpful guide.",
		FirstMes:     "Hello {{user}}!",
		AltGreetings: []string{"Alt hello {{user}}!"},
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	svc := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return svc, st, db, ch.ID
}

func TestChatCreateSendAndAgentRun(t *testing.T) {
	ctx := context.Background()
	svc, st, db, charID := setupChatTest(t)

	svc.stream = func(_ context.Context, _ *llm.Target, _ llm.Request) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, 4)
		go func() {
			defer close(ch)
			ch <- llm.Event{Kind: llm.EventReasoning, Text: "thinking..."}
			ch <- llm.Event{Kind: llm.EventText, Text: "Reply part 1 "}
			ch <- llm.Event{Kind: llm.EventText, Text: "part 2."}
			ch <- llm.Event{
				Kind: llm.EventDone,
				Usage: model.TokenUsage{
					Input:     100,
					Output:    25,
					CacheRead: 40,
					Reasoning: 10,
				},
				Finish: "stop",
			}
		}()
		return ch, nil
	}

	chat, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	if chat.CurrentLeafID == nil {
		t.Fatalf("expected CurrentLeafID set to greeting")
	}

	evCh, err := svc.Send(ctx, chat.ID, "Hi Alice!")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	var deltas strings.Builder
	var doneEv *Event
	for ev := range evCh.C {
		switch ev.Kind {
		case "delta":
			deltas.WriteString(ev.Text)
		case "done":
			c := ev.Event
			doneEv = &c
		case "error":
			t.Fatalf("unexpected error event: %v", ev.Err)
		}
	}
	if deltas.String() != "Reply part 1 part 2." {
		t.Fatalf("deltas = %q", deltas.String())
	}
	if doneEv == nil || doneEv.Message == nil || doneEv.Message.Role != "assistant" {
		t.Fatalf("expected done event with saved assistant message, got %+v", doneEv)
	}

	updatedChat, err := st.GetChat(ctx, chat.ID)
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if updatedChat.CurrentLeafID == nil || *updatedChat.CurrentLeafID != doneEv.Message.ID {
		t.Fatalf("CurrentLeafID = %v, want %d", updatedChat.CurrentLeafID, doneEv.Message.ID)
	}

	branch, err := st.Branch(ctx, *updatedChat.CurrentLeafID)
	if err != nil {
		t.Fatalf("Branch: %v", err)
	}
	// Greeting (assistant) -> user -> assistant = 3 messages, with greeting preserving {{user}}.
	if len(branch) != 3 || branch[0].Content != "Hello {{user}}!" || branch[1].Role != "user" || branch[2].Role != "assistant" {
		t.Fatalf("unexpected branch: %+v", branch)
	}

	var run model.AgentRun
	if err := db.Where("chat_id = ?", chat.ID).First(&run).Error; err != nil {
		t.Fatalf("query AgentRun: %v", err)
	}
	if run.Status != "done" || run.Usage.Input != 100 || run.Usage.Output != 25 || run.Usage.CacheRead != 40 {
		t.Fatalf("unexpected AgentRun: %+v", run)
	}
	if !strings.Contains(string(run.Steps), "thinking...") {
		t.Fatalf("expected reasoning in AgentRun.Steps, got %q", run.Steps)
	}
}

func TestChatRegenerateSwipe(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	replyNum := 0
	svc.stream = func(_ context.Context, _ *llm.Target, _ llm.Request) (<-chan llm.Event, error) {
		replyNum++
		text := "First swipe"
		if replyNum == 2 {
			text = "Second swipe"
		}
		ch := make(chan llm.Event, 2)
		ch <- llm.Event{Kind: llm.EventText, Text: text}
		ch <- llm.Event{Kind: llm.EventDone, Usage: model.TokenUsage{Output: 5}}
		close(ch)
		return ch, nil
	}

	chat, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	ch1, err := svc.Send(ctx, chat.ID, "Hello")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	var firstReply *model.Message
	for ev := range ch1.C {
		if ev.Kind == "done" {
			firstReply = ev.Message
		}
	}

	ch2, err := svc.Regenerate(ctx, chat.ID)
	if err != nil {
		t.Fatalf("Regenerate: %v", err)
	}
	var secondReply *model.Message
	for ev := range ch2.C {
		if ev.Kind == "done" {
			secondReply = ev.Message
		}
	}
	if secondReply == nil || secondReply.ID == firstReply.ID {
		t.Fatalf("expected new assistant swipe message")
	}

	swipes, err := st.Children(ctx, firstReply.ParentID, chat.ID)
	if err != nil {
		t.Fatalf("Children: %v", err)
	}
	if len(swipes) != 2 || swipes[0].Content != "First swipe" || swipes[1].Content != "Second swipe" {
		t.Fatalf("unexpected swipes: %+v", swipes)
	}

	updatedChat, _ := st.GetChat(ctx, chat.ID)
	if updatedChat.CurrentLeafID == nil || *updatedChat.CurrentLeafID != secondReply.ID {
		t.Fatalf("CurrentLeafID = %v, want %d", updatedChat.CurrentLeafID, secondReply.ID)
	}
}

func TestChatCancelDuringStream(t *testing.T) {
	baseCtx := context.Background()
	svc, st, db, charID := setupChatTest(t)

	started := make(chan struct{})
	svc.stream = func(ctx context.Context, _ *llm.Target, _ llm.Request) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, 2)
		go func() {
			defer close(ch)
			ch <- llm.Event{Kind: llm.EventText, Text: "partial"}
			close(started)
			<-ctx.Done()
			ch <- llm.Event{Kind: llm.EventError, Err: ctx.Err()}
		}()
		return ch, nil
	}

	chat, err := svc.CreateChat(baseCtx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	reqCtx, cancel := context.WithCancel(baseCtx)
	evCh, err := svc.Send(reqCtx, chat.ID, "Hello")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	<-started
	cancel()
	svc.Stop(chat.ID)

	for range evCh.C {
	}

	// Only the floor-0 greetings + user message should exist; no assistant reply saved.
	var msgs []model.Message
	if err := db.Where("chat_id = ? AND parent_id IS NOT NULL", chat.ID).Find(&msgs).Error; err != nil {
		t.Fatalf("query messages: %v", err)
	}
	if len(msgs) != 1 || msgs[0].Role != "user" {
		t.Fatalf("expected only the user message after the greetings after cancel, got %+v", msgs)
	}
	updatedChat, _ := st.GetChat(baseCtx, chat.ID)
	if updatedChat.CurrentLeafID == nil || *updatedChat.CurrentLeafID != msgs[0].ID {
		t.Fatalf("expected CurrentLeafID to stay on user message")
	}

	var run model.AgentRun
	if err := db.Where("chat_id = ?", chat.ID).First(&run).Error; err != nil {
		t.Fatalf("query AgentRun: %v", err)
	}
	if run.Status != "cancelled" {
		t.Fatalf("AgentRun.Status = %q, want cancelled", run.Status)
	}
}

func TestChatConcurrentSendBusy(t *testing.T) {
	ctx := context.Background()
	svc, _, _, charID := setupChatTest(t)

	release := make(chan struct{})
	started := make(chan struct{})
	var startOnce sync.Once
	svc.stream = func(_ context.Context, _ *llm.Target, _ llm.Request) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, 2)
		go func() {
			defer close(ch)
			startOnce.Do(func() { close(started) })
			<-release
			ch <- llm.Event{Kind: llm.EventText, Text: "done"}
			ch <- llm.Event{Kind: llm.EventDone}
		}()
		return ch, nil
	}

	chat, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	evCh, err := svc.Send(ctx, chat.ID, "first")
	if err != nil {
		t.Fatalf("first Send: %v", err)
	}
	<-started

	if _, err := svc.Send(ctx, chat.ID, "second"); !errors.Is(err, ErrBusy) {
		t.Fatalf("concurrent Send err = %v, want ErrBusy", err)
	}

	close(release)
	for range evCh.C {
	}

	// Lock should be released once stream finishes.
	done := make(chan error, 1)
	go func() {
		ch2, err := svc.Send(ctx, chat.ID, "after")
		if err != nil {
			done <- err
			return
		}
		for range ch2.C {
		}
		done <- nil
	}()

	// Re-open release immediately if needed — wait: release is already closed, so stream finishes immediately.
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Send after completion failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for post-completion Send")
	}
}

func TestPTInjectPromptStickyAcrossTurns(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	ch := &model.Character{
		Name:     "StickyChar",
		FirstMes: "Hello.",
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{
		Character: ch,
		Lorebook:  &model.Lorebook{Name: "LB"},
		LoreEntries: []model.LoreEntry{
			{
				Title:    "StickySetter",
				Zone:     "tail",
				Constant: true,
				Enabled:  true,
				Content:  `<% if (getChatMessages(-1, -1, 'user')[0].indexOf('ARM') !== -1) { injectPrompt('cot', 'STICKY_NOTE', 10, 2, 'u1'); } %>`,
			},
		},
	}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	var observedTails []string
	svc.run = func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		observedTails = append(observedTails, lastUserTailText(req))
		chEv := make(chan llm.Event, 2)
		chEv <- llm.Event{Kind: llm.EventText, Text: "ok"}
		chEv <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(chEv)
		return chEv, nil
	}

	chatObj, err := svc.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	// Turn 1: triggers injectPrompt(sticky=2); Turn 2 & 3 carry sticky; Turn 4 expires.
	for i, msg := range []string{"ARM now", "turn2", "turn3", "turn4"} {
		evCh, err := svc.Send(ctx, chatObj.ID, msg)
		if err != nil {
			t.Fatalf("Send %d: %v", i+1, err)
		}
		for ev := range evCh.C {
			if ev.Kind == "error" {
				t.Fatalf("turn %d error: %v", i+1, ev.Err)
			}
		}
		_ = svc.WaitJobs(ctx, chatObj.ID)
	}

	if len(observedTails) != 4 {
		t.Fatalf("expected 4 turns, got %d", len(observedTails))
	}
	for i := 0; i < 3; i++ {
		if !strings.Contains(observedTails[i], "STICKY_NOTE") {
			t.Fatalf("turn %d expected STICKY_NOTE in ④, got %q", i+1, observedTails[i])
		}
	}
	if strings.Contains(observedTails[3], "STICKY_NOTE") {
		t.Fatalf("turn 4 expected sticky to expire, still saw %q", observedTails[3])
	}
}

func TestRegenerateRetriesFailedTurn(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	calls := 0
	svc.stream = func(_ context.Context, _ *llm.Target, _ llm.Request) (<-chan llm.Event, error) {
		calls++
		ch := make(chan llm.Event, 2)
		if calls == 1 {
			ch <- llm.Event{Kind: llm.EventError, Err: errors.New("upstream 502")}
		} else {
			ch <- llm.Event{Kind: llm.EventText, Text: "Retried reply"}
			ch <- llm.Event{Kind: llm.EventDone}
		}
		close(ch)
		return ch, nil
	}

	chat, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	ch1, err := svc.Send(ctx, chat.ID, "Hello")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	for range ch1.C {
	}
	afterFail, _ := st.GetChat(ctx, chat.ID)
	leaf, _ := st.GetMessage(ctx, *afterFail.CurrentLeafID)
	if leaf.Role != "user" {
		t.Fatalf("after a failed turn the leaf should be the user message, got %q", leaf.Role)
	}

	ch2, err := svc.Regenerate(ctx, chat.ID)
	if err != nil {
		t.Fatalf("Regenerate on user leaf: %v", err)
	}
	var reply *model.Message
	for ev := range ch2.C {
		if ev.Kind == "done" {
			reply = ev.Message
		}
	}
	if reply == nil || reply.Content != "Retried reply" || reply.ParentID == nil || *reply.ParentID != leaf.ID {
		t.Fatalf("expected a reply to the existing user message, got %+v", reply)
	}
}

func systemTextOf(req llm.Request) string {
	var b strings.Builder
	for _, m := range req.Messages {
		if m.Role != "system" {
			continue
		}
		for _, p := range m.Parts {
			b.WriteString(p.Text)
			b.WriteString("\n")
		}
	}
	return b.String()
}

func TestUserProfileSnapshotLifecycle(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	if err := st.PutSetting(ctx, store.SettingUserProfileEnabled, "1"); err != nil {
		t.Fatalf("enable master: %v", err)
	}
	if err := st.ApplyUserProfileScope(ctx, map[uint64]bool{charID: true}, nil); err != nil {
		t.Fatalf("enable card: %v", err)
	}
	if err := st.SaveUserProfileContent(ctx, "## 偏好\n- 慢热\n"); err != nil {
		t.Fatalf("SaveUserProfileContent: %v", err)
	}

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	if !strings.Contains(string(chatObj.UserProfileSnapshot), "慢热") {
		t.Fatalf("CreateChat did not snapshot profile, got %q", chatObj.UserProfileSnapshot)
	}

	// Update global USER.md after chat creation.
	if err := st.SaveUserProfileContent(ctx, "## 偏好\n- 快节奏\n"); err != nil {
		t.Fatalf("SaveUserProfileContent update: %v", err)
	}

	var captured []llm.Request
	svc.run = func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		captured = append(captured, req)
		ch := make(chan llm.Event, 2)
		ch <- llm.Event{Kind: llm.EventText, Text: "ok"}
		ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(ch)
		return ch, nil
	}

	evCh, err := svc.Send(ctx, chatObj.ID, "Hello")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	for ev := range evCh.C {
		if ev.Kind == "error" {
			t.Fatalf("turn error: %v", ev.Err)
		}
	}
	_ = svc.WaitJobs(ctx, chatObj.ID)

	if len(captured) == 0 {
		t.Fatal("expected captured request")
	}
	sys1 := systemTextOf(captured[0])
	if !strings.Contains(sys1, "慢热") || strings.Contains(sys1, "快节奏") {
		t.Fatalf("expected old snapshot in first turn, got:\n%s", sys1)
	}

	// Trigger compaction commitment via Compactor.OnCommitted wired in ScheduleCompaction.
	// Configure a tiny context window so compaction actually runs on ScheduleCompaction.
	ch, err := st.GetChat(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	prof, err := st.GetProfile(ctx, *ch.ProfileID)
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	// Use a dedicated background profile with a normal window while giving the chat model a tiny
	// window so ScheduleCompaction triggers compaction against the background model's budget.
	bgProf := &model.ModelProfile{Name: "BGComp", ProviderID: prof.ProviderID, ModelID: "bg-comp-model"}
	if err := st.CreateProfile(ctx, bgProf); err != nil {
		t.Fatalf("CreateProfile bg: %v", err)
	}
	if err := st.PutSetting(ctx, store.SettingBackgroundProfile, strconv.FormatUint(bgProf.ID, 10)); err != nil {
		t.Fatalf("PutSetting bg: %v", err)
	}
	smallCtx := 20
	if _, err := st.PatchProviderModel(ctx, prof.ProviderID, prof.ModelID, store.ProviderModelPatch{
		Context: &smallCtx,
	}); err != nil {
		t.Fatalf("PatchProviderModel: %v", err)
	}
	// Append enough text so raw window exceeds smallCtx.
	_ = st.AppendMessage(ctx, &model.Message{
		ChatID:   chatObj.ID,
		ParentID: ch.CurrentLeafID,
		Role:     "user",
		Content:  model.LongText(strings.Repeat("这是一段用于触发压缩的较长对话内容。", 20)),
		Status:   "committed",
	})
	svc.run = func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, 2)
		ch <- llm.Event{Kind: llm.EventText, Text: `{"abstract":"摘要","profiles":[],"relationships":[],"timeline":[],"items":[]}`}
		ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(ch)
		return ch, nil
	}
	svc.ScheduleCompaction(chatObj.ID)
	if err := svc.WaitJobs(ctx, chatObj.ID); err != nil {
		t.Fatalf("WaitJobs: %v", err)
	}

	refreshed, err := st.GetChat(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("GetChat after compaction: %v", err)
	}
	if !strings.Contains(string(refreshed.UserProfileSnapshot), "快节奏") {
		t.Fatalf("expected refreshed snapshot after compaction, got %q", refreshed.UserProfileSnapshot)
	}
}

func TestUserProfileNotInjectedWhenOff(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	_ = st.PutSetting(ctx, store.SettingUserProfileEnabled, "1")
	_ = st.ApplyUserProfileScope(ctx, map[uint64]bool{charID: true}, nil)
	_ = st.SaveUserProfileContent(ctx, "## 偏好\n- 慢热\n")

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	if err := st.ApplyUserProfileScope(ctx, nil, map[uint64]string{chatObj.ID: "off"}); err != nil {
		t.Fatalf("set chat off: %v", err)
	}

	var gotReq llm.Request
	svc.run = func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		gotReq = req
		ch := make(chan llm.Event, 2)
		ch <- llm.Event{Kind: llm.EventText, Text: "ok"}
		ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(ch)
		return ch, nil
	}

	evCh, err := svc.Send(ctx, chatObj.ID, "Hello")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	for range evCh.C {
	}
	if strings.Contains(systemTextOf(gotReq), "<user_profile>") {
		t.Fatalf("user_profile must not be injected when chat mode is off")
	}
}

func TestUserProfileBackfill(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	// Create chat before feature is enabled (snapshot is empty).
	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	if chatObj.UserProfileSnapshot != "" {
		t.Fatalf("expected empty snapshot before enabling, got %q", chatObj.UserProfileSnapshot)
	}

	// Now enable master + card and populate USER.md.
	_ = st.PutSetting(ctx, store.SettingUserProfileEnabled, "1")
	_ = st.ApplyUserProfileScope(ctx, map[uint64]bool{charID: true}, nil)
	_ = st.SaveUserProfileContent(ctx, "## 偏好\n- 留白\n")

	var gotReq llm.Request
	svc.run = func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		gotReq = req
		ch := make(chan llm.Event, 2)
		ch <- llm.Event{Kind: llm.EventText, Text: "ok"}
		ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(ch)
		return ch, nil
	}

	evCh, err := svc.Send(ctx, chatObj.ID, "Hello")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	for range evCh.C {
	}

	if !strings.Contains(systemTextOf(gotReq), "留白") {
		t.Fatalf("expected backfilled profile in request, got:\n%s", systemTextOf(gotReq))
	}
	after, err := st.GetChat(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if !strings.Contains(string(after.UserProfileSnapshot), "留白") {
		t.Fatalf("expected snapshot persisted on chat, got %q", after.UserProfileSnapshot)
	}
}

func stubSimpleReply(svc *Service, reply string) {
	svc.run = func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, 2)
		ch <- llm.Event{Kind: llm.EventText, Text: reply}
		ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(ch)
		return ch, nil
	}
}

func drainTurn(t *testing.T, sub *Subscription) *model.Message {
	t.Helper()
	var msg *model.Message
	for ev := range sub.C {
		if ev.Kind == "error" {
			t.Fatalf("turn error: %v", ev.Err)
		}
		if ev.Kind == "done" {
			msg = ev.Message
		}
	}
	return msg
}

func TestSignalSwipeChoice(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	// Enable profile on card; create a single-greeting character so floor 0 doesn't trigger swipe_choice.
	singleCh := &model.Character{Name: "Single", FirstMes: "Only greeting"}
	_ = st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: singleCh})
	_ = charID
	_ = st.PutSetting(ctx, store.SettingUserProfileEnabled, "1")
	_ = st.ApplyUserProfileScope(ctx, map[uint64]bool{singleCh.ID: true}, nil)

	chatObj, err := svc.CreateChat(ctx, singleCh.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	stubSimpleReply(svc, "Reply 1")
	evCh, err := svc.Send(ctx, chatObj.ID, "First user msg")
	if err != nil {
		t.Fatalf("Send 1: %v", err)
	}
	r1 := drainTurn(t, evCh)
	_ = svc.WaitJobs(ctx, chatObj.ID)

	stubSimpleReply(svc, "Reply 2")
	evCh, err = svc.Regenerate(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("Regenerate 1: %v", err)
	}
	r2 := drainTurn(t, evCh)
	_ = svc.WaitJobs(ctx, chatObj.ID)

	stubSimpleReply(svc, "Reply 3")
	evCh, err = svc.Regenerate(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("Regenerate 2: %v", err)
	}
	r3 := drainTurn(t, evCh)
	_ = svc.WaitJobs(ctx, chatObj.ID)

	// Mark earlier user_message signal processed so we inspect only the turn after selecting r2.
	if earlier, err := st.ListUnprocessedSignals(ctx, 10); err == nil {
		ids := make([]uint64, 0, len(earlier))
		for _, sig := range earlier {
			ids = append(ids, sig.ID)
		}
		_ = st.MarkSignalsProcessed(ctx, ids)
	}

	// Select r2 and send a new message.
	if err := st.SetCurrentLeaf(ctx, chatObj.ID, &r2.ID); err != nil {
		t.Fatalf("SetCurrentLeaf: %v", err)
	}
	stubSimpleReply(svc, "Reply 4")
	evCh, err = svc.Send(ctx, chatObj.ID, "Continue from r2")
	if err != nil {
		t.Fatalf("Send 2: %v", err)
	}
	_ = drainTurn(t, evCh)
	_ = svc.WaitJobs(ctx, chatObj.ID)

	sigs, err := st.ListUnprocessedSignals(ctx, 10)
	if err != nil {
		t.Fatalf("ListUnprocessedSignals: %v", err)
	}
	if len(sigs) != 2 {
		t.Fatalf("expected 2 signals (swipe_choice + user_message), got %d: %+v", len(sigs), sigs)
	}
	if sigs[0].Kind != "swipe_choice" || sigs[0].MessageID != r2.ID {
		t.Fatalf("sigs[0] = %+v, want swipe_choice on r2 (%d)", sigs[0], r2.ID)
	}
	if len(sigs[0].RejectedIDs) != 2 || sigs[0].RejectedIDs[0] != r1.ID || sigs[0].RejectedIDs[1] != r3.ID {
		t.Fatalf("RejectedIDs = %v, want [%d %d]", sigs[0].RejectedIDs, r1.ID, r3.ID)
	}
	if sigs[1].Kind != "user_message" {
		t.Fatalf("sigs[1].Kind = %q, want user_message", sigs[1].Kind)
	}
}

func TestSignalSwipeChoiceGreeting(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t) // Alice has FirstMes + 1 AltGreeting (2 greetings)

	_ = st.PutSetting(ctx, store.SettingUserProfileEnabled, "1")
	_ = st.ApplyUserProfileScope(ctx, map[uint64]bool{charID: true}, nil)

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	greetings, err := st.Children(ctx, nil, chatObj.ID)
	if err != nil || len(greetings) != 2 {
		t.Fatalf("expected 2 greetings, got %v (err=%v)", greetings, err)
	}
	if err := st.SetCurrentLeaf(ctx, chatObj.ID, &greetings[1].ID); err != nil {
		t.Fatalf("SetCurrentLeaf greeting 2: %v", err)
	}

	stubSimpleReply(svc, "Nice!")
	evCh, err := svc.Send(ctx, chatObj.ID, "Hello alt greeting")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	_ = drainTurn(t, evCh)
	_ = svc.WaitJobs(ctx, chatObj.ID)

	sigs, err := st.ListUnprocessedSignals(ctx, 10)
	if err != nil {
		t.Fatalf("ListUnprocessedSignals: %v", err)
	}
	if len(sigs) != 2 {
		t.Fatalf("expected 2 signals, got %d: %+v", len(sigs), sigs)
	}
	if sigs[0].Kind != "swipe_choice" || sigs[0].MessageID != greetings[1].ID {
		t.Fatalf("sigs[0] = %+v, want swipe_choice on greeting 2 (%d)", sigs[0], greetings[1].ID)
	}
	if len(sigs[0].RejectedIDs) != 1 || sigs[0].RejectedIDs[0] != greetings[0].ID {
		t.Fatalf("RejectedIDs = %v, want [%d]", sigs[0].RejectedIDs, greetings[0].ID)
	}
	if sigs[1].Kind != "user_message" {
		t.Fatalf("sigs[1].Kind = %q, want user_message", sigs[1].Kind)
	}
}

func TestSignalNoSwipeSingleReply(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	singleCh := &model.Character{Name: "Single", FirstMes: "Only greeting"}
	_ = st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: singleCh})
	_ = st.PutSetting(ctx, store.SettingUserProfileEnabled, "1")
	_ = st.ApplyUserProfileScope(ctx, map[uint64]bool{singleCh.ID: true}, nil)

	chatObj, err := svc.CreateChat(ctx, singleCh.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	stubSimpleReply(svc, "Reply 1")
	evCh, err := svc.Send(ctx, chatObj.ID, "Hello")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	_ = drainTurn(t, evCh)
	_ = svc.WaitJobs(ctx, chatObj.ID)

	sigs, err := st.ListUnprocessedSignals(ctx, 10)
	if err != nil {
		t.Fatalf("ListUnprocessedSignals: %v", err)
	}
	if len(sigs) != 1 || sigs[0].Kind != "user_message" {
		t.Fatalf("expected only 1 user_message signal, got %+v", sigs)
	}
}

func TestSignalsSkippedWhenDisabled(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	// Master is off by default, even if card is enabled.
	_ = st.ApplyUserProfileScope(ctx, map[uint64]bool{charID: true}, nil)

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	stubSimpleReply(svc, "Reply 1")
	evCh, err := svc.Send(ctx, chatObj.ID, "Hello")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	_ = drainTurn(t, evCh)
	_ = svc.WaitJobs(ctx, chatObj.ID)

	cnt, err := st.CountUnprocessedSignals(ctx)
	if err != nil {
		t.Fatalf("CountUnprocessedSignals: %v", err)
	}
	if cnt != 0 {
		t.Fatalf("expected 0 signals when master disabled, got %d", cnt)
	}
}

func TestSignalPolishFix(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	_ = st.PutSetting(ctx, store.SettingUserProfileEnabled, "1")
	_ = st.ApplyUserProfileScope(ctx, map[uint64]bool{charID: true}, nil)

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	targetMsgID := *chatObj.CurrentLeafID

	stubSimpleReply(svc, "Polished text")
	// Polish without instruction -> should NOT record signal.
	evCh, err := svc.Polish(ctx, targetMsgID, "polish", "")
	if err != nil {
		t.Fatalf("Polish empty: %v", err)
	}
	_ = drainTurn(t, evCh)

	cnt, _ := st.CountUnprocessedSignals(ctx)
	if cnt != 0 {
		t.Fatalf("expected 0 signals for polish without instruction, got %d", cnt)
	}

	// Polish with instruction -> records polish signal.
	evCh, err = svc.Polish(ctx, targetMsgID, "polish", "节奏慢一点")
	if err != nil {
		t.Fatalf("Polish with inst: %v", err)
	}
	_ = drainTurn(t, evCh)

	// Fix -> always records fix signal.
	evCh, err = svc.Polish(ctx, targetMsgID, "fix", "不要重复上一段")
	if err != nil {
		t.Fatalf("Fix: %v", err)
	}
	_ = drainTurn(t, evCh)

	sigs, err := st.ListUnprocessedSignals(ctx, 10)
	if err != nil {
		t.Fatalf("ListUnprocessedSignals: %v", err)
	}
	if len(sigs) != 2 {
		t.Fatalf("expected 2 signals, got %+v", sigs)
	}
	if sigs[0].Kind != "polish" || string(sigs[0].Text) != "节奏慢一点" || sigs[0].MessageID != targetMsgID {
		t.Fatalf("sigs[0] = %+v, want polish with instruction", sigs[0])
	}
	if sigs[1].Kind != "fix" || string(sigs[1].Text) != "不要重复上一段" || sigs[1].MessageID != targetMsgID {
		t.Fatalf("sigs[1] = %+v, want fix with instruction", sigs[1])
	}
}

func TestSendIdenticalUnansweredUserIsIdempotent(t *testing.T) {
	ctx := context.Background()
	svc, st, db, charID := setupChatTest(t)

	calls := 0
	svc.stream = func(_ context.Context, _ *llm.Target, _ llm.Request) (<-chan llm.Event, error) {
		calls++
		ch := make(chan llm.Event, 2)
		if calls <= 2 {
			ch <- llm.Event{Kind: llm.EventError, Err: errors.New("upstream failed")}
		} else {
			ch <- llm.Event{Kind: llm.EventText, Text: "ok"}
			ch <- llm.Event{Kind: llm.EventDone}
		}
		close(ch)
		return ch, nil
	}

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	ev1, err := svc.Send(ctx, chatObj.ID, "你好")
	if err != nil {
		t.Fatalf("first Send: %v", err)
	}
	for range ev1.C {
	}

	afterFirst, err := st.GetChat(ctx, chatObj.ID)
	if err != nil {
		t.Fatalf("GetChat after first: %v", err)
	}
	firstUserID := *afterFirst.CurrentLeafID

	// Also verify no duplicate user_message signal is recorded on idempotent resend.
	_ = st.PutSetting(ctx, store.SettingUserProfileEnabled, "1")
	_ = st.ApplyUserProfileScope(ctx, map[uint64]bool{charID: true}, nil)

	ev2, err := svc.Send(ctx, chatObj.ID, "你好")
	if err != nil {
		t.Fatalf("second Send: %v", err)
	}
	for range ev2.C {
	}

	var userMsgs []model.Message
	if err := db.Where("chat_id = ? AND role = ?", chatObj.ID, "user").Order("id asc").Find(&userMsgs).Error; err != nil {
		t.Fatalf("query user msgs: %v", err)
	}
	if len(userMsgs) != 1 {
		t.Fatalf("expected 1 user message after idempotent resend, got %d: %+v", len(userMsgs), userMsgs)
	}
	if userMsgs[0].ID != firstUserID {
		t.Fatalf("user msg ID = %d, want %d", userMsgs[0].ID, firstUserID)
	}

	var runs []model.AgentRun
	if err := db.Where("chat_id = ? AND kind = ?", chatObj.ID, "turn").Order("id asc").Find(&runs).Error; err != nil {
		t.Fatalf("query runs: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("expected 2 turn runs, got %d", len(runs))
	}
	if runs[1].MessageID == nil || *runs[1].MessageID != firstUserID {
		t.Fatalf("second run MessageID = %v, want %d", runs[1].MessageID, firstUserID)
	}
	if cnt, _ := st.CountUnprocessedSignals(ctx); cnt != 0 {
		t.Fatalf("expected 0 user signals on idempotent resend, got %d", cnt)
	}

	// Different text should create a new user message under the previous user message.
	ev3, err := svc.Send(ctx, chatObj.ID, "你好啊")
	if err != nil {
		t.Fatalf("third Send: %v", err)
	}
	for range ev3.C {
	}

	userMsgs = nil
	if err := db.Where("chat_id = ? AND role = ?", chatObj.ID, "user").Order("id asc").Find(&userMsgs).Error; err != nil {
		t.Fatalf("query user msgs after third send: %v", err)
	}
	if len(userMsgs) != 2 {
		t.Fatalf("expected 2 user messages after different text, got %d", len(userMsgs))
	}
	if userMsgs[1].ParentID == nil || *userMsgs[1].ParentID != firstUserID {
		t.Fatalf("third send ParentID = %v, want %d", userMsgs[1].ParentID, firstUserID)
	}
	if string(userMsgs[1].Content) != "你好啊" {
		t.Fatalf("third send Content = %q, want %q", userMsgs[1].Content, "你好啊")
	}
}

func TestSendIdenticalAnsweredUserCreatesNew(t *testing.T) {
	ctx := context.Background()
	svc, _, db, charID := setupChatTest(t)
	stubSimpleReply(svc, "AI reply")

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	ev1, err := svc.Send(ctx, chatObj.ID, "你好")
	if err != nil {
		t.Fatalf("first Send: %v", err)
	}
	drainTurn(t, ev1)

	ev2, err := svc.Send(ctx, chatObj.ID, "你好")
	if err != nil {
		t.Fatalf("second Send: %v", err)
	}
	drainTurn(t, ev2)

	var userMsgs []model.Message
	if err := db.Where("chat_id = ? AND role = ?", chatObj.ID, "user").Order("id asc").Find(&userMsgs).Error; err != nil {
		t.Fatalf("query user msgs: %v", err)
	}
	if len(userMsgs) != 2 {
		t.Fatalf("expected 2 user messages when first was answered, got %d", len(userMsgs))
	}
}

func TestCompactionDoesNotBlockSendOrStateExtract(t *testing.T) {
	ctx := context.Background()
	svc, _, _, charID := setupChatTest(t)
	stubSimpleReply(svc, "AI reply")

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	compStarted := make(chan struct{})
	compRelease := make(chan struct{})
	svc.Jobs().SubmitInLane(chatObj.ID, jobs.LaneCompaction, "memory_compaction", func(context.Context) error {
		close(compStarted)
		<-compRelease
		return nil
	})
	<-compStarted

	// State extraction submitted on the default lane must run even while compaction is blocked.
	extractDone := make(chan struct{})
	svc.Jobs().Submit(chatObj.ID, "state_extract", func(context.Context) error {
		close(extractDone)
		return nil
	})
	select {
	case <-extractDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("state_extract was blocked by background compaction")
	}

	// Send waits for pending state_extract but must NOT wait for blocked background compaction.
	sendDone := make(chan error, 1)
	go func() {
		sub, sendErr := svc.Send(ctx, chatObj.ID, "hello during compaction")
		if sendErr == nil {
			drainTurn(t, sub)
		}
		sendDone <- sendErr
	}()
	select {
	case sendErr := <-sendDone:
		if sendErr != nil {
			t.Fatalf("Send failed while compaction blocked: %v", sendErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("Send was blocked by background compaction")
	}

	close(compRelease)
	waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := svc.WaitJobs(waitCtx, chatObj.ID); err != nil {
		t.Fatalf("WaitJobs: %v", err)
	}
}
