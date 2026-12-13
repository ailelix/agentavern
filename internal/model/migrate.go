package model

import (
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// CurrentSchemaVersion is the database schema version expected by this binary.
const CurrentSchemaVersion = 1

// ErrNewerSchema indicates the database was created or migrated by a newer version of AgenTavern.
var ErrNewerSchema = errors.New("database schema version is newer than supported")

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
	&SchemaVersion{},
}

// Migrate runs GORM AutoMigrate for all models and enforces SchemaVersion == CurrentSchemaVersion.
func Migrate(db *gorm.DB) error {
	if db.Migrator().HasTable(&SchemaVersion{}) {
		var sv SchemaVersion
		err := db.Order("id asc").First(&sv).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("read schema version: %w", err)
		}
		if err == nil && sv.Version > CurrentSchemaVersion {
			return fmt.Errorf("%w: db=%d supported=%d", ErrNewerSchema, sv.Version, CurrentSchemaVersion)
		}
	}

	if err := db.AutoMigrate(allModels...); err != nil {
		return fmt.Errorf("auto migrate: %w", err)
	}

	var sv SchemaVersion
	err := db.Order("id asc").First(&sv).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if err := db.Create(&SchemaVersion{Version: CurrentSchemaVersion}).Error; err != nil {
			return fmt.Errorf("init schema version: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if sv.Version > CurrentSchemaVersion {
		return fmt.Errorf("%w: db=%d supported=%d", ErrNewerSchema, sv.Version, CurrentSchemaVersion)
	}
	if sv.Version < CurrentSchemaVersion {
		sv.Version = CurrentSchemaVersion
		if err := db.Save(&sv).Error; err != nil {
			return fmt.Errorf("update schema version: %w", err)
		}
	}
	return nil
}
