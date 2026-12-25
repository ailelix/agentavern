package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/ailelix/AgenTavern/internal/model"
)

func TestPatchGeminiFunctionCallSignatures(t *testing.T) {
	t.Run("preserves existing signature without modifying body", func(t *testing.T) {
		raw := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]},{"role":"model","parts":[{"functionCall":{"name":"state_patch","args":{}},"thoughtSignature":"real-sig"}]}]}`)
		patched, inherited, fallback, changed := patchGeminiFunctionCallSignatures(raw)
		if changed || inherited != 0 || fallback != 0 {
			t.Fatalf("expected unchanged, got changed=%v inherited=%d fallback=%d", changed, inherited, fallback)
		}
		if string(patched) != string(raw) {
			t.Fatalf("expected exact original bytes")
		}
	})

	t.Run("inherits sibling thought signature before using fallback", func(t *testing.T) {
		raw := []byte(`{"contents":[
			{"role":"user","parts":[{"text":"hi"}]},
			{"role":"model","parts":[{"thought":true,"text":"thinking","thoughtSignature":"sig-from-thought"},{"functionCall":{"name":"state_patch","args":{}}}]},
			{"role":"user","parts":[{"functionResponse":{"name":"state_patch","response":{"ok":true}}}]},
			{"role":"model","parts":[{"functionCall":{"name":"lore_read","args":{"id":1}}},{"functionCall":{"name":"lore_read","args":{"id":2}}}]}
		]}`)

		patched, inherited, fallback, changed := patchGeminiFunctionCallSignatures(raw)
		if !changed || inherited != 1 || fallback != 1 {
			t.Fatalf("got changed=%v inherited=%d fallback=%d, want true, 1, 1", changed, inherited, fallback)
		}

		var doc struct {
			Contents []struct {
				Role  string           `json:"role"`
				Parts []map[string]any `json:"parts"`
			} `json:"contents"`
		}
		if err := json.Unmarshal(patched, &doc); err != nil {
			t.Fatalf("unmarshal patched: %v", err)
		}

		if got := doc.Contents[1].Parts[1]["thoughtSignature"]; got != "sig-from-thought" {
			t.Fatalf("turn 1 fc thoughtSignature = %v, want sig-from-thought", got)
		}
		if got := doc.Contents[3].Parts[0]["thoughtSignature"]; got != geminiSkipThoughtSignatureValidator {
			t.Fatalf("turn 3 first parallel fc thoughtSignature = %v, want %s", got, geminiSkipThoughtSignatureValidator)
		}
		if _, exists := doc.Contents[3].Parts[1]["thoughtSignature"]; exists {
			t.Fatalf("second parallel fc should not receive redundant thoughtSignature: %+v", doc.Contents[3].Parts[1])
		}
	})
}

func TestGeminiMultiStepToolLoopThoughtSignatureReplay(t *testing.T) {
	var mu sync.Mutex
	var reqBodies []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)

		mu.Lock()
		reqBodies = append(reqBodies, body)
		step := len(reqBodies)
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		switch step {
		case 1:
			// Step 1: normal Gemini response with thoughtSignature directly on functionCall.
			flushWrite(w, `data: {"candidates":[{"content":{"parts":[{"thought":true,"text":"plan 1"},{"functionCall":{"id":"c1","name":"ping","args":{"n":1}},"thoughtSignature":"real-sig-1"}]},"finishReason":"STOP"}]}`+"\n\n")
		case 2:
			// Step 2: thoughtSignature attached to thought part, missing on functionCall.
			flushWrite(w, `data: {"candidates":[{"content":{"parts":[{"thought":true,"text":"plan 2","thoughtSignature":"real-sig-2-thought"},{"functionCall":{"id":"c2","name":"ping","args":{"n":2}}}]},"finishReason":"STOP"}]}`+"\n\n")
		case 3:
			// Step 3: Gemini omits thoughtSignature completely on a functionCall part.
			flushWrite(w, `data: {"candidates":[{"content":{"parts":[{"functionCall":{"id":"c3","name":"ping","args":{"n":3}}}]},"finishReason":"STOP"}]}`+"\n\n")
		default:
			flushWrite(w, `data: {"candidates":[{"content":{"parts":[{"text":"All done."}]},"finishReason":"STOP"}]}`+"\n\n")
		}
	}))
	defer srv.Close()

	target := &Target{
		Source:  model.SourceCustomGemini,
		BaseURL: srv.URL,
		Secrets: model.ProviderSecrets{APIKey: "gem-secret"},
		Model:   "gemini-3.8-flash",
	}

	req := Request{
		Messages: []Message{
			{Role: "user", Parts: []Part{{Text: "Run tools"}}},
		},
	}
	tools := []Tool{{
		Name:        "ping",
		Description: "test tool",
		Schema:      json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer"}}}`),
		Execute: func(_ context.Context, input json.RawMessage) (string, error) {
			return `{"ok":true}`, nil
		},
	}}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := Run(ctx, target, req, tools, 6, "auto")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	var gotCalls []*ToolCall
	var finalText string
	for ev := range ch {
		switch ev.Kind {
		case EventToolCall:
			gotCalls = append(gotCalls, ev.ToolCall)
		case EventText:
			finalText += ev.Text
		case EventError:
			t.Fatalf("unexpected EventError: %v", ev.Err)
		}
	}

	if finalText != "All done." {
		t.Fatalf("finalText = %q, want %q", finalText, "All done.")
	}
	if len(gotCalls) != 3 {
		t.Fatalf("got %d tool calls, want 3", len(gotCalls))
	}
	if gotCalls[0].ThoughtSignature != "real-sig-1" {
		t.Fatalf("call 0 ThoughtSignature = %q, want real-sig-1", gotCalls[0].ThoughtSignature)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(reqBodies) != 4 {
		t.Fatalf("expected 4 Gemini HTTP requests, got %d", len(reqBodies))
	}

	// Inspect the 4th request (contains all 3 prior model tool-call turns).
	finalReq := reqBodies[3]
	contents, _ := finalReq["contents"].([]any)
	var fcSigs []string
	for _, item := range contents {
		turn, _ := item.(map[string]any)
		if turn["role"] != "model" {
			continue
		}
		parts, _ := turn["parts"].([]any)
		for _, rp := range parts {
			p, _ := rp.(map[string]any)
			if p["functionCall"] != nil {
				sig, _ := p["thoughtSignature"].(string)
				fcSigs = append(fcSigs, sig)
			}
		}
	}
	wantSigs := []string{"real-sig-1", "real-sig-2-thought", geminiSkipThoughtSignatureValidator}
	if len(fcSigs) != len(wantSigs) {
		t.Fatalf("fcSigs = %v, want %v", fcSigs, wantSigs)
	}
	for i := range wantSigs {
		if fcSigs[i] != wantSigs[i] {
			t.Fatalf("fcSigs[%d] = %q, want %q (all=%v)", i, fcSigs[i], wantSigs[i], fcSigs)
		}
	}
}

