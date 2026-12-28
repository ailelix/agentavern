package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/chat"
	"github.com/ailelix/AgenTavern/internal/jobs"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
	"github.com/ailelix/AgenTavern/internal/toolview"
)

type chatListItem struct {
	ID         uint64    `json:"id"`
	Title      string    `json:"title"`
	UpdatedAt  time.Time `json:"updated_at"`
	FloorCount int       `json:"floor_count"`
}

type swipeInfo struct {
	Index    int      `json:"index"`
	Total    int      `json:"total"`
	Siblings []uint64 `json:"siblings"`
}

type toolStepDTO struct {
	Name    string `json:"name"`
	Summary string `json:"summary"`
}

type revisionDTO struct {
	Kind        string        `json:"kind"`
	Instruction string        `json:"instruction"`
	EditCount   int           `json:"edit_count"`
	Rewrite     bool          `json:"rewrite"`
	ToolSteps   []toolStepDTO `json:"tool_steps"`
	CreatedAt   time.Time     `json:"created_at"`
}

type runMetricsDTO struct {
	ProfileID    *uint64          `json:"profile_id"`
	ProfileName  string           `json:"profile_name"`
	Model        string           `json:"model"`
	TTFTMs       *int64           `json:"ttft_ms"`
	FirstTokenMs *int64           `json:"first_token_ms"`
	TPS          *float64         `json:"tps"`
	DurationMs   int64            `json:"duration_ms"`
	CostUSD      *float64         `json:"cost_usd"`
	CostSource   string           `json:"cost_source,omitempty"`
	Usage        model.TokenUsage `json:"usage"`
	Context      json.RawMessage  `json:"context"`
}

type swipeSiblingDTO struct {
	ID         uint64          `json:"id"`
	Content    string          `json:"content"`
	CompatVars json.RawMessage `json:"compat_vars"`
	StateData  json.RawMessage `json:"state_data"`
	IsHidden   bool            `json:"is_hidden"`
	Extra      json.RawMessage `json:"extra"`
	CreatedAt  time.Time       `json:"created_at"`
}

type messageDTO struct {
	ID        uint64            `json:"id"`
	Role      string            `json:"role"`
	Content   string            `json:"content"`
	Status    string            `json:"status"`
	Floor     int               `json:"floor"`
	CreatedAt time.Time         `json:"created_at"`
	Scratch   string            `json:"scratch"`
	IsHidden  bool              `json:"is_hidden"`
	Extra     json.RawMessage   `json:"extra"`
	ToolSteps []toolStepDTO     `json:"tool_steps"`
	Revisions []revisionDTO     `json:"revisions"`
	Swipe     swipeInfo         `json:"swipe"`
	Swipes    []swipeSiblingDTO `json:"swipes,omitempty"`
	Metrics   *runMetricsDTO    `json:"metrics"`
}

func normalizeJSONObject(raw model.LongText) json.RawMessage {
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed) {
		return json.RawMessage(trimmed)
	}
	return json.RawMessage("{}")
}

type chatDisplayDTO struct {
	Regex        []regexScriptDTO `json:"regex"`
	FooterWidget string           `json:"footer_widget"`
	CharName     string           `json:"char_name"`
	UserName     string           `json:"user_name"`
	RenderDepth  int              `json:"render_depth"`
}

type chatDetailDTO struct {
	ID              uint64         `json:"id"`
	CharacterID     uint64         `json:"character_id"`
	CharacterName   string         `json:"character_name"`
	CharacterAvatar string         `json:"character_avatar"`
	PersonaID       *uint64        `json:"persona_id"`
	PersonaName     string         `json:"persona_name"`
	PersonaAvatar   string         `json:"persona_avatar"`
	ProfileID       *uint64        `json:"profile_id"`
	ProfileName     string         `json:"profile_name"`
	Title           string         `json:"title"`
	CurrentLeafID   *uint64        `json:"current_leaf_id"`
	HasState        bool           `json:"has_state"`
	Live            *chat.LiveInfo `json:"live"`
	Display         chatDisplayDTO `json:"display"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
	Messages        []messageDTO   `json:"messages"`
}

func (s *Server) listCharacterChats(c *gin.Context) {
	charID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetCharacter(ctx, charID); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	chats, err := s.store.ListChatsByCharacter(ctx, charID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	items := make([]chatListItem, len(chats))
	for i, ch := range chats {
		floors := 0
		if ch.CurrentLeafID != nil {
			if branch, bErr := s.store.Branch(ctx, *ch.CurrentLeafID); bErr == nil {
				floors = len(branch)
			}
		}
		items[i] = chatListItem{
			ID:         ch.ID,
			Title:      ch.Title,
			UpdatedAt:  ch.UpdatedAt,
			FloorCount: floors,
		}
	}
	c.JSON(http.StatusOK, items)
}

func (s *Server) createCharacterChat(c *gin.Context) {
	charID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		PersonaID *uint64 `json:"persona_id"`
		ProfileID *uint64 `json:"profile_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}

	ctx := c.Request.Context()
	ch, err := s.chat.CreateChat(ctx, charID, req.PersonaID, req.ProfileID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			s.mapAndWriteErr(c, err)
			return
		}
		s.mapAndWriteErr(c, err)
		return
	}

	incSwipes := strings.TrimSpace(c.Query("include_swipes"))
	includeSwipes := incSwipes == "1" || strings.EqualFold(incSwipes, "true")
	detail, err := s.buildChatDetailWithOptions(ctx, ch, includeSwipes)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, detail)
}

