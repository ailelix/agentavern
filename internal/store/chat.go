package store

import (
	"context"
	"fmt"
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

// UpdateMessageMeta updates any combination of Content, IsHidden, and Extra on msgID inside a transaction.
// When isHidden is non-nil, the new flag is synchronized to every sibling message sharing the same
// chat_id and parent_id (i.e., the entire swipe group on that floor).
func (s *Store) UpdateMessageMeta(ctx context.Context, msgID uint64, content *model.LongText, isHidden *bool, extra *model.LongText) (*model.Message, error) {
	var updated model.Message
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var msg model.Message
		if err := tx.First(&msg, msgID).Error; err != nil {
			return err
		}

		msgUpdates := make(map[string]any)
		if content != nil {
			msgUpdates["content"] = *content
		}
		if extra != nil {
			msgUpdates["extra"] = *extra
		}
		if len(msgUpdates) > 0 {
			if err := tx.Model(&model.Message{}).Where("id = ?", msgID).Updates(msgUpdates).Error; err != nil {
				return err
			}
		}

		if isHidden != nil {
			sibQ := tx.Model(&model.Message{}).Where("chat_id = ?", msg.ChatID)
			if msg.ParentID == nil {
				sibQ = sibQ.Where("parent_id IS NULL")
			} else {
				sibQ = sibQ.Where("parent_id = ?", *msg.ParentID)
			}
			if err := sibQ.Update("is_hidden", *isHidden).Error; err != nil {
				return err
			}
		}

		return tx.First(&updated, msgID).Error
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

func verifyBranchLeafTx(tx *gorm.DB, chatID, leafID uint64) (*model.Chat, []model.Message, error) {
	var chat model.Chat
	if err := tx.First(&chat, chatID).Error; err != nil {
		return nil, nil, err
	}
	if chat.CurrentLeafID == nil || *chat.CurrentLeafID != leafID {
		return nil, nil, ErrBranchConflict
	}
	branch, err := branchTx(tx, leafID)
	if err != nil {
		return nil, nil, err
	}
	if len(branch) == 0 || branch[len(branch)-1].ChatID != chatID {
		return nil, nil, ErrBranchConflict
	}
	return &chat, branch, nil
}

// SpliceOutMessages removes the specified floors (and their swipe siblings) from the active branch
// while preserving descendants by reparenting them to the deleted floor's parent.
// Floor 0 cannot be deleted. StateSnapshot rows still referenced by surviving messages are reassigned
// so StateSnapshotID references never dangle. Memories are invalidated from the earliest affected floor.
func (s *Store) SpliceOutMessages(ctx context.Context, chatID uint64, leafID uint64, floors []int) (deletedFloors []int, newLeafID *uint64, err error) {
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		chat, branch, err := verifyBranchLeafTx(tx, chatID, leafID)
		if err != nil {
			return err
		}
		if len(floors) == 0 {
			newLeafID = copyUint64Ptr(chat.CurrentLeafID)
			return nil
		}

		// Deduplicate and sort ascending; reject floor 0 or out-of-range floors.
		seen := make(map[int]struct{}, len(floors))
		uniq := make([]int, 0, len(floors))
		for _, f := range floors {
			if f == 0 {
				return fmt.Errorf("cannot delete floor 0")
			}
			if f < 0 || f >= len(branch) {
				return fmt.Errorf("floor %d out of range [1, %d]", f, len(branch)-1)
			}
			if _, ok := seen[f]; !ok {
				seen[f] = struct{}{}
				uniq = append(uniq, f)
			}
		}
		slices.Sort(uniq)
		deletedFloors = uniq

		// Invalidate memories on the original active branch from the earliest affected floor.
		if _, err := invalidateBranchMemoriesFromTx(tx, chatID, branch, uniq[0]); err != nil {
			return err
		}

		// Determine surviving leaf (highest non-deleted floor; floor 0 always survives).
		var survivingLeaf uint64
		for i := len(branch) - 1; i >= 0; i-- {
			if _, del := seen[i]; !del {
				survivingLeaf = branch[i].ID
				break
			}
		}

		// Track all deleted message IDs across all deleted floors (active node + swipe siblings).
		allDeletedIDs := make([]uint64, 0, len(uniq))
		allDeletedSet := make(map[uint64]struct{}, len(uniq))
		// Process floors in descending order so reparenting a lower floor naturally moves
		// descendants already reparented from higher deleted floors.
		for idx := len(uniq) - 1; idx >= 0; idx-- {
			f := uniq[idx]
			target := branch[f]
			if target.ParentID == nil {
				return fmt.Errorf("cannot delete root message at floor %d", f)
			}
			parentID := *target.ParentID

			// Find all siblings on this floor (same chat_id and parent_id).
			var floorIDs []uint64
			if err := tx.Model(&model.Message{}).
				Where("chat_id = ? AND parent_id = ?", chatID, parentID).
				Pluck("id", &floorIDs).Error; err != nil {
				return err
			}
			if len(floorIDs) == 0 {
				floorIDs = []uint64{target.ID}
			}
			for _, id := range floorIDs {
				if _, ok := allDeletedSet[id]; !ok {
					allDeletedSet[id] = struct{}{}
					allDeletedIDs = append(allDeletedIDs, id)
				}
			}

			// Reparent all children of every node on this floor to parentID so no branch dangles.
			if err := tx.Model(&model.Message{}).
				Where("chat_id = ? AND parent_id IN ?", chatID, floorIDs).
				Update("parent_id", parentID).Error; err != nil {
				return err
			}
		}

		// Clean up AgentRuns owned by deleted messages.
		if err := tx.Where("chat_id = ? AND message_id IN ?", chatID, allDeletedIDs).
			Delete(&model.AgentRun{}).Error; err != nil {
			return err
		}

		// Protect StateSnapshot rows referenced by any surviving message: reassign MessageID instead
		// of deleting the snapshot so no surviving StateSnapshotID ever dangles. Delete unreferenced
		// snapshots whose owners are being deleted.
		var ownedSnaps []model.StateSnapshot
		if err := tx.Where("chat_id = ? AND message_id IN ?", chatID, allDeletedIDs).
			Order("id asc").
			Find(&ownedSnaps).Error; err != nil {
			return err
		}
		for _, snap := range ownedSnaps {
			var refs []uint64
			if err := tx.Model(&model.Message{}).
				Where("chat_id = ? AND id NOT IN ? AND state_snapshot_id = ?", chatID, allDeletedIDs, snap.ID).
				Order("id asc").
				Pluck("id", &refs).Error; err != nil {
				return err
			}
			if len(refs) > 0 {
				// Reassign ownership to a live message that references this snapshot.
				newOwner := refs[0]
				if err := tx.Model(&model.StateSnapshot{}).
					Where("id = ?", snap.ID).
					Update("message_id", newOwner).Error; err != nil {
					return err
				}
			} else {
				if err := tx.Delete(&model.StateSnapshot{}, snap.ID).Error; err != nil {
					return err
				}
			}
		}

		// Protect MemoryVersion rows still referenced by any surviving message.
		var ownedMVs []model.MemoryVersion
		if err := tx.Where("chat_id = ? AND anchor_message_id IN ?", chatID, allDeletedIDs).
			Order("id asc").
			Find(&ownedMVs).Error; err != nil {
			return err
		}
		for _, mv := range ownedMVs {
			var refs []uint64
			if err := tx.Model(&model.Message{}).
				Where("chat_id = ? AND id NOT IN ? AND memory_version_id = ?", chatID, allDeletedIDs, mv.ID).
				Order("id asc").
				Pluck("id", &refs).Error; err != nil {
				return err
			}
			if len(refs) > 0 {
				if err := tx.Model(&model.MemoryVersion{}).
					Where("id = ?", mv.ID).
					Update("anchor_message_id", refs[0]).Error; err != nil {
					return err
				}
			} else {
				if err := tx.Delete(&model.MemoryVersion{}, mv.ID).Error; err != nil {
					return err
				}
			}
		}

		// Delete all spliced-out message rows.
		if err := tx.Where("chat_id = ? AND id IN ?", chatID, allDeletedIDs).
			Delete(&model.Message{}).Error; err != nil {
			return err
		}

		// Update current_leaf_id if the active leaf was removed.
		if survivingLeaf != leafID {
			if err := tx.Model(&model.Chat{}).
				Where("id = ?", chatID).
				Update("current_leaf_id", survivingLeaf).Error; err != nil {
				return err
			}
		}
		newLeafID = &survivingLeaf
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return deletedFloors, newLeafID, nil
}

// InsertMessageAt inserts msg at the given floor index in [1, len(branch)] on the active branch.
// Inserting before floor 0 is rejected. When inserting in the middle (floor < len(branch)),
// all existing children (entire swipe group) of branch[floor-1] are reparented under the new node,
// the new node inherits the nearest non-nil StateSnapshotID from branch[:floor], memories are
// invalidated from floor, and chat.CurrentLeafID stays pointing at leafID.
func (s *Store) InsertMessageAt(ctx context.Context, chatID uint64, leafID uint64, floor int, msg *model.Message) (*model.Message, error) {
	if msg == nil {
		return nil, fmt.Errorf("message must not be nil")
	}
	var created model.Message
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, branch, err := verifyBranchLeafTx(tx, chatID, leafID)
		if err != nil {
			return err
		}
		if floor < 1 || floor > len(branch) {
			return fmt.Errorf("insert floor %d out of range [1, %d]", floor, len(branch))
		}

		parentID := branch[floor-1].ID
		var inheritedSnap *uint64
		for i := floor - 1; i >= 0; i-- {
			if branch[i].StateSnapshotID != nil {
				inheritedSnap = copyUint64Ptr(branch[i].StateSnapshotID)
				break
			}
		}

		created = *msg
		created.ID = 0
		created.ChatID = chatID
		created.ParentID = &parentID
		if created.Status == "" {
			created.Status = "committed"
		}
		if created.StateSnapshotID == nil && inheritedSnap != nil {
			created.StateSnapshotID = inheritedSnap
		}

		if floor < len(branch) {
			if _, err := invalidateBranchMemoriesFromTx(tx, chatID, branch, floor); err != nil {
				return err
			}
		}

		if err := tx.Create(&created).Error; err != nil {
			return err
		}

		if floor < len(branch) {
			// Reparent the entire swipe group previously under parentID to the new message.
			if err := tx.Model(&model.Message{}).
				Where("chat_id = ? AND parent_id = ? AND id != ?", chatID, parentID, created.ID).
				Update("parent_id", created.ID).Error; err != nil {
				return err
			}
			return nil
		}

		return tx.Model(&model.Chat{}).
			Where("id = ?", chatID).
			Update("current_leaf_id", created.ID).Error
	})
	if err != nil {
		return nil, err
	}
	return &created, nil
}

