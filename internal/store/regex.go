package store

import (
	"context"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ailelix/AgenTavern/internal/model"
)

// CreateRegexScripts persists a batch of regex scripts.
func (s *Store) CreateRegexScripts(ctx context.Context, scripts []model.RegexScript) error {
	if len(scripts) == 0 {
		return nil
	}
	return s.db.WithContext(ctx).Create(&scripts).Error
}

// ListRegexScripts returns regex scripts for the given scope and owner ordered by Order then ID.
func (s *Store) ListRegexScripts(ctx context.Context, scope string, ownerID uint64) ([]model.RegexScript, error) {
	var scripts []model.RegexScript
	if err := s.db.WithContext(ctx).
		Where("scope = ? AND owner_id = ?", scope, ownerID).
		Clauses(clause.OrderBy{Columns: []clause.OrderByColumn{
			{Column: clause.Column{Name: "order"}},
			{Column: clause.Column{Name: "id"}},
		}}).
		Find(&scripts).Error; err != nil {
		return nil, err
	}
	return scripts, nil
}

// FilterRegexScripts lists regex scripts optionally filtered by scope and ownerID.
func (s *Store) FilterRegexScripts(ctx context.Context, scope string, ownerID *uint64) ([]model.RegexScript, error) {
	q := s.db.WithContext(ctx).Model(&model.RegexScript{})
	if scope != "" {
		q = q.Where("scope = ?", scope)
	}
	if ownerID != nil {
		q = q.Where("owner_id = ?", *ownerID)
	}
	var scripts []model.RegexScript
	if err := q.Clauses(clause.OrderBy{Columns: []clause.OrderByColumn{
		{Column: clause.Column{Name: "scope"}},
		{Column: clause.Column{Name: "owner_id"}},
		{Column: clause.Column{Name: "order"}},
		{Column: clause.Column{Name: "id"}},
	}}).Find(&scripts).Error; err != nil {
		return nil, err
	}
	return scripts, nil
}

// GetRegexScript loads a regex script by ID.
func (s *Store) GetRegexScript(ctx context.Context, id uint64) (*model.RegexScript, error) {
	var script model.RegexScript
	if err := s.db.WithContext(ctx).First(&script, id).Error; err != nil {
		return nil, err
	}
	return &script, nil
}

// SetRegexDisabled updates the Disabled flag on a regex script.
func (s *Store) SetRegexDisabled(ctx context.Context, id uint64, disabled bool) error {
	return s.db.WithContext(ctx).
		Model(&model.RegexScript{}).
		Where("id = ?", id).
		Update("disabled", disabled).Error
}

// UpdateRegexScript persists editable fields of a regex script.
func (s *Store) UpdateRegexScript(ctx context.Context, script *model.RegexScript) error {
	return s.db.WithContext(ctx).Save(script).Error
}

// CreateRegexScript persists a single regex script.
func (s *Store) CreateRegexScript(ctx context.Context, script *model.RegexScript) error {
	return s.db.WithContext(ctx).Create(script).Error
}

// DeleteRegexScript deletes a regex script by ID.
func (s *Store) DeleteRegexScript(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Delete(&model.RegexScript{}, id).Error
}

// ReplaceRegexScripts replaces all regex scripts for (scope, ownerID) inside a single transaction.
func (s *Store) ReplaceRegexScripts(ctx context.Context, scope string, ownerID uint64, scripts []model.RegexScript) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("scope = ? AND owner_id = ?", scope, ownerID).Delete(&model.RegexScript{}).Error; err != nil {
			return err
		}
		if len(scripts) == 0 {
			return nil
		}
		toCreate := make([]model.RegexScript, len(scripts))
		copy(toCreate, scripts)
		for i := range toCreate {
			toCreate[i].ID = 0
			toCreate[i].Scope = scope
			toCreate[i].OwnerID = ownerID
		}
		return tx.Create(&toCreate).Error
	})
}
