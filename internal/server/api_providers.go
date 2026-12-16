package server

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func normalizeAndValidateProvider(
	source, baseURL string,
	cfg model.ProviderConfig,
	secrets model.ProviderSecrets,
	isCreate bool,
) (normBaseURL string, normCfg model.ProviderConfig, normSecrets model.ProviderSecrets, errMsg string) {
	source = strings.TrimSpace(source)
	if !model.IsValidProviderSource(source) {
		return "", model.ProviderConfig{}, model.ProviderSecrets{}, "不支持的来源"
	}

	normBaseURL = strings.TrimSpace(baseURL)
	if !model.SourceAllowsBaseURL(source) && normBaseURL != "" {
		return "", model.ProviderConfig{}, model.ProviderSecrets{}, "该来源使用官方固定端点，不支持自定义 Base URL"
	}

	switch source {
	case model.SourceCustomOpenAIChat,
		model.SourceCustomOpenAIResponses,
		model.SourceCustomAnthropic,
		model.SourceCustomGemini:
		if normBaseURL == "" {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "Base URL 不能为空"
		}
		return normBaseURL, model.ProviderConfig{}, model.ProviderSecrets{APIKey: secrets.APIKey}, ""

	case model.SourceMistral,
		model.SourceXAI,
		model.SourceDeepSeek,
		model.SourceCohere,
		model.SourceGroq,
		model.SourcePerplexity,
		model.SourceOpenRouter:
		if isCreate && secrets.APIKey == "" {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "API Key 不能为空"
		}
		return "", model.ProviderConfig{}, model.ProviderSecrets{APIKey: secrets.APIKey}, ""

	case model.SourceMiniMax:
		station := strings.TrimSpace(cfg.Station)
		if station == "" {
			station = "intl"
		}
		if station != "intl" && station != "cn" {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "MiniMax 站点仅支持 intl 或 cn"
		}
		if isCreate && secrets.APIKey == "" {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "API Key 不能为空"
		}
		return "", model.ProviderConfig{Station: station}, model.ProviderSecrets{APIKey: secrets.APIKey}, ""

	case model.SourceBedrock:
		region := strings.TrimSpace(cfg.Region)
		if region == "" {
			region = "us-east-1"
		}
		authMode := strings.TrimSpace(cfg.AuthMode)
		if authMode == "" {
			authMode = "iam"
		}
		if !model.ValidAWSRegion(region) {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "AWS Region 格式无效，例如 us-east-1"
		}
		if authMode != "iam" && authMode != "bearer" {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "AWS Bedrock 认证方式仅支持 iam 或 bearer"
		}
		if authMode == "iam" {
			accessKeyID := strings.TrimSpace(cfg.AccessKeyID)
			if accessKeyID == "" {
				return "", model.ProviderConfig{}, model.ProviderSecrets{}, "AWS Access Key ID 不能为空"
			}
			if isCreate && secrets.SecretAccessKey == "" {
				return "", model.ProviderConfig{}, model.ProviderSecrets{}, "AWS Secret Access Key 不能为空"
			}
			return normBaseURL, model.ProviderConfig{
				Region:      region,
				AuthMode:    "iam",
				AccessKeyID: accessKeyID,
			}, model.ProviderSecrets{
				SecretAccessKey: secrets.SecretAccessKey,
				SessionToken:    secrets.SessionToken,
			}, ""
		}
		if isCreate && secrets.BearerToken == "" {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "Bedrock API Key (Bearer Token) 不能为空"
		}
		return normBaseURL, model.ProviderConfig{
			Region:   region,
			AuthMode: "bearer",
		}, model.ProviderSecrets{
			BearerToken: secrets.BearerToken,
		}, ""

	case model.SourceAzure:
		if normBaseURL == "" {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "Azure Endpoint 不能为空"
		}
		if isCreate && secrets.APIKey == "" {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "API Key 不能为空"
		}
		apiVersion := ""
		if cfg.DeploymentURLs {
			apiVersion = strings.TrimSpace(cfg.APIVersion)
			if apiVersion == "" {
				apiVersion = "2025-03-01-preview"
			}
		}
		return normBaseURL, model.ProviderConfig{
			DeploymentURLs: cfg.DeploymentURLs,
			APIVersion:     apiVersion,
		}, model.ProviderSecrets{APIKey: secrets.APIKey}, ""

	case model.SourceVertex:
		project := strings.TrimSpace(cfg.Project)
		if project == "" {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "GCP Project ID 不能为空"
		}
		location := strings.TrimSpace(cfg.Location)
		if location == "" {
			location = "us-central1"
		}
		authMode := strings.TrimSpace(cfg.AuthMode)
		if authMode == "" {
			authMode = "service_account"
		}
		if !model.ValidGCPIdentifier(project) {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "GCP Project ID 格式无效"
		}
		if !model.ValidGCPIdentifier(location) {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "Vertex AI Location 格式无效，例如 us-central1 或 global"
		}
		if authMode != "service_account" && authMode != "adc" {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "Vertex AI 认证方式仅支持 service_account 或 adc"
		}
		normCfg = model.ProviderConfig{
			Project:  project,
			Location: location,
			AuthMode: authMode,
		}
		if authMode == "service_account" {
			saJSON := strings.TrimSpace(secrets.ServiceAccountJSON)
			if isCreate && saJSON == "" {
				return "", model.ProviderConfig{}, model.ProviderSecrets{}, "Service Account JSON 不能为空"
			}
			if saJSON != "" {
				var sa struct {
					Type string `json:"type"`
				}
				if err := json.Unmarshal([]byte(saJSON), &sa); err != nil || sa.Type != "service_account" {
					return "", model.ProviderConfig{}, model.ProviderSecrets{}, "Service Account JSON 格式无效，type 必须为 service_account"
				}
			}
			return normBaseURL, normCfg, model.ProviderSecrets{ServiceAccountJSON: saJSON}, ""
		}
		return normBaseURL, normCfg, model.ProviderSecrets{}, ""

	case model.SourceCloudflare:
		accountID := strings.TrimSpace(cfg.AccountID)
		if accountID == "" && normBaseURL == "" {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "Account ID 与 Base URL 至少需填写一项"
		}
		if isCreate && secrets.APIKey == "" {
			return "", model.ProviderConfig{}, model.ProviderSecrets{}, "API Token 不能为空"
		}
		return normBaseURL, model.ProviderConfig{AccountID: accountID}, model.ProviderSecrets{APIKey: secrets.APIKey}, ""
	}

	return "", model.ProviderConfig{}, model.ProviderSecrets{}, "不支持的来源"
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
		Name    string                `json:"name"`
		Source  string                `json:"source"`
		BaseURL string                `json:"base_url"`
		Config  model.ProviderConfig  `json:"config"`
		Secrets model.ProviderSecrets `json:"secrets"`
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
	source := strings.TrimSpace(req.Source)
	normBaseURL, normCfg, normSecrets, errMsg := normalizeAndValidateProvider(source, req.BaseURL, req.Config, req.Secrets, true)
	if errMsg != "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, errMsg)
		return
	}

	prov := &model.Provider{
		Name:    name,
		Source:  source,
		BaseURL: normBaseURL,
		Config:  normCfg,
		Secrets: normSecrets,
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
		Name    *string                `json:"name"`
		Source  *string                `json:"source"`
		BaseURL *string                `json:"base_url"`
		Config  *model.ProviderConfig  `json:"config"`
		Secrets *model.ProviderSecrets `json:"secrets"`
		// ClearSecrets names optional secret fields to remove (see model.ClearableSecretFields).
		ClearSecrets []string `json:"clear_secrets"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "供应商名称不能为空")
		return
	}

	ctx := c.Request.Context()
	existing, err := s.store.ProviderWithKey(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	effSource := existing.Source
	if req.Source != nil {
		effSource = strings.TrimSpace(*req.Source)
	}
	var effBaseURL string
	if req.BaseURL != nil {
		effBaseURL = strings.TrimSpace(*req.BaseURL)
	} else if effSource != existing.Source && !model.SourceAllowsBaseURL(effSource) {
		effBaseURL = ""
	} else {
		effBaseURL = existing.BaseURL
	}
	var effConfig model.ProviderConfig
	if req.Config != nil {
		effConfig = *req.Config
	} else if effSource != existing.Source {
		effConfig = model.ProviderConfig{}
	} else {
		effConfig = existing.Config
	}
	var inSecrets model.ProviderSecrets
	if req.Secrets != nil {
		inSecrets = *req.Secrets
	}

	normBaseURL, normCfg, normSecrets, errMsg := normalizeAndValidateProvider(effSource, effBaseURL, effConfig, inSecrets, false)
	if errMsg != "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, errMsg)
		return
	}

	clearable := model.ClearableSecretFields(effSource, normCfg)
	for _, f := range req.ClearSecrets {
		if !slices.Contains(clearable, f) {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "该凭据为必填项或不属于当前来源，不能清除")
			return
		}
		if req.Secrets != nil && req.Secrets.Has(f) {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "不能在同一次请求中同时填写并清除同一项凭据")
			return
		}
	}

	patch := store.ProviderPatch{
		Source:       &effSource,
		BaseURL:      &normBaseURL,
		Config:       &normCfg,
		ClearSecrets: req.ClearSecrets,
	}
	if req.Name != nil {
		v := strings.TrimSpace(*req.Name)
		patch.Name = &v
	}
	if req.Secrets != nil {
		patch.Secrets = &normSecrets
	}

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
	catalogSource := prov.CatalogProviderID()
	out := make([]providerModelDTO, len(rows))
	for i := range rows {
		out[i] = s.providerModelDTO(&rows[i], catalogSource)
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

// refreshProviderModels fetches the provider's model list upstream (or from the catalog for
// sources without remote listing), replaces the local cache (keeping overrides of models that
// are still listed), and returns the new list.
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
	var ids []string
	if !model.SourceSupportsRemoteModels(prov.Source) {
		if s.catalog != nil {
			entries := s.catalog.ListByProvider(prov.CatalogProviderID())
			ids = make([]string, len(entries))
			for i, m := range entries {
				ids[i] = m.ModelID
			}
		} else {
			ids = []string{}
		}
	} else {
		listCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		ids, err = llm.ListModels(listCtx, prov)
		if err != nil {
			writeErr(c, http.StatusBadGateway, "provider_models_failed", llm.SanitizeString(err.Error(), prov.Secrets.Values()...))
			return
		}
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
	c.JSON(http.StatusOK, s.providerModelDTO(pm, prov.CatalogProviderID()))
}
