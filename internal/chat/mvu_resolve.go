package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
)

type parsedMVUExtra struct {
	Status      string `json:"status"`
	ContentHash string `json:"content_hash"`
}

func extractMVUExtra(extra model.LongText) (parsedMVUExtra, bool) {
	trimmed := bytes.TrimSpace([]byte(extra))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return parsedMVUExtra{}, false
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return parsedMVUExtra{}, false
	}
	rawMVU, ok := root["mvu"]
	if !ok || len(bytes.TrimSpace(rawMVU)) == 0 {
		return parsedMVUExtra{}, false
	}
	var meta parsedMVUExtra
	if err := json.Unmarshal(rawMVU, &meta); err != nil {
		return parsedMVUExtra{}, false
	}
	return meta, true
}

// resolvePendingMVU resolves assistant messages on the current branch whose
// extra.mvu.status is "pending", acting as a backend fallback when no browser
// frontend committed the MVU update.
func (s *Service) resolvePendingMVU(ctx context.Context, tc *turnContext, leafID uint64) error {
	if tc == nil || tc.char == nil || tc.char.Report.MVU == nil || tc.stateSchema == nil {
		return nil
	}

	const maxAttempts = 3 // initial pass + up to 2 CAS-conflict retries
	wroteAny := false

	for attempt := 0; attempt < maxAttempts; attempt++ {
		branch, err := s.store.Branch(ctx, leafID)
		if err != nil {
			return fmt.Errorf("load branch for pending MVU: %w", err)
		}

		var last *uint64
		retry := false

		for i := range branch {
			m := &branch[i]
			meta, hasMVU := extractMVUExtra(m.Extra)
			if m.Role != "assistant" || !hasMVU || meta.Status != "pending" {
				if m.StateSnapshotID != nil {
					id := *m.StateSnapshotID
					last = &id
				}
				continue
			}

			oldRef := m.StateSnapshotID
			ops, warns := importer.ParseMVUReplyOps(string(m.Content))
			if len(ops) == 0 {
				unparsedExtra := mergeExtraMVU(m.Extra, map[string]any{
					"status":       "unparsed",
					"content_hash": meta.ContentHash,
				})
				if err := s.store.UpdateMessageExtraCAS(ctx, m.ID, m.Extra, unparsedExtra); err != nil {
					if errors.Is(err, store.ErrConflict) {
						retry = true
						break
					}
					return fmt.Errorf("mark unparsed MVU message %d: %w", m.ID, err)
				}
				s.log.Warn("backend MVU fallback found no ops", "chat_id", tc.chat.ID, "message_id", m.ID, "warnings", warns)
				if m.StateSnapshotID != nil {
					id := *m.StateSnapshotID
					last = &id
				}
				continue
			}
			if len(warns) > 0 {
				s.log.Warn("backend MVU fallback parse warnings", "chat_id", tc.chat.ID, "message_id", m.ID, "warnings", warns)
			}

			base, err := s.loadMVUBaseState(ctx, tc.char.ID, last)
			if err != nil {
				return fmt.Errorf("load base state for message %d: %w", m.ID, err)
			}
			applied, _, results := state.Apply(base, *tc.stateSchema, ops)
			for _, res := range results {
				if !res.OK {
					s.log.Warn("backend MVU op failed", "chat_id", tc.chat.ID, "message_id", m.ID, "op", res.Op.Op, "path", res.Op.Path, "message", res.Message)
				}
			}
			encoded, err := json.Marshal(applied)
			if err != nil {
				return fmt.Errorf("marshal resolved MVU state for message %d: %w", m.ID, err)
			}

			var repointIDs []uint64
			var repointIdx []int
			if oldRef != nil {
				for j := i + 1; j < len(branch); j++ {
					if branch[j].StateSnapshotID == nil {
						continue
					}
					if *branch[j].StateSnapshotID == *oldRef {
						repointIDs = append(repointIDs, branch[j].ID)
						repointIdx = append(repointIdx, j)
						continue
					}
					break
				}
			}

			newExtra := mergeExtraMVU(m.Extra, map[string]any{
				"status":       "applied",
				"content_hash": meta.ContentHash,
				"by":           "backend",
			})
			snapID, err := s.store.CommitResolvedMVU(ctx, m.ID, m.Extra, encoded, newExtra, repointIDs)
			if err != nil {
				if errors.Is(err, store.ErrConflict) {
					retry = true
					break
				}
				return fmt.Errorf("commit resolved MVU for message %d: %w", m.ID, err)
			}

			wroteAny = true
			snapIDCopy := snapID
			last = &snapIDCopy
			m.StateSnapshotID = &snapIDCopy
			m.Extra = newExtra
			for _, j := range repointIdx {
				ref := snapIDCopy
				branch[j].StateSnapshotID = &ref
			}
		}

		if !retry {
			break
		}
	}

	if wroteAny {
		InvalidatePTRenderCache(tc.chat.ID)
	}
	return nil
}

func (s *Service) loadMVUBaseState(ctx context.Context, charID uint64, lastSnapID *uint64) (*state.OrderedValue, error) {
	if lastSnapID != nil {
		snap, err := s.store.GetSnapshotByID(ctx, *lastSnapID)
		if err != nil {
			return nil, err
		}
		if len(bytes.TrimSpace([]byte(snap.Data))) == 0 {
			return state.NewObject(), nil
		}
		return state.ParseJSON([]byte(snap.Data))
	}
	tpl, err := s.store.GetStateTemplate(ctx, charID)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace([]byte(tpl.Initial))) == 0 {
		return state.NewObject(), nil
	}
	return state.ParseJSON([]byte(tpl.Initial))
}
