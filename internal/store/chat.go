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
