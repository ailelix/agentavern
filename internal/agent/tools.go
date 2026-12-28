// Package agent implements the multi-step Agent turn loop, tools, keyword scanning, and polish/fix flows.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/ailelix/AgenTavern/internal/dice"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/state"
)

const (
	maxLoreSearchResults    = 8
	maxLoreFallbackTitles   = 50
	maxLoreReadBatch        = 8
	maxHistorySearchResults = 10
	maxHistoryReadCount     = 20
	maxHistoryReadRunes     = 12000
)

// WebTools provides wiki search, web search, and web page fetching to the main Agent.
type WebTools interface {
	WikiSearch(ctx context.Context, query string) (string, error)
	WebSearch(ctx context.Context, query string) (string, error)
	WebFetch(ctx context.Context, rawURL string, offset int) (string, error)
}

// Phase identifies which execution stage is running against a Toolbox.
type Phase string

const (
	PhaseMain    Phase = "main"
	PhaseReview  Phase = "review"
	PhasePolish  Phase = "polish"
	PhaseFix     Phase = "fix"
	PhaseExtract Phase = "extract"
)

// Toolbox holds the per-turn state and builds llm.Tool definitions for the Agent.
type Toolbox struct {
	Character     *model.Character
	Lore          []model.LoreEntry
	Branch        []model.Message
	State         *WorkingState
	Web           WebTools
	StaticMacros  prompt.StaticMacros
	Render        func(tpl string) (string, error)
	InContext     map[uint64]bool
	Draft         *string
	Committed     bool
	OnEdit        func(oldText, newText string)
	Phase               Phase
	CanPatchState       bool
	HasVerbatimBoundary bool
	VerbatimStartFloor  int
	mu                  sync.Mutex
	randIntN            func(n int) int // optional test hook; defaults to rand.IntN
}

// SetVerbatimBoundary updates the verbatim-context floor boundary under tb.mu.
func (tb *Toolbox) SetVerbatimBoundary(has bool, startFloor int) {
	tb.mu.Lock()
	tb.HasVerbatimBoundary = has
	tb.VerbatimStartFloor = startFloor
	tb.mu.Unlock()
}

func (tb *Toolbox) verbatimBoundary() (bool, int) {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return tb.HasVerbatimBoundary, tb.VerbatimStartFloor
}

// verbatimStartFloor returns the first 0-based branch floor that is still verbatim in context
// (0 when mem is nil or not found on branch; anchorFloor+1 when mem is anchored on branch).
func verbatimStartFloor(branch []model.Message, mem *model.MemoryVersion) int {
	if mem == nil || mem.AnchorMessageID == 0 {
		return 0
	}
	for i, m := range branch {
		if m.ID == mem.AnchorMessageID {
			return i + 1
		}
	}
	return 0
}

func formatFloorList(floors []int) string {
	parts := make([]string, len(floors))
	for i, f := range floors {
		parts[i] = fmt.Sprintf("#%d", f)
	}
	return strings.Join(parts, "、")
}

func formatFloorRanges(floors []int) string {
	if len(floors) == 0 {
		return ""
	}
	var ranges []string
	start := floors[0]
	end := floors[0]
	flush := func() {
		if start == end {
			ranges = append(ranges, fmt.Sprintf("#%d", start))
		} else {
			ranges = append(ranges, fmt.Sprintf("#%d–#%d", start, end))
		}
	}
	for _, f := range floors[1:] {
		if f == end+1 {
			end = f
			continue
		}
		flush()
		start, end = f, f
	}
	flush()
	return strings.Join(ranges, "、")
}

// SetPhase updates the active execution phase under tb.mu.
func (tb *Toolbox) SetPhase(phase Phase) {
	tb.mu.Lock()
	tb.Phase = phase
	tb.mu.Unlock()
}

func (tb *Toolbox) isInContext(id uint64) bool {
	if id == 0 {
		return false
	}
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return tb.InContext[id]
}

func (tb *Toolbox) markInContext(id uint64) {
	if id == 0 {
		return
	}
	tb.mu.Lock()
	defer tb.mu.Unlock()
	if tb.InContext == nil {
		tb.InContext = make(map[uint64]bool)
	}
	tb.InContext[id] = true
}

