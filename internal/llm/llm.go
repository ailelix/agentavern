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
	"github.com/zendev-sh/goai/provider/deepseek"
	"github.com/zendev-sh/goai/provider/google"
	"github.com/zendev-sh/goai/provider/openai"

	"github.com/ailelix/AgenTavern/internal/model"
)

// EventKind identifies a streaming event emitted by Stream or Run.
type EventKind string

const (
	EventText       EventKind = "text"
	EventReasoning  EventKind = "reasoning"
	EventToolCall   EventKind = "tool_call"
	EventToolResult EventKind = "tool_result"
	EventStepEnd    EventKind = "step_end"
	EventDone       EventKind = "done"
	EventError      EventKind = "error"
)

// ToolCall describes a model-requested tool invocation.
type ToolCall struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// ToolResult describes the outcome of executing a tool call.
type ToolResult struct {
	CallID  string `json:"call_id"`
	Name    string `json:"name"`
	Output  string `json:"output"`
	IsError bool   `json:"is_error,omitempty"`
}

// ToolStep records one batch of tool calls and their results for persistence and replay.
type ToolStep struct {
	Calls   []ToolCall   `json:"calls"`
	Results []ToolResult `json:"results"`
}

// ToolEvents is the JSON-persisted structure stored on assistant Message.ToolEvents.
type ToolEvents struct {
	Steps []ToolStep `json:"steps"`
}

// Event represents one chunk, tool event, step boundary, or terminal status from a streaming LLM call.
type Event struct {
	Kind         EventKind
	Step         int
	Text         string
	HadToolCalls bool             // populated when Kind == EventStepEnd
	ToolCall     *ToolCall        // populated when Kind == EventToolCall
	ToolResult   *ToolResult      // populated when Kind == EventToolResult
	Usage        model.TokenUsage // populated only when Kind == EventDone
	Finish       string           // populated only when Kind == EventDone
	Err          error            // populated only when Kind == EventError
}

// Part is a single content element within a Message. Each Part carries either
// text, a ToolCall, or a ToolResult.
type Part struct {
	Text       string
	CacheBreak bool
	ToolCall   *ToolCall
	ToolResult *ToolResult
}

// Message is one turn in a Request. The first message is expected to have Role == "system".
type Message struct {
	Role  string // system | user | assistant | tool
	Parts []Part
}

// Request carries the ordered messages sent to a provider.
type Request struct {
	Messages []Message
}

// Tool defines an executable tool passed to Run.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage
	Execute     func(ctx context.Context, input json.RawMessage) (string, error)
}

// Stream constructs a GoAI model from conn and starts a single-step streaming generation call without tools.
// The caller controls timeouts and cancellation via ctx (never via goai.WithTimeout).
func Stream(ctx context.Context, conn *model.Connection, req Request) (<-chan Event, error) {
	return Run(ctx, conn, req, nil, 1, "")
}

// Run constructs a GoAI model from conn and executes a streaming generation (and tool loop when tools are supplied).
// The caller controls timeouts and cancellation via ctx (never via goai.WithTimeout).
// The returned channel closes after emitting a terminal EventDone or EventError.
func Run(ctx context.Context, conn *model.Connection, req Request, tools []Tool, maxSteps int, toolChoice string) (<-chan Event, error) {
	if conn == nil {
		return nil, errors.New("llm: connection is nil")
	}
	if maxSteps < 1 {
		maxSteps = 1
	}

	systemParts, convMsgs, err := splitRequestMessages(req.Messages)
	if err != nil {
		return nil, err
	}

	langModel, providerOpts, err := buildModel(conn, systemParts)
	if err != nil {
		return nil, err
	}

	opts := make([]goai.Option, 0, 12)
	if sysText := joinSystemParts(systemParts); sysText != "" {
		opts = append(opts, goai.WithSystem(sysText))
	}
	if len(convMsgs) > 0 {
		opts = append(opts, goai.WithMessages(convMsgs...))
	}
	if len(providerOpts) > 0 {
		opts = append(opts, goai.WithProviderOptions(providerOpts))
	}
	var toolResultsCh chan stepToolResult
	toolLoopActive := len(tools) > 0 && maxSteps > 1 && toolChoice != "none"

	if len(tools) > 0 {
		goaiTools := make([]goai.Tool, len(tools))
		for i, t := range tools {
			goaiTools[i] = goai.Tool{
				Name:        t.Name,
				Description: t.Description,
				InputSchema: t.Schema,
				Execute:     t.Execute,
			}
		}
		opts = append(opts, goai.WithTools(goaiTools...), goai.WithMaxSteps(maxSteps))
		if toolChoice != "" {
			opts = append(opts, goai.WithToolChoice(toolChoice))
		}
		if toolLoopActive {
			toolResultsCh = make(chan stepToolResult, 64)
			opts = append(opts, goai.WithOnToolCall(func(info goai.ToolCallInfo) {
				outStr := info.Output
				isErr := info.Error != nil
				if isErr && outStr == "" {
					outStr = "error: " + info.Error.Error()
				}
				select {
				case toolResultsCh <- stepToolResult{
					step: info.Step,
					res: &ToolResult{
						CallID:  info.ToolCallID,
						Name:    info.ToolName,
						Output:  outStr,
						IsError: isErr,
					},
				}:
				case <-ctx.Done():
				}
			}))
		}
	}
	opts = append(opts, mapParams(conn.Params)...)

	ts, err := goai.StreamText(ctx, langModel, opts...)
	if err != nil {
		return nil, sanitizeError(err, conn.APIKey)
	}

	out := make(chan Event, 64)
	go forwardStream(ctx, ts, conn.APIKey, toolLoopActive, toolResultsCh, out)
	return out, nil
}

