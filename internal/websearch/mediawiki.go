package websearch

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/ailelix/AgenTavern/pkg/ddgs"
)

const (
	maxWikiBodyBytes    = 4 << 20 // 4 MB
	maxWikiSnippetRunes = 200
)

type siteFallbackCaps struct {
	searchFallback bool
	parseFallback  bool
}

func (s *Service) getSiteCaps(apiURL string) siteFallbackCaps {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.siteCaps[apiURL]
}

func (s *Service) markSearchFallback(apiURL string) {
	s.mu.Lock()
	caps := s.siteCaps[apiURL]
	caps.searchFallback = true
	s.siteCaps[apiURL] = caps
	s.mu.Unlock()
}

func (s *Service) markParseFallback(apiURL string) {
	s.mu.Lock()
	caps := s.siteCaps[apiURL]
	caps.parseFallback = true
	s.siteCaps[apiURL] = caps
	s.mu.Unlock()
}

var htmlTagRe = regexp.MustCompile(`<[^>]+>`)

type siteInfo struct {
	server      string // e.g. https://zh.wikipedia.org
	serverHost  string // lowercase host
	articlePath string // e.g. /wiki/$1
	license     string
}

type wikiHit struct {
	title   string
	url     string
	snippet string
}

type wikiPage struct {
	url     string
	title   string
	text    string
	license string
}

func mediaWikiUA(version, contact string) string {
	v := strings.TrimSpace(version)
	if v == "" {
		v = "dev"
	}
	c := strings.TrimSpace(contact)
	if c == "" {
		return "AgenTavern/" + v
	}
	return fmt.Sprintf("AgenTavern/%s (%s)", v, c)
}

func (s *Service) wikiGetJSON(ctx context.Context, rawURL, ua string, dst any) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	release, err := s.limiter.acquire(ctx, limiterHostKey(u))
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		release(0)
		return err
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "gzip")

	resp, err := s.wikiClient.Do(req)
	if err != nil {
		release(0)
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		release(resp.StatusCode)
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	body, err := readMaybeGzip(resp, maxWikiBodyBytes)
	release(resp.StatusCode)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, dst)
}

func readMaybeGzip(resp *http.Response, limit int64) ([]byte, error) {
	var r io.Reader = resp.Body
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		gz, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		r = gz
	}
	return io.ReadAll(io.LimitReader(r, limit))
}

func (s *Service) getSiteInfo(ctx context.Context, site Site, ua string) (siteInfo, error) {
	s.mu.Lock()
	if info, ok := s.siteInfos[site.APIURL]; ok {
		s.mu.Unlock()
		return info, nil
	}
	s.mu.Unlock()

	params := url.Values{
		"action":        {"query"},
		"meta":          {"siteinfo"},
		"siprop":        {"general|rightsinfo"},
		"format":        {"json"},
		"formatversion": {"2"},
	}
	reqURL := site.APIURL + "?" + params.Encode()

	var resp struct {
		Query struct {
			General struct {
				Server      string `json:"server"`
				ArticlePath string `json:"articlepath"`
			} `json:"general"`
			RightsInfo struct {
				Text string `json:"text"`
				URL  string `json:"url"`
			} `json:"rightsinfo"`
		} `json:"query"`
	}
	if err := s.wikiGetJSON(ctx, reqURL, ua, &resp); err != nil {
		return siteInfo{}, err
	}

	apiParsed, _ := url.Parse(site.APIURL)
	scheme := "https"
	if apiParsed != nil && apiParsed.Scheme != "" {
		scheme = apiParsed.Scheme
	}

	server := strings.TrimSpace(resp.Query.General.Server)
	if strings.HasPrefix(server, "//") {
		server = scheme + ":" + server
	}
	if server == "" && apiParsed != nil {
		server = apiParsed.Scheme + "://" + apiParsed.Host
	}
	server = strings.TrimRight(server, "/")

	serverHost := ""
	if su, err := url.Parse(server); err == nil {
		serverHost = strings.ToLower(su.Hostname())
	}

	articlePath := strings.TrimSpace(resp.Query.General.ArticlePath)
	if articlePath == "" {
		articlePath = "/$1"
	}

	license := stripHTML(resp.Query.RightsInfo.Text)
	if license == "" {
		license = strings.TrimSpace(resp.Query.RightsInfo.URL)
	}

	info := siteInfo{
		server:      server,
		serverHost:  serverHost,
		articlePath: articlePath,
		license:     license,
	}

	s.mu.Lock()
	s.siteInfos[site.APIURL] = info
	s.mu.Unlock()
	return info, nil
}

