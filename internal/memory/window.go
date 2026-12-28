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
	// StatePatchPruneAnchorID, when > 0, omits state_patch calls and results in pairs for all
	// messages at or before the anchored message on the branch.
	StatePatchPruneAnchorID uint64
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
	return EstimateMessageTokensForPrune(m, opts, false)
}

// EstimateMessageTokensForPrune estimates tokens for m, pruning paired state_patch calls/results
// when pruneStatePatch is true and always compacting unpruned state_patch results.
// Hidden messages count as 0 tokens.
func EstimateMessageTokensForPrune(m model.Message, opts EstimateOptions, pruneStatePatch bool) int {
	if m.IsHidden {
		return 0
	}
	return EstimateTokens(string(m.Content)) + estimateToolEventsTokens(string(m.ToolEvents), opts, pruneStatePatch)
}

// EstimateMessagesTokens sums EstimateMessageTokens across msgs.
func EstimateMessagesTokens(msgs []model.Message) int {
	return EstimateMessagesTokensWithOptions(msgs, EstimateOptions{})
}

// EstimateMessagesTokensWithOptions sums EstimateMessageTokensWithOptions across msgs,
// honoring opts.StatePatchPruneAnchorID when the anchor is present in msgs.
func EstimateMessagesTokensWithOptions(msgs []model.Message, opts EstimateOptions) int {
	return EstimateMessagesTokensForBranch(msgs, 0, opts)
}

// EstimateMessagesTokensForBranch estimates tokens for branch[startIdx:], resolving
// opts.StatePatchPruneAnchorID against the full branch so anchors before startIdx are honored.
func EstimateMessagesTokensForBranch(branch []model.Message, startIdx int, opts EstimateOptions) int {
	if startIdx < 0 {
		startIdx = 0
	}
	if startIdx >= len(branch) {
		return 0
	}
	anchorIdx := PruneAnchorIndex(branch, opts.StatePatchPruneAnchorID)
	total := 0
	for i := startIdx; i < len(branch); i++ {
		prune := anchorIdx >= 0 && i <= anchorIdx
		total += EstimateMessageTokensForPrune(branch[i], opts, prune)
	}
	return total
}

