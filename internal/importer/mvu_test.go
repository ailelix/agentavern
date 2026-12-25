package importer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/importer/st"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

func TestMVUCardSample(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "mvu_card.json"))
	if err != nil {
		t.Fatalf("read mvu_card.json: %v", err)
	}
	card, err := st.ParseCard("mvu_card.json", data)
	if err != nil {
		t.Fatalf("ParseCard: %v", err)
	}

	entries := make([]model.LoreEntry, len(card.CharacterBook.Entries))
	for i, e := range card.CharacterBook.Entries {
		entries[i] = model.LoreEntry{
			SourceUID: e.SourceUID,
			Title:     e.Title,
			Content:   e.Content,
			Constant:  e.Constant,
			Enabled:   e.Enabled,
			Zone:      st.ZoneOf(e),
			Order:     e.Order,
		}
	}
	regexRes, err := st.ParseRegexScripts(card.Extensions["regex_scripts"])
	if err != nil {
		t.Fatalf("ParseRegexScripts: %v", err)
	}
	regexes := make([]model.RegexScript, len(regexRes.Scripts))
	for i, r := range regexRes.Scripts {
		regexes[i] = model.RegexScript{
			Name:          r.Name,
			FindRegex:     r.FindRegex,
			ReplaceString: r.ReplaceString,
			Placement:     r.Placement,
			DisplayOnly:   r.DisplayOnly,
			Disabled:      r.Disabled,
		}
	}

	res := processCardMVU(card, entries, regexes)
	if res.MVUReport == nil {
		t.Fatalf("expected MVUReport to be non-nil")
	}

	// Signals
	for _, wantSig := range []string{"lore_initvar_title", "update_variable_syntax", "mvu_script_reference"} {
		if !slices.Contains(res.MVUReport.Signals, wantSig) {
			t.Fatalf("missing expected signal %q in %v", wantSig, res.MVUReport.Signals)
		}
	}

	// Merged initial value preserves tuples and key order.
	if res.StateTemplate == nil {
		t.Fatalf("expected StateTemplate to be non-nil")
	}
	var ordered state.OrderedValue
	if err := json.Unmarshal([]byte(res.StateTemplate.Initial), &ordered); err != nil {
		t.Fatalf("unmarshal StateTemplate.Initial: %v", err)
	}
	var keys []string
	for _, f := range ordered.Fields {
		keys = append(keys, f.Key)
	}
	wantKeys := []string{"日期", "好感度", "背包", "状态", "备注"}
	if !slices.Equal(keys, wantKeys) {
		t.Fatalf("merged key order = %v, want %v", keys, wantKeys)
	}
	favVal, ok := ordered.Get("好感度")
	if !ok || favVal.Kind != state.KindArray || len(favVal.Array) != 2 || favVal.Array[0].Number != "10" {
		t.Fatalf("tuple not preserved for 好感度: %+v", favVal)
	}
	statusObj, _ := ordered.Get("状态")
	if _, ok := statusObj.Get("心情"); !ok {
		t.Fatalf("expected YAML [initvar]2 key 心情 merged into 状态")
	}

	// Greeting overrides: 2 PatchOps and <UpdateVariable> stripped from greeting text.
	ops := res.StateTemplate.GreetingOverrides[1]
	if len(ops) != 2 {
		t.Fatalf("expected 2 greeting override ops, got %d (%+v)", len(ops), ops)
	}
	if ops[0].Op != "set" || ops[0].Path != "好感度" || string(ops[0].Value) != "20" {
		t.Fatalf("unexpected ops[0]: %+v", ops[0])
	}
	if ops[1].Op != "set" || ops[1].Path != "日期" || string(ops[1].Value) != `"03月16日"` {
		t.Fatalf("unexpected ops[1]: %+v", ops[1])
	}
	if strings.Contains(card.AltGreetings[0], "<UpdateVariable>") {
		t.Fatalf("expected <UpdateVariable> stripped from AltGreetings[0]: %q", card.AltGreetings[0])
	}

	// Three entry categories: MVURole preserved with original Enabled untouched (lossless import).
	roleByTitle := map[string]model.LoreEntry{}
	for _, e := range entries {
		roleByTitle[e.Title] = e
	}
	if e := roleByTitle["[InitVar]"]; e.MVURole != "initvar" || e.Enabled {
		t.Fatalf("unexpected [InitVar] entry state: %+v", e)
	}
	if e := roleByTitle["[initvar]2"]; e.MVURole != "initvar" || !e.Enabled {
		t.Fatalf("unexpected [initvar]2 entry state (must preserve enabled=true): %+v", e)
	}
	if e := roleByTitle["变量更新规则"]; e.MVURole != "rule" || !e.Enabled {
		t.Fatalf("unexpected rule entry state (must preserve enabled=true): %+v", e)
	}
	if e := roleByTitle["变量输出格式"]; e.MVURole != "output_format" || !e.Enabled {
		t.Fatalf("unexpected output_format entry state (must preserve enabled=true): %+v", e)
	}

	// Rule attached to matching child schema node, NOT dumped into root.Rule.
	if res.StateTemplate.Schema.Root.Rule != "" {
		t.Fatalf("expected root.Rule empty (live projection from lore_entries), got %q", res.StateTemplate.Schema.Root.Rule)
	}
	if res.StateTemplate.Schema.Root.Properties["好感度"].Rule == "" {
		t.Fatalf("expected rule text attached to 好感度 schema node")
	}

	// Card scripts flags.
	if len(res.CardScripts) != 1 || !res.CardScripts[0].IsMVUBundle || res.CardScripts[0].IsMVUZod {
		t.Fatalf("unexpected CardScripts: %+v", res.CardScripts)
	}

	// FooterWidget.
	if res.FooterWidget != "<StatusPlaceHolderImpl/>" {
		t.Fatalf("FooterWidget = %q, want <StatusPlaceHolderImpl/>", res.FooterWidget)
	}
}

