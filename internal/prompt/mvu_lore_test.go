package prompt

import (
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
)

func TestClassifyLoreSuppressesMVURoles(t *testing.T) {
	in := Input{
		Lore: []model.LoreEntry{
			{ID: 1, Title: "[InitVar]", Content: "hp: 100", Constant: true, Enabled: true, Zone: "prefix", MVURole: "initvar"},
			{ID: 2, Title: "[mvu_update]变量输出格式", Content: "<UpdateVariable>", Constant: true, Enabled: true, Zone: "tail", MVURole: "output_format"},
			{ID: 3, Title: "[mvu_update]变量更新规则", Content: "hp changes", Constant: true, Enabled: true, Zone: "prefix", MVURole: "rule"},
			{ID: 4, Title: "打脸与装逼机制", Content: "ordinary gameplay rule", Constant: true, Enabled: true, Zone: "prefix", MVURole: ""},
			{ID: 5, Title: "世界观尾注", Content: "ordinary tail note", Constant: true, Enabled: true, Zone: "tail", MVURole: ""},
		},
	}

	buckets := classifyLore(in, nil)

	if len(buckets.prefixBefore) != 1 || buckets.prefixBefore[0].entry.ID != 4 {
		t.Fatalf("unexpected prefixBefore: %+v", buckets.prefixBefore)
	}
	if len(buckets.tail) != 1 || buckets.tail[0].entry.ID != 5 {
		t.Fatalf("unexpected tail: %+v", buckets.tail)
	}
	if len(buckets.prefixAfter) != 0 || len(buckets.genBefore) != 0 || len(buckets.genAfter) != 0 || len(buckets.injects) != 0 {
		t.Fatalf("unexpected extra buckets: %+v", buckets)
	}
}
