package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
)

const (
	extractMaxSteps = 4
	extractTimeout  = 5 * time.Minute
)

const extractSystemPrompt = `你是一个结构化状态兜底提取助手。你的职责是在回合结束后，对比本回合开始时的状态视图、主流程已经执行过的 state_patch 操作，以及本回合的用户输入和 AI 正文，找出正文中已经明确发生、但当前状态尚未反映的变化（例如漏记的好感度波动、位置转移、物品增减、服饰/心情/时间变化）。
规则：
1. 只提取正文中明确发生且尚未被主流程 state_patch 覆盖的变化，不要重复执行相同的增减操作。
2. 如不确定当前值，先调用 state_get 查看；需要修改时调用 state_patch。
3. 若状态已经与正文一致，无需修改，直接简短回复「无需补充」。`

// ExtractInput configures a background state extraction pass after an assistant message commits.
type ExtractInput struct {
	Store            *store.Store
	Log              *slog.Logger
	RunFn            RunFunc
	ChatID           uint64
	AssistantMsgID   uint64
	ParentSnapshotID *uint64
	Connection       *model.Connection
	InitialStateView string
	MainPatches      []state.PatchOp
	UserText         string
	AssistantText    string
}

// RunStateExtract inspects the committed turn and applies any missed state changes via state_get/state_patch
// using maxSteps=4, updating or creating the assistant message's StateSnapshot and recording AgentRun(state_extract).
func RunStateExtract(ctx context.Context, in ExtractInput) error {
	if in.Store == nil || in.Connection == nil {
		return nil
	}
	log := in.Log
	if log == nil {
		log = slog.Default()
	}
	runFn := in.RunFn
	if runFn == nil {
		runFn = llm.Run
	}

	ss, err := in.Store.GetStateSchema(ctx, in.ChatID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load state schema: %w", err)
	}

	msg, err := in.Store.GetMessage(ctx, in.AssistantMsgID)
	if err != nil {
		return fmt.Errorf("load assistant message: %w", err)
	}

	var curData *state.OrderedValue
	var curSnap *model.StateSnapshot
	isOwnSnapshot := false
	if msg.StateSnapshotID != nil {
		snap, err := in.Store.GetSnapshotByID(ctx, *msg.StateSnapshotID)
		if err != nil {
			return fmt.Errorf("load current snapshot: %w", err)
		}
		curSnap = snap
		isOwnSnapshot = snap.MessageID == msg.ID && (in.ParentSnapshotID == nil || snap.ID != *in.ParentSnapshotID)
		parsed, err := state.ParseJSON([]byte(snap.Data))
		if err != nil {
			return fmt.Errorf("parse current snapshot: %w", err)
		}
		curData = parsed
	} else {
		curData = &state.OrderedValue{Kind: state.KindObject}
	}

	ws := NewWorkingState(curData, ss.Schema, msg.StateSnapshotID)
	if !ws.HasState() {
		return nil
	}

	run := &model.AgentRun{
		ChatID:    in.ChatID,
		MessageID: &msg.ID,
		Kind:      "state_extract",
		Status:    "running",
	}
	if err := in.Store.CreateAgentRun(ctx, run); err != nil {
		return fmt.Errorf("create extract agent run: %w", err)
	}

	userPrompt := buildExtractPrompt(in)
	req := llm.Request{
		Messages: []llm.Message{
			{Role: "system", Parts: []llm.Part{{Text: extractSystemPrompt}}},
			{Role: "user", Parts: []llm.Part{{Text: userPrompt}}},
		},
	}

	tb := &Toolbox{State: ws}
	runCtx, cancel := context.WithTimeout(ctx, extractTimeout)
	defer cancel()

	evCh, err := runFn(runCtx, in.Connection, req, tb.StateTools(), extractMaxSteps, "auto")
	if err != nil {
		finishExtractFailed(ctx, in.Store, log, run.ID, in.Connection.APIKey, nil, "", err)
		return sanitizeError(err, in.Connection.APIKey)
	}

	res, err := consumeLoopEvents(evCh, func(Event) {}, consumeOpts{})
	if err != nil {
		finishExtractFailed(ctx, in.Store, log, run.ID, in.Connection.APIKey, res.summaries, res.reasoning, err)
		return sanitizeError(err, in.Connection.APIKey)
	}

	if ws.Dirty {
		dataBytes, err := ws.MarshalData()
		if err != nil {
			finishExtractFailed(ctx, in.Store, log, run.ID, in.Connection.APIKey, res.summaries, res.reasoning, err)
			return err
		}
		if isOwnSnapshot && curSnap != nil {
			if err := in.Store.UpdateSnapshot(ctx, curSnap.ID, model.LongText(dataBytes)); err != nil {
				finishExtractFailed(ctx, in.Store, log, run.ID, in.Connection.APIKey, res.summaries, res.reasoning, err)
				return err
			}
		} else {
			newSnap := &model.StateSnapshot{
				ChatID:    in.ChatID,
				MessageID: msg.ID,
				Data:      model.LongText(dataBytes),
			}
			if err := in.Store.SaveSnapshot(ctx, newSnap); err != nil {
				finishExtractFailed(ctx, in.Store, log, run.ID, in.Connection.APIKey, res.summaries, res.reasoning, err)
				return err
			}
			if err := in.Store.UpdateMessageSnapshot(ctx, msg.ID, &newSnap.ID); err != nil {
				finishExtractFailed(ctx, in.Store, log, run.ID, in.Connection.APIKey, res.summaries, res.reasoning, err)
				return err
			}
		}
		if ws.SchemaChanged {
			if err := in.Store.SaveStateSchema(ctx, &model.StateSchema{
				ChatID: in.ChatID,
				Schema: ws.Schema,
			}); err != nil {
				finishExtractFailed(ctx, in.Store, log, run.ID, in.Connection.APIKey, res.summaries, res.reasoning, err)
				return err
			}
		}
	}

	stepsBytes, _ := json.Marshal(turnRunSteps{
		Steps:     res.summaries,
		Reasoning: res.reasoning,
	})
	if err := in.Store.FinishAgentRun(ctx, run.ID, "done", "", model.LongText(stepsBytes), res.usage); err != nil {
		log.Warn("finish state_extract agent run failed", "run_id", run.ID, "err", err)
	}
	return nil
}

