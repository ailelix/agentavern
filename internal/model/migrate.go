package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ailelix/AgenTavern/internal/state"
)

// CurrentSchemaVersion is the database schema version expected by this binary.
const CurrentSchemaVersion = 7

// ErrNewerSchema indicates the database was created or migrated by a newer version of AgenTavern.
var ErrNewerSchema = errors.New("database schema version is newer than supported")

type schemaMigration struct {
	version int
	run     func(tx *gorm.DB) error
}

var migrations = []schemaMigration{
	{version: 2, run: migrateV1ToV2},
	{version: 3, run: migrateV2ToV3},
	{version: 4, run: migrateV3ToV4},
	{version: 5, run: migrateV4ToV5},
	{version: 6, run: migrateV5ToV6},
	{version: 7, run: migrateV6ToV7},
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

const msTimestampThreshold int64 = 1_000_000_000_000 // > 1e12 treated as milliseconds

func migrateV3ToV4(tx *gorm.DB) error {
	// 1. Ensure messages.is_hidden defaults to false on pre-existing rows.
	if tx.Migrator().HasTable(&Message{}) {
		if err := tx.Exec("UPDATE messages SET is_hidden = false WHERE is_hidden IS NULL").Error; err != nil {
			return fmt.Errorf("backfill messages.is_hidden: %w", err)
		}
	}

	// 2. Backfill Character V3 metadata fields from Character.RawJSON (only where currently empty/nil).
	if tx.Migrator().HasTable(&Character{}) {
		var chars []Character
		if err := tx.Select(
			"id", "raw_json", "nickname", "creator", "character_version",
			"group_only_greetings", "source_urls", "assets_json",
			"creation_date", "modification_date", "spec_version",
		).Where("raw_json IS NOT NULL AND raw_json != ''").
			Order("id asc").
			Find(&chars).Error; err != nil {
			return fmt.Errorf("query characters for v3 metadata backfill: %w", err)
		}
		for _, ch := range chars {
			meta := parseCharacterV3MetaFromRawJSON([]byte(ch.RawJSON))
			if meta == nil {
				continue
			}
			var cols []string
			var upd Character
			if ch.Nickname == "" && meta.Nickname != "" {
				upd.Nickname = meta.Nickname
				cols = append(cols, "nickname")
			}
			if ch.Creator == "" && meta.Creator != "" {
				upd.Creator = meta.Creator
				cols = append(cols, "creator")
			}
			if ch.CharacterVersion == "" && meta.CharacterVersion != "" {
				upd.CharacterVersion = meta.CharacterVersion
				cols = append(cols, "character_version")
			}
			if len(ch.GroupOnlyGreetings) == 0 && len(meta.GroupOnlyGreetings) > 0 {
				upd.GroupOnlyGreetings = meta.GroupOnlyGreetings
				cols = append(cols, "group_only_greetings")
			}
			if len(ch.SourceURLs) == 0 && len(meta.SourceURLs) > 0 {
				upd.SourceURLs = meta.SourceURLs
				cols = append(cols, "source_urls")
			}
			if ch.AssetsJSON == "" && meta.AssetsJSON != "" {
				upd.AssetsJSON = meta.AssetsJSON
				cols = append(cols, "assets_json")
			}
			if ch.CreationDate == nil && meta.CreationDate != nil {
				upd.CreationDate = meta.CreationDate
				cols = append(cols, "creation_date")
			}
			if ch.ModificationDate == nil && meta.ModificationDate != nil {
				upd.ModificationDate = meta.ModificationDate
				cols = append(cols, "modification_date")
			}
			if ch.SpecVersion == "" && meta.SpecVersion != "" {
				upd.SpecVersion = meta.SpecVersion
				cols = append(cols, "spec_version")
			}
			if len(cols) == 0 {
				continue
			}
			if err := tx.Model(&Character{}).Where("id = ?", ch.ID).Select(cols).Updates(&upd).Error; err != nil {
				return fmt.Errorf("backfill character %d v3 metadata: %w", ch.ID, err)
			}
		}
	}

	// 3. Backfill PresetEntry injection metadata from parent Preset.RawJSON prompts[].
	if tx.Migrator().HasTable(&Preset{}) && tx.Migrator().HasTable(&PresetEntry{}) {
		var presets []Preset
		if err := tx.Select("id", "raw_json").
			Where("raw_json IS NOT NULL AND raw_json != ''").
			Order("id asc").
			Find(&presets).Error; err != nil {
			return fmt.Errorf("query presets for entry backfill: %w", err)
		}
		for _, p := range presets {
			byIdent := parsePresetPromptsMetaFromRawJSON([]byte(p.RawJSON))
			if len(byIdent) == 0 {
				continue
			}
			var entries []PresetEntry
			if err := tx.Select(
				"id", "identifier", "injection_depth", "injection_order",
				"injection_triggers", "forbid_overrides",
			).Where("preset_id = ?", p.ID).
				Order("id asc").
				Find(&entries).Error; err != nil {
				return fmt.Errorf("query preset %d entries for backfill: %w", p.ID, err)
			}
			for _, e := range entries {
				meta, ok := byIdent[e.Identifier]
				if !ok {
					continue
				}
				var cols []string
				var upd PresetEntry
				if e.InjectionDepth == nil && meta.InjectionDepth != nil {
					upd.InjectionDepth = meta.InjectionDepth
					cols = append(cols, "injection_depth")
				}
				if e.InjectionOrder == nil && meta.InjectionOrder != nil {
					upd.InjectionOrder = meta.InjectionOrder
					cols = append(cols, "injection_order")
				}
				if len(e.InjectionTriggers) == 0 && len(meta.InjectionTriggers) > 0 {
					upd.InjectionTriggers = meta.InjectionTriggers
					cols = append(cols, "injection_triggers")
				}
				if !e.ForbidOverrides && meta.ForbidOverrides {
					upd.ForbidOverrides = true
					cols = append(cols, "forbid_overrides")
				}
				if len(cols) == 0 {
					continue
				}
				if err := tx.Model(&PresetEntry{}).Where("id = ?", e.ID).Select(cols).Updates(&upd).Error; err != nil {
					return fmt.Errorf("backfill preset entry %d metadata: %w", e.ID, err)
				}
			}
		}
	}

	return nil
}

type characterV3Meta struct {
	Nickname           string
	Creator            string
	CharacterVersion   string
	GroupOnlyGreetings []string
	SourceURLs         []string
	AssetsJSON         LongText
	CreationDate       *int64
	ModificationDate   *int64
	SpecVersion        string
}

func parseCharacterV3MetaFromRawJSON(raw []byte) *characterV3Meta {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &top); err != nil {
		return nil
	}

	meta := &characterV3Meta{}
	hasAny := false

	if svRaw, ok := top["spec_version"]; ok {
		if sv, ok := decodeMigrateString(svRaw); ok && strings.TrimSpace(sv) != "" {
			meta.SpecVersion = strings.TrimSpace(sv)
			hasAny = true
		}
	}

	data := top
	if dataRaw, ok := top["data"]; ok {
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(dataRaw, &nested); err == nil && len(nested) > 0 {
			data = nested
		}
	}

	if v, ok := decodeMigrateString(data["nickname"]); ok && v != "" {
		meta.Nickname = v
		hasAny = true
	}
	if v, ok := decodeMigrateString(data["creator"]); ok && v != "" {
		meta.Creator = v
		hasAny = true
	}
	if v, ok := decodeMigrateString(data["character_version"]); ok && v != "" {
		meta.CharacterVersion = v
		hasAny = true
	}
	if v := decodeMigrateStringSlice(data["group_only_greetings"]); len(v) > 0 {
		meta.GroupOnlyGreetings = v
		hasAny = true
	}
	if v := decodeMigrateStringSlice(data["source"]); len(v) > 0 {
		meta.SourceURLs = v
		hasAny = true
	}
	if assetsRaw, ok := data["assets"]; ok {
		at := bytes.TrimSpace(assetsRaw)
		if len(at) > 0 && string(at) != "null" && string(at) != "[]" && string(at) != "{}" {
			meta.AssetsJSON = LongText(at)
			hasAny = true
		}
	}
	if ts, ok := decodeMigrateUnixSeconds(data["creation_date"]); ok {
		meta.CreationDate = &ts
		hasAny = true
	}
	if ts, ok := decodeMigrateUnixSeconds(data["modification_date"]); ok {
		meta.ModificationDate = &ts
		hasAny = true
	}

	if !hasAny {
		return nil
	}
	return meta
}