// Tools returns the single unified tool list shared by main, fallback draft, review, polish, and fix.
// The list depends only on chat-level configuration (state enabled, web enabled), never on phase or CanPatchState.
func (tb *Toolbox) Tools() []llm.Tool {
	raw := []llm.Tool{
		tb.loreSearchTool(),
		tb.loreReadTool(),
		tb.historySearchTool(),
		tb.historyReadTool(),
		tb.diceRollTool(),
		tb.readDraftTool(),
		tb.editDraftTool(),
		tb.commitDraftTool(),
	}
	if tb.State != nil && tb.State.HasState() {
		raw = append(raw, tb.stateGetTool(), tb.statePatchTool())
	}
	if tb.Web != nil {
		raw = append(raw, tb.wikiSearchTool(), tb.webSearchTool(), tb.webFetchTool())
	}
	tools := make([]llm.Tool, len(raw))
	for i, t := range raw {
		tools[i] = tb.gate(t)
	}
	return tools
}

// StateTools returns only the structured-state inspection and mutation tools for the separate state-extraction agent.
func (tb *Toolbox) StateTools() []llm.Tool {
	if tb.State == nil || !tb.State.HasState() {
		return nil
	}
	return []llm.Tool{
		tb.gate(tb.stateGetTool()),
		tb.gate(tb.statePatchTool()),
	}
}

func (tb *Toolbox) gate(t llm.Tool) llm.Tool {
	inner := t.Execute
	t.Execute = func(ctx context.Context, input json.RawMessage) (string, error) {
		if err := tb.checkPhase(t.Name); err != nil {
			return "", err
		}
		if inner == nil {
			return "", nil
		}
		return inner(ctx, input)
	}
	return t
}

func (tb *Toolbox) checkPhase(name string) error {
	tb.mu.Lock()
	phase := tb.Phase
	canPatch := tb.CanPatchState
	tb.mu.Unlock()

	switch phase {
	case PhaseMain:
		switch name {
		case "read_draft", "edit_draft", "commit_draft":
			return errors.New("当前是正文生成阶段，没有可编辑的草稿，请直接输出正文")
		case "lore_search", "lore_read", "history_search", "history_read", "dice_roll",
			"state_get", "state_patch", "wiki_search", "web_search", "web_fetch":
			return nil
		}
	case PhaseReview:
		switch name {
		case "read_draft", "edit_draft", "commit_draft",
			"lore_search", "lore_read", "history_search", "history_read":
			return nil
		case "dice_roll":
			return errors.New("当前是审稿阶段，不能使用 dice_roll，请基于草稿和资料核对，用 edit_draft 修改并用 commit_draft 提交")
		case "state_get", "state_patch":
			return errors.New("当前是审稿阶段，不能查看或修改结构化状态；请专注核对草稿并用 edit_draft / commit_draft 完成审稿")
		case "wiki_search", "web_search", "web_fetch":
			return errors.New("当前是审稿阶段，不能联网搜索；请基于世界书和历史记录核对草稿，用 edit_draft 修改并用 commit_draft 提交")
		}
	case PhasePolish:
		switch name {
		case "read_draft", "edit_draft", "commit_draft",
			"lore_search", "lore_read", "history_search", "history_read",
			"wiki_search", "web_search", "web_fetch":
			return nil
		case "dice_roll":
			return errors.New("当前是润色阶段，不能使用 dice_roll，请用 edit_draft 润色草稿并调用 commit_draft，或直接输出完整新正文")
		case "state_get", "state_patch":
			return errors.New("当前是润色阶段，不能查看或修改结构化状态；请专注文笔润色，用 edit_draft 修改并用 commit_draft 提交，或直接输出完整新正文")
		}
	case PhaseFix:
		switch name {
		case "read_draft", "edit_draft", "commit_draft",
			"lore_search", "lore_read", "history_search", "history_read",
			"wiki_search", "web_search", "web_fetch",
			"state_get":
			return nil
		case "state_patch":
			if canPatch {
				return nil
			}
			return errors.New("当前修改的是旧楼层，不能修改结构化状态（state_patch 不可用），只能用 state_get 查看状态；请仅修改正文")
		case "dice_roll":
			return errors.New("当前是修改阶段，不能使用 dice_roll，请按修改意见使用 edit_draft / commit_draft 或直接输出完整新正文")
		}
	case PhaseExtract:
		switch name {
		case "state_get", "state_patch":
			return nil
		default:
			return fmt.Errorf("当前是状态提取阶段，不能使用 %s，请仅使用 state_get 或 state_patch 更新状态", name)
		}
	}
	if phase == "" {
		return fmt.Errorf("当前未指定运行阶段，不允许调用工具 %s，请按当前指令直接回复", name)
	}
	return fmt.Errorf("当前阶段（%q）不允许调用工具 %s，请按当前指令直接回复", phase, name)
}

