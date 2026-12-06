package store

import (
	"context"
	"encoding/json"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ailelix/AgenTavern/internal/model"
)

// SaveStateTemplate upserts the StateTemplate for a character.
func (s *Store) SaveStateTemplate(ctx context.Context, tpl *model.StateTemplate) error {
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "character_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"schema", "initial", "greeting_overrides", "updated_at"}),
	}).Create(tpl).Error
}

// GetStateTemplate loads the StateTemplate for characterID.
func (s *Store) GetStateTemplate(ctx context.Context, characterID uint64) (*model.StateTemplate, error) {
	var tpl model.StateTemplate
	if err := s.db.WithContext(ctx).Where("character_id = ?", characterID).First(&tpl).Error; err != nil {
		return nil, err
	}
	return &tpl, nil
}

// SaveStateSchema upserts the StateSchema for a chat.
func (s *Store) SaveStateSchema(ctx context.Context, ss *model.StateSchema) error {
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "chat_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"schema", "updated_at"}),
	}).Create(ss).Error
}

// GetStateSchema loads the StateSchema for chatID.
func (s *Store) GetStateSchema(ctx context.Context, chatID uint64) (*model.StateSchema, error) {
	var ss model.StateSchema
	if err := s.db.WithContext(ctx).Where("chat_id = ?", chatID).First(&ss).Error; err != nil {
		return nil, err
	}
	return &ss, nil
}

// SaveSnapshot creates a StateSnapshot record.
func (s *Store) SaveSnapshot(ctx context.Context, snap *model.StateSnapshot) error {
	return s.db.WithContext(ctx).Create(snap).Error
}

// GetSnapshot loads the StateSnapshot associated with messageID.
func (s *Store) GetSnapshot(ctx context.Context, messageID uint64) (*model.StateSnapshot, error) {
	var snap model.StateSnapshot
	if err := s.db.WithContext(ctx).Where("message_id = ?", messageID).First(&snap).Error; err != nil {
		return nil, err
	}
	return &snap, nil
}

// GetSnapshotByID loads a StateSnapshot by its primary key ID.
func (s *Store) GetSnapshotByID(ctx context.Context, id uint64) (*model.StateSnapshot, error) {
	var snap model.StateSnapshot
	if err := s.db.WithContext(ctx).First(&snap, id).Error; err != nil {
		return nil, err
	}
	return &snap, nil
}

// UpdateSnapshot overwrites the Data payload of an existing StateSnapshot.
func (s *Store) UpdateSnapshot(ctx context.Context, id uint64, data model.LongText) error {
	return s.db.WithContext(ctx).
		Model(&model.StateSnapshot{}).
		Where("id = ?", id).
		Update("data", data).Error
}

// CountSnapshotRefs counts how many messages in chatID point to snapshotID.
func (s *Store) CountSnapshotRefs(ctx context.Context, chatID, snapshotID uint64) (int64, error) {
	var cnt int64
	err := s.db.WithContext(ctx).
		Model(&model.Message{}).
		Where("chat_id = ? AND state_snapshot_id = ?", chatID, snapshotID).
		Count(&cnt).Error
	return cnt, err
}

// GetVariables returns the variable bag JSON for (scope, ownerID), or "{}" when absent.
func (s *Store) GetVariables(ctx context.Context, scope string, ownerID uint64) (json.RawMessage, error) {
	var bag model.VariableBag
	err := s.db.WithContext(ctx).
		Where("scope = ? AND owner_id = ?", scope, ownerID).
		First(&bag).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return json.RawMessage("{}"), nil
	}
	if err != nil {
		return nil, err
	}
	if bag.Data == "" {
		return json.RawMessage("{}"), nil
	}
	return json.RawMessage(bag.Data), nil
}

// PutVariables upserts the variable bag JSON for (scope, ownerID).
func (s *Store) PutVariables(ctx context.Context, scope string, ownerID uint64, data json.RawMessage) error {
	bag := model.VariableBag{
		Scope:   scope,
		OwnerID: ownerID,
		Data:    model.LongText(data),
	}
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "scope"}, {Name: "owner_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"data", "updated_at"}),
	}).Create(&bag).Error
}
