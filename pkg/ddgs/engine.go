// Ported from github.com/deedy5/ddgs (MIT License, Copyright (c) deedy5).
package ddgs

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/antchfx/htmlquery"
	"golang.org/x/net/html"
)

const maxEngineBodyBytes = 4 << 20 // 4 MB safety cap for search result pages

// Result is a single web search result.
type Result struct {
	Title  string
	Href   string
	Body   string
	Engine string
}

// Query describes a search request passed to an Engine.
type Query struct {
	Text      string
	Region    string // default "wt-wt"
	TimeLimit string // "", "d", "w", "m", "y"
	Page      int    // default 1
}

// Engine is a single search backend.
type Engine interface {
	Name() string
	Provider() string  // engines sharing a provider are used at most once per search
	Priority() float64 // default 1; wikipedia is 2
	Search(ctx context.Context, c *http.Client, q Query) ([]Result, error)
}

// DefaultEngines returns the built-in text search engines.
func DefaultEngines() []Engine {
	return []Engine{
		newDuckDuckGoEngine(),
		newBraveEngine(),
		newMojeekEngine(),
		newYahooEngine(),
		newStartpageEngine(),
		newWikipediaEngine(),
	}
}

type xpathEngine struct {
	name          string
	provider      string
	priority      float64
	searchURL     string
	searchMethod  string
	headers       map[string]string
	itemsXPath    string
	elementsXPath map[string]string

	buildRequest func(ctx context.Context, c *http.Client, q Query) (reqURL string, values url.Values, cookies []*http.Cookie, err error)
	extractHref  func(item *html.Node, rawHref string) string
	postProcess  func(results []Result) []Result
}

func (e *xpathEngine) Name() string      { return e.name }
func (e *xpathEngine) Provider() string  { return e.provider }
func (e *xpathEngine) Priority() float64 { return e.priority }

