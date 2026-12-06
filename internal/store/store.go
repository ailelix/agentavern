// Package store implements the GORM-backed persistence layer for AgenTavern.
package store

import (
	"errors"

	"gorm.io/gorm"
)

// ErrCycleDetected indicates a malformed message parent pointer cycle.
var ErrCycleDetected = errors.New("message parent cycle detected")

// Store provides transactional and entity-scoped data access.
type Store struct {
	db *gorm.DB
}

// New constructs a Store backed by db.
func New(db *gorm.DB) *Store {
	return &Store{db: db}
}
