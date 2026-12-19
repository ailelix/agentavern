package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CurrentSchemaVersion is the database schema version expected by this binary.
const CurrentSchemaVersion = 3

// ErrNewerSchema indicates the database was created or migrated by a newer version of AgenTavern.
var ErrNewerSchema = errors.New("database schema version is newer than supported")

type schemaMigration struct {
	version int
	run     func(tx *gorm.DB) error
}

var migrations = []schemaMigration{
	{version: 2, run: migrateV1ToV2},
	{version: 3, run: migrateV2ToV3},
}

var allModels = []any{
	&Character{},
	&Lorebook{},
	&LoreEntry{},
	&Preset{},
	&PresetEntry{},
	&RegexScript{},
	&Persona{},
	&CardScript{},
	&StateTemplate{},
	&Chat{},
	&ChatLorebook{},
	&Skill{},
	&ChatSkill{},
	&Message{},
	&StateSchema{},
	&StateSnapshot{},
	&VariableBag{},
	&ScopedVariable{},
	&MemoryVersion{},
	&Provider{},
	&ProviderModel{},
	&ModelProfile{},
	&Setting{},
	&AgentRun{},
	&CatalogModel{},
	&UserProfile{},
	&UserSignal{},
	&SchemaVersion{},
}

// Migrate runs GORM AutoMigrate for all models and applies ordered schema migrations up to CurrentSchemaVersion.
func Migrate(db *gorm.DB) error {
	var (
		hasExistingVersion bool
		currentVersion     int
		svID               uint64
	)

	if db.Migrator().HasTable(&SchemaVersion{}) {
		var sv SchemaVersion
		err := db.Order("id asc").First(&sv).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("read schema version: %w", err)
		}
		if err == nil {
			if sv.Version > CurrentSchemaVersion {
				return fmt.Errorf("%w: db=%d supported=%d", ErrNewerSchema, sv.Version, CurrentSchemaVersion)
			}
			hasExistingVersion = true
			currentVersion = sv.Version
			svID = sv.ID
		}
	}

	if err := db.AutoMigrate(allModels...); err != nil {
		return fmt.Errorf("auto migrate: %w", err)
	}

	if !hasExistingVersion {
		if err := db.Create(&SchemaVersion{Version: CurrentSchemaVersion}).Error; err != nil {
			return fmt.Errorf("init schema version: %w", err)
		}
		return nil
	}

	for _, m := range migrations {
		if m.version <= currentVersion || m.version > CurrentSchemaVersion {
			continue
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := m.run(tx); err != nil {
				return err
			}
			if err := tx.Model(&SchemaVersion{}).Where("id = ?", svID).Update("version", m.version).Error; err != nil {
				return fmt.Errorf("update schema version to %d: %w", m.version, err)
			}
			return nil
		}); err != nil {
			return fmt.Errorf("migrate v%d to v%d: %w", currentVersion, m.version, err)
		}
		currentVersion = m.version
	}

	if currentVersion < CurrentSchemaVersion {
		if err := db.Model(&SchemaVersion{}).Where("id = ?", svID).Update("version", CurrentSchemaVersion).Error; err != nil {
			return fmt.Errorf("update schema version: %w", err)
		}
	}
	return nil
}

func migrateV1ToV2(tx *gorm.DB) error {
	hasType := tx.Migrator().HasColumn(&Provider{}, "type")
	hasAPIKey := tx.Migrator().HasColumn(&Provider{}, "api_key")

	if hasType {
		type legacyProviderRow struct {
			ID      uint64 `gorm:"column:id"`
			Type    string `gorm:"column:type"`
			BaseURL string `gorm:"column:base_url"`
			APIKey  string `gorm:"column:api_key"`
		}

		cols := []string{"id", "type", "base_url"}
		if hasAPIKey {
			cols = append(cols, "api_key")
		}

		var rows []legacyProviderRow
		if err := tx.Table("providers").Select(cols).Order("id asc").Find(&rows).Error; err != nil {
			return fmt.Errorf("query legacy providers: %w", err)
		}

		cfgJSON, err := json.Marshal(ProviderConfig{})
		if err != nil {
			return fmt.Errorf("marshal empty provider config: %w", err)
		}

		for _, row := range rows {
			newSource, defaultURL := LegacyTypeToSource(row.Type)
			baseURL := strings.TrimSpace(row.BaseURL)
			if baseURL == "" {
				baseURL = defaultURL
			}
			secJSON, err := json.Marshal(ProviderSecrets{APIKey: row.APIKey})
			if err != nil {
				return fmt.Errorf("marshal provider %d secrets: %w", row.ID, err)
			}

			if err := tx.Table("providers").Where("id = ?", row.ID).Updates(map[string]any{
				"source":   newSource,
				"base_url": baseURL,
				"config":   string(cfgJSON),
				"secrets":  string(secJSON),
			}).Error; err != nil {
				return fmt.Errorf("update migrated provider %d: %w", row.ID, err)
			}
		}
	}

	if hasType {
		if err := tx.Migrator().DropColumn(&Provider{}, "type"); err != nil {
			return fmt.Errorf("drop legacy provider type column: %w", err)
		}
	}
	if hasAPIKey {
		if err := tx.Migrator().DropColumn(&Provider{}, "api_key"); err != nil {
			return fmt.Errorf("drop legacy provider api_key column: %w", err)
		}
	}
	return nil
}

