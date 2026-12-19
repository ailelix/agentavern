package server

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/assets"
)

const (
	compatFilesDirName       = "tavern-files"
	maxCompatFilenameLen     = 255
	maxCompatFileBytes       = 10 << 20  // 10 MiB
	maxCompatFilesTotalBytes = 100 << 20 // 100 MiB
	// JSON body ceiling for PUT /api/compat/files: base64 of 10 MiB is ~13.33 MiB,
	// plus optional data URL prefix, filename, and JSON envelope.
	maxCompatFileRequestBytes = 16 << 20 // 16 MiB
)

var (
	errInvalidCompatFilename = errors.New("invalid compat filename")
	errCompatFileTooLarge    = errors.New("compat file exceeds single-file limit")
	errCompatQuotaExceeded   = errors.New("compat files directory quota exceeded")

	compatFilesMu sync.Mutex

	safeInlineImageTypes = map[string]bool{
		"image/png":  true,
		"image/jpeg": true,
		"image/webp": true,
		"image/gif":  true,
	}

	compatExtMIMETypes = map[string]string{
		".png":  "image/png",
		".jpg":  "image/jpeg",
		".jpeg": "image/jpeg",
		".webp": "image/webp",
		".gif":  "image/gif",
		".svg":  "image/svg+xml",
		".html": "text/html; charset=utf-8",
		".htm":  "text/html; charset=utf-8",
	}
)

type putCompatFileRequest struct {
	Filename string `json:"filename"`
	Base64   string `json:"base64"`
}

func (s *Server) registerCompatFileRoutes(api *gin.RouterGroup) {
	api.PUT("/compat/files", s.putCompatFile)
	api.GET("/compat/files", s.getCompatFile)
	api.DELETE("/compat/files", s.deleteCompatFile)
}

func (s *Server) putCompatFile(c *gin.Context) {
	root, err := s.compatFilesRoot()
	if err != nil {
		s.log.Error("compat files root unavailable", "err", err)
		writeErr(c, http.StatusInternalServerError, CodeInternal, "受限文件存储未初始化")
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxCompatFileRequestBytes)
	var req putCompatFileRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(c, http.StatusRequestEntityTooLarge, CodeBadRequest, "单文件大小不能超过 10MB")
			return
		}
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "无效的请求体")
		return
	}

	cleanName, err := validateCompatFilename(req.Filename)
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "非法的文件名")
		return
	}

	data, err := decodeCompatBase64(req.Base64)
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "无效的 base64 文件内容")
		return
	}
	if int64(len(data)) > maxCompatFileBytes {
		writeErr(c, http.StatusRequestEntityTooLarge, CodeBadRequest, "单文件大小不能超过 10MB")
		return
	}

	if err := writeCompatFile(root, cleanName, data); err != nil {
		switch {
		case errors.Is(err, errInvalidCompatFilename):
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "非法的文件名")
		case errors.Is(err, errCompatFileTooLarge):
			writeErr(c, http.StatusRequestEntityTooLarge, CodeBadRequest, "单文件大小不能超过 10MB")
		case errors.Is(err, errCompatQuotaExceeded):
			writeErr(c, http.StatusRequestEntityTooLarge, CodeBadRequest, "文件存储总配额不能超过 100MB")
		default:
			var pathErr *os.PathError
			if errors.As(err, &pathErr) {
				writeErr(c, http.StatusBadRequest, CodeBadRequest, "无法写入目标文件路径")
				return
			}
			s.log.Error("write compat file failed", "filename", cleanName, "err", err)
			writeErr(c, http.StatusInternalServerError, CodeInternal, "保存文件失败")
		}
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"url": "/api/compat/files?filename=" + url.QueryEscape(cleanName),
	})
}

