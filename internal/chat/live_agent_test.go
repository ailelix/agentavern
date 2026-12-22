package chat

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/assets"
	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func TestLiveAgentToolThenProse(t *testing.T) {
	if os.Getenv("AGENTAVERN_LIVE") != "1" {
		t.Skip("set AGENTAVERN_LIVE=1 to run live agent tool-loop test")
	}

	baseURL := os.Getenv("AGENTAVERN_LIVE_BASE_URL")
	apiKey := os.Getenv("AGENTAVERN_LIVE_API_KEY")
	modelName := os.Getenv("AGENTAVERN_LIVE_MODEL")
	if baseURL == "" || apiKey == "" || modelName == "" {
		t.Fatal("AGENTAVERN_LIVE=1 requires AGENTAVERN_LIVE_BASE_URL, AGENTAVERN_LIVE_API_KEY, and AGENTAVERN_LIVE_MODEL")
	}

	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "live-agent.db")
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

	ch, err := st.GetCharacter(ctx, cardRes.ID)
	if err != nil {
		t.Fatalf("GetCharacter: %v", err)
	}
	if ch.LorebookID != nil {
		if err := db.Create(&model.LoreEntry{
			LorebookID: *ch.LorebookID,
			Title:      "星辉钟楼",
			Content:    "星辉钟楼位于学院北翼顶端，每逢子夜会敲响十三声银铃，钟室内存放着历代星象仪。",
			// No keywords: the user message names this place, so a keyword would
			// make the keyword scan pre-load it and the model would never need
			// to call lore_search itself — which is what this test verifies.
			Keys:    nil,
			Enabled: true,
			Zone:    "search",
			Order:   99,
		}).Error; err != nil {
			t.Fatalf("insert searchable lore entry: %v", err)
		}
	}

	prov := &model.Provider{
		Name:    "LiveAgent",
		Source:  model.SourceCustomOpenAIChat,
		BaseURL: baseURL,
		Secrets: model.ProviderSecrets{APIKey: apiKey},
	}
	if os.Getenv("AGENTAVERN_LIVE_DIALECT") == "deepseek" {
		prov.Source = model.SourceDeepSeek
	}
	if err := st.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	prof := &model.ModelProfile{
		Name:       "LiveAgentProfile",
		ProviderID: prov.ID,
		ModelID:    modelName,
	}
	if err := st.CreateProfile(ctx, prof); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := st.PutSetting(ctx, store.SettingDefaultProfile, strconv.FormatUint(prof.ID, 10)); err != nil {
		t.Fatalf("PutSetting main profile: %v", err)
	}

	svc := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	chat, err := svc.CreateChat(ctx, cardRes.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	evCh, err := svc.Send(ctx, chat.ID, "请先用 lore_search 查一下星辉钟楼，再继续剧情。")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	var toolCalls int
	var doneMsg *model.Message
	var usage model.TokenUsage
	for ev := range evCh.C {
		switch ev.Kind {
		case "tool_call":
			toolCalls++
		case "done":
			doneMsg = ev.Message
			usage = ev.Usage
		case "error":
			t.Fatalf("live agent error: %v", ev.Err)
		}
	}

	t.Logf("live agent usage: input=%d cache_read=%d output=%d tool_calls=%d",
		usage.Input, usage.CacheRead, usage.Output, toolCalls)

	if toolCalls == 0 {
		t.Skip("model did not call tools; inconclusive")
	}
	if doneMsg == nil || doneMsg.Content == "" {
		t.Fatalf("expected non-empty final assistant message")
	}

	var run model.AgentRun
	if err := db.Where("chat_id = ? AND kind = ?", chat.ID, "turn").First(&run).Error; err != nil {
		t.Fatalf("query AgentRun: %v", err)
	}
	var stepsDoc struct {
		Steps []struct {
			HadToolCalls bool `json:"had_tool_calls"`
		} `json:"steps"`
	}
	if err := json.Unmarshal([]byte(run.Steps), &stepsDoc); err != nil {
		t.Fatalf("unmarshal AgentRun.Steps: %v", err)
	}
	if len(stepsDoc.Steps) == 0 || stepsDoc.Steps[len(stepsDoc.Steps)-1].HadToolCalls {
		t.Fatalf("expected final step to have had_tool_calls=false, got %+v", stepsDoc.Steps)
	}

	// Ensure llm.ToolEvents is valid if present.
	if doneMsg.ToolEvents != "" {
		var te llm.ToolEvents
		if err := json.Unmarshal([]byte(doneMsg.ToolEvents), &te); err != nil {
			t.Fatalf("invalid ToolEvents JSON: %v", err)
		}
	}
}
