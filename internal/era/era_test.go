package era

import (
	"encoding/json"
	"testing"

	"github.com/ailelix/AgenTavern/internal/state"
)

func TestParseCommands(t *testing.T) {
	cases := []struct {
		name       string
		input      string
		wantKinds  []string
		wantBodies []string
		wantIssues []string
	}{
		{
			name:       "single_block_single_object",
			input:      `正文<VariableInsert>{"player":{"hp":100}}</VariableInsert>`,
			wantKinds:  []string{"insert"},
			wantBodies: []string{`{"player":{"hp":100}}`},
		},
		{
			name:       "single_block_two_objects",
			input:      "<VariableInsert>\n{\"a\":1}\n{\"b\":2}\n</VariableInsert>",
			wantKinds:  []string{"insert", "insert"},
			wantBodies: []string{`{"a":1}`, `{"b":2}`},
		},
		{
			name:       "fences_comments_trailing_comma",
			input:      "<VariableInsert>\n```json\n{\n  // 注释\n  \"url\": \"https://example.com\", /* 块注释 */\n  \"hp\": 100,\n}\n```\n</VariableInsert>",
			wantKinds:  []string{"insert"},
			wantBodies: []string{`{"url":"https://example.com","hp":100}`},
		},
		{
			name:       "ignore_thinking_block",
			input:      `<think><VariableEdit>{"player":{"hp":1}}</VariableEdit></think>正文<VariableEdit>{"player":{"hp":90}}</VariableEdit>`,
			wantKinds:  []string{"edit"},
			wantBodies: []string{`{"player":{"hp":90}}`},
		},
		{
			name:       "unclosed_think_masks_to_end",
			input:      `前<VariableInsert>{"a":1}</VariableInsert><thinking><VariableEdit>{"a":2}</VariableEdit>`,
			wantKinds:  []string{"insert"},
			wantBodies: []string{`{"a":1}`},
		},
		{
			name:       "orphan_close_think_masks_from_start",
			input:      `草稿<VariableEdit>{"a":1}</VariableEdit></think>正文<VariableEdit>{"a":2}</VariableEdit>`,
			wantKinds:  []string{"edit"},
			wantBodies: []string{`{"a":2}`},
		},
		{
			name:       "nested_think_tags",
			input:      `<think>外<think>内</think><VariableEdit>{"a":1}</VariableEdit></think><VariableEdit>{"a":2}</VariableEdit>`,
			wantKinds:  []string{"edit"},
			wantBodies: []string{`{"a":2}`},
		},
		{
			name:       "erafcall_unsupported",
			input:      `<EraFCall name="attack">{"target":"slime"}</EraFCall><VariableEdit>{"a":1}</VariableEdit>`,
			wantKinds:  []string{"edit"},
			wantBodies: []string{`{"a":1}`},
			wantIssues: []string{"unsupported"},
		},
		{
			name:       "bad_json_does_not_stop_next_block",
			input:      `<VariableEdit>{not valid json at all !@@#</VariableEdit><VariableEdit>{"a":5}</VariableEdit>`,
			wantKinds:  []string{"edit"},
			wantBodies: []string{`{"a":5}`},
			wantIssues: []string{"parse"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmds, issues := ParseCommands(tc.input)
			if len(cmds) != len(tc.wantKinds) {
				t.Fatalf("got %d cmds (%+v), want %d (issues=%+v)", len(cmds), cmds, len(tc.wantKinds), issues)
			}
			for i := range tc.wantKinds {
				if cmds[i].Kind != tc.wantKinds[i] {
					t.Errorf("cmd[%d].Kind = %q, want %q", i, cmds[i].Kind, tc.wantKinds[i])
				}
				if string(cmds[i].Body) != tc.wantBodies[i] {
					t.Errorf("cmd[%d].Body = %s, want %s", i, cmds[i].Body, tc.wantBodies[i])
				}
			}
			if len(issues) != len(tc.wantIssues) {
				t.Fatalf("got %d issues (%+v), want %d", len(issues), issues, len(tc.wantIssues))
			}
			for i, kind := range tc.wantIssues {
				if issues[i].Kind != kind {
					t.Errorf("issue[%d].Kind = %q, want %q", i, issues[i].Kind, kind)
				}
			}
		})
	}
}

