package store

import (
	"context"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ailelix/AgenTavern/internal/model"
)

// CreatePreset inserts a preset, its entries, and its scoped regex scripts in one transaction.
func (s *Store) CreatePreset(ctx context.Context, p *model.Preset, entries []model.PresetEntry, regex []model.RegexScript) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(p).Error; err != nil {
			return err
		}
		if len(entries) > 0 {
			for i := range entries {
				entries[i].PresetID = p.ID
			}
			if err := tx.Create(&entries).Error; err != nil {
				return err
			}
		}
		if len(regex) > 0 {
			for i := range regex {
				regex[i].Scope = "preset"
				regex[i].OwnerID = p.ID
			}
			if err := tx.Create(&regex).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// GetPreset loads a preset by ID.
func (s *Store) GetPreset(ctx context.Context, id uint64) (*model.Preset, error) {
	var p model.Preset
	if err := s.db.WithContext(ctx).First(&p, id).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

// ListPresetEntries returns entries for a preset ordered by prompt order then ID.
func (s *Store) ListPresetEntries(ctx context.Context, presetID uint64) ([]model.PresetEntry, error) {
	var entries []model.PresetEntry
	if err := s.db.WithContext(ctx).
		Where("preset_id = ?", presetID).
		Clauses(clause.OrderBy{Columns: []clause.OrderByColumn{
			{Column: clause.Column{Name: "order"}},
			{Column: clause.Column{Name: "id"}},
		}}).
		Find(&entries).Error; err != nil {
		return nil, err
	}
	return entries, nil
}

// DeletePreset removes a preset, its entries, and its scoped regex scripts.
func (s *Store) DeletePreset(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("preset_id = ?", id).Delete(&model.PresetEntry{}).Error; err != nil {
			return err
		}
		if err := tx.Where("scope = ? AND owner_id = ?", "preset", id).Delete(&model.RegexScript{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Preset{}, id).Error
	})
}
