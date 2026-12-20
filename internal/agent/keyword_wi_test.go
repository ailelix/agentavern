package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"reflect"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
)

func boolPtr(b bool) *bool { return &b }
func intPtr(i int) *int    { return &i }

func stepIDs(res KeywordScanResult) []uint64 {
	if res.Step == nil {
		return nil
	}
	return res.ActivatedIDs
}

func TestWISelectiveLogicModes(t *testing.T) {
	baseEntry := func(id uint64, selective *bool, logic *int) model.LoreEntry {
		return model.LoreEntry{
			ID:            id,
			Title:         "Dragon",
			Keys:          []string{"dragon"},
			SecondaryKeys: []string{"fire", "ice"},
			Zone:          "search",
			Enabled:       true,
			Order:         int(id),
			Content:       "dragon lore",
			STConfig: &model.LoreSTConfig{
				Selective:      selective,
				SelectiveLogic: logic,
			},
		}
	}

	cases := []struct {
		name      string
		selective *bool
		logic     *int
		text      string
		wantHit   bool
	}{
		// Default (nil selective = true, nil logic = 0 AND_ANY)
		{"default_AND_ANY_one_hit", nil, nil, "dragon breathes fire", true},
		{"default_AND_ANY_both_hit", nil, nil, "dragon of fire and ice", true},
		{"default_AND_ANY_none_hit", nil, nil, "sleeping dragon", false},
		// Selective false bypasses secondary keys
		{"selective_false_ignores_secondary", boolPtr(false), intPtr(3), "sleeping dragon", true},
		// 0 = AND_ANY
		{"AND_ANY_one", boolPtr(true), intPtr(0), "dragon fire", true},
		{"AND_ANY_none", boolPtr(true), intPtr(0), "dragon wind", false},
		// 1 = NOT_ALL
		{"NOT_ALL_none", boolPtr(true), intPtr(1), "dragon wind", true},
		{"NOT_ALL_one", boolPtr(true), intPtr(1), "dragon fire", true},
		{"NOT_ALL_both_blocked", boolPtr(true), intPtr(1), "dragon fire ice", false},
		// 2 = NOT_ANY
		{"NOT_ANY_none", boolPtr(true), intPtr(2), "dragon wind", true},
		{"NOT_ANY_one_blocked", boolPtr(true), intPtr(2), "dragon fire", false},
		{"NOT_ANY_both_blocked", boolPtr(true), intPtr(2), "dragon fire ice", false},
		// 3 = AND_ALL
		{"AND_ALL_both", boolPtr(true), intPtr(3), "dragon fire and ice", true},
		{"AND_ALL_one_blocked", boolPtr(true), intPtr(3), "dragon fire only", false},
		{"AND_ALL_none_blocked", boolPtr(true), intPtr(3), "dragon wind", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			branch := []model.Message{{ID: 1, Role: "user", Content: model.LongText(tc.text)}}
			res := ScanKeywordsWithOptions(KeywordScanOptions{
				Branch: branch,
				Lore:   []model.LoreEntry{baseEntry(1, tc.selective, tc.logic)},
			})
			gotHit := res.Step != nil
			if gotHit != tc.wantHit {
				t.Fatalf("text=%q gotHit=%v wantHit=%v", tc.text, gotHit, tc.wantHit)
			}
		})
	}
}

