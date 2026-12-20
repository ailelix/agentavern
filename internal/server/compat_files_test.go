package server_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/assets"
	"github.com/ailelix/AgenTavern/internal/chat"
	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/server"
	"github.com/ailelix/AgenTavern/internal/store"
)

type compatFilesEnv struct {
	*testEnv
	tmpDir    string
	assetsDir string
	compatDir string
}

func setupCompatFilesEnv(t *testing.T, password string) *compatFilesEnv {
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

	assetsDir := filepath.Join(tmp, "assets")
	compatDir := filepath.Join(tmp, "tavern-files")
	assetStore, err := assets.New(assetsDir)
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

	return &compatFilesEnv{
		testEnv: &testEnv{
			server: srv,
			store:  st,
			chat:   chatSvc,
			jobs:   chatSvc.Jobs(),
			assets: assetStore,
			db:     db,
			ts:     ts,
			client: client,
		},
		tmpDir:    tmp,
		assetsDir: assetsDir,
		compatDir: compatDir,
	}
}

func doCompatGet(t *testing.T, client *http.Client, targetURL string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, targetURL, nil)
	if err != nil {
		t.Fatalf("new GET request: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", targetURL, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp, body
}

func testJPEGBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatalf("encode JPEG: %v", err)
	}
	return buf.Bytes()
}

func TestCompatFilesRoundTrip(t *testing.T) {
	env := setupCompatFilesEnv(t, "")
	payload := []byte("hello tavern files")
	dataURL := "data:text/plain;base64," + base64.StdEncoding.EncodeToString(payload)

	status, body := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/compat/files", map[string]string{
		"filename": "notes/hello.txt",
		"base64":   dataURL,
	})
	if status != http.StatusOK {
		t.Fatalf("PUT status = %d, body = %s", status, body)
	}
	var putResp struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(body, &putResp); err != nil {
		t.Fatalf("decode PUT response: %v", err)
	}
	wantURL := "/api/compat/files?filename=" + url.QueryEscape("notes/hello.txt")
	if putResp.URL != wantURL {
		t.Fatalf("PUT url = %q, want %q", putResp.URL, wantURL)
	}

	// Stored outside assets root.
	if _, err := os.Stat(filepath.Join(env.compatDir, "notes", "hello.txt")); err != nil {
		t.Fatalf("expected file in compat root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.assetsDir, "notes", "hello.txt")); !os.IsNotExist(err) {
		t.Fatalf("file must not exist under assets root, err = %v", err)
	}

	resp, got := doCompatGet(t, env.client, env.ts.URL+putResp.URL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", resp.StatusCode, got)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("GET body = %q, want %q", got, payload)
	}

	// Overwrite with raw base64 (no data URL prefix).
	updated := []byte("updated payload")
	status, body = doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/compat/files", map[string]string{
		"filename": "notes/hello.txt",
		"base64":   base64.StdEncoding.EncodeToString(updated),
	})
	if status != http.StatusOK {
		t.Fatalf("overwrite PUT status = %d, body = %s", status, body)
	}
	resp, got = doCompatGet(t, env.client, env.ts.URL+putResp.URL)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(got, updated) {
		t.Fatalf("GET after overwrite = %d, %q; want 200 %q", resp.StatusCode, got, updated)
	}

	// Delete succeeds, second delete returns 404, GET returns 404.
	status, body = doJSON(t, env.client, http.MethodDelete, env.ts.URL+putResp.URL, nil)
	if status != http.StatusOK {
		t.Fatalf("DELETE status = %d, body = %s", status, body)
	}
	status, body = doJSON(t, env.client, http.MethodDelete, env.ts.URL+putResp.URL, nil)
	if status != http.StatusNotFound {
		t.Fatalf("second DELETE status = %d, body = %s; want 404", status, body)
	}
	resp, _ = doCompatGet(t, env.client, env.ts.URL+putResp.URL)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET after DELETE status = %d; want 404", resp.StatusCode)
	}
}

