package store

import (
	"context"
	"encoding/json"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ailelix/AgenTavern/internal/model"
)

// SaveStateTemplate upserts the StateTemplate for a character.
func (s *Store) SaveStateTemplate(ctx context.Context, tpl *model.StateTemplate) error {
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "character_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"schema", "initial", "greeting_overrides", "updated_at"}),
	}).Create(tpl).Error
}

// GetStateTemplate loads the StateTemplate for characterID.
func (s *Store) GetStateTemplate(ctx context.Context, characterID uint64) (*model.StateTemplate, error) {
	var tpl model.StateTemplate
	if err := s.db.WithContext(ctx).Where("character_id = ?", characterID).First(&tpl).Error; err != nil {
		return nil, err
	}
	return &tpl, nil
}

// SaveStateSchema upserts the StateSchema for a chat.
func (s *Store) SaveStateSchema(ctx context.Context, ss *model.StateSchema) error {
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "chat_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"schema", "updated_at"}),
	}).Create(ss).Error
}

// GetStateSchema loads the StateSchema for chatID.
func (s *Store) GetStateSchema(ctx context.Context, chatID uint64) (*model.StateSchema, error) {
	var ss model.StateSchema
	if err := s.db.WithContext(ctx).Where("chat_id = ?", chatID).First(&ss).Error; err != nil {
		return nil, err
	}
	return &ss, nil
}

// SaveSnapshot creates a StateSnapshot record.
func (s *Store) SaveSnapshot(ctx context.Context, snap *model.StateSnapshot) error {
	return s.db.WithContext(ctx).Create(snap).Error
}

// GetSnapshot loads the StateSnapshot associated with messageID.
func (s *Store) GetSnapshot(ctx context.Context, messageID uint64) (*model.StateSnapshot, error) {
	var snap model.StateSnapshot
	if err := s.db.WithContext(ctx).Where("message_id = ?", messageID).First(&snap).Error; err != nil {
		return nil, err
	}
	return &snap, nil
}

// CommitRevision updates msg content, optionally creates a new StateSnapshot and points msg to it,
// and optionally upserts the chat's StateSchema, all in one transaction.
// Returns the new snapshot ID when snapData is non-nil, otherwise nil.
func (s *Store) CommitRevision(ctx context.Context, msg *model.Message, content model.LongText, snapData []byte, schema *model.StateSchema) (*uint64, error) {
	var newSnapID *uint64
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		updates := map[string]any{
			"content": content,
		}
		if snapData != nil {
			snap := model.StateSnapshot{
				ChatID:    msg.ChatID,
				MessageID: msg.ID,
				Data:      model.LongText(snapData),
			}
			if err := tx.Create(&snap).Error; err != nil {
				return err
			}
			id := snap.ID
			newSnapID = &id
			updates["state_snapshot_id"] = id
		}
		if err := tx.Model(&model.Message{}).Where("id = ?", msg.ID).Updates(updates).Error; err != nil {
			return err
		}
		if schema != nil {
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "chat_id"}},
				DoUpdates: clause.AssignmentColumns([]string{"schema", "updated_at"}),
			}).Create(schema).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return newSnapID, nil
}

// GetSnapshotByID loads a StateSnapshot by its primary key ID.
func (s *Store) GetSnapshotByID(ctx context.Context, id uint64) (*model.StateSnapshot, error) {
	var snap model.StateSnapshot
	if err := s.db.WithContext(ctx).First(&snap, id).Error; err != nil {
		return nil, err
	}
	return &snap, nil
}

// UpdateSnapshot overwrites the Data payload of an existing StateSnapshot.
func (s *Store) UpdateSnapshot(ctx context.Context, id uint64, data model.LongText) error {
	return s.db.WithContext(ctx).
		Model(&model.StateSnapshot{}).
		Where("id = ?", id).
		Update("data", data).Error
}

// CountSnapshotRefs counts how many messages in chatID point to snapshotID.
func (s *Store) CountSnapshotRefs(ctx context.Context, chatID, snapshotID uint64) (int64, error) {
	var cnt int64
	err := s.db.WithContext(ctx).
		Model(&model.Message{}).
		Where("chat_id = ? AND state_snapshot_id = ?", chatID, snapshotID).
		Count(&cnt).Error
	return cnt, err
}

// CommitResolvedMVU creates a new StateSnapshot for msgID, conditionally updates msgID's
// state_snapshot_id and extra if extra still matches expectedExtra, and repoints repointIDs
// to the new snapshot within a single transaction. Returns ErrConflict if extra changed.
func (s *Store) CommitResolvedMVU(ctx context.Context, msgID uint64, expectedExtra model.LongText, data []byte, newExtra model.LongText, repointIDs []uint64) (uint64, error) {
	var snapID uint64
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var msg model.Message
		if err := tx.Select("id", "chat_id").First(&msg, msgID).Error; err != nil {
			return err
		}
		snap := model.StateSnapshot{
			ChatID:    msg.ChatID,
			MessageID: msgID,
			Data:      model.LongText(data),
		}
		if err := tx.Create(&snap).Error; err != nil {
			return err
		}
		res := tx.Model(&model.Message{}).
			Where("id = ? AND extra = ?", msgID, expectedExtra).
			Updates(map[string]any{
				"state_snapshot_id": snap.ID,
				"extra":             newExtra,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrConflict
		}
		if len(repointIDs) > 0 {
			if err := tx.Model(&model.Message{}).
				Where("id IN ?", repointIDs).
				Update("state_snapshot_id", snap.ID).Error; err != nil {
				return err
			}
		}
		snapID = snap.ID
		return nil
	})
	if err != nil {
		return 0, err
	}
	return snapID, nil
}

