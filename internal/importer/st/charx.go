package st

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

const (
	// MaxCHARXEntryBytes is the maximum uncompressed size allowed for a single ZIP entry (20 MiB).
	MaxCHARXEntryBytes int64 = 20 << 20
	// MaxCHARXTotalBytes is the maximum total uncompressed bytes extracted from a CHARX archive (100 MiB).
	MaxCHARXTotalBytes int64 = 100 << 20
	// MaxCHARXEntries is the maximum number of entries allowed inside a CHARX archive.
	MaxCHARXEntries = 512
)

var zipMagic = []byte{'P', 'K', 0x03, 0x04}

// ErrUnsafeCHARX indicates a CHARX archive violates path-safety or size constraints.
var ErrUnsafeCHARX = errors.New("unsafe charx archive")

// CardAsset describes an entry in a CCV3 card's data.assets array.
// Data is populated when the asset is extracted from a CHARX archive.
type CardAsset struct {
	Type string `json:"type"`
	URI  string `json:"uri"`
	Name string `json:"name"`
	Ext  string `json:"ext"`
	Data []byte `json:"-"`
}

// IsCHARX reports whether data starts with the ZIP magic header and contains a root card.json entry.
func IsCHARX(data []byte) bool {
	if !bytes.HasPrefix(data, zipMagic) {
		return false
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(zr.File) > MaxCHARXEntries {
		return false
	}
	for _, f := range zr.File {
		clean, err := validateCHARXPath(f.Name)
		if err != nil {
			return false
		}
		if clean == "card.json" && !f.FileInfo().IsDir() {
			return true
		}
	}
	return false
}

// ParseCHARX safely extracts a CCV3 (or CCV2) character card and its embedded assets from a CHARX ZIP archive.
func ParseCHARX(data []byte) (*Card, error) {
	if !bytes.HasPrefix(data, zipMagic) {
		return nil, fmt.Errorf("%w: invalid ZIP signature", ErrInvalidCard)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%w: open charx zip: %v", ErrInvalidCard, err)
	}
	if len(zr.File) > MaxCHARXEntries {
		return nil, fmt.Errorf("%w: too many entries (%d > %d)", ErrUnsafeCHARX, len(zr.File), MaxCHARXEntries)
	}

	entries := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		if f.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: symlink entry %q is not allowed", ErrUnsafeCHARX, f.Name)
		}
		clean, err := validateCHARXPath(f.Name)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnsafeCHARX, err)
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if f.UncompressedSize64 > uint64(MaxCHARXEntryBytes) {
			return nil, fmt.Errorf("%w: entry %q exceeds max size (%d > %d)", ErrUnsafeCHARX, clean, f.UncompressedSize64, MaxCHARXEntryBytes)
		}
		entries[clean] = f
	}

	cardFile, ok := entries["card.json"]
	if !ok {
		return nil, fmt.Errorf("%w: missing root card.json in charx archive", ErrInvalidCard)
	}

	var totalExtracted int64
	cardJSON, err := readZIPFileBounded(cardFile, &totalExtracted)
	if err != nil {
		return nil, err
	}

	card, specVer, err := parseCardJSON(cardJSON)
	if err != nil {
		return nil, err
	}
	card.SourceFormat = "charx_" + specVer

	// Extract embeded:// (spec spelling) and embedded:// (common spelling) assets.
	for i := range card.Assets {
		relPath, isEmbed, err := parseEmbeddedAssetURI(card.Assets[i].URI)
		if err != nil {
			return nil, fmt.Errorf("%w: asset URI %q: %v", ErrUnsafeCHARX, card.Assets[i].URI, err)
		}
		if !isEmbed {
			continue
		}
		zf, ok := entries[relPath]
		if !ok {
			card.Warnings = append(card.Warnings, fmt.Sprintf("CHARX 资产 %q 未在归档中找到", card.Assets[i].URI))
			continue
		}
		payload, err := readZIPFileBounded(zf, &totalExtracted)
		if err != nil {
			return nil, err
		}
		card.Assets[i].Data = payload
		if card.Assets[i].Ext == "" {
			ext := strings.TrimPrefix(strings.ToLower(path.Ext(relPath)), ".")
			card.Assets[i].Ext = ext
		}
	}

	return card, nil
}

func validateCHARXPath(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("empty archive entry path")
	}
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("null byte in path %q", raw)
	}
	normalized := strings.ReplaceAll(raw, `\`, "/")
	if strings.HasPrefix(normalized, "/") {
		return "", fmt.Errorf("absolute path %q is not allowed", raw)
	}
	// Reject Windows drive-letter paths like C:/foo.
	if len(normalized) >= 2 && normalized[1] == ':' &&
		((normalized[0] >= 'a' && normalized[0] <= 'z') || (normalized[0] >= 'A' && normalized[0] <= 'Z')) {
		return "", fmt.Errorf("drive-letter path %q is not allowed", raw)
	}
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return "", fmt.Errorf("path traversal %q is not allowed", raw)
		}
	}
	clean := path.Clean(normalized)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("invalid archive path %q", raw)
	}
	return clean, nil
}

func parseEmbeddedAssetURI(uri string) (relPath string, isEmbedded bool, err error) {
	lower := strings.ToLower(uri)
	var rest string
	switch {
	case strings.HasPrefix(lower, "embeded://"):
		rest = uri[len("embeded://"):]
	case strings.HasPrefix(lower, "embedded://"):
		rest = uri[len("embedded://"):]
	default:
		return "", false, nil
	}
	rest = strings.TrimLeft(rest, "/")
	clean, err := validateCHARXPath(rest)
	if err != nil {
		return "", true, err
	}
	return clean, true, nil
}

func readZIPFileBounded(f *zip.File, total *int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: open entry %q: %v", ErrInvalidCard, f.Name, err)
	}
	defer rc.Close()

	limit := MaxCHARXEntryBytes
	remaining := MaxCHARXTotalBytes - *total
	if remaining < 0 {
		return nil, fmt.Errorf("%w: total extracted size exceeds %d bytes", ErrUnsafeCHARX, MaxCHARXTotalBytes)
	}
	if remaining < limit {
		limit = remaining
	}

	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read entry %q: %v", ErrInvalidCard, f.Name, err)
	}
	if int64(len(data)) > limit {
		if limit == MaxCHARXEntryBytes {
			return nil, fmt.Errorf("%w: entry %q exceeds max size (%d bytes)", ErrUnsafeCHARX, f.Name, MaxCHARXEntryBytes)
		}
		return nil, fmt.Errorf("%w: total extracted size exceeds %d bytes", ErrUnsafeCHARX, MaxCHARXTotalBytes)
	}
	*total += int64(len(data))
	return data, nil
}
