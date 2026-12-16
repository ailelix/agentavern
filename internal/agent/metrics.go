package agent

import (
	"time"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
)

const minTPSDurationSeconds = 0.05

type runMetrics struct {
	TTFTMs       *int64
	FirstTokenMs *int64
	TPS          *float64
	DurationMs   int64
	CostUSD      *float64
}

type metricsRecorder struct {
	now           func() time.Time
	start         time.Time
	firstAny      *time.Time
	curStep       int
	stepFirstText map[int]time.Time
	stepEnd       map[int]time.Time
}

func newMetricsRecorder(now func() time.Time) *metricsRecorder {
	if now == nil {
		now = time.Now
	}
	return &metricsRecorder{
		now:           now,
		start:         now(),
		curStep:       1,
		stepFirstText: make(map[int]time.Time),
		stepEnd:       make(map[int]time.Time),
	}
}

func (r *metricsRecorder) onEvent(ev llm.Event) {
	t := r.now()
	if r.firstAny == nil && ev.Kind != llm.EventError {
		tt := t
		r.firstAny = &tt
	}
	step := ev.Step
	if step <= 0 {
		step = r.curStep
	}
	switch ev.Kind {
	case llm.EventText:
		if _, ok := r.stepFirstText[step]; !ok {
			r.stepFirstText[step] = t
		}
	case llm.EventStepEnd:
		r.stepEnd[step] = t
		if ev.Step <= 0 {
			r.curStep++
		} else {
			r.curStep = ev.Step + 1
		}
	case llm.EventDone:
		if _, ok := r.stepEnd[step]; !ok {
			r.stepEnd[step] = t
		}
	}
}

func (r *metricsRecorder) finish(draftStep int, draftText string, usage model.TokenUsage, pricing *llm.Pricing) runMetrics {
	end := r.now()
	out := runMetrics{
		DurationMs: end.Sub(r.start).Milliseconds(),
		CostUSD:    ComputeCostUSD(usage, pricing),
	}
	if r.firstAny != nil {
		v := r.firstAny.Sub(r.start).Milliseconds()
		out.FirstTokenMs = &v
	}
	if draftStep > 0 {
		if ft, ok := r.stepFirstText[draftStep]; ok {
			ttft := ft.Sub(r.start).Milliseconds()
			out.TTFTMs = &ttft

			endAt := end
			if se, ok := r.stepEnd[draftStep]; ok {
				endAt = se
			}
			dt := endAt.Sub(ft).Seconds()
			if dt >= minTPSDurationSeconds {
				tps := float64(memory.EstimateTokens(draftText)) / dt
				out.TPS = &tps
			}
		}
	}
	return out
}

// ComputeCostUSD prices usage with per-million-token rates; nil when the model has no price.
func ComputeCostUSD(usage model.TokenUsage, pricing *llm.Pricing) *float64 {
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
