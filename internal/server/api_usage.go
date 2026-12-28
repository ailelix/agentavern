package server

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

type chatContextUsageDTO struct {
	MessageID         uint64          `json:"message_id"`
	Floor             int             `json:"floor"`
	Model             string          `json:"model"`
	Breakdown         json.RawMessage `json:"breakdown"`
	ContextWindow     *int            `json:"context_window"`
	CompactionTrigger *int            `json:"compaction_trigger"`
}

type usageTotalsDTO struct {
	Turns        int              `json:"turns"`
	Runs         int              `json:"runs"`
	Usage        model.TokenUsage `json:"usage"`
	CostUSD      *float64         `json:"cost_usd"`
	CostSource   string           `json:"cost_source,omitempty"`
	UnpricedRuns int              `json:"unpriced_runs"`
	CacheHitRate *float64         `json:"cache_hit_rate"`
}

type modelUsageDTO struct {
	Model      string           `json:"model"`
	Turns      int              `json:"turns"`
	Runs       int              `json:"runs"`
	Usage      model.TokenUsage `json:"usage"`
	CostUSD    *float64         `json:"cost_usd"`
	CostSource string           `json:"cost_source,omitempty"`
}

type kindUsageDTO struct {
	Kind       string           `json:"kind"`
	Runs       int              `json:"runs"`
	Usage      model.TokenUsage `json:"usage"`
	CostUSD    *float64         `json:"cost_usd"`
	CostSource string           `json:"cost_source,omitempty"`
}

type chatUsageDTO struct {
	Context     *chatContextUsageDTO `json:"context"`
	Totals      usageTotalsDTO       `json:"totals"`
	ByModel     []modelUsageDTO      `json:"by_model"`
	ByKind      []kindUsageDTO       `json:"by_kind"`
	ReviewUsage model.TokenUsage     `json:"review_usage"`
}

