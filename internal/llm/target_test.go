package llm

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zendev-sh/goai"
	"github.com/zendev-sh/goai/provider"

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
			prov: &model.Provider{
				Source:  model.SourceCustomOpenAIChat,
				BaseURL: "https://api.example.com",
				Secrets: model.ProviderSecrets{APIKey: "sk-1"},
			},
			prof: &model.ModelProfile{
				ModelID:         "custom-model",
				Temperature:     floatPtr(0.7),
				ReasoningEffort: "high",
			},
			cm: nil,
			check: func(t *testing.T, got *Target) {
				if got.Source != model.SourceCustomOpenAIChat || got.Model != "custom-model" || got.Dialect != "" {
					t.Fatalf("unexpected basics: %+v", got)
				}
				if got.Secrets.APIKey != "sk-1" {
					t.Fatalf("Secrets.APIKey = %q, want sk-1", got.Secrets.APIKey)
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
			name: "interleaved reasoning_content enables deepseek dialect on custom_openai_chat",
			prov: &model.Provider{
				Source:  model.SourceCustomOpenAIChat,
				Secrets: model.ProviderSecrets{APIKey: "sk-ds"},
			},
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
			prov: &model.Provider{
				Source:  model.SourceCustomOpenAIResponses,
				Secrets: model.ProviderSecrets{APIKey: "sk-oai"},
			},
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
			prov: &model.Provider{
				Source:  model.SourceCustomAnthropic,
				Secrets: model.ProviderSecrets{APIKey: "sk-ant"},
			},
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
			prov: &model.Provider{
				Source:  model.SourceCustomOpenAIChat,
				Secrets: model.ProviderSecrets{APIKey: "sk-1"},
			},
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
			name: "keeps a manual reasoning_effort when the catalog lists no options",
			prov: &model.Provider{
				Source:  model.SourceCustomOpenAIChat,
				Secrets: model.ProviderSecrets{APIKey: "sk-1"},
			},
			prof: &model.ModelProfile{ModelID: "relay/x", ReasoningEffort: "medium"},
			cm:   &model.CatalogModel{ModelID: "x", Temperature: true},
			check: func(t *testing.T, got *Target) {
				if got.ReasoningEffort != "medium" {
					t.Fatalf("ReasoningEffort = %q, want the manual medium kept", got.ReasoningEffort)
				}
			},
		},
		{
			name: "keeps supported reasoning_effort and copies pricing",
			prov: &model.Provider{
				Source:  model.SourceDeepSeek,
				Secrets: model.ProviderSecrets{APIKey: "sk-1"},
			},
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
			Source:  model.SourceCustomOpenAIChat,
			BaseURL: srv.URL,
			Secrets: model.ProviderSecrets{APIKey: "sk-oai-key"},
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
			Source:  model.SourceCustomAnthropic,
			BaseURL: srv.URL,
			Secrets: model.ProviderSecrets{APIKey: "sk-ant-key"},
		})
		if err != nil {
			t.Fatalf("ListModels error: %v", err)
		}
		if gotPath != "/v1/models" || gotKey != "sk-ant-key" || gotVer != "2023-06-01" {
			t.Fatalf("unexpected request path=%q key=%q ver=%q", gotPath, gotKey, gotVer)
		}
		if !slices.Equal(got, []string{"claude-sonnet-4", "claude-haiku-4-5"}) {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("cohere models", func(t *testing.T) {
		var gotAuth, gotURI string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotURI = r.URL.RequestURI()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"models":[{"name":"command-a-03-2025"},{"name":"command-a-03-2025"},{"name":"command-r-plus"},{"name":""}]}`)
		}))
		defer srv.Close()

		got, err := ListModels(ctx, &model.Provider{
			Source:  model.SourceCohere,
			BaseURL: srv.URL,
			Secrets: model.ProviderSecrets{APIKey: "cohere-key"},
		})
		if err != nil {
			t.Fatalf("ListModels error: %v", err)
		}
		if gotURI != "/v1/models?endpoint=chat" || gotAuth != "Bearer cohere-key" {
			t.Fatalf("unexpected request uri=%q auth=%q", gotURI, gotAuth)
		}
		if !slices.Equal(got, []string{"command-a-03-2025", "command-r-plus"}) {
			t.Fatalf("got %v, want [command-a-03-2025 command-r-plus]", got)
		}
	})

	t.Run("unsupported catalog-backed sources return ErrRemoteModelListUnsupported", func(t *testing.T) {
		for _, src := range []string{
			model.SourceBedrock,
			model.SourceAzure,
			model.SourceVertex,
			model.SourceMiniMax,
			model.SourcePerplexity,
			model.SourceCloudflare,
		} {
			_, err := ListModels(ctx, &model.Provider{Source: src})
			if !errors.Is(err, ErrRemoteModelListUnsupported) {
				t.Fatalf("source %q: err = %v, want ErrRemoteModelListUnsupported", src, err)
			}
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
			Source:  model.SourceCustomOpenAIChat,
			BaseURL: srv.URL,
			Secrets: model.ProviderSecrets{APIKey: secret},
		})
		if err == nil {
			t.Fatal("expected error on 401")
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("API key leaked in error: %v", err)
		}
	})
}

func TestSanitizeSecrets(t *testing.T) {
	saJSON := `{"type":"service_account","private_key_id":"key-id-999","private_key":"-----BEGIN PRIVATE KEY-----\nSECRETKEYDATA\n-----END PRIVATE KEY-----\n"}`
	target := &Target{
		Secrets: model.ProviderSecrets{
			APIKey:             "sk-api-secret",
			SecretAccessKey:    "aws-secret-access-key",
			SessionToken:       "aws-session-token",
			BearerToken:        "bedrock-bearer-token",
			ServiceAccountJSON: saJSON,
		},
	}

	secrets := target.SecretValues()
	msg := "failed with api=sk-api-secret aws=aws-secret-access-key sess=aws-session-token bearer=bedrock-bearer-token pk=-----BEGIN PRIVATE KEY-----\nSECRETKEYDATA\n-----END PRIVATE KEY-----\n json=" + saJSON
	sanitized := SanitizeString(msg, secrets...)
	for _, s := range secrets {
		if strings.Contains(sanitized, s) {
			t.Fatalf("secret %q leaked in %q", s, sanitized)
		}
	}
	if !strings.Contains(sanitized, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] marker in %q", sanitized)
	}

	origErr := errors.New("upstream error: -----BEGIN PRIVATE KEY-----\nSECRETKEYDATA\n-----END PRIVATE KEY-----\n")
	errOut := SanitizeError(origErr, secrets...)
	if errOut == nil || strings.Contains(errOut.Error(), "SECRETKEYDATA") {
		t.Fatalf("private_key leaked in SanitizeError: %v", errOut)
	}
	if got := SanitizeError(errors.New("benign error"), secrets...); got.Error() != "benign error" {
		t.Fatalf("unexpected modification to benign error: %v", got)
	}
}

func testServiceAccountJSON(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	raw, err := json.Marshal(map[string]string{
		"type":         "service_account",
		"project_id":   "test-proj",
		"client_email": "bot@test-proj.iam.gserviceaccount.com",
		"private_key":  string(pemBytes),
		"token_uri":    "https://oauth2.googleapis.com/token",
	})
	if err != nil {
		t.Fatalf("Marshal SA JSON: %v", err)
	}
	return string(raw)
}

func TestBuildModelProviders(t *testing.T) {
	ctx := context.Background()

	t.Run("bedrock IAM and Bearer modes with ReasoningConfig and prompt caching", func(t *testing.T) {
		mIAM, pOpts, cache, err := buildModel(ctx, &Target{
			Source: model.SourceBedrock,
			Model:  "anthropic.claude-sonnet-4-20250514-v1:0",
			Config: model.ProviderConfig{
				Region:      "us-west-2",
				AuthMode:    "iam",
				AccessKeyID: "AKIA_TEST",
			},
			Secrets: model.ProviderSecrets{
				SecretAccessKey: "secret-key",
				SessionToken:    "sess-token",
			},
			ReasoningEffort: "medium",
		}, nil)
		if err != nil {
			t.Fatalf("bedrock IAM buildModel error: %v", err)
		}
		if mIAM == nil || mIAM.ModelID() != "anthropic.claude-sonnet-4-20250514-v1:0" {
			t.Fatalf("unexpected model: %v", mIAM)
		}
		if !cache || pOpts != nil {
			t.Fatalf("expected cache=true and nil providerOpts for bedrock, got cache=%v opts=%v", cache, pOpts)
		}

		mBearer, _, cacheBearer, err := buildModel(ctx, &Target{
			Source: model.SourceBedrock,
			Model:  "us.anthropic.claude-sonnet-4-20250514-v1:0",
			Config: model.ProviderConfig{AuthMode: "bearer"},
			Secrets: model.ProviderSecrets{
				BearerToken: "bedrock-bearer",
			},
		}, nil)
		if err != nil {
			t.Fatalf("bedrock bearer buildModel error: %v", err)
		}
		if mBearer == nil || !cacheBearer {
			t.Fatalf("unexpected bearer result: model=%v cache=%v", mBearer, cacheBearer)
		}
	})

	t.Run("azure deployment URLs and Claude vs OpenAI routing", func(t *testing.T) {
		mClaude, pOptsClaude, cacheClaude, err := buildModel(ctx, &Target{
			Source:          model.SourceAzure,
			BaseURL:         "https://example.openai.azure.com",
			Secrets:         model.ProviderSecrets{APIKey: "az-key"},
			Model:           "claude-sonnet-4-5",
			ReasoningEffort: "high",
			Config: model.ProviderConfig{
				DeploymentURLs: true,
				APIVersion:     "2025-01-01-preview",
			},
		}, nil)
		if err != nil {
			t.Fatalf("azure claude buildModel error: %v", err)
		}
		if mClaude == nil || !cacheClaude || pOptsClaude["thinking"] == nil {
			t.Fatalf("expected claude prompt caching & thinking opts, got model=%v cache=%v opts=%v", mClaude, cacheClaude, pOptsClaude)
		}

		mOpenAI, pOptsOAI, cacheOAI, err := buildModel(ctx, &Target{
			Source:          model.SourceAzure,
			BaseURL:         "https://example.openai.azure.com",
			Secrets:         model.ProviderSecrets{APIKey: "az-key"},
			Model:           "gpt-4o",
			ReasoningEffort: "low",
		}, nil)
		if err != nil {
			t.Fatalf("azure openai buildModel error: %v", err)
		}
		if mOpenAI == nil || cacheOAI || pOptsOAI["reasoning_effort"] != "low" {
			t.Fatalf("unexpected azure openai result: model=%v cache=%v opts=%v", mOpenAI, cacheOAI, pOptsOAI)
		}
	})

	t.Run("vertex rejects non-service_account JSON", func(t *testing.T) {
		_, _, _, err := buildModel(ctx, &Target{
			Source:  model.SourceVertex,
			Model:   "gemini-2.5-flash",
			Config:  model.ProviderConfig{AuthMode: "service_account", Project: "p", Location: "us-central1"},
			Secrets: model.ProviderSecrets{ServiceAccountJSON: `{"type":"external_account","audience":"//iam.googleapis.com/foo"}`},
		}, nil)
		if err == nil {
			t.Fatal("expected error for non-service_account credentials JSON")
		}
	})

	t.Run("vertex gemini with custom BaseURL uses WithNativeChatBaseURL and claude routes to AnthropicChat", func(t *testing.T) {
		saJSON := testServiceAccountJSON(t)

		mGem, pOptsGem, cacheGem, err := buildModel(ctx, &Target{
			Source:  model.SourceVertex,
			BaseURL: "https://vertex-proxy.example.com/models",
			Model:   "gemini-2.5-flash",
			Config:  model.ProviderConfig{AuthMode: "service_account", Project: "test-proj", Location: "us-central1"},
			Secrets: model.ProviderSecrets{ServiceAccountJSON: saJSON},
		}, nil)
		if err != nil {
			t.Fatalf("vertex gemini buildModel error: %v", err)
		}
		if cacheGem || pOptsGem != nil {
			t.Fatalf("expected cache=false, opts=nil for vertex gemini, got cache=%v opts=%v", cacheGem, pOptsGem)
		}
		if typeName := reflect.TypeOf(mGem).String(); strings.Contains(typeName, "invalidChatModel") {
			t.Fatalf("vertex gemini with custom BaseURL returned invalidChatModel (%s)", typeName)
		}

		mClaude, pOptsClaude, cacheClaude, err := buildModel(ctx, &Target{
			Source:          model.SourceVertex,
			BaseURL:         "https://vertex-anthropic-proxy.example.com",
			Model:           "claude-sonnet-4@20250514",
			ReasoningEffort: "high",
			Config:          model.ProviderConfig{AuthMode: "service_account", Project: "test-proj", Location: "us-east5"},
			Secrets:         model.ProviderSecrets{ServiceAccountJSON: saJSON},
		}, nil)
		if err != nil {
			t.Fatalf("vertex claude buildModel error: %v", err)
		}
		if mClaude == nil || !cacheClaude || pOptsClaude["thinking"] == nil {
			t.Fatalf("unexpected vertex claude result: model=%v cache=%v opts=%v", mClaude, cacheClaude, pOptsClaude)
		}
	})

	t.Run("minimax intl vs cn endpoint selection", func(t *testing.T) {
		mIntl, optsIntl, cacheIntl, err := buildModel(ctx, &Target{
			Source:          model.SourceMiniMax,
			Model:           "MiniMax-M2.5",
			Config:          model.ProviderConfig{Station: "intl"},
			Secrets:         model.ProviderSecrets{APIKey: "mm-key"},
			ReasoningEffort: "medium",
		}, nil)
		if err != nil {
			t.Fatalf("minimax intl error: %v", err)
		}
		if mIntl == nil || !cacheIntl || optsIntl["thinking"] == nil {
			t.Fatalf("unexpected minimax intl: model=%v cache=%v opts=%v", mIntl, cacheIntl, optsIntl)
		}

		mCN, optsCN, cacheCN, err := buildModel(ctx, &Target{
			Source:  model.SourceMiniMax,
			Model:   "MiniMax-M2.5",
			Config:  model.ProviderConfig{Station: "cn"},
			Secrets: model.ProviderSecrets{APIKey: "mm-key"},
		}, nil)
		if err != nil {
			t.Fatalf("minimax cn error: %v", err)
		}
		if mCN == nil || !cacheCN || optsCN != nil {
			t.Fatalf("unexpected minimax cn: model=%v cache=%v opts=%v", mCN, cacheCN, optsCN)
		}

		// Inspect inner anthropic options.baseURL on minimax chatModel wrapper.
		innerCN := reflect.ValueOf(mCN).Elem().FieldByName("inner").Elem().Elem()
		baseCN := innerCN.FieldByName("opts").FieldByName("baseURL").String()
		if baseCN != "https://api.minimaxi.com/anthropic" {
			t.Fatalf("minimax cn baseURL = %q, want https://api.minimaxi.com/anthropic", baseCN)
		}
		innerIntl := reflect.ValueOf(mIntl).Elem().FieldByName("inner").Elem().Elem()
		baseIntl := innerIntl.FieldByName("opts").FieldByName("baseURL").String()
		if baseIntl != "https://api.minimax.io/anthropic" {
			t.Fatalf("minimax intl baseURL = %q, want https://api.minimax.io/anthropic", baseIntl)
		}
	})

	t.Run("built-in SaaS and Cloudflare providers", func(t *testing.T) {
		cases := []struct {
			source string
			cfg    model.ProviderConfig
			model  string
			effort string
		}{
			{source: model.SourceMistral, model: "mistral-large-latest", effort: "low"},
			{source: model.SourceXAI, model: "grok-3", effort: "medium"},
			{source: model.SourceDeepSeek, model: "deepseek-chat", effort: "high"},
			{source: model.SourceGroq, model: "llama-3.3-70b-versatile", effort: "low"},
			{source: model.SourceOpenRouter, model: "openai/gpt-4o", effort: "medium"},
			{source: model.SourcePerplexity, model: "sonar-pro"},
			{source: model.SourceCohere, model: "command-a-03-2025"},
			{source: model.SourceCloudflare, cfg: model.ProviderConfig{AccountID: "acct-123"}, model: "@cf/meta/llama-3.1-8b-instruct", effort: "low"},
		}
		for _, tc := range cases {
			m, pOpts, cache, err := buildModel(ctx, &Target{
				Source:          tc.source,
				Config:          tc.cfg,
				Secrets:         model.ProviderSecrets{APIKey: "test-key"},
				Model:           tc.model,
				ReasoningEffort: tc.effort,
			}, nil)
			if err != nil {
				t.Fatalf("source %q buildModel error: %v", tc.source, err)
			}
			if m == nil || m.ModelID() != tc.model {
				t.Fatalf("source %q unexpected model: %v", tc.source, m)
			}
			if cache {
				t.Fatalf("source %q expected enablePromptCaching=false", tc.source)
			}
			if tc.effort != "" && tc.source != model.SourcePerplexity && tc.source != model.SourceCohere {
				if pOpts["reasoning_effort"] != tc.effort {
					t.Fatalf("source %q expected reasoning_effort=%q, got %v", tc.source, tc.effort, pOpts)
				}
			}
		}
	})
}

// A keyless custom_openai_chat relay on the deepseek dialect must neither pick up the server's
// DEEPSEEK_API_KEY nor refuse to send for lack of a key.
func TestBuildModelDeepseekDialectKeylessIgnoresEnv(t *testing.T) {
	const envSecret = "sk-server-env-secret"
	t.Setenv("DEEPSEEK_API_KEY", envSecret)

	var hits int
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	m, _, _, err := buildModel(context.Background(), &Target{
		Source:  model.SourceCustomOpenAIChat,
		BaseURL: srv.URL,
		Model:   "deepseek-reasoner",
		Dialect: "deepseek",
	}, nil)
	if err != nil {
		t.Fatalf("buildModel: %v", err)
	}
	_, _ = goai.GenerateText(context.Background(), m, goai.WithPrompt("hi"), goai.WithMaxRetries(0))

	if hits == 0 {
		t.Fatal("keyless deepseek-dialect relay was never called")
	}
	if strings.Contains(gotAuth, envSecret) {
		t.Fatalf("server env DEEPSEEK_API_KEY leaked to custom relay: %q", gotAuth)
	}
}

// output_config.effort is only accepted by some Claude models; for Claude on Bedrock we send
// just the thinking budget (like custom_anthropic). Other Bedrock models take maxReasoningEffort.
func TestBuildModelBedrockReasoningFields(t *testing.T) {
	capture := func(t *testing.T, modelID string) map[string]any {
		t.Helper()
		var body []byte
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if body == nil {
				body, _ = io.ReadAll(r.Body)
			}
			w.WriteHeader(http.StatusBadRequest)
		}))
		defer srv.Close()
		m, _, _, err := buildModel(context.Background(), &Target{
			Source:          model.SourceBedrock,
			BaseURL:         srv.URL,
			Model:           modelID,
			Config:          model.ProviderConfig{Region: "us-east-1", AuthMode: "bearer"},
			Secrets:         model.ProviderSecrets{BearerToken: "tok"},
			ReasoningEffort: "medium",
		}, nil)
		if err != nil {
			t.Fatalf("buildModel: %v", err)
		}
		_, _ = goai.GenerateText(context.Background(), m, goai.WithPrompt("hi"), goai.WithMaxRetries(0))
		if body == nil {
			t.Fatal("bedrock endpoint was never called")
		}
		var req struct {
			Additional map[string]any `json:"additionalModelRequestFields"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatalf("decode body %s: %v", body, err)
		}
		return req.Additional
	}

	t.Run("claude gets thinking budget without output_config", func(t *testing.T) {
		add := capture(t, "anthropic.claude-sonnet-4-20250514-v1:0")
		if _, ok := add["output_config"]; ok {
			t.Fatalf("unexpected output_config for Claude on Bedrock: %v", add)
		}
		thinking, _ := add["thinking"].(map[string]any)
		if thinking["type"] != "enabled" || thinking["budget_tokens"] != float64(8192) {
			t.Fatalf("thinking = %v, want enabled with budget 8192", add["thinking"])
		}
	})

	t.Run("non-claude gets maxReasoningEffort", func(t *testing.T) {
		add := capture(t, "amazon.nova-pro-v1:0")
		rc, _ := add["reasoningConfig"].(map[string]any)
		if rc["maxReasoningEffort"] != "medium" {
			t.Fatalf("reasoningConfig = %v, want maxReasoningEffort=medium", add["reasoningConfig"])
		}
	})
}