func (s *Server) getChat(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	ch, err := s.store.GetChat(ctx, chatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	incSwipes := strings.TrimSpace(c.Query("include_swipes"))
	includeSwipes := incSwipes == "1" || strings.EqualFold(incSwipes, "true")
	detail, err := s.buildChatDetailWithOptions(ctx, ch, includeSwipes)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (s *Server) patchChat(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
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
		Title     *string `json:"title"`
		PersonaID *uint64 `json:"persona_id"`
		ProfileID *uint64 `json:"profile_id"`
	}
	if err := json.Unmarshal(rawBytes, &req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}

	ctx := c.Request.Context()
	if _, err := s.store.GetChat(ctx, chatID); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	var patch store.ChatPatch
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "聊天标题不能为空")
			return
		}
		patch.Title = &title
	}
	if isExplicitJSONNull(rawKeys, "persona_id") || (req.PersonaID != nil && *req.PersonaID == 0) {
		patch.ClearPersonaID = true
	} else if req.PersonaID != nil {
		if _, err := s.store.GetPersona(ctx, *req.PersonaID); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
		patch.PersonaID = req.PersonaID
	}
	if isExplicitJSONNull(rawKeys, "profile_id") || (req.ProfileID != nil && *req.ProfileID == 0) {
		patch.ClearProfileID = true
	} else if req.ProfileID != nil {
		if _, err := s.store.GetProfile(ctx, *req.ProfileID); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
		patch.ProfileID = req.ProfileID
	}

	if err := s.store.UpdateChat(ctx, chatID, patch); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	ch, err := s.store.GetChat(ctx, chatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"id":         ch.ID,
		"title":      ch.Title,
		"persona_id": ch.PersonaID,
		"profile_id": ch.ProfileID,
		"updated_at": ch.UpdatedAt,
	})
}

func (s *Server) deleteChat(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := s.store.GetChat(ctx, chatID); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.DeleteChat(ctx, chatID); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) selectMessage(c *gin.Context) {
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
	ch, err := s.store.GetChat(ctx, msg.ChatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if msg.Role != "assistant" || ch.CurrentLeafID == nil {
		writeErr(c, http.StatusBadRequest, CodeSwipeNotLast, "只能切换最后一条 AI 回复的 Swipe")
		return
	}
	leaf, err := s.store.GetMessage(ctx, *ch.CurrentLeafID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if leaf.Role != "assistant" || !equalUint64Ptr(msg.ParentID, leaf.ParentID) {
		writeErr(c, http.StatusBadRequest, CodeSwipeNotLast, "只能切换最后一条 AI 回复的 Swipe")
		return
	}

	leafID, err := s.store.DescendToLatestLeaf(ctx, msg.ChatID, msg.ID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if err := s.store.SetCurrentLeaf(ctx, msg.ChatID, &leafID); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	ch, err = s.store.GetChat(ctx, msg.ChatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	incSwipes := strings.TrimSpace(c.Query("include_swipes"))
	includeSwipes := incSwipes == "1" || strings.EqualFold(incSwipes, "true")
	detail, err := s.buildChatDetailWithOptions(ctx, ch, includeSwipes)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (s *Server) branchMessage(c *gin.Context) {
	msgID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	newChat, err := s.store.BranchChat(ctx, msgID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	detail, err := s.buildChatDetail(ctx, newChat)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, detail)
}

func equalUint64Ptr(a, b *uint64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func preserveServerExtraMVU(existing, incoming model.LongText) (model.LongText, error) {
	inMap := make(map[string]json.RawMessage)
	if trimmed := bytes.TrimSpace([]byte(incoming)); len(trimmed) > 0 && trimmed[0] == '{' {
		if err := json.Unmarshal(trimmed, &inMap); err != nil {
			return "", err
		}
	}
	delete(inMap, "mvu")

	if trimmed := bytes.TrimSpace([]byte(existing)); len(trimmed) > 0 && trimmed[0] == '{' {
		var exMap map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &exMap); err == nil {
			if mvuRaw, hasMVU := exMap["mvu"]; hasMVU {
				inMap["mvu"] = mvuRaw
			}
		}
	}
	encoded, err := json.Marshal(inMap)
	if err != nil {
		return "", err
	}
	return model.LongText(encoded), nil
}

func (s *Server) patchMessage(c *gin.Context) {
	msgID, ok := parseUintParam(c, "id")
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
		Content  *string         `json:"content"`
		IsHidden *bool           `json:"is_hidden"`
		Extra    json.RawMessage `json:"extra"`
		Source   string          `json:"source"`
	}
	if err := json.Unmarshal(rawBytes, &req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	_, hasExtra := rawKeys["extra"]
	if req.Content == nil && req.IsHidden == nil && !hasExtra {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "至少需要提供 content、is_hidden 或 extra 字段之一")
		return
	}
	source := strings.TrimSpace(req.Source)
	if source != "" && source != "user" && source != "script" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "source 只能为 user 或 script")
		return
	}

	var extraPtr *model.LongText
	if hasExtra {
		trimmedExtra, valid := validateOptionalJSONObject(req.Extra)
		if !valid {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "extra 必须是合法 JSON 对象")
			return
		}
		if trimmedExtra == "" {
			trimmedExtra = model.LongText("{}")
		}
		extraPtr = &trimmedExtra
	}

	var contentPtr *model.LongText
	if req.Content != nil {
		v := model.LongText(*req.Content)
		contentPtr = &v
	}

	ctx := c.Request.Context()
	prev, err := s.store.GetMessage(ctx, msgID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	before := string(prev.Content)

	if hasExtra {
		protectedExtra, pErr := preserveServerExtraMVU(prev.Extra, *extraPtr)
		if pErr != nil {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "extra 必须是合法 JSON 对象")
			return
		}
		extraPtr = &protectedExtra
	}

	msg, err := s.store.UpdateMessageMeta(ctx, prev.ID, contentPtr, req.IsHidden, extraPtr)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	ch, err := s.store.GetChat(ctx, msg.ChatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	var branch []model.Message
	editIdx := -1
	if ch.CurrentLeafID != nil {
		b, bErr := s.store.Branch(ctx, *ch.CurrentLeafID)
		if bErr != nil {
			s.mapAndWriteErr(c, bErr)
			return
		}
		branch = b
		for i := range branch {
			if branch[i].ID == msg.ID {
				editIdx = i
				break
			}
		}
	}

	hiddenChanged := req.IsHidden != nil && *req.IsHidden != prev.IsHidden
	if req.Content != nil && source != "script" && s.chat != nil {
		s.chat.RecordEditSignal(ctx, msg, before, *req.Content)
	}
	if req.Content != nil || hiddenChanged {
		// Invalidate affected memory versions on the active branch and schedule compaction check.
		if editIdx >= 0 {
			invalidated, invErr := s.store.InvalidateBranchMemoriesFrom(ctx, msg.ChatID, branch, editIdx)
			if invErr != nil {
				s.mapAndWriteErr(c, invErr)
				return
			}
			if invalidated && s.chat != nil {
				s.chat.ScheduleCompaction(msg.ChatID)
			}
		}
	}

	loreTitles := s.loadChatLoreTitles(ctx, ch.ID)
	floor := 0
	if editIdx >= 0 {
		floor = editIdx
	} else if b, bErr := s.store.Branch(ctx, msg.ID); bErr == nil && len(b) > 0 {
		floor = len(b) - 1
	}
	dto, err := s.buildMessageDTO(ctx, *msg, floor, loreTitles)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, dto)
}

func validateOptionalJSONObject(raw json.RawMessage) (model.LongText, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "", true
	}
	if trimmed[0] != '{' {
		return "", false
	}
	var check map[string]any
	if err := json.Unmarshal(trimmed, &check); err != nil {
		return "", false
	}
	return model.LongText(trimmed), true
}

