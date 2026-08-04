package conf

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/BurntSushi/toml"
)

type Config struct {
	Server   ServerConfig
	Database DatabaseConfig
	Log      LogConfig
}

type ServerConfig struct {
	Host string `toml:"host"`
	Port int    `toml:"port"`
	URL  string `toml:"url"`
}

type DatabaseConfig struct {
	Type string             `toml:"type"`
	DSN  string             `toml:"dsn"`
	Pool DatabasePoolConfig `toml:"pool"`
}

type DatabasePoolConfig struct {
	MaxConn int `toml:"max_conn"`
	MaxIdle int `toml:"max_idle"`
}

type LogConfig struct {
	Level string `toml:"level"`
}

func DefaultConfig() Config {
	return Config{
		Server: ServerConfig{
			Host: "127.0.0.1",
			Port: 28080,
		},
		Database: DatabaseConfig{
			Type: "sqlite",
			DSN:  "./storage.db",
		},
		Log: LogConfig{
			Level: "info",
		},
	}
}

func LoadConfig(path string) (*Config, error) {
	cfg := DefaultConfig()
	metadata, err := toml.DecodeFile(path, &cfg)
	if err != nil {
		return nil, fmt.Errorf("fail to load config file, %w", err)
	}

	if undecoded := metadata.Undecoded(); len(undecoded) > 0 {
		return nil, fmt.Errorf("fail to decode config file, %v", undecoded)
	}

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config file %q: %w", path, err)
	}

	return &cfg, nil
}

func (c *Config) Validate() error {
	if c.Server.Host == "" {
		return errors.New("server.host cannot be empty")
	}

	if c.Server.Port < 1 || c.Server.Port > 65535 {
		return fmt.Errorf(
			"server.port must be between 1 and 65535, got %d",
			c.Server.Port,
		)
	}

	// URL is allowed to be empty
	if c.Server.URL != "" {
		parsed, err := url.ParseRequestURI(c.Server.URL)
		if err != nil {
			return fmt.Errorf("server.url is invalid: %w", err)
		}

		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return errors.New("server.url must use http or https")
		}
	}

	switch strings.ToLower(c.Database.Type) {
	case "sqlite", "mysql", "postgres":
	default:
		return fmt.Errorf(
			"database.type must be sqlite, mysql or postgres, got %q",
			c.Database.Type,
		)
	}

	if c.Database.DSN == "" {
		return errors.New("database.dsn cannot be empty")
	}

	if c.Database.Pool.MaxConn < 1 {
		return errors.New("database.pool.max_conn must be at least 1")
	}

	if c.Database.Pool.MaxIdle < 0 {
		return errors.New("database.pool.max_idle cannot be negative")
	}

	if c.Database.Pool.MaxIdle > c.Database.Pool.MaxConn {
		return errors.New(
			"database.pool.max_idle cannot exceed max_conn",
		)
	}

	switch strings.ToLower(c.Log.Level) {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf(
			"log.level must be debug, info, warn or error, got %q",
			c.Log.Level,
		)
	}

	return nil
}
