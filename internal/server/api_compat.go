package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ailelix/AgenTavern/internal/chat"
	"github.com/ailelix/AgenTavern/internal/era"
	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
)

func parseVariableTarget(c *gin.Context) (scope string, ownerID uint64, scopeKey string, ok bool) {
	scope = strings.TrimSpace(c.Query("scope"))
	rawOwner := strings.TrimSpace(c.Query("owner"))
	scopeKey = strings.TrimSpace(c.Query("key"))
	if len(scopeKey) > 191 {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "key 长度不能超过 191 字节")
		return "", 0, "", false
	}

	parseOptionalOwner := func() (uint64, bool) {
		if rawOwner == "" {
			return 0, true
		}
		id, err := strconv.ParseUint(rawOwner, 10, 64)
		if err != nil {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "无效的 owner 参数")
			return 0, false
		}
		return id, true
	}

	switch scope {
	case "global":
		id, valid := parseOptionalOwner()
		if !valid {
			return "", 0, "", false
		}
		return scope, id, scopeKey, true
	case "character", "chat", "preset":
		id, err := strconv.ParseUint(rawOwner, 10, 64)
		if err != nil || id == 0 {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "character/chat/preset 作用域必须提供有效的 owner ID")
			return "", 0, "", false
		}
		return scope, id, scopeKey, true
	case "extension", "script":
		if scopeKey == "" {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "extension/script 作用域必须提供非空的 key 参数")
			return "", 0, "", false
		}
		id, valid := parseOptionalOwner()
		if !valid {
			return "", 0, "", false
		}
		return scope, id, scopeKey, true
	default:
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "scope 只能为 global、character、chat、preset、extension 或 script")
		return "", 0, "", false
	}
}

func parseExpectedRevision(c *gin.Context) (*int64, bool) {
	if raw := strings.TrimSpace(c.Query("expected_revision")); raw != "" {
		rev, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || rev < 0 {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "expected_revision 必须是非负整数")
			return nil, false
		}
		return &rev, true
	}
	if ifMatch := strings.TrimSpace(c.GetHeader("If-Match")); ifMatch != "" && ifMatch != "*" {
		clean := strings.TrimPrefix(ifMatch, "W/")
		clean = strings.Trim(strings.TrimSpace(clean), "\"")
		rev, err := strconv.ParseInt(clean, 10, 64)
		if err != nil || rev < 0 {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "If-Match 必须是非负整数版本号")
			return nil, false
		}
		return &rev, true
	}
	return nil, true
}

func readJSONObjectBody(c *gin.Context) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 4<<20))
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "读取请求体失败")
		return nil, false
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "变量请求体必须是 JSON 对象")
		return nil, false
	}
	var check map[string]any
	if err := json.Unmarshal(trimmed, &check); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON 对象")
		return nil, false
	}
	return trimmed, true
}

func (s *Server) getVariables(c *gin.Context) {
	scope, ownerID, scopeKey, ok := parseVariableTarget(c)
	if !ok {
		return
	}
	raw, rev, err := s.store.GetScopedVariables(c.Request.Context(), scope, ownerID, scopeKey)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.Header("X-Variable-Revision", strconv.FormatInt(rev, 10))
	c.Data(http.StatusOK, "application/json; charset=utf-8", raw)
}

func (s *Server) putVariables(c *gin.Context) {
	scope, ownerID, scopeKey, ok := parseVariableTarget(c)
	if !ok {
		return
	}
	expectedRev, ok := parseExpectedRevision(c)
	if !ok {
		return
	}
	trimmed, ok := readJSONObjectBody(c)
	if !ok {
		return
	}
	newRev, err := s.store.PutScopedVariables(c.Request.Context(), scope, ownerID, scopeKey, json.RawMessage(trimmed), expectedRev)
	if err != nil {
		if errors.Is(err, store.ErrRevisionConflict) {
			if _, curRev, gErr := s.store.GetScopedVariables(c.Request.Context(), scope, ownerID, scopeKey); gErr == nil {
				c.Header("X-Variable-Revision", strconv.FormatInt(curRev, 10))
			}
			writeErr(c, http.StatusConflict, CodeConflict, "变量版本冲突，请重新加载后重试")
			return
		}
		s.mapAndWriteErr(c, err)
		return
	}
	switch scope {
	case "chat":
		chat.InvalidatePTRenderCache(ownerID)
	case "global", "character":
		chat.InvalidateAllPTRenderCache()
	}
	c.Header("X-Variable-Revision", strconv.FormatInt(newRev, 10))
	c.Data(http.StatusOK, "application/json; charset=utf-8", trimmed)
}

