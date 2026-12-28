package memory

import (
	"github.com/ailelix/AgenTavern/internal/model"
)

// SelectVersionInput supplies all inputs needed to choose the active MemoryVersion
// according to design section D (shared across delete-floor and model-switch paths).
type SelectVersionInput struct {
	Branch          []model.Message
	Committed       []*model.MemoryVersion // ordered oldest -> newest along Branch
	Model           string
	ContextWindow   int
	Ratios          Ratios
	PendingUserText string
	Calibration     float64
	EstimateOpts    EstimateOptions
	// AnchorRun / AnchorUserIdx come from store.LatestTurnRunOnBranch (may be nil / -1).
	AnchorRun     *model.AgentRun
	AnchorUserIdx int
	// FixedTokensFor returns F (tools + ① + ② + ④, excluding pending user text) for a candidate
	// MemoryVersion (which may be nil).
	FixedTokensFor func(mem *model.MemoryVersion) int
}

// SelectVersionResult reports the chosen MemoryVersion and its token estimate T.
type SelectVersionResult struct {
	Memory         *model.MemoryVersion
	Total          TotalTokensResult
	CompactTrigger int
	KeepTarget     int
	Midpoint       int
	Changed        bool
}

// SelectMemoryVersion picks the active MemoryVersion along Branch using one rule for both
// floor deletions and model switches (section D):
//
//  1. Default to the previous turn's MemoryVersion on this branch if still anchored; otherwise
//     default to the latest committed MemoryVersion on Branch (or nil).
//  2. If T > compactTrigger (Compact * W): advance to the earliest newer committed version that
//     brings T <= compactTrigger, or the latest committed version if none does.
//  3. Else if T < midpoint ((Compact + Keep) / 2 * W): fall back to the earliest earlier
//     committed version (or nil / no summary) whose T <= midpoint.
//  4. Otherwise keep the current version (hysteresis band avoids ping-ponging).
func SelectMemoryVersion(in SelectVersionInput) SelectVersionResult {
	ratios := in.Ratios
	if !ratios.valid() {
		ratios = DefaultRatios
	}
	keepTarget, chunk := Thresholds(in.ContextWindow, ratios)
	compactTrigger := keepTarget + chunk
	midpoint := (compactTrigger + keepTarget) / 2

	// candidates[0] = nil (no summary); candidates[1..n] = Committed oldest -> newest.
	candidates := make([]*model.MemoryVersion, 0, len(in.Committed)+1)
	candidates = append(candidates, nil)
	candidates = append(candidates, in.Committed...)

	eval := func(mv *model.MemoryVersion) TotalTokensResult {
		fixed := 0
		if in.FixedTokensFor != nil {
			fixed = in.FixedTokensFor(mv)
		}
		return EstimateTotalTokens(TotalTokensInput{
			Branch:          in.Branch,
			ActiveMemory:    mv,
			Model:           in.Model,
			FixedTokens:     fixed,
			PendingUserText: in.PendingUserText,
			Calibration:     in.Calibration,
			EstimateOpts:    in.EstimateOpts,
			AnchorRun:       in.AnchorRun,
			AnchorUserIdx:   in.AnchorUserIdx,
		})
	}

	// Step 1: pick starting candidate index.
	curIdx := len(candidates) - 1
	if in.AnchorRun != nil {
		if in.AnchorRun.MemoryVersionID == nil || *in.AnchorRun.MemoryVersionID == 0 {
			curIdx = 0
		} else {
			wantID := *in.AnchorRun.MemoryVersionID
			for i := 1; i < len(candidates); i++ {
				if candidates[i].ID == wantID {
					curIdx = i
					break
				}
			}
		}
	}

	curRes := eval(candidates[curIdx])
	chosenIdx := curIdx
	chosenRes := curRes

	switch {
	case curRes.Total > compactTrigger:
		// Step 2: advance toward newer summaries; prefer earliest newer that fits <= compactTrigger.
		if curIdx < len(candidates)-1 {
			chosenIdx = len(candidates) - 1
			chosenRes = eval(candidates[chosenIdx])
			for i := curIdx + 1; i < len(candidates); i++ {
				r := eval(candidates[i])
				if r.Total <= compactTrigger {
					chosenIdx = i
					chosenRes = r
					break
				}
			}
		}
	case curRes.Total < midpoint:
		// Step 3: expand raw history to the earliest earlier version (including nil) with T <= midpoint.
		for i := 0; i < curIdx; i++ {
			r := eval(candidates[i])
			if r.Total <= midpoint {
				chosenIdx = i
				chosenRes = r
				break
			}
		}
	}

	return SelectVersionResult{
		Memory:         candidates[chosenIdx],
		Total:          chosenRes,
		CompactTrigger: compactTrigger,
		KeepTarget:     keepTarget,
		Midpoint:       midpoint,
		Changed:        chosenIdx != curIdx,
	}
}
