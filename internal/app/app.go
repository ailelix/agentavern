// Package app assembles dependencies and runs the server until shutdown.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/ailelix/AgenTavern/internal/assets"
	"github.com/ailelix/AgenTavern/internal/catalog"
	"github.com/ailelix/AgenTavern/internal/chat"
	"github.com/ailelix/AgenTavern/internal/conf"
	"github.com/ailelix/AgenTavern/internal/db"
	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/logx"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/server"
	"github.com/ailelix/AgenTavern/internal/store"
	"github.com/ailelix/AgenTavern/internal/version"
	"github.com/ailelix/AgenTavern/internal/websearch"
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
	if _, err := stStore.EnsureBackgroundPreset(ctx); err != nil {
		return fmt.Errorf("ensure background preset: %w", err)
	}
	catalogSvc := catalog.New(stStore, nil, log)
	catalogSvc.Start(ctx)
	imp := importer.New(stStore, assetStore, log)
	webSettings, _ := stStore.ListSettings(ctx, []string{store.SettingWikiSites, store.SettingWebContact})
	var savedWikiSites []websearch.Site
	if raw := webSettings[store.SettingWikiSites]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &savedWikiSites)
	}
	webSvc := websearch.New(websearch.Config{
		Sites:   savedWikiSites,
		Contact: webSettings[store.SettingWebContact],
		Version: version.Version,
	})
	chatSvc := chat.New(stStore, log)
	chatSvc.SetCatalog(catalogSvc)
	chatSvc.SetWebSearch(webSvc)
	jobsQueue := chatSvc.Jobs()

	srvHandler := server.New(server.Deps{
		DB:       gdb,
		Store:    stStore,
		Catalog:  catalogSvc,
		Importer: imp,
		Chat:     chatSvc,
		Jobs:     jobsQueue,
		Assets:   assetStore,
		Log:      log,
		Password: cfg.Server.Password,
		SPA:      web.FS(),
		Web:      webSvc,
	}).Handler(cfg.Log.Level == "debug")

	srv := &http.Server{
		Addr:              cfg.Server.Addr(),
		Handler:           srvHandler,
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
		chatSvc.Close()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		srvErr := srv.Shutdown(shutdownCtx)
		cancel()

		if jobsQueue != nil {
			jobCtx, jCancel := context.WithTimeout(context.Background(), 30*time.Second)
			if err := jobsQueue.WaitAll(jobCtx); err != nil {
				log.Warn("timed out waiting for background jobs on shutdown", "err", err)
			}
			jCancel()
		}
		return srvErr
	}
}
