package store

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ailelix/AgenTavern/internal/model"
)

// LorebookWithStats summarizes a Lorebook along with entry and bound-chat counts.
type LorebookWithStats struct {
	ID               uint64             `json:"id"`
	CreatedAt        time.Time          `json:"created_at"`
	UpdatedAt        time.Time          `json:"updated_at"`
	Name             string             `json:"name"`
	CharacterID      *uint64            `json:"character_id"`
	SourceLorebookID *uint64            `json:"source_lorebook_id,omitempty"`
	EntryCount       int64              `json:"entry_count"`
	ChatCount        int64              `json:"chat_count"`
	Report           model.ImportReport `json:"report"`
}

// CreateLorebook inserts a lorebook and its entries in one transaction.
func (s *Store) CreateLorebook(ctx context.Context, lb *model.Lorebook, entries []model.LoreEntry) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(lb).Error; err != nil {
			return err
		}
		if len(entries) > 0 {
			for i := range entries {
				entries[i].LorebookID = lb.ID
			}
			if err := tx.Create(&entries).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// GetLorebook loads a lorebook by ID.
func (s *Store) GetLorebook(ctx context.Context, id uint64) (*model.Lorebook, error) {
	var lb model.Lorebook
	if err := s.db.WithContext(ctx).First(&lb, id).Error; err != nil {
		return nil, err
	}
	return &lb, nil
}

// UpdateLorebook updates a lorebook's name.
func (s *Store) UpdateLorebook(ctx context.Context, id uint64, name string) error {
	return s.db.WithContext(ctx).
		Model(&model.Lorebook{}).
		Where("id = ?", id).
		Update("name", name).Error
}

// ListLorebooksWithStats returns all lorebooks with entry counts and bound chat counts.
func (s *Store) ListLorebooksWithStats(ctx context.Context) ([]LorebookWithStats, error) {
	var books []model.Lorebook
	if err := s.db.WithContext(ctx).Omit("RawJSON").Order("id asc").Find(&books).Error; err != nil {
		return nil, err
	}

	type countRow struct {
		LorebookID uint64
		Cnt        int64
	}
	var entryCounts []countRow
	if err := s.db.WithContext(ctx).
		Model(&model.LoreEntry{}).
		Select("lorebook_id, count(*) as cnt").
		Group("lorebook_id").
		Scan(&entryCounts).Error; err != nil {
		return nil, err
	}
	eMap := make(map[uint64]int64, len(entryCounts))
	for _, r := range entryCounts {
		eMap[r.LorebookID] = r.Cnt
	}

	var chatCounts []countRow
	if err := s.db.WithContext(ctx).
		Model(&model.ChatLorebook{}).
		Select("lorebook_id, count(distinct chat_id) as cnt").
		Group("lorebook_id").
		Scan(&chatCounts).Error; err != nil {
		return nil, err
	}
	cMap := make(map[uint64]int64, len(chatCounts))
	for _, r := range chatCounts {
		cMap[r.LorebookID] = r.Cnt
	}

	out := make([]LorebookWithStats, len(books))
	for i, lb := range books {
		out[i] = LorebookWithStats{
			ID:               lb.ID,
			CreatedAt:        lb.CreatedAt,
			UpdatedAt:        lb.UpdatedAt,
			Name:             lb.Name,
			CharacterID:      lb.CharacterID,
			SourceLorebookID: lb.SourceLorebookID,
			EntryCount:       eMap[lb.ID],
			ChatCount:        cMap[lb.ID],
			Report:           lb.Report,
		}
	}
	return out, nil
}

// ListLoreEntries returns entries for a lorebook ordered by insertion order then ID.
func (s *Store) ListLoreEntries(ctx context.Context, lorebookID uint64) ([]model.LoreEntry, error) {
	var entries []model.LoreEntry
	if err := s.db.WithContext(ctx).
		Where("lorebook_id = ?", lorebookID).
		Clauses(clause.OrderBy{Columns: []clause.OrderByColumn{
			{Column: clause.Column{Name: "order"}},
			{Column: clause.Column{Name: "id"}},
		}}).
		Find(&entries).Error; err != nil {
		return nil, err
	}
	return entries, nil
}

// CreateLoreEntry inserts a new entry into a lorebook.
func (s *Store) CreateLoreEntry(ctx context.Context, entry *model.LoreEntry) error {
	return s.db.WithContext(ctx).Create(entry).Error
}

// DeleteLoreEntry deletes a single lore entry by ID.
func (s *Store) DeleteLoreEntry(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Delete(&model.LoreEntry{}, id).Error
}

// DeleteLorebook removes a lorebook, its entries, all chat bindings,
// and clears Character.LorebookID references pointing to it.
func (s *Store) DeleteLorebook(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("lorebook_id = ?", id).Delete(&model.LoreEntry{}).Error; err != nil {
			return err
		}
		if err := tx.Where("lorebook_id = ?", id).Delete(&model.ChatLorebook{}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Character{}).Where("lorebook_id = ?", id).Update("lorebook_id", nil).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Lorebook{}).Where("source_lorebook_id = ?", id).Update("source_lorebook_id", nil).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Lorebook{}, id).Error
	})
}

