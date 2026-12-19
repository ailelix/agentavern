package importer

import (
	"context"
	"testing"
)

func TestImportSTConfigStandaloneV2CardAndLorebookV3(t *testing.T) {
	ctx := context.Background()
	im, st, _, _ := setupTestImporter(t)

	// 1. Standalone World Info JSON with bool delayUntilRecursion & extra extensions.
	standaloneJSON := `{
		"name": "Standalone WI",
		"entries": {
			"0": {
				"uid": 11,
				"key": ["phoenix"],
				"comment": "Phoenix",
				"content": "Mythical bird",
				"order": 10,
				"position": 4,
				"depth": 3,
				"role": 0,
				"selective": true,
				"selectiveLogic": 1,
				"probability": 60,
				"useProbability": true,
				"group": "birds",
				"groupOverride": false,
				"groupWeight": 150,
				"scanDepth": 5,
				"caseSensitive": false,
				"matchWholeWords": true,
				"use_regex": false,
				"excludeRecursion": true,
				"preventRecursion": true,
				"delayUntilRecursion": true,
				"sticky": 4,
				"cooldown": 2,
				"delay": 1,
				"triggers": ["normal", "continue"],
				"outletName": "lore_out",
				"ignoreBudget": true,
				"vectorized": false,
				"extensions": {"custom_key": "abc"}
			}
		}
	}`
	res, err := im.ImportFile(ctx, "wi.json", []byte(standaloneJSON))
	if err != nil {
		t.Fatalf("import standalone: %v", err)
	}
	entries, err := st.ListLoreEntries(ctx, res.ID)
	if err != nil || len(entries) != 1 {
		t.Fatalf("ListLoreEntries standalone: %+v err=%v", entries, err)
	}
	sc := entries[0].STConfig
	if sc == nil || sc.Depth == nil || *sc.Depth != 3 || sc.Role == nil || *sc.Role != 0 ||
		sc.Selective == nil || !*sc.Selective || sc.SelectiveLogic == nil || *sc.SelectiveLogic != 1 ||
		sc.Probability == nil || *sc.Probability != 60 || sc.UseProbability == nil || !*sc.UseProbability ||
		sc.Group != "birds" || sc.GroupOverride == nil || *sc.GroupOverride ||
		sc.GroupWeight == nil || *sc.GroupWeight != 150 || sc.ScanDepth == nil || *sc.ScanDepth != 5 ||
		sc.CaseSensitive == nil || *sc.CaseSensitive || sc.MatchWholeWords == nil || !*sc.MatchWholeWords ||
		sc.UseRegex == nil || *sc.UseRegex || sc.ExcludeRecursion == nil || !*sc.ExcludeRecursion ||
		sc.PreventRecursion == nil || !*sc.PreventRecursion || sc.DelayUntilRecursion == nil || *sc.DelayUntilRecursion != 1 ||
		sc.Sticky == nil || *sc.Sticky != 4 || sc.Cooldown == nil || *sc.Cooldown != 2 || sc.Delay == nil || *sc.Delay != 1 ||
		len(sc.Triggers) != 2 || sc.OutletName != "lore_out" || sc.IgnoreBudget == nil || !*sc.IgnoreBudget ||
		sc.Vectorized == nil || *sc.Vectorized || sc.Extra["custom_key"] != "abc" {
		t.Fatalf("unexpected standalone STConfig: %+v", sc)
	}

	// 2. V2 embedded character_book with int delay_until_recursion and false bool.
	cardJSON := `{
		"spec": "chara_card_v2",
		"data": {
			"name": "STConfigCard",
			"first_mes": "Hello",
			"character_book": {
				"name": "Embedded Book",
				"entries": [
					{
						"id": 7,
						"keys": ["guild"],
						"comment": "Guild",
						"content": "Secret guild",
						"insertion_order": 5,
						"extensions": {
							"position": 4,
							"depth": 2,
							"role": 2,
							"selectiveLogic": 3,
							"probability": 40,
							"delay_until_recursion": 3,
							"case_sensitive": true,
							"unknown_ext": 123
						}
					},
					{
						"id": 8,
						"keys": ["inn"],
						"comment": "Inn",
						"content": "Warm inn",
						"insertion_order": 6,
						"extensions": {
							"delayUntilRecursion": false
						}
					}
				]
			}
		}
	}`
	cardRes, err := im.ImportFile(ctx, "card.json", []byte(cardJSON))
	if err != nil {
		t.Fatalf("import card: %v", err)
	}
	ch, err := st.GetCharacter(ctx, cardRes.ID)
	if err != nil || ch.LorebookID == nil {
		t.Fatalf("GetCharacter: %+v err=%v", ch, err)
	}
	cardEntries, err := st.ListLoreEntries(ctx, *ch.LorebookID)
	if err != nil || len(cardEntries) != 2 {
		t.Fatalf("ListLoreEntries card: %+v err=%v", cardEntries, err)
	}
	c0 := cardEntries[0].STConfig
	if c0 == nil || c0.Depth == nil || *c0.Depth != 2 || c0.Role == nil || *c0.Role != 2 ||
		c0.SelectiveLogic == nil || *c0.SelectiveLogic != 3 || c0.Probability == nil || *c0.Probability != 40 ||
		c0.DelayUntilRecursion == nil || *c0.DelayUntilRecursion != 3 || c0.CaseSensitive == nil || !*c0.CaseSensitive ||
		c0.Extra["unknown_ext"] != float64(123) {
		t.Fatalf("unexpected card entry 0 STConfig: %+v", c0)
	}
	if _, hasPos := c0.Extra["position"]; hasPos {
		t.Fatalf("position leaked into Extra: %+v", c0.Extra)
	}
	c1 := cardEntries[1].STConfig
	if c1 == nil || c1.DelayUntilRecursion == nil || *c1.DelayUntilRecursion != 0 {
		t.Fatalf("expected delayUntilRecursion=false -> 0, got %+v", c1)
	}

	// 3. lorebook_v3 envelope.
	v3JSON := `{
		"spec": "lorebook_v3",
		"spec_version": "3.0",
		"data": {
			"name": "V3 Book",
			"entries": [
				{
					"id": 21,
					"keys": ["star"],
					"comment": "Star",
					"content": "Bright star",
					"insertion_order": 1,
					"extensions": {
						"position": 4,
						"depth": 1,
						"sticky": 5,
						"cooldown": 3,
						"group": "sky",
						"group_override": true,
						"ignore_budget": true,
						"v3_ext": {"nested": true}
					}
				}
			]
		}
	}`
	v3Res, err := im.ImportFile(ctx, "v3.json", []byte(v3JSON))
	if err != nil {
		t.Fatalf("import lorebook_v3: %v", err)
	}
	v3Entries, err := st.ListLoreEntries(ctx, v3Res.ID)
	if err != nil || len(v3Entries) != 1 {
		t.Fatalf("ListLoreEntries v3: %+v err=%v", v3Entries, err)
	}
	v3c := v3Entries[0].STConfig
	if v3c == nil || v3c.Depth == nil || *v3c.Depth != 1 || v3c.Sticky == nil || *v3c.Sticky != 5 ||
		v3c.Cooldown == nil || *v3c.Cooldown != 3 || v3c.Group != "sky" ||
		v3c.GroupOverride == nil || !*v3c.GroupOverride || v3c.IgnoreBudget == nil || !*v3c.IgnoreBudget ||
		v3c.Extra["v3_ext"] == nil {
		t.Fatalf("unexpected lorebook_v3 STConfig: %+v", v3c)
	}
}