func TestWIRegexCaseAndWholeWordMatching(t *testing.T) {
	lore := []model.LoreEntry{
		{
			ID:      1,
			Title:   "SlashRegexInsensitive",
			Keys:    []string{`/ember-\d+/i`},
			Zone:    "search",
			Enabled: true,
			Order:   1,
			Content: "slash-i",
		},
		{
			ID:      2,
			Title:   "SlashRegexCaseSensitive",
			Keys:    []string{`/Runes/`},
			Zone:    "search",
			Enabled: true,
			Order:   2,
			Content: "slash-cs",
		},
		{
			ID:      3,
			Title:   "UseRegexRaw",
			Keys:    []string{`gate\s+#\d+`},
			Zone:    "search",
			Enabled: true,
			Order:   3,
			Content: "use-regex",
			STConfig: &model.LoreSTConfig{
				UseRegex:      boolPtr(true),
				CaseSensitive: boolPtr(false),
			},
		},
		{
			ID:      4,
			Title:   "InvalidRegexSafe",
			Keys:    []string{`/[unclosed/`, `(?<bad`},
			Zone:    "search",
			Enabled: true,
			Order:   4,
			Content: "never",
			STConfig: &model.LoreSTConfig{
				UseRegex: boolPtr(true),
			},
		},
		{
			ID:      5,
			Title:   "CaseSensitivePlain",
			Keys:    []string{"Silver"},
			Zone:    "search",
			Enabled: true,
			Order:   5,
			Content: "silver-cs",
			STConfig: &model.LoreSTConfig{
				CaseSensitive: boolPtr(true),
			},
		},
		{
			ID:      6,
			Title:   "WholeWordLatin",
			Keys:    []string{"cat"},
			Zone:    "search",
			Enabled: true,
			Order:   6,
			Content: "cat-ww",
			STConfig: &model.LoreSTConfig{
				MatchWholeWords: boolPtr(true),
			},
		},
		{
			ID:      7,
			Title:   "WholeWordCJK",
			Keys:    []string{"龙"},
			Zone:    "search",
			Enabled: true,
			Order:   7,
			Content: "cjk-ww",
			STConfig: &model.LoreSTConfig{
				MatchWholeWords: boolPtr(true),
			},
		},
		{
			ID:      8,
			Title:   "WholeWordPunctuation",
			Keys:    []string{"c++"},
			Zone:    "search",
			Enabled: true,
			Order:   8,
			Content: "cpp-ww",
			STConfig: &model.LoreSTConfig{
				MatchWholeWords: boolPtr(true),
			},
		},
	}

	// Verify non-matches: lowercase runes, lowercase silver, substring "concatenate", substring "abc++".
	resMiss := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch: []model.Message{{ID: 1, Role: "user", Content: "runes silver concatenate abc++"}},
		Lore:   lore,
	})
	if resMiss.Step != nil {
		t.Fatalf("expected no hits, got %v", stepIDs(resMiss))
	}

	// Verify all valid matches including second-occurrence whole-word "cat" after "catapult".
	resHit := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch: []model.Message{{ID: 2, Role: "user", Content: "EMBER-42 Runes GATE #7 Silver catapult and a Cat! 红龙出现了 learn c++ today."}},
		Lore:   lore,
		// Raise cap check via IgnoreBudget not needed here (7 hits -> check individually below).
	})
	// 7 valid entries match (ID 4 invalid), hit cap keeps first 5: [1,2,3,5,6].
	if !reflect.DeepEqual(stepIDs(resHit), []uint64{1, 2, 3, 5, 6}) {
		t.Fatalf("got IDs %v, want [1 2 3 5 6]", stepIDs(resHit))
	}

	// Specifically check CJK and punctuation whole-word entries.
	resCJK := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch: []model.Message{{ID: 3, Role: "user", Content: "红龙出现了 learn c++ today."}},
		Lore:   lore[6:],
	})
	if !reflect.DeepEqual(stepIDs(resCJK), []uint64{7, 8}) {
		t.Fatalf("expected CJK+punctuation whole-word hits [7 8], got %v", stepIDs(resCJK))
	}

	// Specifically verify regex key respects explicit case-sensitive flag in /.../ and UseRegex CaseSensitive:true.
	resUseRegexCS := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch: []model.Message{{ID: 4, Role: "user", Content: "gate #9"}},
		Lore: []model.LoreEntry{{
			ID: 9, Keys: []string{`Gate\s+#\d+`}, Zone: "search", Enabled: true,
			STConfig: &model.LoreSTConfig{UseRegex: boolPtr(true), CaseSensitive: boolPtr(true)},
		}},
	})
	if resUseRegexCS.Step != nil {
		t.Fatalf("expected case-sensitive UseRegex miss, got %v", stepIDs(resUseRegexCS))
	}
}

