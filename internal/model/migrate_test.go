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
	if CurrentSchemaVersion != 3 {
		t.Fatalf("expected CurrentSchemaVersion == 3, got %d", CurrentSchemaVersion)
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
	if sv.Version != CurrentSchemaVersion {
		t.Fatalf("expected schema_version == %d, got %d", CurrentSchemaVersion, sv.Version)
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

func TestMigrateV2ToV3(t *testing.T) {
	db := openTestDB(t)

	// Simulate a v2 database with variable_bags, lorebooks.raw_json, and lore_entries without st_config.
	type v2LoreEntry struct {
		ID            uint64 `gorm:"primaryKey"`
		CreatedAt     time.Time
		UpdatedAt     time.Time
		LorebookID    uint64 `gorm:"index"`
		SourceUID     int
		Title         string   `gorm:"size:512"`
		Content       string   `gorm:"type:text"`
		Keys          []string `gorm:"serializer:json;type:text"`
		SecondaryKeys []string `gorm:"serializer:json;type:text"`
		Constant      bool
		Enabled       bool
		Zone          string `gorm:"size:32"`
		Position      int
		Order         int
		HasEJS        bool
		MVURole       string `gorm:"size:32"`
	}

	if err := db.AutoMigrate(&SchemaVersion{}, &VariableBag{}, &Lorebook{}); err != nil {
		t.Fatalf("auto migrate v2 base tables: %v", err)
	}
	if err := db.Table("lore_entries").AutoMigrate(&v2LoreEntry{}); err != nil {
		t.Fatalf("auto migrate v2 lore_entries: %v", err)
	}
	if err := db.Create(&SchemaVersion{Version: 2}).Error; err != nil {
		t.Fatalf("seed schema_version=2: %v", err)
	}

	// Seed legacy variable_bags.
	if err := db.Create(&[]VariableBag{
		{Scope: "global", OwnerID: 0, Data: `{"g":1}`},
		{Scope: "chat", OwnerID: 42, Data: `{"turn":7}`},
	}).Error; err != nil {
		t.Fatalf("seed variable_bags: %v", err)
	}

	// Seed standalone World Info lorebook, embedded v2 card lorebook, and a corrupt raw_json lorebook.
	standaloneRaw := `{
		"name": "Standalone",
		"entries": {
			"0": {
				"uid": 10,
				"key": ["dragon"],
				"content": "fire",
				"depth": 4,
				"role": 1,
				"selective": true,
				"selectiveLogic": 2,
				"probability": 80,
				"useProbability": true,
				"group": "creatures",
				"groupOverride": true,
				"groupWeight": 200,
				"scanDepth": 6,
				"caseSensitive": true,
				"matchWholeWords": false,
				"use_regex": true,
				"excludeRecursion": true,
				"preventRecursion": false,
				"delayUntilRecursion": true,
				"sticky": 3,
				"cooldown": 2,
				"delay": 1,
				"triggers": ["normal"],
				"outletName": "out_a",
				"ignoreBudget": true,
				"vectorized": false,
				"extensions": {"custom_flag": "yes"}
			}
		}
	}`
	cardRaw := `{
		"spec": "chara_card_v2",
		"data": {
			"name": "Card",
			"character_book": {
				"entries": [
					{
						"id": 5,
						"keys": ["elf"],
						"content": "forest",
						"extensions": {
							"position": 4,
							"depth": 2,
							"role": 2,
							"selectiveLogic": 3,
							"probability": 50,
							"delay_until_recursion": 4,
							"extra_nested": {"a": 1}
						}
					}
				]
			}
		}
	}`
	books := []Lorebook{
		{Name: "Standalone", RawJSON: LongText(standaloneRaw)},
		{Name: "CardBook", RawJSON: LongText(cardRaw)},
		{Name: "Corrupt", RawJSON: `{not valid json`},
	}
	if err := db.Create(&books).Error; err != nil {
		t.Fatalf("seed lorebooks: %v", err)
	}
	if err := db.Table("lore_entries").Create(&[]v2LoreEntry{
		{LorebookID: books[0].ID, SourceUID: 10, Title: "Dragon", Content: "fire"},
		{LorebookID: books[1].ID, SourceUID: 5, Title: "Elf", Content: "forest"},
		{LorebookID: books[2].ID, SourceUID: 1, Title: "Broken", Content: "ignored"},
	}).Error; err != nil {
		t.Fatalf("seed v2 lore_entries: %v", err)
	}

	// Run migration twice for idempotency.
	if err := Migrate(db); err != nil {
		t.Fatalf("Migrate v2->v3 failed: %v", err)
	}
	if err := Migrate(db); err != nil {
		t.Fatalf("second Migrate failed: %v", err)
	}

	var sv SchemaVersion
	if err := db.Order("id asc").First(&sv).Error; err != nil {
		t.Fatalf("query schema_version: %v", err)
	}
	if sv.Version != 3 {
		t.Fatalf("expected schema_version == 3, got %d", sv.Version)
	}

	// Verify scoped_variables copied with scope_key="" and revision=1.
	var svars []ScopedVariable
	if err := db.Order("scope asc, owner_id asc").Find(&svars).Error; err != nil {
		t.Fatalf("query scoped_variables: %v", err)
	}
	if len(svars) != 2 {
		t.Fatalf("expected 2 scoped_variables rows, got %d", len(svars))
	}
	if svars[0].Scope != "chat" || svars[0].OwnerID != 42 || svars[0].ScopeKey != "" || string(svars[0].Data) != `{"turn":7}` || svars[0].Revision != 1 {
		t.Fatalf("unexpected chat scoped_variable: %+v", svars[0])
	}
	if svars[1].Scope != "global" || svars[1].OwnerID != 0 || svars[1].ScopeKey != "" || string(svars[1].Data) != `{"g":1}` || svars[1].Revision != 1 {
		t.Fatalf("unexpected global scoped_variable: %+v", svars[1])
	}

	// Verify STConfig backfilled on standalone and card entries, nil on corrupt entry.
	var entries []LoreEntry
	if err := db.Order("id asc").Find(&entries).Error; err != nil {
		t.Fatalf("query lore_entries: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected 3 lore_entries, got %d", len(entries))
	}
	sc0 := entries[0].STConfig
	if sc0 == nil || sc0.Depth == nil || *sc0.Depth != 4 || sc0.Role == nil || *sc0.Role != 1 ||
		sc0.SelectiveLogic == nil || *sc0.SelectiveLogic != 2 || sc0.Probability == nil || *sc0.Probability != 80 ||
		sc0.UseProbability == nil || !*sc0.UseProbability || sc0.Group != "creatures" ||
		sc0.GroupOverride == nil || !*sc0.GroupOverride || sc0.GroupWeight == nil || *sc0.GroupWeight != 200 ||
		sc0.ScanDepth == nil || *sc0.ScanDepth != 6 || sc0.CaseSensitive == nil || !*sc0.CaseSensitive ||
		sc0.MatchWholeWords == nil || *sc0.MatchWholeWords || sc0.UseRegex == nil || !*sc0.UseRegex ||
		sc0.ExcludeRecursion == nil || !*sc0.ExcludeRecursion || sc0.PreventRecursion == nil || *sc0.PreventRecursion ||
		sc0.DelayUntilRecursion == nil || *sc0.DelayUntilRecursion != 1 || sc0.Sticky == nil || *sc0.Sticky != 3 ||
		sc0.Cooldown == nil || *sc0.Cooldown != 2 || sc0.Delay == nil || *sc0.Delay != 1 ||
		len(sc0.Triggers) != 1 || sc0.Triggers[0] != "normal" || sc0.OutletName != "out_a" ||
		sc0.IgnoreBudget == nil || !*sc0.IgnoreBudget || sc0.Vectorized == nil || *sc0.Vectorized ||
		sc0.Extra["custom_flag"] != "yes" {
		t.Fatalf("unexpected standalone backfilled STConfig: %+v", sc0)
	}
	sc1 := entries[1].STConfig
	if sc1 == nil || sc1.Depth == nil || *sc1.Depth != 2 || sc1.Role == nil || *sc1.Role != 2 ||
		sc1.SelectiveLogic == nil || *sc1.SelectiveLogic != 3 || sc1.Probability == nil || *sc1.Probability != 50 ||
		sc1.DelayUntilRecursion == nil || *sc1.DelayUntilRecursion != 4 || sc1.Extra["extra_nested"] == nil {
		t.Fatalf("unexpected card backfilled STConfig: %+v", sc1)
	}
	if _, hasPos := sc1.Extra["position"]; hasPos {
		t.Fatalf("position should not leak into Extra: %+v", sc1.Extra)
	}
	if entries[2].STConfig != nil {
		t.Fatalf("expected nil STConfig for corrupt raw_json, got %+v", entries[2].STConfig)
	}
}