func (s *Server) getMessageCompatVars(c *gin.Context) {
	msgID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	raw, err := s.store.GetMessageCompatVars(c.Request.Context(), msgID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", raw)
}

func (s *Server) putMessageCompatVars(c *gin.Context) {
	msgID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	trimmed, ok := readJSONObjectBody(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	msg, err := s.store.GetMessage(ctx, msgID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.PutMessageCompatVars(ctx, msgID, json.RawMessage(trimmed)); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	chat.InvalidatePTRenderCache(msg.ChatID)
	c.Data(http.StatusOK, "application/json; charset=utf-8", trimmed)
}

func (s *Server) getMessageRawState(c *gin.Context) {
	msgID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	msg, err := s.store.GetMessage(ctx, msgID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	var schema *state.Schema
	if ss, err := s.store.GetStateSchema(ctx, msg.ChatID); err == nil && ss != nil && ss.Schema.Root != nil {
		sc := ss.Schema
		schema = &sc
	} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		s.mapAndWriteErr(c, err)
		return
	}

	branch, err := s.store.Branch(ctx, msg.ID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	var snapID *uint64
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].StateSnapshotID != nil {
			id := *branch[i].StateSnapshotID
			snapID = &id
			break
		}
	}

	if snapID == nil {
		c.JSON(http.StatusOK, gin.H{
			"data":   state.NewObject(),
			"schema": schema,
		})
		return
	}

	snap, err := s.store.GetSnapshotByID(ctx, *snapID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	parsed, err := state.ParseJSON([]byte(snap.Data))
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"data":   parsed,
		"schema": schema,
	})
}

func (s *Server) putMessageRawState(c *gin.Context) {
	msgID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Data json.RawMessage `json:"data"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(bytes.TrimSpace(req.Data)) == 0 {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "必须提供 data 对象")
		return
	}
	parsed, err := state.ParseJSON(req.Data)
	if err != nil || parsed.Kind != state.KindObject {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "data 必须是合法 JSON 对象")
		return
	}

	ctx := c.Request.Context()
	msg, err := s.store.GetMessage(ctx, msgID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	// Merge newly introduced paths into chat StateSchema without clobbering existing metadata.
	var existingSchema state.Schema
	if ss, err := s.store.GetStateSchema(ctx, msg.ChatID); err == nil && ss != nil {
		existingSchema = ss.Schema
	} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		s.mapAndWriteErr(c, err)
		return
	}
	mergedSchema := state.MergeInferred(existingSchema, parsed)
	if err := s.store.SaveStateSchema(ctx, &model.StateSchema{
		ChatID: msg.ChatID,
		Schema: mergedSchema,
	}); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	encoded, err := json.Marshal(parsed)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	// Copy-on-write snapshot semantics: only overwrite if owned exclusively by this message.
	overwriteInPlace := false
	if msg.StateSnapshotID != nil {
		if snap, err := s.store.GetSnapshotByID(ctx, *msg.StateSnapshotID); err == nil && snap.MessageID == msg.ID {
			if refs, cErr := s.store.CountSnapshotRefs(ctx, msg.ChatID, snap.ID); cErr == nil && refs <= 1 {
				overwriteInPlace = true
			}
		}
	}

	if overwriteInPlace {
		if err := s.store.UpdateSnapshot(ctx, *msg.StateSnapshotID, model.LongText(encoded)); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
	} else {
		newSnap := &model.StateSnapshot{
			ChatID:    msg.ChatID,
			MessageID: msg.ID,
			Data:      model.LongText(encoded),
		}
		if err := s.store.SaveSnapshot(ctx, newSnap); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
		if err := s.store.UpdateMessageSnapshot(ctx, msg.ID, &newSnap.ID); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
	}

	chat.InvalidatePTRenderCache(msg.ChatID)
	c.JSON(http.StatusOK, gin.H{
		"data":   parsed,
		"schema": mergedSchema,
	})
}

func (s *Server) appendChatMessage(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Role         string          `json:"role"`
		Content      string          `json:"content"`
		CompatVars   json.RawMessage `json:"compat_vars"`
		IsHidden     bool            `json:"is_hidden"`
		Extra        json.RawMessage `json:"extra"`
		InsertAt     *int            `json:"insert_at"`
		InsertBefore *int            `json:"insert_before"`
		LeafID       *uint64         `json:"leaf_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	compatVars, ok := validateOptionalJSONObject(req.CompatVars)
	if !ok {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "compat_vars 必须是合法 JSON 对象")
		return
	}
	extra, ok := validateOptionalJSONObject(req.Extra)
	if !ok {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "extra 必须是合法 JSON 对象")
		return
	}
	role := strings.TrimSpace(req.Role)
	if role != "user" && role != "assistant" && role != "system" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "role 只能为 user、assistant 或 system")
		return
	}
	if req.InsertAt != nil && req.InsertBefore != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "insert_at 和 insert_before 不能同时指定")
		return
	}

	ctx := c.Request.Context()
	if req.InsertAt != nil || req.InsertBefore != nil {
		if req.LeafID == nil || *req.LeafID == 0 {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "插入楼层时必须提供 leaf_id")
			return
		}
		targetFloor := 0
		if req.InsertAt != nil {
			targetFloor = *req.InsertAt
		} else {
			targetFloor = *req.InsertBefore
		}
		msg := &model.Message{
			ChatID:     chatID,
			Role:       role,
			Content:    model.LongText(req.Content),
			Status:     "committed",
			CompatVars: compatVars,
			IsHidden:   req.IsHidden,
			Extra:      extra,
		}
		created, err := s.store.InsertMessageAt(ctx, chatID, *req.LeafID, targetFloor, msg)
		if err != nil {
			if errors.Is(err, store.ErrBranchConflict) || errors.Is(err, gorm.ErrRecordNotFound) {
				s.mapAndWriteErr(c, err)
				return
			}
			if strings.Contains(err.Error(), "out of range") {
				writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
				return
			}
			s.mapAndWriteErr(c, err)
			return
		}
		s.scheduleCompactionIfNeeded(ctx, chatID)
		dto, err := s.buildSingleMessageDTO(ctx, chatID, *created)
		if err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
		c.JSON(http.StatusCreated, dto)
		return
	}

	ch, err := s.store.GetChat(ctx, chatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	var snapID *uint64
	if ch.CurrentLeafID != nil {
		branch, err := s.store.Branch(ctx, *ch.CurrentLeafID)
		if err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
		for i := len(branch) - 1; i >= 0; i-- {
			if branch[i].StateSnapshotID != nil {
				id := *branch[i].StateSnapshotID
				snapID = &id
				break
			}
		}
	}

	msg := &model.Message{
		ChatID:          ch.ID,
		ParentID:        ch.CurrentLeafID,
		Role:            role,
		Content:         model.LongText(req.Content),
		Status:          "committed",
		CompatVars:      compatVars,
		StateSnapshotID: snapID,
		IsHidden:        req.IsHidden,
		Extra:           extra,
	}
	if err := s.store.AppendMessage(ctx, msg); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	dto, err := s.buildSingleMessageDTO(ctx, ch.ID, *msg)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, dto)
}

