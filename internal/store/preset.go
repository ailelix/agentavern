package store

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ailelix/AgenTavern/internal/model"
)

// CreatePreset inserts a preset, its entries, and its scoped regex scripts in one transaction.
func (s *Store) CreatePreset(ctx context.Context, p *model.Preset, entries []model.PresetEntry, regex []model.RegexScript) error {
	if p.Kind == "" {
		p.Kind = "writing"
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return createPresetTx(tx, p, entries, regex)
	})
}

// CreateWritingPreset inserts a writing preset, rejecting duplicate writing preset names atomically.
func (s *Store) CreateWritingPreset(ctx context.Context, p *model.Preset, entries []model.PresetEntry, regex []model.RegexScript) error {
	p.Kind = "writing"
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&model.Preset{}).
			Where("name = ? AND (kind IS NULL OR kind != ?)", p.Name, "background").
			Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrConflict
		}
		return createPresetTx(tx, p, entries, regex)
	})
}

func createPresetTx(tx *gorm.DB, p *model.Preset, entries []model.PresetEntry, regex []model.RegexScript) error {
	if err := tx.Create(p).Error; err != nil {
		return err
	}
	if len(entries) > 0 {
		for i := range entries {
			entries[i].PresetID = p.ID
		}
		if err := tx.Create(&entries).Error; err != nil {
			return err
		}
	}
	if len(regex) > 0 {
		for i := range regex {
			regex[i].Scope = "preset"
			regex[i].OwnerID = p.ID
		}
		if err := tx.Create(&regex).Error; err != nil {
			return err
		}
	}
	return nil
}