func (s *Server) getCompatFile(c *gin.Context) {
	root, err := s.compatFilesRoot()
	if err != nil {
		s.log.Error("compat files root unavailable", "err", err)
		writeErr(c, http.StatusInternalServerError, CodeInternal, "受限文件存储未初始化")
		return
	}

	cleanName, fullPath, err := resolveCompatFilePath(root, c.Query("filename"))
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "非法的文件名")
		return
	}

	info, err := os.Lstat(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeErr(c, http.StatusNotFound, CodeNotFound, "文件不存在")
			return
		}
		s.log.Error("stat compat file failed", "filename", cleanName, "err", err)
		writeErr(c, http.StatusInternalServerError, CodeInternal, "读取文件失败")
		return
	}
	if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "非法的文件名")
		return
	}

	f, err := os.Open(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeErr(c, http.StatusNotFound, CodeNotFound, "文件不存在")
			return
		}
		s.log.Error("open compat file failed", "filename", cleanName, "err", err)
		writeErr(c, http.StatusInternalServerError, CodeInternal, "读取文件失败")
		return
	}
	defer f.Close()

	head := make([]byte, 512)
	n, readErr := io.ReadFull(f, head)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		s.log.Error("read compat file header failed", "filename", cleanName, "err", readErr)
		writeErr(c, http.StatusInternalServerError, CodeInternal, "读取文件失败")
		return
	}
	head = head[:n]

	ct, allowInline := detectCompatContentType(cleanName, head)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "sandbox")
	c.Header("Cache-Control", "private, no-cache")
	c.Header("Content-Type", ct)
	c.Header("Content-Length", strconv.FormatInt(info.Size(), 10))
	if !allowInline {
		disp := mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(cleanName)})
		c.Header("Content-Disposition", disp)
	}

	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, io.MultiReader(bytes.NewReader(head), f))
}

func (s *Server) deleteCompatFile(c *gin.Context) {
	root, err := s.compatFilesRoot()
	if err != nil {
		s.log.Error("compat files root unavailable", "err", err)
		writeErr(c, http.StatusInternalServerError, CodeInternal, "受限文件存储未初始化")
		return
	}

	cleanName, fullPath, err := resolveCompatFilePath(root, c.Query("filename"))
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "非法的文件名")
		return
	}

	compatFilesMu.Lock()
	defer compatFilesMu.Unlock()

	if err := rejectSymlinkComponents(root, cleanName); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "非法的文件名")
		return
	}

	info, err := os.Lstat(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeErr(c, http.StatusNotFound, CodeNotFound, "文件不存在")
			return
		}
		s.log.Error("stat compat file failed", "filename", cleanName, "err", err)
		writeErr(c, http.StatusInternalServerError, CodeInternal, "删除文件失败")
		return
	}
	if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "非法的文件名")
		return
	}

	if err := os.Remove(fullPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeErr(c, http.StatusNotFound, CodeNotFound, "文件不存在")
			return
		}
		s.log.Error("remove compat file failed", "filename", cleanName, "err", err)
		writeErr(c, http.StatusInternalServerError, CodeInternal, "删除文件失败")
		return
	}

	pruneEmptyCompatDirs(root, filepath.Dir(fullPath))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) compatFilesRoot() (string, error) {
	assetsRoot, err := assetsRootDir(s.assets)
	if err != nil {
		return "", err
	}
	cleanAssets, err := filepath.Abs(assetsRoot)
	if err != nil {
		return "", fmt.Errorf("resolve assets root: %w", err)
	}
	cleanAssets = filepath.Clean(cleanAssets)
	root := filepath.Clean(filepath.Join(filepath.Dir(cleanAssets), compatFilesDirName))
	if root == cleanAssets {
		return "", errors.New("compat files root must differ from assets root")
	}
	if rel, err := filepath.Rel(cleanAssets, root); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("compat files root must not be inside assets root")
	}
	return root, nil
}

// assetsRootDir reads the unexported root directory from *assets.Store without
// modifying internal/assets. Replace with assets.Store.Dir() when that package
// is open for edits.
func assetsRootDir(a *assets.Store) (string, error) {
	if a == nil {
		return "", errors.New("assets store is nil")
	}
	v := reflect.ValueOf(a)
	if v.Kind() != reflect.Ptr || v.IsNil() {
		return "", errors.New("assets store is nil")
	}
	f := v.Elem().FieldByName("dir")
	if !f.IsValid() || f.Kind() != reflect.String || f.String() == "" {
		return "", errors.New("assets store root directory unavailable")
	}
	return f.String(), nil
}

