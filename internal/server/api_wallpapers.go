package server

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/store"
)

const maxWallpaperBytes = 10 << 20

type wallpaperDTO struct {
	Path string `json:"path"`
	URL  string `json:"url"`
}

func (s *Server) listWallpapers(c *gin.Context) {
	if s.assets == nil {
		writeErr(c, http.StatusInternalServerError, CodeInternal, "资源存储未初始化")
		return
	}
	paths, err := s.assets.List("wallpapers")
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	items := make([]wallpaperDTO, len(paths))
	for i, relPath := range paths {
		items[i] = wallpaperDTO{Path: relPath, URL: assetURL(relPath)}
	}
	c.JSON(http.StatusOK, items)
}

func sniffImageExt(data []byte) (string, bool) {
	switch http.DetectContentType(data) {
	case "image/png":
		return "png", true
	case "image/jpeg":
		return "jpg", true
	case "image/webp":
		return "webp", true
	case "image/gif":
		return "gif", true
	default:
		return "", false
	}
}

func (s *Server) postWallpaper(c *gin.Context) {
	if s.assets == nil {
		writeErr(c, http.StatusInternalServerError, CodeInternal, "资源存储未初始化")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxWallpaperBytes+(1<<20))

	fh, err := c.FormFile("file")
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "聊天背景大小不能超过 10MB")
			return
		}
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请上传名为 file 的图片文件")
		return
	}
	if fh.Size > maxWallpaperBytes {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "聊天背景大小不能超过 10MB")
		return
	}

	f, err := fh.Open()
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "无法读取上传的文件")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxWallpaperBytes+1))
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "读取上传的文件失败")
		return
	}
	if len(data) == 0 {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "上传的图片文件为空")
		return
	}
	if len(data) > maxWallpaperBytes {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "聊天背景大小不能超过 10MB")
		return
	}
	ext, ok := sniffImageExt(data)
	if !ok {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "仅支持 png、jpg、webp 或 gif 格式的图片")
		return
	}

	relPath, err := s.assets.Save("wallpapers", data, ext)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, wallpaperDTO{Path: relPath, URL: assetURL(relPath)})
}

func (s *Server) deleteWallpaper(c *gin.Context) {
	relPath := strings.TrimPrefix(c.Param("path"), "/")
	if !strings.HasPrefix(relPath, "wallpapers/") {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "只能删除 wallpapers 下的资源")
		return
	}
	if s.assets == nil {
		writeErr(c, http.StatusInternalServerError, CodeInternal, "资源存储未初始化")
		return
	}
	if err := s.assets.Delete(relPath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeErr(c, http.StatusNotFound, CodeNotFound, "聊天背景文件不存在")
			return
		}
		s.mapAndWriteErr(c, err)
		return
	}

	cleared := false
	ctx := c.Request.Context()
	raw, err := s.store.GetSetting(ctx, store.SettingAppearance)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		s.mapAndWriteErr(c, err)
		return
	}
	if err == nil {
		var appearance map[string]any
		if json.Unmarshal([]byte(raw), &appearance) == nil {
			if selected, ok := appearance["wallpaper"].(string); ok && selected == relPath {
				appearance["wallpaper"] = ""
				encoded, marshalErr := json.Marshal(appearance)
				if marshalErr != nil {
					s.mapAndWriteErr(c, marshalErr)
					return
				}
				if err := s.store.PutSetting(ctx, store.SettingAppearance, string(encoded)); err != nil {
					s.mapAndWriteErr(c, err)
					return
				}
				cleared = true
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "cleared": cleared})
}
