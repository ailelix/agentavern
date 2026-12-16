// Package catalog manages the models.dev model catalog, periodic refresh, and embedded fallback snapshot.
package catalog

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

//go:generate go run ./gen

//go:embed snapshot.json.gz
var embeddedSnapshotGZ []byte

const (
	defaultEndpoint = "https://models.dev/api.json"
	refreshInterval = 24 * time.Hour
	userAgent       = "AgenTavern"
)

type rawProvider struct {
	ID     string              `json:"id"`
	Models map[string]rawModel `json:"models"`
}

type rawModel struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Limit struct {
		Context int `json:"context"`
		Output  int `json:"output"`
	} `json:"limit"`
	Reasoning        bool `json:"reasoning"`
	ReasoningOptions []struct {
		Type   string   `json:"type"`
		Values []string `json:"values"`
	} `json:"reasoning_options"`
	Temperature *bool           `json:"temperature"`
	ToolCall    bool            `json:"tool_call"`
	Interleaved json.RawMessage `json:"interleaved"`
	Cost        *struct {
		Input      *float64 `json:"input"`
		Output     *float64 `json:"output"`
		Reasoning  *float64 `json:"reasoning"`
		CacheRead  *float64 `json:"cache_read"`
		CacheWrite *float64 `json:"cache_write"`
	} `json:"cost"`
}

// Parse parses a models.dev api.json feed into trimmed CatalogModel records.
func Parse(r io.Reader) ([]model.CatalogModel, error) {
	var raw map[string]rawProvider
	if err := json.NewDecoder(r).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode models.dev json: %w", err)
	}

	var out []model.CatalogModel
	for provKey, prov := range raw {
		provID := strings.TrimSpace(prov.ID)
		if provID == "" {
			provID = provKey
		}
		for modelKey, m := range prov.Models {
			modelID := strings.TrimSpace(m.ID)
			if modelID == "" {
				modelID = modelKey
			}
			temp := true
			if m.Temperature != nil {
				temp = *m.Temperature
			}
			var reasoningOpts []string
			for _, opt := range m.ReasoningOptions {
				if opt.Type == "effort" && len(opt.Values) > 0 {
					reasoningOpts = append([]string(nil), opt.Values...)
					break
				}
			}
			var interleavedField string
			if len(m.Interleaved) > 0 && string(m.Interleaved) != "null" {
				var il struct {
					Field string `json:"field"`
				}
				if err := json.Unmarshal(m.Interleaved, &il); err == nil {
					interleavedField = il.Field
				}
			}
			cm := model.CatalogModel{
				ProviderID:       provID,
				ModelID:          modelID,
				Name:             m.Name,
				Context:          m.Limit.Context,
				Output:           m.Limit.Output,
				Reasoning:        m.Reasoning,
				ReasoningOptions: reasoningOpts,
				Temperature:      temp,
				ToolCall:         m.ToolCall,
				InterleavedField: interleavedField,
			}
			if m.Cost != nil {
				cm.CostInput = copyFloatPtr(m.Cost.Input)
				cm.CostOutput = copyFloatPtr(m.Cost.Output)
				cm.CostReasoning = copyFloatPtr(m.Cost.Reasoning)
				cm.CostCacheRead = copyFloatPtr(m.Cost.CacheRead)
				cm.CostCacheWrite = copyFloatPtr(m.Cost.CacheWrite)
			}
			out = append(out, cm)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].ProviderID != out[j].ProviderID {
			return out[i].ProviderID < out[j].ProviderID
		}
		return out[i].ModelID < out[j].ModelID
	})
	return out, nil
}

func copyFloatPtr(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func loadEmbeddedSnapshot() ([]model.CatalogModel, error) {
	gz, err := gzip.NewReader(bytes.NewReader(embeddedSnapshotGZ))
	if err != nil {
		return nil, fmt.Errorf("open embedded snapshot: %w", err)
	}
	defer gz.Close()

	var models []model.CatalogModel
	if err := json.NewDecoder(gz).Decode(&models); err != nil {
		return nil, fmt.Errorf("decode embedded snapshot: %w", err)
	}
	return models, nil
}

// Service manages the in-memory and persisted model catalog.
type Service struct {
	store    *store.Store
	client   *http.Client
	log      *slog.Logger
	endpoint string

	refreshMu sync.Mutex
	mu        sync.RWMutex
	all       []model.CatalogModel
	byModelID map[string][]model.CatalogModel
	byLoose   map[string][]model.CatalogModel // keyed by looseKey(ModelID)
	updatedAt time.Time
}

// New constructs a catalog Service and preloads any existing catalog entries from st.
func New(st *store.Store, client *http.Client, log *slog.Logger) *Service {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	if log == nil {
		log = slog.Default()
	}
	s := &Service{
		store:     st,
		client:    client,
		log:       log,
		endpoint:  defaultEndpoint,
		byModelID: make(map[string][]model.CatalogModel),
	}
	if st != nil {
		ctx := context.Background()
		if rows, err := st.ListCatalog(ctx); err == nil && len(rows) > 0 {
			var ts time.Time
			if raw, err := st.GetSetting(ctx, store.SettingCatalogUpdatedAt); err == nil && raw != "" {
				if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
					ts = parsed
				}
			}
			s.setModels(rows, ts)
		}
	}
	return s
}

