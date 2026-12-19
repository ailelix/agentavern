// Package chat implements the streaming chat service backed by Agent turns and polish/fix flows.
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/agent"
	"github.com/ailelix/AgenTavern/internal/catalog"
	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/jobs"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/macro"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
	"github.com/ailelix/AgenTavern/internal/userprofile"
)

const (
	backgroundWaitTimeout   = 90 * time.Second
	userProfileQueueKey     = uint64(0)
	defaultUserProfileBatch = 20
)

var (
	// ErrNoProfile is returned when neither the chat nor the default profile is configured.
	ErrNoProfile = errors.New("chat: no model profile configured")
	// ErrBusy is returned when a generation is already running for the same chat.
	ErrBusy = errors.New("chat: generation already in progress")
	// ErrCannotRegenerate is returned when the current leaf cannot be regenerated.
	ErrCannotRegenerate = errors.New("chat: current leaf must be a non-root assistant message")
	// ErrCannotPolish is returned when the target message is not an assistant message.
	ErrCannotPolish = errors.New("chat: target message must be an assistant message")
	// ErrNoSignals is returned when triggering user profile analysis with no unprocessed signals.
	ErrNoSignals = errors.New("chat: no unprocessed user profile signals")
	// ErrNoBackgroundProfile is returned when no background or default profile is available for user profile analysis.
	ErrNoBackgroundProfile = errors.New("chat: no background model profile configured")
)

// Event is emitted on the channel returned by Send, Regenerate, and Polish.
type Event struct {
	Kind    string // "delta" | "reasoning" | "scratch" | "tool_call" | "tool_result" | "draft_edit" | "done" | "error"
	Step    int
	Text    string
	Name    string
	Summary string
	Old     string
	New     string
	Message *model.Message // populated only when Kind == "done"
	Usage   model.TokenUsage
	Err     error
}

// StreamFunc matches llm.Stream for dependency injection in tests.
type StreamFunc func(ctx context.Context, target *llm.Target, req llm.Request) (<-chan llm.Event, error)

// BuildFunc matches prompt.Build for dependency injection in tests.
type BuildFunc func(in prompt.Input) (prompt.Built, error)

// Service orchestrates chats, Agent turns, polish/fix runs, and per-chat concurrency locks.
type Service struct {
	store         *store.Store
	catalog       *catalog.Service
	log           *slog.Logger
	jobs          *jobs.Queue
	stream        StreamFunc
	run           agent.RunFunc
	build         BuildFunc
	locks         sync.Map // chatID (uint64) -> *sync.Mutex
	userProfileMu sync.Mutex
}

// New constructs a chat Service using llm.Run and prompt.Build.
func New(st *store.Store, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		store: st,
		log:   log,
		jobs:  jobs.NewQueue(log),
		build: prompt.Build,
	}
}

// SetCatalog attaches the model catalog service for resolving Target metadata and pricing.
func (s *Service) SetCatalog(cat *catalog.Service) {
	s.catalog = cat
}

// Jobs returns the background job queue used by the service.
func (s *Service) Jobs() *jobs.Queue {
	return s.jobs
}

// SetRunFunc overrides the LLM runner (for testing).
func (s *Service) SetRunFunc(fn agent.RunFunc) {
	s.run = fn
}

// ScheduleCompaction enqueues a background compaction check for chatID.
func (s *Service) ScheduleCompaction(chatID uint64) {
	if s.jobs == nil {
		return
	}
	runFn := s.resolveRunFunc()
	s.jobs.Submit(chatID, "memory_compaction", func(jobCtx context.Context) error {
		compactor := memory.NewCompactor(s.store, s.log, memory.RunFunc(runFn))
		if ch, err := s.store.GetChat(jobCtx, chatID); err == nil {
			main, bg, err := s.resolveProfiles(jobCtx, ch)
			if err == nil && main != nil {
				compactor.SetContextWindow(main.contextTokens(), memory.LoadRatios(jobCtx, s.store))
			}
			if err == nil && bg != nil {
				compactor.Target = bg.Target
				var bgPresetID *uint64
				if bg.Profile != nil {
					bgPresetID = bg.Profile.PresetID
				}
				compPrompt, _ := s.store.BackgroundPrompts(jobCtx, bgPresetID)
				compactor.SystemPrompt = compPrompt
			}
		}
		compactor.OnCommitted = s.onCompactionCommitted
		return compactor.MaybeCompact(jobCtx, chatID)
	})
}

func (s *Service) userProfileMasterEnabled(ctx context.Context) bool {
	val, err := s.store.GetSetting(ctx, store.SettingUserProfileEnabled)
	if err != nil {
		return false
	}
	return strings.TrimSpace(val) == "1"
}

func (s *Service) userProfileEnabledFor(ctx context.Context, chat *model.Chat) (bool, error) {
	if chat == nil {
		return false, nil
	}
	master := s.userProfileMasterEnabled(ctx)
	if !master {
		return false, nil
	}
	ch, err := s.store.GetCharacter(ctx, chat.CharacterID)
	if err != nil {
		return false, err
	}
	return userprofile.Effective(master, ch.UserProfileEnabled, chat.UserProfileMode), nil
}

func (s *Service) renderCurrentUserProfile(ctx context.Context) (string, error) {
	p, err := s.store.GetUserProfile(ctx)
	if err != nil {
		return "", err
	}
	return userprofile.Render(string(p.Content)), nil
}

func (s *Service) onCompactionCommitted(ctx context.Context, chatID uint64) {
	if ch, err := s.store.GetChat(ctx, chatID); err == nil {
		if enabled, err := s.userProfileEnabledFor(ctx, ch); err == nil && enabled {
			if snap, err := s.renderCurrentUserProfile(ctx); err == nil {
				if err := s.store.SetChatUserProfileSnapshot(ctx, chatID, snap); err != nil {
					s.log.Warn("refresh user profile snapshot failed", "chat_id", chatID, "err", err)
				}
			}
		}
	}
	s.maybeScheduleUserProfile(ctx, true)
}

func (s *Service) userProfileBatchThreshold(ctx context.Context) int {
	val, err := s.store.GetSetting(ctx, store.SettingUserProfileBatch)
	if err != nil {
		return defaultUserProfileBatch
	}
	n, err := strconv.Atoi(strings.TrimSpace(val))
	if err != nil || n < 5 || n > 200 {
		return defaultUserProfileBatch
	}
	return n
}

func (s *Service) resolveUserProfileTarget(ctx context.Context) (*resolvedProfile, error) {
	trySetting := func(key string) *resolvedProfile {
		idStr, err := s.store.GetSetting(ctx, key)
		if err != nil || strings.TrimSpace(idStr) == "" {
			return nil
		}
		id, err := strconv.ParseUint(strings.TrimSpace(idStr), 10, 64)
		if err != nil || id == 0 {
			return nil
		}
		r, err := s.resolveOneProfile(ctx, id)
		if err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				s.log.Warn("resolve user profile target failed", "setting", key, "profile_id", id, "err", err)
			}
			return nil
		}
		return r
	}

	if r := trySetting(store.SettingBackgroundProfile); r != nil {
		return r, nil
	}
	if r := trySetting(store.SettingDefaultProfile); r != nil {
		return r, nil
	}
	return nil, ErrNoBackgroundProfile
}

// UserProfileRunning reports whether a user profile job is running or queued on the global queue.
func (s *Service) UserProfileRunning() bool {
	if s.jobs == nil {
		return false
	}
	for _, j := range s.jobs.Status(userProfileQueueKey) {
		if j.Name == "user_profile" && (j.State == "running" || j.State == "queued") {
			return true
		}
	}
	return false
}

