package chat

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"testing"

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
	_ = st.PutSetting(ctx, store.SettingBackgroundProfile, "")

	if _, err := st.EnsureBackgroundPreset(ctx); err != nil {
		t.Fatalf("EnsureBackgroundPreset: %v", err)
	}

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

	// 2. Chat with its own profile uses it; without background_profile_id, bg uses main model + builtin bg preset.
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
	if len(bgRes.Preset) == 0 {
		t.Fatal("expected bg Preset entries from built-in background preset")
	}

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
