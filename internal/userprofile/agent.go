package userprofile

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

//go:embed prompt.md
var systemPromptMD string

const (
	maxSignalsPerRun  = 40
	defaultMaxSteps   = 16
	agentRunTimeout   = 10 * time.Minute
	signalTextMaxRune = 3000
	userMsgMaxRune    = 2000
	userMsgMaxCount   = 20
	listInstMaxRune   = 60
)

// RunFunc matches llm.Run for dependency injection in tests.
type RunFunc func(ctx context.Context, target *llm.Target, req llm.Request, tools []llm.Tool, maxSteps int, toolChoice string) (<-chan llm.Event, error)

// AgentInput supplies dependencies and configuration for one background USER.md update run.
type AgentInput struct {
	Store       *store.Store
	Log         *slog.Logger
	Run         RunFunc
	Target      *llm.Target
	ProfileID   *uint64
	ProfileName string
	MaxSteps    int
}

type agentCallSummary struct {
	Name   string `json:"name"`
	Input  string `json:"input,omitempty"`
	Output string `json:"output,omitempty"`
}

type agentRunSteps struct {
	Signals   int                `json:"signals"`
	Calls     []agentCallSummary `json:"calls,omitempty"`
	Reasoning string             `json:"reasoning,omitempty"`
}

// RunAgent processes up to 40 unprocessed signals with a tool-loop Agent that incrementally edits USER.md.
// On success, processed signals are marked processed and LastRunAt is updated.
// On failure, signals remain unprocessed and the error is recorded on the AgentRun.
func RunAgent(ctx context.Context, in AgentInput) (int, error) {
	if in.Store == nil {
		return 0, errors.New("userprofile: store is nil")
	}
	log := in.Log
	if log == nil {
		log = slog.Default()
	}
	runFn := in.Run
	if runFn == nil {
		runFn = llm.Run
	}
	maxSteps := in.MaxSteps
	if maxSteps <= 0 {
		maxSteps = defaultMaxSteps
	}

	signals, err := in.Store.ListUnprocessedSignals(ctx, maxSignalsPerRun)
	if err != nil {
		return 0, fmt.Errorf("list unprocessed signals: %w", err)
	}
	if len(signals) == 0 {
		return 0, nil
	}

	prof, err := in.Store.GetUserProfile(ctx)
	if err != nil {
		return 0, fmt.Errorf("load user profile: %w", err)
	}
	currentDoc := string(prof.Content)
	if strings.TrimSpace(currentDoc) == "" {
		currentDoc = Template
	}

	var modelName string
	var secrets []string
	var pricing *llm.Pricing
	if in.Target != nil {
		modelName = in.Target.Model
		secrets = in.Target.SecretValues()
		pricing = in.Target.Pricing
	}

	runRec := &model.AgentRun{
		ChatID:      0,
		Kind:        "user_profile",
		Status:      "running",
		ProfileID:   in.ProfileID,
		ProfileName: in.ProfileName,
		Model:       modelName,
	}
	if err := in.Store.CreateAgentRun(ctx, runRec); err != nil {
		return 0, fmt.Errorf("create user_profile agent run: %w", err)
	}

	start := time.Now()
	batchByID := make(map[uint64]model.UserSignal, len(signals))
	sigIDs := make([]uint64, len(signals))
	for i, sig := range signals {
		batchByID[sig.ID] = sig
		sigIDs[i] = sig.ID
	}

	userMsg := buildAgentUserMessage(ctx, in.Store, currentDoc, signals)
	tools := buildAgentTools(in.Store, &currentDoc, batchByID)

	req := llm.Request{
		Messages: []llm.Message{
			{Role: "system", Parts: []llm.Part{{Text: strings.TrimSpace(systemPromptMD)}}},
			{Role: "user", Parts: []llm.Part{{Text: userMsg}}},
		},
	}

	runCtx, cancel := context.WithTimeout(ctx, agentRunTimeout)
	defer cancel()

	var (
		usage        model.TokenUsage
		stepCosts    []llm.StepCost
		doneCost     *float64
		reasoningBuf strings.Builder
		calls        []agentCallSummary
	)

	finishErr := func(runErr error) (int, error) {
		status := "error"
		if ctx.Err() != nil || errors.Is(runErr, context.Canceled) {
			status = "cancelled"
		}
		sanitized := llm.SanitizeError(runErr, secrets...)
		errMsg := truncateRunes(sanitized.Error(), 500)
		stepsBytes, _ := json.Marshal(agentRunSteps{
			Signals:   len(signals),
			Calls:     calls,
			Reasoning: reasoningBuf.String(),
		})
		costUSD, costSource := llm.ComputeRunCost(stepCosts, usage, doneCost, pricing)
		dbCtx, dbCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer dbCancel()
		if dbErr := in.Store.FinishAgentRunWithMetrics(dbCtx, runRec.ID, status, errMsg, model.LongText(stepsBytes), usage, store.AgentRunMetrics{
			DurationMs: time.Since(start).Milliseconds(),
			CostUSD:    costUSD,
			CostSource: costSource,
		}); dbErr != nil {
			log.Warn("finish failed user_profile run error", "run_id", runRec.ID, "err", dbErr)
		}
		return 0, sanitized
	}

	evCh, err := runFn(runCtx, in.Target, req, tools, maxSteps, "auto")
	if err != nil {
		return finishErr(err)
	}

	gotDone := false
	for ev := range evCh {
		switch ev.Kind {
		case llm.EventReasoning:
			reasoningBuf.WriteString(ev.Text)
		case llm.EventToolCall:
			if ev.ToolCall != nil {
				calls = append(calls, agentCallSummary{
					Name:  ev.ToolCall.Name,
					Input: truncateRunes(strings.TrimSpace(string(ev.ToolCall.Input)), 300),
				})
			}
		case llm.EventToolResult:
			if ev.ToolResult != nil && len(calls) > 0 {
				calls[len(calls)-1].Output = truncateRunes(strings.TrimSpace(ev.ToolResult.Output), 500)
			}
		case llm.EventStepEnd:
			stepCosts = append(stepCosts, llm.StepCost{
				Usage:           ev.Usage,
				UpstreamCostUSD: ev.CostUSD,
			})
		case llm.EventDone:
			usage = ev.Usage
			doneCost = ev.CostUSD
			gotDone = true
		case llm.EventError:
			return finishErr(ev.Err)
		}
	}
	if ctx.Err() != nil {
		return finishErr(ctx.Err())
	}
	if !gotDone {
		return finishErr(errors.New("user_profile llm stream ended without done event"))
	}

	if err := in.Store.MarkSignalsProcessed(ctx, sigIDs); err != nil {
		return finishErr(fmt.Errorf("mark signals processed: %w", err))
	}
	if err := in.Store.TouchUserProfileRun(ctx, time.Now().UTC()); err != nil {
		log.Warn("touch user profile run timestamp failed", "err", err)
	}

	stepsBytes, _ := json.Marshal(agentRunSteps{
		Signals:   len(signals),
		Calls:     calls,
		Reasoning: reasoningBuf.String(),
	})
	costUSD, costSource := llm.ComputeRunCost(stepCosts, usage, doneCost, pricing)
	if err := in.Store.FinishAgentRunWithMetrics(ctx, runRec.ID, "done", "", model.LongText(stepsBytes), usage, store.AgentRunMetrics{
		DurationMs: time.Since(start).Milliseconds(),
		CostUSD:    costUSD,
		CostSource: costSource,
	}); err != nil {
		log.Warn("finish user_profile agent run failed", "run_id", runRec.ID, "err", err)
	}

	return len(signals), nil
}

