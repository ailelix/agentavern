// Package store implements the GORM-backed persistence layer for AgenTavern.
package store

import (
	"errors"

	"gorm.io/gorm"
)

// ErrCycleDetected indicates a malformed message parent pointer cycle.
var ErrCycleDetected = errors.New("message parent cycle detected")

// ErrBranchConflict indicates a stale or mismatched chat leaf_id during a branch mutation.
var ErrBranchConflict = errors.New("branch leaf mismatch")

// ErrConflict indicates a resource state or uniqueness conflict (mapped to HTTP 409).
var ErrConflict = errors.New("conflict")

// Store provides transactional and entity-scoped data access.
type Store struct {
	db *gorm.DB
}

// New constructs a Store backed by db.
func New(db *gorm.DB) *Store {
	return &Store{db: db}
}
