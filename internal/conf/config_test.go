package conf

import (
	"os"
	"path/filepath"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadMissingFileUsesDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg != Default() {
		t.Fatalf("got %+v, want defaults", cfg)
	}
}

func TestLoadOverridesOnlyGivenKeys(t *testing.T) {
	cfg, err := Load(writeConfig(t, "[server]\nport = 9000\n[database]\ntype = \"postgres\"\ndsn = \"postgres://x\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Port != 9000 || cfg.Database.Type != "postgres" || cfg.Database.DSN != "postgres://x" {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
	if cfg.Server.Host != Default().Server.Host || cfg.Database.Pool != Default().Database.Pool {
		t.Fatalf("unset keys lost their defaults: %+v", cfg)
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	for name, body := range map[string]string{
		"db type":  "[database]\ntype = \"oracle\"\n",
		"port":     "[server]\nport = 70000\n",
		"bad toml": "[server\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, body)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}