func (tb *Toolbox) loreSearchTool() llm.Tool {
	return llm.Tool{
		Name:        "lore_search",
		Description: "搜索角色世界书中所有已启用条目的标题、关键词和正文，返回匹配摘要列表",
		Schema:      json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"搜索关键词"}},"required":["query"]}`),
		Execute: func(_ context.Context, input json.RawMessage) (string, error) {
			var args struct {
				Query string `json:"query"`
			}
			if err := json.Unmarshal(input, &args); err != nil {
				return "", fmt.Errorf("参数格式错误：%v", err)
			}
			q := strings.ToLower(strings.TrimSpace(args.Query))

			var hits []string
			var allTitles []string
			for _, e := range tb.Lore {
				if model.MVULoreSuppressed(e.MVURole) {
					continue
				}
				pt := prompt.ParsePT(e.Title, e.Content)
				if pt.Render || pt.Initial || pt.OnlyPreload || pt.DontActivate {
					continue
				}
				if !(e.Enabled || pt.AlwaysEnabled) {
					continue
				}
				tag := ""
				if tb.isInContext(e.ID) {
					tag = "（已在上文）"
				}
				if len(allTitles) < maxLoreFallbackTitles {
					allTitles = append(allTitles, fmt.Sprintf("[%d] %s%s", e.ID, e.Title, tag))
				}
				if q == "" {
					continue
				}
				if loreMatches(e, q) {
					if len(hits) < maxLoreSearchResults {
						hits = append(hits, fmt.Sprintf("[%d] %s%s：%s", e.ID, e.Title, tag, truncateRunes(pt.Body, 80)))
					}
				}
			}

			if len(hits) == 0 {
				if len(allTitles) == 0 {
					return "没有匹配的条目（当前角色没有已启用的世界书条目）", nil
				}
				return "没有匹配的条目。\n全部可查询条目：\n" + strings.Join(allTitles, "\n"), nil
			}
			return strings.Join(hits, "\n"), nil
		},
	}
}

func loreMatches(e model.LoreEntry, lowerQuery string) bool {
	if strings.Contains(strings.ToLower(e.Title), lowerQuery) {
		return true
	}
	if strings.Contains(strings.ToLower(e.Content), lowerQuery) {
		return true
	}
	for _, k := range e.Keys {
		if strings.Contains(strings.ToLower(k), lowerQuery) {
			return true
		}
	}
	return false
}

func (tb *Toolbox) loreReadTool() llm.Tool {
	return llm.Tool{
		Name:        "lore_read",
		Description: "按世界书条目 ID 读取完整正文内容，支持单条（id）或批量（ids，最多 8 条）",
		Schema:      json.RawMessage(`{"type":"object","properties":{"id":{"type":"integer","description":"单条世界书条目 ID"},"ids":{"type":"array","items":{"type":"integer"},"maxItems":8,"description":"批量读取的世界书条目 ID 列表（最多 8 个）"}}}`),
		Execute: func(_ context.Context, input json.RawMessage) (string, error) {
			var args struct {
				ID  int   `json:"id"`
				IDS []int `json:"ids"`
			}
			if err := json.Unmarshal(input, &args); err != nil {
				return "", fmt.Errorf("参数格式错误：%v", err)
			}
			if args.ID < 0 {
				return "", errors.New("参数 id 必须为正整数")
			}
			if len(args.IDS) > maxLoreReadBatch {
				return "", fmt.Errorf("参数 ids 最多支持 %d 个条目", maxLoreReadBatch)
			}
			for _, id := range args.IDS {
				if id <= 0 {
					return "", errors.New("参数 ids 中的每个条目必须为正整数")
				}
			}

			var targetIDs []uint64
			seen := make(map[uint64]bool)
			if args.ID > 0 {
				uid := uint64(args.ID)
				seen[uid] = true
				targetIDs = append(targetIDs, uid)
			}
			for _, id := range args.IDS {
				uid := uint64(id)
				if !seen[uid] {
					seen[uid] = true
					targetIDs = append(targetIDs, uid)
				}
			}
			if len(targetIDs) == 0 {
				return "", errors.New("请提供 id 或 ids（正整数）")
			}
			if len(targetIDs) > maxLoreReadBatch {
				return "", fmt.Errorf("单次最多读取 %d 个条目", maxLoreReadBatch)
			}

			byID := make(map[uint64]model.LoreEntry, len(tb.Lore))
			for _, e := range tb.Lore {
				byID[e.ID] = e
			}

			if len(targetIDs) == 1 {
				id := targetIDs[0]
				e, ok := byID[id]
				if !ok {
					return "", fmt.Errorf("未找到 ID 为 %d 的世界书条目", id)
				}
				if tb.isInContext(e.ID) {
					return fmt.Sprintf("#%d「%s」已在上文中，无需重复读取", e.ID, e.Title), nil
				}
				tb.markInContext(e.ID)
				return renderLoreEntryWithMacros(e, tb.StaticMacros, tb.Render, true), nil
			}

			parts := make([]string, 0, len(targetIDs))
			for _, id := range targetIDs {
				e, ok := byID[id]
				if !ok {
					parts = append(parts, fmt.Sprintf("【#%d】未找到该世界书条目", id))
					continue
				}
				if tb.isInContext(e.ID) {
					parts = append(parts, fmt.Sprintf("【#%d %s】\n#%d「%s」已在上文中，无需重复读取", e.ID, e.Title, e.ID, e.Title))
					continue
				}
				tb.markInContext(e.ID)
				body := renderLoreEntryWithMacros(e, tb.StaticMacros, tb.Render, true)
				parts = append(parts, fmt.Sprintf("【#%d %s】\n%s", e.ID, e.Title, body))
			}
			return strings.Join(parts, "\n\n"), nil
		},
	}
}

func (tb *Toolbox) historySearchTool() llm.Tool {
	return llm.Tool{
		Name:        "history_search",
		Description: "在当前分支的全部历史消息中搜索子串，返回匹配楼层及上下文片段",
		Schema:      json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"搜索文本"}},"required":["query"]}`),
		Execute: func(_ context.Context, input json.RawMessage) (string, error) {
			var args struct {
				Query string `json:"query"`
			}
			if err := json.Unmarshal(input, &args); err != nil {
				return "", fmt.Errorf("参数格式错误：%v", err)
			}
			q := strings.TrimSpace(args.Query)
			if q == "" {
				return "", errors.New("参数 query 不能为空")
			}
			hasBoundary, startFloor := tb.verbatimBoundary()
			if hasBoundary && startFloor <= 0 {
				return "全部原文已在上文，不需要搜索历史。", nil
			}
			lowerQ := strings.ToLower(q)

			var results []string
			var verbatimHits []int
			for floor, m := range tb.Branch {
				if m.IsHidden {
					continue
				}
				content := string(m.Content)
				lowerC := strings.ToLower(content)
				byteIdx := strings.Index(lowerC, lowerQ)
				if byteIdx < 0 {
					continue
				}
				if hasBoundary && floor >= startFloor {
					verbatimHits = append(verbatimHits, floor)
					continue
				}
				if len(results) < maxHistorySearchResults {
					snippet := snippetAround(content, byteIdx, len(q), 60)
					results = append(results, fmt.Sprintf("#%d %s：%s", floor, m.Role, snippet))
				}
			}
			if len(results) == 0 && len(verbatimHits) == 0 {
				return "没有匹配的历史消息", nil
			}
			var parts []string
			if len(results) > 0 {
				parts = append(parts, strings.Join(results, "\n"))
			}
			if len(verbatimHits) > 0 {
				parts = append(parts, fmt.Sprintf("以下匹配楼层已在上文原文中，请直接查看上文：%s", formatFloorList(verbatimHits)))
			}
			return strings.Join(parts, "\n\n"), nil
		},
	}
}

