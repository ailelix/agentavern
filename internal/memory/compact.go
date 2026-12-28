package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
)

const compactTimeout = 10 * time.Minute

// MaxChunksPerJob bounds how many compaction chunks a single MaybeCompact invocation may run.
const MaxChunksPerJob = 32

// RunFunc matches llm.Run for dependency injection in tests.
type RunFunc func(ctx context.Context, target *llm.Target, req llm.Request, tools []llm.Tool, maxSteps int, toolChoice string) (<-chan llm.Event, error)

// Compactor handles background compaction and every-reply incremental memory updates.
type Compactor struct {
	store        *store.Store
	log          *slog.Logger
	run          RunFunc
	Target       *llm.Target
	SystemPrompt string
	// KeepTokens is how much raw history stays verbatim after compaction; ChunkTokens is how
	// much may pile up on top of it before the oldest part is compacted (see Thresholds).
	KeepTokens  int
	ChunkTokens int
	// ContextWindow, when > 0, enables total-token (T) compaction against Ratios (section A).
	ContextWindow int
	Ratios        Ratios
	// CompactorContextWindow / CompactorMaxOutputTokens bound each chunk's input size so
	// smaller background models never overflow (section E.3 / E.4).
	CompactorContextWindow   int
	CompactorMaxOutputTokens int
	// ChatModel is the active conversation model name (used for A.1 anchor matching and A.4 calibration).
	ChatModel    string
	EstimateOpts EstimateOptions
	// FixedTokens is the non-history prompt estimate (tools + ① + ② + ④).
	FixedTokens int
	// FixedTokensFn, when non-nil, dynamically computes FixedTokens for each reloaded branch/memory.
	FixedTokensFn func(ctx context.Context, branch []model.Message, mem *model.MemoryVersion) int
	// Calibration overrides the per-model calibration factor when > 0.
	Calibration float64
	// OnChunkStart is invoked before each chunk begins compacting during CompactToTarget/MaybeCompact.
	OnChunkStart func(chunk int, estTotal int)
	OnCommitted  func(ctx context.Context, chatID uint64)
}

// Ratios are the compaction thresholds as fractions of the chat model's context window: raw
// history is compacted once it exceeds Compact, down to Keep. Users bound huge windows by
// overriding the model's context length, so there is no separate cap here.
type Ratios struct {
	Compact float64
	Keep    float64
}

// DefaultRatios applies when the settings are unset or invalid.
var DefaultRatios = Ratios{Compact: 0.60, Keep: 0.45}

// Percent bounds accepted for the compaction settings; Keep must stay below Compact.
const (
	MinCompactPercent = 20
	MaxCompactPercent = 95
	MinKeepPercent    = 10
	MaxKeepPercent    = 90
)

func (r Ratios) valid() bool {
	return r.Compact > 0 && r.Compact <= 1 && r.Keep > 0 && r.Keep < r.Compact
}

// Thresholds derives (keep, chunk) token counts from a context window size.
func Thresholds(contextTokens int, r Ratios) (keep, chunk int) {
	if contextTokens <= 0 {
		contextTokens = DefaultMaxContextTokens
	}
	if !r.valid() {
		r = DefaultRatios
	}
	keep = int(float64(contextTokens) * r.Keep)
	chunk = int(float64(contextTokens)*r.Compact) - keep
	return keep, chunk
}

// ParseRatios turns the stored whole-percent settings into Ratios, falling back to
// DefaultRatios when either is missing, out of range, or Keep is not below Compact.
func ParseRatios(compactPct, keepPct string) Ratios {
	pct := func(raw string, lo, hi int) (int, bool) {
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		return n, err == nil && n >= lo && n <= hi
	}
	r := DefaultRatios
	if n, ok := pct(compactPct, MinCompactPercent, MaxCompactPercent); ok {
		r.Compact = float64(n) / 100
	}
	if n, ok := pct(keepPct, MinKeepPercent, MaxKeepPercent); ok {
		r.Keep = float64(n) / 100
	}
	if !r.valid() {
		return DefaultRatios
	}
	return r
}

// LoadRatios reads the compaction ratios from settings; see ParseRatios.
func LoadRatios(ctx context.Context, st *store.Store) Ratios {
	if st == nil {
		return DefaultRatios
	}
	compact, _ := st.GetSetting(ctx, store.SettingMemoryCompactRatio)
	keep, _ := st.GetSetting(ctx, store.SettingMemoryKeepRatio)
	return ParseRatios(compact, keep)
}

// SetContextWindow sets KeepTokens/ChunkTokens and total-token compaction thresholds from the chat model's context window.
func (c *Compactor) SetContextWindow(contextTokens int, r Ratios) {
	if contextTokens <= 0 {
		contextTokens = DefaultMaxContextTokens
	}
	if !r.valid() {
		r = DefaultRatios
	}
	c.ContextWindow = contextTokens
	c.Ratios = r
	c.KeepTokens, c.ChunkTokens = Thresholds(contextTokens, r)
}