func (s *Server) spliceDeleteMessages(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		LeafID *uint64 `json:"leaf_id"`
		Floors []int   `json:"floors"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	if req.LeafID == nil || *req.LeafID == 0 {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "必须提供 leaf_id")
		return
	}
	deleted, nextLeaf, err := s.store.SpliceOutMessages(c.Request.Context(), chatID, *req.LeafID, req.Floors)
	if err != nil {
		if errors.Is(err, store.ErrBranchConflict) || errors.Is(err, gorm.ErrRecordNotFound) {
			s.mapAndWriteErr(c, err)
			return
		}
		if strings.Contains(err.Error(), "floor 0") || strings.Contains(err.Error(), "out of range") || strings.Contains(err.Error(), "root message") {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
			return
		}
		s.mapAndWriteErr(c, err)
		return
	}
	if deleted == nil {
		deleted = []int{}
	}
	if len(deleted) > 0 {
		s.scheduleCompactionIfNeeded(c.Request.Context(), chatID)
	}
	c.JSON(http.StatusOK, gin.H{
		"deleted_floors":  deleted,
		"current_leaf_id": nextLeaf,
	})
}

func (s *Server) rotateMessages(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		LeafID *uint64 `json:"leaf_id"`
		Begin  *int    `json:"begin"`
		Middle *int    `json:"middle"`
		End    *int    `json:"end"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	if req.LeafID == nil || *req.LeafID == 0 || req.Begin == nil || req.Middle == nil || req.End == nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "必须提供 leaf_id、begin、middle 和 end")
		return
	}
	newLeafID, err := s.store.RotateMessages(c.Request.Context(), chatID, *req.LeafID, *req.Begin, *req.Middle, *req.End)
	if err != nil {
		if errors.Is(err, store.ErrBranchConflict) || errors.Is(err, gorm.ErrRecordNotFound) {
			s.mapAndWriteErr(c, err)
			return
		}
		if strings.Contains(err.Error(), "invalid rotate range") {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
			return
		}
		s.mapAndWriteErr(c, err)
		return
	}
	s.scheduleCompactionIfNeeded(c.Request.Context(), chatID)
	c.JSON(http.StatusOK, gin.H{
		"ok":              true,
		"current_leaf_id": newLeafID,
	})
}

func (s *Server) scheduleCompactionIfNeeded(ctx context.Context, chatID uint64) {
	if s.chat == nil || s.db == nil {
		return
	}
	var cnt int64
	if err := s.db.WithContext(ctx).Model(&model.MemoryVersion{}).Where("chat_id = ?", chatID).Limit(1).Count(&cnt).Error; err == nil && cnt > 0 {
		s.chat.ScheduleCompaction(chatID)
	}
}

const maxGenerateRequestBytes = 20 << 20 // 20 MiB

