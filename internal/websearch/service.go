package websearch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ailelix/AgenTavern/pkg/ddgs"
)

const (
	webFetchChunkRunes = 6000
	defaultHTTPTimeout = 15 * time.Second
	wikiRequestTimeout = 8 * time.Second
)

// Config configures the web search and wiki aggregation service.
type Config struct {
	Sites   []Site
	Contact string
	Version string
}

// Service exposes wiki search, web search, and web page fetch operations.
type Service struct {
	mu        sync.Mutex
	sites     []Site
	contact   string
	version   string
	siteInfos map[string]siteInfo
	siteCaps  map[string]siteFallbackCaps

	wikiClient  *http.Client
	wikiTimeout time.Duration
	ddgsClient  *ddgs.DDGS
	limiter     *hostLimiter
	cache       *lruCache
}

// New constructs a Service with SSRF protection enabled.
func New(cfg Config) *Service {
	return newWithGuard(cfg, GuardPublicIP, true)
}

// newForTest constructs a Service for unit tests. When allowLoopback is true,
// the dial guard is disabled so httptest servers on 127.0.0.1 are reachable.
func newForTest(cfg Config, allowLoopback bool) *Service {
	guard := GuardPublicIP
	mergeDefaults := true
	if allowLoopback {
		guard = nil
		mergeDefaults = false
	}
	return newWithGuard(cfg, guard, mergeDefaults)
}

func newWithGuard(cfg Config, guard func(context.Context, netip.Addr) error, mergeDefaults bool) *Service {
	sites := cfg.Sites
	if mergeDefaults {
		sites = MergeSites(cfg.Sites)
	}
	clientOpts := ddgs.ClientOptions{
		Timeout:     defaultHTTPTimeout,
		Impersonate: true,
		DialGuard:   guard,
	}
	wikiOpts := ddgs.ClientOptions{
		Timeout:     wikiRequestTimeout,
		Impersonate: false,
		DialGuard:   guard,
	}
	return &Service{
		sites:       sites,
		contact:     strings.TrimSpace(cfg.Contact),
		version:     strings.TrimSpace(cfg.Version),
		siteInfos:   make(map[string]siteInfo),
		siteCaps:    make(map[string]siteFallbackCaps),
		wikiClient:  ddgs.NewHTTPClient(wikiOpts),
		wikiTimeout: wikiRequestTimeout,
		ddgsClient:  ddgs.New(ddgs.Options{Client: clientOpts}),
		limiter:     newHostLimiter(),
		cache:       newLRUCache(defaultCacheCap, defaultCacheTTL),
	}
}

// SetConfig updates the site list, contact string, and version.
func (s *Service) SetConfig(cfg Config) {
	merged := MergeSites(cfg.Sites)
	s.mu.Lock()
	s.sites = merged
	s.contact = strings.TrimSpace(cfg.Contact)
	s.version = strings.TrimSpace(cfg.Version)
	s.mu.Unlock()
}

func (s *Service) snapshot() (sites []Site, ua string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, site := range s.sites {
		if site.Enabled {
			sites = append(sites, site)
		}
	}
	ua = mediaWikiUA(s.version, s.contact)
	return sites, ua
}

// WikiSearch queries all enabled MediaWiki sites concurrently and formats the results.
func (s *Service) WikiSearch(ctx context.Context, query string) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("查询词不能为空")
	}

	sites, ua := s.snapshot()
	if len(sites) == 0 {
		return "没有启用的百科站点", nil
	}

	type siteOutcome struct {
		block    string
		hasHits  bool
		cooldown bool
	}

	outcomes := make([]siteOutcome, len(sites))
	var wg sync.WaitGroup
	for i, site := range sites {
		wg.Add(1)
		go func(i int, site Site) {
			defer wg.Done()
			cacheKey := "wiki:" + site.ID + ":" + query
			if cached, ok := s.cache.get(cacheKey); ok {
				if out, ok := cached.(siteOutcome); ok {
					outcomes[i] = out
					return
				}
			}

			siteTimeout := s.wikiTimeout
			if siteTimeout <= 0 {
				siteTimeout = wikiRequestTimeout
			}
			siteCtx, cancelSite := context.WithTimeout(ctx, siteTimeout)
			defer cancelSite()

			info, err := s.getSiteInfo(siteCtx, site, ua)
			if err != nil {
				if errors.Is(err, errHostCooldown) {
					outcomes[i] = siteOutcome{
						block:    fmt.Sprintf("%s 暂时不可用（访问受限，5 分钟后重试）", site.Name),
						cooldown: true,
					}
					return
				}
				if siteCtx.Err() != nil {
					outcomes[i] = siteOutcome{
						block: fmt.Sprintf("%s：查询失败（%v）", site.Name, err),
					}
					return
				}
				// Fall back to api_url-derived article links and unknown license so siteinfo
				// failures do not block searching (unless the host is rate-limited/cooldown).
				info = fallbackSiteInfo(site)
			}

			hits, err := s.mediaWikiSearch(siteCtx, site, info, query, ua)
			if err != nil {
				if errors.Is(err, errHostCooldown) {
					outcomes[i] = siteOutcome{
						block:    fmt.Sprintf("%s 暂时不可用（访问受限，5 分钟后重试）", site.Name),
						cooldown: true,
					}
					return
				}
				outcomes[i] = siteOutcome{
					block: fmt.Sprintf("%s：查询失败（%v）", site.Name, err),
				}
				return
			}

			if len(hits) == 0 {
				s.cache.set(cacheKey, siteOutcome{})
				return
			}

			var b strings.Builder
			if info.license != "" {
				fmt.Fprintf(&b, "【%s】（%s）", site.Name, info.license)
			} else {
				fmt.Fprintf(&b, "【%s】", site.Name)
			}
			for idx, h := range hits {
				fmt.Fprintf(&b, "\n%d. %s — %s", idx+1, h.title, h.url)
				if h.snippet != "" {
					fmt.Fprintf(&b, "\n   %s", h.snippet)
				}
			}
			out := siteOutcome{block: b.String(), hasHits: true}
			s.cache.set(cacheKey, out)
			outcomes[i] = out
		}(i, site)
	}
	wg.Wait()

	var blocks []string
	anyHits := false
	anyCooldown := false
	for _, out := range outcomes {
		if out.block != "" {
			blocks = append(blocks, out.block)
		}
		if out.hasHits {
			anyHits = true
		}
		if out.cooldown {
			anyCooldown = true
		}
	}

	if !anyHits {
		if anyCooldown || len(blocks) > 0 {
			if anyCooldown {
				return strings.Join(blocks, "\n\n"), nil
			}
			return strings.Join(blocks, "\n") + "\n没有找到相关百科条目", nil
		}
		return "没有找到相关百科条目", nil
	}
	return strings.Join(blocks, "\n\n"), nil
}