// NewCompactor creates a Compactor backed by st. If run is nil, llm.Run is used.
func NewCompactor(st *store.Store, log *slog.Logger, run RunFunc) *Compactor {
	if log == nil {
		log = slog.Default()
	}
	if run == nil {
		run = llm.Run
	}
	keep, chunk := Thresholds(0, DefaultRatios)
	return &Compactor{
		store:       st,
		log:         log,
		KeepTokens:  keep,
		ChunkTokens: chunk,
		run:         run,
	}
}

// SetRunFunc overrides the LLM runner (primarily for tests).
func (c *Compactor) SetRunFunc(run RunFunc) {
	if run == nil {
		c.run = llm.Run
		return
	}
	c.run = run
}

// MaybeCompact evaluates the active branch's raw window and compacts chunks whenever
// raw window tokens exceed KeepTokens + ChunkTokens.
func MaybeCompact(ctx context.Context, st *store.Store, run RunFunc, chatID uint64) error {
	return NewCompactor(st, nil, run).MaybeCompact(ctx, chatID)
}

// ProcessAfterTurn runs after an assistant turn commits:
// in every_reply mode it saves a Pending memory update on assistantMsgID first,
// then runs MaybeCompact in both modes.
func (c *Compactor) ProcessAfterTurn(ctx context.Context, chatID uint64, assistantMsgID uint64) error {
	mode := c.loadMemoryMode(ctx)
	if mode == "every_reply" && assistantMsgID > 0 {
		if err := c.updateEveryReply(ctx, chatID, assistantMsgID); err != nil {
			return err
		}
	}
	return c.MaybeCompact(ctx, chatID)
}

// MaybeCompact checks tokens along chatID's current branch and compacts oldest chunks.
// Each iteration reloads the chat's current leaf and branch so concurrent deletions, edits, or
// swipe switches cannot trap compaction in a loop or persist stale summaries.
func (c *Compactor) MaybeCompact(ctx context.Context, chatID uint64) error {
	_, err := c.compactLoop(ctx, chatID, 0, false, 0, false)
	return err
}

// CompactToTarget synchronously compacts chatID until T <= targetTokens (always keeping at
// least the last complete turn verbatim), saving each chunk immediately so interrupted runs
// resume cleanly. Returns the number of chunks committed.
func (c *Compactor) CompactToTarget(ctx context.Context, chatID uint64, targetTokens int) (int, error) {
	return c.CompactBranchToTarget(ctx, chatID, 0, targetTokens, false)
}

// CompactBranchToTarget synchronously compacts chatID along leafID (or chat.CurrentLeafID when
// leafID == 0) until T <= targetTokens (always keeping at least the last complete turn verbatim).
// When forceAtLeastOne is true, it compacts at least 1 chunk on the first iteration even if the
// estimated T is already <= targetTokens (e.g. after upstream reported a context overflow).
func (c *Compactor) CompactBranchToTarget(ctx context.Context, chatID uint64, leafID uint64, targetTokens int, forceAtLeastOne bool) (int, error) {
	return c.compactLoop(ctx, chatID, leafID, true, targetTokens, forceAtLeastOne)
}

func (c *Compactor) sysPromptText() string {
	s := strings.TrimSpace(c.SystemPrompt)
	if s == "" {
		return store.DefaultCompactionSystemPrompt
	}
	return s
}

// InputBudget returns the maximum input token budget for one compaction call given prevMem,
// or (0, nil) when CompactorContextWindow is unset.
func (c *Compactor) InputBudget(prevMem *model.MemoryVersion) (int, error) {
	if c.CompactorContextWindow <= 0 {
		return 0, nil
	}
	bgReserve := ReserveTokens(c.CompactorContextWindow, c.CompactorMaxOutputTokens)
	oldSummaryTok := EstimateTokens(formatPrevMemoryJSON(prevMem))
	sysTok := EstimateTokens(c.sysPromptText())
	const promptOverhead = 512
	budget := c.CompactorContextWindow - bgReserve - oldSummaryTok - sysTok - promptOverhead
	if budget < 256 {
		return 0, fmt.Errorf("后台压缩模型上下文不足：提示词与已有摘要约占 %d token，模型可用约 %d token",
			oldSummaryTok+sysTok+promptOverhead, max(0, c.CompactorContextWindow-bgReserve))
	}
	return budget, nil
}

