package chat

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func TestProfileResolution(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	// setupTestChatEnv creates 1 profile; clear it and default setting to test ErrNoProfile first.
	profs, _ := st.ListProfiles(ctx)
	for _, p := range profs {
		_ = st.DeleteProfile(ctx, p.ID)
	}
	_ = st.PutSetting(ctx, store.SettingDefaultProfile, "")
	_ = st.PutSetting(ctx, store.SettingBackgroundProviderID, "")
	_ = st.PutSetting(ctx, store.SettingBackgroundModel, "")

	// 1. No profiles at all -> ErrNoProfile.
	chatNoProf, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	if _, _, err := svc.resolveProfiles(ctx, chatNoProf); !errors.Is(err, ErrNoProfile) {
		t.Fatalf("expected ErrNoProfile, got %v", err)
	}

	// Create provider + two profiles (defProf becomes default automatically, chatProf is chat-specific).
	prov := &model.Provider{
		Name:    "P",
		Source:  model.SourceCustomOpenAIChat,
		Secrets: model.ProviderSecrets{APIKey: "sk-1"},
	}
	if err := st.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	defProf := &model.ModelProfile{Name: "Default", ProviderID: prov.ID, ModelID: "gpt-default", MaxSteps: 5}
	if err := st.CreateProfile(ctx, defProf); err != nil {
		t.Fatalf("CreateProfile def: %v", err)
	}
	chatProf := &model.ModelProfile{Name: "ChatSpecific", ProviderID: prov.ID, ModelID: "gpt-chat", MaxSteps: 9, ReviewEnabled: true}
	if err := st.CreateProfile(ctx, chatProf); err != nil {
		t.Fatalf("CreateProfile chat: %v", err)
	}

	// 2. Chat with its own profile uses it; without background model configured, bg follows main model.
	chatWithOwn, err := svc.CreateChat(ctx, charID, nil, &chatProf.ID)
	if err != nil {
		t.Fatalf("CreateChat with profile: %v", err)
	}
	mainRes, bgRes, err := svc.resolveProfiles(ctx, chatWithOwn)
	if err != nil {
		t.Fatalf("resolveProfiles: %v", err)
	}
	if mainRes.Profile.ID != chatProf.ID || mainRes.Target.Model != "gpt-chat" {
		t.Fatalf("expected chat profile gpt-chat, got %+v", mainRes)
	}
	if bgRes.Target.Model != "gpt-chat" {
		t.Fatalf("expected bg target model to match main (gpt-chat), got %q", bgRes.Target.Model)
	}
	// User profile (not tied to a chat) follows default profile when bg model is unset.
	upTarget, err := svc.resolveUserProfileTarget(ctx)
	if err != nil || upTarget.Target.Model != "gpt-default" {
		t.Fatalf("resolveUserProfileTarget follow-default = (%+v, %v), want gpt-default", upTarget, err)
	}
	// Configure explicit background provider+model -> both chat bg and user profile use it.
	if err := st.PutSetting(ctx, store.SettingBackgroundProviderID, strconv.FormatUint(prov.ID, 10)); err != nil {
		t.Fatalf("set bg provider: %v", err)
	}
	if err := st.PutSetting(ctx, store.SettingBackgroundModel, "gpt-bg-fast"); err != nil {
		t.Fatalf("set bg model: %v", err)
	}
	_, bgResExplicit, err := svc.resolveProfiles(ctx, chatWithOwn)
	if err != nil || bgResExplicit.Target.Model != "gpt-bg-fast" {
		t.Fatalf("explicit bg target = (%+v, %v), want gpt-bg-fast", bgResExplicit, err)
	}
	upTargetExplicit, err := svc.resolveUserProfileTarget(ctx)
	if err != nil || upTargetExplicit.Target.Model != "gpt-bg-fast" {
		t.Fatalf("explicit user profile target = (%+v, %v), want gpt-bg-fast", upTargetExplicit, err)
	}
	_ = st.PutSetting(ctx, store.SettingBackgroundProviderID, "")
	_ = st.PutSetting(ctx, store.SettingBackgroundModel, "")

	// 3. Delete chat's profile -> falls back to default profile.
	if err := st.DeleteProfile(ctx, chatProf.ID); err != nil {
		t.Fatalf("DeleteProfile: %v", err)
	}
	reloadedChat, err := st.GetChat(ctx, chatWithOwn.ID)
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	mainRes2, _, err := svc.resolveProfiles(ctx, reloadedChat)
	if err != nil {
		t.Fatalf("resolveProfiles after delete: %v", err)
	}
	if mainRes2.Profile.ID != defProf.ID || mainRes2.Target.Model != "gpt-default" {
		t.Fatalf("expected fallback to default profile (%d), got %+v", defProf.ID, mainRes2.Profile)
	}

	// Also verify explicit dangling ProfileID on chat (not yet cleared) still falls back to default.
	dangling := uint64(99999)
	reloadedChat.ProfileID = &dangling
	mainRes3, _, err := svc.resolveProfiles(ctx, reloadedChat)
	if err != nil {
		t.Fatalf("resolveProfiles dangling: %v", err)
	}
	if mainRes3.Profile.ID != defProf.ID {
		t.Fatalf("expected dangling ProfileID to fall back to default (%d), got %d", defProf.ID, mainRes3.Profile.ID)
	}

	// Silence unused import check if any
	_ = strconv.FormatUint(defProf.ID, 10)
	_ = slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestUserProfileScheduledAtThreshold(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	_ = st.PutSetting(ctx, store.SettingUserProfileEnabled, "1")
	_ = st.PutSetting(ctx, store.SettingUserProfileBatch, "5")

	var runs atomic.Int32
	svc.SetRunFunc(func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		runs.Add(1)
		ch := make(chan llm.Event, 1)
		ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(ch)
		return ch, nil
	})

	for i := 1; i <= 4; i++ {
		svc.recordUserSignal(ctx, &model.UserSignal{
			Kind:        "edit",
			ChatID:      1,
			CharacterID: charID,
			MessageID:   uint64(i),
			Before:      "a",
			After:       "b",
		})
	}
	if svc.UserProfileRunning() {
		t.Fatal("queue should be empty after 4 signals (threshold=5)")
	}
	if runs.Load() != 0 {
		t.Fatalf("runs = %d, want 0", runs.Load())
	}

	svc.recordUserSignal(ctx, &model.UserSignal{
		Kind:        "edit",
		ChatID:      1,
		CharacterID: charID,
		MessageID:   5,
		Before:      "a",
		After:       "b",
	})
	if err := svc.WaitJobs(ctx, userProfileQueueKey); err != nil {
		t.Fatalf("WaitJobs(0): %v", err)
	}
	if runs.Load() != 1 {
		t.Fatalf("runs = %d, want 1", runs.Load())
	}
	cnt, err := st.CountUnprocessedSignals(ctx)
	if err != nil || cnt != 0 {
		t.Fatalf("expected 0 unprocessed signals after run, got cnt=%d err=%v", cnt, err)
	}
}

