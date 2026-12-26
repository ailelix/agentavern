package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/importer/st"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/store"
)

type loreEntryDTO struct {
	ID            uint64              `json:"id"`
	LorebookID    uint64              `json:"lorebook_id"`
	SourceUID     int                 `json:"source_uid"`
	Title         string              `json:"title"`
	Content       string              `json:"content"`
	Keys          []string            `json:"keys"`
	SecondaryKeys []string            `json:"secondary_keys"`
	Constant      bool                `json:"constant"`
	Enabled       bool                `json:"enabled"`
	Zone          string              `json:"zone"`
	Position      int                 `json:"position"`
	Order         int                 `json:"order"`
	HasEJS        bool                `json:"has_ejs"`
	MVURole       string              `json:"mvu_role"`
	STConfig      *model.LoreSTConfig `json:"st_config,omitempty"`
}

func toLoreEntryDTO(e model.LoreEntry) loreEntryDTO {
	keys := e.Keys
	if keys == nil {
		keys = []string{}
	}
	sec := e.SecondaryKeys
	if sec == nil {
		sec = []string{}
	}
	return loreEntryDTO{
		ID:            e.ID,
		LorebookID:    e.LorebookID,
		SourceUID:     e.SourceUID,
		Title:         e.Title,
		Content:       e.Content,
		Keys:          keys,
		SecondaryKeys: sec,
		Constant:      e.Constant,
		Enabled:       e.Enabled,
		Zone:          e.Zone,
		Position:      e.Position,
		Order:         e.Order,
		HasEJS:        e.HasEJS,
		MVURole:       e.MVURole,
		STConfig:      e.STConfig,
	}
}

func (s *Server) listLorebooks(c *gin.Context) {
	items, err := s.store.ListLorebooksWithStats(c.Request.Context())
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, items)
}

func (s *Server) createLorebook(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "世界书名称不能为空")
		return
	}
	lb := &model.Lorebook{Name: name}
	if err := s.store.CreateLorebook(c.Request.Context(), lb, nil); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, store.LorebookWithStats{
		ID:        lb.ID,
		CreatedAt: lb.CreatedAt,
		UpdatedAt: lb.UpdatedAt,
		Name:      lb.Name,
		Report:    lb.Report,
	})
}

func (s *Server) patchLorebook(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "世界书名称不能为空")
		return
	}
	ctx := c.Request.Context()
	lb, err := s.store.GetLorebook(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.UpdateLorebook(ctx, id, name); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	lb.Name = name
	c.JSON(http.StatusOK, gin.H{
		"id":         lb.ID,
		"name":       lb.Name,
		"updated_at": lb.UpdatedAt,
	})
}

