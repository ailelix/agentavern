package memory

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
)

// StatePatchKeepTurns is the number of most recent complete turns whose state_patch calls
// remain intact when advancing the prune boundary on compaction triggers (section B.2 / C.1).
const StatePatchKeepTurns = 10

// CompactStatePatchResult formats a state_patch ToolResult.Output compactly for LLM replay
// and token estimation (section B.1). The full output remains persisted in the database for UI.
//
//   - If succeeded (!isError and no failed ops): "成功"
//   - If failed (isError or failed ops): keep only the failed item(s) and their error reason(s).
func CompactStatePatchResult(output string, isError bool) string {
	trimmed := strings.TrimSpace(output)
	if isError {
		if trimmed == "" {
			return "失败"
		}
		return trimmed
	}
	if trimmed == "" {
		return "成功"
	}

	// Standard state_patch output from agent.Toolbox is a JSON array of state.OpResult.
	var opResults []struct {
		Op struct {
			Op   string `json:"op"`
			Path string `json:"path"`
			Key  any    `json:"key"`
		} `json:"op"`
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(trimmed), &opResults); err == nil {
		var failed []string
		for _, r := range opResults {
			if r.OK {
				continue
			}
			label := strings.TrimSpace(r.Op.Op + " " + r.Op.Path)
			reason := strings.TrimSpace(r.Message)
			switch {
			case label != "" && reason != "":
				failed = append(failed, fmt.Sprintf("%s：%s", label, reason))
			case label != "":
				failed = append(failed, label)
			case reason != "":
				failed = append(failed, reason)
			default:
				failed = append(failed, "操作失败")
			}
		}
		if len(failed) == 0 {
			return "成功"
		}
		if len(failed) == 1 {
			return "失败：" + failed[0]
		}
		return "失败：\n" + strings.Join(failed, "\n")
	}

	// Fallback for plain-text line outputs: keep only lines indicating failure.
	var failedLines []string
	for _, line := range strings.Split(trimmed, "\n") {
		l := strings.TrimSpace(line)
		if l == "" {
			continue
		}
		lower := strings.ToLower(l)
		if strings.Contains(l, "失败") || strings.Contains(l, "错误") || strings.Contains(lower, "error") || strings.Contains(lower, "fail") {
			failedLines = append(failedLines, l)
		}
	}
	if len(failedLines) > 0 {
		return strings.Join(failedLines, "\n")
	}
	return "成功"
}

// LatestStatePatchPruneAnchorOnBranch returns the ID of the latest message on branch
// marked with StatePatchPruneAnchor == true, or nil if none exists.
func LatestStatePatchPruneAnchorOnBranch(branch []model.Message) *uint64 {
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].StatePatchPruneAnchor {
			id := branch[i].ID
			return &id
		}
	}
	return nil
}

// PruneAnchorIndex returns the index of anchorID in branch, or -1 if anchorID == 0 or not present.
func PruneAnchorIndex(branch []model.Message, anchorID uint64) int {
	if anchorID == 0 {
		return -1
	}
	for i, m := range branch {
		if m.ID == anchorID {
			return i
		}
	}
	return -1
}

// FilterToolStepForReplay prepares a persisted ToolStep for LLM replay and token estimation.
// When pruneStatePatch is true, state_patch calls and their matching results are removed in pairs;
// other tool calls/results in a mixed step remain intact. Returns nil when nothing remains.
// When pruneStatePatch is false, state_patch results are compacted via CompactStatePatchResult.
func FilterToolStepForReplay(step llm.ToolStep, pruneStatePatch bool) *llm.ToolStep {
	if !pruneStatePatch {
		var calls []llm.ToolCall
		if len(step.Calls) > 0 {
			calls = make([]llm.ToolCall, len(step.Calls))
			copy(calls, step.Calls)
		}
		var results []llm.ToolResult
		if len(step.Results) > 0 {
			results = make([]llm.ToolResult, len(step.Results))
			for i, r := range step.Results {
				if r.Name == "state_patch" {
					r.Output = CompactStatePatchResult(r.Output, r.IsError)
				}
				results[i] = r
			}
		}
		if len(calls) == 0 && len(results) == 0 {
			return nil
		}
		return &llm.ToolStep{Calls: calls, Results: results}
	}

	droppedCallIDs := make(map[string]bool)
	var calls []llm.ToolCall
	for _, c := range step.Calls {
		if c.Name == "state_patch" {
			if c.ID != "" {
				droppedCallIDs[c.ID] = true
			}
			continue
		}
		calls = append(calls, c)
	}
	var results []llm.ToolResult
	for _, r := range step.Results {
		if r.Name == "state_patch" || (r.CallID != "" && droppedCallIDs[r.CallID]) {
			continue
		}
		results = append(results, r)
	}
	if len(calls) == 0 && len(results) == 0 {
		return nil
	}
	return &llm.ToolStep{Calls: calls, Results: results}
}

// NextStatePatchPruneAnchor returns the ID of the message immediately before the most recent
// keepTurns complete turns on branch. Returns (0, false) if the branch does not have enough
// turns or has no message strictly before them.
func NextStatePatchPruneAnchor(branch []model.Message, keepTurns int) (uint64, bool) {
	if keepTurns < 1 || len(branch) == 0 {
		return 0, false
	}
	var turnStarts []int
	curUserIdx := -1
	for i, m := range branch {
		if m.IsHidden {
			continue
		}
		switch m.Role {
		case "user":
			if curUserIdx < 0 {
				curUserIdx = i
			}
		case "assistant":
			if curUserIdx >= 0 {
				turnStarts = append(turnStarts, curUserIdx)
				curUserIdx = -1
			}
		}
	}
	if len(turnStarts) <= keepTurns {
		return 0, false
	}
	cutoffIdx := turnStarts[len(turnStarts)-keepTurns] - 1
	if cutoffIdx < 0 {
		return 0, false
	}
	return branch[cutoffIdx].ID, true
}

// HasUnprunedStatePatch reports whether advancing the prune anchor from curAnchorID to
// candidateAnchorID would prune at least one state_patch call/result in branch[rawStartIdx:].
func HasUnprunedStatePatch(branch []model.Message, rawStartIdx int, curAnchorID, candidateAnchorID uint64) bool {
	candIdx := PruneAnchorIndex(branch, candidateAnchorID)
	if candIdx < 0 {
		return false
	}
	curIdx := PruneAnchorIndex(branch, curAnchorID)
	if candIdx <= curIdx {
		return false
	}
	start := rawStartIdx
	if curIdx+1 > start {
		start = curIdx + 1
	}
	if start < 0 {
		start = 0
	}
	for i := start; i <= candIdx && i < len(branch); i++ {
		if branch[i].IsHidden || branch[i].ToolEvents == "" {
			continue
		}
		if toolEventsHasStatePatch(string(branch[i].ToolEvents)) {
			return true
		}
	}
	return false
}

func toolEventsHasStatePatch(raw string) bool {
	if !strings.Contains(raw, "state_patch") {
		return false
	}
	var te llm.ToolEvents
	if err := json.Unmarshal([]byte(raw), &te); err != nil {
		return false
	}
	for _, step := range te.Steps {
		for _, c := range step.Calls {
			if c.Name == "state_patch" {
				return true
			}
		}
		for _, r := range step.Results {
			if r.Name == "state_patch" {
				return true
			}
		}
	}
	return false
}