type fakeStreamModel struct {
	id       string
	lastReq  provider.GenerateParams
	chunks   []provider.StreamChunk
	streamEr error
}

func (m *fakeStreamModel) ModelID() string { return m.id }
func (m *fakeStreamModel) DoGenerate(_ context.Context, _ provider.GenerateParams) (*provider.GenerateResult, error) {
	return nil, errors.New("not implemented")
}
func (m *fakeStreamModel) DoStream(_ context.Context, params provider.GenerateParams) (*provider.StreamResult, error) {
	m.lastReq = params
	if m.streamEr != nil {
		return nil, m.streamEr
	}
	ch := make(chan provider.StreamChunk, len(m.chunks))
	for _, c := range m.chunks {
		ch <- c
	}
	close(ch)
	return &provider.StreamResult{Stream: ch}, nil
}

func TestRunSingleStepToolsSchemaImageAndCustomModel(t *testing.T) {
	var executed atomic.Int32
	fm := &fakeStreamModel{
		id: "fake-model",
		chunks: []provider.StreamChunk{
			{Type: provider.ChunkReasoning, Text: "step-think", Metadata: map[string]any{"signature": "sig-abc"}},
			{Type: provider.ChunkToolCall, ToolCallID: "call_1", ToolName: "get_time", ToolInput: `{"tz":"UTC"}`},
			{Type: provider.ChunkFinish, FinishReason: provider.FinishToolCalls},
		},
	}

	temp := 0.25
	topK := 40
	evCh, err := Run(context.Background(), nil, Request{
		Messages: []Message{
			{Role: "user", Parts: []Part{
				{Text: "what time?"},
				{ImageMIMEType: "image/png", ImageData: []byte{1, 2, 3, 4}},
			}},
		},
		Sampling: &SamplingOverrides{
			Temperature: &temp,
			TopK:        &topK,
		},
		CustomModel:   fm,
		CustomSecrets: []string{"my-secret"},
	}, []Tool{
		{
			Name:        "get_time",
			Description: "returns time",
			Schema:      json.RawMessage(`{"type":"object"}`),
			Execute: func(_ context.Context, _ json.RawMessage) (string, error) {
				executed.Add(1)
				return "never", nil
			},
		},
	}, 1, "auto")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	var gotSig string
	var gotCall *ToolCall
	for ev := range evCh {
		if ev.Kind == EventReasoning && ev.ReasoningSignature != "" {
			gotSig = ev.ReasoningSignature
		}
		if ev.Kind == EventToolCall {
			gotCall = ev.ToolCall
		}
	}
	if executed.Load() != 0 {
		t.Fatalf("expected tool Execute never called on maxSteps=1, got %d", executed.Load())
	}
	if gotSig != "sig-abc" {
		t.Fatalf("got reasoning signature %q, want sig-abc", gotSig)
	}
	if gotCall == nil || gotCall.Name != "get_time" || string(gotCall.Input) != `{"tz":"UTC"}` {
		t.Fatalf("unexpected tool call event: %+v", gotCall)
	}
	if len(fm.lastReq.Tools) != 1 || fm.lastReq.ToolChoice != "auto" {
		t.Fatalf("expected tools forwarded to model, got tools=%d choice=%q", len(fm.lastReq.Tools), fm.lastReq.ToolChoice)
	}
	if fm.lastReq.Temperature == nil || *fm.lastReq.Temperature != 0.25 || fm.lastReq.TopK == nil || *fm.lastReq.TopK != 40 {
		t.Fatalf("expected sampling overrides applied, got temp=%v topK=%v", fm.lastReq.Temperature, fm.lastReq.TopK)
	}
	if len(fm.lastReq.Messages) != 1 || len(fm.lastReq.Messages[0].Content) != 2 || fm.lastReq.Messages[0].Content[1].Type != provider.PartImage {
		t.Fatalf("expected multimodal image part converted, got %#v", fm.lastReq.Messages)
	}

	// ResponseSchema path forwards ResponseFormat and sanitizes CustomSecrets on errors.
	schemaModel := &fakeStreamModel{
		id:       "schema-model",
		streamEr: errors.New("upstream failed with my-secret token"),
	}
	_, err = Run(context.Background(), nil, Request{
		Messages:           []Message{{Role: "user", Parts: []Part{{Text: "hi"}}}},
		ResponseSchema:     json.RawMessage(`{"type":"object"}`),
		ResponseSchemaName: "custom_schema",
		CustomModel:        schemaModel,
		CustomSecrets:      []string{"my-secret"},
	}, nil, 1, "none")
	if err == nil || strings.Contains(err.Error(), "my-secret") {
		t.Fatalf("expected sanitized error without secret, got %v", err)
	}
	if schemaModel.lastReq.ResponseFormat == nil || schemaModel.lastReq.ResponseFormat.Name != "custom_schema" {
		t.Fatalf("expected ResponseFormat passed, got %#v", schemaModel.lastReq.ResponseFormat)
	}
}

