package store

import (
	"context"
	"errors"
	"testing"
)

func TestBackgroundPresetSeedAndReset(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	p1, err := s.EnsureBackgroundPreset(ctx)
	if err != nil {
		t.Fatalf("first EnsureBackgroundPreset: %v", err)
	}
	if !p1.Builtin || p1.Kind != "background" {
		t.Fatalf("unexpected preset metadata: %+v", p1)
	}

	p2, err := s.EnsureBackgroundPreset(ctx)
	if err != nil {
		t.Fatalf("second EnsureBackgroundPreset: %v", err)
	}
	if p1.ID != p2.ID {
		t.Fatalf("expected same preset ID on second call, got %d vs %d", p1.ID, p2.ID)
	}

	presets, err := s.ListPresets(ctx)
	if err != nil {
		t.Fatalf("ListPresets: %v", err)
	}
	if len(presets) != 1 {
		t.Fatalf("expected 1 preset in DB, got %d", len(presets))
	}

	entries, err := s.ListPresetEntries(ctx, p1.ID)
	if err != nil {
		t.Fatalf("ListPresetEntries: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}

	// Modify compaction entry content.
	var compEntryID uint64
	for _, e := range entries {
		if e.Identifier == BGEntryCompaction {
			e.Content = "modified prompt"
			compEntryID = e.ID
			if err := s.UpdatePresetEntry(ctx, &e); err != nil {
				t.Fatalf("UpdatePresetEntry: %v", err)
			}
		}
	}
	if compEntryID == 0 {
		t.Fatal("missing BGEntryCompaction entry")
	}

	compPrompt, extPrompt := s.BackgroundPrompts(ctx, nil)
	if compPrompt != "modified prompt" || extPrompt != DefaultExtractSystemPrompt {
		t.Fatalf("unexpected BackgroundPrompts after edit: comp=%q ext=%q", compPrompt, extPrompt)
	}

	// Reset restores default content.
	if err := s.ResetBackgroundPreset(ctx, p1.ID); err != nil {
		t.Fatalf("ResetBackgroundPreset: %v", err)
	}
	compPrompt, extPrompt = s.BackgroundPrompts(ctx, nil)
	if compPrompt != DefaultCompactionSystemPrompt || extPrompt != DefaultExtractSystemPrompt {
		t.Fatalf("prompts not restored after reset: comp=%q ext=%q", compPrompt, extPrompt)
	}

	// Deleting built-in preset must fail.
	if err := s.DeletePreset(ctx, p1.ID); !errors.Is(err, ErrDeleteBuiltinPreset) {
		t.Fatalf("expected ErrDeleteBuiltinPreset, got %v", err)
	}
}
