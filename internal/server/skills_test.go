package server_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/assets"
	"github.com/ailelix/AgenTavern/internal/chat"
	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/server"
	"github.com/ailelix/AgenTavern/internal/skill"
	"github.com/ailelix/AgenTavern/internal/store"
)

func setupTestServerWith(t *testing.T, customize func(*server.Deps)) *testEnv {
	t.Helper()
	tmp := t.TempDir()
	dsn := filepath.Join(tmp, "test.db")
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
		t.Fatalf("migrate: %v", err)
	}

	assetStore, err := assets.New(filepath.Join(tmp, "assets"))
	if err != nil {
		t.Fatalf("assets.New: %v", err)
	}
	discardLog := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := store.New(db)
	imp := importer.New(st, assetStore, discardLog)
	chatSvc := chat.New(st, discardLog)

	deps := server.Deps{
		DB:       db,
		Store:    st,
		Importer: imp,
		Chat:     chatSvc,
		Jobs:     chatSvc.Jobs(),
		Assets:   assetStore,
		Log:      discardLog,
	}
	if customize != nil {
		customize(&deps)
	}
	srv := server.New(deps)
	ts := httptest.NewServer(srv.Handler(false))
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	return &testEnv{
		server: srv,
		store:  st,
		chat:   chatSvc,
		jobs:   chatSvc.Jobs(),
		assets: assetStore,
		db:     db,
		ts:     ts,
		client: client,
	}
}

func makeZipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func postMultipartSkill(t *testing.T, env *testEnv, urlPath, filename string, data []byte, paths []string) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatalf("write file: %v", err)
	}
	for _, p := range paths {
		if err := mw.WriteField("paths", p); err != nil {
			t.Fatalf("WriteField paths: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("mw.Close: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, env.ts.URL+urlPath, &buf)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	return resp
}

func postJSON(t *testing.T, env *testEnv, method, urlPath string, body any) *http.Response {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req, err := http.NewRequest(method, env.ts.URL+urlPath, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	return resp
}

func TestSkillInstallMarkdownUpload(t *testing.T) {
	env := setupTestServerWith(t, nil)

	md := "---\nname: humanizer-zh\ndescription: 去AI味\n---\n\n正文内容"
	resp := postMultipartSkill(t, env, "/api/skills", "SKILL.md", []byte(md), nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, b)
	}
	var created struct {
		Skills []struct {
			ID          uint64 `json:"id"`
			Name        string `json:"name"`
			Description string `json:"description"`
			Bytes       int    `json:"bytes"`
			Tokens      int    `json:"tokens"`
		} `json:"skills"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(created.Skills) != 1 || created.Skills[0].Name != "humanizer-zh" || created.Skills[0].Bytes <= 0 || created.Skills[0].Tokens <= 0 {
		t.Fatalf("unexpected created: %+v", created)
	}

	// GET /:id includes content
	getResp, err := env.client.Get(fmt.Sprintf("%s/api/skills/%d", env.ts.URL, created.Skills[0].ID))
	if err != nil {
		t.Fatalf("GET /:id: %v", err)
	}
	defer getResp.Body.Close()
	var detail map[string]any
	if err := json.NewDecoder(getResp.Body).Decode(&detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail["content"] != "正文内容" {
		t.Fatalf("expected content in detail, got %+v", detail)
	}

	// GET /api/skills omits content
	listResp, err := env.client.Get(env.ts.URL + "/api/skills")
	if err != nil {
		t.Fatalf("GET list: %v", err)
	}
	defer listResp.Body.Close()
	var list []map[string]any
	if err := json.NewDecoder(listResp.Body).Decode(&list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 skill, got %d", len(list))
	}
	if _, hasContent := list[0]["content"]; hasContent {
		t.Fatalf("list item must omit content, got %+v", list[0])
	}
	if b, _ := list[0]["bytes"].(float64); int(b) != len("正文内容") {
		t.Fatalf("expected bytes=%d, got %v", len("正文内容"), list[0]["bytes"])
	}
}

func TestSkillInstallZipCandidatesThenPaths(t *testing.T) {
	env := setupTestServerWith(t, nil)

	zipData := makeZipBytes(t, map[string]string{
		"repo-main/a/SKILL.md": "---\nname: a\ndescription: da\n---\nbody-a",
		"repo-main/b/SKILL.md": "---\nname: b\ndescription: db\n---\nbody-b",
	})

	resp := postMultipartSkill(t, env, "/api/skills", "skills.zip", zipData, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200 candidates, got %d: %s", resp.StatusCode, b)
	}
	var candRes struct {
		Candidates []struct {
			Path string `json:"path"`
			Name string `json:"name"`
		} `json:"candidates"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&candRes); err != nil {
		t.Fatalf("decode candidates: %v", err)
	}
	if len(candRes.Candidates) != 2 {
		t.Fatalf("expected 2 candidates, got %+v", candRes.Candidates)
	}

	existing, err := env.store.ListSkills(context.Background())
	if err != nil || len(existing) != 0 {
		t.Fatalf("expected 0 skills stored before selection, got %d err=%v", len(existing), err)
	}

	secondPath := candRes.Candidates[1].Path
	resp2 := postMultipartSkill(t, env, "/api/skills", "skills.zip", zipData, []string{secondPath})
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp2.Body)
		t.Fatalf("expected 201 after selection, got %d: %s", resp2.StatusCode, b)
	}
	var created struct {
		Skills []struct {
			Name string `json:"name"`
		} `json:"skills"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&created); err != nil {
		t.Fatalf("decode created: %v", err)
	}
	if len(created.Skills) != 1 || created.Skills[0].Name != "b" {
		t.Fatalf("expected only skill b installed, got %+v", created.Skills)
	}
}

func TestSkillInstallConflictAndReplace(t *testing.T) {
	env := setupTestServerWith(t, nil)

	resp1 := postJSON(t, env, http.MethodPost, "/api/skills", map[string]any{
		"name":    "a",
		"content": "v1",
	})
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusCreated {
		t.Fatalf("initial install status=%d", resp1.StatusCode)
	}
	var first struct {
		Skills []struct {
			ID uint64 `json:"id"`
		} `json:"skills"`
	}
	_ = json.NewDecoder(resp1.Body).Decode(&first)

	resp2 := postJSON(t, env, http.MethodPost, "/api/skills", map[string]any{
		"name":    "a",
		"content": "v2",
	})
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409, got %d", resp2.StatusCode)
	}
	var errRes server.ErrorResponse
	_ = json.NewDecoder(resp2.Body).Decode(&errRes)
	if errRes.Code != server.CodeSkillExists {
		t.Fatalf("expected code=%q, got %q", server.CodeSkillExists, errRes.Code)
	}

	resp3 := postJSON(t, env, http.MethodPost, "/api/skills?replace=true", map[string]any{
		"name":    "a",
		"content": "v2",
	})
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 on replace, got %d", resp3.StatusCode)
	}
	var replaced struct {
		Skills []struct {
			ID uint64 `json:"id"`
		} `json:"skills"`
	}
	_ = json.NewDecoder(resp3.Body).Decode(&replaced)
	if replaced.Skills[0].ID != first.Skills[0].ID {
		t.Fatalf("expected same ID %d, got %d", first.Skills[0].ID, replaced.Skills[0].ID)
	}
}

func TestSkillInstallFromURLAndRefresh(t *testing.T) {
	var version atomic.Int32
	version.Store(1)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/s.md" {
			_, _ = fmt.Fprintf(w, "---\nname: remote-skill\n---\nv%d", version.Load())
			return
		}
		http.NotFound(w, r)
	}))
	defer remote.Close()

	env := setupTestServerWith(t, func(d *server.Deps) {
		d.SkillHTTPClient = remote.Client()
	})

	srcURL := remote.URL + "/s.md"
	resp := postJSON(t, env, http.MethodPost, "/api/skills", map[string]any{"url": srcURL})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, b)
	}
	var created struct {
		Skills []struct {
			ID        uint64 `json:"id"`
			SourceURL string `json:"source_url"`
		} `json:"skills"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	if len(created.Skills) != 1 || created.Skills[0].SourceURL != srcURL {
		t.Fatalf("unexpected created: %+v", created)
	}
	id := created.Skills[0].ID

	version.Store(2)
	refReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/skills/%d/refresh", env.ts.URL, id), nil)
	refResp, err := env.client.Do(refReq)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	defer refResp.Body.Close()
	if refResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(refResp.Body)
		t.Fatalf("expected 200 on refresh, got %d: %s", refResp.StatusCode, b)
	}
	var refreshed struct {
		ID uint64 `json:"id"`
	}
	_ = json.NewDecoder(refResp.Body).Decode(&refreshed)
	if refreshed.ID != id {
		t.Fatalf("expected same ID %d, got %d", id, refreshed.ID)
	}

	sk, err := env.store.GetSkill(context.Background(), id)
	if err != nil {
		t.Fatalf("GetSkill: %v", err)
	}
	if string(sk.Content) != "v2" {
		t.Fatalf("expected updated content v2, got %q", sk.Content)
	}
}