func (e *xpathEngine) Search(ctx context.Context, c *http.Client, q Query) ([]Result, error) {
	if q.Region == "" {
		q.Region = "wt-wt"
	}
	if q.Page <= 0 {
		q.Page = 1
	}

	reqURL := e.searchURL
	var values url.Values
	var cookies []*http.Cookie
	if e.buildRequest != nil {
		var err error
		reqURL, values, cookies, err = e.buildRequest(ctx, c, q)
		if err != nil {
			return nil, err
		}
	}

	var req *http.Request
	var err error
	if e.searchMethod == http.MethodGet {
		u, parseErr := url.Parse(reqURL)
		if parseErr != nil {
			return nil, parseErr
		}
		if len(values) > 0 {
			existing := u.Query()
			for k, vs := range values {
				for _, v := range vs {
					existing.Set(k, v)
				}
			}
			u.RawQuery = existing.Encode()
		}
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	} else {
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, reqURL, strings.NewReader(values.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	if err != nil {
		return nil, err
	}

	for k, vs := range BrowserHeaders() {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	for k, v := range e.headers {
		req.Header.Set(k, v)
	}
	for _, ck := range cookies {
		req.AddCookie(ck)
	}

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", e.name, resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxEngineBodyBytes))
	if err != nil {
		return nil, err
	}
	return e.parseHTMLWithBase(string(raw), reqURL)
}

func (e *xpathEngine) parseHTML(htmlText string) ([]Result, error) {
	return e.parseHTMLWithBase(htmlText, e.searchURL)
}

func (e *xpathEngine) parseHTMLWithBase(htmlText, baseURL string) ([]Result, error) {
	doc, err := htmlquery.Parse(strings.NewReader(htmlText))
	if err != nil {
		return nil, err
	}

	items, err := htmlquery.QueryAll(doc, e.itemsXPath)
	if err != nil {
		return nil, err
	}

	results := make([]Result, 0, len(items))
	for _, item := range items {
		r := Result{Engine: e.name}
		if expr := e.elementsXPath["title"]; expr != "" {
			r.Title = extractXPathText(item, expr)
		}
		if expr := e.elementsXPath["href"]; expr != "" {
			r.Href = extractXPathText(item, expr)
		}
		if e.extractHref != nil {
			r.Href = e.extractHref(item, r.Href)
		}
		if expr := e.elementsXPath["body"]; expr != "" {
			r.Body = extractXPathText(item, expr)
		}
		results = append(results, r)
	}
	if e.postProcess != nil {
		results = e.postProcess(results)
	}
	return resolveAndFilterResults(results, baseURL), nil
}

func resolveAndFilterResults(results []Result, baseURL string) []Result {
	var base *url.URL
	if baseURL != "" {
		if u, err := url.Parse(baseURL); err == nil {
			base = u
		}
	}
	out := make([]Result, 0, len(results))
	for _, r := range results {
		rawHref := strings.TrimSpace(r.Href)
		if rawHref == "" {
			continue
		}
		u, err := url.Parse(rawHref)
		if err != nil {
			continue
		}
		if base != nil && !u.IsAbs() {
			u = base.ResolveReference(u)
		}
		scheme := strings.ToLower(u.Scheme)
		if (scheme != "http" && scheme != "https") || u.Hostname() == "" {
			continue
		}
		r.Href = u.String()
		out = append(out, r)
	}
	return out
}

func extractXPathText(node *html.Node, expr string) string {
	nodes, err := htmlquery.QueryAll(node, expr)
	if err != nil || len(nodes) == 0 {
		return ""
	}
	var b strings.Builder
	for _, n := range nodes {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		} else {
			b.WriteString(htmlquery.InnerText(n))
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func splitRegion(region string) (country, lang string) {
	parts := strings.SplitN(strings.ToLower(strings.TrimSpace(region)), "-", 2)
	if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
		return parts[0], parts[1]
	}
	return "wt", "wt"
}

func newDuckDuckGoEngine() *xpathEngine {
	const searchURL = "https://html.duckduckgo.com/html/"
	return &xpathEngine{
		name:         "duckduckgo",
		provider:     "bing",
		priority:     1,
		searchURL:    searchURL,
		searchMethod: http.MethodPost,
		itemsXPath:   "//div[contains(@class, 'body')]",
		elementsXPath: map[string]string{
			"title": ".//h2//text()",
			"href":  "./a/@href",
			"body":  "./a//text()",
		},
		buildRequest: func(_ context.Context, _ *http.Client, q Query) (string, url.Values, []*http.Cookie, error) {
			vals := url.Values{
				"q": {q.Text},
				"b": {""},
				"l": {q.Region},
			}
			if q.Page > 1 {
				vals.Set("s", strconv.Itoa(10+(q.Page-2)*15))
			}
			if q.TimeLimit != "" {
				vals.Set("df", q.TimeLimit)
			}
			return searchURL, vals, nil, nil
		},
		postProcess: func(results []Result) []Result {
			out := make([]Result, 0, len(results))
			for _, r := range results {
				if strings.HasPrefix(r.Href, "https://duckduckgo.com/y.js?") {
					continue
				}
				if r.Href == "" {
					continue
				}
				out = append(out, r)
			}
			return out
		},
	}
}

func newBraveEngine() *xpathEngine {
	const searchURL = "https://search.brave.com/search"
	tfMap := map[string]string{"d": "pd", "w": "pw", "m": "pm", "y": "py"}
	return &xpathEngine{
		name:         "brave",
		provider:     "brave",
		priority:     1,
		searchURL:    searchURL,
		searchMethod: http.MethodGet,
		itemsXPath:   "//div[@data-type='web']",
		elementsXPath: map[string]string{
			"title": ".//div[(contains(@class,'title') or contains(@class,'sitename-container')) and position()=last()]//text()",
			"href":  ".//a[div[contains(@class, 'title')]]/@href",
			"body":  ".//div[contains(@class, 'snippet')]//div[contains(@class, 'content')]//text()",
		},
		buildRequest: func(_ context.Context, _ *http.Client, q Query) (string, url.Values, []*http.Cookie, error) {
			vals := url.Values{
				"q":      {q.Text},
				"source": {"web"},
			}
			if tf, ok := tfMap[q.TimeLimit]; ok {
				vals.Set("tf", tf)
			}
			if q.Page > 1 {
				vals.Set("offset", strconv.Itoa(q.Page-1))
			}
			country, _ := splitRegion(q.Region)
			cookies := []*http.Cookie{{Name: "useLocation", Value: "0"}}
			if country != "wt" {
				cookies = append(cookies, &http.Cookie{Name: country, Value: country})
			}
			return searchURL, vals, cookies, nil
		},
		extractHref: extractBraveTargetURL,
		postProcess: func(results []Result) []Result {
			out := make([]Result, 0, len(results))
			for _, r := range results {
				if r.Href == "" {
					continue
				}
				out = append(out, r)
			}
			return out
		},
	}
}

func extractBraveTargetURL(item *html.Node, rawHref string) string {
	trimmed := strings.TrimSpace(rawHref)
	if !strings.HasPrefix(trimmed, "/go/") && !strings.Contains(trimmed, "://search.brave.com/go/") {
		return trimmed
	}
	for _, expr := range []string{".//cite//text()", ".//div[contains(@class,'url')]//text()"} {
		candidate := extractXPathText(item, expr)
		if parsed, ok := parseBraveDisplayURL(candidate); ok {
			return parsed
		}
	}
	return trimmed
}

func parseBraveDisplayURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "...") || strings.Contains(s, "…") {
		return "", false
	}
	if strings.Contains(s, "›") {
		parts := strings.Split(s, "›")
		segs := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" || strings.ContainsAny(p, " \t\r\n") {
				return "", false
			}
			segs = append(segs, p)
		}
		if len(segs) == 0 {
			return "", false
		}
		s = strings.Join(segs, "/")
	} else if strings.ContainsAny(s, " \t\r\n") {
		return "", false
	}
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", false
	}
	host := u.Hostname()
	if host == "" || !strings.Contains(host, ".") {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	return u.String(), true
}