// Script classification: a zod schema script that chains across lines and
// imports from ".../mvu_zod.js" must be IsMVUZod (not the bundle), and a plain
// script that only uses Mvu must stay runnable. Shapes mirror real cards.
func TestMVUScriptClassification(t *testing.T) {
	scripts := []map[string]any{
		{"name": "MVU", "enabled": true, "content": "import'https://testingcf.jsdelivr.net/gh/MagicalAstrogy/MagVarUpdate/artifact/bundle.js';"},
		{"name": "schema", "enabled": true, "content": "import { registerMvuSchema } from 'https://example.invalid/util/mvu_zod.js';\nconst S = z\n  .object({ a: z.coerce.number().prefault(0) })\n  .prefault({});\n$(() => registerMvuSchema(S));"},
		{"name": "panel", "enabled": true, "content": "eventOn(Mvu.events.VARIABLE_UPDATE_ENDED, () => console.log(Mvu.getMvuData({type: 'message'})));"},
	}
	th, _ := json.Marshal(map[string]any{"scripts": scripts})
	card := &st.Card{Name: "c", Extensions: map[string]json.RawMessage{"tavern_helper": th}}

	res := processCardMVU(card, nil, nil)
	got := map[string][2]bool{}
	for _, sc := range res.CardScripts {
		got[sc.Name] = [2]bool{sc.IsMVUBundle, sc.IsMVUZod}
	}
	want := map[string][2]bool{"MVU": {true, false}, "schema": {false, true}, "panel": {false, false}}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s: (bundle, zod) = %v, want %v", name, got[name], w)
		}
	}
}