type presetPromptMeta struct {
	InjectionDepth    *int
	InjectionOrder    *int
	InjectionTriggers []string
	ForbidOverrides   bool
}

func parsePresetPromptsMetaFromRawJSON(raw []byte) map[string]presetPromptMeta {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var doc struct {
		Prompts []map[string]json.RawMessage `json:"prompts"`
	}
	if err := json.Unmarshal(trimmed, &doc); err != nil || len(doc.Prompts) == 0 {
		return nil
	}
	out := make(map[string]presetPromptMeta, len(doc.Prompts))
	for _, p := range doc.Prompts {
		ident, ok := decodeMigrateString(p["identifier"])
		if !ok || ident == "" {
			continue
		}
		var m presetPromptMeta
		hasAny := false
		if v, ok := decodeMigrateInt(p["injection_depth"]); ok {
			m.InjectionDepth = &v
			hasAny = true
		}
		if v, ok := decodeMigrateInt(p["injection_order"]); ok {
			m.InjectionOrder = &v
			hasAny = true
		}
		if triggers := decodeMigrateStringSlice(p["injection_trigger"]); len(triggers) > 0 {
			m.InjectionTriggers = triggers
			hasAny = true
		}
		if v, ok := decodeMigrateBool(p["forbid_overrides"]); ok && v {
			m.ForbidOverrides = true
			hasAny = true
		}
		if !hasAny {
			continue
		}
		if _, exists := out[ident]; !exists {
			out[ident] = m
		}
	}
	return out
}

