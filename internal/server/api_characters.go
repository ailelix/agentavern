package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
)

type characterListItem struct {
	ID        uint64   `json:"id"`
	Name      string   `json:"name"`
	Avatar    string   `json:"avatar"`
	Tags      []string `json:"tags"`
	IsMVU     bool     `json:"is_mvu"`
	ChatCount int64    `json:"chat_count"`
}

type cardScriptSummary struct {
	ID          uint64 `json:"id"`
	Name        string `json:"name"`
	Enabled     bool   `json:"enabled"`
	IsMVUBundle bool   `json:"is_mvu_bundle"`
	IsMVUZod    bool   `json:"is_mvu_zod"`
	IsERABundle bool   `json:"is_era_bundle"`
}

type stateTemplateSummary struct {
	FieldCount  int      `json:"field_count"`
	TupleCount  int      `json:"tuple_count"`
	ZodWarnings []string `json:"zod_warnings,omitempty"`
}

type characterDetail struct {
	ID                      uint64                `json:"id"`
	CreatedAt               time.Time             `json:"created_at"`
	UpdatedAt               time.Time             `json:"updated_at"`
	Name                    string                `json:"name"`
	Description             string                `json:"description"`
	Personality             string                `json:"personality"`
	Scenario                string                `json:"scenario"`
	FirstMes                string                `json:"first_mes"`
	AltGreetings            []string              `json:"alt_greetings"`
	MesExample              string                `json:"mes_example"`
	SystemPrompt            string                `json:"system_prompt"`
	PostHistoryInstructions string                `json:"post_history_instructions"`
	CreatorNotes            string                `json:"creator_notes"`
	Tags                    []string              `json:"tags"`
	Avatar                  string                `json:"avatar"`
	SourceFormat            string                `json:"source_format"`
	LorebookID              *uint64               `json:"lorebook_id"`
	FooterWidget            string                `json:"footer_widget"`
	Report                  model.ImportReport    `json:"report"`
	StateTemplate           *stateTemplateSummary `json:"state_template"`
	CardScripts             []cardScriptSummary   `json:"card_scripts"`
	Nickname                string                `json:"nickname"`
	Creator                 string                `json:"creator"`
	CharacterVersion        string                `json:"character_version"`
	GroupOnlyGreetings      []string              `json:"group_only_greetings"`
	Source                  []string              `json:"source"`
	Assets                  json.RawMessage       `json:"assets"`
	CreationDate            *int64                `json:"creation_date,omitempty"`
	ModificationDate        *int64                `json:"modification_date,omitempty"`
	SpecVersion             string                `json:"spec_version"`
}

