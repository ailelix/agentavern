package agent

import (
	"encoding/json"
	"testing"

	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
)

func TestScanKeywordsHitDedupLimitCase(t *testing.T) {
	// Simulate an earlier turn that already loaded lore ID 1 via lore_read.
	prevEvents, _ := json.Marshal(llm.ToolEvents{
		Steps: []llm.ToolStep{{
			Calls: []llm.ToolCall{{
				ID:    "call_prev",
				Name:  "lore_read",
				Input: json.RawMessage(`{"id":1}`),
			}},
			Results: []llm.ToolResult{{
				CallID: "call_prev",
				Name:   "lore_read",
				Output: "old",
			}},
		}},
	})

	branch := []model.Message{
		{ID: 10, Role: "assistant", Content: "The old tower had Dragon carvings.", ToolEvents: model.LongText(prevEvents)},
		{ID: 11, Role: "user", Content: "Let's check the tavern and the obsidian gate, plus k1 k2 k3 k4 k5 k6."},
	}

	lore := []model.LoreEntry{
		{ID: 1, Title: "Dragon", Keys: []string{"dragon"}, Zone: "search", Enabled: true, Order: 1, Content: "already loaded"},
		{ID: 2, Title: "ConstantSkipped", Keys: []string{"tavern"}, Zone: "search", Constant: true, Enabled: true, Order: 1},
		{ID: 3, Title: "DisabledSkipped", Keys: []string{"tavern"}, Zone: "search", Enabled: false, Order: 1},
		{ID: 4, Title: "Tavern", Keys: []string{"TAVERN"}, Zone: "search", Enabled: true, Order: 20, Content: "tavern info"},
		{ID: 5, Title: "Gate", Keys: []string{"Obsidian"}, Zone: "search", Enabled: true, Order: 10, Content: "gate info"},
		{ID: 6, Title: "K1", Keys: []string{"k1"}, Zone: "search", Enabled: true, Order: 30, Content: "c1"},
		{ID: 7, Title: "K2", Keys: []string{"k2"}, Zone: "search", Enabled: true, Order: 40, Content: "c2"},
		{ID: 8, Title: "K3", Keys: []string{"k3"}, Zone: "search", Enabled: true, Order: 50, Content: "c3"},
		{ID: 9, Title: "K4", Keys: []string{"k4"}, Zone: "search", Enabled: true, Order: 60, Content: "c4"},
	}

	step := ScanKeywords(branch, lore)
	if step == nil {
		t.Fatalf("expected non-nil keyword ToolStep")
	}
	if len(step.Calls) != 5 || len(step.Results) != 5 {
		t.Fatalf("expected max 5 keyword hits, got calls=%d results=%d", len(step.Calls), len(step.Results))
	}

	// Lowest Order first: ID 5 (order 10), ID 4 (order 20), ID 6 (30), ID 7 (40), ID 8 (50). ID 1 deduped, ID 9 capped.
	wantIDs := []string{"kw_11_5", "kw_11_4", "kw_11_6", "kw_11_7", "kw_11_8"}
	for i, want := range wantIDs {
		if step.Calls[i].ID != want || step.Results[i].CallID != want || step.Calls[i].Name != "lore_read" {
			t.Errorf("hit[%d] = call:%s res:%s, want %s", i, step.Calls[i].ID, step.Results[i].CallID, want)
		}
	}
}

