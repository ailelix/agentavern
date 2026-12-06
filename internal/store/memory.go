package store

import (
	"context"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/model"
)

// SaveMemoryVersion inserts a new MemoryVersion snapshot.
func (s *Store) SaveMemoryVersion(ctx context.Context, mv *model.MemoryVersion) error {
	return s.db.WithContext(ctx).Create(mv).Error
}

// LatestMemoryOnBranch walks backwards from leafID along ParentID until it finds a non-Pending MemoryVersion.
func (s *Store) LatestMemoryOnBranch(ctx context.Context, leafID uint64) (*model.MemoryVersion, error) {
	return s.latestMemoryOnBranch(ctx, leafID, false)
}

// LatestAnyMemoryOnBranch walks backwards from leafID along ParentID until it finds any MemoryVersion,
// including Pending incremental versions.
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

	branchIDs := make([]uint64, len(branch))
	branchSet := make(map[uint64]bool, len(branch))
	for i, m := range branch {
		branchIDs[i] = m.ID
		branchSet[m.ID] = true
	}

	affectedIDs := make([]uint64, 0, len(branch)-editIdx)
	affectedSet := make(map[uint64]bool, len(branch)-editIdx)
	for _, m := range branch[editIdx:] {
		affectedIDs = append(affectedIDs, m.ID)
		affectedSet[m.ID] = true
	}

	var invalidated bool
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Find all MemoryVersions anchored on branch[editIdx:] as well as any Pending versions on branch.
		var candidates []model.MemoryVersion
		if err := tx.Where("chat_id = ? AND (anchor_message_id IN ? OR (anchor_message_id IN ? AND pending = ?))",
			chatID, affectedIDs, branchIDs, true).
			Find(&candidates).Error; err != nil {
			return err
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
			return nil
		}
		invalidated = true

		clearMsgIDs := make([]uint64, 0, len(linkedToClear))
		for id := range linkedToClear {
			clearMsgIDs = append(clearMsgIDs, id)
		}
		if len(clearMsgIDs) > 0 {
			if err := tx.Model(&model.Message{}).
				Where("chat_id = ? AND id IN ?", chatID, clearMsgIDs).
				Update("memory_version_id", nil).Error; err != nil {
				return err
			}
		}

		// Delete each candidate MemoryVersion only when its anchor has no branches outside branchSet
		// and no remaining message references it.
		for _, mv := range candidates {
			var outsideChildren int64
			if err := tx.Model(&model.Message{}).
				Where("chat_id = ? AND parent_id = ? AND id NOT IN ?", chatID, mv.AnchorMessageID, branchIDs).
				Count(&outsideChildren).Error; err != nil {
				return err
			}
			var refCount int64
			if err := tx.Model(&model.Message{}).
				Where("chat_id = ? AND memory_version_id = ?", chatID, mv.ID).
				Count(&refCount).Error; err != nil {
				return err
			}
			if outsideChildren == 0 && refCount == 0 {
				if err := tx.Delete(&model.MemoryVersion{}, mv.ID).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	return invalidated, err
}