func (s *Service) mediaWikiSearch(ctx context.Context, site Site, info siteInfo, query, ua string) ([]wikiHit, error) {
	if s.getSiteCaps(site.APIURL).searchFallback {
		return s.mediaWikiGeneratorSearch(ctx, site, info, query, ua)
	}

	params := url.Values{
		"action":        {"query"},
		"list":          {"search"},
		"srsearch":      {query},
		"srlimit":       {"3"},
		"srprop":        {"snippet"},
		"format":        {"json"},
		"formatversion": {"2"},
	}
	reqURL := site.APIURL + "?" + params.Encode()

	var resp struct {
		Error *struct {
			Code string `json:"code"`
			Info string `json:"info"`
		} `json:"error"`
		Query struct {
			Search []struct {
				Title   string `json:"title"`
				Snippet string `json:"snippet"`
			} `json:"search"`
		} `json:"query"`
	}
	if err := s.wikiGetJSON(ctx, reqURL, ua, &resp); err != nil {
		return nil, err
	}
	if resp.Error != nil {
		s.markSearchFallback(site.APIURL)
		return s.mediaWikiGeneratorSearch(ctx, site, info, query, ua)
	}

	hits := make([]wikiHit, 0, len(resp.Query.Search))
	for _, item := range resp.Query.Search {
		pageURL := buildArticleURL(info, item.Title)
		hits = append(hits, wikiHit{
			title:   item.Title,
			url:     pageURL,
			snippet: stripHTML(item.Snippet),
		})
	}
	return hits, nil
}

func (s *Service) mediaWikiGeneratorSearch(ctx context.Context, site Site, info siteInfo, query, ua string) ([]wikiHit, error) {
	params := url.Values{
		"action":        {"query"},
		"generator":     {"search"},
		"gsrsearch":     {query},
		"gsrlimit":      {"3"},
		"prop":          {"extracts|info"},
		"exintro":       {"1"},
		"explaintext":   {"1"},
		"exlimit":       {"3"},
		"inprop":        {"url"},
		"format":        {"json"},
		"formatversion": {"2"},
	}
	reqURL := site.APIURL + "?" + params.Encode()

	var resp struct {
		Error *struct {
			Code string `json:"code"`
			Info string `json:"info"`
		} `json:"error"`
		Query struct {
			Pages []struct {
				Index   int    `json:"index"`
				Title   string `json:"title"`
				FullURL string `json:"fullurl"`
				Extract string `json:"extract"`
			} `json:"pages"`
		} `json:"query"`
	}
	if err := s.wikiGetJSON(ctx, reqURL, ua, &resp); err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return nil, fmt.Errorf("%s", resp.Error.Info)
	}

	pages := resp.Query.Pages
	sort.Slice(pages, func(i, j int) bool {
		return pages[i].Index < pages[j].Index
	})

	hits := make([]wikiHit, 0, len(pages))
	for _, p := range pages {
		pageURL := strings.TrimSpace(p.FullURL)
		if pageURL == "" {
			pageURL = buildArticleURL(info, p.Title)
		}
		snippet := truncateRunes(strings.Join(strings.Fields(p.Extract), " "), maxWikiSnippetRunes)
		hits = append(hits, wikiHit{
			title:   p.Title,
			url:     pageURL,
			snippet: snippet,
		})
	}
	return hits, nil
}

func (s *Service) mediaWikiParse(ctx context.Context, site Site, info siteInfo, title, pageURL, ua string) (wikiPage, error) {
	if s.getSiteCaps(site.APIURL).parseFallback {
		return s.fetchWikiArticleHTML(ctx, info, pageURL, ua)
	}

	params := url.Values{
		"action":        {"parse"},
		"page":          {title},
		"prop":          {"text|displaytitle"},
		"redirects":     {"1"},
		"format":        {"json"},
		"formatversion": {"2"},
	}
	reqURL := site.APIURL + "?" + params.Encode()

	var resp struct {
		Error *struct {
			Code string `json:"code"`
			Info string `json:"info"`
		} `json:"error"`
		Parse struct {
			Title        string `json:"title"`
			DisplayTitle string `json:"displaytitle"`
			Text         string `json:"text"`
		} `json:"parse"`
	}
	if err := s.wikiGetJSON(ctx, reqURL, ua, &resp); err != nil {
		return wikiPage{}, err
	}
	if resp.Error != nil {
		s.markParseFallback(site.APIURL)
		return s.fetchWikiArticleHTML(ctx, info, pageURL, ua)
	}

	_, text, err := ddgs.HTMLToText(strings.NewReader(resp.Parse.Text))
	if err != nil {
		return wikiPage{}, err
	}
	displayTitle := stripHTML(resp.Parse.DisplayTitle)
	if displayTitle == "" {
		displayTitle = resp.Parse.Title
	}
	if displayTitle == "" {
		displayTitle = title
	}
	return wikiPage{
		url:     pageURL,
		title:   displayTitle,
		text:    text,
		license: info.license,
	}, nil
}

