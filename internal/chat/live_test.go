package chat

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/assets"
	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func TestLiveCacheHit(t *testing.T) {
	if os.Getenv("AGENTAVERN_LIVE") != "1" {
		t.Skip("set AGENTAVERN_LIVE=1 to run live cache test")
	}

	baseURL := os.Getenv("AGENTAVERN_LIVE_BASE_URL")
	apiKey := os.Getenv("AGENTAVERN_LIVE_API_KEY")
	modelName := os.Getenv("AGENTAVERN_LIVE_MODEL")
	if baseURL == "" || apiKey == "" || modelName == "" {
		t.Fatal("AGENTAVERN_LIVE=1 requires AGENTAVERN_LIVE_BASE_URL, AGENTAVERN_LIVE_API_KEY, and AGENTAVERN_LIVE_MODEL")
	}

	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "live.db")
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if sqlDB, err := db.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	if err := model.Migrate(db); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	st := store.New(db)
	as, err := assets.New(filepath.Join(t.TempDir(), "assets"))
	if err != nil {
		t.Fatalf("assets.New: %v", err)
	}
	im := importer.New(st, as, slog.New(slog.NewTextHandler(io.Discard, nil)))

	cardBytes, err := os.ReadFile(filepath.Join("..", "importer", "testdata", "mvu_card.json"))
	if err != nil {
		t.Fatalf("read mvu_card.json: %v", err)
	}
	cardRes, err := im.ImportFile(ctx, "mvu_card.json", cardBytes)
	if err != nil {
		t.Fatalf("import card: %v", err)
	}

	// Pad description with ~2k chars of neutral lore so prefix clears provider minimum cache size.
	var pad strings.Builder
	for i := 0; i < 80; i++ {
		pad.WriteString("学院图书馆的藏书按照星象与年份编号，读者需保持安静并登记借阅记录。")
	}
	ch, err := st.GetCharacter(ctx, cardRes.ID)
	if err != nil {
		t.Fatalf("GetCharacter: %v", err)
	}
	if err := db.Model(&model.Character{}).
		Where("id = ?", cardRes.ID).
		Update("description", ch.Description+"\n\n"+pad.String()).Error; err != nil {
		t.Fatalf("pad character description: %v", err)
	}

	presetBytes, err := os.ReadFile(filepath.Join("..", "importer", "testdata", "preset.json"))
	if err != nil {
		t.Fatalf("read preset.json: %v", err)
	}
	presetRes, err := im.ImportFile(ctx, "preset.json", presetBytes)
	if err != nil {
		t.Fatalf("import preset: %v", err)
	}

	prov := &model.Provider{
		Name:    "Live",
		Type:    "openai_chat",
		BaseURL: baseURL,
		APIKey:  apiKey,
	}
	if err := st.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	prof := &model.ModelProfile{
		Name:       "LiveProfile",
		ProviderID: prov.ID,
		ModelID:    modelName,
	}
	if err := st.CreateProfile(ctx, prof); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := st.PutSetting(ctx, store.SettingMainConnection, strconv.FormatUint(prof.ID, 10)); err != nil {
		t.Fatalf("PutSetting main profile: %v", err)
	}
	if err := st.PutSetting(ctx, store.SettingActivePreset, strconv.FormatUint(presetRes.ID, 10)); err != nil {
		t.Fatalf("PutSetting active preset: %v", err)
	}

	svc := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	chat, err := svc.CreateChat(ctx, cardRes.ID, nil, 0)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	sendTurn := func(promptText string) model.TokenUsage {
		ch, err := svc.Send(ctx, chat.ID, promptText)
		if err != nil {
			t.Fatalf("Send(%q): %v", promptText, err)
		}
		var usage model.TokenUsage
		gotDone := false
		for ev := range ch {
			switch ev.Kind {
			case "done":
				usage = ev.Usage
				gotDone = true
			case "error":
				t.Fatalf("stream error on %q: %v", promptText, ev.Err)
			}
		}
		if !gotDone {
			t.Fatalf("stream closed without done on %q", promptText)
		}
		return usage
	}

	u1 := sendTurn("你好，请简要介绍一下这间图书馆。")
	t.Logf("turn 1 usage: input=%d cache_read=%d output=%d", u1.Input, u1.CacheRead, u1.Output)

	u2 := sendTurn("刚才你提到的借阅规则是什么？请简短回答。")
	t.Logf("turn 2 usage: input=%d cache_read=%d output=%d", u2.Input, u2.CacheRead, u2.Output)

	if u2.CacheRead <= 0 {
		t.Fatalf("expected turn 2 CacheRead > 0, got %d", u2.CacheRead)
	}
}