func TestWIScanDepth(t *testing.T) {
	branch := []model.Message{
		{ID: 1, Role: "user", Content: "ancient relic appears"},
		{ID: 2, Role: "assistant", Content: "we noted it"},
		{ID: 3, Role: "user", Content: "we walked north"},
		{ID: 4, Role: "assistant", Content: "snow falls"},
		{ID: 5, Role: "user", Content: "lets rest here"},
	}
	lore := []model.LoreEntry{
		{ID: 1, Keys: []string{"relic"}, Zone: "search", Enabled: true, Order: 1, Content: "default-depth-miss"},
		{ID: 2, Keys: []string{"relic"}, Zone: "search", Enabled: true, Order: 2, Content: "depth-5-hit", STConfig: &model.LoreSTConfig{ScanDepth: intPtr(5)}},
		{ID: 3, Keys: []string{"rest"}, Zone: "search", Enabled: true, Order: 3, Content: "depth-0-skip", STConfig: &model.LoreSTConfig{ScanDepth: intPtr(0)}},
		{ID: 4, Keys: []string{"snow"}, Zone: "search", Enabled: true, Order: 4, Content: "depth-2-hit", STConfig: &model.LoreSTConfig{ScanDepth: intPtr(2)}},
	}

	res := ScanKeywordsWithOptions(KeywordScanOptions{Branch: branch, Lore: lore})
	if !reflect.DeepEqual(stepIDs(res), []uint64{2, 4}) {
		t.Fatalf("got IDs %v, want [2 4]", stepIDs(res))
	}
}

func TestWIProbability(t *testing.T) {
	branch := []model.Message{{ID: 1, Role: "user", Content: "check coin"}}
	lore := []model.LoreEntry{
		{ID: 1, Keys: []string{"coin"}, Zone: "search", Enabled: true, Order: 1, STConfig: &model.LoreSTConfig{Probability: intPtr(0)}},
		{ID: 2, Keys: []string{"coin"}, Zone: "search", Enabled: true, Order: 2, STConfig: &model.LoreSTConfig{Probability: intPtr(100)}},
		{ID: 3, Keys: []string{"coin"}, Zone: "search", Enabled: true, Order: 3, STConfig: &model.LoreSTConfig{Probability: intPtr(50)}},
		{ID: 4, Keys: []string{"coin"}, Zone: "search", Enabled: true, Order: 4, STConfig: &model.LoreSTConfig{Probability: intPtr(0), UseProbability: boolPtr(false)}},
	}

	// RNG returns 49 -> passes 50%.
	resPass := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch:   branch,
		Lore:     lore,
		RandIntn: func(int) int { return 49 },
	})
	if !reflect.DeepEqual(stepIDs(resPass), []uint64{2, 3, 4}) {
		t.Fatalf("rng=49 got %v, want [2 3 4]", stepIDs(resPass))
	}

	// RNG returns 50 -> fails 50% (strictly < probability).
	resFail := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch:   branch,
		Lore:     lore,
		RandIntn: func(int) int { return 50 },
	})
	if !reflect.DeepEqual(stepIDs(resFail), []uint64{2, 4}) {
		t.Fatalf("rng=50 got %v, want [2 4]", stepIDs(resFail))
	}
}

