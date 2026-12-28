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
	"github.com/ailelix/AgenTavern/internal/macro"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
	"github.com/ailelix/AgenTavern/internal/toolview"
)

const (
	defaultMaxSteps    = 16
	reviewMaxSteps     = 6
	streamTimeout      = 30 * time.Minute
	callInputMaxRunes  = 300
	callOutputMaxRunes = 500
)

const reviewInstruction = "请审稿并核对上一轮生成的草稿：核对角色设定与上文历史（以末尾楼层范围说明为准，上文已有的直接看上文；仅在需要已摘要的更早楼层细节时才用 history_search / history_read，设定缺失时用 lore_search / lore_read），如发现设定冲突、剧情前后矛盾或文笔问题请用 edit_draft 修改；确认无误后调用 commit_draft 提交。本阶段不可用 dice_roll、状态和联网工具。"

// RunFunc matches llm.Run for dependency injection in tests.
type RunFunc func(ctx context.Context, target *llm.Target, req llm.Request, tools []llm.Tool, maxSteps int, toolChoice string) (<-chan llm.Event, error)

// BuildFunc matches prompt.Build for dependency injection in tests.
type BuildFunc func(in prompt.Input) (prompt.Built, error)

// Event represents a streaming update emitted by RunTurn and RunPolish.
type Event struct {
	Kind    string // "delta" | "reasoning" | "scratch" | "tool_call" | "tool_result" | "draft_edit" | "compacting" | "done" | "error"
	Step    int
	Total   int
	Text    string
	Name    string
	Summary string
	Old     string
	New     string
	Message *model.Message
	Usage   model.TokenUsage
	Err     error
}

// TurnCommit carries post-commit details passed to TurnInput.OnCommitted before Event "done".
type TurnCommit struct {
	AssistantMsg     *model.Message
	UserText         string
	InitialStateView string
	BaseSnapshotID   *uint64
	MainPatches      []state.PatchOp
	StickyInjects    []prompt.PTStickyInject
	FixedTokens      int
}

// TurnInput supplies all context required to execute one Agent narrative turn.
type TurnInput struct {
	Store             *store.Store
	Log               *slog.Logger
	RunFn             RunFunc
	BuildFn           BuildFunc
	Chat              *model.Chat
	Character         *model.Character
	Persona           *model.Persona
	Preset            []model.PresetEntry
	Lore              []model.LoreEntry
	Lorebooks         map[uint64]string
	Regex             []model.RegexScript
	Branch            []model.Message // full branch from root to parent (used for history_* tools)
	PromptBranch      []model.Message // raw window slice for ③ context; defaults to Branch when nil
	Memory                  *model.MemoryVersion
	StatePatchPruneAnchorID uint64
	UserProfile             string
	Target            *llm.Target
	ParentMsgID       uint64
	MaxSteps          int
	MaxContextTokens  int
	ReviewEnabled     bool
	Macros            prompt.Macros
	ProfileID         *uint64
	ProfileName       string
	Model             string
	State             *WorkingState
	StateView         string
	Web               WebTools
	Render            func(tpl string) (string, error)
	Renderer          *ejs.Renderer
	ChatVars          map[string]any
	ScriptInjects     []prompt.ScriptInject
	Skills            []model.Skill
	OnCommitted       func(TurnCommit)
	OnOverflowCompact func(ctx context.Context, emit func(Event)) (*model.MemoryVersion, []model.Message, bool, error)
}

// EstimateTurnToolsTokens estimates the token size of the unified tool list declared for a main turn.
func EstimateTurnToolsTokens(hasState bool, hasWeb bool) int {
	var ws *WorkingState
	if hasState {
		ws = &WorkingState{Schema: state.Schema{Root: &state.Node{Type: "object"}}}
	}
	var web WebTools
	if hasWeb {
		web = dummyWebTools{}
	}
	tb := &Toolbox{State: ws, Web: web, Phase: PhaseMain}
	return memory.EstimateToolsTokens(tb.Tools())
}

type dummyWebTools struct{}

func (dummyWebTools) WikiSearch(context.Context, string) (string, error)    { return "", nil }
func (dummyWebTools) WebSearch(context.Context, string) (string, error)     { return "", nil }
func (dummyWebTools) WebFetch(context.Context, string, int) (string, error) { return "", nil }

type callSummary struct {
	Name    string `json:"name"`
	Summary string `json:"summary,omitempty"`
	Input   string `json:"input,omitempty"`
	Output  string `json:"output,omitempty"`
	Error   string `json:"error,omitempty"`
}

type stepSummary struct {
	Step         int           `json:"step"`
	Pseudo       bool          `json:"pseudo,omitempty"`
	HadToolCalls bool          `json:"had_tool_calls"`
	Tools        []string      `json:"tools,omitempty"`
	Calls        []callSummary `json:"calls,omitempty"`
	TextLen      int           `json:"text_len"`
}

