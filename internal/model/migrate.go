package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// CurrentSchemaVersion is the database schema version expected by this binary.
const CurrentSchemaVersion = 2

// ErrNewerSchema indicates the database was created or migrated by a newer version of AgenTavern.
var ErrNewerSchema = errors.New("database schema version is newer than supported")

type schemaMigration struct {
	version int
	run     func(tx *gorm.DB) error
}

var migrations = []schemaMigration{
	{version: 2, run: migrateV1ToV2},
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
	&Message{},
	&StateSchema{},
	&StateSnapshot{},
	&VariableBag{},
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