// GetPreset loads a preset by ID.
func (s *Store) GetPreset(ctx context.Context, id uint64) (*model.Preset, error) {
	var p model.Preset
	if err := s.db.WithContext(ctx).First(&p, id).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

// UpdatePresetRaw replaces the authoritative RawJSON blob for presetID.
func (s *Store) UpdatePresetRaw(ctx context.Context, presetID uint64, rawJSON model.LongText) error {
	res := s.db.WithContext(ctx).
		Model(&model.Preset{}).
		Where("id = ?", presetID).
		Update("raw_json", rawJSON)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// UpdatePresetRawAndEntries atomically replaces a preset's RawJSON and all of its PresetEntry rows.
func (s *Store) UpdatePresetRawAndEntries(ctx context.Context, presetID uint64, rawJSON model.LongText, entries []model.PresetEntry) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.Preset{}).
			Where("id = ?", presetID).
			Update("raw_json", rawJSON)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if err := tx.Where("preset_id = ?", presetID).Delete(&model.PresetEntry{}).Error; err != nil {
			return err
		}
		if len(entries) > 0 {
			for i := range entries {
				entries[i].ID = 0
				entries[i].PresetID = presetID
			}
			if err := tx.Create(&entries).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// SyncPresetRawFunc computes an updated RawJSON blob from the current RawJSON and PresetEntry rows.
type SyncPresetRawFunc func(rawJSON model.LongText, entries []model.PresetEntry) (model.LongText, error)

func syncPresetRawTx(tx *gorm.DB, presetID uint64, syncFn SyncPresetRawFunc) error {
	if syncFn == nil {
		return nil
	}
	var p model.Preset
	if err := tx.First(&p, presetID).Error; err != nil {
		return err
	}
	var entries []model.PresetEntry
	if err := tx.Where("preset_id = ?", presetID).
		Clauses(clause.OrderBy{Columns: []clause.OrderByColumn{
			{Column: clause.Column{Name: "order"}},
			{Column: clause.Column{Name: "id"}},
		}}).
		Find(&entries).Error; err != nil {
		return err
	}
	nextRaw, err := syncFn(p.RawJSON, entries)
	if err != nil {
		return err
	}
	return tx.Model(&model.Preset{}).Where("id = ?", presetID).Update("raw_json", nextRaw).Error
}

// RenamePreset updates the name of presetID.
func (s *Store) RenamePreset(ctx context.Context, presetID uint64, name string) error {
	res := s.db.WithContext(ctx).
		Model(&model.Preset{}).
		Where("id = ?", presetID).
		Update("name", name)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// FindWritingPresetByName returns the non-background preset matching name with the smallest ID.
func (s *Store) FindWritingPresetByName(ctx context.Context, name string) (*model.Preset, error) {
	var p model.Preset
	if err := s.db.WithContext(ctx).
		Where("name = ? AND (kind IS NULL OR kind != ?)", name, "background").
		Order("id asc").
		First(&p).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

// ListPresetEntries returns entries for a preset ordered by prompt order then ID.
func (s *Store) ListPresetEntries(ctx context.Context, presetID uint64) ([]model.PresetEntry, error) {
	var entries []model.PresetEntry
	if err := s.db.WithContext(ctx).
		Where("preset_id = ?", presetID).
		Clauses(clause.OrderBy{Columns: []clause.OrderByColumn{
			{Column: clause.Column{Name: "order"}},
			{Column: clause.Column{Name: "id"}},
		}}).
		Find(&entries).Error; err != nil {
		return nil, err
	}
	return entries, nil
}

// DeletePreset removes a preset, its entries, and its scoped regex scripts.
// Built-in presets cannot be deleted.
func (s *Store) DeletePreset(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p model.Preset
		if err := tx.First(&p, id).Error; err != nil {
			return err
		}
		if p.Builtin {
			return ErrDeleteBuiltinPreset
		}
		if err := tx.Model(&model.ModelProfile{}).Where("preset_id = ?", id).Update("preset_id", nil).Error; err != nil {
			return err
		}
		if err := tx.Where("preset_id = ?", id).Delete(&model.PresetEntry{}).Error; err != nil {
			return err
		}
		if err := tx.Where("scope = ? AND owner_id = ?", "preset", id).Delete(&model.RegexScript{}).Error; err != nil {
			return err
		}
		if err := tx.Where("scope = ? AND owner_id = ?", "preset", id).Delete(&model.ScopedVariable{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Preset{}, id).Error
	})
}

// CopyPreset duplicates a preset, its entries, and its scoped regex scripts with Builtin=false.
func (s *Store) CopyPreset(ctx context.Context, id uint64) (*model.Preset, error) {
	var copied *model.Preset
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var orig model.Preset
		if err := tx.First(&orig, id).Error; err != nil {
			return err
		}
		kind := orig.Kind
		if kind == "" {
			kind = "writing"
		}
		cp := model.Preset{
			Name:    orig.Name + " 副本",
			Kind:    kind,
			Builtin: false,
			RawJSON: orig.RawJSON,
			Report:  orig.Report,
		}
		if err := tx.Create(&cp).Error; err != nil {
			return err
		}

		var entries []model.PresetEntry
		if err := tx.Where("preset_id = ?", id).
			Clauses(clause.OrderBy{Columns: []clause.OrderByColumn{
				{Column: clause.Column{Name: "order"}},
				{Column: clause.Column{Name: "id"}},
			}}).
			Find(&entries).Error; err != nil {
			return err
		}
		if len(entries) > 0 {
			for i := range entries {
				entries[i].ID = 0
				entries[i].PresetID = cp.ID
			}
			if err := tx.Create(&entries).Error; err != nil {
				return err
			}
		}

		var regex []model.RegexScript
		if err := tx.Where("scope = ? AND owner_id = ?", "preset", id).Order("id asc").Find(&regex).Error; err != nil {
			return err
		}
		if len(regex) > 0 {
			for i := range regex {
				regex[i].ID = 0
				regex[i].OwnerID = cp.ID
			}
			if err := tx.Create(&regex).Error; err != nil {
				return err
			}
		}

		copied = &cp
		return nil
	})
	if err != nil {
		return nil, err
	}
	return copied, nil
}

// ListPresets returns all presets without the heavy RawJSON column.
func (s *Store) ListPresets(ctx context.Context) ([]model.Preset, error) {
	var presets []model.Preset
	if err := s.db.WithContext(ctx).Omit("RawJSON").Order("id asc").Find(&presets).Error; err != nil {
		return nil, err
	}
	return presets, nil
}

// GetPresetEntry loads a single preset entry by ID.
func (s *Store) GetPresetEntry(ctx context.Context, id uint64) (*model.PresetEntry, error) {
	var entry model.PresetEntry
	if err := s.db.WithContext(ctx).First(&entry, id).Error; err != nil {
		return nil, err
	}
	return &entry, nil
}

// UpdatePresetEntry persists name, enabled, content, and has_ejs on a preset entry.
func (s *Store) UpdatePresetEntry(ctx context.Context, entry *model.PresetEntry) error {
	return s.db.WithContext(ctx).
		Model(&model.PresetEntry{}).
		Where("id = ?", entry.ID).
		Select("name", "enabled", "content", "has_ejs").
		Updates(entry).Error
}

// UpdatePresetEntryAndSync updates a preset entry and syncs Preset.RawJSON atomically.
func (s *Store) UpdatePresetEntryAndSync(ctx context.Context, entry *model.PresetEntry, syncFn SyncPresetRawFunc) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.PresetEntry{}).
			Where("id = ?", entry.ID).
			Select("name", "enabled", "content", "has_ejs").
			Updates(entry).Error; err != nil {
			return err
		}
		return syncPresetRawTx(tx, entry.PresetID, syncFn)
	})
}

