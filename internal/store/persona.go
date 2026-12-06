package store

import (
	"context"

	"github.com/ailelix/AgenTavern/internal/model"
)

// CreatePersona persists a new persona.
func (s *Store) CreatePersona(ctx context.Context, p *model.Persona) error {
	return s.db.WithContext(ctx).Create(p).Error
}

// GetPersona loads a persona by ID.
func (s *Store) GetPersona(ctx context.Context, id uint64) (*model.Persona, error) {
	var p model.Persona
	if err := s.db.WithContext(ctx).First(&p, id).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

// ListPersonas returns all personas ordered by ID.
func (s *Store) ListPersonas(ctx context.Context) ([]model.Persona, error) {
	var ps []model.Persona
	if err := s.db.WithContext(ctx).Order("id asc").Find(&ps).Error; err != nil {
		return nil, err
	}
	return ps, nil
}

// UpdatePersona saves changes to an existing persona.
func (s *Store) UpdatePersona(ctx context.Context, p *model.Persona) error {
	return s.db.WithContext(ctx).Save(p).Error
}

// DeletePersona deletes a persona by ID.
func (s *Store) DeletePersona(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Delete(&model.Persona{}, id).Error
}

// DefaultPersona returns the persona marked IsDefault, or gorm.ErrRecordNotFound if none.
func (s *Store) DefaultPersona(ctx context.Context) (*model.Persona, error) {
	var p model.Persona
	if err := s.db.WithContext(ctx).Where("is_default = ?", true).Order("id asc").First(&p).Error; err != nil {
		return nil, err
	}
	return &p, nil
}