func (s *Service) enqueueUserProfile(prof *resolvedProfile) {
	if s.jobs == nil || prof == nil {
		return
	}
	s.userProfileMu.Lock()
	defer s.userProfileMu.Unlock()
	for _, j := range s.jobs.Status(userProfileQueueKey) {
		if j.Name == "user_profile" && j.State == "queued" {
			return
		}
	}

	runFn := s.resolveRunFunc()
	var profID *uint64
	var profName string
	maxSteps := 16
	if prof.Profile != nil {
		id := prof.Profile.ID
		profID = &id
		profName = prof.Profile.Name
		if prof.Profile.MaxSteps > 0 {
			maxSteps = prof.Profile.MaxSteps
		}
	}
	target := prof.Target

	s.jobs.Submit(userProfileQueueKey, "user_profile", func(jobCtx context.Context) error {
		processed, err := userprofile.RunAgent(jobCtx, userprofile.AgentInput{
			Store:       s.store,
			Log:         s.log,
			Run:         userprofile.RunFunc(runFn),
			Target:      target,
			ProfileID:   profID,
			ProfileName: profName,
			MaxSteps:    maxSteps,
		})
		if err != nil {
			return err
		}
		if processed > 0 && s.userProfileMasterEnabled(jobCtx) {
			cnt, cErr := s.store.CountUnprocessedSignals(jobCtx)
			if cErr == nil && cnt >= int64(s.userProfileBatchThreshold(jobCtx)) {
				if nextProf, pErr := s.resolveUserProfileTarget(jobCtx); pErr == nil {
					s.enqueueUserProfile(nextProf)
				}
			}
		}
		return nil
	})
}

func (s *Service) maybeScheduleUserProfile(ctx context.Context, afterCompaction bool) {
	if s.jobs == nil || !s.userProfileMasterEnabled(ctx) {
		return
	}
	cnt, err := s.store.CountUnprocessedSignals(ctx)
	if err != nil || cnt == 0 {
		return
	}
	threshold := int64(s.userProfileBatchThreshold(ctx))
	if cnt < threshold && !afterCompaction {
		return
	}
	prof, err := s.resolveUserProfileTarget(ctx)
	if err != nil {
		s.log.Warn("skip user profile scheduling: no background profile", "err", err)
		return
	}
	s.enqueueUserProfile(prof)
}

// ScheduleUserProfileNow immediately enqueues a user profile analysis run regardless of threshold.
func (s *Service) ScheduleUserProfileNow(ctx context.Context) error {
	cnt, err := s.store.CountUnprocessedSignals(ctx)
	if err != nil {
		return err
	}
	if cnt == 0 {
		return ErrNoSignals
	}
	prof, err := s.resolveUserProfileTarget(ctx)
	if err != nil {
		return err
	}
	s.enqueueUserProfile(prof)
	return nil
}

func (s *Service) recordUserSignal(ctx context.Context, sig *model.UserSignal) {
	if err := s.store.AddUserSignal(ctx, sig); err != nil {
		s.log.Warn("record user signal failed", "kind", sig.Kind, "chat_id", sig.ChatID, "err", err)
		return
	}
	s.maybeScheduleUserProfile(ctx, false)
}

func (s *Service) recordSendSignals(ctx context.Context, chat *model.Chat, charID, userMsgID uint64) {
	if chat.CurrentLeafID != nil {
		prevLeaf, err := s.store.GetMessage(ctx, *chat.CurrentLeafID)
		if err != nil {
			s.log.Warn("load previous leaf for swipe signal failed", "chat_id", chat.ID, "err", err)
		} else if prevLeaf.Role == "assistant" {
			siblings, err := s.store.Children(ctx, prevLeaf.ParentID, chat.ID)
			if err != nil {
				s.log.Warn("load sibling replies for swipe signal failed", "chat_id", chat.ID, "err", err)
			} else {
				var rejected []uint64
				for _, sib := range siblings {
					if sib.Role == "assistant" && sib.ID != prevLeaf.ID {
						rejected = append(rejected, sib.ID)
					}
				}
				if len(rejected) > 0 {
					s.recordUserSignal(ctx, &model.UserSignal{
						Kind:        "swipe_choice",
						ChatID:      chat.ID,
						CharacterID: charID,
						MessageID:   prevLeaf.ID,
						RejectedIDs: rejected,
					})
				}
			}
		}
	}
	s.recordUserSignal(ctx, &model.UserSignal{
		Kind:        "user_message",
		ChatID:      chat.ID,
		CharacterID: charID,
		MessageID:   userMsgID,
	})
}

// RecordEditSignal records an "edit" user profile signal when an assistant message's content changed.
func (s *Service) RecordEditSignal(ctx context.Context, msg *model.Message, before, after string) {
	if msg == nil || msg.Role != "assistant" || before == after {
		return
	}
	ch, err := s.store.GetChat(ctx, msg.ChatID)
	if err != nil {
		s.log.Warn("load chat for edit signal failed", "chat_id", msg.ChatID, "err", err)
		return
	}
	enabled, err := s.userProfileEnabledFor(ctx, ch)
	if err != nil {
		s.log.Warn("check user profile enabled for edit signal failed", "chat_id", msg.ChatID, "err", err)
		return
	}
	if !enabled {
		return
	}
	s.recordUserSignal(ctx, &model.UserSignal{
		Kind:        "edit",
		ChatID:      ch.ID,
		CharacterID: ch.CharacterID,
		MessageID:   msg.ID,
		Before:      model.LongText(before),
		After:       model.LongText(after),
	})
}

// WaitJobs blocks until all pending background jobs for chatID complete or ctx expires.
func (s *Service) WaitJobs(ctx context.Context, chatID uint64) error {
	if s.jobs == nil {
		return nil
	}
	return s.jobs.Wait(ctx, chatID)
}

func (s *Service) waitPendingJobs(ctx context.Context, chatID uint64) {
	if s.jobs == nil {
		return
	}
	waitCtx, cancel := context.WithTimeout(ctx, backgroundWaitTimeout)
	defer cancel()
	if err := s.jobs.Wait(waitCtx, chatID); err != nil {
		s.log.Warn("wait for background jobs timed out or canceled", "chat_id", chatID, "err", err)
	}
}