func (s *Server) deleteMessage(c *gin.Context) {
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
	if msg.ParentID == nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "开场白（根消息）不允许删除")
		return
	}
	deletedIDs, nextLeaf, err := s.store.DeleteMessageSubtree(ctx, msg)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"deleted_ids":     deletedIDs,
		"current_leaf_id": nextLeaf,
	})
}

type scriptInjectDTO struct {
	Role     string `json:"role"`
	Content  string `json:"content"`
	Position string `json:"position"`
	Depth    int    `json:"depth"`
	Order    int    `json:"order"`
}

func toScriptInjects(dtos []scriptInjectDTO) []prompt.ScriptInject {
	if len(dtos) == 0 {
		return nil
	}
	var out []prompt.ScriptInject
	for _, d := range dtos {
		role := strings.TrimSpace(d.Role)
		if role != "system" && role != "user" && role != "assistant" {
			continue
		}
		if strings.TrimSpace(d.Content) == "" {
			continue
		}
		out = append(out, prompt.ScriptInject{
			Role:     role,
			Content:  d.Content,
			Position: strings.TrimSpace(d.Position),
			Depth:    d.Depth,
			Order:    d.Order,
		})
	}
	return out
}

func (s *Server) sendChatMessage(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Text    string            `json:"text"`
		Injects []scriptInjectDTO `json:"injects"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "发送内容不能为空")
		return
	}
	sub, err := s.chat.Send(c.Request.Context(), chatID, req.Text, toScriptInjects(req.Injects)...)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	s.streamChatEvents(c, chatID, sub)
}

func (s *Server) regenerateChat(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	rawBytes, err := c.GetRawData()
	if err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "读取请求体失败")
		return
	}
	var req struct {
		Injects []scriptInjectDTO `json:"injects"`
	}
	if len(bytes.TrimSpace(rawBytes)) > 0 {
		if err := json.Unmarshal(rawBytes, &req); err != nil {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
			return
		}
	}
	sub, err := s.chat.Regenerate(c.Request.Context(), chatID, toScriptInjects(req.Injects)...)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	s.streamChatEvents(c, chatID, sub)
}

func (s *Server) polishMessage(c *gin.Context) {
	msgID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Mode        string `json:"mode"`
		Instruction string `json:"instruction"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "polish"
	}
	if mode != "polish" && mode != "fix" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "mode 只能为 polish 或 fix")
		return
	}
	if mode == "fix" && strings.TrimSpace(req.Instruction) == "" {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "修改模式下必须填写修改要求")
		return
	}
	msg, err := s.store.GetMessage(c.Request.Context(), msgID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	sub, err := s.chat.Polish(c.Request.Context(), msgID, mode, req.Instruction)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	s.streamChatEvents(c, msg.ChatID, sub)
}

