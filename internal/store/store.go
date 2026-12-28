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

// ErrMessageNotFound indicates a referenced message row no longer exists in the database.
// It is distinct from gorm.ErrRecordNotFound returned when an existing branch simply has no memory yet.
var ErrMessageNotFound = errors.New("message not found")

// ErrMemoryStale indicates a memory version could not be committed because the branch or summarized messages changed.
var ErrMemoryStale = errors.New("memory commit stale")

// Store provides transactional and entity-scoped data access.
type Store struct {
	db *gorm.DB
}

// New constructs a Store backed by db.
func New(db *gorm.DB) *Store {
	return &Store{db: db}
}