func (s *Server) getChatUsage(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()

	ch, err := s.store.GetChat(ctx, chatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	runs, err := s.store.ListRunsForChat(ctx, chatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	var contextWindow *int
	if w := s.resolveChatContextWindow(ctx, ch); w > 0 {
		contextWindow = &w
	}
	windowForThresholds := 0
	if contextWindow != nil {
		windowForThresholds = *contextWindow
	}
	keep, chunk := memory.Thresholds(windowForThresholds, memory.LoadRatios(ctx, s.store))
	trigger := keep + chunk

	var latestCtx *chatContextUsageDTO
	if ch.CurrentLeafID != nil {
		branch, err := s.store.Branch(ctx, *ch.CurrentLeafID)
		if err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
		for i := len(branch) - 1; i >= 0; i-- {
			if branch[i].Role != "assistant" {
				continue
			}
			run, rErr := s.store.TurnRunForMessage(ctx, &branch[i])
			if rErr != nil || run == nil {
				continue
			}
			trimmed := strings.TrimSpace(string(run.ContextBreakdown))
			if trimmed == "" || !json.Valid([]byte(trimmed)) {
				continue
			}
			latestCtx = &chatContextUsageDTO{
				MessageID:         branch[i].ID,
				Floor:             i,
				Model:             run.Model,
				Breakdown:         json.RawMessage(trimmed),
				ContextWindow:     contextWindow,
				CompactionTrigger: &trigger,
			}
			break
		}
	}

	type accum struct {
		turns       int
		runs        int
		usage       model.TokenUsage
		cost        float64
		hasCost     bool
		costSources []string
	}

	var totalsAcc accum
	var unpriced int
	var reviewUsage model.TokenUsage
	byModelMap := make(map[string]*accum)
	byKindMap := make(map[string]*accum)

	for _, r := range runs {
		totalsAcc.runs++
		if r.Kind == "turn" {
			totalsAcc.turns++
		}
		totalsAcc.usage = addTokenUsage(totalsAcc.usage, r.Usage)
		if r.CostUSD != nil {
			totalsAcc.hasCost = true
			totalsAcc.cost += *r.CostUSD
			totalsAcc.costSources = append(totalsAcc.costSources, r.CostSource)
		} else {
			unpriced++
		}

		ma, exists := byModelMap[r.Model]
		if !exists {
			ma = &accum{}
			byModelMap[r.Model] = ma
		}
		ma.runs++
		if r.Kind == "turn" {
			ma.turns++
		}
		ma.usage = addTokenUsage(ma.usage, r.Usage)
		if r.CostUSD != nil {
			ma.hasCost = true
			ma.cost += *r.CostUSD
			ma.costSources = append(ma.costSources, r.CostSource)
		}

		ka, exists := byKindMap[r.Kind]
		if !exists {
			ka = &accum{}
			byKindMap[r.Kind] = ka
		}
		ka.runs++
		ka.usage = addTokenUsage(ka.usage, r.Usage)
		if r.CostUSD != nil {
			ka.hasCost = true
			ka.cost += *r.CostUSD
			ka.costSources = append(ka.costSources, r.CostSource)
		}

		if r.Kind == "turn" {
			if trimmed := strings.TrimSpace(string(r.ContextBreakdown)); trimmed != "" {
				var partial struct {
					ReviewUsage model.TokenUsage `json:"review_usage"`
				}
				if json.Unmarshal([]byte(trimmed), &partial) == nil {
					reviewUsage = addTokenUsage(reviewUsage, partial.ReviewUsage)
				}
			}
		}
	}

	var totalCost *float64
	if totalsAcc.hasCost {
		v := totalsAcc.cost
		totalCost = &v
	}

	var cacheHitRate *float64
	cacheDenom := totalsAcc.usage.Input + totalsAcc.usage.CacheRead + totalsAcc.usage.CacheWrite
	if cacheDenom > 0 {
		rate := float64(totalsAcc.usage.CacheRead) / float64(cacheDenom)
		cacheHitRate = &rate
	}

	byModel := make([]modelUsageDTO, 0, len(byModelMap))
	for mName, a := range byModelMap {
		var costPtr *float64
		if a.hasCost {
			v := a.cost
			costPtr = &v
		}
		byModel = append(byModel, modelUsageDTO{
			Model:      mName,
			Turns:      a.turns,
			Runs:       a.runs,
			Usage:      a.usage,
			CostUSD:    costPtr,
			CostSource: llm.AggregateCostSource(a.costSources),
		})
	}
	sort.Slice(byModel, func(i, j int) bool {
		ci, cj := byModel[i].CostUSD, byModel[j].CostUSD
		if (ci != nil) != (cj != nil) {
			return ci != nil
		}
		if ci != nil && *ci != *cj {
			return *ci > *cj
		}
		ti := totalTokensCount(byModel[i].Usage)
		tj := totalTokensCount(byModel[j].Usage)
		if ti != tj {
			return ti > tj
		}
		return byModel[i].Model < byModel[j].Model
	})

	kindOrder := map[string]int{
		"turn":          0,
		"polish":        1,
		"fix":           2,
		"compaction":    3,
		"state_extract": 4,
		"memory_update": 5,
	}
	byKind := make([]kindUsageDTO, 0, len(byKindMap))
	for kName, a := range byKindMap {
		var costPtr *float64
		if a.hasCost {
			v := a.cost
			costPtr = &v
		}
		byKind = append(byKind, kindUsageDTO{
			Kind:       kName,
			Runs:       a.runs,
			Usage:      a.usage,
			CostUSD:    costPtr,
			CostSource: llm.AggregateCostSource(a.costSources),
		})
	}
	sort.Slice(byKind, func(i, j int) bool {
		oi, oki := kindOrder[byKind[i].Kind]
		oj, okj := kindOrder[byKind[j].Kind]
		if oki && okj {
			return oi < oj
		}
		if oki != okj {
			return oki
		}
		return byKind[i].Kind < byKind[j].Kind
	})

	c.JSON(http.StatusOK, chatUsageDTO{
		Context: latestCtx,
		Totals: usageTotalsDTO{
			Turns:        totalsAcc.turns,
			Runs:         totalsAcc.runs,
			Usage:        totalsAcc.usage,
			CostUSD:      totalCost,
			CostSource:   llm.AggregateCostSource(totalsAcc.costSources),
			UnpricedRuns: unpriced,
			CacheHitRate: cacheHitRate,
		},
		ByModel:     byModel,
		ByKind:      byKind,
		ReviewUsage: reviewUsage,
	})
}

func (s *Server) resolveChatContextWindow(ctx context.Context, ch *model.Chat) int {
	var prof *model.ModelProfile
	if ch != nil && ch.ProfileID != nil && *ch.ProfileID > 0 {
		if p, err := s.store.GetProfile(ctx, *ch.ProfileID); err == nil {
			prof = p
		}
	}
	if prof == nil {
		if defStr, err := s.store.GetSetting(ctx, store.SettingDefaultProfile); err == nil {
			if defID, pErr := strconv.ParseUint(strings.TrimSpace(defStr), 10, 64); pErr == nil && defID > 0 {
				if p, err := s.store.GetProfile(ctx, defID); err == nil {
					prof = p
				}
			}
		}
	}
	if prof == nil {
		return 0
	}
	prov, err := s.store.GetProvider(ctx, prof.ProviderID)
	if err != nil {
		return 0
	}
	catalogSource := model.CatalogProviderID(prov.Source, prov.Config)
	cm := s.effectiveModel(ctx, prof.ProviderID, catalogSource, prof.ModelID)
	if cm == nil || cm.Context <= 0 {
		return 0
	}
	return cm.Context
}

func addTokenUsage(a, b model.TokenUsage) model.TokenUsage {
	return model.TokenUsage{
		Input:      a.Input + b.Input,
		Output:     a.Output + b.Output,
		CacheRead:  a.CacheRead + b.CacheRead,
		CacheWrite: a.CacheWrite + b.CacheWrite,
		Reasoning:  a.Reasoning + b.Reasoning,
	}
}

func totalTokensCount(u model.TokenUsage) int64 {
	return u.Input + u.Output + u.CacheRead + u.CacheWrite + u.Reasoning
}

func effectiveCostSource(cost *float64, raw string) string {
	if cost == nil {
		return ""
	}
	if raw == "" {
		return llm.CostSourceEstimated
	}
	return raw
}
