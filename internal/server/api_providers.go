package server

import (
	"context"
	"errors"
	"io"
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

func defaultTestModelForType(t string) string {
	switch t {
	case "anthropic":
		return "claude-haiku-4-5-20251001"
	case "gemini":
		return "gemini-2.5-flash"
	default:
		return "gpt-4o-mini"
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

func (s *Server) testProvider(c *gin.Context) {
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

	var reqBody struct {
		Model string `json:"model"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil && !errors.Is(err, io.EOF) {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}

	testModel := strings.TrimSpace(reqBody.Model)
	if testModel == "" {
		if profiles, err := s.store.ListProfiles(ctx); err == nil {
			for _, prof := range profiles {
				if prof.ProviderID == prov.ID && prof.ModelID != "" {
					testModel = prof.ModelID
					break
				}
			}
		}
	}
	if testModel == "" {
		testModel = defaultTestModelForType(prov.Type)
	}

	maxOut := 8
	var cm *model.CatalogModel
	if s.catalog != nil {
		cm, _ = s.catalog.Lookup(testModel, prov.Source)
	}
	target := llm.Resolve(prov, &model.ModelProfile{
		ModelID:         testModel,
		MaxOutputTokens: &maxOut,
	}, cm)
	target.MaxOutputTokens = &maxOut

	testCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	start := time.Now()
	req := llm.Request{
		Messages: []llm.Message{
			{Role: "user", Parts: []llm.Part{{Text: "回复 OK"}}},
		},
	}
	ch, err := llm.Stream(testCtx, target, req)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"ok":         false,
			"latency_ms": time.Since(start).Milliseconds(),
			"error":      sanitizeSecretText(err.Error(), prov.APIKey),
		})
		return
	}

	var streamErr error
	gotDone := false
	for ev := range ch {
		switch ev.Kind {
		case llm.EventDone:
			gotDone = true
		case llm.EventError:
			streamErr = ev.Err
		}
	}
	latency := time.Since(start).Milliseconds()
	if streamErr != nil {
		c.JSON(http.StatusOK, gin.H{
			"ok":         false,
			"latency_ms": latency,
			"error":      sanitizeSecretText(streamErr.Error(), prov.APIKey),
		})
		return
	}
	if !gotDone {
		c.JSON(http.StatusOK, gin.H{
			"ok":         false,
			"latency_ms": latency,
			"error":      "供应商测试未收到完整响应",
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":         true,
		"latency_ms": latency,
		"error":      "",
	})
}

type providerModelDTO struct {
	ID      string              `json:"id"`
	Catalog *model.CatalogModel `json:"catalog"`
}

func (s *Server) listProviderModels(c *gin.Context) {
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
	out := make([]providerModelDTO, len(ids))
	for i, mid := range ids {
		var cm *model.CatalogModel
		if s.catalog != nil {
			if found, ok := s.catalog.Lookup(mid, prov.Source); ok {
				cm = found
			}
		}
		out[i] = providerModelDTO{
			ID:      mid,
			Catalog: cm,
		}
	}
	c.JSON(http.StatusOK, out)
}

func sanitizeSecretText(msg, secret string) string {
	if secret != "" && strings.Contains(msg, secret) {
		msg = strings.ReplaceAll(msg, secret, "[REDACTED]")
	}
	return msg
}
