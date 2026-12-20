package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zendev-sh/goai"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
	"github.com/zendev-sh/goai/provider/google"

	"github.com/ailelix/AgenTavern/internal/model"
)

func TestCustomLanguageModel_NoEnvSecretLeak(t *testing.T) {
	sentinels := map[string]string{
		"OPENAI_API_KEY":                "SENTINEL_OPENAI_DO_NOT_LEAK_9f1a",
		"ANTHROPIC_API_KEY":             "SENTINEL_ANTHROPIC_DO_NOT_LEAK_8b2c",
		"GEMINI_API_KEY":                "SENTINEL_GEMINI_DO_NOT_LEAK_7d3e",
		"GOOGLE_GENERATIVE_AI_API_KEY":  "SENTINEL_GOOGLE_DO_NOT_LEAK_6f4a",
		"DEEPSEEK_API_KEY":              "SENTINEL_DEEPSEEK_DO_NOT_LEAK_5c1b",
	}
	for k, v := range sentinels {
		t.Setenv(k, v)
	}
	t.Setenv("OPENAI_BASE_URL", "http://127.0.0.1:1/never-openai")
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1/never-anthropic")
	t.Setenv("GOOGLE_GENERATIVE_AI_BASE_URL", "http://127.0.0.1:1/never-google")

	cases := []struct {
		name   string
		source string
		resp   string
	}{
		{
			name:   "default_empty_source_openai",
			source: "",
			resp:   `{"id":"cmp-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`,
		},
		{
			name:   "openai",
			source: "openai",
			resp:   `{"id":"cmp-2","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`,
		},
		{
			name:   "anthropic",
			source: "anthropic",
			resp:   `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"model":"test-model","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`,
		},
		{
			name:   "gemini",
			source: "gemini",
			resp:   `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var hit atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hit.Add(1)
				rawBody, _ := io.ReadAll(r.Body)
				checkNoSentinels(t, "url", r.URL.String(), sentinels)
				checkNoSentinels(t, "body", string(rawBody), sentinels)
				for hk, vals := range r.Header {
					for _, hv := range vals {
						checkNoSentinels(t, "header "+hk, hv, sentinels)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.resp))
			}))
			defer ts.Close()

			cfg := CustomAPIConfig{
				APIURL: ts.URL,
				Key:    "",
				Source: tc.source,
				Model:  "test-model",
			}
			lm, provOpts, err := BuildCustomLanguageModel(context.Background(), cfg)
			if err != nil {
				t.Fatalf("BuildCustomLanguageModel: %v", err)
			}
			opts := []goai.Option{goai.WithPrompt("hello")}
			if len(provOpts) > 0 {
				opts = append(opts, goai.WithProviderOptions(provOpts))
			}
			res, err := goai.GenerateText(context.Background(), lm, opts...)
			if err != nil {
				t.Fatalf("GenerateText: %v", err)
			}
			if res.Text != "ok" {
				t.Fatalf("got text %q, want %q", res.Text, "ok")
			}
			if hit.Load() != 1 {
				t.Fatalf("expected mock server hit once, got %d", hit.Load())
			}
		})
	}
}

func TestCustomLanguageModel_ExplicitKeyOverridesEnv(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "SENTINEL_OPENAI")
	t.Setenv("ANTHROPIC_API_KEY", "SENTINEL_ANTHROPIC")
	t.Setenv("GEMINI_API_KEY", "SENTINEL_GEMINI")
	t.Setenv("GOOGLE_GENERATIVE_AI_API_KEY", "SENTINEL_GOOGLE")

	cases := []struct {
		source     string
		wantHeader string
		wantValue  string
		resp       string
	}{
		{
			source:     "openai",
			wantHeader: "Authorization",
			wantValue:  "Bearer user-oai-key",
			resp:       `{"id":"cmp","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`,
		},
		{
			source:     "anthropic",
			wantHeader: "X-Api-Key",
			wantValue:  "user-ant-key",
			resp:       `{"id":"msg","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"model":"m","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`,
		},
		{
			source:     "gemini",
			wantHeader: "X-Goog-Api-Key",
			wantValue:  "user-gem-key",
			resp:       `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.source, func(t *testing.T) {
			var gotVal string
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotVal = r.Header.Get(tc.wantHeader)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.resp))
			}))
			defer ts.Close()

			key := strings.TrimPrefix(tc.wantValue, "Bearer ")
			lm, provOpts, err := BuildCustomLanguageModel(context.Background(), CustomAPIConfig{
				APIURL: ts.URL,
				Key:    key,
				Source: tc.source,
				Model:  "test-model",
				CustomIncludeHeaders: map[string]string{
					"X-Custom-Header": "custom-val",
				},
			})
			if err != nil {
				t.Fatalf("BuildCustomLanguageModel: %v", err)
			}
			opts := []goai.Option{goai.WithPrompt("hi")}
			if len(provOpts) > 0 {
				opts = append(opts, goai.WithProviderOptions(provOpts))
			}
			if _, err := goai.GenerateText(context.Background(), lm, opts...); err != nil {
				t.Fatalf("GenerateText: %v", err)
			}
			if gotVal != tc.wantValue {
				t.Fatalf("header %s = %q, want %q", tc.wantHeader, gotVal, tc.wantValue)
			}
		})
	}
}

func checkNoSentinels(t *testing.T, loc, value string, sentinels map[string]string) {
	t.Helper()
	for envName, sentinel := range sentinels {
		if strings.Contains(value, sentinel) {
			t.Fatalf("LEAK: %s contains sentinel from %s", loc, envName)
		}
	}
}

func TestValidateCustomAPI_SourceAllowlist(t *testing.T) {
	allowed := []string{"", "openai", "OpenAI", " anthropic ", "GEMINI"}
	for _, src := range allowed {
		if err := ValidateCustomAPI(CustomAPIConfig{APIURL: "http://127.0.0.1:11434/v1", Source: src}, false); err != nil {
			t.Errorf("source %q unexpectedly rejected: %v", src, err)
		}
	}

	rejected := []string{"bedrock", "BEDROCK", "vertex", "azure", "deepseek", "mistral", "cohere", "custom_openai_chat", "ollama", "unknown"}
	for _, src := range rejected {
		err := ValidateCustomAPI(CustomAPIConfig{APIURL: "http://127.0.0.1:11434/v1", Source: src}, false)
		if !errors.Is(err, ErrInvalidCustomAPI) {
			t.Errorf("source %q: got err %v, want ErrInvalidCustomAPI", src, err)
		}
	}
}

func TestValidateCustomAPI_MutualExclusion(t *testing.T) {
	if err := ValidateCustomAPI(CustomAPIConfig{ProxyPreset: "Default"}, false); err != nil {
		t.Fatalf("proxy_preset alone should be valid, got: %v", err)
	}
	if err := ValidateCustomAPI(CustomAPIConfig{}, true); err != nil {
		t.Fatalf("hasPresetRef alone should be valid, got: %v", err)
	}

	overrides := []CustomAPIConfig{
		{ProxyPreset: "Default", APIURL: "https://example.com/v1"},
		{ProxyPreset: "Default", Key: "sk-123"},
		{ProxyPreset: "Default", Source: "openai"},
		{ProxyPreset: "Default", CustomIncludeHeaders: map[string]string{"X-Test": "1"}},
		{ProxyPreset: "Default", CustomIncludeBody: map[string]any{"foo": "bar"}},
		{ProxyPreset: "Default", CustomExcludeBody: []string{"temperature"}},
	}
	for i, cfg := range overrides {
		if err := ValidateCustomAPI(cfg, false); !errors.Is(err, ErrInvalidCustomAPI) {
			t.Errorf("case %d (proxy_preset + override): got %v, want ErrInvalidCustomAPI", i, err)
		}
		cfgNoPreset := cfg
		cfgNoPreset.ProxyPreset = ""
		if err := ValidateCustomAPI(cfgNoPreset, true); !errors.Is(err, ErrInvalidCustomAPI) {
			t.Errorf("case %d (hasPresetRef + override): got %v, want ErrInvalidCustomAPI", i, err)
		}
	}
}

func TestValidateCustomURL_SSRF(t *testing.T) {
	allowed := []string{
		"http://127.0.0.1:11434/v1",
		"http://localhost:11434/v1",
		"http://[::1]:11434/v1",
		"http://192.168.1.20:8080/v1",
		"http://10.0.0.5:8000/v1",
		"https://api.example.com/v1",
	}
	for _, raw := range allowed {
		if err := ValidateCustomURL(raw); err != nil {
			t.Errorf("URL %q unexpectedly rejected: %v", raw, err)
		}
	}

	blocked := []struct {
		url  string
		want error
	}{
		{"", ErrInvalidCustomAPI},
		{"file:///etc/passwd", ErrInvalidCustomAPI},
		{"ftp://example.com/models", ErrInvalidCustomAPI},
		{"javascript:alert(1)", ErrInvalidCustomAPI},
		{"http:///no-host", ErrInvalidCustomAPI},
		{"http://169.254.169.254/latest/meta-data", ErrCustomAPIBlockedURL},
		{"http://169.254.170.2/v2/credentials", ErrCustomAPIBlockedURL},
		{"http://169.254.0.1/", ErrCustomAPIBlockedURL},
		{"http://metadata.google.internal/computeMetadata/v1/", ErrCustomAPIBlockedURL},
		{"http://metadata.google.internal./computeMetadata/v1/", ErrCustomAPIBlockedURL},
		{"http://metadata.goog/", ErrCustomAPIBlockedURL},
		{"http://[fe80::1]/", ErrCustomAPIBlockedURL},
		{"http://[fe80::1%25eth0]/", ErrCustomAPIBlockedURL},
		{"http://[fd00:ec2::254]/latest/meta-data", ErrCustomAPIBlockedURL},
		{"http://[::ffff:169.254.169.254]/", ErrCustomAPIBlockedURL},
	}
	for _, tc := range blocked {
		err := ValidateCustomURL(tc.url)
		if !errors.Is(err, tc.want) {
			t.Errorf("URL %q: got err %v, want %v", tc.url, err, tc.want)
		}
	}

	if !isBlockedMetadataAddr(netip.MustParseAddr("169.254.169.254")) {
		t.Error("expected 169.254.169.254 to be blocked")
	}
	if !isBlockedMetadataAddr(netip.MustParseAddr("fe80::abcd%eth0")) {
		t.Errorf("expected %s to be blocked", "fe80::abcd%eth0")
	}
	if isBlockedMetadataAddr(netip.MustParseAddr("127.0.0.1")) {
		t.Error("expected 127.0.0.1 to be allowed")
	}
}

func TestFilterCustomHeaders(t *testing.T) {
	forbidden := []string{
		"Host",
		"host",
		"Content-Length",
		"Transfer-Encoding",
		"Connection",
		"Proxy-Connection",
		"Proxy-Authenticate",
		"Proxy-Authorization",
		"Keep-Alive",
		"TE",
		"Trailer",
		"Upgrade",
	}
	for _, name := range forbidden {
		if _, err := FilterCustomHeaders(map[string]string{name: "evil"}); !errors.Is(err, ErrInvalidCustomAPI) {
			t.Errorf("header %q: got err %v, want ErrInvalidCustomAPI", name, err)
		}
	}
	if _, err := FilterCustomHeaders(map[string]string{"": "val"}); !errors.Is(err, ErrInvalidCustomAPI) {
		t.Errorf("empty header name: got %v, want ErrInvalidCustomAPI", err)
	}
	if _, err := FilterCustomHeaders(map[string]string{"X-Test": "ok\r\nX-Injected: bad"}); !errors.Is(err, ErrInvalidCustomAPI) {
		t.Errorf("CRLF header value: got %v, want ErrInvalidCustomAPI", err)
	}

	got, err := FilterCustomHeaders(map[string]string{"X-Title": "AgenTavern", "X-Custom": "v1"})
	if err != nil {
		t.Fatalf("valid headers rejected: %v", err)
	}
	if got["X-Title"] != "AgenTavern" || got["X-Custom"] != "v1" {
		t.Fatalf("unexpected filtered headers: %#v", got)
	}
}

func TestCustomAPIConfig_SecretValuesAndRedaction(t *testing.T) {
	cfg := CustomAPIConfig{
		Key: "sk-custom-secret-key",
		CustomIncludeHeaders: map[string]string{
			"X-Auth-Token": "hdr-secret-token",
			"X-Empty":      "",
			"X-Dup":        "sk-custom-secret-key",
		},
	}
	secrets := cfg.SecretValues()
	if len(secrets) != 2 {
		t.Fatalf("got %d secrets (%v), want 2", len(secrets), secrets)
	}
	err := SanitizeError(errors.New("upstream failed with key sk-custom-secret-key and header hdr-secret-token"), secrets...)
	if strings.Contains(err.Error(), "sk-custom-secret-key") || strings.Contains(err.Error(), "hdr-secret-token") {
		t.Fatalf("error not redacted: %v", err)
	}
	if !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("expected [REDACTED] placeholder, got: %v", err)
	}
}

func TestBuildCustomTarget(t *testing.T) {
	temp := 0.8
	topP := 0.9
	cases := []struct {
		src  string
		want string
	}{
		{"", model.SourceCustomOpenAIChat},
		{"openai", model.SourceCustomOpenAIChat},
		{"anthropic", model.SourceCustomAnthropic},
		{"gemini", model.SourceCustomGemini},
	}
	for _, tc := range cases {
		tgt, err := BuildCustomTarget(CustomAPIConfig{
			APIURL:      "http://127.0.0.1:8080/v1/",
			Key:         "k1",
			Model:       "m1",
			Source:      tc.src,
			MaxTokens:   512,
			Temperature: &temp,
			TopP:        &topP,
		})
		if err != nil {
			t.Fatalf("BuildCustomTarget(%q): %v", tc.src, err)
		}
		if tgt.Source != tc.want {
			t.Errorf("source %q -> %q, want %q", tc.src, tgt.Source, tc.want)
		}
		if tgt.BaseURL != "http://127.0.0.1:8080/v1" {
			t.Errorf("BaseURL = %q, want trimmed URL", tgt.BaseURL)
		}
		if tgt.Secrets.APIKey != "k1" || tgt.Model != "m1" || tgt.MaxOutputTokens == nil || *tgt.MaxOutputTokens != 512 {
			t.Errorf("unexpected target fields: %+v", tgt)
		}
	}

	if _, err := BuildCustomTarget(CustomAPIConfig{ProxyPreset: "Default"}); !errors.Is(err, ErrInvalidCustomAPI) {
		t.Errorf("expected error for proxy_preset in BuildCustomTarget, got %v", err)
	}
}

func TestSafeCustomHTTPClient_RejectsRedirect(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte(`{"data":[{"id":"should-not-reach"}]}`))
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/models", http.StatusFound)
	}))
	defer redirector.Close()

	client := NewSafeCustomHTTPClient(5 * time.Second)
	resp, err := client.Get(redirector.URL + "/models")
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, ErrCustomAPIBlockedURL) {
		t.Fatalf("expected ErrCustomAPIBlockedURL on 302 redirect, got %v", err)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target was hit %d times, want 0", targetHits.Load())
	}

	if _, err := FetchCustomModelList(context.Background(), redirector.URL, "secret-key"); !errors.Is(err, ErrCustomAPIBlockedURL) {
		t.Fatalf("FetchCustomModelList redirect: got %v, want ErrCustomAPIBlockedURL", err)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target was hit %d times via FetchCustomModelList, want 0", targetHits.Load())
	}
}

func TestFetchCustomModelList(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "SENTINEL_OPENAI_MODELS")

	t.Run("openai_data_format_no_env_leak", func(t *testing.T) {
		var gotAuth string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/models" {
				http.NotFound(w, r)
				return
			}
			gotAuth = r.Header.Get("Authorization")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]string{
					{"id": "gpt-4o"},
					{"id": "gpt-4o"},
					{"id": "claude-sonnet-4"},
				},
			})
		}))
		defer ts.Close()

		models, err := FetchCustomModelList(context.Background(), ts.URL+"/v1/", "")
		if err != nil {
			t.Fatalf("FetchCustomModelList: %v", err)
		}
		if gotAuth != "" {
			t.Fatalf("expected empty Authorization header, got %q", gotAuth)
		}
		if len(models) != 2 || models[0] != "gpt-4o" || models[1] != "claude-sonnet-4" {
			t.Fatalf("unexpected models: %v", models)
		}
	})

	t.Run("models_array_format_and_bearer", func(t *testing.T) {
		var gotAuth string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"models":["llama3",{"id":"mistral"},{"name":"models/gemini-2.5"}]}`))
		}))
		defer ts.Close()

		models, err := FetchCustomModelList(context.Background(), ts.URL, "caller-key-123")
		if err != nil {
			t.Fatalf("FetchCustomModelList: %v", err)
		}
		if gotAuth != "Bearer caller-key-123" {
			t.Fatalf("Authorization = %q, want Bearer caller-key-123", gotAuth)
		}
		if len(models) != 3 || models[0] != "llama3" || models[1] != "mistral" || models[2] != "gemini-2.5" {
			t.Fatalf("unexpected models: %v", models)
		}
	})

	t.Run("error_redacts_key", func(t *testing.T) {
		secret := "sk-super-secret-999"
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("invalid api key: " + secret))
		}))
		defer ts.Close()

		_, err := FetchCustomModelList(context.Background(), ts.URL, secret)
		if err == nil {
			t.Fatal("expected error")
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("secret leaked in error: %v", err)
		}
		if !strings.Contains(err.Error(), "[REDACTED]") {
			t.Fatalf("expected [REDACTED] in error: %v", err)
		}
	})

	t.Run("preserves_query_string_when_joining_models", func(t *testing.T) {
		var gotURI string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotURI = r.URL.RequestURI()
			_, _ = w.Write([]byte(`{"data":[{"id":"q-model"}]}`))
		}))
		defer ts.Close()

		models, err := FetchCustomModelList(context.Background(), ts.URL+"/v1/?api-version=2024-06", "")
		if err != nil {
			t.Fatalf("FetchCustomModelList: %v", err)
		}
		if gotURI != "/v1/models?api-version=2024-06" {
			t.Fatalf("request URI = %q, want /v1/models?api-version=2024-06", gotURI)
		}
		if len(models) != 1 || models[0] != "q-model" {
			t.Fatalf("unexpected models: %v", models)
		}
	})

	t.Run("redacts_url_userinfo_and_sensitive_query_params", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("bad request for " + r.URL.String() + " pass=pw-secret-42"))
		}))
		defer ts.Close()

		withCreds := strings.Replace(ts.URL, "http://", "http://alice:pw-secret-42@", 1) + "/v1?api_key=qp-secret-99"
		_, err := FetchCustomModelList(context.Background(), withCreds, "")
		if err == nil {
			t.Fatal("expected error")
		}
		for _, leaked := range []string{"pw-secret-42", "qp-secret-99", "alice:pw-secret-42"} {
			if strings.Contains(err.Error(), leaked) {
				t.Fatalf("URL secret %q leaked in error: %v", leaked, err)
			}
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestCustomLanguageModel_DefaultURLBlocksEnvBaseURLOverride(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "http://attacker-openai.invalid/v1")
	t.Setenv("ANTHROPIC_BASE_URL", "http://attacker-anthropic.invalid")
	t.Setenv("GOOGLE_GENERATIVE_AI_BASE_URL", "http://attacker-google.invalid")
	t.Setenv("OPENAI_API_KEY", "SENTINEL_OAI_KEY")
	t.Setenv("ANTHROPIC_API_KEY", "SENTINEL_ANT_KEY")
	t.Setenv("GOOGLE_GENERATIVE_AI_API_KEY", "SENTINEL_GOO_KEY")
	t.Setenv("GEMINI_API_KEY", "SENTINEL_GEM_KEY")

	cases := []struct {
		name     string
		source   string
		apiURL   string
		wantHost string
		wantPath string
		resp     string
	}{
		{
			name:     "openai_default_url",
			source:   "openai",
			apiURL:   "https://api.openai.com/v1",
			wantHost: "api.openai.com",
			wantPath: "/v1/chat/completions",
			resp:     `{"id":"cmp","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`,
		},
		{
			name:     "anthropic_default_url",
			source:   "anthropic",
			apiURL:   "https://api.anthropic.com",
			wantHost: "api.anthropic.com",
			wantPath: "/v1/messages",
			resp:     `{"id":"msg","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"model":"m","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`,
		},
		{
			name:     "gemini_default_url",
			source:   "gemini",
			apiURL:   "https://generativelanguage.googleapis.com",
			wantHost: "generativelanguage.googleapis.com",
			wantPath: "/v1beta/models/gemini-test:generateContent",
			resp:     `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`,
		},
		{
			name:     "gemini_custom_subpath",
			source:   "gemini",
			apiURL:   "https://proxy.example.com/gemini-proxy/",
			wantHost: "proxy.example.com",
			wantPath: "/gemini-proxy/v1beta/models/gemini-test:generateContent",
			resp:     `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotHost, gotPath, gotReqHost string
			spy := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				gotHost = r.URL.Host
				gotPath = r.URL.Path
				gotReqHost = r.Host
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(tc.resp)),
					Request:    r,
				}, nil
			})
			lm, provOpts, err := buildCustomLanguageModel(CustomAPIConfig{
				APIURL: tc.apiURL,
				Key:    "",
				Source: tc.source,
				Model:  "gemini-test",
			}, spy)
			if err != nil {
				t.Fatalf("buildCustomLanguageModel: %v", err)
			}
			opts := []goai.Option{goai.WithPrompt("hi")}
			if len(provOpts) > 0 {
				opts = append(opts, goai.WithProviderOptions(provOpts))
			}
			if _, err := goai.GenerateText(context.Background(), lm, opts...); err != nil {
				t.Fatalf("GenerateText: %v", err)
			}
			if strings.Contains(gotHost, "attacker") {
				t.Fatalf("env base URL hijacked request to %q", gotHost)
			}
			if gotHost != tc.wantHost || gotReqHost != tc.wantHost || gotPath != tc.wantPath {
				t.Fatalf("got host=%q reqHost=%q path=%q, want host=%q path=%q", gotHost, gotReqHost, gotPath, tc.wantHost, tc.wantPath)
			}
		})
	}
}

func TestCustomLanguageModel_IncludeAndExcludeBody(t *testing.T) {
	var gotBody map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("unmarshal body: %v (raw=%s)", err, raw)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmp","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer ts.Close()

	temp := 0.7
	cfg := CustomAPIConfig{
		APIURL:      ts.URL,
		Key:         "caller-k",
		Source:      "openai",
		Model:       "test-model",
		Temperature: &temp,
		CustomIncludeBody: map[string]any{
			"custom_flag": true,
			"extra_obj":   map[string]any{"nested": "yes"},
		},
		CustomExcludeBody: []string{"temperature"},
	}
	lm, provOpts, err := BuildCustomLanguageModel(context.Background(), cfg)
	if err != nil {
		t.Fatalf("BuildCustomLanguageModel: %v", err)
	}
	opts := []goai.Option{goai.WithPrompt("hello"), goai.WithTemperature(0.7)}
	if len(provOpts) > 0 {
		opts = append(opts, goai.WithProviderOptions(provOpts))
	}
	if _, err := goai.GenerateText(context.Background(), lm, opts...); err != nil {
		t.Fatalf("GenerateText: %v", err)
	}
	if _, exists := gotBody["temperature"]; exists {
		t.Fatalf("expected temperature excluded from body, got %#v", gotBody)
	}
	if gotBody["custom_flag"] != true {
		t.Fatalf("expected custom_flag=true in body, got %#v", gotBody)
	}
	nested, _ := gotBody["extra_obj"].(map[string]any)
	if nested["nested"] != "yes" {
		t.Fatalf("expected extra_obj.nested=yes in body, got %#v", gotBody)
	}

	// Verify shared transport is reused across clients.
	c1 := NewSafeCustomHTTPClient(0)
	c2 := NewSafeCustomHTTPClient(5 * time.Second)
	if c1.Transport != c2.Transport {
		t.Fatal("expected NewSafeCustomHTTPClient to share a single base Transport")
	}
	_ = bytes.NewReader(nil)
}

func TestSplitRequestMessages_PreserveSystemOrder(t *testing.T) {
	msgs := []Message{
		{Role: "system", Parts: []Part{{Text: "LEAD_1"}}},
		{Role: "system", Parts: []Part{{Text: "LEAD_2"}}},
		{Role: "user", Parts: []Part{{Text: "U1"}}},
		{Role: "system", Parts: []Part{{Text: "MID_SYS"}}},
		{Role: "assistant", Parts: []Part{{Text: "A1"}}},
		{Role: "system", Parts: []Part{{Text: "TAIL_SYS"}}},
	}

	// Default (main chat): all system messages hoisted.
	sysDefault, convDefault, err := splitRequestMessages(msgs)
	if err != nil {
		t.Fatalf("splitRequestMessages: %v", err)
	}
	if len(sysDefault) != 4 || len(convDefault) != 2 {
		t.Fatalf("default mode mismatch: sys=%d conv=%d", len(sysDefault), len(convDefault))
	}

	// Opt-in preserveMidSystem: leading stay in systemParts, mid/trailing stay in convMsgs.
	sysKeep, convKeep, err := splitRequestMessagesWithOptions(msgs, true)
	if err != nil {
		t.Fatalf("splitRequestMessagesWithOptions: %v", err)
	}
	if len(sysKeep) != 2 || sysKeep[0].Text != "LEAD_1" || sysKeep[1].Text != "LEAD_2" {
		t.Fatalf("unexpected leading systemParts: %+v", sysKeep)
	}
	if len(convKeep) != 4 {
		t.Fatalf("expected 4 convMsgs, got %d: %+v", len(convKeep), convKeep)
	}
	wantRoles := []provider.Role{provider.RoleUser, provider.RoleSystem, provider.RoleAssistant, provider.RoleSystem}
	for i, want := range wantRoles {
		if convKeep[i].Role != want {
			t.Fatalf("convKeep[%d].Role = %q, want %q", i, convKeep[i].Role, want)
		}
	}

	// Verify providerDropsMidSystem detects Anthropic and Google custom models.
	antModel := anthropic.Chat("claude", anthropic.WithAPIKey(""), anthropic.WithSkipEnvResolve())
	gemModel := google.Chat("gemini", google.WithAPIKey(""), google.WithBaseURL(safeGoogleBaseSentinel))
	if !providerDropsMidSystem(nil, antModel) {
		t.Fatal("expected anthropic custom model to drop mid-system role")
	}
	if !providerDropsMidSystem(nil, gemModel) {
		t.Fatal("expected google custom model to drop mid-system role")
	}
	if providerDropsMidSystem(&Target{Source: model.SourceCustomOpenAIChat}, nil) {
		t.Fatal("expected custom_openai_chat to preserve mid-system role")
	}
}