type turnRunSteps struct {
	Steps     []stepSummary `json:"steps"`
	Reasoning string        `json:"reasoning,omitempty"`
}

// RunTurn executes keyword pseudo-calls, the main tool loop, optional fallback draft generation,
// optional review, storage-side regexes, and persists the resulting assistant message and AgentRun.
func RunTurn(ctx context.Context, in TurnInput, emit func(Event)) {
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
	maxSteps := in.MaxSteps
	if maxSteps < 1 {
		maxSteps = defaultMaxSteps
	}

	staticMacros := prompt.StaticMacrosFrom(in.Character, in.Persona, in.Model)
	if staticMacros.Char == "" {
		staticMacros.Char = in.Macros.Char
	}
	if in.Persona == nil && in.Macros.User != "" {
		staticMacros.User = in.Macros.User
	}

	renderFn := in.Render
	if renderFn == nil && in.Renderer != nil {
		renderFn = in.Renderer.Render
	}
	var ptRT *prompt.PTRuntime
	if in.Renderer != nil {
		ptRT = prompt.NewPTRuntime(in.Renderer, in.Lorebooks, in.Lore, staticMacros)
		ptRT.SetPreset(in.Preset)
		ptRT.LoadStickyFromVars(in.ChatVars)
		ptRT.SetMacroEngine(macro.New(prompt.MacroEnvFrom(staticMacros, in.Branch, in.Renderer)))
	}

	loreNames := toolview.NewLoreNames(in.Lore, in.Lorebooks)

	// Step 1: Keyword scan (with PT preload/preprocessing/activewi) and synthetic step 0 pseudo-call placeholder.
	var retainedSteps []llm.ToolStep
	rawWindow := in.Branch
	if in.PromptBranch != nil {
		rawWindow = in.PromptBranch
	}
	var wiEffects *WIEffectsState
	if in.Store != nil && in.Chat != nil {
		if raw, _, err := in.Store.GetScopedVariables(ctx, "wi_effects", in.Chat.ID, ""); err == nil && len(raw) > 0 {
			var st WIEffectsState
			if json.Unmarshal(raw, &st) == nil {
				wiEffects = &st
			}
		} else if err != nil {
			log.Warn("load wi_effects failed", "chat_id", in.Chat.ID, "err", err)
		}
	}

	var kwStep *llm.ToolStep
	var kwPlaceholder *model.Message
	var kwSummary *stepSummary
	kwRes := ScanKeywordsWithOptions(KeywordScanOptions{
		Branch:      in.Branch,
		DedupWindow: rawWindow,
		Lore:        in.Lore,
		Macros:      staticMacros,
		Render:      renderFn,
		PTRuntime:   ptRT,
		Effects:     wiEffects,
	})
	if kwStep = kwRes.Step; kwStep != nil {
		retainedSteps = append(retainedSteps, *kwStep)
		kwTools, kwCalls := buildCallSummaries(kwStep.Calls, kwStep.Results, loreNames)
		kwSummary = &stepSummary{
			Step:         0,
			Pseudo:       true,
			HadToolCalls: true,
			Tools:        kwTools,
			Calls:        kwCalls,
		}
		kwJSON, _ := json.Marshal(llm.ToolEvents{Steps: []llm.ToolStep{*kwStep}})
		kwPlaceholder = &model.Message{
			Role:       "assistant",
			Content:    "",
			ToolEvents: model.LongText(kwJSON),
		}
	}

	makeBuildBranch := func(win []model.Message) []model.Message {
		out := slices.Clone(win)
		if kwPlaceholder != nil {
			out = append(out, *kwPlaceholder)
		}
		return out
	}

	stateView := in.StateView
	if stateView == "" && in.State != nil {
		stateView = FormatStatePrompt(in.State)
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
		Branch:                  makeBuildBranch(rawWindow),
		Memory:                  in.Memory,
		FloorByMsgID:            floorByMsgID,
		StatePatchPruneAnchorID: pruneAnchorID,
		UserProfile:             in.UserProfile,
		StateView:               stateView,
		Model:                   in.Model,
		Render:                  renderFn,
		Renderer:                in.Renderer,
		PT:                      ptRT,
		ScriptInjects:           in.ScriptInjects,
		Skills:                  in.Skills,
	})
	if err != nil {
		emit(Event{Kind: "error", Err: fmt.Errorf("build prompt: %w", err)})
		return
	}

	effectiveWindow := rawWindow
	activeMem := in.Memory

	run := &model.AgentRun{
		ChatID:      in.Chat.ID,
		MessageID:   &in.ParentMsgID,
		Kind:        "turn",
		Status:      "running",
		ProfileID:   in.ProfileID,
		ProfileName: in.ProfileName,
		Model:       in.Model,
	}
	if err := in.Store.CreateAgentRun(ctx, run); err != nil {
		emit(Event{Kind: "error", Err: fmt.Errorf("create agent run: %w", err)})
		return
	}

	streamCtx, cancel := context.WithTimeout(ctx, streamTimeout)
	defer cancel()

	inContext := collectInContextLoreIDs(effectiveWindow, kwStep, in.Lore, ptRT, renderFn)

	tb := &Toolbox{
		Character:           in.Character,
		Lore:                in.Lore,
		Branch:              in.Branch,
		State:               in.State,
		Web:                 in.Web,
		StaticMacros:        staticMacros,
		Render:              renderFn,
		InContext:           inContext,
		Phase:               PhaseMain,
		HasVerbatimBoundary: true,
		VerbatimStartFloor:  verbatimStartFloor(in.Branch, activeMem),
	}
	tools := tb.Tools()

	var stepSummaries []stepSummary
	if kwSummary != nil {
		stepSummaries = append(stepSummaries, *kwSummary)
	}

	// Step 2: Main Agent loop (with single context-overflow compact-and-retry per section C).
	var (
		rec               *metricsRecorder
		res               consumeResult
		totalUsage        model.TokenUsage
		draftUsage        model.TokenUsage
		reviewUsage       model.TokenUsage
		firstPromptTokens int64
		allStepCosts      []llm.StepCost
		singleDoneCost    *float64
		runCalls          int
		reasoningBuf      strings.Builder
		scratchParts      []string
		loopTranscript    []llm.Message
		draft             string
		draftStep         int
		lastStepHadTools  bool
		retriedOverflow   bool
	)

	for {
		rec = newMetricsRecorder(time.Now)
		evCh, startErr := runFn(streamCtx, in.Target, built.Request, tools, maxSteps, "auto")
		var loopErr error
		if startErr != nil {
			loopErr = startErr
		} else {
			res, loopErr = consumeLoopEvents(evCh, emit, consumeOpts{
				forwardText: true,
				forwardTool: true,
				lore:        loreNames,
				onEvent:     rec.onEvent,
			})
		}
		if loopErr != nil {
			// If the upstream rejected the initial prompt as overflowing context, compact once and retry.
			if !retriedOverflow && in.OnOverflowCompact != nil && ctx.Err() == nil && llm.IsContextOverflowError(loopErr) {
				retriedOverflow = true
				log.Warn("upstream context overflow; compacting once and retrying", "chat_id", in.Chat.ID, "err", loopErr)
				newMem, newWindow, progressed, compErr := in.OnOverflowCompact(streamCtx, emit)
				if compErr == nil && progressed {
					activeMem = newMem
					if newWindow != nil {
						effectiveWindow = newWindow
					}
					rebuilt, bErr := buildFn(prompt.Input{
						Character:               in.Character,
						Persona:                 in.Persona,
						Preset:                  in.Preset,
						Lore:                    in.Lore,
						Lorebooks:               in.Lorebooks,
						Regex:                   in.Regex,
						Branch:                  makeBuildBranch(effectiveWindow),
						Memory:                  activeMem,
						FloorByMsgID:            floorByMsgID,
						StatePatchPruneAnchorID: pruneAnchorID,
						UserProfile:             in.UserProfile,
						StateView:               stateView,
						Model:                   in.Model,
						Render:                  renderFn,
						Renderer:                in.Renderer,
						PT:                      ptRT,
						ScriptInjects:           in.ScriptInjects,
						Skills:                  in.Skills,
					})
					if bErr != nil {
						finishFailedRun(ctx, in.Store, log, run.ID, in.Target.SecretValues(), append(stepSummaries, res.summaries...), res.reasoning, fmt.Errorf("rebuild prompt after overflow compaction: %w", bErr), emit)
						return
					}
					built = rebuilt
					tb.InContext = collectInContextLoreIDs(effectiveWindow, kwStep, in.Lore, ptRT, renderFn)
					tb.SetVerbatimBoundary(true, verbatimStartFloor(in.Branch, activeMem))
					continue
				}
				if compErr != nil {
					loopErr = compErr
				}
			}
			finishFailedRun(ctx, in.Store, log, run.ID, in.Target.SecretValues(), append(stepSummaries, res.summaries...), res.reasoning, loopErr, emit)
			return
		}
		break
	}
	runCalls++
	totalUsage = addUsage(totalUsage, res.usage)
	allStepCosts = append(allStepCosts, res.stepCosts...)
	singleDoneCost = res.doneCost
	if res.hasFirstUsage {
		firstPromptTokens = res.firstStepUsage.Input + res.firstStepUsage.CacheRead + res.firstStepUsage.CacheWrite
	} else {
		firstPromptTokens = res.usage.Input + res.usage.CacheRead + res.usage.CacheWrite
	}
	reasoningBuf.WriteString(res.reasoning)
	stepSummaries = append(stepSummaries, res.summaries...)
	scratchParts = append(scratchParts, res.scratches...)
	loopTranscript = append(loopTranscript, res.transcript...)
	for _, stp := range res.toolSteps {
		if filtered := filterRetainedToolStep(stp); filtered != nil {
			retainedSteps = append(retainedSteps, *filtered)
		}
	}
	draft = res.finalDraft
	draftReasoning := res.finalDraftReasoning
	draftStep = res.finalDraftStep
	draftUsage = res.finalDraftUsage
	lastStepHadTools = res.lastHadTools

	// Preserve provider-faithful step messages (including reasoning_content / reasoning_details)
	// across fallback and review transitions so prompt prefix caching stays intact.
	replayMsgs := res.responseMessages

	// Step 3: If loop stopped on a tool call step (hit maxSteps), force a no-tool draft step.
	if lastStepHadTools {
		stepReplay := replayMsgs
		if len(stepReplay) == 0 {
			stepReplay = loopTranscript
		}
		draftMsgs := make([]llm.Message, 0, len(built.Request.Messages)+len(stepReplay))
		draftMsgs = append(draftMsgs, built.Request.Messages...)
		draftMsgs = append(draftMsgs, stepReplay...)

		fallbackCh, err := runFn(streamCtx, in.Target, llm.Request{Messages: draftMsgs}, tools, 1, "none")
		if err != nil {
			finishFailedRun(ctx, in.Store, log, run.ID, in.Target.SecretValues(), stepSummaries, reasoningBuf.String(), err, emit)
			return
		}
		fbRes, err := consumeLoopEvents(fallbackCh, emit, consumeOpts{
			forwardText: true,
			stepOffset:  nextStepOffset(stepSummaries),
			lore:        loreNames,
			onEvent:     rec.onEvent,
		})
		if err != nil {
			finishFailedRun(ctx, in.Store, log, run.ID, in.Target.SecretValues(), append(stepSummaries, fbRes.summaries...), reasoningBuf.String()+fbRes.reasoning, err, emit)
			return
		}
		runCalls++
		totalUsage = addUsage(totalUsage, fbRes.usage)
		allStepCosts = append(allStepCosts, fbRes.stepCosts...)
		singleDoneCost = nil
		reasoningBuf.WriteString(fbRes.reasoning)
		stepSummaries = append(stepSummaries, fbRes.summaries...)
		draft = fbRes.finalDraft
		draftReasoning = fbRes.finalDraftReasoning
		draftStep = fbRes.finalDraftStep
		draftUsage = fbRes.finalDraftUsage
		if len(replayMsgs) > 0 {
			if len(fbRes.responseMessages) > 0 {
				replayMsgs = append(append([]llm.Message(nil), replayMsgs...), fbRes.responseMessages...)
			} else if msg, ok := buildDraftAssistantMessage(draftReasoning, draft); ok {
				replayMsgs = append(append([]llm.Message(nil), replayMsgs...), msg)
			}
		}
	}

	// Step 4: Optional review loop (tool calls here are NOT written to ToolEvents).
	if in.ReviewEnabled {
		tb.SetPhase(PhaseReview)
		tb.Draft = &draft
		tb.OnEdit = func(oldText, newText string) {
			emit(Event{Kind: "draft_edit", Old: oldText, New: newText})
		}

		reviewMsgs := make([]llm.Message, 0, len(built.Request.Messages)+len(loopTranscript)+2)
		reviewMsgs = append(reviewMsgs, built.Request.Messages...)
		if len(replayMsgs) > 0 {
			reviewMsgs = append(reviewMsgs, replayMsgs...)
		} else {
			reviewMsgs = append(reviewMsgs, loopTranscript...)
			if msg, ok := buildDraftAssistantMessage(draftReasoning, draft); ok {
				reviewMsgs = append(reviewMsgs, msg)
			}
		}
		reviewMsgs = append(reviewMsgs, llm.Message{
			Role:  "user",
			Parts: []llm.Part{{Text: reviewInstructionFor(in.Skills)}},
		})

		revCh, err := runFn(streamCtx, in.Target, llm.Request{Messages: reviewMsgs}, tools, reviewMaxSteps, "auto")
		if err != nil {
			finishFailedRun(ctx, in.Store, log, run.ID, in.Target.SecretValues(), stepSummaries, reasoningBuf.String(), err, emit)
			return
		}
		revRes, err := consumeLoopEvents(revCh, emit, consumeOpts{
			forwardText: false,
			forwardTool: true,
			stepOffset:  nextStepOffset(stepSummaries),
			lore:        loreNames,
			onEvent:     rec.onEvent,
		})
		if err != nil {
			finishFailedRun(ctx, in.Store, log, run.ID, in.Target.SecretValues(), append(stepSummaries, revRes.summaries...), reasoningBuf.String()+revRes.reasoning, err, emit)
			return
		}
		runCalls++
		totalUsage = addUsage(totalUsage, revRes.usage)
		allStepCosts = append(allStepCosts, revRes.stepCosts...)
		singleDoneCost = nil
		reviewUsage = revRes.usage
		reasoningBuf.WriteString(revRes.reasoning)
		stepSummaries = append(stepSummaries, revRes.summaries...)
	}

	if ctx.Err() != nil {
		finishFailedRun(ctx, in.Store, log, run.ID, in.Target.SecretValues(), stepSummaries, reasoningBuf.String(), ctx.Err(), emit)
		return
	}

	// Step 5: Apply storage-side AI regex (placement 2, promptSide=false) and persist assistant message.
	aiRules := prompt.Select(in.Regex, 2, false)
	storedContent := prompt.ApplyScripts(aiRules, draft, 0, in.Macros)

	var toolEventsJSON string
	if len(retainedSteps) > 0 {
		b, _ := json.Marshal(llm.ToolEvents{Steps: retainedSteps})
		toolEventsJSON = string(b)
	}

	assistantMsg := &model.Message{
		ChatID:     in.Chat.ID,
		ParentID:   &in.ParentMsgID,
		Role:       "assistant",
		Content:    model.LongText(storedContent),
		Scratch:    model.LongText(strings.Join(scratchParts, "\n\n")),
		ToolEvents: model.LongText(toolEventsJSON),
		Status:     "committed",
	}
	if in.State != nil && !in.State.Dirty && in.State.BaseSnapshotID != nil {
		assistantMsg.StateSnapshotID = in.State.BaseSnapshotID
	}
	if err := in.Store.AppendMessage(ctx, assistantMsg); err != nil {
		finishFailedRun(ctx, in.Store, log, run.ID, in.Target.SecretValues(), stepSummaries, reasoningBuf.String(), err, emit)
		return
	}
	if in.Store != nil && in.Chat != nil {
		if data, err := json.Marshal(kwRes.NextEffects); err == nil {
			if _, err := in.Store.PutScopedVariables(ctx, "wi_effects", in.Chat.ID, "", data, nil); err != nil {
				log.Warn("save wi_effects failed", "chat_id", in.Chat.ID, "err", err)
			}
		}
	}
	if in.State != nil && in.State.HasState() && (in.State.Dirty || in.State.BaseSnapshotID == nil) {
		snapBytes, err := in.State.MarshalData()
		if err != nil {
			finishFailedRun(ctx, in.Store, log, run.ID, in.Target.SecretValues(), stepSummaries, reasoningBuf.String(), err, emit)
			return
		}
		snap := &model.StateSnapshot{
			ChatID:    in.Chat.ID,
			MessageID: assistantMsg.ID,
			Data:      model.LongText(snapBytes),
		}
		if err := in.Store.SaveSnapshot(ctx, snap); err != nil {
			finishFailedRun(ctx, in.Store, log, run.ID, in.Target.SecretValues(), stepSummaries, reasoningBuf.String(), err, emit)
			return
		}
		if err := in.Store.UpdateMessageSnapshot(ctx, assistantMsg.ID, &snap.ID); err != nil {
			finishFailedRun(ctx, in.Store, log, run.ID, in.Target.SecretValues(), stepSummaries, reasoningBuf.String(), err, emit)
			return
		}
		assistantMsg.StateSnapshotID = &snap.ID
		if in.State.SchemaChanged {
			if err := in.Store.SaveStateSchema(ctx, &model.StateSchema{
				ChatID: in.Chat.ID,
				Schema: in.State.Schema,
			}); err != nil {
				finishFailedRun(ctx, in.Store, log, run.ID, in.Target.SecretValues(), stepSummaries, reasoningBuf.String(), err, emit)
				return
			}
		}
	}

	var pricing *llm.Pricing
	if in.Target != nil {
		pricing = in.Target.Pricing
	}
	metrics := rec.finish(draftStep, draft, totalUsage, pricing)
	var doneCostForRun *float64
	if runCalls == 1 {
		doneCostForRun = singleDoneCost
	}
	costUSD, costSource := llm.ComputeRunCost(allStepCosts, totalUsage, doneCostForRun, pricing)
	if costUSD != nil {
		metrics.CostUSD = costUSD
	}
	var memVerID *uint64
	if activeMem != nil && activeMem.ID > 0 {
		id := activeMem.ID
		memVerID = &id
	}
	var pruneAnchorPtr *uint64
	if pruneAnchorID > 0 {
		id := pruneAnchorID
		pruneAnchorPtr = &id
	}
	breakdownJSON := buildContextBreakdownJSON(built.Sections, tools, loopTranscript, draftUsage, stepSummaries, reviewUsage)

	stepsBytes, _ := json.Marshal(turnRunSteps{
		Steps:     stepSummaries,
		Reasoning: reasoningBuf.String(),
	})
	if err := in.Store.FinishAgentRunWithMetrics(ctx, run.ID, "done", "", model.LongText(stepsBytes), totalUsage, store.AgentRunMetrics{
		TTFTMs:                  metrics.TTFTMs,
		FirstTokenMs:            metrics.FirstTokenMs,
		TPS:                     metrics.TPS,
		DurationMs:              metrics.DurationMs,
		CostUSD:                 costUSD,
		CostSource:              costSource,
		FirstPromptTokens:       firstPromptTokens,
		MemoryVersionID:         memVerID,
		StatePatchPruneAnchorID: pruneAnchorPtr,
		ContextBreakdown:        breakdownJSON,
	}); err != nil {
		log.Warn("finish agent run failed", "run_id", run.ID, "err", err)
	}

	if in.OnCommitted != nil {
		var userText string
		for i := len(in.Branch) - 1; i >= 0; i-- {
			if in.Branch[i].Role == "user" {
				userText = string(in.Branch[i].Content)
				break
			}
		}
		var baseSnapID *uint64
		var initView string
		var patches []state.PatchOp
		if in.State != nil {
			baseSnapID = in.State.BaseSnapshotID
			initView = in.State.InitialView(4000)
			patches = append([]state.PatchOp(nil), in.State.AppliedPatches...)
		}
		var sticky []prompt.PTStickyInject
		if ptRT != nil {
			sticky = ptRT.NextStickyInjects()
		}
		fixedTokens := memory.EstimateFixedTokens(tools, built.Prefix, in.UserProfile, activeMem, built.Tail)
		in.OnCommitted(TurnCommit{
			AssistantMsg:     assistantMsg,
			UserText:         userText,
			InitialStateView: initView,
			BaseSnapshotID:   baseSnapID,
			MainPatches:      patches,
			StickyInjects:    sticky,
			FixedTokens:      fixedTokens,
		})
	}

	emit(Event{
		Kind:    "done",
		Message: assistantMsg,
		Usage:   totalUsage,
	})
}

