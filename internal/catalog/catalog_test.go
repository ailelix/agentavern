package catalog

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "catalog.db")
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
	return store.New(db)
}

func TestParseModelsDev(t *testing.T) {
	raw := `{
		"deepseek": {
			"id": "deepseek",
			"models": {
				"deepseek-v4-flash": {
					"id": "deepseek-v4-flash",
					"name": "DeepSeek V4 Flash",
					"limit": {"context": 1048576, "output": 393216},
					"reasoning": true,
					"reasoning_options": [
						{"type": "toggle"},
						{"type": "effort", "values": ["low", "high", "max"]}
					],
					"temperature": true,
					"tool_call": true,
					"interleaved": {"field": "reasoning_content"},
					"cost": {"input": 0.15, "output": 0.6, "reasoning": 0.6, "cache_read": 0.003}
				}
			}
		},
		"custom": {
			"id": "custom",
			"models": {
				"no-cost-model": {
					"id": "no-cost-model",
					"name": "No Cost Model",
					"limit": {"context": 32768, "output": 4096},
					"reasoning": false,
					"temperature": false,
					"tool_call": false
				},
				"with-cache-write": {
					"id": "with-cache-write",
					"name": "With Cache Write",
					"limit": {"context": 200000, "output": 64000},
					"reasoning": true,
					"reasoning_options": [{"type": "effort", "values": ["low", "medium", "high"]}],
					"temperature": true,
					"tool_call": true,
					"cost": {"input": 3.0, "output": 15.0, "cache_read": 0.3, "cache_write": 3.75}
				}
			}
		}
	}`

	models, err := Parse(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if len(models) != 3 {
		t.Fatalf("len(models) = %d, want 3", len(models))
	}

	byKey := map[string]model.CatalogModel{}
	for _, m := range models {
		byKey[m.ProviderID+"/"+m.ModelID] = m
	}

	ds := byKey["deepseek/deepseek-v4-flash"]
	if ds.Name != "DeepSeek V4 Flash" || ds.Context != 1048576 || ds.Output != 393216 {
		t.Fatalf("unexpected deepseek basics: %+v", ds)
	}
	if !ds.Reasoning || !ds.Temperature || !ds.ToolCall {
		t.Fatalf("unexpected deepseek flags: %+v", ds)
	}
	if !slices.Equal(ds.ReasoningOptions, []string{"low", "high", "max"}) {
		t.Fatalf("ReasoningOptions = %v, want [low high max]", ds.ReasoningOptions)
	}
	if ds.InterleavedField != "reasoning_content" {
		t.Fatalf("InterleavedField = %q, want reasoning_content", ds.InterleavedField)
	}
	if ds.CostInput == nil || *ds.CostInput != 0.15 ||
		ds.CostOutput == nil || *ds.CostOutput != 0.6 ||
		ds.CostReasoning == nil || *ds.CostReasoning != 0.6 ||
		ds.CostCacheRead == nil || *ds.CostCacheRead != 0.003 ||
		ds.CostCacheWrite != nil {
		t.Fatalf("unexpected deepseek cost: %+v", ds)
	}

	nc := byKey["custom/no-cost-model"]
	if nc.Temperature || nc.Reasoning || nc.ToolCall {
		t.Fatalf("expected false flags on no-cost-model, got %+v", nc)
	}
	if nc.CostInput != nil || nc.CostOutput != nil || nc.CostReasoning != nil || nc.CostCacheRead != nil || nc.CostCacheWrite != nil {
		t.Fatalf("expected nil costs for no-cost-model, got %+v", nc)
	}

	cw := byKey["custom/with-cache-write"]
	if cw.CostCacheWrite == nil || *cw.CostCacheWrite != 3.75 || cw.CostReasoning != nil {
		t.Fatalf("unexpected cache write cost: %+v", cw)
	}
}

func TestLookupPrefersSource(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	err := st.ReplaceCatalog(ctx, []model.CatalogModel{
		{ProviderID: "agentrouter", ModelID: "deepseek-v4-flash", Name: "AR", Context: 128000, Output: 8192},
		{ProviderID: "deepseek", ModelID: "deepseek-v4-flash", Name: "DS", Context: 128000, Output: 8192, InterleavedField: "reasoning_content"},
		{ProviderID: "openrouter", ModelID: "deepseek-v4-flash", Name: "OR", Context: 256000, Output: 16384},
	})
	if err != nil {
		t.Fatalf("ReplaceCatalog: %v", err)
	}

	svc := New(st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	got, ok := svc.Lookup("deepseek-v4-flash", "openrouter")
	if !ok || got.ProviderID != "openrouter" || got.Name != "OR" {
		t.Fatalf("Lookup(openrouter) = %+v, ok=%v", got, ok)
	}

	// Custom source: the vendor's own entry wins over aggregators sorted before it.
	anyMatch, ok := svc.Lookup("deepseek-v4-flash", "")
	if !ok || anyMatch.ProviderID != "deepseek" {
		t.Fatalf("Lookup('') = %+v, ok=%v, want the deepseek entry", anyMatch, ok)
	}

	if _, ok := svc.Lookup("does-not-exist", "openrouter"); ok {
		t.Fatalf("expected false for missing model")
	}
}

func TestLookupLoosensRelayNames(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	f := func(v float64) *float64 { return &v }
	err := st.ReplaceCatalog(ctx, []model.CatalogModel{
		{ProviderID: "agg-a", ModelID: "deepseek-v4.1-flash", Context: 1000000, Output: 384000, InterleavedField: "reasoning_content", CostInput: f(0.15), CostOutput: f(0.6)},
		{ProviderID: "agg-b", ModelID: "deepseek-v4.1-flash", Context: 1000000, Output: 384000, InterleavedField: "reasoning_content", CostInput: f(0.15), CostOutput: f(0.6)},
		{ProviderID: "openrouter", ModelID: "deepseek/deepseek-v4.1-flash", Context: 1048576, Output: 384000, CostInput: f(0.05), CostOutput: f(0.48)},
		// Free coding plans agree with each other but say nothing about the real price.
		{ProviderID: "plan-x", ModelID: "deepseek-v4.1-flash", Context: 1000000, Output: 384000, InterleavedField: "reasoning_content", CostInput: f(0), CostOutput: f(0)},
		{ProviderID: "plan-y", ModelID: "deepseek-v4.1-flash", Context: 1000000, Output: 384000, InterleavedField: "reasoning_content", CostInput: f(0), CostOutput: f(0)},
		{ProviderID: "plan-z", ModelID: "DeepSeek-V4.1-Flash", Context: 1000000, Output: 384000, InterleavedField: "reasoning_content", CostInput: f(0), CostOutput: f(0)},
		{ProviderID: "anthropic", ModelID: "claude-sonnet-4-6", Context: 200000, Output: 64000},
		{ProviderID: "openrouter", ModelID: "anthropic/claude-sonnet-4-6", Context: 1000000, Output: 64000},
	})
	if err != nil {
		t.Fatalf("ReplaceCatalog: %v", err)
	}
	svc := New(st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	// A relay's own prefix and casing no longer hide the model; the priced consensus wins.
	for _, id := range []string{"tai/deepseek-v4.1-flash", "oprt/DeepSeek-V4.1-Flash", "deepseek-v4.1-flash"} {
		got, ok := svc.Lookup(id, "")
		if !ok {
			t.Fatalf("Lookup(%q) found nothing", id)
		}
		if got.InterleavedField != "reasoning_content" || got.CostInput == nil || *got.CostInput != 0.15 || got.Context != 1000000 {
			t.Fatalf("Lookup(%q) = %s ctx=%d il=%q cost=%v, want the priced consensus entry", id, got.ProviderID, got.Context, got.InterleavedField, got.CostInput)
		}
	}

	// The chosen source still wins, even when its ID carries a vendor prefix.
	if got, ok := svc.Lookup("deepseek-v4.1-flash", "openrouter"); !ok || got.ProviderID != "openrouter" {
		t.Fatalf("Lookup(openrouter) = %+v, ok=%v", got, ok)
	}

	// The vendor's own entry still beats aggregators behind a relay prefix.
	if got, ok := svc.Lookup("myrelay/claude-sonnet-4-6", ""); !ok || got.ProviderID != "anthropic" {
		t.Fatalf("Lookup(relay claude) = %+v, ok=%v, want anthropic", got, ok)
	}

	if _, ok := svc.Lookup("tai/does-not-exist", ""); ok {
		t.Fatalf("expected no match for an unknown model behind a relay prefix")
	}
}

func TestListByProvider(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	cost1 := 1.5
	err := st.ReplaceCatalog(ctx, []model.CatalogModel{
		{ProviderID: "mistral", ModelID: "mistral-small", Name: "Small", Context: 32000, Output: 4096, ReasoningOptions: []string{"low", "high"}, CostInput: &cost1},
		{ProviderID: "openai", ModelID: "gpt-4o", Name: "GPT-4o", Context: 128000, Output: 16384},
		{ProviderID: "mistral", ModelID: "mistral-large", Name: "Large", Context: 128000, Output: 8192},
	})
	if err != nil {
		t.Fatalf("ReplaceCatalog: %v", err)
	}

	svc := New(st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	got := svc.ListByProvider("mistral")
	if len(got) != 2 {
		t.Fatalf("expected 2 mistral models, got %d", len(got))
	}
	if got[0].ModelID != "mistral-large" || got[1].ModelID != "mistral-small" {
		t.Fatalf("expected sorted ModelIDs [mistral-large mistral-small], got [%s %s]", got[0].ModelID, got[1].ModelID)
	}

	// Mutating returned slice/element must not corrupt service state.
	got[1].Name = "Corrupted"
	got[1].ReasoningOptions[0] = "corrupted"
	*got[1].CostInput = 999.0

	again := svc.ListByProvider("mistral")
	if again[1].Name != "Small" || again[1].ReasoningOptions[0] != "low" || *again[1].CostInput != 1.5 {
		t.Fatalf("service state was mutated via returned clone: %+v", again[1])
	}

	unknown := svc.ListByProvider("no-such-provider")
	if len(unknown) != 0 || unknown == nil {
		t.Fatalf("expected non-nil empty slice for unknown provider, got %#v", unknown)
	}
}

func TestRefreshFallsBackAndKeepsData(t *testing.T) {
	ctx := context.Background()
	discardLog := slog.New(slog.NewTextHandler(io.Discard, nil))

	// Case 1: 500 on empty DB falls back to embedded snapshot.
	var mode atomic.Int32 // 0=500, 1=valid, 2=bad json
	var gotUA atomic.Value
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA.Store(r.Header.Get("User-Agent"))
		switch mode.Load() {
		case 0:
			w.WriteHeader(http.StatusInternalServerError)
		case 1:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"prov": {
					"id": "prov",
					"models": {
						"m1": {"id": "m1", "name": "Model One", "limit": {"context": 4096, "output": 1024}, "temperature": true}
					}
				}
			}`)
		case 2:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{bad json`)
		}
	}))
	defer ts.Close()

	st1 := openTestStore(t)
	svc1 := New(st1, ts.Client(), discardLog)
	svc1.endpoint = ts.URL

	_ = svc1.Refresh(ctx)
	if ua, _ := gotUA.Load().(string); ua != "AgenTavern" {
		t.Fatalf("User-Agent = %q, want AgenTavern", ua)
	}
	rows1, err := st1.ListCatalog(ctx)
	if err != nil {
		t.Fatalf("ListCatalog: %v", err)
	}
	if len(rows1) == 0 {
		t.Fatalf("expected embedded snapshot rows after 500 on empty DB, got 0")
	}

	// Case 2: successful refresh followed by bad JSON keeps existing data.
	st2 := openTestStore(t)
	svc2 := New(st2, ts.Client(), discardLog)
	svc2.endpoint = ts.URL

	mode.Store(1)
	if err := svc2.Refresh(ctx); err != nil {
		t.Fatalf("first Refresh failed: %v", err)
	}
	before, err := st2.ListCatalog(ctx)
	if err != nil {
		t.Fatalf("ListCatalog before: %v", err)
	}
	if len(before) != 1 || before[0].ModelID != "m1" {
		t.Fatalf("unexpected rows after valid refresh: %+v", before)
	}
	if svc2.UpdatedAt().IsZero() {
		t.Fatalf("expected non-zero UpdatedAt after valid refresh")
	}

	mode.Store(2)
	if err := svc2.Refresh(ctx); err == nil {
		t.Fatalf("expected error on bad JSON refresh")
	}
	after, err := st2.ListCatalog(ctx)
	if err != nil {
		t.Fatalf("ListCatalog after: %v", err)
	}
	if len(after) != 1 || after[0].ModelID != "m1" {
		t.Fatalf("bad JSON refresh corrupted existing catalog: %+v", after)
	}
}