func (tb *Toolbox) historyReadTool() llm.Tool {
	return llm.Tool{
		Name:        "history_read",
		Description: "按楼层闭区间 [from, to] 读取当前分支的原始消息内容，楼层从 0 开始",
		Schema:      json.RawMessage(`{"type":"object","properties":{"from":{"type":"integer","description":"起始楼层"},"to":{"type":"integer","description":"结束楼层"}},"required":["from","to"]}`),
		Execute: func(_ context.Context, input json.RawMessage) (string, error) {
			var args struct {
				From int `json:"from"`
				To   int `json:"to"`
			}
			if err := json.Unmarshal(input, &args); err != nil {
				return "", fmt.Errorf("参数格式错误：%v", err)
			}
			if len(tb.Branch) == 0 {
				return "当前分支没有历史消息", nil
			}
			hasBoundary, startFloor := tb.verbatimBoundary()
			if hasBoundary && startFloor <= 0 {
				return "全部原文已在上文，不需要读取历史。", nil
			}
			from, to := args.From, args.To
			if from < 0 {
				from = 0
			}
			if to >= len(tb.Branch) {
				to = len(tb.Branch) - 1
			}
			if from > to {
				return "", fmt.Errorf("楼层范围无效：from=%d, to=%d（当前共 %d 楼）", args.From, args.To, len(tb.Branch))
			}

			var parts []string
			var verbatimFloors []int
			totalRunes := 0
			nextFloor := -1
			for floor := from; floor <= to; floor++ {
				if tb.Branch[floor].IsHidden {
					continue
				}
				if hasBoundary && floor >= startFloor {
					verbatimFloors = append(verbatimFloors, floor)
					continue
				}
				if len(parts) >= maxHistoryReadCount {
					nextFloor = floor
					break
				}
				entry := fmt.Sprintf("#%d %s：%s", floor, tb.Branch[floor].Role, string(tb.Branch[floor].Content))
				rLen := utf8.RuneCountInString(entry)
				if len(parts) > 0 && totalRunes+rLen > maxHistoryReadRunes {
					nextFloor = floor
					break
				}
				if rLen > maxHistoryReadRunes {
					entry = truncateRunes(entry, maxHistoryReadRunes)
					parts = append(parts, entry)
					nextFloor = floor + 1
					break
				}
				parts = append(parts, entry)
				totalRunes += rLen
			}

			if len(parts) == 0 && len(verbatimFloors) > 0 {
				return fmt.Sprintf("%s 已在上文原文中，无需重复读取，请直接查看上文。", formatFloorRanges(verbatimFloors)), nil
			}
			out := strings.Join(parts, "\n\n")
			if nextFloor >= 0 && nextFloor <= to {
				out += fmt.Sprintf("\n\n（已截断，请从 #%d 继续读取）", nextFloor)
			}
			if len(verbatimFloors) > 0 {
				note := fmt.Sprintf("（%s 已在上文原文中，无需重复读取，请直接查看上文。）", formatFloorRanges(verbatimFloors))
				if out == "" {
					out = note
				} else {
					out += "\n\n" + note
				}
			}
			return out, nil
		},
	}
}

