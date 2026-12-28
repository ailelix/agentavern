// Package server wires the HTTP API (gin) and the embedded SPA.
package server

import (
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/assets"
	"github.com/ailelix/AgenTavern/internal/catalog"
	"github.com/ailelix/AgenTavern/internal/chat"
	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/jobs"
	"github.com/ailelix/AgenTavern/internal/skill"
	"github.com/ailelix/AgenTavern/internal/store"
	"github.com/ailelix/AgenTavern/internal/version"
	"github.com/ailelix/AgenTavern/internal/websearch"
)

// Deps supplies all dependencies required by the HTTP server.
type Deps struct {
	DB              *gorm.DB
	Store           *store.Store
	Catalog         *catalog.Service
	Importer        *importer.Importer
	Chat            *chat.Service
	Jobs            *jobs.Queue
	Assets          *assets.Store
	Log             *slog.Logger
	Password        string
	SPA             fs.FS
	SkillHTTPClient *http.Client
	Web             *websearch.Service
}

// Server serves the REST/SSE API and embedded Svelte SPA.
type Server struct {
	db          *gorm.DB
	store       *store.Store
	catalog     *catalog.Service
	importer    *importer.Importer
	chat        *chat.Service
	jobs        *jobs.Queue
	assets      *assets.Store
	log         *slog.Logger
	password    string
	spa         fs.FS
	skillClient *http.Client
	web         *websearch.Service

	secretMu sync.Mutex
	secret   []byte
}

// New constructs a Server from deps.
func New(deps Deps) *Server {
	log := deps.Log
	if log == nil {
		log = slog.Default()
	}
	skillClient := deps.SkillHTTPClient
	if skillClient == nil {
		skillClient = skill.DefaultClient()
	}
	return &Server{
		db:          deps.DB,
		store:       deps.Store,
		catalog:     deps.Catalog,
		importer:    deps.Importer,
		chat:        deps.Chat,
		jobs:        deps.Jobs,
		assets:      deps.Assets,
		log:         log,
		password:    deps.Password,
		spa:         deps.SPA,
		skillClient: skillClient,
		web:         deps.Web,
	}
}