// Persona/world entries mention character names and words like 变化 but must
// never be classified as MVU rule entries.
func TestLooksLikeRuleIsConservative(t *testing.T) {
	paths := []string{"好感度", "冠红", "冠红.好感度"}
	cases := []struct {
		title, content string
		want           bool
	}{
		{"变量更新规则", "好感度每次互动变化 -5~+8，范围 0~100。", true},
		{"[mvu_update]规则", "冠红.好感度 每次亲密互动后上升", true},
		{"世界观", "冠红的心情会随季节变化，好感度高时更主动。", false},
		{"冠红_性格调色盘", "<% if (getvar('stat_data.冠红.好感度') > 50) { %>更主动<% } %>，性格随好感度变化", false},
		{"变量说明", "<%- getvar('stat_data') %> 每次更新", false},
	}
	for _, c := range cases {
		if got := looksLikeRule(c.title, c.content, paths); got != c.want {
			t.Errorf("looksLikeRule(%q) = %v, want %v", c.title, got, c.want)
		}
	}
}

func TestDetectFooterWidget(t *testing.T) {
	rule := func(find string) model.RegexScript {
		return model.RegexScript{FindRegex: find, Placement: []int{2}}
	}
	standard := rule(`/<StatusPlaceHolderImpl\s*\/>/g`)
	panel := rule(`/<MxUserSetupPanel\s*\/>/g`)

	tests := []struct {
		name    string
		card    *st.Card
		regexes []model.RegexScript
		want    string
	}{
		{
			name:    "standard tag need not occur in card text",
			card:    &st.Card{SystemPrompt: "使用 stat_data 输出状态"},
			regexes: []model.RegexScript{standard},
			want:    "<StatusPlaceHolderImpl/>",
		},
		{
			name:    "ordinary tag in model instructions",
			card:    &st.Card{Description: "stat_data", PostHistoryInstructions: "结尾输出 <PartyStatus/>"},
			regexes: []model.RegexScript{rule(`/<PartyStatus\s*\/>/g`)},
			want:    "<PartyStatus/>",
		},
		{
			name:    "greeting-only setup panel is excluded",
			card:    &st.Card{SystemPrompt: "stat_data", FirstMes: "<MxUserSetupPanel/>"},
			regexes: []model.RegexScript{panel},
		},
		{
			name:    "standard tag wins over earlier candidates",
			card:    &st.Card{SystemPrompt: "stat_data", FirstMes: "<MxUserSetupPanel/>"},
			regexes: []model.RegexScript{panel, standard},
			want:    "<StatusPlaceHolderImpl/>",
		},
		{
			name:    "non-MVU card keeps a tag the model is told to output",
			card:    &st.Card{SystemPrompt: "output <StatusPlaceHolderImpl/>"},
			regexes: []model.RegexScript{standard},
			want:    "<StatusPlaceHolderImpl/>",
		},
		{
			name:    "non-MVU card needs the standard tag in its text",
			card:    &st.Card{Description: "plain card"},
			regexes: []model.RegexScript{standard},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := processCardMVU(tt.card, nil, tt.regexes).FooterWidget; got != tt.want {
				t.Fatalf("FooterWidget = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMVUGreetingJSONPatch(t *testing.T) {
	entries := []model.LoreEntry{{Title: "[InitVar]", Content: `{
		"计数": [1, "counter"],
		"列表": ["a", "b", "c", "$__META_EXTENSIBLE__$"],
		"容器": {
			"$meta": {"extensible": true},
			"源/项~旧": 7,
			"废弃": "x",
			"待删": true
		}
	}`}}
	card := &st.Card{FirstMes: `补丁开局
<UpdateVariable>
<Analysis>
这些说明不参与解析：_.set(残缺
</Analysis>
<JSONPatch>[
  {"op":"replace","path":"/计数","value":3},
  {"op":"delta","path":"/计数","value":2},
  {"op":"add","path":"/列表/1","value":"X"},
  {"op":"insert","path":"/列表/-","value":"Y"},
  {"op":"remove","path":"/容器/废弃"},
  {"op":"move","from":"/容器/源~1项~0旧","path":"/容器/目标~1项~0新"}
]</JSONPatch>
_.insert('列表', 'Z');
_.delete('容器', '待删');
_.move('容器["目标/项~新"]', '容器.终值');
</UpdateVariable>`}

	res := processCardMVU(card, entries, nil)
	if len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", res.Warnings)
	}
	data, schema := applyImportedGreeting(t, res, 0)

	count, _, err := state.GetAt(data, schema, "计数")
	if err != nil || count.Kind != state.KindNumber || count.Number != "5" {
		t.Fatalf("count = %+v, err = %v; want 5", count, err)
	}
	rawCount, _ := data.Get("计数")
	if len(rawCount.Array) != 2 || rawCount.Array[1].Str != "counter" {
		t.Fatalf("described tuple was not preserved: %+v", rawCount)
	}
	list, _, err := state.GetAt(data, schema, "列表")
	if err != nil {
		t.Fatal(err)
	}
	var items []string
	for _, item := range list.Array {
		items = append(items, item.Str)
	}
	if want := []string{"a", "X", "b", "c", "Y", "Z"}; !slices.Equal(items, want) {
		t.Fatalf("list = %v, want %v", items, want)
	}
	container, _, err := state.GetAt(data, schema, "容器")
	if err != nil {
		t.Fatal(err)
	}
	for _, removed := range []string{"源/项~旧", "目标/项~新", "废弃", "待删"} {
		if _, exists := container.Get(removed); exists {
			t.Errorf("key %q should have been removed", removed)
		}
	}
	moved, ok := container.Get("终值")
	if !ok || moved.Kind != state.KindNumber || moved.Number != "7" {
		t.Fatalf("moved value = %+v, present = %v; want 7", moved, ok)
	}
	if card.FirstMes != "补丁开局" {
		t.Fatalf("greeting = %q, want only narrative", card.FirstMes)
	}
}

func TestMVUGreetingCommandStringsPreserveTagText(t *testing.T) {
	const value = `<Analysis>分析文字</Analysis> <JSONPatch>[{"op":"replace","path":"/文本","value":"错误"}]</JSONPatch> <initvar>文本: 错误</initvar>`
	entries := []model.LoreEntry{{Title: "[InitVar]", Content: `{"文本":"原值"}`}}
	card := &st.Card{FirstMes: `<UpdateVariable>
_.set('文本', '` + value + `');
</UpdateVariable>`}

	res := processCardMVU(card, entries, nil)
	if len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", res.Warnings)
	}
	data, schema := applyImportedGreeting(t, res, 0)
	text, _, err := state.GetAt(data, schema, "文本")
	if err != nil || text.Kind != state.KindString || text.Str != value {
		t.Fatalf("text = %+v, err = %v; want literal %q", text, err, value)
	}
}

func TestMVUGreetingInitVar(t *testing.T) {
	entries := []model.LoreEntry{{Title: "[InitVar]", Content: `角色:
  状态:
    生命: [10, "health"]
    心情: 平静
  背包: [地图, 水壶, 绳索]
不变: true
`}}
	card := &st.Card{
		FirstMes: `YAML 开局
<initvar>
角色:
  状态:
    生命: 20
  称号: 新手
资料:
  启用: true
</initvar>`,
		AltGreetings: []string{`JSON 开局
<initvar>{"角色":{"状态":{"心情":"振奋"}},"计数":2}</initvar>`},
	}

	res := processCardMVU(card, entries, nil)
	if len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", res.Warnings)
	}
	for _, greeting := range []int{0, 1} {
		data, schema := applyImportedGreeting(t, res, greeting)
		hp, _, err := state.GetAt(data, schema, "角色.状态.生命")
		if err != nil {
			t.Fatal(err)
		}
		mood, _, err := state.GetAt(data, schema, "角色.状态.心情")
		if err != nil {
			t.Fatal(err)
		}
		if greeting == 0 {
			if hp.Number != "20" || mood.Str != "平静" {
				t.Fatalf("YAML override left hp=%v mood=%q", hp.Number, mood.Str)
			}
			if _, exists := data.Get("不变"); !exists {
				t.Fatal("deep merge removed an unrelated root key")
			}
			if inventory, _, err := state.GetAt(data, schema, "角色.背包"); err != nil || len(inventory.Array) != 3 {
				t.Fatalf("inventory was not preserved: %+v, %v", inventory, err)
			}
			title, _, err := state.GetAt(data, schema, "角色.称号")
			if err != nil || title.Str != "新手" {
				t.Fatalf("new nested title = %+v, %v", title, err)
			}
			enabled, _, err := state.GetAt(data, schema, "资料.启用")
			if err != nil || !enabled.Bool {
				t.Fatalf("new object was not merged: %+v, %v", enabled, err)
			}
		} else {
			if hp.Number != "10" || mood.Str != "振奋" {
				t.Fatalf("JSON override left hp=%v mood=%q", hp.Number, mood.Str)
			}
			count, _, err := state.GetAt(data, schema, "计数")
			if err != nil || count.Number != "2" {
				t.Fatalf("new JSON count = %+v, %v", count, err)
			}
			if _, _, err := state.GetAt(data, schema, "角色.称号"); err == nil {
				t.Fatal("one greeting's initvar leaked into another greeting")
			}
		}
	}
	if card.FirstMes != "YAML 开局" || card.AltGreetings[0] != "JSON 开局" {
		t.Fatalf("initvar blocks not stripped: %q / %q", card.FirstMes, card.AltGreetings[0])
	}
}

func applyImportedGreeting(t *testing.T, res mvuResult, greeting int) (*state.OrderedValue, state.Schema) {
	t.Helper()
	if res.StateTemplate == nil {
		t.Fatal("StateTemplate is nil")
	}
	data, err := state.ParseJSON([]byte(res.StateTemplate.Initial))
	if err != nil {
		t.Fatalf("parse initial state: %v", err)
	}
	data, schema, results := state.Apply(data, res.StateTemplate.Schema, res.StateTemplate.GreetingOverrides[greeting])
	for _, result := range results {
		if !result.OK {
			t.Fatalf("greeting %d override %+v failed: %s", greeting, result.Op, result.Message)
		}
	}
	return data, schema
}

func TestParseMVUReplyOps(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		wantCount int
		wantOps   []string
	}{
		{
			name:      "update variable block with set and add",
			text:      "Reply.\n<UpdateVariable>\n_.set('a.b', 1);\n_.add('c', 2);\n</UpdateVariable>",
			wantCount: 2,
			wantOps:   []string{"set", "add"},
		},
		{
			name:      "ignores update variable inside think blocks",
			text:      "<think>\n<UpdateVariable>_.set('bad', 1);</UpdateVariable>\n</think>\n<reasoning><UpdateVariable>_.set('bad2', 2);</UpdateVariable></reasoning>\nHello.\n<UpdateVariable>_.set('good', 3);</UpdateVariable>",
			wantCount: 1,
			wantOps:   []string{"set"},
		},
		{
			name:      "ignores unclosed think block to end",
			text:      "Hi.<analysis>unclosed <UpdateVariable>_.set('bad', 1);</UpdateVariable>",
			wantCount: 0,
		},
		{
			name:      "standalone json patch block",
			text:      `Done.\n<JSONPatch>[{"op":"replace","path":"/a/b","value":3}]</JSONPatch>`,
			wantCount: 1,
			wantOps:   []string{"set"},
		},
		{
			name:      "recognizes insert and delete aliases",
			text:      "<UpdateVariable>\n_.insert('items', 'k', 'v');\n_.delete('old');\n</UpdateVariable>",
			wantCount: 2,
			wantOps:   []string{"assign", "remove"},
		},
		{
			name:      "preserves appearance order across UpdateVariable and JSONPatch",
			text:      `<UpdateVariable>_.set('first', 1);</UpdateVariable><JSONPatch>[{"op":"delta","path":"/second","value":2}]</JSONPatch>`,
			wantCount: 2,
			wantOps:   []string{"set", "add"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ops, warns := ParseMVUReplyOps(tc.text)
			if len(ops) != tc.wantCount {
				t.Fatalf("len(ops) = %d, want %d (ops=%+v, warns=%v)", len(ops), tc.wantCount, ops, warns)
			}
			for i, wantOp := range tc.wantOps {
				if ops[i].Op != wantOp {
					t.Fatalf("ops[%d].Op = %q, want %q", i, ops[i].Op, wantOp)
				}
			}
		})
	}
}