func TestWIInclusionGroups(t *testing.T) {
	branch := []model.Message{{ID: 1, Role: "user", Content: "weather mood"}}

	t.Run("weighted_selection", func(t *testing.T) {
		lore := []model.LoreEntry{
			{ID: 1, Keys: []string{"weather"}, Zone: "search", Enabled: true, Order: 1, STConfig: &model.LoreSTConfig{Group: "sky", GroupWeight: intPtr(30)}},
			{ID: 2, Keys: []string{"weather"}, Zone: "search", Enabled: true, Order: 2, STConfig: &model.LoreSTConfig{Group: "sky", GroupWeight: intPtr(70)}},
		}
		resLow := ScanKeywordsWithOptions(KeywordScanOptions{
			Branch:   branch,
			Lore:     lore,
			RandIntn: func(int) int { return 29 },
		})
		if !reflect.DeepEqual(stepIDs(resLow), []uint64{1}) {
			t.Fatalf("pick=29 got %v, want [1]", stepIDs(resLow))
		}
		resHigh := ScanKeywordsWithOptions(KeywordScanOptions{
			Branch:   branch,
			Lore:     lore,
			RandIntn: func(int) int { return 30 },
		})
		if !reflect.DeepEqual(stepIDs(resHigh), []uint64{2}) {
			t.Fatalf("pick=30 got %v, want [2]", stepIDs(resHigh))
		}
	})

	t.Run("override_precedence_and_priority", func(t *testing.T) {
		lore := []model.LoreEntry{
			{ID: 1, Keys: []string{"weather"}, Zone: "search", Enabled: true, Order: 1, STConfig: &model.LoreSTConfig{Group: "sky", GroupWeight: intPtr(1000)}},
			{ID: 2, Keys: []string{"weather"}, Zone: "search", Enabled: true, Order: 20, STConfig: &model.LoreSTConfig{Group: "sky", GroupOverride: boolPtr(true)}},
			{ID: 3, Keys: []string{"weather"}, Zone: "search", Enabled: true, Order: 10, STConfig: &model.LoreSTConfig{Group: "sky", GroupOverride: boolPtr(true)}},
		}
		res := ScanKeywordsWithOptions(KeywordScanOptions{Branch: branch, Lore: lore})
		if !reflect.DeepEqual(stepIDs(res), []uint64{2}) {
			t.Fatalf("expected highest-order override ID 2, got %v", stepIDs(res))
		}
	})

	t.Run("multi_group_comma_separated", func(t *testing.T) {
		lore := []model.LoreEntry{
			{ID: 1, Keys: []string{"weather"}, Zone: "search", Enabled: true, Order: 1, STConfig: &model.LoreSTConfig{Group: "sky, mood", GroupOverride: boolPtr(true)}},
			{ID: 2, Keys: []string{"mood"}, Zone: "search", Enabled: true, Order: 2, STConfig: &model.LoreSTConfig{Group: "mood"}},
			{ID: 3, Keys: []string{"weather"}, Zone: "search", Enabled: true, Order: 3, STConfig: &model.LoreSTConfig{Group: "sky"}},
		}
		res := ScanKeywordsWithOptions(KeywordScanOptions{Branch: branch, Lore: lore})
		if !reflect.DeepEqual(stepIDs(res), []uint64{1}) {
			t.Fatalf("expected entry 1 to eliminate group mates in both groups, got %v", stepIDs(res))
		}
	})
}

func TestWIRecursionControlsAndCycles(t *testing.T) {
	branch := []model.Message{{ID: 1, Role: "user", Content: "start_a"}}
	lore := []model.LoreEntry{
		// Round 0: A matches "start_a", mentions key_b and key_excl and key_delay2.
		{ID: 1, Keys: []string{"start_a"}, Zone: "search", Enabled: true, Order: 1, Content: "mentions key_b key_excl key_delay2 start_a"},
		// Round 1: B matches "key_b", has PreventRecursion so key_blocked should NOT trigger C.
		{ID: 2, Keys: []string{"key_b"}, Zone: "search", Enabled: true, Order: 2, Content: "mentions key_blocked", STConfig: &model.LoreSTConfig{PreventRecursion: boolPtr(true)}},
		// Blocked because B has PreventRecursion: true.
		{ID: 3, Keys: []string{"key_blocked"}, Zone: "search", Enabled: true, Order: 3, Content: "should not activate"},
		// Excluded from recursive buffers even though A contains "key_excl".
		{ID: 4, Keys: []string{"key_excl"}, Zone: "search", Enabled: true, Order: 4, Content: "excluded", STConfig: &model.LoreSTConfig{ExcludeRecursion: boolPtr(true)}},
		// Delayed until round 2, still matches cumulative buffer from A.
		{ID: 5, Keys: []string{"key_delay2"}, Zone: "search", Enabled: true, Order: 5, Content: "delayed-2", STConfig: &model.LoreSTConfig{DelayUntilRecursion: intPtr(2)}},
		// Cycle test: triggers back to A (ID 1) which is already active.
		{ID: 6, Keys: []string{"delayed-2"}, Zone: "search", Enabled: true, Order: 6, Content: "start_a cycle"},
	}

	res := ScanKeywordsWithOptions(KeywordScanOptions{Branch: branch, Lore: lore})
	if !reflect.DeepEqual(stepIDs(res), []uint64{1, 2, 5, 6}) {
		t.Fatalf("got IDs %v, want [1 2 5 6]", stepIDs(res))
	}
}

