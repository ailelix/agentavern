package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ailelix/AgenTavern/internal/model"
)

// ErrInvalidUserProfileMode is returned when a chat's UserProfileMode is not "", "on", or "off".
var ErrInvalidUserProfileMode = errors.New("invalid user profile mode")

// GetUserProfile returns the global UserProfile row, or a zero-value UserProfile with empty Content if none exists.
func (s *Store) GetUserProfile(ctx context.Context) (*model.UserProfile, error) {
	var p model.UserProfile
	err := s.db.WithContext(ctx).Order("id asc").First(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &model.UserProfile{}, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// SaveUserProfileContent creates or updates the global UserProfile document content.
func (s *Store) SaveUserProfileContent(ctx context.Context, content string) error {
	p := model.UserProfile{
		ID:      1,
		Content: model.LongText(content),
	}
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"content", "updated_at"}),
	}).Create(&p).Error
}

// TouchUserProfileRun records the timestamp of the latest successful profile agent run.
func (s *Store) TouchUserProfileRun(ctx context.Context, at time.Time) error {
	t := at
	p := model.UserProfile{
		ID:        1,
		LastRunAt: &t,
	}
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"last_run_at", "updated_at"}),
	}).Create(&p).Error
}

// AddUserSignal inserts a new user signal record.
func (s *Store) AddUserSignal(ctx context.Context, sig *model.UserSignal) error {
	return s.db.WithContext(ctx).Create(sig).Error
}

// CountUnprocessedSignals returns the number of unprocessed signals.
func (s *Store) CountUnprocessedSignals(ctx context.Context) (int64, error) {
	var cnt int64
	err := s.db.WithContext(ctx).
		Model(&model.UserSignal{}).
		Where("processed = ?", false).
		Count(&cnt).Error
	return cnt, err
}

// ListUnprocessedSignals returns unprocessed signals in ascending ID order, up to limit (if > 0).
func (s *Store) ListUnprocessedSignals(ctx context.Context, limit int) ([]model.UserSignal, error) {
	var sigs []model.UserSignal
	q := s.db.WithContext(ctx).
		Where("processed = ?", false).
		Order("id asc")
	if limit > 0 {
		q = q.Limit(limit)
	}
	if err := q.Find(&sigs).Error; err != nil {
		return nil, err
	}
	return sigs, nil
}

// MarkSignalsProcessed marks the specified signal IDs as processed.
func (s *Store) MarkSignalsProcessed(ctx context.Context, ids []uint64) error {
	if len(ids) == 0 {
		return nil
	}
	return s.db.WithContext(ctx).
		Model(&model.UserSignal{}).
		Where("id IN ?", ids).
		Update("processed", true).Error
}

// ResetUserSignals marks all user signals as unprocessed so they will be re-queued.
func (s *Store) ResetUserSignals(ctx context.Context) error {
	return s.db.WithContext(ctx).
		Model(&model.UserSignal{}).
		Where("1 = 1").
		Update("processed", false).Error
}

// ClearUserProfile empties the global UserProfile content and resets all UserSignal rows to unprocessed.
func (s *Store) ClearUserProfile(ctx context.Context) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.UserProfile{}).Where("1 = 1").Update("content", "").Error; err != nil {
			return err
		}
		if err := tx.Model(&model.UserSignal{}).Where("1 = 1").Update("processed", false).Error; err != nil {
			return err
		}
		return nil
	})
}

// SetChatUserProfileSnapshot updates the cached USER.md snapshot for a chat.
func (s *Store) SetChatUserProfileSnapshot(ctx context.Context, chatID uint64, snap string) error {
	return s.db.WithContext(ctx).
		Model(&model.Chat{}).
		Where("id = ?", chatID).
		Update("user_profile_snapshot", model.LongText(snap)).Error
}

// ApplyUserProfileScope updates character-level and chat-level user profile enablement in one transaction.
// Every chat mode must be "", "on", or "off".
func (s *Store) ApplyUserProfileScope(ctx context.Context, cards map[uint64]bool, chats map[uint64]string) error {
	for id, mode := range chats {
		if mode != "" && mode != "on" && mode != "off" {
			return fmt.Errorf("%w: chat %d mode %q", ErrInvalidUserProfileMode, id, mode)
		}
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for id, enabled := range cards {
			if err := tx.Model(&model.Character{}).
				Where("id = ?", id).
				Update("user_profile_enabled", enabled).Error; err != nil {
				return err
			}
		}
		for id, mode := range chats {
			if err := tx.Model(&model.Chat{}).
				Where("id = ?", id).
				Update("user_profile_mode", mode).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
