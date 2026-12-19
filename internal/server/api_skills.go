package server

import (
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/skill"
	"github.com/ailelix/AgenTavern/internal/store"
)

type skillDTO struct {
	ID          uint64    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	SourceURL   string    `json:"source_url"`
	Bytes       int       `json:"bytes"`
	Tokens      int       `json:"tokens"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	Content     string    `json:"content,omitempty"`
}

type skillCandidateDTO struct {
	Path        string `json:"path"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Bytes       int    `json:"bytes"`
	Error       string `json:"error,omitempty"`
}

func toSkillDTO(sk model.Skill, includeContent bool) skillDTO {
	content := string(sk.Content)
	dto := skillDTO{
		ID:          sk.ID,
		Name:        sk.Name,
		Description: sk.Description,
		SourceURL:   sk.SourceURL,
		Bytes:       len(content),
		Tokens:      memory.EstimateTokens(content),
		CreatedAt:   sk.CreatedAt,
		UpdatedAt:   sk.UpdatedAt,
	}
	if includeContent {
		dto.Content = content
	}
	return dto
}

func toSkillDTOs(skills []model.Skill) []skillDTO {
	out := make([]skillDTO, len(skills))
	for i, sk := range skills {
		out[i] = toSkillDTO(sk, false)
	}
	return out
}

func writeSkillError(c *gin.Context, err error) {
	if strings.HasPrefix(err.Error(), "下载失败：") {
		writeErr(c, http.StatusBadGateway, CodeInternal, err.Error())
		return
	}
	writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
}

func (s *Server) listSkills(c *gin.Context) {
	skills, err := s.store.ListSkillsWithContent(c.Request.Context())
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, toSkillDTOs(skills))
}

func (s *Server) getSkill(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	sk, err := s.store.GetSkill(c.Request.Context(), id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, toSkillDTO(*sk, true))
}