func TestCompatFilesSecurityHeaders(t *testing.T) {
	env := setupCompatFilesEnv(t, "")
	pngBytes := testWallpaperPNG(t)
	jpegBytes := testJPEGBytes(t)
	gifBytes := []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")
	webpBytes := []byte("RIFF\x1a\x00\x00\x00WEBPVP8 \x0e\x00\x00\x00\x30\x01\x00\x9d\x01\x2a\x01\x00\x01\x00\x00\x00\x00\x00")
	htmlBytes := []byte("<!doctype html><html><script>alert(1)</script></html>")
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`)

	tests := []struct {
		name           string
		filename       string
		data           []byte
		wantAttachment bool
	}{
		{name: "html forced attachment", filename: "evil.html", data: htmlBytes, wantAttachment: true},
		{name: "svg forced attachment", filename: "evil.svg", data: svgBytes, wantAttachment: true},
		{name: "txt forced attachment", filename: "note.txt", data: []byte("plain text"), wantAttachment: true},
		{name: "js forced attachment", filename: "script.js", data: []byte("alert(1)"), wantAttachment: true},
		{name: "html disguised as png forced attachment", filename: "fake.png", data: htmlBytes, wantAttachment: true},
		{name: "real png inline allowed", filename: "ok.png", data: pngBytes, wantAttachment: false},
		{name: "real jpeg inline allowed", filename: "ok.jpg", data: jpegBytes, wantAttachment: false},
		{name: "real gif inline allowed", filename: "ok.gif", data: gifBytes, wantAttachment: false},
		{name: "real webp inline allowed", filename: "ok.webp", data: webpBytes, wantAttachment: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/compat/files", map[string]string{
				"filename": tt.filename,
				"base64":   base64.StdEncoding.EncodeToString(tt.data),
			})
			if status != http.StatusOK {
				t.Fatalf("PUT %s status = %d, body = %s", tt.filename, status, body)
			}
			resp, got := doCompatGet(t, env.client, env.ts.URL+"/api/compat/files?filename="+url.QueryEscape(tt.filename))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s status = %d, body = %s", tt.filename, resp.StatusCode, got)
			}
			if !bytes.Equal(got, tt.data) {
				t.Fatalf("GET %s body mismatch: got %d bytes, want %d", tt.filename, len(got), len(tt.data))
			}
			if h := resp.Header.Get("X-Content-Type-Options"); h != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", h)
			}
			if h := resp.Header.Get("Content-Security-Policy"); h != "sandbox" {
				t.Errorf("Content-Security-Policy = %q, want sandbox", h)
			}
			disp := resp.Header.Get("Content-Disposition")
			if tt.wantAttachment {
				if !strings.HasPrefix(disp, "attachment;") || !strings.Contains(disp, tt.filename) {
					t.Errorf("Content-Disposition = %q, want attachment with filename %q", disp, tt.filename)
				}
			} else if strings.HasPrefix(disp, "attachment") {
				t.Errorf("Content-Disposition = %q, expected inline allowed", disp)
			}
		})
	}
}

func TestCompatFilesFilenameValidation(t *testing.T) {
	env := setupCompatFilesEnv(t, "")
	validB64 := base64.StdEncoding.EncodeToString([]byte("x"))

	badNames := []struct {
		name     string
		filename string
	}{
		{name: "empty", filename: ""},
		{name: "parent traversal", filename: "../x"},
		{name: "nested traversal", filename: "a/../b"},
		{name: "dot segment", filename: "."},
		{name: "leading dot segment", filename: "./a"},
		{name: "nested dot segment", filename: "a/./b"},
		{name: "absolute path", filename: "/etc/passwd"},
		{name: "trailing slash", filename: "a/b/"},
		{name: "empty segment", filename: "a//b"},
		{name: "backslash", filename: `a\b`},
		{name: "backslash traversal", filename: `..\x`},
		{name: "nul byte", filename: "a\x00b"},
		{name: "newline control char", filename: "a\nb"},
		{name: "space char", filename: "has space.txt"},
		{name: "percent char", filename: "a%2fb.txt"},
		{name: "over 255 chars", filename: strings.Repeat("a", 256)},
	}

	for _, tt := range badNames {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/compat/files", map[string]string{
				"filename": tt.filename,
				"base64":   validB64,
			})
			if status != http.StatusBadRequest {
				t.Errorf("PUT %q status = %d, body = %s; want 400", tt.filename, status, body)
			}

			q := url.QueryEscape(tt.filename)
			resp, body := doCompatGet(t, env.client, env.ts.URL+"/api/compat/files?filename="+q)
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("GET %q status = %d, body = %s; want 400", tt.filename, resp.StatusCode, body)
			}

			status, body = doJSON(t, env.client, http.MethodDelete, env.ts.URL+"/api/compat/files?filename="+q, nil)
			if status != http.StatusBadRequest {
				t.Errorf("DELETE %q status = %d, body = %s; want 400", tt.filename, status, body)
			}
		})
	}

	// Boundary: exact 255 chars is allowed.
	maxName := strings.Repeat("a", 255)
	status, body := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/compat/files", map[string]string{
		"filename": maxName,
		"base64":   validB64,
	})
	if status != http.StatusOK {
		t.Fatalf("PUT 255-char filename status = %d, body = %s; want 200", status, body)
	}

	// Invalid base64 & non-base64 data URL.
	for _, badB64 := range []string{"!!!invalid!!!", "data:text/plain,plain-not-base64"} {
		status, body = doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/compat/files", map[string]string{
			"filename": "ok.txt",
			"base64":   badB64,
		})
		if status != http.StatusBadRequest {
			t.Errorf("PUT base64=%q status = %d, body = %s; want 400", badB64, status, body)
		}
	}
}

func TestCompatFilesSizeAndQuotaLimits(t *testing.T) {
	env := setupCompatFilesEnv(t, "")

	// Single file over 10 MiB rejected with 413.
	tooLarge := make([]byte, (10<<20)+1)
	status, body := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/compat/files", map[string]string{
		"filename": "big.bin",
		"base64":   base64.StdEncoding.EncodeToString(tooLarge),
	})
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("PUT >10MiB status = %d, body = %s; want 413", status, body)
	}

	// Seed a 99 MiB sparse file directly in tavern-files/ to verify quota quickly.
	if err := os.MkdirAll(env.compatDir, 0o755); err != nil {
		t.Fatalf("mkdir compatDir: %v", err)
	}
	seedPath := filepath.Join(env.compatDir, "seed.bin")
	f, err := os.Create(seedPath)
	if err != nil {
		t.Fatalf("create seed file: %v", err)
	}
	if err := f.Truncate(99 << 20); err != nil {
		_ = f.Close()
		t.Fatalf("truncate seed file: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close seed file: %v", err)
	}

	// Uploading 2 MiB pushes total to 101 MiB -> rejected with 413.
	twoMiB := make([]byte, 2<<20)
	status, body = doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/compat/files", map[string]string{
		"filename": "overflow.bin",
		"base64":   base64.StdEncoding.EncodeToString(twoMiB),
	})
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("PUT exceeding 100MiB quota status = %d, body = %s; want 413", status, body)
	}

	// Uploading 1 MiB fits exactly at 100 MiB.
	oneMiB := make([]byte, 1<<20)
	status, body = doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/compat/files", map[string]string{
		"filename": "fit.bin",
		"base64":   base64.StdEncoding.EncodeToString(oneMiB),
	})
	if status != http.StatusOK {
		t.Fatalf("PUT fitting 100MiB quota status = %d, body = %s; want 200", status, body)
	}

	// Overwriting fit.bin with the same 1 MiB subtracts existing size and still succeeds.
	status, body = doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/compat/files", map[string]string{
		"filename": "fit.bin",
		"base64":   base64.StdEncoding.EncodeToString(oneMiB),
	})
	if status != http.StatusOK {
		t.Fatalf("overwrite fit.bin at quota status = %d, body = %s; want 200", status, body)
	}
}

func TestCompatFilesIsolationFromGetAsset(t *testing.T) {
	env := setupCompatFilesEnv(t, "")
	secret := []byte("<html>secret</html>")

	status, body := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/compat/files", map[string]string{
		"filename": "secret.html",
		"base64":   base64.StdEncoding.EncodeToString(secret),
	})
	if status != http.StatusOK {
		t.Fatalf("PUT secret.html status = %d, body = %s", status, body)
	}

	// Plant a decoy file inside assets/tavern-files/ to prove the prefix guard itself rejects it.
	plantedDir := filepath.Join(env.assetsDir, "tavern-files")
	if err := os.MkdirAll(plantedDir, 0o755); err != nil {
		t.Fatalf("mkdir planted dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(plantedDir, "secret.html"), secret, 0o644); err != nil {
		t.Fatalf("write planted file: %v", err)
	}

	blockedPaths := []string{
		"/api/assets/tavern-files/secret.html",
		"/api/assets/tavern-files",
		"/api/assets/TAVERN-FILES/secret.html",
		"/api/assets/tavern-files%5csecret.html",
		"/api/assets/avatars/../tavern-files/secret.html",
		"/api/assets/../tavern-files/secret.html",
	}
	for _, p := range blockedPaths {
		resp, body := doCompatGet(t, env.client, env.ts.URL+p)
		if resp.StatusCode == http.StatusOK {
			t.Errorf("GET %s unexpectedly succeeded with %q", p, body)
		}
	}

	// Normal asset whose basename happens to be "tavern-files.png" stays accessible.
	normalDir := filepath.Join(env.assetsDir, "avatars")
	if err := os.MkdirAll(normalDir, 0o755); err != nil {
		t.Fatalf("mkdir avatars dir: %v", err)
	}
	pngBytes := testWallpaperPNG(t)
	if err := os.WriteFile(filepath.Join(normalDir, "tavern-files.png"), pngBytes, 0o644); err != nil {
		t.Fatalf("write normal avatar: %v", err)
	}
	resp, got := doCompatGet(t, env.client, env.ts.URL+"/api/assets/avatars/tavern-files.png")
	if resp.StatusCode != http.StatusOK || !bytes.Equal(got, pngBytes) {
		t.Fatalf("GET normal asset = %d, %d bytes; want 200 with PNG", resp.StatusCode, len(got))
	}
}

func TestCompatFilesRejectsSymlinkEscape(t *testing.T) {
	env := setupCompatFilesEnv(t, "")
	outside := filepath.Join(env.tmpDir, "outside.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	if err := os.MkdirAll(env.compatDir, 0o755); err != nil {
		t.Fatalf("mkdir compatDir: %v", err)
	}
	linkPath := filepath.Join(env.compatDir, "escape.txt")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	resp, body := doCompatGet(t, env.client, env.ts.URL+"/api/compat/files?filename=escape.txt")
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("GET symlink status = %d, body = %s; want 400", resp.StatusCode, body)
	}
	status, body := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/compat/files", map[string]string{
		"filename": "escape.txt",
		"base64":   base64.StdEncoding.EncodeToString([]byte("overwrite")),
	})
	if status != http.StatusBadRequest {
		t.Errorf("PUT symlink status = %d, body = %s; want 400", status, body)
	}
	status, body = doJSON(t, env.client, http.MethodDelete, env.ts.URL+"/api/compat/files?filename=escape.txt", nil)
	if status != http.StatusBadRequest {
		t.Errorf("DELETE symlink status = %d, body = %s; want 400", status, body)
	}
}

func TestGetAssetSecurityHeaders(t *testing.T) {
	env := setupCompatFilesEnv(t, "")
	pngBytes := testWallpaperPNG(t)
	jpegBytes := testJPEGBytes(t)
	htmlBytes := []byte("<!doctype html><html><script>alert(1)</script></html>")
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`)
	jsBytes := []byte("alert(1)")

	tests := []struct {
		name           string
		relPath        string
		data           []byte
		wantCSP        string
		wantAttachment bool
		wantCT         string
	}{
		{
			name:           "card_assets html attachment sandbox",
			relPath:        "card_assets/evil.html",
			data:           htmlBytes,
			wantCSP:        "sandbox",
			wantAttachment: true,
			wantCT:         "application/octet-stream",
		},
		{
			name:           "card_assets svg attachment sandbox",
			relPath:        "card_assets/evil.svg",
			data:           svgBytes,
			wantCSP:        "sandbox",
			wantAttachment: true,
			wantCT:         "application/octet-stream",
		},
		{
			name:           "card_assets js attachment sandbox",
			relPath:        "card_assets/evil.js",
			data:           jsBytes,
			wantCSP:        "sandbox",
			wantAttachment: true,
			wantCT:         "application/octet-stream",
		},
		{
			name:           "card_assets fake png attachment sandbox",
			relPath:        "card_assets/fake.png",
			data:           htmlBytes,
			wantCSP:        "sandbox",
			wantAttachment: true,
			wantCT:         "application/octet-stream",
		},
		{
			name:           "card_assets valid png mismatched jpeg ext attachment sandbox",
			relPath:        "card_assets/mismatch.jpg",
			data:           pngBytes,
			wantCSP:        "sandbox",
			wantAttachment: true,
			wantCT:         "application/octet-stream",
		},
		{
			name:           "card_assets valid png inline with sandbox and nosniff",
			relPath:        "card_assets/ok.png",
			data:           pngBytes,
			wantCSP:        "sandbox",
			wantAttachment: false,
			wantCT:         "image/png",
		},
		{
			name:           "card_assets valid jpeg inline with sandbox and nosniff",
			relPath:        "card_assets/ok.jpg",
			data:           jpegBytes,
			wantCSP:        "sandbox",
			wantAttachment: false,
			wantCT:         "image/jpeg",
		},
		{
			name:           "avatars valid png inline with nosniff",
			relPath:        "avatars/char.png",
			data:           pngBytes,
			wantCSP:        "",
			wantAttachment: false,
			wantCT:         "image/png",
		},
		{
			name:           "wallpapers valid jpeg inline with nosniff",
			relPath:        "wallpapers/bg.jpg",
			data:           jpegBytes,
			wantCSP:        "",
			wantAttachment: false,
			wantCT:         "image/jpeg",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			full := filepath.Join(env.assetsDir, filepath.FromSlash(tt.relPath))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", full, err)
			}
			if err := os.WriteFile(full, tt.data, 0o644); err != nil {
				t.Fatalf("write %s: %v", full, err)
			}

			resp, got := doCompatGet(t, env.client, env.ts.URL+"/api/assets/"+tt.relPath)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s status = %d, body = %s", tt.relPath, resp.StatusCode, got)
			}
			if !bytes.Equal(got, tt.data) {
				t.Fatalf("GET %s body mismatch: got %d bytes, want %d", tt.relPath, len(got), len(tt.data))
			}
			if h := resp.Header.Get("X-Content-Type-Options"); h != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", h)
			}
			if h := resp.Header.Get("Content-Security-Policy"); h != tt.wantCSP {
				t.Errorf("Content-Security-Policy = %q, want %q", h, tt.wantCSP)
			}
			if ct := resp.Header.Get("Content-Type"); ct != tt.wantCT {
				t.Errorf("Content-Type = %q, want %q", ct, tt.wantCT)
			}
			disp := resp.Header.Get("Content-Disposition")
			if tt.wantAttachment {
				if !strings.HasPrefix(disp, "attachment") {
					t.Errorf("Content-Disposition = %q, want attachment", disp)
				}
			} else if disp != "" {
				t.Errorf("Content-Disposition = %q, want empty (inline)", disp)
			}
		})
	}
}