func validateCompatFilename(name string) (string, error) {
	if len(name) == 0 || len(name) > maxCompatFilenameLen {
		return "", errInvalidCompatFilename
	}
	if strings.ContainsRune(name, '\\') || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return "", errInvalidCompatFilename
	}
	parts := strings.Split(name, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", errInvalidCompatFilename
		}
		for i := 0; i < len(seg); i++ {
			b := seg[i]
			isAlpha := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
			isDigit := b >= '0' && b <= '9'
			isPunct := b == '.' || b == '_' || b == '-'
			if !isAlpha && !isDigit && !isPunct {
				return "", errInvalidCompatFilename
			}
		}
	}
	return name, nil
}

func resolveCompatFilePath(root, rawName string) (string, string, error) {
	cleanName, err := validateCompatFilename(rawName)
	if err != nil {
		return "", "", err
	}
	fullPath := filepath.Clean(filepath.Join(root, filepath.FromSlash(cleanName)))
	rel, err := filepath.Rel(root, fullPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", "", errInvalidCompatFilename
	}
	if err := rejectSymlinkComponents(root, cleanName); err != nil {
		return "", "", err
	}
	return cleanName, fullPath, nil
}

func rejectSymlinkComponents(root, cleanName string) error {
	cur := root
	for _, seg := range strings.Split(cleanName, "/") {
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errInvalidCompatFilename
		}
	}
	return nil
}

func decodeCompatBase64(input string) ([]byte, error) {
	raw := strings.TrimSpace(input)
	if strings.HasPrefix(strings.ToLower(raw), "data:") {
		comma := strings.IndexByte(raw, ',')
		if comma < 0 || !strings.HasSuffix(strings.ToLower(raw[:comma]), ";base64") {
			return nil, errors.New("only base64 data URLs are supported")
		}
		raw = raw[comma+1:]
	}
	return base64.StdEncoding.DecodeString(raw)
}

func writeCompatFile(root, cleanName string, data []byte) error {
	if int64(len(data)) > maxCompatFileBytes {
		return errCompatFileTooLarge
	}

	compatFilesMu.Lock()
	defer compatFilesMu.Unlock()

	_, fullPath, err := resolveCompatFilePath(root, cleanName)
	if err != nil {
		return err
	}

	var existingSize int64
	if info, err := os.Lstat(fullPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
			return errInvalidCompatFilename
		}
		existingSize = info.Size()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	totalSize, err := compatDirUsage(root)
	if err != nil {
		return err
	}
	if totalSize-existingSize+int64(len(data)) > maxCompatFilesTotalBytes {
		return errCompatQuotaExceeded
	}

	dir := filepath.Dir(fullPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, fullPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func compatDirUsage(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 || strings.HasPrefix(d.Name(), ".tmp-") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	return total, err
}

func pruneEmptyCompatDirs(root, dir string) {
	root = filepath.Clean(root)
	for {
		dir = filepath.Clean(dir)
		if dir == root {
			return
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return
		}
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

func detectCompatContentType(cleanName string, head []byte) (contentType string, allowInline bool) {
	ext := strings.ToLower(path.Ext(cleanName))
	extType := compatExtMIMETypes[ext]
	if extType == "" {
		extType = mime.TypeByExtension(ext)
	}
	sniffedType := http.DetectContentType(head)

	if extType != "" {
		contentType = extType
	} else {
		contentType = sniffedType
	}

	respMedia, _, err1 := mime.ParseMediaType(contentType)
	sniffMedia, _, err2 := mime.ParseMediaType(sniffedType)
	allowInline = err1 == nil && err2 == nil &&
		safeInlineImageTypes[strings.ToLower(respMedia)] &&
		safeInlineImageTypes[strings.ToLower(sniffMedia)]
	return contentType, allowInline
}
