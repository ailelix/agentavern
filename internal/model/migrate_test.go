package model

import (
	"errors"
	"path/filepath"
	"testing"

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
	db := openTestDB(t)

	if err := Migrate(db); err != nil {
		t.Fatalf("first Migrate failed: %v", err)
	}
	if err := Migrate(db); err != nil {
		t.Fatalf("second Migrate failed: %v", err)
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
