package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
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

func TestHistoryToolsSkipHidden(t *testing.T) {
	tb := &Toolbox{
		Branch: []model.Message{
			{Role: "user", Content: "floor zero"},
			{Role: "assistant", Content: "floor one"},
			{Role: "assistant", Content: "unique_hidden_word", IsHidden: true},
			{Role: "user", Content: "floor three"},
			{Role: "assistant", Content: "floor four"},
		},
	}

	readOut, err := tb.historyReadTool().Execute(context.Background(), json.RawMessage(`{"from":0,"to":4}`))
	if err != nil {
		t.Fatalf("history_read failed: %v", err)
	}
	if strings.Contains(readOut, "unique_hidden_word") || strings.Contains(readOut, "#2 ") {
		t.Fatalf("history_read leaked hidden #2:\n%s", readOut)
	}
	if !strings.Contains(readOut, "#1 assistant：floor one") || !strings.Contains(readOut, "#3 user：floor three") {
		t.Fatalf("history_read must keep unrenumbered floors:\n%s", readOut)
	}

	searchOut, err := tb.historySearchTool().Execute(context.Background(), json.RawMessage(`{"query":"unique_hidden_word"}`))
	if err != nil {
		t.Fatalf("history_search failed: %v", err)
	}
	if searchOut != "没有匹配的历史消息" {
		t.Fatalf("history_search leaked hidden message: %q", searchOut)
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

func TestStateGetAndPatchTools(t *testing.T) {
	rawVal, err := state.ParseMVUData(`{
		"好感度": [30, "角色好感"],
		"背包": [["钥匙", "$__META_EXTENSIBLE__$"], "随身物品"]
	}`)
	if err != nil {
		t.Fatalf("ParseMVUData: %v", err)
	}
	data, schema, err := state.FromMVU(rawVal)
	if err != nil {
		t.Fatalf("FromMVU: %v", err)
	}
	schema.Root.Rule = "好感度每次最多变化 10"

	ws := NewWorkingState(data, schema, nil)
	tb := &Toolbox{State: ws}

	if got := len(tb.Tools()); got != 10 {
		t.Fatalf("expected 10 Tools when State active (no Web), got %d", got)
	}
	if got := len((&Toolbox{}).Tools()); got != 8 {
		t.Fatalf("expected 8 Tools when no State (no Web), got %d", got)
	}

	fullOut, err := tb.stateGetTool().Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("state_get empty failed: %v", err)
	}
	if !strings.Contains(fullOut, "好感度: 30") {
		t.Fatalf("expected full state view, got %q", fullOut)
	}

	patchOut, err := tb.statePatchTool().Execute(context.Background(), json.RawMessage(`{"ops":[{"op":"add","path":"好感度","value":5},{"op":"assign","path":"背包","value":"手电筒"}]}`))
	if err != nil {
		t.Fatalf("state_patch failed: %v", err)
	}
	if !strings.Contains(patchOut, `"OK":true`) {
		t.Fatalf("expected ok patch results, got %q", patchOut)
	}

	getOut, err := tb.stateGetTool().Execute(context.Background(), json.RawMessage(`{"path":"好感度"}`))
	if err != nil {
		t.Fatalf("state_get 好感度 failed: %v", err)
	}
	if !strings.Contains(getOut, `"value":35`) || !strings.Contains(getOut, `"description":"角色好感"`) {
		t.Fatalf("unexpected state_get response: %q", getOut)
	}

	promptBlock := FormatStatePrompt(ws)
	if !strings.Contains(promptBlock, "【当前状态】\n好感度: 30") || !strings.Contains(promptBlock, "【状态更新规则】\n好感度每次最多变化 10") || !strings.Contains(promptBlock, "先调用 state_patch 再写正文") {
		t.Fatalf("unexpected FormatStatePrompt (should show turn-initial state 30): %q", promptBlock)
	}
}

func TestLoreKeywordAndReadWithEJSRenderer(t *testing.T) {
	lore := []model.LoreEntry{
		{ID: 7, Title: "DynamicLore", Keys: []string{"trigger"}, Zone: "search", Enabled: true, HasEJS: true, Content: "Score is <%= 40 + 2 %>"},
	}
	render := func(tpl string) (string, error) {
		if strings.Contains(tpl, "40 + 2") {
			return "Score is 42", nil
		}
		return tpl, nil
	}

	step := ScanKeywordsWithRender([]model.Message{{ID: 1, Role: "user", Content: "please trigger"}}, lore, render)
	if step == nil || len(step.Results) != 1 || step.Results[0].Output != "Score is 42" {
		t.Fatalf("expected rendered keyword result, got %+v", step)
	}

	tb := &Toolbox{Lore: lore, Render: render}
	readOut, err := tb.loreReadTool().Execute(context.Background(), json.RawMessage(`{"id":7}`))
	if err != nil {
		t.Fatalf("lore_read with render: %v", err)
	}
	if readOut != "Score is 42" {
		t.Fatalf("expected rendered lore_read output, got %q", readOut)
	}
}

func TestLoreReadBatchAndInContextNotice(t *testing.T) {
	tb := &Toolbox{
		Lore: []model.LoreEntry{
			{ID: 1, Title: "Ancient City", Keys: []string{"city"}, Content: "Stone towers.", Enabled: true},
			{ID: 2, Title: "Clocktower", Keys: []string{"tower"}, Content: "Silver bell.", Enabled: true},
			{ID: 3, Title: "Harbor", Keys: []string{"harbor"}, Content: "Busy docks.", Enabled: true},
		},
	}
	readTool := tb.loreReadTool()
	searchTool := tb.loreSearchTool()

	// Validation: empty or >8 ids rejected.
	if _, err := readTool.Execute(context.Background(), json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected error for empty lore_read input")
	}
	if _, err := readTool.Execute(context.Background(), json.RawMessage(`{"ids":[1,2,3,4,5,6,7,8,9]}`)); err == nil {
		t.Fatal("expected error for >8 ids")
	}

	// Batch read concatenates in order with 【#id 标题】 headers.
	batchOut, err := readTool.Execute(context.Background(), json.RawMessage(`{"ids":[2,1]}`))
	if err != nil {
		t.Fatalf("batch lore_read failed: %v", err)
	}
	wantPrefix := "【#2 Clocktower】\nSilver bell.\n\n【#1 Ancient City】\nStone towers."
	if batchOut != wantPrefix {
		t.Fatalf("batchOut = %q, want %q", batchOut, wantPrefix)
	}

	// Re-reading an already-read entry returns the in-context notice instead of full content.
	dupOut, err := readTool.Execute(context.Background(), json.RawMessage(`{"id":1}`))
	if err != nil {
		t.Fatalf("duplicate lore_read failed: %v", err)
	}
	if dupOut != "#1「Ancient City」已在上文中，无需重复读取" {
		t.Fatalf("dupOut = %q, want in-context notice", dupOut)
	}

	// Unread entry still returns full content.
	freshOut, err := readTool.Execute(context.Background(), json.RawMessage(`{"id":3}`))
	if err != nil {
		t.Fatalf("fresh lore_read failed: %v", err)
	}
	if freshOut != "Busy docks." {
		t.Fatalf("freshOut = %q, want Busy docks.", freshOut)
	}

	// lore_search annotates entries already in context.
	searchOut, err := searchTool.Execute(context.Background(), json.RawMessage(`{"query":"tower"}`))
	if err != nil {
		t.Fatalf("lore_search failed: %v", err)
	}
	if !strings.Contains(searchOut, "[2] Clocktower（已在上文）：") {
		t.Fatalf("expected （已在上文） annotation in lore_search, got %q", searchOut)
	}
}

type fakeWebTools struct {
	wikiFn  func(context.Context, string) (string, error)
	webFn   func(context.Context, string) (string, error)
	fetchFn func(context.Context, string, int) (string, error)
}

func (f *fakeWebTools) WikiSearch(ctx context.Context, q string) (string, error) {
	if f.wikiFn != nil {
		return f.wikiFn(ctx, q)
	}
	return "wiki-ok:" + q, nil
}
func (f *fakeWebTools) WebSearch(ctx context.Context, q string) (string, error) {
	if f.webFn != nil {
		return f.webFn(ctx, q)
	}
	return "web-ok:" + q, nil
}
func (f *fakeWebTools) WebFetch(ctx context.Context, u string, offset int) (string, error) {
	if f.fetchFn != nil {
		return f.fetchFn(ctx, u, offset)
	}
	return "fetch-ok:" + u, nil
}

func TestUnifiedToolsWebToggle(t *testing.T) {
	find := func(tools []llm.Tool, name string) (llm.Tool, bool) {
		for _, tool := range tools {
			if tool.Name == name {
				return tool, true
			}
		}
		return llm.Tool{}, false
	}

	offTB := &Toolbox{Phase: PhaseMain}
	offTools := offTB.Tools()
	for _, name := range []string{"wiki_search", "web_search", "web_fetch"} {
		if _, ok := find(offTools, name); ok {
			t.Errorf("Tools with Web==nil unexpectedly contains %s", name)
		}
	}

	onTB := &Toolbox{Web: &fakeWebTools{}, Phase: PhaseMain}
	onTools := onTB.Tools()
	for _, name := range []string{"wiki_search", "web_search", "web_fetch"} {
		tool, ok := find(onTools, name)
		if !ok {
			t.Fatalf("Tools with Web!=nil missing %s", name)
		}
		if _, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"q","url":"https://example.com"}`)); err != nil {
			t.Errorf("web tool %s should be allowed in main phase, got err=%v", name, err)
		}
	}

	// Same tool list is exposed in review, but web tools must be rejected by the gate.
	onTB.SetPhase(PhaseReview)
	for _, name := range []string{"wiki_search", "web_search", "web_fetch"} {
		tool, ok := find(onTB.Tools(), name)
		if !ok {
			t.Fatalf("Tools in review phase missing %s", name)
		}
		if _, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"q","url":"https://example.com"}`)); err == nil {
			t.Errorf("web tool %s should be rejected in review phase", name)
		}
	}
}
