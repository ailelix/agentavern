package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ailelix/AgenTavern/internal/model"
)

func f64p(v float64) *float64 { return &v }

func TestOpenRouterSSECostCaptureNoBufferingAndBYOK(t *testing.T) {
	gate := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		// First chunk arrives before gate closes -> verifies zero buffering.
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		flusher.Flush()

		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
		// Split the final usage chunk across two writes to test partial-line handling.
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20,"cost":0.002,`)
		flusher.Flush()
		_, _ = fmt.Fprint(w, `"cost_details":{"upstream_inference_cost":0.008}}}`+"\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	collector := newCostCollector()
	ctx := WithCostCollector(context.Background(), collector)
	client := &http.Client{Transport: NewOpenRouterCostTransport(nil)}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader(`{}`))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()

	// Must read first chunk BEFORE closing gate.
	buf := make([]byte, 256)
	readCh := make(chan string, 1)
	go func() {
		n, _ := resp.Body.Read(buf)
		readCh <- string(buf[:n])
	}()

	select {
	case chunk := <-readCh:
		if !strings.Contains(chunk, `"hi"`) {
			t.Fatalf("unexpected first chunk: %q", chunk)
		}
	case <-time.After(time.Second):
		t.Fatalf("SSE stream was buffered waiting for remaining chunks")
	}

	close(gate)
	if _, err := io.ReadAll(resp.Body); err != nil {
		t.Fatalf("ReadAll: %v", err)
	}

	got := collector.CostAt(0)
	if got == nil || math.Abs(*got-0.01) > 1e-12 {
		t.Fatalf("CostAt(0) = %v, want 0.01 (0.002 + 0.008 BYOK)", got)
	}
}

func TestOpenRouterMultiStepRunMixedCostAndCancellation(t *testing.T) {
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := step.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		switch n {
		case 1:
			// Step 1: tool call WITH upstream cost 0.01.
			_, _ = fmt.Fprint(w, `data: {"id":"1","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"ping","arguments":"{}"}}]}}]}`+"\n\n")
			_, _ = fmt.Fprint(w, `data: {"id":"1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":100,"completion_tokens":10,"cost":0.01}}`+"\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		case 2:
			// Step 2: tool call WITHOUT upstream cost (catalog fallback).
			_, _ = fmt.Fprint(w, `data: {"id":"2","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"c2","type":"function","function":{"name":"ping","arguments":"{}"}}]}}]}`+"\n\n")
			_, _ = fmt.Fprint(w, `data: {"id":"2","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1000,"completion_tokens":500}}`+"\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		default:
			// Step 3: final text WITH BYOK upstream cost (0.005 + 0.015 = 0.02).
			_, _ = fmt.Fprint(w, `data: {"id":"3","choices":[{"index":0,"delta":{"role":"assistant","content":"Done."}}]}`+"\n\n")
			_, _ = fmt.Fprint(w, `data: {"id":"3","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":200,"completion_tokens":20,"cost":0.005,"cost_details":{"upstream_inference_cost":0.015}}}`+"\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}
		flusher.Flush()
	}))
	defer srv.Close()

	pricing := &Pricing{Input: f64p(1.0), Output: f64p(2.0)}
	target := &Target{
		Source:  model.SourceOpenRouter,
		BaseURL: srv.URL,
		Secrets: model.ProviderSecrets{APIKey: "sk-test-never-logged"},
		Model:   "openai/gpt-4o-mini",
		Pricing: pricing,
	}
	tools := []Tool{{
		Name:   "ping",
		Schema: json.RawMessage(`{"type":"object","properties":{}}`),
		Execute: func(context.Context, json.RawMessage) (string, error) {
			return "pong", nil
		},
	}}

	ch, err := Run(context.Background(), target, Request{
		Messages: []Message{{Role: "user", Parts: []Part{{Text: "go"}}}},
	}, tools, 5, "auto")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	var stepCosts []StepCost
	var totalUsage model.TokenUsage
	var doneCost *float64
	for ev := range ch {
		switch ev.Kind {
		case EventStepEnd:
			stepCosts = append(stepCosts, StepCost{Usage: ev.Usage, UpstreamCostUSD: ev.CostUSD})
		case EventDone:
			totalUsage = ev.Usage
			doneCost = ev.CostUSD
		case EventError:
			t.Fatalf("unexpected EventError: %v", ev.Err)
		}
	}

	if len(stepCosts) != 3 {
		t.Fatalf("expected 3 steps, got %d", len(stepCosts))
	}
	if stepCosts[0].UpstreamCostUSD == nil || math.Abs(*stepCosts[0].UpstreamCostUSD-0.01) > 1e-12 {
		t.Fatalf("step 0 cost = %v, want 0.01", stepCosts[0].UpstreamCostUSD)
	}
	if stepCosts[1].UpstreamCostUSD != nil {
		t.Fatalf("step 1 cost = %v, want nil", stepCosts[1].UpstreamCostUSD)
	}
	if stepCosts[2].UpstreamCostUSD == nil || math.Abs(*stepCosts[2].UpstreamCostUSD-0.02) > 1e-12 {
		t.Fatalf("step 2 cost = %v, want 0.02", stepCosts[2].UpstreamCostUSD)
	}

	// Step 2 estimate: (1000*1 + 500*2) / 1e6 = 0.002. Total = 0.01 + 0.002 + 0.02 = 0.032.
	cost, source := ComputeRunCost(stepCosts, totalUsage, doneCost, pricing)
	if source != CostSourceMixed {
		t.Fatalf("source = %q, want %q", source, CostSourceMixed)
	}
	if cost == nil || math.Abs(*cost-0.032) > 1e-12 {
		t.Fatalf("total cost = %v, want 0.032", cost)
	}
}

func TestOpenRouterCancelledStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, `data: {"id":"1","choices":[{"index":0,"delta":{"role":"assistant","content":"partial"}}]}`+"\n\n")
		flusher.Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	target := &Target{
		Source:  model.SourceOpenRouter,
		BaseURL: srv.URL,
		Secrets: model.ProviderSecrets{APIKey: "sk-cancel"},
		Model:   "openai/gpt-4o-mini",
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := Run(ctx, target, Request{
		Messages: []Message{{Role: "user", Parts: []Part{{Text: "hi"}}}},
	}, nil, 1, "")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	sawText := false
	sawDone := false
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev := range ch {
			if ev.Kind == EventText {
				sawText = true
				cancel()
			}
			if ev.Kind == EventDone {
				sawDone = true
			}
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("cancelled SSE stream did not terminate promptly")
	}
	if !sawText || sawDone {
		t.Fatalf("sawText=%v sawDone=%v, want sawText=true and sawDone=false", sawText, sawDone)
	}
}

func TestComputeRunCostVariants(t *testing.T) {
	pricing := &Pricing{Input: f64p(2.0), Output: f64p(4.0)}

	// All upstream.
	cost, src := ComputeRunCost([]StepCost{
		{Usage: model.TokenUsage{Input: 100}, UpstreamCostUSD: f64p(0.01)},
		{Usage: model.TokenUsage{Input: 200}, UpstreamCostUSD: f64p(0.02)},
	}, model.TokenUsage{}, nil, pricing)
	if src != CostSourceUpstream || cost == nil || math.Abs(*cost-0.03) > 1e-12 {
		t.Fatalf("upstream: cost=%v src=%q", cost, src)
	}

	// All estimated.
	cost, src = ComputeRunCost([]StepCost{
		{Usage: model.TokenUsage{Input: 1000, Output: 500}},
	}, model.TokenUsage{Input: 1000, Output: 500}, nil, pricing)
	want := (1000*2.0 + 500*4.0) / 1e6
	if src != CostSourceEstimated || cost == nil || math.Abs(*cost-want) > 1e-12 {
		t.Fatalf("estimated: cost=%v src=%q", cost, src)
	}

	// Mixed (upstream + unpriced).
	cost, src = ComputeRunCost([]StepCost{
		{Usage: model.TokenUsage{Input: 100}, UpstreamCostUSD: f64p(0.01)},
		{Usage: model.TokenUsage{Input: 100}},
	}, model.TokenUsage{}, nil, nil)
	if src != CostSourceMixed || cost == nil || math.Abs(*cost-0.01) > 1e-12 {
		t.Fatalf("mixed with unpriced: cost=%v src=%q", cost, src)
	}

	// Unpriced completely.
	cost, src = ComputeRunCost(nil, model.TokenUsage{Input: 100}, nil, nil)
	if cost != nil || src != "" {
		t.Fatalf("unpriced: cost=%v src=%q", cost, src)
	}
}

func TestExtractOpenRouterCostBYOKWithoutTopLevelCost(t *testing.T) {
	payload := []byte(`{"usage":{"prompt_tokens":100,"completion_tokens":20,"cost_details":{"upstream_inference_cost":0.0125}}}`)
	got, ok := extractOpenRouterCost(payload)
	if !ok || math.Abs(got-0.0125) > 1e-12 {
		t.Fatalf("extractOpenRouterCost = (%v, %v), want (0.0125, true)", got, ok)
	}
}