func (s *Server) generateChatText(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxGenerateRequestBytes)
	var req chat.GenerateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(c, http.StatusRequestEntityTooLarge, CodeBadRequest, "请求体过大，超过 20 MiB 限制")
			return
		}
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	if req.Mode != "generate" && req.Mode != "raw" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "mode 只能为 generate 或 raw")
		return
	}

	var customSecrets []string
	if req.CustomAPI != nil {
		customSecrets = append(customSecrets, req.CustomAPI.SecretValues()...)
		customSecrets = append(customSecrets, llm.URLSecrets(req.CustomAPI.APIURL)...)
	}
	sanitizeMsg := func(err error) string {
		if err == nil {
			return "生成失败"
		}
		msg := s.sanitizeServerError(err)
		if len(customSecrets) > 0 {
			msg = llm.SanitizeString(msg, customSecrets...)
		}
		return msg
	}
	writeGenerateErr := func(err error, nonStreamUpstream bool) {
		switch {
		case errors.Is(err, chat.ErrInvalidGenerateRequest), errors.Is(err, llm.ErrInvalidCustomAPI), errors.Is(err, llm.ErrCustomAPIBlockedURL):
			writeErr(c, http.StatusBadRequest, CodeBadRequest, sanitizeMsg(err))
		case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, chat.ErrNoProfile), errors.Is(err, chat.ErrBusy):
			s.mapAndWriteErr(c, err)
		case nonStreamUpstream:
			writeErr(c, http.StatusBadGateway, "upstream_error", sanitizeMsg(err))
		default:
			s.mapAndWriteErr(c, err)
		}
	}

	if req.Stream {
		evCh, err := s.chat.GenerateStream(c.Request.Context(), chatID, req)
		if err != nil {
			writeGenerateErr(err, false)
			return
		}

		initSSE(c)
		ticker := time.NewTicker(sseHeartbeatInterval)
		defer ticker.Stop()

		ctx := c.Request.Context()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := writeSSEPing(c); err != nil {
					return
				}
			case ev, ok := <-evCh:
				if !ok {
					return
				}
				switch ev.Kind {
				case "text":
					if err := writeSSE(c, "text", gin.H{"delta": ev.Delta}); err != nil {
						return
					}
				case "reasoning":
					if err := writeSSE(c, "reasoning", gin.H{"delta": ev.Delta}); err != nil {
						return
					}
				case "tool_call":
					if ev.ToolCall != nil {
						if err := writeSSE(c, "tool_call", gin.H{
							"id":        ev.ToolCall.ID,
							"name":      ev.ToolCall.Function.Name,
							"arguments": ev.ToolCall.Function.Arguments,
						}); err != nil {
							return
						}
					}
				case "done":
					res := ev.Result
					if res == nil {
						res = &chat.GenerateResult{}
					}
					if err := writeSSE(c, "done", res); err != nil {
						return
					}
					return
				case "error":
					code := ev.ErrCode
					if code == "" {
						code = "upstream_error"
					}
					msg := ev.ErrMessage
					if ev.Err != nil {
						msg = sanitizeMsg(ev.Err)
					} else if len(customSecrets) > 0 {
						msg = llm.SanitizeString(msg, customSecrets...)
					}
					_ = writeSSE(c, "error", gin.H{
						"code":    code,
						"message": msg,
					})
					return
				}
			}
		}
	}

	res, err := s.chat.GenerateWithResult(c.Request.Context(), chatID, req)
	if err != nil {
		writeGenerateErr(err, true)
		return
	}
	c.JSON(http.StatusOK, res)
}

type cardScriptFullDTO struct {
	ID          uint64          `json:"id"`
	CharacterID uint64          `json:"character_id"`
	Name        string          `json:"name"`
	Content     string          `json:"content"`
	Enabled     bool            `json:"enabled"`
	Buttons     json.RawMessage `json:"buttons"`
	IsMVUBundle bool            `json:"is_mvu_bundle"`
	IsMVUZod    bool            `json:"is_mvu_zod"`
	IsERABundle bool            `json:"is_era_bundle"`
}