// Handler builds the gin router with middleware, API routes, and SPA fallback.
func (s *Server) Handler(debug bool) http.Handler {
	if !debug {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	r.Use(gin.Recovery(), s.logRequests())

	api := r.Group("/api")
	api.GET("/health", s.health)

	auth := api.Group("/auth")
	auth.GET("/status", s.authStatus)
	auth.POST("/login", s.authLogin)
	auth.POST("/logout", s.authLogout)

	authed := api.Group("")
	authed.Use(s.authMiddleware())
	s.registerRoutes(authed)

	r.NoRoute(s.spaHandler())
	return r
}

func (s *Server) registerRoutes(api *gin.RouterGroup) {
	api.POST("/import", s.importResource)
	api.GET("/assets/*path", s.getAsset)
	api.GET("/wallpapers", s.listWallpapers)
	api.POST("/wallpapers", s.postWallpaper)
	api.DELETE("/wallpapers/*path", s.deleteWallpaper)

	api.GET("/characters", s.listCharacters)
	api.POST("/characters", s.createCharacter)
	api.GET("/characters/:id", s.getCharacter)
	api.PATCH("/characters/:id", s.patchCharacter)
	api.PUT("/characters/:id/avatar", s.putCharacterAvatar)
	api.DELETE("/characters/:id", s.deleteCharacter)
	api.GET("/characters/:id/scripts", s.listCharacterScripts)
	api.PUT("/characters/:id/scripts", s.putCharacterScripts)
	api.GET("/characters/:id/st-character", s.stCharacter)
	api.GET("/characters/:id/state-template", s.getCharacterStateTemplate)
	api.PUT("/characters/:id/state-schema", s.putCharacterStateSchema)
	api.PATCH("/card-scripts/:id", s.patchCardScript)

	api.GET("/variables", s.getVariables)
	api.PUT("/variables", s.putVariables)

	api.GET("/lorebooks", s.listLorebooks)
	api.POST("/lorebooks", s.createLorebook)
	api.PATCH("/lorebooks/:id", s.patchLorebook)
	api.DELETE("/lorebooks/:id", s.deleteLorebook)
	api.GET("/lorebooks/:id/entries", s.listLorebookEntries)
	api.POST("/lorebooks/:id/entries", s.createLoreEntry)
	api.PATCH("/lore-entries/:id", s.patchLoreEntry)
	api.DELETE("/lore-entries/:id", s.deleteLoreEntry)

	api.GET("/presets", s.listPresets)
	api.POST("/presets", s.createPreset)
	api.PATCH("/presets/:id", s.patchPreset)
	api.GET("/presets/:id/entries", s.listPresetEntries)
	api.GET("/presets/:id/scripts", s.listPresetScripts)
	api.PUT("/presets/:id/scripts", s.putPresetScripts)
	api.GET("/presets/:id/st-settings", s.presetSTSettings)
	api.POST("/presets/:id/entries", s.createPresetEntry)
	api.PATCH("/preset-entries/:id", s.patchPresetEntry)
	api.DELETE("/preset-entries/:id", s.deletePresetEntry)
	api.PUT("/presets/:id/order", s.putPresetOrder)
	api.DELETE("/presets/:id", s.deletePreset)
	api.POST("/presets/:id/reset", s.resetPreset)
	api.POST("/presets/:id/copy", s.copyPreset)

	api.GET("/regex", s.listRegex)
	api.POST("/regex", s.createRegex)
	api.PUT("/regex", s.putRegex)
	api.PATCH("/regex/:id", s.patchRegex)
	api.DELETE("/regex/:id", s.deleteRegex)

	api.GET("/personas", s.listPersonas)
	api.POST("/personas", s.createPersona)
	api.PATCH("/personas/:id", s.patchPersona)
	api.PUT("/personas/:id/avatar", s.putPersonaAvatar)
	api.DELETE("/personas/:id", s.deletePersona)

	api.GET("/providers", s.listProviders)
	api.POST("/providers", s.createProvider)
	api.PATCH("/providers/:id", s.patchProvider)
	api.DELETE("/providers/:id", s.deleteProvider)
	api.GET("/providers/:id/models", s.listProviderModels)
	api.POST("/providers/:id/models/refresh", s.refreshProviderModels)
	api.PATCH("/providers/:id/models", s.patchProviderModel)

	api.GET("/profiles", s.listProfiles)
	api.POST("/profiles", s.createProfile)
	api.PATCH("/profiles/:id", s.patchProfile)
	api.DELETE("/profiles/:id", s.deleteProfile)

	api.GET("/catalog", s.getCatalogStatus)
	api.POST("/catalog/refresh", s.refreshCatalog)
	api.GET("/catalog/models", s.searchCatalogModels)

	api.GET("/settings", s.getSettings)
	api.PUT("/settings", s.putSettings)

	api.GET("/user-profile", s.getUserProfile)
	api.PUT("/user-profile", s.putUserProfile)
	api.DELETE("/user-profile", s.deleteUserProfile)
	api.POST("/user-profile/run", s.runUserProfile)
	api.GET("/user-profile/scope", s.getUserProfileScope)
	api.PUT("/user-profile/scope", s.putUserProfileScope)

	api.GET("/characters/:id/chats", s.listCharacterChats)
	api.POST("/characters/:id/chats", s.createCharacterChat)
	api.GET("/chats/:id", s.getChat)
	api.PATCH("/chats/:id", s.patchChat)
	api.DELETE("/chats/:id", s.deleteChat)
	api.POST("/chats/:id/send", s.sendChatMessage)
	api.POST("/chats/:id/regenerate", s.regenerateChat)
	api.GET("/chats/:id/live", s.attachChatLive)
	api.POST("/chats/:id/stop", s.stopChatGeneration)
	api.POST("/chats/:id/messages", s.appendChatMessage)
	api.POST("/chats/:id/messages/splice-delete", s.spliceDeleteMessages)
	api.POST("/chats/:id/messages/rotate", s.rotateMessages)
	api.POST("/chats/:id/generate", s.generateChatText)
	api.GET("/chats/:id/compat-bootstrap", s.getCompatBootstrap)
	api.GET("/chats/:id/memory", s.getChatMemory)
	api.GET("/chats/:id/context-preview", s.getChatContextPreview)
	api.GET("/chats/:id/usage", s.getChatUsage)
	api.GET("/chats/:id/lorebooks", s.getChatLorebooks)
	api.PUT("/chats/:id/lorebooks", s.putChatLorebooks)
	api.POST("/chats/:id/lorebooks/:lorebookId/copy", s.copyChatLorebook)
	api.GET("/chats/:id/skills", s.getChatSkills)
	api.PUT("/chats/:id/skills", s.putChatSkills)
	api.GET("/chats/:id/jobs/events", s.streamChatJobEvents)

	api.GET("/skills", s.listSkills)
	api.GET("/skills/:id", s.getSkill)
	api.POST("/skills", s.installSkills)
	api.PUT("/skills/:id", s.updateSkill)
	api.DELETE("/skills/:id", s.deleteSkill)
	api.POST("/skills/:id/refresh", s.refreshSkill)

	api.POST("/messages/:id/select", s.selectMessage)
	api.POST("/messages/:id/branch", s.branchMessage)
	api.PATCH("/messages/:id", s.patchMessage)
	api.DELETE("/messages/:id", s.deleteMessage)
	api.POST("/messages/:id/polish", s.polishMessage)
	api.GET("/messages/:id/runs", s.listMessageRuns)
	api.GET("/messages/:id/state", s.getMessageState)
	api.GET("/messages/:id/state/raw", s.getMessageRawState)
	api.PUT("/messages/:id/state/raw", s.putMessageRawState)
	api.GET("/messages/:id/compat-vars", s.getMessageCompatVars)
	api.PUT("/messages/:id/compat-vars", s.putMessageCompatVars)
	api.POST("/messages/:id/mvu-commit", s.commitMessageMVU)
	api.POST("/messages/:id/era-apply", s.applyMessageERA)
	s.registerCompatFileRoutes(api)
	s.registerCompatModelsRoutes(api)
	s.registerPTRoutes(api)
}

func (s *Server) health(c *gin.Context) {
	status := "ok"
	if s.db != nil {
		if sqlDB, err := s.db.DB(); err != nil || sqlDB.PingContext(c.Request.Context()) != nil {
			status = "degraded"
		}
	}
	c.JSON(http.StatusOK, gin.H{"status": status, "version": version.Version})
}

// spaHandler serves built assets and falls back to index.html so client-side
// routes survive a page reload. Unknown /api/* paths stay 404 (or 401 when auth is enabled).
func (s *Server) spaHandler() gin.HandlerFunc {
	var files http.Handler
	if s.spa != nil {
		files = http.FileServerFS(s.spa)
	}
	return func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api/") {
			if s.password != "" && !s.isAuthenticated(c) {
				writeErr(c, http.StatusUnauthorized, CodeUnauthorized, "请先输入访问密码登录")
				return
			}
			writeErr(c, http.StatusNotFound, CodeNotFound, "接口不存在")
			return
		}
		if s.spa == nil {
			c.String(http.StatusNotFound, "frontend not configured")
			return
		}
		name := strings.TrimPrefix(path.Clean(c.Request.URL.Path), "/")
		if name != "" {
			if st, err := fs.Stat(s.spa, name); err == nil && !st.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					c.Header("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(c.Writer, c.Request)
				return
			}
		}
		page, err := fs.ReadFile(s.spa, "index.html")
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
