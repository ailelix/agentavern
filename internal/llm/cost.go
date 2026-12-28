package llm

import (
	"github.com/ailelix/AgenTavern/internal/model"
)

const (
	// CostSourceUpstream indicates all priced steps used upstream-reported cost (e.g. OpenRouter usage.cost).
	CostSourceUpstream = "upstream"
	// CostSourceEstimated indicates all priced steps were estimated from catalog/override per-token rates.
	CostSourceEstimated = "estimated"
	// CostSourceMixed indicates some steps used upstream cost and others were estimated (or unpriced).
	CostSourceMixed = "mixed"
)

// StepCost pairs a single LLM request's token usage with its optional upstream-reported USD cost.
type StepCost struct {
	Usage           model.TokenUsage
	UpstreamCostUSD *float64
}

// ComputeCostUSD prices usage with per-million-token rates; nil when the model has no price.
func ComputeCostUSD(usage model.TokenUsage, pricing *Pricing) *float64 {
	if pricing == nil || pricing.Input == nil || pricing.Output == nil {
		return nil
	}
	inPrice := *pricing.Input
	outPrice := *pricing.Output
	reasonPrice := outPrice
	if pricing.Reasoning != nil {
		reasonPrice = *pricing.Reasoning
	}
	// Missing cache prices fall back to the input price rather than free, so the
	// estimate errs high instead of hiding cached tokens.
	cacheReadPrice, cacheWritePrice := inPrice, inPrice
	if pricing.CacheRead != nil {
		cacheReadPrice = *pricing.CacheRead
	}
	if pricing.CacheWrite != nil {
		cacheWritePrice = *pricing.CacheWrite
	}

	nonReasoningOut := usage.Output - usage.Reasoning
	if nonReasoningOut < 0 {
		nonReasoningOut = 0
	}
	cost := (float64(usage.Input)*inPrice +
		float64(usage.CacheRead)*cacheReadPrice +
		float64(usage.CacheWrite)*cacheWritePrice +
		float64(nonReasoningOut)*outPrice +
		float64(usage.Reasoning)*reasonPrice) / 1e6
	return &cost
}

// ComputeRunCost combines per-step upstream costs with catalog estimates for steps lacking one,
// returning the total USD cost and its source ("upstream" | "estimated" | "mixed", or "" when unpriced).
// When steps is empty, doneCost (if non-nil) is treated as upstream, otherwise totalUsage is estimated.
func ComputeRunCost(steps []StepCost, totalUsage model.TokenUsage, doneCost *float64, pricing *Pricing) (*float64, string) {
	if len(steps) == 0 {
		if doneCost != nil {
			v := *doneCost
			return &v, CostSourceUpstream
		}
		if est := ComputeCostUSD(totalUsage, pricing); est != nil {
			return est, CostSourceEstimated
		}
		return nil, ""
	}

	var (
		total        float64
		hasAny       bool
		upstreamCnt  int
		estimatedCnt int
		unpricedCnt  int
	)
	for _, st := range steps {
		if st.UpstreamCostUSD != nil {
			total += *st.UpstreamCostUSD
			hasAny = true
			upstreamCnt++
			continue
		}
		if est := ComputeCostUSD(st.Usage, pricing); est != nil {
			total += *est
			hasAny = true
			estimatedCnt++
			continue
		}
		unpricedCnt++
	}
	if !hasAny {
		// If a fake/single-step runner emitted EventDone.CostUSD without step cost, use it.
		if doneCost != nil {
			v := *doneCost
			return &v, CostSourceUpstream
		}
		return nil, ""
	}
	switch {
	case upstreamCnt > 0 && estimatedCnt == 0 && unpricedCnt == 0:
		return &total, CostSourceUpstream
	case upstreamCnt == 0 && estimatedCnt > 0:
		return &total, CostSourceEstimated
	default:
		return &total, CostSourceMixed
	}
}

// AggregateCostSource combines cost_source values from priced runs.
// Legacy empty cost_source values on priced runs are treated as "estimated".
func AggregateCostSource(sources []string) string {
	if len(sources) == 0 {
		return ""
	}
	hasUpstream := false
	hasEstimated := false
	for _, s := range sources {
		switch s {
		case CostSourceUpstream:
			hasUpstream = true
		case CostSourceMixed:
			return CostSourceMixed
		default:
			hasEstimated = true
		}
	}
	switch {
	case hasUpstream && hasEstimated:
		return CostSourceMixed
	case hasUpstream:
		return CostSourceUpstream
	case hasEstimated:
		return CostSourceEstimated
	default:
		return ""
	}
}