func (tb *Toolbox) diceRollTool() llm.Tool {
	return llm.Tool{
		Name:        "dice_roll",
		Description: "掷骰子，支持 NdM、NdM+K、NdM-K，多个项可用 + 连接（N<=100，M<=1000）（仅在正文生成阶段可用）",
		Schema:      json.RawMessage(`{"type":"object","properties":{"expr":{"type":"string","description":"骰子表达式，例如 2d6+3"}},"required":["expr"]}`),
		Execute: func(_ context.Context, input json.RawMessage) (string, error) {
			var args struct {
				Expr string `json:"expr"`
			}
			if err := json.Unmarshal(input, &args); err != nil {
				return "", fmt.Errorf("参数格式错误：%v", err)
			}
			out, err := tb.evalDice(args.Expr)
			if err != nil {
				return "", err
			}
			return out, nil
		},
	}
}

func (tb *Toolbox) evalDice(expr string) (string, error) {
	res, err := dice.Eval(expr, dice.DefaultMaxCount, dice.DefaultMaxSides, tb.randIntN)
	if err != nil {
		return "", err
	}
	return res.Summary, nil
}

func (tb *Toolbox) readDraftTool() llm.Tool {
	return llm.Tool{
		Name:        "read_draft",
		Description: "读取当前草稿全文（仅在审稿、润色、修改阶段可用）。",
		Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
		Execute: func(_ context.Context, _ json.RawMessage) (string, error) {
			if tb.Draft == nil {
				return "", nil
			}
			return *tb.Draft, nil
		},
	}
}

