package chat

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/agent"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/state"
)

const minMemoryReserveForPreflight = 8000

// ContextPreview summarizes whether a chat fits in a target model's context window (section E.7).
type ContextPreview struct {
	CurrentTokens   int    `json:"current_tokens"`
	AvailableTokens int    `json:"available_tokens"`
	FixedMinTokens  int    `json:"fixed_min_tokens"`
	ContextWindow   int    `json:"context_window"`
	Status          string `json:"status"` // "ok" | "needs_compaction" | "too_small"
	EstimatedChunks int    `json:"estimated_chunks"`
	Model           string `json:"model"`
}

func (r *resolvedProfile) maxOutputTokens() int {
	if r != nil && r.Target != nil && r.Target.MaxOutputTokens != nil && *r.Target.MaxOutputTokens > 0 {
		return *r.Target.MaxOutputTokens
	}
	if r != nil && r.Catalog != nil && r.Catalog.Output > 0 {
		return r.Catalog.Output
	}
	return 0
}

func formatWanTokens(n int) string {
	wan := float64(n) / 10000.0
	if wan >= 10 {
		return fmt.Sprintf("%.0f 万", wan)
	}
	return fmt.Sprintf("%.1f 万", wan)
}

func unfittableFixedError(fixedMinTokens, availableTokens int) error {
	return fmt.Errorf("这个聊天的角色卡、世界书和状态就需要约 %s token，而此模型最多能用 %s。请换上下文更大的模型。",
		formatWanTokens(fixedMinTokens), formatWanTokens(availableTokens))
}

// minUncompactableTurnTokens returns the estimated token count of the latest complete turn
// plus any trailing pending user message that compaction must keep verbatim.
func minUncompactableTurnTokens(branch []model.Message, opts memory.EstimateOptions) int {
	if len(branch) == 0 {
		return 0
	}
	end := len(branch)
	pendingStart := end
	for pendingStart > 0 && branch[pendingStart-1].Role == "user" {
		pendingStart--
	}
	// Walk backwards over the trailing assistant reply and its user prompt to keep 1 complete turn.
	turnStart := pendingStart
	if turnStart > 0 && branch[turnStart-1].Role == "assistant" {
		asstIdx := turnStart - 1
		turnStart = asstIdx
		if turnStart > 0 && branch[turnStart-1].Role == "user" {
			turnStart--
		}
	}
	return memory.EstimateMessagesTokensForBranch(branch, turnStart, opts)
}

func (s *Service) estimateBaseFixedTokens(
	ctx context.Context,
	ch *model.Chat,
	char *model.Character,
	persona *model.Persona,
	preset []model.PresetEntry,
	lore []model.LoreEntry,
	lorebooks map[uint64]string,
	regexes []model.RegexScript,
	skills []model.Skill,
	stateView string,
	hasState bool,
	userProfile string,
	modelName string,
	branch []model.Message,
	buildFn agent.BuildFunc,
	renderFn func(string) (string, error),
	ptRT *prompt.PTRuntime,
	scriptInjects []prompt.ScriptInject,
) int {
	if buildFn == nil {
		buildFn = prompt.Build
	}
	// Build using a minimal single user message so historical lore_* tool events are never counted in F.
	probeBranch := []model.Message{{Role: "user", Content: ""}}
	if len(branch) > 0 && branch[len(branch)-1].Role == "user" {
		last := branch[len(branch)-1]
		last.Content = ""
		probeBranch = []model.Message{last}
	}
	built, err := buildFn(prompt.Input{
		Character:     char,
		Persona:       persona,
		Preset:        preset,
		Lore:          lore,
		Lorebooks:     lorebooks,
		Regex:         regexes,
		Branch:        probeBranch,
		UserProfile:   userProfile,
		StateView:     stateView,
		Model:         modelName,
		Render:        renderFn,
		PT:            ptRT,
		ScriptInjects: scriptInjects,
		Skills:        skills,
	})
	if err != nil {
		s.log.Warn("estimate base fixed tokens failed", "chat_id", ch.ID, "err", err)
		return 0
	}
	toolsTok := agent.EstimateTurnToolsTokens(hasState, s.activeWebTools(ctx) != nil)
	return toolsTok +
		memory.EstimateTokens(built.Prefix) +
		memory.EstimateTokens(userProfile) +
		memory.EstimateTokens(built.Tail)
}

