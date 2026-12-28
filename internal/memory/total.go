package memory

import (
	"encoding/json"
	"math"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
)

const (
	// MinCalibrationFactor / MaxCalibrationFactor bound the per-model actual/estimated ratio.
	MinCalibrationFactor = 0.5
	MaxCalibrationFactor = 1.5
	// DefaultOutputReserveCap caps the output portion of R (min(maxOutput, 8k) + 10% * W).
	DefaultOutputReserveCap = 8000
)

// ReserveTokens computes R = min(maxOutputTokens, 8000) + 10% * window.
// When maxOutputTokens <= 0 (unset), 8000 is used.
func ReserveTokens(window, maxOutputTokens int) int {
	if window <= 0 {
		window = DefaultMaxContextTokens
	}
	outCap := maxOutputTokens
	if outCap <= 0 || outCap > DefaultOutputReserveCap {
		outCap = DefaultOutputReserveCap
	}
	return outCap + int(float64(window)*0.10)
}

// AvailableTokens computes U = W - R, clamped >= 0.
func AvailableTokens(window, maxOutputTokens int) int {
	if window <= 0 {
		window = DefaultMaxContextTokens
	}
	u := window - ReserveTokens(window, maxOutputTokens)
	if u < 0 {
		return 0
	}
	return u
}

// ClampCalibrationFactor clamps raw (actual / estimated) into [0.5, 1.5].
// Non-positive, NaN, or infinite values return 1.0.
func ClampCalibrationFactor(raw float64) float64 {
	if raw <= 0 || math.IsNaN(raw) || math.IsInf(raw, 0) {
		return 1.0
	}
	if raw < MinCalibrationFactor {
		return MinCalibrationFactor
	}
	if raw > MaxCalibrationFactor {
		return MaxCalibrationFactor
	}
	return raw
}

// CalibrationFactorFromRuns derives the per-model calibration factor (actual / estimated)
// from recent completed turn runs with both FirstPromptTokens > 0 and an embedded
// estimated_prompt_tokens value in ContextBreakdown. Returns 1.0 when no valid sample exists.
func CalibrationFactorFromRuns(runs []model.AgentRun) float64 {
	var sumActual, sumEst float64
	for _, r := range runs {
		if r.FirstPromptTokens <= 0 || len(r.ContextBreakdown) == 0 {
			continue
		}
		var partial struct {
			EstimatedPromptTokens int64 `json:"estimated_prompt_tokens"`
		}
		if json.Unmarshal([]byte(r.ContextBreakdown), &partial) != nil || partial.EstimatedPromptTokens <= 0 {
			continue
		}
		sumActual += float64(r.FirstPromptTokens)
		sumEst += float64(partial.EstimatedPromptTokens)
	}
	if sumEst <= 0 {
		return 1.0
	}
	return ClampCalibrationFactor(sumActual / sumEst)
}

// TotalTokensInput supplies the inputs for EstimateTotalTokens (design section A.1–A.5).
type TotalTokensInput struct {
	Branch          []model.Message
	ActiveMemory    *model.MemoryVersion
	Model           string
	FixedTokens     int // tools + ① + ② + ④ (excluding pending user text)
	PendingUserText string
	Calibration     float64 // clamped to [0.5, 1.5]; 0 defaults to 1.0
	EstimateOpts    EstimateOptions
	// AnchorRun is the most recent completed turn run on Branch with FirstPromptTokens > 0.
	// AnchorUserIdx is the index in Branch of the user message that started AnchorRun.
	AnchorRun     *model.AgentRun
	AnchorUserIdx int
}

// TotalTokensResult reports the estimated next-request prompt token count T and its provenance.
type TotalTokensResult struct {
	Total       int
	UsedActual  bool
	Calibration float64
	FixedTokens int
	RawTokens   int
}

// EstimateToolsTokens estimates token count for the declared tool list.
func EstimateToolsTokens(tools []llm.Tool) int {
	total := 0
	for _, t := range tools {
		total += EstimateTokens(t.Name + t.Description + string(t.Schema))
	}
	return total
}