func (s *Server) listCharacters(c *gin.Context) {
	ctx := c.Request.Context()
	chars, err := s.store.ListCharacters(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	counts, err := s.store.CountChatsByCharacter(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	items := make([]characterListItem, len(chars))
	for i, ch := range chars {
		tags := ch.Tags
		if tags == nil {
			tags = []string{}
		}
		items[i] = characterListItem{
			ID:        ch.ID,
			Name:      ch.Name,
			Avatar:    assetURL(ch.AvatarPath),
			Tags:      tags,
			IsMVU:     ch.Report.MVU != nil,
			ChatCount: counts[ch.ID],
		}
	}
	c.JSON(http.StatusOK, items)
}

func (s *Server) getCharacter(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	ch, err := s.store.GetCharacter(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	detail, err := s.buildCharacterDetail(ctx, ch)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (s *Server) buildCharacterDetail(ctx context.Context, ch *model.Character) (characterDetail, error) {
	scripts, err := s.store.ListCardScripts(ctx, ch.ID)
	if err != nil {
		return characterDetail{}, err
	}
	scriptViews := make([]cardScriptSummary, len(scripts))
	for i, sc := range scripts {
		scriptViews[i] = cardScriptSummary{
			ID:          sc.ID,
			Name:        sc.Name,
			Enabled:     sc.Enabled,
			IsMVUBundle: sc.IsMVUBundle,
			IsMVUZod:    sc.IsMVUZod,
			IsERABundle: sc.IsERABundle,
		}
	}

	var tplSummary *stateTemplateSummary
	tpl, err := s.store.GetStateTemplate(ctx, ch.ID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return characterDetail{}, err
	}
	if tpl != nil {
		fields, tuples := countSchemaStats(tpl.Schema.Root)
		tplSummary = &stateTemplateSummary{
			FieldCount:  fields,
			TupleCount:  tuples,
			ZodWarnings: collectZodWarnings(ch.Report),
		}
	}

	tags := ch.Tags
	if tags == nil {
		tags = []string{}
	}
	alts := ch.AltGreetings
	if alts == nil {
		alts = []string{}
	}
	groupGreetings := ch.GroupOnlyGreetings
	if groupGreetings == nil {
		groupGreetings = []string{}
	}
	sources := ch.SourceURLs
	if sources == nil {
		sources = []string{}
	}
	assetsRaw := json.RawMessage("[]")
	if trimmed := bytes.TrimSpace([]byte(ch.AssetsJSON)); len(trimmed) > 0 && json.Valid(trimmed) {
		assetsRaw = json.RawMessage(trimmed)
	}

	return characterDetail{
		ID:                      ch.ID,
		CreatedAt:               ch.CreatedAt,
		UpdatedAt:               ch.UpdatedAt,
		Name:                    ch.Name,
		Description:             ch.Description,
		Personality:             ch.Personality,
		Scenario:                ch.Scenario,
		FirstMes:                ch.FirstMes,
		AltGreetings:            alts,
		MesExample:              ch.MesExample,
		SystemPrompt:            ch.SystemPrompt,
		PostHistoryInstructions: ch.PostHistoryInstructions,
		CreatorNotes:            ch.CreatorNotes,
		Tags:                    tags,
		Avatar:                  assetURL(ch.AvatarPath),
		SourceFormat:            ch.SourceFormat,
		LorebookID:              ch.LorebookID,
		FooterWidget:            ch.FooterWidget,
		Report:                  ch.Report,
		StateTemplate:           tplSummary,
		CardScripts:             scriptViews,
		Nickname:                ch.Nickname,
		Creator:                 ch.Creator,
		CharacterVersion:        ch.CharacterVersion,
		GroupOnlyGreetings:      groupGreetings,
		Source:                  sources,
		Assets:                  assetsRaw,
		CreationDate:            ch.CreationDate,
		ModificationDate:        ch.ModificationDate,
		SpecVersion:             ch.SpecVersion,
	}, nil
}

func normalizeUnixSeconds(ts *int64) *int64 {
	if ts == nil {
		return nil
	}
	v := *ts
	if v > 1_000_000_000_000 {
		v /= 1000
	}
	return &v
}

func (s *Server) createCharacter(c *gin.Context) {
	var req struct {
		Name                    string          `json:"name"`
		Description             string          `json:"description"`
		Personality             string          `json:"personality"`
		Scenario                string          `json:"scenario"`
		FirstMes                string          `json:"first_mes"`
		AltGreetings            []string        `json:"alt_greetings"`
		MesExample              string          `json:"mes_example"`
		SystemPrompt            string          `json:"system_prompt"`
		PostHistoryInstructions string          `json:"post_history_instructions"`
		CreatorNotes            string          `json:"creator_notes"`
		Tags                    []string        `json:"tags"`
		Nickname                string          `json:"nickname"`
		Creator                 string          `json:"creator"`
		CharacterVersion        string          `json:"character_version"`
		GroupOnlyGreetings      []string        `json:"group_only_greetings"`
		Source                  []string        `json:"source"`
		Assets                  json.RawMessage `json:"assets"`
		CreationDate            *int64          `json:"creation_date"`
		ModificationDate        *int64          `json:"modification_date"`
		SpecVersion             string          `json:"spec_version"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "角色卡名称不能为空")
		return
	}
	var assetsJSON model.LongText
	if trimmed := bytes.TrimSpace(req.Assets); len(trimmed) > 0 && string(trimmed) != "null" {
		if !json.Valid(trimmed) {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "assets 不是合法 JSON")
			return
		}
		assetsJSON = model.LongText(trimmed)
	}
	now := time.Now().Unix()
	creationDate := normalizeUnixSeconds(req.CreationDate)
	if creationDate == nil {
		creationDate = &now
	}
	modDate := normalizeUnixSeconds(req.ModificationDate)
	if modDate == nil {
		modDate = &now
	}
	specVersion := strings.TrimSpace(req.SpecVersion)
	if specVersion == "" {
		specVersion = "3.0"
	}

	ch := &model.Character{
		Name:                    name,
		Description:             req.Description,
		Personality:             req.Personality,
		Scenario:                req.Scenario,
		FirstMes:                req.FirstMes,
		AltGreetings:            req.AltGreetings,
		MesExample:              req.MesExample,
		SystemPrompt:            req.SystemPrompt,
		PostHistoryInstructions: req.PostHistoryInstructions,
		CreatorNotes:            req.CreatorNotes,
		Tags:                    req.Tags,
		SourceFormat:            "api",
		Nickname:                req.Nickname,
		Creator:                 req.Creator,
		CharacterVersion:        req.CharacterVersion,
		GroupOnlyGreetings:      req.GroupOnlyGreetings,
		SourceURLs:              req.Source,
		AssetsJSON:              assetsJSON,
		CreationDate:            creationDate,
		ModificationDate:        modDate,
		SpecVersion:             specVersion,
	}
	ctx := c.Request.Context()
	if err := s.store.CreateCharacter(ctx, ch); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	detail, err := s.buildCharacterDetail(ctx, ch)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, detail)
}

func (s *Server) patchCharacter(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	rawBytes, err := c.GetRawData()
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "读取请求体失败")
		return
	}
	var rawKeys map[string]json.RawMessage
	if err := json.Unmarshal(rawBytes, &rawKeys); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	var req struct {
		Name                    *string   `json:"name"`
		Description             *string   `json:"description"`
		Personality             *string   `json:"personality"`
		Scenario                *string   `json:"scenario"`
		FirstMes                *string   `json:"first_mes"`
		AltGreetings            *[]string `json:"alt_greetings"`
		MesExample              *string   `json:"mes_example"`
		SystemPrompt            *string   `json:"system_prompt"`
		PostHistoryInstructions *string   `json:"post_history_instructions"`
		CreatorNotes            *string   `json:"creator_notes"`
		Tags                    *[]string `json:"tags"`
		LorebookID              *uint64   `json:"lorebook_id"`
	}
	if err := json.Unmarshal(rawBytes, &req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "角色卡名称不能为空")
		return
	}

	ctx := c.Request.Context()
	if _, err := s.store.GetCharacter(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	patch := store.CharacterPatch{
		Description:             req.Description,
		Personality:             req.Personality,
		Scenario:                req.Scenario,
		FirstMes:                req.FirstMes,
		AltGreetings:            req.AltGreetings,
		MesExample:              req.MesExample,
		SystemPrompt:            req.SystemPrompt,
		PostHistoryInstructions: req.PostHistoryInstructions,
		CreatorNotes:            req.CreatorNotes,
		Tags:                    req.Tags,
	}
	if req.Name != nil {
		v := strings.TrimSpace(*req.Name)
		patch.Name = &v
	}
	if isExplicitJSONNull(rawKeys, "lorebook_id") || (req.LorebookID != nil && *req.LorebookID == 0) {
		patch.ClearLorebookID = true
	} else if req.LorebookID != nil {
		if _, err := s.store.GetLorebook(ctx, *req.LorebookID); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
		patch.LorebookID = req.LorebookID
	}

	if err := s.store.UpdateCharacter(ctx, id, patch); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	ch, err := s.store.GetCharacter(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	detail, err := s.buildCharacterDetail(ctx, ch)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, detail)
}

const maxAvatarBytes = 10 << 20

func (s *Server) readAvatarUpload(c *gin.Context) (data []byte, ext string, ok bool) {
	fh, err := c.FormFile("file")
	if err != nil {
		fh, err = c.FormFile("avatar")
	}
	if err != nil || fh == nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请上传头像图片文件")
		return nil, "", false
	}
	f, err := fh.Open()
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "无法读取上传的文件")
		return nil, "", false
	}
	defer f.Close()

	data, err = io.ReadAll(io.LimitReader(f, maxAvatarBytes+1))
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "读取上传的文件失败")
		return nil, "", false
	}
	if len(data) == 0 {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "上传的图片文件为空")
		return nil, "", false
	}
	if len(data) > maxAvatarBytes {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "头像文件大小不能超过 10MB")
		return nil, "", false
	}

	ext = strings.ToLower(strings.TrimPrefix(filepath.Ext(fh.Filename), "."))
	switch ext {
	case "png", "jpg", "jpeg", "webp", "gif":
	default:
		ext, ok = sniffImageExt(data)
		if !ok {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "仅支持 png、jpg、webp 或 gif 格式的图片")
			return nil, "", false
		}
	}
	return data, ext, true
}

func (s *Server) putCharacterAvatar(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetCharacter(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if s.assets == nil {
		writeErr(c, http.StatusInternalServerError, CodeInternal, "资源存储未初始化")
		return
	}

	data, ext, ok := s.readAvatarUpload(c)
	if !ok {
		return
	}

	relPath, err := s.assets.Save("avatars", data, ext)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.UpdateCharacterAvatar(ctx, id, relPath); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"avatar":      assetURL(relPath),
		"avatar_path": relPath,
	})
}

func (s *Server) getCharacterStateTemplate(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetCharacter(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	tpl, err := s.store.GetStateTemplate(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeErr(c, http.StatusNotFound, CodeNotFound, "该角色卡没有状态模板")
		return
	}
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if tpl == nil || tpl.Schema.Root == nil {
		writeErr(c, http.StatusNotFound, CodeNotFound, "该角色卡没有状态模板")
		return
	}

	rawInit := strings.TrimSpace(string(tpl.Initial))
	if rawInit == "" || !json.Valid([]byte(rawInit)) {
		rawInit = "{}"
	}
	c.JSON(http.StatusOK, gin.H{
		"schema":  tpl.Schema,
		"initial": json.RawMessage(rawInit),
	})
}

func (s *Server) deleteCharacter(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetCharacter(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.DeleteCharacter(ctx, id); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func countSchemaStats(n *state.Node) (fields int, tuples int) {
	if n == nil {
		return 0, 0
	}
	if n.Described {
		tuples++
	}
	if n.Properties != nil {
		for _, child := range n.Properties {
			fields++
			cf, ct := countSchemaStats(child)
			fields += cf
			tuples += ct
		}
	}
	if n.Items != nil {
		cf, ct := countSchemaStats(n.Items)
		fields += cf
		tuples += ct
	}
	return fields, tuples
}

func collectZodWarnings(report model.ImportReport) []string {
	if report.MVU != nil && report.MVU.ZodApplied {
		return nil
	}
	var out []string
	for _, w := range report.Warnings {
		if strings.Contains(strings.ToLower(w), "zod") {
			out = append(out, w)
		}
	}
	if report.MVU != nil && len(report.MVU.ZodScripts) > 0 && len(out) == 0 {
		out = append(out, "检测到 MVU zod 脚本（"+strings.Join(report.MVU.ZodScripts, "、")+"），精确 schema 尚未解析，可在角色详情页重新解析")
	}
	return out
}