// CreatePresetEntry appends a new PresetEntry to a preset.
func (s *Store) CreatePresetEntry(ctx context.Context, entry *model.PresetEntry) error {
	return s.db.WithContext(ctx).Create(entry).Error
}

// CreatePresetEntryAndSync appends a PresetEntry (computing Order inside the tx) and syncs Preset.RawJSON atomically.
func (s *Store) CreatePresetEntryAndSync(ctx context.Context, entry *model.PresetEntry, syncFn SyncPresetRawFunc) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p model.Preset
		if err := tx.First(&p, entry.PresetID).Error; err != nil {
			return err
		}
		var last model.PresetEntry
		if err := tx.Select("order").
			Where("preset_id = ?", entry.PresetID).
			Clauses(clause.OrderBy{Columns: []clause.OrderByColumn{
				{Column: clause.Column{Name: "order"}, Desc: true},
			}}).
			First(&last).Error; err == nil {
			entry.Order = last.Order + 1
		} else if errors.Is(err, gorm.ErrRecordNotFound) {
			entry.Order = 0
		} else {
			return err
		}
		if err := tx.Create(entry).Error; err != nil {
			return err
		}
		return syncPresetRawTx(tx, entry.PresetID, syncFn)
	})
}

// DeletePresetEntry deletes a non-marker PresetEntry by ID.
func (s *Store) DeletePresetEntry(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Delete(&model.PresetEntry{}, id).Error
}

// DeletePresetEntryAndSync deletes a PresetEntry and syncs Preset.RawJSON atomically.
func (s *Store) DeletePresetEntryAndSync(ctx context.Context, id, presetID uint64, syncFn SyncPresetRawFunc) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Where("id = ? AND preset_id = ?", id, presetID).Delete(&model.PresetEntry{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return syncPresetRawTx(tx, presetID, syncFn)
	})
}

// PresetOrderItem identifies a preset entry and its target zone in a reorder operation.
type PresetOrderItem struct {
	ID   uint64 `json:"id"`
	Zone string `json:"zone"`
}

// ReorderPresetEntries rewrites Order (0..N-1) and Zone for entries belonging to presetID.
func (s *Store) ReorderPresetEntries(ctx context.Context, presetID uint64, items []PresetOrderItem) error {
	return s.ReorderPresetEntriesAndSync(ctx, presetID, items, nil)
}

// ReorderPresetEntriesAndSync rewrites Order (0..N-1) and Zone and syncs Preset.RawJSON atomically.
func (s *Store) ReorderPresetEntriesAndSync(ctx context.Context, presetID uint64, items []PresetOrderItem, syncFn SyncPresetRawFunc) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p model.Preset
		if err := tx.First(&p, presetID).Error; err != nil {
			return err
		}
		for i, item := range items {
			res := tx.Model(&model.PresetEntry{}).
				Where("id = ? AND preset_id = ?", item.ID, presetID).
				Updates(map[string]any{
					"order": i,
					"zone":  item.Zone,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return gorm.ErrRecordNotFound
			}
		}
		return syncPresetRawTx(tx, presetID, syncFn)
	})
}