func TestMVULosslessImportRegression(t *testing.T) {
	hybridRule := "---\n变量更新规则:\n  金钱:\n    check: 仅在 <JSONPatch> 中更新金钱变化。\n  名望:\n    check: 按剧情增减名望。"
	outputFmt := "---\n变量输出格式:\n  rule:\n    - you must output the update analysis\n    - <UpdateVariable><JSONPatch>[]</JSONPatch></UpdateVariable>"
	gameplay := "<rule_打脸与装逼机制>\n有真实冲突时触发；在 <UpdateVariable> 中同步名望变化。"
	disabledDLCRule := "---\n变量更新规则:\n  金钱:\n    check: 可选高难DLC规则，不应写入 schema。"

	entries := []model.LoreEntry{
		{SourceUID: 1, Title: "[InitVar]初始变量", Content: "金钱: 100\n名望: 0", Enabled: true},
		{SourceUID: 2, Title: "[mvu_update]变量更新规则", Content: hybridRule, Enabled: true},
		{SourceUID: 3, Title: "[mvu_update]变量输出格式", Content: outputFmt, Enabled: true},
		{SourceUID: 4, Title: "打脸与装逼机制", Content: gameplay, Enabled: true},
		{SourceUID: 5, Title: "[mvu_update]DLC变量规则", Content: disabledDLCRule, Enabled: false},
	}
	origContents := map[int]string{}
	origEnabled := map[int]bool{}
	for _, e := range entries {
		origContents[e.SourceUID] = e.Content
		origEnabled[e.SourceUID] = e.Enabled
	}

	card := &st.Card{Name: "万界神豪回归测试"}
	res := processCardMVU(card, entries, nil)
	if res.MVUReport == nil || res.StateTemplate == nil {
		t.Fatalf("expected MVUReport and StateTemplate, got %+v", res)
	}

	wantRoles := map[int]string{
		1: "initvar",
		2: "rule",
		3: "output_format",
		4: "",
		5: "rule",
	}
	for _, e := range entries {
		if e.Enabled != origEnabled[e.SourceUID] {
			t.Errorf("uid %d (%q) Enabled mutated: got %v, want %v", e.SourceUID, e.Title, e.Enabled, origEnabled[e.SourceUID])
		}
		if e.Content != origContents[e.SourceUID] {
			t.Errorf("uid %d (%q) Content mutated", e.SourceUID, e.Title)
		}
		if e.MVURole != wantRoles[e.SourceUID] {
			t.Errorf("uid %d (%q) MVURole = %q, want %q", e.SourceUID, e.Title, e.MVURole, wantRoles[e.SourceUID])
		}
	}

	// Root rule must NOT contain statically dumped lore entries.
	if res.StateTemplate.Schema.Root.Rule != "" {
		t.Fatalf("expected empty schema.Root.Rule, got %q", res.StateTemplate.Schema.Root.Rule)
	}
	// Enabled rule attaches to matching child node; disabled DLC rule must NOT attach.
	moneyRule := res.StateTemplate.Schema.Root.Properties["金钱"].Rule
	if !strings.Contains(moneyRule, "金钱") {
		t.Fatalf("expected enabled rule attached to 金钱 node, got %q", moneyRule)
	}
	if strings.Contains(moneyRule, "可选高难DLC规则") {
		t.Fatalf("disabled DLC rule leaked into 金钱 node rule: %q", moneyRule)
	}
}