// CreateChat creates a new chat with every greeting (first_mes, then the alternate greetings) as
// floor-0 Swipes, SillyTavern style: the first one is selected and the user swipes floor 0 to pick
// another. Each greeting gets its own initial state snapshot (template + its greeting overrides).
func (s *Service) CreateChat(ctx context.Context, characterID uint64, personaID *uint64, profileID *uint64) (*model.Chat, error) {
	ch, err := s.store.GetCharacter(ctx, characterID)
	if err != nil {
		return nil, fmt.Errorf("load character: %w", err)
	}

	resolvedPersonaID := personaID
	if resolvedPersonaID == nil {
		p, err := s.store.DefaultPersona(ctx)
		if err == nil {
			resolvedPersonaID = &p.ID
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("load default persona: %w", err)
		}
	} else {
		if _, err := s.store.GetPersona(ctx, *resolvedPersonaID); err != nil {
			return nil, fmt.Errorf("load persona: %w", err)
		}
	}

	resolvedProfileID := profileID
	if resolvedProfileID == nil {
		if defStr, err := s.store.GetSetting(ctx, store.SettingDefaultProfile); err == nil && strings.TrimSpace(defStr) != "" {
			if defID, pErr := strconv.ParseUint(strings.TrimSpace(defStr), 10, 64); pErr == nil && defID > 0 {
				if _, gErr := s.store.GetProfile(ctx, defID); gErr == nil {
					resolvedProfileID = &defID
				}
			}
		}
	} else {
		if _, err := s.store.GetProfile(ctx, *resolvedProfileID); err != nil {
			return nil, fmt.Errorf("load profile: %w", err)
		}
	}

	chat := &model.Chat{
		CharacterID: ch.ID,
		PersonaID:   resolvedPersonaID,
		ProfileID:   resolvedProfileID,
		Title:       ch.Name,
	}
	if userprofile.Effective(s.userProfileMasterEnabled(ctx), ch.UserProfileEnabled, "") {
		if snap, snapErr := s.renderCurrentUserProfile(ctx); snapErr == nil {
			chat.UserProfileSnapshot = model.LongText(snap)
		} else {
			s.log.Warn("snapshot user profile on chat create failed", "err", snapErr)
		}
	}
	if err := s.store.CreateChat(ctx, chat); err != nil {
		return nil, fmt.Errorf("create chat: %w", err)
	}
	if ch.LorebookID != nil && *ch.LorebookID > 0 {
		if _, lbErr := s.store.GetLorebook(ctx, *ch.LorebookID); lbErr == nil {
			if err := s.store.SetChatLorebooks(ctx, chat.ID, []uint64{*ch.LorebookID}); err != nil {
				return nil, fmt.Errorf("bind default lorebook: %w", err)
			}
		}
	}

	tpl, err := s.store.GetStateTemplate(ctx, ch.ID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("load state template: %w", err)
	}
	var baseData *state.OrderedValue
	var chatSchema state.Schema
	if tpl != nil {
		rawInitial := strings.TrimSpace(string(tpl.Initial))
		if rawInitial == "" {
			rawInitial = "{}"
		}
		baseData, err = state.ParseJSON([]byte(rawInitial))
		if err != nil {
			return nil, fmt.Errorf("parse initial state: %w", err)
		}
		chatSchema = tpl.Schema.Clone()
	}

	userName := "User"
	if resolvedPersonaID != nil {
		if p, pErr := s.store.GetPersona(ctx, *resolvedPersonaID); pErr == nil && p.Name != "" {
			userName = p.Name
		}
	}

	greetings := append([]string{ch.FirstMes}, ch.AltGreetings...)
	var firstID *uint64
	for idx, text := range greetings {
		if text == "" {
			continue
		}
		var initStateData *state.OrderedValue
		if tpl != nil {
			initStateData = baseData
			if ops := tpl.GreetingOverrides[idx]; len(ops) > 0 {
				var schema state.Schema
				initStateData, schema, _ = state.Apply(baseData, tpl.Schema.Clone(), ops)
				// The chat has one schema: keep the union of what every greeting introduces.
				chatSchema = state.MergeSchemas(chatSchema, schema)
			}
		}
		content := s.renderGreeting(ctx, ch, chat.ID, userName, idx, text, initStateData)
		msg := &model.Message{
			ChatID:  chat.ID,
			Role:    "assistant",
			Content: model.LongText(content),
			Status:  "committed",
		}
		if err := s.store.AppendMessage(ctx, msg); err != nil {
			return nil, fmt.Errorf("append greeting: %w", err)
		}
		if initStateData != nil {
			snapBytes, err := json.Marshal(initStateData)
			if err != nil {
				return nil, fmt.Errorf("marshal initial state: %w", err)
			}
			snap := &model.StateSnapshot{
				ChatID:    chat.ID,
				MessageID: msg.ID,
				Data:      model.LongText(snapBytes),
			}
			if err := s.store.SaveSnapshot(ctx, snap); err != nil {
				return nil, fmt.Errorf("save initial snapshot: %w", err)
			}
			if err := s.store.UpdateMessageSnapshot(ctx, msg.ID, &snap.ID); err != nil {
				return nil, fmt.Errorf("link greeting snapshot: %w", err)
			}
		}
		if firstID == nil {
			id := msg.ID
			firstID = &id
		}
	}

	if tpl != nil {
		if err := s.store.SaveStateSchema(ctx, &model.StateSchema{
			ChatID: chat.ID,
			Schema: chatSchema,
		}); err != nil {
			return nil, fmt.Errorf("save state schema: %w", err)
		}
	}
	if firstID != nil {
		if err := s.store.SetCurrentLeaf(ctx, chat.ID, firstID); err != nil {
			return nil, fmt.Errorf("select first greeting: %w", err)
		}
		chat.CurrentLeafID = firstID
	}

	return chat, nil
}

// renderGreeting evaluates a greeting's dynamic macros and EJS against its initial state.
// Static macros such as {{user}}/{{char}} are preserved verbatim for display-time substitution.
// A failed EJS render yields an empty greeting rather than leaking template code.
func (s *Service) renderGreeting(ctx context.Context, ch *model.Character, chatID uint64, userName string, idx int, text string, initStateData *state.OrderedValue) string {
	hasMacro := strings.Contains(text, "{{")
	hasEJSTag := strings.Contains(text, "<%")
	if !hasMacro && !hasEJSTag {
		return text
	}

	vars, err := s.loadVarsEnv(ctx, ch.ID, chatID, initStateData)
	if err != nil {
		s.log.Warn("load greeting macro vars failed", "chat_id", chatID, "err", err)
		if hasEJSTag {
			return ""
		}
		vars = macro.Vars{}
	}

	now := time.Now()
	eng := macro.New(macro.Env{
		ChatID: chatID,
		Now:    now,
		Vars:   vars,
	})
	res := eng.Eval(text, macro.EvalOptions{
		Source:      "char:greeting",
		DynamicOnly: true,
	})
	if !strings.Contains(res.Text, "<%") {
		return res.Text
	}

	renderer, err := ejs.NewRenderer(ejs.Env{
		Message:   vars.Message,
		Chat:      vars.Chat,
		Character: vars.Character,
		Global:    vars.Global,
		Initial:   vars.Initial,
		ChatID:    chatID,
		Now:       now,
		UserName:  userName,
		CharName:  ch.Name,
		CharData:  envCharDataFrom(ch),
	})
	if err != nil {
		s.log.Warn("init greeting ejs renderer failed", "chat_id", chatID, "err", err)
		return ""
	}
	if locals := eng.LocalVars(); len(locals) > 0 {
		if err := renderer.SetLocalVars(locals); err != nil {
			s.log.Warn("sync greeting macro local vars failed", "chat_id", chatID, "err", err)
		}
	}
	if lore, lbBooks, _ := s.store.ChatLoreEntries(ctx, chatID); len(lore) > 0 {
		rt := prompt.NewPTRuntime(renderer, lbBooks, lore, prompt.StaticMacros{Char: ch.Name, User: userName})
		rt.SetMacroEngine(eng)
		rt.RunPreload()
	}
	rendered, err := renderer.Render(res.Text)
	if err != nil {
		s.log.Warn("render greeting ejs failed", "chat_id", chatID, "greeting", idx, "err", err)
		return ""
	}
	return rendered
}

