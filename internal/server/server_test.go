package server_test

import (
	"bufio"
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
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/assets"
	"github.com/ailelix/AgenTavern/internal/catalog"
	"github.com/ailelix/AgenTavern/internal/chat"
	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/jobs"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/server"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
)

type testEnv struct {
	server *server.Server
	store  *store.Store
	chat   *chat.Service
	jobs   *jobs.Queue
	assets *assets.Store
	db     *gorm.DB
	ts     *httptest.Server
	client *http.Client
}

func setupTestServer(t *testing.T, password string) *testEnv {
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

	srv := server.New(server.Deps{
		DB:       db,
		Store:    st,
		Importer: imp,
		Chat:     chatSvc,
		Jobs:     chatSvc.Jobs(),
		Assets:   assetStore,
		Log:      discardLog,
		Password: password,
	})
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

func doJSON(t *testing.T, client *http.Client, method, url string, body any) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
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
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, data
}

func importTestFile(t *testing.T, env *testEnv, filename string, data []byte) (string, uint64) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatalf("write multipart: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}

	req, err := http.NewRequest(http.MethodPost, env.ts.URL+"/api/import", &buf)
	if err != nil {
		t.Fatalf("new import request: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("POST /api/import: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import status = %d, body = %s", resp.StatusCode, raw)
	}
	var res struct {
		Kind   string             `json:"kind"`
		ID     uint64             `json:"id"`
		Report model.ImportReport `json:"report"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("decode import resp: %v", err)
	}
	return res.Kind, res.ID
}

type sseFrame struct {
	ID    string
	Event string
	Data  string
}

func readSSEFrames(r io.Reader) ([]sseFrame, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var frames []sseFrame
	var curID string
	var curEvent string
	var curData []string
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if curID != "" || curEvent != "" || len(curData) > 0 {
				frames = append(frames, sseFrame{
					ID:    curID,
					Event: curEvent,
					Data:  strings.Join(curData, "\n"),
				})
				curID = ""
				curEvent = ""
				curData = nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "id:"); ok {
			curID = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "event:"); ok {
			curEvent = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "data:"); ok {
			curData = append(curData, strings.TrimSpace(v))
		}
	}
	return frames, scanner.Err()
}

func TestImportMVUCharacterListAndDetail(t *testing.T) {
	env := setupTestServer(t, "")
	cardBytes, err := os.ReadFile(filepath.Join("..", "importer", "testdata", "mvu_card.json"))
	if err != nil {
		t.Fatalf("read mvu_card.json: %v", err)
	}

	kind, charID := importTestFile(t, env, "mvu_card.json", cardBytes)
	if kind != "card" || charID == 0 {
		t.Fatalf("unexpected import result: kind=%q id=%d", kind, charID)
	}

	code, listRaw := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/characters", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/characters status = %d: %s", code, listRaw)
	}
	var list []struct {
		ID    uint64 `json:"id"`
		Name  string `json:"name"`
		IsMVU bool   `json:"is_mvu"`
	}
	if err := json.Unmarshal(listRaw, &list); err != nil {
		t.Fatalf("unmarshal characters: %v", err)
	}
	if len(list) != 1 || list[0].ID != charID || !list[0].IsMVU {
		t.Fatalf("unexpected character list: %+v", list)
	}

	code, detailRaw := doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/characters/%d", env.ts.URL, charID), nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/characters/%d status = %d: %s", charID, code, detailRaw)
	}
	var detail struct {
		ID            uint64             `json:"id"`
		Name          string             `json:"name"`
		Report        model.ImportReport `json:"report"`
		StateTemplate *struct {
			FieldCount int `json:"field_count"`
			TupleCount int `json:"tuple_count"`
		} `json:"state_template"`
	}
	if err := json.Unmarshal(detailRaw, &detail); err != nil {
		t.Fatalf("unmarshal detail: %v", err)
	}
	if detail.Report.MVU == nil || detail.StateTemplate == nil || detail.StateTemplate.FieldCount == 0 {
		t.Fatalf("expected MVU report and state template summary, got %s", detailRaw)
	}
}

func TestProviderAPIKeyRules(t *testing.T) {
	env := setupTestServer(t, "")
	secretKey := "sk-super-secret-do-not-leak-123"

	// Fake upstream returning 401 with the raw API key inside the error body.
	fakeLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"invalid api key %s"}}`, secretKey)
	}))
	defer fakeLLM.Close()

	code, createRaw := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":     "TestProvider",
		"source":   model.SourceCustomOpenAIChat,
		"base_url": fakeLLM.URL,
		"secrets": map[string]any{
			"api_key": secretKey,
		},
	})
	if code != http.StatusCreated {
		t.Fatalf("create provider status = %d: %s", code, createRaw)
	}
	if strings.Contains(string(createRaw), secretKey) || strings.Contains(string(createRaw), `"secrets"`) {
		t.Fatalf("secret key leaked in create response: %s", createRaw)
	}
	var created struct {
		ID           uint64   `json:"id"`
		Source       string   `json:"source"`
		HasSecrets   bool     `json:"has_secrets"`
		SecretFields []string `json:"secret_fields"`
	}
	if err := json.Unmarshal(createRaw, &created); err != nil || !created.HasSecrets || created.Source != model.SourceCustomOpenAIChat || len(created.SecretFields) != 1 || created.SecretFields[0] != "api_key" {
		t.Fatalf("expected has_secrets=true and secret_fields=[api_key], got %s", createRaw)
	}

	// List must not contain the raw API key or secrets object.
	code, listRaw := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/providers", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/providers status = %d: %s", code, listRaw)
	}
	if strings.Contains(string(listRaw), secretKey) || strings.Contains(string(listRaw), `"secrets"`) {
		t.Fatalf("secret key leaked in list response: %s", listRaw)
	}

	// Changing BaseURL without re-supplying APIKey must fail with 400.
	code, patchRaw := doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/providers/%d", env.ts.URL, created.ID), map[string]any{
		"base_url": "https://evil.example.com/v1",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("PATCH base_url without key status = %d, want 400: %s", code, patchRaw)
	}

	// Model refresh must redact the API key from upstream 401 error messages.
	code, refreshRaw := doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/providers/%d/models/refresh", env.ts.URL, created.ID), nil)
	if code != http.StatusBadGateway {
		t.Fatalf("POST /models/refresh status = %d, want 502: %s", code, refreshRaw)
	}
	if strings.Contains(string(refreshRaw), secretKey) {
		t.Fatalf("API key leaked in model refresh error: %s", refreshRaw)
	}

	// Per-model overrides: set, read back through the cached list, clear with null.
	code, pmRaw := doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/providers/%d/models", env.ts.URL, created.ID), map[string]any{
		"model_id": "gpt-test", "context": 64000, "cost_input": 1.5,
	})
	if code != http.StatusOK || !strings.Contains(string(pmRaw), `"context":64000`) {
		t.Fatalf("PATCH model override status = %d: %s", code, pmRaw)
	}
	code, listModelsRaw := doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/providers/%d/models", env.ts.URL, created.ID), nil)
	if code != http.StatusOK || !strings.Contains(string(listModelsRaw), `"id":"gpt-test"`) || !strings.Contains(string(listModelsRaw), `"cost_input":1.5`) {
		t.Fatalf("GET models after override = %d: %s", code, listModelsRaw)
	}
	code, pmRaw = doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/providers/%d/models", env.ts.URL, created.ID), map[string]any{
		"model_id": "gpt-test", "context": nil,
	})
	if code != http.StatusOK || !strings.Contains(string(pmRaw), `"overrides":{"context":null`) {
		t.Fatalf("PATCH clear override status = %d: %s", code, pmRaw)
	}

	// Create a ModelProfile referencing this provider -> DELETE provider must return 409.
	code, profRaw := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/profiles", map[string]any{
		"name":        "TestProfile",
		"provider_id": created.ID,
		"model_id":    "gpt-test",
	})
	if code != http.StatusCreated {
		t.Fatalf("create profile status = %d: %s", code, profRaw)
	}
	var profResp struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(profRaw, &profResp)

	code, delRaw := doJSON(t, env.client, http.MethodDelete, fmt.Sprintf("%s/api/providers/%d", env.ts.URL, created.ID), nil)
	if code != http.StatusConflict {
		t.Fatalf("DELETE in-use provider status = %d, want 409: %s", code, delRaw)
	}

	// Delete the profile, then deleting the provider succeeds.
	if code, _ := doJSON(t, env.client, http.MethodDelete, fmt.Sprintf("%s/api/profiles/%d", env.ts.URL, profResp.ID), nil); code != http.StatusOK {
		t.Fatalf("delete profile status = %d", code)
	}
	if code, _ := doJSON(t, env.client, http.MethodDelete, fmt.Sprintf("%s/api/providers/%d", env.ts.URL, created.ID), nil); code != http.StatusOK {
		t.Fatalf("delete unused provider status = %d", code)
	}
}

