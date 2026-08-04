package main

import (
	"log/slog"
	"os"

	"github.com/ailelix/AgenTavern/cmd"
	"github.com/ailelix/AgenTavern/internal/log"
)

func main() {
	log.InitDefault()

	if err := cmd.Execute(); err != nil {
		slog.Error("application exited with error", "error", err)
		os.Exit(1)
	}
}
