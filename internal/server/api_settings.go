package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/store"
	"github.com/ailelix/AgenTavern/internal/version"
	"github.com/ailelix/AgenTavern/internal/websearch"
)

var allowedSettingsKeys = []string{
	store.SettingDefaultProfile,
	store.SettingBackgroundProviderID,
	store.SettingBackgroundModel,
	store.SettingMemoryUpdateMode,
	store.SettingMemoryCompactRatio,
	store.SettingMemoryKeepRatio,
	store.SettingRenderDepth,
	store.SettingAppearance,
	store.SettingUserProfileEnabled,
	store.SettingUserProfileBatch,
	store.SettingWebSearchEnabled,
	store.SettingWikiSites,
	store.SettingWebContact,
}

type settingsDTO struct {
	DefaultProfileID     *uint64          `json:"default_profile_id"`
	BackgroundProviderID *uint64          `json:"background_provider_id"`
	BackgroundModel      string           `json:"background_model"`
	MemoryUpdateMode     string           `json:"memory_update_mode"`
	MemoryCompactRatio  int              `json:"memory_compact_ratio"`
	MemoryKeepRatio     int              `json:"memory_keep_ratio"`
	RenderDepth         int              `json:"render_depth"`
	Appearance          json.RawMessage  `json:"appearance"`
	UserProfileEnabled  bool             `json:"user_profile_enabled"`
	UserProfileBatch    int              `json:"user_profile_batch"`
	WebSearchEnabled    bool             `json:"web_search_enabled"`
	WikiSites           []websearch.Site `json:"wiki_sites"`
	WebContact          string           `json:"web_contact"`
}

func (s *Server) buildSettingsDTO(m map[string]string) settingsDTO {
	appearance := json.RawMessage(`{}`)
	if raw := strings.TrimSpace(m[store.SettingAppearance]); raw != "" && json.Valid([]byte(raw)) {
		appearance = json.RawMessage(raw)
	}
	var savedSites []websearch.Site
	if raw := strings.TrimSpace(m[store.SettingWikiSites]); raw != "" {
		_ = json.Unmarshal([]byte(raw), &savedSites)
	}
	dto := settingsDTO{
		DefaultProfileID:     parseOptionalUint(m[store.SettingDefaultProfile]),
		BackgroundProviderID: parseOptionalUint(m[store.SettingBackgroundProviderID]),
		BackgroundModel:      strings.TrimSpace(m[store.SettingBackgroundModel]),
		MemoryUpdateMode:     memory.DefaultMemoryUpdateMode,
		RenderDepth:         parsePositiveIntOr(m[store.SettingRenderDepth], 5),
		Appearance:          appearance,
		UserProfileEnabled:  strings.TrimSpace(m[store.SettingUserProfileEnabled]) == "1",
		UserProfileBatch:    parseIntInRangeOr(m[store.SettingUserProfileBatch], 5, 200, 20),
		WebSearchEnabled:    strings.TrimSpace(m[store.SettingWebSearchEnabled]) == "1",
		WikiSites:           websearch.MergeSites(savedSites),
		WebContact:          strings.TrimSpace(m[store.SettingWebContact]),
	}
	ratios := memory.ParseRatios(m[store.SettingMemoryCompactRatio], m[store.SettingMemoryKeepRatio])
	dto.MemoryCompactRatio = int(math.Round(ratios.Compact * 100))
	dto.MemoryKeepRatio = int(math.Round(ratios.Keep * 100))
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
	if err := s.checkCompactionRatios(ctx, updates); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}
	if err := s.checkBackgroundModel(ctx, updates); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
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
	dto := s.buildSettingsDTO(m)
	if s.web != nil {
		_, updatedSites := updates[store.SettingWikiSites]
		_, updatedContact := updates[store.SettingWebContact]
		if updatedSites || updatedContact {
			s.web.SetConfig(websearch.Config{
				Sites:   dto.WikiSites,
				Contact: dto.WebContact,
				Version: version.Version,
			})
		}
	}
	c.JSON(http.StatusOK, dto)
}