func TestWITimedEffectsDelayStickyCooldown(t *testing.T) {
	lore := []model.LoreEntry{
		{
			ID: 1, Title: "Delayed", Keys: []string{"key"}, Zone: "search", Enabled: true, Order: 1, Content: "delayed",
			STConfig: &model.LoreSTConfig{Delay: intPtr(3)},
		},
		{
			ID: 2, Title: "StickyCooldown", Keys: []string{"hero"}, Zone: "search", Enabled: true, Order: 2, Content: "sticky-entry",
			STConfig: &model.LoreSTConfig{Sticky: intPtr(2), Cooldown: intPtr(2)},
		},
	}

	makeBranch := func(n int, lastContent string) []model.Message {
		branch := make([]model.Message, n)
		for i := 0; i < n; i++ {
			role := "user"
			if i%2 == 1 {
				role = "assistant"
			}
			content := "filler"
			if i == n-1 {
				content = lastContent
			}
			branch[i] = model.Message{ID: uint64(i + 1), Role: role, Content: model.LongText(content)}
		}
		return branch
	}

	// Floor 1 (branch len 1): blocks Delay=3; "hero" activates ID 2 (Start=1, StickyUntil=3, CooldownUntil=5).
	r1 := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch: makeBranch(1, "key hero"),
		Lore:   lore,
	})
	if !reflect.DeepEqual(stepIDs(r1), []uint64{2}) {
		t.Fatalf("floor 1 got %v, want [2]", stepIDs(r1))
	}
	if r1.NextEffects.Turn != 1 || r1.NextEffects.Entries[2].Start != 1 || r1.NextEffects.Entries[2].StickyUntil != 3 || r1.NextEffects.Entries[2].CooldownUntil != 5 {
		t.Fatalf("floor 1 unexpected effects: %+v", r1.NextEffects)
	}

	// Floor 3 (next user turn, +2 msgs): no "hero", ID 2 stays active via Sticky (3 <= 3); len 3 passes Delay=3.
	r2 := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch:  makeBranch(3, "key"),
		Lore:    lore,
		Effects: &r1.NextEffects,
	})
	if !reflect.DeepEqual(stepIDs(r2), []uint64{1, 2}) {
		t.Fatalf("floor 3 got %v, want [1 2]", stepIDs(r2))
	}
	if r2.NextEffects.Turn != 3 {
		t.Fatalf("floor 3 Turn = %d, want 3", r2.NextEffects.Turn)
	}

	// Floor 5 (+2 msgs): sticky expired (5 > 3), cooldown active (5 <= 5) -> ID 2 skipped even with keyword "hero".
	r3 := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch:  makeBranch(5, "hero"),
		Lore:    lore,
		Effects: &r2.NextEffects,
	})
	if r3.Step != nil {
		t.Fatalf("floor 5 expected cooldown skip, got %v", stepIDs(r3))
	}
	if r3.NextEffects.Turn != 5 {
		t.Fatalf("floor 5 Turn = %d, want 5", r3.NextEffects.Turn)
	}

	// Floor 7 (+2 msgs): cooldown expired (7 > 5) -> ID 2 activates again.
	r4 := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch:  makeBranch(7, "hero"),
		Lore:    lore,
		Effects: &r3.NextEffects,
	})
	if !reflect.DeepEqual(stepIDs(r4), []uint64{2}) {
		t.Fatalf("floor 7 expected reactivation [2], got %v", stepIDs(r4))
	}
	if r4.NextEffects.Turn != 7 || r4.NextEffects.Entries[2].Start != 7 || r4.NextEffects.Entries[2].StickyUntil != 9 || r4.NextEffects.Entries[2].CooldownUntil != 11 {
		t.Fatalf("floor 7 unexpected effects: %+v", r4.NextEffects)
	}
}

