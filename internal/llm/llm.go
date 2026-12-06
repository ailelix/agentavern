// Package llm adapts AgenTavern connections and layered requests onto GoAI streaming providers.
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/zendev-sh/goai"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
	"github.com/zendev-sh/goai/provider/google"
	"github.com/zendev-sh/goai/provider/openai"

	"github.com/ailelix/AgenTavern/internal/model"
)

// EventKind identifies a streaming event emitted by Stream.
type EventKind string

const (
	EventText      EventKind = "text"
	EventReasoning EventKind = "reasoning"
	EventDone      EventKind = "done"
	EventError     EventKind = "error"
)

// Event represents one chunk or terminal status from a streaming LLM call.
type Event struct {
	Kind   EventKind
	Text   string
	Usage  model.TokenUsage // populated only when Kind == EventDone
	Finish string           // populated only when Kind == EventDone
	Err    error            // populated only when Kind == EventError
}

// Part is a text block within a Message, optionally marking an Anthropic prompt cache breakpoint.
type Part struct {
	Text       string
	CacheBreak bool
}

// Message is one turn in a Request. The first message is expected to have Role == "system".
type Message struct {
	Role  string // system | user | assistant
	Parts []Part
}

// Request carries the ordered messages sent to a provider.
type Request struct {
	Messages []Message
}

// Stream constructs a GoAI model from conn and starts a streaming generation call.
// The caller controls timeouts and cancellation via ctx (never via goai.WithTimeout).
// The returned channel closes after emitting a terminal EventDone or EventError.
func Stream(ctx context.Context, conn *model.Connection, req Request) (<-chan Event, error) {
	if conn == nil {
		return nil, errors.New("llm: connection is nil")
	}

	systemParts, convMsgs, err := splitRequestMessages(req.Messages)
	if err != nil {
		return nil, err
	}

	langModel, providerOpts, err := buildModel(conn, systemParts)
	if err != nil {
		return nil, err
	}

	opts := make([]goai.Option, 0, 8)
	if sysText := joinSystemParts(systemParts); sysText != "" {
		opts = append(opts, goai.WithSystem(sysText))
	}
	if len(convMsgs) > 0 {
		opts = append(opts, goai.WithMessages(convMsgs...))
	}
	if len(providerOpts) > 0 {
		opts = append(opts, goai.WithProviderOptions(providerOpts))
	}
	opts = append(opts, mapParams(conn.Params)...)

	ts, err := goai.StreamText(ctx, langModel, opts...)
	if err != nil {
		return nil, sanitizeError(err, conn.APIKey)
	}

	out := make(chan Event, 32)
	go forwardStream(ctx, ts, conn.APIKey, out)
	return out, nil
}

func forwardStream(ctx context.Context, ts *goai.TextStream, apiKey string, out chan<- Event) {
	defer close(out)

	for chunk := range ts.Stream() {
		switch chunk.Type {
		case provider.ChunkText:
			if !sendEvent(ctx, out, Event{Kind: EventText, Text: chunk.Text}) {
				return
			}
		case provider.ChunkReasoning:
			if !sendEvent(ctx, out, Event{Kind: EventReasoning, Text: chunk.Text}) {
				return
			}
		}
	}

	res := ts.Result()
	if err := ts.Err(); err != nil {
		sendEvent(ctx, out, Event{Kind: EventError, Err: sanitizeError(err, apiKey)})
		return
	}

	sendEvent(ctx, out, Event{
		Kind:   EventDone,
		Usage:  mapUsage(res.TotalUsage),
		Finish: string(res.FinishReason),
	})
}

