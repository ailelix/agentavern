package store

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ailelix/AgenTavern/internal/model"
)

// ProfilePatch specifies partial updates to a ModelProfile.
type ProfilePatch struct {
	Name                  *string
	ProviderID            *uint64
	ModelID               *string
	PresetID              *uint64
	ClearPresetID         bool
	Temperature           *float64
	ClearTemperature      bool
	TopP                  *float64
	ClearTopP             bool
	MaxOutputTokens       *int
	ClearMaxOutputTokens  bool
	ReasoningEffort       *string
	MaxSteps              *int
	ReviewEnabled         *bool
	StateExtractorEnabled *bool
}

// CreateProfile persists a new ModelProfile. A profile with a background preset becomes the
// background profile if none is set; any other profile becomes the default if none is set.
func (s *Store) CreateProfile(ctx context.Context, p *model.ModelProfile) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(p).Error; err != nil {
			return err
		}
		key := SettingDefaultProfile
		if p.PresetID != nil {
			var pr model.Preset
			if err := tx.Select("kind").First(&pr, *p.PresetID).Error; err == nil && pr.Kind == "background" {
				key = SettingBackgroundProfile
			}
		}
		var cur model.Setting
		err := tx.Where("key = ?", key).First(&cur).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && strings.TrimSpace(cur.Value) != "" {
			return nil
		}
		st := model.Setting{Key: key, Value: strconv.FormatUint(p.ID, 10)}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "key"}},
			DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"}),
		}).Create(&st).Error
	})
}

// GetProfile returns a ModelProfile by ID.
func (s *Store) GetProfile(ctx context.Context, id uint64) (*model.ModelProfile, error) {
	var p model.ModelProfile
	if err := s.db.WithContext(ctx).First(&p, id).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

// ListProfiles returns all ModelProfiles ordered by ID.
func (s *Store) ListProfiles(ctx context.Context) ([]model.ModelProfile, error) {
	var rows []model.ModelProfile
	err := s.db.WithContext(ctx).Order("id asc").Find(&rows).Error
	return rows, err
}

// UpdateProfile updates an existing ModelProfile.
func (s *Store) UpdateProfile(ctx context.Context, id uint64, patch ProfilePatch) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p model.ModelProfile
		if err := tx.First(&p, id).Error; err != nil {
			return err
		}
		if patch.Name != nil {
			p.Name = *patch.Name
		}
		if patch.ProviderID != nil {
			p.ProviderID = *patch.ProviderID
		}
		if patch.ModelID != nil {
			p.ModelID = *patch.ModelID
		}
		if patch.ClearPresetID {
			p.PresetID = nil
		} else if patch.PresetID != nil {
			v := *patch.PresetID
			p.PresetID = &v
		}
		if patch.ClearTemperature {
			p.Temperature = nil
		} else if patch.Temperature != nil {
			v := *patch.Temperature
			p.Temperature = &v
		}
		if patch.ClearTopP {
			p.TopP = nil
		} else if patch.TopP != nil {
			v := *patch.TopP
			p.TopP = &v
		}
		if patch.ClearMaxOutputTokens {
			p.MaxOutputTokens = nil
		} else if patch.MaxOutputTokens != nil {
			v := *patch.MaxOutputTokens
			p.MaxOutputTokens = &v
		}
		if patch.ReasoningEffort != nil {
			p.ReasoningEffort = *patch.ReasoningEffort
		}
		if patch.MaxSteps != nil {
			p.MaxSteps = *patch.MaxSteps
		}
		if patch.ReviewEnabled != nil {
			p.ReviewEnabled = *patch.ReviewEnabled
		}
		if patch.StateExtractorEnabled != nil {
			p.StateExtractorEnabled = *patch.StateExtractorEnabled
		}
		return tx.Save(&p).Error
	})
}

// DeleteProfile deletes a ModelProfile by ID, clears chat profile references,
// and clears default_profile_id / background_profile_id if they pointed to it.
func (s *Store) DeleteProfile(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Chat{}).Where("profile_id = ?", id).Update("profile_id", nil).Error; err != nil {
			return err
		}
		if err := tx.Delete(&model.ModelProfile{}, id).Error; err != nil {
			return err
		}
		idStr := strconv.FormatUint(id, 10)
		for _, k := range []string{SettingDefaultProfile, SettingBackgroundProfile} {
			var st model.Setting
			if err := tx.Where("key = ?", k).First(&st).Error; err == nil && strings.TrimSpace(st.Value) == idStr {
				if err := tx.Model(&model.Setting{}).Where("key = ?", k).Update("value", "").Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// CountProfilesByPreset returns a map of presetID -> number of profiles referencing it.
func (s *Store) CountProfilesByPreset(ctx context.Context) (map[uint64]int64, error) {
	type row struct {
		PresetID uint64
		Cnt      int64
	}
	var rows []row
	err := s.db.WithContext(ctx).
		Model(&model.ModelProfile{}).
		Select("preset_id, count(*) as cnt").
		Where("preset_id IS NOT NULL").
		Group("preset_id").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[uint64]int64, len(rows))
	for _, r := range rows {
		out[r.PresetID] = r.Cnt
	}
	return out, nil
}