// Send applies storage-side user regexes, appends the user message, and runs an Agent turn.
func (s *Service) Send(ctx context.Context, chatID uint64, text string, injects ...prompt.ScriptInject) (<-chan Event, error) {
	mu := s.chatLock(chatID)
	if !mu.TryLock() {
		return nil, ErrBusy
	}

	unlockOnErr := true
	defer func() {
		if unlockOnErr {
			mu.Unlock()
		}
	}()

	s.waitPendingJobs(ctx, chatID)

	turnCtx, err := s.loadTurnContext(ctx, chatID)
	if err != nil {
		return nil, err
	}
	turnCtx.scriptInjects = filterScriptInjects(injects)

	var userSnapID *uint64
	if turnCtx.chat.CurrentLeafID != nil {
		branch, err := s.store.Branch(ctx, *turnCtx.chat.CurrentLeafID)
		if err != nil {
			return nil, fmt.Errorf("load branch snapshot: %w", err)
		}
		userSnapID = latestSnapshotID(branch)
	}

	// Apply storage-side user regex (placement 1, promptSide=false) before persisting.
	userRules := prompt.Select(turnCtx.regexes, 1, false)
	storedText := prompt.ApplyScripts(userRules, text, 0, turnCtx.macros)

	userMsg := &model.Message{
		ChatID:          turnCtx.chat.ID,
		ParentID:        turnCtx.chat.CurrentLeafID,
		Role:            "user",
		Content:         model.LongText(storedText),
		Status:          "committed",
		StateSnapshotID: userSnapID,
	}
	if err := s.store.AppendMessage(ctx, userMsg); err != nil {
		return nil, fmt.Errorf("append user message: %w", err)
	}
	if turnCtx.userProfileEnabled {
		s.recordSendSignals(ctx, turnCtx.chat, turnCtx.char.ID, userMsg.ID)
	}

	ch, err := s.startTurn(ctx, mu, turnCtx, userMsg.ID)
	if err != nil {
		return nil, err
	}
	unlockOnErr = false
	return ch, nil
}

// Regenerate generates a new Swipe sibling for the current assistant leaf's parent user message.
func (s *Service) Regenerate(ctx context.Context, chatID uint64, injects ...prompt.ScriptInject) (<-chan Event, error) {
	mu := s.chatLock(chatID)
	if !mu.TryLock() {
		return nil, ErrBusy
	}

	unlockOnErr := true
	defer func() {
		if unlockOnErr {
			mu.Unlock()
		}
	}()

	s.waitPendingJobs(ctx, chatID)

	turnCtx, err := s.loadTurnContext(ctx, chatID)
	if err != nil {
		return nil, err
	}
	turnCtx.scriptInjects = filterScriptInjects(injects)
	if turnCtx.chat.CurrentLeafID == nil {
		return nil, ErrCannotRegenerate
	}
	leaf, err := s.store.GetMessage(ctx, *turnCtx.chat.CurrentLeafID)
	if err != nil {
		return nil, fmt.Errorf("load current leaf: %w", err)
	}
	// A user leaf means the last turn failed or was stopped before a reply was
	// stored: regenerating retries it. Greetings (no parent) cannot be regenerated.
	parentID := leaf.ID
	if leaf.Role != "user" {
		if leaf.Role != "assistant" || leaf.ParentID == nil {
			return nil, ErrCannotRegenerate
		}
		parentID = *leaf.ParentID
	}

	ch, err := s.startTurn(ctx, mu, turnCtx, parentID)
	if err != nil {
		return nil, err
	}
	unlockOnErr = false
	return ch, nil
}

// Polish edits an existing assistant message in place using draft tools.
// mode is "polish" (instruction optional) or "fix" (instruction required).
func (s *Service) Polish(ctx context.Context, messageID uint64, mode, instruction string) (<-chan Event, error) {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = "polish"
	}
	if mode != "polish" && mode != "fix" {
		return nil, fmt.Errorf("invalid polish mode %q", mode)
	}
	if mode == "fix" && strings.TrimSpace(instruction) == "" {
		return nil, errors.New("chat: fix mode requires instruction")
	}

	targetMsg, err := s.store.GetMessage(ctx, messageID)
	if err != nil {
		return nil, fmt.Errorf("load message: %w", err)
	}
	if targetMsg.Role != "assistant" {
		return nil, ErrCannotPolish
	}

	mu := s.chatLock(targetMsg.ChatID)
	if !mu.TryLock() {
		return nil, ErrBusy
	}

	unlockOnErr := true
	defer func() {
		if unlockOnErr {
			mu.Unlock()
		}
	}()

	s.waitPendingJobs(ctx, targetMsg.ChatID)

	turnCtx, err := s.loadTurnContext(ctx, targetMsg.ChatID)
	if err != nil {
		return nil, err
	}
	branch, err := s.store.Branch(ctx, targetMsg.ID)
	if err != nil {
		return nil, fmt.Errorf("load branch: %w", err)
	}
	ws, err := s.loadWorkingState(ctx, turnCtx.char.ID, turnCtx.stateSchema, branch)
	if err != nil {
		return nil, err
	}
	activeMem, err := s.loadActiveMemory(ctx, targetMsg.ID)
	if err != nil {
		return nil, err
	}
	rawWindow := memory.RawWindow(branch, activeMem)
	var initData *state.OrderedValue
	if ws != nil && ws.HasState() {
		initData = ws.InitialData
	}
	renderer, _, err := s.buildRenderer(ctx, turnCtx.char, targetMsg.ChatID, turnCtx.macros.User, turnCtx.preset, initData, branch)
	if err != nil {
		return nil, err
	}

	if turnCtx.userProfileEnabled {
		trimmedInst := strings.TrimSpace(instruction)
		if mode == "fix" || (mode == "polish" && trimmedInst != "") {
			s.recordUserSignal(ctx, &model.UserSignal{
				Kind:        mode,
				ChatID:      turnCtx.chat.ID,
				CharacterID: turnCtx.char.ID,
				MessageID:   targetMsg.ID,
				Text:        model.LongText(trimmedInst),
			})
		}
	}

	out := make(chan Event, 64)
	go func() {
		defer close(out)
		defer mu.Unlock()
		agent.RunPolish(ctx, agent.PolishInput{
			Store:        s.store,
			Log:          s.log,
			RunFn:        s.resolveRunFunc(),
			BuildFn:      s.resolveBuildFunc(),
			Chat:         turnCtx.chat,
			Character:    turnCtx.char,
			Persona:      turnCtx.persona,
			Preset:       turnCtx.preset,
			Lore:         turnCtx.lore,
			Lorebooks:    turnCtx.lorebooks,
			Regex:        turnCtx.regexes,
			Branch:       branch,
			PromptBranch: rawWindow,
			Memory:       activeMem,
			UserProfile:  turnCtx.userProfile,
			Target:       turnCtx.target,
			TargetMsg:    targetMsg,
			Mode:         mode,
			Instruction:  instruction,
			Macros:       turnCtx.macros,
			Model:        turnCtx.target.Model,
			StateView:    agent.FormatStatePrompt(ws),
			Render:       renderer.Render,
			Renderer:     renderer,
			Skills:       turnCtx.skills,
		}, func(ev agent.Event) {
			forwardAgentEvent(ctx, out, ev)
		})
	}()

	unlockOnErr = false
	return out, nil
}

// PromptMessage represents a raw prompt message passed to Generate(mode="raw").
type PromptMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// GenerateRequest configures a tool-free, non-persisted generation call for compat scripts.
type GenerateRequest struct {
	Mode      string          `json:"mode"` // "generate" | "raw"
	UserInput string          `json:"user_input"`
	Prompts   []PromptMessage `json:"prompts"`
}

