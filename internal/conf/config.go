// Package conf loads the TOML configuration file.
package conf

import (
	"errors"
	"fmt"
	"os"

	"github.com/BurntSushi/toml"
)

type Config struct {
	Server   Server   `toml:"server"`
	Database Database `toml:"database"`
	Storage  Storage  `toml:"storage"`
	Log      Log      `toml:"log"`
}

type Server struct {
	Host string `toml:"host"`
	Port int    `toml:"port"`
	// Public base URL, used when generating absolute links. Optional.
	URL string `toml:"url"`
	// Optional single-user access password. Empty disables authentication.
	Password string `toml:"password"`
}

func (s Server) Addr() string { return fmt.Sprintf("%s:%d", s.Host, s.Port) }

type Database struct {
	Type string `toml:"type"` // sqlite | mysql | postgres
	DSN  string `toml:"dsn"`
	Pool Pool   `toml:"pool"`
}

type Pool struct {
	MaxConn int `toml:"max_conn"`
	MaxIdle int `toml:"max_idle"`
}

// Storage holds binary assets (card images, avatars, backgrounds) that are
// kept on disk rather than in the database.
type Storage struct {
	Dir string `toml:"dir"`
}

type Log struct {
	Level  string `toml:"level"`  // debug | info | warn | error
	Format string `toml:"format"` // text | json
}

func Default() Config {
	return Config{
		Server:   Server{Host: "127.0.0.1", Port: 28080},
		Database: Database{Type: "sqlite", DSN: "./data/agentavern.db", Pool: Pool{MaxConn: 16, MaxIdle: 4}},
		Storage:  Storage{Dir: "./data/assets"},
		Log:      Log{Level: "info", Format: "text"},
	}
}

// Load reads path on top of the defaults. A missing file is not an error:
// the defaults are returned so the app can start with zero configuration.
func Load(path string) (Config, error) {
	cfg := Default()
	if path == "" {
		return cfg, nil
	}
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("load config %s: %w", path, err)
	}
	return cfg, cfg.validate()
}

func (c Config) validate() error {
	switch c.Database.Type {
	case "sqlite", "mysql", "postgres":
	default:
		return fmt.Errorf("database.type: unsupported %q (want sqlite, mysql or postgres)", c.Database.Type)
	}
	if c.Server.Port <= 0 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port: invalid %d", c.Server.Port)
	}
	return nil
}
