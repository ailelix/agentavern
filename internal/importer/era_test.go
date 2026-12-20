package importer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

func TestERACardSample(t *testing.T) {
	im, stStore, _, _ := setupTestImporter(t)
	raw, err := os.ReadFile(filepath.Join("testdata", "era_sample.json"))
	if err != nil {
		t.Fatalf("read era_sample.json: %v", err)
	}
	res, err := im.ImportFile(t.Context(), "era_sample.json", raw)
	if err != nil {
		t.Fatalf("ImportFile: %v", err)
	}
	if res.Report.ERA == nil {
		t.Fatalf("expected Report.ERA to be non-nil")
	}
	if len(res.Report.ERA.Signals) < 3 {
		t.Fatalf("expected 3 ERA signals, got %v", res.Report.ERA.Signals)
	}

	ch, err := stStore.GetCharacter(t.Context(), res.ID)
	if err != nil {
		t.Fatalf("GetCharacter: %v", err)
	}
	if ch.FooterWidget != "<StatusPlaceHolderImpl/>" {
		t.Fatalf("FooterWidget = %q, want <StatusPlaceHolderImpl/>", ch.FooterWidget)
	}
	if strings.Contains(ch.FirstMes, "<VariableInsert>") {
		t.Fatalf("first_mes should strip <VariableInsert>: %s", ch.FirstMes)
	}
	if len(ch.AltGreetings) == 0 || strings.Contains(ch.AltGreetings[0], "<VariableInsert>") {
		t.Fatalf("alt greeting should strip <VariableInsert>: %+v", ch.AltGreetings)
	}

	tpl, err := stStore.GetStateTemplate(t.Context(), ch.ID)
	if err != nil {
		t.Fatalf("GetStateTemplate: %v", err)
	}
	if strings.Contains(string(tpl.Initial), "$template") || strings.Contains(string(tpl.Initial), "$meta") {
		t.Fatalf("initial state must not contain $template or $meta: %s", tpl.Initial)
	}
	initVal, err := state.ParseJSON([]byte(tpl.Initial))
	if err != nil {
		t.Fatalf("ParseJSON(tpl.Initial): %v", err)
	}
	hp, _, err := state.GetAt(initVal, tpl.Schema, "player.hp")
	if err != nil || hp.Number != "100" {
		t.Fatalf("player.hp = %+v err=%v", hp, err)
	}
	worldNode := tpl.Schema.Root.Properties["world"]
	if worldNode == nil || !worldNode.Locked {
		t.Fatalf("expected world node Locked, got %+v", worldNode)
	}

	ops, ok := tpl.GreetingOverrides[1]
	if !ok || len(ops) == 0 {
		t.Fatalf("expected GreetingOverrides[1], got %+v", tpl.GreetingOverrides)
	}
	altData, altSchema, _ := state.Apply(initVal, tpl.Schema, ops)
	gold, _, err := state.GetAt(altData, altSchema, "player.gold")
	if err != nil || gold.Number != "50" {
		t.Fatalf("alt greeting player.gold = %+v err=%v", gold, err)
	}
	_ = json.Valid([]byte(tpl.Initial))

	entries, err := stStore.ListLoreEntries(t.Context(), *ch.LorebookID)
	if err != nil {
		t.Fatalf("ListLoreEntries: %v", err)
	}
	byTitle := map[string]model.LoreEntry{}
	for _, e := range entries {
		byTitle[e.Title] = e
	}
	if byTitle["ERA 变量操作规则"].Enabled {
		t.Fatal("expected ERA 变量操作规则 to be disabled")
	}
	if byTitle["[era_update]更新规则"].Enabled {
		t.Fatal("expected [era_update]更新规则 to be disabled")
	}
	if !byTitle["状态说明"].Enabled {
		t.Fatal("expected 状态说明 to stay enabled")
	}

	scripts, err := stStore.ListCardScripts(t.Context(), ch.ID)
	if err != nil {
		t.Fatalf("ListCardScripts: %v", err)
	}
	if len(scripts) != 1 || !scripts[0].IsERABundle {
		t.Fatalf("expected ERA-Heron script IsERABundle=true, got %+v", scripts)
	}
}

func TestERAAndMVUPrefersMVU(t *testing.T) {
	im, _, _, _ := setupTestImporter(t)
	raw := []byte(`{
		"spec": "chara_card_v2",
		"spec_version": "2.0",
		"data": {
			"name": "Dual",
			"first_mes": "hi <VariableInsert>{\"a\":1}</VariableInsert>",
			"character_book": {
				"entries": [
					{"id": 1, "comment": "[InitVar]", "content": "x: 1", "enabled": true, "keys": []}
				]
			},
			"extensions": {
				"tavern_helper": {
					"scripts": [
						{"id": "1", "name": "MagVarUpdate", "content": "import 'MagVarUpdate';", "enabled": true},
						{"id": "2", "name": "ERA-Heron", "content": "import 'Bailuci/ERA-Heron';", "enabled": true}
					]
				}
			}
		}
	}`)
	res, err := im.ImportFile(t.Context(), "dual.json", raw)
	if err != nil {
		t.Fatalf("ImportFile: %v", err)
	}
	if res.Report.MVU == nil {
		t.Fatal("expected MVU report when both MVU and ERA signals exist")
	}
	if res.Report.ERA != nil {
		t.Fatal("expected ERA report to be nil when MVU takes precedence")
	}
	foundWarn := false
	for _, w := range res.Report.Warnings {
		if strings.Contains(w, "同时检测到 MVU 和 ERA") {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Fatalf("expected conflict warning, got %v", res.Report.Warnings)
	}
}
