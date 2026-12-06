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

// ConnectionView is the public connection representation that never exposes APIKey.
type ConnectionView struct {
	ID        uint64         `json:"id"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	Name      string         `json:"name"`
	Provider  string         `json:"provider"`
	BaseURL   string         `json:"base_url"`
	Model     string         `json:"model"`
	Params    map[string]any `json:"params,omitempty"`
	HasKey    bool           `json:"has_key"`
}

func toConnectionView(c model.Connection) ConnectionView {
	return ConnectionView{
		ID:        c.ID,
		CreatedAt: c.CreatedAt,
		UpdatedAt: c.UpdatedAt,
		Name:      c.Name,
		Provider:  c.Provider,
		BaseURL:   c.BaseURL,
		Model:     c.Model,
		Params:    c.Params,
		HasKey:    c.APIKey != "",
	}
}

// ConnectionPatch specifies partial updates to a Connection.
type ConnectionPatch struct {
	Name     *string
	Provider *string
	BaseURL  *string
	APIKey   *string
	Model    *string
	Params   *map[string]any
}

// CreateConnection persists a new LLM connection.
func (s *Store) CreateConnection(ctx context.Context, c *model.Connection) error {
	return s.db.WithContext(ctx).Create(c).Error
}

// GetConnection returns a public ConnectionView without the APIKey.
func (s *Store) GetConnection(ctx context.Context, id uint64) (*ConnectionView, error) {
	var c model.Connection
	if err := s.db.WithContext(ctx).First(&c, id).Error; err != nil {
		return nil, err
	}
	v := toConnectionView(c)
	return &v, nil
}

// ConnectionWithKey returns the Connection including its APIKey.
// 只供后端 LLM 层使用，任何返回给前端的数据都不能经过它。
func (s *Store) ConnectionWithKey(ctx context.Context, id uint64) (*model.Connection, error) {
	var c model.Connection
	if err := s.db.WithContext(ctx).First(&c, id).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

// ListConnections returns all connections as ConnectionView entries without API keys.
func (s *Store) ListConnections(ctx context.Context) ([]ConnectionView, error) {
	var conns []model.Connection
	if err := s.db.WithContext(ctx).Order("id asc").Find(&conns).Error; err != nil {
		return nil, err
	}
	views := make([]ConnectionView, len(conns))
	for i, c := range conns {
		views[i] = toConnectionView(c)
	}
	return views, nil
}

// UpdateConnection updates a connection, rejecting BaseURL changes that omit a new APIKey.
func (s *Store) UpdateConnection(ctx context.Context, id uint64, patch ConnectionPatch) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var c model.Connection
		if err := tx.First(&c, id).Error; err != nil {
			return err
		}

		if patch.BaseURL != nil && *patch.BaseURL != c.BaseURL {
			if patch.APIKey == nil || *patch.APIKey == "" {
				return ErrKeyRequiredForURLChange
			}
		}

		if patch.Name != nil {
			c.Name = *patch.Name
		}
		if patch.Provider != nil {
			c.Provider = *patch.Provider
		}
		if patch.BaseURL != nil {
			c.BaseURL = *patch.BaseURL
		}
		if patch.APIKey != nil {
			c.APIKey = *patch.APIKey
		}
		if patch.Model != nil {
			c.Model = *patch.Model
		}
		if patch.Params != nil {
			c.Params = *patch.Params
		}
		return tx.Save(&c).Error
	})
}

// DeleteConnection removes a connection by ID.
func (s *Store) DeleteConnection(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Delete(&model.Connection{}, id).Error
}
