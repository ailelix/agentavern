package prompt

import (
	"testing"

	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/model"
)

func TestPTRuntimeMultiBookGetWI(t *testing.T) {
	r, err := ejs.NewRenderer(ejs.Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	books := map[uint64]string{
		1: "书A",
		2: "书B",
	}
	lore := []model.LoreEntry{
		{ID: 10, LorebookID: 1, Title: "条目", Content: "来自书A的内容", Enabled: true, Zone: "search"},
		{ID: 20, LorebookID: 2, Title: "条目", Content: "来自书B的内容", Enabled: true, Zone: "search"},
		{ID: 21, LorebookID: 2, Title: "独有条目", Content: "只在书B", Enabled: true, Zone: "search"},
	}

	rt := NewPTRuntime(r, books, lore, StaticMacros{})
	rt.RunPreload()

	gotB, err := r.Render(`<%- await getwi("书B", "条目") %>`)
	if err != nil {
		t.Fatalf("render getwi 书B: %v", err)
	}
	if gotB != "来自书B的内容" {
		t.Fatalf("getwi('书B', '条目') = %q, want %q", gotB, "来自书B的内容")
	}

	gotMissing, err := r.Render(`<%- await getwi("书A", "独有条目") %>`)
	if err != nil {
		t.Fatalf("render getwi missing: %v", err)
	}
	if gotMissing != "" {
		t.Fatalf("expected empty when entry not in 书A, got %q", gotMissing)
	}

	gotAny, err := r.Render(`<%- await getwi("", "独有条目") %>`)
	if err != nil {
		t.Fatalf("render getwi any: %v", err)
	}
	if gotAny != "只在书B" {
		t.Fatalf("getwi('', '独有条目') = %q, want %q", gotAny, "只在书B")
	}
}
