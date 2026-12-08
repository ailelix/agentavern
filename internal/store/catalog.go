package store

import (
	"context"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/model"
)

// SettingCatalogUpdatedAt records the RFC3339 timestamp of the last successful catalog refresh.
const SettingCatalogUpdatedAt = "catalog_updated_at"

// ReplaceCatalog atomically replaces all catalog model entries in a single transaction.
func (s *Store) ReplaceCatalog(ctx context.Context, models []model.CatalogModel) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.CatalogModel{}).Error; err != nil {
			return err
		}
		if len(models) == 0 {
			return nil
		}
		rows := make([]model.CatalogModel, len(models))
		copy(rows, models)
		for i := range rows {
			rows[i].ID = 0
		}
		return tx.CreateInBatches(rows, 50).Error
	})
}

// ListCatalog returns all stored catalog models ordered by provider and model ID.
func (s *Store) ListCatalog(ctx context.Context) ([]model.CatalogModel, error) {
	var out []model.CatalogModel
	err := s.db.WithContext(ctx).
		Order("provider_id asc, model_id asc").
		Find(&out).Error
	return out, err
}