func (s *Server) listCharacterScripts(c *gin.Context) {
	charID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetCharacter(ctx, charID); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out, err := s.loadCardScriptDTOs(ctx, charID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) loadCardScriptDTOs(ctx context.Context, charID uint64) ([]cardScriptFullDTO, error) {
	scripts, err := s.store.ListCardScriptsWithContent(ctx, charID)
	if err != nil {
		return nil, err
	}
	out := make([]cardScriptFullDTO, len(scripts))
	for i, sc := range scripts {
		buttons := sc.Buttons
		if t := bytes.TrimSpace(buttons); len(t) == 0 || string(t) == "null" {
			// Imported before the `button.buttons` shape was read: derive once and keep it.
			raw, err := s.store.CardScriptRaw(ctx, sc.ID)
			if err != nil {
				return nil, err
			}
			buttons = importer.ScriptButtons(raw)
			if err := s.store.SetCardScriptButtons(ctx, sc.ID, buttons); err != nil {
				return nil, err
			}
		}
		out[i] = cardScriptFullDTO{
			ID:          sc.ID,
			CharacterID: sc.CharacterID,
			Name:        sc.Name,
			Content:     string(sc.Content),
			Enabled:     sc.Enabled,
			Buttons:     buttons,
			IsMVUBundle: sc.IsMVUBundle,
			IsMVUZod:    sc.IsMVUZod,
			IsERABundle: sc.IsERABundle,
		}
	}
	return out, nil
}

type cardScriptInput struct {
	Name        string          `json:"name"`
	Content     string          `json:"content"`
	Enabled     *bool           `json:"enabled"`
	Buttons     json.RawMessage `json:"buttons"`
	Raw         json.RawMessage `json:"raw"`
	IsMVUBundle bool            `json:"is_mvu_bundle"`
	IsMVUZod    bool            `json:"is_mvu_zod"`
	IsERABundle bool            `json:"is_era_bundle"`
}

func (s *Server) putCharacterScripts(c *gin.Context) {
	charID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req []cardScriptInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求体必须是脚本数组")
		return
	}

	scripts := make([]model.CardScript, len(req))
	for i, in := range req {
		enabled := true
		if in.Enabled != nil {
			enabled = *in.Enabled
		}
		var buttons json.RawMessage
		if trimmed := bytes.TrimSpace(in.Buttons); len(trimmed) > 0 && string(trimmed) != "null" {
			if trimmed[0] != '[' || !json.Valid(trimmed) {
				writeErr(c, http.StatusBadRequest, CodeBadRequest, "脚本 buttons 必须是 JSON 数组")
				return
			}
			buttons = json.RawMessage(trimmed)
		}
		var raw json.RawMessage
		if trimmed := bytes.TrimSpace(in.Raw); len(trimmed) > 0 && string(trimmed) != "null" {
			if trimmed[0] != '{' || !json.Valid(trimmed) {
				writeErr(c, http.StatusBadRequest, CodeBadRequest, "脚本 raw 必须是 JSON 对象")
				return
			}
			raw = json.RawMessage(trimmed)
			if len(buttons) == 0 {
				buttons = importer.ScriptButtons(raw)
			}
		}
		if len(buttons) == 0 {
			buttons = json.RawMessage("[]")
		}
		scripts[i] = model.CardScript{
			Name:        in.Name,
			Content:     model.LongText(in.Content),
			Enabled:     enabled,
			Buttons:     buttons,
			Raw:         raw,
			IsMVUBundle: in.IsMVUBundle,
			IsMVUZod:    in.IsMVUZod,
			IsERABundle: in.IsERABundle,
		}
	}

	ctx := c.Request.Context()
	if err := s.store.ReplaceCardScripts(ctx, charID, scripts); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out, err := s.loadCardScriptDTOs(ctx, charID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// stCharacter returns the character the way scripts read it from SillyTavern's
// getContext().characters: the original card JSON (spec v2/v3 `data` included) with our
// current field values. 酒馆助手 script code is left out; those scripts are already running.
func (s *Server) stCharacter(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ch, err := s.store.GetCharacter(c.Request.Context(), id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	card := map[string]any{}
	dec := json.NewDecoder(strings.NewReader(string(ch.RawJSON)))
	dec.UseNumber()
	if err := dec.Decode(&card); err != nil || card == nil {
		card = map[string]any{}
	}
	data, _ := card["data"].(map[string]any)
	if data == nil {
		data = map[string]any{}
		card["data"] = data
	}
	for _, m := range []map[string]any{card, data} {
		m["name"] = ch.Name
		m["description"] = ch.Description
		m["personality"] = ch.Personality
		m["scenario"] = ch.Scenario
		m["first_mes"] = ch.FirstMes
		m["mes_example"] = ch.MesExample
		m["tags"] = nonNilStrings(ch.Tags)
	}
	card["avatar"] = assetURL(ch.AvatarPath)
	card["creatorcomment"] = ch.CreatorNotes
	data["creator_notes"] = ch.CreatorNotes
	data["alternate_greetings"] = nonNilStrings(ch.AltGreetings)
	data["system_prompt"] = ch.SystemPrompt
	data["post_history_instructions"] = ch.PostHistoryInstructions
	if ch.Nickname != "" {
		data["nickname"] = ch.Nickname
	} else if _, exists := data["nickname"]; !exists {
		data["nickname"] = ""
	}
	if ch.Creator != "" {
		data["creator"] = ch.Creator
	} else if _, exists := data["creator"]; !exists {
		data["creator"] = ""
	}
	if ch.CharacterVersion != "" {
		data["character_version"] = ch.CharacterVersion
	} else if _, exists := data["character_version"]; !exists {
		data["character_version"] = ""
	}
	if len(ch.GroupOnlyGreetings) > 0 {
		data["group_only_greetings"] = nonNilStrings(ch.GroupOnlyGreetings)
	} else if _, exists := data["group_only_greetings"]; !exists {
		data["group_only_greetings"] = []string{}
	}
	if len(ch.SourceURLs) > 0 {
		data["source"] = nonNilStrings(ch.SourceURLs)
	} else if _, exists := data["source"]; !exists {
		data["source"] = []string{}
	}
	if trimmedAssets := bytes.TrimSpace([]byte(ch.AssetsJSON)); len(trimmedAssets) > 0 && json.Valid(trimmedAssets) {
		var parsedAssets any
		if err := json.Unmarshal(trimmedAssets, &parsedAssets); err == nil {
			data["assets"] = parsedAssets
		}
	}
	if _, exists := data["assets"]; !exists {
		data["assets"] = []any{}
	}
	if ch.CreationDate != nil {
		data["creation_date"] = *ch.CreationDate
	}
	if ch.ModificationDate != nil {
		data["modification_date"] = *ch.ModificationDate
	}
	if ch.SpecVersion != "" {
		card["spec_version"] = ch.SpecVersion
	}
	exts, _ := data["extensions"].(map[string]any)
	if exts == nil {
		exts = map[string]any{}
		data["extensions"] = exts
	}
	stripScriptContent := func(list any) {
		items, _ := list.([]any)
		for _, it := range items {
			if sc, ok := it.(map[string]any); ok {
				sc["content"] = ""
			}
		}
	}
	if th, ok := exts["tavern_helper"].(map[string]any); ok {
		stripScriptContent(th["scripts"])
	}
	stripScriptContent(exts["TavernHelper_scripts"])
	c.JSON(http.StatusOK, card)
}

func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

type patchCardScriptReq struct {
	Enabled bool `json:"enabled"`
}

func (s *Server) patchCardScript(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req patchCardScriptReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	sc, err := s.store.SetCardScriptEnabled(c.Request.Context(), id, req.Enabled)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, cardScriptSummary{
		ID:          sc.ID,
		Name:        sc.Name,
		Enabled:     sc.Enabled,
		IsMVUBundle: sc.IsMVUBundle,
		IsMVUZod:    sc.IsMVUZod,
		IsERABundle: sc.IsERABundle,
	})
}

type putStateSchemaReq struct {
	JSONSchema json.RawMessage `json:"json_schema"`
}

func (s *Server) putCharacterStateSchema(c *gin.Context) {
	charID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req putStateSchemaReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	exact, err := state.FromJSONSchema(req.JSONSchema)
	if err != nil {
		writeErr(c, http.StatusBadRequest, "invalid_json_schema", err.Error())
		return
	}

	ctx := c.Request.Context()
	if _, err := s.store.GetCharacter(ctx, charID); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	tpl, err := s.store.GetStateTemplate(ctx, charID)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			s.mapAndWriteErr(c, err)
			return
		}
		tpl = &model.StateTemplate{
			CharacterID: charID,
			Schema:      exact,
			Initial:     model.LongText("{}"),
		}
	} else {
		tpl.Schema = state.MergeSchemaPreservingMeta(tpl.Schema, exact)
	}

	if err := s.store.SaveStateTemplate(ctx, tpl); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.MarkZodSchemaApplied(ctx, charID); err != nil {
		s.log.Warn("mark zod schema applied", "character", charID, "err", err)
	}

	fields, tuples := countSchemaStats(tpl.Schema.Root)
	c.JSON(http.StatusOK, gin.H{
		"character_id": charID,
		"state_template": stateTemplateSummary{
			FieldCount: fields,
			TupleCount: tuples,
		},
	})
}

