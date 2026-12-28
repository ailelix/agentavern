package store

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ailelix/AgenTavern/internal/model"
)

const (
	SettingDefaultProfile       = "default_profile_id"
	SettingBackgroundProviderID = "background_provider_id"
	SettingBackgroundModel      = "background_model"
	SettingAppearance        = "appearance"
	SettingMemoryUpdateMode  = "memory_update_mode"
	// SettingMemoryCompactRatio / SettingMemoryKeepRatio hold whole percents of the context window.
	SettingMemoryCompactRatio = "memory_compact_ratio"
	SettingMemoryKeepRatio    = "memory_keep_ratio"
	SettingRenderDepth        = "render_depth"
	SettingUserProfileEnabled = "user_profile_enabled"
	SettingUserProfileBatch   = "user_profile_batch"
	SettingWebSearchEnabled   = "web_search_enabled"
	SettingWikiSites          = "wiki_sites"
	SettingWebContact         = "web_contact"
)

// CreateAgentRun creates a new AgentRun record.
func (s *Store) CreateAgentRun(ctx context.Context, run *model.AgentRun) error {
	return s.db.WithContext(ctx).Create(run).Error
}

// AgentRunMetrics holds timing, token, and cost metrics recorded for an AgentRun.
type AgentRunMetrics struct {
	TTFTMs            *int64
	FirstTokenMs      *int64
	TPS               *float64
	DurationMs        int64
	CostUSD           *float64
	CostSource        string
	FirstPromptTokens       int64
	MemoryVersionID         *uint64
	StatePatchPruneAnchorID *uint64
	ContextBreakdown        model.LongText
}

// FinishAgentRun updates the status, error, steps, and token usage of an AgentRun.
func (s *Store) FinishAgentRun(ctx context.Context, id uint64, status string, errMsg string, steps model.LongText, usage model.TokenUsage) error {
	return s.FinishAgentRunWithMetrics(ctx, id, status, errMsg, steps, usage, AgentRunMetrics{})
}

// FinishAgentRunWithMetrics updates an AgentRun's final state and execution metrics.
func (s *Store) FinishAgentRunWithMetrics(ctx context.Context, id uint64, status string, errMsg string, steps model.LongText, usage model.TokenUsage, m AgentRunMetrics) error {
	return s.db.WithContext(ctx).
		Model(&model.AgentRun{}).
		Where("id = ?", id).
		Select(
			"status", "error", "steps", "usage",
			"ttft_ms", "first_token_ms", "tps", "duration_ms",
			"cost_usd", "cost_source", "first_prompt_tokens", "memory_version_id",
			"state_patch_prune_anchor_id", "context_breakdown",
		).
		Updates(&model.AgentRun{
			Status:            status,
			Error:             errMsg,
			Steps:             steps,
			Usage:             usage,
			TTFTMs:            m.TTFTMs,
			FirstTokenMs:      m.FirstTokenMs,
			TPS:               m.TPS,
			DurationMs:        m.DurationMs,
			CostUSD:           m.CostUSD,
			CostSource:        m.CostSource,
			FirstPromptTokens:       m.FirstPromptTokens,
			MemoryVersionID:         m.MemoryVersionID,
			StatePatchPruneAnchorID: m.StatePatchPruneAnchorID,
			ContextBreakdown:        m.ContextBreakdown,
		}).Error
}

// ListRunsForChat returns all completed (status='done') AgentRun records for chatID.
func (s *Store) ListRunsForChat(ctx context.Context, chatID uint64) ([]model.AgentRun, error) {
	var runs []model.AgentRun
	err := s.db.WithContext(ctx).
		Where("chat_id = ? AND status = ?", chatID, "done").
		Order("id asc").
		Find(&runs).Error
	return runs, err
}

// RevisionRunsByMessages batch-loads completed polish and fix AgentRun records for msgIDs,
// ordered by id ascending and keyed by message_id.
func (s *Store) RevisionRunsByMessages(ctx context.Context, chatID uint64, msgIDs []uint64) (map[uint64][]model.AgentRun, error) {
	out := make(map[uint64][]model.AgentRun)
	if len(msgIDs) == 0 {
		return out, nil
	}
	var runs []model.AgentRun
	err := s.db.WithContext(ctx).
		Where("chat_id = ? AND message_id IN ? AND kind IN ? AND status = ?",
			chatID, msgIDs, []string{"polish", "fix"}, "done").
		Order("id asc").
		Find(&runs).Error
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		if r.MessageID == nil {
			continue
		}
		out[*r.MessageID] = append(out[*r.MessageID], r)
	}
	return out, nil
}

// LatestAgentRunByKind returns the most recent AgentRun with the given kind, or nil if none exists.
func (s *Store) LatestAgentRunByKind(ctx context.Context, kind string) (*model.AgentRun, error) {
	var run model.AgentRun
	err := s.db.WithContext(ctx).
		Where("kind = ?", kind).
		Order("id desc").
		First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &run, nil
}

