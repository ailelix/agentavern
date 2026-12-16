package model

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "test.db")
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	return db
}

func TestMigrateIdempotentAndVersionGuard(t *testing.T) {
	if CurrentSchemaVersion != 2 {
		t.Fatalf("expected CurrentSchemaVersion == 2, got %d", CurrentSchemaVersion)
	}

	db := openTestDB(t)

	if err := Migrate(db); err != nil {
		t.Fatalf("first Migrate failed: %v", err)
	}
	if err := Migrate(db); err != nil {
		t.Fatalf("second Migrate failed: %v", err)
	}

	if db.Migrator().HasColumn(&Provider{}, "type") {
		t.Fatal("fresh v2 DB must not have legacy type column")
	}
	if db.Migrator().HasColumn(&Provider{}, "api_key") {
		t.Fatal("fresh v2 DB must not have legacy api_key column")
	}

	var versions []SchemaVersion
	if err := db.Find(&versions).Error; err != nil {
		t.Fatalf("query schema_version: %v", err)
	}
	if len(versions) != 1 {
		t.Fatalf("expected 1 schema_version row, got %d", len(versions))
	}
	if versions[0].Version != CurrentSchemaVersion {
		t.Fatalf("expected version %d, got %d", CurrentSchemaVersion, versions[0].Version)
	}

	if err := db.Model(&versions[0]).Update("version", 99).Error; err != nil {
		t.Fatalf("bump schema_version: %v", err)
	}

	err := Migrate(db)
	if !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("expected ErrNewerSchema when version=99, got %v", err)
	}
}

func TestMigrateV1ToV2(t *testing.T) {
	db := openTestDB(t)

	type v1Provider struct {
		ID        uint64 `gorm:"primaryKey"`
		CreatedAt time.Time
		UpdatedAt time.Time
		Name      string `gorm:"size:255"`
		Type      string `gorm:"size:32"`
		BaseURL   string `gorm:"size:512"`
		APIKey    string `gorm:"size:512"`
		Source    string `gorm:"size:128"`
	}

	if err := db.AutoMigrate(&SchemaVersion{}); err != nil {
		t.Fatalf("create v1 schema_versions: %v", err)
	}
	if err := db.Table("providers").AutoMigrate(&v1Provider{}); err != nil {
		t.Fatalf("create v1 providers: %v", err)
	}
	if err := db.Create(&SchemaVersion{Version: 1}).Error; err != nil {
		t.Fatalf("seed v1 schema_version: %v", err)
	}

	seed := []v1Provider{
		{Name: "OpenAI", Type: "openai_chat", BaseURL: "", APIKey: "sk-oai", Source: "openai"},
		{Name: "Relay", Type: "openai_chat", BaseURL: "https://relay.example.com/v1", APIKey: "sk-relay", Source: "deepseek"},
		{Name: "Responses", Type: "openai_responses", BaseURL: "", APIKey: "sk-resp", Source: ""},
		{Name: "Anthropic", Type: "anthropic", BaseURL: "", APIKey: "sk-ant", Source: ""},
		{Name: "Gemini", Type: "gemini", BaseURL: "https://gem.proxy.test", APIKey: "gem-key", Source: ""},
	}
	if err := db.Table("providers").Create(&seed).Error; err != nil {
		t.Fatalf("seed v1 providers: %v", err)
	}

	if err := Migrate(db); err != nil {
		t.Fatalf("Migrate v1->v2 failed: %v", err)
	}
	if err := Migrate(db); err != nil {
		t.Fatalf("second Migrate (idempotency) failed: %v", err)
	}

	var sv SchemaVersion
	if err := db.Order("id asc").First(&sv).Error; err != nil {
		t.Fatalf("query schema_version: %v", err)
	}
	if sv.Version != 2 {
		t.Fatalf("expected schema_version == 2, got %d", sv.Version)
	}

	if db.Migrator().HasColumn(&Provider{}, "type") {
		t.Fatal("expected legacy type column to be dropped")
	}
	if db.Migrator().HasColumn(&Provider{}, "api_key") {
		t.Fatal("expected legacy api_key column to be dropped")
	}

	var got []Provider
	if err := db.Order("id asc").Find(&got).Error; err != nil {
		t.Fatalf("query migrated providers: %v", err)
	}

	want := []struct {
		name    string
		source  string
		baseURL string
		apiKey  string
	}{
		{"OpenAI", SourceCustomOpenAIChat, "https://api.openai.com/v1", "sk-oai"},
		{"Relay", SourceCustomOpenAIChat, "https://relay.example.com/v1", "sk-relay"},
		{"Responses", SourceCustomOpenAIResponses, "https://api.openai.com/v1", "sk-resp"},
		{"Anthropic", SourceCustomAnthropic, "https://api.anthropic.com", "sk-ant"},
		{"Gemini", SourceCustomGemini, "https://gem.proxy.test", "gem-key"},
	}

	if len(got) != len(want) {
		t.Fatalf("expected %d providers, got %d", len(want), len(got))
	}
	for i, w := range want {
		p := got[i]
		if p.Name != w.name || p.Source != w.source || p.BaseURL != w.baseURL || p.Secrets.APIKey != w.apiKey {
			t.Fatalf("row %d mismatch: got %+v, want %+v", i, p, w)
		}
	}

	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("json.Marshal(providers): %v", err)
	}
	for _, w := range want {
		if strings.Contains(string(raw), w.apiKey) {
			t.Fatalf("json.Marshal(providers) leaked API key %q: %s", w.apiKey, raw)
		}
	}
}
