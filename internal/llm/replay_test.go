package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ailelix/AgenTavern/internal/model"
)

func collectEvents(t *testing.T, ch <-chan Event) (text string, reasoning string, done *Event) {
	t.Helper()
	var tb, rb strings.Builder
	for ev := range ch {
		switch ev.Kind {
		case EventText:
			tb.WriteString(ev.Text)
		case EventReasoning:
			rb.WriteString(ev.Text)
		case EventDone:
			copyEv := ev
			done = &copyEv
		case EventError:
			t.Fatalf("unexpected EventError: %v", ev.Err)
		}
	}
	if done == nil {
		t.Fatal("stream closed without EventDone")
	}
	return tb.String(), rb.String(), done
}

func sampleLayeredRequest() Request {
	return Request{
		Messages: []Message{
			{
				Role: "system",
				Parts: []Part{
					{Text: "Layer 1 stable prefix.", CacheBreak: true},
				},
			},
			{
				Role: "user",
				Parts: []Part{
					{Text: "Hello"},
				},
			},
			{
				Role: "assistant",
				Parts: []Part{
					{Text: "Hi there"},
				},
			},
			{
				Role: "user",
				Parts: []Part{
					{Text: "What next?", CacheBreak: true},
					{Text: "Layer 4 volatile tail.", CacheBreak: false},
				},
			},
		},
	}
}

func flushWrite(w http.ResponseWriter, chunk string) {
	_, _ = fmt.Fprint(w, chunk)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func TestReplayAnthropic(t *testing.T) {
	var gotPath string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)

		w.Header().Set("Content-Type", "text/event-stream")
		flushWrite(w, `data: {"type":"message_start","message":{"id":"msg_1","model":"claude-sonnet-4","usage":{"input_tokens":120,"cache_read_input_tokens":80,"cache_creation_input_tokens":20}}}`+"\n\n")
		flushWrite(w, `data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`+"\n\n")
		flushWrite(w, `data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Plan."}}`+"\n\n")
		flushWrite(w, `data: {"type":"content_block_stop","index":0}`+"\n\n")
		flushWrite(w, `data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`+"\n\n")
		flushWrite(w, `data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"First "}}`+"\n\n")
		time.Sleep(50 * time.Millisecond)
		flushWrite(w, `data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"part."}}`+"\n\n")
		flushWrite(w, `data: {"type":"content_block_stop","index":1}`+"\n\n")
		flushWrite(w, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":15}}`+"\n\n")
		flushWrite(w, `data: {"type":"message_stop"}`+"\n\n")
	}))
	defer srv.Close()

	target := &Target{
		Source:          model.SourceCustomAnthropic,
		BaseURL:         srv.URL,
		Secrets:         model.ProviderSecrets{APIKey: "sk-ant-secret"},
		Model:           "claude-sonnet-4",
		Temperature:     floatPtr(0.7),
		MaxOutputTokens: intPtr(512),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := Stream(ctx, target, sampleLayeredRequest())
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	text, reasoning, done := collectEvents(t, ch)

	if text != "First part." {
		t.Fatalf("text = %q, want %q", text, "First part.")
	}
	if reasoning != "Plan." {
		t.Fatalf("reasoning = %q, want %q", reasoning, "Plan.")
	}
	if done.Usage.Input != 120 || done.Usage.Output != 15 || done.Usage.CacheRead != 80 || done.Usage.CacheWrite != 20 {
		t.Fatalf("unexpected usage: %+v", done.Usage)
	}
	if gotPath != "/v1/messages" {
		t.Fatalf("path = %q, want /v1/messages", gotPath)
	}

	// Verify Anthropic system block cache_control and last-user breakpoint vs tail.
	sysBlocks, _ := gotBody["system"].([]any)
	if len(sysBlocks) == 0 {
		t.Fatalf("missing system blocks in body: %+v", gotBody)
	}
	lastSys, _ := sysBlocks[len(sysBlocks)-1].(map[string]any)
	if lastSys["cache_control"] == nil {
		t.Fatalf("expected cache_control on last system block, got %+v", lastSys)
	}

	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(msgs))
	}
	lastMsg, _ := msgs[2].(map[string]any)
	parts, _ := lastMsg["content"].([]any)
	if len(parts) != 2 {
		t.Fatalf("expected 2 parts in final user message, got %d", len(parts))
	}
	p0, _ := parts[0].(map[string]any)
	p1, _ := parts[1].(map[string]any)
	if p0["cache_control"] == nil {
		t.Fatalf("expected cache_control on history part (CacheBreak=true), got %+v", p0)
	}
	if p1["cache_control"] != nil {
		t.Fatalf("expected NO cache_control on tail part (CacheBreak=false), got %+v", p1)
	}
}