func TestHasCommands(t *testing.T) {
	if HasCommands(`<think><VariableEdit>{"a":1}</VariableEdit></think>hello`) {
		t.Fatal("expected false when command is only inside think tag")
	}
	if !HasCommands(`hello <variableinsert>{"a":1}</variableinsert>`) {
		t.Fatal("expected true for case-insensitive command outside think tag")
	}
	if HasCommands(`plain text`) {
		t.Fatal("expected false for plain text")
	}
}

func TestApplyInsert(t *testing.T) {
	data := state.NewObject()
	sc := state.Schema{Root: &state.Node{Type: "object", Extensible: true}}

	cmds, issues := ParseCommands(`
<VariableInsert>
{
  "guild": {
    "$template": {
      "rank": "Rookie",
      "contribution": 0,
      "$meta": { "updatable": true }
    }
  }
}
</VariableInsert>
<VariableInsert>
{ "guild": { "Alex": { "class": "Warrior" } } }
</VariableInsert>
<VariableInsert>
{ "guild": { "Alex": { "class": "Mage" } } }
</VariableInsert>
<VariableInsert>
{ "sealed": { "a": 1, "$meta": { "unInsertAble": "self" } } }
</VariableInsert>
<VariableInsert>
{ "sealed": { "b": 2 } }
</VariableInsert>`)
	if len(issues) != 0 {
		t.Fatalf("unexpected parse issues: %+v", issues)
	}

	out, outSchema, ops, applyIssues := Apply(data, sc, cmds)
	if len(ops) == 0 {
		t.Fatal("expected applied ops")
	}
	if len(applyIssues) != 2 {
		t.Fatalf("expected 2 issues (existing path + unInsertAble), got %+v", applyIssues)
	}
	if applyIssues[0].Reason != "路径已存在" || applyIssues[0].Path != "guild.Alex.class" {
		t.Errorf("issue[0] = %+v", applyIssues[0])
	}
	if applyIssues[1].Path != "sealed.b" {
		t.Errorf("issue[1] = %+v", applyIssues[1])
	}

	guild, _, err := state.GetAt(out, outSchema, "guild")
	if err != nil {
		t.Fatalf("get guild: %v", err)
	}
	if _, hasTpl := guild.Get("$template"); hasTpl {
		t.Fatal("$template must not remain in data")
	}
	alex, _, err := state.GetAt(out, outSchema, "guild.Alex")
	if err != nil {
		t.Fatalf("get guild.Alex: %v", err)
	}
	if _, hasMeta := alex.Get("$meta"); hasMeta {
		t.Fatal("$meta must not remain in data")
	}
	rank, _ := alex.Get("rank")
	contrib, _ := alex.Get("contribution")
	cls, _ := alex.Get("class")
	if rank == nil || rank.Str != "Rookie" || contrib == nil || contrib.Number != "0" || cls == nil || cls.Str != "Warrior" {
		b, _ := json.Marshal(alex)
		t.Fatalf("unexpected guild.Alex: %s", b)
	}
}

