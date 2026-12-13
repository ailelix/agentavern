package store

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ailelix/AgenTavern/internal/model"
)

// ProviderModelPatch sets per-model overrides. A nil field leaves the override unchanged;
// Clear names overrides to reset to the catalog value ("context", "output", "cost_input",
// "cost_output", "cost_cache_read", "cost_cache_write").
type ProviderModelPatch struct {
	Context        *int
	Output         *int
	CostInput      *float64
	CostOutput     *float64
	CostCacheRead  *float64
	CostCacheWrite *float64
	Clear          []string
}

// ListProviderModels returns the cached model list of a provider, ordered by model ID.
func (s *Store) ListProviderModels(ctx context.Context, providerID uint64) ([]model.ProviderModel, error) {
	var rows []model.ProviderModel
	err := s.db.WithContext(ctx).Where("provider_id = ?", providerID).Order("model_id asc").Find(&rows).Error
	return rows, err
}

// GetProviderModel returns the cached row for (providerID, modelID), or nil when it is not cached.
func (s *Store) GetProviderModel(ctx context.Context, providerID uint64, modelID string) (*model.ProviderModel, error) {
	var pm model.ProviderModel
	err := s.db.WithContext(ctx).Where("provider_id = ? AND model_id = ?", providerID, modelID).First(&pm).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &pm, nil
}

// SyncProviderModels makes the cached list equal to ids: new IDs are added, missing ones
// removed (with their overrides), existing rows keep their overrides.
func (s *Store) SyncProviderModels(ctx context.Context, providerID uint64, ids []string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Where("provider_id = ?", providerID)
		if len(ids) > 0 {
			q = q.Where("model_id NOT IN ?", ids)
		}
		if err := q.Delete(&model.ProviderModel{}).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		rows := make([]model.ProviderModel, len(ids))
		for i, id := range ids {
			rows[i] = model.ProviderModel{ProviderID: providerID, ModelID: id}
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(rows, 200).Error
	})
}

// PatchProviderModel updates the overrides of a model, creating the row if the model was
// never cached (e.g. typed by hand in a profile).
func (s *Store) PatchProviderModel(ctx context.Context, providerID uint64, modelID string, p ProviderModelPatch) (*model.ProviderModel, error) {
	var out model.ProviderModel
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Where("provider_id = ? AND model_id = ?", providerID, modelID).First(&out).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			out = model.ProviderModel{ProviderID: providerID, ModelID: modelID}
		} else if err != nil {
			return err
		}
		if p.Context != nil {
			out.Context = p.Context
		}
		if p.Output != nil {
			out.Output = p.Output
		}
		if p.CostInput != nil {
			out.CostInput = p.CostInput
		}
		if p.CostOutput != nil {
			out.CostOutput = p.CostOutput
		}
		if p.CostCacheRead != nil {
			out.CostCacheRead = p.CostCacheRead
		}
		if p.CostCacheWrite != nil {
			out.CostCacheWrite = p.CostCacheWrite
		}
		for _, f := range p.Clear {
			switch f {
			case "context":
				out.Context = nil
			case "output":
				out.Output = nil
			case "cost_input":
				out.CostInput = nil
			case "cost_output":
				out.CostOutput = nil
			case "cost_cache_read":
				out.CostCacheRead = nil
			case "cost_cache_write":
				out.CostCacheWrite = nil
			}
		}
		return tx.Save(&out).Error
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}