func decodeMigrateStringSlice(raw json.RawMessage) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	var vals []string
	if err := json.Unmarshal(trimmed, &vals); err != nil || len(vals) == 0 {
		return nil
	}
	return vals
}

func decodeMigrateUnixSeconds(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return 0, false
	}
	var v int64
	if err := json.Unmarshal(trimmed, &v); err == nil {
		if v > msTimestampThreshold {
			v /= 1000
		}
		return v, true
	}
	var f float64
	if err := json.Unmarshal(trimmed, &f); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		iv := int64(f)
		if iv > msTimestampThreshold {
			iv /= 1000
		}
		return iv, true
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		s = strings.TrimSpace(s)
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			if n > msTimestampThreshold {
				n /= 1000
			}
			return n, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			iv := int64(f)
			if iv > msTimestampThreshold {
				iv /= 1000
			}
			return iv, true
		}
	}
	return 0, false
}

// migrateV4ToV5 restores MVU character lore entries that older imports disabled/misclassified,
// reclassifies mvu_role using ClassifyMVULoreEntry, and strips statically copied lore-entry
// dumps out of state_templates / state_schemas root rules so live lore_entries are authoritative.
func migrateV4ToV5(tx *gorm.DB) error {
	if !tx.Migrator().HasTable(&Character{}) || !tx.Migrator().HasTable(&LoreEntry{}) {
		return nil
	}

	type charRow struct {
		ID         uint64   `gorm:"column:id"`
		Name       string   `gorm:"column:name"`
		LorebookID *uint64  `gorm:"column:lorebook_id"`
		RawJSON    LongText `gorm:"column:raw_json"`
		Report     string   `gorm:"column:report"`
	}
	var chars []charRow
	if err := tx.Table("characters").
		Select("id", "name", "lorebook_id", "raw_json", "report").
		Where("lorebook_id IS NOT NULL").
		Order("id asc").
		Find(&chars).Error; err != nil {
		return fmt.Errorf("query characters for v5 mvu migration: %w", err)
	}

	hasStateTemplates := tx.Migrator().HasTable(&StateTemplate{})
	hasStateSchemas := tx.Migrator().HasTable(&StateSchema{})
	hasChats := tx.Migrator().HasTable(&Chat{})
	hasPersonas := tx.Migrator().HasTable(&Persona{})

	personaNames := map[uint64]string{}
	if hasStateSchemas && hasChats && hasPersonas {
		type personaRow struct {
			ID   uint64 `gorm:"column:id"`
			Name string `gorm:"column:name"`
		}
		var personas []personaRow
		if err := tx.Table("personas").Select("id", "name").Find(&personas).Error; err != nil {
			return fmt.Errorf("query personas for v5 mvu migration: %w", err)
		}
		for _, p := range personas {
			personaNames[p.ID] = p.Name
		}
	}

	for _, ch := range chars {
		if ch.LorebookID == nil || *ch.LorebookID == 0 {
			continue
		}
		var entries []LoreEntry
		if err := tx.Where("lorebook_id = ?", *ch.LorebookID).Order("id asc").Find(&entries).Error; err != nil {
			return fmt.Errorf("query lore entries for character %d: %w", ch.ID, err)
		}
		if len(entries) == 0 {
			continue
		}

		isMVU := reportHasMVU(ch.Report)
		if !isMVU {
			for _, e := range entries {
				if e.MVURole != "" {
					isMVU = true
					break
				}
			}
		}
		if !isMVU {
			continue
		}

		rawEnabled := parseRawCardBookEnabled([]byte(ch.RawJSON))
		oldRuleContents := make([]string, 0, len(entries))

		for _, e := range entries {
			if e.MVURole == "rule" && strings.TrimSpace(e.Content) != "" {
				oldRuleContents = append(oldRuleContents, e.Content)
			}

			newRole := ClassifyMVULoreEntry(e.Title, e.Content)
			updates := map[string]any{}
			if newRole != e.MVURole {
				updates["mvu_role"] = newRole
			}
			// Only restore Enabled for entries that the old MVU importer forcibly disabled.
			if e.MVURole != "" && !e.Enabled {
				if origOn, ok := rawEnabled.lookup(e.SourceUID, e.Title); ok && origOn {
					updates["enabled"] = true
				}
			}
			if len(updates) > 0 {
				if err := tx.Model(&LoreEntry{}).Where("id = ?", e.ID).Updates(updates).Error; err != nil {
					return fmt.Errorf("update lore entry %d in v5 migration: %w", e.ID, err)
				}
			}
		}

		if len(oldRuleContents) == 0 {
			continue
		}

		if hasStateTemplates {
			var tpl StateTemplate
			if err := tx.Where("character_id = ?", ch.ID).First(&tpl).Error; err == nil && tpl.Schema.Root != nil {
				if cleaned, changed := stripDumpedLoreRules(tpl.Schema.Root.Rule, oldRuleContents); changed {
					tpl.Schema.Root.Rule = cleaned
					rawSchema, err := json.Marshal(tpl.Schema)
					if err != nil {
						return fmt.Errorf("marshal state template %d schema in v5 migration: %w", tpl.ID, err)
					}
					if err := tx.Model(&StateTemplate{}).Where("id = ?", tpl.ID).Update("schema", string(rawSchema)).Error; err != nil {
						return fmt.Errorf("update state template %d in v5 migration: %w", tpl.ID, err)
					}
				}
			}
		}

		if hasStateSchemas && hasChats {
			type chatRow struct {
				ID        uint64  `gorm:"column:id"`
				PersonaID *uint64 `gorm:"column:persona_id"`
			}
			var chatRows []chatRow
			if err := tx.Table("chats").Select("id", "persona_id").Where("character_id = ?", ch.ID).Find(&chatRows).Error; err != nil {
				return fmt.Errorf("query chats for character %d in v5 migration: %w", ch.ID, err)
			}
			if len(chatRows) > 0 {
				chatIDs := make([]uint64, len(chatRows))
				personaByChat := make(map[uint64]string, len(chatRows))
				for i, cr := range chatRows {
					chatIDs[i] = cr.ID
					if cr.PersonaID != nil {
						personaByChat[cr.ID] = personaNames[*cr.PersonaID]
					}
				}
				var schemas []StateSchema
				if err := tx.Where("chat_id IN ?", chatIDs).Find(&schemas).Error; err != nil {
					return fmt.Errorf("query state schemas for character %d in v5 migration: %w", ch.ID, err)
				}
				for _, ss := range schemas {
					if ss.Schema.Root == nil {
						continue
					}
					candidates := oldRuleContents
					userName := personaByChat[ss.ChatID]
					if userName != "" || ch.Name != "" {
						candidates = make([]string, 0, len(oldRuleContents)*2)
						for _, c := range oldRuleContents {
							candidates = append(candidates, c)
							expanded := state.SubstituteSchemaMacros(state.Schema{Root: &state.Node{Rule: c}}, userName, ch.Name).Root.Rule
							if expanded != c {
								candidates = append(candidates, expanded)
							}
						}
					}
					if cleaned, changed := stripDumpedLoreRules(ss.Schema.Root.Rule, candidates); changed {
						ss.Schema.Root.Rule = cleaned
						rawSchema, err := json.Marshal(ss.Schema)
						if err != nil {
							return fmt.Errorf("marshal state schema %d in v5 migration: %w", ss.ID, err)
						}
						if err := tx.Model(&StateSchema{}).Where("id = ?", ss.ID).Update("schema", string(rawSchema)).Error; err != nil {
							return fmt.Errorf("update state schema %d in v5 migration: %w", ss.ID, err)
						}
					}
				}
			}
		}
	}
	return nil
}

