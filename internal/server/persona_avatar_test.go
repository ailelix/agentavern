package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func putPersonaAvatar(t *testing.T, env *testEnv, personaID uint64, filename string, data []byte) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatalf("write multipart file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}

	req, err := http.NewRequest(http.MethodPut, fmt.Sprintf("%s/api/personas/%d/avatar", env.ts.URL, personaID), &buf)
	if err != nil {
		t.Fatalf("new avatar request: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("PUT /api/personas/%d/avatar: %v", personaID, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read avatar response: %v", err)
	}
	return resp.StatusCode, body
}

func TestPersonaAvatar(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	code, raw := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/personas", map[string]any{
		"name": "Alice",
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /api/personas status = %d: %s", code, raw)
	}
	var created struct {
		ID uint64 `json:"id"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.ID == 0 {
		t.Fatalf("decode created persona: %v (%s)", err, raw)
	}

	pngData := testWallpaperPNG(t)
	code, raw = putPersonaAvatar(t, env, created.ID, "alice.png", pngData)
	if code != http.StatusOK {
		t.Fatalf("PUT /api/personas/%d/avatar status = %d: %s", created.ID, code, raw)
	}
	var uploadResp struct {
		Avatar     string `json:"avatar"`
		AvatarPath string `json:"avatar_path"`
	}
	if err := json.Unmarshal(raw, &uploadResp); err != nil {
		t.Fatalf("decode upload resp: %v", err)
	}
	if !strings.HasPrefix(uploadResp.Avatar, "/api/assets/avatars/") {
		t.Fatalf("unexpected avatar url: %q", uploadResp.Avatar)
	}
	if !strings.HasPrefix(uploadResp.AvatarPath, "avatars/") {
		t.Fatalf("unexpected avatar_path: %q", uploadResp.AvatarPath)
	}

	code, raw = doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/personas", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/personas status = %d: %s", code, raw)
	}
	var personas []struct {
		ID     uint64 `json:"id"`
		Avatar string `json:"avatar"`
	}
	if err := json.Unmarshal(raw, &personas); err != nil {
		t.Fatalf("decode personas: %v", err)
	}
	var foundAvatar string
	for _, p := range personas {
		if p.ID == created.ID {
			foundAvatar = p.Avatar
		}
	}
	if foundAvatar != uploadResp.Avatar {
		t.Fatalf("persona list avatar = %q, want %q", foundAvatar, uploadResp.Avatar)
	}

	assetResp, err := env.client.Get(env.ts.URL + uploadResp.Avatar)
	if err != nil {
		t.Fatalf("GET %s: %v", uploadResp.Avatar, err)
	}
	assetResp.Body.Close()
	if assetResp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d", uploadResp.Avatar, assetResp.StatusCode)
	}

	ch := &model.Character{Name: "Guide", FirstMes: "Hi."}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	code, raw = doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/characters/%d/chats", env.ts.URL, ch.ID), map[string]any{
		"persona_id": created.ID,
	})
	if code != http.StatusCreated {
		t.Fatalf("create chat with persona status = %d: %s", code, raw)
	}
	var chatCreated struct {
		ID uint64 `json:"id"`
	}
	if err := json.Unmarshal(raw, &chatCreated); err != nil || chatCreated.ID == 0 {
		t.Fatalf("decode chat: %v (%s)", err, raw)
	}

	code, raw = doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d", env.ts.URL, chatCreated.ID), nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/chats/%d status = %d: %s", chatCreated.ID, code, raw)
	}
	var chatDetail struct {
		PersonaAvatar string `json:"persona_avatar"`
	}
	if err := json.Unmarshal(raw, &chatDetail); err != nil {
		t.Fatalf("decode chat detail: %v", err)
	}
	if chatDetail.PersonaAvatar != uploadResp.Avatar {
		t.Fatalf("chat persona_avatar = %q, want %q", chatDetail.PersonaAvatar, uploadResp.Avatar)
	}

	t.Run("chat without persona", func(t *testing.T) {
		code, raw := doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/characters/%d/chats", env.ts.URL, ch.ID), map[string]any{})
		if code != http.StatusCreated {
			t.Fatalf("create chat without persona status = %d: %s", code, raw)
		}
		var detail struct {
			ID            uint64  `json:"id"`
			PersonaID     *uint64 `json:"persona_id"`
			PersonaAvatar string  `json:"persona_avatar"`
		}
		if err := json.Unmarshal(raw, &detail); err != nil {
			t.Fatalf("decode chat without persona: %v", err)
		}
		if detail.PersonaID != nil {
			t.Fatalf("expected nil persona_id, got %v", *detail.PersonaID)
		}
		if detail.PersonaAvatar != "" {
			t.Fatalf("expected empty persona_avatar, got %q", detail.PersonaAvatar)
		}
	})

	t.Run("rejects non-image", func(t *testing.T) {
		code, raw := putPersonaAvatar(t, env, created.ID, "x.txt", []byte("not an image"))
		if code != http.StatusBadRequest {
			t.Fatalf("non-image upload status = %d, want 400: %s", code, raw)
		}
		code, raw = doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/personas", nil)
		if code != http.StatusOK {
			t.Fatalf("GET /api/personas status = %d: %s", code, raw)
		}
		var ps []struct {
			ID     uint64 `json:"id"`
			Avatar string `json:"avatar"`
		}
		if err := json.Unmarshal(raw, &ps); err != nil {
			t.Fatalf("decode personas: %v", err)
		}
		for _, p := range ps {
			if p.ID == created.ID && p.Avatar != uploadResp.Avatar {
				t.Fatalf("avatar changed after rejected upload: got %q, want %q", p.Avatar, uploadResp.Avatar)
			}
		}
	})

	t.Run("unknown persona 404", func(t *testing.T) {
		code, raw := putPersonaAvatar(t, env, 999999, "alice.png", pngData)
		if code != http.StatusNotFound {
			t.Fatalf("unknown persona status = %d, want 404: %s", code, raw)
		}
	})
}