func TestScanKeywordsWithPTPreprocessingAndActiveWI(t *testing.T) {
	lore := []model.LoreEntry{
		{
			ID:       10,
			Title:    "PreCtrl",
			Zone:     "tail",
			Constant: true,
			Enabled:  true,
			Content:  "@@preprocessing\n<% await activewi('ActiveOnly', true); %>\nrevealed_secret_keyword",
		},
		{
			ID:      11,
			Title:   "KeywordTriggered",
			Keys:    []string{"revealed_secret_keyword"},
			Zone:    "search",
			Enabled: true,
			Order:   1,
			Content: "Triggered by preprocessing",
		},
		{
			ID:      12,
			Title:   "ActiveOnly",
			Keys:    []string{"never_matches"},
			Zone:    "search",
			Enabled: false, // activewi activates even disabled entries
			Order:   2,
			Content: "Activated via activewi",
		},
		{
			ID:      13,
			Title:   "Blocked",
			Keys:    []string{"revealed_secret_keyword"},
			Zone:    "search",
			Enabled: true,
			Content: "@@dont_activate\nShould stay hidden",
		},
	}

	r, err := ejs.NewRenderer(ejs.Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}
	rt := prompt.NewPTRuntime(r, nil, lore, prompt.StaticMacros{})
	branch := []model.Message{{ID: 1, Role: "user", Content: "hi"}}

	step := ScanKeywordsWithPT(branch, nil, lore, prompt.StaticMacros{}, r.Render, rt)
	if step == nil || len(step.Results) != 2 {
		t.Fatalf("expected 2 pseudo-calls (keyword from preprocessing + activewi), got %+v", step)
	}
	if step.Results[0].Output != "Triggered by preprocessing" || step.Results[1].Output != "Activated via activewi" {
		t.Fatalf("unexpected outputs: %+v", step.Results)
	}
}

func TestScanKeywordsWithPTRegexMatchedMessage(t *testing.T) {
	lore := []model.LoreEntry{
		{
			ID:      20,
			Title:   `[GENERATE:REGEX:\burgent\b]`,
			Enabled: true,
			Order:   1,
			Content: `<%- matched_message_role %>#<%- matched_message_index %>:<%- matched_message %>`,
		},
		{
			ID:      21,
			Title:   `@INJECT regex='hello.*',role=system`,
			Enabled: true,
			Order:   2,
			Content: `INJ_RE:<%- matched_message_role %>:<%- matched_message %>`,
		},
	}

	r, err := ejs.NewRenderer(ejs.Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}
	rt := prompt.NewPTRuntime(r, nil, lore, prompt.StaticMacros{})
	branch := []model.Message{
		{ID: 1, Role: "assistant", Content: "Hello traveler"},
		{ID: 2, Role: "user", Content: "This is URGENT news"},
	}

	step := ScanKeywordsWithPT(branch, nil, lore, prompt.StaticMacros{}, r.Render, rt)
	if step == nil || len(step.Results) != 2 {
		t.Fatalf("expected 2 regex pseudo-calls, got %+v", step)
	}
	if step.Results[0].Output != "user#1:This is URGENT news" {
		t.Fatalf("unexpected [GENERATE:REGEX] output: %q", step.Results[0].Output)
	}
	if step.Results[1].Output != "assistant:Hello traveler" && step.Results[1].Output != "INJ_RE:assistant:Hello traveler" {
		t.Fatalf("unexpected @INJECT regex output: %q", step.Results[1].Output)
	}
}

func TestScanKeywordsReloadsEntryOutsideRawWindow(t *testing.T) {
	prevEvents, _ := json.Marshal(llm.ToolEvents{
		Steps: []llm.ToolStep{{
			Calls: []llm.ToolCall{{
				ID:    "call_old",
				Name:  "lore_read",
				Input: json.RawMessage(`{"ids":[1,2]}`),
			}},
		}},
	})
	branch := []model.Message{
		{ID: 1, Role: "assistant", Content: "Old compacted turn.", ToolEvents: model.LongText(prevEvents)},
		{ID: 2, Role: "assistant", Content: "Recent reply."},
		{ID: 3, Role: "user", Content: "The dragon flies over the harbor."},
	}
	lore := []model.LoreEntry{
		{ID: 1, Title: "Dragon", Keys: []string{"dragon"}, Zone: "search", Enabled: true, Order: 1, Content: "Red dragon."},
		{ID: 2, Title: "Harbor", Keys: []string{"harbor"}, Zone: "search", Enabled: true, Order: 2, Content: "Busy harbor."},
	}

	// If whole branch is checked, both ID 1 and ID 2 are skipped.
	if full := ScanKeywords(branch, lore); full != nil {
		t.Fatalf("expected nil when full branch includes ids [1,2], got %+v", full)
	}

	// Only rawWindow (branch[1:]) is checked for dedup: entries loaded only outside rawWindow must reload.
	step := ScanKeywordsWithPT(branch, branch[1:], lore, prompt.StaticMacros{}, nil, nil)
	if step == nil || len(step.Calls) != 2 {
		t.Fatalf("expected 2 reloaded keyword calls outside rawWindow, got %+v", step)
	}
	if step.Calls[0].ID != "kw_3_1" || step.Calls[1].ID != "kw_3_2" {
		t.Fatalf("unexpected call IDs: %+v", step.Calls)
	}
}

