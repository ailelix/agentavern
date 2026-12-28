// Package llm adapts AgenTavern model targets and layered requests onto GoAI streaming providers.
package llm

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"time"

	"github.com/zendev-sh/goai"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
	"github.com/zendev-sh/goai/provider/azure"
	"github.com/zendev-sh/goai/provider/bedrock"
	"github.com/zendev-sh/goai/provider/cloudflare"
	"github.com/zendev-sh/goai/provider/cohere"
	"github.com/zendev-sh/goai/provider/compat"
	"github.com/zendev-sh/goai/provider/deepseek"
	"github.com/zendev-sh/goai/provider/google"
	"github.com/zendev-sh/goai/provider/groq"
	"github.com/zendev-sh/goai/provider/minimax"
	"github.com/zendev-sh/goai/provider/mistral"
	"github.com/zendev-sh/goai/provider/openai"
	"github.com/zendev-sh/goai/provider/openrouter"
	"github.com/zendev-sh/goai/provider/perplexity"
	"github.com/zendev-sh/goai/provider/vertex"
	"github.com/zendev-sh/goai/provider/xai"
	oauth2google "golang.org/x/oauth2/google"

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
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Input            json.RawMessage `json:"input"`
	ThoughtSignature string          `json:"thought_signature,omitempty"`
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
	Kind               EventKind
	Step               int
	Text               string
	ReasoningSignature string           // populated when Kind == EventReasoning and provider supplies a signature
	HadToolCalls       bool             // populated when Kind == EventStepEnd
	ToolCall           *ToolCall        // populated when Kind == EventToolCall
	ToolResult         *ToolResult      // populated when Kind == EventToolResult
	Usage              model.TokenUsage // populated when Kind == EventStepEnd or Kind == EventDone
	CostUSD            *float64         // upstream-reported USD cost when available (EventStepEnd or EventDone)
	Finish             string           // populated only when Kind == EventDone
	ResponseMessages   []Message        // populated on EventDone with provider-faithful step messages for replay
	Err                error            // populated only when Kind == EventError
}

// ReasoningPart carries assistant reasoning text and optional provider-native replay metadata
// (e.g. DeepSeek/Qwen reasoning_content, OpenRouter reasoning_details, Anthropic thinking signature).
type ReasoningPart struct {
	Text            string
	ProviderOptions map[string]any
}

// Part is a single content element within a Message. Each Part carries either
// text, reasoning, decoded image bytes, a ToolCall, or a ToolResult.
type Part struct {
	Text            string
	Reasoning       *ReasoningPart
	ImageMIMEType   string // allowed: image/png, image/jpeg, image/webp, image/gif
	ImageData       []byte // raw decoded bytes from a data: URL; never fetched from external URLs
	CacheBreak      bool
	ToolCall        *ToolCall
	ToolResult      *ToolResult
	ProviderOptions map[string]any
}

// SamplingOverrides applies optional per-request sampling parameters over target defaults.
type SamplingOverrides struct {
	Temperature      *float64
	TopP             *float64
	TopK             *int
	MaxTokens        *int
	FrequencyPenalty *float64
	PresencePenalty  *float64
	StopSequences    []string
}

// Message is one turn in a Request. The first message is expected to have Role == "system".
type Message struct {
	Role            string // system | user | assistant | tool
	Parts           []Part
	ProviderOptions map[string]any
}

// Request carries the ordered messages and optional per-request overrides sent to a provider.
type Request struct {
	Messages            []Message
	ResponseSchema      json.RawMessage
	ResponseSchemaName  string
	Sampling            *SamplingOverrides
	PreserveSystemOrder bool // opt-in: keep mid-conversation role:system messages in place for providers that support them
	CustomModel         provider.LanguageModel
	CustomProviderOpts  map[string]any
	CustomSecrets       []string
}

// Tool defines an executable tool passed to Run.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage
	Execute     func(ctx context.Context, input json.RawMessage) (string, error)
}

// Stream constructs a GoAI model from target and starts a single-step streaming generation call without tools.
// The caller controls timeouts and cancellation via ctx (never via goai.WithTimeout).
func Stream(ctx context.Context, target *Target, req Request) (<-chan Event, error) {
	return Run(ctx, target, req, nil, 1, "")
}