type consumeOpts struct {
	forwardText bool
	forwardTool bool
	stepOffset  int
	lore        toolview.LoreNames
	onEvent     func(llm.Event)
}

type consumeResult struct {
	finalDraft          string
	finalDraftReasoning string
	finalDraftStep      int
	finalDraftUsage     model.TokenUsage
	firstStepUsage      model.TokenUsage
	hasFirstUsage       bool
	stepCosts           []llm.StepCost
	doneCost            *float64
	lastHadTools        bool
	scratches           []string
	summaries           []stepSummary
	toolSteps           []llm.ToolStep
	transcript          []llm.Message
	responseMessages    []llm.Message
	reasoning           string
	usage               model.TokenUsage
}

func buildDraftAssistantMessage(reasoning, draft string) (llm.Message, bool) {
	var parts []llm.Part
	if reasoning != "" {
		parts = append(parts, llm.Part{Reasoning: &llm.ReasoningPart{Text: reasoning}})
	}
	if draft != "" {
		parts = append(parts, llm.Part{Text: draft})
	}
	if len(parts) == 0 {
		return llm.Message{}, false
	}
	return llm.Message{Role: "assistant", Parts: parts}, true
}

func consumeLoopEvents(ch <-chan llm.Event, emit func(Event), opts consumeOpts) (consumeResult, error) {
	var out consumeResult
	var reasoningBuf strings.Builder

	type stepAcc struct {
		text      strings.Builder
		reasoning strings.Builder
		calls     []llm.ToolCall
		results   []llm.ToolResult
		ended     bool
	}
	cur := &stepAcc{}
	curStepNum := 1
	var gotDone bool

	finalizeStep := func(step int, hadTools bool, fullText string, stepUsage model.TokenUsage, stepCost *float64) {
		if cur.ended {
			return
		}
		cur.ended = true
		if !out.hasFirstUsage {
			out.firstStepUsage = stepUsage
			out.hasFirstUsage = true
		}
		out.stepCosts = append(out.stepCosts, llm.StepCost{
			Usage:           stepUsage,
			UpstreamCostUSD: stepCost,
		})
		text := fullText
		if text == "" {
			text = cur.text.String()
		}
		cleanText, extraReason := llm.StripThinking(text)
		text = cleanText
		if extraReason != "" {
			if reasoningBuf.Len() > 0 {
				reasoningBuf.WriteString("\n\n")
			}
			reasoningBuf.WriteString(extraReason)
			if cur.reasoning.Len() > 0 {
				cur.reasoning.WriteString("\n\n")
			}
			cur.reasoning.WriteString(extraReason)
			emit(Event{Kind: "reasoning", Step: opts.stepOffset + step, Text: extraReason})
		}
		stepReasoning := cur.reasoning.String()
		toolNames, calls := buildCallSummaries(cur.calls, cur.results, opts.lore)
		out.summaries = append(out.summaries, stepSummary{
			Step:         opts.stepOffset + step,
			HadToolCalls: hadTools,
			Tools:        toolNames,
			Calls:        calls,
			TextLen:      utf8.RuneCountInString(text),
		})

		if hadTools {
			out.lastHadTools = true
			if strings.TrimSpace(text) != "" {
				out.scratches = append(out.scratches, text)
				if opts.forwardText {
					emit(Event{Kind: "scratch", Step: opts.stepOffset + step, Text: text})
				}
			}
			if len(cur.calls) > 0 || len(cur.results) > 0 {
				out.toolSteps = append(out.toolSteps, llm.ToolStep{
					Calls:   cur.calls,
					Results: cur.results,
				})
				var aParts []llm.Part
				if stepReasoning != "" {
					aParts = append(aParts, llm.Part{Reasoning: &llm.ReasoningPart{Text: stepReasoning}})
				}
				if text != "" {
					aParts = append(aParts, llm.Part{Text: text})
				}
				for i := range cur.calls {
					c := cur.calls[i]
					aParts = append(aParts, llm.Part{ToolCall: &c})
				}
				out.transcript = append(out.transcript, llm.Message{Role: "assistant", Parts: aParts})
				if len(cur.results) > 0 {
					rParts := make([]llm.Part, len(cur.results))
					for i := range cur.results {
						r := cur.results[i]
						rParts[i] = llm.Part{ToolResult: &r}
					}
					out.transcript = append(out.transcript, llm.Message{Role: "tool", Parts: rParts})
				}
			}
		} else {
			out.lastHadTools = false
			out.finalDraft = text
			out.finalDraftReasoning = stepReasoning
			out.finalDraftStep = opts.stepOffset + step
			out.finalDraftUsage = stepUsage
		}

		cur = &stepAcc{}
		curStepNum++
	}

	for ev := range ch {
		if opts.onEvent != nil {
			adj := ev
			if adj.Step > 0 {
				adj.Step += opts.stepOffset
			} else {
				adj.Step = opts.stepOffset + curStepNum
			}
			opts.onEvent(adj)
		}
		step := ev.Step
		if step <= 0 {
			step = curStepNum
		}
		switch ev.Kind {
		case llm.EventText:
			cur.text.WriteString(ev.Text)
			if opts.forwardText {
				emit(Event{Kind: "delta", Step: opts.stepOffset + step, Text: ev.Text})
			}
		case llm.EventReasoning:
			reasoningBuf.WriteString(ev.Text)
			cur.reasoning.WriteString(ev.Text)
			emit(Event{Kind: "reasoning", Step: opts.stepOffset + step, Text: ev.Text})
		case llm.EventToolCall:
			if ev.ToolCall != nil {
				cur.calls = append(cur.calls, *ev.ToolCall)
				if opts.forwardTool {
					emit(Event{
						Kind:    "tool_call",
						Step:    opts.stepOffset + step,
						Name:    ev.ToolCall.Name,
						Summary: toolview.Summarize(*ev.ToolCall, nil, opts.lore),
					})
				}
			}
		case llm.EventToolResult:
			if ev.ToolResult != nil {
				cur.results = append(cur.results, *ev.ToolResult)
				if opts.forwardTool {
					emit(Event{
						Kind:    "tool_result",
						Step:    opts.stepOffset + step,
						Name:    ev.ToolResult.Name,
						Summary: summarizeToolResult(*ev.ToolResult),
					})
				}
			}
		case llm.EventStepEnd:
			finalizeStep(step, ev.HadToolCalls, ev.Text, ev.Usage, ev.CostUSD)
		case llm.EventDone:
			gotDone = true
			out.usage = ev.Usage
			out.doneCost = ev.CostUSD
			out.responseMessages = ev.ResponseMessages
			if !cur.ended && (cur.text.Len() > 0 || len(cur.calls) > 0) {
				var fallbackCost *float64
				if len(out.stepCosts) == 0 {
					fallbackCost = ev.CostUSD
				}
				finalizeStep(curStepNum, len(cur.calls) > 0, cur.text.String(), ev.Usage, fallbackCost)
			}
		case llm.EventError:
			out.reasoning = reasoningBuf.String()
			return out, ev.Err
		}
	}

	out.reasoning = reasoningBuf.String()
	if !gotDone {
		return out, errors.New("stream closed without done event")
	}
	return out, nil
}

