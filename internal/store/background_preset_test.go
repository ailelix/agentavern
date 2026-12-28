package store

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/model"
)

func TestBuiltinPromptsAndDeleteProviderClearsBackground(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	if strings.TrimSpace(DefaultCompactionSystemPrompt) == "" || strings.TrimSpace(DefaultExtractSystemPrompt) == "" {
		t.Fatal("compiled default background prompts must be non-empty")
	}

	prov := &model.Provider{Name: "BGOnly", Source: model.SourceCustomOpenAIChat}
	if err := s.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	if err := s.PutSetting(ctx, SettingBackgroundProviderID, strconv.FormatUint(prov.ID, 10)); err != nil {
		t.Fatalf("PutSetting bg provider: %v", err)
	}
	if err := s.PutSetting(ctx, SettingBackgroundModel, "fast-model"); err != nil {
		t.Fatalf("PutSetting bg model: %v", err)
	}

	if err := s.DeleteProvider(ctx, prov.ID); err != nil {
		t.Fatalf("DeleteProvider: %v", err)
	}
	pVal, _ := s.GetSetting(ctx, SettingBackgroundProviderID)
	mVal, _ := s.GetSetting(ctx, SettingBackgroundModel)
	if pVal != "" || mVal != "" {
		t.Fatalf("expected background settings cleared after deleting provider, got prov=%q model=%q", pVal, mVal)
	}
}