// Run constructs a GoAI model from target and executes a streaming generation (and tool loop when tools are supplied).
// The caller controls timeouts and cancellation via ctx (never via goai.WithTimeout).
// The returned channel closes after emitting a terminal EventDone or EventError.
func Run(ctx context.Context, target *Target, req Request, tools []Tool, maxSteps int, toolChoice string) (<-chan Event, error) {
	if target == nil && req.CustomModel == nil {
		return nil, errors.New("llm: target is nil")
	}
	if maxSteps < 1 {
		maxSteps = 1
	}

	preserveMidSystem := req.PreserveSystemOrder && !providerDropsMidSystem(target, req.CustomModel)
	systemParts, convMsgs, err := splitRequestMessagesWithOptions(req.Messages, preserveMidSystem)
	if err != nil {
		return nil, err
	}

	var secrets []string
	if target != nil {
		secrets = append(secrets, target.SecretValues()...)
	}
	if len(req.CustomSecrets) > 0 {
		secrets = append(secrets, req.CustomSecrets...)
	}

	var langModel provider.LanguageModel
	var providerOpts map[string]any
	var enablePromptCaching bool
	if req.CustomModel != nil {
		langModel = req.CustomModel
		providerOpts = req.CustomProviderOpts
	} else {
		langModel, providerOpts, enablePromptCaching, err = buildModel(ctx, target, systemParts)
		if err != nil {
			return nil, SanitizeError(err, secrets...)
		}
	}

	collector := CostCollectorFromContext(ctx)
	if collector == nil {
		collector = newCostCollector()
		ctx = WithCostCollector(ctx, collector)
	}

	if len(req.ResponseSchema) > 0 {
		if !json.Valid(req.ResponseSchema) {
			return nil, errors.New("llm: invalid response schema JSON")
		}
		params := buildDirectGenerateParams(target, req, systemParts, convMsgs, providerOpts, enablePromptCaching, tools, toolChoice)
		sr, err := langModel.DoStream(ctx, params)
		if err != nil {
			return nil, SanitizeError(err, secrets...)
		}
		out := make(chan Event, 64)
		go forwardProviderStream(ctx, sr.Stream, secrets, collector, out)
		return out, nil
	}

	opts := make([]goai.Option, 0, 20)
	if sysText := joinSystemParts(systemParts); sysText != "" {
		opts = append(opts, goai.WithSystem(sysText))
	}
	if len(convMsgs) > 0 {
		opts = append(opts, goai.WithMessages(convMsgs...))
	}
	if len(providerOpts) > 0 {
		opts = append(opts, goai.WithProviderOptions(providerOpts))
	}
	if enablePromptCaching {
		opts = append(opts, goai.WithPromptCaching(true))
	}
	var toolResultsCh chan stepToolResult
	toolLoopActive := len(tools) > 0 && maxSteps > 1 && toolChoice != "none"

	if len(tools) > 0 {
		goaiTools := make([]goai.Tool, len(tools))
		for i, t := range tools {
			execFn := t.Execute
			if maxSteps == 1 {
				// Single-step tool passthrough: never execute tools server-side.
				execFn = nil
			}
			goaiTools[i] = goai.Tool{
				Name:        t.Name,
				Description: t.Description,
				InputSchema: t.Schema,
				Execute:     execFn,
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
	opts = append(opts, targetParams(target)...)
	opts = append(opts, samplingParams(req.Sampling)...)

	ts, err := goai.StreamText(ctx, langModel, opts...)
	if err != nil {
		return nil, SanitizeError(err, secrets...)
	}

	out := make(chan Event, 64)
	go forwardStream(ctx, ts, secrets, toolLoopActive, toolResultsCh, collector, out)
	return out, nil
}

type stepToolResult struct {
	step int
	res  *ToolResult
}

func forwardStream(ctx context.Context, ts *goai.TextStream, secrets []string, toolLoopActive bool, toolResultsCh <-chan stepToolResult, collector *CostCollector, out chan<- Event) {
	defer close(out)

	currentStep := 1
	var stepText strings.Builder
	var stepToolCalls int
	var reportedUsage model.TokenUsage
	splitter := NewThinkSplitter()

	flushStepEnd := func(withTools bool, usage model.TokenUsage) bool {
		if remText, remReason := splitter.Flush(); remText != "" || remReason != "" {
			if remReason != "" {
				if !sendEvent(ctx, out, Event{Kind: EventReasoning, Step: currentStep, Text: remReason}) {
					return false
				}
			}
			if remText != "" {
				stepText.WriteString(remText)
				if !sendEvent(ctx, out, Event{Kind: EventText, Step: currentStep, Text: remText}) {
					return false
				}
			}
		}
		var stepCost *float64
		if collector != nil {
			stepCost = collector.CostAt(currentStep - 1)
		}
		ev := Event{
			Kind:         EventStepEnd,
			Step:         currentStep,
			HadToolCalls: withTools,
			Text:         stepText.String(),
			Usage:        usage,
			CostUSD:      stepCost,
		}
		splitter = NewThinkSplitter()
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
			vis, reas := splitter.Feed(chunk.Text)
			if reas != "" {
				if !sendEvent(ctx, out, Event{Kind: EventReasoning, Step: currentStep, Text: reas}) {
					return
				}
			}
			if vis != "" {
				stepText.WriteString(vis)
				if !sendEvent(ctx, out, Event{Kind: EventText, Step: currentStep, Text: vis}) {
					return
				}
			}
		case provider.ChunkReasoning:
			sig := reasoningSignatureFromMetadata(chunk.Metadata)
			if chunk.Text != "" || sig != "" {
				if !sendEvent(ctx, out, Event{Kind: EventReasoning, Step: currentStep, Text: chunk.Text, ReasoningSignature: sig}) {
					return
				}
			}
		case provider.ChunkToolCall:
			stepToolCalls++
			tc := &ToolCall{
				ID:               chunk.ToolCallID,
				Name:             chunk.ToolName,
				Input:            json.RawMessage(chunk.ToolInput),
				ThoughtSignature: googleThoughtSignatureFromMetadata(chunk.Metadata),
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
				stepUsage := mapUsage(chunk.Usage)
				reportedUsage = addUsage(reportedUsage, stepUsage)
				if !flushStepEnd(hadTools, stepUsage) {
					return
				}
			}
		}
	}

	res := ts.Result()
	if err := ts.Err(); err != nil {
		sendEvent(ctx, out, Event{Kind: EventError, Err: SanitizeError(err, secrets...)})
		return
	}
	if err := ctx.Err(); err != nil {
		sendEvent(ctx, out, Event{Kind: EventError, Err: SanitizeError(err, secrets...)})
		return
	}

	totalUsage := mapUsage(res.TotalUsage)

	// Single-step streams do not emit stepSource=="goai" ChunkStepFinish chunks.
	if stepText.Len() > 0 || splitter.HasBuffered() || stepToolCalls > 0 || currentStep == 1 {
		if !flushStepEnd(stepToolCalls > 0, subtractUsage(totalUsage, reportedUsage)) {
			return
		}
	}

	var doneCost *float64
	if collector != nil {
		doneCost = collector.allStepsCost(currentStep - 1)
	}
	sendEvent(ctx, out, Event{
		Kind:             EventDone,
		Usage:            totalUsage,
		CostUSD:          doneCost,
		Finish:           string(res.FinishReason),
		ResponseMessages: fromProviderMessages(res.ResponseMessages),
	})
}

func fromProviderMessages(msgs []provider.Message) []Message {
	if len(msgs) == 0 {
		return nil
	}
	out := make([]Message, 0, len(msgs))
	for _, m := range msgs {
		parts := make([]Part, 0, len(m.Content))
		for _, p := range m.Content {
			switch p.Type {
			case provider.PartReasoning:
				if p.Text == "" && len(p.ProviderOptions) == 0 {
					continue
				}
				parts = append(parts, Part{
					Reasoning: &ReasoningPart{
						Text:            p.Text,
						ProviderOptions: p.ProviderOptions,
					},
				})
			case provider.PartText:
				if p.Text == "" {
					continue
				}
				parts = append(parts, Part{
					Text:            p.Text,
					ProviderOptions: p.ProviderOptions,
				})
			case provider.PartToolCall:
				parts = append(parts, Part{
					ToolCall: &ToolCall{
						ID:               p.ToolCallID,
						Name:             p.ToolName,
						Input:            append(json.RawMessage(nil), p.ToolInput...),
						ThoughtSignature: googleThoughtSignatureFromMetadata(p.ProviderOptions),
					},
					ProviderOptions: p.ProviderOptions,
				})
			case provider.PartToolResult:
				parts = append(parts, Part{
					ToolResult: &ToolResult{
						CallID: p.ToolCallID,
						Name:   p.ToolName,
						Output: p.ToolOutput,
					},
					ProviderOptions: p.ProviderOptions,
				})
			}
		}
		if len(parts) == 0 && len(m.ProviderOptions) == 0 {
			continue
		}
		out = append(out, Message{
			Role:            string(m.Role),
			Parts:           parts,
			ProviderOptions: m.ProviderOptions,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func reasoningSignatureFromMetadata(meta map[string]any) string {
	if meta == nil {
		return ""
	}
	if sig, ok := meta["signature"].(string); ok && sig != "" {
		return sig
	}
	return googleThoughtSignatureFromMetadata(meta)
}

func googleThoughtSignatureFromMetadata(meta map[string]any) string {
	if meta == nil {
		return ""
	}
	if g, ok := meta["google"].(map[string]any); ok {
		if sig, ok := g["thoughtSignature"].(string); ok && sig != "" {
			return sig
		}
		if sig, ok := g["thought_signature"].(string); ok && sig != "" {
			return sig
		}
	}
	if sig, ok := meta["thoughtSignature"].(string); ok && sig != "" {
		return sig
	}
	if sig, ok := meta["thought_signature"].(string); ok && sig != "" {
		return sig
	}
	return ""
}

func forwardProviderStream(ctx context.Context, stream <-chan provider.StreamChunk, secrets []string, collector *CostCollector, out chan<- Event) {
	defer close(out)

	const currentStep = 1
	var stepText strings.Builder
	var stepToolCalls int
	var totalUsage model.TokenUsage
	var finishReason string
	splitter := NewThinkSplitter()

	for chunk := range stream {
		switch chunk.Type {
		case provider.ChunkText:
			vis, reas := splitter.Feed(chunk.Text)
			if reas != "" {
				if !sendEvent(ctx, out, Event{Kind: EventReasoning, Step: currentStep, Text: reas}) {
					return
				}
			}
			if vis != "" {
				stepText.WriteString(vis)
				if !sendEvent(ctx, out, Event{Kind: EventText, Step: currentStep, Text: vis}) {
					return
				}
			}
		case provider.ChunkReasoning:
			sig := reasoningSignatureFromMetadata(chunk.Metadata)
			if chunk.Text != "" || sig != "" {
				if !sendEvent(ctx, out, Event{Kind: EventReasoning, Step: currentStep, Text: chunk.Text, ReasoningSignature: sig}) {
					return
				}
			}
		case provider.ChunkToolCall:
			stepToolCalls++
			tc := &ToolCall{
				ID:               chunk.ToolCallID,
				Name:             chunk.ToolName,
				Input:            json.RawMessage(chunk.ToolInput),
				ThoughtSignature: googleThoughtSignatureFromMetadata(chunk.Metadata),
			}
			if !sendEvent(ctx, out, Event{Kind: EventToolCall, Step: currentStep, ToolCall: tc}) {
				return
			}
		case provider.ChunkError:
			if chunk.Error != nil {
				sendEvent(ctx, out, Event{Kind: EventError, Err: SanitizeError(chunk.Error, secrets...)})
				return
			}
		case provider.ChunkFinish:
			totalUsage = mapUsage(chunk.Usage)
			finishReason = string(chunk.FinishReason)
		}
	}

	if remText, remReason := splitter.Flush(); remText != "" || remReason != "" {
		if remReason != "" {
			if !sendEvent(ctx, out, Event{Kind: EventReasoning, Step: currentStep, Text: remReason}) {
				return
			}
		}
		if remText != "" {
			stepText.WriteString(remText)
			if !sendEvent(ctx, out, Event{Kind: EventText, Step: currentStep, Text: remText}) {
				return
			}
		}
	}

	if err := ctx.Err(); err != nil {
		sendEvent(ctx, out, Event{Kind: EventError, Err: SanitizeError(err, secrets...)})
		return
	}
	var stepCost *float64
	if collector != nil {
		stepCost = collector.CostAt(0)
	}
	if !sendEvent(ctx, out, Event{
		Kind:         EventStepEnd,
		Step:         currentStep,
		HadToolCalls: stepToolCalls > 0,
		Text:         stepText.String(),
		Usage:        totalUsage,
		CostUSD:      stepCost,
	}) {
		return
	}

	sendEvent(ctx, out, Event{
		Kind:    EventDone,
		Usage:   totalUsage,
		CostUSD: stepCost,
		Finish:  finishReason,
	})
}

func buildDirectGenerateParams(
	target *Target,
	req Request,
	systemParts []Part,
	convMsgs []provider.Message,
	providerOpts map[string]any,
	enablePromptCaching bool,
	tools []Tool,
	toolChoice string,
) provider.GenerateParams {
	params := provider.GenerateParams{
		System:          joinSystemParts(systemParts),
		Messages:        convMsgs,
		ProviderOptions: providerOpts,
		PromptCaching:   enablePromptCaching,
		ResponseFormat: &provider.ResponseFormat{
			Name:   cmp.Or(strings.TrimSpace(req.ResponseSchemaName), "response"),
			Schema: req.ResponseSchema,
		},
	}
	if len(tools) > 0 {
		defs := make([]provider.ToolDefinition, len(tools))
		for i, t := range tools {
			defs[i] = provider.ToolDefinition{
				Name:        t.Name,
				Description: t.Description,
				InputSchema: t.Schema,
			}
		}
		params.Tools = defs
		if toolChoice != "" {
			params.ToolChoice = toolChoice
		}
	}
	if target != nil {
		params.Temperature = target.Temperature
		params.TopP = target.TopP
		if target.MaxOutputTokens != nil && *target.MaxOutputTokens > 0 {
			params.MaxOutputTokens = *target.MaxOutputTokens
		}
	}
	if s := req.Sampling; s != nil {
		if s.Temperature != nil {
			params.Temperature = s.Temperature
		}
		if s.TopP != nil {
			params.TopP = s.TopP
		}
		if s.TopK != nil {
			params.TopK = s.TopK
		}
		if s.MaxTokens != nil && *s.MaxTokens > 0 {
			params.MaxOutputTokens = *s.MaxTokens
		}
		if s.FrequencyPenalty != nil {
			params.FrequencyPenalty = s.FrequencyPenalty
		}
		if s.PresencePenalty != nil {
			params.PresencePenalty = s.PresencePenalty
		}
		if len(s.StopSequences) > 0 {
			params.StopSequences = s.StopSequences
		}
	}
	return params
}

func isAllowedImageMIME(mime string) bool {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

func sendEvent(ctx context.Context, out chan<- Event, ev Event) bool {
	select {
	case out <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func providerDropsMidSystem(target *Target, custom provider.LanguageModel) bool {
	if target != nil {
		switch target.Source {
		case model.SourceCustomAnthropic, model.SourceCustomGemini,
			model.SourceMiniMax, model.SourceBedrock, model.SourceVertex:
			return true
		case model.SourceAzure:
			return strings.Contains(strings.ToLower(target.Model), "claude")
		default:
			return false
		}
	}
	if custom != nil {
		t := reflect.TypeOf(custom)
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		pkg := t.PkgPath()
		return strings.HasSuffix(pkg, "/provider/anthropic") || strings.HasSuffix(pkg, "/provider/google")
	}
	return false
}

func splitRequestMessages(msgs []Message) (systemParts []Part, convMsgs []provider.Message, err error) {
	return splitRequestMessagesWithOptions(msgs, false)
}

func splitRequestMessagesWithOptions(msgs []Message, preserveMidSystem bool) (systemParts []Part, convMsgs []provider.Message, err error) {
	seenNonSystem := false
	for _, msg := range msgs {
		switch msg.Role {
		case "system":
			if preserveMidSystem && seenNonSystem {
				parts := make([]provider.Part, 0, len(msg.Parts))
				for _, p := range msg.Parts {
					if p.Text != "" {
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
						Role:    provider.RoleSystem,
						Content: parts,
					})
				}
				continue
			}
			for _, p := range msg.Parts {
				if p.Text != "" {
					systemParts = append(systemParts, p)
				}
			}
		case "user", "assistant", "tool":
			parts := make([]provider.Part, 0, len(msg.Parts))
			for _, p := range msg.Parts {
				switch {
				case p.Reasoning != nil:
					if p.Reasoning.Text != "" || len(p.Reasoning.ProviderOptions) > 0 {
						pp := provider.Part{
							Type:            provider.PartReasoning,
							Text:            p.Reasoning.Text,
							ProviderOptions: p.Reasoning.ProviderOptions,
						}
						if p.CacheBreak {
							pp.CacheControl = "ephemeral"
						}
						parts = append(parts, pp)
					}
				case p.ToolCall != nil:
					pp := provider.Part{
						Type:            provider.PartToolCall,
						ToolCallID:      p.ToolCall.ID,
						ToolName:        p.ToolCall.Name,
						ToolInput:       p.ToolCall.Input,
						ProviderOptions: p.ProviderOptions,
					}
					if p.ToolCall.ThoughtSignature != "" && pp.ProviderOptions == nil {
						pp.ProviderOptions = map[string]any{
							"google": map[string]any{
								"thoughtSignature": p.ToolCall.ThoughtSignature,
							},
						}
					}
					if p.CacheBreak {
						pp.CacheControl = "ephemeral"
					}
					parts = append(parts, pp)
				case p.ToolResult != nil:
					pp := provider.Part{
						Type:            provider.PartToolResult,
						ToolCallID:      p.ToolResult.CallID,
						ToolName:        p.ToolResult.Name,
						ToolOutput:      p.ToolResult.Output,
						ProviderOptions: p.ProviderOptions,
					}
					if p.CacheBreak {
						pp.CacheControl = "ephemeral"
					}
					parts = append(parts, pp)
				default:
					if p.Text != "" {
						pp := provider.Part{
							Type:            provider.PartText,
							Text:            p.Text,
							ProviderOptions: p.ProviderOptions,
						}
						if p.CacheBreak {
							pp.CacheControl = "ephemeral"
						}
						parts = append(parts, pp)
					}
					if p.ImageMIMEType != "" || len(p.ImageData) > 0 {
						if !isAllowedImageMIME(p.ImageMIMEType) {
							return nil, nil, fmt.Errorf("llm: unsupported image mime type %q", p.ImageMIMEType)
						}
						if len(p.ImageData) == 0 {
							return nil, nil, errors.New("llm: image part has empty data")
						}
						mime := strings.ToLower(strings.TrimSpace(p.ImageMIMEType))
						pp := provider.Part{
							Type:      provider.PartImage,
							MediaType: mime,
							URL:       "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(p.ImageData),
						}
						if p.CacheBreak {
							pp.CacheControl = "ephemeral"
						}
						parts = append(parts, pp)
					}
				}
			}
			if len(parts) > 0 {
				seenNonSystem = true
				convMsgs = append(convMsgs, provider.Message{
					Role:            provider.Role(msg.Role),
					Content:         parts,
					ProviderOptions: msg.ProviderOptions,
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

func buildModel(ctx context.Context, target *Target, systemParts []Part) (provider.LanguageModel, map[string]any, bool, error) {
	switch target.Source {
	case model.SourceCustomOpenAIChat:
		if target.Dialect == "deepseek" {
			// Always set the key, even when empty: an unset token source makes goai fall back
			// to the server's DEEPSEEK_API_KEY and send it to this custom relay.
			opts := []deepseek.Option{deepseek.WithAPIKey(target.Secrets.APIKey)}
			if target.BaseURL != "" {
				opts = append(opts, deepseek.WithBaseURL(target.BaseURL))
			}
			return deepseek.Chat(target.Model, opts...), reasoningEffortProviderOpts(target.ReasoningEffort), false, nil
		}
		if target.Secrets.APIKey == "" {
			return compat.Chat(target.Model, compat.WithBaseURL(target.BaseURL)), withServiceTier(reasoningEffortProviderOpts(target.ReasoningEffort), target.ServiceTier), false, nil
		}
		opts := []openai.Option{openai.WithAPIKey(target.Secrets.APIKey)}
		if target.BaseURL != "" {
			opts = append(opts, openai.WithBaseURL(target.BaseURL))
		}
		providerOpts := map[string]any{"useResponsesAPI": false}
		if target.ReasoningEffort != "" {
			providerOpts["reasoning_effort"] = target.ReasoningEffort
		}
		return openai.Chat(target.Model, opts...), withServiceTier(providerOpts, target.ServiceTier), false, nil

	case model.SourceCustomOpenAIResponses:
		opts := []openai.Option{openai.WithAPIKey(target.Secrets.APIKey)}
		if target.BaseURL != "" {
			opts = append(opts, openai.WithBaseURL(target.BaseURL))
		}
		providerOpts := map[string]any{"useResponsesAPI": true}
		if target.ReasoningEffort != "" {
			providerOpts["reasoning_effort"] = target.ReasoningEffort
		}
		return openai.Chat(target.Model, opts...), withServiceTier(providerOpts, target.ServiceTier), false, nil

	case model.SourceCustomAnthropic:
		opts := []anthropic.Option{anthropic.WithAPIKey(target.Secrets.APIKey)}
		if target.BaseURL != "" {
			opts = append(opts, anthropic.WithBaseURL(target.BaseURL))
		}
		if len(systemParts) > 0 {
			sysBlocks := buildAnthropicSystemBlocks(systemParts)
			opts = append(opts, anthropic.WithBodyTransformer(func(body map[string]any) map[string]any {
				body["system"] = sysBlocks
				return body
			}))
		}
		return anthropic.Chat(target.Model, opts...), anthropicThinkingProviderOpts(target.ReasoningEffort), false, nil

	case model.SourceCustomGemini:
		opts := []google.Option{
			google.WithAPIKey(target.Secrets.APIKey),
			google.WithHTTPClient(newGeminiHTTPClient()),
		}
		if target.BaseURL != "" {
			opts = append(opts, google.WithBaseURL(target.BaseURL))
		}
		if target.ReasoningEffort != "" {
			slog.Debug("gemini reasoning_effort is not supported yet; ignoring", "effort", target.ReasoningEffort)
		}
		return google.Chat(target.Model, opts...), nil, false, nil

	case model.SourceBedrock:
		region := cmp.Or(strings.TrimSpace(target.Config.Region), "us-east-1")
		opts := []bedrock.Option{bedrock.WithRegion(region)}
		if model.NormalizeBedrockAuthMode(target.Config.AuthMode) == "bearer" {
			opts = append(opts, bedrock.WithBearerToken(target.Secrets.BearerToken))
		} else {
			opts = append(opts, bedrock.WithAccessKey(target.Config.AccessKeyID), bedrock.WithSecretKey(target.Secrets.SecretAccessKey))
			if target.Secrets.SessionToken != "" {
				opts = append(opts, bedrock.WithSessionToken(target.Secrets.SessionToken))
			}
		}
		if target.BaseURL != "" {
			opts = append(opts, bedrock.WithBaseURL(target.BaseURL))
		}
		if target.ReasoningEffort != "" {
			rc := bedrock.ReasoningConfig{Type: bedrock.ReasoningEnabled}
			// goai turns MaxReasoningEffort into output_config.effort for Claude, which older
			// Claude models reject, so Claude only gets a thinking budget (as custom_anthropic does).
			// The "anthropic" substring check mirrors goai's own model detection.
			if strings.Contains(target.Model, "anthropic") {
				rc.BudgetTokens = anthropicThinkingBudget(target.ReasoningEffort)
			} else {
				rc.MaxReasoningEffort = bedrock.ReasoningEffort(target.ReasoningEffort)
			}
			opts = append(opts, bedrock.WithReasoningConfig(rc))
		}
		return bedrock.Chat(target.Model, opts...), nil, true, nil

	case model.SourceAzure:
		opts := []azure.Option{
			azure.WithEndpoint(target.BaseURL),
			azure.WithAPIKey(target.Secrets.APIKey),
		}
		if target.Config.DeploymentURLs {
			opts = append(opts, azure.WithDeploymentBasedURLs(true))
			if v := strings.TrimSpace(target.Config.APIVersion); v != "" {
				opts = append(opts, azure.WithAPIVersion(v))
			}
		}
		if strings.Contains(strings.ToLower(target.Model), "claude") {
			return azure.Chat(target.Model, opts...), anthropicThinkingProviderOpts(target.ReasoningEffort), true, nil
		}
		return azure.Chat(target.Model, opts...), reasoningEffortProviderOpts(target.ReasoningEffort), false, nil

	case model.SourceVertex:
		return buildVertexModel(ctx, target)

	case model.SourceMistral:
		return buildKeyedChat(target, mistral.WithAPIKey, mistral.WithBaseURL, mistral.Chat), reasoningEffortProviderOpts(target.ReasoningEffort), false, nil

	case model.SourceXAI:
		return buildKeyedChat(target, xai.WithAPIKey, xai.WithBaseURL, xai.Chat), reasoningEffortProviderOpts(target.ReasoningEffort), false, nil

	case model.SourceDeepSeek:
		return buildKeyedChat(target, deepseek.WithAPIKey, deepseek.WithBaseURL, deepseek.Chat), reasoningEffortProviderOpts(target.ReasoningEffort), false, nil

	case model.SourceGroq:
		return buildKeyedChat(target, groq.WithAPIKey, groq.WithBaseURL, groq.Chat), reasoningEffortProviderOpts(target.ReasoningEffort), false, nil

	case model.SourceOpenRouter:
		opts := []openrouter.Option{
			openrouter.WithAPIKey(target.Secrets.APIKey),
			openrouter.WithHTTPClient(newOpenRouterHTTPClient()),
		}
		if target.BaseURL != "" {
			opts = append(opts, openrouter.WithBaseURL(target.BaseURL))
		}
		return openrouter.Chat(target.Model, opts...), withServiceTier(reasoningEffortProviderOpts(target.ReasoningEffort), target.ServiceTier), false, nil

	case model.SourcePerplexity:
		return buildKeyedChat(target, perplexity.WithAPIKey, perplexity.WithBaseURL, perplexity.Chat), nil, false, nil

	case model.SourceCohere:
		return buildKeyedChat(target, cohere.WithAPIKey, cohere.WithBaseURL, cohere.Chat), nil, false, nil

	case model.SourceMiniMax:
		opts := []minimax.Option{minimax.WithAPIKey(target.Secrets.APIKey)}
		if target.BaseURL != "" {
			opts = append(opts, minimax.WithBaseURL(target.BaseURL))
		} else if model.NormalizeMiniMaxStation(target.Config.Station) == "cn" {
			opts = append(opts, minimax.WithBaseURL("https://api.minimaxi.com/anthropic"))
		}
		return minimax.Chat(target.Model, opts...), anthropicThinkingProviderOpts(target.ReasoningEffort), true, nil

	case model.SourceCloudflare:
		opts := []cloudflare.Option{cloudflare.WithAPIKey(target.Secrets.APIKey)}
		if acctID := strings.TrimSpace(target.Config.AccountID); acctID != "" {
			opts = append(opts, cloudflare.WithAccountID(acctID))
		}
		if target.BaseURL != "" {
			opts = append(opts, cloudflare.WithBaseURL(target.BaseURL))
		}
		return cloudflare.Chat(target.Model, opts...), reasoningEffortProviderOpts(target.ReasoningEffort), false, nil

	default:
		return nil, nil, false, fmt.Errorf("llm: unsupported provider %q", target.Source)
	}
}

func buildKeyedChat[Opt any](
	target *Target,
	withKey func(string) Opt,
	withBase func(string) Opt,
	chat func(string, ...Opt) provider.LanguageModel,
) provider.LanguageModel {
	opts := []Opt{withKey(target.Secrets.APIKey)}
	if target.BaseURL != "" {
		opts = append(opts, withBase(target.BaseURL))
	}
	return chat(target.Model, opts...)
}

func buildVertexModel(ctx context.Context, target *Target) (provider.LanguageModel, map[string]any, bool, error) {
	// goai's Claude-on-Vertex path builds its hostname from location without checking it.
	project := strings.TrimSpace(target.Config.Project)
	location := cmp.Or(strings.TrimSpace(target.Config.Location), "us-central1")
	if !model.ValidGCPIdentifier(project) || !model.ValidGCPIdentifier(location) {
		return nil, nil, false, fmt.Errorf("llm: invalid vertex project %q or location %q", project, location)
	}

	var ts provider.TokenSource
	if model.NormalizeVertexAuthMode(target.Config.AuthMode) == "adc" {
		var err error
		ts, err = vertex.ADCTokenSource(ctx)
		if err != nil {
			return nil, nil, false, fmt.Errorf("llm: vertex ADC token source: %w", err)
		}
	} else {
		saJSON := strings.TrimSpace(target.Secrets.ServiceAccountJSON)
		if saJSON == "" {
			return nil, nil, false, errors.New("llm: vertex service_account_json is required")
		}
		creds, err := oauth2google.CredentialsFromJSONWithType(
			ctx,
			[]byte(saJSON),
			oauth2google.ServiceAccount,
			"https://www.googleapis.com/auth/cloud-platform",
		)
		if err != nil {
			return nil, nil, false, fmt.Errorf("llm: parse vertex service account JSON: %w", err)
		}
		ts = provider.CachedTokenSource(func(_ context.Context) (*provider.Token, error) {
			tok, err := creds.TokenSource.Token()
			if err != nil {
				return nil, err
			}
			var expiresAt time.Time
			if !tok.Expiry.IsZero() {
				expiresAt = tok.Expiry.Add(-30 * time.Second)
			}
			return &provider.Token{
				Value:     tok.AccessToken,
				ExpiresAt: expiresAt,
			}, nil
		})
	}

	baseOpts := []vertex.Option{
		vertex.WithTokenSource(ts),
		vertex.WithProject(project),
		vertex.WithLocation(location),
	}

	lowerModel := strings.ToLower(strings.TrimSpace(target.Model))
	switch {
	case strings.Contains(lowerModel, "claude"):
		if target.BaseURL != "" {
			baseOpts = append(baseOpts, vertex.WithBaseURL(target.BaseURL))
		}
		return vertex.AnthropicChat(target.Model, baseOpts...), anthropicThinkingProviderOpts(target.ReasoningEffort), true, nil

	case strings.HasPrefix(lowerModel, "gemini") || strings.HasPrefix(lowerModel, "google/gemini"):
		baseOpts = append(baseOpts, vertex.WithNativeGemini(), vertex.WithHTTPClient(newGeminiHTTPClient()))
		if target.BaseURL != "" {
			baseOpts = append(baseOpts, vertex.WithNativeChatBaseURL(target.BaseURL))
		}
		return vertex.Chat(target.Model, baseOpts...), nil, false, nil

	default:
		if target.BaseURL != "" {
			baseOpts = append(baseOpts, vertex.WithBaseURL(target.BaseURL))
		}
		return vertex.Chat(target.Model, baseOpts...), reasoningEffortProviderOpts(target.ReasoningEffort), false, nil
	}
}

func reasoningEffortProviderOpts(effort string) map[string]any {
	if effort == "" {
		return nil
	}
	return map[string]any{"reasoning_effort": effort}
}

func withServiceTier(opts map[string]any, tier string) map[string]any {
	tier = strings.TrimSpace(tier)
	if tier == "" {
		return opts
	}
	if opts == nil {
		opts = map[string]any{}
	}
	opts["serviceTier"] = tier
	return opts
}

func anthropicThinkingProviderOpts(effort string) map[string]any {
	if effort == "" {
		return nil
	}
	return map[string]any{
		"thinking": map[string]any{
			"type":         "enabled",
			"budgetTokens": anthropicThinkingBudget(effort),
		},
	}
}

func anthropicThinkingBudget(effort string) int {
	switch effort {
	case "low":
		return 2048
	case "medium":
		return 8192
	case "high":
		return 16384
	default:
		return 16384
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

func targetParams(target *Target) []goai.Option {
	if target == nil {
		return nil
	}
	var opts []goai.Option
	if target.Temperature != nil {
		opts = append(opts, goai.WithTemperature(*target.Temperature))
	}
	if target.TopP != nil {
		opts = append(opts, goai.WithTopP(*target.TopP))
	}
	if target.MaxOutputTokens != nil && *target.MaxOutputTokens > 0 {
		opts = append(opts, goai.WithMaxOutputTokens(*target.MaxOutputTokens))
	}
	return opts
}

func samplingParams(s *SamplingOverrides) []goai.Option {
	if s == nil {
		return nil
	}
	var opts []goai.Option
	if s.Temperature != nil {
		opts = append(opts, goai.WithTemperature(*s.Temperature))
	}
	if s.TopP != nil {
		opts = append(opts, goai.WithTopP(*s.TopP))
	}
	if s.TopK != nil {
		opts = append(opts, goai.WithTopK(*s.TopK))
	}
	if s.MaxTokens != nil && *s.MaxTokens > 0 {
		opts = append(opts, goai.WithMaxOutputTokens(*s.MaxTokens))
	}
	if s.FrequencyPenalty != nil {
		opts = append(opts, goai.WithFrequencyPenalty(*s.FrequencyPenalty))
	}
	if s.PresencePenalty != nil {
		opts = append(opts, goai.WithPresencePenalty(*s.PresencePenalty))
	}
	if len(s.StopSequences) > 0 {
		opts = append(opts, goai.WithStopSequences(s.StopSequences...))
	}
	return opts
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

func addUsage(a, b model.TokenUsage) model.TokenUsage {
	return model.TokenUsage{
		Input:      a.Input + b.Input,
		Output:     a.Output + b.Output,
		CacheRead:  a.CacheRead + b.CacheRead,
		CacheWrite: a.CacheWrite + b.CacheWrite,
		Reasoning:  a.Reasoning + b.Reasoning,
	}
}

func subtractUsage(total, sub model.TokenUsage) model.TokenUsage {
	return model.TokenUsage{
		Input:      max(0, total.Input-sub.Input),
		Output:     max(0, total.Output-sub.Output),
		CacheRead:  max(0, total.CacheRead-sub.CacheRead),
		CacheWrite: max(0, total.CacheWrite-sub.CacheWrite),
		Reasoning:  max(0, total.Reasoning-sub.Reasoning),
	}
}