// WebSearch performs a metasearch via pkg/ddgs and formats up to 8 results.
func (s *Service) WebSearch(ctx context.Context, query string) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("查询词不能为空")
	}

	cacheKey := "web:" + query
	if cached, ok := s.cache.get(cacheKey); ok {
		if text, ok := cached.(string); ok {
			return text, nil
		}
	}

	results, err := s.ddgsClient.Text(ctx, query, ddgs.TextOptions{MaxResults: 8})
	if err != nil {
		if errors.Is(err, ddgs.ErrNoResults) {
			return "没有找到相关网页", nil
		}
		return "", err
	}
	if len(results) == 0 {
		return "没有找到相关网页", nil
	}

	var b strings.Builder
	for i, r := range results {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%d. %s — %s", i+1, r.Title, r.Href)
		if r.Body != "" {
			fmt.Fprintf(&b, "\n   %s", r.Body)
		}
	}
	formatted := b.String()
	s.cache.set(cacheKey, formatted)
	return formatted, nil
}

// WebFetch fetches a wiki article (via MediaWiki parse API) or a general web page
// and returns a paginated chunk starting at rune offset.
func (s *Service) WebFetch(ctx context.Context, rawURL string, offset int) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", errors.New("URL 不能为空")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("URL 无效：%w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("不支持的协议：%s", parsed.Scheme)
	}
	if parsed.Hostname() == "" {
		return "", errors.New("URL 缺少域名")
	}
	if offset < 0 {
		offset = 0
	}

	cacheKey := "page:" + rawURL
	var page wikiPage
	if cached, ok := s.cache.get(cacheKey); ok {
		page, _ = cached.(wikiPage)
	}

	if page.url == "" {
		matchedSite, matchedInfo, matchedTitle, isWiki := s.matchWikiSite(ctx, parsed)
		if isWiki {
			_, ua := s.snapshot()
			wp, err := s.mediaWikiParse(ctx, matchedSite, matchedInfo, matchedTitle, rawURL, ua)
			if err != nil {
				if errors.Is(err, errHostCooldown) {
					return "", fmt.Errorf("%s 暂时不可用（访问受限，5 分钟后重试）", matchedSite.Name)
				}
				return "", fmt.Errorf("读取百科条目失败：%w", err)
			}
			page = wp
		} else {
			p, err := s.ddgsClient.Extract(ctx, rawURL, 0)
			if err != nil {
				return "", fmt.Errorf("读取网页失败：%w", err)
			}
			page = wikiPage{
				url:   p.URL,
				title: p.Title,
				text:  p.Text,
			}
		}
		s.cache.set(cacheKey, page)
	}

	return formatPagedContent(page, offset), nil
}

func (s *Service) matchWikiSite(ctx context.Context, parsed *url.URL) (Site, siteInfo, string, bool) {
	host := strings.ToLower(parsed.Hostname())
	sites, ua := s.snapshot()
	for _, site := range sites {
		apiURL, err := url.Parse(site.APIURL)
		if err != nil {
			continue
		}
		apiHost := strings.ToLower(apiURL.Hostname())
		s.mu.Lock()
		info, hasInfo := s.siteInfos[site.APIURL]
		s.mu.Unlock()

		hostMatches := apiHost == host || (hasInfo && info.serverHost == host)
		if !hostMatches {
			continue
		}
		if !hasInfo {
			fetched, err := s.getSiteInfo(ctx, site, ua)
			if err != nil {
				continue
			}
			info = fetched
		}
		if title, ok := matchArticleTitle(parsed, info); ok {
			return site, info, title, true
		}
	}
	return Site{}, siteInfo{}, "", false
}

func formatPagedContent(page wikiPage, offset int) string {
	var header strings.Builder
	fmt.Fprintf(&header, "来源：%s", page.url)
	if page.title != "" {
		fmt.Fprintf(&header, "\n标题：%s", page.title)
	}
	if page.license != "" {
		fmt.Fprintf(&header, "\n许可：%s", page.license)
	}

	runes := []rune(page.text)
	total := len(runes)
	if offset >= total {
		if total == 0 {
			return header.String() + "\n\n（页面没有可读取的正文）"
		}
		return header.String() + fmt.Sprintf("\n\n（已到达正文末尾，共 %d 字）", total)
	}

	end := offset + webFetchChunkRunes
	if end > total {
		end = total
	}
	chunk := string(runes[offset:end])
	out := header.String() + "\n\n" + chunk
	if end < total {
		remaining := total - end
		out += fmt.Sprintf("\n\n（还剩 %d 字，用 offset=%d 继续读取）", remaining, end)
	}
	return out
}