func (s *Service) fetchWikiArticleHTML(ctx context.Context, info siteInfo, pageURL, ua string) (wikiPage, error) {
	u, err := url.Parse(pageURL)
	if err != nil {
		return wikiPage{}, err
	}
	release, err := s.limiter.acquire(ctx, limiterHostKey(u))
	if err != nil {
		return wikiPage{}, err
	}

	headers := make(http.Header)
	headers.Set("User-Agent", ua)
	headers.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")

	p, err := ddgs.ExtractPage(ctx, s.wikiClient, pageURL, 0, headers)
	if err != nil {
		var httpErr *ddgs.HTTPStatusError
		if errors.As(err, &httpErr) {
			release(httpErr.StatusCode)
		} else {
			release(0)
		}
		return wikiPage{}, err
	}
	release(http.StatusOK)

	return wikiPage{
		url:     p.URL,
		title:   p.Title,
		text:    p.Text,
		license: info.license,
	}, nil
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

func limiterHostKey(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" || (strings.EqualFold(u.Scheme, "https") && port == "443") || (strings.EqualFold(u.Scheme, "http") && port == "80") {
		return host
	}
	return host + ":" + port
}

func buildArticleURL(info siteInfo, title string) string {
	escaped := url.PathEscape(strings.ReplaceAll(title, " ", "_"))
	return info.server + strings.Replace(info.articlePath, "$1", escaped, 1)
}

// fallbackSiteInfo derives article URLs from api_url (api.php -> index.php?title=$1)
// when siteinfo fails. It is not cached so future calls can retry siteinfo.
func fallbackSiteInfo(site Site) siteInfo {
	apiParsed, err := url.Parse(site.APIURL)
	if err != nil || apiParsed.Scheme == "" || apiParsed.Host == "" {
		return siteInfo{
			articlePath: "/index.php?title=$1",
			license:     "未知",
		}
	}
	server := apiParsed.Scheme + "://" + apiParsed.Host
	path := apiParsed.Path
	if idx := strings.LastIndex(strings.ToLower(path), "api.php"); idx >= 0 {
		path = path[:idx] + "index.php?title=$1"
	} else {
		path = "/index.php?title=$1"
	}
	return siteInfo{
		server:      server,
		serverHost:  strings.ToLower(apiParsed.Hostname()),
		articlePath: path,
		license:     "未知",
	}
}

func matchArticleTitle(u *url.URL, info siteInfo) (string, bool) {
	if u == nil || info.articlePath == "" {
		return "", false
	}
	prefix, suffix, ok := strings.Cut(info.articlePath, "$1")
	if !ok {
		return "", false
	}
	path := u.EscapedPath()
	if !strings.HasPrefix(path, prefix) || (suffix != "" && !strings.HasSuffix(path, suffix)) {
		return "", false
	}
	rawTitle := strings.TrimPrefix(path, prefix)
	if suffix != "" {
		rawTitle = strings.TrimSuffix(rawTitle, suffix)
	}
	if rawTitle == "" {
		return "", false
	}
	decoded, err := url.PathUnescape(rawTitle)
	if err != nil {
		return "", false
	}
	lower := strings.ToLower(decoded)
	if strings.HasSuffix(lower, "api.php") || strings.HasSuffix(lower, "index.php") || strings.HasPrefix(lower, "w/api.php") {
		return "", false
	}
	return strings.ReplaceAll(decoded, "_", " "), true
}

func stripHTML(s string) string {
	if s == "" {
		return ""
	}
	plain := html.UnescapeString(htmlTagRe.ReplaceAllString(s, ""))
	return strings.Join(strings.Fields(plain), " ")
}
