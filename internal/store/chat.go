package store

import (
	"context"
	"slices"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/model"
)

// CreateChat creates a new chat session.
func (s *Store) CreateChat(ctx context.Context, chat *model.Chat) error {
	return s.db.WithContext(ctx).Create(chat).Error
}

// GetChat loads a chat by ID.
func (s *Store) GetChat(ctx context.Context, id uint64) (*model.Chat, error) {
	var chat model.Chat
	if err := s.db.WithContext(ctx).First(&chat, id).Error; err != nil {
		return nil, err
	}
	return &chat, nil
}

// GetMessage loads a message by ID.
func (s *Store) GetMessage(ctx context.Context, id uint64) (*model.Message, error) {
	var m model.Message
	if err := s.db.WithContext(ctx).First(&m, id).Error; err != nil {
		return nil, err
	}
	return &m, nil
}

// AppendMessage inserts a message and updates its chat's CurrentLeafID to the new message.
func (s *Store) AppendMessage(ctx context.Context, m *model.Message) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(m).Error; err != nil {
			return err
		}
		return tx.Model(&model.Chat{}).
			Where("id = ?", m.ChatID).
			Update("current_leaf_id", m.ID).Error
	})
}

// Children returns all direct child messages (swipes) under parentID in ascending ID order.
func (s *Store) Children(ctx context.Context, parentID *uint64, chatID uint64) ([]model.Message, error) {
	var msgs []model.Message
	q := s.db.WithContext(ctx).Where("chat_id = ?", chatID)
	if parentID == nil {
		q = q.Where("parent_id IS NULL")
	} else {
		q = q.Where("parent_id = ?", *parentID)
	}
	if err := q.Order("id asc").Find(&msgs).Error; err != nil {
		return nil, err
	}
	return msgs, nil
}

// ChildrenByParents batch-loads all direct child messages for the given parent IDs in chatID.
// A nil parentID is mapped to key 0 in the returned map. Each slice is ordered by ascending ID.
func (s *Store) ChildrenByParents(ctx context.Context, chatID uint64, parentIDs []*uint64) (map[uint64][]model.Message, error) {
	out := make(map[uint64][]model.Message, len(parentIDs))
	if len(parentIDs) == 0 {
		return out, nil
	}
	hasNil := false
	seen := make(map[uint64]struct{}, len(parentIDs))
	nonNil := make([]uint64, 0, len(parentIDs))
	for _, p := range parentIDs {
		if p == nil {
			hasNil = true
			continue
		}
		if _, ok := seen[*p]; !ok {
			seen[*p] = struct{}{}
			nonNil = append(nonNil, *p)
		}
	}
	q := s.db.WithContext(ctx).Where("chat_id = ?", chatID)
	switch {
	case hasNil && len(nonNil) > 0:
		q = q.Where("parent_id IS NULL OR parent_id IN ?", nonNil)
	case hasNil:
		q = q.Where("parent_id IS NULL")
	default:
		q = q.Where("parent_id IN ?", nonNil)
	}
	var msgs []model.Message
	if err := q.Order("id asc").Find(&msgs).Error; err != nil {
		return nil, err
	}
	for _, m := range msgs {
		var key uint64
		if m.ParentID != nil {
			key = *m.ParentID
		}
		out[key] = append(out[key], m)
	}
	return out, nil
}