func (s *Service) calibrationForModel(ctx context.Context, chatID uint64, modelID string) float64 {
	if modelID == "" {
		return 1.0
	}
	runs, err := s.store.RecentTurnRunsForModel(ctx, chatID, modelID, 5)
	if err != nil {
		return 1.0
	}
	return memory.CalibrationFactorFromRuns(runs)
}

func (s *Service) computeBgChunkBudget(ctx context.Context, bg *resolvedProfile, prevMem *model.MemoryVersion) int {
	if bg == nil {
		return 0
	}
	bgWin := bg.contextTokens()
	if bgWin <= 0 {
		return 0
	}
	var bgPresetID *uint64
	if bg.Profile != nil {
		bgPresetID = bg.Profile.PresetID
	}
	compPrompt, _ := s.store.BackgroundPrompts(ctx, bgPresetID)
	comp := memory.NewCompactor(s.store, s.log, nil)
	comp.CompactorContextWindow = bgWin
	comp.CompactorMaxOutputTokens = bg.maxOutputTokens()
	comp.SystemPrompt = compPrompt
	budget, err := comp.InputBudget(prevMem)
	if err != nil {
		return 0
	}
	return budget
}

// PreviewContext estimates context fit for chatID under profileID (or the chat's active/default profile)
// without invoking any LLM (section E.7).
func (s *Service) PreviewContext(ctx context.Context, chatID uint64, profileID *uint64) (*ContextPreview, error) {
	ch, err := s.store.GetChat(ctx, chatID)
	if err != nil {
		return nil, err
	}
	previewChat := *ch
	if profileID != nil {
		if *profileID == 0 {
			previewChat.ProfileID = nil
		} else {
			id := *profileID
			previewChat.ProfileID = &id
		}
	}
	mainProf, bgProf, err := s.resolveProfiles(ctx, &previewChat)
	if err != nil {
		return nil, err
	}
	char, err := s.store.GetCharacter(ctx, ch.CharacterID)
	if err != nil {
		return nil, fmt.Errorf("load character: %w", err)
	}
	var persona *model.Persona
	userName := "User"
	if ch.PersonaID != nil {
		if p, pErr := s.store.GetPersona(ctx, *ch.PersonaID); pErr == nil {
			persona = p
			if p.Name != "" {
				userName = p.Name
			}
		}
	}
	lore, lorebooks, err := s.store.ChatLoreEntries(ctx, ch.ID)
	if err != nil {
		return nil, fmt.Errorf("load lore: %w", err)
	}
	skills, err := s.store.ChatSkills(ctx, ch.ID)
	if err != nil {
		return nil, fmt.Errorf("load skills: %w", err)
	}
	globalRx, _ := s.store.ListRegexScripts(ctx, "global", 0)
	charRx, _ := s.store.ListRegexScripts(ctx, "character", char.ID)
	var allRegex []model.RegexScript
	allRegex = append(allRegex, globalRx...)
	allRegex = append(allRegex, mainProf.Regex...)
	allRegex = append(allRegex, charRx...)

	var branch []model.Message
	if ch.CurrentLeafID != nil {
		branch, err = s.store.Branch(ctx, *ch.CurrentLeafID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("load branch: %w", err)
		}
	}

	var stateSchema *state.Schema
	if ss, ssErr := s.store.GetStateSchema(ctx, ch.ID); ssErr == nil && ss != nil {
		sc := ss.Schema.Clone()
		stateSchema = &sc
	}
	var stateView string
	hasState := false
	if stateSchema != nil && stateSchema.Root != nil {
		if ws, wErr := s.loadWorkingState(ctx, char.ID, stateSchema, branch); wErr == nil && ws != nil && ws.HasState() {
			hasState = true
			stateView = agent.FormatStatePrompt(ws)
		}
	}

	upSnap := string(ch.UserProfileSnapshot)
	if !s.userProfileEnabledForBool(ctx, ch, char) {
		upSnap = ""
	}
	_ = userName

	window := mainProf.contextTokens()
	maxOut := mainProf.maxOutputTokens()
	available := memory.AvailableTokens(window, maxOut)
	ratios := memory.LoadRatios(ctx, s.store)
	estOpts := memory.EstimateOptions{
		IncludeThoughtSignature: llm.SendsThoughtSignature(mainProf.Target),
	}
	if a := memory.LatestStatePatchPruneAnchorOnBranch(branch); a != nil {
		estOpts.StatePatchPruneAnchorID = *a
	}

	baseFixed := s.estimateBaseFixedTokens(
		ctx, ch, char, persona, mainProf.Preset, lore, lorebooks, allRegex, skills,
		stateView, hasState, upSnap, mainProf.Target.Model, branch, s.resolveBuildFunc(), nil, nil, nil,
	)
	fixedFor := func(mem *model.MemoryVersion) int {
		return baseFixed + memory.EstimateTokens(memory.Format(mem))
	}

	committed, _ := s.store.ListCommittedMemoriesOnBranch(ctx, branch)
	anchorRun, anchorUserIdx, _ := s.store.LatestTurnRunOnBranch(ctx, ch.ID, branch)
	cal := s.calibrationForModel(ctx, ch.ID, mainProf.Target.Model)

	sel := memory.SelectMemoryVersion(memory.SelectVersionInput{
		Branch:         branch,
		Committed:      committed,
		Model:          mainProf.Target.Model,
		ContextWindow:  window,
		Ratios:         ratios,
		Calibration:    cal,
		EstimateOpts:   estOpts,
		AnchorRun:      anchorRun,
		AnchorUserIdx:  anchorUserIdx,
		FixedTokensFor: fixedFor,
	})

	curMemTok := memory.EstimateTokens(memory.Format(sel.Memory))
	memMinTok := max(curMemTok, minMemoryReserveForPreflight)
	fixedMin := memory.ScaleTokens(baseFixed+memMinTok, cal)
	lastTurnTok := memory.ScaleTokens(minUncompactableTurnTokens(branch, estOpts), cal)

	status := "ok"
	estChunks := 0
	if fixedMin+lastTurnTok > available {
		status = "too_small"
	} else if sel.Total.Total > available {
		status = "needs_compaction"
		target := min(sel.KeepTarget, available)
		chunkBudget := sel.CompactTrigger - sel.KeepTarget
		if bgBudget := s.computeBgChunkBudget(ctx, bgProf, sel.Memory); bgBudget > 0 && (chunkBudget <= 0 || bgBudget < chunkBudget) {
			chunkBudget = bgBudget
		}
		estChunks = memory.EstimateCompactionChunks(sel.Total.Total-target, chunkBudget)
	}

	return &ContextPreview{
		CurrentTokens:   sel.Total.Total,
		AvailableTokens: available,
		FixedMinTokens:  fixedMin,
		ContextWindow:   window,
		Status:          status,
		EstimatedChunks: estChunks,
		Model:           mainProf.Target.Model,
	}, nil
}

func (s *Service) userProfileEnabledForBool(ctx context.Context, ch *model.Chat, char *model.Character) bool {
	if ch == nil || char == nil {
		return false
	}
	master := s.userProfileMasterEnabled(ctx)
	if !master {
		return false
	}
	return (ch.UserProfileMode == "on") || (ch.UserProfileMode == "" && char.UserProfileEnabled)
}
