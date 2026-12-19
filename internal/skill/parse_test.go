package skill

import (
	"archive/zip"
	"bytes"
	"errors"
	"strings"
	"testing"
)

func buildTestZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestParseFrontmatter(t *testing.T) {
	raw := "---\nname: humanizer-zh\ndescription: 去AI味\nallowed-tools:\n  - Read\n---\n\n# Humanizer-zh\n\n正文"
	doc, err := ParseMarkdown([]byte(raw), "fallback")
	if err != nil {
		t.Fatalf("ParseMarkdown: %v", err)
	}
	if doc.Name != "humanizer-zh" {
		t.Fatalf("expected Name=humanizer-zh, got %q", doc.Name)
	}
	if doc.Description != "去AI味" {
		t.Fatalf("expected Description=去AI味, got %q", doc.Description)
	}
	if doc.Content != "# Humanizer-zh\n\n正文" {
		t.Fatalf("unexpected Content: %q", doc.Content)
	}
}

func TestParseNoFrontmatterUsesHeading(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		fallback string
		wantName string
		wantErr  error
	}{
		{
			name:     "heading",
			raw:      "# 去八股\n内容",
			fallback: "ignored",
			wantName: "去八股",
		},
		{
			name:     "fallback",
			raw:      "内容",
			fallback: "x",
			wantName: "x",
		},
		{
			name:     "no name",
			raw:      "内容",
			fallback: "",
			wantErr:  ErrNoName,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := ParseMarkdown([]byte(tc.raw), tc.fallback)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("expected %v, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if doc.Name != tc.wantName {
				t.Fatalf("expected Name=%q, got %q", tc.wantName, doc.Name)
			}
		})
	}
}

func TestParseUnclosedFrontmatter(t *testing.T) {
	doc, err := ParseMarkdown([]byte("---\nname: a\n正文"), "f")
	if err != nil {
		t.Fatalf("ParseMarkdown: %v", err)
	}
	if doc.Name != "f" {
		t.Fatalf("expected Name=f, got %q", doc.Name)
	}
	if !strings.Contains(doc.Content, "name: a") {
		t.Fatalf("expected content to contain frontmatter text, got %q", doc.Content)
	}
}

func TestParseEmptyBody(t *testing.T) {
	_, err := ParseMarkdown([]byte("---\nname: a\n---\n  \n"), "")
	if !errors.Is(err, ErrEmptyContent) {
		t.Fatalf("expected ErrEmptyContent, got %v", err)
	}
}

func TestParseTooLarge(t *testing.T) {
	raw := "# Big\n" + strings.Repeat("a", 65537-6)
	_, err := ParseMarkdown([]byte(raw), "")
	var tooLarge *TooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("expected *TooLargeError, got %v", err)
	}
	if tooLarge.Bytes != 65537 {
		t.Fatalf("expected Bytes=65537, got %d", tooLarge.Bytes)
	}
	if got := tooLarge.Error(); got != "技能正文超过 64KB（实际 65 KB）" {
		t.Fatalf("unexpected error message: %q", got)
	}
}

func TestFromZipNested(t *testing.T) {
	data := buildTestZip(t, map[string]string{
		"pkg/README.md":                   "# readme",
		"pkg/humanizer-zh/SKILL.md":       "# Humanizer\nbody",
		"pkg/humanizer-zh/tests/SKILL.md": "# Nested Test\nbody",
	})
	docs, err := FromZip(data, "")
	if err != nil {
		t.Fatalf("FromZip: %v", err)
	}
	if len(docs) != 1 || docs[0].Path != "humanizer-zh/SKILL.md" {
		t.Fatalf("unexpected docs: %+v", docs)
	}
}

func TestFromZipMixedDepths(t *testing.T) {
	data := buildTestZip(t, map[string]string{
		"skills-main/template/SKILL.md":         "---\nname: template\n---\nbody-t",
		"skills-main/skills/pdf/SKILL.md":       "---\nname: pdf\n---\nbody-p",
		"skills-main/skills/pdf/forms/SKILL.md": "---\nname: nested\n---\nbody-n",
		"skills-main/skills/docx/SKILL.md":      "---\nname: docx\n---\nbody-d",
	})
	docs, err := FromZip(data, "")
	if err != nil {
		t.Fatalf("FromZip: %v", err)
	}
	var paths []string
	for _, d := range docs {
		paths = append(paths, d.Path)
	}
	want := []string{"skills/docx/SKILL.md", "skills/pdf/SKILL.md", "template/SKILL.md"}
	if strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
}

func TestFromZipKeepsBrokenCandidate(t *testing.T) {
	data := buildTestZip(t, map[string]string{
		"r-main/ok/SKILL.md":  "---\nname: ok\n---\nbody",
		"r-main/big/SKILL.md": "---\nname: big\n---\n" + strings.Repeat("x", MaxContentBytes+1),
	})
	docs, err := FromZip(data, "")
	if err != nil {
		t.Fatalf("FromZip: %v", err)
	}
	if len(docs) != 2 || docs[0].Path != "big/SKILL.md" || docs[0].Err != "技能正文超过 64KB（实际 65 KB）" || docs[1].Err != "" {
		t.Fatalf("unexpected docs: %+v", docs)
	}

	onlyBroken := buildTestZip(t, map[string]string{
		"r-main/a/SKILL.md": "---\nname: a\n---\n",
		"r-main/b/SKILL.md": "---\nname: b\n---\n",
	})
	if _, err := FromZip(onlyBroken, ""); err == nil {
		t.Fatal("expected an error when every candidate is broken")
	}
}

func TestFromZipMultipleCandidates(t *testing.T) {
	data := buildTestZip(t, map[string]string{
		"r-main/b/skill.md": "---\nname: b\n---\nbody-b",
		"r-main/a/SKILL.md": "---\nname: a\n---\nbody-a",
	})
	docs, err := FromZip(data, "")
	if err != nil {
		t.Fatalf("FromZip: %v", err)
	}
	if len(docs) != 2 {
		t.Fatalf("expected 2 docs, got %d", len(docs))
	}
	if docs[0].Path != "a/SKILL.md" || docs[1].Path != "b/skill.md" {
		t.Fatalf("expected sorted paths [a/SKILL.md, b/skill.md], got %+v", docs)
	}
}

func TestFromZipSubdirUnderArchiveRoot(t *testing.T) {
	data := buildTestZip(t, map[string]string{
		"r-main/skills/x/SKILL.md": "---\nname: x\n---\nbody-x",
		"r-main/skills/y/SKILL.md": "---\nname: y\n---\nbody-y",
	})
	docs, err := FromZip(data, "skills/y")
	if err != nil {
		t.Fatalf("FromZip: %v", err)
	}
	if len(docs) != 1 || docs[0].Name != "y" || docs[0].Path != "skills/y/SKILL.md" {
		t.Fatalf("unexpected docs: %+v", docs)
	}
}

func TestFromZipNotFound(t *testing.T) {
	data := buildTestZip(t, map[string]string{
		"README.md": "# readme",
	})
	_, err := FromZip(data, "")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
