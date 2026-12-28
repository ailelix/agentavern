package server

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/assets"
	"github.com/ailelix/AgenTavern/internal/chat"
	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/store"
)

const (
	CodeNotFound                 = "not_found"
	CodeBadRequest               = "bad_request"
	CodeConflict                 = "conflict"
	CodeBusy                     = "busy"
	CodeNoLiveGeneration         = "no_live_generation"
	CodeNoProfile                = "no_profile"
	CodeSwipeNotLast             = "swipe_not_last"
	CodeRegenerateNeedsAssistant = "regenerate_needs_assistant"
	CodeSkillExists              = "skill_exists"
	CodeUnauthorized             = "unauthorized"
	CodeInternal                 = "internal"
)

// ErrorResponse is the unified JSON error envelope returned by all API endpoints.
type ErrorResponse struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

func writeErr(c *gin.Context, status int, code, msg string) {
	c.AbortWithStatusJSON(status, ErrorResponse{
		Error: msg,
		Code:  code,
	})
}

func (s *Server) mapAndWriteErr(c *gin.Context, err error) {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, store.ErrMessageNotFound):
		writeErr(c, http.StatusNotFound, CodeNotFound, "请求的资源不存在")
	case errors.Is(err, chat.ErrBusy):
		writeErr(c, http.StatusConflict, CodeBusy, "当前聊天正在生成回复，请稍候")
	case errors.Is(err, chat.ErrNoProfile):
		writeErr(c, http.StatusConflict, CodeNoProfile, "尚未配置模型方案，请先添加并设为默认方案")
	case errors.Is(err, store.ErrKeyRequiredForURLChange):
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "修改端点地址或切换来源/站点/认证方式时必须重新填写凭据")
	case errors.Is(err, store.ErrProviderInUse):
		writeErr(c, http.StatusConflict, CodeConflict, "仍有模型方案在使用该供应商，无法删除")
	case errors.Is(err, store.ErrBranchConflict), errors.Is(err, store.ErrMemoryStale):
		writeErr(c, http.StatusConflict, CodeConflict, "聊天分支已发生变化，请刷新后重试")
	case errors.Is(err, store.ErrConflict):
		writeErr(c, http.StatusConflict, CodeConflict, "资源状态冲突，请刷新后重试")
	case errors.Is(err, store.ErrDeleteBuiltinPreset):
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "内置预设不能删除")
	case errors.Is(err, store.ErrNotBackgroundPreset):
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "只能重置后台预设")
	case errors.Is(err, chat.ErrCannotRegenerate):
		writeErr(c, http.StatusBadRequest, CodeRegenerateNeedsAssistant, "开场白不能重新生成，请切换 Swipe 选择其他开场白")
	case errors.Is(err, chat.ErrCannotPolish):
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "只能润色或修改 AI 回复消息")
	case errors.Is(err, importer.ErrUnknownFormat):
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "无法识别导入文件的格式")
	case errors.Is(err, assets.ErrInvalidPath):
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "非法的资源路径")
	default:
		s.log.Error("api error", "method", c.Request.Method, "path", c.Request.URL.Path, "err", err)
		writeErr(c, http.StatusInternalServerError, CodeInternal, "服务器内部错误")
	}
}