func (s *Server) attachChatLive(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	sub, _, ok := s.chat.Attach(chatID)
	if !ok {
		c.Status(http.StatusNoContent)
		return
	}
	s.streamChatEvents(c, chatID, sub)
}

func (s *Server) stopChatGeneration(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	if !s.chat.Stop(chatID) {
		writeErr(c, http.StatusNotFound, CodeNoLiveGeneration, "当前没有进行中的生成")
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) streamChatEvents(c *gin.Context, chatID uint64, sub *chat.Subscription) {
	defer sub.Cancel()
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
		case ev, ok := <-sub.C:
			if !ok {
				return
			}
			var payload any
			switch ev.Kind {
			case "delta", "reasoning", "scratch":
				payload = gin.H{
					"step": ev.Step,
					"text": ev.Text,
				}
			case "tool_call", "tool_result":
				payload = gin.H{
					"step":    ev.Step,
					"name":    ev.Name,
					"summary": ev.Summary,
				}
			case "draft_edit":
				payload = gin.H{
					"old": ev.Old,
					"new": ev.New,
				}
			case "compacting":
				payload = gin.H{
					"chunk": ev.Step,
					"total": ev.Total,
				}
			case "done":
				var msgDTO *messageDTO
				if ev.Message != nil {
					dbCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					dto, dErr := s.buildSingleMessageDTO(dbCtx, chatID, *ev.Message)
					cancel()
					if dErr == nil {
						msgDTO = &dto
					}
				}
				payload = gin.H{
					"message": msgDTO,
					"usage":   ev.Usage,
				}
			case "error":
				errText := "生成失败"
				if ev.Err != nil {
					errText = s.sanitizeServerError(ev.Err)
				}
				payload = gin.H{
					"error": errText,
				}
			default:
				payload = gin.H{
					"step":    ev.Step,
					"text":    ev.Text,
					"name":    ev.Name,
					"summary": ev.Summary,
				}
			}
			if err := writeSSEWithID(c, ev.Seq, ev.Kind, payload); err != nil {
				return
			}
		}
	}
}

func (s *Server) sanitizeServerError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	dbCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if secrets, lErr := s.store.ListProviderSecrets(dbCtx); lErr == nil {
		msg = llm.SanitizeString(msg, secrets...)
	}
	return msg
}

type agentRunDTO struct {
	ID           uint64           `json:"id"`
	ChatID       uint64           `json:"chat_id"`
	MessageID    *uint64          `json:"message_id"`
	Kind         string           `json:"kind"`
	Status       string           `json:"status"`
	Error        string           `json:"error"`
	Steps        json.RawMessage  `json:"steps"`
	Usage        model.TokenUsage `json:"usage"`
	ProfileID    *uint64          `json:"profile_id"`
	ProfileName  string           `json:"profile_name"`
	Model        string           `json:"model"`
	TTFTMs       *int64           `json:"ttft_ms"`
	FirstTokenMs *int64           `json:"first_token_ms"`
	TPS          *float64         `json:"tps"`
	DurationMs   int64            `json:"duration_ms"`
	CostUSD      *float64         `json:"cost_usd"`
	CostSource   string           `json:"cost_source,omitempty"`
	CreatedAt    time.Time        `json:"created_at"`
	UpdatedAt    time.Time        `json:"updated_at"`
}