func migrateV2ToV3(tx *gorm.DB) error {
	// 1. Copy legacy variable_bags rows into scoped_variables (scope_key="", revision=1) idempotently.
	if tx.Migrator().HasTable(&VariableBag{}) {
		var legacyRows []VariableBag
		if err := tx.Table("variable_bags").Order("id asc").Find(&legacyRows).Error; err != nil {
			return fmt.Errorf("query legacy variable_bags: %w", err)
		}
		for _, row := range legacyRows {
			sv := ScopedVariable{
				Scope:    row.Scope,
				OwnerID:  row.OwnerID,
				ScopeKey: "",
				Data:     row.Data,
				Revision: 1,
			}
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "scope"}, {Name: "owner_id"}, {Name: "scope_key"}},
				DoNothing: true,
			}).Create(&sv).Error; err != nil {
				return fmt.Errorf("copy variable_bag (%s,%d): %w", row.Scope, row.OwnerID, err)
			}
		}
	}

	// 2. Backfill lore_entries.st_config from parent lorebooks.raw_json where missing.
	if !tx.Migrator().HasTable(&Lorebook{}) || !tx.Migrator().HasTable(&LoreEntry{}) {
		return nil
	}
	var entries []LoreEntry
	if err := tx.Select("id", "lorebook_id", "source_uid", "st_config").
		Where("st_config IS NULL OR st_config = ''").
		Order("lorebook_id asc, id asc").
		Find(&entries).Error; err != nil {
		return fmt.Errorf("query lore_entries for st_config backfill: %w", err)
	}
	if len(entries) == 0 {
		return nil
	}

	bookIDSet := make(map[uint64]struct{})
	bookIDs := make([]uint64, 0)
	for _, e := range entries {
		if _, ok := bookIDSet[e.LorebookID]; !ok {
			bookIDSet[e.LorebookID] = struct{}{}
			bookIDs = append(bookIDs, e.LorebookID)
		}
	}

	var books []Lorebook
	if err := tx.Select("id", "raw_json").Where("id IN ?", bookIDs).Find(&books).Error; err != nil {
		return fmt.Errorf("query lorebooks raw_json: %w", err)
	}
	configsByBook := make(map[uint64]map[int]*LoreSTConfig, len(books))
	for _, b := range books {
		if m := parseSTConfigsFromRawJSON([]byte(b.RawJSON)); len(m) > 0 {
			configsByBook[b.ID] = m
		}
	}

	for _, e := range entries {
		m := configsByBook[e.LorebookID]
		if m == nil {
			continue
		}
		cfg := m[e.SourceUID]
		if cfg == nil {
			continue
		}
		if err := tx.Model(&LoreEntry{}).Where("id = ?", e.ID).Select("st_config").Updates(&LoreEntry{STConfig: cfg}).Error; err != nil {
			return fmt.Errorf("backfill st_config for lore entry %d: %w", e.ID, err)
		}
	}
	return nil
}

