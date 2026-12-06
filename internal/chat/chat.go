// Package chat implements the Phase 3a single-turn streaming chat service.
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/store"
)

const streamTimeout = 10 * time.Minute

var (
	// ErrNoConnection is returned when SettingMainConnection is missing or invalid.
	ErrNoConnection = errors.New("chat: no main connection configured")
	// ErrBusy is returned when a generation is already running for the same chat.
	ErrBusy = errors.New("chat: generation already in progress")
	// ErrCannotRegenerate is returned when the current leaf cannot be regenerated.
	ErrCannotRegenerate = errors.New("chat: current leaf must be a non-root assistant message")
)

// Event is emitted on the channel returned by Send and Regenerate.
type Event struct {
	Kind    string // "delta" | "reasoning" | "done" | "error"
	Text    string
	Message *model.Message // populated only when Kind == "done"
	Usage   model.TokenUsage
	Err     error
}

// StreamFunc matches llm.Stream for dependency injection in tests.
type StreamFunc func(ctx context.Context, conn *model.Connection, req llm.Request) (<-chan llm.Event, error)

// BuildFunc matches prompt.Build for dependency injection in tests.
type BuildFunc func(in prompt.Input) (prompt.Built, error)

// Service orchestrates chats, prompt construction, LLM streaming, and AgentRun tracking.
type Service struct {
	store  *store.Store
	log    *slog.Logger
	stream StreamFunc
	build  BuildFunc
	locks  sync.Map // chatID (uint64) -> *sync.Mutex
}

// New constructs a chat Service using llm.Stream and prompt.Build.
func New(st *store.Store, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		store:  st,
		log:    log,
		stream: llm.Stream,
		build:  prompt.Build,
	}
}

