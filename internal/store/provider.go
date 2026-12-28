package store

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/model"
)

// ErrKeyRequiredForURLChange enforces ADR 0001: changing BaseURL or security-sensitive source/config requires re-supplying credentials.
var ErrKeyRequiredForURLChange = errors.New("api key is required when changing base url")

// ErrProviderInUse indicates a provider cannot be deleted while referenced by model profiles.
var ErrProviderInUse = errors.New("provider is referenced by one or more model profiles")

// ProviderView is the public provider representation that never exposes secrets.
type ProviderView struct {
	ID           uint64               `json:"id"`
	CreatedAt    time.Time            `json:"created_at"`
	UpdatedAt    time.Time            `json:"updated_at"`
	Name         string               `json:"name"`
	Source       string               `json:"source"`
	BaseURL      string               `json:"base_url"`
	Config       model.ProviderConfig `json:"config"`
	HasSecrets   bool                 `json:"has_secrets"`
	SecretFields []string             `json:"secret_fields"`
}

func toProviderView(p model.Provider) ProviderView {
	return ProviderView{
		ID:           p.ID,
		CreatedAt:    p.CreatedAt,
		UpdatedAt:    p.UpdatedAt,
		Name:         p.Name,
		Source:       p.Source,
		BaseURL:      SanitizeURL(p.BaseURL),
		Config:       p.Config,
		HasSecrets:   p.Secrets.HasAny(),
		SecretFields: p.Secrets.SecretFields(),
	}
}

// SanitizeURL strips URL userinfo and sensitive query/fragment parameters while leaving clean URLs unchanged.
func SanitizeURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return s
	}
	if u.User == nil && u.RawQuery == "" && u.Fragment == "" {
		return s
	}
	changed := false
	if u.User != nil {
		u.User = nil
		changed = true
	}
	if u.RawQuery != "" {
		qChanged := false
		q := u.Query()
		for key := range q {
			if isSensitiveURLParam(key) {
				q.Del(key)
				qChanged = true
			}
		}
		if qChanged {
			u.RawQuery = q.Encode()
			changed = true
		}
	}
	if u.Fragment != "" {
		if frag, fChanged := sanitizeURLFragment(u.Fragment); fChanged {
			u.Fragment = frag
			changed = true
		}
	}
	if !changed {
		return s
	}
	return u.String()
}

func sanitizeURLFragment(frag string) (string, bool) {
	if prefix, query, hasQ := strings.Cut(frag, "?"); hasQ {
		q, err := url.ParseQuery(query)
		if err != nil {
			return frag, false
		}
		changed := false
		for key := range q {
			if isSensitiveURLParam(key) {
				q.Del(key)
				changed = true
			}
		}
		if !changed {
			return frag, false
		}
		encoded := q.Encode()
		if encoded == "" {
			return prefix, true
		}
		return prefix + "?" + encoded, true
	}
	if !strings.Contains(frag, "=") {
		return frag, false
	}
	q, err := url.ParseQuery(frag)
	if err != nil {
		return frag, false
	}
	changed := false
	for key := range q {
		if isSensitiveURLParam(key) {
			q.Del(key)
			changed = true
		}
	}
	if !changed {
		return frag, false
	}
	return q.Encode(), true
}

func isSensitiveURLParam(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	for _, needle := range []string{"key", "token", "secret", "password", "auth", "sig", "credential"} {
		if strings.Contains(k, needle) {
			return true
		}
	}
	return false
}

// ProviderPatch specifies partial updates to a Provider.
type ProviderPatch struct {
	Name    *string
	Source  *string
	BaseURL *string
	Config  *model.ProviderConfig
	Secrets *model.ProviderSecrets
	// ClearSecrets names secret fields to empty after Secrets is applied. Callers must only pass
	// fields from model.ClearableSecretFields; clearing the key also satisfies the re-supply rule.
	ClearSecrets []string
}

// CreateProvider persists a new LLM provider.
func (s *Store) CreateProvider(ctx context.Context, p *model.Provider) error {
	return s.db.WithContext(ctx).Create(p).Error
}

// GetProvider returns a public ProviderView without secrets.
func (s *Store) GetProvider(ctx context.Context, id uint64) (*ProviderView, error) {
	var p model.Provider
	if err := s.db.WithContext(ctx).First(&p, id).Error; err != nil {
		return nil, err
	}
	v := toProviderView(p)
	return &v, nil
}

