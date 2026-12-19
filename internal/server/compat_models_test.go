package server_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompatModelsEndpoint(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "SENTINEL_SERVER_OPENAI_KEY")
	t.Setenv("ANTHROPIC_API_KEY", "SENTINEL_SERVER_ANTHROPIC_KEY")
	t.Setenv("GEMINI_API_KEY", "SENTINEL_SERVER_GEMINI_KEY")

	env := setupTestServer(t, "")

	postModels := func(body map[string]any) (*http.Response, string) {
		t.Helper()
		raw, _ := json.Marshal(body)
		resp, err := env.client.Post(env.ts.URL+"/api/compat/models", "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("POST /api/compat/models: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}

	t.Run("success_without_key_no_env_leak", func(t *testing.T) {
		var gotAuth string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"local-llama"},{"id":"qwen2.5"}]}`))
		}))
		defer upstream.Close()

		resp, body := postModels(map[string]any{"apiurl": upstream.URL})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
		}
		if gotAuth != "" {
			t.Fatalf("expected no Authorization header, got %q", gotAuth)
		}
		var out struct {
			Models []string `json:"models"`
		}
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(out.Models) != 2 || out.Models[0] != "local-llama" || out.Models[1] != "qwen2.5" {
			t.Fatalf("unexpected models: %v", out.Models)
		}
	})

	t.Run("success_with_key_models_array", func(t *testing.T) {
		var gotAuth string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":["m1","m2"]}`))
		}))
		defer upstream.Close()

		resp, body := postModels(map[string]any{"apiurl": upstream.URL, "key": "my-token"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
		}
		if gotAuth != "Bearer my-token" {
			t.Fatalf("Authorization = %q, want Bearer my-token", gotAuth)
		}
	})

	t.Run("rejects_metadata_url_and_redacts_key", func(t *testing.T) {
		secret := "sk-meta-secret-123"
		resp, body := postModels(map[string]any{
			"apiurl": "http://169.254.169.254/latest/meta-data?k=" + secret,
			"key":    secret,
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400, body = %s", resp.StatusCode, body)
		}
		if strings.Contains(body, secret) {
			t.Fatalf("secret leaked in response: %s", body)
		}
	})

	t.Run("rejects_invalid_scheme", func(t *testing.T) {
		resp, body := postModels(map[string]any{"apiurl": "file:///etc/passwd"})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400, body = %s", resp.StatusCode, body)
		}
	})

	t.Run("rejects_redirect", func(t *testing.T) {
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("redirect target must not be reached")
			_, _ = w.Write([]byte(`{"data":[{"id":"bad"}]}`))
		}))
		defer target.Close()

		redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/models", http.StatusFound)
		}))
		defer redir.Close()

		resp, body := postModels(map[string]any{"apiurl": redir.URL})
		if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("status = %d, want 400 or 502, body = %s", resp.StatusCode, body)
		}
	})

	t.Run("upstream_error_redacts_key", func(t *testing.T) {
		secret := "sk-upstream-secret-777"
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("bad key " + secret))
		}))
		defer upstream.Close()

		resp, body := postModels(map[string]any{"apiurl": upstream.URL, "key": secret})
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502, body = %s", resp.StatusCode, body)
		}
		if strings.Contains(body, secret) {
			t.Fatalf("secret leaked in response: %s", body)
		}
		if !strings.Contains(body, "[REDACTED]") {
			t.Fatalf("expected [REDACTED] in response: %s", body)
		}
	})
}
