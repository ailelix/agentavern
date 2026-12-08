package agent

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
)

func float64Ptr(v float64) *float64 { return &v }

func TestMetricsRecorder(t *testing.T) {
	base := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	now := base
	rec := newMetricsRecorder(func() time.Time { return now })

	// Step 1: tool call at t=500ms, step ends at t=1000ms.
	now = base.Add(500 * time.Millisecond)
	rec.onEvent(llm.Event{Kind: llm.EventToolCall, Step: 1, ToolCall: &llm.ToolCall{ID: "c1", Name: "lore_search"}})
	now = base.Add(1000 * time.Millisecond)
	rec.onEvent(llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: true})

	// Step 2: first text at t=2s, ends at t=4s, draft is 200 Chinese characters.
	now = base.Add(2000 * time.Millisecond)
	rec.onEvent(llm.Event{Kind: llm.EventText, Step: 2, Text: "开始"})
	now = base.Add(4000 * time.Millisecond)
	rec.onEvent(llm.Event{Kind: llm.EventStepEnd, Step: 2, HadToolCalls: false})

	draft := strings.Repeat("汉", 200)
	usage := model.TokenUsage{
		Input:      1000,
		Output:     500,
		CacheRead:  200,
		CacheWrite: 100,
		Reasoning:  150,
	}

	// Case 1: pricing is nil -> CostUSD must be nil.
	mNil := rec.finish(2, draft, usage, nil)
	if mNil.TTFTMs == nil || *mNil.TTFTMs != 2000 {
		t.Fatalf("TTFTMs = %v, want 2000", mNil.TTFTMs)
	}
	if mNil.FirstTokenMs == nil || *mNil.FirstTokenMs != 500 {
		t.Fatalf("FirstTokenMs = %v, want 500", mNil.FirstTokenMs)
	}
	wantTPS := float64(memory.EstimateTokens(draft)) / 2.0
	if mNil.TPS == nil || math.Abs(*mNil.TPS-wantTPS) > 1e-9 {
		t.Fatalf("TPS = %v, want %v", mNil.TPS, wantTPS)
	}
	if mNil.DurationMs != 4000 {
		t.Fatalf("DurationMs = %d, want 4000", mNil.DurationMs)
	}
	if mNil.CostUSD != nil {
		t.Fatalf("expected nil CostUSD when pricing is nil, got %v", *mNil.CostUSD)
	}

	// Case 2: explicit pricing -> CostUSD matches formula.
	pricing := &llm.Pricing{
		Input:      float64Ptr(1.5),
		Output:     float64Ptr(6.0),
		Reasoning:  float64Ptr(3.0),
		CacheRead:  float64Ptr(0.15),
		CacheWrite: float64Ptr(1.875),
	}
	mCost := rec.finish(2, draft, usage, pricing)
	wantCost := (1000*1.5 + 200*0.15 + 100*1.875 + (500-150)*6.0 + 150*3.0) / 1e6
	if mCost.CostUSD == nil || math.Abs(*mCost.CostUSD-wantCost) > 1e-12 {
		t.Fatalf("CostUSD = %v, want %v", mCost.CostUSD, wantCost)
	}

	// Case 3: reasoning price missing -> output price; cache prices missing -> input price.
	pricingNoReason := &llm.Pricing{
		Input:  float64Ptr(2.0),
		Output: float64Ptr(8.0),
	}
	mFallback := rec.finish(2, draft, usage, pricingNoReason)
	wantFallback := (1000*2.0 + 200*2.0 + 100*2.0 + (500-150)*8.0 + 150*8.0) / 1e6
	if mFallback.CostUSD == nil || math.Abs(*mFallback.CostUSD-wantFallback) > 1e-12 {
		t.Fatalf("CostUSD fallback = %v, want %v", mFallback.CostUSD, wantFallback)
	}

	// Case 4: sub-50ms text stream -> TPS is nil.
	now2 := base
	recFast := newMetricsRecorder(func() time.Time { return now2 })
	now2 = base.Add(10 * time.Millisecond)
	recFast.onEvent(llm.Event{Kind: llm.EventText, Step: 1, Text: "hi"})
	now2 = base.Add(30 * time.Millisecond)
	recFast.onEvent(llm.Event{Kind: llm.EventStepEnd, Step: 1})
	mFast := recFast.finish(1, "hi", usage, nil)
	if mFast.TPS != nil {
		t.Fatalf("expected nil TPS when duration < 0.05s, got %v", *mFast.TPS)
	}
}
