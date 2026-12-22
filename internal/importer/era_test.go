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
	if byTitle["ERA 表达式规则"].Enabled {
		t.Fatal("expected ERA 表达式规则 to be disabled")
	}

	// The author's own variable rules must reach the model, pointed at state_patch instead of ERA blocks.
	intent := byTitle["ERA 变量意图说明"]
	wantIntent := eraRuleNote + "\n\n<变量说明>\n- `player.hp`：0到100，受伤时用 state_patch 减少，单楼最多-20。\n- `guild`：新成员登场时用 state_patch 新增完整条目。\n- 正文末尾必须写<小结>一句话</小结>。\n</变量说明>"
	if !intent.Enabled || intent.Content != wantIntent {
		t.Fatalf("ERA 变量意图说明 enabled=%v content:\n%s\nwant:\n%s", intent.Enabled, intent.Content, wantIntent)
	}
	if upd := byTitle["[era_update]更新规则"]; !upd.Enabled || !strings.Contains(upd.Content, "睡一觉加1，用 state_patch 更新") {
		t.Fatalf("[era_update] rules should be kept and converted: enabled=%v %q", upd.Enabled, upd.Content)
	}
	if got := res.Report.ERA.RuleEntries; len(got) != 2 {
		t.Fatalf("RuleEntries = %v, want the two author rule entries", got)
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

func TestConvertERARuleEntry(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"spaces around replaced tags", "用<VariableEdit>整体替换；`x` 用 <VariablePatch> 追加。", eraRuleNote + "\n\n用 state_patch 整体替换；`x` 用 state_patch 追加。"},
		{"literal example blocks stay readable", "示例：\n<VariableEdit>\n{\"hp\":1}\n</VariableEdit>", eraRuleNote + "\n\n示例：\n<VariableEdit>\n{\"hp\":1}\n</VariableEdit>"},
		{"single values keep updating", "体力 {{ERA:player.hp}}，低于20时改<VariableEdit>", eraRuleNote + "\n\n体力 {{ERA:player.hp}}，低于20时改 state_patch"},
		{"wrapped dump removed, wrapper with other text kept", "<a>\n{{ era : $ALLDATA }}\n</a>\n<b>说明 {{ERA-withmeta:$ALLDATA}}</b>", eraRuleNote + "\n\n<b>说明</b>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := convertERARuleEntry(tt.in); got != tt.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tt.want)
			}
		})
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
