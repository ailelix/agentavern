package websearch

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMergeAndValidateSites(t *testing.T) {
	saved := []Site{
		{ID: "zhwiki", Name: "ignored", APIURL: "https://evil.example/api.php", Enabled: false, Builtin: true},
		{ID: "custom-1", Name: "My Wiki", APIURL: "https://wiki.biligame.com/arknights/api.php", Enabled: true, Builtin: false},
	}
	merged := MergeSites(saved)
	if len(merged) != len(DefaultSites())+1 {
		t.Fatalf("len(merged) = %d, want %d", len(merged), len(DefaultSites())+1)
	}
	if merged[0].ID != "zhwiki" || merged[0].Enabled {
		t.Fatalf("zhwiki should remain first and disabled: %+v", merged[0])
	}
	if merged[0].APIURL != "https://zh.wikipedia.org/w/api.php" {
		t.Fatalf("builtin APIURL should not be overridden: %+v", merged[0])
	}
	last := merged[len(merged)-1]
	if last.ID != "custom-1" || last.Builtin {
		t.Fatalf("custom site mismatch: %+v", last)
	}

	valid := Site{Name: "BWIKI", APIURL: "https://wiki.biligame.com/arknights/api.php"}
	if err := ValidateSite(valid); err != nil {
		t.Fatalf("expected valid site, got error: %v", err)
	}

	invalids := []Site{
		{Name: "", APIURL: "https://wiki.biligame.com/arknights/api.php"},
		{Name: "HTTP", APIURL: "http://wiki.biligame.com/arknights/api.php"},
		{Name: "BadPath", APIURL: "https://wiki.biligame.com/arknights/index.php"},
		{Name: "NoHost", APIURL: "https:///api.php"},
	}
	for _, s := range invalids {
		if err := ValidateSite(s); err == nil {
			t.Errorf("expected ValidateSite(%+v) to fail, got nil", s)
		}
	}
}

func TestGuardPublicIP(t *testing.T) {
	tests := []struct {
		ip      string
		allowed bool
	}{
		{"127.0.0.1", false},
		{"10.1.2.3", false},
		{"172.16.0.1", false},
		{"192.168.1.1", false},
		{"169.254.169.254", false},
		{"100.64.0.1", false},
		{"0.0.0.0", false},
		{"::1", false},
		{"::ffff:127.0.0.1", false},
		{"fe80::1", false},
		{"fc00::1", false},
		{"1.1.1.1", true},
		{"2606:4700::1111", true},
	}
	for _, tc := range tests {
		addr := netip.MustParseAddr(tc.ip)
		err := GuardPublicIP(context.Background(), addr)
		if tc.allowed && err != nil {
			t.Errorf("GuardPublicIP(%s) unexpectedly rejected: %v", tc.ip, err)
		}
		if !tc.allowed && err == nil {
			t.Errorf("GuardPublicIP(%s) unexpectedly allowed", tc.ip)
		}
	}
}