func filterRetainedToolStep(step llm.ToolStep) *llm.ToolStep {
	keepCall := make(map[string]bool)
	var calls []llm.ToolCall
	for _, c := range step.Calls {
		if isRetainedToolName(c.Name) {
			keepCall[c.ID] = true
			calls = append(calls, c)
		}
	}
	var results []llm.ToolResult
	for _, r := range step.Results {
		if keepCall[r.CallID] || isRetainedToolName(r.Name) {
			results = append(results, r)
		}
	}
	if len(calls) == 0 && len(results) == 0 {
		return nil
	}
	return &llm.ToolStep{Calls: calls, Results: results}
}

func isRetainedToolName(name string) bool {
	return strings.HasPrefix(name, "lore_") ||
		strings.HasPrefix(name, "history_") ||
		strings.HasPrefix(name, "state_") ||
		strings.HasPrefix(name, "wiki_") ||
		strings.HasPrefix(name, "web_") ||
		name == "dice_roll"
}

func nextStepOffset(summaries []stepSummary) int {
	if len(summaries) == 0 {
		return 0
	}
	return summaries[len(summaries)-1].Step
}

func buildCallSummaries(calls []llm.ToolCall, results []llm.ToolResult, lore toolview.LoreNames) ([]string, []callSummary) {
	if len(calls) == 0 {
		return nil, nil
	}
	resByID := make(map[string]llm.ToolResult, len(results))
	for _, r := range results {
		if r.CallID != "" {
			resByID[r.CallID] = r
		}
	}
	names := make([]string, 0, len(calls))
	out := make([]callSummary, 0, len(calls))
	for idx, c := range calls {
		names = append(names, c.Name)
		cs := callSummary{
			Name:  c.Name,
			Input: truncateWithEllipsis(strings.TrimSpace(string(c.Input)), callInputMaxRunes),
		}
		var tr llm.ToolResult
		var resPtr *llm.ToolResult
		var ok bool
		if c.ID != "" {
			tr, ok = resByID[c.ID]
		}
		if !ok && idx < len(results) {
			tr, ok = results[idx], true
		}
		if ok {
			resCopy := tr
			resPtr = &resCopy
			if tr.IsError {
				errText := strings.TrimSpace(tr.Output)
				if errText == "" {
					errText = "tool error"
				}
				cs.Error = truncateWithEllipsis(errText, callOutputMaxRunes)
			} else {
				cs.Output = truncateWithEllipsis(tr.Output, callOutputMaxRunes)
			}
		}
		cs.Summary = toolview.Summarize(c, resPtr, lore)
		out = append(out, cs)
	}
	return names, out
}

