package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/store"
	"github.com/ailelix/AgenTavern/internal/toolview"
)

const (
	polishMaxSteps       = 12
	defaultPolishInst    = "请润色上面这条回复的文笔、节奏和细节描写，保持原本人设、事实与剧情走向不变"
	fixInstPrefix        = "请按下面的修改意见修改上面这条回复，只改需要改的部分，其余内容保持不变"
	draftToolsHint       = "局部修改请用 edit_draft 逐处替换，改完调用 commit_draft；如果需要大段重写，不要用 edit_draft 和 commit_draft，直接输出完整的新正文，它会整体替换原文；需要核对设定或历史时可以用查资料工具，不需要时不必调用"
	fixStateWriteHint    = "当前状态已经包含这条回复造成的变化，只有修改意见涉及状态时才用 state_patch 补差额，不要重复应用"
	fixStateReadOnlyHint = "这是旧楼层，当前只能用 state_get 查看状态，不能修改状态"
	fixUnavailableHint   = "本阶段不可用 dice_roll"
	polishNoDiceHint     = "本阶段不可用 dice_roll"
	polishNoStateHint    = "本阶段不可用 dice_roll 和状态工具"
)

// rewriteMinRatio is how long (relative to the original) a tool-free final answer must be
// to count as a full rewrite rather than a stray remark like "好的，已修改".
const rewriteMinRatio = 0.3

// PolishInput supplies the context needed to run /polish or /fix on an existing assistant message.
type PolishInput struct {
	Store         *store.Store
	Log           *slog.Logger
	RunFn         RunFunc
	BuildFn       BuildFunc
	Chat          *model.Chat
	Character     *model.Character
	Persona       *model.Persona
	Preset        []model.PresetEntry
	Lore          []model.LoreEntry
	Lorebooks     map[uint64]string
	Regex         []model.RegexScript
	Branch        []model.Message // root -> target assistant message (inclusive)
	PromptBranch  []model.Message // raw window slice for ③ context; defaults to Branch when nil
	Memory                  *model.MemoryVersion
	StatePatchPruneAnchorID uint64
	UserProfile             string
	Target        *llm.Target
	TargetMsg     *model.Message
	Mode          string // "polish" | "fix" (empty falls back to instruction presence)
	Instruction   string
	Macros        prompt.Macros
	Model         string
	State         *WorkingState
	CanPatchState bool
	StateView     string
	Web           WebTools
	Render        func(tpl string) (string, error)
	Renderer      *ejs.Renderer
	Skills        []model.Skill
}

type polishEdit struct {
	Old string `json:"old"`
	New string `json:"new"`
}

type polishRunSteps struct {
	Instruction string        `json:"instruction,omitempty"`
	Original    string        `json:"original"`
	Edits       []polishEdit  `json:"edits"`
	Steps       []stepSummary `json:"steps,omitempty"`
	Reasoning   string        `json:"reasoning,omitempty"`
}