func TestApplyEdit(t *testing.T) {
	raw, _ := state.ParseJSON([]byte(`{
		"player": {"hp": 100, "gold": 10, "weapon": "木棍"},
		"world": {"day": 1, "$meta": {"updatable": false}}
	}`))
	data, sc := ConvertInitial(raw)

	cmds, _ := ParseCommands(`
<VariableEdit>
{ "player": { "hp": "-=10", "gold": "+=25", "missing": 1, "weapon": { "name": "长剑" } } }
</VariableEdit>
<VariableEdit>
{ "player": { "hp": { "$expr": "min(player.hp + 20, 100)" } } }
</VariableEdit>
<VariableEdit>
{ "world": { "day": 2 } }
</VariableEdit>
<VariableEdit>
{ "world": { "day": 3, "$meta": { "updatable": true } } }
</VariableEdit>`)
	out, outSchema, _, issues := Apply(data, sc, cmds)

	hp, _, _ := state.GetAt(out, outSchema, "player.hp")
	gold, _, _ := state.GetAt(out, outSchema, "player.gold")
	day, _, _ := state.GetAt(out, outSchema, "world.day")
	if hp.Number != "90" || gold.Number != "35" || day.Number != "3" {
		b, _ := json.Marshal(out)
		t.Fatalf("unexpected state: %s (issues=%+v)", b, issues)
	}
	// Expect 4 issues: missing, weapon object, $expr, world.day locked.
	if len(issues) != 4 {
		t.Fatalf("expected 4 issues, got %d: %+v", len(issues), issues)
	}
	if issues[0].Reason != "路径不存在" || issues[1].Reason != "路径不存在" {
		t.Errorf("expected 路径不存在 for missing/weapon, got %+v %+v", issues[0], issues[1])
	}
	if issues[2].Reason != "$expr 暂不支持" {
		t.Errorf("expected $expr issue, got %+v", issues[2])
	}
	if issues[3].Path != "world.day" {
		t.Errorf("expected world.day locked issue, got %+v", issues[3])
	}
}

func TestApplyDelete(t *testing.T) {
	t.Run("example1_self", func(t *testing.T) {
		raw, _ := state.ParseJSON([]byte(`{"user":{"name":"Alex","stats":{"str":10},"$meta":{"necessary":"self"}}}`))
		data, sc := ConvertInitial(raw)
		cmds, _ := ParseCommands(`<VariableDelete>{"user":{"stats":{}}}</VariableDelete><VariableDelete>{"user":{}}</VariableDelete>`)
		out, outSchema, _, issues := Apply(data, sc, cmds)
		b, _ := json.Marshal(out)
		if string(b) != `{"user":{"name":"Alex"}}` {
			t.Fatalf("got %s", b)
		}
		if len(issues) != 1 || issues[0].Path != "user" {
			t.Fatalf("expected 1 issue on user, got %+v", issues)
		}
		_ = outSchema
	})

	t.Run("example2_all", func(t *testing.T) {
		raw, _ := state.ParseJSON([]byte(`{"user":{"name":"Alex","stats":{"str":10},"$meta":{"necessary":"all"}}}`))
		data, sc := ConvertInitial(raw)
		cmds, _ := ParseCommands(`<VariableDelete>{"user":{"stats":{}}}</VariableDelete>`)
		out, _, _, issues := Apply(data, sc, cmds)
		b, _ := json.Marshal(out)
		if string(b) != `{"user":{"name":"Alex","stats":{"str":10}}}` {
			t.Fatalf("got %s", b)
		}
		if len(issues) != 1 {
			t.Fatalf("expected 1 issue, got %+v", issues)
		}
	})

	t.Run("example3_unlock_all_same_obj", func(t *testing.T) {
		raw, _ := state.ParseJSON([]byte(`{"user":{"name":"Alex","stats":{"str":10},"$meta":{"necessary":"all"}}}`))
		data, sc := ConvertInitial(raw)
		cmds, _ := ParseCommands(`<VariableDelete>{"user":{"stats":{},"$meta":{"necessary":{}}}}</VariableDelete>`)
		out, _, _, issues := Apply(data, sc, cmds)
		b, _ := json.Marshal(out)
		if string(b) != `{"user":{"name":"Alex"}}` || len(issues) != 0 {
			t.Fatalf("got %s issues=%+v", b, issues)
		}
	})

	t.Run("example4_unlock_children_two_steps", func(t *testing.T) {
		raw, _ := state.ParseJSON([]byte(`{"p":{"hp":1,"mp":2,"$meta":{"necessary":"children"}}}`))
		data, sc := ConvertInitial(raw)
		cmds, _ := ParseCommands(`<VariableDelete>{"p":{"$meta":{"necessary":{}}}}{"p":{"hp":{}}}</VariableDelete>`)
		out, _, _, issues := Apply(data, sc, cmds)
		b, _ := json.Marshal(out)
		if string(b) != `{"p":{"mp":2}}` || len(issues) != 0 {
			t.Fatalf("got %s issues=%+v", b, issues)
		}
	})
}