func (s *Server) deleteLorebook(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetLorebook(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.DeleteLorebook(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) listLorebookEntries(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetLorebook(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	entries, err := s.store.ListLoreEntries(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out := make([]loreEntryDTO, len(entries))
	for i, e := range entries {
		out[i] = toLoreEntryDTO(e)
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) patchLoreEntry(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	rawBytes, err := c.GetRawData()
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "读取请求体失败")
		return
	}
	var rawKeys map[string]json.RawMessage
	if err := json.Unmarshal(rawBytes, &rawKeys); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	var req struct {
		SourceUID     *int                `json:"source_uid"`
		Title         *string             `json:"title"`
		Content       *string             `json:"content"`
		Keys          *[]string           `json:"keys"`
		SecondaryKeys *[]string           `json:"secondary_keys"`
		Enabled       *bool               `json:"enabled"`
		Constant      *bool               `json:"constant"`
		Zone          *string             `json:"zone"`
		Position      *int                `json:"position"`
		Order         *int                `json:"order"`
		MVURole       *string             `json:"mvu_role"`
		STConfig      *model.LoreSTConfig `json:"st_config"`
	}
	if err := json.Unmarshal(rawBytes, &req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}

	ctx := c.Request.Context()
	entry, err := s.store.GetLoreEntry(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	if req.Zone != nil {
		switch *req.Zone {
		case "prefix", "tail", "search":
			entry.Zone = *req.Zone
		default:
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "zone 只能为 prefix、tail 或 search")
			return
		}
	}
	if req.MVURole != nil {
		switch *req.MVURole {
		case "", "initvar", "rule", "output_format":
			entry.MVURole = *req.MVURole
		default:
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "mvu_role 无效")
			return
		}
	}
	if req.SourceUID != nil {
		entry.SourceUID = *req.SourceUID
	}
	if req.Title != nil {
		entry.Title = *req.Title
	}
	if req.Content != nil {
		entry.Content = *req.Content
		entry.HasEJS = importer.HasEJS(*req.Content)
	}
	if req.Keys != nil {
		entry.Keys = *req.Keys
	}
	if req.SecondaryKeys != nil {
		entry.SecondaryKeys = *req.SecondaryKeys
	}
	if req.Enabled != nil {
		entry.Enabled = *req.Enabled
	}
	if req.Constant != nil {
		entry.Constant = *req.Constant
	}
	if req.Position != nil {
		entry.Position = *req.Position
	}
	if req.Order != nil {
		entry.Order = *req.Order
	}
	if isExplicitJSONNull(rawKeys, "st_config") {
		entry.STConfig = nil
	} else if req.STConfig != nil {
		entry.STConfig = req.STConfig
	}

	if err := s.store.UpdateLoreEntry(ctx, entry); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, toLoreEntryDTO(*entry))
}

func (s *Server) createLoreEntry(c *gin.Context) {
	lbID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		SourceUID     int                 `json:"source_uid"`
		Title         string              `json:"title"`
		Content       string              `json:"content"`
		Keys          []string            `json:"keys"`
		SecondaryKeys []string            `json:"secondary_keys"`
		Enabled       *bool               `json:"enabled"`
		Constant      bool                `json:"constant"`
		Zone          string              `json:"zone"`
		Position      int                 `json:"position"`
		MVURole       string              `json:"mvu_role"`
		Order         int                 `json:"order"`
		STConfig      *model.LoreSTConfig `json:"st_config"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	zone := strings.TrimSpace(req.Zone)
	if zone == "" {
		zone = "search"
	}
	if zone != "prefix" && zone != "tail" && zone != "search" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "zone 只能为 prefix、tail 或 search")
		return
	}
	mvuRole := strings.TrimSpace(req.MVURole)
	if mvuRole != "" && mvuRole != "initvar" && mvuRole != "rule" && mvuRole != "output_format" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "mvu_role 无效")
		return
	}

	ctx := c.Request.Context()
	if _, err := s.store.GetLorebook(ctx, lbID); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	entry := &model.LoreEntry{
		LorebookID:    lbID,
		SourceUID:     req.SourceUID,
		Title:         req.Title,
		Content:       req.Content,
		Keys:          req.Keys,
		SecondaryKeys: req.SecondaryKeys,
		Constant:      req.Constant,
		Enabled:       enabled,
		Zone:          zone,
		Position:      req.Position,
		Order:         req.Order,
		HasEJS:        importer.HasEJS(req.Content),
		MVURole:       mvuRole,
		STConfig:      req.STConfig,
	}
	if err := s.store.CreateLoreEntry(ctx, entry); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, toLoreEntryDTO(*entry))
}

func (s *Server) deleteLoreEntry(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetLoreEntry(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.DeleteLoreEntry(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

type chatLorebookDTO struct {
	ID               uint64    `json:"id"`
	Name             string    `json:"name"`
	Position         int       `json:"position"`
	SourceLorebookID *uint64   `json:"source_lorebook_id,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (s *Server) getChatLorebooks(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetChat(ctx, chatID); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	books, err := s.store.ChatLorebooks(ctx, chatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out := make([]chatLorebookDTO, len(books))
	for i, lb := range books {
		out[i] = chatLorebookDTO{
			ID:               lb.ID,
			Name:             lb.Name,
			Position:         i,
			SourceLorebookID: lb.SourceLorebookID,
			CreatedAt:        lb.CreatedAt,
			UpdatedAt:        lb.UpdatedAt,
		}
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) putChatLorebooks(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Ids []uint64 `json:"ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	ctx := c.Request.Context()
	if err := s.store.SetChatLorebooks(ctx, chatID, req.Ids); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	books, err := s.store.ChatLorebooks(ctx, chatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out := make([]chatLorebookDTO, len(books))
	for i, lb := range books {
		out[i] = chatLorebookDTO{
			ID:               lb.ID,
			Name:             lb.Name,
			Position:         i,
			SourceLorebookID: lb.SourceLorebookID,
			CreatedAt:        lb.CreatedAt,
			UpdatedAt:        lb.UpdatedAt,
		}
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) copyChatLorebook(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	lbID, ok := parseUintParam(c, "lorebookId")
	if !ok {
		return
	}
	cp, err := s.store.CopyAndReplaceChatLorebook(c.Request.Context(), chatID, lbID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{
		"id":                 cp.ID,
		"name":               cp.Name,
		"source_lorebook_id": cp.SourceLorebookID,
		"created_at":         cp.CreatedAt,
		"updated_at":         cp.UpdatedAt,
	})
}

type presetListItem struct {
	ID           uint64             `json:"id"`
	Name         string             `json:"name"`
	Kind         string             `json:"kind"`
	Builtin      bool               `json:"builtin"`
	ProfileCount int64              `json:"profile_count"`
	CreatedAt    time.Time          `json:"created_at"`
	UpdatedAt    time.Time          `json:"updated_at"`
	Report       model.ImportReport `json:"report"`
}

type presetEntryDTO struct {
	ID           uint64 `json:"id"`
	PresetID     uint64 `json:"preset_id"`
	Identifier   string `json:"identifier"`
	Name         string `json:"name"`
	Content      string `json:"content"`
	Enabled      bool   `json:"enabled"`
	Marker       bool   `json:"marker"`
	Order        int    `json:"order"`
	Zone         string `json:"zone"`
	OriginalRole string `json:"original_role"`
	HasEJS       bool   `json:"has_ejs"`
}

func toPresetEntryDTO(e model.PresetEntry) presetEntryDTO {
	return presetEntryDTO{
		ID:           e.ID,
		PresetID:     e.PresetID,
		Identifier:   e.Identifier,
		Name:         e.Name,
		Content:      e.Content,
		Enabled:      e.Enabled,
		Marker:       e.Marker,
		Order:        e.Order,
		Zone:         e.Zone,
		OriginalRole: e.OriginalRole,
		HasEJS:       e.HasEJS,
	}
}

func (s *Server) listPresets(c *gin.Context) {
	ctx := c.Request.Context()
	presets, err := s.store.ListPresets(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	counts, err := s.store.CountProfilesByPreset(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out := make([]presetListItem, len(presets))
	for i, p := range presets {
		kind := p.Kind
		if kind == "" {
			kind = "writing"
		}
		out[i] = presetListItem{
			ID:           p.ID,
			Name:         p.Name,
			Kind:         kind,
			Builtin:      p.Builtin,
			ProfileCount: counts[p.ID],
			CreatedAt:    p.CreatedAt,
			UpdatedAt:    p.UpdatedAt,
			Report:       p.Report,
		}
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) listPresetEntries(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetPreset(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	entries, err := s.store.ListPresetEntries(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out := make([]presetEntryDTO, len(entries))
	for i, e := range entries {
		out[i] = toPresetEntryDTO(e)
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) patchPresetEntry(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Name    *string `json:"name"`
		Enabled *bool   `json:"enabled"`
		Content *string `json:"content"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	ctx := c.Request.Context()
	entry, err := s.store.GetPresetEntry(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if req.Name != nil {
		if entry.Marker {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "标记条目不支持修改名称")
			return
		}
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "预设条目名称不能为空")
			return
		}
		entry.Name = trimmed
	}
	if req.Enabled != nil {
		entry.Enabled = *req.Enabled
	}
	if req.Content != nil {
		if entry.Marker {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "标记条目不支持修改正文内容")
			return
		}
		entry.Content = *req.Content
		entry.HasEJS = importer.HasEJS(*req.Content)
	}
	if err := s.store.UpdatePresetEntryAndSync(ctx, entry, syncEntriesToRawJSON); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, toPresetEntryDTO(*entry))
}