func (s *Server) listMessageRuns(c *gin.Context) {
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
	runs, err := s.store.ListRunsForMessage(ctx, msg)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out := make([]agentRunDTO, len(runs))
	for i, r := range runs {
		var stepsRaw json.RawMessage
		if trimmed := strings.TrimSpace(string(r.Steps)); trimmed != "" && json.Valid([]byte(trimmed)) {
			stepsRaw = json.RawMessage(trimmed)
		} else {
			stepsRaw = json.RawMessage("null")
		}
		out[i] = agentRunDTO{
			ID:           r.ID,
			ChatID:       r.ChatID,
			MessageID:    r.MessageID,
			Kind:         r.Kind,
			Status:       r.Status,
			Error:        r.Error,
			Steps:        stepsRaw,
			Usage:        r.Usage,
			ProfileID:    r.ProfileID,
			ProfileName:  r.ProfileName,
			Model:        r.Model,
			TTFTMs:       r.TTFTMs,
			FirstTokenMs: r.FirstTokenMs,
			TPS:          r.TPS,
			DurationMs:   r.DurationMs,
			CostUSD:      r.CostUSD,
			CostSource:   effectiveCostSource(r.CostUSD, r.CostSource),
			CreatedAt:    r.CreatedAt,
			UpdatedAt:    r.UpdatedAt,
		}
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) getMessageState(c *gin.Context) {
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
	ss, err := s.store.GetStateSchema(ctx, msg.ChatID)
	if errors.Is(err, gorm.ErrRecordNotFound) || ss == nil || ss.Schema.Root == nil {
		c.JSON(http.StatusOK, nil)
		return
	}
	if err != nil {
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
		c.JSON(http.StatusOK, nil)
		return
	}
	snap, err := s.store.GetSnapshotByID(ctx, *snapID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	data, err := state.ParseJSON([]byte(snap.Data))
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	view := state.View(data, ss.Schema, 0)
	c.JSON(http.StatusOK, gin.H{
		"view":   view,
		"data":   state.Unwrap(data, ss.Schema.Root),
		"schema": ss.Schema,
	})
}

type memoryVersionDTO struct {
	ID              uint64          `json:"id"`
	ChatID          uint64          `json:"chat_id"`
	AnchorMessageID uint64          `json:"anchor_message_id"`
	Pending         bool            `json:"pending"`
	CreatedAt       time.Time       `json:"created_at"`
	Document        memory.Document `json:"document"`
	Formatted       string          `json:"formatted"`
}

func toMemoryVersionDTO(mv *model.MemoryVersion) *memoryVersionDTO {
	if mv == nil {
		return nil
	}
	mvCopy := *mv
	mvCopy.Pending = false
	return &memoryVersionDTO{
		ID:              mv.ID,
		ChatID:          mv.ChatID,
		AnchorMessageID: mv.AnchorMessageID,
		Pending:         mv.Pending,
		CreatedAt:       mv.CreatedAt,
		Document:        memory.ParseDocument(mv),
		Formatted:       memory.Format(&mvCopy),
	}
}

func (s *Server) getChatContextPreview(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var profileID *uint64
	if raw := strings.TrimSpace(c.Query("profile_id")); raw != "" {
		if raw == "0" || raw == "null" {
			z := uint64(0)
			profileID = &z
		} else {
			id, err := strconv.ParseUint(raw, 10, 64)
			if err != nil {
				writeErr(c, http.StatusBadRequest, CodeBadRequest, "profile_id 格式错误")
				return
			}
			profileID = &id
		}
	}
	preview, err := s.chat.PreviewContext(c.Request.Context(), chatID, profileID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, preview)
}

func (s *Server) getChatMemory(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	ch, err := s.store.GetChat(ctx, chatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if ch.CurrentLeafID == nil {
		c.JSON(http.StatusOK, gin.H{"effective": nil, "latest": nil})
		return
	}
	eff, err := s.store.LatestMemoryOnBranch(ctx, *ch.CurrentLeafID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) && !errors.Is(err, store.ErrMessageNotFound) {
		s.mapAndWriteErr(c, err)
		return
	}
	lat, err := s.store.LatestAnyMemoryOnBranch(ctx, *ch.CurrentLeafID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) && !errors.Is(err, store.ErrMessageNotFound) {
		s.mapAndWriteErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"effective": toMemoryVersionDTO(eff),
		"latest":    toMemoryVersionDTO(lat),
	})
}

func (s *Server) streamChatJobEvents(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	if _, err := s.store.GetChat(c.Request.Context(), chatID); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	initSSE(c)
	ticker := time.NewTicker(sseHeartbeatInterval)
	defer ticker.Stop()

	if s.jobs == nil {
		if err := writeSSE(c, "jobs", []jobs.JobInfo{}); err != nil {
			return
		}
		for {
			select {
			case <-c.Request.Context().Done():
				return
			case <-ticker.C:
				if err := writeSSEPing(c); err != nil {
					return
				}
			}
		}
	}

	subCh, unsub := s.jobs.Subscribe(chatID)
	defer unsub()

	if err := writeSSE(c, "jobs", s.jobs.Status(chatID)); err != nil {
		return
	}

	ctx := c.Request.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := writeSSEPing(c); err != nil {
				return
			}
		case snap, ok := <-subCh:
			if !ok {
				return
			}
			if snap == nil {
				snap = []jobs.JobInfo{}
			}
			if err := writeSSE(c, "jobs", snap); err != nil {
				return
			}
		}
	}
}

func (s *Server) buildChatDetail(ctx context.Context, ch *model.Chat) (*chatDetailDTO, error) {
	return s.buildChatDetailWithOptions(ctx, ch, false)
}

