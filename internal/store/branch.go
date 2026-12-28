package store

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/model"
)

// BranchChat creates a new chat branched from messageID, copying the path from root to messageID,
// along with referenced state snapshots, memory versions anchored on the path (including pending),
// state schema, lorebook bindings, and chat-scoped variables. AgentRuns are not copied.
func (s *Store) BranchChat(ctx context.Context, messageID uint64) (*model.Chat, error) {
	var created *model.Chat
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var target model.Message
		if err := tx.First(&target, messageID).Error; err != nil {
			return err
		}
		var origChat model.Chat
		if err := tx.First(&origChat, target.ChatID).Error; err != nil {
			return err
		}

		path, err := branchTx(tx, messageID)
		if err != nil {
			return err
		}
		floor := len(path) - 1
		if floor < 0 {
			floor = 0
		}

		newChat := model.Chat{
			CharacterID:         origChat.CharacterID,
			PersonaID:           copyUint64Ptr(origChat.PersonaID),
			ProfileID:           copyUint64Ptr(origChat.ProfileID),
			Title:               fmt.Sprintf("%s（分支自 #%d）", origChat.Title, floor),
			UserProfileMode:     origChat.UserProfileMode,
			UserProfileSnapshot: origChat.UserProfileSnapshot,
		}
		if err := tx.Create(&newChat).Error; err != nil {
			return err
		}

		msgIDMap := make(map[uint64]uint64, len(path))
		newMsgs := make([]model.Message, len(path))
		oldMsgIDs := make([]uint64, len(path))
		for i, m := range path {
			oldMsgIDs[i] = m.ID
			var newParentID *uint64
			if m.ParentID != nil {
				if mapped, ok := msgIDMap[*m.ParentID]; ok {
					p := mapped
					newParentID = &p
				}
			}
			nm := model.Message{
				ChatID:     newChat.ID,
				ParentID:   newParentID,
				Role:       m.Role,
				Content:    m.Content,
				Status:     m.Status,
				Scratch:    m.Scratch,
				ToolEvents: m.ToolEvents,
				CompatVars: m.CompatVars,
				IsHidden:   m.IsHidden,
				Extra:      m.Extra,
			}
			if err := tx.Create(&nm).Error; err != nil {
				return err
			}
			msgIDMap[m.ID] = nm.ID
			newMsgs[i] = nm
		}

		if len(newMsgs) > 0 {
			leafID := newMsgs[len(newMsgs)-1].ID
			newChat.CurrentLeafID = &leafID
			if err := tx.Model(&model.Chat{}).Where("id = ?", newChat.ID).Update("current_leaf_id", leafID).Error; err != nil {
				return err
			}
		}

		// Copy state snapshots referenced by messages in path.
		snapIDMap := make(map[uint64]uint64)
		for i, oldMsg := range path {
			if oldMsg.StateSnapshotID == nil {
				continue
			}
			oldSnapID := *oldMsg.StateSnapshotID
			newSnapID, ok := snapIDMap[oldSnapID]
			if !ok {
				var oldSnap model.StateSnapshot
				if err := tx.First(&oldSnap, oldSnapID).Error; err != nil {
					return err
				}
				ownerNewMsgID := msgIDMap[oldSnap.MessageID]
				if ownerNewMsgID == 0 {
					ownerNewMsgID = newMsgs[i].ID
				}
				newSnap := model.StateSnapshot{
					ChatID:    newChat.ID,
					MessageID: ownerNewMsgID,
					Data:      oldSnap.Data,
				}
				if err := tx.Create(&newSnap).Error; err != nil {
					return err
				}
				newSnapID = newSnap.ID
				snapIDMap[oldSnapID] = newSnapID
			}
			if err := tx.Model(&model.Message{}).
				Where("id = ?", newMsgs[i].ID).
				Update("state_snapshot_id", newSnapID).Error; err != nil {
				return err
			}
		}

		// Copy memory versions whose AnchorMessageID falls within the copied path.
		if len(oldMsgIDs) > 0 {
			var oldMVs []model.MemoryVersion
			if err := tx.Where("chat_id = ? AND anchor_message_id IN ?", origChat.ID, oldMsgIDs).
				Order("id asc").
				Find(&oldMVs).Error; err != nil {
				return err
			}
			mvIDMap := make(map[uint64]uint64, len(oldMVs))
			for _, oldMV := range oldMVs {
				newAnchorID := msgIDMap[oldMV.AnchorMessageID]
				if newAnchorID == 0 {
					continue
				}
				newMV := model.MemoryVersion{
					ChatID:          newChat.ID,
					AnchorMessageID: newAnchorID,
					Pending:         oldMV.Pending,
					Abstract:        oldMV.Abstract,
					Profiles:        oldMV.Profiles,
					Relationships:   oldMV.Relationships,
					Timeline:        oldMV.Timeline,
					Items:           oldMV.Items,
				}
				if err := tx.Create(&newMV).Error; err != nil {
					return err
				}
				mvIDMap[oldMV.ID] = newMV.ID
			}
			for i, oldMsg := range path {
				if oldMsg.MemoryVersionID == nil {
					continue
				}
				if newMVID, ok := mvIDMap[*oldMsg.MemoryVersionID]; ok {
					if err := tx.Model(&model.Message{}).
						Where("id = ?", newMsgs[i].ID).
						Update("memory_version_id", newMVID).Error; err != nil {
						return err
					}
				}
			}
		}

		// Copy StatePatchPruneAnchor flags onto cloned messages.
		for i, oldMsg := range path {
			if !oldMsg.StatePatchPruneAnchor {
				continue
			}
			if err := tx.Model(&model.Message{}).
				Where("id = ?", newMsgs[i].ID).
				Update("state_patch_prune_anchor", true).Error; err != nil {
				return err
			}
		}

		// Copy StateSchema if present.
		var ss model.StateSchema
		if err := tx.Where("chat_id = ?", origChat.ID).First(&ss).Error; err == nil {
			if err := tx.Create(&model.StateSchema{
				ChatID: newChat.ID,
				Schema: ss.Schema.Clone(),
			}).Error; err != nil {
				return err
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		// Copy ChatLorebook bindings.
		var bindings []model.ChatLorebook
		if err := tx.Where("chat_id = ?", origChat.ID).Order("position asc, id asc").Find(&bindings).Error; err != nil {
			return err
		}
		if len(bindings) > 0 {
			copiedBindings := make([]model.ChatLorebook, len(bindings))
			for i, b := range bindings {
				copiedBindings[i] = model.ChatLorebook{
					ChatID:     newChat.ID,
					LorebookID: b.LorebookID,
					Position:   b.Position,
				}
			}
			if err := tx.Create(&copiedBindings).Error; err != nil {
				return err
			}
		}

		// Copy ChatSkill bindings.
		var skillBindings []model.ChatSkill
		if err := tx.Where("chat_id = ?", origChat.ID).Order("position asc, id asc").Find(&skillBindings).Error; err != nil {
			return err
		}
		if len(skillBindings) > 0 {
			copiedSkillBindings := make([]model.ChatSkill, len(skillBindings))
			for i, b := range skillBindings {
				copiedSkillBindings[i] = model.ChatSkill{
					ChatID:   newChat.ID,
					SkillID:  b.SkillID,
					Position: b.Position,
				}
			}
			if err := tx.Create(&copiedSkillBindings).Error; err != nil {
				return err
			}
		}

		// Copy chat-owned ScopedVariable rows (chat, wi_effects, script) if present.
		var vars []model.ScopedVariable
		if err := tx.Where("scope IN ? AND owner_id = ?", []string{"chat", "wi_effects", "script"}, origChat.ID).Order("id asc").Find(&vars).Error; err != nil {
			return err
		}
		if len(vars) > 0 {
			copiedVars := make([]model.ScopedVariable, len(vars))
			for i, v := range vars {
				copiedVars[i] = model.ScopedVariable{
					Scope:    v.Scope,
					OwnerID:  newChat.ID,
					ScopeKey: v.ScopeKey,
					Data:     v.Data,
					Revision: 1,
				}
			}
			if err := tx.Create(&copiedVars).Error; err != nil {
				return err
			}
		}

		created = &newChat
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

func branchTx(tx *gorm.DB, leafID uint64) ([]model.Message, error) {
	var reversed []model.Message
	seen := make(map[uint64]struct{})
	curID := leafID
	for {
		if _, dup := seen[curID]; dup {
			return nil, ErrCycleDetected
		}
		seen[curID] = struct{}{}

		var m model.Message
		if err := tx.First(&m, curID).Error; err != nil {
			return nil, err
		}
		reversed = append(reversed, m)
		if m.ParentID == nil {
			break
		}
		curID = *m.ParentID
	}
	slices.Reverse(reversed)
	return reversed, nil
}

func copyUint64Ptr(v *uint64) *uint64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}