func newMojeekEngine() *xpathEngine {
	const searchURL = "https://www.mojeek.com/search"
	return &xpathEngine{
		name:         "mojeek",
		provider:     "mojeek",
		priority:     1,
		searchURL:    searchURL,
		searchMethod: http.MethodGet,
		itemsXPath:   "//ul[contains(@class, 'results')]/li",
		elementsXPath: map[string]string{
			"title": ".//h2//text()",
			"href":  ".//h2/a/@href",
			"body":  ".//p[@class='s']//text()",
		},
		buildRequest: func(_ context.Context, _ *http.Client, q Query) (string, url.Values, []*http.Cookie, error) {
			vals := url.Values{"q": {q.Text}}
			if q.Page > 1 {
				vals.Set("s", strconv.Itoa((q.Page-1)*10+1))
			}
			country, lang := splitRegion(q.Region)
			var cookies []*http.Cookie
			if country != "wt" && lang != "wt" {
				cookies = append(cookies,
					&http.Cookie{Name: "arc", Value: country},
					&http.Cookie{Name: "lb", Value: lang},
				)
			}
			return searchURL, vals, cookies, nil
		},
		postProcess: func(results []Result) []Result {
			out := make([]Result, 0, len(results))
			for _, r := range results {
				if r.Href == "" {
					continue
				}
				out = append(out, r)
			}
			return out
		},
	}
}