// ProviderWithKey returns the Provider including its Secrets.
// 只供后端 LLM 层使用，任何返回给前端的数据都不能经过它。
func (s *Store) ProviderWithKey(ctx context.Context, id uint64) (*model.Provider, error) {
	var p model.Provider
	if err := s.db.WithContext(ctx).First(&p, id).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

// ListProviders returns all providers as ProviderView entries without secrets.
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

// ListProviderSecrets returns all deduplicated non-empty provider secret strings for server-side error redaction only.
func (s *Store) ListProviderSecrets(ctx context.Context) ([]string, error) {
	var rows []model.Provider
	if err := s.db.WithContext(ctx).Select("secrets").Find(&rows).Error; err != nil {
		return nil, err
	}
	var out []string
	seen := make(map[string]struct{})
	for _, p := range rows {
		for _, v := range p.Secrets.Values() {
			if v == "" {
				continue
			}
			if _, ok := seen[v]; ok {
				continue
			}
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out, nil
}

func hasRequiredSecrets(source string, cfg model.ProviderConfig, sec *model.ProviderSecrets) (needsSecret bool, provided bool) {
	switch source {
	case model.SourceVertex:
		if model.NormalizeVertexAuthMode(cfg.AuthMode) == "adc" {
			return false, true
		}
		return true, sec != nil && strings.TrimSpace(sec.ServiceAccountJSON) != ""
	case model.SourceBedrock:
		if model.NormalizeBedrockAuthMode(cfg.AuthMode) == "bearer" {
			return true, sec != nil && sec.BearerToken != ""
		}
		return true, sec != nil && sec.SecretAccessKey != ""
	default:
		return true, sec != nil && sec.APIKey != ""
	}
}

func filterSecretsForSource(source string, cfg model.ProviderConfig, sec model.ProviderSecrets) model.ProviderSecrets {
	switch source {
	case model.SourceVertex:
		if model.NormalizeVertexAuthMode(cfg.AuthMode) == "adc" {
			return model.ProviderSecrets{}
		}
		return model.ProviderSecrets{
			ServiceAccountJSON: sec.ServiceAccountJSON,
		}
	case model.SourceBedrock:
		if model.NormalizeBedrockAuthMode(cfg.AuthMode) == "bearer" {
			return model.ProviderSecrets{
				BearerToken: sec.BearerToken,
			}
		}
		return model.ProviderSecrets{
			SecretAccessKey: sec.SecretAccessKey,
			SessionToken:    sec.SessionToken,
		}
	default:
		return model.ProviderSecrets{
			APIKey: sec.APIKey,
		}
	}
}

// UpdateProvider updates a provider, enforcing credential re-supply on security-sensitive changes.
func (s *Store) UpdateProvider(ctx context.Context, id uint64, patch ProviderPatch) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p model.Provider
		if err := tx.First(&p, id).Error; err != nil {
			return err
		}

		nextSource := p.Source
		if patch.Source != nil {
			nextSource = *patch.Source
		}
		nextBaseURL := p.BaseURL
		if patch.BaseURL != nil {
			nextBaseURL = *patch.BaseURL
		}
		nextConfig := p.Config
		if patch.Config != nil {
			nextConfig = *patch.Config
		}

		sourceChanged := nextSource != p.Source
		urlChanged := nextBaseURL != p.BaseURL
		stationChanged := nextSource == model.SourceMiniMax &&
			model.NormalizeMiniMaxStation(nextConfig.Station) != model.NormalizeMiniMaxStation(p.Config.Station)
		authModeChanged := (nextSource == model.SourceBedrock && model.NormalizeBedrockAuthMode(nextConfig.AuthMode) != model.NormalizeBedrockAuthMode(p.Config.AuthMode)) ||
			(nextSource == model.SourceVertex && model.NormalizeVertexAuthMode(nextConfig.AuthMode) != model.NormalizeVertexAuthMode(p.Config.AuthMode))
		sensitiveChanged := sourceChanged || urlChanged || stationChanged || authModeChanged

		if sensitiveChanged {
			needsSecret, provided := hasRequiredSecrets(nextSource, nextConfig, patch.Secrets)
			// Explicitly dropping the key (keyless relay) is a deliberate answer, not an omission.
			if slices.Contains(patch.ClearSecrets, "api_key") && model.IsCustomProviderSource(nextSource) {
				provided = true
			}
			if needsSecret {
				if (p.Secrets.HasAny() || authModeChanged || (sourceChanged && !model.IsCustomProviderSource(nextSource))) && !provided {
					return ErrKeyRequiredForURLChange
				}
			}
			if patch.Secrets != nil {
				p.Secrets = filterSecretsForSource(nextSource, nextConfig, *patch.Secrets)
			} else {
				p.Secrets = model.ProviderSecrets{}
			}
		} else if patch.Secrets != nil {
			merged := p.Secrets
			if patch.Secrets.APIKey != "" {
				merged.APIKey = patch.Secrets.APIKey
			}
			if patch.Secrets.SecretAccessKey != "" {
				merged.SecretAccessKey = patch.Secrets.SecretAccessKey
			}
			if patch.Secrets.SessionToken != "" {
				merged.SessionToken = patch.Secrets.SessionToken
			}
			if patch.Secrets.BearerToken != "" {
				merged.BearerToken = patch.Secrets.BearerToken
			}
			if patch.Secrets.ServiceAccountJSON != "" {
				merged.ServiceAccountJSON = patch.Secrets.ServiceAccountJSON
			}
			p.Secrets = filterSecretsForSource(nextSource, nextConfig, merged)
		}

		for _, f := range patch.ClearSecrets {
			p.Secrets.Clear(f)
		}

		if patch.Name != nil {
			p.Name = *patch.Name
		}
		p.Source = nextSource
		p.BaseURL = nextBaseURL
		p.Config = nextConfig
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
		idStr := strconv.FormatUint(id, 10)
		var bgProv model.Setting
		if err := tx.Where("key = ?", SettingBackgroundProviderID).First(&bgProv).Error; err == nil && strings.TrimSpace(bgProv.Value) == idStr {
			if err := tx.Model(&model.Setting{}).
				Where("key IN ?", []string{SettingBackgroundProviderID, SettingBackgroundModel}).
				Update("value", "").Error; err != nil {
				return err
			}
		}
		return tx.Delete(&model.Provider{}, id).Error
	})
}
