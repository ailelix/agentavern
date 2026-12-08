package store

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/model"
)

const (
	BGEntryCompaction   = "memory_compaction"
	BGEntryStateExtract = "state_extract"
)

// DefaultCompactionSystemPrompt is the default system prompt for memory compaction.
const DefaultCompactionSystemPrompt = `你是一个剧情长期记忆整理助手。请将上一版结构化记忆与新一段对话原文合并，输出更新后的唯一 JSON 对象（禁止输出任何解释或额外文字）。

编写要求：
1. 在上一版的基础上【合并更新】，保留仍然有效的旧设定、人物、关系和早期时间线，不要丢失旧信息。
2. 人物用明确稳定的姓名指代；如果同一人物出现多个称呼、外号或头衔，在对应人物的 traits 中注明。
3. timeline 按章节组织，每条事件必须带有准确的原消息楼层号 from 和 to（对应消息前的 #楼层 编号，确保 history_read 能读取）。
4. 若 timeline 中的事件总数超过 60 条，请把最早的几个章节各自合并压缩成一条高层次概括，但必须保留它们完整的起止楼层范围（from 与 to）。
5. abstract 是「故事至今」的连贯摘要，不超过 1500 字。
6. 若提示告知「状态中已有道具类字段」，则 items 必须输出为空数组 []。

输出 JSON 固定格式：
{
  "abstract": "...",
  "profiles": [{"name": "", "traits": ""}],
  "relationships": [{"a": "", "b": "", "relation": ""}],
  "timeline": [{"chapter": "", "entries": [{"summary": "", "from": 0, "to": 0}]}],
  "items": [{"name": "", "holder": "", "note": ""}]
}`

// DefaultExtractSystemPrompt is the default system prompt for background state extraction.
const DefaultExtractSystemPrompt = `你是一个结构化状态兜底提取助手。你的职责是在回合结束后，对比本回合开始时的状态视图、主流程已经执行过的 state_patch 操作，以及本回合的用户输入和 AI 正文，找出正文中已经明确发生、但当前状态尚未反映的变化（例如漏记的好感度波动、位置转移、物品增减、服饰/心情/时间变化）。
规则：
1. 只提取正文中明确发生且尚未被主流程 state_patch 覆盖的变化，不要重复执行相同的增减操作。
2. 如不确定当前值，先调用 state_get 查看；需要修改时调用 state_patch。
3. 若状态已经与正文一致，无需修改，直接简短回复「无需补充」。`

var (
	// ErrDeleteBuiltinPreset indicates an attempt to delete a built-in preset.
	ErrDeleteBuiltinPreset = errors.New("built-in preset cannot be deleted")
	// ErrNotBackgroundPreset indicates reset was called on a non-background preset.
	ErrNotBackgroundPreset = errors.New("only background presets can be reset")
)

// EnsureBackgroundPreset returns the built-in background preset, creating it with default entries if absent.
func (s *Store) EnsureBackgroundPreset(ctx context.Context) (*model.Preset, error) {
	var existing model.Preset
	err := s.db.WithContext(ctx).
		Where("builtin = ? AND kind = ?", true, "background").
		Order("id asc").
		First(&existing).Error
	if err == nil {
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	p := &model.Preset{
		Name:    "内置后台预设",
		Kind:    "background",
		Builtin: true,
	}
	entries := defaultBackgroundEntries()
	if err := s.CreatePreset(ctx, p, entries, nil); err != nil {
		return nil, err
	}
	return p, nil
}

func defaultBackgroundEntries() []model.PresetEntry {
	return []model.PresetEntry{
		{
			Identifier: BGEntryCompaction,
			Name:       "记忆整理提示词",
			Content:    DefaultCompactionSystemPrompt,
			Enabled:    true,
			Order:      0,
			Zone:       "before",
		},
		{
			Identifier: BGEntryStateExtract,
			Name:       "状态提取提示词",
			Content:    DefaultExtractSystemPrompt,
			Enabled:    true,
			Order:      1,
			Zone:       "before",
		},
	}
}

// ResetBackgroundPreset restores the compaction and state-extract prompt entries to their built-in defaults.
func (s *Store) ResetBackgroundPreset(ctx context.Context, presetID uint64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p model.Preset
		if err := tx.First(&p, presetID).Error; err != nil {
			return err
		}
		if p.Kind != "background" {
			return ErrNotBackgroundPreset
		}

		defaults := defaultBackgroundEntries()
		for _, def := range defaults {
			var entry model.PresetEntry
			err := tx.Where("preset_id = ? AND identifier = ?", presetID, def.Identifier).First(&entry).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				def.PresetID = presetID
				if err := tx.Create(&def).Error; err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
			if err := tx.Model(&model.PresetEntry{}).
				Where("id = ?", entry.ID).
				Updates(map[string]any{
					"content": def.Content,
					"enabled": true,
					"has_ejs": false,
				}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// BackgroundPrompts resolves the compaction and state-extraction system prompts from presetID,
// falling back to the built-in background preset (if present) and then the compiled defaults.
func (s *Store) BackgroundPrompts(ctx context.Context, presetID *uint64) (compaction, extract string) {
	compaction = DefaultCompactionSystemPrompt
	extract = DefaultExtractSystemPrompt

	var builtin model.Preset
	if err := s.db.WithContext(ctx).
		Where("builtin = ? AND kind = ?", true, "background").
		Order("id asc").
		First(&builtin).Error; err == nil {
		if entries, err := s.ListPresetEntries(ctx, builtin.ID); err == nil {
			applyBGEntries(entries, &compaction, &extract)
		}
	}

	if presetID != nil && *presetID > 0 {
		if entries, err := s.ListPresetEntries(ctx, *presetID); err == nil {
			applyBGEntries(entries, &compaction, &extract)
		}
	}
	return compaction, extract
}

func applyBGEntries(entries []model.PresetEntry, compaction, extract *string) {
	for _, e := range entries {
		if !e.Enabled || strings.TrimSpace(e.Content) == "" {
			continue
		}
		switch e.Identifier {
		case BGEntryCompaction:
			*compaction = e.Content
		case BGEntryStateExtract:
			*extract = e.Content
		}
	}
}