// RunPolish runs a revision Agent on an existing assistant message and updates Message.Content (and state for fix on leaf).
func RunPolish(ctx context.Context, in PolishInput, emit func(Event)) {
	log := in.Log
	if log == nil {
		log = slog.Default()
	}
	runFn := in.RunFn
	if runFn == nil {
		runFn = llm.Run
	}
	buildFn := in.BuildFn
	if buildFn == nil {
		buildFn = prompt.Build
	}

	mode := strings.TrimSpace(in.Mode)
	rawInst := strings.TrimSpace(in.Instruction)
	if mode == "" {
		if rawInst == "" {
			mode = "polish"
		} else {
			mode = "fix"
		}
	}

	hasState := in.State != nil && in.State.HasState()
	kind := "polish"
	var inst string
	var hints []string
	hints = append(hints, draftToolsHint)
	if mode == "fix" {
		kind = "fix"
		inst = fixInstPrefix + "\n\n修改意见：" + rawInst
		hints = append(hints, fixUnavailableHint)
		if hasState {
			if in.CanPatchState {
				hints = append(hints, fixStateWriteHint)
			} else {
				hints = append(hints, fixStateReadOnlyHint)
			}
		}
	} else {
		inst = defaultPolishInst
		if line := skillCheckLine(in.Skills); line != "" {
			inst = inst + "\n" + line
		}
		if rawInst != "" {
			inst = inst + "\n\n额外要求：" + rawInst
		}
		if hasState {
			hints = append(hints, polishNoStateHint)
		} else {
			hints = append(hints, polishNoDiceHint)
		}
	}

	original := string(in.TargetMsg.Content)
	draft := original

	userPrompt := fmt.Sprintf("%s\n%s\n\n当前正文：\n%s", inst, strings.Join(hints, "\n"), original)
	promptBase := in.Branch
	if in.PromptBranch != nil {
		promptBase = in.PromptBranch
	}
	buildBranch := append(slices.Clone(promptBase), model.Message{
		Role:    "user",
		Content: model.LongText(userPrompt),
	})

	staticMacros := prompt.StaticMacrosFrom(in.Character, in.Persona, in.Model)
	if staticMacros.Char == "" {
		staticMacros.Char = in.Macros.Char
	}
	if in.Persona == nil && in.Macros.User != "" {
		staticMacros.User = in.Macros.User
	}

	floorByMsgID := prompt.FloorMap(in.Branch)
	pruneAnchorID := in.StatePatchPruneAnchorID
	if pruneAnchorID == 0 {
		if a := memory.LatestStatePatchPruneAnchorOnBranch(in.Branch); a != nil {
			pruneAnchorID = *a
		}
	}

	built, err := buildFn(prompt.Input{
		Character:               in.Character,
		Persona:                 in.Persona,
		Preset:                  in.Preset,
		Lore:                    in.Lore,
		Lorebooks:               in.Lorebooks,
		Regex:                   in.Regex,
		Branch:                  buildBranch,
		Memory:                  in.Memory,
		FloorByMsgID:            floorByMsgID,
		StatePatchPruneAnchorID: pruneAnchorID,
		UserProfile:             in.UserProfile,
		StateView:               in.StateView,
		Model:                   in.Model,
		Render:                  in.Render,
		Renderer:                in.Renderer,
		Skills:                  in.Skills,
	})
	if err != nil {
		emit(Event{Kind: "error", Err: fmt.Errorf("build prompt: %w", err)})
		return
	}

	modelName := in.Model
	if modelName == "" && in.Target != nil {
		modelName = in.Target.Model
	}
	start := time.Now()
	run := &model.AgentRun{
		ChatID:    in.Chat.ID,
		MessageID: &in.TargetMsg.ID,
		Kind:      kind,
		Status:    "running",
		Model:     modelName,
	}
	if err := in.Store.CreateAgentRun(ctx, run); err != nil {
		emit(Event{Kind: "error", Err: fmt.Errorf("create agent run: %w", err)})
		return
	}

	inContext := collectInContextLoreIDs(promptBase, nil, in.Lore, nil, in.Render)

	phase := PhasePolish
	if mode == "fix" {
		phase = PhaseFix
	}
	var edits []polishEdit
	tb := &Toolbox{
		Character:           in.Character,
		Lore:                in.Lore,
		Branch:              in.Branch,
		State:               in.State,
		Web:                 in.Web,
		StaticMacros:        staticMacros,
		Render:              in.Render,
		InContext:           inContext,
		Draft:               &draft,
		Phase:               phase,
		CanPatchState:       in.CanPatchState,
		HasVerbatimBoundary: true,
		VerbatimStartFloor:  verbatimStartFloor(in.Branch, in.Memory),
		OnEdit: func(oldText, newText string) {
			edits = append(edits, polishEdit{Old: oldText, New: newText})
			emit(Event{Kind: "draft_edit", Old: oldText, New: newText})
		},
	}

	tools := tb.Tools()

	streamCtx, cancel := context.WithTimeout(ctx, streamTimeout)
	defer cancel()

	secrets := in.Target.SecretValues()
	evCh, err := runFn(streamCtx, in.Target, built.Request, tools, polishMaxSteps, "auto")
	if err != nil {
		finishFailedPolish(ctx, in.Store, log, run.ID, secrets, rawInst, original, edits, nil, "", err, emit)
		return
	}

	res, err := consumeLoopEvents(evCh, emit, consumeOpts{
		forwardText: true,
		forwardTool: true,
		lore:        toolview.NewLoreNames(in.Lore, in.Lorebooks),
	})
	if err != nil {
		finishFailedPolish(ctx, in.Store, log, run.ID, secrets, rawInst, original, edits, res.summaries, res.reasoning, err, emit)
		return
	}
	if ctx.Err() != nil {
		finishFailedPolish(ctx, in.Store, log, run.ID, secrets, rawInst, original, edits, res.summaries, res.reasoning, ctx.Err(), emit)
		return
	}

	hasStatePatch := mode == "fix" && in.CanPatchState && in.State != nil && (in.State.Dirty || len(in.State.AppliedPatches) > 0)
	if len(edits) == 0 && !tb.Committed && !hasStatePatch && isFullRewrite(res.finalDraft, original) {
		draft = strings.TrimSpace(res.finalDraft)
		edits = append(edits, polishEdit{Old: original, New: draft})
	}

	aiRules := prompt.Select(in.Regex, 2, false)
	storedContent := prompt.ApplyScripts(aiRules, draft, 0, in.Macros)

	var snapData []byte
	var schemaToSave *model.StateSchema
	if mode == "fix" && in.CanPatchState && in.State != nil && in.State.HasState() {
		if in.State.Dirty {
			snapData, err = in.State.MarshalData()
			if err != nil {
				finishFailedPolish(ctx, in.Store, log, run.ID, secrets, rawInst, original, edits, res.summaries, res.reasoning, err, emit)
				return
			}
		}
		if in.State.SchemaChanged {
			schemaToSave = &model.StateSchema{
				ChatID: in.Chat.ID,
				Schema: in.State.Schema,
			}
		}
	}

	newSnapID, err := in.Store.CommitRevision(ctx, in.TargetMsg, model.LongText(storedContent), snapData, schemaToSave)
	if err != nil {
		finishFailedPolish(ctx, in.Store, log, run.ID, secrets, rawInst, original, edits, res.summaries, res.reasoning, err, emit)
		return
	}

	stepsBytes, _ := json.Marshal(polishRunSteps{
		Instruction: rawInst,
		Original:    original,
		Edits:       edits,
		Steps:       res.summaries,
		Reasoning:   res.reasoning,
	})
	var pricing *llm.Pricing
	if in.Target != nil {
		pricing = in.Target.Pricing
	}
	costUSD, costSource := llm.ComputeRunCost(res.stepCosts, res.usage, res.doneCost, pricing)
	if err := in.Store.FinishAgentRunWithMetrics(ctx, run.ID, "done", "", model.LongText(stepsBytes), res.usage, store.AgentRunMetrics{
		DurationMs: time.Since(start).Milliseconds(),
		CostUSD:    costUSD,
		CostSource: costSource,
	}); err != nil {
		log.Warn("finish polish agent run failed", "run_id", run.ID, "err", err)
	}

	updated := *in.TargetMsg
	updated.Content = model.LongText(storedContent)
	if newSnapID != nil {
		updated.StateSnapshotID = newSnapID
	}
	emit(Event{
		Kind:    "done",
		Message: &updated,
		Usage:   res.usage,
	})
}

// isFullRewrite reports whether a tool-free final answer is a replacement body for original.
func isFullRewrite(final, original string) bool {
	final = strings.TrimSpace(final)
	if final == "" {
		return false
	}
	return float64(utf8.RuneCountInString(final)) >= rewriteMinRatio*float64(utf8.RuneCountInString(original))
}

func finishFailedPolish(ctx context.Context, st *store.Store, log *slog.Logger, runID uint64, secrets []string, instruction, original string, edits []polishEdit, steps []stepSummary, reasoning string, err error, emit func(Event)) {
	status := "error"
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		status = "cancelled"
	}
	stepsBytes, _ := json.Marshal(polishRunSteps{
		Instruction: instruction,
		Original:    original,
		Edits:       edits,
		Steps:       steps,
		Reasoning:   reasoning,
	})
	errMsg := shortError(err, secrets)

	dbCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if dbErr := st.FinishAgentRun(dbCtx, runID, status, errMsg, model.LongText(stepsBytes), model.TokenUsage{}); dbErr != nil {
		log.Warn("finish failed polish run error", "run_id", runID, "err", dbErr)
	}
	emit(Event{Kind: "error", Err: llm.SanitizeError(err, secrets...)})
}
