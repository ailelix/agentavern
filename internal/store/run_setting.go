package store

import (
	"context"

	"gorm.io/gorm/clause"

	"github.com/ailelix/AgenTavern/internal/model"
)

const (
	SettingMainConnection        = "main_connection_id"
	SettingBackgroundConnection  = "background_connection_id"
	SettingActivePreset          = "active_preset_id"
	SettingAgentMaxSteps         = "agent_max_steps"
	SettingReviewEnabled         = "review_enabled"
	SettingStateExtractorEnabled = "state_extractor_enabled"
	SettingRawWindowTokens       = "raw_window_tokens"
	SettingCompactionChunkTokens = "compaction_chunk_tokens"
	SettingMemoryUpdateMode      = "memory_update_mode"
	SettingMaxContextTokens      = "max_context_tokens"
	SettingRenderDepth           = "render_depth"
)

// CreateAgentRun creates a new AgentRun record.
func (s *Store) CreateAgentRun(ctx context.Context, run *model.AgentRun) error {
	return s.db.WithContext(ctx).Create(run).Error
}

// FinishAgentRun updates the status, error, steps, and token usage of an AgentRun.
func (s *Store) FinishAgentRun(ctx context.Context, id uint64, status string, errMsg string, steps model.LongText, usage model.TokenUsage) error {
	return s.db.WithContext(ctx).
		Model(&model.AgentRun{}).
		Where("id = ?", id).
		Select("status", "error", "steps", "usage").
		Updates(&model.AgentRun{
			Status: status,
			Error:  errMsg,
			Steps:  steps,
			Usage:  usage,
		}).Error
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
