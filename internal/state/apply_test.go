package state

import (
	"encoding/json"
	"testing"
)

func TestApplyTable(t *testing.T) {
	initialInput := `{
		"$meta": {
			"extensible": false,
			"required": ["好感度"]
		},
		"理": {
			"$meta": { "extensible": false },
			"好感度": [30, "好感度描述"],
			"心情": ["平静", "心情描述"]
		},
		"好感度": [10, "总好感"],
		"标签": "日常",
		"背包": [["笔记本", "$__META_EXTENSIBLE__$"], "随身物品"],
		"扩展区": {
			"$meta": {
				"extensible": true,
				"required": ["核心"],
				"template": { "hp": 100, "tag": "new" }
			},
			"核心": "不能删"
		}
	}`
	rawVal, err := ParseMVUData(initialInput)
	if err != nil {
		t.Fatalf("ParseMVUData: %v", err)
	}
	cleanData, schema, err := FromMVU(rawVal)
	if err != nil {
		t.Fatalf("FromMVU: %v", err)
	}

	cases := []struct {
		name   string
		ops    []PatchOp
		wantOK []bool
		check  func(t *testing.T, out *OrderedValue, outSchema Schema)
	}{
		{
			name: "set_tuple_keeps_description",
			ops: []PatchOp{
				{Op: "set", Path: "理.心情", Value: json.RawMessage(`"开心"`)},
			},
			wantOK: []bool{true},
			check: func(t *testing.T, out *OrderedValue, _ Schema) {
				v, _, err := GetAt(out, schema, "理.心情")
				if err != nil || v.Str != "开心" {
					t.Fatalf("got %+v err=%v, want 开心", v, err)
				}
				ri, _ := out.Get("理")
				mood, _ := ri.Get("心情")
				if len(mood.Array) != 2 || mood.Array[1].Str != "心情描述" {
					t.Fatalf("tuple description lost: %+v", mood)
				}
			},
		},
		{
			name: "set_plain_and_numeric_string_coercion",
			ops: []PatchOp{
				{Op: "set", Path: "标签", Value: json.RawMessage(`"冒险"`)},
				{Op: "set", Path: "理.好感度", Value: json.RawMessage(`"42"`)},
			},
			wantOK: []bool{true, true},
			check: func(t *testing.T, out *OrderedValue, _ Schema) {
				tag, _, _ := GetAt(out, schema, "标签")
				fav, _, _ := GetAt(out, schema, "理.好感度")
				if tag.Str != "冒险" || fav.Kind != KindNumber || fav.Number != "42" {
					t.Fatalf("unexpected values: tag=%+v fav=%+v", tag, fav)
				}
			},
		},
		{
			name: "type_mismatch_rejected",
			ops: []PatchOp{
				{Op: "set", Path: "理.好感度", Value: json.RawMessage(`"not_a_num"`)},
			},
			wantOK: []bool{false},
		},
		{
			name: "missing_path_non_extensible_vs_extensible",
			ops: []PatchOp{
				{Op: "set", Path: "理.新属性", Value: json.RawMessage(`1`)},
				{Op: "set", Path: "扩展区.新键", Value: json.RawMessage(`123`)},
			},
			wantOK: []bool{false, true},
			check: func(t *testing.T, out *OrderedValue, outSchema Schema) {
				v, node, err := GetAt(out, outSchema, "扩展区.新键")
				if err != nil || v.Number != "123" || node == nil || node.Type != "number" {
					t.Fatalf("expected inferred schema for new key: v=%+v node=%+v err=%v", v, node, err)
				}
			},
		},
		{
			name: "add_numeric",
			ops: []PatchOp{
				{Op: "add", Path: "理.好感度", Value: json.RawMessage(`-5`)},
			},
			wantOK: []bool{true},
			check: func(t *testing.T, out *OrderedValue, _ Schema) {
				v, _, _ := GetAt(out, schema, "理.好感度")
				if v.Number != "25" {
					t.Fatalf("expected 25, got %s", v.Number)
				}
			},
		},
		{
			name: "assign_extensible_nonextensible_and_template",
			ops: []PatchOp{
				{Op: "assign", Path: "理", Key: json.RawMessage(`"k"`), Value: json.RawMessage(`1`)},
				{Op: "assign", Path: "背包", Value: json.RawMessage(`"药水"`)},
				{Op: "assign", Path: "扩展区", Key: json.RawMessage(`"队友"`), Value: json.RawMessage(`{"hp":80}`)},
			},
			wantOK: []bool{false, true, true},
			check: func(t *testing.T, out *OrderedValue, outSchema Schema) {
				bag, _, _ := GetAt(out, outSchema, "背包")
				if len(bag.Array) != 2 || bag.Array[1].Str != "药水" {
					t.Fatalf("expected 药水 appended to 背包: %+v", bag)
				}
				ally, _, _ := GetAt(out, outSchema, "扩展区.队友")
				hp, _ := ally.Get("hp")
				tag, _ := ally.Get("tag")
				if hp.Number != "80" || tag.Str != "new" {
					t.Fatalf("expected template merge with value override: %+v", ally)
				}
			},
		},
		{
			name: "remove_required_and_array_by_value_and_index",
			ops: []PatchOp{
				{Op: "remove", Path: "扩展区.核心"},
				{Op: "assign", Path: "背包", Value: json.RawMessage(`"剑"`)},
				{Op: "assign", Path: "背包", Value: json.RawMessage(`"盾"`)},
				{Op: "remove", Path: "背包", Key: json.RawMessage(`"剑"`)},
				{Op: "remove", Path: "背包", Key: json.RawMessage(`0`)},
			},
			wantOK: []bool{false, true, true, true, true},
			check: func(t *testing.T, out *OrderedValue, outSchema Schema) {
				bag, _, _ := GetAt(out, outSchema, "背包")
				if len(bag.Array) != 1 || bag.Array[0].Str != "盾" {
					t.Fatalf("expected only 盾 remaining in 背包, got %+v", bag)
				}
			},
		},
	}

	beforeJSON, _ := json.Marshal(cleanData)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, outSchema, results := Apply(cleanData, schema, tc.ops)
			if len(results) != len(tc.wantOK) {
				t.Fatalf("result count = %d, want %d", len(results), len(tc.wantOK))
			}
			for i, want := range tc.wantOK {
				if results[i].OK != want {
					t.Errorf("op[%d] (%+v) OK=%v, want %v (msg=%s)", i, tc.ops[i], results[i].OK, want, results[i].Message)
				}
			}
			if tc.check != nil {
				tc.check(t, out, outSchema)
			}
		})
	}
	afterJSON, _ := json.Marshal(cleanData)
	if string(beforeJSON) != string(afterJSON) {
		t.Fatalf("Apply mutated input cleanData")
	}
}