func TestReplayOpenAIChat(t *testing.T) {
	var gotPath string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)

		w.Header().Set("Content-Type", "text/event-stream")
		flushWrite(w, `data: {"choices":[{"index":0,"delta":{"reasoning_content":"Think "}}]}`+"\n\n")
		flushWrite(w, `data: {"choices":[{"index":0,"delta":{"content":"Hello "}}]}`+"\n\n")
		time.Sleep(50 * time.Millisecond)
		flushWrite(w, `data: {"choices":[{"index":0,"delta":{"content":"world"}}]}`+"\n\n")
		flushWrite(w, `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":50,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":30}}}`+"\n\n")
		flushWrite(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	target := &Target{
		Source:  model.SourceCustomOpenAIChat,
		BaseURL: srv.URL,
		Secrets: model.ProviderSecrets{APIKey: "sk-openai-secret"},
		Model:   "gpt-4o",
		TopP:    floatPtr(0.9),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := Stream(ctx, target, sampleLayeredRequest())
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	text, reasoning, done := collectEvents(t, ch)

	if text != "Hello world" {
		t.Fatalf("text = %q, want %q", text, "Hello world")
	}
	if reasoning != "Think " {
		t.Fatalf("reasoning = %q, want %q", reasoning, "Think ")
	}
	if done.Usage.Output != 10 || done.Usage.CacheRead != 30 {
		t.Fatalf("unexpected usage: %+v", done.Usage)
	}
	if gotPath != "/chat/completions" {
		t.Fatalf("path = %q, want /chat/completions", gotPath)
	}
	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) == 0 {
		t.Fatalf("missing messages in body")
	}
	first, _ := msgs[0].(map[string]any)
	if first["role"] != "system" {
		t.Fatalf("first message role = %v, want system", first["role"])
	}
}

func TestReplayOpenAIResponses(t *testing.T) {
	var gotPath string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)

		w.Header().Set("Content-Type", "text/event-stream")
		flushWrite(w, "event: response.output_text.delta\n")
		flushWrite(w, `data: {"delta":"Resp "}`+"\n\n")
		time.Sleep(50 * time.Millisecond)
		flushWrite(w, "event: response.output_text.delta\n")
		flushWrite(w, `data: {"delta":"OK"}`+"\n\n")
		flushWrite(w, "event: response.completed\n")
		flushWrite(w, `data: {"response":{"usage":{"input_tokens":40,"output_tokens":7,"input_tokens_details":{"cached_tokens":20}}}}`+"\n\n")
	}))
	defer srv.Close()

	target := &Target{
		Source:  model.SourceCustomOpenAIResponses,
		BaseURL: srv.URL,
		Secrets: model.ProviderSecrets{APIKey: "sk-resp-secret"},
		Model:   "o3",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := Stream(ctx, target, sampleLayeredRequest())
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	text, _, done := collectEvents(t, ch)

	if text != "Resp OK" {
		t.Fatalf("text = %q, want %q", text, "Resp OK")
	}
	if done.Usage.Output != 7 || done.Usage.CacheRead != 20 {
		t.Fatalf("unexpected usage: %+v", done.Usage)
	}
	if gotPath != "/responses" {
		t.Fatalf("path = %q, want /responses", gotPath)
	}
	if _, ok := gotBody["instructions"]; !ok {
		t.Fatalf("expected instructions in responses request body: %+v", gotBody)
	}
}

