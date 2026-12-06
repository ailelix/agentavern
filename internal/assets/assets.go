// Package assets provides content-addressed binary file storage on disk.
package assets

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ErrInvalidPath is returned when an asset path is empty, absolute, or attempts directory traversal.
var ErrInvalidPath = errors.New("invalid asset path")

// Store persists binary assets (avatars, card images) under a root directory.
type Store struct {
	dir string
}

// New creates an asset Store rooted at dir, creating the directory if needed.
func New(dir string) (*Store, error) {
	if dir == "" {
		return nil, fmt.Errorf("%w: empty root dir", ErrInvalidPath)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve asset dir: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("create asset dir: %w", err)
	}
	return &Store{dir: abs}, nil
}

// Save stores data under <kind>/<hash[:2]>/<hash>.<ext> and returns the relative path.
func (s *Store) Save(kind string, data []byte, ext string) (string, error) {
	if kind == "" || strings.ContainsAny(kind, `/\`) || kind == "." || kind == ".." {
		return "", fmt.Errorf("%w: invalid kind %q", ErrInvalidPath, kind)
	}
	ext = strings.TrimPrefix(ext, ".")
	if strings.ContainsAny(ext, `/\`) || strings.Contains(ext, "..") {
		return "", fmt.Errorf("%w: invalid ext %q", ErrInvalidPath, ext)
	}

	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	filename := hash
	if ext != "" {
		filename += "." + ext
	}

	relPath := path.Join(kind, hash[:2], filename)
	fullPath := filepath.Join(s.dir, filepath.FromSlash(relPath))

	if _, err := os.Stat(fullPath); err == nil {
		return relPath, nil
	}

	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		return "", fmt.Errorf("create asset subdir: %w", err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(fullPath), ".tmp-*")
	if err != nil {
		return "", fmt.Errorf("create temp asset file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return "", fmt.Errorf("write asset file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", fmt.Errorf("close temp asset file: %w", err)
	}
	if err := os.Rename(tmpName, fullPath); err != nil {
		_ = os.Remove(tmpName)
		// Another writer may have raced and written the identical content-addressed file.
		if _, statErr := os.Stat(fullPath); statErr == nil {
			return relPath, nil
		}
		return "", fmt.Errorf("commit asset file: %w", err)
	}
	return relPath, nil
}

// Open opens a stored asset by relative path, rejecting absolute or escaping paths.
func (s *Store) Open(relPath string) (io.ReadCloser, error) {
	if relPath == "" || strings.HasPrefix(relPath, "/") || strings.HasPrefix(relPath, `\`) || filepath.IsAbs(relPath) {
		return nil, ErrInvalidPath
	}
	normalized := strings.ReplaceAll(relPath, `\`, "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return nil, ErrInvalidPath
		}
	}
	cleaned := path.Clean(normalized)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return nil, ErrInvalidPath
	}

	fullPath := filepath.Join(s.dir, filepath.FromSlash(cleaned))
	relCheck, err := filepath.Rel(s.dir, fullPath)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return nil, ErrInvalidPath
	}
	return os.Open(fullPath)
}