func TestServiceTierResolutionAndOpenRouterWireBody(t *testing.T) {
	prov := &model.Provider{
		Source:  model.SourceOpenRouter,
		Secrets: model.ProviderSecrets{APIKey: "sk-or-test"},
	}
	prof := &model.ModelProfile{
		ModelID:     "openai/gpt-5",
		ServiceTier: "flex",
	}
	resolved := Resolve(prov, prof, nil)
	if resolved.ServiceTier != "flex" {
		t.Fatalf("Resolve ServiceTier = %q, want flex", resolved.ServiceTier)
	}

	// Verify buildModel wires serviceTier into ProviderOptions for OpenRouter & OpenAI sources,
	// and omits it for unsupported providers (e.g. Anthropic).
	for _, tc := range []struct {
		source string
		want   any
	}{
		{model.SourceOpenRouter, "flex"},
		{model.SourceCustomOpenAIChat, "flex"},
		{model.SourceCustomOpenAIResponses, "flex"},
		{model.SourceCustomAnthropic, nil},
	} {
		_, pOpts, _, err := buildModel(context.Background(), &Target{
			Source:      tc.source,
			BaseURL:     "http://127.0.0.1:1/v1",
			Secrets:     model.ProviderSecrets{APIKey: "sk-test"},
			Model:       "test-model",
			ServiceTier: "flex",
		}, nil)
		if err != nil {
			t.Fatalf("buildModel(%s): %v", tc.source, err)
		}
		if pOpts["serviceTier"] != tc.want {
			t.Fatalf("source %s providerOpts[serviceTier] = %v, want %v", tc.source, pOpts["serviceTier"], tc.want)
		}
	}

	// End-to-end wire check: verify goai sends top-level "service_tier": "flex" to OpenRouter.
	var captured map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &captured)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"gen-1\",\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	evCh, err := Run(context.Background(), &Target{
		Source:      model.SourceOpenRouter,
		BaseURL:     srv.URL,
		Secrets:     model.ProviderSecrets{APIKey: "sk-or-test"},
		Model:       "openai/gpt-5",
		ServiceTier: "flex",
	}, Request{
		Messages: []Message{{Role: "user", Parts: []Part{{Text: "hi"}}}},
	}, nil, 1, "none")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for ev := range evCh {
		if ev.Kind == EventError {
			t.Fatalf("unexpected stream error: %v", ev.Err)
		}
	}
	if captured["service_tier"] != "flex" {
		t.Fatalf("OpenRouter wire body service_tier = %v, want flex (body=%v)", captured["service_tier"], captured)
	}
}
