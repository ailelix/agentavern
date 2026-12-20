package server_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ailelix/AgenTavern/internal/server"
	"github.com/ailelix/AgenTavern/internal/websearch"
)

func TestSettingsWebSearch(t *testing.T) {
	webSvc := websearch.New(websearch.Config{Version: "test"})
	env := setupTestServerWith(t, func(d *server.Deps) {
		d.Web = webSvc
	})

	type webSettings struct {
		Enabled bool             `json:"web_search_enabled"`
		Sites   []websearch.Site `json:"wiki_sites"`
		Contact string           `json:"web_contact"`
	}
	get := func() webSettings {
		t.Helper()
		code, raw := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/settings", nil)
		if code != http.StatusOK {
			t.Fatalf("GET /api/settings = %d: %s", code, raw)
		}
		var ws webSettings
		if err := json.Unmarshal(raw, &ws); err != nil {
			t.Fatalf("decode settings: %v", err)
		}
		return ws
	}

	def := get()
	if def.Enabled {
		t.Fatal("web_search_enabled should default to false")
	}
	if len(def.Sites) != len(websearch.DefaultSites()) {
		t.Fatalf("default wiki_sites len = %d, want %d", len(def.Sites), len(websearch.DefaultSites()))
	}
	if def.Contact != "" {
		t.Fatalf("default web_contact = %q, want empty", def.Contact)
	}

	sites := append([]websearch.Site{}, def.Sites...)
	sites[0].Enabled = false
	sites = append(sites, websearch.Site{
		ID:      "custom-1",
		Name:    "BWIKI",
		APIURL:  "https://wiki.biligame.com/arknights/api.php",
		Enabled: true,
	})
	code, raw := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", map[string]any{
		"web_search_enabled": true,
		"wiki_sites":         sites,
		"web_contact":        "example-contact",
	})
	if code != http.StatusOK {
		t.Fatalf("PUT web search settings = %d: %s", code, raw)
	}

	after := get()
	if !after.Enabled {
		t.Fatal("expected web_search_enabled=true")
	}
	if after.Contact != "example-contact" {
		t.Fatalf("web_contact = %q, want %q", after.Contact, "example-contact")
	}
	if len(after.Sites) != len(websearch.DefaultSites())+1 || after.Sites[0].Enabled {
		t.Fatalf("unexpected wiki_sites after PUT: %+v", after.Sites)
	}

	badSites := []websearch.Site{{
		ID:      "custom-bad",
		Name:    "Bad",
		APIURL:  "http://example.com/index.php",
		Enabled: true,
	}}
	code, _ = doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", map[string]any{
		"wiki_sites": badSites,
	})
	if code != http.StatusBadRequest {
		t.Fatalf("invalid custom wiki site: status %d, want 400", code)
	}
}