func sendEvent(ctx context.Context, out chan<- Event, ev Event) bool {
	select {
	case out <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func splitRequestMessages(msgs []Message) (systemParts []Part, convMsgs []provider.Message, err error) {
	for _, msg := range msgs {
		switch msg.Role {
		case "system":
			for _, p := range msg.Parts {
				if p.Text != "" {
					systemParts = append(systemParts, p)
				}
			}
		case "user", "assistant":
			parts := make([]provider.Part, 0, len(msg.Parts))
			for _, p := range msg.Parts {
				if p.Text == "" {
					continue
				}
				pp := provider.Part{
					Type: provider.PartText,
					Text: p.Text,
				}
				if p.CacheBreak {
					pp.CacheControl = "ephemeral"
				}
				parts = append(parts, pp)
			}
			if len(parts) > 0 {
				convMsgs = append(convMsgs, provider.Message{
					Role:    provider.Role(msg.Role),
					Content: parts,
				})
			}
		default:
			return nil, nil, fmt.Errorf("llm: unsupported message role %q", msg.Role)
		}
	}
	return systemParts, convMsgs, nil
}

func joinSystemParts(parts []Part) string {
	if len(parts) == 0 {
		return ""
	}
	texts := make([]string, len(parts))
	for i, p := range parts {
		texts[i] = p.Text
	}
	return strings.Join(texts, "\n\n")
}

func buildModel(conn *model.Connection, systemParts []Part) (provider.LanguageModel, map[string]any, error) {
	switch conn.Provider {
	case "openai_chat":
		opts := []openai.Option{openai.WithAPIKey(conn.APIKey)}
		if conn.BaseURL != "" {
			opts = append(opts, openai.WithBaseURL(conn.BaseURL))
		}
		return openai.Chat(conn.Model, opts...), map[string]any{"useResponsesAPI": false}, nil

	case "openai_responses":
		opts := []openai.Option{openai.WithAPIKey(conn.APIKey)}
		if conn.BaseURL != "" {
			opts = append(opts, openai.WithBaseURL(conn.BaseURL))
		}
		return openai.Chat(conn.Model, opts...), map[string]any{"useResponsesAPI": true}, nil

	case "anthropic":
		opts := []anthropic.Option{anthropic.WithAPIKey(conn.APIKey)}
		if conn.BaseURL != "" {
			opts = append(opts, anthropic.WithBaseURL(conn.BaseURL))
		}
		if len(systemParts) > 0 {
			sysBlocks := buildAnthropicSystemBlocks(systemParts)
			opts = append(opts, anthropic.WithBodyTransformer(func(body map[string]any) map[string]any {
				body["system"] = sysBlocks
				return body
			}))
		}
		return anthropic.Chat(conn.Model, opts...), nil, nil

	case "gemini":
		opts := []google.Option{google.WithAPIKey(conn.APIKey)}
		if conn.BaseURL != "" {
			opts = append(opts, google.WithBaseURL(conn.BaseURL))
		}
		return google.Chat(conn.Model, opts...), nil, nil

	default:
		return nil, nil, fmt.Errorf("llm: unsupported provider %q", conn.Provider)
	}
}

func buildAnthropicSystemBlocks(parts []Part) []map[string]any {
	blocks := make([]map[string]any, 0, len(parts))
	for _, p := range parts {
		blk := map[string]any{
			"type": "text",
			"text": p.Text,
		}
		if p.CacheBreak {
			blk["cache_control"] = map[string]any{"type": "ephemeral"}
		}
		blocks = append(blocks, blk)
	}
	return blocks
}

func mapParams(params map[string]any) []goai.Option {
	if len(params) == 0 {
		return nil
	}
	var opts []goai.Option
	for k, v := range params {
		switch k {
		case "temperature":
			if f, ok := asFloat(v); ok {
				opts = append(opts, goai.WithTemperature(f))
			}
		case "top_p":
			if f, ok := asFloat(v); ok {
				opts = append(opts, goai.WithTopP(f))
			}
		case "max_output_tokens":
			if n, ok := asInt(v); ok && n > 0 {
				opts = append(opts, goai.WithMaxOutputTokens(n))
			}
		default:
			slog.Debug("ignoring unsupported connection param", "key", k)
		}
	}
	return opts
}

func asFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func asInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		return int(x), true
	case json.Number:
		n, err := x.Int64()
		return int(n), err == nil
	default:
		return 0, false
	}
}

func mapUsage(u provider.Usage) model.TokenUsage {
	return model.TokenUsage{
		Input:      int64(u.InputTokens),
		Output:     int64(u.OutputTokens),
		CacheRead:  int64(u.CacheReadTokens),
		CacheWrite: int64(u.CacheWriteTokens),
		Reasoning:  int64(u.ReasoningTokens),
	}
}

func sanitizeError(err error, apiKey string) error {
	if err == nil || apiKey == "" {
		return err
	}
	msg := err.Error()
	if !strings.Contains(msg, apiKey) {
		return err
	}
	return errors.New(strings.ReplaceAll(msg, apiKey, "[REDACTED]"))
}