func reportHasMVU(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed[0] != '{' {
		return false
	}
	var doc struct {
		MVU json.RawMessage `json:"mvu"`
	}
	if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
		return false
	}
	mvu := bytes.TrimSpace(doc.MVU)
	return len(mvu) > 0 && !bytes.Equal(mvu, []byte("null"))
}

type rawBookEnabledIndex struct {
	byUIDTitle map[string]bool
	byTitle    map[string]bool
	titleCount map[string]int
	byUID      map[int]bool
	uidCount   map[int]int
}

func (idx *rawBookEnabledIndex) lookup(uid int, title string) (bool, bool) {
	if idx == nil {
		return false, false
	}
	key := fmt.Sprintf("%d\x00%s", uid, title)
	if v, ok := idx.byUIDTitle[key]; ok {
		return v, true
	}
	if idx.titleCount[title] == 1 {
		if v, ok := idx.byTitle[title]; ok {
			return v, true
		}
	}
	if idx.uidCount[uid] == 1 {
		if v, ok := idx.byUID[uid]; ok {
			return v, true
		}
	}
	return false, false
}

func parseRawCardBookEnabled(raw []byte) *rawBookEnabledIndex {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &top); err != nil {
		return nil
	}
	bookRaw := top["character_book"]
	if len(bytes.TrimSpace(bookRaw)) == 0 {
		if dataRaw, ok := top["data"]; ok {
			var dataObj map[string]json.RawMessage
			if err := json.Unmarshal(dataRaw, &dataObj); err == nil {
				bookRaw = dataObj["character_book"]
			}
		}
	}
	bookTrim := bytes.TrimSpace(bookRaw)
	if len(bookTrim) == 0 || bookTrim[0] != '{' {
		return nil
	}
	var bookObj struct {
		Entries json.RawMessage `json:"entries"`
	}
	if err := json.Unmarshal(bookTrim, &bookObj); err != nil {
		return nil
	}
	entriesTrim := bytes.TrimSpace(bookObj.Entries)
	if len(entriesTrim) == 0 {
		return nil
	}
	var rawEntries []map[string]json.RawMessage
	switch entriesTrim[0] {
	case '[':
		if err := json.Unmarshal(entriesTrim, &rawEntries); err != nil {
			return nil
		}
	case '{':
		var entryMap map[string]map[string]json.RawMessage
		if err := json.Unmarshal(entriesTrim, &entryMap); err != nil {
			return nil
		}
		for _, v := range entryMap {
			rawEntries = append(rawEntries, v)
		}
	default:
		return nil
	}

	idx := &rawBookEnabledIndex{
		byUIDTitle: make(map[string]bool, len(rawEntries)),
		byTitle:    make(map[string]bool, len(rawEntries)),
		titleCount: make(map[string]int, len(rawEntries)),
		byUID:      make(map[int]bool, len(rawEntries)),
		uidCount:   make(map[int]int, len(rawEntries)),
	}
	for _, entry := range rawEntries {
		title, _ := decodeMigrateString(entry["comment"])
		if title == "" {
			title, _ = decodeMigrateString(entry["name"])
		}
		uid, hasUID := decodeMigrateInt(entry["id"])
		if !hasUID {
			uid, hasUID = decodeMigrateInt(entry["uid"])
		}
		enabled := true
		if v, ok := decodeMigrateBool(entry["enabled"]); ok {
			enabled = v
		} else if d, ok := decodeMigrateBool(entry["disable"]); ok {
			enabled = !d
		}
		if hasUID {
			idx.byUIDTitle[fmt.Sprintf("%d\x00%s", uid, title)] = enabled
			idx.byUID[uid] = enabled
			idx.uidCount[uid]++
		}
		if title != "" {
			idx.byTitle[title] = enabled
			idx.titleCount[title]++
		}
	}
	return idx
}

