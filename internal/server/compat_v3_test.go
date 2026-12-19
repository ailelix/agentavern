package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
)

func doJSONWithHeaders(t *testing.T, client *http.Client, method, url string, body any, headers map[string]string) (int, []byte, http.Header) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("do %s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp.StatusCode, out, resp.Header
}

func TestScopedVariablesAPIAllScopesAndOptimisticLock(t *testing.T) {
	env := setupTestServer(t, "")
	charID, chatID, _ := seedCompatCharacterAndChat(t, env)

	cases := []struct {
		name  string
		query string
	}{
		{"global", "scope=global"},
		{"character", "scope=character&owner=" + strconv.FormatUint(charID, 10)},
		{"chat", "scope=chat&owner=" + strconv.FormatUint(chatID, 10)},
		{"preset", "scope=preset&owner=99"},
		{"extension", "scope=extension&key=my.ext"},
		{"script", "scope=script&owner=" + strconv.FormatUint(chatID, 10) + "&key=script-1"},
	}

	for _, tc := range cases {
		u := env.ts.URL + "/api/variables?" + tc.query
		code, body, hdr := doJSONWithHeaders(t, env.client, http.MethodGet, u, nil, nil)
		if code != http.StatusOK || string(body) != "{}" || hdr.Get("X-Variable-Revision") != "0" {
			t.Fatalf("%s GET initial: code=%d body=%s rev=%q", tc.name, code, body, hdr.Get("X-Variable-Revision"))
		}

		// PUT with matching expected_revision=0 -> rev=1.
		code, body, hdr = doJSONWithHeaders(t, env.client, http.MethodPut, u+"&expected_revision=0", map[string]any{"k": tc.name}, nil)
		if code != http.StatusOK || hdr.Get("X-Variable-Revision") != "1" {
			t.Fatalf("%s PUT rev=0: code=%d body=%s rev=%q", tc.name, code, body, hdr.Get("X-Variable-Revision"))
		}

		// Stale expected_revision=0 -> 409 Conflict with current revision header "1".
		code, body, hdr = doJSONWithHeaders(t, env.client, http.MethodPut, u+"&expected_revision=0", map[string]any{"k": "stale"}, nil)
		if code != http.StatusConflict || hdr.Get("X-Variable-Revision") != "1" {
			t.Fatalf("%s PUT stale expected_revision: code=%d body=%s rev=%q", tc.name, code, body, hdr.Get("X-Variable-Revision"))
		}

		// Matching If-Match header -> rev=2.
		code, body, hdr = doJSONWithHeaders(t, env.client, http.MethodPut, u, map[string]any{"k": "updated"}, map[string]string{"If-Match": `"1"`})
		if code != http.StatusOK || hdr.Get("X-Variable-Revision") != "2" {
			t.Fatalf("%s PUT If-Match=1: code=%d body=%s rev=%q", tc.name, code, body, hdr.Get("X-Variable-Revision"))
		}

		// GET returns updated body and rev=2.
		code, body, hdr = doJSONWithHeaders(t, env.client, http.MethodGet, u, nil, nil)
		if code != http.StatusOK || hdr.Get("X-Variable-Revision") != "2" || string(body) != `{"k":"updated"}` {
			t.Fatalf("%s GET updated: code=%d body=%s rev=%q", tc.name, code, body, hdr.Get("X-Variable-Revision"))
		}
	}

	// Validation errors.
	badQueries := []string{
		"scope=unknown",
		"scope=preset",
		"scope=extension",
		"scope=script",
	}
	for _, q := range badQueries {
		code, body := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/variables?"+q, nil)
		if code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d body=%s", q, code, body)
		}
	}
}

