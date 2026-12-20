package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/era"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

const maxStoredERAIssues = 10

// ApplyERAToMessage executes ERA variable commands in text against the effective
// state of msgID, attaching a new snapshot if any op succeeded, persisting schema
// changes when needed, and recording status/issues in message extra.era.
func (s *Service) ApplyERAToMessage(ctx context.Context, msgID uint64, text string) (*state.OrderedValue, []era.Issue, error) {
	msg, err := s.store.GetMessage(ctx, msgID)
	if err != nil {
		return nil, nil, err
	}
	chatObj, err := s.store.GetChat(ctx, msg.ChatID)
	if err != nil {
		return nil, nil, err
	}

	baseSchema := state.Schema{Root: &state.Node{Type: "object", Extensible: true}}
	if ss, err := s.store.GetStateSchema(ctx, msg.ChatID); err == nil && ss.Schema.Root != nil {
		baseSchema = ss.Schema.Clone()
	} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, fmt.Errorf("load state schema: %w", err)
	} else if tpl, tErr := s.store.GetStateTemplate(ctx, chatObj.CharacterID); tErr == nil && tpl.Schema.Root != nil {
		baseSchema = tpl.Schema.Clone()
	}

	baseData, err := s.loadEffectiveERAState(ctx, chatObj.CharacterID, msgID)
	if err != nil {
		return nil, nil, err
	}

	cmds, parseIssues := era.ParseCommands(text)
	nextData, nextSchema, ops, applyIssues := era.Apply(baseData, baseSchema, cmds)
	issues := make([]era.Issue, 0, len(parseIssues)+len(applyIssues))
	issues = append(issues, parseIssues...)
	issues = append(issues, applyIssues...)

	if len(ops) > 0 {
		encoded, err := json.Marshal(nextData)
		if err != nil {
			return nil, nil, fmt.Errorf("marshal ERA state: %w", err)
		}
		snap := &model.StateSnapshot{
			ChatID:    msg.ChatID,
			MessageID: msg.ID,
			Data:      model.LongText(encoded),
		}
		if err := s.store.SaveSnapshot(ctx, snap); err != nil {
			return nil, nil, fmt.Errorf("save ERA snapshot: %w", err)
		}
		if err := s.store.UpdateMessageSnapshot(ctx, msg.ID, &snap.ID); err != nil {
			return nil, nil, fmt.Errorf("attach ERA snapshot: %w", err)
		}
		oldScJSON, _ := json.Marshal(baseSchema)
		newScJSON, _ := json.Marshal(nextSchema)
		if !bytes.Equal(oldScJSON, newScJSON) {
			if err := s.store.SaveStateSchema(ctx, &model.StateSchema{
				ChatID: msg.ChatID,
				Schema: nextSchema,
			}); err != nil {
				return nil, nil, fmt.Errorf("save ERA state schema: %w", err)
			}
		}
	}

	storedIssues := issues
	if len(storedIssues) > maxStoredERAIssues {
		storedIssues = storedIssues[:maxStoredERAIssues]
	}
	mergedExtra := mergeExtraKey(msg.Extra, "era", map[string]any{
		"status": "applied",
		"issues": storedIssues,
	})
	if _, err := s.store.UpdateMessageMeta(ctx, msg.ID, nil, nil, &mergedExtra); err != nil {
		return nil, nil, fmt.Errorf("update message era extra: %w", err)
	}

	InvalidatePTRenderCache(msg.ChatID)
	return nextData, issues, nil
}

func (s *Service) loadEffectiveERAState(ctx context.Context, charID, msgID uint64) (*state.OrderedValue, error) {
	branch, err := s.store.Branch(ctx, msgID)
	if err != nil {
		return nil, fmt.Errorf("load branch for ERA state: %w", err)
	}
	var lastSnapID *uint64
	for i := range branch {
		if branch[i].StateSnapshotID != nil {
			id := *branch[i].StateSnapshotID
			lastSnapID = &id
		}
	}
	if lastSnapID != nil {
		snap, err := s.store.GetSnapshotByID(ctx, *lastSnapID)
		if err != nil {
			return nil, fmt.Errorf("load ERA base snapshot: %w", err)
		}
		if len(bytes.TrimSpace([]byte(snap.Data))) == 0 {
			return state.NewObject(), nil
		}
		return state.ParseJSON([]byte(snap.Data))
	}
	tpl, err := s.store.GetStateTemplate(ctx, charID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return state.NewObject(), nil
		}
		return nil, fmt.Errorf("load state template for ERA: %w", err)
	}
	if len(bytes.TrimSpace([]byte(tpl.Initial))) == 0 {
		return state.NewObject(), nil
	}
	return state.ParseJSON([]byte(tpl.Initial))
}

func mergeExtraKey(extra model.LongText, key string, val map[string]any) model.LongText {
	root := make(map[string]json.RawMessage)
	if trimmed := bytes.TrimSpace([]byte(extra)); len(trimmed) > 0 && trimmed[0] == '{' {
		_ = json.Unmarshal(trimmed, &root)
	}
	if raw, err := json.Marshal(val); err == nil {
		root[key] = raw
	}
	b, err := json.Marshal(root)
	if err != nil {
		return extra
	}
	return model.LongText(b)
}
