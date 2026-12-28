// Package memory implements token estimation, raw-window segmentation,
// structured memory formatting, and background compaction / incremental updates.
package memory

import (
	"encoding/json"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/tokens"
)

const (
	DefaultMemoryUpdateMode = "compaction"
	// DefaultMaxContextTokens is the context window assumed when neither the user nor the
	// models.dev catalog knows the chat model's.
	DefaultMaxContextTokens = 120000
)

// EstimateOptions controls which persisted metadata is included when estimating message tokens.
type EstimateOptions struct {
	// IncludeThoughtSignature should be true only for providers that actually send persisted
	// thought_signature fields on tool calls (native Google/Gemini paths).
	IncludeThoughtSignature bool
}

// EstimateTokens estimates token count without a tokenizer:
// CJK runes count as 1 token each; all other runes count as 1 token per 4 runes (rounded up).
func EstimateTokens(s string) int {
	return tokens.Estimate(s)
}

// EstimateMessageTokens estimates tokens for a message's content and the tool event payloads
// that are actually replayed to non-Google providers (excluding thought_signature).
// Hidden messages are excluded from the LLM context and count as 0 tokens.
func EstimateMessageTokens(m model.Message) int {
	return EstimateMessageTokensWithOptions(m, EstimateOptions{})
}

// EstimateMessageTokensWithOptions estimates tokens for a message's content and replayed tool events
// according to opts. Hidden messages count as 0 tokens.
func EstimateMessageTokensWithOptions(m model.Message, opts EstimateOptions) int {
	if m.IsHidden {
		return 0
	}
	return EstimateTokens(string(m.Content)) + estimateToolEventsTokens(string(m.ToolEvents), opts)
}

// EstimateMessagesTokens sums EstimateMessageTokens across msgs.
func EstimateMessagesTokens(msgs []model.Message) int {
	return EstimateMessagesTokensWithOptions(msgs, EstimateOptions{})
}

// EstimateMessagesTokensWithOptions sums EstimateMessageTokensWithOptions across msgs.
func EstimateMessagesTokensWithOptions(msgs []model.Message, opts EstimateOptions) int {
	total := 0
	for _, m := range msgs {
		total += EstimateMessageTokensWithOptions(m, opts)
	}
	return total
}

func estimateToolEventsTokens(raw string, opts EstimateOptions) int {
	if raw == "" {
		return 0
	}
	var te llm.ToolEvents
	if err := json.Unmarshal([]byte(raw), &te); err != nil {
		// prompt.buildHistory skips invalid ToolEvents JSON with a warning, so it is not sent.
		return 0
	}
	total := 0
	for _, step := range te.Steps {
		for _, c := range step.Calls {
			total += EstimateTokens(c.Name + string(c.Input))
			if opts.IncludeThoughtSignature && c.ThoughtSignature != "" {
				total += EstimateTokens(c.ThoughtSignature)
			}
		}
		for _, r := range step.Results {
			total += EstimateTokens(r.Output)
		}
	}
	return total
}

// RawWindow returns the subset of branch appearing strictly after activeMemory.AnchorMessageID.
// If activeMemory is nil or AnchorMessageID is 0, the entire branch is returned.
func RawWindow(branch []model.Message, activeMemory *model.MemoryVersion) []model.Message {
	if activeMemory == nil || activeMemory.AnchorMessageID == 0 {
		return branch
	}
	for i, m := range branch {
		if m.ID == activeMemory.AnchorMessageID {
			if i+1 >= len(branch) {
				return nil
			}
			return branch[i+1:]
		}
	}
	return branch
}

// SelectChunk chooses a prefix slice raw[:end] of at least chunkTokens tokens,
// ending strictly on an assistant message while leaving at least one complete turn in raw[end:].
func SelectChunk(raw []model.Message, chunkTokens int) (end int, ok bool) {
	return SelectChunkWithOptions(raw, chunkTokens, EstimateOptions{})
}

// SelectChunkWithOptions is SelectChunk using opts for message token estimation.
func SelectChunkWithOptions(raw []model.Message, chunkTokens int, opts EstimateOptions) (end int, ok bool) {
	if chunkTokens <= 0 || len(raw) == 0 {
		return 0, false
	}
	acc := 0
	for i, m := range raw {
		acc += EstimateMessageTokensWithOptions(m, opts)
		if acc >= chunkTokens && m.Role == "assistant" {
			candidateEnd := i + 1
			if hasCompleteTurn(raw[candidateEnd:]) {
				return candidateEnd, true
			}
			return 0, false
		}
	}
	return 0, false
}

// selectChunkForTarget chooses a prefix ending on an assistant message that reaches desiredTokens
// while leaving at least one complete turn verbatim. If the entire compactable prefix is smaller
// than desiredTokens (e.g. when fixed tokens exceed the keep line), it returns the largest valid
// prefix so compaction reduces history down to the last complete turn and terminates.
func selectChunkForTarget(raw []model.Message, desiredTokens int, opts EstimateOptions) (end int, ok bool) {
	if desiredTokens <= 0 || len(raw) == 0 {
		return 0, false
	}
	acc := 0
	lastValidEnd := 0
	for i, m := range raw {
		acc += EstimateMessageTokensWithOptions(m, opts)
		if m.Role == "assistant" {
			candidateEnd := i + 1
			if hasCompleteTurn(raw[candidateEnd:]) {
				lastValidEnd = candidateEnd
				if acc >= desiredTokens {
					return candidateEnd, true
				}
			}
		}
	}
	if lastValidEnd > 0 {
		return lastValidEnd, true
	}
	return 0, false
}

func hasCompleteTurn(msgs []model.Message) bool {
	sawUser := false
	for _, m := range msgs {
		switch m.Role {
		case "user":
			sawUser = true
		case "assistant":
			if sawUser {
				return true
			}
		}
	}
	return false
}