func TestMessageCompatVarsAPI(t *testing.T) {
	env := setupTestServer(t, "")
	_, chatID, msgIDs := seedCompatCharacterAndChat(t, env)

	url := env.ts.URL + "/api/messages/" + strconv.FormatUint(msgIDs[0], 10) + "/compat-vars"
	code, body := doJSON(t, env.client, http.MethodGet, url, nil)
	if code != http.StatusOK || string(body) != "{}" {
		t.Fatalf("GET initial compat-vars: code=%d body=%s", code, body)
	}

	code, body = doJSON(t, env.client, http.MethodPut, url, map[string]any{"foo": "bar", "n": 3})
	if code != http.StatusOK || string(body) != `{"foo":"bar","n":3}` {
		t.Fatalf("PUT compat-vars: code=%d body=%s", code, body)
	}

	code, body = doJSON(t, env.client, http.MethodGet, url, nil)
	if code != http.StatusOK || string(body) != `{"foo":"bar","n":3}` {
		t.Fatalf("GET updated compat-vars: code=%d body=%s", code, body)
	}

	// Appending message with compat_vars preserves them cleanly.
	code, body = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/chats/"+strconv.FormatUint(chatID, 10)+"/messages", map[string]any{
		"role":        "user",
		"content":     "Hi",
		"compat_vars": map[string]any{"msg_meta": true},
	})
	if code != http.StatusCreated {
		t.Fatalf("POST message with compat_vars: code=%d body=%s", code, body)
	}
	var created struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(body, &created)
	code, body = doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/messages/"+strconv.FormatUint(created.ID, 10)+"/compat-vars", nil)
	if code != http.StatusOK || string(body) != `{"msg_meta":true}` {
		t.Fatalf("GET appended compat-vars: code=%d body=%s", code, body)
	}

	// Missing message returns 404.
	code, _ = doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/messages/999999/compat-vars", nil)
	if code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing message, got %d", code)
	}
}

