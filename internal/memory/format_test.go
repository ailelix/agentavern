package memory

import (
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
)

func TestFormatMemorySnapshot(t *testing.T) {
	mv := &model.MemoryVersion{}
	WriteDocument(mv, Document{
		Abstract: "两人在旧图书馆重逢并发现密室线索。",
		Profiles: []Profile{
			{Name: "理", Traits: "冷静、博学"},
			{Name: "艾莉丝", Traits: "敏锐、擅长密码学"},
		},
		Relationships: []Relationship{
			{A: "理", B: "艾莉丝", Relation: "暂时同盟"},
		},
		Timeline: []TimelineChapter{
			{
				Chapter: "第一章",
				Entries: []TimelineEntry{
					{Summary: "在图书馆门口相遇", From: 1, To: 4},
					{Summary: "破译书架背后的暗门", From: 5, To: 8},
				},
			},
		},
		Items: []Item{
			{Name: "黄铜钥匙", Holder: "艾莉丝", Note: "可开启地下档案室"},
		},
	})

	got := Format(mv)
	want := strings.Join([]string{
		"【摘要】\n两人在旧图书馆重逢并发现密室线索。",
		"【人物档案】\n- 理：冷静、博学\n- 艾莉丝：敏锐、擅长密码学",
		"【人物关系】\n- 理 与 艾莉丝：暂时同盟",
		"【时间线大纲】\n- [第一章] 在图书馆门口相遇（#1–#4）\n- [第一章] 破译书架背后的暗门（#5–#8）",
		"【道具汇总】\n- 黄铜钥匙（持有：艾莉丝）：可开启地下档案室",
		"需要细节时用 history_read 读取对应楼层原文",
	}, "\n\n")
	if got != want {
		t.Fatalf("Format mismatch:\ngot:\n%s\n\nwant:\n%s", got, want)
	}

	// Empty items omits 【道具汇总】 completely.
	mvNoItems := &model.MemoryVersion{}
	WriteDocument(mvNoItems, Document{
		Abstract: "摘要内容",
		Items:    []Item{},
	})
	gotNoItems := Format(mvNoItems)
	if strings.Contains(gotNoItems, "【道具汇总】") {
		t.Fatalf("expected 【道具汇总】 omitted when items empty, got:\n%s", gotNoItems)
	}
	if !strings.HasSuffix(gotNoItems, "需要细节时用 history_read 读取对应楼层原文") {
		t.Fatalf("expected history_read hint at end, got:\n%s", gotNoItems)
	}
}
