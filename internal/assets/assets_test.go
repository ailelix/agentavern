package assets

import (
	"errors"
	"io"
	"testing"
)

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
