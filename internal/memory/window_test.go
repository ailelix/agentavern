package memory

import (
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
)

func TestEstimateTokensMixedCJKAndASCII(t *testing.T) {
	if got := EstimateTokens(""); got != 0 {
		t.Fatalf("empty = %d, want 0", got)
	}
	if got := EstimateTokens("abcd"); got != 1 {
		t.Fatalf("4 ASCII = %d, want 1", got)
	}
	if got := EstimateTokens("abcde"); got != 2 {
		t.Fatalf("5 ASCII = %d, want 2", got)
	}
	// 2 CJK (2) + 5 ASCII (ceil(5/4)=2) = 4
	if got := EstimateTokens("你好world"); got != 4 {
		t.Fatalf("mixed = %d, want 4", got)
	}
}

func TestSelectChunkAndRawWindow(t *testing.T) {
	msgs := []model.Message{
		{ID: 1, Role: "assistant", Content: "开场白"},
		{ID: 2, Role: "user", Content: model.LongText(strings.Repeat("字", 20))},
		{ID: 3, Role: "assistant", Content: model.LongText(strings.Repeat("字", 20))},
		{ID: 4, Role: "user", Content: model.LongText(strings.Repeat("字", 30))},
		{ID: 5, Role: "assistant", Content: model.LongText(strings.Repeat("字", 10))},
		{ID: 6, Role: "user", Content: "最后问题"},
		{ID: 7, Role: "assistant", Content: "最后回复"},
	}

	// Threshold 25 triggers during user ID=4 (role=user -> wait for assistant ID=5).
	end, ok := SelectChunk(msgs, 25)
	if !ok {
		t.Fatalf("expected chunk selection to succeed")
	}
	// Prefix acc: 3 + 20 + 20 = 43 at ID=3 (role=assistant), leaving turns (4,5) and (6,7).
	if end != 3 || msgs[end-1].Role != "assistant" || msgs[end-1].ID != 3 {
		t.Fatalf("unexpected cut end=%d (last=%+v)", end, msgs[end-1])
	}

	// Threshold 60 passes user ID=4 (total 73) -> must wait until assistant ID=5, leaving (6,7).
	end2, ok := SelectChunk(msgs, 60)
	if !ok || end2 != 5 || msgs[end2-1].ID != 5 {
		t.Fatalf("expected cut at assistant ID=5 (end=5), got end=%d ok=%v", end2, ok)
	}

	// Threshold too large leaves insufficient complete turn -> false.
	if end3, ok := SelectChunk(msgs, 85); ok || end3 != 0 {
		t.Fatalf("expected no compaction when remaining lacks full turn, got end=%d ok=%v", end3, ok)
	}

	// RawWindow excludes anchor message and earlier.
	win := RawWindow(msgs, &model.MemoryVersion{AnchorMessageID: 3})
	if len(win) != 4 || win[0].ID != 4 {
		t.Fatalf("expected window starting at ID=4, got %+v", win)
	}
}

func TestEstimateMessageTokensHiddenAndCompactPrompt(t *testing.T) {
	hidden := model.Message{Role: "assistant", Content: "这是一段很长的隐藏内容", ToolEvents: `{"steps":[]}`, IsHidden: true}
	if got := EstimateMessageTokens(hidden); got != 0 {
		t.Fatalf("EstimateMessageTokens(hidden) = %d, want 0", got)
	}

	promptText := buildMemoryUserPrompt(nil, []model.Message{
		{Role: "user", Content: "floor0"},
		{Role: "assistant", Content: "secret_hidden", IsHidden: true},
		{Role: "user", Content: "floor2"},
	}, 0, false)
	if strings.Contains(promptText, "secret_hidden") || strings.Contains(promptText, "#1 ") {
		t.Fatalf("hidden message leaked into memory prompt:\n%s", promptText)
	}
	if !strings.Contains(promptText, "#0 user：floor0") || !strings.Contains(promptText, "#2 user：floor2") {
		t.Fatalf("expected unrenumbered floors #0 and #2 in memory prompt:\n%s", promptText)
	}
}
