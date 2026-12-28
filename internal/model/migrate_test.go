package model

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ailelix/AgenTavern/internal/state"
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
	if CurrentSchemaVersion != 7 {
		t.Fatalf("expected CurrentSchemaVersion == 7, got %d", CurrentSchemaVersion)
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
	if sv.Version != CurrentSchemaVersion {
		t.Fatalf("expected schema_version == %d, got %d", CurrentSchemaVersion, sv.Version)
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

func TestMigrateV3ToV4(t *testing.T) {
	db := openTestDB(t)

	// Simulate a v3 database before the v4 columns exist on characters, preset_entries, and messages.
	type v3Character struct {
		ID                 uint64 `gorm:"primaryKey"`
		CreatedAt          time.Time
		UpdatedAt          time.Time
		Name               string       `gorm:"size:255"`
		RawJSON            LongText     `gorm:"type:text"`
		Report             ImportReport `gorm:"serializer:json;type:text"`
		UserProfileEnabled bool
	}
	type v3PresetEntry struct {
		ID           uint64 `gorm:"primaryKey"`
		CreatedAt    time.Time
		UpdatedAt    time.Time
		PresetID     uint64 `gorm:"index"`
		Identifier   string `gorm:"size:255"`
		Name         string `gorm:"size:512"`
		Content      string `gorm:"type:text"`
		Enabled      bool
		Marker       bool
		Order        int
		Zone         string `gorm:"size:32"`
		OriginalRole string `gorm:"size:32"`
		HasEJS       bool
	}
	type v3Message struct {
		ID              uint64 `gorm:"primaryKey"`
		CreatedAt       time.Time
		UpdatedAt       time.Time
		ChatID          uint64   `gorm:"index"`
		ParentID        *uint64  `gorm:"index"`
		Role            string   `gorm:"size:32"`
		Content         LongText `gorm:"type:text"`
		Status          string   `gorm:"size:32"`
		CompatVars      LongText `gorm:"type:text"`
		StateSnapshotID *uint64
		MemoryVersionID *uint64
	}

	if err := db.AutoMigrate(&SchemaVersion{}, &Preset{}); err != nil {
		t.Fatalf("auto migrate v3 base tables: %v", err)
	}
	if err := db.Table("characters").AutoMigrate(&v3Character{}); err != nil {
		t.Fatalf("auto migrate v3 characters: %v", err)
	}
	if err := db.Table("preset_entries").AutoMigrate(&v3PresetEntry{}); err != nil {
		t.Fatalf("auto migrate v3 preset_entries: %v", err)
	}
	if err := db.Table("messages").AutoMigrate(&v3Message{}); err != nil {
		t.Fatalf("auto migrate v3 messages: %v", err)
	}
	if err := db.Create(&SchemaVersion{Version: 3}).Error; err != nil {
		t.Fatalf("seed schema_version=3: %v", err)
	}

	// Seed v3 characters: V3 with ms timestamps, V2 with seconds timestamps, corrupt JSON.
	v3Raw := `{
		"spec": "chara_card_v3",
		"spec_version": "3.0",
		"data": {
			"name": "Iris",
			"nickname": "Ir",
			"creator": "Alice",
			"character_version": "1.2.0",
			"group_only_greetings": ["Group hi 1", "Group hi 2"],
			"source": ["https://example.com/iris"],
			"assets": [{"type":"icon","uri":"ccdefault:","name":"main","ext":"png"}],
			"creation_date": 1730000000123,
			"modification_date": 1730000999456
		}
	}`
	v2Raw := `{
		"spec": "chara_card_v2",
		"spec_version": "2.0",
		"data": {
			"name": "Bob",
			"creator": "Maker",
			"creation_date": 1700000100,
			"modification_date": "1700000200000"
		}
	}`
	if err := db.Table("characters").Create(&[]v3Character{
		{Name: "Iris", RawJSON: LongText(v3Raw)},
		{Name: "Bob", RawJSON: LongText(v2Raw)},
		{Name: "Corrupt", RawJSON: `{bad json`},
	}).Error; err != nil {
		t.Fatalf("seed v3 characters: %v", err)
	}

	// Seed preset with prompts[] injection metadata and preset entries.
	presetRaw := `{
		"prompts": [
			{
				"identifier": "main",
				"injection_depth": 4,
				"injection_order": 100,
				"injection_trigger": ["normal", "continue"],
				"forbid_overrides": true
			},
			{
				"identifier": "zero_depth",
				"injection_depth": 0,
				"injection_order": 0,
				"forbid_overrides": false
			}
		]
	}`
	preset := Preset{Name: "P1", Kind: "writing", RawJSON: LongText(presetRaw)}
	if err := db.Create(&preset).Error; err != nil {
		t.Fatalf("seed preset: %v", err)
	}
	if err := db.Table("preset_entries").Create(&[]v3PresetEntry{
		{PresetID: preset.ID, Identifier: "main", Name: "Main", Enabled: true},
		{PresetID: preset.ID, Identifier: "zero_depth", Name: "Zero", Enabled: true},
		{PresetID: preset.ID, Identifier: "unmatched", Name: "Other", Enabled: true},
	}).Error; err != nil {
		t.Fatalf("seed v3 preset_entries: %v", err)
	}

	// Seed v3 message row.
	if err := db.Table("messages").Create(&v3Message{ChatID: 1, Role: "assistant", Content: "hi", Status: "committed"}).Error; err != nil {
		t.Fatalf("seed v3 message: %v", err)
	}

	// Run migration twice for idempotency.
	if err := Migrate(db); err != nil {
		t.Fatalf("Migrate v3->v4 failed: %v", err)
	}
	// Override one character field to verify existing values are preserved on rerun.
	if err := db.Model(&Character{}).Where("name = ?", "Bob").Update("creator", "CustomCreator").Error; err != nil {
		t.Fatalf("override Bob creator: %v", err)
	}
	if err := db.Model(&SchemaVersion{}).Where("version = ?", 4).Update("version", 3).Error; err != nil {
		t.Fatalf("rewind schema version to 3 for idempotency check: %v", err)
	}
	if err := Migrate(db); err != nil {
		t.Fatalf("second Migrate v3->v4 failed: %v", err)
	}

	// Verify messages.extra has no SQL DEFAULT (MySQL TEXT compatibility).
	var cols []struct {
		Name      string  `gorm:"column:name"`
		DfltValue *string `gorm:"column:dflt_value"`
	}
	if err := db.Raw("PRAGMA table_info(messages)").Scan(&cols).Error; err != nil {
		t.Fatalf("pragma table_info(messages): %v", err)
	}
	for _, col := range cols {
		if col.Name == "extra" && col.DfltValue != nil {
			t.Fatalf("messages.extra must not have SQL DEFAULT, got %q", *col.DfltValue)
		}
	}

	var sv SchemaVersion
	if err := db.Order("id asc").First(&sv).Error; err != nil {
		t.Fatalf("query schema_version: %v", err)
	}
	if sv.Version != CurrentSchemaVersion {
		t.Fatalf("expected schema_version == %d, got %d", CurrentSchemaVersion, sv.Version)
	}

	// Verify Preset does NOT have st_settings_json column.
	if db.Migrator().HasColumn(&Preset{}, "st_settings_json") {
		t.Fatal("Preset must not have st_settings_json column")
	}

	// Verify message is_hidden defaulted to false.
	var msgs []Message
	if err := db.Order("id asc").Find(&msgs).Error; err != nil {
		t.Fatalf("query messages: %v", err)
	}
	if len(msgs) != 1 || msgs[0].IsHidden {
		t.Fatalf("expected single message with is_hidden=false, got %+v", msgs)
	}

	// Verify Character V3 metadata backfill & ms->s normalization.
	var chars []Character
	if err := db.Order("id asc").Find(&chars).Error; err != nil {
		t.Fatalf("query characters: %v", err)
	}
	c0 := chars[0]
	if c0.Nickname != "Ir" || c0.Creator != "Alice" || c0.CharacterVersion != "1.2.0" || c0.SpecVersion != "3.0" {
		t.Fatalf("unexpected V3 scalar metadata: %+v", c0)
	}
	if len(c0.GroupOnlyGreetings) != 2 || c0.GroupOnlyGreetings[0] != "Group hi 1" {
		t.Fatalf("unexpected group_only_greetings: %+v", c0.GroupOnlyGreetings)
	}
	if len(c0.SourceURLs) != 1 || c0.SourceURLs[0] != "https://example.com/iris" {
		t.Fatalf("unexpected source urls: %+v", c0.SourceURLs)
	}
	if !strings.Contains(string(c0.AssetsJSON), `"ccdefault:"`) {
		t.Fatalf("unexpected assets_json: %q", c0.AssetsJSON)
	}
	if c0.CreationDate == nil || *c0.CreationDate != 1730000000 {
		t.Fatalf("expected CreationDate normalized to 1730000000, got %v", c0.CreationDate)
	}
	if c0.ModificationDate == nil || *c0.ModificationDate != 1730000999 {
		t.Fatalf("expected ModificationDate normalized to 1730000999, got %v", c0.ModificationDate)
	}

	c1 := chars[1]
	if c1.Creator != "CustomCreator" {
		t.Fatalf("expected existing creator preserved on rerun, got %q", c1.Creator)
	}
	if c1.SpecVersion != "2.0" || c1.CreationDate == nil || *c1.CreationDate != 1700000100 || c1.ModificationDate == nil || *c1.ModificationDate != 1700000200 {
		t.Fatalf("unexpected V2 metadata/timestamps: %+v", c1)
	}

	c2 := chars[2]
	if c2.SpecVersion != "" || c2.Creator != "" || c2.CreationDate != nil {
		t.Fatalf("expected corrupt raw_json character untouched, got %+v", c2)
	}

	// Verify PresetEntry backfill.
	var entries []PresetEntry
	if err := db.Order("id asc").Find(&entries).Error; err != nil {
		t.Fatalf("query preset_entries: %v", err)
	}
	e0 := entries[0]
	if e0.InjectionDepth == nil || *e0.InjectionDepth != 4 ||
		e0.InjectionOrder == nil || *e0.InjectionOrder != 100 ||
		len(e0.InjectionTriggers) != 2 || e0.InjectionTriggers[0] != "normal" || e0.InjectionTriggers[1] != "continue" ||
		!e0.ForbidOverrides {
		t.Fatalf("unexpected backfilled main preset entry: %+v", e0)
	}
	e1 := entries[1]
	if e1.InjectionDepth == nil || *e1.InjectionDepth != 0 ||
		e1.InjectionOrder == nil || *e1.InjectionOrder != 0 ||
		len(e1.InjectionTriggers) != 0 || e1.ForbidOverrides {
		t.Fatalf("unexpected backfilled zero_depth preset entry: %+v", e1)
	}
	e2 := entries[2]
	if e2.InjectionDepth != nil || e2.InjectionOrder != nil || len(e2.InjectionTriggers) != 0 || e2.ForbidOverrides {
		t.Fatalf("expected unmatched preset entry untouched, got %+v", e2)
	}

	// Verify ImportReport.Fields JSON round-trip.
	rep := ImportReport{
		Fields: []FieldImportStatus{
			{Field: "assets", Status: "imported", Note: "2 embedded files"},
		},
	}
	rawRep, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal ImportReport: %v", err)
	}
	var decoded ImportReport
	if err := json.Unmarshal(rawRep, &decoded); err != nil {
		t.Fatalf("unmarshal ImportReport: %v", err)
	}
	if len(decoded.Fields) != 1 || decoded.Fields[0].Field != "assets" || decoded.Fields[0].Status != "imported" {
		t.Fatalf("unexpected decoded ImportReport.Fields: %+v", decoded.Fields)
	}
}

func TestMigrateV4ToV5(t *testing.T) {
	db := openTestDB(t)

	if err := db.AutoMigrate(allModels...); err != nil {
		t.Fatalf("AutoMigrate allModels: %v", err)
	}
	if err := db.Create(&SchemaVersion{Version: 4}).Error; err != nil {
		t.Fatalf("seed schema_version=4: %v", err)
	}

	persona := Persona{Name: "Ailelix", IsDefault: true}
	if err := db.Create(&persona).Error; err != nil {
		t.Fatalf("create persona: %v", err)
	}

	book := Lorebook{Name: "MVU Book"}
	if err := db.Create(&book).Error; err != nil {
		t.Fatalf("create lorebook: %v", err)
	}

	// Contents simulate old v4 DB state where MVU entries were disabled and misclassified.
	initVarContent := "好感度: 0\n金钱: 100"
	hybridRuleContent := "---\n变量更新规则:\n  金钱:\n    check: 用 <JSONPatch> 变更金钱"
	outputFmtContent := "---\n变量输出格式:\n  rule:\n    - you must output the update analysis"
	gameplayContent := "<rule_打脸与装逼机制>\n仅在有冲突时触发，提及 <UpdateVariable>。"
	taskRuleContent := "---\n任务生成规则:\n  - 不强逼 {{user}} 打工，记住角色 {{char}}。"
	shortRuleContent := "任务生成规则" // Deliberately a substring of taskRuleContent to test longest-first stripping.
	disabledDLCContent := "<worldview_dlc>\n可选古朝世界观，提及 <UpdateVariable>。"
	yamlRuleContent := "---\n变量更新规则:\n  玩法:\n    宝物事件:\n      type: '[]'"
	ordinaryContent := "普通背景设定"
	customRootRule := "用户自定义根规则：保持简洁。"

	rawCard := `{
		"spec": "chara_card_v2",
		"spec_version": "2.0",
		"data": {
			"name": "万界神豪",
			"character_book": {
				"entries": [
					{"id": 1, "comment": "[InitVar]初始变量", "enabled": false},
					{"id": 2, "comment": "[mvu_update]变量更新规则", "enabled": true},
					{"id": 3, "comment": "[mvu_update]变量输出格式", "enabled": true},
					{"id": 4, "comment": "打脸与装逼机制", "enabled": true},
					{"id": 5, "comment": "任务生成规则", "enabled": true},
					{"id": 6, "comment": "短标题规则", "enabled": true},
					{"id": 7, "comment": "世界观 · 架空古朝 · 皇权江湖", "enabled": false},
					{"id": 8, "comment": "[玩法规则]宝物效果与事件", "enabled": true},
					{"id": 9, "comment": "普通设定", "enabled": false}
				]
			}
		}
	}`

	ch := Character{
		Name:       "万界神豪",
		LorebookID: &book.ID,
		RawJSON:    LongText(rawCard),
		Report: ImportReport{
			MVU: &MVUReport{Signals: []string{"lore_initvar_title"}},
		},
	}
	if err := db.Create(&ch).Error; err != nil {
		t.Fatalf("create character: %v", err)
	}

	// Also seed a non-MVU character whose disabled entry must stay untouched.
	nonMVUBook := Lorebook{Name: "Plain Book"}
	if err := db.Create(&nonMVUBook).Error; err != nil {
		t.Fatalf("create non-MVU lorebook: %v", err)
	}
	nonMVUChar := Character{
		Name:       "Plain",
		LorebookID: &nonMVUBook.ID,
		RawJSON:    `{"data":{"character_book":{"entries":[{"id":1,"comment":"变量更新规则","enabled":true}]}}}`,
	}
	if err := db.Create(&nonMVUChar).Error; err != nil {
		t.Fatalf("create non-MVU character: %v", err)
	}

	seedEntries := []LoreEntry{
		{LorebookID: book.ID, SourceUID: 1, Title: "[InitVar]初始变量", Content: initVarContent, Enabled: false, MVURole: "initvar"},
		{LorebookID: book.ID, SourceUID: 2, Title: "[mvu_update]变量更新规则", Content: hybridRuleContent, Enabled: false, MVURole: "output_format"},
		{LorebookID: book.ID, SourceUID: 3, Title: "[mvu_update]变量输出格式", Content: outputFmtContent, Enabled: false, MVURole: "output_format"},
		{LorebookID: book.ID, SourceUID: 4, Title: "打脸与装逼机制", Content: gameplayContent, Enabled: false, MVURole: "output_format"},
		{LorebookID: book.ID, SourceUID: 5, Title: "任务生成规则", Content: taskRuleContent, Enabled: false, MVURole: "rule"},
		{LorebookID: book.ID, SourceUID: 6, Title: "短标题规则", Content: shortRuleContent, Enabled: false, MVURole: "rule"},
		{LorebookID: book.ID, SourceUID: 7, Title: "世界观 · 架空古朝 · 皇权江湖", Content: disabledDLCContent, Enabled: false, MVURole: "output_format"},
		{LorebookID: book.ID, SourceUID: 8, Title: "[玩法规则]宝物效果与事件", Content: yamlRuleContent, Enabled: false, MVURole: "rule"},
		{LorebookID: book.ID, SourceUID: 9, Title: "普通设定", Content: ordinaryContent, Enabled: false, MVURole: ""},
		{LorebookID: nonMVUBook.ID, SourceUID: 1, Title: "变量更新规则", Content: "普通非MVU规则", Enabled: false, MVURole: ""},
	}
	if err := db.Create(&seedEntries).Error; err != nil {
		t.Fatalf("seed lore entries: %v", err)
	}

	dumpedTemplateRule := strings.Join([]string{customRootRule, shortRuleContent, taskRuleContent, yamlRuleContent}, "\n\n")
	tpl := StateTemplate{
		CharacterID: ch.ID,
		Schema: state.Schema{
			Root: &state.Node{Type: "object", Rule: dumpedTemplateRule},
		},
		Initial: `{}`,
	}
	if err := db.Create(&tpl).Error; err != nil {
		t.Fatalf("create state_template: %v", err)
	}

	chat := Chat{CharacterID: ch.ID, PersonaID: &persona.ID, Title: "Test Chat"}
	if err := db.Create(&chat).Error; err != nil {
		t.Fatalf("create chat: %v", err)
	}
	// Simulate state_schemas created with {{user}}/{{char}} macro substitution.
	expandedTaskRule := state.SubstituteSchemaMacros(
		state.Schema{Root: &state.Node{Rule: taskRuleContent}},
		persona.Name,
		ch.Name,
	).Root.Rule
	ss := StateSchema{
		ChatID: chat.ID,
		Schema: state.Schema{
			Root: &state.Node{
				Type: "object",
				Rule: strings.Join([]string{customRootRule, shortRuleContent, expandedTaskRule, yamlRuleContent}, "\n\n"),
			},
		},
	}
	if err := db.Create(&ss).Error; err != nil {
		t.Fatalf("create state_schema: %v", err)
	}

	// Run v4 -> v5 migration.
	if err := Migrate(db); err != nil {
		t.Fatalf("Migrate v4->v5 failed: %v", err)
	}

	verify := func(phase string) {
		t.Helper()
		var sv SchemaVersion
		if err := db.First(&sv).Error; err != nil {
			t.Fatalf("%s: query schema_version: %v", phase, err)
		}
		if sv.Version != CurrentSchemaVersion {
			t.Fatalf("%s: version = %d, want %d", phase, sv.Version, CurrentSchemaVersion)
		}

		var gotEntries []LoreEntry
		if err := db.Where("lorebook_id = ?", book.ID).Order("source_uid asc").Find(&gotEntries).Error; err != nil {
			t.Fatalf("%s: query entries: %v", phase, err)
		}
		want := map[int]struct {
			role    string
			enabled bool
		}{
			1: {"initvar", false},
			2: {"rule", true},
			3: {"output_format", true},
			4: {"", true},
			5: {"", true},
			6: {"", true},
			7: {"", false},
			8: {"rule", true},
			9: {"", false},
		}
		for _, e := range gotEntries {
			w := want[e.SourceUID]
			if e.MVURole != w.role || e.Enabled != w.enabled {
				t.Errorf("%s: uid %d (%q): got (role=%q, enabled=%v), want (role=%q, enabled=%v)",
					phase, e.SourceUID, e.Title, e.MVURole, e.Enabled, w.role, w.enabled)
			}
		}

		// Non-MVU character entry must stay untouched.
		var plainEntry LoreEntry
		if err := db.Where("lorebook_id = ?", nonMVUBook.ID).First(&plainEntry).Error; err != nil {
			t.Fatalf("%s: query plain entry: %v", phase, err)
		}
		if plainEntry.MVURole != "" || plainEntry.Enabled {
			t.Errorf("%s: non-MVU entry mutated: role=%q enabled=%v", phase, plainEntry.MVURole, plainEntry.Enabled)
		}

		var gotTpl StateTemplate
		if err := db.Where("character_id = ?", ch.ID).First(&gotTpl).Error; err != nil {
			t.Fatalf("%s: query state_template: %v", phase, err)
		}
		if gotTpl.Schema.Root.Rule != customRootRule {
			t.Errorf("%s: state_template root.rule = %q, want %q", phase, gotTpl.Schema.Root.Rule, customRootRule)
		}

		var gotSS StateSchema
		if err := db.Where("chat_id = ?", chat.ID).First(&gotSS).Error; err != nil {
			t.Fatalf("%s: query state_schema: %v", phase, err)
		}
		if gotSS.Schema.Root.Rule != customRootRule {
			t.Errorf("%s: state_schema root.rule = %q, want %q", phase, gotSS.Schema.Root.Rule, customRootRule)
		}
	}

	verify("first run")

	// Simulate user manually disabling uid=2 after migration, then rewind schema_version to verify idempotency.
	if err := db.Model(&LoreEntry{}).Where("lorebook_id = ? AND source_uid = ?", book.ID, 2).Update("enabled", false).Error; err != nil {
		t.Fatalf("disable uid 2: %v", err)
	}
	if err := Migrate(db); err != nil {
		t.Fatalf("second Migrate (idempotent no-op) failed: %v", err)
	}
	var uid2 LoreEntry
	if err := db.Where("lorebook_id = ? AND source_uid = ?", book.ID, 2).First(&uid2).Error; err != nil {
		t.Fatalf("query uid 2: %v", err)
	}
	if uid2.Enabled {
		t.Fatal("idempotent rerun at v5 must not overwrite user changes")
	}

	// Also verify re-running migrateV4ToV5 directly does not disturb already-cleaned state.
	if err := db.Model(&LoreEntry{}).Where("lorebook_id = ? AND source_uid = ?", book.ID, 2).Update("enabled", true).Error; err != nil {
		t.Fatalf("re-enable uid 2: %v", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error { return migrateV4ToV5(tx) }); err != nil {
		t.Fatalf("rerun migrateV4ToV5: %v", err)
	}
	verify("direct rerun")
}

func TestMigrateV4ToV5ToV6WithCopy(t *testing.T) {
	db := openTestDB(t)
	if err := db.AutoMigrate(allModels...); err != nil {
		t.Fatalf("AutoMigrate allModels: %v", err)
	}
	if err := db.Create(&SchemaVersion{Version: 4}).Error; err != nil {
		t.Fatalf("seed schema_version=4: %v", err)
	}

	rawCard := `{
		"spec": "chara_card_v2",
		"spec_version": "2.0",
		"data": {
			"name": "MVUCard",
			"character_book": {
				"entries": [
					{"id": 1, "comment": "[mvu_update]变量更新规则", "enabled": true},
					{"id": 2, "comment": "正文输出格式", "enabled": true},
					{"id": 3, "comment": "作者禁用规则", "enabled": false}
				]
			}
		}
	}`
	origBook := Lorebook{Name: "MVU Book", RawJSON: LongText(rawCard)}
	if err := db.Create(&origBook).Error; err != nil {
		t.Fatalf("create orig book: %v", err)
	}
	ch := Character{
		Name:       "MVUCard",
		LorebookID: &origBook.ID,
		RawJSON:    LongText(rawCard),
		Report:     ImportReport{MVU: &MVUReport{Signals: []string{"lore_initvar_title"}}},
	}
	if err := db.Create(&ch).Error; err != nil {
		t.Fatalf("create char: %v", err)
	}
	if err := db.Model(&origBook).Update("character_id", ch.ID).Error; err != nil {
		t.Fatalf("link orig book: %v", err)
	}
	copyBook := Lorebook{Name: "MVU Book 副本", RawJSON: LongText(rawCard)}
	if err := db.Create(&copyBook).Error; err != nil {
		t.Fatalf("create copy book: %v", err)
	}
	chat := Chat{CharacterID: ch.ID, Title: "Chat With Copy"}
	if err := db.Create(&chat).Error; err != nil {
		t.Fatalf("create chat: %v", err)
	}
	if err := db.Create(&ChatLorebook{ChatID: chat.ID, LorebookID: copyBook.ID, Position: 0}).Error; err != nil {
		t.Fatalf("bind copy book: %v", err)
	}

	ruleContent := "---\n变量更新规则:\n  金钱: 用 <JSONPatch> 变更"
	proseContent := "每段不超过三行，对白单独成行。"
	if err := db.Create(&[]LoreEntry{
		{LorebookID: origBook.ID, SourceUID: 1, Title: "[mvu_update]变量更新规则", Content: ruleContent, Enabled: false, MVURole: "rule"},
		{LorebookID: origBook.ID, SourceUID: 2, Title: "正文输出格式", Content: proseContent, Enabled: true, MVURole: ""},
		{LorebookID: origBook.ID, SourceUID: 3, Title: "作者禁用规则", Content: "变量更新规则: 关", Enabled: false, MVURole: "rule"},
		{LorebookID: copyBook.ID, SourceUID: 1, Title: "[mvu_update]变量更新规则", Content: ruleContent, Enabled: false, MVURole: "rule"},
		{LorebookID: copyBook.ID, SourceUID: 2, Title: "正文输出格式", Content: proseContent, Enabled: true, MVURole: ""},
		{LorebookID: copyBook.ID, SourceUID: 3, Title: "作者禁用规则", Content: "变量更新规则: 关", Enabled: false, MVURole: "rule"},
	}).Error; err != nil {
		t.Fatalf("seed entries: %v", err)
	}
	if err := db.Create(&StateSchema{
		ChatID: chat.ID,
		Schema: state.Schema{Root: &state.Node{Type: "object", Rule: ruleContent}},
	}).Error; err != nil {
		t.Fatalf("create state_schema: %v", err)
	}

	if err := Migrate(db); err != nil {
		t.Fatalf("Migrate v4->v5->v6 failed: %v", err)
	}

	var gotCopy Lorebook
	if err := db.First(&gotCopy, copyBook.ID).Error; err != nil {
		t.Fatalf("load copy book: %v", err)
	}
	if gotCopy.SourceLorebookID == nil || *gotCopy.SourceLorebookID != origBook.ID {
		t.Fatalf("copy source_lorebook_id = %v, want %d", gotCopy.SourceLorebookID, origBook.ID)
	}

	for label, bookID := range map[string]uint64{"orig": origBook.ID, "copy": copyBook.ID} {
		var rows []LoreEntry
		if err := db.Where("lorebook_id = ?", bookID).Order("source_uid asc").Find(&rows).Error; err != nil {
			t.Fatalf("query %s entries: %v", label, err)
		}
		if rows[0].MVURole != "rule" || !rows[0].Enabled {
			t.Errorf("%s uid=1: got (%q, %v), want (\"rule\", true)", label, rows[0].MVURole, rows[0].Enabled)
		}
		if rows[1].MVURole != "" || !rows[1].Enabled {
			t.Errorf("%s uid=2: got (%q, %v), want (\"\", true)", label, rows[1].MVURole, rows[1].Enabled)
		}
		if rows[2].MVURole != "rule" || rows[2].Enabled {
			t.Errorf("%s uid=3: got (%q, %v), want (\"rule\", false)", label, rows[2].MVURole, rows[2].Enabled)
		}
	}

	var gotSS StateSchema
	if err := db.Where("chat_id = ?", chat.ID).First(&gotSS).Error; err != nil {
		t.Fatalf("query state_schema: %v", err)
	}
	if gotSS.Schema.Root.Rule != "" {
		t.Fatalf("state_schema root.rule = %q, want empty", gotSS.Schema.Root.Rule)
	}
}

func TestMigrateV5ToV6(t *testing.T) {
	db := openTestDB(t)

	if err := db.AutoMigrate(allModels...); err != nil {
		t.Fatalf("AutoMigrate allModels: %v", err)
	}
	if err := db.Create(&SchemaVersion{Version: 5}).Error; err != nil {
		t.Fatalf("seed schema_version=5: %v", err)
	}

	rawCard := `{
		"spec": "chara_card_v2",
		"spec_version": "2.0",
		"data": {
			"name": "MVUCard",
			"character_book": {
				"entries": [
					{"id": 1, "comment": "[InitVar]初始变量", "enabled": false},
					{"id": 2, "comment": "[mvu_update]变量更新规则", "enabled": true},
					{"id": 3, "comment": "[mvu_update]变量输出格式", "enabled": true},
					{"id": 4, "comment": "正文输出格式", "enabled": true},
					{"id": 5, "comment": "打脸与装逼机制", "enabled": true},
					{"id": 6, "comment": "作者禁用规则", "enabled": false},
					{"id": 7, "comment": "普通禁用设定", "enabled": false}
				]
			}
		}
	}`

	origBook := Lorebook{Name: "MVU Book", RawJSON: LongText(rawCard)}
	if err := db.Create(&origBook).Error; err != nil {
		t.Fatalf("create orig book: %v", err)
	}
	ch := Character{
		Name:       "MVUCard",
		LorebookID: &origBook.ID,
		RawJSON:    LongText(rawCard),
		Report:     ImportReport{MVU: &MVUReport{Signals: []string{"lore_initvar_title"}}},
	}
	if err := db.Create(&ch).Error; err != nil {
		t.Fatalf("create character: %v", err)
	}
	if err := db.Model(&origBook).Update("character_id", ch.ID).Error; err != nil {
		t.Fatalf("link orig book character_id: %v", err)
	}

	// Chat-local copy created before v5 (unmarked, renamed by user, shared by two chats).
	copyBook := Lorebook{Name: "玩家自改世界书", RawJSON: LongText(rawCard)}
	if err := db.Create(&copyBook).Error; err != nil {
		t.Fatalf("create copy book: %v", err)
	}
	// Another copy matched via "<orig> 副本" when both raw_json are empty.
	emptyOrig := Lorebook{Name: "Empty Raw Orig"}
	if err := db.Create(&emptyOrig).Error; err != nil {
		t.Fatalf("create empty orig: %v", err)
	}
	emptyChar := Character{
		Name:       "EmptyRawChar",
		LorebookID: &emptyOrig.ID,
		RawJSON:    LongText(rawCard),
		Report:     ImportReport{MVU: &MVUReport{Signals: []string{"lore_initvar_title"}}},
	}
	if err := db.Create(&emptyChar).Error; err != nil {
		t.Fatalf("create empty char: %v", err)
	}
	if err := db.Model(&emptyOrig).Update("character_id", emptyChar.ID).Error; err != nil {
		t.Fatalf("link empty orig character_id: %v", err)
	}
	emptyCopy := Lorebook{Name: "Empty Raw Orig 副本"}
	if err := db.Create(&emptyCopy).Error; err != nil {
		t.Fatalf("create empty copy: %v", err)
	}

	// Unrelated lorebook bound to the same chat must remain untouched.
	unrelatedBook := Lorebook{Name: "Unrelated Extra", RawJSON: LongText(`{"entries":{}}`)}
	if err := db.Create(&unrelatedBook).Error; err != nil {
		t.Fatalf("create unrelated book: %v", err)
	}

	// Non-MVU character and its copy must not have entries mutated.
	plainRaw := `{"data":{"character_book":{"entries":[{"id":1,"comment":"变量更新规则","enabled":true}]}}}`
	plainOrig := Lorebook{Name: "Plain Book", RawJSON: LongText(plainRaw)}
	if err := db.Create(&plainOrig).Error; err != nil {
		t.Fatalf("create plain orig: %v", err)
	}
	plainChar := Character{Name: "PlainChar", LorebookID: &plainOrig.ID, RawJSON: LongText(plainRaw)}
	if err := db.Create(&plainChar).Error; err != nil {
		t.Fatalf("create plain char: %v", err)
	}
	if err := db.Model(&plainOrig).Update("character_id", plainChar.ID).Error; err != nil {
		t.Fatalf("link plain orig character_id: %v", err)
	}
	plainCopy := Lorebook{Name: "Plain Book 副本", RawJSON: LongText(plainRaw)}
	if err := db.Create(&plainCopy).Error; err != nil {
		t.Fatalf("create plain copy: %v", err)
	}

	chats := []Chat{
		{CharacterID: ch.ID, Title: "Chat 1"},
		{CharacterID: ch.ID, Title: "Chat 2"},
		{CharacterID: emptyChar.ID, Title: "Chat Empty"},
		{CharacterID: plainChar.ID, Title: "Chat Plain"},
	}
	if err := db.Create(&chats).Error; err != nil {
		t.Fatalf("create chats: %v", err)
	}
	if err := db.Create(&[]ChatLorebook{
		{ChatID: chats[0].ID, LorebookID: copyBook.ID, Position: 0},
		{ChatID: chats[0].ID, LorebookID: unrelatedBook.ID, Position: 1},
		{ChatID: chats[1].ID, LorebookID: copyBook.ID, Position: 0},
		{ChatID: chats[2].ID, LorebookID: emptyCopy.ID, Position: 0},
		{ChatID: chats[3].ID, LorebookID: plainCopy.ID, Position: 0},
	}).Error; err != nil {
		t.Fatalf("create chat_lorebooks: %v", err)
	}

	proseContent := "每段不超过三行，对白单独成行。"
	gameplayContent := "<rule>\n战斗时在 <UpdateVariable> 记录名望。"
	ruleContent := "---\n变量更新规则:\n  金钱: 用 <JSONPatch> 变更"
	fmtContent := "---\n变量输出格式:\n  rule: []"

	seed := []LoreEntry{
		// Character book (already passed through v5; uid=4 was misclassified by bug 3 and user turned it off).
		{LorebookID: origBook.ID, SourceUID: 1, Title: "[InitVar]初始变量", Content: "hp: 100", Enabled: false, MVURole: "initvar"},
		{LorebookID: origBook.ID, SourceUID: 2, Title: "[mvu_update]变量更新规则", Content: ruleContent, Enabled: false, MVURole: "rule"}, // user turned off after v5
		{LorebookID: origBook.ID, SourceUID: 3, Title: "[mvu_update]变量输出格式", Content: fmtContent, Enabled: true, MVURole: "output_format"},
		{LorebookID: origBook.ID, SourceUID: 4, Title: "正文输出格式", Content: proseContent, Enabled: false, MVURole: "output_format"},

		// Renamed chat-local copy (never touched by v5).
		{LorebookID: copyBook.ID, SourceUID: 1, Title: "[InitVar]初始变量", Content: "hp: 100", Enabled: false, MVURole: "initvar"},
		{LorebookID: copyBook.ID, SourceUID: 2, Title: "[mvu_update]变量更新规则", Content: ruleContent, Enabled: false, MVURole: "rule"},
		{LorebookID: copyBook.ID, SourceUID: 3, Title: "[mvu_update]变量输出格式", Content: fmtContent, Enabled: false, MVURole: "output_format"},
		{LorebookID: copyBook.ID, SourceUID: 4, Title: "正文输出格式", Content: proseContent, Enabled: false, MVURole: "output_format"},
		{LorebookID: copyBook.ID, SourceUID: 5, Title: "打脸与装逼机制", Content: gameplayContent, Enabled: false, MVURole: "output_format"},
		{LorebookID: copyBook.ID, SourceUID: 6, Title: "作者禁用规则", Content: "变量更新规则: 禁用", Enabled: false, MVURole: "rule"},
		{LorebookID: copyBook.ID, SourceUID: 7, Title: "普通禁用设定", Content: "背景", Enabled: false, MVURole: ""},

		// Empty raw_json copy (matched via "<orig> 副本" + chat binding).
		{LorebookID: emptyCopy.ID, SourceUID: 2, Title: "[mvu_update]变量更新规则", Content: ruleContent, Enabled: false, MVURole: "rule"},

		// Unrelated bound book.
		{LorebookID: unrelatedBook.ID, SourceUID: 1, Title: "正文输出格式", Content: proseContent, Enabled: false, MVURole: "output_format"},

		// Non-MVU character copy.
		{LorebookID: plainCopy.ID, SourceUID: 1, Title: "变量更新规则", Content: "普通非MVU规则", Enabled: false, MVURole: ""},
	}
	if err := db.Create(&seed).Error; err != nil {
		t.Fatalf("seed entries: %v", err)
	}

	if err := Migrate(db); err != nil {
		t.Fatalf("Migrate v5->v6 failed: %v", err)
	}

	var sv SchemaVersion
	if err := db.First(&sv).Error; err != nil {
		t.Fatalf("query schema_version: %v", err)
	}
	if sv.Version != 7 {
		t.Fatalf("schema_version = %d, want 7", sv.Version)
	}

	// Verify source_lorebook_id markers backfilled on copies and NOT on unrelated book.
	for name, tc := range map[string]struct {
		id   uint64
		want *uint64
	}{
		"renamed copy":   {copyBook.ID, &origBook.ID},
		"empty raw copy": {emptyCopy.ID, &emptyOrig.ID},
		"unrelated":      {unrelatedBook.ID, nil},
		"plain copy":     {plainCopy.ID, &plainOrig.ID},
	} {
		var lb Lorebook
		if err := db.First(&lb, tc.id).Error; err != nil {
			t.Fatalf("load %s: %v", name, err)
		}
		if (lb.SourceLorebookID == nil) != (tc.want == nil) || (tc.want != nil && *lb.SourceLorebookID != *tc.want) {
			t.Errorf("%s: source_lorebook_id = %v, want %v", name, lb.SourceLorebookID, tc.want)
		}
	}

	checkBook := func(label string, bookID uint64, want map[int]struct {
		role    string
		enabled bool
	}) {
		t.Helper()
		var rows []LoreEntry
		if err := db.Where("lorebook_id = ?", bookID).Order("source_uid asc").Find(&rows).Error; err != nil {
			t.Fatalf("%s: query entries: %v", label, err)
		}
		for _, e := range rows {
			w := want[e.SourceUID]
			if e.MVURole != w.role || e.Enabled != w.enabled {
				t.Errorf("%s uid=%d (%q): got (role=%q, enabled=%v), want (role=%q, enabled=%v)",
					label, e.SourceUID, e.Title, e.MVURole, e.Enabled, w.role, w.enabled)
			}
		}
	}

	// Character book: v5 already ran, so enabled flags (including user-disabled uid=2) stay as-is; uid=4 role cleared.
	checkBook("origBook", origBook.ID, map[int]struct {
		role    string
		enabled bool
	}{
		1: {"initvar", false},
		2: {"rule", false},
		3: {"output_format", true},
		4: {"", false},
	})

	// Renamed chat-local copy: rules restored, prose output format role cleared without enabling,
	// gameplay entry mentioning <UpdateVariable> cleared and enabled, author-disabled and ordinary-disabled untouched.
	checkBook("copyBook", copyBook.ID, map[int]struct {
		role    string
		enabled bool
	}{
		1: {"initvar", false},
		2: {"rule", true},
		3: {"output_format", true},
		4: {"", false},
		5: {"", true},
		6: {"rule", false},
		7: {"", false},
	})

	checkBook("emptyCopy", emptyCopy.ID, map[int]struct {
		role    string
		enabled bool
	}{
		2: {"rule", true},
	})

	checkBook("unrelatedBook", unrelatedBook.ID, map[int]struct {
		role    string
		enabled bool
	}{
		1: {"output_format", false},
	})

	checkBook("plainCopy", plainCopy.ID, map[int]struct {
		role    string
		enabled bool
	}{
		1: {"", false},
	})

	// Direct rerun of migrateV5ToV6 must be idempotent and not revert user disabling uid=2 in copyBook.
	if err := db.Model(&LoreEntry{}).Where("lorebook_id = ? AND source_uid = ?", copyBook.ID, 2).Update("enabled", false).Error; err != nil {
		t.Fatalf("disable copy uid 2: %v", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error { return migrateV5ToV6(tx) }); err != nil {
		t.Fatalf("rerun migrateV5ToV6: %v", err)
	}
	var afterRerun LoreEntry
	if err := db.Where("lorebook_id = ? AND source_uid = ?", copyBook.ID, 2).First(&afterRerun).Error; err != nil {
		t.Fatalf("query copy uid 2: %v", err)
	}
	// Note: because v6 only sees copyBook.SourceLorebookID != nil, wait — if a copy was already marked
	// by v6 on the first run, re-running migrateV5ToV6 sees it already migrated (or still repairs if unmarked)!
	if afterRerun.Enabled {
		t.Fatal("idempotent rerun of migrateV5ToV6 must not re-enable a user-disabled entry after v6 already marked the copy")
	}
}

func TestMigrateV5ToV6DuplicateRawJSONCopyAssignment(t *testing.T) {
	db := openTestDB(t)
	if err := db.AutoMigrate(allModels...); err != nil {
		t.Fatalf("AutoMigrate allModels: %v", err)
	}
	if err := db.Create(&SchemaVersion{Version: 5}).Error; err != nil {
		t.Fatalf("seed schema_version=5: %v", err)
	}

	rawCard := `{
		"spec": "chara_card_v2",
		"spec_version": "2.0",
		"data": {
			"name": "DupCard",
			"character_book": {
				"entries": [
					{"id": 1, "comment": "[mvu_update]变量更新规则", "enabled": true},
					{"id": 2, "comment": "正文输出格式", "enabled": true},
					{"id": 3, "comment": "作者禁用规则", "enabled": false}
				]
			}
		}
	}`
	ruleContent := "---\n变量更新规则:\n  金钱: 用 <JSONPatch> 变更"
	proseContent := "每段不超过三行，对白单独成行。"

	// Two separate imports of the exact same card (identical raw_json).
	bookA := Lorebook{Name: "DupCard Book", RawJSON: LongText(rawCard)}
	bookB := Lorebook{Name: "DupCard Book", RawJSON: LongText(rawCard)}
	if err := db.Create(&bookA).Error; err != nil {
		t.Fatalf("create bookA: %v", err)
	}
	if err := db.Create(&bookB).Error; err != nil {
		t.Fatalf("create bookB: %v", err)
	}
	charA := Character{
		Name:       "DupCard A",
		LorebookID: &bookA.ID,
		RawJSON:    LongText(rawCard),
		Report:     ImportReport{MVU: &MVUReport{Signals: []string{"lore_initvar_title"}}},
	}
	charB := Character{
		Name:       "DupCard B",
		LorebookID: &bookB.ID,
		RawJSON:    LongText(rawCard),
		Report:     ImportReport{MVU: &MVUReport{Signals: []string{"lore_initvar_title"}}},
	}
	if err := db.Create(&charA).Error; err != nil {
		t.Fatalf("create charA: %v", err)
	}
	if err := db.Create(&charB).Error; err != nil {
		t.Fatalf("create charB: %v", err)
	}
	if err := db.Model(&bookA).Update("character_id", charA.ID).Error; err != nil {
		t.Fatalf("link bookA: %v", err)
	}
	if err := db.Model(&bookB).Update("character_id", charB.ID).Error; err != nil {
		t.Fatalf("link bookB: %v", err)
	}

	// Copy for A, copy only for B (renamed), unbound copy, and copy bound to both A and B.
	copyA := Lorebook{Name: "A 的副本", RawJSON: LongText(rawCard)}
	copyB := Lorebook{Name: "B 的副本", RawJSON: LongText(rawCard)}
	copyUnbound := Lorebook{Name: "未绑定副本", RawJSON: LongText(rawCard)}
	copySharedAB := Lorebook{Name: "AB 共用副本", RawJSON: LongText(rawCard)}
	for _, cp := range []*Lorebook{&copyA, &copyB, &copyUnbound, &copySharedAB} {
		if err := db.Create(cp).Error; err != nil {
			t.Fatalf("create copy %s: %v", cp.Name, err)
		}
	}

	// Same ambiguity for empty raw_json name fallback.
	emptyA := Lorebook{Name: "DupEmpty"}
	emptyB := Lorebook{Name: "DupEmpty"}
	if err := db.Create(&emptyA).Error; err != nil {
		t.Fatalf("create emptyA: %v", err)
	}
	if err := db.Create(&emptyB).Error; err != nil {
		t.Fatalf("create emptyB: %v", err)
	}
	emptyCharA := Character{
		Name:       "DupEmpty A",
		LorebookID: &emptyA.ID,
		RawJSON:    LongText(rawCard),
		Report:     ImportReport{MVU: &MVUReport{Signals: []string{"lore_initvar_title"}}},
	}
	emptyCharB := Character{
		Name:       "DupEmpty B",
		LorebookID: &emptyB.ID,
		RawJSON:    LongText(rawCard),
		Report:     ImportReport{MVU: &MVUReport{Signals: []string{"lore_initvar_title"}}},
	}
	if err := db.Create(&emptyCharA).Error; err != nil {
		t.Fatalf("create emptyCharA: %v", err)
	}
	if err := db.Create(&emptyCharB).Error; err != nil {
		t.Fatalf("create emptyCharB: %v", err)
	}
	if err := db.Model(&emptyA).Update("character_id", emptyCharA.ID).Error; err != nil {
		t.Fatalf("link emptyA: %v", err)
	}
	if err := db.Model(&emptyB).Update("character_id", emptyCharB.ID).Error; err != nil {
		t.Fatalf("link emptyB: %v", err)
	}
	emptyCopyB := Lorebook{Name: "DupEmpty 副本"}
	emptyCopyUnbound := Lorebook{Name: "DupEmpty 副本"}
	if err := db.Create(&emptyCopyB).Error; err != nil {
		t.Fatalf("create emptyCopyB: %v", err)
	}
	if err := db.Create(&emptyCopyUnbound).Error; err != nil {
		t.Fatalf("create emptyCopyUnbound: %v", err)
	}

	chats := []Chat{
		{CharacterID: charA.ID, Title: "Chat A"},
		{CharacterID: charB.ID, Title: "Chat B"},
		{CharacterID: emptyCharB.ID, Title: "Empty Chat B"},
	}
	if err := db.Create(&chats).Error; err != nil {
		t.Fatalf("create chats: %v", err)
	}
	if err := db.Create(&[]ChatLorebook{
		{ChatID: chats[0].ID, LorebookID: copyA.ID, Position: 0},
		{ChatID: chats[0].ID, LorebookID: copySharedAB.ID, Position: 1},
		{ChatID: chats[1].ID, LorebookID: copyB.ID, Position: 0},
		{ChatID: chats[1].ID, LorebookID: copySharedAB.ID, Position: 1},
		{ChatID: chats[2].ID, LorebookID: emptyCopyB.ID, Position: 0},
	}).Error; err != nil {
		t.Fatalf("create chat_lorebooks: %v", err)
	}

	// Seed disabled rules and misclassified prose entries across all copies.
	for _, bookID := range []uint64{copyA.ID, copyB.ID, copyUnbound.ID, copySharedAB.ID, emptyCopyB.ID} {
		if err := db.Create(&[]LoreEntry{
			{LorebookID: bookID, SourceUID: 1, Title: "[mvu_update]变量更新规则", Content: ruleContent, Enabled: false, MVURole: "rule"},
			{LorebookID: bookID, SourceUID: 2, Title: "正文输出格式", Content: proseContent, Enabled: false, MVURole: "output_format"},
			{LorebookID: bookID, SourceUID: 3, Title: "作者禁用规则", Content: "变量更新规则: 关", Enabled: false, MVURole: "rule"},
		}).Error; err != nil {
			t.Fatalf("seed entries for book %d: %v", bookID, err)
		}
	}

	if err := Migrate(db); err != nil {
		t.Fatalf("Migrate v5->v6 failed: %v", err)
	}

	wantSources := []struct {
		name string
		id   uint64
		want *uint64
	}{
		{"copyA", copyA.ID, &bookA.ID},
		{"copyB", copyB.ID, &bookB.ID},
		{"copyUnbound", copyUnbound.ID, &bookA.ID},
		{"copySharedAB", copySharedAB.ID, &bookA.ID},
		{"emptyCopyB", emptyCopyB.ID, &emptyB.ID},
		{"emptyCopyUnbound", emptyCopyUnbound.ID, nil},
	}
	checkSources := func(phase string) {
		t.Helper()
		for _, tc := range wantSources {
			var lb Lorebook
			if err := db.First(&lb, tc.id).Error; err != nil {
				t.Fatalf("%s: load %s: %v", phase, tc.name, err)
			}
			if (lb.SourceLorebookID == nil) != (tc.want == nil) || (tc.want != nil && *lb.SourceLorebookID != *tc.want) {
				var got any
				if lb.SourceLorebookID != nil {
					got = *lb.SourceLorebookID
				}
				var want any
				if tc.want != nil {
					want = *tc.want
				}
				t.Errorf("%s: %s source_lorebook_id = %v, want %v", phase, tc.name, got, want)
			}
		}
	}
	checkSources("first run")

	// All matched copies must have been repaired once (uid=1 enabled, uid=2 role cleared and still disabled, uid=3 still disabled).
	for _, bookID := range []uint64{copyA.ID, copyB.ID, copyUnbound.ID, copySharedAB.ID, emptyCopyB.ID} {
		var rows []LoreEntry
		if err := db.Where("lorebook_id = ?", bookID).Order("source_uid asc").Find(&rows).Error; err != nil {
			t.Fatalf("query entries for book %d: %v", bookID, err)
		}
		if rows[0].MVURole != "rule" || !rows[0].Enabled {
			t.Errorf("book %d uid=1: got (%q, %v), want (\"rule\", true)", bookID, rows[0].MVURole, rows[0].Enabled)
		}
		if rows[1].MVURole != "" || rows[1].Enabled {
			t.Errorf("book %d uid=2: got (%q, %v), want (\"\", false)", bookID, rows[1].MVURole, rows[1].Enabled)
		}
		if rows[2].MVURole != "rule" || rows[2].Enabled {
			t.Errorf("book %d uid=3: got (%q, %v), want (\"rule\", false)", bookID, rows[2].MVURole, rows[2].Enabled)
		}
	}

	// Rerun idempotency: user disables uid=1 on every copy, then rerun migrateV5ToV6 directly.
	allCopies := []uint64{copyA.ID, copyB.ID, copyUnbound.ID, copySharedAB.ID, emptyCopyB.ID}
	if err := db.Model(&LoreEntry{}).Where("lorebook_id IN ? AND source_uid = ?", allCopies, 1).Update("enabled", false).Error; err != nil {
		t.Fatalf("disable uid=1 on copies: %v", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error { return migrateV5ToV6(tx) }); err != nil {
		t.Fatalf("rerun migrateV5ToV6: %v", err)
	}
	checkSources("rerun")
	for _, bookID := range allCopies {
		var e LoreEntry
		if err := db.Where("lorebook_id = ? AND source_uid = ?", bookID, 1).First(&e).Error; err != nil {
			t.Fatalf("query book %d uid=1 after rerun: %v", bookID, err)
		}
		if e.Enabled {
			t.Errorf("book %d uid=1 was re-enabled on rerun", bookID)
		}
	}
}

func TestMigrateV6ToV7(t *testing.T) {
	db := openTestDB(t)
	if err := Migrate(db); err != nil {
		t.Fatalf("initial Migrate: %v", err)
	}

	if err := db.Model(&SchemaVersion{}).Where("id > 0").Update("version", 6).Error; err != nil {
		t.Fatalf("rewind schema_version to 6: %v", err)
	}

	prov := Provider{Name: "BGProv", Source: SourceCustomOpenAIChat}
	if err := db.Create(&prov).Error; err != nil {
		t.Fatalf("create provider: %v", err)
	}
	writePreset := Preset{Name: "Writing", Kind: "writing"}
	bgPreset := Preset{Name: "BuiltInBG", Kind: "background", Builtin: true}
	if err := db.Create(&writePreset).Error; err != nil {
		t.Fatalf("create writing preset: %v", err)
	}
	if err := db.Create(&bgPreset).Error; err != nil {
		t.Fatalf("create bg preset: %v", err)
	}
	writeEntry := PresetEntry{PresetID: writePreset.ID, Identifier: "main", Content: "keep", Enabled: true}
	bgEntry := PresetEntry{PresetID: bgPreset.ID, Identifier: "memory_compaction", Content: "old", Enabled: true}
	if err := db.Create(&writeEntry).Error; err != nil {
		t.Fatalf("create writing entry: %v", err)
	}
	if err := db.Create(&bgEntry).Error; err != nil {
		t.Fatalf("create bg entry: %v", err)
	}
	writeRx := RegexScript{Scope: "preset", OwnerID: writePreset.ID, Name: "keep-rx"}
	bgRx := RegexScript{Scope: "preset", OwnerID: bgPreset.ID, Name: "drop-rx"}
	if err := db.Create(&writeRx).Error; err != nil {
		t.Fatalf("create writing rx: %v", err)
	}
	if err := db.Create(&bgRx).Error; err != nil {
		t.Fatalf("create bg rx: %v", err)
	}
	bgProf := ModelProfile{Name: "OldBG", ProviderID: prov.ID, ModelID: "bg-fast-model", PresetID: &bgPreset.ID}
	if err := db.Create(&bgProf).Error; err != nil {
		t.Fatalf("create bg profile: %v", err)
	}
	if err := db.Create(&Setting{Key: "background_profile_id", Value: strconv.FormatUint(bgProf.ID, 10)}).Error; err != nil {
		t.Fatalf("create bg setting: %v", err)
	}

	ch := Chat{CharacterID: 1, Title: "c"}
	_ = db.Create(&ch).Error
	mvKeep := MemoryVersion{ChatID: ch.ID, AnchorMessageID: 1, Abstract: "keep"}
	mvOrphan := MemoryVersion{ChatID: ch.ID, AnchorMessageID: 1, Abstract: "orphan"}
	_ = db.Create(&mvKeep).Error
	_ = db.Create(&mvOrphan).Error
	msg := Message{ChatID: ch.ID, Role: "assistant", Content: "hi", MemoryVersionID: &mvKeep.ID}
	_ = db.Create(&msg).Error

	// Run v6 -> v7 migration.
	if err := Migrate(db); err != nil {
		t.Fatalf("Migrate v6->v7: %v", err)
	}

	var sv SchemaVersion
	if err := db.Order("id asc").First(&sv).Error; err != nil || sv.Version != 7 {
		t.Fatalf("schema_version = %d err=%v, want 7", sv.Version, err)
	}

	// 1. Orphan deleted, referenced preserved.
	var mvs []MemoryVersion
	if err := db.Find(&mvs).Error; err != nil {
		t.Fatalf("find memory_versions: %v", err)
	}
	if len(mvs) != 1 || mvs[0].ID != mvKeep.ID {
		t.Fatalf("memory_versions after migration = %+v, want only %d", mvs, mvKeep.ID)
	}

	// 2. background_profile_id migrated to background_provider_id + background_model, legacy deleted.
	var legacy Setting
	if err := db.Where("key = ?", "background_profile_id").First(&legacy).Error; err == nil {
		t.Fatalf("legacy background_profile_id setting still exists: %+v", legacy)
	}
	var provSet, modelSet Setting
	if err := db.Where("key = ?", "background_provider_id").First(&provSet).Error; err != nil || provSet.Value != strconv.FormatUint(prov.ID, 10) {
		t.Fatalf("background_provider_id = %+v err=%v, want %d", provSet, err, prov.ID)
	}
	if err := db.Where("key = ?", "background_model").First(&modelSet).Error; err != nil || modelSet.Value != "bg-fast-model" {
		t.Fatalf("background_model = %+v err=%v, want bg-fast-model", modelSet, err)
	}

	// 3. Background preset/entry/regex deleted; profile preserved with preset_id=NULL; writing preset intact.
	var bgPresetCnt, bgEntryCnt, bgRxCnt int64
	db.Model(&Preset{}).Where("id = ?", bgPreset.ID).Count(&bgPresetCnt)
	db.Model(&PresetEntry{}).Where("preset_id = ?", bgPreset.ID).Count(&bgEntryCnt)
	db.Model(&RegexScript{}).Where("scope = ? AND owner_id = ?", "preset", bgPreset.ID).Count(&bgRxCnt)
	if bgPresetCnt != 0 || bgEntryCnt != 0 || bgRxCnt != 0 {
		t.Fatalf("background preset artifacts left behind: presets=%d entries=%d rx=%d", bgPresetCnt, bgEntryCnt, bgRxCnt)
	}
	var profAfter ModelProfile
	if err := db.First(&profAfter, bgProf.ID).Error; err != nil {
		t.Fatalf("profile row was deleted instead of kept: %v", err)
	}
	if profAfter.PresetID != nil {
		t.Fatalf("profile.preset_id = %v, want nil", *profAfter.PresetID)
	}
	var wPresetCnt, wEntryCnt, wRxCnt int64
	db.Model(&Preset{}).Where("id = ?", writePreset.ID).Count(&wPresetCnt)
	db.Model(&PresetEntry{}).Where("id = ?", writeEntry.ID).Count(&wEntryCnt)
	db.Model(&RegexScript{}).Where("id = ?", writeRx.ID).Count(&wRxCnt)
	if wPresetCnt != 1 || wEntryCnt != 1 || wRxCnt != 1 {
		t.Fatalf("writing preset damaged: preset=%d entry=%d rx=%d", wPresetCnt, wEntryCnt, wRxCnt)
	}

	// Idempotency: re-running Migrate is a no-op.
	if err := Migrate(db); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}

	// Unset background_profile_id stays follow-chat.
	db2 := openTestDB(t)
	_ = Migrate(db2)
	_ = db2.Model(&SchemaVersion{}).Where("id > 0").Update("version", 6).Error
	_ = db2.Create(&Setting{Key: "background_profile_id", Value: ""}).Error
	if err := Migrate(db2); err != nil {
		t.Fatalf("Migrate unset bg: %v", err)
	}
	var cnt int64
	db2.Model(&Setting{}).Where("key IN ?", []string{"background_profile_id", "background_provider_id", "background_model"}).Count(&cnt)
	if cnt != 0 {
		t.Fatalf("expected no background settings when unset, got %d rows", cnt)
	}
}
