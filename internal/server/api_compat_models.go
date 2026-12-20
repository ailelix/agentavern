package server

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/llm"
)

func (s *Server) registerCompatModelsRoutes(api *gin.RouterGroup) {
	api.POST("/compat/models", s.listCompatModels)
}

type compatModelsRequest struct {
	APIURL string `json:"apiurl"`
	Key    string `json:"key"`
}

func (s *Server) listCompatModels(c *gin.Context) {
	var req compatModelsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数无效")
		return
	}

	models, err := llm.FetchCustomModelList(c.Request.Context(), req.APIURL, req.Key)
	if err != nil {
		secrets := append([]string{req.Key}, llm.URLSecrets(req.APIURL)...)
		msg := llm.SanitizeString(err.Error(), secrets...)
		if errors.Is(err, llm.ErrInvalidCustomAPI) || errors.Is(err, llm.ErrCustomAPIBlockedURL) {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, msg)
			return
		}
		writeErr(c, http.StatusBadGateway, "upstream_error", msg)
		return
	}

	c.JSON(http.StatusOK, gin.H{"models": models})
}