func buildAgentUserMessage(ctx context.Context, st *store.Store, doc string, signals []model.UserSignal) string {
	charNames := make(map[uint64]string)
	charNameOf := func(id uint64) string {
		if name, ok := charNames[id]; ok {
			return name
		}
		name := fmt.Sprintf("#%d", id)
		if ch, err := st.GetCharacter(ctx, id); err == nil && ch.Name != "" {
			name = ch.Name
		}
		charNames[id] = name
		return name
	}

	floorOf := func(msgID uint64) string {
		if msgID == 0 {
			return "?"
		}
		branch, err := st.Branch(ctx, msgID)
		if err != nil || len(branch) == 0 {
			return "?"
		}
		return fmt.Sprintf("%d", len(branch)-1)
	}

	var b strings.Builder
	b.WriteString("【当前 USER.md】\n")
	b.WriteString(doc)
	if !strings.HasSuffix(doc, "\n") {
		b.WriteByte('\n')
	}
	b.WriteString("\n【本批未处理信号】\n")
	for _, sig := range signals {
		line := fmt.Sprintf("#%d %s · 卡「%s」 · 聊天 #%d · 楼层 %s",
			sig.ID, sig.Kind, charNameOf(sig.CharacterID), sig.ChatID, floorOf(sig.MessageID))
		switch sig.Kind {
		case "swipe_choice":
			line += fmt.Sprintf(" · 放弃 %d 个", len(sig.RejectedIDs))
		case "fix", "polish":
			inst := strings.ReplaceAll(strings.TrimSpace(string(sig.Text)), "\n", " ")
			if inst != "" {
				line += " · " + truncateRunes(inst, listInstMaxRune)
			}
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func buildAgentTools(st *store.Store, currentDoc *string, batchByID map[uint64]model.UserSignal) []llm.Tool {
	batchChats := make(map[uint64]bool, len(batchByID))
	for _, sig := range batchByID {
		batchChats[sig.ChatID] = true
	}
	return []llm.Tool{
		{
			Name:        "profile_read",
			Description: "读取当前完整的 USER.md 文档内容",
			Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
			Execute: func(ctx context.Context, _ json.RawMessage) (string, error) {
				if fresh, err := st.GetUserProfile(ctx); err == nil && strings.TrimSpace(string(fresh.Content)) != "" {
					*currentDoc = string(fresh.Content)
				}
				return *currentDoc, nil
			},
		},
		{
			Name:        "profile_edit",
			Description: "在 USER.md 中精确替换一段唯一出现的文本，不能修改「用户自述」段",
			Schema:      json.RawMessage(`{"type":"object","properties":{"old":{"type":"string","description":"原文中恰好出现一次的片段"},"new":{"type":"string","description":"替换后的文本"}},"required":["old","new"]}`),
			Execute: func(ctx context.Context, input json.RawMessage) (string, error) {
				var args struct {
					Old string `json:"old"`
					New string `json:"new"`
				}
				if err := json.Unmarshal(input, &args); err != nil {
					return fmt.Sprintf("参数格式错误：%v", err), nil
				}
				// Edit the stored doc, not the copy from run start: the user may have saved
				// USER.md from the settings modal while this run was in flight.
				fresh, err := st.GetUserProfile(ctx)
				if err != nil {
					return fmt.Sprintf("读取文档失败：%v", err), nil
				}
				doc := string(fresh.Content)
				if strings.TrimSpace(doc) == "" {
					doc = Template
				}
				if err := GuardEdit(doc, args.Old, args.New); err != nil {
					return err.Error(), nil
				}
				updated := strings.Replace(doc, args.Old, args.New, 1)
				if err := st.SaveUserProfileContent(ctx, updated); err != nil {
					return fmt.Sprintf("保存失败：%v", err), nil
				}
				*currentDoc = updated
				return "ok", nil
			},
		},
		{
			Name:        "signal_read",
			Description: "读取本批次内某条信号的详细证据",
			Schema:      json.RawMessage(`{"type":"object","properties":{"id":{"type":"integer","description":"信号 ID"}},"required":["id"]}`),
			Execute: func(ctx context.Context, input json.RawMessage) (string, error) {
				var args struct {
					ID uint64 `json:"id"`
				}
				if err := json.Unmarshal(input, &args); err != nil {
					return fmt.Sprintf("参数格式错误：%v", err), nil
				}
				sig, ok := batchByID[args.ID]
				if !ok {
					return "信号不在当前批次中", nil
				}
				return readSignalEvidence(ctx, st, sig), nil
			},
		},
		{
			Name:        "user_messages",
			Description: "读取某场聊天当前分支上指定楼层范围内的用户消息，最多返回 20 条",
			Schema:      json.RawMessage(`{"type":"object","properties":{"chat_id":{"type":"integer","description":"聊天 ID"},"from_floor":{"type":"integer","description":"起始楼层（含）"},"to_floor":{"type":"integer","description":"结束楼层（含）"}},"required":["chat_id","from_floor","to_floor"]}`),
			Execute: func(ctx context.Context, input json.RawMessage) (string, error) {
				var args struct {
					ChatID    uint64 `json:"chat_id"`
					FromFloor int    `json:"from_floor"`
					ToFloor   int    `json:"to_floor"`
				}
				if err := json.Unmarshal(input, &args); err != nil {
					return fmt.Sprintf("参数格式错误：%v", err), nil
				}
				// Only chats that produced a signal in this batch: an ID guess must not reach
				// a chat the user left out of the profile scope.
				if !batchChats[args.ChatID] {
					return "只能读取本批信号涉及的聊天", nil
				}
				return readUserMessages(ctx, st, args.ChatID, args.FromFloor, args.ToFloor), nil
			},
		},
	}
}

func readSignalEvidence(ctx context.Context, st *store.Store, sig model.UserSignal) string {
	var b strings.Builder
	loadMsg := func(id uint64) (*model.Message, bool) {
		m, err := st.GetMessage(ctx, id)
		if errors.Is(err, gorm.ErrRecordNotFound) || err != nil {
			return nil, false
		}
		return m, true
	}

	switch sig.Kind {
	case "swipe_choice":
		sel, ok := loadMsg(sig.MessageID)
		if !ok {
			b.WriteString("【选中的回复】\n证据已删除\n")
		} else {
			if sel.ParentID != nil {
				if parent, pOK := loadMsg(*sel.ParentID); pOK {
					b.WriteString("【前一条用户消息】\n")
					b.WriteString(truncateEvidence(string(parent.Content), signalTextMaxRune))
					b.WriteString("\n\n")
				} else {
					b.WriteString("【前一条用户消息】\n证据已删除\n\n")
				}
			}
			b.WriteString("【选中的回复】\n")
			b.WriteString(truncateEvidence(string(sel.Content), signalTextMaxRune))
			b.WriteByte('\n')
		}
		for i, rejID := range sig.RejectedIDs {
			b.WriteString(fmt.Sprintf("\n【放弃的回复 %d】\n", i+1))
			if rej, rOK := loadMsg(rejID); rOK {
				b.WriteString(truncateEvidence(string(rej.Content), signalTextMaxRune))
			} else {
				b.WriteString("证据已删除")
			}
			b.WriteByte('\n')
		}

	case "fix", "polish":
		b.WriteString("【用户指令】\n")
		b.WriteString(truncateEvidence(string(sig.Text), signalTextMaxRune))
		b.WriteString("\n\n【目标消息当前正文】\n")
		if target, ok := loadMsg(sig.MessageID); ok {
			b.WriteString(truncateEvidence(string(target.Content), signalTextMaxRune))
		} else {
			b.WriteString("证据已删除")
		}

	case "edit":
		b.WriteString("【修改前】\n")
		b.WriteString(truncateEvidence(string(sig.Before), signalTextMaxRune))
		b.WriteString("\n\n【修改后】\n")
		b.WriteString(truncateEvidence(string(sig.After), signalTextMaxRune))

	case "user_message":
		msg, ok := loadMsg(sig.MessageID)
		if !ok {
			return "证据已删除"
		}
		if msg.ParentID != nil {
			b.WriteString("【前一条 AI 回复】\n")
			if prev, pOK := loadMsg(*msg.ParentID); pOK {
				b.WriteString(truncateEvidence(string(prev.Content), signalTextMaxRune))
			} else {
				b.WriteString("证据已删除")
			}
			b.WriteString("\n\n")
		}
		b.WriteString("【用户消息】\n")
		b.WriteString(truncateEvidence(string(msg.Content), signalTextMaxRune))

	default:
		return fmt.Sprintf("未知信号类型：%s", sig.Kind)
	}
	return strings.TrimSpace(b.String())
}

func readUserMessages(ctx context.Context, st *store.Store, chatID uint64, fromFloor, toFloor int) string {
	ch, err := st.GetChat(ctx, chatID)
	if err != nil || ch.CurrentLeafID == nil {
		return "聊天不存在或没有消息"
	}
	branch, err := st.Branch(ctx, *ch.CurrentLeafID)
	if err != nil {
		return "读取聊天分支失败"
	}
	if fromFloor < 0 {
		fromFloor = 0
	}
	if toFloor < fromFloor {
		return "该楼层范围内没有用户消息"
	}

	var parts []string
	for floor, m := range branch {
		if floor < fromFloor || floor > toFloor {
			continue
		}
		if m.Role != "user" {
			continue
		}
		parts = append(parts, fmt.Sprintf("楼层 #%d：\n%s", floor, truncateEvidence(string(m.Content), userMsgMaxRune)))
		if len(parts) >= userMsgMaxCount {
			break
		}
	}
	if len(parts) == 0 {
		return "该楼层范围内没有用户消息"
	}
	return strings.Join(parts, "\n\n")
}

func truncateEvidence(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return fmt.Sprintf("%s\n[已截断，原长 %d 字]", string(runes[:maxRunes]), len(runes))
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max]) + "…"
}
