package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
	"github.com/ailelix/AgenTavern/internal/userprofile"
)

func TestUserProfileAPIRoundTrip(t *testing.T) {
	ctx := context.Background()
	env := setupTestServer(t, "")

	type lastRunResp struct {
		Status  string   `json:"status"`
		Error   string   `json:"error"`
		Model   string   `json:"model"`
		CostUSD *float64 `json:"cost_usd"`
	}
	type profileResp struct {
		Content     string       `json:"content"`
		Unprocessed int64        `json:"unprocessed"`
		LastRunAt   *string      `json:"last_run_at"`
		Running     bool         `json:"running"`
		LastRun     *lastRunResp `json:"last_run"`
	}

	get := func() profileResp {
		t.Helper()
		code, raw := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/user-profile", nil)
		if code != http.StatusOK {
			t.Fatalf("GET /api/user-profile status=%d body=%s", code, raw)
		}
		var out profileResp
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal profile: %v (%s)", err, raw)
		}
		return out
	}

	initial := get()
	if initial.Content != userprofile.Template {
		t.Fatalf("initial content = %q, want Template", initial.Content)
	}
	if initial.Unprocessed != 0 || initial.Running || initial.LastRun != nil {
		t.Fatalf("unexpected initial profile state: %+v", initial)
	}

	// Add a signal and PUT custom content.
	_ = env.store.AddUserSignal(ctx, &model.UserSignal{Kind: "edit", ChatID: 1, CharacterID: 1, MessageID: 1, Before: "a", After: "b"})
	custom := "## 用户自述\n保持克制\n"
	code, raw := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/user-profile", map[string]string{
		"content": custom,
	})
	if code != http.StatusNoContent {
		t.Fatalf("PUT /api/user-profile status=%d body=%s", code, raw)
	}

	updated := get()
	if updated.Content != custom || updated.Unprocessed != 1 {
		t.Fatalf("after PUT: got %+v", updated)
	}

	// DELETE clears content and resets signals to unprocessed.
	code, raw = doJSON(t, env.client, http.MethodDelete, env.ts.URL+"/api/user-profile", nil)
	if code != http.StatusNoContent {
		t.Fatalf("DELETE /api/user-profile status=%d body=%s", code, raw)
	}

	cleared := get()
	if cleared.Content != userprofile.Template || cleared.Unprocessed != 1 {
		t.Fatalf("after DELETE: got %+v", cleared)
	}
}

func TestPutEmptyUserProfileResetsSignals(t *testing.T) {
	ctx := context.Background()
	env := setupTestServer(t, "")

	type profileResp struct {
		Content     string `json:"content"`
		Unprocessed int64  `json:"unprocessed"`
	}
	get := func() profileResp {
		t.Helper()
		code, raw := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/user-profile", nil)
		if code != http.StatusOK {
			t.Fatalf("GET /api/user-profile status=%d body=%s", code, raw)
		}
		var out profileResp
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal profile: %v (%s)", err, raw)
		}
		return out
	}

	sigs := []*model.UserSignal{
		{Kind: "user_message", ChatID: 1, CharacterID: 1, MessageID: 1},
		{Kind: "edit", ChatID: 1, CharacterID: 1, MessageID: 2, Before: "a", After: "b"},
		{Kind: "swipe_choice", ChatID: 1, CharacterID: 1, MessageID: 3},
	}
	for _, sig := range sigs {
		if err := env.store.AddUserSignal(ctx, sig); err != nil {
			t.Fatalf("AddUserSignal: %v", err)
		}
	}
	markTwo := func() {
		t.Helper()
		if err := env.store.MarkSignalsProcessed(ctx, []uint64{sigs[0].ID, sigs[1].ID}); err != nil {
			t.Fatalf("MarkSignalsProcessed: %v", err)
		}
	}

	// Non-empty custom content must NOT reset signals.
	markTwo()
	code, raw := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/user-profile", map[string]string{
		"content": "## 偏好\n慢热",
	})
	if code != http.StatusNoContent {
		t.Fatalf("PUT custom status=%d body=%s", code, raw)
	}
	if got := get(); got.Unprocessed != 1 {
		t.Fatalf("after PUT custom: unprocessed=%d, want 1", got.Unprocessed)
	}

	// Empty content resets signals.
	code, raw = doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/user-profile", map[string]string{
		"content": "",
	})
	if code != http.StatusNoContent {
		t.Fatalf("PUT empty status=%d body=%s", code, raw)
	}
	if got := get(); got.Unprocessed != 3 {
		t.Fatalf("after PUT empty: unprocessed=%d, want 3", got.Unprocessed)
	}

	// Template content also resets signals.
	markTwo()
	code, raw = doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/user-profile", map[string]string{
		"content": userprofile.Template,
	})
	if code != http.StatusNoContent {
		t.Fatalf("PUT template status=%d body=%s", code, raw)
	}
	if got := get(); got.Unprocessed != 3 {
		t.Fatalf("after PUT template: unprocessed=%d, want 3", got.Unprocessed)
	}
}