// EstimateFixedTokens estimates the non-history portion F (excluding pending user text):
// tools + ① Prefix + ② (UserProfile + formatted MemoryVersion) + ④ Tail.
// Using the rendered Prefix/Tail strings avoids double-counting historical lore_* tool events
// that prompt.Build's Sections["lore"] includes alongside history.
func EstimateFixedTokens(tools []llm.Tool, prefix, userProfile string, mem *model.MemoryVersion, tail string) int {
	return EstimateToolsTokens(tools) +
		EstimateTokens(prefix) +
		EstimateTokens(userProfile) +
		EstimateTokens(Format(mem)) +
		EstimateTokens(tail)
}

// ScaleTokens multiplies est by a clamped calibration factor.
func ScaleTokens(est int, cal float64) int {
	return scaleTokens(est, ClampCalibrationFactor(cal))
}

func scaleTokens(est int, cal float64) int {
	if est <= 0 {
		return 0
	}
	return int(math.Round(float64(est) * cal))
}

func sameMemoryVersion(runMVID *uint64, active *model.MemoryVersion) bool {
	var activeID uint64
	if active != nil {
		activeID = active.ID
	}
	var runID uint64
	if runMVID != nil {
		runID = *runMVID
	}
	return runID == activeID
}

func sameStatePatchAnchor(runAnchorID *uint64, activeAnchorID uint64) bool {
	var runID uint64
	if runAnchorID != nil {
		runID = *runAnchorID
	}
	return runID == activeAnchorID
}

// EstimateTotalTokens computes T (estimated next-request prompt tokens, including F and history).
//
// A.1: If AnchorRun exists on the branch for the same model, memory version, and state_patch
// prune anchor with FirstPromptTokens > 0, T = FirstPromptTokens + calibrated estimate of
// messages added after AnchorUserIdx plus PendingUserText.
// A.2: Otherwise, T = calibrated estimate of FixedTokens + RawWindow(Branch, ActiveMemory) + PendingUserText.
func EstimateTotalTokens(in TotalTokensInput) TotalTokensResult {
	cal := ClampCalibrationFactor(in.Calibration)
	raw := RawWindow(in.Branch, in.ActiveMemory)
	rawStartIdx := len(in.Branch) - len(raw)
	rawEst := EstimateMessagesTokensForBranch(in.Branch, rawStartIdx, in.EstimateOpts)
	pendingEst := EstimateTokens(in.PendingUserText)
	fixedEst := max(0, in.FixedTokens)

	// A.1: Same model, recorded first_prompt_tokens, valid user anchor index, unchanged memory version and prune anchor.
	if in.AnchorRun != nil &&
		in.Model != "" &&
		in.AnchorRun.Model == in.Model &&
		in.AnchorRun.FirstPromptTokens > 0 &&
		in.AnchorUserIdx >= 0 &&
		in.AnchorUserIdx < len(in.Branch) &&
		sameMemoryVersion(in.AnchorRun.MemoryVersionID, in.ActiveMemory) &&
		sameStatePatchAnchor(in.AnchorRun.StatePatchPruneAnchorID, in.EstimateOpts.StatePatchPruneAnchorID) {
		deltaEst := EstimateMessagesTokensForBranch(in.Branch, in.AnchorUserIdx+1, in.EstimateOpts) + pendingEst
		return TotalTokensResult{
			Total:       int(in.AnchorRun.FirstPromptTokens) + scaleTokens(deltaEst, cal),
			UsedActual:  true,
			Calibration: cal,
			FixedTokens: fixedEst,
			RawTokens:   rawEst,
		}
	}

	// A.2: Full estimate when model differs, memory changed, or no recorded run exists.
	return TotalTokensResult{
		Total:       scaleTokens(fixedEst+rawEst+pendingEst, cal),
		UsedActual:  false,
		Calibration: cal,
		FixedTokens: fixedEst,
		RawTokens:   rawEst,
	}
}
