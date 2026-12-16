package store

import (
	"context"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/model"
)

// CreatePersona persists a new persona. When IsDefault is true, other personas are unmarked atomically.
func (s *Store) CreatePersona(ctx context.Context, p *model.Persona) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if p.IsDefault {
			if err := tx.Model(&model.Persona{}).Where("is_default = ?", true).Update("is_default", false).Error; err != nil {
				return err
			}
		}
		return tx.Create(p).Error
	})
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

// UpdatePersona saves changes to an existing persona. When IsDefault is true, other personas are unmarked atomically.
func (s *Store) UpdatePersona(ctx context.Context, p *model.Persona) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if p.IsDefault {
			if err := tx.Model(&model.Persona{}).Where("id <> ? AND is_default = ?", p.ID, true).Update("is_default", false).Error; err != nil {
				return err
			}
		}
		return tx.Save(p).Error
	})
}

// DeletePersona deletes a persona by ID.
func (s *Store) DeletePersona(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Delete(&model.Persona{}, id).Error
}

// UpdatePersonaAvatar updates AvatarPath on a persona.
func (s *Store) UpdatePersonaAvatar(ctx context.Context, id uint64, avatarPath string) error {
	return s.db.WithContext(ctx).
		Model(&model.Persona{}).
		Where("id = ?", id).
		Update("avatar_path", avatarPath).Error
}

// DefaultPersona returns the persona marked IsDefault, or gorm.ErrRecordNotFound if none.
func (s *Store) DefaultPersona(ctx context.Context) (*model.Persona, error) {
	var p model.Persona
	if err := s.db.WithContext(ctx).Where("is_default = ?", true).Order("id asc").First(&p).Error; err != nil {
		return nil, err
	}
	return &p, nil
}
