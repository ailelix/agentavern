package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/model"
)

// CharacterGraph bundles a character and its owned records for atomic creation.
type CharacterGraph struct {
	Character     *model.Character
	Lorebook      *model.Lorebook
	LoreEntries   []model.LoreEntry
	RegexScripts  []model.RegexScript
	CardScripts   []model.CardScript
	StateTemplate *model.StateTemplate
}

// CreateCharacterGraph inserts a character and all associated sub-resources in one transaction.
func (s *Store) CreateCharacterGraph(ctx context.Context, g *CharacterGraph) error {
	if g == nil || g.Character == nil {
		return errors.New("character graph requires non-nil Character")
	}

	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(g.Character).Error; err != nil {
			return err
		}
		charID := g.Character.ID

		if g.Lorebook != nil {
			g.Lorebook.CharacterID = &charID
			if err := tx.Create(g.Lorebook).Error; err != nil {
				return err
			}
			lbID := g.Lorebook.ID
			g.Character.LorebookID = &lbID
			if err := tx.Model(g.Character).Update("lorebook_id", lbID).Error; err != nil {
				return err
			}
			if len(g.LoreEntries) > 0 {
				for i := range g.LoreEntries {
					g.LoreEntries[i].LorebookID = lbID
				}
				if err := tx.Create(&g.LoreEntries).Error; err != nil {
					return err
				}
			}
		}

		if len(g.RegexScripts) > 0 {
			for i := range g.RegexScripts {
				g.RegexScripts[i].Scope = "character"
				g.RegexScripts[i].OwnerID = charID
			}
			if err := tx.Create(&g.RegexScripts).Error; err != nil {
				return err
			}
		}

		if len(g.CardScripts) > 0 {
			for i := range g.CardScripts {
				g.CardScripts[i].CharacterID = charID
			}
			if err := tx.Create(&g.CardScripts).Error; err != nil {
				return err
			}
		}

		if g.StateTemplate != nil {
			g.StateTemplate.CharacterID = charID
			if err := tx.Create(g.StateTemplate).Error; err != nil {
				return err
			}
		}

		return nil
	})
}

// CreateCharacter inserts a standalone Character record (including all V3 metadata fields).
func (s *Store) CreateCharacter(ctx context.Context, ch *model.Character) error {
	if ch == nil {
		return errors.New("character must not be nil")
	}
	return s.db.WithContext(ctx).Create(ch).Error
}

// FindCharacterByName returns the character matching name with the smallest ID.
func (s *Store) FindCharacterByName(ctx context.Context, name string) (*model.Character, error) {
	var ch model.Character
	if err := s.db.WithContext(ctx).Where("name = ?", name).Order("id asc").First(&ch).Error; err != nil {
		return nil, err
	}
	return &ch, nil
}

// ReplaceCardScripts replaces all CardScript rows for charID inside a single transaction.
func (s *Store) ReplaceCardScripts(ctx context.Context, charID uint64, scripts []model.CardScript) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Select("id").First(&model.Character{}, charID).Error; err != nil {
			return err
		}
		if err := tx.Where("character_id = ?", charID).Delete(&model.CardScript{}).Error; err != nil {
			return err
		}
		if len(scripts) == 0 {
			return nil
		}
		toCreate := make([]model.CardScript, len(scripts))
		copy(toCreate, scripts)
		for i := range toCreate {
			toCreate[i].ID = 0
			toCreate[i].CharacterID = charID
		}
		return tx.Create(&toCreate).Error
	})
}