var errMVUValidation = errors.New("mvu schema validation failed")

func (s *Server) commitMessageMVU(c *gin.Context) {
	msgID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		ExpectedHash string          `json:"expected_hash"`
		Data         json.RawMessage `json:"data"`
		Content      *string         `json:"content"`
		CompatVars   json.RawMessage `json:"compat_vars"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	expectedHash := strings.TrimSpace(req.ExpectedHash)
	if expectedHash == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "必须提供 expected_hash")
		return
	}
	if len(bytes.TrimSpace(req.Data)) == 0 {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "必须提供 data 对象")
		return
	}
	parsed, err := state.ParseJSON(req.Data)
	if err != nil || parsed.Kind != state.KindObject {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "data 必须是合法 JSON 对象")
		return
	}
	var (
		hasCompatVars  bool
		compatVarsJSON map[string]json.RawMessage
	)
	if trimmedCV := bytes.TrimSpace(req.CompatVars); len(trimmedCV) > 0 && string(trimmedCV) != "null" {
		if trimmedCV[0] != '{' {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "compat_vars 必须是合法 JSON 对象")
			return
		}
		if err := json.Unmarshal(trimmedCV, &compatVarsJSON); err != nil || compatVarsJSON == nil {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "compat_vars 必须是合法 JSON 对象")
			return
		}
		delete(compatVarsJSON, "stat_data")
		hasCompatVars = true
	}

	ctx := c.Request.Context()
	var (
		newSnapID     uint64
		chatID        uint64
		validationMsg string
	)
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var msg model.Message
		if err := tx.First(&msg, msgID).Error; err != nil {
			return err
		}
		chatID = msg.ChatID
		origExtra := msg.Extra

		extraMap := make(map[string]json.RawMessage)
		if trimmed := bytes.TrimSpace([]byte(msg.Extra)); len(trimmed) > 0 && trimmed[0] == '{' {
			if err := json.Unmarshal(trimmed, &extraMap); err != nil {
				return store.ErrConflict
			}
		}
		rawMVU, ok := extraMap["mvu"]
		if !ok || len(bytes.TrimSpace(rawMVU)) == 0 {
			return store.ErrConflict
		}
		mvuMap := make(map[string]json.RawMessage)
		if err := json.Unmarshal(rawMVU, &mvuMap); err != nil {
			return store.ErrConflict
		}
		var mvuMeta struct {
			Status      string `json:"status"`
			ContentHash string `json:"content_hash"`
		}
		if err := json.Unmarshal(rawMVU, &mvuMeta); err != nil {
			return store.ErrConflict
		}
		if mvuMeta.Status != "pending" || mvuMeta.ContentHash != expectedHash {
			return store.ErrConflict
		}

		var ss model.StateSchema
		ssErr := tx.Where("chat_id = ?", msg.ChatID).First(&ss).Error
		if ssErr != nil && !errors.Is(ssErr, gorm.ErrRecordNotFound) {
			return ssErr
		}
		if errors.Is(ssErr, gorm.ErrRecordNotFound) {
			var ch model.Chat
			if err := tx.Select("id", "character_id").First(&ch, msg.ChatID).Error; err != nil {
				return err
			}
			var tpl model.StateTemplate
			tplErr := tx.Where("character_id = ?", ch.CharacterID).First(&tpl).Error
			if tplErr != nil && !errors.Is(tplErr, gorm.ErrRecordNotFound) {
				return tplErr
			}
			if tplErr == nil && tpl.Schema.Root != nil {
				ss = model.StateSchema{
					ChatID: msg.ChatID,
					Schema: tpl.Schema.Clone(),
				}
				ssErr = nil
			}
		}
		validated := parsed
		if ssErr == nil && ss.Schema.Root != nil {
			norm, vErr := validateStateValue(parsed, ss.Schema.Root, "")
			if vErr != nil {
				validationMsg = vErr.Error()
				return errMVUValidation
			}
			validated = norm
			mergedSchema := state.MergeInferred(ss.Schema, validated)
			ss.Schema = mergedSchema
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "chat_id"}},
				DoUpdates: clause.AssignmentColumns([]string{"schema", "updated_at"}),
			}).Create(&ss).Error; err != nil {
				return err
			}
		}

		encoded, err := json.Marshal(validated)
		if err != nil {
			return err
		}
		snap := model.StateSnapshot{
			ChatID:    msg.ChatID,
			MessageID: msg.ID,
			Data:      model.LongText(encoded),
		}
		if err := tx.Create(&snap).Error; err != nil {
			return err
		}
		newSnapID = snap.ID

		mvuMap["status"] = json.RawMessage(`"applied"`)
		updatedMVU, err := json.Marshal(mvuMap)
		if err != nil {
			return err
		}
		extraMap["mvu"] = updatedMVU
		updatedExtra, err := json.Marshal(extraMap)
		if err != nil {
			return err
		}

		updates := map[string]any{
			"state_snapshot_id": newSnapID,
			"extra":             model.LongText(updatedExtra),
		}
		if req.Content != nil {
			updates["content"] = model.LongText(*req.Content)
		}
		if hasCompatVars {
			mergedCV := make(map[string]json.RawMessage)
			if trimmedExisting := bytes.TrimSpace([]byte(msg.CompatVars)); len(trimmedExisting) > 0 && trimmedExisting[0] == '{' {
				_ = json.Unmarshal(trimmedExisting, &mergedCV)
			}
			delete(mergedCV, "stat_data")
			for k, v := range compatVarsJSON {
				mergedCV[k] = v
			}
			encodedCV, err := json.Marshal(mergedCV)
			if err != nil {
				return err
			}
			updates["compat_vars"] = model.LongText(encodedCV)
		}
		res := tx.Model(&model.Message{}).
			Where("id = ? AND extra = ?", msg.ID, origExtra).
			Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return store.ErrConflict
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMVUValidation) {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, validationMsg)
			return
		}
		s.mapAndWriteErr(c, err)
		return
	}

	chat.InvalidatePTRenderCache(chatID)

	if req.Content != nil {
		// Invalidate affected memory versions on the active branch without recording an edit signal.
		ch, chErr := s.store.GetChat(ctx, chatID)
		if chErr != nil {
			s.mapAndWriteErr(c, chErr)
			return
		}
		if ch.CurrentLeafID != nil {
			branch, bErr := s.store.Branch(ctx, *ch.CurrentLeafID)
			if bErr != nil {
				s.mapAndWriteErr(c, bErr)
				return
			}
			for i := range branch {
				if branch[i].ID == msgID {
					invalidated, invErr := s.store.InvalidateBranchMemoriesFrom(ctx, chatID, branch, i)
					if invErr != nil {
						s.mapAndWriteErr(c, invErr)
						return
					}
					if invalidated && s.chat != nil {
						s.chat.ScheduleCompaction(chatID)
					}
					break
				}
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"ok":                true,
		"state_snapshot_id": newSnapID,
	})
}

func (s *Server) applyMessageERA(c *gin.Context) {
	msgID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	ctx := c.Request.Context()
	msg, err := s.store.GetMessage(ctx, msgID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	chatObj, err := s.store.GetChat(ctx, msg.ChatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if chatObj.CurrentLeafID == nil {
		writeErr(c, http.StatusConflict, CodeConflict, "只能写入最新的 AI 消息")
		return
	}
	branch, err := s.store.Branch(ctx, *chatObj.CurrentLeafID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	var latestAIID uint64
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].Role == "assistant" {
			latestAIID = branch[i].ID
			break
		}
	}
	if latestAIID == 0 || latestAIID != msgID {
		writeErr(c, http.StatusConflict, CodeConflict, "只能写入最新的 AI 消息")
		return
	}
	data, issues, err := s.chat.ApplyERAToMessage(ctx, msgID, req.Text)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if issues == nil {
		issues = []era.Issue{}
	}
	c.JSON(http.StatusOK, gin.H{
		"data":   data,
		"issues": issues,
	})
}

func validateStateValue(val *state.OrderedValue, node *state.Node, path string) (*state.OrderedValue, error) {
	if val == nil || node == nil {
		return val, nil
	}
	label := path
	if label == "" {
		label = "$"
	}

	// Preserve described tuples [value, description] when validating their inner value.
	if node.Described && val.Kind == state.KindArray && len(val.Array) == 2 {
		innerNode := *node
		innerNode.Described = false
		inner, err := validateStateValue(val.Array[0], &innerNode, path)
		if err != nil {
			return nil, err
		}
		out := val.Clone()
		out.Array[0] = inner
		return out, nil
	}

	out := val.Clone()
	if node.Type != "" && node.Type != "any" {
		switch node.Type {
		case "number":
			switch out.Kind {
			case state.KindNumber:
			case state.KindString:
				f, err := strconv.ParseFloat(strings.TrimSpace(out.Str), 64)
				if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
					return nil, fmt.Errorf("路径 %q 期望 number 类型", label)
				}
				out = state.NewNumber(strconv.FormatFloat(f, 'f', -1, 64))
			default:
				return nil, fmt.Errorf("路径 %q 期望 number 类型", label)
			}
		case "string":
			if out.Kind != state.KindString {
				return nil, fmt.Errorf("路径 %q 期望 string 类型", label)
			}
		case "boolean":
			if out.Kind != state.KindBool {
				return nil, fmt.Errorf("路径 %q 期望 boolean 类型", label)
			}
		case "null":
			if out.Kind != state.KindNull {
				return nil, fmt.Errorf("路径 %q 期望 null 类型", label)
			}
		case "array":
			if out.Kind != state.KindArray {
				return nil, fmt.Errorf("路径 %q 期望 array 类型", label)
			}
		case "object":
			if out.Kind != state.KindObject {
				return nil, fmt.Errorf("路径 %q 期望 object 类型", label)
			}
		}
	}

	if (node.Min != nil || node.Max != nil) && (node.Type == "number" || out.Kind == state.KindNumber) {
		if f, err := strconv.ParseFloat(strings.TrimSpace(out.Number), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			clamped := f
			if node.Min != nil && clamped < *node.Min {
				clamped = *node.Min
			}
			if node.Max != nil && clamped > *node.Max {
				clamped = *node.Max
			}
			if clamped != f {
				out = state.NewNumber(strconv.FormatFloat(clamped, 'f', -1, 64))
			}
		}
	}

	if len(node.Enum) > 0 {
		matched := false
		for _, allowed := range node.Enum {
			if stateMatchesEnum(out, allowed) {
				matched = true
				break
			}
		}
		if !matched {
			return nil, fmt.Errorf("路径 %q 的值不在允许的枚举范围内", label)
		}
	}

	if out.Kind == state.KindObject {
		present := make(map[string]bool, len(out.Fields))
		for i := range out.Fields {
			key := out.Fields[i].Key
			present[key] = true
			if node.Properties == nil {
				continue
			}
			childNode, exists := node.Properties[key]
			childPath := key
			if path != "" {
				childPath = path + "." + childPath
			}
			if !exists {
				if !node.Extensible {
					return nil, fmt.Errorf("路径 %q 不在允许的属性列表中（不可扩展）", childPath)
				}
				continue
			}
			norm, err := validateStateValue(out.Fields[i].Value, childNode, childPath)
			if err != nil {
				return nil, err
			}
			out.Fields[i].Value = norm
		}
		for _, reqKey := range node.Required {
			if !present[reqKey] {
				reqPath := reqKey
				if path != "" {
					reqPath = path + "." + reqPath
				}
				return nil, fmt.Errorf("缺少必需字段 %q", reqPath)
			}
		}
	}

	if out.Kind == state.KindArray && node.Items != nil {
		for i := range out.Array {
			itemPath := fmt.Sprintf("%s[%d]", label, i)
			norm, err := validateStateValue(out.Array[i], node.Items, itemPath)
			if err != nil {
				return nil, err
			}
			out.Array[i] = norm
		}
	}

	return out, nil
}

func stateMatchesEnum(v *state.OrderedValue, allowed any) bool {
	if v == nil {
		return allowed == nil
	}
	switch a := allowed.(type) {
	case nil:
		return v.Kind == state.KindNull
	case bool:
		return v.Kind == state.KindBool && v.Bool == a
	case string:
		return v.Kind == state.KindString && v.Str == a
	case float64:
		if v.Kind != state.KindNumber {
			return false
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(v.Number), 64)
		return err == nil && f == a
	case int:
		return stateMatchesEnum(v, float64(a))
	case int64:
		return stateMatchesEnum(v, float64(a))
	default:
		vb, err1 := json.Marshal(v)
		ab, err2 := json.Marshal(allowed)
		return err1 == nil && err2 == nil && bytes.Equal(bytes.TrimSpace(vb), bytes.TrimSpace(ab))
	}
}
