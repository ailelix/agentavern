package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func TestChatContextPreviewEndpoint(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	prov := &model.Provider{Name: "P", Source: model.SourceCustomOpenAIChat, Secrets: model.ProviderSecrets{APIKey: "k"}}
	if err := env.store.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	big := &model.ModelProfile{Name: "Big", ProviderID: prov.ID, ModelID: "m-big"}
	tiny := &model.ModelProfile{Name: "Tiny", ProviderID: prov.ID, ModelID: "m-tiny"}
	_ = env.store.CreateProfile(ctx, big)
	_ = env.store.CreateProfile(ctx, tiny)
	bigWin, bigOut := 200_000, 4_000
	tinyWin, tinyOut := 8_000, 4_000
	_, _ = env.store.PatchProviderModel(ctx, prov.ID, "m-big", store.ProviderModelPatch{Context: &bigWin, Output: &bigOut})
	_, _ = env.store.PatchProviderModel(ctx, prov.ID, "m-tiny", store.ProviderModelPatch{Context: &tinyWin, Output: &tinyOut})

	ch := &model.Character{Name: "PreviewChar", FirstMes: "Hello"}
	_ = env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch})
	chatObj, err := env.chat.CreateChat(ctx, ch.ID, nil, &big.ID)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	parent := chatObj.CurrentLeafID
	u := &model.Message{ChatID: chatObj.ID, ParentID: parent, Role: "user", Content: model.LongText(strings.Repeat("字", 500)), Status: "committed"}
	_ = env.store.AppendMessage(ctx, u)
	a := &model.Message{ChatID: chatObj.ID, ParentID: &u.ID, Role: "assistant", Content: model.LongText(strings.Repeat("答", 500)), Status: "committed"}
	_ = env.store.AppendMessage(ctx, a)

	// Default (big profile) -> ok.
	code, body := doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d/context-preview", env.ts.URL, chatObj.ID), nil)
	if code != http.StatusOK {
		t.Fatalf("GET context-preview big status=%d body=%s", code, body)
	}
	var res struct {
		CurrentTokens   int    `json:"current_tokens"`
		AvailableTokens int    `json:"available_tokens"`
		FixedMinTokens  int    `json:"fixed_min_tokens"`
		ContextWindow   int    `json:"context_window"`
		Status          string `json:"status"`
		EstimatedChunks int    `json:"estimated_chunks"`
		Model           string `json:"model"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if res.Status != "ok" || res.ContextWindow != 200_000 || res.Model != "m-big" {
		t.Fatalf("big preview = %+v, want ok / 200000 / m-big", res)
	}

	// Query with ?profile_id=tiny -> too_small.
	code, body = doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d/context-preview?profile_id=%d", env.ts.URL, chatObj.ID, tiny.ID), nil)
	if code != http.StatusOK {
		t.Fatalf("GET context-preview tiny status=%d body=%s", code, body)
	}
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("unmarshal tiny: %v", err)
	}
	if res.Status != "too_small" || res.ContextWindow != 8_000 || res.Model != "m-tiny" {
		t.Fatalf("tiny preview = %+v, want too_small / 8000 / m-tiny", res)
	}

	// Invalid profile_id -> 400.
	code, _ = doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d/context-preview?profile_id=abc", env.ts.URL, chatObj.ID), nil)
	if code != http.StatusBadRequest {
		t.Fatalf("invalid profile_id status = %d, want 400", code)
	}
}
