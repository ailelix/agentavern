package server

import (
	"context"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func isValidProvider(p string) bool {
	switch p {
	case "openai_chat", "openai_responses", "anthropic", "gemini":
		return true
	default:
		return false
	}
}

func (s *Server) listConnections(c *gin.Context) {
	views, err := s.store.ListConnections(c.Request.Context())
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, views)
}

func (s *Server) createConnection(c *gin.Context) {
	var req struct {
		Name     string         `json:"name"`
		Provider string         `json:"provider"`
		BaseURL  string         `json:"base_url"`
		APIKey   string         `json:"api_key"`
		Model    string         `json:"model"`
		Params   map[string]any `json:"params"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	modelName := strings.TrimSpace(req.Model)
	if name == "" || modelName == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "连接名称和模型名称不能为空")
		return
	}
	if !isValidProvider(req.Provider) {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "不支持的接口类型，请选择 openai_chat、openai_responses、anthropic 或 gemini")
		return
	}

	params, err := validateConnectionParams(req.Params)
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}

	conn := &model.Connection{
		Name:     name,
		Provider: req.Provider,
		BaseURL:  strings.TrimSpace(req.BaseURL),
		APIKey:   req.APIKey,
		Model:    modelName,
		Params:   params,
	}
	ctx := c.Request.Context()
	if err := s.store.CreateConnection(ctx, conn); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	view, err := s.store.GetConnection(ctx, conn.ID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, view)
}

func (s *Server) patchConnection(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Name     *string         `json:"name"`
		Provider *string         `json:"provider"`
		BaseURL  *string         `json:"base_url"`
		APIKey   *string         `json:"api_key"`
		Model    *string         `json:"model"`
		Params   *map[string]any `json:"params"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "连接名称不能为空")
		return
	}
	if req.Model != nil && strings.TrimSpace(*req.Model) == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "模型名称不能为空")
		return
	}
	if req.Provider != nil && !isValidProvider(*req.Provider) {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "不支持的接口类型")
		return
	}

	patch := store.ConnectionPatch{
		Provider: req.Provider,
	}
	if req.Name != nil {
		v := strings.TrimSpace(*req.Name)
		patch.Name = &v
	}
	if req.Model != nil {
		v := strings.TrimSpace(*req.Model)
		patch.Model = &v
	}
	if req.BaseURL != nil {
		v := strings.TrimSpace(*req.BaseURL)
		patch.BaseURL = &v
	}
	// Empty APIKey means "keep existing key" unless BaseURL changed (store enforces ErrKeyRequiredForURLChange).
	if req.APIKey != nil && *req.APIKey != "" {
		patch.APIKey = req.APIKey
	}
	if req.Params != nil {
		cleaned, err := validateConnectionParams(*req.Params)
		if err != nil {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
			return
		}
		patch.Params = &cleaned
	}

	ctx := c.Request.Context()
	if err := s.store.UpdateConnection(ctx, id, patch); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	view, err := s.store.GetConnection(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (s *Server) deleteConnection(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetConnection(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.DeleteConnection(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	idStr := strconv.FormatUint(id, 10)
	for _, k := range []string{store.SettingMainConnection, store.SettingBackgroundConnection} {
		if cur, err := s.store.GetSetting(ctx, k); err == nil && strings.TrimSpace(cur) == idStr {
			_ = s.store.PutSetting(ctx, k, "")
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) testConnection(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	conn, err := s.store.ConnectionWithKey(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	// Copy connection and cap max_output_tokens=8 without mutating stored params.
	cloned := *conn
	cloned.Params = make(map[string]any, len(conn.Params)+1)
	if conn.Params != nil {
		maps.Copy(cloned.Params, conn.Params)
	}
	cloned.Params["max_output_tokens"] = 8

	testCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	start := time.Now()
	req := llm.Request{
		Messages: []llm.Message{
			{Role: "user", Parts: []llm.Part{{Text: "回复 OK"}}},
		},
	}
	ch, err := llm.Stream(testCtx, &cloned, req)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"ok":         false,
			"latency_ms": time.Since(start).Milliseconds(),
			"error":      sanitizeSecretText(err.Error(), conn.APIKey),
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
			"error":      sanitizeSecretText(streamErr.Error(), conn.APIKey),
		})
		return
	}
	if !gotDone {
		c.JSON(http.StatusOK, gin.H{
			"ok":         false,
			"latency_ms": latency,
			"error":      "连接测试未收到完整响应",
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":         true,
		"latency_ms": latency,
		"error":      "",
	})
}

func validateConnectionParams(in map[string]any) (map[string]any, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make(map[string]any)
	for k, v := range in {
		if v == nil {
			continue
		}
		switch k {
		case "temperature":
			f, ok := toFloat(v)
			if !ok || f < 0 || f > 2 {
				return nil, errBadParam("temperature 必须在 0 到 2 之间")
			}
			out[k] = f
		case "top_p":
			f, ok := toFloat(v)
			if !ok || f <= 0 || f > 1 {
				return nil, errBadParam("top_p 必须在 (0, 1] 之间")
			}
			out[k] = f
		case "max_output_tokens":
			n, ok := toInt(v)
			if !ok || n <= 0 {
				return nil, errBadParam("max_output_tokens 必须为正整数")
			}
			out[k] = n
		case "dialect":
			d, ok := v.(string)
			if !ok || (d != "" && d != "deepseek") {
				return nil, errBadParam("dialect 只能为空或 deepseek")
			}
			if d != "" {
				out[k] = d
			}
		default:
			return nil, errBadParam("不支持的连接参数: " + k)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

type paramError string

func (e paramError) Error() string { return string(e) }

func errBadParam(msg string) error { return paramError(msg) }

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	default:
		return 0, false
	}
}

func toInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		if x != float64(int(x)) {
			return 0, false
		}
		return int(x), true
	default:
		return 0, false
	}
}

func sanitizeSecretText(msg, secret string) string {
	if secret != "" && strings.Contains(msg, secret) {
		msg = strings.ReplaceAll(msg, secret, "[REDACTED]")
	}
	return msg
}
