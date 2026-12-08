package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/store"
)

var allowedSettingsKeys = []string{
	store.SettingDefaultProfile,
	store.SettingBackgroundProfile,
	store.SettingRawWindowTokens,
	store.SettingCompactionChunkTokens,
	store.SettingMemoryUpdateMode,
	store.SettingMaxContextTokens,
	store.SettingRenderDepth,
	store.SettingAppearance,
}

type settingsDTO struct {
	DefaultProfileID      *uint64         `json:"default_profile_id"`
	BackgroundProfileID   *uint64         `json:"background_profile_id"`
	RawWindowTokens       int             `json:"raw_window_tokens"`
	CompactionChunkTokens int             `json:"compaction_chunk_tokens"`
	MemoryUpdateMode      string          `json:"memory_update_mode"`
	MaxContextTokens      *int            `json:"max_context_tokens"`
	RenderDepth           int             `json:"render_depth"`
	Appearance            json.RawMessage `json:"appearance"`
}

func (s *Server) buildSettingsDTO(m map[string]string) settingsDTO {
	var maxCtx *int
	if v := parsePositiveIntOr(m[store.SettingMaxContextTokens], 0); v > 0 {
		maxCtx = &v
	}
	appearance := json.RawMessage(`{}`)
	if raw := strings.TrimSpace(m[store.SettingAppearance]); raw != "" && json.Valid([]byte(raw)) {
		appearance = json.RawMessage(raw)
	}
	dto := settingsDTO{
		DefaultProfileID:      parseOptionalUint(m[store.SettingDefaultProfile]),
		BackgroundProfileID:   parseOptionalUint(m[store.SettingBackgroundProfile]),
		RawWindowTokens:       parsePositiveIntOr(m[store.SettingRawWindowTokens], memory.DefaultRawWindowTokens),
		CompactionChunkTokens: parsePositiveIntOr(m[store.SettingCompactionChunkTokens], memory.DefaultCompactionChunkTokens),
		MemoryUpdateMode:      memory.DefaultMemoryUpdateMode,
		MaxContextTokens:      maxCtx,
		RenderDepth:           parsePositiveIntOr(m[store.SettingRenderDepth], 5),
		Appearance:            appearance,
	}
	if strings.TrimSpace(m[store.SettingMemoryUpdateMode]) == "every_reply" {
		dto.MemoryUpdateMode = "every_reply"
	}
	return dto
}

func (s *Server) getSettings(c *gin.Context) {
	m, err := s.store.ListSettings(c.Request.Context(), allowedSettingsKeys)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, s.buildSettingsDTO(m))
}

func (s *Server) putSettings(c *gin.Context) {
	var raw map[string]any
	if err := c.ShouldBindJSON(&raw); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}

	ctx := c.Request.Context()
	updates := make(map[string]string, len(raw))
	for k, v := range raw {
		encoded, err := s.validateSettingValue(ctx, k, v)
		if err != nil {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
			return
		}
		updates[k] = encoded
	}

	for k, v := range updates {
		if err := s.store.PutSetting(ctx, k, v); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
	}

	m, err := s.store.ListSettings(ctx, allowedSettingsKeys)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, s.buildSettingsDTO(m))
}

func (s *Server) validateSettingValue(ctx context.Context, key string, val any) (string, error) {
	switch key {
	case store.SettingDefaultProfile, store.SettingBackgroundProfile:
		if val == nil || val == "" {
			return "", nil
		}
		var id uint64
		switch x := val.(type) {
		case float64:
			if x <= 0 || x != float64(uint64(x)) {
				return "", fmt.Errorf("%s 必须为正整数或空", key)
			}
			id = uint64(x)
		case string:
			trimmed := strings.TrimSpace(x)
			if trimmed == "" {
				return "", nil
			}
			n, err := strconv.ParseUint(trimmed, 10, 64)
			if err != nil || n == 0 {
				return "", fmt.Errorf("%s 必须为正整数或空", key)
			}
			id = n
		default:
			return "", fmt.Errorf("%s 类型无效", key)
		}

		prof, err := s.store.GetProfile(ctx, id)
		if err != nil {
			return "", fmt.Errorf("%s 指定的模型方案不存在", key)
		}
		if prof.PresetID != nil && *prof.PresetID > 0 {
			pr, err := s.store.GetPreset(ctx, *prof.PresetID)
			if err != nil {
				return "", fmt.Errorf("方案关联的预设不存在")
			}
			if key == store.SettingBackgroundProfile && pr.Kind != "background" {
				return "", fmt.Errorf("后台方案只能使用后台预设")
			}
			if key == store.SettingDefaultProfile && pr.Kind == "background" {
				return "", fmt.Errorf("默认写作方案不能使用后台预设")
			}
		}
		return strconv.FormatUint(id, 10), nil

	case store.SettingRawWindowTokens:
		return validateIntSetting(key, val, 1000, 500000)
	case store.SettingCompactionChunkTokens:
		return validateIntSetting(key, val, 500, 200000)
	case store.SettingMaxContextTokens:
		if val == nil || val == "" {
			return "", nil
		}
		return validateIntSetting(key, val, 2000, 2000000)
	case store.SettingRenderDepth:
		return validateIntSetting(key, val, 1, 9999)

	case store.SettingMemoryUpdateMode:
		str, ok := val.(string)
		if !ok {
			return "", fmt.Errorf("%s 必须为字符串", key)
		}
		str = strings.TrimSpace(str)
		if str != "compaction" && str != "every_reply" {
			return "", fmt.Errorf("%s 只能为 compaction 或 every_reply", key)
		}
		return str, nil

	case store.SettingAppearance:
		if val == nil {
			return "{}", nil
		}
		obj, ok := val.(map[string]any)
		if !ok {
			return "", fmt.Errorf("%s 必须为 JSON 对象", key)
		}
		encoded, err := json.Marshal(obj)
		if err != nil {
			return "", fmt.Errorf("%s 序列化失败", key)
		}
		return string(encoded), nil

	default:
		return "", fmt.Errorf("不允许修改设置项 %q", key)
	}
}

func validateIntSetting(key string, val any, minVal, maxVal int) (string, error) {
	var n int
	switch x := val.(type) {
	case float64:
		if x != float64(int(x)) {
			return "", fmt.Errorf("%s 必须为整数", key)
		}
		n = int(x)
	case int:
		n = x
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(x))
		if err != nil {
			return "", fmt.Errorf("%s 必须为整数", key)
		}
		n = parsed
	default:
		return "", fmt.Errorf("%s 必须为整数", key)
	}
	if n < minVal || n > maxVal {
		return "", fmt.Errorf("%s 必须在 %d 到 %d 之间", key, minVal, maxVal)
	}
	return strconv.Itoa(n), nil
}

func parseOptionalUint(raw string) *uint64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	v, err := strconv.ParseUint(trimmed, 10, 64)
	if err != nil || v == 0 {
		return nil
	}
	return &v
}

func parsePositiveIntOr(raw string, def int) int {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v <= 0 {
		return def
	}
	return v
}
