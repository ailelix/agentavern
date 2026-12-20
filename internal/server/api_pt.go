package server

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/chat"
)

const maxPTRenderItems = 100

func (s *Server) registerPTRoutes(api *gin.RouterGroup) {
	api.POST("/chats/:id/render", s.renderChatPT)
}

func (s *Server) renderChatPT(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req chat.PTRenderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "无效的渲染请求参数")
		return
	}
	if len(req.Items) > maxPTRenderItems {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "单次渲染消息数量不能超过 100 条")
		return
	}
	resp, err := s.chat.RenderPT(c.Request.Context(), chatID, req)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}