type stepToolResult struct {
	step int
	res  *ToolResult
}

func forwardStream(ctx context.Context, ts *goai.TextStream, apiKey string, toolLoopActive bool, toolResultsCh <-chan stepToolResult, out chan<- Event) {
	defer close(out)

	currentStep := 1
	var stepText strings.Builder
	var stepToolCalls int

	flushStepEnd := func(withTools bool) bool {
		ev := Event{
			Kind:         EventStepEnd,
			Step:         currentStep,
			HadToolCalls: withTools,
			Text:         stepText.String(),
		}
		stepText.Reset()
		stepToolCalls = 0
		currentStep++
		return sendEvent(ctx, out, ev)
	}

	drainToolResults := func(step, count int) bool {
		for i := 0; i < count; i++ {
			select {
			case tr := <-toolResultsCh:
				if !sendEvent(ctx, out, Event{Kind: EventToolResult, Step: step, ToolResult: tr.res}) {
					return false
				}
			case <-ctx.Done():
				return false
			}
		}
		return true
	}

	for chunk := range ts.Stream() {
		switch chunk.Type {
		case provider.ChunkText:
			stepText.WriteString(chunk.Text)
			if !sendEvent(ctx, out, Event{Kind: EventText, Step: currentStep, Text: chunk.Text}) {
				return
			}
		case provider.ChunkReasoning:
			if !sendEvent(ctx, out, Event{Kind: EventReasoning, Step: currentStep, Text: chunk.Text}) {
				return
			}
		case provider.ChunkToolCall:
			stepToolCalls++
			tc := &ToolCall{
				ID:    chunk.ToolCallID,
				Name:  chunk.ToolName,
				Input: json.RawMessage(chunk.ToolInput),
			}
			if !sendEvent(ctx, out, Event{Kind: EventToolCall, Step: currentStep, ToolCall: tc}) {
				return
			}
		case provider.ChunkStepFinish:
			stepSource, _ := chunk.Metadata["stepSource"].(string)
			if stepSource == "goai" {
				hadTools := stepToolCalls > 0
				if hadTools && toolLoopActive {
					if !drainToolResults(currentStep, stepToolCalls) {
						return
					}
				}
				if !flushStepEnd(hadTools) {
					return
				}
			}
		}
	}

	res := ts.Result()
	if err := ts.Err(); err != nil {
		sendEvent(ctx, out, Event{Kind: EventError, Err: sanitizeError(err, apiKey)})
		return
	}

	// Single-step streams do not emit stepSource=="goai" ChunkStepFinish chunks.
	if stepText.Len() > 0 || stepToolCalls > 0 || currentStep == 1 {
		if !flushStepEnd(stepToolCalls > 0) {
			return
		}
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
		case "user", "assistant", "tool":
			parts := make([]provider.Part, 0, len(msg.Parts))
			for _, p := range msg.Parts {
				switch {
				case p.ToolCall != nil:
					pp := provider.Part{
						Type:       provider.PartToolCall,
						ToolCallID: p.ToolCall.ID,
						ToolName:   p.ToolCall.Name,
						ToolInput:  p.ToolCall.Input,
					}
					if p.CacheBreak {
						pp.CacheControl = "ephemeral"
					}
					parts = append(parts, pp)
				case p.ToolResult != nil:
					pp := provider.Part{
						Type:       provider.PartToolResult,
						ToolCallID: p.ToolResult.CallID,
						ToolName:   p.ToolResult.Name,
						ToolOutput: p.ToolResult.Output,
					}
					if p.CacheBreak {
						pp.CacheControl = "ephemeral"
					}
					parts = append(parts, pp)
				case p.Text != "":
					pp := provider.Part{
						Type: provider.PartText,
						Text: p.Text,
					}
					if p.CacheBreak {
						pp.CacheControl = "ephemeral"
					}
					parts = append(parts, pp)
				}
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
		if dialect, _ := conn.Params["dialect"].(string); dialect == "deepseek" {
			opts := []deepseek.Option{deepseek.WithAPIKey(conn.APIKey)}
			if conn.BaseURL != "" {
				opts = append(opts, deepseek.WithBaseURL(conn.BaseURL))
			}
			return deepseek.Chat(conn.Model, opts...), nil, nil
		}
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
		case "dialect":
			// Handled in buildModel.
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