func stripDumpedLoreRules(rootRule string, loreContents []string) (string, bool) {
	if strings.TrimSpace(rootRule) == "" {
		return rootRule, false
	}
	ordered := slices.Clone(loreContents)
	slices.SortFunc(ordered, func(a, b string) int {
		if len(a) > len(b) {
			return -1
		}
		if len(a) < len(b) {
			return 1
		}
		return 0
	})
	out := rootRule
	changed := false
	for _, content := range ordered {
		if content == "" {
			continue
		}
		if strings.Contains(out, content) {
			out = strings.ReplaceAll(out, content, "")
			changed = true
		}
	}
	if !changed {
		return rootRule, false
	}
	// Collapse blank lines left behind by removed chunks.
	var kept []string
	for _, block := range strings.Split(out, "\n\n") {
		if strings.TrimSpace(block) != "" {
			kept = append(kept, strings.TrimSpace(block))
		}
	}
	return strings.Join(kept, "\n\n"), true
}

type lorebookCopyMatch struct {
	id            uint64
	alreadyMarked bool
}

type v6CharBook struct {
	charID  uint64
	rawJSON LongText
	report  string
	book    Lorebook
}

// migrateV5ToV6 backfills Lorebook.SourceLorebookID for chat-local copies created before v6,
// repairs MVU rule/gameplay entries left disabled in those copies by v5, and reclassifies
// entries that v5 persisted with the wrong output_format role in both character books and copies.
func migrateV5ToV6(tx *gorm.DB) error {
	if !tx.Migrator().HasTable(&Character{}) || !tx.Migrator().HasTable(&Lorebook{}) || !tx.Migrator().HasTable(&LoreEntry{}) {
		return nil
	}

	type charRow struct {
		ID         uint64   `gorm:"column:id"`
		LorebookID *uint64  `gorm:"column:lorebook_id"`
		RawJSON    LongText `gorm:"column:raw_json"`
		Report     string   `gorm:"column:report"`
	}
	var chars []charRow
	if err := tx.Table("characters").
		Select("id", "lorebook_id", "raw_json", "report").
		Where("lorebook_id IS NOT NULL").
		Order("id asc").
		Find(&chars).Error; err != nil {
		return fmt.Errorf("query characters for v6 mvu migration: %w", err)
	}
	if len(chars) == 0 {
		return nil
	}

	bookIDs := make([]uint64, 0, len(chars))
	seenBookID := make(map[uint64]bool, len(chars))
	for _, ch := range chars {
		if ch.LorebookID == nil || *ch.LorebookID == 0 || seenBookID[*ch.LorebookID] {
			continue
		}
		seenBookID[*ch.LorebookID] = true
		bookIDs = append(bookIDs, *ch.LorebookID)
	}
	if len(bookIDs) == 0 {
		return nil
	}

	var origBooks []Lorebook
	if err := tx.Where("id IN ?", bookIDs).Find(&origBooks).Error; err != nil {
		return fmt.Errorf("query character lorebooks for v6 migration: %w", err)
	}
	origByID := make(map[uint64]Lorebook, len(origBooks))
	for _, lb := range origBooks {
		origByID[lb.ID] = lb
	}

	// Build candidate list sorted deterministically by lorebook ID ascending.
	charBooks := make([]v6CharBook, 0, len(origBooks))
	charBookIdxByBookID := make(map[uint64]int, len(origBooks))
	claimedBook := make(map[uint64]bool, len(origBooks))
	for _, ch := range chars {
		if ch.LorebookID == nil || *ch.LorebookID == 0 || claimedBook[*ch.LorebookID] {
			continue
		}
		lb, ok := origByID[*ch.LorebookID]
		if !ok {
			continue
		}
		claimedBook[lb.ID] = true
		charBooks = append(charBooks, v6CharBook{
			charID:  ch.ID,
			rawJSON: ch.RawJSON,
			report:  ch.Report,
			book:    lb,
		})
	}
	slices.SortFunc(charBooks, func(a, b v6CharBook) int {
		if a.book.ID < b.book.ID {
			return -1
		}
		if a.book.ID > b.book.ID {
			return 1
		}
		return 0
	})
	byRaw := map[LongText][]int{}
	byCopyName := map[string][]int{}
	for i, cb := range charBooks {
		charBookIdxByBookID[cb.book.ID] = i
		if cb.book.RawJSON != "" {
			byRaw[cb.book.RawJSON] = append(byRaw[cb.book.RawJSON], i)
		} else if cb.book.Name != "" {
			byCopyName[cb.book.Name+" 副本"] = append(byCopyName[cb.book.Name+" 副本"], i)
		}
	}

	// Phase 1: resolve every copy against the pre-migration snapshot before writing any markers.
	boundCharsByBook := map[uint64]map[uint64]bool{}
	if tx.Migrator().HasTable(&Chat{}) && tx.Migrator().HasTable(&ChatLorebook{}) {
		type bindingRow struct {
			LorebookID  uint64 `gorm:"column:lorebook_id"`
			CharacterID uint64 `gorm:"column:character_id"`
		}
		var rows []bindingRow
		if err := tx.Table("chat_lorebooks cl").
			Select("cl.lorebook_id, c.character_id").
			Joins("JOIN chats c ON c.id = cl.chat_id").
			Find(&rows).Error; err != nil {
			return fmt.Errorf("query chat_lorebooks for v6 migration: %w", err)
		}
		for _, r := range rows {
			m := boundCharsByBook[r.LorebookID]
			if m == nil {
				m = map[uint64]bool{}
				boundCharsByBook[r.LorebookID] = m
			}
			m[r.CharacterID] = true
		}
	}

	var candidateCopies []Lorebook
	if err := tx.Select("id", "name", "source_lorebook_id", "raw_json").
		Where("character_id IS NULL").
		Order("id asc").
		Find(&candidateCopies).Error; err != nil {
		return fmt.Errorf("query candidate lorebook copies for v6 migration: %w", err)
	}

	copiesByCharBookIdx := make([][]lorebookCopyMatch, len(charBooks))
	for _, lb := range candidateCopies {
		if lb.SourceLorebookID != nil {
			if idx, ok := charBookIdxByBookID[*lb.SourceLorebookID]; ok && charBooks[idx].book.ID != lb.ID {
				copiesByCharBookIdx[idx] = append(copiesByCharBookIdx[idx], lorebookCopyMatch{
					id:            lb.ID,
					alreadyMarked: true,
				})
			}
			continue
		}

		var candidates []int
		allowUnboundFallback := false
		if lb.RawJSON != "" {
			candidates = byRaw[lb.RawJSON]
			allowUnboundFallback = true
		} else {
			candidates = byCopyName[lb.Name]
		}
		if len(candidates) == 0 {
			continue
		}
		if idx, ok := pickCopySourceForV6(charBooks, candidates, lb.ID, boundCharsByBook[lb.ID], allowUnboundFallback); ok {
			copiesByCharBookIdx[idx] = append(copiesByCharBookIdx[idx], lorebookCopyMatch{
				id:            lb.ID,
				alreadyMarked: false,
			})
		}
	}

	// Phase 2: persist markers and repair each resolved copy exactly once.
	for i, cb := range charBooks {
		copies := copiesByCharBookIdx[i]
		for _, cp := range copies {
			if cp.alreadyMarked {
				continue
			}
			if err := tx.Model(&Lorebook{}).Where("id = ?", cp.id).Update("source_lorebook_id", cb.book.ID).Error; err != nil {
				return fmt.Errorf("mark source_lorebook_id on copy %d in v6 migration: %w", cp.id, err)
			}
		}

		var origEntries []LoreEntry
		if err := tx.Where("lorebook_id = ?", cb.book.ID).Order("id asc").Find(&origEntries).Error; err != nil {
			return fmt.Errorf("query orig lore entries for character %d in v6 migration: %w", cb.charID, err)
		}
		copyEntriesByID := make(map[uint64][]LoreEntry, len(copies))
		for _, cp := range copies {
			var rows []LoreEntry
			if err := tx.Where("lorebook_id = ?", cp.id).Order("id asc").Find(&rows).Error; err != nil {
				return fmt.Errorf("query copy lore entries for book %d in v6 migration: %w", cp.id, err)
			}
			copyEntriesByID[cp.id] = rows
		}

		isMVU := reportHasMVU(cb.report)
		if !isMVU {
			for _, e := range origEntries {
				if e.MVURole != "" {
					isMVU = true
					break
				}
			}
		}
		if !isMVU {
			for _, rows := range copyEntriesByID {
				for _, e := range rows {
					if e.MVURole != "" {
						isMVU = true
						break
					}
				}
				if isMVU {
					break
				}
			}
		}
		if !isMVU {
			continue
		}

		// Character book already went through v5; only fix misclassified mvu_role without touching enabled.
		for _, e := range origEntries {
			newRole := ClassifyMVULoreEntry(e.Title, e.Content)
			if newRole != e.MVURole {
				if err := tx.Model(&LoreEntry{}).Where("id = ?", e.ID).Update("mvu_role", newRole).Error; err != nil {
					return fmt.Errorf("reclassify lore entry %d in v6 migration: %w", e.ID, err)
				}
			}
		}

		rawEnabled := parseRawCardBookEnabled([]byte(cb.rawJSON))
		for _, cp := range copies {
			for _, e := range copyEntriesByID[cp.id] {
				newRole := ClassifyMVULoreEntry(e.Title, e.Content)
				updates := map[string]any{}
				if newRole != e.MVURole {
					updates["mvu_role"] = newRole
				}
				// Only restore enabled on previously unmarked (pre-v6) copies, and only for entries
				// the old pre-v5 MVU importer forcibly disabled. Entries that main's importer never
				// touched (plain "" or prose output_format without MVU markers) stay as-is.
				if !cp.alreadyMarked && !e.Enabled && oldImporterForcedDisabled(e, newRole) {
					if origOn, ok := rawEnabled.lookup(e.SourceUID, e.Title); ok && origOn {
						updates["enabled"] = true
					}
				}
				if len(updates) > 0 {
					if err := tx.Model(&LoreEntry{}).Where("id = ?", e.ID).Updates(updates).Error; err != nil {
						return fmt.Errorf("update copy lore entry %d in v6 migration: %w", e.ID, err)
					}
				}
			}
		}
	}
	return nil
}

