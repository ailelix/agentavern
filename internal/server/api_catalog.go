package server

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/model"
)

type catalogStatusDTO struct {
	UpdatedAt *time.Time `json:"updated_at"`
	Count     int        `json:"count"`
}

func (s *Server) buildCatalogStatus() catalogStatusDTO {
	if s.catalog == nil {
		return catalogStatusDTO{}
	}
	var updatedAt *time.Time
	if ts := s.catalog.UpdatedAt(); !ts.IsZero() {
		updatedAt = &ts
	}
	return catalogStatusDTO{
		UpdatedAt: updatedAt,
		Count:     s.catalog.Count(),
	}
}

func (s *Server) getCatalogStatus(c *gin.Context) {
	c.JSON(http.StatusOK, s.buildCatalogStatus())
}

func (s *Server) refreshCatalog(c *gin.Context) {
	if s.catalog == nil {
		writeErr(c, http.StatusServiceUnavailable, CodeInternal, "模型目录服务未初始化")
		return
	}
	if err := s.catalog.Refresh(c.Request.Context()); err != nil {
		writeErr(c, http.StatusBadGateway, "catalog_refresh_failed", err.Error())
		return
	}
	status := s.buildCatalogStatus()
	c.JSON(http.StatusOK, gin.H{
		"ok":         true,
		"updated_at": status.UpdatedAt,
		"count":      status.Count,
	})
}

func (s *Server) searchCatalogModels(c *gin.Context) {
	if s.catalog == nil {
		c.JSON(http.StatusOK, []model.CatalogModel{})
		return
	}
	results := s.catalog.Search(c.Query("q"), 50)
	if results == nil {
		results = []model.CatalogModel{}
	}
	c.JSON(http.StatusOK, results)
}