func TestMediaWikiSearchAndPage(t *testing.T) {
	var srvURL string
	var sawUA atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawUA.Store(r.Header.Get("User-Agent"))
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query()
		switch {
		case q.Get("meta") == "siteinfo":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"query": map[string]any{
					"general": map[string]any{
						"server":      srvURL,
						"articlepath": "/wiki/$1",
					},
					"rightsinfo": map[string]any{
						"text": "CC BY-NC-SA 4.0",
					},
				},
			})
		case q.Get("list") == "search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"query": map[string]any{
					"search": []map[string]any{
						{
							"title":   "阿米娅",
							"snippet": `罗德岛<span class="searchmatch">公开领袖</span> &amp; 术师干员`,
						},
					},
				},
			})
		case q.Get("action") == "parse":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"parse": map[string]any{
					"title":        "阿米娅",
					"displaytitle": "阿米娅",
					"text":         "<p>阿米娅是罗德岛的公开领袖。</p>",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	svc := newForTest(Config{
		Sites: []Site{{
			ID:      "testwiki",
			Name:    "测试百科",
			APIURL:  srv.URL + "/api.php",
			Enabled: true,
		}},
		Version: "1.2.3",
		Contact: "test-contact",
	}, true)

	out, err := svc.WikiSearch(context.Background(), "阿米娅")
	if err != nil {
		t.Fatalf("WikiSearch failed: %v", err)
	}
	for _, want := range []string{"【测试百科】（CC BY-NC-SA 4.0）", "阿米娅", srv.URL + "/wiki/" + url.PathEscape("阿米娅"), "罗德岛公开领袖 & 术师干员"} {
		if !strings.Contains(out, want) {
			t.Errorf("WikiSearch output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "<span") {
		t.Errorf("WikiSearch snippet should strip HTML tags:\n%s", out)
	}
	if ua, _ := sawUA.Load().(string); ua != "AgenTavern/1.2.3 (test-contact)" {
		t.Errorf("User-Agent = %q, want %q", ua, "AgenTavern/1.2.3 (test-contact)")
	}

	pageOut, err := svc.WebFetch(context.Background(), srv.URL+"/wiki/"+url.PathEscape("阿米娅"), 0)
	if err != nil {
		t.Fatalf("WebFetch wiki article failed: %v", err)
	}
	for _, want := range []string{"许可：CC BY-NC-SA 4.0", "阿米娅是罗德岛的公开领袖。"} {
		if !strings.Contains(pageOut, want) {
			t.Errorf("WebFetch wiki output missing %q:\n%s", want, pageOut)
		}
	}
}

func TestLimiterCooldown(t *testing.T) {
	t.Run("cooldown_after_429", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			http.Error(w, "rate limited", http.StatusTooManyRequests)
		}))
		defer srv.Close()

		svc := newForTest(Config{
			Sites: []Site{{
				ID:      "rlwiki",
				Name:    "限流百科",
				APIURL:  srv.URL + "/api.php",
				Enabled: true,
			}},
			Version: "0.1.0",
		}, true)

		_, _ = svc.WikiSearch(context.Background(), "first")
		firstHits := hits.Load()
		if firstHits == 0 {
			t.Fatal("expected at least one HTTP hit on first call")
		}

		out2, err := svc.WikiSearch(context.Background(), "second")
		if err != nil {
			t.Fatalf("second WikiSearch returned error: %v", err)
		}
		if hits.Load() != firstHits {
			t.Fatalf("expected no additional HTTP hits during cooldown, got %d (was %d)", hits.Load(), firstHits)
		}
		if !strings.Contains(out2, "暂时不可用") {
			t.Fatalf("expected cooldown message, got:\n%s", out2)
		}
	})

	t.Run("min_interval_1s", func(t *testing.T) {
		now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
		var slept []time.Duration
		lim := newHostLimiter()
		lim.now = func() time.Time { return now }
		lim.sleep = func(_ context.Context, d time.Duration) error {
			slept = append(slept, d)
			now = now.Add(d)
			return nil
		}

		release, err := lim.acquire(context.Background(), "example.com")
		if err != nil {
			t.Fatalf("first acquire: %v", err)
		}
		release(http.StatusOK)

		now = now.Add(200 * time.Millisecond)
		release2, err := lim.acquire(context.Background(), "example.com")
		if err != nil {
			t.Fatalf("second acquire: %v", err)
		}
		release2(http.StatusOK)

		if len(slept) != 1 || slept[0] != 800*time.Millisecond {
			t.Fatalf("slept = %v, want [800ms]", slept)
		}
	})
}

func TestWebFetchPagination(t *testing.T) {
	body := strings.Repeat("中", 14000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = fmt.Fprint(w, body)
	}))
	defer srv.Close()

	svc := newForTest(Config{Version: "0.1.0"}, true)

	p1, err := svc.WebFetch(context.Background(), srv.URL, 0)
	if err != nil {
		t.Fatalf("WebFetch offset 0: %v", err)
	}
	if !strings.Contains(p1, "用 offset=6000 继续读取") {
		t.Fatalf("expected continuation hint for offset=6000, got tail: %q", p1[len(p1)-min(len(p1), 120):])
	}
	if !strings.Contains(p1, "还剩 8000 字") {
		t.Fatalf("expected remaining 8000 chars hint, got tail: %q", p1[len(p1)-min(len(p1), 120):])
	}

	p3, err := svc.WebFetch(context.Background(), srv.URL, 12000)
	if err != nil {
		t.Fatalf("WebFetch offset 12000: %v", err)
	}
	if strings.Contains(p3, "继续读取") {
		t.Fatalf("did not expect continuation hint on final chunk, got:\n%s", p3)
	}
	if gotCount := strings.Count(p3, "中"); gotCount != 2000 {
		t.Fatalf("final chunk rune count = %d, want 2000", gotCount)
	}
}

func TestWebFetchRejectsPrivate(t *testing.T) {
	svc := New(Config{Version: "0.1.0"})
	urls := []string{
		"http://127.0.0.1:1/",
		"http://169.254.169.254/latest/meta-data/",
		"file:///etc/passwd",
	}
	for _, u := range urls {
		if _, err := svc.WebFetch(context.Background(), u, 0); err == nil {
			t.Errorf("expected WebFetch(%q) to fail, got nil", u)
		}
	}
}

func TestMediaWikiSiteinfoFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Get("meta") == "siteinfo":
			http.Error(w, "siteinfo unavailable", http.StatusInternalServerError)
		case q.Get("list") == "search":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"query": map[string]any{
					"search": []map[string]any{
						{
							"title":   "阿米娅",
							"snippet": "Fallback search hit",
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := newForTest(Config{
		Sites: []Site{{
			ID:      "fbwiki",
			Name:    "兜底百科",
			APIURL:  srv.URL + "/w/api.php",
			Enabled: true,
		}},
		Version: "1.0.0",
	}, true)

	out, err := svc.WikiSearch(context.Background(), "阿米娅")
	if err != nil {
		t.Fatalf("WikiSearch failed: %v", err)
	}
	wantURL := srv.URL + "/w/index.php?title=" + url.PathEscape("阿米娅")
	for _, want := range []string{"【兜底百科】（未知）", wantURL, "Fallback search hit"} {
		if !strings.Contains(out, want) {
			t.Errorf("WikiSearch fallback output missing %q:\n%s", want, out)
		}
	}
}

func TestWikiPerSiteTimeout(t *testing.T) {
	svcDefault := New(Config{Version: "1.0.0"})
	if svcDefault.wikiClient.Timeout != 8*time.Second {
		t.Fatalf("wikiClient.Timeout = %v, want 8s", svcDefault.wikiClient.Timeout)
	}

	block := make(chan struct{})
	defer close(block)
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	defer slowSrv.Close()

	fastSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query()
		if q.Get("meta") == "siteinfo" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"query": map[string]any{
					"general":    map[string]any{"server": "", "articlepath": "/wiki/$1"},
					"rightsinfo": map[string]any{"text": "CC BY-SA 4.0"},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"query": map[string]any{
				"search": []map[string]any{{"title": "Amiya", "snippet": "Fast hit"}},
			},
		})
	}))
	defer fastSrv.Close()

	svc := newForTest(Config{
		Sites: []Site{
			{ID: "slow", Name: "慢速百科", APIURL: slowSrv.URL + "/api.php", Enabled: true},
			{ID: "fast", Name: "快速百科", APIURL: fastSrv.URL + "/api.php", Enabled: true},
		},
		Version: "1.0.0",
	}, true)
	svc.wikiClient.Timeout = 150 * time.Millisecond
	svc.wikiTimeout = 150 * time.Millisecond
	svc.limiter.sleep = func(context.Context, time.Duration) error { return nil }

	start := time.Now()
	out, err := svc.WikiSearch(context.Background(), "Amiya")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("WikiSearch failed: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("WikiSearch took %v, slow site should have timed out quickly", elapsed)
	}
	if !strings.Contains(out, "慢速百科：查询失败") {
		t.Fatalf("expected slow site failure line, got:\n%s", out)
	}
	if !strings.Contains(out, "【快速百科】") || !strings.Contains(out, "Fast hit") {
		t.Fatalf("expected fast site results, got:\n%s", out)
	}
}