func finishExtractFailed(ctx context.Context, st *store.Store, log *slog.Logger, runID uint64, apiKey string, summaries []stepSummary, reasoning string, err error) {
	status := "error"
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		status = "cancelled"
	}
	stepsBytes, _ := json.Marshal(turnRunSteps{
		Steps:     summaries,
		Reasoning: reasoning,
	})
	dbCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if dbErr := st.FinishAgentRun(dbCtx, runID, status, shortError(err, apiKey), model.LongText(stepsBytes), model.TokenUsage{}); dbErr != nil {
		log.Warn("finish failed state_extract run error", "run_id", runID, "err", dbErr)
	}
}

func buildExtractPrompt(in ExtractInput) string {
	var b strings.Builder
	b.WriteString("【本回合开始时状态】\n")
	if strings.TrimSpace(in.InitialStateView) != "" {
		b.WriteString(in.InitialStateView)
	} else {
		b.WriteString("（空）")
	}

	b.WriteString("\n\n【主流程已执行过的 state_patch】\n")
	if len(in.MainPatches) > 0 {
		if raw, err := json.Marshal(in.MainPatches); err == nil {
			b.Write(raw)
		}
	} else {
		b.WriteString("（无）")
	}

	b.WriteString("\n\n【本回合用户输入】\n")
	b.WriteString(in.UserText)

	b.WriteString("\n\n【本回合 AI 正文】\n")
	b.WriteString(in.AssistantText)
	return b.String()
}
