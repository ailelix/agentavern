package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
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

	t.Run("error_redacts_url_userinfo_and_query_secret_without_key", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("denied for " + r.URL.String() + " secret-pass-xyz"))
		}))
		defer upstream.Close()

		urlWithCreds := strings.Replace(upstream.URL, "http://", "http://bob:secret-pass-xyz@", 1) + "/v1?api_key=secret-qp-abc"
		resp, body := postModels(map[string]any{"apiurl": urlWithCreds})
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502, body = %s", resp.StatusCode, body)
		}
		for _, secret := range []string{"secret-pass-xyz", "secret-qp-abc"} {
			if strings.Contains(body, secret) {
				t.Fatalf("URL secret %q leaked in response: %s", secret, body)
			}
		}
	})
}

func TestGenerateChatText_NonStreamUpstreamErrorAndBodyLimit(t *testing.T) {
	env := setupTestServer(t, "")
	_, chatID, _ := seedCompatCharacterAndChat(t, env)
	genURL := env.ts.URL + "/api/chats/" + strconv.FormatUint(chatID, 10) + "/generate"

	// Non-streaming upstream error maps to 502 upstream_error with secret redacted.
	env.chat.SetRunFunc(func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, 1)
		ch <- llm.Event{Kind: llm.EventError, Err: errors.New("upstream boom sk-caller-secret-88")}
		close(ch)
		return ch, nil
	})
	code, body := doJSON(t, env.client, http.MethodPost, genURL, map[string]any{
		"mode":       "raw",
		"user_input": "hello",
		"custom_api": map[string]any{
			"apiurl": "https://example.com/v1",
			"key":    "sk-caller-secret-88",
			"model":  "m1",
		},
	})
	if code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502, body = %s", code, body)
	}
	if !strings.Contains(string(body), "upstream_error") {
		t.Fatalf("expected upstream_error code in response, got %s", body)
	}
	if strings.Contains(string(body), "sk-caller-secret-88") {
		t.Fatalf("secret leaked in 502 response: %s", body)
	}

	// Oversized request body (>20 MiB) is rejected with 413.
	big := make([]byte, (20<<20)+1024)
	for i := range big {
		big[i] = 'a'
	}
	payload := append(append([]byte(`{"mode":"raw","user_input":"`), big...), []byte(`"}`)...)
	resp, err := env.client.Post(genURL, "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("POST oversized: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d, want 413", resp.StatusCode)
	}
}
