package server

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/assets"
	"github.com/ailelix/AgenTavern/internal/importer"
)

const maxImportBytes = 20 << 20 // 20 MiB

func parseUintParam(c *gin.Context, name string) (uint64, bool) {
	raw := strings.TrimSpace(c.Param(name))
	id, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || id == 0 {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "无效的资源 ID")
		return 0, false
	}
	return id, true
}

func (s *Server) importResource(c *gin.Context) {
	if s.importer == nil {
		writeErr(c, http.StatusInternalServerError, CodeInternal, "导入服务未初始化")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxImportBytes+(1<<20))

	fh, err := c.FormFile("file")
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "导入文件大小不能超过 20MB")
			return
		}
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请上传名为 file 的文件字段")
		return
	}
	if fh.Size > maxImportBytes {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "导入文件大小不能超过 20MB")
		return
	}

	f, err := fh.Open()
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "无法读取上传的文件")
		return
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxImportBytes+1))
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "读取上传文件失败")
		return
	}
	if len(data) > maxImportBytes {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "导入文件大小不能超过 20MB")
		return
	}

	res, err := s.importer.ImportFile(c.Request.Context(), fh.Filename, data)
	if err != nil {
		if errors.Is(err, importer.ErrUnknownFormat) {
			s.mapAndWriteErr(c, err)
			return
		}
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "导入失败："+err.Error())
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"kind":   res.Kind,
		"id":     res.ID,
		"report": res.Report,
	})
}

func (s *Server) getAsset(c *gin.Context) {
	if s.assets == nil {
		writeErr(c, http.StatusNotFound, CodeNotFound, "资源存储未初始化")
		return
	}
	rel := strings.TrimPrefix(c.Param("path"), "/")
	rc, err := s.assets.Open(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeErr(c, http.StatusNotFound, CodeNotFound, "资源文件不存在")
			return
		}
		s.mapAndWriteErr(c, err)
		return
	}
	defer rc.Close()

	ct := mime.TypeByExtension(path.Ext(rel))
	var reader io.Reader = rc
	if ct == "" {
		buf := make([]byte, 512)
		n, readErr := io.ReadFull(rc, buf)
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			s.mapAndWriteErr(c, readErr)
			return
		}
		ct = http.DetectContentType(buf[:n])
		reader = io.MultiReader(bytes.NewReader(buf[:n]), rc)
	}

	c.Header("Content-Type", ct)
	c.Header("Cache-Control", "public, max-age=31536000, immutable")
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, reader)
}

func assetURL(relPath string) string {
	if relPath == "" {
		return ""
	}
	return "/api/assets/" + strings.TrimPrefix(relPath, "/")
}

var _ = assets.ErrInvalidPath
