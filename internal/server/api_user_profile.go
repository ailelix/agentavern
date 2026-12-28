package server

import (
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/chat"
	"github.com/ailelix/AgenTavern/internal/store"
	"github.com/ailelix/AgenTavern/internal/userprofile"
)

type userProfileLastRunDTO struct {
	Status     string   `json:"status"`
	Error      string   `json:"error"`
	Model      string   `json:"model"`
	CostUSD    *float64 `json:"cost_usd"`
	CostSource string   `json:"cost_source,omitempty"`
}

type userProfileDTO struct {
	Content     string                 `json:"content"`
	Unprocessed int64                  `json:"unprocessed"`
	LastRunAt   *string                `json:"last_run_at"`
	Running     bool                   `json:"running"`
	LastRun     *userProfileLastRunDTO `json:"last_run"`
}

type userProfileScopeChatDTO struct {
	ID        uint64 `json:"id"`
	Title     string `json:"title"`
	Mode      string `json:"mode"`
	Effective bool   `json:"effective"`
}

type userProfileScopeCardDTO struct {
	ID      uint64                    `json:"id"`
	Name    string                    `json:"name"`
	Enabled bool                      `json:"enabled"`
	Chats   []userProfileScopeChatDTO `json:"chats"`
}

func (s *Server) getUserProfile(c *gin.Context) {
	ctx := c.Request.Context()
	prof, err := s.store.GetUserProfile(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	unprocessed, err := s.store.CountUnprocessedSignals(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	latestRun, err := s.store.LatestAgentRunByKind(ctx, "user_profile")
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	content := string(prof.Content)
	if content == "" {
		content = userprofile.Template
	}

	var lastRunAt *string
	if prof.LastRunAt != nil {
		formatted := prof.LastRunAt.UTC().Format(time.RFC3339)
		lastRunAt = &formatted
	}

	var lastRun *userProfileLastRunDTO
	if latestRun != nil {
		lastRun = &userProfileLastRunDTO{
			Status:     latestRun.Status,
			Error:      latestRun.Error,
			Model:      latestRun.Model,
			CostUSD:    latestRun.CostUSD,
			CostSource: effectiveCostSource(latestRun.CostUSD, latestRun.CostSource),
		}
	}

	running := s.chat != nil && s.chat.UserProfileRunning()
	c.JSON(http.StatusOK, userProfileDTO{
		Content:     content,
		Unprocessed: unprocessed,
		LastRunAt:   lastRunAt,
		Running:     running,
		LastRun:     lastRun,
	})
}

func (s *Server) putUserProfile(c *gin.Context) {
	var req struct {
		Content *string `json:"content"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Content == nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "必须提供 content 字段")
		return
	}
	ctx := c.Request.Context()
	if err := s.store.SaveUserProfileContent(ctx, *req.Content); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	trimmed := strings.TrimSpace(*req.Content)
	if trimmed == "" || trimmed == strings.TrimSpace(userprofile.Template) {
		if err := s.store.ResetUserSignals(ctx); err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) deleteUserProfile(c *gin.Context) {
	if err := s.store.ClearUserProfile(c.Request.Context()); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) runUserProfile(c *gin.Context) {
	if s.chat == nil {
		writeErr(c, http.StatusInternalServerError, CodeInternal, "聊天服务未初始化")
		return
	}
	err := s.chat.ScheduleUserProfileNow(c.Request.Context())
	if err != nil {
		switch {
		case errors.Is(err, chat.ErrNoSignals):
			writeErr(c, http.StatusConflict, "no_signals", "当前没有待分析的新信号")
		case errors.Is(err, chat.ErrNoBackgroundProfile):
			writeErr(c, http.StatusConflict, "no_background_profile", "尚未配置后台模型或默认方案，请先在设置中配置")
		default:
			s.mapAndWriteErr(c, err)
		}
		return
	}
	c.Status(http.StatusAccepted)
}

func (s *Server) getUserProfileScope(c *gin.Context) {
	ctx := c.Request.Context()
	masterVal, _ := s.store.GetSetting(ctx, store.SettingUserProfileEnabled)
	master := strings.TrimSpace(masterVal) == "1"

	chars, err := s.store.ListCharacters(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	sort.Slice(chars, func(i, j int) bool {
		ni := strings.ToLower(chars[i].Name)
		nj := strings.ToLower(chars[j].Name)
		if ni != nj {
			return ni < nj
		}
		return chars[i].ID < chars[j].ID
	})

	out := make([]userProfileScopeCardDTO, 0, len(chars))
	for _, ch := range chars {
		chats, err := s.store.ListChatsByCharacter(ctx, ch.ID)
		if err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
		sort.Slice(chats, func(i, j int) bool {
			ti := strings.ToLower(chats[i].Title)
			tj := strings.ToLower(chats[j].Title)
			if ti != tj {
				return ti < tj
			}
			return chats[i].ID < chats[j].ID
		})
		chatDTOs := make([]userProfileScopeChatDTO, 0, len(chats))
		for _, ct := range chats {
			chatDTOs = append(chatDTOs, userProfileScopeChatDTO{
				ID:        ct.ID,
				Title:     ct.Title,
				Mode:      ct.UserProfileMode,
				Effective: userprofile.Effective(master, ch.UserProfileEnabled, ct.UserProfileMode),
			})
		}
		out = append(out, userProfileScopeCardDTO{
			ID:      ch.ID,
			Name:    ch.Name,
			Enabled: ch.UserProfileEnabled,
			Chats:   chatDTOs,
		})
	}

	c.JSON(http.StatusOK, out)
}

func (s *Server) putUserProfileScope(c *gin.Context) {
	var req struct {
		Cards []struct {
			ID      uint64 `json:"id"`
			Enabled bool   `json:"enabled"`
		} `json:"cards"`
		Chats []struct {
			ID   uint64 `json:"id"`
			Mode string `json:"mode"`
		} `json:"chats"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}

	cardsMap := make(map[uint64]bool, len(req.Cards))
	for _, item := range req.Cards {
		cardsMap[item.ID] = item.Enabled
	}
	chatsMap := make(map[uint64]string, len(req.Chats))
	for _, item := range req.Chats {
		chatsMap[item.ID] = item.Mode
	}

	if err := s.store.ApplyUserProfileScope(c.Request.Context(), cardsMap, chatsMap); err != nil {
		if errors.Is(err, store.ErrInvalidUserProfileMode) {
			writeErr(c, http.StatusBadRequest, CodeBadRequest, "聊天启用模式只能为空、on 或 off")
			return
		}
		s.mapAndWriteErr(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
