// Package skill parses SKILL.md documents, locates them in zip archives,
// and resolves/downloads skill archives from HTTPS git URLs.
package skill

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// MaxContentBytes is the maximum allowed size of a skill body after stripping frontmatter.
const MaxContentBytes = 64 << 10

var (
	ErrEmptyContent = errors.New("技能正文为空")
	ErrNoName       = errors.New("没有读到技能名称，请手动填写")
	ErrNotFound     = errors.New("没有找到 SKILL.md")
)

// TooLargeError reports a skill body exceeding MaxContentBytes.
type TooLargeError struct {
	Bytes int
}

func (e *TooLargeError) Error() string {
	kb := (e.Bytes + 1023) / 1024
	return fmt.Sprintf("技能正文超过 64KB（实际 %d KB）", kb)
}

// Doc represents a parsed SKILL.md document.
type Doc struct {
	Path        string
	Name        string
	Description string
	Content     string
}

type frontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

// ParseMarkdown parses a SKILL.md file, optionally extracting YAML frontmatter.
// Invalid or unclosed frontmatter is treated as plain markdown body.
func ParseMarkdown(raw []byte, fallbackName string) (Doc, error) {
	text := string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	text = strings.ReplaceAll(text, "\r\n", "\n")

	var fm frontmatter
	body := text
	if parsedFM, rest, ok := splitFrontmatter(text); ok {
		fm = parsedFM
		body = rest
	}

	body = strings.TrimSpace(body)
	if body == "" {
		return Doc{}, ErrEmptyContent
	}
	if len(body) > MaxContentBytes {
		return Doc{}, &TooLargeError{Bytes: len(body)}
	}

	name := strings.TrimSpace(fm.Name)
	if name == "" {
		name = firstHeading(body)
	}
	if name == "" {
		name = strings.TrimSpace(fallbackName)
	}
	if name == "" {
		return Doc{}, ErrNoName
	}

	return Doc{
		Name:        name,
		Description: strings.TrimSpace(fm.Description),
		Content:     body,
	}, nil
}

func splitFrontmatter(text string) (frontmatter, string, bool) {
	if !strings.HasPrefix(text, "---\n") {
		return frontmatter{}, text, false
	}
	lines := strings.Split(text, "\n")
	if len(lines) < 2 || lines[0] != "---" {
		return frontmatter{}, text, false
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if lines[i] == "---" {
			end = i
			break
		}
	}
	if end == -1 {
		return frontmatter{}, text, false
	}
	var fm frontmatter
	if err := yaml.Unmarshal([]byte(strings.Join(lines[1:end], "\n")), &fm); err != nil {
		return frontmatter{}, text, false
	}
	return fm, strings.Join(lines[end+1:], "\n"), true
}

func firstHeading(body string) string {
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "# "))
		}
	}
	return ""
}

// FromZip locates the shallowest SKILL.md entries (case-insensitive) inside data.
// When all entries share a single top-level directory, it is treated as the archive root and stripped.
// If subdir is non-empty, only entries under subdir/ (relative to the archive root) are considered.
func FromZip(data []byte, subdir string) ([]Doc, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("无法读取 zip 文件：%w", err)
	}

	var entries []zipEntry
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			continue
		}
		cleaned := strings.TrimPrefix(path.Clean(strings.ReplaceAll(f.Name, "\\", "/")), "/")
		if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
			continue
		}
		if strings.HasPrefix(cleaned, "__MACOSX/") {
			continue
		}
		entries = append(entries, zipEntry{rel: cleaned, file: f})
	}
	if len(entries) == 0 {
		return nil, ErrNotFound
	}

	// Strip common top-level directory if every file resides under it.
	if root := commonRoot(entries); root != "" {
		prefix := root + "/"
		for i := range entries {
			entries[i].rel = strings.TrimPrefix(entries[i].rel, prefix)
		}
	}

	normSubdir := strings.Trim(path.Clean(strings.ReplaceAll(subdir, "\\", "/")), "/")
	if normSubdir == "." {
		normSubdir = ""
	}
	subPrefix := ""
	if normSubdir != "" {
		subPrefix = normSubdir + "/"
	}

	var candidates []zipEntry
	minDepth := -1
	for _, e := range entries {
		if subPrefix != "" && !strings.HasPrefix(e.rel, subPrefix) {
			continue
		}
		if !strings.EqualFold(path.Base(e.rel), "SKILL.md") {
			continue
		}
		depth := strings.Count(e.rel, "/")
		if minDepth == -1 || depth < minDepth {
			minDepth = depth
			candidates = []zipEntry{e}
		} else if depth == minDepth {
			candidates = append(candidates, e)
		}
	}
	if len(candidates) == 0 {
		return nil, ErrNotFound
	}

	slices.SortFunc(candidates, func(a, b zipEntry) int {
		return strings.Compare(a.rel, b.rel)
	})

	docs := make([]Doc, 0, len(candidates))
	for _, c := range candidates {
		raw, err := readZipFile(c.file)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.rel, err)
		}
		fallback := ""
		if dir := path.Dir(c.rel); dir != "." {
			fallback = path.Base(dir)
		}
		doc, err := ParseMarkdown(raw, fallback)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.rel, err)
		}
		doc.Path = c.rel
		docs = append(docs, doc)
	}
	return docs, nil
}

type zipEntry struct {
	rel  string
	file *zip.File
}

func commonRoot(entries []zipEntry) string {
	root := ""
	for i, e := range entries {
		idx := strings.IndexByte(e.rel, '/')
		if idx <= 0 {
			return ""
		}
		seg := e.rel[:idx]
		if i == 0 {
			root = seg
		} else if seg != root {
			return ""
		}
	}
	return root
}

func readZipFile(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	const maxEntryRead = MaxContentBytes + (1 << 20)
	return io.ReadAll(io.LimitReader(rc, maxEntryRead))
}