// parseSTConfigsFromRawJSON extracts source_uid -> *LoreSTConfig from a standalone World Info JSON,
// a lorebook_v3 envelope, or an embedded character card (v1/v2/v3) character_book.
// Corrupt or unrecognized JSON silently returns nil.
func parseSTConfigsFromRawJSON(raw []byte) map[int]*LoreSTConfig {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &top); err != nil {
		return nil
	}

	var entriesRaw json.RawMessage
	if rawSpec, ok := top["spec"]; ok {
		var spec string
		if err := json.Unmarshal(rawSpec, &spec); err == nil {
			switch spec {
			case "lorebook_v3":
				var env struct {
					Entries json.RawMessage `json:"entries"`
				}
				if err := json.Unmarshal(top["data"], &env); err != nil {
					return nil
				}
				entriesRaw = env.Entries
			case "chara_card_v2", "chara_card_v3":
				var cardData struct {
					CharacterBook struct {
						Entries json.RawMessage `json:"entries"`
					} `json:"character_book"`
				}
				if err := json.Unmarshal(top["data"], &cardData); err != nil {
					return nil
				}
				entriesRaw = cardData.CharacterBook.Entries
			}
		}
	}
	if len(bytes.TrimSpace(entriesRaw)) == 0 {
		if cbRaw, ok := top["character_book"]; ok {
			var cb struct {
				Entries json.RawMessage `json:"entries"`
			}
			if err := json.Unmarshal(cbRaw, &cb); err == nil {
				entriesRaw = cb.Entries
			}
		}
	}
	if len(bytes.TrimSpace(entriesRaw)) == 0 {
		if eRaw, ok := top["entries"]; ok {
			entriesRaw = eRaw
		}
	}

	et := bytes.TrimSpace(entriesRaw)
	if len(et) == 0 || string(et) == "null" {
		return nil
	}

	var rawEntries []map[string]json.RawMessage
	switch et[0] {
	case '[':
		if err := json.Unmarshal(et, &rawEntries); err != nil {
			return nil
		}
	case '{':
		var entryMap map[string]map[string]json.RawMessage
		if err := json.Unmarshal(et, &entryMap); err != nil {
			return nil
		}
		rawEntries = make([]map[string]json.RawMessage, 0, len(entryMap))
		for _, item := range entryMap {
			rawEntries = append(rawEntries, item)
		}
	default:
		return nil
	}

	out := make(map[int]*LoreSTConfig, len(rawEntries))
	for _, item := range rawEntries {
		uid, ok := extractMigrateUID(item)
		if !ok {
			continue
		}
		cfg := extractMigrateSTConfig(item)
		if cfg == nil {
			continue
		}
		if _, exists := out[uid]; !exists {
			out[uid] = cfg
		}
	}
	return out
}

func extractMigrateUID(item map[string]json.RawMessage) (int, bool) {
	if raw, ok := item["uid"]; ok {
		if v, ok := decodeMigrateInt(raw); ok {
			return v, true
		}
	}
	if raw, ok := item["id"]; ok {
		if v, ok := decodeMigrateInt(raw); ok {
			return v, true
		}
	}
	return 0, false
}