func (s *Service) setModels(models []model.CatalogModel, updatedAt time.Time) {
	idx := make(map[string][]model.CatalogModel, len(models))
	loose := make(map[string][]model.CatalogModel, len(models))
	copied := make([]model.CatalogModel, len(models))
	for i, m := range models {
		copied[i] = cloneCatalogModel(m)
		idx[m.ModelID] = append(idx[m.ModelID], copied[i])
		k := looseKey(m.ModelID)
		loose[k] = append(loose[k], copied[i])
	}
	s.mu.Lock()
	s.all = copied
	s.byModelID = idx
	s.byLoose = loose
	if !updatedAt.IsZero() {
		s.updatedAt = updatedAt
	}
	s.mu.Unlock()
}

func cloneCatalogModel(m model.CatalogModel) model.CatalogModel {
	cp := m
	if m.ReasoningOptions != nil {
		cp.ReasoningOptions = append([]string(nil), m.ReasoningOptions...)
	}
	cp.CostInput = copyFloatPtr(m.CostInput)
	cp.CostOutput = copyFloatPtr(m.CostOutput)
	cp.CostReasoning = copyFloatPtr(m.CostReasoning)
	cp.CostCacheRead = copyFloatPtr(m.CostCacheRead)
	cp.CostCacheWrite = copyFloatPtr(m.CostCacheWrite)
	return cp
}

// Start performs an immediate refresh and then refreshes every 24 hours until ctx is canceled.
func (s *Service) Start(ctx context.Context) {
	go func() {
		if err := s.Refresh(ctx); err != nil {
			s.log.Warn("initial catalog refresh failed", "err", err)
		}
		ticker := time.NewTicker(refreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.Refresh(ctx); err != nil {
					s.log.Warn("periodic catalog refresh failed", "err", err)
				}
			}
		}
	}()
}

// Refresh fetches the latest models.dev feed, parses it in memory, and atomically replaces the DB table.
// If fetching or parsing fails and the DB is empty, it falls back to the embedded snapshot.
func (s *Service) Refresh(ctx context.Context) error {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()

	models, fetchErr := s.fetch(ctx)
	if fetchErr != nil {
		s.ensureFallbackIfEmpty(ctx)
		return fetchErr
	}
	if len(models) == 0 {
		s.ensureFallbackIfEmpty(ctx)
		return errors.New("catalog feed returned 0 models")
	}

	if err := s.store.ReplaceCatalog(ctx, models); err != nil {
		return fmt.Errorf("replace catalog: %w", err)
	}
	now := time.Now().UTC()
	if err := s.store.PutSetting(ctx, store.SettingCatalogUpdatedAt, now.Format(time.RFC3339)); err != nil {
		s.log.Warn("persist catalog updated_at failed", "err", err)
	}
	s.setModels(models, now)
	return nil
}

func (s *Service) fetch(ctx context.Context) ([]model.CatalogModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build catalog request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch catalog: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("catalog HTTP status %d", resp.StatusCode)
	}
	return Parse(resp.Body)
}

func (s *Service) ensureFallbackIfEmpty(ctx context.Context) {
	existing, err := s.store.ListCatalog(ctx)
	if err != nil {
		s.log.Warn("check existing catalog failed", "err", err)
		return
	}
	if len(existing) > 0 {
		s.mu.RLock()
		emptyMem := len(s.all) == 0
		s.mu.RUnlock()
		if emptyMem {
			s.setModels(existing, time.Time{})
		}
		return
	}

	snap, err := loadEmbeddedSnapshot()
	if err != nil {
		s.log.Warn("load embedded catalog snapshot failed", "err", err)
		return
	}
	if len(snap) == 0 {
		return
	}
	if err := s.store.ReplaceCatalog(ctx, snap); err != nil {
		s.log.Warn("seed embedded catalog snapshot failed", "err", err)
		return
	}
	s.setModels(snap, time.Time{})
}

