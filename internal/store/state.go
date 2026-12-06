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
