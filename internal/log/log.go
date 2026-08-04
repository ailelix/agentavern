package log

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
)

var logLevel = new(slog.LevelVar)

// InitDefault Init slog logger with default level INFO
func InitDefault() *slog.Logger {
	handler := slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: logLevel,
	})

	logger := slog.New(handler)
	slog.SetDefault(logger)
	return logger
}

// SetLogLevel Parse and set log level from string
func SetLogLevel(level string) error {
	var parsedLevel slog.Level

	switch strings.ToLower(level) {
	case "debug":
		parsedLevel = slog.LevelDebug
	case "info":
		parsedLevel = slog.LevelInfo
	case "warn":
		parsedLevel = slog.LevelWarn
	case "error":
		parsedLevel = slog.LevelError
	default:
		return fmt.Errorf("invalid log level: %s", level)
	}

	logLevel.Set(parsedLevel)
	return nil
}