func TestWITimedEffectsRegenerateDoesNotAdvance(t *testing.T) {
	lore := []model.LoreEntry{
		{
			ID: 1, Title: "CooldownOnly", Keys: []string{"dragon"}, Zone: "search", Enabled: true, Order: 1, Content: "dragon lore",
			STConfig: &model.LoreSTConfig{Cooldown: intPtr(3)},
		},
	}
	branch := []model.Message{
		{ID: 1, Role: "user", Content: "hi"},
		{ID: 2, Role: "assistant", Content: "hello"},
		{ID: 3, Role: "user", Content: "next"},
		{ID: 4, Role: "assistant", Content: "ok"},
		{ID: 5, Role: "user", Content: "dragon"},
	}

	first := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch: branch,
		Lore:   lore,
	})
	if !reflect.DeepEqual(stepIDs(first), []uint64{1}) {
		t.Fatalf("first scan got %v, want [1]", stepIDs(first))
	}

	// Regenerate at the same floor (len 5) -> must still activate, not blocked by cooldown.
	regen := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch:  branch,
		Lore:    lore,
		Effects: &first.NextEffects,
	})
	if !reflect.DeepEqual(stepIDs(regen), []uint64{1}) {
		t.Fatalf("regenerate scan got %v, want [1] (cooldown must not block same floor)", stepIDs(regen))
	}
}

func TestWITimedEffectsDropsFutureStart(t *testing.T) {
	lore := []model.LoreEntry{
		{
			ID: 1, Title: "StickyFuture", Keys: []string{"comet"}, Zone: "search", Enabled: true, Order: 1, Content: "comet lore",
			STConfig: &model.LoreSTConfig{Sticky: intPtr(3)},
		},
	}
	branch := []model.Message{
		{ID: 1, Role: "user", Content: "1"},
		{ID: 2, Role: "assistant", Content: "2"},
		{ID: 3, Role: "user", Content: "3"},
		{ID: 4, Role: "assistant", Content: "4"},
		{ID: 5, Role: "user", Content: "5"},
		{ID: 6, Role: "assistant", Content: "6"},
		{ID: 7, Role: "user", Content: "no keyword here"},
	}
	futureEffects := WIEffectsState{
		Turn: 9,
		Entries: map[uint64]WIEntryEffect{
			1: {Start: 9, StickyUntil: 12},
		},
	}

	res := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch:  branch,
		Lore:    lore,
		Effects: &futureEffects,
	})
	if res.Step != nil {
		t.Fatalf("expected future-start sticky entry to be dropped, got %v", stepIDs(res))
	}
	if _, ok := res.NextEffects.Entries[1]; ok {
		t.Fatalf("expected NextEffects.Entries to drop entry 1, got %+v", res.NextEffects.Entries)
	}
}

func TestWIStickyRespectsDedupWindow(t *testing.T) {
	lore := []model.LoreEntry{
		{
			ID: 1, Keys: []string{"sigil"}, Zone: "search", Enabled: true, Order: 1, Content: "sigil text",
			STConfig: &model.LoreSTConfig{Sticky: intPtr(2)},
		},
	}
	prevEvents, _ := json.Marshal(llm.ToolEvents{
		Steps: []llm.ToolStep{{
			Calls:   []llm.ToolCall{{ID: "kw_1_1", Name: "lore_read", Input: json.RawMessage(`{"id":1}`)}},
			Results: []llm.ToolResult{{CallID: "kw_1_1", Name: "lore_read", Output: "sigil text"}},
		}},
	})
	branch := []model.Message{
		{ID: 1, Role: "assistant", Content: "old", ToolEvents: model.LongText(prevEvents)},
		{ID: 2, Role: "user", Content: "nothing here"},
	}
	eff := WIEffectsState{Turn: 1, Entries: map[uint64]WIEntryEffect{1: {StickyUntil: 3}}}

	// Already in dedupWindow -> do not duplicate ToolStep.
	resDedup := ScanKeywordsWithOptions(KeywordScanOptions{Branch: branch, DedupWindow: branch, Lore: lore, Effects: &eff})
	if resDedup.Step != nil {
		t.Fatalf("expected sticky deduped when already in dedupWindow, got %v", stepIDs(resDedup))
	}
	if resDedup.NextEffects.Entries[1].StickyUntil != 3 {
		t.Fatalf("expected StickyUntil preserved across deduped turn, got %+v", resDedup.NextEffects)
	}
}

