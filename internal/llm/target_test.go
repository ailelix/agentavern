package llm

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
)

func floatPtr(v float64) *float64 { return &v }
func intPtr(v int) *int           { return &v }

func TestResolveTarget(t *testing.T) {
	tests := []struct {
		name  string
		prov  *model.Provider
		prof  *model.ModelProfile
		cm    *model.CatalogModel
		check func(t *testing.T, got *Target)
	}{
		{
			name: "nil catalog keeps params as-is and omits unset ones",
			prov: &model.Provider{Type: "openai_chat", BaseURL: "https://api.example.com", APIKey: "sk-1"},
			prof: &model.ModelProfile{
				ModelID:         "custom-model",
				Temperature:     floatPtr(0.7),
				ReasoningEffort: "high",
			},
			cm: nil,
			check: func(t *testing.T, got *Target) {
				if got.Type != "openai_chat" || got.Model != "custom-model" || got.Dialect != "" {
					t.Fatalf("unexpected basics: %+v", got)
				}
				if got.Temperature == nil || *got.Temperature != 0.7 {
					t.Fatalf("Temperature = %v, want 0.7", got.Temperature)
				}
				if got.TopP != nil || got.MaxOutputTokens != nil {
					t.Fatalf("expected nil TopP and MaxOutputTokens, got %v / %v", got.TopP, got.MaxOutputTokens)
				}
				if got.ReasoningEffort != "high" {
					t.Fatalf("ReasoningEffort = %q, want high", got.ReasoningEffort)
				}
				if got.Pricing != nil {
					t.Fatalf("expected nil Pricing when catalog is nil, got %+v", got.Pricing)
				}
			},
		},
		{
			name: "interleaved reasoning_content enables deepseek dialect on openai_chat",
			prov: &model.Provider{Type: "openai_chat", APIKey: "sk-ds"},
			prof: &model.ModelProfile{ModelID: "deepseek-reasoner"},
			cm: &model.CatalogModel{
				ProviderID:       "deepseek",
				ModelID:          "deepseek-reasoner",
				Temperature:      true,
				InterleavedField: "reasoning_content",
			},
			check: func(t *testing.T, got *Target) {
				if got.Dialect != "deepseek" {
					t.Fatalf("Dialect = %q, want deepseek", got.Dialect)
				}
			},
		},
		{
			name: "drops temperature when catalog says unsupported",
			prov: &model.Provider{Type: "openai_responses", APIKey: "sk-oai"},
			prof: &model.ModelProfile{ModelID: "o3", Temperature: floatPtr(0.8), TopP: floatPtr(0.9)},
			cm: &model.CatalogModel{
				ModelID:     "o3",
				Temperature: false,
			},
			check: func(t *testing.T, got *Target) {
				if got.Temperature != nil {
					t.Fatalf("expected Temperature to be dropped, got %v", *got.Temperature)
				}
				if got.TopP == nil || *got.TopP != 0.9 {
					t.Fatalf("expected TopP preserved, got %v", got.TopP)
				}
			},
		},
		{
			name: "caps max_output_tokens to catalog output limit",
			prov: &model.Provider{Type: "anthropic", APIKey: "sk-ant"},
			prof: &model.ModelProfile{ModelID: "claude-test", MaxOutputTokens: intPtr(32000)},
			cm: &model.CatalogModel{
				ModelID:     "claude-test",
				Output:      8192,
				Temperature: true,
			},
			check: func(t *testing.T, got *Target) {
				if got.MaxOutputTokens == nil || *got.MaxOutputTokens != 8192 {
					t.Fatalf("MaxOutputTokens = %v, want 8192", got.MaxOutputTokens)
				}
			},
		},
		{
			name: "drops reasoning_effort not in catalog options",
			prov: &model.Provider{Type: "openai_chat", APIKey: "sk-1"},
			prof: &model.ModelProfile{ModelID: "gpt-x", ReasoningEffort: "max"},
			cm: &model.CatalogModel{
				ModelID:          "gpt-x",
				Temperature:      true,
				ReasoningOptions: []string{"low", "medium", "high"},
			},
			check: func(t *testing.T, got *Target) {
				if got.ReasoningEffort != "" {
					t.Fatalf("expected unsupported ReasoningEffort dropped, got %q", got.ReasoningEffort)
				}
			},
		},
		{
			name: "keeps supported reasoning_effort and copies pricing",
			prov: &model.Provider{Type: "deepseek", APIKey: "sk-1"},
			prof: &model.ModelProfile{ModelID: "deepseek-v4-flash", ReasoningEffort: "high"},
			cm: &model.CatalogModel{
				ModelID:          "deepseek-v4-flash",
				Temperature:      true,
				ReasoningOptions: []string{"low", "high", "max"},
				CostInput:        floatPtr(0.15),
				CostOutput:       floatPtr(0.6),
				CostReasoning:    floatPtr(0.6),
				CostCacheRead:    floatPtr(0.003),
			},
			check: func(t *testing.T, got *Target) {
				if got.ReasoningEffort != "high" {
					t.Fatalf("ReasoningEffort = %q, want high", got.ReasoningEffort)
				}
				if got.Pricing == nil ||
					got.Pricing.Input == nil || *got.Pricing.Input != 0.15 ||
					got.Pricing.Output == nil || *got.Pricing.Output != 0.6 ||
					got.Pricing.Reasoning == nil || *got.Pricing.Reasoning != 0.6 ||
					got.Pricing.CacheRead == nil || *got.Pricing.CacheRead != 0.003 ||
					got.Pricing.CacheWrite != nil {
					t.Fatalf("unexpected Pricing: %+v", got.Pricing)
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Resolve(tc.prov, tc.prof, tc.cm)
			tc.check(t, got)
		})
	}
}

func TestListModels(t *testing.T) {
	ctx := context.Background()

	t.Run("openai models", func(t *testing.T) {
		var gotAuth, gotPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"gpt-4o"},{"id":"o3"}]}`)
		}))
		defer srv.Close()

		got, err := ListModels(ctx, &model.Provider{
			Type:    "openai_chat",
			BaseURL: srv.URL,
			APIKey:  "sk-oai-key",
		})
		if err != nil {
			t.Fatalf("ListModels error: %v", err)
		}
		if gotPath != "/models" || gotAuth != "Bearer sk-oai-key" {
			t.Fatalf("unexpected request path=%q auth=%q", gotPath, gotAuth)
		}
		if !slices.Equal(got, []string{"gpt-4o", "o3"}) {
			t.Fatalf("got %v, want [gpt-4o o3]", got)
		}
	})

	t.Run("anthropic models", func(t *testing.T) {
		var gotKey, gotVer, gotPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotKey = r.Header.Get("x-api-key")
			gotVer = r.Header.Get("anthropic-version")
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"claude-sonnet-4"},{"id":"claude-haiku-4-5"}]}`)
		}))
		defer srv.Close()

		got, err := ListModels(ctx, &model.Provider{
			Type:    "anthropic",
			BaseURL: srv.URL,
			APIKey:  "sk-ant-key",
		})
		if err != nil {
			t.Fatalf("ListModels error: %v", err)
		}
		if gotPath != "/v1/models" || gotKey != "sk-ant-key" || gotVer != "2023-06-01" {
			t.Fatalf("unexpected request path=%q key=%q ver=%q", gotPath, gotKey, gotVer)
		}
		if !slices.Equal(got, []string{"claude-haiku-4-5", "claude-sonnet-4"}) && !slices.Equal(got, []string{"claude-sonnet-4", "claude-haiku-4-5"}) {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("401 redacts api key", func(t *testing.T) {
		const secret = "sk-very-secret-401-token"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"bad key `+secret+`"}`)
		}))
		defer srv.Close()

		_, err := ListModels(ctx, &model.Provider{
			Type:    "openai_chat",
			BaseURL: srv.URL,
			APIKey:  secret,
		})
		if err == nil {
			t.Fatal("expected error on 401")
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("API key leaked in error: %v", err)
		}
	})
}