func TestCollectLoadedLoreIDsIgnoresHintAndErrorResults(t *testing.T) {
	ev, _ := json.Marshal(llm.ToolEvents{Steps: []llm.ToolStep{{
		Calls: []llm.ToolCall{
			{ID: "a", Name: "lore_read", Input: json.RawMessage(`{"id":1}`)},
			{ID: "b", Name: "lore_read", Input: json.RawMessage(`{"ids":[2,3]}`)},
			{ID: "c", Name: "lore_read", Input: json.RawMessage(`{"id":4}`)},
		},
		Results: []llm.ToolResult{
			{CallID: "a", Name: "lore_read", Output: "#1「Dragon」已在上文中，无需重复读取"},
			{CallID: "b", Name: "lore_read", Output: "【#2 Gate】\ngate info\n\n【#3 Tower】\n#3「Tower」已在上文中，无需重复读取"},
			{CallID: "c", Name: "lore_read", Output: "未找到", IsError: true},
		},
	}}})
	got := CollectLoadedLoreIDs([]model.Message{{Role: "assistant", ToolEvents: model.LongText(ev)}})
	if len(got) != 1 || !got[2] {
		t.Fatalf("only entry 2 had its text returned, got %v", got)
	}
}

func TestCollectLoadedLoreIDsSkipsHidden(t *testing.T) {
	ev, _ := json.Marshal(llm.ToolEvents{Steps: []llm.ToolStep{{
		Calls:   []llm.ToolCall{{ID: "a", Name: "lore_read", Input: json.RawMessage(`{"id":7}`)}},
		Results: []llm.ToolResult{{CallID: "a", Name: "lore_read", Output: "lore 7"}},
	}}})
	got := CollectLoadedLoreIDs([]model.Message{
		{Role: "assistant", IsHidden: true, ToolEvents: model.LongText(ev)},
	})
	if len(got) != 0 {
		t.Fatalf("expected hidden message ToolEvents ignored, got %v", got)
	}
}

func TestScanKeywordsSkipsHiddenMessages(t *testing.T) {
	depth := 2
	lore := []model.LoreEntry{
		{ID: 1, Keys: []string{"visible_asst"}, Zone: "search", Enabled: true, Order: 1, Content: "v"},
		{ID: 2, Keys: []string{"hidden_asst"}, Zone: "search", Enabled: true, Order: 2, Content: "h"},
		{ID: 3, Keys: []string{"depth_visible"}, Zone: "search", Enabled: true, Order: 3, Content: "d", STConfig: &model.LoreSTConfig{ScanDepth: &depth}},
	}
	branch := []model.Message{
		{ID: 1, Role: "assistant", Content: "visible_asst depth_visible"},
		{ID: 2, Role: "assistant", Content: "hidden_asst", IsHidden: true},
		{ID: 3, Role: "user", Content: "plain latest"},
	}
	res := ScanKeywordsWithOptions(KeywordScanOptions{Branch: branch, Lore: lore})
	got := res.ActivatedIDs
	// Entry 1 hits via nearest non-hidden assistant; entry 2 skipped (hidden); entry 3 hits because depth=2 counts visible messages (msg 3 and msg 1).
	if len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Fatalf("got ActivatedIDs %v, want [1 3]", got)
	}
}
