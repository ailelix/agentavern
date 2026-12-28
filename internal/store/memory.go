package store

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/model"
)

// MessageSnapshot captures the immutable fields of a message verified before committing a memory version.
type MessageSnapshot struct {
	ID       uint64
	ParentID *uint64
	Content  model.LongText
	IsHidden bool
}

// MemoryCommitCheck specifies branch and content preconditions verified in the same transaction
// that saves and links a MemoryVersion.
type MemoryCommitCheck struct {
	AnchorMsgID               uint64
	ExpectedMsgs              []MessageSnapshot
	VerifyPrevCommitted       bool
	ExpectedPrevCommittedMVID *uint64
	SourcePendingMVID         *uint64
	CheckAnchorUnlinked       bool
}

// SaveMemoryVersion inserts a new MemoryVersion snapshot.
func (s *Store) SaveMemoryVersion(ctx context.Context, mv *model.MemoryVersion) error {
	return s.db.WithContext(ctx).Create(mv).Error
}

// SaveAndLinkMemoryVersion verifies check against the chat's current active branch and, only if
// still valid, inserts mv and links AnchorMsgID.MemoryVersionID in a single transaction.
// Returns (false, nil) when the result was discarded because the chat, anchor, or summarized
// messages changed while the LLM call was in flight, leaving no orphan MemoryVersion row.
func (s *Store) SaveAndLinkMemoryVersion(ctx context.Context, mv *model.MemoryVersion, check MemoryCommitCheck) (bool, error) {
	if mv == nil {
		return false, errors.New("memory version must not be nil")
	}
	committed := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ch model.Chat
		if err := tx.First(&ch, mv.ChatID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if ch.CurrentLeafID == nil {
			return nil
		}
		branch, err := branchTx(tx, *ch.CurrentLeafID)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if len(branch) == 0 {
			return nil
		}

		idxByID := make(map[uint64]int, len(branch))
		for i, m := range branch {
			idxByID[m.ID] = i
		}
		anchorIdx, ok := idxByID[check.AnchorMsgID]
		if !ok {
			return nil
		}

		// Verify every summarized message is still present on the current branch in order,
		// with matching ParentID, Content, and IsHidden (no edits, hides, deletes, or splices).
		if len(check.ExpectedMsgs) > 0 {
			firstIdx, ok := idxByID[check.ExpectedMsgs[0].ID]
			if !ok {
				return nil
			}
			if anchorIdx-firstIdx+1 != len(check.ExpectedMsgs) {
				return nil
			}
			for i, exp := range check.ExpectedMsgs {
				cur := branch[firstIdx+i]
				if cur.ID != exp.ID ||
					!equalOptUint64(cur.ParentID, exp.ParentID) ||
					cur.Content != exp.Content ||
					cur.IsHidden != exp.IsHidden {
					return nil
				}
			}
			if firstIdx+len(check.ExpectedMsgs)-1 != anchorIdx {
				return nil
			}
		}

		// When promoting a pending memory version, ensure the source pending row still exists,
		// is still pending, and is still referenced on the current branch.
		if check.SourcePendingMVID != nil {
			var src model.MemoryVersion
			if err := tx.First(&src, *check.SourcePendingMVID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			if !src.Pending || src.ChatID != mv.ChatID {
				return nil
			}
			srcAnchorIdx, ok := idxByID[src.AnchorMessageID]
			if !ok {
				return nil
			}
			srcAnchor := branch[srcAnchorIdx]
			if srcAnchor.MemoryVersionID == nil || *srcAnchor.MemoryVersionID != src.ID {
				return nil
			}
		}

		if check.CheckAnchorUnlinked && branch[anchorIdx].MemoryVersionID != nil {
			return nil
		}

		// For committed (non-pending) writes, ensure we do not overwrite a committed version on
		// anchor or race behind a newer committed anchor written concurrently.
		if !mv.Pending {
			for i := anchorIdx; i < len(branch); i++ {
				if branch[i].MemoryVersionID == nil {
					continue
				}
				var existing model.MemoryVersion
				if err := tx.Select("id", "pending").First(&existing, *branch[i].MemoryVersionID).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						continue
					}
					return err
				}
				if !existing.Pending {
					return nil
				}
			}
			if check.VerifyPrevCommitted {
				var curPrevID *uint64
				for i := anchorIdx - 1; i >= 0; i-- {
					if branch[i].MemoryVersionID == nil {
						continue
					}
					var existing model.MemoryVersion
					if err := tx.Select("id", "pending").First(&existing, *branch[i].MemoryVersionID).Error; err != nil {
						if errors.Is(err, gorm.ErrRecordNotFound) {
							continue
						}
						return err
					}
					if !existing.Pending {
						id := existing.ID
						curPrevID = &id
						break
					}
				}
				if !equalOptUint64(curPrevID, check.ExpectedPrevCommittedMVID) {
					return nil
				}
			}
		}

		mv.ID = 0
		mv.AnchorMessageID = check.AnchorMsgID
		if err := tx.Create(mv).Error; err != nil {
			return err
		}
		res := tx.Model(&model.Message{}).
			Where("id = ? AND chat_id = ?", check.AnchorMsgID, mv.ChatID).
			Update("memory_version_id", mv.ID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrMemoryStale
		}
		committed = true
		return nil
	})
	if errors.Is(err, ErrMemoryStale) {
		return false, nil
	}
	return committed, err
}