func truncateWithEllipsis(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

func summarizeToolResult(tr llm.ToolResult) string {
	if tr.IsError {
		return "error: " + truncateRunes(tr.Output, 80)
	}
	return truncateRunes(strings.ReplaceAll(tr.Output, "\n", " "), 80)
}

func finishFailedRun(ctx context.Context, st *store.Store, log *slog.Logger, runID uint64, secrets []string, summaries []stepSummary, reasoning string, err error, emit func(Event)) {
	status := "error"
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		status = "cancelled"
	}
	stepsBytes, _ := json.Marshal(turnRunSteps{
		Steps:     summaries,
		Reasoning: reasoning,
	})
	errMsg := shortError(err, secrets)

	dbCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if dbErr := st.FinishAgentRun(dbCtx, runID, status, errMsg, model.LongText(stepsBytes), model.TokenUsage{}); dbErr != nil {
		log.Warn("finish failed agent run error", "run_id", runID, "err", dbErr)
	}

	emit(Event{Kind: "error", Err: llm.SanitizeError(err, secrets...)})
}

func addUsage(a, b model.TokenUsage) model.TokenUsage {
	return model.TokenUsage{
		Input:      a.Input + b.Input,
		Output:     a.Output + b.Output,
		CacheRead:  a.CacheRead + b.CacheRead,
		CacheWrite: a.CacheWrite + b.CacheWrite,
		Reasoning:  a.Reasoning + b.Reasoning,
	}
}