func (s *Server) buildChatDetailWithOptions(ctx context.Context, ch *model.Chat, includeSwipes bool) (*chatDetailDTO, error) {
	char, err := s.store.GetCharacter(ctx, ch.CharacterID)
	if err != nil {
		return nil, err
	}
	personaName := "User"
	var personaAvatar string
	if ch.PersonaID != nil {
		if p, pErr := s.store.GetPersona(ctx, *ch.PersonaID); pErr == nil {
			if p.Name != "" {
				personaName = p.Name
			}
			personaAvatar = assetURL(p.AvatarPath)
		}
	}

	hasState := false
	if ss, err := s.store.GetStateSchema(ctx, ch.ID); err == nil && ss != nil && ss.Schema.Root != nil {
		hasState = true
	}

	var branch []model.Message
	if ch.CurrentLeafID != nil {
		branch, err = s.store.Branch(ctx, *ch.CurrentLeafID)
		if err != nil {
			return nil, err
		}
	}

	loreTitles := s.loadChatLoreTitles(ctx, ch.ID)
	msgs := make([]messageDTO, len(branch))

	var revRunsByMsg map[uint64][]model.AgentRun
	if len(branch) > 0 {
		msgIDs := make([]uint64, len(branch))
		for i, m := range branch {
			msgIDs[i] = m.ID
		}
		revRunsByMsg, err = s.store.RevisionRunsByMessages(ctx, ch.ID, msgIDs)
		if err != nil {
			return nil, err
		}
	}

	var sibsByParent map[uint64][]model.Message
	var snapsByID map[uint64]model.StateSnapshot
	var ancestorSnapIDs []*uint64
	if includeSwipes && len(branch) > 0 {
		parentIDs := make([]*uint64, len(branch))
		ancestorSnapIDs = make([]*uint64, len(branch))
		var curAnc *uint64
		for i, m := range branch {
			parentIDs[i] = m.ParentID
			ancestorSnapIDs[i] = curAnc
			if m.StateSnapshotID != nil {
				id := *m.StateSnapshotID
				curAnc = &id
			}
		}
		sibsByParent, err = s.store.ChildrenByParents(ctx, ch.ID, parentIDs)
		if err != nil {
			return nil, err
		}
		snapSet := make(map[uint64]struct{})
		snapIDs := make([]uint64, 0)
		addSnap := func(id *uint64) {
			if id == nil || *id == 0 {
				return
			}
			if _, ok := snapSet[*id]; !ok {
				snapSet[*id] = struct{}{}
				snapIDs = append(snapIDs, *id)
			}
		}
		for _, anc := range ancestorSnapIDs {
			addSnap(anc)
		}
		for _, sibs := range sibsByParent {
			for _, sib := range sibs {
				addSnap(sib.StateSnapshotID)
			}
		}
		snapsByID, err = s.store.GetSnapshotsByIDs(ctx, snapIDs)
		if err != nil {
			return nil, err
		}
	}

	for i, m := range branch {
		var preSibs []model.Message
		var hasPreSibs bool
		if includeSwipes {
			var pKey uint64
			if m.ParentID != nil {
				pKey = *m.ParentID
			}
			preSibs = sibsByParent[pKey]
			hasPreSibs = true
		}
		dto, err := s.buildMessageDTOWithSiblings(ctx, m, i, loreTitles, preSibs, hasPreSibs, revRunsByMsg[m.ID])
		if err != nil {
			return nil, err
		}
		if includeSwipes {
			sibList := preSibs
			if len(sibList) == 0 {
				sibList = []model.Message{m}
			}
			swipes := make([]swipeSiblingDTO, len(sibList))
			for j, sib := range sibList {
				compatRaw := json.RawMessage("{}")
				if trimmed := bytes.TrimSpace([]byte(sib.CompatVars)); len(trimmed) > 0 && json.Valid(trimmed) {
					compatRaw = json.RawMessage(trimmed)
				}
				stateRaw := json.RawMessage("null")
				snapID := sib.StateSnapshotID
				if snapID == nil {
					snapID = ancestorSnapIDs[i]
				}
				if snapID != nil {
					if sn, ok := snapsByID[*snapID]; ok {
						if trimmed := bytes.TrimSpace([]byte(sn.Data)); len(trimmed) > 0 && json.Valid(trimmed) {
							stateRaw = json.RawMessage(trimmed)
						}
					}
				}
				swipes[j] = swipeSiblingDTO{
					ID:         sib.ID,
					Content:    string(sib.Content),
					CompatVars: compatRaw,
					StateData:  stateRaw,
					IsHidden:   sib.IsHidden,
					Extra:      normalizeJSONObject(sib.Extra),
					CreatedAt:  sib.CreatedAt,
				}
			}
			dto.Swipes = swipes
		}
		msgs[i] = dto
	}

	var profileName string
	var activeProfileID *uint64
	if ch.ProfileID != nil && *ch.ProfileID > 0 {
		if prof, pErr := s.store.GetProfile(ctx, *ch.ProfileID); pErr == nil {
			profileName = prof.Name
			activeProfileID = &prof.ID
		}
	}
	if activeProfileID == nil {
		if defStr, gErr := s.store.GetSetting(ctx, store.SettingDefaultProfile); gErr == nil {
			if defID, pErr := strconv.ParseUint(strings.TrimSpace(defStr), 10, 64); pErr == nil && defID > 0 {
				if prof, pErr := s.store.GetProfile(ctx, defID); pErr == nil {
					profileName = prof.Name
					activeProfileID = &prof.ID
				}
			}
		}
	}

	display, err := s.buildChatDisplay(ctx, char, ch, personaName)
	if err != nil {
		return nil, err
	}

	var liveInfo *chat.LiveInfo
	if info, ok := s.chat.Live(ch.ID); ok && !info.Done {
		infoCopy := info
		liveInfo = &infoCopy
	}

	return &chatDetailDTO{
		ID:              ch.ID,
		CharacterID:     ch.CharacterID,
		CharacterName:   char.Name,
		CharacterAvatar: assetURL(char.AvatarPath),
		PersonaID:       ch.PersonaID,
		PersonaName:     personaName,
		PersonaAvatar:   personaAvatar,
		ProfileID:       ch.ProfileID,
		ProfileName:     profileName,
		Title:           ch.Title,
		CurrentLeafID:   ch.CurrentLeafID,
		HasState:        hasState,
		Live:            liveInfo,
		Display:         display,
		CreatedAt:       ch.CreatedAt,
		UpdatedAt:       ch.UpdatedAt,
		Messages:        msgs,
	}, nil
}