func TestApplyPatch(t *testing.T) {
	raw, _ := state.ParseJSON([]byte(`{
		"player": {
			"weapon": "木棍",
			"titles": ["新手"],
			"hp": 100,
			"nickname": "小王",
			"flag": false,
			"note": "你好"
		}
	}`))
	data, sc := ConvertInitial(raw)

	cmds, issues := ParseCommands(`<VariablePatch>
[
  { "op": "replace", "path": "/player/weapon", "value": { "name": "长剑", "atk": 12 } },
  { "op": "insert", "path": "/player/titles/-", "value": "屠龙者" },
  { "op": "delta", "path": "/player/hp", "value": -10 },
  { "op": "move", "from": "/player/nickname", "to": "/player/alias" },
  { "op": "toggle", "path": "/player/flag" },
  { "op": "append", "path": "/player/note", "value": "世界" },
  { "op": "test", "path": "/player/hp", "value": 90 }
]
</VariablePatch>`)
	if len(issues) != 0 {
		t.Fatalf("parse issues: %+v", issues)
	}
	out, outSchema, _, applyIssues := Apply(data, sc, cmds)

	wName, _, _ := state.GetAt(out, outSchema, "player.weapon.name")
	titles, _, _ := state.GetAt(out, outSchema, "player.titles")
	hp, _, _ := state.GetAt(out, outSchema, "player.hp")
	alias, _, _ := state.GetAt(out, outSchema, "player.alias")
	_, _, nickErr := state.GetAt(out, outSchema, "player.nickname")
	flag, _, _ := state.GetAt(out, outSchema, "player.flag")
	note, _, _ := state.GetAt(out, outSchema, "player.note")

	if wName == nil || wName.Str != "长剑" {
		t.Fatalf("weapon.name = %+v", wName)
	}
	if len(titles.Array) != 2 || titles.Array[1].Str != "屠龙者" {
		t.Fatalf("titles = %+v", titles)
	}
	if hp.Number != "90" {
		t.Fatalf("hp = %+v", hp)
	}
	if alias == nil || alias.Str != "小王" || nickErr == nil {
		t.Fatalf("move failed: alias=%+v nickErr=%v", alias, nickErr)
	}
	if !flag.Bool {
		t.Fatalf("toggle failed: %+v", flag)
	}
	if note.Str != "你好世界" {
		t.Fatalf("append failed: %+v", note)
	}
	if len(applyIssues) != 1 {
		t.Fatalf("expected 1 issue for unknown test op, got %+v", applyIssues)
	}
}

func TestConvertInitial(t *testing.T) {
	raw, _ := state.ParseJSON([]byte(`{
		"world": {"day": 1, "$meta": {"updatable": false, "necessary": "all"}},
		"guild": {"$template": {"rank": "Rookie", "contribution": 0}},
		"fixed": {"a": 1, "$meta": {"unInsertAble": "self"}},
		"frozen": {"sub": {"b": 2}, "$meta": {"unInsertAble": "all"}}
	}`))
	clean, sc := ConvertInitial(raw)
	b, _ := json.Marshal(clean)
	want := `{"world":{"day":1},"guild":{},"fixed":{"a":1},"frozen":{"sub":{"b":2}}}`
	if string(b) != want {
		t.Fatalf("clean = %s, want %s", b, want)
	}
	if !sc.Root.Extensible {
		t.Fatal("root should default Extensible=true")
	}
	if !sc.Root.Properties["world"].Locked || sc.Root.Properties["world"].NoDelete != "all" {
		t.Fatalf("world schema = %+v", sc.Root.Properties["world"])
	}
	if string(sc.Root.Properties["guild"].Template) != `{"rank":"Rookie","contribution":0}` {
		t.Fatalf("guild template = %s", sc.Root.Properties["guild"].Template)
	}
	if sc.Root.Properties["fixed"].Extensible {
		t.Fatal("fixed should have Extensible=false")
	}
	if sc.Root.Properties["frozen"].Extensible || sc.Root.Properties["frozen"].Properties["sub"].Extensible {
		t.Fatal("frozen and descendants should have Extensible=false")
	}
}
