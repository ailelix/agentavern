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

	// Three entry categories: MVURole and Enabled.
	roleByTitle := map[string]model.LoreEntry{}
	for _, e := range entries {
		roleByTitle[e.Title] = e
	}
	if e := roleByTitle["[InitVar]"]; e.MVURole != "initvar" || e.Enabled {
		t.Fatalf("unexpected [InitVar] entry state: %+v", e)
	}
	if e := roleByTitle["[initvar]2"]; e.MVURole != "initvar" || e.Enabled {
		t.Fatalf("unexpected [initvar]2 entry state: %+v", e)
	}
	if e := roleByTitle["变量更新规则"]; e.MVURole != "rule" || e.Enabled {
		t.Fatalf("unexpected rule entry state: %+v", e)
	}
	if e := roleByTitle["变量输出格式"]; e.MVURole != "output_format" || e.Enabled {
		t.Fatalf("unexpected output_format entry state: %+v", e)
	}

	// Rule attached to schema.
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
// never be classified as MVU rule entries (which get disabled).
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