// Lookup finds the catalog entry for modelID, preferring an entry whose ProviderID matches source.
// IDs are matched exactly first, then loosely (case-insensitive, ignoring any "relay/" or
// "vendor/" prefix), so a relay's own naming such as "tai/deepseek-v4.1-flash" still resolves.
// Without a source match the model's own vendor wins, then the entry most providers agree on.
func (s *Service) Lookup(modelID, source string) (*model.CatalogModel, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if source != "" {
		for _, m := range s.byModelID[modelID] {
			if m.ProviderID == source {
				cp := cloneCatalogModel(m)
				return &cp, true
			}
		}
	}
	key := looseKey(modelID)
	pool := s.byLoose[key]
	if len(pool) == 0 {
		return nil, false
	}
	if source != "" {
		for _, m := range pool {
			if m.ProviderID == source {
				cp := cloneCatalogModel(m)
				return &cp, true
			}
		}
	}
	// No source match (e.g. a relay with a custom source): prefer the model's own
	// vendor, whose entry carries the authoritative capability flags such as
	// interleaved reasoning; aggregators often omit them.
	if home := homeProvider(key); home != "" {
		for _, m := range pool {
			if m.ProviderID == home {
				cp := cloneCatalogModel(m)
				return &cp, true
			}
		}
	}
	cp := cloneCatalogModel(consensus(pool, modelID))
	return &cp, true
}

// looseKey normalizes a model ID for relaxed matching: the part after the last "/",
// lower-cased and trimmed.
func looseKey(modelID string) string {
	id := strings.TrimSpace(modelID)
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	return strings.ToLower(id)
}

// consensus picks the entry whose context, output cap, interleaved field and prices are
// shared by the most providers, which is usually the vendor's own spec. Entries priced at
// zero (subscription plans) only vote when nobody lists a price. Ties prefer an exact ID
// match, then the alphabetically first provider, so the choice is stable.
func consensus(pool []model.CatalogModel, modelID string) model.CatalogModel {
	type sig struct {
		ctx, out  int
		il        string
		cin, cout float64
	}
	priced := func(m model.CatalogModel) bool {
		return (m.CostInput != nil && *m.CostInput > 0) || (m.CostOutput != nil && *m.CostOutput > 0)
	}
	voters := pool
	if slices.ContainsFunc(pool, priced) {
		voters = slices.DeleteFunc(slices.Clone(pool), func(m model.CatalogModel) bool { return !priced(m) })
	}
	val := func(p *float64) float64 {
		if p == nil {
			return -1
		}
		return *p
	}
	sigOf := func(m model.CatalogModel) sig {
		return sig{m.Context, m.Output, m.InterleavedField, val(m.CostInput), val(m.CostOutput)}
	}
	votes := make(map[sig]int, len(voters))
	for _, m := range voters {
		votes[sigOf(m)]++
	}
	best := voters[0]
	better := func(a, b model.CatalogModel) bool {
		if va, vb := votes[sigOf(a)], votes[sigOf(b)]; va != vb {
			return va > vb
		}
		if ea, eb := a.ModelID == modelID, b.ModelID == modelID; ea != eb {
			return ea
		}
		return a.ProviderID < b.ProviderID
	}
	for _, m := range voters[1:] {
		if better(m, best) {
			best = m
		}
	}
	return best
}

// homeProviders maps model-ID prefixes to the models.dev provider of their vendor.
var homeProviders = []struct{ prefix, provider string }{
	{"deepseek", "deepseek"},
	{"claude", "anthropic"},
	{"gpt", "openai"},
	{"o1", "openai"},
	{"o3", "openai"},
	{"o4", "openai"},
	{"gemini", "google"},
	{"gemma", "google"},
	{"grok", "xai"},
	{"qwen", "alibaba"},
	{"kimi", "moonshotai"},
	{"glm", "zhipuai"},
	{"mistral", "mistral"},
	{"minimax", "minimax"},
	{"codex", "openai"},
	{"chatgpt", "openai"},
}

func homeProvider(modelID string) string {
	id := strings.ToLower(modelID)
	for _, h := range homeProviders {
		if strings.HasPrefix(id, h.prefix) {
			return h.provider
		}
	}
	return ""
}

// ListByProvider returns cloned catalog entries for providerID sorted by ModelID.
func (s *Service) ListByProvider(providerID string) []model.CatalogModel {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := []model.CatalogModel{}
	for _, m := range s.all {
		if m.ProviderID == providerID {
			out = append(out, cloneCatalogModel(m))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ModelID < out[j].ModelID
	})
	return out
}

// Search performs a case-insensitive substring search over catalog models, returning at most limit entries.
func (s *Service) Search(query string, limit int) []model.CatalogModel {
	if limit <= 0 {
		limit = 50
	}
	q := strings.ToLower(strings.TrimSpace(query))

	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]model.CatalogModel, 0, min(limit, len(s.all)))
	for _, m := range s.all {
		if q == "" ||
			strings.Contains(strings.ToLower(m.ModelID), q) ||
			strings.Contains(strings.ToLower(m.Name), q) ||
			strings.Contains(strings.ToLower(m.ProviderID), q) {
			out = append(out, cloneCatalogModel(m))
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

// Count returns the number of loaded catalog models.
func (s *Service) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.all)
}

// UpdatedAt returns the timestamp of the last successful remote refresh.
func (s *Service) UpdatedAt() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.updatedAt
}