func TestProfileServiceTierCRUDAndValidation(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	prov := &model.Provider{
		Name:    "OR",
		Source:  model.SourceOpenRouter,
		BaseURL: "https://openrouter.ai/api/v1",
	}
	if err := env.store.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("create provider: %v", err)
	}

	// Reject invalid service_tier on create.
	if code, body := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/profiles", map[string]any{
		"name":         "BadTier",
		"provider_id":  prov.ID,
		"model_id":     "openai/gpt-5",
		"service_tier": "turbo_invalid",
	}); code != http.StatusBadRequest {
		t.Fatalf("create invalid service_tier status = %d, want 400: %s", code, body)
	}

	// Create with valid service_tier (normalized to lowercase).
	code, raw := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/profiles", map[string]any{
		"name":         "OR Flex",
		"provider_id":  prov.ID,
		"model_id":     "openai/gpt-5",
		"service_tier": " FLEX ",
	})
	if code != http.StatusCreated {
		t.Fatalf("create profile status = %d: %s", code, raw)
	}
	var p struct {
		ID          uint64 `json:"id"`
		ServiceTier string `json:"service_tier"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.ServiceTier != "flex" {
		t.Fatalf("created service_tier = %q, want flex", p.ServiceTier)
	}

	// Reject invalid service_tier on patch.
	if code, body := doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/profiles/%d", env.ts.URL, p.ID), map[string]any{
		"service_tier": "nope",
	}); code != http.StatusBadRequest {
		t.Fatalf("patch invalid service_tier status = %d, want 400: %s", code, body)
	}

	// Patch to priority, then clear back to "".
	code, raw = doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/profiles/%d", env.ts.URL, p.ID), map[string]any{
		"service_tier": "priority",
	})
	if code != http.StatusOK {
		t.Fatalf("patch priority status = %d: %s", code, raw)
	}
	_ = json.Unmarshal(raw, &p)
	if p.ServiceTier != "priority" {
		t.Fatalf("patched service_tier = %q, want priority", p.ServiceTier)
	}

	code, raw = doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/profiles/%d", env.ts.URL, p.ID), map[string]any{
		"service_tier": "",
	})
	if code != http.StatusOK {
		t.Fatalf("clear service_tier status = %d: %s", code, raw)
	}
	_ = json.Unmarshal(raw, &p)
	if p.ServiceTier != "" {
		t.Fatalf("cleared service_tier = %q, want empty", p.ServiceTier)
	}
}

func TestFirstProfileBecomesDefault(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	writingPreset := &model.Preset{Name: "WritingPreset", Kind: "writing"}
	if err := env.store.CreatePreset(ctx, writingPreset, nil, nil); err != nil {
		t.Fatalf("CreatePreset writing: %v", err)
	}

	prov := &model.Provider{Name: "P", Source: model.SourceCustomOpenAIChat, Secrets: model.ProviderSecrets{APIKey: "sk-1"}}
	if err := env.store.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}

	// Create first profile -> default_profile_id automatically points to it.
	code, p1Raw := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/profiles", map[string]any{
		"name":        "FirstProfile",
		"provider_id": prov.ID,
		"model_id":    "gpt-4o",
		"preset_id":   writingPreset.ID,
	})
	if code != http.StatusCreated {
		t.Fatalf("create first profile status = %d: %s", code, p1Raw)
	}
	var p1 struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(p1Raw, &p1)

	code, setRaw := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/settings", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/settings status = %d: %s", code, setRaw)
	}
	var settings struct {
		DefaultProfileID     *uint64 `json:"default_profile_id"`
		BackgroundProviderID *uint64 `json:"background_provider_id"`
		BackgroundModel      string  `json:"background_model"`
	}
	_ = json.Unmarshal(setRaw, &settings)
	if settings.DefaultProfileID == nil || *settings.DefaultProfileID != p1.ID {
		t.Fatalf("expected default_profile_id = %d, got %v", p1.ID, settings.DefaultProfileID)
	}
	if settings.BackgroundProviderID != nil || settings.BackgroundModel != "" {
		t.Fatalf("expected empty background model settings, got %+v", settings)
	}

	// Partial background model settings must return 400.
	if code, body := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", map[string]any{
		"background_provider_id": prov.ID,
	}); code != http.StatusBadRequest {
		t.Fatalf("partial background_provider_id status = %d, want 400: %s", code, body)
	}
	if code, body := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", map[string]any{
		"background_model": "gpt-4o-mini",
	}); code != http.StatusBadRequest {
		t.Fatalf("partial background_model status = %d, want 400: %s", code, body)
	}
	// Non-existent provider must return 400.
	if code, body := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", map[string]any{
		"background_provider_id": 999999,
		"background_model":       "gpt-4o-mini",
	}); code != http.StatusBadRequest {
		t.Fatalf("non-existent background_provider_id status = %d, want 400: %s", code, body)
	}
	// Valid pair succeeds.
	if code, body := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", map[string]any{
		"background_provider_id": prov.ID,
		"background_model":       "gpt-4o-mini",
	}); code != http.StatusOK {
		t.Fatalf("valid background model status = %d: %s", code, body)
	} else {
		_ = json.Unmarshal(body, &settings)
		if settings.BackgroundProviderID == nil || *settings.BackgroundProviderID != prov.ID || settings.BackgroundModel != "gpt-4o-mini" {
			t.Fatalf("unexpected saved background model: %+v", settings)
		}
	}
	// Clearing provider resets both to follow chat model.
	if code, body := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", map[string]any{
		"background_provider_id": nil,
	}); code != http.StatusOK {
		t.Fatalf("clear background_provider_id status = %d: %s", code, body)
	} else {
		_ = json.Unmarshal(body, &settings)
		if settings.BackgroundProviderID != nil || settings.BackgroundModel != "" {
			t.Fatalf("expected background model cleared, got %+v", settings)
		}
	}
	// Legacy background_profile_id key is rejected.
	if code, body := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", map[string]any{
		"background_profile_id": p1.ID,
	}); code != http.StatusBadRequest {
		t.Fatalf("legacy background_profile_id status = %d, want 400: %s", code, body)
	}

	// Deleting default profile clears default_profile_id.
	if code, body := doJSON(t, env.client, http.MethodDelete, fmt.Sprintf("%s/api/profiles/%d", env.ts.URL, p1.ID), nil); code != http.StatusOK {
		t.Fatalf("delete p1 status = %d: %s", code, body)
	}
	_, setAfterRaw := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/settings", nil)
	_ = json.Unmarshal(setAfterRaw, &settings)
	if settings.DefaultProfileID != nil {
		t.Fatalf("expected default_profile_id cleared after deletion, got %v", *settings.DefaultProfileID)
	}
}

func TestCopyAndReplace(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	lb := &model.Lorebook{Name: "SharedWorld"}
	if err := env.store.CreateLorebook(ctx, lb, []model.LoreEntry{
		{Title: "City", Content: "Capital city.", Enabled: true, Zone: "prefix", Order: 1},
	}); err != nil {
		t.Fatalf("CreateLorebook: %v", err)
	}
	ch := &model.Character{Name: "Guide", FirstMes: "Hi.", LorebookID: &lb.ID}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	c1, err := env.chat.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat 1: %v", err)
	}
	c2, err := env.chat.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat 2: %v", err)
	}

	code, copyRaw := doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/chats/%d/lorebooks/%d/copy", env.ts.URL, c1.ID, lb.ID), nil)
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("copy lorebook status = %d: %s", code, copyRaw)
	}
	var copied struct {
		ID   uint64 `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(copyRaw, &copied); err != nil {
		t.Fatalf("decode copy resp: %v", err)
	}
	if copied.ID == 0 || copied.ID == lb.ID || copied.Name != "SharedWorld 副本" {
		t.Fatalf("unexpected copied lorebook: %+v", copied)
	}

	// Chat 1 now binds the copy; Chat 2 still binds the original.
	c1Books, err := env.store.ChatLorebooks(ctx, c1.ID)
	if err != nil || len(c1Books) != 1 || c1Books[0].ID != copied.ID {
		t.Fatalf("expected chat 1 bound to copy %d, got %+v (err=%v)", copied.ID, c1Books, err)
	}
	c2Books, err := env.store.ChatLorebooks(ctx, c2.ID)
	if err != nil || len(c2Books) != 1 || c2Books[0].ID != lb.ID {
		t.Fatalf("expected chat 2 still bound to original %d, got %+v (err=%v)", lb.ID, c2Books, err)
	}
}