func TestGetChatIncludeSwipes(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()
	_, chatID, msgIDs := seedCompatCharacterAndChat(t, env)

	// Add a swipe sibling for msg2 (same ParentID = msg1.ID) with its own snapshot & compat_vars.
	snap := &model.StateSnapshot{ChatID: chatID, MessageID: msgIDs[1], Data: `{"hp":[50,"HP"]}`}
	if err := env.store.SaveSnapshot(ctx, snap); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	sib := &model.Message{
		ChatID:          chatID,
		ParentID:        &msgIDs[0],
		Role:            "assistant",
		Content:         "Alternate swipe",
		Status:          "committed",
		CompatVars:      `{"swipe_v":2}`,
		StateSnapshotID: &snap.ID,
	}
	if err := env.store.AppendMessage(ctx, sib); err != nil {
		t.Fatalf("AppendMessage swipe: %v", err)
	}
	if err := env.store.PutMessageCompatVars(ctx, msgIDs[1], json.RawMessage(`{"swipe_v":1}`)); err != nil {
		t.Fatalf("PutMessageCompatVars msg2: %v", err)
	}

	// Default GET /api/chats/:id must NOT include "swipes" field.
	code, body := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/chats/"+strconv.FormatUint(chatID, 10), nil)
	if code != http.StatusOK {
		t.Fatalf("GET chat default: code=%d body=%s", code, body)
	}
	if bytes.Contains(body, []byte(`"swipes"`)) {
		t.Fatalf("default chat response must omit swipes: %s", body)
	}

	// GET /api/chats/:id?include_swipes=1 includes swipes in sibling ID order.
	code, body = doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/chats/"+strconv.FormatUint(chatID, 10)+"?include_swipes=1", nil)
	if code != http.StatusOK {
		t.Fatalf("GET chat include_swipes=1: code=%d body=%s", code, body)
	}
	var detail struct {
		Messages []struct {
			ID    uint64 `json:"id"`
			Swipe struct {
				Siblings []uint64 `json:"siblings"`
			} `json:"swipe"`
			Swipes []struct {
				ID         uint64          `json:"id"`
				Content    string          `json:"content"`
				CompatVars json.RawMessage `json:"compat_vars"`
				StateData  json.RawMessage `json:"state_data"`
			} `json:"swipes"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatalf("unmarshal include_swipes detail: %v", err)
	}
	if len(detail.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(detail.Messages))
	}
	floor1 := detail.Messages[1]
	if len(floor1.Swipes) != 2 || len(floor1.Swipe.Siblings) != 2 {
		t.Fatalf("expected 2 swipes on floor 1, got %+v", floor1)
	}
	if floor1.Swipes[0].ID != floor1.Swipe.Siblings[0] || floor1.Swipes[1].ID != floor1.Swipe.Siblings[1] {
		t.Fatalf("swipes order mismatch: %+v", floor1)
	}
	if string(floor1.Swipes[0].CompatVars) != `{"swipe_v":1}` || string(floor1.Swipes[0].StateData) != `{"hp":[100,"HP"]}` {
		t.Fatalf("unexpected swipe 0: %+v", floor1.Swipes[0])
	}
	if floor1.Swipes[1].Content != "Alternate swipe" || string(floor1.Swipes[1].CompatVars) != `{"swipe_v":2}` || string(floor1.Swipes[1].StateData) != `{"hp":[50,"HP"]}` {
		t.Fatalf("unexpected swipe 1: %+v", floor1.Swipes[1])
	}
}

func TestLoreEntrySTConfigCRUD(t *testing.T) {
	env := setupTestServer(t, "")

	code, body := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/lorebooks", map[string]any{"name": "ST Book"})
	if code != http.StatusCreated {
		t.Fatalf("POST lorebook: code=%d body=%s", code, body)
	}
	var lb struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(body, &lb)

	createURL := env.ts.URL + "/api/lorebooks/" + strconv.FormatUint(lb.ID, 10) + "/entries"
	code, body = doJSON(t, env.client, http.MethodPost, createURL, map[string]any{
		"source_uid": 42,
		"title":      "Dragon",
		"content":    "Breath of fire",
		"position":   4,
		"zone":       "tail",
		"st_config": map[string]any{
			"depth":                 3,
			"role":                  1,
			"selective_logic":       2,
			"probability":           85,
			"delay_until_recursion": 2,
			"extra":                 map[string]any{"tag": "v3"},
		},
	})
	if code != http.StatusCreated {
		t.Fatalf("POST lore entry: code=%d body=%s", code, body)
	}
	var created struct {
		ID        uint64              `json:"id"`
		SourceUID int                 `json:"source_uid"`
		Position  int                 `json:"position"`
		STConfig  *model.LoreSTConfig `json:"st_config"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("unmarshal created lore entry: %v", err)
	}
	if created.SourceUID != 42 || created.Position != 4 || created.STConfig == nil ||
		created.STConfig.Depth == nil || *created.STConfig.Depth != 3 ||
		created.STConfig.DelayUntilRecursion == nil || *created.STConfig.DelayUntilRecursion != 2 ||
		created.STConfig.Extra["tag"] != "v3" {
		t.Fatalf("unexpected created lore entry: %+v", created)
	}

	patchURL := env.ts.URL + "/api/lore-entries/" + strconv.FormatUint(created.ID, 10)
	code, body = doJSON(t, env.client, http.MethodPatch, patchURL, map[string]any{
		"source_uid": 77,
		"position":   2,
		"st_config": map[string]any{
			"depth":  5,
			"sticky": 4,
		},
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH lore entry: code=%d body=%s", code, body)
	}
	var patched struct {
		SourceUID int                 `json:"source_uid"`
		Position  int                 `json:"position"`
		STConfig  *model.LoreSTConfig `json:"st_config"`
	}
	_ = json.Unmarshal(body, &patched)
	if patched.SourceUID != 77 || patched.Position != 2 || patched.STConfig == nil ||
		patched.STConfig.Depth == nil || *patched.STConfig.Depth != 5 ||
		patched.STConfig.Sticky == nil || *patched.STConfig.Sticky != 4 {
		t.Fatalf("unexpected patched lore entry: %+v", patched)
	}

	// Explicit null clears st_config.
	code, body = doJSON(t, env.client, http.MethodPatch, patchURL, map[string]any{"st_config": nil})
	if code != http.StatusOK {
		t.Fatalf("PATCH clear st_config: code=%d body=%s", code, body)
	}
	if bytes.Contains(body, []byte(`"st_config"`)) {
		t.Fatalf("expected st_config omitted after clearing to null: %s", body)
	}
}
