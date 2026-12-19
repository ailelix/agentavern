package skill

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

// MaxDownloadBytes is the maximum allowed size for downloaded archives and uploaded files.
const MaxDownloadBytes = 20 << 20

// ErrUnsupportedURL is returned when a URL cannot be resolved to a supported zip or markdown download.
var ErrUnsupportedURL = errors.New("暂不支持这个网址，请贴 GitHub 仓库网址，或下载 zip 后上传")

// Source describes a resolved remote download source for skills.
type Source struct {
	DownloadURL  string
	Kind         string // "zip" | "md"
	Subdir       string // only for zip; relative to archive root
	FallbackName string
}

// ResolveURL converts supported HTTPS git/archive/markdown URLs into a downloadable Source.
func ResolveURL(raw string) (Source, error) {
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || !strings.EqualFold(u.Scheme, "https") {
		return Source{}, ErrUnsupportedURL
	}

	if strings.EqualFold(u.Hostname(), "github.com") {
		return resolveGitHubURL(u)
	}

	ext := strings.ToLower(path.Ext(u.Path))
	switch ext {
	case ".zip":
		base := strings.TrimSuffix(path.Base(u.Path), path.Ext(u.Path))
		return Source{
			DownloadURL:  trimmed,
			Kind:         "zip",
			FallbackName: base,
		}, nil
	case ".md":
		return Source{
			DownloadURL:  trimmed,
			Kind:         "md",
			FallbackName: markdownFallbackName(u.Path),
		}, nil
	default:
		return Source{}, ErrUnsupportedURL
	}
}

func resolveGitHubURL(u *url.URL) (Source, error) {
	cleaned := strings.Trim(u.Path, "/")
	if cleaned == "" {
		return Source{}, ErrUnsupportedURL
	}
	segs := strings.Split(cleaned, "/")
	if len(segs) < 2 || segs[0] == "" || segs[1] == "" {
		return Source{}, ErrUnsupportedURL
	}
	owner := segs[0]
	repo := segs[1]

	if len(segs) == 2 {
		repo = strings.TrimSuffix(repo, ".git")
		if repo == "" {
			return Source{}, ErrUnsupportedURL
		}
		return Source{
			DownloadURL:  fmt.Sprintf("https://github.com/%s/%s/archive/HEAD.zip", owner, repo),
			Kind:         "zip",
			FallbackName: repo,
		}, nil
	}

	switch segs[2] {
	case "tree":
		if len(segs) < 4 || segs[3] == "" {
			return Source{}, ErrUnsupportedURL
		}
		ref := segs[3]
		subdir := strings.Join(segs[4:], "/")
		fallback := repo
		if subdir != "" {
			fallback = path.Base(subdir)
		}
		return Source{
			DownloadURL:  fmt.Sprintf("https://github.com/%s/%s/archive/%s.zip", owner, repo, ref),
			Kind:         "zip",
			Subdir:       subdir,
			FallbackName: fallback,
		}, nil
	case "blob":
		if len(segs) < 5 || segs[3] == "" {
			return Source{}, ErrUnsupportedURL
		}
		ref := segs[3]
		filePath := strings.Join(segs[4:], "/")
		if !strings.EqualFold(path.Ext(filePath), ".md") {
			return Source{}, ErrUnsupportedURL
		}
		return Source{
			DownloadURL:  fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s/%s", owner, repo, ref, filePath),
			Kind:         "md",
			FallbackName: markdownFallbackName(filePath),
		}, nil
	default:
		return Source{}, ErrUnsupportedURL
	}
}

func markdownFallbackName(filePath string) string {
	base := strings.TrimSuffix(path.Base(filePath), path.Ext(filePath))
	if strings.EqualFold(base, "SKILL") {
		dir := path.Dir(filePath)
		if dir == "." || dir == "/" || dir == "" {
			return ""
		}
		return path.Base(dir)
	}
	return base
}

// DefaultClient returns an HTTP client configured with a 30s timeout and http.DefaultTransport
// (which honors HTTPS_PROXY).
func DefaultClient() *http.Client {
	return &http.Client{
		Timeout:   30 * time.Second,
		Transport: http.DefaultTransport,
	}
}

// Download fetches rawURL using client and enforces MaxDownloadBytes.
func Download(ctx context.Context, client *http.Client, rawURL string) ([]byte, error) {
	if client == nil {
		client = DefaultClient()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("下载失败：%w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("下载失败：%w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("下载失败：HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > MaxDownloadBytes {
		return nil, errors.New("下载失败：文件超过 20MB")
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxDownloadBytes+1))
	if err != nil {
		return nil, fmt.Errorf("下载失败：%w", err)
	}
	if len(data) > MaxDownloadBytes {
		return nil, errors.New("下载失败：文件超过 20MB")
	}
	return data, nil
}

// Load resolves rawURL, downloads the archive or markdown file, and parses SKILL.md document(s).
func Load(ctx context.Context, client *http.Client, rawURL string) ([]Doc, error) {
	src, err := ResolveURL(rawURL)
	if err != nil {
		return nil, err
	}
	data, err := Download(ctx, client, src.DownloadURL)
	if err != nil {
		return nil, err
	}
	if src.Kind == "zip" {
		return FromZip(data, src.Subdir)
	}
	doc, err := ParseMarkdown(data, src.FallbackName)
	if err != nil {
		return nil, err
	}
	return []Doc{doc}, nil
}
