package toolview

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
)

func TestNewLoreNames(t *testing.T) {
	entries := []model.LoreEntry{
		{ID: 1, LorebookID: 10, Title: "理"},
		{ID: 2, LorebookID: 20, Title: "港口"},
		{ID: 3, LorebookID: 99, Title: "无书条目"},
	}
	books := map[uint64]string{
		10: "学院设定",
		20: "地理",
	}
	got := NewLoreNames(entries, books)
	if got[1] != (LoreRef{Book: "学院设定", Title: "理"}) {
		t.Fatalf("entry 1 = %+v", got[1])
	}
	if got[2] != (LoreRef{Book: "地理", Title: "港口"}) {
		t.Fatalf("entry 2 = %+v", got[2])
	}
	if got[3] != (LoreRef{Book: "", Title: "无书条目"}) {
		t.Fatalf("entry 3 = %+v", got[3])
	}
}

func TestSummarize(t *testing.T) {
	lore := LoreNames{
		1: {Book: "学院设定", Title: "理"},
		2: {Book: "学院设定", Title: "图书馆"},
		3: {Book: "地理", Title: "港口"},
		4: {Book: "", Title: "理"},
	}

	tests := []struct {
		name   string
		call   llm.ToolCall
		result *llm.ToolResult
		want   string
	}{
		{
			name: "lore_read same book",
			call: llm.ToolCall{Name: "lore_read", Input: json.RawMessage(`{"ids":[1,2]}`)},
			want: "学院设定 · 理、图书馆",
		},
		{
			name: "lore_read two books",
			call: llm.ToolCall{Name: "lore_read", Input: json.RawMessage(`{"ids":[1,3]}`)},
			want: "学院设定 · 理；地理 · 港口",
		},
		{
			name: "lore_read empty book",
			call: llm.ToolCall{Name: "lore_read", Input: json.RawMessage(`{"id":4}`)},
			want: "理",
		},
		{
			name: "lore_read unknown id",
			call: llm.ToolCall{Name: "lore_read", Input: json.RawMessage(`{"ids":[9]}`)},
			want: "#9",
		},
		{
			name: "state_patch add positive",
			call: llm.ToolCall{Name: "state_patch", Input: json.RawMessage(`{"ops":[{"op":"add","path":"理.好感度","value":5}]}`)},
			want: "理.好感度 +5",
		},
		{
			name: "state_patch add negative",
			call: llm.ToolCall{Name: "state_patch", Input: json.RawMessage(`{"ops":[{"op":"add","path":"理.好感度","value":-2}]}`)},
			want: "理.好感度 -2",
		},
		{
			name: "state_patch set",
			call: llm.ToolCall{Name: "state_patch", Input: json.RawMessage(`{"ops":[{"op":"set","path":"理.心情","value":"开心"}]}`)},
			want: "理.心情",
		},
		{
			name: "state_patch remove with key",
			call: llm.ToolCall{Name: "state_patch", Input: json.RawMessage(`{"ops":[{"op":"remove","path":"背包","key":"旧钥匙"}]}`)},
			want: "背包.旧钥匙（移除）",
		},
		{
			name: "state_patch assign with key",
			call: llm.ToolCall{Name: "state_patch", Input: json.RawMessage(`{"ops":[{"op":"assign","path":"背包","key":"手电筒","value":1}]}`)},
			want: "背包.手电筒",
		},
		{
			name: "state_patch duplicate set listed once",
			call: llm.ToolCall{Name: "state_patch", Input: json.RawMessage(`{"ops":[{"op":"set","path":"理.心情","value":"开心"},{"op":"set","path":"理.心情","value":"平静"}]}`)},
			want: "理.心情",
		},
		{
			name: "state_patch five distinct items",
			call: llm.ToolCall{Name: "state_patch", Input: json.RawMessage(`{"ops":[
				{"op":"set","path":"a","value":1},
				{"op":"set","path":"b","value":2},
				{"op":"set","path":"c","value":3},
				{"op":"set","path":"d","value":4},
				{"op":"set","path":"e","value":5}
			]}`)},
			want: "a、b、c 等 5 项",
		},
		{
			name: "state_patch spec example",
			call: llm.ToolCall{Name: "state_patch", Input: json.RawMessage(`{"ops":[{"op":"add","path":"理.好感度","value":5},{"op":"set","path":"理.心情","value":"愉快"}]}`)},
			want: "理.好感度 +5、理.心情",
		},
		{
			name: "state_get empty path",
			call: llm.ToolCall{Name: "state_get", Input: json.RawMessage(`{}`)},
			want: "完整状态",
		},
		{
			name: "state_get with path",
			call: llm.ToolCall{Name: "state_get", Input: json.RawMessage(`{"path":"理.好感度"}`)},
			want: "理.好感度",
		},
		{
			name: "history_read",
			call: llm.ToolCall{Name: "history_read", Input: json.RawMessage(`{"from":3,"to":5}`)},
			want: "#3–#5",
		},
		{
			name:   "dice_roll with result",
			call:   llm.ToolCall{Name: "dice_roll", Input: json.RawMessage(`{"expr":"2d6+3"}`)},
			result: &llm.ToolResult{Output: "掷骰 2d6+3 => [4, 4] 总和 = 11"},
			want:   "2d6+3=11",
		},
		{
			name: "dice_roll without result",
			call: llm.ToolCall{Name: "dice_roll", Input: json.RawMessage(`{"expr":"2d6+3"}`)},
			want: "2d6+3",
		},
		{
			name: "lore_search",
			call: llm.ToolCall{Name: "lore_search", Input: json.RawMessage(`{"query":"图书馆"}`)},
			want: "图书馆",
		},
		{
			name: "history_search",
			call: llm.ToolCall{Name: "history_search", Input: json.RawMessage(`{"query":"钥匙"}`)},
			want: "钥匙",
		},
		{
			name: "wiki_search",
			call: llm.ToolCall{Name: "wiki_search", Input: json.RawMessage(`{"query":"茶道"}`)},
			want: "茶道",
		},
		{
			name: "web_search",
			call: llm.ToolCall{Name: "web_search", Input: json.RawMessage(`{"query":"weather"}`)},
			want: "weather",
		},
		{
			name: "web_fetch",
			call: llm.ToolCall{Name: "web_fetch", Input: json.RawMessage(`{"url":"https://example.com/a"}`)},
			want: "https://example.com/a",
		},
		{
			name: "edit_draft empty",
			call: llm.ToolCall{Name: "edit_draft", Input: json.RawMessage(`{"old":"a","new":"b"}`)},
			want: "",
		},
		{
			name: "read_draft empty",
			call: llm.ToolCall{Name: "read_draft", Input: json.RawMessage(`{}`)},
			want: "",
		},
		{
			name: "commit_draft empty",
			call: llm.ToolCall{Name: "commit_draft", Input: json.RawMessage(`{}`)},
			want: "",
		},
		{
			name: "bad json",
			call: llm.ToolCall{Name: "lore_read", Input: json.RawMessage(`{broken`)},
			want: "",
		},
		{
			name: "bad json state_patch",
			call: llm.ToolCall{Name: "state_patch", Input: json.RawMessage(`{broken`)},
			want: "",
		},
		{
			name: "single line normalization",
			call: llm.ToolCall{Name: "web_search", Input: json.RawMessage(`{"query":"第一行\n第二行\r\n第三行"}`)},
			want: "第一行 第二行 第三行",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Summarize(tc.call, tc.result, lore)
			if got != tc.want {
				t.Fatalf("Summarize(%s) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}

	t.Run("truncate 120 runes", func(t *testing.T) {
		longQuery := strings.Repeat("汉", 150)
		raw, _ := json.Marshal(map[string]string{"query": longQuery})
		got := Summarize(llm.ToolCall{Name: "web_search", Input: raw}, nil, lore)
		if !strings.HasSuffix(got, "…") {
			t.Fatalf("expected ellipsis suffix, got %q", got)
		}
		if n := utf8.RuneCountInString(got); n > 120 {
			t.Fatalf("expected <= 120 runes, got %d", n)
		}
	})
}
