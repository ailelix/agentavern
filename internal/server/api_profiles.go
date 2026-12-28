package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

type profileDTO struct {
	ID                    uint64              `json:"id"`
	CreatedAt             time.Time           `json:"created_at"`
	UpdatedAt             time.Time           `json:"updated_at"`
	Name                  string              `json:"name"`
	ProviderID            uint64              `json:"provider_id"`
	ProviderName          string              `json:"provider_name"`
	ModelID               string              `json:"model_id"`
	PresetID              *uint64             `json:"preset_id"`
	PresetName            string              `json:"preset_name"`
	Temperature           *float64            `json:"temperature"`
	TopP                  *float64            `json:"top_p"`
	MaxOutputTokens       *int                `json:"max_output_tokens"`
	ReasoningEffort       string              `json:"reasoning_effort"`
	ServiceTier           string              `json:"service_tier"`
	MaxSteps              int                 `json:"max_steps"`
	ReviewEnabled         bool                `json:"review_enabled"`
	StateExtractorEnabled bool                `json:"state_extractor_enabled"`
	Catalog               *model.CatalogModel `json:"catalog"`
}

func (s *Server) buildProfileDTO(ctx context.Context, prof model.ModelProfile, provs map[uint64]store.ProviderView, presets map[uint64]model.Preset) profileDTO {
	var provName, catalogSource string
	if p, ok := provs[prof.ProviderID]; ok {
		provName = p.Name
		catalogSource = model.CatalogProviderID(p.Source, p.Config)
	} else if p, err := s.store.GetProvider(ctx, prof.ProviderID); err == nil {
		provName = p.Name
		catalogSource = model.CatalogProviderID(p.Source, p.Config)
	}

	var presetName string
	if prof.PresetID != nil {
		if pr, ok := presets[*prof.PresetID]; ok {
			presetName = pr.Name
		} else if pr, err := s.store.GetPreset(ctx, *prof.PresetID); err == nil {
			presetName = pr.Name
		}
	}

	cm := s.effectiveModel(ctx, prof.ProviderID, catalogSource, prof.ModelID)

	return profileDTO{
		ID:                    prof.ID,
		CreatedAt:             prof.CreatedAt,
		UpdatedAt:             prof.UpdatedAt,
		Name:                  prof.Name,
		ProviderID:            prof.ProviderID,
		ProviderName:          provName,
		ModelID:               prof.ModelID,
		PresetID:              prof.PresetID,
		PresetName:            presetName,
		Temperature:           prof.Temperature,
		TopP:                  prof.TopP,
		MaxOutputTokens:       prof.MaxOutputTokens,
		ReasoningEffort:       prof.ReasoningEffort,
		ServiceTier:           prof.ServiceTier,
		MaxSteps:              prof.MaxSteps,
		ReviewEnabled:         prof.ReviewEnabled,
		StateExtractorEnabled: prof.StateExtractorEnabled,
		Catalog:               cm,
	}
}