// GetCharacter loads a single character by ID.
func (s *Store) GetCharacter(ctx context.Context, id uint64) (*model.Character, error) {
	var c model.Character
	if err := s.db.WithContext(ctx).First(&c, id).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

// ListCharacters returns all characters without the heavy RawJSON column.
func (s *Store) ListCharacters(ctx context.Context) ([]model.Character, error) {
	var chars []model.Character
	if err := s.db.WithContext(ctx).Omit("RawJSON").Order("id asc").Find(&chars).Error; err != nil {
		return nil, err
	}
	return chars, nil
}

// DeleteCharacter cascades deletion across embedded lorebooks, scripts, templates, chats, and variables.
func (s *Store) DeleteCharacter(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var lorebookIDs []uint64
		if err := tx.Model(&model.Lorebook{}).Where("character_id = ?", id).Pluck("id", &lorebookIDs).Error; err != nil {
			return err
		}
		if len(lorebookIDs) > 0 {
			if err := tx.Where("lorebook_id IN ?", lorebookIDs).Delete(&model.LoreEntry{}).Error; err != nil {
				return err
			}
			if err := tx.Where("lorebook_id IN ?", lorebookIDs).Delete(&model.ChatLorebook{}).Error; err != nil {
				return err
			}
			if err := tx.Where("id IN ?", lorebookIDs).Delete(&model.Lorebook{}).Error; err != nil {
				return err
			}
		}

		if err := tx.Where("scope = ? AND owner_id = ?", "character", id).Delete(&model.RegexScript{}).Error; err != nil {
			return err
		}
		if err := tx.Where("character_id = ?", id).Delete(&model.CardScript{}).Error; err != nil {
			return err
		}
		if err := tx.Where("character_id = ?", id).Delete(&model.StateTemplate{}).Error; err != nil {
			return err
		}

		var chatIDs []uint64
		if err := tx.Model(&model.Chat{}).Where("character_id = ?", id).Pluck("id", &chatIDs).Error; err != nil {
			return err
		}
		if len(chatIDs) > 0 {
			for _, m := range []any{
				&model.ChatLorebook{},
				&model.Message{},
				&model.StateSchema{},
				&model.StateSnapshot{},
				&model.MemoryVersion{},
				&model.AgentRun{},
			} {
				if err := tx.Where("chat_id IN ?", chatIDs).Delete(m).Error; err != nil {
					return err
				}
			}
			if err := tx.Where("scope IN ? AND owner_id IN ?", []string{"chat", "wi_effects", "script"}, chatIDs).Delete(&model.ScopedVariable{}).Error; err != nil {
				return err
			}
			if err := tx.Where("scope = ? AND owner_id IN ?", "chat", chatIDs).Delete(&model.VariableBag{}).Error; err != nil {
				return err
			}
			if err := tx.Where("id IN ?", chatIDs).Delete(&model.Chat{}).Error; err != nil {
				return err
			}
		}

		if err := tx.Where("scope = ? AND owner_id = ?", "character", id).Delete(&model.ScopedVariable{}).Error; err != nil {
			return err
		}
		if err := tx.Where("scope = ? AND owner_id = ?", "character", id).Delete(&model.VariableBag{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Character{}, id).Error
	})
}