func (tb *Toolbox) editDraftTool() llm.Tool {
	return llm.Tool{
		Name:        "edit_draft",
		Description: "精确替换草稿中的一段文本，old 必须在草稿中恰好出现一次（仅在审稿、润色、修改阶段可用）。",
		Schema:      json.RawMessage(`{"type":"object","properties":{"old":{"type":"string","description":"原文本片段"},"new":{"type":"string","description":"替换后的文本"}},"required":["old","new"]}`),
		Execute: func(_ context.Context, input json.RawMessage) (string, error) {
			var args struct {
				Old string `json:"old"`
				New string `json:"new"`
			}
			if err := json.Unmarshal(input, &args); err != nil {
				return "", fmt.Errorf("参数格式错误：%v", err)
			}
			if tb.Draft == nil {
				return "", errors.New("当前没有可编辑的草稿")
			}
			if args.Old == "" {
				return "", errors.New("参数 old 不能为空")
			}
			cnt := strings.Count(*tb.Draft, args.Old)
			if cnt == 0 {
				return "", errors.New("未在草稿中找到目标文本，请确认原文完全一致")
			}
			if cnt > 1 {
				return "", fmt.Errorf("目标文本在草稿中出现了 %d 次，请提供更长上下文使其唯一匹配", cnt)
			}
			*tb.Draft = strings.Replace(*tb.Draft, args.Old, args.New, 1)
			if tb.OnEdit != nil {
				tb.OnEdit(args.Old, args.New)
			}
			return "已修改", nil
		},
	}
}

func (tb *Toolbox) commitDraftTool() llm.Tool {
	return llm.Tool{
		Name:        "commit_draft",
		Description: "确认并提交当前草稿（仅在审稿、润色、修改阶段可用）。",
		Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
		Execute: func(_ context.Context, _ json.RawMessage) (string, error) {
			tb.Committed = true
			return "已提交", nil
		},
	}
}

func (tb *Toolbox) stateGetTool() llm.Tool {
	return llm.Tool{
		Name:        "state_get",
		Description: "读取当前结构化状态。传入 path 时返回该路径的值（JSON）及描述、更新规则、是否可扩展；path 留空时返回完整状态视图（仅在正文生成、修改、状态提取阶段可用）。",
		Schema:      json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"可选的状态路径，如 \"理.好感度\" 或 \"背包[0]\"；留空则返回完整状态视图。"}}}`),
		Execute: func(_ context.Context, input json.RawMessage) (string, error) {
			if tb.State == nil || !tb.State.HasState() {
				return "", errors.New("当前聊天没有启用结构化状态")
			}
			var args struct {
				Path string `json:"path"`
			}
			if len(strings.TrimSpace(string(input))) > 0 {
				if err := json.Unmarshal(input, &args); err != nil {
					return "", fmt.Errorf("参数格式错误：%v", err)
				}
			}
			p := strings.TrimSpace(args.Path)
			if p == "" {
				view := tb.State.View(0)
				if view == "" {
					return "（当前状态为空）", nil
				}
				return view, nil
			}
			val, node, err := tb.State.Get(p)
			if err != nil {
				return "", fmt.Errorf("读取状态失败：%v", err)
			}
			unwrapped := state.UnwrapInner(val, node)
			resp := struct {
				Path        string              `json:"path"`
				Value       *state.OrderedValue `json:"value"`
				Description string              `json:"description,omitempty"`
				Rule        string              `json:"rule,omitempty"`
				Extensible  bool                `json:"extensible"`
			}{
				Path:  p,
				Value: unwrapped,
			}
			if node != nil {
				resp.Description = node.Description
				resp.Rule = node.Rule
				resp.Extensible = node.Extensible
			}
			b, err := json.Marshal(resp)
			if err != nil {
				return "", err
			}
			return string(b), nil
		},
	}
}

func (tb *Toolbox) statePatchTool() llm.Tool {
	return llm.Tool{
		Name:        "state_patch",
		Description: `按顺序更新当前结构化状态。op 支持 set（设置值）、add（数值增减或数组追加元素）、assign（对象合并或在可增删节点按键赋值）、remove（删除键或数组元素）（仅在正文生成、状态提取以及修改最新楼层时可用）。示例：{"ops":[{"op":"add","path":"理.好感度","value":5},{"op":"set","path":"理.心情","value":"开心"},{"op":"assign","path":"背包","value":"手电筒"},{"op":"remove","path":"背包","key":"旧钥匙"}]}`,
		Schema:      json.RawMessage(`{"type":"object","properties":{"ops":{"type":"array","description":"按顺序执行的状态修改操作列表","items":{"type":"object","properties":{"op":{"type":"string","enum":["set","add","assign","remove"],"description":"操作类型"},"path":{"type":"string","description":"目标路径，如 \"理.好感度\" 或 \"背包\""},"key":{"description":"可选键名或下标（assign/remove 等操作时使用）"},"value":{"description":"新值、增量或要追加的内容（任意 JSON 值）"}},"required":["op","path"]}}},"required":["ops"]}`),
		Execute: func(_ context.Context, input json.RawMessage) (string, error) {
			if tb.State == nil || !tb.State.HasState() {
				return "", errors.New("当前聊天没有启用结构化状态")
			}
			var args struct {
				Ops []state.PatchOp `json:"ops"`
			}
			if err := json.Unmarshal(input, &args); err != nil {
				return "", fmt.Errorf("参数格式错误：%v", err)
			}
			if len(args.Ops) == 0 {
				return "", errors.New("ops 不能为空")
			}
			results := tb.State.Apply(args.Ops)
			b, err := json.Marshal(results)
			if err != nil {
				return "", err
			}
			return string(b), nil
		},
	}
}

func (tb *Toolbox) wikiSearchTool() llm.Tool {
	return llm.Tool{
		Name:        "wiki_search",
		Description: "查询百科（维基百科、萌娘百科、PRTS 等）上的条目，适合查同人原作的人物、设定和剧情（正文生成、润色、修改阶段可用；审稿阶段不可用）",
		Schema:      json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"查询关键词"}},"required":["query"]}`),
		Execute: func(ctx context.Context, input json.RawMessage) (string, error) {
			var args struct {
				Query string `json:"query"`
			}
			if err := json.Unmarshal(input, &args); err != nil {
				return fmt.Sprintf("参数格式错误：%v", err), nil
			}
			out, err := tb.Web.WikiSearch(ctx, args.Query)
			if err != nil {
				return fmt.Sprintf("查百科失败：%v", err), nil
			}
			return out, nil
		},
	}
}