// TurnRunForMessage returns the kind=turn AgentRun that produced an assistant message, or nil if none exists.
func (s *Store) TurnRunForMessage(ctx context.Context, msg *model.Message) (*model.AgentRun, error) {
	if msg == nil || msg.Role != "assistant" || msg.ParentID == nil {
		return nil, nil
	}
	var run model.AgentRun
	err := s.db.WithContext(ctx).
		Where("chat_id = ? AND message_id = ? AND kind = ? AND created_at <= ?",
			msg.ChatID, *msg.ParentID, "turn", msg.CreatedAt).
		Order("id desc").
		First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &run, nil
}

// LatestTurnRunOnBranch returns the most recent completed turn AgentRun with FirstPromptTokens > 0
// belonging to an assistant message on branch, along with the branch index of its parent user message.
// Returns (nil, -1, nil) if none exists.
func (s *Store) LatestTurnRunOnBranch(ctx context.Context, chatID uint64, branch []model.Message) (*model.AgentRun, int, error) {
	if len(branch) == 0 {
		return nil, -1, nil
	}
	var runs []model.AgentRun
	if err := s.db.WithContext(ctx).
		Where("chat_id = ? AND kind = ? AND status = ? AND first_prompt_tokens > 0 AND message_id IS NOT NULL",
			chatID, "turn", "done").
		Order("id desc").
		Find(&runs).Error; err != nil {
		return nil, -1, err
	}
	if len(runs) == 0 {
		return nil, -1, nil
	}
	byParent := make(map[uint64][]model.AgentRun, len(runs))
	for _, r := range runs {
		if r.MessageID != nil {
			byParent[*r.MessageID] = append(byParent[*r.MessageID], r)
		}
	}
	for i := len(branch) - 1; i >= 1; i-- {
		asst := branch[i]
		if asst.Role != "assistant" || asst.ParentID == nil {
			continue
		}
		if branch[i-1].ID != *asst.ParentID {
			continue
		}
		for idx := range byParent[*asst.ParentID] {
			r := byParent[*asst.ParentID][idx]
			if !r.CreatedAt.After(asst.CreatedAt) {
				return &r, i - 1, nil
			}
		}
	}
	return nil, -1, nil
}

// RecentTurnRunsForModel returns up to limit recent completed turn runs with FirstPromptTokens > 0
// for the given model, preferring runs from chatID when available and falling back to all chats
// so per-model calibration works immediately after switching a chat to a known model.
func (s *Store) RecentTurnRunsForModel(ctx context.Context, chatID uint64, modelID string, limit int) ([]model.AgentRun, error) {
	if modelID == "" || limit <= 0 {
		return nil, nil
	}
	if chatID > 0 {
		var local []model.AgentRun
		if err := s.db.WithContext(ctx).
			Where("chat_id = ? AND kind = ? AND status = ? AND model = ? AND first_prompt_tokens > 0 AND context_breakdown LIKE ?",
				chatID, "turn", "done", modelID, "%estimated_prompt_tokens%").
			Order("id desc").
			Limit(limit).
			Find(&local).Error; err != nil {
			return nil, err
		}
		if len(local) > 0 {
			return local, nil
		}
	}
	var global []model.AgentRun
	err := s.db.WithContext(ctx).
		Where("kind = ? AND status = ? AND model = ? AND first_prompt_tokens > 0 AND context_breakdown LIKE ?",
			"turn", "done", modelID, "%estimated_prompt_tokens%").
		Order("id desc").
		Limit(limit).
		Find(&global).Error
	return global, err
}

// GetSetting reads a setting value by key.
func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var st model.Setting
	if err := s.db.WithContext(ctx).Where("key = ?", key).First(&st).Error; err != nil {
		return "", err
	}
	return st.Value, nil
}

// PutSetting upserts a setting key/value pair.
func (s *Store) PutSetting(ctx context.Context, key, value string) error {
	st := model.Setting{Key: key, Value: value}
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"}),
	}).Create(&st).Error
}

// ListSettings reads all settings matching keys into a map.
func (s *Store) ListSettings(ctx context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	var rows []model.Setting
	if err := s.db.WithContext(ctx).Where("key IN ?", keys).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.Key] = r.Value
	}
	return out, nil
}

// ListRunsForMessage returns AgentRuns associated with msg.
// For assistant messages, it also includes the matching turn AgentRun recorded on ParentID.
func (s *Store) ListRunsForMessage(ctx context.Context, msg *model.Message) ([]model.AgentRun, error) {
	var direct []model.AgentRun
	if err := s.db.WithContext(ctx).
		Where("chat_id = ? AND message_id = ?", msg.ChatID, msg.ID).
		Order("id asc").
		Find(&direct).Error; err != nil {
		return nil, err
	}
	if msg.Role == "assistant" && msg.ParentID != nil {
		var turnRuns []model.AgentRun
		if err := s.db.WithContext(ctx).
			Where("chat_id = ? AND message_id = ? AND kind = ? AND created_at <= ?",
				msg.ChatID, *msg.ParentID, "turn", msg.CreatedAt).
			Order("id desc").
			Limit(1).
			Find(&turnRuns).Error; err != nil {
			return nil, err
		}
		if len(turnRuns) > 0 {
			direct = append(turnRuns, direct...)
		}
	}
	return direct, nil
}
