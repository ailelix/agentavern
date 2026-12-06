package store

import (
	"context"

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