func equalOptUint64(a, b *uint64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

// MarkStatePatchPruneAnchor marks msgID as a state_patch prune boundary on chatID's active branch.
// It verifies inside the transaction that msgID is still on chat.CurrentLeafID's active branch.
// Returns (false, nil) if the chat or message is no longer on the active branch.
func (s *Store) MarkStatePatchPruneAnchor(ctx context.Context, chatID, msgID uint64) (bool, error) {
	if msgID == 0 {
		return false, nil
	}
	marked := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ch model.Chat
		if err := tx.First(&ch, chatID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if ch.CurrentLeafID == nil {
			return nil
		}
		branch, err := branchTx(tx, *ch.CurrentLeafID)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		onBranch := false
		for _, m := range branch {
			if m.ID == msgID {
				onBranch = true
				break
			}
		}
		if !onBranch {
			return nil
		}
		res := tx.Model(&model.Message{}).
			Where("id = ? AND chat_id = ?", msgID, chatID).
			Update("state_patch_prune_anchor", true)
		if res.Error != nil {
			return res.Error
		}
		marked = res.RowsAffected == 1
		return nil
	})
	return marked, err
}

// ListCommittedMemoriesOnBranch returns all non-Pending MemoryVersions anchored on messages
// along branch, ordered oldest -> newest (matching anchor order).
func (s *Store) ListCommittedMemoriesOnBranch(ctx context.Context, branch []model.Message) ([]*model.MemoryVersion, error) {
	if len(branch) == 0 {
		return nil, nil
	}
	ids := make([]uint64, 0, len(branch))
	seen := make(map[uint64]struct{}, len(branch))
	for _, m := range branch {
		if m.MemoryVersionID == nil || *m.MemoryVersionID == 0 {
			continue
		}
		id := *m.MemoryVersionID
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, nil
	}

	var rows []model.MemoryVersion
	if err := s.db.WithContext(ctx).
		Where("id IN ? AND pending = ?", ids, false).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	byID := make(map[uint64]*model.MemoryVersion, len(rows))
	for i := range rows {
		r := rows[i]
		byID[r.ID] = &r
	}
	out := make([]*model.MemoryVersion, 0, len(byID))
	emitted := make(map[uint64]struct{}, len(byID))
	for _, m := range branch {
		if m.MemoryVersionID == nil {
			continue
		}
		id := *m.MemoryVersionID
		if _, done := emitted[id]; done {
			continue
		}
		if mv, ok := byID[id]; ok {
			emitted[id] = struct{}{}
			out = append(out, mv)
		}
	}
	return out, nil
}

// LatestMemoryOnBranch walks backwards from leafID along ParentID until it finds a non-Pending MemoryVersion.
// Returns ErrMessageNotFound if leafID or any ancestor message does not exist, and gorm.ErrRecordNotFound
// when the full branch exists but has no committed MemoryVersion.
func (s *Store) LatestMemoryOnBranch(ctx context.Context, leafID uint64) (*model.MemoryVersion, error) {
	return s.latestMemoryOnBranch(ctx, leafID, false)
}

// LatestAnyMemoryOnBranch walks backwards from leafID along ParentID until it finds any MemoryVersion,
// including Pending incremental versions.
// Returns ErrMessageNotFound if leafID or any ancestor message does not exist, and gorm.ErrRecordNotFound
// when the full branch exists but has no MemoryVersion.
func (s *Store) LatestAnyMemoryOnBranch(ctx context.Context, leafID uint64) (*model.MemoryVersion, error) {
	return s.latestMemoryOnBranch(ctx, leafID, true)
}