func estimateToolEventsTokens(raw string, opts EstimateOptions, pruneStatePatch bool) int {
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
		filtered := FilterToolStepForReplay(step, pruneStatePatch)
		if filtered == nil {
			continue
		}
		for _, c := range filtered.Calls {
			total += EstimateTokens(c.Name + string(c.Input))
			if opts.IncludeThoughtSignature && c.ThoughtSignature != "" {
				total += EstimateTokens(c.ThoughtSignature)
			}
		}
		for _, r := range filtered.Results {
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
	return selectChunkWithBranch(raw, 0, chunkTokens, opts)
}

func selectChunkWithBranch(branch []model.Message, startIdx, chunkTokens int, opts EstimateOptions) (end int, ok bool) {
	if chunkTokens <= 0 || startIdx < 0 || startIdx >= len(branch) {
		return 0, false
	}
	raw := branch[startIdx:]
	anchorIdx := PruneAnchorIndex(branch, opts.StatePatchPruneAnchorID)
	acc := 0
	for i, m := range raw {
		prune := anchorIdx >= 0 && startIdx+i <= anchorIdx
		acc += EstimateMessageTokensForPrune(m, opts, prune)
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

// EstimateCompactionChunks estimates how many sequential compaction chunks are needed
// to trim excessTokens given per-chunk token budget.
func EstimateCompactionChunks(excessTokens, chunkBudget int) int {
	if excessTokens <= 0 {
		return 0
	}
	if chunkBudget <= 0 {
		return 1
	}
	return (excessTokens + chunkBudget - 1) / chunkBudget
}

// SplitTextForBudget splits s into UTF-8 safe slices each estimating at most budgetTokens tokens
// (when possible), preferring paragraph (\n\n), line (\n), and whitespace boundaries.
func SplitTextForBudget(s string, budgetTokens int) []string {
	if s == "" {
		return nil
	}
	if budgetTokens <= 0 || EstimateTokens(s) <= budgetTokens {
		return []string{s}
	}

	var out []string
	rest := s
	for len(rest) > 0 {
		if EstimateTokens(rest) <= budgetTokens {
			out = append(out, rest)
			break
		}
		// Binary search the longest UTF-8 byte prefix whose EstimateTokens <= budgetTokens.
		runes := []rune(rest)
		lo, hi := 1, len(runes)
		best := 1
		for lo <= hi {
			mid := (lo + hi) / 2
			if EstimateTokens(string(runes[:mid])) <= budgetTokens {
				best = mid
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		}

		// Prefer natural boundaries in the second half of the fitting slice so chunks stay balanced.
		minCut := best / 2
		if minCut < 1 {
			minCut = 1
		}
		cut := best
		prefix := string(runes[:best])
		if idx := lastBoundaryRuneIndex(prefix, "\n\n", minCut); idx > 0 {
			cut = idx
		} else if idx := lastBoundaryRuneIndex(prefix, "\n", minCut); idx > 0 {
			cut = idx
		} else if idx := lastBoundaryRuneIndex(prefix, " ", minCut); idx > 0 {
			cut = idx
		}

		part := string(runes[:cut])
		if part != "" {
			out = append(out, part)
		}
		rest = string(runes[cut:])
		if len(rest) > 0 && (cut == best) {
			// Ensure strict progress even for tiny budgets.
			if len(part) == 0 {
				out = append(out, string(runes[0]))
				rest = string(runes[1:])
			}
		}
	}
	return out
}

func lastBoundaryRuneIndex(s, sep string, minRune int) int {
	byteIdx := len(s)
	for byteIdx > 0 {
		pos := lastIndexString(s[:byteIdx], sep)
		if pos < 0 {
			return -1
		}
		endByte := pos + len(sep)
		rCount := 0
		for range s[:endByte] {
			rCount++
		}
		if rCount >= minRune {
			return rCount
		}
		return -1
	}
	return -1
}

func lastIndexString(s, sep string) int {
	if len(sep) == 0 || len(sep) > len(s) {
		return -1
	}
	for i := len(s) - len(sep); i >= 0; i-- {
		if s[i:i+len(sep)] == sep {
			return i
		}
	}
	return -1
}

// selectChunkForTargetWithBudget chooses a prefix ending on an assistant message while leaving
// at least one complete turn verbatim. When bgBudget > 0, it avoids exceeding bgBudget when
// possible; if even the first compactable turn exceeds bgBudget, it returns that single turn so
// oversized messages inside it can be split and folded sequentially (E.4).
func selectChunkForTargetWithBudget(raw []model.Message, desiredTokens, bgBudget int, opts EstimateOptions) (end int, ok bool) {
	return selectChunkForTargetWithBranch(raw, 0, desiredTokens, bgBudget, opts)
}

func selectChunkForTargetWithBranch(branch []model.Message, startIdx, desiredTokens, bgBudget int, opts EstimateOptions) (end int, ok bool) {
	if desiredTokens <= 0 || startIdx < 0 || startIdx >= len(branch) {
		return 0, false
	}
	raw := branch[startIdx:]
	anchorIdx := PruneAnchorIndex(branch, opts.StatePatchPruneAnchorID)
	effectiveTarget := desiredTokens
	if bgBudget > 0 && effectiveTarget > bgBudget {
		effectiveTarget = bgBudget
	}
	acc := 0
	lastFitEnd := 0
	firstValidEnd := 0
	for i, m := range raw {
		prune := anchorIdx >= 0 && startIdx+i <= anchorIdx
		acc += EstimateMessageTokensForPrune(m, opts, prune)
		if m.Role == "assistant" {
			candidateEnd := i + 1
			if hasCompleteTurn(raw[candidateEnd:]) {
				if firstValidEnd == 0 {
					firstValidEnd = candidateEnd
				}
				if bgBudget > 0 && acc > bgBudget {
					if lastFitEnd > 0 {
						return lastFitEnd, true
					}
					return firstValidEnd, true
				}
				lastFitEnd = candidateEnd
				if acc >= effectiveTarget {
					return candidateEnd, true
				}
			}
		}
	}
	if lastFitEnd > 0 {
		return lastFitEnd, true
	}
	if firstValidEnd > 0 {
		return firstValidEnd, true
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
