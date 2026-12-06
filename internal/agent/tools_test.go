package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
)

func TestDiceRollTool(t *testing.T) {
	tb := &Toolbox{
		randIntN: func(n int) int { return n - 1 }, // always rolls max face
	}
	tool := tb.diceRollTool()

	out, err := tool.Execute(context.Background(), json.RawMessage(`{"expr":"2d6+1d4+3"}`))
	if err != nil {
		t.Fatalf("valid dice_roll failed: %v", err)
	}
	// 2*6 + 1*4 + 3 = 19
	if !strings.Contains(out, "[6, 6]") || !strings.Contains(out, "[4]") || !strings.Contains(out, "总和 = 19") {
		t.Fatalf("unexpected dice output: %q", out)
	}

	outSub, err := tool.Execute(context.Background(), json.RawMessage(`{"expr":"1d10-2"}`))
	if err != nil {
		t.Fatalf("subtraction dice_roll failed: %v", err)
	}
	if !strings.Contains(outSub, "总和 = 8") {
		t.Fatalf("unexpected subtraction output: %q", outSub)
	}

	for _, bad := range []string{`{"expr":"101d6"}`, `{"expr":"1d1001"}`, `{"expr":"0d6"}`, `{"expr":"42"}`} {
		if _, err := tool.Execute(context.Background(), json.RawMessage(bad)); err == nil {
			t.Fatalf("expected error for %s", bad)
		}
	}
}

func TestEditDraftTool(t *testing.T) {
	draft := "Alpha beta alpha gamma."
	var edits []string
	tb := &Toolbox{
		Draft: &draft,
		OnEdit: func(o, n string) {
			edits = append(edits, o+"->"+n)
		},
	}
	tool := tb.editDraftTool()

	// 0 occurrences -> error
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"old":"missing","new":"x"}`)); err == nil {
		t.Fatalf("expected error when old occurs 0 times")
	}

	// >1 occurrences (case-sensitive "a") -> error
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"old":"a","new":"A"}`)); err == nil {
		t.Fatalf("expected error when old occurs multiple times")
	}

	// Exactly 1 occurrence -> succeeds
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"old":"beta","new":"BETA"}`))
	if err != nil {
		t.Fatalf("expected edit_draft to succeed: %v", err)
	}
	if out != "已修改" || draft != "Alpha BETA alpha gamma." || len(edits) != 1 {
		t.Fatalf("unexpected edit result: out=%q draft=%q edits=%v", out, draft, edits)
	}
}

func TestHistoryReadTruncation(t *testing.T) {
	var branch []model.Message
	for i := 0; i < 25; i++ {
		branch = append(branch, model.Message{Role: "user", Content: model.LongText("short line")})
	}
	tb := &Toolbox{Branch: branch}
	tool := tb.historyReadTool()

	out, err := tool.Execute(context.Background(), json.RawMessage(`{"from":0,"to":24}`))
	if err != nil {
		t.Fatalf("history_read count limit failed: %v", err)
	}
	if !strings.Contains(out, "#19 user") || strings.Contains(out, "#20 user") || !strings.Contains(out, "从 #20 继续读取") {
		t.Fatalf("unexpected count truncation output: %q", out)
	}

	// Rune limit check: 3 messages of 5000 runes each -> stops after 2nd (10000 <= 12000, 3rd would exceed 12000).
	big := model.LongText(strings.Repeat("字", 5000))
	tb2 := &Toolbox{Branch: []model.Message{
		{Role: "user", Content: big},
		{Role: "assistant", Content: big},
		{Role: "user", Content: big},
	}}
	out2, err := tb2.historyReadTool().Execute(context.Background(), json.RawMessage(`{"from":0,"to":2}`))
	if err != nil {
		t.Fatalf("history_read rune limit failed: %v", err)
	}
	if !strings.Contains(out2, "#0 user") || !strings.Contains(out2, "#1 assistant") || strings.Contains(out2, "#2 user") || !strings.Contains(out2, "从 #2 继续读取") {
		t.Fatalf("unexpected rune truncation output")
	}
}

func TestLoreSearchFallbackAndRead(t *testing.T) {
	tb := &Toolbox{
		Lore: []model.LoreEntry{
			{ID: 1, Title: "Ancient City", Keys: []string{"ruins"}, Content: "Stone towers.", Enabled: true},
			{ID: 2, Title: "Secret EJS", Keys: []string{"magic"}, Content: "<%= getvar('hp') %>", Enabled: true, HasEJS: true},
			{ID: 3, Title: "Disabled Entry", Keys: []string{"hidden"}, Content: "Should not appear.", Enabled: false},
		},
	}

	missOut, err := tb.loreSearchTool().Execute(context.Background(), json.RawMessage(`{"query":"nonexistent"}`))
	if err != nil {
		t.Fatalf("lore_search miss failed: %v", err)
	}
	if !strings.Contains(missOut, "没有匹配的条目") || !strings.Contains(missOut, "[1] Ancient City") || strings.Contains(missOut, "Disabled Entry") {
		t.Fatalf("unexpected lore_search fallback: %q", missOut)
	}

	readOut, err := tb.loreReadTool().Execute(context.Background(), json.RawMessage(`{"id":2}`))
	if err != nil {
		t.Fatalf("lore_read failed: %v", err)
	}
	if !strings.Contains(readOut, "（含模板，3c 前未渲染）") {
		t.Fatalf("expected EJS note in lore_read, got %q", readOut)
	}
}