func TestApplyRespectsLocked(t *testing.T) {
	data, err := ParseJSON([]byte(`{"world":{"hp":100,"day":1},"player":{"hp":50}}`))
	if err != nil {
		t.Fatalf("ParseJSON: %v", err)
	}
	schema := Infer(data)
	schema.Root.Extensible = true
	schema.Root.Properties["world"].Extensible = true
	schema.Root.Properties["world"].Locked = true
	schema.Root.Properties["player"].Extensible = true

	ops := []PatchOp{
		{Op: "set", Path: "world.hp", Value: json.RawMessage(`80`)},
		{Op: "add", Path: "world.hp", Value: json.RawMessage(`-10`)},
		{Op: "assign", Path: "world", Key: json.RawMessage(`"season"`), Value: json.RawMessage(`"spring"`)},
		{Op: "set", Path: "player.hp", Value: json.RawMessage(`40`)},
	}
	out, _, results := Apply(data, schema, ops)
	if results[0].OK || results[0].Message != `路径 "world.hp" 受保护，不可修改` {
		t.Fatalf("expected set world.hp locked error, got %+v", results[0])
	}
	if results[1].OK || results[1].Message != `路径 "world.hp" 受保护，不可修改` {
		t.Fatalf("expected add world.hp locked error, got %+v", results[1])
	}
	if results[2].OK || results[2].Message != `路径 "world" 受保护，不可修改` {
		t.Fatalf("expected assign world locked error, got %+v", results[2])
	}
	if !results[3].OK {
		t.Fatalf("expected sibling player.hp set to succeed, got %+v", results[3])
	}
	v, _, err := GetAt(out, schema, "player.hp")
	if err != nil || v.Number != "40" {
		t.Fatalf("player.hp = %+v err=%v, want 40", v, err)
	}
	wv, _, err := GetAt(out, schema, "world.hp")
	if err != nil || wv.Number != "100" {
		t.Fatalf("world.hp = %+v err=%v, want 100", wv, err)
	}
}