// RotateMessages rotates floors [begin, end) on the active branch so that [middle, end) precedes
// [begin, middle). Entire swipe sibling groups are reparented without swapping message content,
// preserving every row's ID, StateSnapshotID, CompatVars, Extra, and AgentRun associations.
// Floor 0 is protected: 1 <= begin < middle < end <= len(branch).
func (s *Store) RotateMessages(ctx context.Context, chatID uint64, leafID uint64, begin, middle, end int) (newLeafID uint64, err error) {
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, branch, err := verifyBranchLeafTx(tx, chatID, leafID)
		if err != nil {
			return err
		}
		if begin < 1 || begin >= middle || middle >= end || end > len(branch) {
			return fmt.Errorf("invalid rotate range [%d, %d, %d) for branch length %d", begin, middle, end, len(branch))
		}

		if _, err := invalidateBranchMemoriesFromTx(tx, chatID, branch, begin); err != nil {
			return err
		}

		// Snapshot all sibling IDs for each floor in [begin, end) and for children after end-1.
		groups := make([][]uint64, end-begin)
		for i := begin; i < end; i++ {
			var ids []uint64
			if err := tx.Model(&model.Message{}).
				Where("chat_id = ? AND parent_id = ?", chatID, branch[i-1].ID).
				Order("id asc").
				Pluck("id", &ids).Error; err != nil {
				return err
			}
			groups[i-begin] = ids
		}
		var afterIDs []uint64
		if err := tx.Model(&model.Message{}).
			Where("chat_id = ? AND parent_id = ?", chatID, branch[end-1].ID).
			Order("id asc").
			Pluck("id", &afterIDs).Error; err != nil {
			return err
		}

		newOrder := make([]int, 0, end-begin)
		for i := middle; i < end; i++ {
			newOrder = append(newOrder, i)
		}
		for i := begin; i < middle; i++ {
			newOrder = append(newOrder, i)
		}

		for k, floorIdx := range newOrder {
			var newParentID uint64
			if k == 0 {
				newParentID = branch[begin-1].ID
			} else {
				newParentID = branch[newOrder[k-1]].ID
			}
			ids := groups[floorIdx-begin]
			if len(ids) == 0 {
				continue
			}
			if err := tx.Model(&model.Message{}).
				Where("chat_id = ? AND id IN ?", chatID, ids).
				Update("parent_id", newParentID).Error; err != nil {
				return err
			}
		}

		lastRotatedID := branch[newOrder[len(newOrder)-1]].ID
		if len(afterIDs) > 0 {
			if err := tx.Model(&model.Message{}).
				Where("chat_id = ? AND id IN ?", chatID, afterIDs).
				Update("parent_id", lastRotatedID).Error; err != nil {
				return err
			}
		}

		if end == len(branch) {
			newLeafID = lastRotatedID
			return tx.Model(&model.Chat{}).
				Where("id = ?", chatID).
				Update("current_leaf_id", newLeafID).Error
		}
		newLeafID = leafID
		return nil
	})
	if err != nil {
		return 0, err
	}
	return newLeafID, nil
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