func TestGeminiReplayPreservesToolCallThoughtSignature(t *testing.T) {
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		flushWrite(w, `data: {"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`+"\n\n")
	}))
	defer srv.Close()

	target := &Target{
		Source:  model.SourceCustomGemini,
		BaseURL: srv.URL,
		Secrets: model.ProviderSecrets{APIKey: "gem-secret"},
		Model:   "gemini-3.8-flash",
	}

	req := Request{
		Messages: []Message{
			{Role: "user", Parts: []Part{{Text: "turn 1"}}},
			{Role: "assistant", Parts: []Part{{ToolCall: &ToolCall{ID: "pseudo_1", Name: "lore_read", Input: json.RawMessage(`{"id":1}`)}}}},
			{Role: "tool", Parts: []Part{{ToolResult: &ToolResult{CallID: "pseudo_1", Name: "lore_read", Output: "lore"}}}},
			{Role: "assistant", Parts: []Part{{ToolCall: &ToolCall{ID: "real_1", Name: "state_patch", Input: json.RawMessage(`{"ops":[]}`), ThoughtSignature: "saved-real-sig"}}}},
			{Role: "tool", Parts: []Part{{ToolResult: &ToolResult{CallID: "real_1", Name: "state_patch", Output: "ok"}}}},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := Stream(ctx, target, req)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	collectEvents(t, ch)

	contents, _ := gotBody["contents"].([]any)
	var fcSigs []string
	for _, item := range contents {
		turn, _ := item.(map[string]any)
		if turn["role"] != "model" {
			continue
		}
		parts, _ := turn["parts"].([]any)
		for _, rp := range parts {
			p, _ := rp.(map[string]any)
			if p["functionCall"] != nil {
				sig, _ := p["thoughtSignature"].(string)
				fcSigs = append(fcSigs, sig)
			}
		}
	}
	want := []string{geminiSkipThoughtSignatureValidator, "saved-real-sig"}
	if len(fcSigs) != len(want) || fcSigs[0] != want[0] || fcSigs[1] != want[1] {
		t.Fatalf("replayed fc thoughtSignatures = %v, want %v", fcSigs, want)
	}
}