// Generate performs a single-step, tool-free generation without persisting messages or runs.
func (s *Service) Generate(ctx context.Context, chatID uint64, req GenerateRequest) (string, error) {
	mode := strings.TrimSpace(req.Mode)
	if mode != "generate" && mode != "raw" {
		return "", fmt.Errorf("invalid generate mode %q", mode)
	}

	genCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	var target *llm.Target
	var llmReq llm.Request

	if mode == "generate" {
		tc, err := s.loadTurnContext(genCtx, chatID)
		if err != nil {
			return "", err
		}
		target = tc.target

		var branch []model.Message
		if tc.chat.CurrentLeafID != nil {
			b, bErr := s.store.Branch(genCtx, *tc.chat.CurrentLeafID)
			if bErr != nil {
				return "", fmt.Errorf("load branch: %w", bErr)
			}
			branch = b
		}
		var activeMem *model.MemoryVersion
		if tc.chat.CurrentLeafID != nil {
			m, mErr := s.loadActiveMemory(genCtx, *tc.chat.CurrentLeafID)
			if mErr != nil {
				return "", mErr
			}
			activeMem = m
		}
		rawWindow := memory.RawWindow(branch, activeMem)
		envBranch := branch
		if strings.TrimSpace(req.UserInput) != "" {
			userMsg := model.Message{
				Role:    "user",
				Content: model.LongText(req.UserInput),
			}
			rawWindow = append(rawWindow, userMsg)
			envBranch = append(append([]model.Message(nil), branch...), userMsg)
		}

		ws, err := s.loadWorkingState(genCtx, tc.char.ID, tc.stateSchema, branch)
		if err != nil {
			return "", err
		}
		var initData *state.OrderedValue
		if ws != nil && ws.HasState() {
			initData = ws.InitialData
		}
		renderer, chatVars, err := s.buildRenderer(genCtx, tc.char, tc.chat.ID, tc.macros.User, tc.preset, initData, envBranch)
		if err != nil {
			return "", err
		}
		genMacros := prompt.StaticMacrosFrom(tc.char, tc.persona, tc.target.Model)
		if genMacros.Char == "" {
			genMacros.Char = tc.macros.Char
		}
		if tc.persona == nil && tc.macros.User != "" {
			genMacros.User = tc.macros.User
		}
		ptRT := prompt.NewPTRuntime(renderer, tc.lorebooks, tc.lore, genMacros)
		ptRT.LoadStickyFromVars(chatVars)
		ptRT.SetMacroEngine(macro.New(prompt.MacroEnvFrom(genMacros, envBranch, renderer)))
		kwStep := agent.ScanKeywordsWithPT(envBranch, rawWindow, tc.lore, genMacros, renderer.Render, ptRT)
		// Ensure preload/preprocessing still run when ScanKeywordsWithPT returns early (empty branch or lore).
		ptRT.RunPreload()
		_ = ptRT.RunPreprocessing()

		buildBranch := slices.Clone(rawWindow)
		if kwStep != nil && len(buildBranch) > 0 && buildBranch[len(buildBranch)-1].Role == "user" {
			kwJSON, mErr := json.Marshal(llm.ToolEvents{Steps: []llm.ToolStep{*kwStep}})
			if mErr != nil {
				return "", fmt.Errorf("marshal keyword tool events: %w", mErr)
			}
			buildBranch = append(buildBranch, model.Message{
				Role:       "assistant",
				Content:    "",
				ToolEvents: model.LongText(kwJSON),
			})
		}

		built, err := s.resolveBuildFunc()(prompt.Input{
			Character:   tc.char,
			Persona:     tc.persona,
			Preset:      tc.preset,
			Lore:        tc.lore,
			Lorebooks:   tc.lorebooks,
			Regex:       tc.regexes,
			Branch:      buildBranch,
			Memory:      activeMem,
			UserProfile: tc.userProfile,
			StateView:   agent.FormatStatePrompt(ws),
			Model:       tc.target.Model,
			Render:      renderer.Render,
			Renderer:    renderer,
			PT:          ptRT,
		})
		if err != nil {
			return "", fmt.Errorf("build prompt: %w", err)
		}
		llmReq = built.Request
	} else {
		ch, err := s.store.GetChat(genCtx, chatID)
		if err != nil {
			return "", fmt.Errorf("load chat: %w", err)
		}
		mainRes, _, err := s.resolveProfiles(genCtx, ch)
		if err != nil {
			return "", err
		}
		target = mainRes.Target
		msgs := make([]llm.Message, 0, len(req.Prompts)+1)
		for _, pm := range req.Prompts {
			role := strings.TrimSpace(pm.Role)
			if role != "system" && role != "user" && role != "assistant" {
				return "", fmt.Errorf("invalid prompt role %q", pm.Role)
			}
			msgs = append(msgs, llm.Message{
				Role:  role,
				Parts: []llm.Part{{Text: pm.Content}},
			})
		}
		if strings.TrimSpace(req.UserInput) != "" {
			msgs = append(msgs, llm.Message{
				Role:  "user",
				Parts: []llm.Part{{Text: req.UserInput}},
			})
		}
		if len(msgs) == 0 {
			return "", errors.New("raw mode requires prompts or user_input")
		}
		llmReq = llm.Request{Messages: msgs}
	}

	evCh, err := s.resolveRunFunc()(genCtx, target, llmReq, nil, 1, "none")
	if err != nil {
		return "", llm.SanitizeError(err, target.SecretValues()...)
	}

	var out strings.Builder
	for ev := range evCh {
		switch ev.Kind {
		case llm.EventText:
			out.WriteString(ev.Text)
		case llm.EventError:
			return "", llm.SanitizeError(ev.Err, target.SecretValues()...)
		case llm.EventDone:
			return out.String(), nil
		}
	}
	return out.String(), nil
}

type resolvedProfile struct {
	Profile *model.ModelProfile
	Target  *llm.Target
	Preset  []model.PresetEntry
	Regex   []model.RegexScript
	Catalog *model.CatalogModel
}

// contextTokens is the model's context window (user override, else catalog), or the default
// when neither knows it.
func (r *resolvedProfile) contextTokens() int {
	if r != nil && r.Catalog != nil && r.Catalog.Context > 0 {
		return r.Catalog.Context
	}
	return memory.DefaultMaxContextTokens
}

type turnContext struct {
	chat               *model.Chat
	char               *model.Character
	persona            *model.Persona
	preset             []model.PresetEntry
	lore               []model.LoreEntry
	lorebooks          map[uint64]string
	skills             []model.Skill
	regexes            []model.RegexScript
	target             *llm.Target
	bgTarget           *llm.Target
	bgPresetID         *uint64
	profileID          *uint64
	profileName        string
	macros             prompt.Macros
	maxSteps           int
	maxContextTokens   int
	reviewEnabled      bool
	extractorEnabled   bool
	stateSchema        *state.Schema
	scriptInjects      []prompt.ScriptInject
	userProfile        string
	userProfileEnabled bool
}

func filterScriptInjects(in []prompt.ScriptInject) []prompt.ScriptInject {
	if len(in) == 0 {
		return nil
	}
	var out []prompt.ScriptInject
	for _, item := range in {
		role := strings.TrimSpace(item.Role)
		if role != "system" && role != "user" && role != "assistant" {
			continue
		}
		if strings.TrimSpace(item.Content) == "" {
			continue
		}
		out = append(out, prompt.ScriptInject{
			Role:    role,
			Content: item.Content,
		})
	}
	return out
}