func (s *Server) listProfiles(c *gin.Context) {
	ctx := c.Request.Context()
	profiles, err := s.store.ListProfiles(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	provList, err := s.store.ListProviders(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	provMap := make(map[uint64]store.ProviderView, len(provList))
	for _, p := range provList {
		provMap[p.ID] = p
	}
	presetList, err := s.store.ListPresets(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	presetMap := make(map[uint64]model.Preset, len(presetList))
	for _, pr := range presetList {
		presetMap[pr.ID] = pr
	}

	out := make([]profileDTO, len(profiles))
	for i, prof := range profiles {
		out[i] = s.buildProfileDTO(ctx, prof, provMap, presetMap)
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) createProfile(c *gin.Context) {
	var req struct {
		Name                  string   `json:"name"`
		ProviderID            uint64   `json:"provider_id"`
		ModelID               string   `json:"model_id"`
		PresetID              *uint64  `json:"preset_id"`
		Temperature           *float64 `json:"temperature"`
		TopP                  *float64 `json:"top_p"`
		MaxOutputTokens       *int     `json:"max_output_tokens"`
		ReasoningEffort       string   `json:"reasoning_effort"`
		ServiceTier           string   `json:"service_tier"`
		MaxSteps              int      `json:"max_steps"`
		ReviewEnabled         bool     `json:"review_enabled"`
		StateExtractorEnabled bool     `json:"state_extractor_enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	modelID := strings.TrimSpace(req.ModelID)
	if name == "" || req.ProviderID == 0 || modelID == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "方案名称、供应商和模型 ID 不能为空")
		return
	}
	if err := validateProfileParams(req.Temperature, req.TopP, req.MaxOutputTokens, req.MaxSteps); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}
	serviceTier, err := normalizeServiceTier(req.ServiceTier)
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}

	ctx := c.Request.Context()
	if _, err := s.store.GetProvider(ctx, req.ProviderID); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if req.PresetID != nil {
		if *req.PresetID == 0 {
			req.PresetID = nil
		} else {
			if _, err := s.store.GetPreset(ctx, *req.PresetID); err != nil {
				s.mapAndWriteErr(c, err)
				return
			}
		}
	}

	maxSteps := req.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 16
	}
	prof := &model.ModelProfile{
		Name:                  name,
		ProviderID:            req.ProviderID,
		ModelID:               modelID,
		PresetID:              req.PresetID,
		Temperature:           req.Temperature,
		TopP:                  req.TopP,
		MaxOutputTokens:       req.MaxOutputTokens,
		ReasoningEffort:       strings.TrimSpace(req.ReasoningEffort),
		ServiceTier:           serviceTier,
		MaxSteps:              maxSteps,
		ReviewEnabled:         req.ReviewEnabled,
		StateExtractorEnabled: req.StateExtractorEnabled,
	}
	if err := s.store.CreateProfile(ctx, prof); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, s.buildProfileDTO(ctx, *prof, nil, nil))
}

func (s *Server) patchProfile(c *gin.Context) {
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
		Name                  *string  `json:"name"`
		ProviderID            *uint64  `json:"provider_id"`
		ModelID               *string  `json:"model_id"`
		PresetID              *uint64  `json:"preset_id"`
		Temperature           *float64 `json:"temperature"`
		TopP                  *float64 `json:"top_p"`
		MaxOutputTokens       *int     `json:"max_output_tokens"`
		ReasoningEffort       *string  `json:"reasoning_effort"`
		ServiceTier           *string  `json:"service_tier"`
		MaxSteps              *int     `json:"max_steps"`
		ReviewEnabled         *bool    `json:"review_enabled"`
		StateExtractorEnabled *bool    `json:"state_extractor_enabled"`
	}
	if err := json.Unmarshal(rawBytes, &req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}

	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "方案名称不能为空")
		return
	}
	if req.ModelID != nil && strings.TrimSpace(*req.ModelID) == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "模型 ID 不能为空")
		return
	}
	if req.ProviderID != nil && *req.ProviderID == 0 {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "供应商 ID 无效")
		return
	}
	var checkMaxSteps int
	if req.MaxSteps != nil {
		if *req.MaxSteps <= 0 || *req.MaxSteps > 50 {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "max_steps 必须在 1 到 50 之间")
			return
		}
		checkMaxSteps = *req.MaxSteps
	}
	if err := validateProfileParams(req.Temperature, req.TopP, req.MaxOutputTokens, checkMaxSteps); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}
	var normalizedServiceTier *string
	if req.ServiceTier != nil {
		v, err := normalizeServiceTier(*req.ServiceTier)
		if err != nil {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
			return
		}
		normalizedServiceTier = &v
	}

	ctx := c.Request.Context()
	if req.ProviderID != nil {
		if _, err := s.store.GetProvider(ctx, *req.ProviderID); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
	}
	if req.PresetID != nil && *req.PresetID != 0 {
		if _, err := s.store.GetPreset(ctx, *req.PresetID); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
	}

	patch := store.ProfilePatch{
		ProviderID:            req.ProviderID,
		MaxSteps:              req.MaxSteps,
		ReviewEnabled:         req.ReviewEnabled,
		StateExtractorEnabled: req.StateExtractorEnabled,
	}
	if req.Name != nil {
		v := strings.TrimSpace(*req.Name)
		patch.Name = &v
	}
	if req.ModelID != nil {
		v := strings.TrimSpace(*req.ModelID)
		patch.ModelID = &v
	}
	if req.ReasoningEffort != nil {
		v := strings.TrimSpace(*req.ReasoningEffort)
		patch.ReasoningEffort = &v
	}
	if normalizedServiceTier != nil {
		patch.ServiceTier = normalizedServiceTier
	}
	if isExplicitJSONNull(rawKeys, "preset_id") || (req.PresetID != nil && *req.PresetID == 0) {
		patch.ClearPresetID = true
	} else if req.PresetID != nil {
		patch.PresetID = req.PresetID
	}
	if isExplicitJSONNull(rawKeys, "temperature") {
		patch.ClearTemperature = true
	} else if req.Temperature != nil {
		patch.Temperature = req.Temperature
	}
	if isExplicitJSONNull(rawKeys, "top_p") {
		patch.ClearTopP = true
	} else if req.TopP != nil {
		patch.TopP = req.TopP
	}
	if isExplicitJSONNull(rawKeys, "max_output_tokens") {
		patch.ClearMaxOutputTokens = true
	} else if req.MaxOutputTokens != nil {
		patch.MaxOutputTokens = req.MaxOutputTokens
	}

	if err := s.store.UpdateProfile(ctx, id, patch); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	prof, err := s.store.GetProfile(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, s.buildProfileDTO(ctx, *prof, nil, nil))
}

func (s *Server) deleteProfile(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetProfile(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.DeleteProfile(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func isExplicitJSONNull(raw map[string]json.RawMessage, key string) bool {
	val, ok := raw[key]
	if !ok {
		return false
	}
	return bytes.Equal(bytes.TrimSpace(val), []byte("null"))
}

func validateProfileParams(temp, topP *float64, maxOut *int, maxSteps int) error {
	if temp != nil && (*temp < 0 || *temp > 2) {
		return errBadParam("temperature 必须在 0 到 2 之间")
	}
	if topP != nil && (*topP <= 0 || *topP > 1) {
		return errBadParam("top_p 必须在 (0, 1] 之间")
	}
	if maxOut != nil && *maxOut <= 0 {
		return errBadParam("max_output_tokens 必须为正整数")
	}
	if maxSteps != 0 && (maxSteps < 1 || maxSteps > 50) {
		return errBadParam("max_steps 必须在 1 到 50 之间")
	}
	return nil
}

func normalizeServiceTier(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "auto", "default", "flex", "priority", "fast":
		return v, nil
	default:
		return "", errBadParam("service_tier 只能为空、auto、default、flex、priority 或 fast")
	}
}

type paramError string

func (e paramError) Error() string { return string(e) }

func errBadParam(msg string) error { return paramError(msg) }
