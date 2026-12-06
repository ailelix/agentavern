package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/store"
)

var allowedSettingsKeys = []string{
	store.SettingMainConnection,
	store.SettingBackgroundConnection,
	store.SettingActivePreset,
	store.SettingAgentMaxSteps,
	store.SettingReviewEnabled,
	store.SettingStateExtractorEnabled,
	store.SettingRawWindowTokens,
	store.SettingCompactionChunkTokens,
	store.SettingMemoryUpdateMode,
	store.SettingMaxContextTokens,
	store.SettingRenderDepth,
}

type settingsDTO struct {
	MainConnectionID       *uint64 `json:"main_connection_id"`
	BackgroundConnectionID *uint64 `json:"background_connection_id"`
	ActivePresetID         *uint64 `json:"active_preset_id"`
	AgentMaxSteps          int     `json:"agent_max_steps"`
	ReviewEnabled          bool    `json:"review_enabled"`
	StateExtractorEnabled  bool    `json:"state_extractor_enabled"`
	RawWindowTokens        int     `json:"raw_window_tokens"`
	CompactionChunkTokens  int     `json:"compaction_chunk_tokens"`
	MemoryUpdateMode       string  `json:"memory_update_mode"`
	MaxContextTokens       int     `json:"max_context_tokens"`
	RenderDepth            int     `json:"render_depth"`
}

func (s *Server) buildSettingsDTO(m map[string]string) settingsDTO {
	dto := settingsDTO{
		MainConnectionID:       parseOptionalUint(m[store.SettingMainConnection]),
		BackgroundConnectionID: parseOptionalUint(m[store.SettingBackgroundConnection]),
		ActivePresetID:         parseOptionalUint(m[store.SettingActivePreset]),
		AgentMaxSteps:          parsePositiveIntOr(m[store.SettingAgentMaxSteps], 6),
		ReviewEnabled:          parseBoolStr(m[store.SettingReviewEnabled]),
		StateExtractorEnabled:  parseBoolStr(m[store.SettingStateExtractorEnabled]),
		RawWindowTokens:        parsePositiveIntOr(m[store.SettingRawWindowTokens], memory.DefaultRawWindowTokens),
		CompactionChunkTokens:  parsePositiveIntOr(m[store.SettingCompactionChunkTokens], memory.DefaultCompactionChunkTokens),
		MemoryUpdateMode:       memory.DefaultMemoryUpdateMode,
		MaxContextTokens:       parsePositiveIntOr(m[store.SettingMaxContextTokens], memory.DefaultMaxContextTokens),
		RenderDepth:            parsePositiveIntOr(m[store.SettingRenderDepth], 5),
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

	updates := make(map[string]string, len(raw))
	for k, v := range raw {
		encoded, err := validateSettingValue(k, v)
		if err != nil {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
			return
		}
		updates[k] = encoded
	}

	ctx := c.Request.Context()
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

func validateSettingValue(key string, val any) (string, error) {
	switch key {
	case store.SettingMainConnection, store.SettingBackgroundConnection, store.SettingActivePreset:
		if val == nil || val == "" {
			return "", nil
		}
		switch x := val.(type) {
		case float64:
			if x <= 0 || x != float64(uint64(x)) {
				return "", fmt.Errorf("%s 必须为正整数或空", key)
			}
			return strconv.FormatUint(uint64(x), 10), nil
		case string:
			trimmed := strings.TrimSpace(x)
			if trimmed == "" {
				return "", nil
			}
			n, err := strconv.ParseUint(trimmed, 10, 64)
			if err != nil || n == 0 {
				return "", fmt.Errorf("%s 必须为正整数或空", key)
			}
			return strconv.FormatUint(n, 10), nil
		default:
			return "", fmt.Errorf("%s 类型无效", key)
		}

	case store.SettingAgentMaxSteps:
		return validateIntSetting(key, val, 1, 50)
	case store.SettingRawWindowTokens:
		return validateIntSetting(key, val, 1000, 500000)
	case store.SettingCompactionChunkTokens:
		return validateIntSetting(key, val, 500, 200000)
	case store.SettingMaxContextTokens:
		return validateIntSetting(key, val, 2000, 2000000)
	case store.SettingRenderDepth:
		return validateIntSetting(key, val, 1, 9999)

	case store.SettingReviewEnabled, store.SettingStateExtractorEnabled:
		b, ok := parseSettingBool(val)
		if !ok {
			return "", fmt.Errorf("%s 必须为布尔值", key)
		}
		if b {
			return "true", nil
		}
		return "false", nil

	case store.SettingMemoryUpdateMode:
		s, ok := val.(string)
		if !ok {
			return "", fmt.Errorf("%s 必须为字符串", key)
		}
		s = strings.TrimSpace(s)
		if s != "compaction" && s != "every_reply" {
			return "", fmt.Errorf("%s 只能为 compaction 或 every_reply", key)
		}
		return s, nil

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

func parseSettingBool(val any) (bool, bool) {
	switch x := val.(type) {
	case bool:
		return x, true
	case string:
		lower := strings.ToLower(strings.TrimSpace(x))
		if lower == "true" || lower == "1" {
			return true, true
		}
		if lower == "false" || lower == "0" {
			return false, true
		}
		return false, false
	default:
		return false, false
	}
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

func parseBoolStr(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return lower == "true" || lower == "1"
}