func TestUserProfileScopeAPI(t *testing.T) {
	ctx := context.Background()
	env := setupTestServer(t, "")

	ch := &model.Character{Name: "Alice"}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	c1 := &model.Chat{CharacterID: ch.ID, Title: "Chat A"}
	c2 := &model.Chat{CharacterID: ch.ID, Title: "Chat B"}
	_ = env.store.CreateChat(ctx, c1)
	_ = env.store.CreateChat(ctx, c2)

	type scopeChat struct {
		ID        uint64 `json:"id"`
		Title     string `json:"title"`
		Mode      string `json:"mode"`
		Effective bool   `json:"effective"`
	}
	type scopeCard struct {
		ID      uint64      `json:"id"`
		Name    string      `json:"name"`
		Enabled bool        `json:"enabled"`
		Chats   []scopeChat `json:"chats"`
	}

	getScope := func() []scopeCard {
		t.Helper()
		code, raw := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/user-profile/scope", nil)
		if code != http.StatusOK {
			t.Fatalf("GET /api/user-profile/scope status=%d body=%s", code, raw)
		}
		var out []scopeCard
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal scope: %v (%s)", err, raw)
		}
		return out
	}

	// Enable card and turn Chat B off.
	code, raw := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/user-profile/scope", map[string]any{
		"cards": []map[string]any{{"id": ch.ID, "enabled": true}},
		"chats": []map[string]any{{"id": c2.ID, "mode": "off"}},
	})
	if code != http.StatusNoContent {
		t.Fatalf("PUT scope status=%d body=%s", code, raw)
	}

	// Master off -> all effective false.
	cardsOff := getScope()
	if len(cardsOff) != 1 || len(cardsOff[0].Chats) != 2 {
		t.Fatalf("unexpected scope: %+v", cardsOff)
	}
	if cardsOff[0].Chats[0].Effective || cardsOff[0].Chats[1].Effective {
		t.Fatalf("expected all effective=false when master off, got %+v", cardsOff[0].Chats)
	}

	// Turn master on via PUT /api/settings.
	code, raw = doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", map[string]any{
		"user_profile_enabled": true,
	})
	if code != http.StatusOK {
		t.Fatalf("PUT settings enable status=%d body=%s", code, raw)
	}

	cardsOn := getScope()
	if !cardsOn[0].Enabled {
		t.Fatalf("expected card enabled=true, got %+v", cardsOn[0])
	}
	if !cardsOn[0].Chats[0].Effective || cardsOn[0].Chats[1].Effective {
		t.Fatalf("expected effective=[true, false], got %+v", cardsOn[0].Chats)
	}

	// Bad chat mode returns 400.
	code, raw = doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/user-profile/scope", map[string]any{
		"chats": []map[string]any{{"id": c1.ID, "mode": "bad"}},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("PUT bad mode status=%d want 400: %s", code, raw)
	}
}

func TestUserProfileRunNoSignals(t *testing.T) {
	env := setupTestServer(t, "")

	code, raw := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/user-profile/run", nil)
	if code != http.StatusConflict {
		t.Fatalf("POST /api/user-profile/run status=%d, want 409: %s", code, raw)
	}
	var errResp struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &errResp); err != nil {
		t.Fatalf("unmarshal error: %v (%s)", err, raw)
	}
	if errResp.Code != "no_signals" {
		t.Fatalf("code = %q, want no_signals", errResp.Code)
	}
}

func TestSettingsUserProfileBatchRange(t *testing.T) {
	env := setupTestServer(t, "")

	code, raw := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", map[string]any{
		"user_profile_batch": 4,
	})
	if code != http.StatusBadRequest {
		t.Fatalf("PUT batch=4 status=%d, want 400: %s", code, raw)
	}

	code, raw = doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", map[string]any{
		"user_profile_batch":   50,
		"user_profile_enabled": true,
	})
	if code != http.StatusOK {
		t.Fatalf("PUT valid user_profile settings status=%d: %s", code, raw)
	}
	var resp struct {
		UserProfileEnabled bool `json:"user_profile_enabled"`
		UserProfileBatch   int  `json:"user_profile_batch"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal settings: %v (%s)", err, raw)
	}
	if !resp.UserProfileEnabled || resp.UserProfileBatch != 50 {
		t.Fatalf("unexpected settings response: %+v", resp)
	}
}
