package skill

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResolveURL(t *testing.T) {
	cases := []struct {
		input        string
		wantURL      string
		wantKind     string
		wantSubdir   string
		wantFallback string
		wantErr      error
	}{
		{
			input:        "https://github.com/o/humanizer-zh",
			wantURL:      "https://github.com/o/humanizer-zh/archive/HEAD.zip",
			wantKind:     "zip",
			wantFallback: "humanizer-zh",
		},
		{
			input:        "https://github.com/o/r.git",
			wantURL:      "https://github.com/o/r/archive/HEAD.zip",
			wantKind:     "zip",
			wantFallback: "r",
		},
		{
			input:        "https://github.com/o/r/",
			wantURL:      "https://github.com/o/r/archive/HEAD.zip",
			wantKind:     "zip",
			wantFallback: "r",
		},
		{
			input:        "https://github.com/o/r/tree/main",
			wantURL:      "https://github.com/o/r/archive/main.zip",
			wantKind:     "zip",
			wantFallback: "r",
		},
		{
			input:        "https://github.com/o/r/tree/main/skills/x",
			wantURL:      "https://github.com/o/r/archive/main.zip",
			wantKind:     "zip",
			wantSubdir:   "skills/x",
			wantFallback: "x",
		},
		{
			input:        "https://github.com/o/r/blob/main/x/SKILL.md",
			wantURL:      "https://raw.githubusercontent.com/o/r/main/x/SKILL.md",
			wantKind:     "md",
			wantFallback: "x",
		},
		{
			input:        "https://raw.githubusercontent.com/o/r/main/style.md",
			wantURL:      "https://raw.githubusercontent.com/o/r/main/style.md",
			wantKind:     "md",
			wantFallback: "style",
		},
		{
			input:        "https://gitlab.com/o/r/-/archive/main/r-main.zip?x=1",
			wantURL:      "https://gitlab.com/o/r/-/archive/main/r-main.zip?x=1",
			wantKind:     "zip",
			wantFallback: "r-main",
		},
		{
			input:   "http://github.com/o/r",
			wantErr: ErrUnsupportedURL,
		},
		{
			input:   "https://example.com/page",
			wantErr: ErrUnsupportedURL,
		},
		{
			input:   "https://github.com/o",
			wantErr: ErrUnsupportedURL,
		},
	}

	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			got, err := ResolveURL(tc.input)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("expected %v, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.DownloadURL != tc.wantURL || got.Kind != tc.wantKind || got.Subdir != tc.wantSubdir || got.FallbackName != tc.wantFallback {
				t.Fatalf("got %+v, want {DownloadURL:%q Kind:%q Subdir:%q FallbackName:%q}", got, tc.wantURL, tc.wantKind, tc.wantSubdir, tc.wantFallback)
			}
		})
	}
}

func TestDownload(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte("hello"))
		case "/missing":
			http.Error(w, "nope", http.StatusNotFound)
		case "/huge":
			_, _ = w.Write(bytes.Repeat([]byte("a"), MaxDownloadBytes+1))
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	client := srv.Client()

	body, err := Download(ctx, client, srv.URL+"/ok")
	if err != nil {
		t.Fatalf("Download ok: %v", err)
	}
	if string(body) != "hello" {
		t.Fatalf("expected hello, got %q", string(body))
	}

	_, err = Download(ctx, client, srv.URL+"/missing")
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("expected HTTP 404 error, got %v", err)
	}

	_, err = Download(ctx, client, srv.URL+"/huge")
	if err == nil || !strings.Contains(err.Error(), "超过 20MB") {
		t.Fatalf("expected size limit error, got %v", err)
	}
}

func TestLoadZipFromURL(t *testing.T) {
	zipData := buildTestZip(t, map[string]string{
		"repo-main/a/SKILL.md": "---\nname: a\n---\nbody-a",
		"repo-main/b/SKILL.md": "---\nname: b\n---\nbody-b",
	})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/r.zip" {
			_, _ = w.Write(zipData)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	docs, err := Load(context.Background(), srv.Client(), srv.URL+"/r.zip")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(docs) != 2 || docs[0].Name != "a" || docs[1].Name != "b" {
		t.Fatalf("unexpected docs: %+v", docs)
	}
}