func randomURLToken(numBytes int) string {
	b := make([]byte, numBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func extractYahooURL(u string) string {
	_, after, ok := strings.Cut(u, "/RU=")
	if !ok {
		return u
	}
	after, _, _ = strings.Cut(after, "/RK=")
	after, _, _ = strings.Cut(after, "/RS=")
	decoded, err := url.QueryUnescape(after)
	if err != nil {
		return after
	}
	return decoded
}

func newYahooEngine() *xpathEngine {
	return &xpathEngine{
		name:         "yahoo",
		provider:     "bing",
		priority:     1,
		searchURL:    "https://search.yahoo.com/search",
		searchMethod: http.MethodGet,
		itemsXPath:   "//div[contains(@class, 'relsrch')]",
		elementsXPath: map[string]string{
			"title": ".//div[contains(@class, 'Title')]//h3//text()",
			"href":  ".//div[contains(@class, 'Title')]//a/@href",
			"body":  ".//div[contains(@class, 'Text')]//text()",
		},
		buildRequest: func(_ context.Context, _ *http.Client, q Query) (string, url.Values, []*http.Cookie, error) {
			reqURL := fmt.Sprintf("https://search.yahoo.com/search;_ylt=%s;_ylu=%s", randomURLToken(18), randomURLToken(35))
			vals := url.Values{"p": {q.Text}}
			if q.Page > 1 {
				vals.Set("b", strconv.Itoa((q.Page-1)*7+1))
			}
			if q.TimeLimit != "" {
				vals.Set("btf", q.TimeLimit)
			}
			return reqURL, vals, nil, nil
		},
		postProcess: func(results []Result) []Result {
			out := make([]Result, 0, len(results))
			for _, r := range results {
				if r.Href == "" || strings.HasPrefix(r.Href, "https://www.bing.com/aclick?") {
					continue
				}
				if strings.Contains(r.Href, "/RU=") {
					r.Href = extractYahooURL(r.Href)
				}
				out = append(out, r)
			}
			return out
		},
	}
}

func newStartpageEngine() *xpathEngine {
	const homeURL = "https://www.startpage.com/"
	const searchURL = "https://www.startpage.com/sp/search"
	return &xpathEngine{
		name:         "startpage",
		provider:     "google",
		priority:     1,
		searchURL:    searchURL,
		searchMethod: http.MethodPost,
		headers:      map[string]string{"Referer": homeURL},
		itemsXPath:   "//div[contains(@class, 'result css')][./a]",
		elementsXPath: map[string]string{
			"title": ".//h2//text()",
			"href":  "./a/@href",
			"body":  ".//p//text()",
		},
		buildRequest: func(ctx context.Context, c *http.Client, q Query) (string, url.Values, []*http.Cookie, error) {
			sc, err := fetchStartpageSC(ctx, c, homeURL)
			if err != nil {
				return "", nil, nil, err
			}
			country, lang := splitRegion(q.Region)
			qsr := "en_US"
			if country != "wt" && lang != "wt" {
				qsr = lang + "_" + strings.ToUpper(country)
			}
			vals := url.Values{
				"query":    {q.Text},
				"cat":      {"web"},
				"t":        {"device"},
				"sc":       {sc},
				"lui":      {"english"},
				"language": {"english"},
				"abp":      {"1"},
				"abd":      {"0"},
				"abe":      {"0"},
				"qsr":      {qsr},
				"qadf":     {"moderate"},
				"segment":  {"organic"},
			}
			if q.Page > 1 {
				vals.Set("page", strconv.Itoa(q.Page))
			}
			if q.TimeLimit != "" {
				vals.Set("with_date", q.TimeLimit)
			}
			return searchURL, vals, nil, nil
		},
		postProcess: func(results []Result) []Result {
			out := make([]Result, 0, len(results))
			for _, r := range results {
				if r.Href == "" || strings.HasPrefix(r.Href, "https://www.google.com") {
					continue
				}
				out = append(out, r)
			}
			return out
		},
	}
}

func fetchStartpageSC(ctx context.Context, c *http.Client, homeURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, homeURL, nil)
	if err != nil {
		return "", err
	}
	for k, vs := range BrowserHeaders() {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("startpage: home HTTP %d", resp.StatusCode)
	}
	doc, err := htmlquery.Parse(io.LimitReader(resp.Body, maxEngineBodyBytes))
	if err != nil {
		return "", err
	}
	n := htmlquery.FindOne(doc, `//form[@id="search"]//input[@name="sc"]/@value`)
	if n == nil {
		return "", nil
	}
	return strings.TrimSpace(htmlquery.InnerText(n)), nil
}

type wikipediaEngine struct{}

func newWikipediaEngine() Engine { return &wikipediaEngine{} }

func (w *wikipediaEngine) Name() string      { return "wikipedia" }
func (w *wikipediaEngine) Provider() string  { return "wikipedia" }
func (w *wikipediaEngine) Priority() float64 { return 2 }

func wikipediaLang(region string) string {
	_, lang := splitRegion(region)
	if lang == "" || lang == "wt" {
		return "en"
	}
	return lang
}

func (w *wikipediaEngine) Search(ctx context.Context, c *http.Client, q Query) ([]Result, error) {
	lang := wikipediaLang(q.Region)
	apiURL := fmt.Sprintf(
		"https://%s.wikipedia.org/w/api.php?action=opensearch&profile=fuzzy&limit=1&search=%s",
		lang,
		url.QueryEscape(q.Text),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	for k, vs := range BrowserHeaders() {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("wikipedia: HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxEngineBodyBytes))
	if err != nil {
		return nil, err
	}
	results, err := parseWikipediaOpenSearch(raw)
	if err != nil || len(results) == 0 {
		return results, err
	}

	// Fetch plain-text intro extract when opensearch returns an empty description.
	if results[0].Body == "" {
		extractURL := fmt.Sprintf(
			"https://%s.wikipedia.org/w/api.php?action=query&format=json&prop=extracts&titles=%s&explaintext=1&exintro=1&redirects=1",
			lang,
			url.QueryEscape(results[0].Title),
		)
		ereq, err := http.NewRequestWithContext(ctx, http.MethodGet, extractURL, nil)
		if err == nil {
			for k, vs := range BrowserHeaders() {
				for _, v := range vs {
					ereq.Header.Add(k, v)
				}
			}
			if eresp, err := c.Do(ereq); err == nil {
				defer eresp.Body.Close()
				if eresp.StatusCode == http.StatusOK {
					var payload struct {
						Query struct {
							Pages map[string]struct {
								Extract string `json:"extract"`
							} `json:"pages"`
						} `json:"query"`
					}
					if json.NewDecoder(io.LimitReader(eresp.Body, maxEngineBodyBytes)).Decode(&payload) == nil {
						for _, p := range payload.Query.Pages {
							results[0].Body = strings.Join(strings.Fields(p.Extract), " ")
							break
						}
					}
				}
			}
		}
	}
	if strings.Contains(results[0].Body, "may refer to:") {
		return nil, nil
	}
	return results, nil
}

func parseWikipediaOpenSearch(raw []byte) ([]Result, error) {
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil, err
	}
	if len(arr) < 4 {
		return nil, errors.New("wikipedia: unexpected opensearch response")
	}
	var titles, descs, hrefs []string
	if err := json.Unmarshal(arr[1], &titles); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(arr[2], &descs)
	if err := json.Unmarshal(arr[3], &hrefs); err != nil {
		return nil, err
	}
	if len(titles) == 0 || len(hrefs) == 0 {
		return nil, nil
	}
	body := ""
	if len(descs) > 0 {
		body = strings.Join(strings.Fields(descs[0]), " ")
	}
	return []Result{{
		Title:  titles[0],
		Href:   hrefs[0],
		Body:   body,
		Engine: "wikipedia",
	}}, nil
}