func shortError(err error, secrets []string) string {
	if err == nil {
		return ""
	}
	msg := llm.SanitizeError(err, secrets...).Error()
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return fmt.Sprintf("%T: %s", err, msg)
}

func collectInContextLoreIDs(rawWindow []model.Message, kwStep *llm.ToolStep, lore []model.LoreEntry, ptRT *prompt.PTRuntime, render func(string) (string, error)) map[uint64]bool {
	inCtx := CollectLoadedLoreIDs(rawWindow)
	if kwStep != nil {
		collectLoreIDsFromStep(*kwStep, inCtx)
	}
	for i, e := range lore {
		if e.ID == 0 {
			continue
		}
		pt := ptMetaFor(ptRT, i, e)
		if pt.Render || pt.Initial || pt.OnlyPreload || pt.DontActivate {
			continue
		}
		if pt.Generate.Mode == "regex" || (pt.Inject != nil && pt.Inject.Mode == "regex") {
			continue
		}
		if !(e.Enabled || pt.AlwaysEnabled) {
			continue
		}
		if !(e.Constant || pt.Activate) {
			continue
		}
		if pt.IfExpr != "" && (ptRT == nil || !ptRT.EvalIf(i)) {
			continue
		}
		if pt.GenerateBefore || pt.GenerateAfter {
			continue
		}
		zone := e.Zone
		if pt.Activate && zone == "search" && (e.Position == 0 || e.Position == 1) {
			zone = "prefix"
		}
		if zone != "prefix" {
			continue
		}
		if e.HasEJS && render == nil {
			continue
		}
		inCtx[e.ID] = true
	}
	return inCtx
}