// CountChatsByCharacter returns a map of character_id -> chat count.
func (s *Store) CountChatsByCharacter(ctx context.Context) (map[uint64]int64, error) {
	type row struct {
		CharacterID uint64
		Count       int64
	}
	var rows []row
	if err := s.db.WithContext(ctx).
		Model(&model.Chat{}).
		Select("character_id, COUNT(*) as count").
		Group("character_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[uint64]int64, len(rows))
	for _, r := range rows {
		out[r.CharacterID] = r.Count
	}
	return out, nil
}

// ListCardScripts returns CardScript metadata for charID without heavy Content or Raw fields.
func (s *Store) ListCardScripts(ctx context.Context, charID uint64) ([]model.CardScript, error) {
	var scripts []model.CardScript
	if err := s.db.WithContext(ctx).
		Omit("Content", "Raw").
		Where("character_id = ?", charID).
		Order("id asc").
		Find(&scripts).Error; err != nil {
		return nil, err
	}
	return scripts, nil
}

// ListCardScriptsWithContent returns CardScript rows including script content and buttons.
func (s *Store) ListCardScriptsWithContent(ctx context.Context, charID uint64) ([]model.CardScript, error) {
	var scripts []model.CardScript
	if err := s.db.WithContext(ctx).
		Omit("Raw").
		Where("character_id = ?", charID).
		Order("id asc").
		Find(&scripts).Error; err != nil {
		return nil, err
	}
	return scripts, nil
}

// CardScriptRaw returns a card script's original 酒馆助手 JSON object.
func (s *Store) CardScriptRaw(ctx context.Context, id uint64) (json.RawMessage, error) {
	var sc model.CardScript
	if err := s.db.WithContext(ctx).Select("id", "raw").First(&sc, id).Error; err != nil {
		return nil, err
	}
	return sc.Raw, nil
}

// SetCardScriptButtons stores a card script's buttons (a JSON array).
func (s *Store) SetCardScriptButtons(ctx context.Context, id uint64, buttons json.RawMessage) error {
	return s.db.WithContext(ctx).
		Model(&model.CardScript{ID: id}).
		Select("Buttons").
		Updates(model.CardScript{Buttons: buttons}).Error
}

// SetCardScriptEnabled toggles whether a character's card script runs in chat.
func (s *Store) SetCardScriptEnabled(ctx context.Context, id uint64, enabled bool) (*model.CardScript, error) {
	res := s.db.WithContext(ctx).
		Model(&model.CardScript{}).
		Where("id = ?", id).
		Update("enabled", enabled)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	var sc model.CardScript
	if err := s.db.WithContext(ctx).Omit("Raw", "Content").First(&sc, id).Error; err != nil {
		return nil, err
	}
	return &sc, nil
}

// MarkZodSchemaApplied records on the character's import report that the exact
// zod schema has been stored, and drops the now-stale "zod pending" warnings.
func (s *Store) MarkZodSchemaApplied(ctx context.Context, characterID uint64) error {
	ch, err := s.GetCharacter(ctx, characterID)
	if err != nil {
		return err
	}
	rep := ch.Report
	if rep.MVU == nil {
		rep.MVU = &model.MVUReport{}
	}
	rep.MVU.ZodApplied = true
	kept := rep.Warnings[:0]
	for _, w := range rep.Warnings {
		if !strings.Contains(strings.ToLower(w), "zod") {
			kept = append(kept, w)
		}
	}
	rep.Warnings = kept
	// Select+struct so GORM runs the JSON serializer (a map update would not).
	return s.db.WithContext(ctx).Model(&model.Character{ID: characterID}).
		Select("report").Updates(&model.Character{Report: rep}).Error
}

// CharacterPatch specifies partial updates to editable character fields.
type CharacterPatch struct {
	Name                    *string
	Description             *string
	Personality             *string
	Scenario                *string
	FirstMes                *string
	AltGreetings            *[]string
	MesExample              *string
	SystemPrompt            *string
	PostHistoryInstructions *string
	CreatorNotes            *string
	Tags                    *[]string
	LorebookID              *uint64
	ClearLorebookID         bool
}

// UpdateCharacter applies partial updates to a Character.
func (s *Store) UpdateCharacter(ctx context.Context, id uint64, patch CharacterPatch) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ch model.Character
		if err := tx.First(&ch, id).Error; err != nil {
			return err
		}
		if patch.Name != nil {
			ch.Name = *patch.Name
		}
		if patch.Description != nil {
			ch.Description = *patch.Description
		}
		if patch.Personality != nil {
			ch.Personality = *patch.Personality
		}
		if patch.Scenario != nil {
			ch.Scenario = *patch.Scenario
		}
		if patch.FirstMes != nil {
			ch.FirstMes = *patch.FirstMes
		}
		if patch.AltGreetings != nil {
			ch.AltGreetings = *patch.AltGreetings
		}
		if patch.MesExample != nil {
			ch.MesExample = *patch.MesExample
		}
		if patch.SystemPrompt != nil {
			ch.SystemPrompt = *patch.SystemPrompt
		}
		if patch.PostHistoryInstructions != nil {
			ch.PostHistoryInstructions = *patch.PostHistoryInstructions
		}
		if patch.CreatorNotes != nil {
			ch.CreatorNotes = *patch.CreatorNotes
		}
		if patch.Tags != nil {
			ch.Tags = *patch.Tags
		}
		if patch.ClearLorebookID {
			ch.LorebookID = nil
		} else if patch.LorebookID != nil {
			v := *patch.LorebookID
			ch.LorebookID = &v
		}
		return tx.Save(&ch).Error
	})
}

// UpdateCharacterAvatar updates AvatarPath on a character.
func (s *Store) UpdateCharacterAvatar(ctx context.Context, id uint64, avatarPath string) error {
	return s.db.WithContext(ctx).
		Model(&model.Character{}).
		Where("id = ?", id).
		Update("avatar_path", avatarPath).Error
}