// UpdateMessageExtraCAS updates a message's extra column only when it still equals expectedExtra.
func (s *Store) UpdateMessageExtraCAS(ctx context.Context, msgID uint64, expectedExtra, newExtra model.LongText) error {
	res := s.db.WithContext(ctx).
		Model(&model.Message{}).
		Where("id = ? AND extra = ?", msgID, expectedExtra).
		Update("extra", newExtra)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrConflict
	}
	return nil
}

// ErrRevisionConflict is returned by PutScopedVariables when expectedRevision does not match the stored revision.
var ErrRevisionConflict = errors.New("variable revision conflict")

// GetVariables returns the variable bag JSON for (scope, ownerID, ""), or "{}" when absent.
func (s *Store) GetVariables(ctx context.Context, scope string, ownerID uint64) (json.RawMessage, error) {
	data, _, err := s.GetScopedVariables(ctx, scope, ownerID, "")
	return data, err
}

// PutVariables upserts the variable bag JSON for (scope, ownerID, "") without optimistic locking.
func (s *Store) PutVariables(ctx context.Context, scope string, ownerID uint64, data json.RawMessage) error {
	_, err := s.PutScopedVariables(ctx, scope, ownerID, "", data, nil)
	return err
}

// GetScopedVariables returns the variable JSON and current revision for (scope, ownerID, scopeKey).
// When absent, it returns ("{}", 0, nil).
func (s *Store) GetScopedVariables(ctx context.Context, scope string, ownerID uint64, scopeKey string) (json.RawMessage, int64, error) {
	var sv model.ScopedVariable
	err := s.db.WithContext(ctx).
		Where("scope = ? AND owner_id = ? AND scope_key = ?", scope, ownerID, scopeKey).
		First(&sv).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return json.RawMessage("{}"), 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if sv.Data == "" {
		return json.RawMessage("{}"), sv.Revision, nil
	}
	return json.RawMessage(sv.Data), sv.Revision, nil
}

// PutScopedVariables upserts variable JSON for (scope, ownerID, scopeKey) in a transaction.
// If expectedRevision is non-nil and does not equal the current revision (0 when absent),
// it returns ErrRevisionConflict. Otherwise it sets Revision to 1 on create or cur+1 on update.
func (s *Store) PutScopedVariables(ctx context.Context, scope string, ownerID uint64, scopeKey string, data json.RawMessage, expectedRevision *int64) (int64, error) {
	var newRev int64
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing model.ScopedVariable
		err := tx.Where("scope = ? AND owner_id = ? AND scope_key = ?", scope, ownerID, scopeKey).First(&existing).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if expectedRevision != nil && *expectedRevision != 0 {
				return ErrRevisionConflict
			}
			sv := model.ScopedVariable{
				Scope:    scope,
				OwnerID:  ownerID,
				ScopeKey: scopeKey,
				Data:     model.LongText(data),
				Revision: 1,
			}
			if createErr := tx.Create(&sv).Error; createErr != nil {
				if errors.Is(createErr, gorm.ErrDuplicatedKey) {
					if expectedRevision != nil {
						return ErrRevisionConflict
					}
					if err := tx.Where("scope = ? AND owner_id = ? AND scope_key = ?", scope, ownerID, scopeKey).First(&existing).Error; err != nil {
						return err
					}
				} else {
					return createErr
				}
			} else {
				newRev = 1
				return nil
			}
		}
		if expectedRevision != nil && existing.Revision != *expectedRevision {
			return ErrRevisionConflict
		}
		nextRev := existing.Revision + 1
		res := tx.Model(&model.ScopedVariable{}).
			Where("id = ? AND revision = ?", existing.ID, existing.Revision).
			Updates(map[string]any{
				"data":     model.LongText(data),
				"revision": nextRev,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrRevisionConflict
		}
		newRev = nextRev
		return nil
	})
	if err != nil {
		return 0, err
	}
	return newRev, nil
}

// GetMessageCompatVars returns the per-message CompatVars JSON object, or "{}" when empty.
func (s *Store) GetMessageCompatVars(ctx context.Context, msgID uint64) (json.RawMessage, error) {
	var msg model.Message
	if err := s.db.WithContext(ctx).Select("id", "compat_vars").First(&msg, msgID).Error; err != nil {
		return nil, err
	}
	if msg.CompatVars == "" {
		return json.RawMessage("{}"), nil
	}
	return json.RawMessage(msg.CompatVars), nil
}

// PutMessageCompatVars stores the per-message CompatVars JSON object.
func (s *Store) PutMessageCompatVars(ctx context.Context, msgID uint64, data json.RawMessage) error {
	var msg model.Message
	if err := s.db.WithContext(ctx).Select("id").First(&msg, msgID).Error; err != nil {
		return err
	}
	return s.db.WithContext(ctx).
		Model(&model.Message{}).
		Where("id = ?", msgID).
		Update("compat_vars", model.LongText(data)).Error
}

// GetSnapshotsByIDs batch-loads StateSnapshot rows keyed by ID.
func (s *Store) GetSnapshotsByIDs(ctx context.Context, ids []uint64) (map[uint64]model.StateSnapshot, error) {
	out := make(map[uint64]model.StateSnapshot, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var snaps []model.StateSnapshot
	if err := s.db.WithContext(ctx).Where("id IN ?", ids).Find(&snaps).Error; err != nil {
		return nil, err
	}
	for _, sn := range snaps {
		out[sn.ID] = sn
	}
	return out, nil
}