func (s *Server) createPresetEntry(c *gin.Context) {
	presetID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Identifier   string `json:"identifier"`
		Name         string `json:"name"`
		Content      string `json:"content"`
		Enabled      *bool  `json:"enabled"`
		Zone         string `json:"zone"`
		OriginalRole string `json:"original_role"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "预设条目名称不能为空")
		return
	}
	zone := strings.TrimSpace(req.Zone)
	if zone == "" {
		zone = "before"
	}
	if zone != "before" && zone != "after" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "zone 只能为 before 或 after")
		return
	}

	ctx := c.Request.Context()
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	role := strings.TrimSpace(req.OriginalRole)
	if role == "" {
		role = "system"
	}
	entry := &model.PresetEntry{
		PresetID:     presetID,
		Identifier:   strings.TrimSpace(req.Identifier),
		Name:         name,
		Content:      req.Content,
		Enabled:      enabled,
		Marker:       false,
		Zone:         zone,
		OriginalRole: role,
		HasEJS:       importer.HasEJS(req.Content),
	}
	if err := s.store.CreatePresetEntryAndSync(ctx, entry, syncEntriesToRawJSON); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, toPresetEntryDTO(*entry))
}

func (s *Server) deletePresetEntry(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	entry, err := s.store.GetPresetEntry(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if entry.Marker {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "标记条目不能删除")
		return
	}
	if err := s.store.DeletePresetEntryAndSync(ctx, id, entry.PresetID, syncEntriesToRawJSON); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) putPresetOrder(c *gin.Context) {
	presetID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Entries []store.PresetOrderItem `json:"entries"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	for _, item := range req.Entries {
		if item.ID == 0 {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "条目 ID 无效")
			return
		}
		if item.Zone != "before" && item.Zone != "after" {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "zone 只能为 before 或 after")
			return
		}
	}
	ctx := c.Request.Context()
	if err := s.store.ReorderPresetEntriesAndSync(ctx, presetID, req.Entries, syncEntriesToRawJSON); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	entries, err := s.store.ListPresetEntries(ctx, presetID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out := make([]presetEntryDTO, len(entries))
	for i, e := range entries {
		out[i] = toPresetEntryDTO(e)
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) deletePreset(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetPreset(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.DeletePreset(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) resetPreset(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	if err := s.store.ResetBackgroundPreset(c.Request.Context(), id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) copyPreset(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	cp, err := s.store.CopyPreset(c.Request.Context(), id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	kind := cp.Kind
	if kind == "" {
		kind = "writing"
	}
	c.JSON(http.StatusCreated, presetListItem{
		ID:           cp.ID,
		Name:         cp.Name,
		Kind:         kind,
		Builtin:      cp.Builtin,
		ProfileCount: 0,
		CreatedAt:    cp.CreatedAt,
		UpdatedAt:    cp.UpdatedAt,
		Report:       cp.Report,
	})
}

type presetEntryInput struct {
	Identifier        string   `json:"identifier"`
	Name              string   `json:"name"`
	Content           string   `json:"content"`
	Enabled           *bool    `json:"enabled"`
	Marker            bool     `json:"marker"`
	Order             *int     `json:"order"`
	Zone              string   `json:"zone"`
	OriginalRole      string   `json:"original_role"`
	InjectionDepth    *int     `json:"injection_depth"`
	InjectionOrder    *int     `json:"injection_order"`
	InjectionTriggers []string `json:"injection_triggers"`
	ForbidOverrides   bool     `json:"forbid_overrides"`
}

func (s *Server) createPreset(c *gin.Context) {
	var req struct {
		Name    string             `json:"name"`
		RawJSON json.RawMessage    `json:"raw_json"`
		Entries []presetEntryInput `json:"entries"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "预设名称不能为空")
		return
	}
	var rawJSON model.LongText
	if trimmed := bytes.TrimSpace(req.RawJSON); len(trimmed) > 0 && string(trimmed) != "null" {
		if !json.Valid(trimmed) {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "raw_json 不是合法 JSON")
			return
		}
		rawJSON = model.LongText(trimmed)
	}

	ctx := c.Request.Context()
	var entries []model.PresetEntry
	if len(req.Entries) > 0 {
		entries = make([]model.PresetEntry, len(req.Entries))
		for i, in := range req.Entries {
			zone := strings.TrimSpace(in.Zone)
			if zone == "" {
				zone = "before"
			}
			if zone != "before" && zone != "after" {
				writeErr(c, http.StatusBadRequest, CodeBadRequest, "zone 只能为 before 或 after")
				return
			}
			enabled := true
			if in.Enabled != nil {
				enabled = *in.Enabled
			}
			order := i
			if in.Order != nil {
				order = *in.Order
			}
			role := strings.TrimSpace(in.OriginalRole)
			if role == "" {
				role = "system"
			}
			entries[i] = model.PresetEntry{
				Identifier:        strings.TrimSpace(in.Identifier),
				Name:              strings.TrimSpace(in.Name),
				Content:           in.Content,
				Enabled:           enabled,
				Marker:            in.Marker,
				Order:             order,
				Zone:              zone,
				OriginalRole:      role,
				HasEJS:            importer.HasEJS(in.Content),
				InjectionDepth:    in.InjectionDepth,
				InjectionOrder:    in.InjectionOrder,
				InjectionTriggers: in.InjectionTriggers,
				ForbidOverrides:   in.ForbidOverrides,
			}
		}
	} else if len(rawJSON) > 0 {
		if parsed, ok := parsePresetEntriesFromRaw([]byte(rawJSON)); ok {
			entries = parsed
		}
	}

	p := &model.Preset{
		Name:    name,
		Kind:    "writing",
		Builtin: false,
		RawJSON: rawJSON,
	}
	if err := s.store.CreateWritingPreset(ctx, p, entries, nil); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(c, http.StatusConflict, CodeConflict, "同名写作预设已存在")
			return
		}
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, presetListItem{
		ID:           p.ID,
		Name:         p.Name,
		Kind:         p.Kind,
		Builtin:      p.Builtin,
		ProfileCount: 0,
		CreatedAt:    p.CreatedAt,
		UpdatedAt:    p.UpdatedAt,
		Report:       p.Report,
	})
}

func (s *Server) patchPreset(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	rawBytes, err := c.GetRawData()
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "读取请求体失败")
		return
	}
	var rawKeys map[string]json.RawMessage
	if err := json.Unmarshal(rawBytes, &rawKeys); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	var req struct {
		Name    *string         `json:"name"`
		RawJSON json.RawMessage `json:"raw_json"`
	}
	if err := json.Unmarshal(rawBytes, &req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	_, hasRawJSON := rawKeys["raw_json"]
	if req.Name == nil && !hasRawJSON {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "至少需要提供 name 或 raw_json 字段之一")
		return
	}

	ctx := c.Request.Context()
	p, err := s.store.GetPreset(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if p.Builtin {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "内置预设不能修改")
		return
	}

	var rawJSON model.LongText
	if hasRawJSON {
		if trimmed := bytes.TrimSpace(req.RawJSON); len(trimmed) > 0 && string(trimmed) != "null" {
			if !json.Valid(trimmed) {
				writeErr(c, http.StatusBadRequest, CodeBadRequest, "raw_json 不是合法 JSON")
				return
			}
			rawJSON = model.LongText(trimmed)
		}
	}

	if req.Name != nil {
		trimmedName := strings.TrimSpace(*req.Name)
		if trimmedName == "" {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "预设名称不能为空")
			return
		}
		if trimmedName != p.Name && p.Kind != "background" {
			if existing, fErr := s.store.FindWritingPresetByName(ctx, trimmedName); fErr == nil && existing != nil && existing.ID != p.ID {
				writeErr(c, http.StatusConflict, CodeConflict, "同名写作预设已存在")
				return
			} else if fErr != nil && !errors.Is(fErr, gorm.ErrRecordNotFound) {
				s.mapAndWriteErr(c, fErr)
				return
			}
		}
		if err := s.store.RenamePreset(ctx, id, trimmedName); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
	}

	if hasRawJSON {
		if len(rawJSON) > 0 {
			if parsedEntries, ok := parsePresetEntriesFromRaw([]byte(rawJSON)); ok {
				if err := s.store.UpdatePresetRawAndEntries(ctx, id, rawJSON, parsedEntries); err != nil {
					s.mapAndWriteErr(c, err)
					return
				}
			} else if err := s.store.UpdatePresetRaw(ctx, id, rawJSON); err != nil {
				s.mapAndWriteErr(c, err)
				return
			}
		} else if err := s.store.UpdatePresetRaw(ctx, id, rawJSON); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
	}

	updated, err := s.store.GetPreset(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	counts, err := s.store.CountProfilesByPreset(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	kind := updated.Kind
	if kind == "" {
		kind = "writing"
	}
	c.JSON(http.StatusOK, presetListItem{
		ID:           updated.ID,
		Name:         updated.Name,
		Kind:         kind,
		Builtin:      updated.Builtin,
		ProfileCount: counts[updated.ID],
		CreatedAt:    updated.CreatedAt,
		UpdatedAt:    updated.UpdatedAt,
		Report:       updated.Report,
	})
}

func parsePresetEntriesFromRaw(raw []byte) ([]model.PresetEntry, bool) {
	parsed, err := st.ParsePreset(raw)
	if err != nil {
		return nil, false
	}
	out := make([]model.PresetEntry, len(parsed.Entries))
	for i, e := range parsed.Entries {
		out[i] = model.PresetEntry{
			Identifier:        e.Identifier,
			Name:              e.Name,
			Content:           e.Content,
			Enabled:           e.Enabled,
			Marker:            e.Marker,
			Order:             e.Order,
			Zone:              e.Zone,
			OriginalRole:      e.OriginalRole,
			HasEJS:            importer.HasEJS(e.Content),
			InjectionDepth:    e.InjectionDepth,
			InjectionOrder:    e.InjectionOrder,
			InjectionTriggers: e.InjectionTriggers,
			ForbidOverrides:   e.ForbidOverrides,
		}
	}
	return out, true
}

func syncEntriesToRawJSON(rawJSON model.LongText, entries []model.PresetEntry) (model.LongText, error) {
	root := make(map[string]any)
	if trimmed := bytes.TrimSpace([]byte(rawJSON)); len(trimmed) > 0 && string(trimmed) != "null" {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		var decoded any
		if err := dec.Decode(&decoded); err == nil {
			if obj, ok := decoded.(map[string]any); ok {
				root = obj
			}
		}
	}

	existingPrompts := make(map[string]map[string]any)
	if rawPrompts, ok := root["prompts"].([]any); ok {
		for _, item := range rawPrompts {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			ident, _ := m["identifier"].(string)
			if ident != "" {
				existingPrompts[ident] = m
			}
		}
	}

	var beforeEntries []model.PresetEntry
	var chatHistoryEntry *model.PresetEntry
	var afterEntries []model.PresetEntry
	for i := range entries {
		e := entries[i]
		if e.Identifier == "chatHistory" {
			if chatHistoryEntry == nil {
				cp := e
				chatHistoryEntry = &cp
			}
			continue
		}
		if e.Zone == "after" {
			afterEntries = append(afterEntries, e)
		} else {
			beforeEntries = append(beforeEntries, e)
		}
	}

	ordered := make([]model.PresetEntry, 0, len(entries)+1)
	ordered = append(ordered, beforeEntries...)
	if chatHistoryEntry != nil {
		ordered = append(ordered, *chatHistoryEntry)
	} else if len(afterEntries) > 0 {
		ordered = append(ordered, model.PresetEntry{
			Identifier:   "chatHistory",
			Name:         "Chat History",
			Enabled:      true,
			Marker:       true,
			Zone:         "before",
			OriginalRole: "system",
		})
	}
	ordered = append(ordered, afterEntries...)

	prompts := make([]map[string]any, 0, len(ordered))
	orderItems := make([]map[string]any, 0, len(ordered))
	for _, e := range ordered {
		ident := e.Identifier
		if ident == "" {
			ident = fmt.Sprintf("entry-%d", e.ID)
		}
		var pObj map[string]any
		if orig, ok := existingPrompts[ident]; ok {
			pObj = maps.Clone(orig)
		} else {
			pObj = make(map[string]any)
		}
		pObj["identifier"] = ident
		pObj["name"] = e.Name
		role := e.OriginalRole
		if role == "" {
			role = "system"
		}
		pObj["role"] = role
		pObj["marker"] = e.Marker
		if e.Marker {
			pObj["content"] = ""
		} else {
			pObj["content"] = e.Content
		}
		pObj["enabled"] = e.Enabled

		if e.Zone != "after" && isInjectionPosOne(pObj["injection_position"]) {
			pObj["injection_position"] = 0
		}
		if e.InjectionDepth != nil {
			pObj["injection_depth"] = *e.InjectionDepth
		} else {
			delete(pObj, "injection_depth")
		}
		if e.InjectionOrder != nil {
			pObj["injection_order"] = *e.InjectionOrder
		} else {
			delete(pObj, "injection_order")
		}
		if len(e.InjectionTriggers) > 0 {
			pObj["injection_trigger"] = e.InjectionTriggers
		} else {
			delete(pObj, "injection_trigger")
		}
		if e.ForbidOverrides {
			pObj["forbid_overrides"] = true
		} else if _, has := pObj["forbid_overrides"]; has {
			pObj["forbid_overrides"] = false
		}

		prompts = append(prompts, pObj)
		orderItems = append(orderItems, map[string]any{
			"identifier": ident,
			"enabled":    e.Enabled,
		})
	}

	root["prompts"] = prompts

	var promptOrders []any
	if existingOrders, ok := root["prompt_order"].([]any); ok {
		promptOrders = existingOrders
	}
	found100001 := false
	for _, item := range promptOrders {
		po, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if isSTCharacterID100001(po["character_id"]) {
			po["order"] = orderItems
			found100001 = true
			break
		}
	}
	if !found100001 {
		promptOrders = append(promptOrders, map[string]any{
			"character_id": 100001,
			"order":        orderItems,
		})
	}
	root["prompt_order"] = promptOrders

	b, err := json.Marshal(root)
	if err != nil {
		return "", err
	}
	return model.LongText(b), nil
}

func isSTCharacterID100001(v any) bool {
	return jsonInt64Equal(v, 100001)
}

func isInjectionPosOne(v any) bool {
	return jsonInt64Equal(v, 1)
}

func jsonInt64Equal(v any, target int64) bool {
	switch x := v.(type) {
	case json.Number:
		n, err := x.Int64()
		return err == nil && n == target
	case float64:
		return int64(x) == target
	case int64:
		return x == target
	case int:
		return int64(x) == target
	default:
		return false
	}
}

type regexScriptDTO struct {
	ID              uint64   `json:"id"`
	Scope           string   `json:"scope"`
	OwnerID         uint64   `json:"owner_id"`
	Name            string   `json:"name"`
	FindRegex       string   `json:"find_regex"`
	ReplaceString   string   `json:"replace_string"`
	TrimStrings     []string `json:"trim_strings"`
	Placement       []int    `json:"placement"`
	DisplayOnly     bool     `json:"display_only"`
	PromptOnly      bool     `json:"prompt_only"`
	MinDepth        *int     `json:"min_depth"`
	MaxDepth        *int     `json:"max_depth"`
	Disabled        bool     `json:"disabled"`
	RunOnEdit       bool     `json:"run_on_edit"`
	SubstituteRegex int      `json:"substitute_regex"`
	Order           int      `json:"order"`
}

func toRegexDTO(r model.RegexScript) regexScriptDTO {
	trims := r.TrimStrings
	if trims == nil {
		trims = []string{}
	}
	placements := r.Placement
	if placements == nil {
		placements = []int{}
	}
	return regexScriptDTO{
		ID:              r.ID,
		Scope:           r.Scope,
		OwnerID:         r.OwnerID,
		Name:            r.Name,
		FindRegex:       r.FindRegex,
		ReplaceString:   r.ReplaceString,
		TrimStrings:     trims,
		Placement:       placements,
		DisplayOnly:     r.DisplayOnly,
		PromptOnly:      r.PromptOnly,
		MinDepth:        r.MinDepth,
		MaxDepth:        r.MaxDepth,
		Disabled:        r.Disabled,
		RunOnEdit:       r.RunOnEdit,
		SubstituteRegex: r.SubstituteRegex,
		Order:           r.Order,
	}
}

func (s *Server) listRegex(c *gin.Context) {
	scope := strings.TrimSpace(c.Query("scope"))
	if scope != "" && scope != "global" && scope != "preset" && scope != "character" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "scope 只能为 global、preset 或 character")
		return
	}
	var ownerID *uint64
	if rawOwner := strings.TrimSpace(c.Query("owner")); rawOwner != "" {
		parsed, err := strconv.ParseUint(rawOwner, 10, 64)
		if err != nil {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "无效的 owner 参数")
			return
		}
		ownerID = &parsed
	}
	scripts, err := s.store.FilterRegexScripts(c.Request.Context(), scope, ownerID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out := make([]regexScriptDTO, len(scripts))
	for i, sc := range scripts {
		out[i] = toRegexDTO(sc)
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) patchRegex(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	rawBytes, err := c.GetRawData()
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "读取请求体失败")
		return
	}
	var rawKeys map[string]json.RawMessage
	if err := json.Unmarshal(rawBytes, &rawKeys); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	if _, hasScope := rawKeys["scope"]; hasScope {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "不允许修改正则作用域 scope")
		return
	}
	if _, hasOwner := rawKeys["owner_id"]; hasOwner {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "不允许修改正则归属 owner_id")
		return
	}

	var req struct {
		Name            *string   `json:"name"`
		FindRegex       *string   `json:"find_regex"`
		ReplaceString   *string   `json:"replace_string"`
		TrimStrings     *[]string `json:"trim_strings"`
		Placement       *[]int    `json:"placement"`
		DisplayOnly     *bool     `json:"display_only"`
		PromptOnly      *bool     `json:"prompt_only"`
		MinDepth        *int      `json:"min_depth"`
		MaxDepth        *int      `json:"max_depth"`
		Disabled        *bool     `json:"disabled"`
		RunOnEdit       *bool     `json:"run_on_edit"`
		SubstituteRegex *int      `json:"substitute_regex"`
	}
	if err := json.Unmarshal(rawBytes, &req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}

	ctx := c.Request.Context()
	sc, err := s.store.GetRegexScript(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "正则名称不能为空")
			return
		}
		sc.Name = trimmed
	}
	if req.FindRegex != nil {
		if *req.FindRegex == "" {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "正则匹配表达式不能为空")
			return
		}
		sc.FindRegex = *req.FindRegex
	}
	if req.ReplaceString != nil {
		sc.ReplaceString = *req.ReplaceString
	}
	if req.TrimStrings != nil {
		sc.TrimStrings = *req.TrimStrings
	}
	if req.Placement != nil {
		sc.Placement = *req.Placement
	}
	if req.DisplayOnly != nil {
		sc.DisplayOnly = *req.DisplayOnly
	}
	if req.PromptOnly != nil {
		sc.PromptOnly = *req.PromptOnly
	}
	if isExplicitJSONNull(rawKeys, "min_depth") {
		sc.MinDepth = nil
	} else if req.MinDepth != nil {
		sc.MinDepth = req.MinDepth
	}
	if isExplicitJSONNull(rawKeys, "max_depth") {
		sc.MaxDepth = nil
	} else if req.MaxDepth != nil {
		sc.MaxDepth = req.MaxDepth
	}
	if req.Disabled != nil {
		sc.Disabled = *req.Disabled
	}
	if req.RunOnEdit != nil {
		sc.RunOnEdit = *req.RunOnEdit
	}
	if req.SubstituteRegex != nil {
		sc.SubstituteRegex = *req.SubstituteRegex
	}

	if req.FindRegex != nil || req.SubstituteRegex != nil {
		if _, ok := prompt.CompileRegex(*sc); !ok {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "正则匹配表达式语法无效")
			return
		}
	}

	if err := s.store.UpdateRegexScript(ctx, sc); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, toRegexDTO(*sc))
}

func (s *Server) createRegex(c *gin.Context) {
	var req struct {
		Scope           string   `json:"scope"`
		OwnerID         uint64   `json:"owner_id"`
		Name            string   `json:"name"`
		FindRegex       string   `json:"find_regex"`
		ReplaceString   string   `json:"replace_string"`
		TrimStrings     []string `json:"trim_strings"`
		Placement       []int    `json:"placement"`
		DisplayOnly     bool     `json:"display_only"`
		PromptOnly      bool     `json:"prompt_only"`
		MinDepth        *int     `json:"min_depth"`
		MaxDepth        *int     `json:"max_depth"`
		Disabled        bool     `json:"disabled"`
		RunOnEdit       bool     `json:"run_on_edit"`
		SubstituteRegex int      `json:"substitute_regex"`
		Order           int      `json:"order"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	scope := strings.TrimSpace(req.Scope)
	if scope != "global" && scope != "preset" && scope != "character" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "scope 只能为 global、preset 或 character")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || req.FindRegex == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "正则名称和匹配表达式不能为空")
		return
	}
	ctx := c.Request.Context()
	ownerID := req.OwnerID
	switch scope {
	case "global":
		ownerID = 0
	case "preset":
		if ownerID == 0 {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "preset 作用域必须提供 owner_id")
			return
		}
		if _, err := s.store.GetPreset(ctx, ownerID); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
	case "character":
		if ownerID == 0 {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "character 作用域必须提供 owner_id")
			return
		}
		if _, err := s.store.GetCharacter(ctx, ownerID); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
	}

	sc := &model.RegexScript{
		Scope:           scope,
		OwnerID:         ownerID,
		Name:            name,
		FindRegex:       req.FindRegex,
		ReplaceString:   req.ReplaceString,
		TrimStrings:     req.TrimStrings,
		Placement:       req.Placement,
		DisplayOnly:     req.DisplayOnly,
		PromptOnly:      req.PromptOnly,
		MinDepth:        req.MinDepth,
		MaxDepth:        req.MaxDepth,
		Disabled:        req.Disabled,
		RunOnEdit:       req.RunOnEdit,
		SubstituteRegex: req.SubstituteRegex,
		Order:           req.Order,
	}
	if err := s.store.CreateRegexScript(ctx, sc); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, toRegexDTO(*sc))
}

