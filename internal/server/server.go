// Package server wires the HTTP API (gin) and the embedded SPA.
package server

import (
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/version"
)

type Server struct {
	db  *gorm.DB
	log *slog.Logger
	spa fs.FS
}

func New(db *gorm.DB, log *slog.Logger, spa fs.FS) *Server {
	return &Server{db: db, log: log, spa: spa}
}

func (s *Server) Handler(debug bool) http.Handler {
	if !debug {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	r.Use(gin.Recovery(), s.logRequests())

	api := r.Group("/api")
	api.GET("/health", s.health)

	r.NoRoute(s.spaHandler())
	return r
}

func (s *Server) health(c *gin.Context) {
	status := "ok"
	if sqlDB, err := s.db.DB(); err != nil || sqlDB.PingContext(c.Request.Context()) != nil {
		status = "degraded"
	}
	c.JSON(http.StatusOK, gin.H{"status": status, "version": version.Version})
}

// spaHandler serves built assets and falls back to 200.html so client-side
// routes survive a page reload. Unknown /api/* paths stay 404.
func (s *Server) spaHandler() gin.HandlerFunc {
	files := http.FileServerFS(s.spa)
	return func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api/") {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		name := strings.TrimPrefix(path.Clean(c.Request.URL.Path), "/")
		if name != "" {
			if st, err := fs.Stat(s.spa, name); err == nil && !st.IsDir() {
				if strings.HasPrefix(name, "_app/immutable/") {
					c.Header("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(c.Writer, c.Request)
				return
			}
		}
		page, err := fs.ReadFile(s.spa, "200.html")
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				c.String(http.StatusNotFound, "frontend not built: run `make frontend`")
				return
			}
			c.String(http.StatusInternalServerError, err.Error())
			return
		}
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/html; charset=utf-8", page)
	}
}

func (s *Server) logRequests() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		if strings.HasPrefix(c.Request.URL.Path, "/api/") {
			s.log.Debug("http", "method", c.Request.Method, "path", c.Request.URL.Path,
				"status", c.Writer.Status(), "dur", time.Since(start))
		}
	}
}