// Branch walks ParentID links from leafID up to the root and returns the path in root-to-leaf order.
func (s *Store) Branch(ctx context.Context, leafID uint64) ([]model.Message, error) {
	db := s.db.WithContext(ctx)
	var reversed []model.Message
	seen := make(map[uint64]struct{})

	curID := leafID
	for {
		if _, dup := seen[curID]; dup {
			return nil, ErrCycleDetected
		}
		seen[curID] = struct{}{}

		var m model.Message
		if err := db.First(&m, curID).Error; err != nil {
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

// SetCurrentLeaf switches the active branch leaf of a chat.
func (s *Store) SetCurrentLeaf(ctx context.Context, chatID uint64, leafID *uint64) error {
	return s.db.WithContext(ctx).
		Model(&model.Chat{}).
		Where("id = ?", chatID).
		Update("current_leaf_id", leafID).Error
}

// UpdateMessageContent updates a message's Content in place without creating a swipe.
func (s *Store) UpdateMessageContent(ctx context.Context, messageID uint64, content model.LongText) error {
	return s.db.WithContext(ctx).
		Model(&model.Message{}).
		Where("id = ?", messageID).
		Update("content", content).Error
}

// UpdateMessageSnapshot updates a message's StateSnapshotID.
func (s *Store) UpdateMessageSnapshot(ctx context.Context, messageID uint64, snapshotID *uint64) error {
	return s.db.WithContext(ctx).
		Model(&model.Message{}).
		Where("id = ?", messageID).
		Update("state_snapshot_id", snapshotID).Error
}

// UpdateMessageMemoryVersion updates a message's MemoryVersionID.
func (s *Store) UpdateMessageMemoryVersion(ctx context.Context, messageID uint64, mvID *uint64) error {
	return s.db.WithContext(ctx).
		Model(&model.Message{}).
		Where("id = ?", messageID).
		Update("memory_version_id", mvID).Error
}

// ListChatsByCharacter returns all chats for characterID ordered by latest update first.
func (s *Store) ListChatsByCharacter(ctx context.Context, characterID uint64) ([]model.Chat, error) {
	var chats []model.Chat
	if err := s.db.WithContext(ctx).
		Where("character_id = ?", characterID).
		Order("updated_at desc, id desc").
		Find(&chats).Error; err != nil {
		return nil, err
	}
	return chats, nil
}

// UpdateChatTitle updates a chat's title.
func (s *Store) UpdateChatTitle(ctx context.Context, chatID uint64, title string) error {
	return s.db.WithContext(ctx).
		Model(&model.Chat{}).
		Where("id = ?", chatID).
		Update("title", title).Error
}

// ChatPatch specifies partial updates to a Chat's metadata.
type ChatPatch struct {
	Title          *string
	PersonaID      *uint64
	ClearPersonaID bool
	ProfileID      *uint64
	ClearProfileID bool
}

// UpdateChat updates a chat's title, persona_id, and/or profile_id.
func (s *Store) UpdateChat(ctx context.Context, chatID uint64, patch ChatPatch) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ch model.Chat
		if err := tx.First(&ch, chatID).Error; err != nil {
			return err
		}
		if patch.Title != nil {
			ch.Title = *patch.Title
		}
		if patch.ClearPersonaID {
			ch.PersonaID = nil
		} else if patch.PersonaID != nil {
			v := *patch.PersonaID
			ch.PersonaID = &v
		}
		if patch.ClearProfileID {
			ch.ProfileID = nil
		} else if patch.ProfileID != nil {
			v := *patch.ProfileID
			ch.ProfileID = &v
		}
		return tx.Save(&ch).Error
	})
}

// DeleteChat removes a chat and all of its messages, state, memory, agent runs, and variables.
func (s *Store) DeleteChat(ctx context.Context, chatID uint64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, m := range []any{
			&model.Message{},
			&model.StateSchema{},
			&model.StateSnapshot{},
			&model.MemoryVersion{},
			&model.AgentRun{},
		} {
			if err := tx.Where("chat_id = ?", chatID).Delete(m).Error; err != nil {
				return err
			}
		}
		if err := tx.Where("chat_id = ?", chatID).Delete(&model.ChatLorebook{}).Error; err != nil {
			return err
		}
		if err := tx.Where("chat_id = ?", chatID).Delete(&model.ChatSkill{}).Error; err != nil {
			return err
		}
		if err := tx.Where("scope IN ? AND owner_id = ?", []string{"chat", "wi_effects", "script"}, chatID).Delete(&model.ScopedVariable{}).Error; err != nil {
			return err
		}
		if err := tx.Where("scope = ? AND owner_id = ?", "chat", chatID).Delete(&model.VariableBag{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Chat{}, chatID).Error
	})
}

