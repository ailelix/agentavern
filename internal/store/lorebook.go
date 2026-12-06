package store

import (
	"context"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ailelix/AgenTavern/internal/model"
)

// CreateLorebook inserts a lorebook and its entries in one transaction.
func (s *Store) CreateLorebook(ctx context.Context, lb *model.Lorebook, entries []model.LoreEntry) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(lb).Error; err != nil {
			return err
		}
		if len(entries) > 0 {
			for i := range entries {
				entries[i].LorebookID = lb.ID
			}
			if err := tx.Create(&entries).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// GetLorebook loads a lorebook by ID.
func (s *Store) GetLorebook(ctx context.Context, id uint64) (*model.Lorebook, error) {
	var lb model.Lorebook
	if err := s.db.WithContext(ctx).First(&lb, id).Error; err != nil {
		return nil, err
	}
	return &lb, nil
}

// ListLoreEntries returns entries for a lorebook ordered by insertion order then ID.
func (s *Store) ListLoreEntries(ctx context.Context, lorebookID uint64) ([]model.LoreEntry, error) {
	var entries []model.LoreEntry
	if err := s.db.WithContext(ctx).
		Where("lorebook_id = ?", lorebookID).
		Clauses(clause.OrderBy{Columns: []clause.OrderByColumn{
			{Column: clause.Column{Name: "order"}},
			{Column: clause.Column{Name: "id"}},
		}}).
		Find(&entries).Error; err != nil {
		return nil, err
	}
	return entries, nil
}

// DeleteLorebook removes a lorebook and all of its entries.
func (s *Store) DeleteLorebook(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("lorebook_id = ?", id).Delete(&model.LoreEntry{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Lorebook{}, id).Error
	})
}