func TestSkillInstallBadURL(t *testing.T) {
	env := setupTestServerWith(t, nil)

	resp := postJSON(t, env, http.MethodPost, "/api/skills", map[string]any{
		"url": "https://example.com/page",
	})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
	var errRes server.ErrorResponse
	_ = json.NewDecoder(resp.Body).Decode(&errRes)
	if errRes.Error != skill.ErrUnsupportedURL.Error() {
		t.Fatalf("expected error %q, got %q", skill.ErrUnsupportedURL.Error(), errRes.Error)
	}
}

func TestChatSkillsBinding(t *testing.T) {
	env := setupTestServerWith(t, nil)
	ctx := context.Background()

	ch := &model.Character{Name: "C"}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chatObj := &model.Chat{CharacterID: ch.ID, Title: "Chat"}
	if err := env.store.CreateChat(ctx, chatObj); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	saved, err := env.store.SaveSkills(ctx, []model.Skill{{Name: "a", Content: "body-a"}}, false)
	if err != nil {
		t.Fatalf("SaveSkills: %v", err)
	}

	putResp := postJSON(t, env, http.MethodPut, fmt.Sprintf("/api/chats/%d/skills", chatObj.ID), map[string]any{
		"ids": []uint64{saved[0].ID},
	})
	defer putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(putResp.Body)
		t.Fatalf("expected 200, got %d: %s", putResp.StatusCode, b)
	}
	var bound []map[string]any
	_ = json.NewDecoder(putResp.Body).Decode(&bound)
	if len(bound) != 1 {
		t.Fatalf("expected 1 bound skill, got %+v", bound)
	}

	delReq, _ := http.NewRequest(http.MethodDelete, fmt.Sprintf("%s/api/skills/%d", env.ts.URL, saved[0].ID), nil)
	delResp, err := env.client.Do(delReq)
	if err != nil {
		t.Fatalf("DELETE skill: %v", err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on delete, got %d", delResp.StatusCode)
	}

	getResp, err := env.client.Get(fmt.Sprintf("%s/api/chats/%d/skills", env.ts.URL, chatObj.ID))
	if err != nil {
		t.Fatalf("GET chat skills: %v", err)
	}
	defer getResp.Body.Close()
	var after []map[string]any
	_ = json.NewDecoder(getResp.Body).Decode(&after)
	if len(after) != 0 {
		t.Fatalf("expected empty chat skills after delete, got %+v", after)
	}
}
