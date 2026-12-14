// Package assets provides content-addressed binary file storage on disk.
package assets

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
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

func validateKind(kind string) error {
	if kind == "" || strings.ContainsAny(kind, `/\`) || kind == "." || kind == ".." {
		return fmt.Errorf("%w: invalid kind %q", ErrInvalidPath, kind)
	}
	return nil
}

// Save stores data under <kind>/<hash[:2]>/<hash>.<ext> and returns the relative path.
func (s *Store) Save(kind string, data []byte, ext string) (string, error) {
	if err := validateKind(kind); err != nil {
		return "", err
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

type listedAsset struct {
	path    string
	modTime time.Time
}

// List returns asset paths under kind, newest first. Temporary upload files are omitted.
func (s *Store) List(kind string) ([]string, error) {
	if err := validateKind(kind); err != nil {
		return nil, err
	}

	root := filepath.Join(s.dir, kind)
	files := make([]listedAsset, 0)
	err := filepath.WalkDir(root, func(fullPath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".tmp-") {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, fullPath)
		if err != nil {
			return err
		}
		files = append(files, listedAsset{
			path:    path.Join(kind, filepath.ToSlash(rel)),
			modTime: info.ModTime(),
		})
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list assets: %w", err)
	}

	sort.Slice(files, func(i, j int) bool {
		if files[i].modTime.Equal(files[j].modTime) {
			return files[i].path < files[j].path
		}
		return files[i].modTime.After(files[j].modTime)
	})
	result := make([]string, len(files))
	for i, file := range files {
		result[i] = file.path
	}
	return result, nil
}

func cleanRelPath(relPath string) (string, error) {
	if relPath == "" || strings.HasPrefix(relPath, "/") || strings.HasPrefix(relPath, `\`) || filepath.IsAbs(relPath) {
		return "", ErrInvalidPath
	}
	normalized := strings.ReplaceAll(relPath, `\`, "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return "", ErrInvalidPath
		}
	}
	cleaned := path.Clean(normalized)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", ErrInvalidPath
	}
	return cleaned, nil
}

func (s *Store) resolveRelPath(relPath string) (string, error) {
	cleaned, err := cleanRelPath(relPath)
	if err != nil {
		return "", err
	}
	fullPath := filepath.Join(s.dir, filepath.FromSlash(cleaned))
	relCheck, err := filepath.Rel(s.dir, fullPath)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", ErrInvalidPath
	}
	return fullPath, nil
}

// Open opens a stored asset by relative path, rejecting absolute or escaping paths.
func (s *Store) Open(relPath string) (io.ReadCloser, error) {
	fullPath, err := s.resolveRelPath(relPath)
	if err != nil {
		return nil, err
	}
	return os.Open(fullPath)
}

// Delete removes a stored asset by relative path, rejecting absolute or escaping paths.
func (s *Store) Delete(relPath string) error {
	fullPath, err := s.resolveRelPath(relPath)
	if err != nil {
		return err
	}
	if err := os.Remove(fullPath); err != nil {
		return fmt.Errorf("delete asset: %w", err)
	}
	return nil
}
