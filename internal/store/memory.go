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