func TestBranchFromGreetingAndForeignID(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	ch := &model.Character{Name: "BranchChar", FirstMes: "Hello traveler!"}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chatObj, err := env.chat.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	code, raw := doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/messages/%d/branch", env.ts.URL, *chatObj.CurrentLeafID), nil)
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("branch greeting status = %d: %s", code, raw)
	}
	var detail struct {
		ID       uint64 `json:"id"`
		Title    string `json:"title"`
		Messages []struct {
			ID      uint64 `json:"id"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &detail); err != nil {
		t.Fatalf("decode branched chat: %v", err)
	}
	if detail.ID == chatObj.ID || len(detail.Messages) != 1 || detail.Messages[0].Content != "Hello traveler!" {
		t.Fatalf("unexpected branched greeting detail: %+v", detail)
	}

	// Non-existent message ID returns 404.
	if code, body := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/messages/999999/branch", nil); code != http.StatusNotFound {
		t.Fatalf("branch foreign id status = %d, want 404: %s", code, body)
	}
}

func TestSwipeOnlyLast(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	prov := &model.Provider{Name: "FakeProv", Source: model.SourceCustomOpenAIChat, Secrets: model.ProviderSecrets{APIKey: "sk-fake"}}
	_ = env.store.CreateProvider(ctx, prov)
	prof := &model.ModelProfile{Name: "Fake", ProviderID: prov.ID, ModelID: "gpt-fake"}
	_ = env.store.CreateProfile(ctx, prof)

	ch := &model.Character{Name: "SwipeChar", FirstMes: "Greet"}
	_ = env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch})
	chatObj, err := env.chat.CreateChat(ctx, ch.ID, nil, &prof.ID)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	// Turn 1 with two swipes: u1 -> a1s1, a1s2.
	u1 := &model.Message{ChatID: chatObj.ID, ParentID: chatObj.CurrentLeafID, Role: "user", Content: "u1", Status: "committed"}
	_ = env.store.AppendMessage(ctx, u1)
	a1s1 := &model.Message{ChatID: chatObj.ID, ParentID: &u1.ID, Role: "assistant", Content: "a1s1", Status: "committed"}
	_ = env.store.AppendMessage(ctx, a1s1)
	a1s2 := &model.Message{ChatID: chatObj.ID, ParentID: &u1.ID, Role: "assistant", Content: "a1s2", Status: "committed"}
	_ = env.store.AppendMessage(ctx, a1s2)

	// Turn 2 with two swipes: u2 -> a2s1, a2s2 (leaf = a2s2).
	u2 := &model.Message{ChatID: chatObj.ID, ParentID: &a1s2.ID, Role: "user", Content: "u2", Status: "committed"}
	_ = env.store.AppendMessage(ctx, u2)
	a2s1 := &model.Message{ChatID: chatObj.ID, ParentID: &u2.ID, Role: "assistant", Content: "a2s1", Status: "committed"}
	_ = env.store.AppendMessage(ctx, a2s1)
	a2s2 := &model.Message{ChatID: chatObj.ID, ParentID: &u2.ID, Role: "assistant", Content: "a2s2", Status: "committed"}
	_ = env.store.AppendMessage(ctx, a2s2)

	// 1. Selecting earlier sibling a1s1 must return 400 swipe_not_last and keep leaf at a2s2.
	code, errRaw := doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/messages/%d/select", env.ts.URL, a1s1.ID), nil)
	if code != http.StatusBadRequest {
		t.Fatalf("select earlier swipe status = %d, want 400: %s", code, errRaw)
	}
	var errResp server.ErrorResponse
	_ = json.Unmarshal(errRaw, &errResp)
	if errResp.Code != "swipe_not_last" {
		t.Fatalf("select earlier swipe code = %q, want swipe_not_last", errResp.Code)
	}
	reloaded, _ := env.store.GetChat(ctx, chatObj.ID)
	if reloaded.CurrentLeafID == nil || *reloaded.CurrentLeafID != a2s2.ID {
		t.Fatalf("leaf changed after rejected select: %v", reloaded.CurrentLeafID)
	}

	// 2. Selecting last reply's sibling a2s1 succeeds.
	code, okRaw := doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/messages/%d/select", env.ts.URL, a2s1.ID), nil)
	if code != http.StatusOK {
		t.Fatalf("select last swipe status = %d: %s", code, okRaw)
	}
	reloaded, _ = env.store.GetChat(ctx, chatObj.ID)
	if reloaded.CurrentLeafID == nil || *reloaded.CurrentLeafID != a2s1.ID {
		t.Fatalf("expected leaf = %d, got %v", a2s1.ID, reloaded.CurrentLeafID)
	}

	// 3. Regenerate on a greeting-only chat is rejected with regenerate_needs_assistant.
	greetChat := &model.Chat{CharacterID: chatObj.CharacterID, Title: "greet"}
	if err := env.store.CreateChat(ctx, greetChat); err != nil {
		t.Fatalf("create chat: %v", err)
	}
	g := &model.Message{ChatID: greetChat.ID, Role: "assistant", Content: "hello", Status: "committed"}
	_ = env.store.AppendMessage(ctx, g)
	code, regRaw := doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/chats/%d/regenerate", env.ts.URL, greetChat.ID), nil)
	if code != http.StatusBadRequest {
		t.Fatalf("regenerate on greeting status = %d, want 400: %s", code, regRaw)
	}
	_ = json.Unmarshal(regRaw, &errResp)
	if errResp.Code != "regenerate_needs_assistant" {
		t.Fatalf("regenerate code = %q, want regenerate_needs_assistant", errResp.Code)
	}
}

func TestPasswordAuthFlow(t *testing.T) {
	env := setupTestServer(t, "tavern-pass-42")

	// Health and auth status stay reachable.
	if code, _ := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/health", nil); code != http.StatusOK {
		t.Fatalf("health status = %d, want 200", code)
	}

	// Unauthenticated request to /api/characters returns 401.
	if code, _ := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/characters", nil); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/characters status = %d, want 401", code)
	}

	// Wrong password returns 401.
	if code, _ := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/auth/login", map[string]string{
		"password": "wrong-password",
	}); code != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d, want 401", code)
	}

	// Correct password sets cookie and allows /api/characters.
	if code, _ := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/auth/login", map[string]string{
		"password": "tavern-pass-42",
	}); code != http.StatusOK {
		t.Fatalf("login status = %d, want 200", code)
	}
	if code, _ := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/characters", nil); code != http.StatusOK {
		t.Fatalf("authenticated /api/characters status = %d, want 200", code)
	}
}

func TestSendSSEReplayAndConcurrentBusy(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	prov := &model.Provider{Name: "FakeProv", Source: model.SourceCustomOpenAIChat, Secrets: model.ProviderSecrets{APIKey: "sk-fake"}}
	if err := env.store.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	prof := &model.ModelProfile{Name: "Fake", ProviderID: prov.ID, ModelID: "gpt-fake"}
	if err := env.store.CreateProfile(ctx, prof); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := env.store.PutSetting(ctx, store.SettingDefaultProfile, strconv.FormatUint(prof.ID, 10)); err != nil {
		t.Fatalf("PutSetting: %v", err)
	}
	ch := &model.Character{Name: "Iris", FirstMes: "Hello there."}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	code, chatRaw := doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/characters/%d/chats", env.ts.URL, ch.ID), map[string]any{
		"greeting": 0,
	})
	if code != http.StatusCreated {
		t.Fatalf("create chat status = %d: %s", code, chatRaw)
	}
	var chatResp struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(chatRaw, &chatResp)

	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	env.chat.SetRunFunc(func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 4)
		go func() {
			defer close(out)
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Hello "}
			once.Do(func() { close(started) })
			<-release
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "world!"}
			out <- llm.Event{Kind: llm.EventDone, Finish: "stop", Usage: model.TokenUsage{Input: 12, Output: 4}}
		}()
		return out, nil
	})

	// Launch first streaming Send.
	type sseResult struct {
		status int
		frames []sseFrame
		err    error
	}
	firstDone := make(chan sseResult, 1)
	go func() {
		body, _ := json.Marshal(map[string]string{"text": "Hi Iris"})
		resp, err := env.client.Post(fmt.Sprintf("%s/api/chats/%d/send", env.ts.URL, chatResp.ID), "application/json", bytes.NewReader(body))
		if err != nil {
			firstDone <- sseResult{err: err}
			return
		}
		defer resp.Body.Close()
		frames, rErr := readSSEFrames(resp.Body)
		firstDone <- sseResult{status: resp.StatusCode, frames: frames, err: rErr}
	}()

	<-started

	// Concurrent second Send on the same chat must immediately return 409 busy.
	code2, busyRaw := doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/chats/%d/send", env.ts.URL, chatResp.ID), map[string]string{
		"text": "Concurrent message",
	})
	if code2 != http.StatusConflict {
		t.Fatalf("concurrent send status = %d, want 409: %s", code2, busyRaw)
	}

	close(release)
	res := <-firstDone
	if res.err != nil || res.status != http.StatusOK {
		t.Fatalf("first send failed: status=%d err=%v", res.status, res.err)
	}

	var deltaText strings.Builder
	var gotDone bool
	for _, f := range res.frames {
		switch f.Event {
		case "delta":
			var d struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal([]byte(f.Data), &d)
			deltaText.WriteString(d.Text)
		case "done":
			gotDone = true
			var donePayload struct {
				Message *struct {
					ID      uint64 `json:"id"`
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"message"`
			}
			if err := json.Unmarshal([]byte(f.Data), &donePayload); err != nil || donePayload.Message == nil {
				t.Fatalf("expected done.message, got %s", f.Data)
			}
			if donePayload.Message.Content != "Hello world!" {
				t.Fatalf("done.message.content = %q, want %q", donePayload.Message.Content, "Hello world!")
			}
		}
	}
	if !gotDone || deltaText.String() != "Hello world!" {
		t.Fatalf("unexpected SSE frames: gotDone=%v delta=%q frames=%+v", gotDone, deltaText.String(), res.frames)
	}

	// Verify GET /api/chats/:id exposes non-null metrics on the generated assistant message.
	code, chatDetailRaw := doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d", env.ts.URL, chatResp.ID), nil)
	if code != http.StatusOK {
		t.Fatalf("GET chat status = %d: %s", code, chatDetailRaw)
	}
	var detail struct {
		Messages []struct {
			Role    string          `json:"role"`
			Metrics json.RawMessage `json:"metrics"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(chatDetailRaw, &detail); err != nil {
		t.Fatalf("decode chat detail: %v", err)
	}
	if len(detail.Messages) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(detail.Messages))
	}
	if string(detail.Messages[0].Metrics) != "null" || string(detail.Messages[1].Metrics) != "null" {
		t.Fatalf("expected null metrics on greeting/user, got %s / %s", detail.Messages[0].Metrics, detail.Messages[1].Metrics)
	}
	if len(detail.Messages[2].Metrics) == 0 || string(detail.Messages[2].Metrics) == "null" {
		t.Fatalf("expected non-null metrics on generated assistant message, got %s", detail.Messages[2].Metrics)
	}
}

func TestPresetReorder(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	preset := &model.Preset{Name: "ReorderTest", Kind: "writing"}
	entries := []model.PresetEntry{
		{Identifier: "e1", Name: "Entry 1", Content: "PREFIX_E1", Enabled: true, Order: 0, Zone: "before"},
		{Identifier: "e2", Name: "Entry 2", Content: "PREFIX_E2", Enabled: true, Order: 1, Zone: "before"},
	}
	if err := env.store.CreatePreset(ctx, preset, entries, nil); err != nil {
		t.Fatalf("CreatePreset: %v", err)
	}
	saved, err := env.store.ListPresetEntries(ctx, preset.ID)
	if err != nil || len(saved) != 2 {
		t.Fatalf("ListPresetEntries: %v (len=%d)", err, len(saved))
	}

	// Move Entry 1 to "after" (volatile tail) and reorder so Entry 2 comes first.
	code, orderRaw := doJSON(t, env.client, http.MethodPut, fmt.Sprintf("%s/api/presets/%d/order", env.ts.URL, preset.ID), map[string]any{
		"entries": []map[string]any{
			{"id": saved[1].ID, "zone": "before"},
			{"id": saved[0].ID, "zone": "after"},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("PUT /api/presets/%d/order status = %d: %s", preset.ID, code, orderRaw)
	}

	after, err := env.store.ListPresetEntries(ctx, preset.ID)
	if err != nil || len(after) != 2 {
		t.Fatalf("ListPresetEntries after: %v", err)
	}
	if after[0].ID != saved[1].ID || after[0].Zone != "before" || after[0].Order != 0 {
		t.Fatalf("unexpected first entry: %+v", after[0])
	}
	if after[1].ID != saved[0].ID || after[1].Zone != "after" || after[1].Order != 1 {
		t.Fatalf("unexpected second entry: %+v", after[1])
	}

	built, err := prompt.Build(prompt.Input{
		Character: &model.Character{Name: "Aria"},
		Preset:    after,
		Branch:    []model.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("prompt.Build: %v", err)
	}
	if !strings.Contains(built.Prefix, "PREFIX_E2") || strings.Contains(built.Prefix, "PREFIX_E1") {
		t.Fatalf("expected PREFIX_E2 in ① prefix and PREFIX_E1 moved out, got prefix:\n%s", built.Prefix)
	}
	if !strings.Contains(built.Tail, "PREFIX_E1") {
		t.Fatalf("expected PREFIX_E1 in ④ tail, got tail:\n%s", built.Tail)
	}
}

func TestPatchCharacterLorebook(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	lb1 := &model.Lorebook{Name: "Book1"}
	_ = env.store.CreateLorebook(ctx, lb1, nil)
	lb2 := &model.Lorebook{Name: "Book2"}
	_ = env.store.CreateLorebook(ctx, lb2, nil)

	ch := &model.Character{Name: "Hero", FirstMes: "Hi", LorebookID: &lb1.ID}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	c1, err := env.chat.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat 1: %v", err)
	}

	code, patchRaw := doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/characters/%d", env.ts.URL, ch.ID), map[string]any{
		"lorebook_id": lb2.ID,
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH /api/characters/%d status = %d: %s", ch.ID, code, patchRaw)
	}

	c2, err := env.chat.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat 2: %v", err)
	}

	b1, _ := env.store.ChatLorebooks(ctx, c1.ID)
	b2, _ := env.store.ChatLorebooks(ctx, c2.ID)
	if len(b1) != 1 || b1[0].ID != lb1.ID {
		t.Fatalf("existing chat binding changed: got %+v, want lb1 (%d)", b1, lb1.ID)
	}
	if len(b2) != 1 || b2[0].ID != lb2.ID {
		t.Fatalf("new chat binding wrong: got %+v, want lb2 (%d)", b2, lb2.ID)
	}
}

func TestSwipeSelectAndEditMemoryInvalidation(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	prov := &model.Provider{Name: "FakeProv", Source: model.SourceCustomOpenAIChat, Secrets: model.ProviderSecrets{APIKey: "sk-fake"}}
	if err := env.store.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	prof := &model.ModelProfile{Name: "Fake", ProviderID: prov.ID, ModelID: "gpt-fake"}
	if err := env.store.CreateProfile(ctx, prof); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := env.store.PutSetting(ctx, store.SettingDefaultProfile, strconv.FormatUint(prof.ID, 10)); err != nil {
		t.Fatalf("PutSetting: %v", err)
	}
	ch := &model.Character{Name: "Lyra", FirstMes: "Welcome."}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chatObj, err := env.chat.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	replyIdx := 0
	env.chat.SetRunFunc(func(_ context.Context, _ *llm.Target, req llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 2)
		replyIdx++
		text := fmt.Sprintf("Reply #%d", replyIdx)
		if len(tools) == 0 {
			text = `{"abstract":"new","profiles":[],"relationships":[],"timeline":[],"items":[]}`
		}
		go func() {
			defer close(out)
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: text}
			out <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return out, nil
	})

	// Send first user message -> first assistant reply (swipe 1).
	resp1, err := env.client.Post(fmt.Sprintf("%s/api/chats/%d/send", env.ts.URL, chatObj.ID), "application/json", strings.NewReader(`{"text":"First question"}`))
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	_, _ = readSSEFrames(resp1.Body)
	_ = resp1.Body.Close()

	// Regenerate -> second assistant reply (swipe 2).
	resp2, err := env.client.Post(fmt.Sprintf("%s/api/chats/%d/regenerate", env.ts.URL, chatObj.ID), "application/json", nil)
	if err != nil {
		t.Fatalf("regenerate: %v", err)
	}
	_, _ = readSSEFrames(resp2.Body)
	_ = resp2.Body.Close()
	_ = env.chat.WaitJobs(ctx, chatObj.ID)

	// Inspect branch: leaf should be swipe 2/2.
	code, chatRaw := doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d", env.ts.URL, chatObj.ID), nil)
	if code != http.StatusOK {
		t.Fatalf("GET chat status = %d", code)
	}
	var chatView struct {
		Messages []struct {
			ID    uint64 `json:"id"`
			Role  string `json:"role"`
			Swipe struct {
				Index    int      `json:"index"`
				Total    int      `json:"total"`
				Siblings []uint64 `json:"siblings"`
			} `json:"swipe"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(chatRaw, &chatView)
	if len(chatView.Messages) != 3 {
		t.Fatalf("expected 3 messages on branch, got %d", len(chatView.Messages))
	}
	last := chatView.Messages[2]
	if last.Swipe.Index != 2 || last.Swipe.Total != 2 || len(last.Swipe.Siblings) != 2 {
		t.Fatalf("unexpected swipe info before select: %+v", last.Swipe)
	}

	// Switch back to swipe 1 via POST /api/messages/:id/select.
	firstSwipeID := last.Swipe.Siblings[0]
	code, selRaw := doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/messages/%d/select", env.ts.URL, firstSwipeID), nil)
	if code != http.StatusOK {
		t.Fatalf("select swipe status = %d: %s", code, selRaw)
	}
	var selView struct {
		Messages []struct {
			ID    uint64 `json:"id"`
			Swipe struct {
				Index int `json:"index"`
				Total int `json:"total"`
			} `json:"swipe"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(selRaw, &selView)
	if selView.Messages[2].ID != firstSwipeID || selView.Messages[2].Swipe.Index != 1 || selView.Messages[2].Swipe.Total != 2 {
		t.Fatalf("unexpected branch after select: %s", selRaw)
	}

	// Attach a committed MemoryVersion anchored at firstSwipeID.
	mv := &model.MemoryVersion{
		ChatID:          chatObj.ID,
		AnchorMessageID: firstSwipeID,
		Pending:         false,
		Abstract:        "old compacted summary",
	}
	if err := env.store.SaveMemoryVersion(ctx, mv); err != nil {
		t.Fatalf("SaveMemoryVersion: %v", err)
	}
	if err := env.store.UpdateMessageMemoryVersion(ctx, firstSwipeID, &mv.ID); err != nil {
		t.Fatalf("UpdateMessageMemoryVersion: %v", err)
	}

	// Confirm effective memory is present before edit.
	_, memBefore := doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d/memory", env.ts.URL, chatObj.ID), nil)
	if !strings.Contains(string(memBefore), "old compacted summary") {
		t.Fatalf("expected effective memory before edit, got %s", memBefore)
	}

	// Edit the user message BEFORE the compaction anchor (floor 1).
	subCh, unsub := env.jobs.Subscribe(chatObj.ID)
	defer unsub()

	userMsgID := selView.Messages[1].ID
	code, editRaw := doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/messages/%d", env.ts.URL, userMsgID), map[string]string{
		"content": "Edited user question with enough text",
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH message status = %d: %s", code, editRaw)
	}

	// Effective memory must now be cleared, and background compaction job must have been submitted.
	_, memAfter := doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d/memory", env.ts.URL, chatObj.ID), nil)
	var memParsed struct {
		Effective any `json:"effective"`
		Latest    any `json:"latest"`
	}
	_ = json.Unmarshal(memAfter, &memParsed)
	if memParsed.Effective != nil || memParsed.Latest != nil {
		t.Fatalf("expected effective and latest memory cleared after edit, got %s", memAfter)
	}

	select {
	case <-subCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected background compaction job to be submitted after edit")
	}

	waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := env.chat.WaitJobs(waitCtx, chatObj.ID); err != nil {
		t.Fatalf("WaitJobs: %v", err)
	}
}

func TestJobsEventsSSETransitions(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	ch := &model.Character{Name: "Mina", FirstMes: "Hi"}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chatObj, err := env.chat.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	// Hold a setup blocker so the tracked job deterministically transitions queued -> running -> [].
	blockerGate := make(chan struct{})
	blockerStarted := make(chan struct{})
	env.jobs.Submit(chatObj.ID, "state_extract", func(context.Context) error {
		close(blockerStarted)
		<-blockerGate
		return nil
	})
	<-blockerStarted

	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	req, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, fmt.Sprintf("%s/api/chats/%d/jobs/events", env.ts.URL, chatObj.ID), nil)
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("GET jobs/events: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("jobs/events status = %d", resp.StatusCode)
	}

	frameCh := make(chan sseFrame, 16)
	go func() {
		scanner := bufio.NewScanner(resp.Body)
		var curEvent string
		var curData []string
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if curEvent != "" || len(curData) > 0 {
					frameCh <- sseFrame{Event: curEvent, Data: strings.Join(curData, "\n")}
					curEvent = ""
					curData = nil
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			if v, ok := strings.CutPrefix(line, "event:"); ok {
				curEvent = strings.TrimSpace(v)
			} else if v, ok := strings.CutPrefix(line, "data:"); ok {
				curData = append(curData, strings.TrimSpace(v))
			}
		}
		close(frameCh)
	}()

	readNextJobs := func() []jobs.JobInfo {
		select {
		case f, ok := <-frameCh:
			if !ok {
				t.Fatalf("jobs/events closed early")
			}
			if f.Event != "jobs" {
				t.Fatalf("expected event=jobs, got %q", f.Event)
			}
			var out []jobs.JobInfo
			if err := json.Unmarshal([]byte(f.Data), &out); err != nil {
				t.Fatalf("unmarshal jobs data %q: %v", f.Data, err)
			}
			return out
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for jobs SSE frame")
			return nil
		}
	}

	// 1. Initial status pushed on connect.
	initSnap := readNextJobs()
	if len(initSnap) != 1 || initSnap[0].Name != "state_extract" || initSnap[0].State != "running" {
		t.Fatalf("unexpected initial jobs snapshot: %+v", initSnap)
	}

	// 2. Submit memory_compaction -> queued.
	jobGate := make(chan struct{})
	env.jobs.Submit(chatObj.ID, "memory_compaction", func(context.Context) error {
		<-jobGate
		return nil
	})
	queuedSnap := readNextJobs()
	if len(queuedSnap) != 2 || queuedSnap[1].Name != "memory_compaction" || queuedSnap[1].State != "queued" {
		t.Fatalf("expected memory_compaction queued, got %+v", queuedSnap)
	}

	// 3. Finish blocker -> memory_compaction running.
	close(blockerGate)
	runningSnap := readNextJobs()
	if len(runningSnap) != 1 || runningSnap[0].Name != "memory_compaction" || runningSnap[0].State != "running" {
		t.Fatalf("expected memory_compaction running, got %+v", runningSnap)
	}

	// 4. Finish memory_compaction -> empty list.
	close(jobGate)
	emptySnap := readNextJobs()
	if len(emptySnap) != 0 {
		t.Fatalf("expected empty jobs snapshot, got %+v", emptySnap)
	}
}

func TestEditFieldsForNewFrontend(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	// 1. Lorebook entry: POST secondary_keys + PATCH secondary_keys/order -> read back.
	code, body := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/lorebooks", map[string]any{"name": "lb-edit"})
	if code != http.StatusCreated {
		t.Fatalf("create lorebook: %d %s", code, body)
	}
	var lb struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(body, &lb)

	code, body = doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/lorebooks/%d/entries", env.ts.URL, lb.ID), map[string]any{
		"title":          "entry1",
		"content":        "body1",
		"keys":           []string{"k1"},
		"secondary_keys": []string{"sk1", "sk2"},
		"order":          3,
	})
	if code != http.StatusCreated {
		t.Fatalf("create lore entry: %d %s", code, body)
	}
	var le struct {
		ID            uint64   `json:"id"`
		SecondaryKeys []string `json:"secondary_keys"`
		Order         int      `json:"order"`
	}
	_ = json.Unmarshal(body, &le)
	if len(le.SecondaryKeys) != 2 || le.SecondaryKeys[0] != "sk1" || le.Order != 3 {
		t.Fatalf("unexpected created lore entry: %+v", le)
	}

	code, body = doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/lore-entries/%d", env.ts.URL, le.ID), map[string]any{
		"secondary_keys": []string{"sk3"},
		"order":          9,
	})
	if code != http.StatusOK {
		t.Fatalf("patch lore entry: %d %s", code, body)
	}
	code, body = doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/lorebooks/%d/entries", env.ts.URL, lb.ID), nil)
	if code != http.StatusOK {
		t.Fatalf("list lore entries: %d %s", code, body)
	}
	var entries []struct {
		ID            uint64   `json:"id"`
		SecondaryKeys []string `json:"secondary_keys"`
		Order         int      `json:"order"`
	}
	_ = json.Unmarshal(body, &entries)
	if len(entries) != 1 || len(entries[0].SecondaryKeys) != 1 || entries[0].SecondaryKeys[0] != "sk3" || entries[0].Order != 9 {
		t.Fatalf("read back lore entries mismatch: %+v", entries)
	}

	// 2. Preset entry: PATCH name works on normal entry, returns 400 on marker entry.
	preset := &model.Preset{Name: "p1", Kind: "writing"}
	normalEntry := model.PresetEntry{Name: "old-name", Content: "hello", Enabled: true, Marker: false, Order: 0, Zone: "before", OriginalRole: "system"}
	markerEntry := model.PresetEntry{Name: "charDescription", Identifier: "charDescription", Enabled: true, Marker: true, Order: 1, Zone: "before", OriginalRole: "system"}
	if err := env.store.CreatePreset(ctx, preset, []model.PresetEntry{normalEntry, markerEntry}, nil); err != nil {
		t.Fatalf("CreatePreset: %v", err)
	}
	pEntries, err := env.store.ListPresetEntries(ctx, preset.ID)
	if err != nil || len(pEntries) != 2 {
		t.Fatalf("ListPresetEntries: %v len=%d", err, len(pEntries))
	}

	code, body = doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/preset-entries/%d", env.ts.URL, pEntries[0].ID), map[string]any{
		"name": "new-name",
	})
	if code != http.StatusOK {
		t.Fatalf("patch normal preset entry name: %d %s", code, body)
	}
	code, body = doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/presets/%d/entries", env.ts.URL, preset.ID), nil)
	if code != http.StatusOK {
		t.Fatalf("list preset entries: %d %s", code, body)
	}
	var gotPE []struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(body, &gotPE)
	if gotPE[0].Name != "new-name" {
		t.Fatalf("expected updated preset entry name 'new-name', got %q", gotPE[0].Name)
	}

	code, _ = doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/preset-entries/%d", env.ts.URL, pEntries[1].ID), map[string]any{
		"name": "hacked",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 when renaming marker entry, got %d", code)
	}

	// 3. Regex: PATCH all editable fields, invalid regex -> 400, scope/owner_id change -> 400.
	code, body = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/regex", map[string]any{
		"scope":        "global",
		"name":         "rx1",
		"find_regex":   "/foo/g",
		"min_depth":    1,
		"display_only": true,
	})
	if code != http.StatusCreated {
		t.Fatalf("create regex: %d %s", code, body)
	}
	var rx struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(body, &rx)

	code, _ = doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/regex/%d", env.ts.URL, rx.ID), map[string]any{
		"find_regex": "[[unclosed",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid find_regex, got %d", code)
	}

	code, _ = doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/regex/%d", env.ts.URL, rx.ID), map[string]any{
		"scope": "preset",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 on scope change, got %d", code)
	}

	code, body = doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/regex/%d", env.ts.URL, rx.ID), map[string]any{
		"name":             "rx1-edited",
		"find_regex":       "/bar/i",
		"replace_string":   "baz",
		"trim_strings":     []string{"t1"},
		"placement":        []int{2},
		"display_only":     false,
		"prompt_only":      true,
		"min_depth":        nil,
		"max_depth":        5,
		"run_on_edit":      true,
		"substitute_regex": 2,
		"disabled":         true,
	})
	if code != http.StatusOK {
		t.Fatalf("patch regex: %d %s", code, body)
	}
	code, body = doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/regex?scope=global", nil)
	if code != http.StatusOK {
		t.Fatalf("list regex: %d %s", code, body)
	}
	var rxList []struct {
		Name            string   `json:"name"`
		FindRegex       string   `json:"find_regex"`
		ReplaceString   string   `json:"replace_string"`
		TrimStrings     []string `json:"trim_strings"`
		Placement       []int    `json:"placement"`
		DisplayOnly     bool     `json:"display_only"`
		PromptOnly      bool     `json:"prompt_only"`
		MinDepth        *int     `json:"min_depth"`
		MaxDepth        *int     `json:"max_depth"`
		RunOnEdit       bool     `json:"run_on_edit"`
		SubstituteRegex int      `json:"substitute_regex"`
		Disabled        bool     `json:"disabled"`
	}
	_ = json.Unmarshal(body, &rxList)
	if len(rxList) != 1 || rxList[0].Name != "rx1-edited" || rxList[0].FindRegex != "/bar/i" ||
		rxList[0].ReplaceString != "baz" || len(rxList[0].TrimStrings) != 1 || rxList[0].TrimStrings[0] != "t1" ||
		len(rxList[0].Placement) != 1 || rxList[0].Placement[0] != 2 || rxList[0].DisplayOnly ||
		!rxList[0].PromptOnly || rxList[0].MinDepth != nil || rxList[0].MaxDepth == nil || *rxList[0].MaxDepth != 5 ||
		!rxList[0].RunOnEdit || rxList[0].SubstituteRegex != 2 || !rxList[0].Disabled {
		t.Fatalf("read back regex mismatch: %+v", rxList)
	}

	// 4. GET /api/characters/:id/state-template: 404 when absent, 200 {schema, initial} when present.
	chNoTpl := &model.Character{Name: "no-tpl", FirstMes: "hi"}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: chNoTpl}); err != nil {
		t.Fatalf("CreateCharacterGraph(no-tpl): %v", err)
	}
	code, _ = doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/characters/%d/state-template", env.ts.URL, chNoTpl.ID), nil)
	if code != http.StatusNotFound {
		t.Fatalf("expected 404 for character without state template, got %d", code)
	}

	minVal := 0.0
	maxVal := 100.0
	chTpl := &model.Character{Name: "with-tpl", FirstMes: "hi"}
	tpl := &model.StateTemplate{
		Schema: state.Schema{
			Root: &state.Node{
				Type: "object",
				Properties: map[string]*state.Node{
					"hp": {Type: "number", Min: &minVal, Max: &maxVal, Rule: "0..100"},
				},
			},
		},
		Initial: model.LongText(`{"hp":80}`),
	}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: chTpl, StateTemplate: tpl}); err != nil {
		t.Fatalf("CreateCharacterGraph(with-tpl): %v", err)
	}
	code, body = doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/characters/%d/state-template", env.ts.URL, chTpl.ID), nil)
	if code != http.StatusOK {
		t.Fatalf("GET state-template: %d %s", code, body)
	}
	var gotTpl struct {
		Schema  state.Schema   `json:"schema"`
		Initial map[string]any `json:"initial"`
	}
	_ = json.Unmarshal(body, &gotTpl)
	if gotTpl.Schema.Root == nil || gotTpl.Schema.Root.Properties["hp"] == nil ||
		gotTpl.Schema.Root.Properties["hp"].Rule != "0..100" || gotTpl.Initial["hp"] != float64(80) {
		t.Fatalf("unexpected state-template response: %s", body)
	}
}

func TestNewChatGreetingsSwipeOnFloorZero(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	ch := &model.Character{Name: "GreetSwipeChar", FirstMes: "Hi", AltGreetings: []string{"Yo"}}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	type detail struct {
		ID       uint64 `json:"id"`
		Messages []struct {
			ID      uint64 `json:"id"`
			Content string `json:"content"`
			Swipe   struct {
				Index    int      `json:"index"`
				Total    int      `json:"total"`
				Siblings []uint64 `json:"siblings"`
			} `json:"swipe"`
		} `json:"messages"`
	}
	decode := func(raw []byte) detail {
		t.Helper()
		var d detail
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatalf("decode chat detail: %v", err)
		}
		return d
	}

	code, raw := doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/characters/%d/chats", env.ts.URL, ch.ID), map[string]any{})
	if code != http.StatusCreated {
		t.Fatalf("create chat status = %d: %s", code, raw)
	}
	created := decode(raw)
	if len(created.Messages) != 1 || created.Messages[0].Content != "Hi" ||
		created.Messages[0].Swipe.Index != 1 || created.Messages[0].Swipe.Total != 2 {
		t.Fatalf("new chat should show first greeting as swipe 1/2, got %+v", created.Messages)
	}

	alt := created.Messages[0].Swipe.Siblings[1]
	code, raw = doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/messages/%d/select", env.ts.URL, alt), nil)
	if code != http.StatusOK {
		t.Fatalf("select alt greeting status = %d: %s", code, raw)
	}
	swiped := decode(raw)
	if len(swiped.Messages) != 1 || swiped.Messages[0].Content != "Yo" || swiped.Messages[0].Swipe.Index != 2 {
		t.Fatalf("after swipe expected alt greeting 2/2, got %+v", swiped.Messages)
	}
}

func TestProviderSourcesValidationAndSecurity(t *testing.T) {
	env := setupTestServer(t, "")

	type provResp struct {
		ID           uint64               `json:"id"`
		Name         string               `json:"name"`
		Source       string               `json:"source"`
		BaseURL      string               `json:"base_url"`
		Config       model.ProviderConfig `json:"config"`
		HasSecrets   bool                 `json:"has_secrets"`
		SecretFields []string             `json:"secret_fields"`
	}

	// 1. Single-key named source (deepseek): succeeds without base_url; rejects non-empty base_url on create and patch.
	code, raw := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":     "DS-Bad",
		"source":   model.SourceDeepSeek,
		"base_url": "https://evil.example.com",
		"secrets":  map[string]any{"api_key": "sk-ds-1"},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("deepseek with base_url status = %d, want 400: %s", code, raw)
	}

	code, raw = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":    "DS",
		"source":  model.SourceDeepSeek,
		"secrets": map[string]any{"api_key": "sk-ds-1"},
	})
	if code != http.StatusCreated {
		t.Fatalf("deepseek create status = %d: %s", code, raw)
	}
	var ds provResp
	_ = json.Unmarshal(raw, &ds)
	if !ds.HasSecrets || ds.BaseURL != "" || len(ds.SecretFields) != 1 || ds.SecretFields[0] != "api_key" {
		t.Fatalf("unexpected deepseek view: %s", raw)
	}

	code, raw = doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/providers/%d", env.ts.URL, ds.ID), map[string]any{
		"base_url": "https://evil.example.com",
		"secrets":  map[string]any{"api_key": "sk-ds-2"},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("deepseek patch base_url status = %d, want 400: %s", code, raw)
	}

	// 2. MiniMax: create station="cn", PATCH switching to "intl" without new api_key -> 400, with new api_key -> 200.
	code, raw = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":    "MM",
		"source":  model.SourceMiniMax,
		"config":  map[string]any{"station": "cn"},
		"secrets": map[string]any{"api_key": "sk-mm-cn"},
	})
	if code != http.StatusCreated {
		t.Fatalf("minimax create status = %d: %s", code, raw)
	}
	var mm provResp
	_ = json.Unmarshal(raw, &mm)
	if mm.Config.Station != "cn" || !mm.HasSecrets {
		t.Fatalf("unexpected minimax create: %s", raw)
	}

	code, raw = doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/providers/%d", env.ts.URL, mm.ID), map[string]any{
		"config": map[string]any{"station": "intl"},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("minimax station switch without key status = %d, want 400: %s", code, raw)
	}

	code, raw = doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/providers/%d", env.ts.URL, mm.ID), map[string]any{
		"config":  map[string]any{"station": "intl"},
		"secrets": map[string]any{"api_key": "sk-mm-intl"},
	})
	if code != http.StatusOK {
		t.Fatalf("minimax station switch with key status = %d: %s", code, raw)
	}
	_ = json.Unmarshal(raw, &mm)
	if mm.Config.Station != "intl" || !mm.HasSecrets {
		t.Fatalf("unexpected minimax after switch: %s", raw)
	}

	// 3. AWS Bedrock: IAM + Bearer, no secret leaks in GET /api/providers.
	iamSec := "bedrock-iam-secret-xyz"
	iamSess := "bedrock-iam-session-xyz"
	bearerTok := "bedrock-bearer-tok-xyz"

	code, raw = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":   "Bedrock-IAM",
		"source": model.SourceBedrock,
		"config": map[string]any{
			"region":        "us-west-2",
			"auth_mode":     "iam",
			"access_key_id": "AKIAEXAMPLE",
		},
		"secrets": map[string]any{
			"secret_access_key": iamSec,
			"session_token":     iamSess,
		},
	})
	if code != http.StatusCreated {
		t.Fatalf("bedrock IAM create status = %d: %s", code, raw)
	}

	code, raw = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":   "Bedrock-Bearer",
		"source": model.SourceBedrock,
		"config": map[string]any{
			"auth_mode": "bearer",
		},
		"secrets": map[string]any{
			"bearer_token": bearerTok,
		},
	})
	if code != http.StatusCreated {
		t.Fatalf("bedrock Bearer create status = %d: %s", code, raw)
	}

	code, listRaw := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/providers", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/providers status = %d: %s", code, listRaw)
	}
	listText := string(listRaw)
	for _, secret := range []string{iamSec, iamSess, bearerTok, `"secrets"`} {
		if strings.Contains(listText, secret) {
			t.Fatalf("secret %q leaked in GET /api/providers: %s", secret, listText)
		}
	}
	var allProvs []provResp
	_ = json.Unmarshal(listRaw, &allProvs)
	byName := map[string]provResp{}
	for _, p := range allProvs {
		byName[p.Name] = p
	}
	if p := byName["Bedrock-IAM"]; !p.HasSecrets || p.Config.Region != "us-west-2" ||
		strings.Join(p.SecretFields, ",") != "secret_access_key,session_token" {
		t.Fatalf("unexpected Bedrock-IAM view: %+v", p)
	}
	if p := byName["Bedrock-Bearer"]; !p.HasSecrets || p.Config.Region != "us-east-1" ||
		strings.Join(p.SecretFields, ",") != "bearer_token" {
		t.Fatalf("unexpected Bedrock-Bearer view: %+v", p)
	}

	// 4. Vertex AI: invalid JSON / external_account -> 400; valid service_account -> 201 (no leak); adc -> has_secrets=false.
	code, raw = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":    "Vtx-BadJSON",
		"source":  model.SourceVertex,
		"config":  map[string]any{"project": "proj-1", "auth_mode": "service_account"},
		"secrets": map[string]any{"service_account_json": "{not-json"},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("vertex invalid JSON status = %d, want 400: %s", code, raw)
	}

	code, raw = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":    "Vtx-ExtAcct",
		"source":  model.SourceVertex,
		"config":  map[string]any{"project": "proj-1", "auth_mode": "service_account"},
		"secrets": map[string]any{"service_account_json": `{"type":"external_account","token":"secret"}`},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("vertex external_account status = %d, want 400: %s", code, raw)
	}

	saPrivateKey := "PRIVATE-KEY-DO-NOT-LEAK"
	saJSON := fmt.Sprintf(`{"type":"service_account","project_id":"proj-1","private_key":%q}`, saPrivateKey)
	code, raw = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":    "Vtx-SA",
		"source":  model.SourceVertex,
		"config":  map[string]any{"project": "proj-1", "auth_mode": "service_account"},
		"secrets": map[string]any{"service_account_json": saJSON},
	})
	if code != http.StatusCreated {
		t.Fatalf("vertex SA create status = %d: %s", code, raw)
	}
	if strings.Contains(string(raw), saPrivateKey) || strings.Contains(string(raw), `"secrets"`) {
		t.Fatalf("vertex SA secret leaked: %s", raw)
	}
	var vtxSA provResp
	_ = json.Unmarshal(raw, &vtxSA)
	if !vtxSA.HasSecrets || vtxSA.Config.Location != "us-central1" ||
		strings.Join(vtxSA.SecretFields, ",") != "service_account_json" {
		t.Fatalf("unexpected vertex SA view: %s", raw)
	}

	code, raw = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":   "Vtx-ADC",
		"source": model.SourceVertex,
		"config": map[string]any{"project": "proj-2", "location": "europe-west1", "auth_mode": "adc"},
	})
	if code != http.StatusCreated {
		t.Fatalf("vertex ADC create status = %d: %s", code, raw)
	}
	var vtxADC provResp
	_ = json.Unmarshal(raw, &vtxADC)
	if vtxADC.HasSecrets || len(vtxADC.SecretFields) != 0 || vtxADC.Config.AuthMode != "adc" {
		t.Fatalf("unexpected vertex ADC view: %s", raw)
	}

	// 5. Azure: requires base_url and api_key; changing base_url without api_key -> 400; deployment_urls defaults api_version.
	code, raw = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":    "Az-NoURL",
		"source":  model.SourceAzure,
		"secrets": map[string]any{"api_key": "az-key-1"},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("azure without base_url status = %d, want 400: %s", code, raw)
	}

	code, raw = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":     "Az-NoKey",
		"source":   model.SourceAzure,
		"base_url": "https://my-res.openai.azure.com",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("azure without api_key status = %d, want 400: %s", code, raw)
	}

	code, raw = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":     "Az-OK",
		"source":   model.SourceAzure,
		"base_url": "https://my-res.openai.azure.com",
		"config":   map[string]any{"deployment_urls": true},
		"secrets":  map[string]any{"api_key": "az-key-1"},
	})
	if code != http.StatusCreated {
		t.Fatalf("azure create status = %d: %s", code, raw)
	}
	var az provResp
	_ = json.Unmarshal(raw, &az)
	if !az.Config.DeploymentURLs || az.Config.APIVersion != "2025-03-01-preview" {
		t.Fatalf("unexpected azure config: %s", raw)
	}

	code, raw = doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/providers/%d", env.ts.URL, az.ID), map[string]any{
		"base_url": "https://other-res.openai.azure.com",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("azure change base_url without api_key status = %d, want 400: %s", code, raw)
	}

	// 6. Cloudflare Workers AI: rejects missing both account_id and base_url; accepts account_id + api_key, or base_url + api_key.
	code, raw = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":    "CF-Bad",
		"source":  model.SourceCloudflare,
		"secrets": map[string]any{"api_key": "cf-tok-1"},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("cloudflare missing account_id & base_url status = %d, want 400: %s", code, raw)
	}

	code, raw = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":    "CF-Acct",
		"source":  model.SourceCloudflare,
		"config":  map[string]any{"account_id": "acct-123"},
		"secrets": map[string]any{"api_key": "cf-tok-1"},
	})
	if code != http.StatusCreated {
		t.Fatalf("cloudflare with account_id status = %d: %s", code, raw)
	}

	code, raw = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", map[string]any{
		"name":     "CF-URL",
		"source":   model.SourceCloudflare,
		"base_url": "https://gateway.ai.cloudflare.com/v1/acct/gw/workers-ai",
		"secrets":  map[string]any{"api_key": "cf-tok-2"},
	})
	if code != http.StatusCreated {
		t.Fatalf("cloudflare with base_url status = %d: %s", code, raw)
	}
}

func TestCatalogBackedProviderModelRefreshAndOverrides(t *testing.T) {
	tmp := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(tmp, "catalog-test.db")), &gorm.Config{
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

	ctx := context.Background()
	st := store.New(db)
	if err := st.ReplaceCatalog(ctx, []model.CatalogModel{
		{ProviderID: "minimax", ModelID: "MiniMax-M2.7-intl", Name: "MiniMax M2.7 Intl", Context: 128000, Output: 8192},
		{ProviderID: "minimax-cn", ModelID: "MiniMax-M2.7", Name: "MiniMax M2.7 CN", Context: 200000, Output: 16384},
		{ProviderID: "minimax-cn", ModelID: "MiniMax-M2.7-highspeed", Name: "MiniMax M2.7 Highspeed", Context: 200000, Output: 16384},
		{ProviderID: "amazon-bedrock", ModelID: "anthropic.claude-sonnet-4-v1", Name: "Claude Sonnet 4 Bedrock", Context: 200000, Output: 16384},
	}); err != nil {
		t.Fatalf("ReplaceCatalog: %v", err)
	}

	discardLog := slog.New(slog.NewTextHandler(io.Discard, nil))
	catSvc := catalog.New(st, nil, discardLog)
	assetStore, err := assets.New(filepath.Join(tmp, "assets"))
	if err != nil {
		t.Fatalf("assets.New: %v", err)
	}
	imp := importer.New(st, assetStore, discardLog)
	chatSvc := chat.New(st, discardLog)
	srv := server.New(server.Deps{
		DB:       db,
		Store:    st,
		Catalog:  catSvc,
		Importer: imp,
		Chat:     chatSvc,
		Jobs:     chatSvc.Jobs(),
		Assets:   assetStore,
		Log:      discardLog,
	})
	ts := httptest.NewServer(srv.Handler(false))
	defer ts.Close()
	client := &http.Client{}

	// Create MiniMax (cn) and AWS Bedrock providers.
	code, mmRaw := doJSON(t, client, http.MethodPost, ts.URL+"/api/providers", map[string]any{
		"name":    "MM-CN",
		"source":  model.SourceMiniMax,
		"config":  map[string]any{"station": "cn"},
		"secrets": map[string]any{"api_key": "sk-mm-cn"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create minimax cn status = %d: %s", code, mmRaw)
	}
	var mmProv struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(mmRaw, &mmProv)

	code, brRaw := doJSON(t, client, http.MethodPost, ts.URL+"/api/providers", map[string]any{
		"name":    "Bedrock",
		"source":  model.SourceBedrock,
		"config":  map[string]any{"region": "us-east-1", "auth_mode": "bearer"},
		"secrets": map[string]any{"bearer_token": "tok-br"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create bedrock status = %d: %s", code, brRaw)
	}
	var brProv struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(brRaw, &brProv)

	type modelListItem struct {
		ID        string              `json:"id"`
		Catalog   *model.CatalogModel `json:"catalog"`
		Overrides struct {
			Context *int `json:"context"`
		} `json:"overrides"`
	}

	// Refresh MiniMax (cn) -> receives minimax-cn models only.
	code, mmRefRaw := doJSON(t, client, http.MethodPost, fmt.Sprintf("%s/api/providers/%d/models/refresh", ts.URL, mmProv.ID), nil)
	if code != http.StatusOK {
		t.Fatalf("refresh minimax models status = %d: %s", code, mmRefRaw)
	}
	var mmModels []modelListItem
	_ = json.Unmarshal(mmRefRaw, &mmModels)
	if len(mmModels) != 2 || mmModels[0].ID != "MiniMax-M2.7" || mmModels[1].ID != "MiniMax-M2.7-highspeed" {
		t.Fatalf("unexpected minimax-cn models: %s", mmRefRaw)
	}
	if mmModels[0].Catalog == nil || mmModels[0].Catalog.Context != 200000 {
		t.Fatalf("expected catalog metadata on MiniMax-M2.7, got %+v", mmModels[0].Catalog)
	}

	// Set a per-model override on MiniMax-M2.7, then refresh again -> override must survive!
	code, patchRaw := doJSON(t, client, http.MethodPatch, fmt.Sprintf("%s/api/providers/%d/models", ts.URL, mmProv.ID), map[string]any{
		"model_id": "MiniMax-M2.7",
		"context":  320000,
	})
	if code != http.StatusOK {
		t.Fatalf("patch minimax model override status = %d: %s", code, patchRaw)
	}

	code, mmRef2Raw := doJSON(t, client, http.MethodPost, fmt.Sprintf("%s/api/providers/%d/models/refresh", ts.URL, mmProv.ID), nil)
	if code != http.StatusOK {
		t.Fatalf("second refresh minimax status = %d: %s", code, mmRef2Raw)
	}
	var mmModels2 []modelListItem
	_ = json.Unmarshal(mmRef2Raw, &mmModels2)
	if len(mmModels2) != 2 || mmModels2[0].Overrides.Context == nil || *mmModels2[0].Overrides.Context != 320000 ||
		mmModels2[0].Catalog == nil || mmModels2[0].Catalog.Context != 320000 {
		t.Fatalf("override did not survive catalog refresh: %s", mmRef2Raw)
	}

	// Refresh Bedrock -> receives amazon-bedrock models.
	code, brRefRaw := doJSON(t, client, http.MethodPost, fmt.Sprintf("%s/api/providers/%d/models/refresh", ts.URL, brProv.ID), nil)
	if code != http.StatusOK {
		t.Fatalf("refresh bedrock models status = %d: %s", code, brRefRaw)
	}
	var brModels []modelListItem
	_ = json.Unmarshal(brRefRaw, &brModels)
	if len(brModels) != 1 || brModels[0].ID != "anthropic.claude-sonnet-4-v1" {
		t.Fatalf("unexpected bedrock models: %s", brRefRaw)
	}
	if brModels[0].Catalog == nil || brModels[0].Catalog.ProviderID != "amazon-bedrock" {
		t.Fatalf("expected amazon-bedrock catalog entry, got %+v", brModels[0].Catalog)
	}
}

// Region / project / location end up in the upstream hostname, so anything that could
// redirect the request (and its credentials) to another host must be rejected.
func TestProviderHostIdentifierValidation(t *testing.T) {
	env := setupTestServer(t, "")

	vertex := func(project, location string) map[string]any {
		return map[string]any{
			"name":   "Vertex",
			"source": model.SourceVertex,
			"config": map[string]any{"project": project, "location": location, "auth_mode": "adc"},
		}
	}
	bedrock := func(region string) map[string]any {
		return map[string]any{
			"name":    "Bedrock",
			"source":  model.SourceBedrock,
			"config":  map[string]any{"region": region, "auth_mode": "bearer"},
			"secrets": map[string]any{"bearer_token": "tok"},
		}
	}

	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"vertex location with path", vertex("proj-1", "evil.example.com/x#")},
		{"vertex location with userinfo", vertex("proj-1", "x@evil.example.com")},
		{"vertex location uppercase", vertex("proj-1", "US-CENTRAL1")},
		{"vertex project with path", vertex("proj/../x", "us-central1")},
		{"vertex project with traversal", vertex("proj..x", "us-central1")},
		{"bedrock region with path", bedrock("evil.example.com/#")},
		{"bedrock region with dot", bedrock("us-east-1.evil.example.com")},
	} {
		code, raw := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", tc.body)
		if code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400: %s", tc.name, code, raw)
		}
	}

	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"vertex global", vertex("proj-1", "global")},
		{"vertex regional + domain-scoped project", vertex("example.com:proj-1", "us-east5")},
		{"bedrock regional", bedrock("eu-central-1")},
	} {
		code, raw := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", tc.body)
		if code != http.StatusCreated {
			t.Errorf("%s: status = %d, want 201: %s", tc.name, code, raw)
		}
	}

	code, raw := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", vertex("proj-ok", "us-central1"))
	if code != http.StatusCreated {
		t.Fatalf("vertex create status = %d: %s", code, raw)
	}
	var created struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(raw, &created)
	code, raw = doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/providers/%d", env.ts.URL, created.ID), map[string]any{
		"config": map[string]any{"project": "proj-ok", "location": "evil.example.com/x#", "auth_mode": "adc"},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("vertex patch bad location status = %d, want 400: %s", code, raw)
	}
}

// Optional credentials (custom api_key, Bedrock IAM session_token) can be cleared explicitly;
// required ones cannot, and a field cannot be set and cleared in the same request.
func TestProviderClearSecrets(t *testing.T) {
	env := setupTestServer(t, "")

	type view struct {
		ID           uint64   `json:"id"`
		HasSecrets   bool     `json:"has_secrets"`
		SecretFields []string `json:"secret_fields"`
	}
	create := func(body map[string]any) view {
		t.Helper()
		code, raw := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/providers", body)
		if code != http.StatusCreated {
			t.Fatalf("create status = %d: %s", code, raw)
		}
		var v view
		_ = json.Unmarshal(raw, &v)
		return v
	}
	patch := func(id uint64, body map[string]any) (int, view, []byte) {
		t.Helper()
		code, raw := doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/providers/%d", env.ts.URL, id), body)
		var v view
		_ = json.Unmarshal(raw, &v)
		return code, v, raw
	}

	custom := create(map[string]any{
		"name": "Relay", "source": model.SourceCustomOpenAIChat,
		"base_url": "https://relay.example.com/v1",
		"secrets":  map[string]any{"api_key": "sk-relay"},
	})
	if code, v, raw := patch(custom.ID, map[string]any{"clear_secrets": []string{"api_key"}}); code != http.StatusOK || v.HasSecrets || len(v.SecretFields) != 0 {
		t.Fatalf("clear custom api_key: status=%d %s", code, raw)
	}

	keyed := create(map[string]any{
		"name": "Relay2", "source": model.SourceCustomOpenAIChat,
		"base_url": "https://relay.example.com/v1",
		"secrets":  map[string]any{"api_key": "sk-relay2"},
	})
	if code, _, raw := patch(keyed.ID, map[string]any{"base_url": "http://127.0.0.1:8080/v1"}); code != http.StatusBadRequest {
		t.Fatalf("url change without key or clear: status=%d, want 400: %s", code, raw)
	}
	if code, v, raw := patch(keyed.ID, map[string]any{
		"base_url":      "http://127.0.0.1:8080/v1",
		"clear_secrets": []string{"api_key"},
	}); code != http.StatusOK || v.HasSecrets {
		t.Fatalf("url change + clear api_key: status=%d %s", code, raw)
	}

	br := create(map[string]any{
		"name": "BR", "source": model.SourceBedrock,
		"config":  map[string]any{"region": "us-east-1", "auth_mode": "iam", "access_key_id": "AKIA1"},
		"secrets": map[string]any{"secret_access_key": "sak", "session_token": "sess"},
	})
	if code, v, raw := patch(br.ID, map[string]any{"clear_secrets": []string{"session_token"}}); code != http.StatusOK ||
		len(v.SecretFields) != 1 || v.SecretFields[0] != "secret_access_key" {
		t.Fatalf("clear bedrock session_token: status=%d %s", code, raw)
	}

	ds := create(map[string]any{
		"name": "DS", "source": model.SourceDeepSeek,
		"secrets": map[string]any{"api_key": "sk-ds"},
	})
	for _, tc := range []struct {
		name string
		id   uint64
		body map[string]any
	}{
		{"required bedrock secret", br.ID, map[string]any{"clear_secrets": []string{"secret_access_key"}}},
		{"required named api_key", ds.ID, map[string]any{"clear_secrets": []string{"api_key"}}},
		{"unknown field", custom.ID, map[string]any{"clear_secrets": []string{"foo"}}},
		{"set and clear together", custom.ID, map[string]any{
			"secrets":       map[string]any{"api_key": "sk-new"},
			"clear_secrets": []string{"api_key"},
		}},
	} {
		if code, _, raw := patch(tc.id, tc.body); code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400: %s", tc.name, code, raw)
		}
	}
	if code, v, raw := patch(ds.ID, map[string]any{"name": "DS2"}); code != http.StatusOK || !v.HasSecrets {
		t.Fatalf("deepseek key must survive rejected clear: status=%d %s", code, raw)
	}
}

func TestPatchMessageRecordsEdit(t *testing.T) {
	ctx := context.Background()
	env := setupTestServer(t, "")

	ch := &model.Character{Name: "Alice", FirstMes: "Original reply"}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	_ = env.store.PutSetting(ctx, store.SettingUserProfileEnabled, "1")
	_ = env.store.ApplyUserProfileScope(ctx, map[uint64]bool{ch.ID: true}, nil)

	chatObj, err := env.chat.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	msgID := *chatObj.CurrentLeafID

	// PATCH with identical content should NOT record a signal.
	status, raw := doJSON(t, env.client, http.MethodPatch,
		fmt.Sprintf("%s/api/messages/%d", env.ts.URL, msgID),
		map[string]string{"content": "Original reply"},
	)
	if status != http.StatusOK {
		t.Fatalf("PATCH identical status=%d body=%s", status, raw)
	}
	cnt, err := env.store.CountUnprocessedSignals(ctx)
	if err != nil || cnt != 0 {
		t.Fatalf("expected 0 signals for unchanged edit, got cnt=%d err=%v", cnt, err)
	}

	// PATCH with changed content should record an edit signal with Before/After.
	status, raw = doJSON(t, env.client, http.MethodPatch,
		fmt.Sprintf("%s/api/messages/%d", env.ts.URL, msgID),
		map[string]string{"content": "Edited reply"},
	)
	if status != http.StatusOK {
		t.Fatalf("PATCH changed status=%d body=%s", status, raw)
	}
	sigs, err := env.store.ListUnprocessedSignals(ctx, 10)
	if err != nil {
		t.Fatalf("ListUnprocessedSignals: %v", err)
	}
	if len(sigs) != 1 {
		t.Fatalf("expected 1 edit signal, got %+v", sigs)
	}
	if sigs[0].Kind != "edit" || sigs[0].MessageID != msgID ||
		string(sigs[0].Before) != "Original reply" || string(sigs[0].After) != "Edited reply" {
		t.Fatalf("unexpected edit signal: %+v", sigs[0])
	}
}

func TestBuildChatDisplayIncludesDualDisplayAndPromptRegexAndRespectsEmptyProfilePreset(t *testing.T) {
	ctx := context.Background()
	env := setupTestServer(t, "")

	preset := &model.Preset{Name: "default-preset"}
	if err := env.store.CreatePreset(ctx, preset, nil, []model.RegexScript{
		{
			Scope:         "preset",
			Name:          "dual-display-prompt",
			FindRegex:     `/noise/g`,
			ReplaceString: "",
			Placement:     []int{2},
			DisplayOnly:   true,
			PromptOnly:    true,
			Order:         0,
		},
		{
			Scope:         "preset",
			Name:          "prompt-only-only",
			FindRegex:     `/secret/g`,
			ReplaceString: "",
			Placement:     []int{2},
			DisplayOnly:   false,
			PromptOnly:    true,
			Order:         1,
		},
		{
			Scope:         "preset",
			Name:          "display-only-only",
			FindRegex:     `/a/g`,
			ReplaceString: "b",
			Placement:     []int{2},
			DisplayOnly:   true,
			PromptOnly:    false,
			Order:         2,
		},
	}); err != nil {
		t.Fatalf("CreatePreset: %v", err)
	}

	prov := &model.Provider{Name: "p", Source: model.SourceCustomOpenAIChat, BaseURL: "https://example.com", Secrets: model.ProviderSecrets{APIKey: "sk-test"}}
	if err := env.store.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	defaultProf := &model.ModelProfile{Name: "with-preset", ProviderID: prov.ID, ModelID: "m1", PresetID: &preset.ID}
	if err := env.store.CreateProfile(ctx, defaultProf); err != nil {
		t.Fatalf("CreateProfile default: %v", err)
	}
	noPresetProf := &model.ModelProfile{Name: "no-preset", ProviderID: prov.ID, ModelID: "m1", PresetID: nil}
	if err := env.store.CreateProfile(ctx, noPresetProf); err != nil {
		t.Fatalf("CreateProfile no-preset: %v", err)
	}
	_ = env.store.PutSetting(ctx, store.SettingDefaultProfile, fmt.Sprintf("%d", defaultProf.ID))

	ch := &model.Character{Name: "Alice", FirstMes: "Hi"}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	// Chat using default profile (with preset): must receive both dual-flag and display-only rules, but not pure prompt-only.
	chatWithPreset, err := env.chat.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	status, raw := doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d", env.ts.URL, chatWithPreset.ID), nil)
	if status != http.StatusOK {
		t.Fatalf("GET chat status=%d body=%s", status, raw)
	}
	var detail struct {
		Display struct {
			Regex []struct {
				Name string `json:"name"`
			} `json:"regex"`
		} `json:"display"`
	}
	if err := json.Unmarshal(raw, &detail); err != nil {
		t.Fatalf("unmarshal chat detail: %v", err)
	}
	var gotNames []string
	for _, r := range detail.Display.Regex {
		gotNames = append(gotNames, r.Name)
	}
	wantNames := []string{"dual-display-prompt", "display-only-only"}
	if len(gotNames) != len(wantNames) || gotNames[0] != wantNames[0] || gotNames[1] != wantNames[1] {
		t.Fatalf("display regex names = %v, want %v", gotNames, wantNames)
	}

	// Chat explicitly bound to a profile with PresetID==nil must NOT inherit the default profile's preset regexes.
	chatNoPreset, err := env.chat.CreateChat(ctx, ch.ID, nil, &noPresetProf.ID)
	if err != nil {
		t.Fatalf("CreateChat(noPreset): %v", err)
	}
	status, raw = doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d", env.ts.URL, chatNoPreset.ID), nil)
	if status != http.StatusOK {
		t.Fatalf("GET chatNoPreset status=%d body=%s", status, raw)
	}
	detail.Display.Regex = nil
	if err := json.Unmarshal(raw, &detail); err != nil {
		t.Fatalf("unmarshal chatNoPreset detail: %v", err)
	}
	if len(detail.Display.Regex) != 0 {
		t.Fatalf("expected 0 preset regexes for no-preset profile, got %+v", detail.Display.Regex)
	}
}

func setupLiveChatTest(t *testing.T) (*testEnv, uint64) {
	t.Helper()
	env := setupTestServer(t, "")
	ctx := context.Background()

	prov := &model.Provider{Name: "LiveProv", Source: model.SourceCustomOpenAIChat, Secrets: model.ProviderSecrets{APIKey: "sk-test"}}
	if err := env.store.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	prof := &model.ModelProfile{Name: "LiveProf", ProviderID: prov.ID, ModelID: "gpt-test"}
	if err := env.store.CreateProfile(ctx, prof); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := env.store.PutSetting(ctx, store.SettingDefaultProfile, strconv.FormatUint(prof.ID, 10)); err != nil {
		t.Fatalf("PutSetting: %v", err)
	}
	ch := &model.Character{Name: "Iris", FirstMes: "Welcome."}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chatObj, err := env.chat.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	return env, chatObj.ID
}

func readOneSSEFrame(t *testing.T, r *bufio.Reader) sseFrame {
	t.Helper()
	var id, event string
	var data []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE line: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if id != "" || event != "" || len(data) > 0 {
				return sseFrame{ID: id, Event: event, Data: strings.Join(data, "\n")}
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "id:"); ok {
			id = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "event:"); ok {
			event = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimSpace(v))
		}
	}
}

func TestSendDisconnectDoesNotCancel(t *testing.T) {
	env, chatID := setupLiveChatTest(t)

	release := make(chan struct{})
	finished := make(chan struct{})
	env.chat.SetRunFunc(func(ctx context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 4)
		go func() {
			defer close(out)
			defer close(finished)
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "part1 "}
			select {
			case <-ctx.Done():
				out <- llm.Event{Kind: llm.EventError, Err: ctx.Err()}
				return
			case <-release:
			}
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "part2"}
			out <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return out, nil
	})

	reqCtx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, fmt.Sprintf("%s/api/chats/%d/send", env.ts.URL, chatID), strings.NewReader(`{"text":"keep going"}`))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("POST /send: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	first := readOneSSEFrame(t, bufio.NewReader(resp.Body))
	if first.Event != "delta" || first.ID != "1" {
		t.Fatalf("first frame = %+v, want id=1 event=delta", first)
	}

	// Disconnect HTTP client while generation is paused.
	cancel()
	_ = resp.Body.Close()
	close(release)

	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("generation did not finish after client disconnect")
	}

	// Wait briefly for commit + verify AI message saved in DB.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ch, err := env.store.GetChat(context.Background(), chatID)
		if err == nil && ch.CurrentLeafID != nil {
			msg, mErr := env.store.GetMessage(context.Background(), *ch.CurrentLeafID)
			if mErr == nil && msg.Role == "assistant" && string(msg.Content) == "part1 part2" {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("expected committed assistant message 'part1 part2' after disconnect")
}

func TestAttachEndpointReplays(t *testing.T) {
	env, chatID := setupLiveChatTest(t)

	// No generation yet -> 204.
	resp0, err := env.client.Get(fmt.Sprintf("%s/api/chats/%d/live", env.ts.URL, chatID))
	if err != nil {
		t.Fatalf("GET /live idle: %v", err)
	}
	_ = resp0.Body.Close()
	if resp0.StatusCode != http.StatusNoContent {
		t.Fatalf("idle GET /live status = %d, want 204", resp0.StatusCode)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	env.chat.SetRunFunc(func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 4)
		go func() {
			defer close(out)
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Hello "}
			close(started)
			<-release
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "live!"}
			out <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return out, nil
	})

	sendDone := make(chan struct{})
	go func() {
		defer close(sendDone)
		resp, err := env.client.Post(fmt.Sprintf("%s/api/chats/%d/send", env.ts.URL, chatID), "application/json", strings.NewReader(`{"text":"Hi"}`))
		if err != nil {
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
	}()

	<-started
	liveResp, err := env.client.Get(fmt.Sprintf("%s/api/chats/%d/live", env.ts.URL, chatID))
	if err != nil {
		t.Fatalf("GET /live active: %v", err)
	}
	defer liveResp.Body.Close()
	if liveResp.StatusCode != http.StatusOK {
		t.Fatalf("active GET /live status = %d, want 200", liveResp.StatusCode)
	}

	close(release)
	frames, err := readSSEFrames(liveResp.Body)
	if err != nil {
		t.Fatalf("readSSEFrames: %v", err)
	}
	<-sendDone

	if len(frames) == 0 {
		t.Fatal("expected replayed SSE frames")
	}
	if frames[0].ID != "1" {
		t.Fatalf("first replayed frame ID = %q, want 1 (frame=%+v)", frames[0].ID, frames[0])
	}
	if frames[len(frames)-1].Event != "done" {
		t.Fatalf("last replayed frame = %+v, want done", frames[len(frames)-1])
	}
}

func TestStopEndpoint(t *testing.T) {
	env, chatID := setupLiveChatTest(t)

	started := make(chan struct{})
	env.chat.SetRunFunc(func(ctx context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 2)
		go func() {
			defer close(out)
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "working"}
			close(started)
			<-ctx.Done()
			out <- llm.Event{Kind: llm.EventError, Err: ctx.Err()}
		}()
		return out, nil
	})

	type sendRes struct {
		frames []sseFrame
		err    error
	}
	sendDone := make(chan sendRes, 1)
	go func() {
		resp, err := env.client.Post(fmt.Sprintf("%s/api/chats/%d/send", env.ts.URL, chatID), "application/json", strings.NewReader(`{"text":"Stop me"}`))
		if err != nil {
			sendDone <- sendRes{err: err}
			return
		}
		defer resp.Body.Close()
		frames, rErr := readSSEFrames(resp.Body)
		sendDone <- sendRes{frames: frames, err: rErr}
	}()

	<-started
	stopCode, stopRaw := doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/chats/%d/stop", env.ts.URL, chatID), nil)
	if stopCode != http.StatusNoContent {
		t.Fatalf("POST /stop status = %d, want 204: %s", stopCode, stopRaw)
	}

	res := <-sendDone
	if res.err != nil {
		t.Fatalf("send stream err: %v", res.err)
	}
	var gotErr bool
	for _, f := range res.frames {
		if f.Event == "error" {
			gotErr = true
		}
	}
	if !gotErr {
		t.Fatalf("expected error event on stopped stream, got %+v", res.frames)
	}

	// Second stop when idle -> 404 no_live_generation.
	stopCode2, stopRaw2 := doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/chats/%d/stop", env.ts.URL, chatID), nil)
	if stopCode2 != http.StatusNotFound {
		t.Fatalf("second POST /stop status = %d, want 404: %s", stopCode2, stopRaw2)
	}
	var errResp server.ErrorResponse
	if err := json.Unmarshal(stopRaw2, &errResp); err != nil || errResp.Code != "no_live_generation" {
		t.Fatalf("second POST /stop body = %s, want code=no_live_generation", stopRaw2)
	}
}

func TestChatDetailIncludesLiveInfo(t *testing.T) {
	env, chatID := setupLiveChatTest(t)

	started := make(chan struct{})
	release := make(chan struct{})
	env.chat.SetRunFunc(func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 2)
		go func() {
			defer close(out)
			out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "hi"}
			close(started)
			<-release
			out <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return out, nil
	})

	sendDone := make(chan struct{})
	go func() {
		defer close(sendDone)
		resp, err := env.client.Post(fmt.Sprintf("%s/api/chats/%d/send", env.ts.URL, chatID), "application/json", strings.NewReader(`{"text":"Status check"}`))
		if err != nil {
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
	}()

	<-started
	status, raw := doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d", env.ts.URL, chatID), nil)
	if status != http.StatusOK {
		t.Fatalf("GET chat during run status=%d body=%s", status, raw)
	}
	var during struct {
		Live *chat.LiveInfo `json:"live"`
	}
	if err := json.Unmarshal(raw, &during); err != nil {
		t.Fatalf("unmarshal during: %v", err)
	}
	if during.Live == nil || during.Live.Kind != "send" || during.Live.Done {
		t.Fatalf("during.Live = %+v, want kind=send done=false", during.Live)
	}

	close(release)
	<-sendDone

	status2, raw2 := doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d", env.ts.URL, chatID), nil)
	if status2 != http.StatusOK {
		t.Fatalf("GET chat after run status=%d body=%s", status2, raw2)
	}
	var after struct {
		Live *chat.LiveInfo `json:"live"`
	}
	if err := json.Unmarshal(raw2, &after); err != nil {
		t.Fatalf("unmarshal after: %v", err)
	}
	if after.Live != nil {
		t.Fatalf("after.Live = %+v, want nil", after.Live)
	}
}

func TestMessageRevisions(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	ch := &model.Character{Name: "RevChar", FirstMes: "Hi"}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chatObj, err := env.chat.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	u := &model.Message{ChatID: chatObj.ID, ParentID: chatObj.CurrentLeafID, Role: "user", Content: "说点什么", Status: "committed"}
	if err := env.store.AppendMessage(ctx, u); err != nil {
		t.Fatalf("AppendMessage u: %v", err)
	}
	// Swipe 1
	s1 := &model.Message{ChatID: chatObj.ID, ParentID: &u.ID, Role: "assistant", Content: "第一版", Status: "committed"}
	if err := env.store.AppendMessage(ctx, s1); err != nil {
		t.Fatalf("AppendMessage s1: %v", err)
	}
	// Swipe 2 (same parent, becomes current leaf)
	s2 := &model.Message{ChatID: chatObj.ID, ParentID: &u.ID, Role: "assistant", Content: "第二版", Status: "committed"}
	if err := env.store.AppendMessage(ctx, s2); err != nil {
		t.Fatalf("AppendMessage s2: %v", err)
	}

	// Add done fix + done polish (legacy format) + error fix + cancelled polish to s1.
	fixSteps := `{"instruction":"她不该叫我老师","original":"第一版正文","edits":[{"old":"老师","new":"前辈"},{"old":"旧","new":"新"}],"steps":[{"step":1,"had_tool_calls":true,"calls":[{"name":"read_draft","summary":""},{"name":"state_patch","summary":"理.好感度 -2"},{"name":"edit_draft","summary":""},{"name":"commit_draft","summary":""}]}]}`
	legacyPolishSteps := `{"original":"第一版旧","edits":null}`
	rewriteSteps := `{"instruction":"重写","original":"旧全文","edits":[{"old":"旧全文","new":"新全文"}]}`

	runs := []model.AgentRun{
		{ChatID: chatObj.ID, MessageID: &s1.ID, Kind: "fix", Status: "done", Steps: model.LongText(fixSteps)},
		{ChatID: chatObj.ID, MessageID: &s1.ID, Kind: "polish", Status: "done", Steps: model.LongText(legacyPolishSteps)},
		{ChatID: chatObj.ID, MessageID: &s1.ID, Kind: "polish", Status: "done", Steps: model.LongText(rewriteSteps)},
		{ChatID: chatObj.ID, MessageID: &s1.ID, Kind: "fix", Status: "error", Steps: model.LongText(fixSteps)},
		{ChatID: chatObj.ID, MessageID: &s1.ID, Kind: "polish", Status: "cancelled", Steps: model.LongText(rewriteSteps)},
	}
	for i := range runs {
		if err := env.store.CreateAgentRun(ctx, &runs[i]); err != nil {
			t.Fatalf("CreateAgentRun %d: %v", i, err)
		}
	}

	type revStep struct {
		Name    string `json:"name"`
		Summary string `json:"summary"`
	}
	type revItem struct {
		Kind        string    `json:"kind"`
		Instruction string    `json:"instruction"`
		EditCount   int       `json:"edit_count"`
		Rewrite     bool      `json:"rewrite"`
		ToolSteps   []revStep `json:"tool_steps"`
		CreatedAt   time.Time `json:"created_at"`
	}

	// While s2 is active, revisions on last message must be [].
	status, raw := doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d", env.ts.URL, chatObj.ID), nil)
	if status != http.StatusOK {
		t.Fatalf("GET chat s2 status=%d body=%s", status, raw)
	}
	var detailS2 struct {
		Messages []struct {
			ID        uint64    `json:"id"`
			Revisions []revItem `json:"revisions"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &detailS2); err != nil {
		t.Fatalf("unmarshal s2: %v", err)
	}
	lastS2 := detailS2.Messages[len(detailS2.Messages)-1]
	if lastS2.ID != s2.ID {
		t.Fatalf("expected s2 active, got %d", lastS2.ID)
	}
	if lastS2.Revisions == nil || len(lastS2.Revisions) != 0 {
		t.Fatalf("expected empty non-nil revisions on s2, got %#v", lastS2.Revisions)
	}

	// Switch leaf to s1 and verify revisions.
	status, raw = doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/messages/%d/select", env.ts.URL, s1.ID), nil)
	if status != http.StatusOK {
		t.Fatalf("swipe to s1 status=%d body=%s", status, raw)
	}
	status, raw = doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d", env.ts.URL, chatObj.ID), nil)
	if status != http.StatusOK {
		t.Fatalf("GET chat s1 status=%d body=%s", status, raw)
	}
	var detailS1 struct {
		Messages []struct {
			ID        uint64            `json:"id"`
			Revisions []json.RawMessage `json:"revisions"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &detailS1); err != nil {
		t.Fatalf("unmarshal s1: %v", err)
	}
	lastS1 := detailS1.Messages[len(detailS1.Messages)-1]
	if lastS1.ID != s1.ID {
		t.Fatalf("expected s1 active, got %d", lastS1.ID)
	}
	if len(lastS1.Revisions) != 3 {
		t.Fatalf("expected 3 done revisions on s1, got %d: %s", len(lastS1.Revisions), raw)
	}
	// Ensure original text is not leaked into DTO.
	if strings.Contains(string(lastS1.Revisions[0]), "第一版正文") {
		t.Fatalf("revision DTO must not leak original text: %s", lastS1.Revisions[0])
	}

	var detailTyped struct {
		Messages []struct {
			Revisions []revItem `json:"revisions"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(raw, &detailTyped)
	revs := detailTyped.Messages[len(detailTyped.Messages)-1].Revisions

	if revs[0].Kind != "fix" || revs[0].Instruction != "她不该叫我老师" || revs[0].EditCount != 2 || revs[0].Rewrite {
		t.Fatalf("unexpected rev[0]: %+v", revs[0])
	}
	if len(revs[0].ToolSteps) != 1 || revs[0].ToolSteps[0].Name != "state_patch" || revs[0].ToolSteps[0].Summary != "理.好感度 -2" {
		t.Fatalf("unexpected rev[0].ToolSteps: %+v", revs[0].ToolSteps)
	}
	if revs[1].Kind != "polish" || revs[1].Instruction != "" || revs[1].EditCount != 0 || revs[1].Rewrite || revs[1].ToolSteps == nil || len(revs[1].ToolSteps) != 0 {
		t.Fatalf("unexpected legacy rev[1]: %+v", revs[1])
	}
	if revs[2].Kind != "polish" || revs[2].EditCount != 1 || !revs[2].Rewrite {
		t.Fatalf("unexpected rewrite rev[2]: %+v", revs[2])
	}
}
