package toolview

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

const (
	maxSummaryRunes = 120
	maxStateItems   = 3
)

// LoreRef 是摘要里显示一条世界书条目所需的名字
type LoreRef struct{ Book, Title string }

type LoreNames map[uint64]LoreRef

// NewLoreNames 构建世界书条目 ID 到书名和标题的映射
func NewLoreNames(entries []model.LoreEntry, books map[uint64]string) LoreNames {
	if len(entries) == 0 {
		return nil
	}
	out := make(LoreNames, len(entries))
	for _, e := range entries {
		if e.ID == 0 {
			continue
		}
		out[e.ID] = LoreRef{
			Book:  strings.TrimSpace(books[e.LorebookID]),
			Title: strings.TrimSpace(e.Title),
		}
	}
	return out
}

// Summarize 返回不带工具名前缀的参数摘要；没有可显示的参数时返回 ""
func Summarize(call llm.ToolCall, result *llm.ToolResult, lore LoreNames) string {
	var raw string
	switch call.Name {
	case "lore_read":
		raw = summarizeLoreRead(call.Input, lore)
	case "lore_search", "history_search", "wiki_search", "web_search":
		var args struct {
			Query string `json:"query"`
		}
		if json.Unmarshal(call.Input, &args) == nil {
			raw = strings.TrimSpace(args.Query)
		}
	case "web_fetch":
		var args struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(call.Input, &args) == nil {
			raw = strings.TrimSpace(args.URL)
		}
	case "history_read":
		var args struct {
			From int `json:"from"`
			To   int `json:"to"`
		}
		if json.Unmarshal(call.Input, &args) == nil {
			raw = fmt.Sprintf("#%d–#%d", args.From, args.To)
		}
	case "dice_roll":
		var args struct {
			Expr string `json:"expr"`
		}
		if json.Unmarshal(call.Input, &args) == nil && strings.TrimSpace(args.Expr) != "" {
			expr := strings.TrimSpace(args.Expr)
			if result != nil {
				if idx := strings.LastIndex(result.Output, "总和 = "); idx >= 0 {
					sum := strings.TrimSpace(result.Output[idx+len("总和 = "):])
					raw = fmt.Sprintf("%s=%s", expr, sum)
					break
				}
			}
			raw = expr
		}
	case "state_get":
		var args struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(call.Input, &args) == nil && strings.TrimSpace(args.Path) != "" {
			raw = strings.TrimSpace(args.Path)
		} else if len(call.Input) == 0 || json.Valid(call.Input) {
			raw = "完整状态"
		}
	case "state_patch":
		raw = summarizeStatePatch(call.Input)
	case "read_draft", "edit_draft", "commit_draft":
		return ""
	default:
		return ""
	}
	return normalizeSummary(raw)
}

func summarizeLoreRead(input json.RawMessage, lore LoreNames) string {
	var args struct {
		ID  uint64   `json:"id"`
		IDS []uint64 `json:"ids"`
	}
	if json.Unmarshal(input, &args) != nil {
		return ""
	}
	type bookGroup struct {
		book   string
		titles []string
	}
	var groups []bookGroup
	groupIdx := make(map[string]int)
	addID := func(id uint64) {
		if id == 0 {
			return
		}
		ref := lore[id]
		book := strings.TrimSpace(ref.Book)
		title := strings.TrimSpace(ref.Title)
		if title == "" {
			title = fmt.Sprintf("#%d", id)
		}
		idx, ok := groupIdx[book]
		if !ok {
			idx = len(groups)
			groupIdx[book] = idx
			groups = append(groups, bookGroup{book: book})
		}
		groups[idx].titles = append(groups[idx].titles, title)
	}
	addID(args.ID)
	for _, id := range args.IDS {
		addID(id)
	}
	if len(groups) == 0 {
		return ""
	}
	parts := make([]string, 0, len(groups))
	for _, g := range groups {
		joined := strings.Join(g.titles, "、")
		if g.book != "" {
			parts = append(parts, g.book+" · "+joined)
		} else {
			parts = append(parts, joined)
		}
	}
	return strings.Join(parts, "；")
}

func summarizeStatePatch(input json.RawMessage) string {
	var args struct {
		Ops []state.PatchOp `json:"ops"`
	}
	if json.Unmarshal(input, &args) != nil || len(args.Ops) == 0 {
		return ""
	}
	type item struct {
		kind  string // "add" | "other"
		path  string
		label string
		sum   float64
		hasN  bool
	}
	var items []item
	seen := make(map[string]int)
	for _, op := range args.Ops {
		path := strings.TrimSpace(op.Path)
		if key := formatPatchKey(op.Key); key != "" {
			if path != "" {
				path = path + "." + key
			} else {
				path = key
			}
		}
		if path == "" {
			continue
		}
		opName := strings.TrimSpace(op.Op)
		switch opName {
		case "add":
			dedupKey := "add|" + path
			num, ok := parseJSONNumber(op.Value)
			if idx, exists := seen[dedupKey]; exists {
				if ok && items[idx].hasN {
					items[idx].sum += num
				}
				continue
			}
			seen[dedupKey] = len(items)
			items = append(items, item{kind: "add", path: path, sum: num, hasN: ok})
		case "remove":
			label := path + "（移除）"
			dedupKey := "remove|" + path
			if _, exists := seen[dedupKey]; exists {
				continue
			}
			seen[dedupKey] = len(items)
			items = append(items, item{kind: "other", path: path, label: label})
		default:
			dedupKey := opName + "|" + path
			if _, exists := seen[dedupKey]; exists {
				continue
			}
			seen[dedupKey] = len(items)
			items = append(items, item{kind: "other", path: path, label: path})
		}
	}
	if len(items) == 0 {
		return ""
	}
	labels := make([]string, len(items))
	for i, it := range items {
		if it.kind == "add" && it.hasN {
			labels[i] = it.path + " " + formatSignedFloat(it.sum)
		} else if it.kind == "add" {
			labels[i] = it.path
		} else {
			labels[i] = it.label
		}
	}
	if len(labels) > maxStateItems {
		return strings.Join(labels[:maxStateItems], "、") + fmt.Sprintf(" 等 %d 项", len(labels))
	}
	return strings.Join(labels, "、")
}

func formatPatchKey(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	return trimmed
}

func parseJSONNumber(raw json.RawMessage) (float64, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, false
	}
	var n float64
	if json.Unmarshal(raw, &n) == nil {
		return n, true
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if v, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return v, true
		}
	}
	return 0, false
}

func formatSignedFloat(n float64) string {
	s := strconv.FormatFloat(n, 'f', -1, 64)
	if n > 0 {
		return "+" + s
	}
	return s
}

func normalizeSummary(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxSummaryRunes {
		return s
	}
	return string(runes[:maxSummaryRunes-1]) + "…"
}