func (c *Compactor) compactLoop(ctx context.Context, chatID uint64, targetLeafID uint64, forceTarget bool, explicitTarget int, forceAtLeastOne bool) (int, error) {
	useTotalMode := c.ContextWindow > 0
	keepTarget, chunkTokens := c.KeepTokens, c.ChunkTokens
	compactTrigger := keepTarget + chunkTokens
	if useTotalMode {
		ratios := c.Ratios
		if !ratios.valid() {
			ratios = LoadRatios(ctx, c.store)
		}
		keepTarget, chunkTokens = Thresholds(c.ContextWindow, ratios)
		compactTrigger = keepTarget + chunkTokens
	}
	stopTarget := keepTarget
	if forceTarget {
		stopTarget = explicitTarget
	}

	mode := c.loadMemoryMode(ctx)
	seenAnchors := make(map[uint64]bool)
	chunks := 0
	triedPrune := false

	for {
		if err := ctx.Err(); err != nil {
			return chunks, err
		}
		ch, err := c.store.GetChat(ctx, chatID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return chunks, nil
		}
		if err != nil {
			return chunks, fmt.Errorf("load chat %d: %w", chatID, err)
		}
		if ch.CurrentLeafID == nil {
			return chunks, nil
		}
		leafID := *ch.CurrentLeafID
		if targetLeafID > 0 {
			leafID = targetLeafID
		}

		branch, err := c.store.Branch(ctx, leafID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return chunks, nil
		}
		if err != nil {
			return chunks, fmt.Errorf("load branch: %w", err)
		}
		if len(branch) == 0 {
			return chunks, nil
		}

		committedMem, err := c.latestCommittedMemory(ctx, branch[len(branch)-1].ID)
		if errors.Is(err, store.ErrMessageNotFound) {
			return chunks, nil
		}
		if err != nil {
			return chunks, err
		}

		raw := RawWindow(branch, committedMem)
		startFloor := len(branch) - len(raw)
		estOpts := c.EstimateOpts
		if a := LatestStatePatchPruneAnchorOnBranch(branch); a != nil {
			estOpts.StatePatchPruneAnchorID = *a
		} else {
			estOpts.StatePatchPruneAnchorID = 0
		}

		var end int
		var ok bool
		var estTotal int
		if useTotalMode {
			fixed := c.FixedTokens
			if c.FixedTokensFn != nil {
				fixed = c.FixedTokensFn(ctx, branch, committedMem)
			}
			cal := c.Calibration
			if cal <= 0 && c.ChatModel != "" {
				if recent, rErr := c.store.RecentTurnRunsForModel(ctx, chatID, c.ChatModel, 5); rErr == nil {
					cal = CalibrationFactorFromRuns(recent)
				}
			}
			anchorRun, anchorUserIdx, _ := c.store.LatestTurnRunOnBranch(ctx, chatID, branch)
			evalTotal := func(opts EstimateOptions) TotalTokensResult {
				return EstimateTotalTokens(TotalTokensInput{
					Branch:        branch,
					ActiveMemory:  committedMem,
					Model:         c.ChatModel,
					FixedTokens:   fixed,
					Calibration:   cal,
					EstimateOpts:  opts,
					AnchorRun:     anchorRun,
					AnchorUserIdx: anchorUserIdx,
				})
			}
			totalRes := evalTotal(estOpts)
			midpoint := (compactTrigger + keepTarget) / 2
			mustCompactOne := forceAtLeastOne && chunks == 0
			if !forceTarget && chunks == 0 && totalRes.Total <= compactTrigger {
				return chunks, nil
			}
			if (forceTarget || chunks > 0) && totalRes.Total <= stopTarget && !mustCompactOne {
				return chunks, nil
			}

			// C.1: Before calling the LLM, try advancing the state_patch prune boundary first.
			if !triedPrune && chunks == 0 && !mustCompactOne {
				triedPrune = true
				if candID, canPrune := NextStatePatchPruneAnchor(branch, StatePatchKeepTurns); canPrune &&
					HasUnprunedStatePatch(branch, startFloor, estOpts.StatePatchPruneAnchorID, candID) {
					if marked, mErr := c.store.MarkStatePatchPruneAnchor(ctx, chatID, candID); mErr != nil {
						return chunks, fmt.Errorf("mark state_patch prune anchor: %w", mErr)
					} else if marked {
						estOpts.StatePatchPruneAnchorID = candID
						totalRes = evalTotal(estOpts)
						if !forceTarget && totalRes.Total < midpoint {
							return chunks, nil
						}
						if forceTarget && totalRes.Total <= stopTarget {
							return chunks, nil
						}
					}
				}
			}

			rawEst := EstimateMessagesTokensForBranch(branch, startFloor, estOpts)
			if rawEst <= 0 {
				return chunks, nil
			}
			desired := totalRes.Total - stopTarget
			if mustCompactOne && desired <= 0 {
				desired = 1
			}
			if chunkTokens > 0 && desired > chunkTokens {
				desired = chunkTokens
			}
			bgBudget, bErr := c.InputBudget(committedMem)
			if bErr != nil {
				return chunks, bErr
			}
			if bgBudget > 0 {
				estTotal = chunks + EstimateCompactionChunks(totalRes.Total-stopTarget, bgBudget)
			} else if chunkTokens > 0 {
				estTotal = chunks + EstimateCompactionChunks(totalRes.Total-stopTarget, chunkTokens)
			}
			if mustCompactOne && estTotal < 1 {
				estTotal = 1
			}
			end, ok = selectChunkForTargetWithBranch(branch, startFloor, desired, bgBudget, estOpts)
		} else {
			mustCompactOne := forceAtLeastOne && chunks == 0
			if EstimateMessagesTokensForBranch(branch, startFloor, estOpts) <= compactTrigger && !mustCompactOne {
				return chunks, nil
			}
			targetChunk := chunkTokens
			if mustCompactOne && targetChunk <= 0 {
				targetChunk = 1
			}
			end, ok = selectChunkWithBranch(branch, startFloor, targetChunk, estOpts)
			if (!ok || end <= 0) && mustCompactOne {
				end, ok = selectChunkForTargetWithBranch(branch, startFloor, 1, 0, estOpts)
			}
		}
		if !ok || end <= 0 {
			return chunks, nil
		}

		chunk := raw[:end]
		anchorMsg := chunk[len(chunk)-1]
		anchorFloor := startFloor + end - 1

		// Guard against non-advancing anchors (corrupt/stale pointers or buggy selection).
		if committedMem != nil {
			if anchorMsg.ID == committedMem.AnchorMessageID {
				return chunks, errors.New("compaction anchor did not advance")
			}
			for i, m := range branch {
				if m.ID == committedMem.AnchorMessageID && anchorFloor <= i {
					return chunks, errors.New("compaction anchor did not advance")
				}
			}
		}
		if seenAnchors[anchorMsg.ID] {
			return chunks, errors.New("compaction anchor did not advance")
		}
		if chunks >= MaxChunksPerJob {
			return chunks, fmt.Errorf("compaction exceeded max chunks per job (%d)", MaxChunksPerJob)
		}

		if c.OnChunkStart != nil {
			c.OnChunkStart(chunks+1, estTotal)
		}

		expectedMsgs := snapshotMessages(chunk)
		var prevCommittedID *uint64
		if committedMem != nil {
			id := committedMem.ID
			prevCommittedID = &id
		}

		if mode == "every_reply" {
			promoted, stale, err := c.promotePendingMemory(ctx, chatID, branch[len(branch)-1].ID, anchorMsg.ID, expectedMsgs, prevCommittedID)
			if errors.Is(err, store.ErrMessageNotFound) {
				return chunks, nil
			}
			if err != nil {
				return chunks, err
			}
			if stale {
				return chunks, nil
			}
			if promoted {
				seenAnchors[anchorMsg.ID] = true
				chunks++
				continue
			}
		}

		committed, err := c.compactChunkWithLLM(ctx, chatID, committedMem, chunk, startFloor, anchorMsg.ID, expectedMsgs, prevCommittedID)
		if err != nil {
			return chunks, err
		}
		if !committed {
			return chunks, nil
		}
		seenAnchors[anchorMsg.ID] = true
		chunks++
	}
}