func (s *Service) loadTurnContext(ctx context.Context, chatID uint64) (*turnContext, error) {
	chat, err := s.store.GetChat(ctx, chatID)
	if err != nil {
		return nil, fmt.Errorf("load chat: %w", err)
	}
	mainProf, bgProf, err := s.resolveProfiles(ctx, chat)
	if err != nil {
		return nil, err
	}
	char, err := s.store.GetCharacter(ctx, chat.CharacterID)
	if err != nil {
		return nil, fmt.Errorf("load character: %w", err)
	}

	var persona *model.Persona
	userName := "User"
	if chat.PersonaID != nil {
		p, err := s.store.GetPersona(ctx, *chat.PersonaID)
		if err != nil {
			return nil, fmt.Errorf("load persona: %w", err)
		}
		persona = p
		if p.Name != "" {
			userName = p.Name
		}
	}

	lore, lorebooks, err := s.store.ChatLoreEntries(ctx, chat.ID)
	if err != nil {
		return nil, fmt.Errorf("load chat lore entries: %w", err)
	}

	skills, err := s.store.ChatSkills(ctx, chat.ID)
	if err != nil {
		return nil, fmt.Errorf("load chat skills: %w", err)
	}

	globalRx, err := s.store.ListRegexScripts(ctx, "global", 0)
	if err != nil {
		return nil, fmt.Errorf("load global regex: %w", err)
	}
	charRx, err := s.store.ListRegexScripts(ctx, "character", char.ID)
	if err != nil {
		return nil, fmt.Errorf("load character regex: %w", err)
	}

	var allRegex []model.RegexScript
	allRegex = append(allRegex, globalRx...)
	allRegex = append(allRegex, mainProf.Regex...)
	allRegex = append(allRegex, charRx...)

	maxSteps := mainProf.Profile.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 6
	}

	maxContextTokens := mainProf.contextTokens()

	var bgPresetID *uint64
	if bgProf.Profile != nil {
		bgPresetID = bgProf.Profile.PresetID
	}

	var stateSchema *state.Schema
	if ss, err := s.store.GetStateSchema(ctx, chat.ID); err == nil {
		sc := ss.Schema.Clone()
		stateSchema = &sc
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("load state schema: %w", err)
	}

	var profID *uint64
	var profName string
	if mainProf.Profile != nil {
		id := mainProf.Profile.ID
		profID = &id
		profName = mainProf.Profile.Name
	}

	upEnabled := userprofile.Effective(s.userProfileMasterEnabled(ctx), char.UserProfileEnabled, chat.UserProfileMode)
	var upSnap string
	if upEnabled {
		upSnap = string(chat.UserProfileSnapshot)
		if upSnap == "" {
			if rendered, rErr := s.renderCurrentUserProfile(ctx); rErr == nil && rendered != "" {
				if sErr := s.store.SetChatUserProfileSnapshot(ctx, chat.ID, rendered); sErr != nil {
					s.log.Warn("backfill user profile snapshot failed", "chat_id", chat.ID, "err", sErr)
				}
				chat.UserProfileSnapshot = model.LongText(rendered)
				upSnap = rendered
			}
		}
	}

	return &turnContext{
		chat:               chat,
		char:               char,
		persona:            persona,
		preset:             mainProf.Preset,
		lore:               lore,
		lorebooks:          lorebooks,
		skills:             skills,
		regexes:            allRegex,
		target:             mainProf.Target,
		bgTarget:           bgProf.Target,
		bgPresetID:         bgPresetID,
		profileID:          profID,
		profileName:        profName,
		macros:             prompt.Macros{Char: char.Name, User: userName},
		maxSteps:           maxSteps,
		maxContextTokens:   maxContextTokens,
		reviewEnabled:      mainProf.Profile.ReviewEnabled,
		extractorEnabled:   mainProf.Profile.StateExtractorEnabled,
		stateSchema:        stateSchema,
		userProfile:        upSnap,
		userProfileEnabled: upEnabled,
	}, nil
}

func (s *Service) resolveOneProfile(ctx context.Context, profileID uint64) (*resolvedProfile, error) {
	prof, err := s.store.GetProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	prov, err := s.store.ProviderWithKey(ctx, prof.ProviderID)
	if err != nil {
		return nil, err
	}
	var cm *model.CatalogModel
	if s.catalog != nil {
		if found, ok := s.catalog.Lookup(prof.ModelID, prov.CatalogProviderID()); ok {
			cm = found
		}
	}
	pm, err := s.store.GetProviderModel(ctx, prov.ID, prof.ModelID)
	if err != nil {
		return nil, fmt.Errorf("load provider model: %w", err)
	}
	res := &resolvedProfile{
		Profile: prof,
		Target:  llm.ResolveModel(prov, prof, cm, pm),
		Catalog: pm.Effective(cm, prof.ModelID),
	}
	if prof.PresetID != nil && *prof.PresetID > 0 {
		entries, err := s.store.ListPresetEntries(ctx, *prof.PresetID)
		if err != nil {
			return nil, fmt.Errorf("load preset entries: %w", err)
		}
		rx, err := s.store.ListRegexScripts(ctx, "preset", *prof.PresetID)
		if err != nil {
			return nil, fmt.Errorf("load preset regex: %w", err)
		}
		res.Preset = entries
		res.Regex = rx
	}
	return res, nil
}

func (s *Service) resolveProfiles(ctx context.Context, ch *model.Chat) (main *resolvedProfile, bg *resolvedProfile, err error) {
	if ch != nil && ch.ProfileID != nil && *ch.ProfileID > 0 {
		r, rErr := s.resolveOneProfile(ctx, *ch.ProfileID)
		if rErr == nil {
			main = r
		} else if !errors.Is(rErr, gorm.ErrRecordNotFound) {
			return nil, nil, fmt.Errorf("load chat profile: %w", rErr)
		}
	}
	if main == nil {
		idStr, gErr := s.store.GetSetting(ctx, store.SettingDefaultProfile)
		if gErr != nil || strings.TrimSpace(idStr) == "" {
			return nil, nil, ErrNoProfile
		}
		id, pErr := strconv.ParseUint(strings.TrimSpace(idStr), 10, 64)
		if pErr != nil || id == 0 {
			return nil, nil, ErrNoProfile
		}
		r, rErr := s.resolveOneProfile(ctx, id)
		if errors.Is(rErr, gorm.ErrRecordNotFound) {
			return nil, nil, ErrNoProfile
		}
		if rErr != nil {
			return nil, nil, fmt.Errorf("load default profile: %w", rErr)
		}
		main = r
	}

	if bgStr, gErr := s.store.GetSetting(ctx, store.SettingBackgroundProfile); gErr == nil && strings.TrimSpace(bgStr) != "" {
		if bgID, pErr := strconv.ParseUint(strings.TrimSpace(bgStr), 10, 64); pErr == nil && bgID > 0 {
			r, rErr := s.resolveOneProfile(ctx, bgID)
			if rErr == nil {
				if r.Profile.PresetID == nil {
					if bp, bErr := s.store.EnsureBackgroundPreset(ctx); bErr == nil {
						if entries, eErr := s.store.ListPresetEntries(ctx, bp.ID); eErr == nil {
							r.Preset = entries
						}
					}
				}
				return main, r, nil
			}
			if !errors.Is(rErr, gorm.ErrRecordNotFound) {
				s.log.Warn("load background profile failed, falling back to main", "profile_id", bgID, "err", rErr)
			}
		}
	}

	profCopy := *main.Profile
	profCopy.PresetID = nil
	var bgEntries []model.PresetEntry
	if bp, bErr := s.store.EnsureBackgroundPreset(ctx); bErr == nil {
		profCopy.PresetID = &bp.ID
		if entries, eErr := s.store.ListPresetEntries(ctx, bp.ID); eErr == nil {
			bgEntries = entries
		}
	}
	bg = &resolvedProfile{
		Profile: &profCopy,
		Target:  main.Target,
		Preset:  bgEntries,
		Catalog: main.Catalog,
	}
	return main, bg, nil
}