func (s *Server) deleteRegex(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetRegexScript(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.DeleteRegexScript(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) putRegex(c *gin.Context) {
	scope := strings.TrimSpace(c.Query("scope"))
	if scope != "global" && scope != "preset" && scope != "character" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "scope 只能为 global、preset 或 character")
		return
	}
	rawOwner := strings.TrimSpace(c.Query("owner_id"))
	if rawOwner == "" {
		rawOwner = strings.TrimSpace(c.Query("owner"))
	}
	ctx := c.Request.Context()
	var ownerID uint64
	switch scope {
	case "global":
		ownerID = 0
	case "preset":
		parsed, err := strconv.ParseUint(rawOwner, 10, 64)
		if err != nil || parsed == 0 {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "preset 作用域必须提供有效的 owner_id")
			return
		}
		if _, err := s.store.GetPreset(ctx, parsed); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
		ownerID = parsed
	case "character":
		parsed, err := strconv.ParseUint(rawOwner, 10, 64)
		if err != nil || parsed == 0 {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "character 作用域必须提供有效的 owner_id")
			return
		}
		if _, err := s.store.GetCharacter(ctx, parsed); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
		ownerID = parsed
	}

	var req []struct {
		Name            string   `json:"name"`
		FindRegex       string   `json:"find_regex"`
		ReplaceString   string   `json:"replace_string"`
		TrimStrings     []string `json:"trim_strings"`
		Placement       []int    `json:"placement"`
		DisplayOnly     bool     `json:"display_only"`
		PromptOnly      bool     `json:"prompt_only"`
		MinDepth        *int     `json:"min_depth"`
		MaxDepth        *int     `json:"max_depth"`
		Disabled        bool     `json:"disabled"`
		RunOnEdit       bool     `json:"run_on_edit"`
		SubstituteRegex int      `json:"substitute_regex"`
		Order           *int     `json:"order"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求体必须是正则脚本数组")
		return
	}

	scripts := make([]model.RegexScript, len(req))
	for i, in := range req {
		name := strings.TrimSpace(in.Name)
		if name == "" || in.FindRegex == "" {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "正则名称和匹配表达式不能为空")
			return
		}
		order := i
		if in.Order != nil {
			order = *in.Order
		}
		scripts[i] = model.RegexScript{
			Scope:           scope,
			OwnerID:         ownerID,
			Name:            name,
			FindRegex:       in.FindRegex,
			ReplaceString:   in.ReplaceString,
			TrimStrings:     in.TrimStrings,
			Placement:       in.Placement,
			DisplayOnly:     in.DisplayOnly,
			PromptOnly:      in.PromptOnly,
			MinDepth:        in.MinDepth,
			MaxDepth:        in.MaxDepth,
			Disabled:        in.Disabled,
			RunOnEdit:       in.RunOnEdit,
			SubstituteRegex: in.SubstituteRegex,
			Order:           order,
		}
	}

	if err := s.store.ReplaceRegexScripts(ctx, scope, ownerID, scripts); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	saved, err := s.store.ListRegexScripts(ctx, scope, ownerID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out := make([]regexScriptDTO, len(saved))
	for i, sc := range saved {
		out[i] = toRegexDTO(sc)
	}
	c.JSON(http.StatusOK, out)
}

type personaDTO struct {
	ID          uint64    `json:"id"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Avatar      string    `json:"avatar"`
	AvatarPath  string    `json:"avatar_path"`
	IsDefault   bool      `json:"is_default"`
}

