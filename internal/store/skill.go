package store

import (
	"context"
	"strings"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/model"
)

// SkillNameTakenError reports one or more skill names that already exist.
type SkillNameTakenError struct {
	Names []string
}

func (e *SkillNameTakenError) Error() string {
	return "已存在同名技能：" + strings.Join(e.Names, "、")
}

// ListSkills returns all installed skills ordered by ID ascending, without Content.
func (s *Store) ListSkills(ctx context.Context) ([]model.Skill, error) {
	var skills []model.Skill
	if err := s.db.WithContext(ctx).Omit("Content").Order("id asc").Find(&skills).Error; err != nil {
		return nil, err
	}
	return skills, nil
}

// ListSkillsWithContent returns all installed skills ordered by ID ascending, including Content.
func (s *Store) ListSkillsWithContent(ctx context.Context) ([]model.Skill, error) {
	var skills []model.Skill
	if err := s.db.WithContext(ctx).Order("id asc").Find(&skills).Error; err != nil {
		return nil, err
	}
	return skills, nil
}

// GetSkill loads a single skill by ID including its Content.
func (s *Store) GetSkill(ctx context.Context, id uint64) (*model.Skill, error) {
	var sk model.Skill
	if err := s.db.WithContext(ctx).First(&sk, id).Error; err != nil {
		return nil, err
	}
	return &sk, nil
}

// SaveSkills creates or replaces skills inside a single transaction.
// When replace is false and any skill name already exists, nothing is written and *SkillNameTakenError is returned.
// When replace is true, existing skills are updated in place (preserving ID and chat bindings).
// Returned skills preserve the input order and carry persisted IDs.
func (s *Store) SaveSkills(ctx context.Context, skills []model.Skill, replace bool) ([]model.Skill, error) {
	if len(skills) == 0 {
		return []model.Skill{}, nil
	}
	names := make([]string, 0, len(skills))
	seenName := make(map[string]bool, len(skills))
	for _, sk := range skills {
		if !seenName[sk.Name] {
			seenName[sk.Name] = true
			names = append(names, sk.Name)
		}
	}

	out := make([]model.Skill, len(skills))
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing []model.Skill
		if err := tx.Where("name IN ?", names).Find(&existing).Error; err != nil {
			return err
		}
		byName := make(map[string]model.Skill, len(existing))
		for _, ex := range existing {
			byName[ex.Name] = ex
		}

		if !replace {
			var conflicts []string
			seenConflict := make(map[string]bool)
			for _, sk := range skills {
				if _, ok := byName[sk.Name]; ok && !seenConflict[sk.Name] {
					seenConflict[sk.Name] = true
					conflicts = append(conflicts, sk.Name)
				}
			}
			if len(conflicts) > 0 {
				return &SkillNameTakenError{Names: conflicts}
			}
		}

		for i, sk := range skills {
			if ex, ok := byName[sk.Name]; ok {
				ex.Description = sk.Description
				ex.Content = sk.Content
				ex.SourceURL = sk.SourceURL
				if err := tx.Model(&model.Skill{}).
					Where("id = ?", ex.ID).
					Select("description", "content", "source_url").
					Updates(&ex).Error; err != nil {
					return err
				}
				var refreshed model.Skill
				if err := tx.First(&refreshed, ex.ID).Error; err != nil {
					return err
				}
				byName[sk.Name] = refreshed
				out[i] = refreshed
				continue
			}

			created := model.Skill{
				Name:        sk.Name,
				Description: sk.Description,
				Content:     sk.Content,
				SourceURL:   sk.SourceURL,
			}
			if err := tx.Create(&created).Error; err != nil {
				return err
			}
			byName[sk.Name] = created
			out[i] = created
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateSkill updates a skill's name, description, and content.
// Returns *SkillNameTakenError if the new name collides with another skill.
func (s *Store) UpdateSkill(ctx context.Context, sk *model.Skill) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing model.Skill
		if err := tx.First(&existing, sk.ID).Error; err != nil {
			return err
		}
		var dup int64
		if err := tx.Model(&model.Skill{}).
			Where("name = ? AND id <> ?", sk.Name, sk.ID).
			Count(&dup).Error; err != nil {
			return err
		}
		if dup > 0 {
			return &SkillNameTakenError{Names: []string{sk.Name}}
		}
		if err := tx.Model(&model.Skill{}).
			Where("id = ?", sk.ID).
			Select("name", "description", "content").
			Updates(sk).Error; err != nil {
			return err
		}
		return tx.First(sk, sk.ID).Error
	})
}

// DeleteSkill removes a skill and all of its chat bindings in one transaction.
func (s *Store) DeleteSkill(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("skill_id = ?", id).Delete(&model.ChatSkill{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Skill{}, id).Error
	})
}

// ChatSkills returns the skills enabled for chatID including Content, ordered by position then ID.
func (s *Store) ChatSkills(ctx context.Context, chatID uint64) ([]model.Skill, error) {
	var bindings []model.ChatSkill
	if err := s.db.WithContext(ctx).
		Where("chat_id = ?", chatID).
		Order("position asc, id asc").
		Find(&bindings).Error; err != nil {
		return nil, err
	}
	if len(bindings) == 0 {
		return []model.Skill{}, nil
	}
	ids := make([]uint64, len(bindings))
	for i, b := range bindings {
		ids[i] = b.SkillID
	}
	var skills []model.Skill
	if err := s.db.WithContext(ctx).Where("id IN ?", ids).Find(&skills).Error; err != nil {
		return nil, err
	}
	byID := make(map[uint64]model.Skill, len(skills))
	for _, sk := range skills {
		byID[sk.ID] = sk
	}
	out := make([]model.Skill, 0, len(bindings))
	for _, b := range bindings {
		if sk, ok := byID[b.SkillID]; ok {
			out = append(out, sk)
		}
	}
	return out, nil
}

// SetChatSkills replaces the ordered list of skills enabled for chatID.
func (s *Store) SetChatSkills(ctx context.Context, chatID uint64, ids []uint64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ch model.Chat
		if err := tx.First(&ch, chatID).Error; err != nil {
			return err
		}
		if err := tx.Where("chat_id = ?", chatID).Delete(&model.ChatSkill{}).Error; err != nil {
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
		if err := tx.Model(&model.Skill{}).Where("id IN ?", dedup).Count(&count).Error; err != nil {
			return err
		}
		if int(count) != len(dedup) {
			return gorm.ErrRecordNotFound
		}
		rows := make([]model.ChatSkill, len(dedup))
		for i, skID := range dedup {
			rows[i] = model.ChatSkill{
				ChatID:   chatID,
				SkillID:  skID,
				Position: i,
			}
		}
		return tx.Create(&rows).Error
	})
}