func (s *Server) validateSettingValue(ctx context.Context, key string, val any) (string, error) {
	switch key {
	case store.SettingDefaultProfile:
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

		if _, err := s.store.GetProfile(ctx, id); err != nil {
			return "", fmt.Errorf("%s 指定的模型方案不存在", key)
		}
		return strconv.FormatUint(id, 10), nil

	case store.SettingBackgroundProviderID:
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
		if _, err := s.store.GetProvider(ctx, id); err != nil {
			return "", fmt.Errorf("后台模型指定的供应商不存在")
		}
		return strconv.FormatUint(id, 10), nil

	case store.SettingBackgroundModel:
		if val == nil {
			return "", nil
		}
		str, ok := val.(string)
		if !ok {
			return "", fmt.Errorf("%s 必须为字符串", key)
		}
		return strings.TrimSpace(str), nil

	case store.SettingRenderDepth:
		return validateIntSetting(key, val, 1, 9999)

	case store.SettingMemoryCompactRatio:
		return validateIntSetting(key, val, memory.MinCompactPercent, memory.MaxCompactPercent)

	case store.SettingMemoryKeepRatio:
		return validateIntSetting(key, val, memory.MinKeepPercent, memory.MaxKeepPercent)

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

	case store.SettingUserProfileEnabled:
		b, ok := val.(bool)
		if !ok {
			return "", fmt.Errorf("%s 必须为布尔值", key)
		}
		if b {
			return "1", nil
		}
		return "0", nil

	case store.SettingUserProfileBatch:
		return validateIntSetting(key, val, 5, 200)

	case store.SettingWebSearchEnabled:
		b, ok := val.(bool)
		if !ok {
			return "", fmt.Errorf("%s 必须为布尔值", key)
		}
		if b {
			return "1", nil
		}
		return "0", nil

	case store.SettingWebContact:
		if val == nil {
			return "", nil
		}
		str, ok := val.(string)
		if !ok {
			return "", fmt.Errorf("%s 必须为字符串", key)
		}
		str = strings.TrimSpace(str)
		if utf8.RuneCountInString(str) > 200 {
			return "", fmt.Errorf("%s 最长 200 字", key)
		}
		return str, nil

	case store.SettingWikiSites:
		raw, err := json.Marshal(val)
		if err != nil {
			return "", fmt.Errorf("%s 序列化失败", key)
		}
		var sites []websearch.Site
		if err := json.Unmarshal(raw, &sites); err != nil {
			return "", fmt.Errorf("%s 必须为站点数组", key)
		}
		builtinIDs := make(map[string]bool)
		for _, d := range websearch.DefaultSites() {
			builtinIDs[d.ID] = true
		}
		for _, site := range sites {
			if builtinIDs[site.ID] || site.Builtin {
				continue
			}
			if err := websearch.ValidateSite(site); err != nil {
				return "", fmt.Errorf("自定义站点无效：%w", err)
			}
		}
		merged := websearch.MergeSites(sites)
		encoded, err := json.Marshal(merged)
		if err != nil {
			return "", fmt.Errorf("%s 序列化失败", key)
		}
		return string(encoded), nil

	default:
		return "", fmt.Errorf("不允许修改设置项 %q", key)
	}
}

// checkBackgroundModel validates the combined final state of background_provider_id and
// background_model: both empty (follow chat model) or both validly set together.
func (s *Server) checkBackgroundModel(ctx context.Context, updates map[string]string) error {
	provVal, hasProv := updates[store.SettingBackgroundProviderID]
	modelVal, hasModel := updates[store.SettingBackgroundModel]
	if !hasProv && !hasModel {
		return nil
	}
	cur, err := s.store.ListSettings(ctx, []string{store.SettingBackgroundProviderID, store.SettingBackgroundModel})
	if err != nil {
		return err
	}
	p := strings.TrimSpace(cur[store.SettingBackgroundProviderID])
	m := strings.TrimSpace(cur[store.SettingBackgroundModel])
	if hasProv {
		p = strings.TrimSpace(provVal)
		// Clearing provider without specifying a model also clears the model.
		if p == "" && !hasModel {
			m = ""
			updates[store.SettingBackgroundModel] = ""
		}
	}
	if hasModel {
		m = strings.TrimSpace(modelVal)
		if m == "" && !hasProv {
			p = ""
			updates[store.SettingBackgroundProviderID] = ""
		}
	}
	if p == "" && m == "" {
		return nil
	}
	if p == "" || m == "" {
		return fmt.Errorf("后台模型的供应商和模型名必须同时设置，或同时留空以跟随对话模型")
	}
	return nil
}

// checkCompactionRatios rejects a patch that would leave the keep ratio at or above the
// compaction trigger, using the stored (or default) value for whichever one is not patched.
func (s *Server) checkCompactionRatios(ctx context.Context, updates map[string]string) error {
	compact, hasCompact := updates[store.SettingMemoryCompactRatio]
	keep, hasKeep := updates[store.SettingMemoryKeepRatio]
	if !hasCompact && !hasKeep {
		return nil
	}
	current := memory.LoadRatios(ctx, s.store)
	c := int(math.Round(current.Compact * 100))
	k := int(math.Round(current.Keep * 100))
	if hasCompact {
		c, _ = strconv.Atoi(compact)
	}
	if hasKeep {
		k, _ = strconv.Atoi(keep)
	}
	if k >= c {
		return fmt.Errorf("压缩后保留比例必须小于压缩触发比例")
	}
	return nil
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

func parseIntInRangeOr(raw string, minVal, maxVal, def int) int {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v < minVal || v > maxVal {
		return def
	}
	return v
}