func TestUserProfileScheduledAfterCompaction(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	_ = st.PutSetting(ctx, store.SettingUserProfileEnabled, "1")
	_ = st.PutSetting(ctx, store.SettingUserProfileBatch, "20")
	_ = st.AddUserSignal(ctx, &model.UserSignal{
		Kind:        "edit",
		ChatID:      1,
		CharacterID: charID,
		MessageID:   1,
		Before:      "a",
		After:       "b",
	})

	var runs atomic.Int32
	svc.SetRunFunc(func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		runs.Add(1)
		ch := make(chan llm.Event, 1)
		ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(ch)
		return ch, nil
	})

	svc.maybeScheduleUserProfile(ctx, true)
	if err := svc.WaitJobs(ctx, userProfileQueueKey); err != nil {
		t.Fatalf("WaitJobs(0): %v", err)
	}
	if runs.Load() != 1 {
		t.Fatalf("runs = %d, want 1 after compaction with 1 signal", runs.Load())
	}
	cnt, _ := st.CountUnprocessedSignals(ctx)
	if cnt != 0 {
		t.Fatalf("expected 0 unprocessed signals, got %d", cnt)
	}
}

func TestUserProfileNoDuplicateQueue(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	_ = st.PutSetting(ctx, store.SettingUserProfileEnabled, "1")
	_ = st.PutSetting(ctx, store.SettingUserProfileBatch, "5")
	for i := 1; i <= 5; i++ {
		_ = st.AddUserSignal(ctx, &model.UserSignal{
			Kind:        "edit",
			ChatID:      1,
			CharacterID: charID,
			MessageID:   uint64(i),
			Before:      "a",
			After:       "b",
		})
	}

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var runs atomic.Int32
	svc.SetRunFunc(func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		if runs.Add(1) == 1 {
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
		}
		ch := make(chan llm.Event, 1)
		ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(ch)
		return ch, nil
	})

	svc.maybeScheduleUserProfile(ctx, false)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first run to start")
	}

	// Trigger three more times while first run is blocked.
	svc.maybeScheduleUserProfile(ctx, false)
	svc.maybeScheduleUserProfile(ctx, false)
	svc.maybeScheduleUserProfile(ctx, false)

	status := svc.Jobs().Status(userProfileQueueKey)
	queuedCount := 0
	for _, j := range status {
		if j.State == "queued" {
			queuedCount++
		}
	}
	if queuedCount != 1 {
		t.Fatalf("expected at most 1 queued job while running, got %d (status=%+v)", queuedCount, status)
	}
	if !svc.UserProfileRunning() {
		t.Fatal("expected UserProfileRunning() == true")
	}

	close(release)
	if err := svc.WaitJobs(ctx, userProfileQueueKey); err != nil {
		t.Fatalf("WaitJobs(0): %v", err)
	}
}

func TestScheduleNowNoSignals(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _ := setupChatTest(t)

	err := svc.ScheduleUserProfileNow(ctx)
	if !errors.Is(err, ErrNoSignals) {
		t.Fatalf("expected ErrNoSignals, got %v", err)
	}
}