func (s *Server) buildChatDisplay(ctx context.Context, char *model.Character, ch *model.Chat, userName string) (chatDisplayDTO, error) {
	globalRx, err := s.store.ListRegexScripts(ctx, "global", 0)
	if err != nil {
		return chatDisplayDTO{}, err
	}
	charRx, err := s.store.ListRegexScripts(ctx, "character", char.ID)
	if err != nil {
		return chatDisplayDTO{}, err
	}
	var presetID *uint64
	resolvedProfile := false
	if ch != nil && ch.ProfileID != nil && *ch.ProfileID > 0 {
		if prof, pErr := s.store.GetProfile(ctx, *ch.ProfileID); pErr == nil {
			presetID = prof.PresetID
			resolvedProfile = true
		}
	}
	if !resolvedProfile {
		if defStr, gErr := s.store.GetSetting(ctx, store.SettingDefaultProfile); gErr == nil {
			if defID, pErr := strconv.ParseUint(strings.TrimSpace(defStr), 10, 64); pErr == nil && defID > 0 {
				if prof, pErr := s.store.GetProfile(ctx, defID); pErr == nil {
					presetID = prof.PresetID
				}
			}
		}
	}
	var presetRx []model.RegexScript
	if presetID != nil && *presetID > 0 {
		presetRx, err = s.store.ListRegexScripts(ctx, "preset", *presetID)
		if err != nil {
			return chatDisplayDTO{}, err
		}
	}

	var combined []model.RegexScript
	for _, list := range [][]model.RegexScript{globalRx, presetRx, charRx} {
		for _, r := range list {
			// Include display-only rules (including dual display+prompt rules) and both-side rules
			// (neither display- nor prompt-only, needed by the frontend for the footer widget).
			if !r.Disabled && (r.DisplayOnly || !r.PromptOnly) {
				combined = append(combined, r)
			}
		}
	}
	sort.SliceStable(combined, func(i, j int) bool {
		ri, rj := displayScopeRank(combined[i].Scope), displayScopeRank(combined[j].Scope)
		if ri != rj {
			return ri < rj
		}
		if combined[i].Order != combined[j].Order {
			return combined[i].Order < combined[j].Order
		}
		return combined[i].ID < combined[j].ID
	})

	rxDTOs := make([]regexScriptDTO, len(combined))
	for i, r := range combined {
		rxDTOs[i] = toRegexDTO(r)
	}

	renderDepth := 5
	if rdStr, err := s.store.GetSetting(ctx, store.SettingRenderDepth); err == nil && strings.TrimSpace(rdStr) != "" {
		if parsed := parsePositiveIntOr(rdStr, 5); parsed > 0 {
			renderDepth = parsed
		}
	}

	return chatDisplayDTO{
		Regex:        rxDTOs,
		FooterWidget: char.FooterWidget,
		CharName:     char.Name,
		UserName:     userName,
		RenderDepth:  renderDepth,
	}, nil
}

func displayScopeRank(scope string) int {
	switch scope {
	case "global":
		return 0
	case "preset":
		return 1
	case "character":
		return 2
	default:
		return 3
	}
}

func (s *Server) buildSingleMessageDTO(ctx context.Context, chatID uint64, msg model.Message) (messageDTO, error) {
	ch, err := s.store.GetChat(ctx, chatID)
	if err != nil {
		return messageDTO{}, err
	}
	branch, err := s.store.Branch(ctx, msg.ID)
	if err != nil {
		return messageDTO{}, err
	}
	floor := 0
	if len(branch) > 0 {
		floor = len(branch) - 1
	}
	loreTitles := s.loadChatLoreTitles(ctx, ch.ID)
	return s.buildMessageDTO(ctx, msg, floor, loreTitles)
}

func (s *Server) buildMessageDTO(ctx context.Context, m model.Message, floor int, loreTitles toolview.LoreNames) (messageDTO, error) {
	revMap, err := s.store.RevisionRunsByMessages(ctx, m.ChatID, []uint64{m.ID})
	if err != nil {
		return messageDTO{}, err
	}
	return s.buildMessageDTOWithSiblings(ctx, m, floor, loreTitles, nil, false, revMap[m.ID])
}

