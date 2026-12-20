package state

import (
	"strings"
	"testing"
)

func TestViewSnapshotAndFolding(t *testing.T) {
	longDesc := strings.Repeat("描述字", 25) // 75 runes > 60
	rawVal, err := ParseMVUData(`{
		"$meta": {"extensible": false},
		"理": {
			"好感度": [33, "` + longDesc + `"],
			"状态": {
				"心情": ["平静", "当前情绪"],
				"体力": 80
			}
		},
		"背包": [["笔记本"], "随身物品"],
		"地点": "图书馆"
	}`)
	if err != nil {
		t.Fatalf("ParseMVUData failed: %v", err)
	}
	data, schema, err := FromMVU(rawVal)
	if err != nil {
		t.Fatalf("FromMVU failed: %v", err)
	}
	schema.Root.Properties["背包"].Extensible = true

	got := View(data, schema, 0)
	wantDesc := strings.Repeat("描述字", 20) + "…"
	want := strings.Join([]string{
		"理.好感度: 33  # " + wantDesc,
		`理.状态.心情: "平静"  # 当前情绪`,
		"理.状态.体力: 80",
		`背包: ["笔记本"]  # 随身物品（可增删）`,
		`地点: "图书馆"`,
	}, "\n")
	if got != want {
		t.Fatalf("View mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}

	rawFold, err := ParseMVUData(`{
		"理": {
			"好感度": 33,
			"状态": {
				"心情": ["平静而专注地看着书页上的笔记", "当前情绪"],
				"动作": ["坐在窗边的木椅上翻阅资料", "当前动作"],
				"体力": 80
			}
		},
		"背包": ["笔记本"],
		"地点": "图书馆"
	}`)
	if err != nil {
		t.Fatalf("ParseMVUData failed: %v", err)
	}
	foldData, foldSchema, err := FromMVU(rawFold)
	if err != nil {
		t.Fatalf("FromMVU failed: %v", err)
	}
	fullFold := View(foldData, foldSchema, 0)
	limit := len([]rune(fullFold)) - 10

	folded := View(foldData, foldSchema, limit)
	if !strings.Contains(folded, "理.状态: {…}") {
		t.Fatalf("expected deepest subtree 理.状态 to fold first, got:\n%s", folded)
	}
	if !strings.Contains(folded, "理.好感度: 33") {
		t.Fatalf("expected shallow sibling 理.好感度 to remain visible, got:\n%s", folded)
	}
	if !strings.HasSuffix(folded, "\n完整内容用 state_get 查看") {
		t.Fatalf("expected footer hint, got:\n%s", folded)
	}
	if !strings.Contains(folded, `背包: ["笔记本"]`) {
		t.Fatalf("expected top-level field 背包 to remain visible, got:\n%s", folded)
	}

	foldedDeep := View(foldData, foldSchema, 50)
	if !strings.Contains(foldedDeep, "理: {…}") {
		t.Fatalf("expected deeper folding to collapse 理, got:\n%s", foldedDeep)
	}
}

func TestViewObjectTupleAndEmptyContainer(t *testing.T) {
	rawVal, err := ParseMVUData(`{
		"装备": [{"武器": ["木剑", "新手剑"]}, "当前装备"],
		"任务": {}
	}`)
	if err != nil {
		t.Fatalf("ParseMVUData failed: %v", err)
	}
	data, schema, err := FromMVU(rawVal)
	if err != nil {
		t.Fatalf("FromMVU failed: %v", err)
	}
	schema.Root.Properties["任务"].Extensible = true

	got := View(data, schema, 4000)
	want := strings.Join([]string{
		`装备: {"武器":"木剑"}  # 当前装备`,
		`任务: {}  # （可增删）`,
	}, "\n")
	if got != want {
		t.Fatalf("View mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestViewMarksLocked(t *testing.T) {
	data, err := ParseJSON([]byte(`{"world":{"day":1,"name":"Earth"},"player":{"hp":100}}`))
	if err != nil {
		t.Fatalf("ParseJSON: %v", err)
	}
	schema := Infer(data)
	schema.Root.Properties["world"].Locked = true
	schema.Root.Properties["player"].Properties["hp"].Locked = true

	got := View(data, schema, 0)
	want := strings.Join([]string{
		`world.day（只读）: 1`,
		`world.name（只读）: "Earth"`,
		`player.hp（只读）: 100`,
	}, "\n")
	if got != want {
		t.Fatalf("View mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}