func TestReplayGemini(t *testing.T) {
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)

		w.Header().Set("Content-Type", "text/event-stream")
		flushWrite(w, `data: {"candidates":[{"content":{"parts":[{"text":"Gem "}]}}]}`+"\n\n")
		time.Sleep(50 * time.Millisecond)
		flushWrite(w, `data: {"candidates":[{"content":{"parts":[{"text":"done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":9,"thoughtsTokenCount":4,"cachedContentTokenCount":60}}`+"\n\n")
	}))
	defer srv.Close()

	target := &Target{
		Source:  model.SourceCustomGemini,
		BaseURL: srv.URL,
		Secrets: model.ProviderSecrets{APIKey: "gem-secret"},
		Model:   "gemini-2.5-flash",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := Stream(ctx, target, sampleLayeredRequest())
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	text, _, done := collectEvents(t, ch)

	if text != "Gem done" {
		t.Fatalf("text = %q, want %q", text, "Gem done")
	}
	if done.Usage.Input != 40 || done.Usage.Output != 9 || done.Usage.Reasoning != 4 || done.Usage.CacheRead != 60 {
		t.Fatalf("unexpected usage: %+v", done.Usage)
	}
	if gotBody["systemInstruction"] == nil {
		t.Fatalf("expected systemInstruction in Gemini request body: %+v", gotBody)
	}
	contents, _ := gotBody["contents"].([]any)
	if len(contents) != 3 {
		t.Fatalf("expected 3 contents entries, got %d", len(contents))
	}
	wantRoles := []string{"user", "model", "user"}
	for i, c := range contents {
		m, _ := c.(map[string]any)
		if m["role"] != wantRoles[i] {
			t.Fatalf("contents[%d].role = %v, want %q", i, m["role"], wantRoles[i])
		}
	}
}