func (s *Server) installSkills(c *gin.Context) {
	ctx := c.Request.Context()
	replace := c.Query("replace") == "true"

	var (
		docs      []skill.Doc
		paths     []string
		sourceURL string
	)

	if strings.HasPrefix(strings.ToLower(c.ContentType()), "multipart/form-data") {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, skill.MaxDownloadBytes+(1<<20))
		fh, err := c.FormFile("file")
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeErr(c, http.StatusBadRequest, CodeBadRequest, "文件超过 20MB")
				return
			}
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "请上传 .md 或 .zip 文件")
			return
		}
		if fh.Size > skill.MaxDownloadBytes {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "文件超过 20MB")
			return
		}
		f, err := fh.Open()
		if err != nil {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "无法读取上传文件")
			return
		}
		defer func() { _ = f.Close() }()

		data, err := io.ReadAll(io.LimitReader(f, skill.MaxDownloadBytes+1))
		if err != nil {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "读取上传文件失败")
			return
		}
		if len(data) > skill.MaxDownloadBytes {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "文件超过 20MB")
			return
		}

		paths = c.PostFormArray("paths")
		ext := strings.ToLower(filepath.Ext(fh.Filename))
		switch ext {
		case ".zip":
			docs, err = skill.FromZip(data, "")
			if err != nil {
				writeSkillError(c, err)
				return
			}
		case ".md":
			base := strings.TrimSuffix(filepath.Base(fh.Filename), filepath.Ext(fh.Filename))
			fallback := base
			if strings.EqualFold(base, "SKILL") {
				fallback = ""
			}
			doc, err := skill.ParseMarkdown(data, fallback)
			if err != nil {
				writeSkillError(c, err)
				return
			}
			docs = []skill.Doc{doc}
		default:
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "仅支持 .md 或 .zip 文件")
			return
		}
	} else {
		var body struct {
			URL         string   `json:"url"`
			Paths       []string `json:"paths"`
			Name        string   `json:"name"`
			Description string   `json:"description"`
			Content     string   `json:"content"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求体格式不正确")
			return
		}
		if u := strings.TrimSpace(body.URL); u != "" {
			loaded, err := skill.Load(ctx, s.skillClient, u)
			if err != nil {
				writeSkillError(c, err)
				return
			}
			docs = loaded
			paths = body.Paths
			sourceURL = u
		} else {
			doc, err := skill.ParseMarkdown([]byte(body.Content), body.Name)
			if err != nil {
				writeSkillError(c, err)
				return
			}
			if n := strings.TrimSpace(body.Name); n != "" {
				doc.Name = n
			}
			if d := strings.TrimSpace(body.Description); d != "" {
				doc.Description = d
			}
			docs = []skill.Doc{doc}
		}
	}

	filteredPaths := make([]string, 0, len(paths))
	for _, p := range paths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			filteredPaths = append(filteredPaths, trimmed)
		}
	}

	if len(docs) > 1 && len(filteredPaths) == 0 {
		candidates := make([]skillCandidateDTO, len(docs))
		for i, d := range docs {
			candidates[i] = skillCandidateDTO{
				Path:        d.Path,
				Name:        d.Name,
				Description: d.Description,
				Bytes:       len(d.Content),
				Error:       d.Err,
			}
		}
		c.JSON(http.StatusOK, gin.H{"candidates": candidates})
		return
	}

	selected := docs
	if len(filteredPaths) > 0 {
		byPath := make(map[string]skill.Doc, len(docs))
		for _, d := range docs {
			byPath[d.Path] = d
		}
		selected = make([]skill.Doc, 0, len(filteredPaths))
		seen := make(map[string]bool, len(filteredPaths))
		for _, p := range filteredPaths {
			if seen[p] {
				continue
			}
			d, ok := byPath[p]
			if !ok {
				writeErr(c, http.StatusBadRequest, CodeBadRequest, "所选技能不存在："+p)
				return
			}
			if d.Err != "" {
				writeErr(c, http.StatusBadRequest, CodeBadRequest, p+"："+d.Err)
				return
			}
			seen[p] = true
			selected = append(selected, d)
		}
	}

	toSave := make([]model.Skill, len(selected))
	for i, d := range selected {
		toSave[i] = model.Skill{
			Name:        d.Name,
			Description: d.Description,
			Content:     model.LongText(d.Content),
			SourceURL:   sourceURL,
		}
	}

	saved, err := s.store.SaveSkills(ctx, toSave, replace)
	if err != nil {
		var taken *store.SkillNameTakenError
		if errors.As(err, &taken) {
			writeErr(c, http.StatusConflict, CodeSkillExists, taken.Error())
			return
		}
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"skills": toSkillDTOs(saved)})
}

func (s *Server) updateSkill(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var body struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Content     string `json:"content"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求体格式不正确")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "技能名称不能为空")
		return
	}
	content := strings.TrimSpace(body.Content)
	if content == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, skill.ErrEmptyContent.Error())
		return
	}
	if len(content) > skill.MaxContentBytes {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, (&skill.TooLargeError{Bytes: len(content)}).Error())
		return
	}
	sk := &model.Skill{
		ID:          id,
		Name:        name,
		Description: strings.TrimSpace(body.Description),
		Content:     model.LongText(content),
	}
	if err := s.store.UpdateSkill(c.Request.Context(), sk); err != nil {
		var taken *store.SkillNameTakenError
		if errors.As(err, &taken) {
			writeErr(c, http.StatusConflict, CodeSkillExists, taken.Error())
			return
		}
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, toSkillDTO(*sk, false))
}

func (s *Server) deleteSkill(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	if err := s.store.DeleteSkill(c.Request.Context(), id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) refreshSkill(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	sk, err := s.store.GetSkill(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	srcURL := strings.TrimSpace(sk.SourceURL)
	if srcURL == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "这个技能不是从网址导入的")
		return
	}
	docs, err := skill.Load(ctx, s.skillClient, srcURL)
	if err != nil {
		writeSkillError(c, err)
		return
	}
	var matched *skill.Doc
	for i := range docs {
		if docs[i].Err == "" && docs[i].Name == sk.Name {
			matched = &docs[i]
			break
		}
	}
	if matched == nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "来源里找不到名为 "+sk.Name+" 的技能")
		return
	}
	saved, err := s.store.SaveSkills(ctx, []model.Skill{{
		Name:        sk.Name,
		Description: matched.Description,
		Content:     model.LongText(matched.Content),
		SourceURL:   srcURL,
	}}, true)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, toSkillDTO(saved[0], false))
}

func (s *Server) getChatSkills(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetChat(ctx, chatID); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	skills, err := s.store.ChatSkills(ctx, chatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, toSkillDTOs(skills))
}

func (s *Server) putChatSkills(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var body struct {
		IDs []uint64 `json:"ids"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求体格式不正确")
		return
	}
	ctx := c.Request.Context()
	if err := s.store.SetChatSkills(ctx, chatID, body.IDs); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	skills, err := s.store.ChatSkills(ctx, chatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, toSkillDTOs(skills))
}