func TestApplyRespectsNoDelete(t *testing.T) {
	cases := []struct {
		name      string
		setup     func(s Schema)
		removeOp  PatchOp
		wantOK    bool
		wantError string
	}{
		{
			name: "self_blocks_self",
			setup: func(s Schema) {
				s.Root.Properties["box"].NoDelete = "self"
			},
			removeOp:  PatchOp{Op: "remove", Path: "box"},
			wantOK:    false,
			wantError: `路径 "box" 受保护，不可删除`,
		},
		{
			name: "self_allows_child",
			setup: func(s Schema) {
				s.Root.Properties["box"].NoDelete = "self"
			},
			removeOp: PatchOp{Op: "remove", Path: "box.item"},
			wantOK:   true,
		},
		{
			name: "children_blocks_child",
			setup: func(s Schema) {
				s.Root.Properties["box"].NoDelete = "children"
			},
			removeOp:  PatchOp{Op: "remove", Path: "box.item"},
			wantOK:    false,
			wantError: `路径 "box.item" 受保护，不可删除`,
		},
		{
			name: "children_allows_self",
			setup: func(s Schema) {
				s.Root.Properties["box"].NoDelete = "children"
			},
			removeOp: PatchOp{Op: "remove", Path: "box"},
			wantOK:   true,
		},
		{
			name: "all_blocks_self",
			setup: func(s Schema) {
				s.Root.Properties["box"].NoDelete = "all"
			},
			removeOp:  PatchOp{Op: "remove", Path: "box"},
			wantOK:    false,
			wantError: `路径 "box" 受保护，不可删除`,
		},
		{
			name: "all_blocks_child",
			setup: func(s Schema) {
				s.Root.Properties["box"].NoDelete = "all"
			},
			removeOp:  PatchOp{Op: "remove", Path: "box.item"},
			wantOK:    false,
			wantError: `路径 "box.item" 受保护，不可删除`,
		},
		{
			name: "delete_object_with_locked_descendant",
			setup: func(s Schema) {
				s.Root.Properties["box"].Properties["nested"].Properties["secret"].Locked = true
			},
			removeOp:  PatchOp{Op: "remove", Path: "box"},
			wantOK:    false,
			wantError: `路径 "box" 受保护，不可删除`,
		},
		{
			name: "delete_object_with_nodelete_descendant",
			setup: func(s Schema) {
				s.Root.Properties["box"].Properties["nested"].Properties["secret"].NoDelete = "self"
			},
			removeOp:  PatchOp{Op: "remove", Path: "box"},
			wantOK:    false,
			wantError: `路径 "box" 受保护，不可删除`,
		},
		{
			name: "key_remove_respects_children",
			setup: func(s Schema) {
				s.Root.Properties["box"].NoDelete = "children"
			},
			removeOp:  PatchOp{Op: "remove", Path: "box", Key: json.RawMessage(`"item"`)},
			wantOK:    false,
			wantError: `路径 "box" 受保护，不可删除`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data, err := ParseJSON([]byte(`{"box":{"item":1,"nested":{"secret":2}}}`))
			if err != nil {
				t.Fatalf("ParseJSON: %v", err)
			}
			schema := Infer(data)
			schema.Root.Extensible = true
			schema.Root.Properties["box"].Extensible = true
			schema.Root.Properties["box"].Properties["nested"].Extensible = true
			tc.setup(schema)

			_, _, results := Apply(data, schema, []PatchOp{tc.removeOp})
			if results[0].OK != tc.wantOK {
				t.Fatalf("OK=%v want %v (msg=%s)", results[0].OK, tc.wantOK, results[0].Message)
			}
			if !tc.wantOK && results[0].Message != tc.wantError {
				t.Fatalf("msg=%q want %q", results[0].Message, tc.wantError)
			}
		})
	}
}