// CreateChat creates a new chat and appends the chosen greeting (0 = first_mes, 1.. = alt greetings)
// as the initial committed assistant message with macros preserved verbatim.
func (s *Service) CreateChat(ctx context.Context, characterID uint64, personaID *uint64, greeting int) (*model.Chat, error) {
	ch, err := s.store.GetCharacter(ctx, characterID)
	if err != nil {
		return nil, fmt.Errorf("load character: %w", err)
	}

	var greetingText string
	switch {
	case greeting == 0:
		greetingText = ch.FirstMes
	case greeting > 0 && greeting-1 < len(ch.AltGreetings):
		greetingText = ch.AltGreetings[greeting-1]
	default:
		return nil, fmt.Errorf("invalid greeting index %d", greeting)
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

	chat := &model.Chat{
		CharacterID: ch.ID,
		PersonaID:   resolvedPersonaID,
		Title:       ch.Name,
	}
	if err := s.store.CreateChat(ctx, chat); err != nil {
		return nil, fmt.Errorf("create chat: %w", err)
	}

	if greetingText != "" {
		msg := &model.Message{
			ChatID:  chat.ID,
			Role:    "assistant",
			Content: model.LongText(greetingText),
			Status:  "committed",
		}
		if err := s.store.AppendMessage(ctx, msg); err != nil {
			return nil, fmt.Errorf("append greeting: %w", err)
		}
		chat.CurrentLeafID = &msg.ID
	}

	return chat, nil
}

// Send applies storage-side user regexes, appends the user message, and streams an assistant reply.
func (s *Service) Send(ctx context.Context, chatID uint64, text string) (<-chan Event, error) {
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

	turnCtx, err := s.loadTurnContext(ctx, chatID)
	if err != nil {
		return nil, err
	}

	// Apply storage-side user regex (placement 1, promptSide=false) before persisting.
	userRules := prompt.Select(turnCtx.regexes, 1, false)
	storedText := prompt.ApplyScripts(userRules, text, 0, turnCtx.macros)

	userMsg := &model.Message{
		ChatID:   turnCtx.chat.ID,
		ParentID: turnCtx.chat.CurrentLeafID,
		Role:     "user",
		Content:  model.LongText(storedText),
		Status:   "committed",
	}
	if err := s.store.AppendMessage(ctx, userMsg); err != nil {
		return nil, fmt.Errorf("append user message: %w", err)
	}

	ch, err := s.startGeneration(ctx, mu, turnCtx, userMsg.ID)
	if err != nil {
		return nil, err
	}
	unlockOnErr = false
	return ch, nil
}

// Regenerate generates a new Swipe sibling for the current assistant leaf's parent user message.
func (s *Service) Regenerate(ctx context.Context, chatID uint64) (<-chan Event, error) {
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

	turnCtx, err := s.loadTurnContext(ctx, chatID)
	if err != nil {
		return nil, err
	}
	if turnCtx.chat.CurrentLeafID == nil {
		return nil, ErrCannotRegenerate
	}
	leaf, err := s.store.GetMessage(ctx, *turnCtx.chat.CurrentLeafID)
	if err != nil {
		return nil, fmt.Errorf("load current leaf: %w", err)
	}
	if leaf.Role != "assistant" || leaf.ParentID == nil {
		return nil, ErrCannotRegenerate
	}

	ch, err := s.startGeneration(ctx, mu, turnCtx, *leaf.ParentID)
	if err != nil {
		return nil, err
	}
	unlockOnErr = false
	return ch, nil
}

type turnContext struct {
	chat    *model.Chat
	char    *model.Character
	persona *model.Persona
	preset  []model.PresetEntry
	lore    []model.LoreEntry
	regexes []model.RegexScript
	conn    *model.Connection
	macros  prompt.Macros
}

func (s *Service) loadTurnContext(ctx context.Context, chatID uint64) (*turnContext, error) {
	conn, err := s.loadMainConnection(ctx)
	if err != nil {
		return nil, err
	}

	chat, err := s.store.GetChat(ctx, chatID)
	if err != nil {
		return nil, fmt.Errorf("load chat: %w", err)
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

	var lore []model.LoreEntry
	if char.LorebookID != nil {
		lore, err = s.store.ListLoreEntries(ctx, *char.LorebookID)
		if err != nil {
			return nil, fmt.Errorf("load lore entries: %w", err)
		}
	}

	globalRx, err := s.store.ListRegexScripts(ctx, "global", 0)
	if err != nil {
		return nil, fmt.Errorf("load global regex: %w", err)
	}
	charRx, err := s.store.ListRegexScripts(ctx, "character", char.ID)
	if err != nil {
		return nil, fmt.Errorf("load character regex: %w", err)
	}

	var presetEntries []model.PresetEntry
	var presetRx []model.RegexScript
	if presetIDStr, err := s.store.GetSetting(ctx, store.SettingActivePreset); err == nil && presetIDStr != "" {
		if presetID, parseErr := strconv.ParseUint(presetIDStr, 10, 64); parseErr == nil && presetID > 0 {
			presetEntries, err = s.store.ListPresetEntries(ctx, presetID)
			if err != nil {
				return nil, fmt.Errorf("load preset entries: %w", err)
			}
			presetRx, err = s.store.ListRegexScripts(ctx, "preset", presetID)
			if err != nil {
				return nil, fmt.Errorf("load preset regex: %w", err)
			}
		}
	}

	var allRegex []model.RegexScript
	allRegex = append(allRegex, globalRx...)
	allRegex = append(allRegex, presetRx...)
	allRegex = append(allRegex, charRx...)

	return &turnContext{
		chat:    chat,
		char:    char,
		persona: persona,
		preset:  presetEntries,
		lore:    lore,
		regexes: allRegex,
		conn:    conn,
		macros:  prompt.Macros{Char: char.Name, User: userName},
	}, nil
}

func (s *Service) loadMainConnection(ctx context.Context) (*model.Connection, error) {
	idStr, err := s.store.GetSetting(ctx, store.SettingMainConnection)
	if err != nil || idStr == "" {
		return nil, ErrNoConnection
	}
	id, err := strconv.ParseUint(idStr, 10, 64)
	if err != nil || id == 0 {
		return nil, ErrNoConnection
	}
	conn, err := s.store.ConnectionWithKey(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNoConnection
	}
	if err != nil {
		return nil, fmt.Errorf("load main connection: %w", err)
	}
	return conn, nil
}

func (s *Service) startGeneration(ctx context.Context, mu *sync.Mutex, tc *turnContext, parentMsgID uint64) (<-chan Event, error) {
	branch, err := s.store.Branch(ctx, parentMsgID)
	if err != nil {
		return nil, fmt.Errorf("load branch: %w", err)
	}

	built, err := s.build(prompt.Input{
		Character: tc.char,
		Persona:   tc.persona,
		Preset:    tc.preset,
		Lore:      tc.lore,
		Regex:     tc.regexes,
		Branch:    branch,
	})
	if err != nil {
		return nil, fmt.Errorf("build prompt: %w", err)
	}

	run := &model.AgentRun{
		ChatID:    tc.chat.ID,
		MessageID: &parentMsgID,
		Kind:      "turn",
		Status:    "running",
	}
	if err := s.store.CreateAgentRun(ctx, run); err != nil {
		return nil, fmt.Errorf("create agent run: %w", err)
	}

	out := make(chan Event, 32)
	go s.runStream(ctx, mu, tc, parentMsgID, run.ID, built.Request, out)
	return out, nil
}

func (s *Service) runStream(
	ctx context.Context,
	mu *sync.Mutex,
	tc *turnContext,
	parentMsgID uint64,
	runID uint64,
	req llm.Request,
	out chan<- Event,
) {
	defer mu.Unlock()
	defer close(out)

	streamCtx, cancel := context.WithTimeout(ctx, streamTimeout)
	defer cancel()

	llmCh, err := s.stream(streamCtx, tc.conn, req)
	if err != nil {
		s.finishFailedRun(ctx, runID, tc.conn.APIKey, "", err, out)
		return
	}

	var textBuf strings.Builder
	var reasoningBuf strings.Builder
	var terminal bool

	for ev := range llmCh {
		switch ev.Kind {
		case llm.EventText:
			textBuf.WriteString(ev.Text)
			sendNonBlocking(ctx, out, Event{Kind: "delta", Text: ev.Text})
		case llm.EventReasoning:
			reasoningBuf.WriteString(ev.Text)
			sendNonBlocking(ctx, out, Event{Kind: "reasoning", Text: ev.Text})
		case llm.EventError:
			terminal = true
			s.finishFailedRun(ctx, runID, tc.conn.APIKey, reasoningBuf.String(), ev.Err, out)
			return
		case llm.EventDone:
			terminal = true
			if ctx.Err() != nil {
				s.finishFailedRun(ctx, runID, tc.conn.APIKey, reasoningBuf.String(), ctx.Err(), out)
				return
			}

			// Apply storage-side AI regex (placement 2, promptSide=false) before saving.
			aiRules := prompt.Select(tc.regexes, 2, false)
			storedContent := prompt.ApplyScripts(aiRules, textBuf.String(), 0, tc.macros)

			assistantMsg := &model.Message{
				ChatID:   tc.chat.ID,
				ParentID: &parentMsgID,
				Role:     "assistant",
				Content:  model.LongText(storedContent),
				Status:   "committed",
			}
			if err := s.store.AppendMessage(ctx, assistantMsg); err != nil {
				s.finishFailedRun(ctx, runID, tc.conn.APIKey, reasoningBuf.String(), err, out)
				return
			}

			stepsJSON := marshalReasoningSteps(reasoningBuf.String())
			if err := s.store.FinishAgentRun(ctx, runID, "done", "", stepsJSON, ev.Usage); err != nil {
				s.log.Warn("finish agent run failed", "run_id", runID, "err", err)
			}

			sendNonBlocking(ctx, out, Event{
				Kind:    "done",
				Message: assistantMsg,
				Usage:   ev.Usage,
			})
			return
		}
	}

	if !terminal {
		err := ctx.Err()
		if err == nil {
			err = streamCtx.Err()
		}
		if err == nil {
			err = errors.New("stream closed unexpectedly")
		}
		s.finishFailedRun(ctx, runID, tc.conn.APIKey, reasoningBuf.String(), err, out)
	}
}

func (s *Service) finishFailedRun(ctx context.Context, runID uint64, apiKey string, reasoning string, err error, out chan<- Event) {
	status := "error"
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		status = "cancelled"
	}
	errMsg := shortError(err, apiKey)
	stepsJSON := marshalReasoningSteps(reasoning)

	// Use a detached short context so a cancelled caller ctx does not prevent persisting run state.
	dbCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if dbErr := s.store.FinishAgentRun(dbCtx, runID, status, errMsg, stepsJSON, model.TokenUsage{}); dbErr != nil {
		s.log.Warn("finish failed agent run error", "run_id", runID, "err", dbErr)
	}

	safeErr := sanitizeError(err, apiKey)
	select {
	case out <- Event{Kind: "error", Err: safeErr}:
	default:
	}
}

func sendNonBlocking(ctx context.Context, out chan<- Event, ev Event) {
	select {
	case out <- ev:
	case <-ctx.Done():
	}
}

func (s *Service) chatLock(chatID uint64) *sync.Mutex {
	val, _ := s.locks.LoadOrStore(chatID, &sync.Mutex{})
	return val.(*sync.Mutex)
}

func marshalReasoningSteps(reasoning string) model.LongText {
	b, _ := json.Marshal(struct {
		Reasoning string `json:"reasoning,omitempty"`
	}{Reasoning: reasoning})
	return model.LongText(b)
}

func sanitizeError(err error, apiKey string) error {
	if err == nil || apiKey == "" {
		return err
	}
	msg := err.Error()
	if !strings.Contains(msg, apiKey) {
		return err
	}
	return errors.New(strings.ReplaceAll(msg, apiKey, "[REDACTED]"))
}

func shortError(err error, apiKey string) string {
	if err == nil {
		return ""
	}
	msg := sanitizeError(err, apiKey).Error()
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return fmt.Sprintf("%T: %s", err, msg)
}