func extractMigrateSTConfig(item map[string]json.RawMessage) *LoreSTConfig {
	var cfg LoreSTConfig
	hasAny := false

	applyField := func(src map[string]json.RawMessage, key string, fn func(json.RawMessage) bool) {
		raw, ok := src[key]
		if !ok || len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
			return
		}
		if fn(raw) {
			hasAny = true
		}
	}
	applyFirst := func(src map[string]json.RawMessage, keys []string, fn func(json.RawMessage) bool) {
		for _, k := range keys {
			raw, ok := src[k]
			if !ok || len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
				continue
			}
			if fn(raw) {
				hasAny = true
				return
			}
		}
	}

	parseFrom := func(src map[string]json.RawMessage) {
		applyField(src, "depth", func(r json.RawMessage) bool {
			if v, ok := decodeMigrateInt(r); ok {
				cfg.Depth = &v
				return true
			}
			return false
		})
		applyField(src, "role", func(r json.RawMessage) bool {
			if v, ok := decodeMigrateInt(r); ok {
				cfg.Role = &v
				return true
			}
			return false
		})
		applyField(src, "selective", func(r json.RawMessage) bool {
			if v, ok := decodeMigrateBool(r); ok {
				cfg.Selective = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"selectiveLogic", "selective_logic"}, func(r json.RawMessage) bool {
			if v, ok := decodeMigrateInt(r); ok {
				cfg.SelectiveLogic = &v
				return true
			}
			return false
		})
		applyField(src, "probability", func(r json.RawMessage) bool {
			if v, ok := decodeMigrateInt(r); ok {
				cfg.Probability = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"useProbability", "use_probability"}, func(r json.RawMessage) bool {
			if v, ok := decodeMigrateBool(r); ok {
				cfg.UseProbability = &v
				return true
			}
			return false
		})
		applyField(src, "group", func(r json.RawMessage) bool {
			if v, ok := decodeMigrateString(r); ok && v != "" {
				cfg.Group = v
				return true
			}
			return false
		})
		applyFirst(src, []string{"groupOverride", "group_override"}, func(r json.RawMessage) bool {
			if v, ok := decodeMigrateBool(r); ok {
				cfg.GroupOverride = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"groupWeight", "group_weight"}, func(r json.RawMessage) bool {
			if v, ok := decodeMigrateInt(r); ok {
				cfg.GroupWeight = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"scanDepth", "scan_depth"}, func(r json.RawMessage) bool {
			if v, ok := decodeMigrateInt(r); ok {
				cfg.ScanDepth = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"caseSensitive", "case_sensitive"}, func(r json.RawMessage) bool {
			if v, ok := decodeMigrateBool(r); ok {
				cfg.CaseSensitive = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"matchWholeWords", "match_whole_words"}, func(r json.RawMessage) bool {
			if v, ok := decodeMigrateBool(r); ok {
				cfg.MatchWholeWords = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"use_regex", "useRegex"}, func(r json.RawMessage) bool {
			if v, ok := decodeMigrateBool(r); ok {
				cfg.UseRegex = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"excludeRecursion", "exclude_recursion"}, func(r json.RawMessage) bool {
			if v, ok := decodeMigrateBool(r); ok {
				cfg.ExcludeRecursion = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"preventRecursion", "prevent_recursion"}, func(r json.RawMessage) bool {
			if v, ok := decodeMigrateBool(r); ok {
				cfg.PreventRecursion = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"delayUntilRecursion", "delay_until_recursion"}, func(r json.RawMessage) bool {
			if v, ok := decodeMigrateDelayUntilRecursion(r); ok {
				cfg.DelayUntilRecursion = &v
				return true
			}
			return false
		})
		applyField(src, "sticky", func(r json.RawMessage) bool {
			if v, ok := decodeMigrateInt(r); ok {
				cfg.Sticky = &v
				return true
			}
			return false
		})
		applyField(src, "cooldown", func(r json.RawMessage) bool {
			if v, ok := decodeMigrateInt(r); ok {
				cfg.Cooldown = &v
				return true
			}
			return false
		})
		applyField(src, "delay", func(r json.RawMessage) bool {
			if v, ok := decodeMigrateInt(r); ok {
				cfg.Delay = &v
				return true
			}
			return false
		})
		applyField(src, "triggers", func(r json.RawMessage) bool {
			var vals []string
			if err := json.Unmarshal(r, &vals); err == nil && len(vals) > 0 {
				cfg.Triggers = vals
				return true
			}
			return false
		})
		applyFirst(src, []string{"outletName", "outlet_name"}, func(r json.RawMessage) bool {
			if v, ok := decodeMigrateString(r); ok && v != "" {
				cfg.OutletName = v
				return true
			}
			return false
		})
		applyFirst(src, []string{"ignoreBudget", "ignore_budget"}, func(r json.RawMessage) bool {
			if v, ok := decodeMigrateBool(r); ok {
				cfg.IgnoreBudget = &v
				return true
			}
			return false
		})
		applyField(src, "vectorized", func(r json.RawMessage) bool {
			if v, ok := decodeMigrateBool(r); ok {
				cfg.Vectorized = &v
				return true
			}
			return false
		})
	}

	parseFrom(item)

	if extRaw, ok := item["extensions"]; ok {
		var ext map[string]json.RawMessage
		if err := json.Unmarshal(extRaw, &ext); err == nil && len(ext) > 0 {
			parseFrom(ext)
			known := map[string]struct{}{
				"position": {}, "depth": {}, "role": {}, "selective": {},
				"selectiveLogic": {}, "selective_logic": {},
				"probability": {}, "useProbability": {}, "use_probability": {},
				"group": {}, "groupOverride": {}, "group_override": {},
				"groupWeight": {}, "group_weight": {},
				"scanDepth": {}, "scan_depth": {},
				"caseSensitive": {}, "case_sensitive": {},
				"matchWholeWords": {}, "match_whole_words": {},
				"use_regex": {}, "useRegex": {},
				"excludeRecursion": {}, "exclude_recursion": {},
				"preventRecursion": {}, "prevent_recursion": {},
				"delayUntilRecursion": {}, "delay_until_recursion": {},
				"sticky": {}, "cooldown": {}, "delay": {}, "triggers": {},
				"outletName": {}, "outlet_name": {},
				"ignoreBudget": {}, "ignore_budget": {}, "vectorized": {},
			}
			for k, rawVal := range ext {
				if _, isKnown := known[k]; isKnown {
					continue
				}
				var v any
				if err := json.Unmarshal(rawVal, &v); err == nil {
					if cfg.Extra == nil {
						cfg.Extra = make(map[string]any)
					}
					cfg.Extra[k] = v
					hasAny = true
				}
			}
		}
	}

	if !hasAny {
		return nil
	}
	return &cfg
}

func decodeMigrateInt(raw json.RawMessage) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return 0, false
	}
	var n int
	if err := json.Unmarshal(trimmed, &n); err == nil {
		return n, true
	}
	var f float64
	if err := json.Unmarshal(trimmed, &f); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		return int(f), true
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			return n, true
		}
	}
	return 0, false
}

func decodeMigrateBool(raw json.RawMessage) (bool, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return false, false
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err == nil {
		return b, true
	}
	return false, false
}

func decodeMigrateString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "", false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return s, true
	}
	return "", false
}

func decodeMigrateDelayUntilRecursion(raw json.RawMessage) (int, bool) {
	if b, ok := decodeMigrateBool(raw); ok {
		if b {
			return 1, true
		}
		return 0, true
	}
	return decodeMigrateInt(raw)
}