func (s *Server) buildMessageDTOWithSiblings(ctx context.Context, m model.Message, floor int, loreTitles toolview.LoreNames, preloadedSiblings []model.Message, hasPreloaded bool, revRuns []model.AgentRun) (messageDTO, error) {
	siblings := preloadedSiblings
	if !hasPreloaded {
		var err error
		siblings, err = s.store.Children(ctx, m.ParentID, m.ChatID)
		if err != nil {
			return messageDTO{}, err
		}
	}
	sibIDs := make([]uint64, len(siblings))
	idx := 1
	for i, sib := range siblings {
		sibIDs[i] = sib.ID
		if sib.ID == m.ID {
			idx = i + 1
		}
	}
	total := len(siblings)
	if total == 0 {
		total = 1
		sibIDs = []uint64{m.ID}
	}

	var metrics *runMetricsDTO
	if run, rErr := s.store.TurnRunForMessage(ctx, &m); rErr == nil && run != nil {
		var rawCtx json.RawMessage
		if trimmed := strings.TrimSpace(string(run.ContextBreakdown)); trimmed != "" && json.Valid([]byte(trimmed)) {
			rawCtx = json.RawMessage(trimmed)
		}
		metrics = &runMetricsDTO{
			ProfileID:    run.ProfileID,
			ProfileName:  run.ProfileName,
			Model:        run.Model,
			TTFTMs:       run.TTFTMs,
			FirstTokenMs: run.FirstTokenMs,
			TPS:          run.TPS,
			DurationMs:   run.DurationMs,
			CostUSD:      run.CostUSD,
			CostSource:   effectiveCostSource(run.CostUSD, run.CostSource),
			Usage:        run.Usage,
			Context:      rawCtx,
		}
	}

	return messageDTO{
		ID:        m.ID,
		Role:      m.Role,
		Content:   string(m.Content),
		Status:    m.Status,
		Floor:     floor,
		CreatedAt: m.CreatedAt,
		Scratch:   string(m.Scratch),
		IsHidden:  m.IsHidden,
		Extra:     normalizeJSONObject(m.Extra),
		ToolSteps: parseToolStepDTOs(string(m.ToolEvents), loreTitles),
		Revisions: buildRevisionDTOs(revRuns, loreTitles),
		Swipe: swipeInfo{
			Index:    idx,
			Total:    total,
			Siblings: sibIDs,
		},
		Metrics: metrics,
	}, nil
}

func (s *Server) loadChatLoreTitles(ctx context.Context, chatID uint64) toolview.LoreNames {
	entries, books, err := s.store.ChatLoreEntries(ctx, chatID)
	if err != nil {
		return nil
	}
	return toolview.NewLoreNames(entries, books)
}

func parseToolStepDTOs(raw string, loreTitles toolview.LoreNames) []toolStepDTO {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []toolStepDTO{}
	}
	var te llm.ToolEvents
	if err := json.Unmarshal([]byte(trimmed), &te); err != nil {
		return []toolStepDTO{}
	}
	out := make([]toolStepDTO, 0)
	for _, step := range te.Steps {
		resByID := make(map[string]llm.ToolResult, len(step.Results))
		for _, r := range step.Results {
			resByID[r.CallID] = r
		}
		for i, c := range step.Calls {
			var resPtr *llm.ToolResult
			if r, ok := resByID[c.ID]; ok {
				resCopy := r
				resPtr = &resCopy
			} else if i < len(step.Results) {
				resCopy := step.Results[i]
				resPtr = &resCopy
			}
			out = append(out, toolStepDTO{
				Name:    c.Name,
				Summary: toolview.Summarize(c, resPtr, loreTitles),
			})
		}
	}
	return out
}

func buildRevisionDTOs(runs []model.AgentRun, loreTitles toolview.LoreNames) []revisionDTO {
	out := make([]revisionDTO, 0, len(runs))
	for _, r := range runs {
		if r.Status != "done" || (r.Kind != "polish" && r.Kind != "fix") {
			continue
		}
		var rs struct {
			Instruction string `json:"instruction"`
			Original    string `json:"original"`
			Edits       []struct {
				Old string `json:"old"`
			} `json:"edits"`
			Steps []struct {
				Calls []struct {
					Name    string `json:"name"`
					Summary string `json:"summary"`
					Input   string `json:"input"`
				} `json:"calls"`
			} `json:"steps"`
		}
		_ = json.Unmarshal([]byte(r.Steps), &rs)
		toolSteps := make([]toolStepDTO, 0)
		for _, step := range rs.Steps {
			for _, c := range step.Calls {
				if c.Name == "read_draft" || c.Name == "edit_draft" || c.Name == "commit_draft" {
					continue
				}
				sum := strings.TrimSpace(c.Summary)
				if sum == "" && strings.TrimSpace(c.Input) != "" {
					sum = toolview.Summarize(llm.ToolCall{
						Name:  c.Name,
						Input: json.RawMessage(c.Input),
					}, nil, loreTitles)
				}
				toolSteps = append(toolSteps, toolStepDTO{
					Name:    c.Name,
					Summary: sum,
				})
			}
		}
		editCount := len(rs.Edits)
		rewrite := editCount == 1 && rs.Original != "" && rs.Edits[0].Old == rs.Original
		out = append(out, revisionDTO{
			Kind:        r.Kind,
			Instruction: rs.Instruction,
			EditCount:   editCount,
			Rewrite:     rewrite,
			ToolSteps:   toolSteps,
			CreatedAt:   r.CreatedAt,
		})
	}
	return out
}