func TestWIIgnoreBudgetBypassesMaxKeywordHits(t *testing.T) {
	branch := []model.Message{{ID: 1, Role: "user", Content: "hitall"}}
	lore := []model.LoreEntry{
		{ID: 1, Keys: []string{"hitall"}, Zone: "search", Enabled: true, Order: 1, Content: "n1"},
		{ID: 2, Keys: []string{"hitall"}, Zone: "search", Enabled: true, Order: 2, Content: "n2"},
		{ID: 3, Keys: []string{"hitall"}, Zone: "search", Enabled: true, Order: 3, Content: "n3"},
		{ID: 4, Keys: []string{"hitall"}, Zone: "search", Enabled: true, Order: 4, Content: "n4"},
		{ID: 5, Keys: []string{"hitall"}, Zone: "search", Enabled: true, Order: 5, Content: "n5"},
		{ID: 6, Keys: []string{"hitall"}, Zone: "search", Enabled: true, Order: 6, Content: "n6-capped"},
		{ID: 7, Keys: []string{"hitall"}, Zone: "search", Enabled: true, Order: 7, Content: "ignore-1", STConfig: &model.LoreSTConfig{IgnoreBudget: boolPtr(true)}},
		{ID: 8, Keys: []string{"hitall"}, Zone: "search", Enabled: true, Order: 0, Content: "ignore-0", STConfig: &model.LoreSTConfig{IgnoreBudget: boolPtr(true)}},
	}

	res := ScanKeywordsWithOptions(KeywordScanOptions{Branch: branch, Lore: lore})
	// ID 8 (ignoreBudget) + IDs 1..5 (5 normal hits) + ID 7 (ignoreBudget); ID 6 capped out.
	if !reflect.DeepEqual(stepIDs(res), []uint64{8, 1, 2, 3, 4, 5, 7}) {
		t.Fatalf("got IDs %v, want [8 1 2 3 4 5 7]", stepIDs(res))
	}
}

func TestRunTurnPersistsWIEffectsInScopedVars(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)
	lore[0].STConfig = &model.LoreSTConfig{Sticky: intPtr(2), Cooldown: intPtr(3)}
	lore[0].Content = "Clocktower secret."

	// Seed unrelated user-visible chat variable to verify wi_effects never touches it.
	if err := st.PutVariables(ctx, "chat", chat.ID, json.RawMessage(`{"keep":"yes"}`)); err != nil {
		t.Fatalf("PutVariables: %v", err)
	}

	userMsg := &model.Message{ChatID: chat.ID, Role: "user", Content: "Visit the clocktower.", Status: "committed"}
	if err := st.AppendMessage(ctx, userMsg); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	branch, _ := st.Branch(ctx, userMsg.ID)

	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 2)
		out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, Text: "We saw the clocktower."}
		out <- llm.Event{Kind: llm.EventDone}
		close(out)
		return out, nil
	}

	RunTurn(ctx, TurnInput{
		Store:       st,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:       fakeRun,
		Chat:        chat,
		Character:   ch,
		Lore:        lore,
		Branch:      branch,
		Target:      conn,
		ParentMsgID: userMsg.ID,
		Model:       "gpt-test",
		Macros:      prompt.Macros{Char: "Alice", User: "Tester"},
	}, func(Event) {})

	raw, rev, err := st.GetScopedVariables(ctx, "wi_effects", chat.ID, "")
	if err != nil {
		t.Fatalf("GetScopedVariables wi_effects: %v", err)
	}
	if rev != 1 {
		t.Fatalf("expected wi_effects revision 1, got %d", rev)
	}
	var saved WIEffectsState
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatalf("unmarshal wi_effects: %v", err)
	}
	eff := saved.Entries[lore[0].ID]
	if saved.Turn != 1 || eff.StickyUntil != 3 || eff.CooldownUntil != 6 {
		t.Fatalf("unexpected persisted wi_effects: %+v", saved)
	}

	chatRaw, err := st.GetVariables(ctx, "chat", chat.ID)
	if err != nil {
		t.Fatalf("GetVariables chat: %v", err)
	}
	if string(chatRaw) != `{"keep":"yes"}` {
		t.Fatalf("chat variables unexpectedly modified: %s", string(chatRaw))
	}
}