func TestMediaWikiActionNotAllowedFallback(t *testing.T) {
	var (
		listSearchHits atomic.Int32
		genSearchHits  atomic.Int32
		parseHits      atomic.Int32
		htmlHits       atomic.Int32
		lastHTMLUA     atomic.Value
		srvURL         string
	)
	longExtract := strings.Repeat("阿", 260)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Get("meta") == "siteinfo":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"query": map[string]any{
					"general": map[string]any{
						"server":      srvURL,
						"articlepath": "/$1",
					},
					"rightsinfo": map[string]any{
						"text": "CC BY-NC-SA 3.0",
					},
				},
			})
		case q.Get("list") == "search":
			listSearchHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"code": "action-notallowed",
					"info": "Unauthorized API call",
				},
			})
		case q.Get("generator") == "search":
			genSearchHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"query": map[string]any{
					"pages": []map[string]any{
						{
							"index":   2,
							"title":   "魔王阿米娅",
							"fullurl": srvURL + "/魔王阿米娅",
							"extract": "第二条简介",
						},
						{
							"index":   1,
							"title":   "阿米娅",
							"fullurl": srvURL + "/阿米娅",
							"extract": longExtract,
						},
					},
				},
			})
		case q.Get("action") == "parse":
			parseHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"code": "action-notallowed",
					"info": "Unauthorized API call",
				},
			})
		default:
			htmlHits.Add(1)
			lastHTMLUA.Store(r.Header.Get("User-Agent"))
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprint(w, `<!DOCTYPE html><html><head><title>阿米娅 - 测试萌百</title></head><body>
				<div class="mw-parser-output">
					<div class="toc">目录</div>
					<h2>简介<span class="mw-editsection">[编辑]</span></h2>
					<p>正文内容：阿米娅<sup class="reference">[1]</sup>。</p>
					<div class="navbox">导航框</div>
				</div>
			</body></html>`)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	svc := newForTest(Config{
		Sites: []Site{{
			ID:      "moelike",
			Name:    "萌百模拟",
			APIURL:  srv.URL + "/api.php",
			Enabled: true,
		}},
		Version: "1.0.0",
		Contact: "test-contact",
	}, true)
	svc.limiter.sleep = func(context.Context, time.Duration) error { return nil }

	// 1st WikiSearch: list=search rejected -> falls back to generator=search
	out1, err := svc.WikiSearch(context.Background(), "阿米娅")
	if err != nil {
		t.Fatalf("first WikiSearch failed: %v", err)
	}
	idxFirst := strings.Index(out1, "1. 阿米娅 — "+srvURL+"/阿米娅")
	idxSecond := strings.Index(out1, "2. 魔王阿米娅 — "+srvURL+"/魔王阿米娅")
	if idxFirst < 0 || idxSecond < 0 || idxFirst >= idxSecond {
		t.Fatalf("expected generator=search results sorted by index with fullurl, got:\n%s", out1)
	}
	if !strings.Contains(out1, "第二条简介") || strings.Contains(out1, longExtract) {
		t.Fatalf("expected long extract truncated and short extract kept, got:\n%s", out1)
	}
	if listSearchHits.Load() != 1 || genSearchHits.Load() != 1 {
		t.Fatalf("hits after 1st search: list=%d gen=%d, want 1/1", listSearchHits.Load(), genSearchHits.Load())
	}

	// 2nd WikiSearch: remembers fallback, skips list=search
	_, err = svc.WikiSearch(context.Background(), "凯尔希")
	if err != nil {
		t.Fatalf("second WikiSearch failed: %v", err)
	}
	if listSearchHits.Load() != 1 || genSearchHits.Load() != 2 {
		t.Fatalf("hits after 2nd search: list=%d gen=%d, want 1/2", listSearchHits.Load(), genSearchHits.Load())
	}

	// 1st WebFetch: action=parse rejected -> falls back to HTML fetch with self-identifying UA
	page1, err := svc.WebFetch(context.Background(), srvURL+"/阿米娅", 0)
	if err != nil {
		t.Fatalf("first WebFetch failed: %v", err)
	}
	for _, want := range []string{"许可：CC BY-NC-SA 3.0", "正文内容：阿米娅。"} {
		if !strings.Contains(page1, want) {
			t.Errorf("first WebFetch missing %q:\n%s", want, page1)
		}
	}
	for _, forbidden := range []string{"目录", "[编辑]", "[1]", "导航框"} {
		if strings.Contains(page1, forbidden) {
			t.Errorf("first WebFetch unexpectedly contains %q:\n%s", forbidden, page1)
		}
	}
	if ua, _ := lastHTMLUA.Load().(string); ua != "AgenTavern/1.0.0 (test-contact)" {
		t.Fatalf("HTML fallback User-Agent = %q, want %q", ua, "AgenTavern/1.0.0 (test-contact)")
	}
	if parseHits.Load() != 1 || htmlHits.Load() != 1 {
		t.Fatalf("hits after 1st fetch: parse=%d html=%d, want 1/1", parseHits.Load(), htmlHits.Load())
	}

	// 2nd WebFetch on another article: remembers fallback, skips action=parse
	_, err = svc.WebFetch(context.Background(), srvURL+"/魔王阿米娅", 0)
	if err != nil {
		t.Fatalf("second WebFetch failed: %v", err)
	}
	if parseHits.Load() != 1 || htmlHits.Load() != 2 {
		t.Fatalf("hits after 2nd fetch: parse=%d html=%d, want 1/2", parseHits.Load(), htmlHits.Load())
	}
}

func TestLiveWikiSearch(t *testing.T) {
	if os.Getenv("AGENTAVERN_LIVE") != "1" {
		t.Skip("set AGENTAVERN_LIVE=1 to run live tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	for _, site := range DefaultSites() {
		query := "阿米娅"
		if site.ID == "enwiki" {
			query = "Amiya"
		}
		sites := DefaultSites()
		for i := range sites {
			sites[i].Enabled = sites[i].ID == site.ID
		}
		svc := New(Config{Sites: sites, Version: "dev"})
		out, err := svc.WikiSearch(ctx, query)
		if err != nil {
			t.Errorf("[FAIL] site=%s err=%v", site.ID, err)
			continue
		}
		if strings.Contains(out, "查询失败") || strings.Contains(out, "暂时不可用") || strings.Contains(out, "没有找到相关百科条目") {
			t.Errorf("[FAIL] site=%s out=%s", site.ID, out)
			continue
		}
		t.Logf("[OK] site=%s\n%s", site.ID, out)
	}
}