func (tb *Toolbox) webSearchTool() llm.Tool {
	return llm.Tool{
		Name:        "web_search",
		Description: "用搜索引擎搜索网页，返回标题、链接和摘要（正文生成、润色、修改阶段可用；审稿阶段不可用）",
		Schema:      json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"搜索关键词"}},"required":["query"]}`),
		Execute: func(ctx context.Context, input json.RawMessage) (string, error) {
			var args struct {
				Query string `json:"query"`
			}
			if err := json.Unmarshal(input, &args); err != nil {
				return fmt.Sprintf("参数格式错误：%v", err), nil
			}
			out, err := tb.Web.WebSearch(ctx, args.Query)
			if err != nil {
				return fmt.Sprintf("搜索网页失败：%v", err), nil
			}
			return out, nil
		},
	}
}

func (tb *Toolbox) webFetchTool() llm.Tool {
	return llm.Tool{
		Name:        "web_fetch",
		Description: "读取网页或百科条目的正文，长文用 offset 分段读取（正文生成、润色、修改阶段可用；审稿阶段不可用）",
		Schema:      json.RawMessage(`{"type":"object","properties":{"url":{"type":"string","description":"网页或百科条目 URL"},"offset":{"type":"integer","description":"可选，从第几个字开始读取"}},"required":["url"]}`),
		Execute: func(ctx context.Context, input json.RawMessage) (string, error) {
			var args struct {
				URL    string `json:"url"`
				Offset int    `json:"offset"`
			}
			if err := json.Unmarshal(input, &args); err != nil {
				return fmt.Sprintf("参数格式错误：%v", err), nil
			}
			out, err := tb.Web.WebFetch(ctx, args.URL, args.Offset)
			if err != nil {
				return fmt.Sprintf("读取网页失败：%v", err), nil
			}
			return out, nil
		},
	}
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "..."
}

func snippetAround(s string, matchByteStart, matchByteLen, contextRunes int) string {
	prefixRunes := []rune(s[:matchByteStart])
	matchEnd := matchByteStart + matchByteLen
	if matchEnd > len(s) {
		matchEnd = len(s)
	}
	matchRunes := []rune(s[matchByteStart:matchEnd])
	suffixRunes := []rune(s[matchEnd:])

	start := len(prefixRunes) - contextRunes
	lead := ""
	if start > 0 {
		lead = "..."
	} else {
		start = 0
	}

	tail := ""
	end := contextRunes
	if len(suffixRunes) > end {
		tail = "..."
	} else {
		end = len(suffixRunes)
	}

	return lead + string(prefixRunes[start:]) + string(matchRunes) + string(suffixRunes[:end]) + tail
}
