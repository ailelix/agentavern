package server_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

type wallpaperItem struct {
	Path string `json:"path"`
	URL  string `json:"url"`
}

type wallpaperDeleteResult struct {
	OK      bool `json:"ok"`
	Cleared bool `json:"cleared"`
}

func testWallpaperPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatalf("encode PNG: %v", err)
	}
	return buf.Bytes()
}

func postWallpaper(t *testing.T, env *testEnv, filename string, data []byte) (int, []byte) {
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

	req, err := http.NewRequest(http.MethodPost, env.ts.URL+"/api/wallpapers", &buf)
	if err != nil {
		t.Fatalf("new wallpaper request: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("POST /api/wallpapers: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read wallpaper response: %v", err)
	}
	return resp.StatusCode, body
}

func mustUploadWallpaper(t *testing.T, env *testEnv, data []byte) wallpaperItem {
	t.Helper()
	status, body := postWallpaper(t, env, "pixel.png", data)
	if status != http.StatusOK {
		t.Fatalf("upload status = %d, body = %s", status, body)
	}
	var item wallpaperItem
	if err := json.Unmarshal(body, &item); err != nil {
		t.Fatalf("decode upload response: %v", err)
	}
	return item
}

func TestWallpaperUploadListDelete(t *testing.T) {
	env := setupTestServer(t, "")
	pngData := testWallpaperPNG(t)
	item := mustUploadWallpaper(t, env, pngData)
	if !strings.HasPrefix(item.Path, "wallpapers/") {
		t.Fatalf("uploaded path = %q, want wallpapers/ prefix", item.Path)
	}
	if want := "/api/assets/" + item.Path; item.URL != want {
		t.Fatalf("uploaded URL = %q, want %q", item.URL, want)
	}

	status, body := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/wallpapers", nil)
	if status != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", status, body)
	}
	var items []wallpaperItem
	if err := json.Unmarshal(body, &items); err != nil {
		t.Fatalf("decode wallpaper list: %v", err)
	}
	if len(items) != 1 || items[0] != item {
		t.Fatalf("wallpaper list = %#v, want %#v", items, []wallpaperItem{item})
	}

	status, body = doJSON(t, env.client, http.MethodGet, env.ts.URL+item.URL, nil)
	if status != http.StatusOK || !bytes.Equal(body, pngData) {
		t.Fatalf("asset response = %d, %d bytes; want 200 with uploaded PNG", status, len(body))
	}

	status, body = doJSON(t, env.client, http.MethodDelete, env.ts.URL+"/api/wallpapers/"+item.Path, nil)
	if status != http.StatusOK {
		t.Fatalf("delete status = %d, body = %s", status, body)
	}
	var deleted wallpaperDeleteResult
	if err := json.Unmarshal(body, &deleted); err != nil {
		t.Fatalf("decode delete response: %v", err)
	}
	if !deleted.OK || deleted.Cleared {
		t.Fatalf("delete response = %#v, want ok=true cleared=false", deleted)
	}

	status, body = doJSON(t, env.client, http.MethodDelete, env.ts.URL+"/api/wallpapers/"+item.Path, nil)
	if status != http.StatusNotFound {
		t.Fatalf("second delete status = %d, body = %s; want 404", status, body)
	}
	status, body = doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/wallpapers", nil)
	if status != http.StatusOK || string(bytes.TrimSpace(body)) != "[]" {
		t.Fatalf("empty list response = %d, %s; want 200 []", status, body)
	}
}

func TestWallpaperRejectsNonImage(t *testing.T) {
	env := setupTestServer(t, "")
	pngData := testWallpaperPNG(t)
	tooLarge := make([]byte, (10<<20)+1)
	copy(tooLarge, pngData)

	tests := []struct {
		name     string
		filename string
		data     []byte
	}{
		{name: "disguised SVG", filename: "x.png", data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
		{name: "empty file", filename: "empty.png", data: []byte{}},
		{name: "over 10 MiB", filename: "large.png", data: tooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := postWallpaper(t, env, tt.filename, tt.data)
			if status != http.StatusBadRequest {
				t.Fatalf("upload status = %d, body = %s; want 400", status, body)
			}
		})
	}
}

func TestWallpaperDeleteOutsideKind(t *testing.T) {
	env := setupTestServer(t, "")
	avatarPath, err := env.assets.Save("avatars", testWallpaperPNG(t), "png")
	if err != nil {
		t.Fatalf("Save avatar: %v", err)
	}

	for _, relPath := range []string{avatarPath, "wallpapers/../" + avatarPath} {
		status, body := doJSON(t, env.client, http.MethodDelete, env.ts.URL+"/api/wallpapers/"+relPath, nil)
		if status != http.StatusBadRequest {
			t.Errorf("DELETE %q status = %d, body = %s; want 400", relPath, status, body)
		}
	}
	rc, err := env.assets.Open(avatarPath)
	if err != nil {
		t.Fatalf("avatar was deleted or became inaccessible: %v", err)
	}
	if err := rc.Close(); err != nil {
		t.Fatalf("close avatar: %v", err)
	}
}

func TestWallpaperDeleteClearsSelection(t *testing.T) {
	env := setupTestServer(t, "")
	item := mustUploadWallpaper(t, env, testWallpaperPNG(t))
	settings := map[string]any{
		"appearance": map[string]any{
			"wallpaper": item.Path,
			"chatWidth": 900,
		},
	}
	status, body := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", settings)
	if status != http.StatusOK {
		t.Fatalf("put settings status = %d, body = %s", status, body)
	}

	status, body = doJSON(t, env.client, http.MethodDelete, env.ts.URL+"/api/wallpapers/"+item.Path, nil)
	if status != http.StatusOK {
		t.Fatalf("delete selected status = %d, body = %s", status, body)
	}
	var deleted wallpaperDeleteResult
	if err := json.Unmarshal(body, &deleted); err != nil {
		t.Fatalf("decode selected delete response: %v", err)
	}
	if !deleted.OK || !deleted.Cleared {
		t.Fatalf("selected delete response = %#v, want ok=true cleared=true", deleted)
	}

	status, body = doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/settings", nil)
	if status != http.StatusOK {
		t.Fatalf("get settings status = %d, body = %s", status, body)
	}
	var got struct {
		Appearance map[string]any `json:"appearance"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if wallpaper, ok := got.Appearance["wallpaper"].(string); !ok || wallpaper != "" {
		t.Fatalf("appearance.wallpaper = %#v, want empty string", got.Appearance["wallpaper"])
	}
	if chatWidth, ok := got.Appearance["chatWidth"].(float64); !ok || chatWidth != 900 {
		t.Fatalf("appearance.chatWidth = %#v, want 900", got.Appearance["chatWidth"])
	}
}
