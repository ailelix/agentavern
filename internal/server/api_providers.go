package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func isValidProviderType(p string) bool {
	switch p {
	case "openai_chat", "openai_responses", "anthropic", "gemini":
		return true
	default:
		return false
	}
}

func (s *Server) listProviders(c *gin.Context) {
	views, err := s.store.ListProviders(c.Request.Context())
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, views)
}

func (s *Server) createProvider(c *gin.Context) {
	var req struct {
		Name    string `json:"name"`
		Type    string `json:"type"`
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key"`
		Source  string `json:"source"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "供应商名称不能为空")
		return
	}
	if !isValidProviderType(req.Type) {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "不支持的接口类型，请选择 openai_chat、openai_responses、anthropic 或 gemini")
		return
	}

	prov := &model.Provider{
		Name:    name,
		Type:    req.Type,
		BaseURL: strings.TrimSpace(req.BaseURL),
		APIKey:  req.APIKey,
		Source:  strings.TrimSpace(req.Source),
	}
	ctx := c.Request.Context()
	if err := s.store.CreateProvider(ctx, prov); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	view, err := s.store.GetProvider(ctx, prov.ID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, view)
}

func (s *Server) patchProvider(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Name    *string `json:"name"`
		Type    *string `json:"type"`
		BaseURL *string `json:"base_url"`
		APIKey  *string `json:"api_key"`
		Source  *string `json:"source"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "供应商名称不能为空")
		return
	}
	if req.Type != nil && !isValidProviderType(*req.Type) {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "不支持的接口类型")
		return
	}

	patch := store.ProviderPatch{
		Type: req.Type,
	}
	if req.Name != nil {
		v := strings.TrimSpace(*req.Name)
		patch.Name = &v
	}
	if req.BaseURL != nil {
		v := strings.TrimSpace(*req.BaseURL)
		patch.BaseURL = &v
	}
	if req.Source != nil {
		v := strings.TrimSpace(*req.Source)
		patch.Source = &v
	}
	// Empty APIKey means "keep existing key" unless BaseURL changed (store enforces ErrKeyRequiredForURLChange).
	if req.APIKey != nil && *req.APIKey != "" {
		patch.APIKey = req.APIKey
	}

	ctx := c.Request.Context()
	if err := s.store.UpdateProvider(ctx, id, patch); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	view, err := s.store.GetProvider(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (s *Server) deleteProvider(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetProvider(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.DeleteProvider(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

type providerModelDTO struct {
	ID        string                `json:"id"`
	Catalog   *model.CatalogModel   `json:"catalog"`
	Overrides providerModelOverride `json:"overrides"`
}

type providerModelOverride struct {
	Context        *int     `json:"context"`
	Output         *int     `json:"output"`
	CostInput      *float64 `json:"cost_input"`
	CostOutput     *float64 `json:"cost_output"`
	CostCacheRead  *float64 `json:"cost_cache_read"`
	CostCacheWrite *float64 `json:"cost_cache_write"`
}

// effectiveModel returns the catalog entry for modelID merged with the user's overrides
// for it on prov; nil only when neither exists.
func (s *Server) effectiveModel(ctx context.Context, provID uint64, source, modelID string) *model.CatalogModel {
	var cm *model.CatalogModel
	if s.catalog != nil {
		if found, ok := s.catalog.Lookup(modelID, source); ok {
			cm = found
		}
	}
	pm, _ := s.store.GetProviderModel(ctx, provID, modelID)
	if cm == nil && pm == nil {
		return nil
	}
	return pm.Effective(cm, modelID)
}

func (s *Server) providerModelDTO(pm *model.ProviderModel, source string) providerModelDTO {
	var cm *model.CatalogModel
	if s.catalog != nil {
		if found, ok := s.catalog.Lookup(pm.ModelID, source); ok {
			cm = found
		}
	}
	return providerModelDTO{
		ID:      pm.ModelID,
		Catalog: pm.Effective(cm, pm.ModelID),
		Overrides: providerModelOverride{
			Context:        pm.Context,
			Output:         pm.Output,
			CostInput:      pm.CostInput,
			CostOutput:     pm.CostOutput,
			CostCacheRead:  pm.CostCacheRead,
			CostCacheWrite: pm.CostCacheWrite,
		},
	}
}

func (s *Server) writeProviderModels(c *gin.Context, prov *model.Provider) {
	rows, err := s.store.ListProviderModels(c.Request.Context(), prov.ID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out := make([]providerModelDTO, len(rows))
	for i := range rows {
		out[i] = s.providerModelDTO(&rows[i], prov.Source)
	}
	c.JSON(http.StatusOK, out)
}

// listProviderModels returns the locally cached model list (no upstream request).
func (s *Server) listProviderModels(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	prov, err := s.store.ProviderWithKey(c.Request.Context(), id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	s.writeProviderModels(c, prov)
}

// refreshProviderModels fetches the provider's model list upstream, replaces the local cache
// (keeping overrides of models that are still listed) and returns the new list.
func (s *Server) refreshProviderModels(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	prov, err := s.store.ProviderWithKey(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	listCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ids, err := llm.ListModels(listCtx, prov)
	if err != nil {
		writeErr(c, http.StatusBadGateway, "provider_models_failed", sanitizeSecretText(err.Error(), prov.APIKey))
		return
	}
	if err := s.store.SyncProviderModels(ctx, prov.ID, ids); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	s.writeProviderModels(c, prov)
}

// patchProviderModel sets or clears (JSON null) per-model overrides. Omitted fields are unchanged.
func (s *Server) patchProviderModel(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var raw map[string]json.RawMessage
	if err := c.ShouldBindJSON(&raw); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	var modelID string
	if err := json.Unmarshal(raw["model_id"], &modelID); err != nil || strings.TrimSpace(modelID) == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "缺少 model_id")
		return
	}
	var patch store.ProviderModelPatch
	ints := map[string]**int{"context": &patch.Context, "output": &patch.Output}
	floats := map[string]**float64{
		"cost_input": &patch.CostInput, "cost_output": &patch.CostOutput,
		"cost_cache_read": &patch.CostCacheRead, "cost_cache_write": &patch.CostCacheWrite,
	}
	for key, val := range raw {
		if key == "model_id" {
			continue
		}
		if string(val) == "null" {
			patch.Clear = append(patch.Clear, key)
			continue
		}
		if dst, ok := ints[key]; ok {
			var n int
			if err := json.Unmarshal(val, &n); err != nil || n <= 0 {
				writeErr(c, http.StatusBadRequest, CodeBadRequest, key+" 必须为正整数")
				return
			}
			*dst = &n
		} else if dst, ok := floats[key]; ok {
			var f float64
			if err := json.Unmarshal(val, &f); err != nil || f < 0 {
				writeErr(c, http.StatusBadRequest, CodeBadRequest, key+" 必须为非负数")
				return
			}
			*dst = &f
		} else {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "未知字段 "+key)
			return
		}
	}
	ctx := c.Request.Context()
	prov, err := s.store.ProviderWithKey(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	pm, err := s.store.PatchProviderModel(ctx, prov.ID, strings.TrimSpace(modelID), patch)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, s.providerModelDTO(pm, prov.Source))
}

func sanitizeSecretText(msg, secret string) string {
	if secret != "" && strings.Contains(msg, secret) {
		msg = strings.ReplaceAll(msg, secret, "[REDACTED]")
	}
	return msg
}