func toPersonaDTO(p model.Persona) personaDTO {
	return personaDTO{
		ID:          p.ID,
		CreatedAt:   p.CreatedAt,
		UpdatedAt:   p.UpdatedAt,
		Name:        p.Name,
		Description: p.Description,
		Avatar:      assetURL(p.AvatarPath),
		AvatarPath:  p.AvatarPath,
		IsDefault:   p.IsDefault,
	}
}

func (s *Server) putPersonaAvatar(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetPersona(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if s.assets == nil {
		writeErr(c, http.StatusInternalServerError, CodeInternal, "资源存储未初始化")
		return
	}
	data, ext, ok := s.readAvatarUpload(c)
	if !ok {
		return
	}
	relPath, err := s.assets.Save("avatars", data, ext)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.UpdatePersonaAvatar(ctx, id, relPath); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"avatar":      assetURL(relPath),
		"avatar_path": relPath,
	})
}

func (s *Server) listPersonas(c *gin.Context) {
	ps, err := s.store.ListPersonas(c.Request.Context())
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out := make([]personaDTO, len(ps))
	for i, p := range ps {
		out[i] = toPersonaDTO(p)
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) createPersona(c *gin.Context) {
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		AvatarPath  string `json:"avatar_path"`
		IsDefault   bool   `json:"is_default"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "人设名称不能为空")
		return
	}
	p := &model.Persona{
		Name:        name,
		Description: req.Description,
		AvatarPath:  req.AvatarPath,
		IsDefault:   req.IsDefault,
	}
	if err := s.store.CreatePersona(c.Request.Context(), p); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, toPersonaDTO(*p))
}

func (s *Server) patchPersona(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
		AvatarPath  *string `json:"avatar_path"`
		IsDefault   *bool   `json:"is_default"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	ctx := c.Request.Context()
	p, err := s.store.GetPersona(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "人设名称不能为空")
			return
		}
		p.Name = trimmed
	}
	if req.Description != nil {
		p.Description = *req.Description
	}
	if req.AvatarPath != nil {
		p.AvatarPath = *req.AvatarPath
	}
	if req.IsDefault != nil {
		p.IsDefault = *req.IsDefault
	}
	if err := s.store.UpdatePersona(ctx, p); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, toPersonaDTO(*p))
}

func (s *Server) deletePersona(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetPersona(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.DeletePersona(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
