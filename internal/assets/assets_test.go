package assets

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreListAndDelete(t *testing.T) {
	root := t.TempDir()
	s, err := New(root)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	got, err := s.List("wallpapers")
	if err != nil {
		t.Fatalf("List missing kind: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("List missing kind = %#v, want non-nil empty slice", got)
	}

	p1, err := s.Save("wallpapers", []byte("a"), "png")
	if err != nil {
		t.Fatalf("Save first wallpaper: %v", err)
	}
	p2, err := s.Save("wallpapers", []byte("b"), "jpg")
	if err != nil {
		t.Fatalf("Save second wallpaper: %v", err)
	}
	if _, err := s.Save("avatars", []byte("c"), "png"); err != nil {
		t.Fatalf("Save avatar: %v", err)
	}

	base := time.Now().Add(-time.Hour)
	for relPath, mtime := range map[string]time.Time{
		p1: base,
		p2: base.Add(time.Minute),
	} {
		fullPath := filepath.Join(root, filepath.FromSlash(relPath))
		if err := os.Chtimes(fullPath, mtime, mtime); err != nil {
			t.Fatalf("Chtimes(%q): %v", relPath, err)
		}
	}
	tmpPath := filepath.Join(root, filepath.FromSlash(filepath.Dir(p1)), ".tmp-upload")
	if err := os.WriteFile(tmpPath, []byte("partial"), 0o600); err != nil {
		t.Fatalf("write temporary asset: %v", err)
	}

	got, err = s.List("wallpapers")
	if err != nil {
		t.Fatalf("List wallpapers: %v", err)
	}
	if len(got) != 2 || got[0] != p2 || got[1] != p1 {
		t.Fatalf("List = %v, want [%s %s]", got, p2, p1)
	}

	for _, relPath := range []string{p1, p2} {
		fullPath := filepath.Join(root, filepath.FromSlash(relPath))
		if err := os.Chtimes(fullPath, base, base); err != nil {
			t.Fatalf("Chtimes tie(%q): %v", relPath, err)
		}
	}
	first, second := p1, p2
	if first > second {
		first, second = second, first
	}
	got, err = s.List("wallpapers")
	if err != nil {
		t.Fatalf("List tied wallpapers: %v", err)
	}
	if len(got) != 2 || got[0] != first || got[1] != second {
		t.Fatalf("List with tied mtimes = %v, want stable order [%s %s]", got, first, second)
	}

	if err := s.Delete(p1); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Open(p1); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Open deleted file = %v, want fs.ErrNotExist", err)
	}
	if err := s.Delete(p1); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("second Delete = %v, want fs.ErrNotExist", err)
	}
	for _, bad := range []string{"../x", "wallpapers/../../x", "/etc/passwd"} {
		if err := s.Delete(bad); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("Delete(%q) = %v, want ErrInvalidPath", bad, err)
		}
	}
	if _, err := s.List("../x"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("List bad kind = %v, want ErrInvalidPath", err)
	}
}

func TestStoreSaveAndOpen(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	data := []byte("hello png bytes")
	p1, err := s.Save("avatars", data, "png")
	if err != nil {
		t.Fatalf("first Save: %v", err)
	}
	p2, err := s.Save("avatars", data, "png")
	if err != nil {
		t.Fatalf("second Save: %v", err)
	}
	if p1 != p2 {
		t.Fatalf("expected identical path for identical content, got %q vs %q", p1, p2)
	}

	rc, err := s.Open(p1)
	if err != nil {
		t.Fatalf("Open(%q): %v", p1, err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(got) != string(data) {
		t.Fatalf("content mismatch: got %q want %q", got, data)
	}

	for _, bad := range []string{"../secret", "avatars/../../etc/passwd", "/etc/passwd"} {
		if _, err := s.Open(bad); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("Open(%q): expected ErrInvalidPath, got %v", bad, err)
		}
	}
}