// DescendToLatestLeaf walks down from startMsgID picking the child with the largest ID at each level.
func (s *Store) DescendToLatestLeaf(ctx context.Context, chatID, startMsgID uint64) (uint64, error) {
	cur := startMsgID
	for {
		children, err := s.Children(ctx, &cur, chatID)
		if err != nil {
			return 0, err
		}
		if len(children) == 0 {
			return cur, nil
		}
		cur = children[len(children)-1].ID
	}
}

// DeleteMessageSubtree deletes rootMsgID and all its descendants along with owned snapshots,
// memory versions, and agent runs, returning the deleted message IDs and the resulting current_leaf_id.
func (s *Store) DeleteMessageSubtree(ctx context.Context, msg *model.Message) ([]uint64, *uint64, error) {
	var deletedIDs []uint64
	var nextLeaf *uint64

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var allMsgs []model.Message
		if err := tx.Select("id", "parent_id").Where("chat_id = ?", msg.ChatID).Find(&allMsgs).Error; err != nil {
			return err
		}
		childrenMap := make(map[uint64][]uint64, len(allMsgs))
		for _, m := range allMsgs {
			if m.ParentID != nil {
				childrenMap[*m.ParentID] = append(childrenMap[*m.ParentID], m.ID)
			}
		}

		queue := []uint64{msg.ID}
		subtreeSet := map[uint64]bool{msg.ID: true}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			deletedIDs = append(deletedIDs, cur)
			for _, childID := range childrenMap[cur] {
				if !subtreeSet[childID] {
					subtreeSet[childID] = true
					queue = append(queue, childID)
				}
			}
		}

		var chat model.Chat
		if err := tx.First(&chat, msg.ChatID).Error; err != nil {
			return err
		}
		nextLeaf = chat.CurrentLeafID
		if chat.CurrentLeafID != nil && subtreeSet[*chat.CurrentLeafID] {
			nextLeaf = msg.ParentID
			if err := tx.Model(&model.Chat{}).Where("id = ?", msg.ChatID).Update("current_leaf_id", nextLeaf).Error; err != nil {
				return err
			}
		}

		if err := tx.Where("chat_id = ? AND message_id IN ?", msg.ChatID, deletedIDs).Delete(&model.AgentRun{}).Error; err != nil {
			return err
		}

		var survivingSnapIDs []uint64
		if err := tx.Model(&model.Message{}).
			Where("chat_id = ? AND id NOT IN ? AND state_snapshot_id IS NOT NULL", msg.ChatID, deletedIDs).
			Pluck("state_snapshot_id", &survivingSnapIDs).Error; err != nil {
			return err
		}
		snapDel := tx.Where("chat_id = ? AND message_id IN ?", msg.ChatID, deletedIDs)
		if len(survivingSnapIDs) > 0 {
			snapDel = snapDel.Where("id NOT IN ?", survivingSnapIDs)
		}
		if err := snapDel.Delete(&model.StateSnapshot{}).Error; err != nil {
			return err
		}

		var survivingMVIDs []uint64
		if err := tx.Model(&model.Message{}).
			Where("chat_id = ? AND id NOT IN ? AND memory_version_id IS NOT NULL", msg.ChatID, deletedIDs).
			Pluck("memory_version_id", &survivingMVIDs).Error; err != nil {
			return err
		}
		mvDel := tx.Where("chat_id = ? AND anchor_message_id IN ?", msg.ChatID, deletedIDs)
		if len(survivingMVIDs) > 0 {
			mvDel = mvDel.Where("id NOT IN ?", survivingMVIDs)
		}
		if err := mvDel.Delete(&model.MemoryVersion{}).Error; err != nil {
			return err
		}

		return tx.Where("chat_id = ? AND id IN ?", msg.ChatID, deletedIDs).Delete(&model.Message{}).Error
	})
	if err != nil {
		return nil, nil, err
	}
	return deletedIDs, nextLeaf, nil
}
