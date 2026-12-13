package store

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/model"
)

// ErrKeyRequiredForURLChange enforces ADR 0001: changing BaseURL requires re-supplying APIKey.
var ErrKeyRequiredForURLChange = errors.New("api key is required when changing base url")

// ErrProviderInUse indicates a provider cannot be deleted while referenced by model profiles.
var ErrProviderInUse = errors.New("provider is referenced by one or more model profiles")

// ProviderView is the public provider representation that never exposes APIKey.
type ProviderView struct {
	ID        uint64    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	BaseURL   string    `json:"base_url"`
	Source    string    `json:"source"`
	HasKey    bool      `json:"has_key"`
}

func toProviderView(p model.Provider) ProviderView {
	return ProviderView{
		ID:        p.ID,
		CreatedAt: p.CreatedAt,
		UpdatedAt: p.UpdatedAt,
		Name:      p.Name,
		Type:      p.Type,
		BaseURL:   p.BaseURL,
		Source:    p.Source,
		HasKey:    p.APIKey != "",
	}
}

// ProviderPatch specifies partial updates to a Provider.
type ProviderPatch struct {
	Name    *string
	Type    *string
	BaseURL *string
	APIKey  *string
	Source  *string
}

// CreateProvider persists a new LLM provider.
func (s *Store) CreateProvider(ctx context.Context, p *model.Provider) error {
	return s.db.WithContext(ctx).Create(p).Error
}

// GetProvider returns a public ProviderView without the APIKey.
func (s *Store) GetProvider(ctx context.Context, id uint64) (*ProviderView, error) {
	var p model.Provider
	if err := s.db.WithContext(ctx).First(&p, id).Error; err != nil {
		return nil, err
	}
	v := toProviderView(p)
	return &v, nil
}

// ProviderWithKey returns the Provider including its APIKey.
// 只供后端 LLM 层使用，任何返回给前端的数据都不能经过它。
func (s *Store) ProviderWithKey(ctx context.Context, id uint64) (*model.Provider, error) {
	var p model.Provider
	if err := s.db.WithContext(ctx).First(&p, id).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

// ListProviders returns all providers as ProviderView entries without API keys.
func (s *Store) ListProviders(ctx context.Context) ([]ProviderView, error) {
	var rows []model.Provider
	if err := s.db.WithContext(ctx).Order("id asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	views := make([]ProviderView, len(rows))
	for i, p := range rows {
		views[i] = toProviderView(p)
	}
	return views, nil
}

// ListProviderKeys returns all non-empty provider API keys for server-side error redaction only.
func (s *Store) ListProviderKeys(ctx context.Context) ([]string, error) {
	var keys []string
	err := s.db.WithContext(ctx).
		Model(&model.Provider{}).
		Where("api_key <> ''").
		Pluck("api_key", &keys).Error
	return keys, err
}

// UpdateProvider updates a provider, rejecting BaseURL changes that omit a new APIKey.
func (s *Store) UpdateProvider(ctx context.Context, id uint64, patch ProviderPatch) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p model.Provider
		if err := tx.First(&p, id).Error; err != nil {
			return err
		}

		if patch.BaseURL != nil && *patch.BaseURL != p.BaseURL {
			if patch.APIKey == nil || *patch.APIKey == "" {
				return ErrKeyRequiredForURLChange
			}
		}

		if patch.Name != nil {
			p.Name = *patch.Name
		}
		if patch.Type != nil {
			p.Type = *patch.Type
		}
		if patch.BaseURL != nil {
			p.BaseURL = *patch.BaseURL
		}
		if patch.APIKey != nil {
			p.APIKey = *patch.APIKey
		}
		if patch.Source != nil {
			p.Source = *patch.Source
		}
		return tx.Save(&p).Error
	})
}

// DeleteProvider removes a provider if no ModelProfile references it.
func (s *Store) DeleteProvider(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&model.ModelProfile{}).Where("provider_id = ?", id).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrProviderInUse
		}
		if err := tx.Where("provider_id = ?", id).Delete(&model.ProviderModel{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Provider{}, id).Error
	})
}