func (s *Store) latestMemoryOnBranch(ctx context.Context, leafID uint64, includePending bool) (*model.MemoryVersion, error) {
	db := s.db.WithContext(ctx)
	seen := make(map[uint64]struct{})

	curID := leafID
	for {
		if _, dup := seen[curID]; dup {
			return nil, ErrCycleDetected
		}
		seen[curID] = struct{}{}

		var m model.Message
		if err := db.Select("id", "parent_id", "memory_version_id").First(&m, curID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, fmt.Errorf("%w: message %d", ErrMessageNotFound, curID)
			}
			return nil, err
		}
		if m.MemoryVersionID != nil {
			var mv model.MemoryVersion
			if err := db.First(&mv, *m.MemoryVersionID).Error; err != nil {
				return nil, err
			}
			if includePending || !mv.Pending {
				return &mv, nil
			}
		}
		if m.ParentID == nil {
			break
		}
		curID = *m.ParentID
	}

	return nil, gorm.ErrRecordNotFound
}

// InvalidateBranchMemoriesFrom edits branch memory versions starting at branch[editIdx:]:
// any MemoryVersion anchored at or after branch[editIdx] (plus any Pending version on the branch)
// is unlinked from the branch and deleted when its anchor/version is not shared with other branches.
// Returns true if any memory version was invalidated and compaction should be re-evaluated.
func (s *Store) InvalidateBranchMemoriesFrom(ctx context.Context, chatID uint64, branch []model.Message, editIdx int) (bool, error) {
	if editIdx < 0 || editIdx >= len(branch) {
		return false, nil
	}
	var invalidated bool
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var txErr error
		invalidated, txErr = invalidateBranchMemoriesFromTx(tx, chatID, branch, editIdx)
		return txErr
	})
	return invalidated, err
}

func invalidateBranchMemoriesFromTx(tx *gorm.DB, chatID uint64, branch []model.Message, editIdx int) (bool, error) {
	if editIdx < 0 || editIdx >= len(branch) {
		return false, nil
	}

	branchIDs := make([]uint64, len(branch))
	for i, m := range branch {
		branchIDs[i] = m.ID
	}

	affectedIDs := make([]uint64, 0, len(branch)-editIdx)
	affectedSet := make(map[uint64]bool, len(branch)-editIdx)
	for _, m := range branch[editIdx:] {
		affectedIDs = append(affectedIDs, m.ID)
		affectedSet[m.ID] = true
	}

	// Find all MemoryVersions anchored on branch[editIdx:] as well as any Pending versions on branch.
	var candidates []model.MemoryVersion
	if err := tx.Where("chat_id = ? AND (anchor_message_id IN ? OR (anchor_message_id IN ? AND pending = ?))",
		chatID, affectedIDs, branchIDs, true).
		Find(&candidates).Error; err != nil {
		return false, err
	}

	// Also gather any MemoryVersionIDs directly linked on branch[editIdx:] or Pending on branch.
	linkedToClear := make(map[uint64]bool)
	mvIDs := make(map[uint64]bool)
	for _, mv := range candidates {
		mvIDs[mv.ID] = true
		if affectedSet[mv.AnchorMessageID] || mv.Pending {
			linkedToClear[mv.AnchorMessageID] = true
		}
	}
	for _, m := range branch[editIdx:] {
		if m.MemoryVersionID != nil {
			linkedToClear[m.ID] = true
			mvIDs[*m.MemoryVersionID] = true
		}
	}
	for _, m := range branch[:editIdx] {
		if m.MemoryVersionID != nil && mvIDs[*m.MemoryVersionID] {
			linkedToClear[m.ID] = true
		}
	}

	if len(linkedToClear) == 0 && len(mvIDs) == 0 {
		return false, nil
	}

	clearMsgIDs := make([]uint64, 0, len(linkedToClear))
	for id := range linkedToClear {
		clearMsgIDs = append(clearMsgIDs, id)
	}
	if len(clearMsgIDs) > 0 {
		if err := tx.Model(&model.Message{}).
			Where("chat_id = ? AND id IN ?", chatID, clearMsgIDs).
			Update("memory_version_id", nil).Error; err != nil {
			return false, err
		}
	}

	// Delete each candidate MemoryVersion only when its anchor has no branches outside branchIDs
	// and no remaining message references it.
	for _, mv := range candidates {
		var outsideChildren int64
		if err := tx.Model(&model.Message{}).
			Where("chat_id = ? AND parent_id = ? AND id NOT IN ?", chatID, mv.AnchorMessageID, branchIDs).
			Count(&outsideChildren).Error; err != nil {
			return false, err
		}
		var refCount int64
		if err := tx.Model(&model.Message{}).
			Where("chat_id = ? AND memory_version_id = ?", chatID, mv.ID).
			Count(&refCount).Error; err != nil {
			return false, err
		}
		if outsideChildren == 0 && refCount == 0 {
			if err := tx.Delete(&model.MemoryVersion{}, mv.ID).Error; err != nil {
				return false, err
			}
		}
	}
	return true, nil
}
