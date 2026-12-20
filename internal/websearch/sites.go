package websearch

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Site describes a MediaWiki API endpoint queried by wiki_search.
type Site struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	APIURL  string `json:"api_url"`
	Enabled bool   `json:"enabled"`
	Builtin bool   `json:"builtin"`
}

// DefaultSites returns the built-in MediaWiki sites.
func DefaultSites() []Site {
	return []Site{
		{
			ID:      "zhwiki",
			Name:    "维基百科（中文）",
			APIURL:  "https://zh.wikipedia.org/w/api.php",
			Enabled: true,
			Builtin: true,
		},
		{
			ID:      "enwiki",
			Name:    "维基百科（英文）",
			APIURL:  "https://en.wikipedia.org/w/api.php",
			Enabled: true,
			Builtin: true,
		},
		{
			ID:      "moegirl",
			Name:    "萌娘百科",
			APIURL:  "https://zh.moegirl.org.cn/api.php",
			Enabled: true,
			Builtin: true,
		},
		{
			ID:      "prts",
			Name:    "PRTS",
			APIURL:  "https://prts.wiki/api.php",
			Enabled: true,
			Builtin: true,
		},
	}
}

// MergeSites merges saved sites with built-in defaults.
// Built-in sites always remain present (preserving their Enabled flag);
// custom sites are appended afterwards.
func MergeSites(saved []Site) []Site {
	defaults := DefaultSites()
	builtinByID := make(map[string]int, len(defaults))
	out := make([]Site, len(defaults))
	copy(out, defaults)
	for i, d := range defaults {
		builtinByID[d.ID] = i
	}

	customIdx := 1
	usedIDs := make(map[string]struct{}, len(defaults))
	for _, d := range defaults {
		usedIDs[d.ID] = struct{}{}
	}

	for _, s := range saved {
		if idx, isBuiltin := builtinByID[s.ID]; isBuiltin {
			out[idx].Enabled = s.Enabled
			continue
		}
		if s.Builtin {
			continue
		}
		c := Site{
			ID:      strings.TrimSpace(s.ID),
			Name:    strings.TrimSpace(s.Name),
			APIURL:  strings.TrimSpace(s.APIURL),
			Enabled: s.Enabled,
			Builtin: false,
		}
		if c.ID == "" {
			for {
				candidate := fmt.Sprintf("custom-%d", customIdx)
				customIdx++
				if _, exists := usedIDs[candidate]; !exists {
					c.ID = candidate
					break
				}
			}
		} else if _, exists := usedIDs[c.ID]; exists {
			continue
		}
		usedIDs[c.ID] = struct{}{}
		out = append(out, c)
	}
	return out
}

// ValidateSite validates a custom MediaWiki site definition.
func ValidateSite(s Site) error {
	name := strings.TrimSpace(s.Name)
	if name == "" {
		return errors.New("站点名称不能为空")
	}
	rawURL := strings.TrimSpace(s.APIURL)
	if rawURL == "" {
		return errors.New("API 地址不能为空")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("API 地址无效：%w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return errors.New("API 地址必须使用 https")
	}
	if u.Hostname() == "" {
		return errors.New("API 地址缺少域名")
	}
	if !strings.HasSuffix(strings.ToLower(u.Path), "api.php") {
		return errors.New("API 地址路径必须以 api.php 结尾")
	}
	return nil
}
