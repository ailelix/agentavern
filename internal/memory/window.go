// Package memory implements token estimation, raw-window segmentation,
// structured memory formatting, and background compaction / incremental updates.
package memory

import (
	"unicode"

	"github.com/ailelix/AgenTavern/internal/model"
)

const (
	DefaultMemoryUpdateMode = "compaction"
	// DefaultMaxContextTokens is the context window assumed when neither the user nor the
	// models.dev catalog knows the chat model's.
	DefaultMaxContextTokens = 120000
)

// EstimateTokens estimates token count without a tokenizer:
// CJK runes count as 1 token each; all other runes count as 1 token per 4 runes (rounded up).
func EstimateTokens(s string) int {
	cjk := 0
	other := 0
	for _, r := range s {
		if isCJK(r) {
			cjk++
		} else {
			other++
		}
	}
	return cjk + (other+3)/4
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r) ||
		(r >= 0x3000 && r <= 0x303F) ||
		(r >= 0xFF00 && r <= 0xFFEF)
}

// EstimateMessageTokens estimates tokens for a message's content and retained tool events.
func EstimateMessageTokens(m model.Message) int {
	return EstimateTokens(string(m.Content)) + EstimateTokens(string(m.ToolEvents))
}

// EstimateMessagesTokens sums EstimateMessageTokens across msgs.
func EstimateMessagesTokens(msgs []model.Message) int {
	total := 0
	for _, m := range msgs {
		total += EstimateMessageTokens(m)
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
	if chunkTokens <= 0 || len(raw) == 0 {
		return 0, false
	}
	acc := 0
	for i, m := range raw {
		acc += EstimateMessageTokens(m)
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