// pickCopySourceForV6 picks the owning character book index (lowest book ID) from candidates,
// preferring characters whose chats actually bind copyID. candidates must be sorted by book.ID asc.
func pickCopySourceForV6(charBooks []v6CharBook, candidates []int, copyID uint64, boundChars map[uint64]bool, allowUnboundFallback bool) (int, bool) {
	firstFallback := -1
	for _, idx := range candidates {
		cb := charBooks[idx]
		if cb.book.ID == copyID {
			continue
		}
		if boundChars[cb.charID] {
			return idx, true
		}
		if firstFallback == -1 {
			firstFallback = idx
		}
	}
	if allowUnboundFallback && firstFallback != -1 {
		return firstFallback, true
	}
	return -1, false
}

func oldImporterForcedDisabled(e LoreEntry, newRole string) bool {
	return e.MVURole == "rule" ||
		e.MVURole == "initvar" ||
		(e.MVURole == "output_format" && (newRole == "output_format" || reMVUTagMention.MatchString(e.Content)))
}

// migrateV6ToV7 performs:
//  1. Orphan memory_versions cleanup (Section F): delete versions unreferenced by any message.
//  2. Migrate background_profile_id -> background_provider_id + background_model (Section G).
//  3. Delete all background presets (kind = 'background'), their entries, and preset regexes,
//     while unlinking model_profiles.preset_id (keeping profiles intact for historical agent_runs).
func migrateV6ToV7(tx *gorm.DB) error {
	// 1. Delete orphan memory_versions not referenced by any message.
	if err := tx.Exec(
		`DELETE FROM memory_versions WHERE id NOT IN (SELECT memory_version_id FROM messages WHERE memory_version_id IS NOT NULL)`,
	).Error; err != nil {
		return fmt.Errorf("delete orphan memory_versions: %w", err)
	}

	// 2. Migrate background_profile_id -> background_provider_id + background_model.
	var bgSetting Setting
	err := tx.Where("key = ?", "background_profile_id").First(&bgSetting).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("read background_profile_id setting: %w", err)
	}
	if err == nil {
		if rawID := strings.TrimSpace(bgSetting.Value); rawID != "" {
			if profID, parseErr := strconv.ParseUint(rawID, 10, 64); parseErr == nil && profID > 0 {
				hasExplicit := func(key string) (bool, error) {
					var s Setting
					gErr := tx.Where("key = ?", key).First(&s).Error
					if errors.Is(gErr, gorm.ErrRecordNotFound) {
						return false, nil
					}
					if gErr != nil {
						return false, gErr
					}
					return strings.TrimSpace(s.Value) != "", nil
				}
				hasProv, pErr := hasExplicit("background_provider_id")
				if pErr != nil {
					return fmt.Errorf("check background_provider_id: %w", pErr)
				}
				hasModel, mErr := hasExplicit("background_model")
				if mErr != nil {
					return fmt.Errorf("check background_model: %w", mErr)
				}
				if !hasProv && !hasModel {
					var prof ModelProfile
					gErr := tx.First(&prof, profID).Error
					if gErr != nil && !errors.Is(gErr, gorm.ErrRecordNotFound) {
						return fmt.Errorf("load background profile %d: %w", profID, gErr)
					}
					modelID := strings.TrimSpace(prof.ModelID)
					if gErr == nil && prof.ProviderID > 0 && modelID != "" {
						upsertSetting := func(k, v string) error {
							st := Setting{Key: k, Value: v}
							return tx.Clauses(clause.OnConflict{
								Columns:   []clause.Column{{Name: "key"}},
								DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"}),
							}).Create(&st).Error
						}
						if err := upsertSetting("background_provider_id", strconv.FormatUint(prof.ProviderID, 10)); err != nil {
							return fmt.Errorf("set background_provider_id: %w", err)
						}
						if err := upsertSetting("background_model", modelID); err != nil {
							return fmt.Errorf("set background_model: %w", err)
						}
					}
				}
			}
		}
		if err := tx.Where("key = ?", "background_profile_id").Delete(&Setting{}).Error; err != nil {
			return fmt.Errorf("delete legacy background_profile_id setting: %w", err)
		}
	}

	// 3. Delete all background presets (kind = 'background') and unlink profile references.
	var bgPresetIDs []uint64
	if err := tx.Model(&Preset{}).Where("kind = ?", "background").Pluck("id", &bgPresetIDs).Error; err != nil {
		return fmt.Errorf("find background presets: %w", err)
	}
	if len(bgPresetIDs) > 0 {
		if err := tx.Model(&ModelProfile{}).Where("preset_id IN ?", bgPresetIDs).Update("preset_id", nil).Error; err != nil {
			return fmt.Errorf("unlink background preset from profiles: %w", err)
		}
		if err := tx.Where("preset_id IN ?", bgPresetIDs).Delete(&PresetEntry{}).Error; err != nil {
			return fmt.Errorf("delete background preset entries: %w", err)
		}
		if err := tx.Where("scope = ? AND owner_id IN ?", "preset", bgPresetIDs).Delete(&RegexScript{}).Error; err != nil {
			return fmt.Errorf("delete background preset regex scripts: %w", err)
		}
		if err := tx.Where("id IN ?", bgPresetIDs).Delete(&Preset{}).Error; err != nil {
			return fmt.Errorf("delete background presets: %w", err)
		}
	}
	return nil
}