func TestRunTwoStepToolLoopReplay(t *testing.T) {
	var requests []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		requests = append(requests, body)

		w.Header().Set("Content-Type", "text/event-stream")
		if len(requests) == 1 {
			flushWrite(w, `data: {"choices":[{"index":0,"delta":{"reasoning_content":"need lookup"}}]}`+"\n\n")
			flushWrite(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"fake_lookup","arguments":"{\"q\":\"tavern\"}"}}]}}]}`+"\n\n")
			flushWrite(w, `data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":30,"completion_tokens":8}}`+"\n\n")
			flushWrite(w, "data: [DONE]\n\n")
			return
		}
		flushWrite(w, `data: {"choices":[{"index":0,"delta":{"content":"Final prose."}}]}`+"\n\n")
		flushWrite(w, `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":50,"completion_tokens":6}}`+"\n\n")
		flushWrite(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	target := &Target{
		Source:  model.SourceCustomOpenAIChat,
		BaseURL: srv.URL,
		Secrets: model.ProviderSecrets{APIKey: "sk-ds-secret"},
		Model:   "deepseek-reasoner",
		Dialect: "deepseek",
	}

	tools := []Tool{{
		Name:        "fake_lookup",
		Description: "lookup",
		Schema:      json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`),
		Execute: func(_ context.Context, input json.RawMessage) (string, error) {
			return "found:" + string(input), nil
		},
	}}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := Run(ctx, target, Request{
		Messages: []Message{
			{Role: "system", Parts: []Part{{Text: "sys"}}},
			{Role: "user", Parts: []Part{{Text: "go"}}},
		},
	}, tools, 4, "auto")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	var kinds []string
	var stepEnds []Event
	for ev := range ch {
		if ev.Kind == EventError {
			t.Fatalf("unexpected error: %v", ev.Err)
		}
		if ev.Kind == EventReasoning {
			continue
		}
		kinds = append(kinds, string(ev.Kind))
		if ev.Kind == EventStepEnd {
			stepEnds = append(stepEnds, ev)
		}
	}

	wantOrder := []string{"tool_call", "tool_result", "step_end", "text", "step_end", "done"}
	if fmt.Sprint(kinds) != fmt.Sprint(wantOrder) {
		t.Fatalf("event order = %v, want %v", kinds, wantOrder)
	}
	if len(stepEnds) != 2 || !stepEnds[0].HadToolCalls || stepEnds[0].Step != 1 || stepEnds[1].HadToolCalls || stepEnds[1].Step != 2 || stepEnds[1].Text != "Final prose." {
		t.Fatalf("unexpected stepEnds: %+v", stepEnds)
	}

	if len(requests) != 2 {
		t.Fatalf("expected 2 HTTP requests, got %d", len(requests))
	}
	msgs2, _ := requests[1]["messages"].([]any)
	var hasToolCallMsg, hasToolResultMsg, hasReasoning bool
	for _, m := range msgs2 {
		mm, _ := m.(map[string]any)
		if mm["role"] == "assistant" && mm["tool_calls"] != nil {
			hasToolCallMsg = true
			if rc, _ := mm["reasoning_content"].(string); rc == "need lookup" {
				hasReasoning = true
			}
		}
		if mm["role"] == "tool" && mm["tool_call_id"] == "call_1" {
			hasToolResultMsg = true
		}
	}
	if !hasToolCallMsg || !hasToolResultMsg || !hasReasoning {
		t.Fatalf("second request missing expected replay fields: toolCall=%v toolResult=%v reasoning=%v msgs=%+v",
			hasToolCallMsg, hasToolResultMsg, hasReasoning, msgs2)
	}
}

func TestParamsOmittedWhenNil(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)

		w.Header().Set("Content-Type", "text/event-stream")
		flushWrite(w, `data: {"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":1}}`+"\n\n")
		flushWrite(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	target := &Target{
		Source:  model.SourceCustomOpenAIChat,
		BaseURL: srv.URL,
		Secrets: model.ProviderSecrets{APIKey: "sk-nil-params"},
		Model:   "gpt-4o",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := Stream(ctx, target, sampleLayeredRequest())
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	_, _, _ = collectEvents(t, ch)

	for _, forbidden := range []string{"temperature", "top_p", "max_tokens", "max_completion_tokens", "reasoning_effort"} {
		if _, exists := gotBody[forbidden]; exists {
			t.Fatalf("expected %q to be omitted when nil/empty, got %v in body %+v", forbidden, gotBody[forbidden], gotBody)
		}
	}
}

func TestReplayKeylessCustomOpenAIChatOmitsAuth(t *testing.T) {
	var hasAuthHeader bool
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, hasAuthHeader = r.Header["Authorization"]
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		flushWrite(w, `data: {"choices":[{"index":0,"delta":{"content":"local ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`+"\n\n")
		flushWrite(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	target := &Target{
		Source:  model.SourceCustomOpenAIChat,
		BaseURL: srv.URL,
		Model:   "llama3.2",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := Stream(ctx, target, sampleLayeredRequest())
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	text, _, _ := collectEvents(t, ch)
	if text != "local ok" {
		t.Fatalf("text = %q, want %q", text, "local ok")
	}
	if hasAuthHeader || gotAuth != "" {
		t.Fatalf("expected no Authorization header for keyless compat.Chat, got present=%v value=%q", hasAuthHeader, gotAuth)
	}
}

func TestReplayMiniMaxCustomBaseURL(t *testing.T) {
	var gotPath, gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("x-api-key")
		w.Header().Set("Content-Type", "text/event-stream")
		flushWrite(w, `data: {"type":"message_start","message":{"id":"msg_mm","model":"MiniMax-M2.5","usage":{"input_tokens":10}}}`+"\n\n")
		flushWrite(w, `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`+"\n\n")
		flushWrite(w, `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"mm ok"}}`+"\n\n")
		flushWrite(w, `data: {"type":"content_block_stop","index":0}`+"\n\n")
		flushWrite(w, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`+"\n\n")
		flushWrite(w, `data: {"type":"message_stop"}`+"\n\n")
	}))
	defer srv.Close()

	target := &Target{
		Source:  model.SourceMiniMax,
		BaseURL: srv.URL,
		Secrets: model.ProviderSecrets{APIKey: "mm-secret"},
		Model:   "MiniMax-M2.5",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := Stream(ctx, target, sampleLayeredRequest())
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	text, _, _ := collectEvents(t, ch)
	if text != "mm ok" {
		t.Fatalf("text = %q, want %q", text, "mm ok")
	}
	if gotPath != "/v1/messages" || gotKey != "mm-secret" {
		t.Fatalf("unexpected minimax request path=%q key=%q", gotPath, gotKey)
	}
}

func promptInputTokens(u model.TokenUsage) int64 {
	return u.Input + u.CacheRead + u.CacheWrite
}

func TestStepEndUsage(t *testing.T) {
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "text/event-stream")
		if requests == 1 {
			flushWrite(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"fake_lookup","arguments":"{\"q\":\"tavern\"}"}}]}}]}`+"\n\n")
			flushWrite(w, `data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":30,"completion_tokens":8}}`+"\n\n")
			flushWrite(w, "data: [DONE]\n\n")
			return
		}
		flushWrite(w, `data: {"choices":[{"index":0,"delta":{"content":"Final prose."}}]}`+"\n\n")
		flushWrite(w, `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":50,"completion_tokens":6}}`+"\n\n")
		flushWrite(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	target := &Target{
		Source:  model.SourceCustomOpenAIChat,
		BaseURL: srv.URL,
		Secrets: model.ProviderSecrets{APIKey: "sk-step-usage"},
		Model:   "gpt-4o",
	}
	tools := []Tool{{
		Name:        "fake_lookup",
		Description: "lookup",
		Schema:      json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`),
		Execute: func(_ context.Context, input json.RawMessage) (string, error) {
			return "found", nil
		},
	}}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := Run(ctx, target, Request{
		Messages: []Message{
			{Role: "system", Parts: []Part{{Text: "sys"}}},
			{Role: "user", Parts: []Part{{Text: "go"}}},
		},
	}, tools, 4, "auto")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	var stepEnds []Event
	for ev := range ch {
		if ev.Kind == EventError {
			t.Fatalf("unexpected error: %v", ev.Err)
		}
		if ev.Kind == EventStepEnd {
			stepEnds = append(stepEnds, ev)
		}
	}
	if len(stepEnds) != 2 {
		t.Fatalf("got %d EventStepEnd events, want 2: %+v", len(stepEnds), stepEnds)
	}
	if got := promptInputTokens(stepEnds[0].Usage); got != 30 {
		t.Fatalf("step 1 input usage = %d, want 30 (%+v)", got, stepEnds[0].Usage)
	}
	if got := promptInputTokens(stepEnds[1].Usage); got != 50 {
		t.Fatalf("step 2 input usage = %d, want 50 (%+v)", got, stepEnds[1].Usage)
	}
}

func TestStepEndUsageSingleStep(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flushWrite(w, `data: {"choices":[{"index":0,"delta":{"content":"Single step."}}]}`+"\n\n")
		flushWrite(w, `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":42,"completion_tokens":4}}`+"\n\n")
		flushWrite(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	target := &Target{
		Source:  model.SourceCustomOpenAIChat,
		BaseURL: srv.URL,
		Secrets: model.ProviderSecrets{APIKey: "sk-single-step"},
		Model:   "gpt-4o",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := Stream(ctx, target, sampleLayeredRequest())
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	var stepEnds []Event
	for ev := range ch {
		if ev.Kind == EventError {
			t.Fatalf("unexpected error: %v", ev.Err)
		}
		if ev.Kind == EventStepEnd {
			stepEnds = append(stepEnds, ev)
		}
	}
	if len(stepEnds) != 1 {
		t.Fatalf("got %d EventStepEnd events, want 1: %+v", len(stepEnds), stepEnds)
	}
	if got := promptInputTokens(stepEnds[0].Usage); got != 42 {
		t.Fatalf("single step input usage = %d, want 42 (%+v)", got, stepEnds[0].Usage)
	}
}
