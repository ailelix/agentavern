package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/chat"
	"github.com/ailelix/AgenTavern/internal/importer"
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
	if err := s.store.PutMessageCompatVars(c.Request.Context(), msgID, json.RawMessage(trimmed)); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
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
		Role       string          `json:"role"`
		Content    string          `json:"content"`
		CompatVars json.RawMessage `json:"compat_vars"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	var compatVars model.LongText
	if trimmedCV := bytes.TrimSpace(req.CompatVars); len(trimmedCV) > 0 && string(trimmedCV) != "null" {
		if trimmedCV[0] != '{' {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "compat_vars 必须是 JSON 对象")
			return
		}
		var check map[string]any
		if err := json.Unmarshal(trimmedCV, &check); err != nil {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "compat_vars 不是合法 JSON 对象")
			return
		}
		compatVars = model.LongText(trimmedCV)
	}
	role := strings.TrimSpace(req.Role)
	if role != "user" && role != "assistant" && role != "system" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "role 只能为 user、assistant 或 system")
		return
	}

	ctx := c.Request.Context()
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

func (s *Server) generateChatText(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req chat.GenerateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	if req.Mode != "generate" && req.Mode != "raw" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "mode 只能为 generate 或 raw")
		return
	}
	if req.Mode == "raw" && len(req.Prompts) == 0 && strings.TrimSpace(req.UserInput) == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "raw 模式必须提供 prompts 或 user_input")
		return
	}

	text, err := s.chat.Generate(c.Request.Context(), chatID, req)
	if err != nil {
		if strings.Contains(err.Error(), "invalid prompt role") || strings.Contains(err.Error(), "raw mode requires") {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, err.Error())
			return
		}
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"text": text})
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
	scripts, err := s.store.ListCardScriptsWithContent(ctx, charID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out := make([]cardScriptFullDTO, len(scripts))
	for i, sc := range scripts {
		buttons := sc.Buttons
		if t := bytes.TrimSpace(buttons); len(t) == 0 || string(t) == "null" {
			// Imported before the `button.buttons` shape was read: derive once and keep it.
			raw, err := s.store.CardScriptRaw(ctx, sc.ID)
			if err != nil {
				s.mapAndWriteErr(c, err)
				return
			}
			buttons = importer.ScriptButtons(raw)
			if err := s.store.SetCardScriptButtons(ctx, sc.ID, buttons); err != nil {
				s.mapAndWriteErr(c, err)
				return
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
		}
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