// GetLoreEntry loads a single lore entry by ID.
func (s *Store) GetLoreEntry(ctx context.Context, id uint64) (*model.LoreEntry, error) {
	var entry model.LoreEntry
	if err := s.db.WithContext(ctx).First(&entry, id).Error; err != nil {
		return nil, err
	}
	return &entry, nil
}

// UpdateLoreEntry persists editable fields on a lore entry.
func (s *Store) UpdateLoreEntry(ctx context.Context, entry *model.LoreEntry) error {
	return s.db.WithContext(ctx).
		Model(&model.LoreEntry{}).
		Where("id = ?", entry.ID).
		Select("title", "content", "keys", "secondary_keys", "enabled", "constant", "zone", "position", "source_uid", "order", "mvu_role", "has_ejs", "st_config").
		Updates(entry).Error
}

// ChatLorebooks returns the lorebooks bound to chatID ordered by Position.
func (s *Store) ChatLorebooks(ctx context.Context, chatID uint64) ([]model.Lorebook, error) {
	var bindings []model.ChatLorebook
	if err := s.db.WithContext(ctx).
		Where("chat_id = ?", chatID).
		Order("position asc, id asc").
		Find(&bindings).Error; err != nil {
		return nil, err
	}
	if len(bindings) == 0 {
		return []model.Lorebook{}, nil
	}
	ids := make([]uint64, len(bindings))
	for i, b := range bindings {
		ids[i] = b.LorebookID
	}
	var books []model.Lorebook
	if err := s.db.WithContext(ctx).Omit("RawJSON").Where("id IN ?", ids).Find(&books).Error; err != nil {
		return nil, err
	}
	byID := make(map[uint64]model.Lorebook, len(books))
	for _, lb := range books {
		byID[lb.ID] = lb
	}
	out := make([]model.Lorebook, 0, len(bindings))
	for _, b := range bindings {
		if lb, ok := byID[b.LorebookID]; ok {
			out = append(out, lb)
		}
	}
	return out, nil
}

// SetChatLorebooks replaces the ordered list of lorebooks bound to chatID.
func (s *Store) SetChatLorebooks(ctx context.Context, chatID uint64, ids []uint64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ch model.Chat
		if err := tx.First(&ch, chatID).Error; err != nil {
			return err
		}
		if err := tx.Where("chat_id = ?", chatID).Delete(&model.ChatLorebook{}).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		seen := make(map[uint64]bool, len(ids))
		dedup := make([]uint64, 0, len(ids))
		for _, id := range ids {
			if id == 0 || seen[id] {
				continue
			}
			seen[id] = true
			dedup = append(dedup, id)
		}
		if len(dedup) == 0 {
			return nil
		}
		var count int64
		if err := tx.Model(&model.Lorebook{}).Where("id IN ?", dedup).Count(&count).Error; err != nil {
			return err
		}
		if int(count) != len(dedup) {
			return gorm.ErrRecordNotFound
		}
		rows := make([]model.ChatLorebook, len(dedup))
		for i, lbID := range dedup {
			rows[i] = model.ChatLorebook{
				ChatID:     chatID,
				LorebookID: lbID,
				Position:   i,
			}
		}
		return tx.Create(&rows).Error
	})
}