func snapshotMessages(msgs []model.Message) []store.MessageSnapshot {
	out := make([]store.MessageSnapshot, len(msgs))
	for i, m := range msgs {
		var p *uint64
		if m.ParentID != nil {
			v := *m.ParentID
			p = &v
		}
		out[i] = store.MessageSnapshot{
			ID:       m.ID,
			ParentID: p,
			Content:  m.Content,
			IsHidden: m.IsHidden,
		}
	}
	return out
}

func (c *Compactor) isOnCurrentBranch(ctx context.Context, chatID, msgID uint64) (bool, error) {
	ch, err := c.store.GetChat(ctx, chatID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if ch.CurrentLeafID == nil {
		return false, nil
	}
	branch, err := c.store.Branch(ctx, *ch.CurrentLeafID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, m := range branch {
		if m.ID == msgID {
			return true, nil
		}
	}
	return false, nil
}

func (c *Compactor) updateEveryReply(ctx context.Context, chatID uint64, assistantMsgID uint64) error {
	onBranch, err := c.isOnCurrentBranch(ctx, chatID, assistantMsgID)
	if err != nil {
		return fmt.Errorf("check branch for memory_update: %w", err)
	}
	if !onBranch {
		return nil
	}

	branch, err := c.store.Branch(ctx, assistantMsgID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load branch for memory_update: %w", err)
	}
	if len(branch) == 0 {
		return nil
	}

	var prevMem *model.MemoryVersion
	if len(branch) >= 2 {
		mv, err := c.store.LatestAnyMemoryOnBranch(ctx, branch[len(branch)-2].ID)
		if errors.Is(err, store.ErrMessageNotFound) {
			return nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("load previous memory: %w", err)
		}
		prevMem = mv
	}

	// Include the latest turn: preceding user message (if present) + assistantMsg.
	startIdx := len(branch) - 1
	if startIdx > 0 && branch[startIdx-1].Role == "user" {
		startIdx--
	}
	turnMsgs := branch[startIdx:]
	expectedMsgs := snapshotMessages(turnMsgs)

	doc, _, err := c.runStructuredMemoryLLM(ctx, chatID, assistantMsgID, "memory_update", prevMem, turnMsgs, startIdx)
	if err != nil {
		return err
	}

	mv := &model.MemoryVersion{
		ChatID:          chatID,
		AnchorMessageID: assistantMsgID,
		Pending:         true,
	}
	WriteDocument(mv, doc)
	committed, err := c.store.SaveAndLinkMemoryVersion(ctx, mv, store.MemoryCommitCheck{
		AnchorMsgID:         assistantMsgID,
		ExpectedMsgs:        expectedMsgs,
		CheckAnchorUnlinked: true,
	})
	if err != nil {
		return fmt.Errorf("save pending memory version: %w", err)
	}
	if !committed {
		c.log.Debug("discarded stale pending memory_update result", "chat_id", chatID, "anchor_msg_id", assistantMsgID)
	}
	return nil
}

func (c *Compactor) promotePendingMemory(ctx context.Context, chatID, leafID, anchorMsgID uint64, expectedMsgs []store.MessageSnapshot, expectedPrevCommittedID *uint64) (promoted bool, stale bool, err error) {
	latestAny, err := c.store.LatestAnyMemoryOnBranch(ctx, leafID)
	if errors.Is(err, store.ErrMessageNotFound) {
		return false, false, err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) || latestAny == nil || !latestAny.Pending {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("load latest pending memory: %w", err)
	}

	srcID := latestAny.ID
	mv := &model.MemoryVersion{
		ChatID:          chatID,
		AnchorMessageID: anchorMsgID,
		Pending:         false,
		Abstract:        latestAny.Abstract,
		Profiles:        latestAny.Profiles,
		Relationships:   latestAny.Relationships,
		Timeline:        latestAny.Timeline,
		Items:           latestAny.Items,
	}
	committed, err := c.store.SaveAndLinkMemoryVersion(ctx, mv, store.MemoryCommitCheck{
		AnchorMsgID:               anchorMsgID,
		ExpectedMsgs:              expectedMsgs,
		VerifyPrevCommitted:       true,
		ExpectedPrevCommittedMVID: expectedPrevCommittedID,
		SourcePendingMVID:         &srcID,
	})
	if err != nil {
		return false, false, fmt.Errorf("save promoted memory version: %w", err)
	}
	if !committed {
		c.log.Debug("discarded stale pending memory promotion", "chat_id", chatID, "anchor_msg_id", anchorMsgID, "pending_id", srcID)
		return false, true, nil
	}
	if c.OnCommitted != nil {
		c.OnCommitted(ctx, chatID)
	}
	return true, false, nil
}

func (c *Compactor) compactChunkWithLLM(ctx context.Context, chatID uint64, prevMem *model.MemoryVersion, chunk []model.Message, startFloor int, anchorMsgID uint64, expectedMsgs []store.MessageSnapshot, expectedPrevCommittedID *uint64) (bool, error) {
	doc, err := c.foldChunkWithSplitting(ctx, chatID, prevMem, chunk, startFloor, anchorMsgID)
	if err != nil {
		return false, err
	}

	mv := &model.MemoryVersion{
		ChatID:          chatID,
		AnchorMessageID: anchorMsgID,
		Pending:         false,
	}
	WriteDocument(mv, doc)
	committed, err := c.store.SaveAndLinkMemoryVersion(ctx, mv, store.MemoryCommitCheck{
		AnchorMsgID:               anchorMsgID,
		ExpectedMsgs:              expectedMsgs,
		VerifyPrevCommitted:       true,
		ExpectedPrevCommittedMVID: expectedPrevCommittedID,
	})
	if err != nil {
		return false, fmt.Errorf("save memory version: %w", err)
	}
	if !committed {
		c.log.Debug("discarded stale compaction result", "chat_id", chatID, "anchor_msg_id", anchorMsgID)
		return false, nil
	}
	if c.OnCommitted != nil {
		c.OnCommitted(ctx, chatID)
	}
	return true, nil
}

// foldChunkWithSplitting runs a single compaction call when chunk fits inside the compactor
// model's input budget, or packs/splits oversized messages (E.4) into sequential fold calls
// before committing the final Document on anchorMsgID.
func (c *Compactor) foldChunkWithSplitting(ctx context.Context, chatID uint64, prevMem *model.MemoryVersion, chunk []model.Message, startFloor int, anchorMsgID uint64) (Document, error) {
	bgBudget, err := c.InputBudget(prevMem)
	if err != nil {
		return Document{}, err
	}
	if bgBudget <= 0 || EstimateMessagesTokensWithOptions(chunk, c.EstimateOpts) <= bgBudget {
		doc, _, err := c.runStructuredMemoryLLM(ctx, chatID, anchorMsgID, "compaction", prevMem, chunk, startFloor)
		return doc, err
	}

	// Build sequential sub-batches fitting bgBudget; split any single oversized message.
	curMem := prevMem
	var lastDoc Document
	didRun := false
	var batch []model.Message
	batchStart := startFloor
	batchTokens := 0

	flushBatch := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		doc, _, err := c.runStructuredMemoryLLM(ctx, chatID, anchorMsgID, "compaction", curMem, batch, batchStart)
		if err != nil {
			return err
		}
		lastDoc = doc
		didRun = true
		next := &model.MemoryVersion{ChatID: chatID}
		WriteDocument(next, doc)
		curMem = next
		batch = nil
		batchTokens = 0
		return nil
	}

	for i, m := range chunk {
		if m.IsHidden {
			continue
		}
		mTok := EstimateMessageTokensWithOptions(m, c.EstimateOpts)
		curBudget, bErr := c.InputBudget(curMem)
		if bErr != nil {
			return Document{}, bErr
		}
		if curBudget <= 0 {
			curBudget = bgBudget
		}

		if mTok > curBudget {
			if err := flushBatch(); err != nil {
				return Document{}, err
			}
			// Recompute budget after flushing prior batch.
			curBudget, bErr = c.InputBudget(curMem)
			if bErr != nil {
				return Document{}, bErr
			}
			parts := SplitTextForBudget(string(m.Content), max(128, curBudget))
			for _, part := range parts {
				if err := ctx.Err(); err != nil {
					return Document{}, err
				}
				sliceMsg := m
				sliceMsg.Content = model.LongText(part)
				sliceMsg.ToolEvents = ""
				doc, _, err := c.runStructuredMemoryLLM(ctx, chatID, anchorMsgID, "compaction", curMem, []model.Message{sliceMsg}, startFloor+i)
				if err != nil {
					return Document{}, err
				}
				lastDoc = doc
				didRun = true
				next := &model.MemoryVersion{ChatID: chatID}
				WriteDocument(next, doc)
				curMem = next
			}
			continue
		}

		if len(batch) > 0 && batchTokens+mTok > curBudget {
			if err := flushBatch(); err != nil {
				return Document{}, err
			}
		}
		if len(batch) == 0 {
			batchStart = startFloor + i
		}
		batch = append(batch, m)
		batchTokens += mTok
	}
	if err := flushBatch(); err != nil {
		return Document{}, err
	}
	if !didRun {
		return ParseDocument(curMem), nil
	}
	return lastDoc, nil
}

func formatPrevMemoryJSON(prev *model.MemoryVersion) string {
	if prev == nil {
		return `{"abstract":"","profiles":[],"relationships":[],"timeline":[],"items":[]}`
	}
	raw, _ := json.Marshal(ParseDocument(prev))
	return string(raw)
}

func (c *Compactor) runStructuredMemoryLLM(
	ctx context.Context,
	chatID uint64,
	anchorMsgID uint64,
	runKind string,
	prevMem *model.MemoryVersion,
	chunk []model.Message,
	startFloor int,
) (Document, model.TokenUsage, error) {
	target := c.Target
	if target == nil {
		var err error
		target, err = c.loadTarget(ctx)
		if err != nil {
			return Document{}, model.TokenUsage{}, err
		}
	}

	skipItems := c.hasInventoryState(ctx, chatID)

	start := time.Now()
	run := &model.AgentRun{
		ChatID:    chatID,
		MessageID: &anchorMsgID,
		Kind:      runKind,
		Status:    "running",
		Model:     target.Model,
	}
	if err := c.store.CreateAgentRun(ctx, run); err != nil {
		return Document{}, model.TokenUsage{}, fmt.Errorf("create %s run: %w", runKind, err)
	}

	sysPrompt := strings.TrimSpace(c.SystemPrompt)
	if sysPrompt == "" {
		sysPrompt = store.DefaultCompactionSystemPrompt
	}
	userPrompt := buildMemoryUserPrompt(prevMem, chunk, startFloor, skipItems)
	req := llm.Request{
		Messages: []llm.Message{
			{Role: "system", Parts: []llm.Part{{Text: sysPrompt}}},
			{Role: "user", Parts: []llm.Part{{Text: userPrompt}}},
		},
	}

	secrets := target.SecretValues()
	var totalUsage model.TokenUsage
	var stepCosts []llm.StepCost
	var lastDoneCost *float64
	attempts := 0
	for attempt := 0; attempt < 2; attempt++ {
		attempts++
		reply, usage, callSteps, doneCost, callErr := c.invokeOnce(ctx, target, req)
		totalUsage = addTokenUsage(totalUsage, usage)
		stepCosts = append(stepCosts, callSteps...)
		lastDoneCost = doneCost
		if callErr != nil {
			costUSD, costSource := llm.ComputeRunCost(stepCosts, totalUsage, lastDoneCost, target.Pricing)
			c.finishFailedRun(run.ID, secrets, attempts, totalUsage, time.Since(start).Milliseconds(), costUSD, costSource, callErr)
			return Document{}, totalUsage, llm.SanitizeError(callErr, secrets...)
		}

		doc, parseErr := parseMemoryDocument(reply)
		if parseErr == nil {
			if skipItems {
				doc.Items = []Item{}
			}
			stepsJSON, _ := json.Marshal(struct {
				Attempts int `json:"attempts"`
			}{Attempts: attempts})
			costUSD, costSource := llm.ComputeRunCost(stepCosts, totalUsage, lastDoneCost, target.Pricing)
			if err := c.store.FinishAgentRunWithMetrics(ctx, run.ID, "done", "", model.LongText(stepsJSON), totalUsage, store.AgentRunMetrics{
				DurationMs: time.Since(start).Milliseconds(),
				CostUSD:    costUSD,
				CostSource: costSource,
			}); err != nil {
				c.log.Warn("finish memory agent run failed", "run_id", run.ID, "err", err)
			}
			return doc, totalUsage, nil
		}

		if attempt == 0 {
			req.Messages = append(req.Messages,
				llm.Message{Role: "assistant", Parts: []llm.Part{{Text: reply}}},
				llm.Message{Role: "user", Parts: []llm.Part{{Text: fmt.Sprintf("上一次输出不是合法 JSON（错误：%v）。请严格只输出一个符合格式要求的 JSON 对象，不要附加任何说明或 Markdown", parseErr)}}},
			)
			continue
		}

		costUSD, costSource := llm.ComputeRunCost(stepCosts, totalUsage, lastDoneCost, target.Pricing)
		c.finishFailedRun(run.ID, secrets, attempts, totalUsage, time.Since(start).Milliseconds(), costUSD, costSource, parseErr)
		return Document{}, totalUsage, parseErr
	}

	return Document{}, totalUsage, errors.New("unreachable")
}

func (c *Compactor) invokeOnce(ctx context.Context, target *llm.Target, req llm.Request) (string, model.TokenUsage, []llm.StepCost, *float64, error) {
	callCtx, cancel := context.WithTimeout(ctx, compactTimeout)
	defer cancel()

	ch, err := c.run(callCtx, target, req, nil, 1, "none")
	if err != nil {
		return "", model.TokenUsage{}, nil, nil, err
	}

	var text strings.Builder
	var usage model.TokenUsage
	var stepCosts []llm.StepCost
	var doneCost *float64
	gotDone := false
	for ev := range ch {
		switch ev.Kind {
		case llm.EventText:
			text.WriteString(ev.Text)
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
			return text.String(), usage, stepCosts, doneCost, ev.Err
		}
	}
	if !gotDone {
		return text.String(), usage, stepCosts, doneCost, errors.New("memory llm stream ended without done event")
	}
	return text.String(), usage, stepCosts, doneCost, nil
}

func (c *Compactor) finishFailedRun(runID uint64, secrets []string, attempts int, usage model.TokenUsage, durationMs int64, costUSD *float64, costSource string, err error) {
	stepsJSON, _ := json.Marshal(struct {
		Attempts int `json:"attempts"`
	}{Attempts: attempts})
	msg := llm.SanitizeError(err, secrets...).Error()
	if len(msg) > 200 {
		msg = msg[:200]
	}
	dbCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if dbErr := c.store.FinishAgentRunWithMetrics(dbCtx, runID, "error", fmt.Sprintf("%T: %s", err, msg), model.LongText(stepsJSON), usage, store.AgentRunMetrics{
		DurationMs: durationMs,
		CostUSD:    costUSD,
		CostSource: costSource,
	}); dbErr != nil {
		c.log.Warn("finish failed memory run error", "run_id", runID, "err", dbErr)
	}
}

func (c *Compactor) latestCommittedMemory(ctx context.Context, leafID uint64) (*model.MemoryVersion, error) {
	mv, err := c.store.LatestMemoryOnBranch(ctx, leafID)
	if errors.Is(err, store.ErrMessageNotFound) {
		return nil, err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load active memory: %w", err)
	}
	return mv, nil
}

func (c *Compactor) loadMemoryMode(ctx context.Context) string {
	val, err := c.store.GetSetting(ctx, store.SettingMemoryUpdateMode)
	if err != nil {
		return DefaultMemoryUpdateMode
	}
	trimmed := strings.TrimSpace(val)
	if trimmed == "every_reply" {
		return "every_reply"
	}
	return DefaultMemoryUpdateMode
}

func (c *Compactor) loadTarget(ctx context.Context) (*llm.Target, error) {
	provStr, _ := c.store.GetSetting(ctx, store.SettingBackgroundProviderID)
	modelStr, _ := c.store.GetSetting(ctx, store.SettingBackgroundModel)
	provStr = strings.TrimSpace(provStr)
	modelStr = strings.TrimSpace(modelStr)
	if provStr != "" && modelStr != "" {
		if provID, parseErr := strconv.ParseUint(provStr, 10, 64); parseErr == nil && provID > 0 {
			if prov, err := c.store.ProviderWithKey(ctx, provID); err == nil {
				pm, _ := c.store.GetProviderModel(ctx, prov.ID, modelStr)
				prof := &model.ModelProfile{ProviderID: prov.ID, ModelID: modelStr}
				return llm.ResolveModel(prov, prof, nil, pm), nil
			}
		}
	}
	mainStr, err := c.store.GetSetting(ctx, store.SettingDefaultProfile)
	if err != nil || strings.TrimSpace(mainStr) == "" {
		return nil, errors.New("memory: no default profile or background model configured")
	}
	id, err := strconv.ParseUint(strings.TrimSpace(mainStr), 10, 64)
	if err != nil || id == 0 {
		return nil, errors.New("memory: invalid default profile id")
	}
	return c.loadProfileTarget(ctx, id)
}

func (c *Compactor) loadProfileTarget(ctx context.Context, profileID uint64) (*llm.Target, error) {
	prof, err := c.store.GetProfile(ctx, profileID)
	if err != nil {
		return nil, fmt.Errorf("memory: load profile %d: %w", profileID, err)
	}
	prov, err := c.store.ProviderWithKey(ctx, prof.ProviderID)
	if err != nil {
		return nil, fmt.Errorf("memory: load provider %d: %w", prof.ProviderID, err)
	}
	return llm.Resolve(prov, prof, nil), nil
}

func (c *Compactor) hasInventoryState(ctx context.Context, chatID uint64) bool {
	ss, err := c.store.GetStateSchema(ctx, chatID)
	if err != nil || ss == nil || ss.Schema.Root == nil {
		return false
	}
	return schemaHasInventoryKey(ss.Schema.Root)
}

func schemaHasInventoryKey(n *state.Node) bool {
	if n == nil {
		return false
	}
	for k, child := range n.Properties {
		lower := strings.ToLower(k)
		for _, kw := range []string{"背包", "物品", "道具", "装备", "inventory", "items"} {
			if strings.Contains(lower, kw) {
				return true
			}
		}
		if schemaHasInventoryKey(child) {
			return true
		}
	}
	return schemaHasInventoryKey(n.Items)
}

func buildMemoryUserPrompt(prev *model.MemoryVersion, msgs []model.Message, startFloor int, skipItems bool) string {
	var b strings.Builder
	b.WriteString("【上一版记忆（JSON）】\n")
	b.WriteString(formatPrevMemoryJSON(prev))

	if skipItems {
		b.WriteString("\n\n【状态道具提示】\n状态中已有道具/背包类字段，输出 JSON 的 items 字段请保持为空数组 []")
	}

	b.WriteString("\n\n【本段对话原文】\n")
	wrote := false
	for i, m := range msgs {
		if m.IsHidden {
			continue
		}
		if wrote {
			b.WriteString("\n\n")
		}
		b.WriteString(fmt.Sprintf("#%d %s：%s", startFloor+i, m.Role, string(m.Content)))
		wrote = true
	}
	return b.String()
}

func parseMemoryDocument(raw string) (Document, error) {
	cleaned := stripJSONCodeFence(strings.TrimSpace(raw))
	if cleaned == "" || !strings.HasPrefix(cleaned, "{") {
		return Document{}, errors.New("output is not a JSON object")
	}
	var doc Document
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return Document{}, err
	}
	return doc, nil
}

func stripJSONCodeFence(s string) string {
	if !strings.HasPrefix(s, "```") {
		return s
	}
	nl := strings.IndexByte(s, '\n')
	if nl < 0 {
		return s
	}
	body := s[nl+1:]
	if end := strings.LastIndex(body, "```"); end >= 0 {
		body = body[:end]
	}
	return strings.TrimSpace(body)
}

func addTokenUsage(a, b model.TokenUsage) model.TokenUsage {
	return model.TokenUsage{
		Input:      a.Input + b.Input,
		Output:     a.Output + b.Output,
		CacheRead:  a.CacheRead + b.CacheRead,
		CacheWrite: a.CacheWrite + b.CacheWrite,
		Reasoning:  a.Reasoning + b.Reasoning,
	}
}