func (s *Service) startTurn(ctx context.Context, mu *sync.Mutex, tc *turnContext, parentMsgID uint64) (<-chan Event, error) {
	branch, err := s.store.Branch(ctx, parentMsgID)
	if err != nil {
		return nil, fmt.Errorf("load branch: %w", err)
	}

	activeMem, err := s.loadActiveMemory(ctx, parentMsgID)
	if err != nil {
		return nil, err
	}
	rawWindow := memory.RawWindow(branch, activeMem)

	ws, err := s.loadWorkingState(ctx, tc.char.ID, tc.stateSchema, branch)
	if err != nil {
		return nil, err
	}
	stateView := agent.FormatStatePrompt(ws)

	var initData *state.OrderedValue
	if ws != nil && ws.HasState() {
		initData = ws.InitialData
	}
	renderer, chatVars, err := s.buildRenderer(ctx, tc.char, tc.chat.ID, tc.macros.User, tc.preset, initData, branch)
	if err != nil {
		return nil, err
	}

	out := make(chan Event, 64)
	go func() {
		defer close(out)
		defer mu.Unlock()
		agent.RunTurn(ctx, agent.TurnInput{
			Store:            s.store,
			Log:              s.log,
			RunFn:            s.resolveRunFunc(),
			BuildFn:          s.resolveBuildFunc(),
			Chat:             tc.chat,
			Character:        tc.char,
			Persona:          tc.persona,
			Preset:           tc.preset,
			Lore:             tc.lore,
			Lorebooks:        tc.lorebooks,
			Regex:            tc.regexes,
			Branch:           branch,
			PromptBranch:     rawWindow,
			Memory:           activeMem,
			UserProfile:      tc.userProfile,
			Target:           tc.target,
			ParentMsgID:      parentMsgID,
			MaxSteps:         tc.maxSteps,
			MaxContextTokens: tc.maxContextTokens,
			ReviewEnabled:    tc.reviewEnabled,
			Macros:           tc.macros,
			ProfileID:        tc.profileID,
			ProfileName:      tc.profileName,
			Model:            tc.target.Model,
			State:            ws,
			StateView:        stateView,
			Render:           renderer.Render,
			Renderer:         renderer,
			ChatVars:         chatVars,
			ScriptInjects:    tc.scriptInjects,
			Skills:           tc.skills,
			OnCommitted: func(c agent.TurnCommit) {
				s.persistStickyInjects(ctx, tc.chat.ID, c.StickyInjects)
				s.persistDirtyVars(ctx, tc.chat.ID, c.AssistantMsg, renderer.DirtyVars())
				runFn := s.resolveRunFunc()
				compPrompt, extPrompt := s.store.BackgroundPrompts(ctx, tc.bgPresetID)
				if tc.extractorEnabled && tc.stateSchema != nil && s.jobs != nil {
					bgTarget := tc.bgTarget
					if bgTarget == nil {
						bgTarget = tc.target
					}
					s.jobs.Submit(tc.chat.ID, "state_extract", func(jobCtx context.Context) error {
						return agent.RunStateExtract(jobCtx, agent.ExtractInput{
							Store:            s.store,
							Log:              s.log,
							RunFn:            runFn,
							ChatID:           tc.chat.ID,
							AssistantMsgID:   c.AssistantMsg.ID,
							ParentSnapshotID: c.BaseSnapshotID,
							Target:           bgTarget,
							SystemPrompt:     extPrompt,
							InitialStateView: c.InitialStateView,
							MainPatches:      c.MainPatches,
							UserText:         c.UserText,
							AssistantText:    string(c.AssistantMsg.Content),
						})
					})
				}
				if s.jobs != nil && c.AssistantMsg != nil {
					msgID := c.AssistantMsg.ID
					jobName := "memory_compaction"
					if mode, err := s.store.GetSetting(ctx, store.SettingMemoryUpdateMode); err == nil && strings.TrimSpace(mode) == "every_reply" {
						jobName = "memory_update"
					}
					bgTarget := tc.bgTarget
					if bgTarget == nil {
						bgTarget = tc.target
					}
					s.jobs.Submit(tc.chat.ID, jobName, func(jobCtx context.Context) error {
						compactor := memory.NewCompactor(s.store, s.log, memory.RunFunc(runFn))
						compactor.SetContextWindow(tc.maxContextTokens, memory.LoadRatios(jobCtx, s.store))
						compactor.Target = bgTarget
						compactor.SystemPrompt = compPrompt
						compactor.OnCommitted = s.onCompactionCommitted
						return compactor.ProcessAfterTurn(jobCtx, tc.chat.ID, msgID)
					})
				}
			},
		}, func(ev agent.Event) {
			forwardAgentEvent(ctx, out, ev)
		})
	}()
	return out, nil
}

func (s *Service) loadWorkingState(ctx context.Context, charID uint64, schema *state.Schema, branch []model.Message) (*agent.WorkingState, error) {
	if schema == nil || schema.Root == nil {
		return nil, nil
	}
	baseSnapID := latestSnapshotID(branch)
	var data *state.OrderedValue
	if baseSnapID != nil {
		snap, err := s.store.GetSnapshotByID(ctx, *baseSnapID)
		if err != nil {
			return nil, fmt.Errorf("load state snapshot %d: %w", *baseSnapID, err)
		}
		parsed, err := state.ParseJSON([]byte(snap.Data))
		if err != nil {
			return nil, fmt.Errorf("parse state snapshot %d: %w", *baseSnapID, err)
		}
		data = parsed
	} else if tpl, err := s.store.GetStateTemplate(ctx, charID); err == nil && strings.TrimSpace(string(tpl.Initial)) != "" {
		parsed, err := state.ParseJSON([]byte(tpl.Initial))
		if err != nil {
			return nil, fmt.Errorf("parse fallback initial state: %w", err)
		}
		data = parsed
	} else {
		data = &state.OrderedValue{Kind: state.KindObject}
	}
	return agent.NewWorkingState(data, *schema, baseSnapID), nil
}

func (s *Service) loadVarsMap(ctx context.Context, scope string, ownerID uint64) (map[string]any, error) {
	rawVars, err := s.store.GetVariables(ctx, scope, ownerID)
	if err != nil {
		return nil, fmt.Errorf("load %s variables: %w", scope, err)
	}
	var vars map[string]any
	if len(rawVars) > 0 {
		if err := json.Unmarshal(rawVars, &vars); err != nil {
			s.log.Warn("unmarshal variables failed, using empty map", "scope", scope, "owner_id", ownerID, "err", err)
			vars = map[string]any{}
		}
	}
	return vars, nil
}

func (s *Service) persistStickyInjects(ctx context.Context, chatID uint64, sticky []prompt.PTStickyInject) {
	vars, err := s.loadVarsMap(ctx, "chat", chatID)
	if err != nil {
		s.log.Warn("load chat variables for sticky injects failed", "chat_id", chatID, "err", err)
		return
	}
	if vars == nil {
		vars = map[string]any{}
	}
	_, hadPrev := vars["__pt_injects__"]
	if len(sticky) == 0 && !hadPrev {
		return
	}
	if len(sticky) == 0 {
		delete(vars, "__pt_injects__")
	} else {
		vars["__pt_injects__"] = sticky
	}
	raw, err := json.Marshal(vars)
	if err != nil {
		return
	}
	if err := s.store.PutVariables(ctx, "chat", chatID, json.RawMessage(raw)); err != nil {
		s.log.Warn("save sticky injects failed", "chat_id", chatID, "err", err)
	}
}

func (s *Service) loadVarsEnv(ctx context.Context, charID, chatID uint64, stateData *state.OrderedValue) (macro.Vars, error) {
	chatVars, err := s.loadVarsMap(ctx, "chat", chatID)
	if err != nil {
		return macro.Vars{}, err
	}
	charVars, err := s.loadVarsMap(ctx, "character", charID)
	if err != nil {
		return macro.Vars{}, err
	}
	globalVars, err := s.loadVarsMap(ctx, "global", 0)
	if err != nil {
		return macro.Vars{}, err
	}

	var initialVars map[string]any
	if tpl, tplErr := s.store.GetStateTemplate(ctx, charID); tplErr == nil && strings.TrimSpace(string(tpl.Initial)) != "" {
		_ = json.Unmarshal([]byte(tpl.Initial), &initialVars)
	}

	msgEnv := make(map[string]any)
	if stateData != nil {
		msgEnv["stat_data"] = stateData
	}

	return macro.Vars{
		Message:   msgEnv,
		Chat:      chatVars,
		Character: charVars,
		Global:    globalVars,
		Initial:   initialVars,
	}, nil
}