// ChatLoreEntries loads all lore entries for chatID's bound lorebooks in Position order,
// along with a map of lorebook ID -> lorebook name.
func (s *Store) ChatLoreEntries(ctx context.Context, chatID uint64) ([]model.LoreEntry, map[uint64]string, error) {
	books, err := s.ChatLorebooks(ctx, chatID)
	if err != nil {
		return nil, nil, err
	}
	if len(books) == 0 {
		return nil, map[uint64]string{}, nil
	}
	bookMap := make(map[uint64]string, len(books))
	var merged []model.LoreEntry
	for _, lb := range books {
		bookMap[lb.ID] = lb.Name
		entries, err := s.ListLoreEntries(ctx, lb.ID)
		if err != nil {
			return nil, nil, err
		}
		merged = append(merged, entries...)
	}
	return merged, bookMap, nil
}

// CopyLorebook duplicates a lorebook and its entries with name "<orig> 副本".
func (s *Store) CopyLorebook(ctx context.Context, id uint64) (*model.Lorebook, error) {
	var copied *model.Lorebook
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		cp, err := copyLorebookTx(tx, id)
		if err != nil {
			return err
		}
		copied = cp
		return nil
	})
	if err != nil {
		return nil, err
	}
	return copied, nil
}

// CopyAndReplaceChatLorebook duplicates lorebookID and replaces its binding on chatID with the copy.
func (s *Store) CopyAndReplaceChatLorebook(ctx context.Context, chatID, lorebookID uint64) (*model.Lorebook, error) {
	var copied *model.Lorebook
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var binding model.ChatLorebook
		if err := tx.Where("chat_id = ? AND lorebook_id = ?", chatID, lorebookID).First(&binding).Error; err != nil {
			return err
		}
		cp, err := copyLorebookTx(tx, lorebookID)
		if err != nil {
			return err
		}
		if err := tx.Model(&model.ChatLorebook{}).
			Where("id = ?", binding.ID).
			Update("lorebook_id", cp.ID).Error; err != nil {
			return err
		}
		copied = cp
		return nil
	})
	if err != nil {
		return nil, err
	}
	return copied, nil
}

func copyLorebookTx(tx *gorm.DB, id uint64) (*model.Lorebook, error) {
	var orig model.Lorebook
	if err := tx.First(&orig, id).Error; err != nil {
		return nil, err
	}
	sourceID := orig.ID
	if orig.SourceLorebookID != nil && *orig.SourceLorebookID != 0 {
		sourceID = *orig.SourceLorebookID
	}
	cp := model.Lorebook{
		Name:             orig.Name + " 副本",
		SourceLorebookID: &sourceID,
		RawJSON:          orig.RawJSON,
		Report:           orig.Report,
	}
	if err := tx.Create(&cp).Error; err != nil {
		return nil, err
	}

	var entries []model.LoreEntry
	if err := tx.Where("lorebook_id = ?", id).
		Clauses(clause.OrderBy{Columns: []clause.OrderByColumn{
			{Column: clause.Column{Name: "order"}},
			{Column: clause.Column{Name: "id"}},
		}}).
		Find(&entries).Error; err != nil {
		return nil, err
	}
	if len(entries) > 0 {
		for i := range entries {
			entries[i].ID = 0
			entries[i].LorebookID = cp.ID
		}
		if err := tx.Create(&entries).Error; err != nil {
			return nil, err
		}
	}
	return &cp, nil
}
