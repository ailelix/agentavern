// Package app assembles dependencies and runs the server until shutdown.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/ailelix/AgenTavern/internal/assets"
	"github.com/ailelix/AgenTavern/internal/chat"
	"github.com/ailelix/AgenTavern/internal/conf"
	"github.com/ailelix/AgenTavern/internal/db"
	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/logx"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/server"
	"github.com/ailelix/AgenTavern/internal/store"
	"github.com/ailelix/AgenTavern/web"
)

func Run(ctx context.Context, cfg conf.Config) error {
	log := logx.New(cfg.Log)
	slog.SetDefault(log)

	gdb, err := db.Open(cfg.Database, log)
	if err != nil {
		return err
	}
	if sqlDB, err := gdb.DB(); err == nil {
		defer sqlDB.Close()
	}
	if err := model.Migrate(gdb); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}

	assetStore, err := assets.New(cfg.Storage.Dir)
	if err != nil {
		return fmt.Errorf("init asset store: %w", err)
	}
	stStore := store.New(gdb)
	_ = importer.New(stStore, assetStore, log)
	_ = chat.New(stStore, log)

	srv := &http.Server{
		Addr:              cfg.Server.Addr(),
		Handler:           server.New(gdb, log, web.FS()).Handler(cfg.Log.Level == "debug"),
		ReadHeaderTimeout: 10 * time.Second,
		// No WriteTimeout: generation responses are long-lived SSE streams.
	}

	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", "http://"+srv.Addr, "db", cfg.Database.Type)
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}
