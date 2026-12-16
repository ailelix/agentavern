package server_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestSettingsCompactionRatios(t *testing.T) {
	env := setupTestServer(t, "")
	type ratios struct {
		Compact int `json:"memory_compact_ratio"`
		Keep    int `json:"memory_keep_ratio"`
	}
	get := func() ratios {
		t.Helper()
		code, raw := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/settings", nil)
		if code != http.StatusOK {
			t.Fatalf("GET /api/settings = %d: %s", code, raw)
		}
		var r ratios
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatalf("decode settings: %v", err)
		}
		return r
	}

	if r := get(); r.Compact != 60 || r.Keep != 45 {
		t.Fatalf("defaults = %+v, want 60/45", r)
	}

	code, raw := doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", map[string]any{
		"memory_compact_ratio": 70, "memory_keep_ratio": 50,
	})
	if code != http.StatusOK {
		t.Fatalf("PUT ratios = %d: %s", code, raw)
	}
	if r := get(); r.Compact != 70 || r.Keep != 50 {
		t.Fatalf("after PUT = %+v, want 70/50", r)
	}

	// Keeping as much as (or more than) the trigger would leave nothing to compact.
	code, _ = doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", map[string]any{"memory_keep_ratio": 70})
	if code != http.StatusBadRequest {
		t.Fatalf("keep >= compact: status %d, want 400", code)
	}
	code, _ = doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/settings", map[string]any{"memory_compact_ratio": 120})
	if code != http.StatusBadRequest {
		t.Fatalf("compact > 95: status %d, want 400", code)
	}
	if r := get(); r.Compact != 70 || r.Keep != 50 {
		t.Fatalf("rejected PUTs changed settings: %+v", r)
	}
}