func (s *Service) persistDirtyVars(ctx context.Context, chatID uint64, assistantMsg *model.Message, dirty ejs.DirtyVarSnapshot) {
	if dirty.GlobalDirty {
		out := dirty.Global
		if out == nil {
			out = map[string]any{}
		}
		if raw, err := json.Marshal(out); err != nil {
			s.log.Warn("marshal dirty global vars failed", "chat_id", chatID, "err", err)
		} else if err := s.store.PutVariables(ctx, "global", 0, json.RawMessage(raw)); err != nil {
			s.log.Warn("save dirty global vars failed", "chat_id", chatID, "err", err)
		}
	}
	if dirty.ChatDirty {
		chatOut := make(map[string]any, len(dirty.Chat)+1)
		for k, v := range dirty.Chat {
			if k == "__pt_injects__" {
				continue
			}
			chatOut[k] = v
		}
		if curChat, err := s.loadVarsMap(ctx, "chat", chatID); err == nil {
			if injects, ok := curChat["__pt_injects__"]; ok {
				chatOut["__pt_injects__"] = injects
			}
		} else {
			s.log.Warn("reload chat variables to preserve sticky injects failed", "chat_id", chatID, "err", err)
		}
		if raw, err := json.Marshal(chatOut); err != nil {
			s.log.Warn("marshal dirty chat vars failed", "chat_id", chatID, "err", err)
		} else if err := s.store.PutVariables(ctx, "chat", chatID, json.RawMessage(raw)); err != nil {
			s.log.Warn("save dirty chat vars failed", "chat_id", chatID, "err", err)
		}
	}
	if dirty.MessageDirty && assistantMsg != nil && assistantMsg.ID > 0 {
		msgOut := make(map[string]any, len(dirty.Message))
		for k, v := range dirty.Message {
			if k == "stat_data" {
				continue
			}
			msgOut[k] = v
		}
		if raw, err := json.Marshal(msgOut); err != nil {
			s.log.Warn("marshal dirty message compat vars failed", "message_id", assistantMsg.ID, "err", err)
		} else if err := s.store.PutMessageCompatVars(ctx, assistantMsg.ID, json.RawMessage(raw)); err != nil {
			s.log.Warn("save dirty message compat vars failed", "message_id", assistantMsg.ID, "err", err)
		}
	}
}

func envCharDataFrom(char *model.Character) *ejs.EnvCharData {
	if char == nil {
		return nil
	}
	return &ejs.EnvCharData{
		Name:                    char.Name,
		Description:             char.Description,
		Personality:             char.Personality,
		Scenario:                char.Scenario,
		FirstMes:                char.FirstMes,
		MesExample:              char.MesExample,
		SystemPrompt:            char.SystemPrompt,
		PostHistoryInstructions: char.PostHistoryInstructions,
		CreatorNotes:            char.CreatorNotes,
		Tags:                    slices.Clone(char.Tags),
	}
}

func envPresetFrom(preset []model.PresetEntry) []ejs.EnvPresetEntry {
	if len(preset) == 0 {
		return nil
	}
	out := make([]ejs.EnvPresetEntry, len(preset))
	for i, p := range preset {
		out[i] = ejs.EnvPresetEntry{
			Identifier: p.Identifier,
			Name:       p.Name,
			Content:    p.Content,
			Enabled:    p.Enabled,
			HasEJS:     p.HasEJS,
		}
	}
	return out
}

func (s *Service) buildRenderer(ctx context.Context, char *model.Character, chatID uint64, userName string, preset []model.PresetEntry, stateData *state.OrderedValue, branch []model.Message) (*ejs.Renderer, map[string]any, error) {
	var charID uint64
	var charName string
	if char != nil {
		charID = char.ID
		charName = char.Name
	}
	vars, err := s.loadVarsEnv(ctx, charID, chatID, stateData)
	if err != nil {
		return nil, nil, err
	}

	// Load the latest explicitly written Message.CompatVars and merge into Message env without losing stat_data.
	// An empty column ("") means inherited; an explicit "{}" stops traversal so cleared vars do not resurrect older floors.
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].ID == 0 {
			continue
		}
		cached := strings.TrimSpace(string(branch[i].CompatVars))
		if cached == "{}" {
			break
		}
		var rawCompat json.RawMessage
		if cached != "" {
			rawCompat = json.RawMessage(cached)
		} else {
			if i < len(branch)-1 {
				continue
			}
			loaded, cErr := s.store.GetMessageCompatVars(ctx, branch[i].ID)
			if cErr != nil {
				s.log.Warn("load message compat vars failed", "message_id", branch[i].ID, "err", cErr)
				break
			}
			trimmed := strings.TrimSpace(string(loaded))
			if trimmed == "" || trimmed == "{}" {
				continue
			}
			rawCompat = loaded
		}
		var compatMap map[string]any
		if uErr := json.Unmarshal(rawCompat, &compatMap); uErr != nil {
			s.log.Warn("unmarshal message compat vars failed", "message_id", branch[i].ID, "err", uErr)
			break
		}
		if vars.Message == nil {
			vars.Message = make(map[string]any, len(compatMap)+1)
		}
		for k, v := range compatMap {
			if k == "stat_data" && stateData != nil {
				continue
			}
			vars.Message[k] = v
		}
		break
	}

	envMsgs := make([]ejs.EnvMessage, 0, len(branch))
	for _, m := range branch {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		envMsgs = append(envMsgs, ejs.EnvMessage{
			Role:    m.Role,
			Content: string(m.Content),
		})
	}

	renderer, err := ejs.NewRenderer(ejs.Env{
		Message:   vars.Message,
		Chat:      vars.Chat,
		Character: vars.Character,
		Global:    vars.Global,
		Initial:   vars.Initial,
		Messages:  envMsgs,
		ChatID:    chatID,
		Now:       time.Now(),
		UserName:  userName,
		CharName:  charName,
		CharData:  envCharDataFrom(char),
		Preset:    envPresetFrom(preset),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("init ejs renderer: %w", err)
	}
	return renderer, vars.Chat, nil
}

func (s *Service) loadActiveMemory(ctx context.Context, leafID uint64) (*model.MemoryVersion, error) {
	mv, err := s.store.LatestMemoryOnBranch(ctx, leafID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load active memory: %w", err)
	}
	return mv, nil
}

func latestSnapshotID(branch []model.Message) *uint64 {
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].StateSnapshotID != nil {
			id := *branch[i].StateSnapshotID
			return &id
		}
	}
	return nil
}

func (s *Service) resolveRunFunc() agent.RunFunc {
	if s.run != nil {
		return s.run
	}
	if s.stream != nil {
		return func(ctx context.Context, target *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
			return s.stream(ctx, target, req)
		}
	}
	return llm.Run
}

func (s *Service) resolveBuildFunc() agent.BuildFunc {
	if s.build != nil {
		return agent.BuildFunc(s.build)
	}
	return prompt.Build
}

func forwardAgentEvent(ctx context.Context, out chan<- Event, ev agent.Event) {
	ce := Event{
		Kind:    ev.Kind,
		Step:    ev.Step,
		Text:    ev.Text,
		Name:    ev.Name,
		Summary: ev.Summary,
		Old:     ev.Old,
		New:     ev.New,
		Message: ev.Message,
		Usage:   ev.Usage,
		Err:     ev.Err,
	}
	if ev.Kind == "error" || ev.Kind == "done" {
		select {
		case out <- ce:
		default:
		}
		return
	}
	select {
	case out <- ce:
	case <-ctx.Done():
	}
}

func (s *Service) chatLock(chatID uint64) *sync.Mutex {
	val, _ := s.locks.LoadOrStore(chatID, &sync.Mutex{})
	return val.(*sync.Mutex)
}
