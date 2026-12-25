package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

func TestScanKeywordsSuppressesMVURoles(t *testing.T) {
	lore := []model.LoreEntry{
		{ID: 1, Title: "[InitVar]", Keys: []string{"龙"}, Content: "init", Zone: "search", Enabled: true, MVURole: "initvar"},
		{ID: 2, Title: "[mvu_update]变量输出格式", Keys: []string{"龙"}, Content: "fmt", Zone: "search", Enabled: true, MVURole: "output_format"},
		{ID: 3, Title: "[mvu_update]变量更新规则", Keys: []string{"龙"}, Content: "rule", Zone: "search", Enabled: true, MVURole: "rule"},
		{ID: 4, Title: "黑龙设定", Keys: []string{"龙"}, Content: "ordinary lore", Zone: "search", Enabled: true, MVURole: ""},
	}
	branch := []model.Message{{ID: 1, Role: "user", Content: "前方出现了一条龙"}}

	res := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch: branch,
		Lore:   lore,
	})
	if res.Step == nil || len(res.Step.Results) != 1 {
		t.Fatalf("expected exactly 1 matched lore entry, got %+v", res.Step)
	}
	if !strings.Contains(res.Step.Results[0].Output, "ordinary lore") {
		t.Fatalf("unexpected matched output: %q", res.Step.Results[0].Output)
	}
}

func TestLoreSearchSuppressesMVURoles(t *testing.T) {
	tb := &Toolbox{
		Lore: []model.LoreEntry{
			{ID: 1, Title: "[InitVar]", Keys: []string{"龙"}, Content: "init dragon", Enabled: true, MVURole: "initvar"},
			{ID: 2, Title: "[mvu_update]变量输出格式", Keys: []string{"龙"}, Content: "format dragon", Enabled: true, MVURole: "output_format"},
			{ID: 3, Title: "[mvu_update]变量更新规则", Keys: []string{"龙"}, Content: "rule dragon", Enabled: true, MVURole: "rule"},
			{ID: 4, Title: "黑龙设定", Keys: []string{"龙"}, Content: "ordinary dragon", Enabled: true, MVURole: ""},
		},
	}

	tool := tb.loreSearchTool()

	out, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"龙"}`))
	if err != nil {
		t.Fatalf("lore_search failed: %v", err)
	}
	if !strings.Contains(out, "[4] 黑龙设定") {
		t.Fatalf("expected ordinary entry in hits, got %q", out)
	}
	for _, forbidden := range []string{"[1]", "[2]", "[3]", "InitVar", "变量输出格式", "变量更新规则"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("suppressed entry leaked into lore_search hits (%q): %q", forbidden, out)
		}
	}

	// Also verify fallback listing omits suppressed entries.
	fallback, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"不存在的词"}`))
	if err != nil {
		t.Fatalf("lore_search fallback failed: %v", err)
	}
	if !strings.Contains(fallback, "[4] 黑龙设定") {
		t.Fatalf("expected ordinary entry in fallback list, got %q", fallback)
	}
	for _, forbidden := range []string{"[1]", "[2]", "[3]"} {
		if strings.Contains(fallback, forbidden) {
			t.Fatalf("suppressed entry leaked into fallback list (%q): %q", forbidden, fallback)
		}
	}
}

func TestFormatStatePromptWithLoreLiveToggle(t *testing.T) {
	data, err := state.ParseJSON([]byte(`{"金钱":100}`))
	if err != nil {
		t.Fatalf("ParseJSON: %v", err)
	}
	ws := NewWorkingState(data, state.Schema{
		Root: &state.Node{
			Type: "object",
			Rule: "自定义根规则：金钱不小于 0",
		},
	}, nil)

	lore := []model.LoreEntry{
		{Title: "[mvu_update]变量输出格式", MVURole: "output_format", Enabled: true, Content: "SHOULD_NOT_APPEAR"},
		{Title: "[mvu_update]变量更新规则", MVURole: "rule", Enabled: true, Content: "通过 <JSONPatch> 记录金钱变化。"},
	}

	enabledOut := FormatStatePromptWithLore(ws, lore)
	if !strings.Contains(enabledOut, "自定义根规则：金钱不小于 0") {
		t.Fatalf("expected custom root rule preserved, got %q", enabledOut)
	}
	if !strings.Contains(enabledOut, model.MVURulePromptNote) || !strings.Contains(enabledOut, "通过 state_patch 记录金钱变化。") {
		t.Fatalf("expected live rewritten MVU rule in prompt, got %q", enabledOut)
	}
	if strings.Contains(enabledOut, "SHOULD_NOT_APPEAR") {
		t.Fatalf("output_format leaked into state prompt: %q", enabledOut)
	}

	// Disabling the rule entry removes it immediately from 【状态更新规则】.
	lore[1].Enabled = false
	disabledOut := FormatStatePromptWithLore(ws, lore)
	if strings.Contains(disabledOut, "记录金钱变化") || strings.Contains(disabledOut, model.MVURulePromptNote) {
		t.Fatalf("disabled MVU rule should not appear in state prompt: %q", disabledOut)
	}
	if !strings.Contains(disabledOut, "自定义根规则：金钱不小于 0") {
		t.Fatalf("custom root rule should remain after disabling lore rule: %q", disabledOut)
	}
}

func TestBuildExtractPromptIncludesStateRules(t *testing.T) {
	withRules := buildExtractPrompt(ExtractInput{
		InitialStateView: "金钱: 100",
		StateRules:       "金钱每次消费后扣减",
		UserText:         "买咖啡",
		AssistantText:    "花了 30 元。",
	})
	if !strings.Contains(withRules, "【状态更新规则】\n金钱每次消费后扣减") {
		t.Fatalf("expected StateRules section in extract prompt, got %q", withRules)
	}

	withoutRules := buildExtractPrompt(ExtractInput{
		InitialStateView: "金钱: 100",
		StateRules:       "   ",
		UserText:         "买咖啡",
		AssistantText:    "花了 30 元。",
	})
	if strings.Contains(withoutRules, "【状态更新规则】") {
		t.Fatalf("expected StateRules section omitted when empty, got %q", withoutRules)
	}
}
