package chat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ailelix/AgenTavern/internal/agent"
	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/macro"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/state"
)

const (
	maxCompatImageBytes = 10 << 20 // 10 MiB decoded limit
	generateTimeout     = 3 * time.Minute
)

// ErrInvalidGenerateRequest indicates a compat generate request failed validation (maps to HTTP 400).
var ErrInvalidGenerateRequest = errors.New("chat: invalid generate request")

// PromptMessage represents a raw prompt message passed to Generate.
type PromptMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// GenerateInject represents a single-shot, uncached message injection for Generate / GenerateStream.
type GenerateInject struct {
	Role     string `json:"role"`
	Content  string `json:"content"`
	Position string `json:"position,omitempty"` // "in_chat" | "before_prompt" | "none"
	Depth    int    `json:"depth,omitempty"`
	Order    int    `json:"order,omitempty"`
}

// GenerateToolFunction describes an OpenAI-compatible function tool schema.
type GenerateToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// GenerateTool describes a tool passed through to the model for single-step tool calling.
type GenerateTool struct {
	Type     string               `json:"type"` // "function"
	Function GenerateToolFunction `json:"function"`
}

// GenerateJSONSchema requests structured JSON output matching Schema.
type GenerateJSONSchema struct {
	Name   string          `json:"name,omitempty"`
	Schema json.RawMessage `json:"schema"`
}

// GenerateChatHistoryOverride replaces chat_history messages in ordered_prompts assembly.
// WithDepthEntries and AuthorNote are accepted for wire compatibility and ignored per P1.2.
type GenerateChatHistoryOverride struct {
	Prompts          []PromptMessage `json:"prompts,omitempty"`
	WithDepthEntries *bool           `json:"with_depth_entries,omitempty"`
	AuthorNote       *string         `json:"author_note,omitempty"`
}

// GenerateOverrides allows overriding the 7 built-in placeholders plus chat_history.
type GenerateOverrides struct {
	WorldInfoBefore    *string                      `json:"world_info_before,omitempty"`
	PersonaDescription *string                      `json:"persona_description,omitempty"`
	CharDescription    *string                      `json:"char_description,omitempty"`
	CharPersonality    *string                      `json:"char_personality,omitempty"`
	Scenario           *string                      `json:"scenario,omitempty"`
	WorldInfoAfter     *string                      `json:"world_info_after,omitempty"`
	DialogueExamples   *string                      `json:"dialogue_examples,omitempty"`
	ChatHistory        *GenerateChatHistoryOverride `json:"chat_history,omitempty"`
}

// GenerateRequest configures a single-step, non-persisted generation call for compat scripts.
type GenerateRequest struct {
	Mode            string               `json:"mode"` // "generate" | "raw"
	Stream          bool                 `json:"stream"`
	ReturnReasoning bool                 `json:"return_reasoning"`
	UserInput       string               `json:"user_input"`
	Image           string               `json:"image"`
	Prompts         []PromptMessage      `json:"prompts"`
	OrderedPrompts  []json.RawMessage    `json:"ordered_prompts"`
	Overrides       *GenerateOverrides   `json:"overrides"`
	Injects         []GenerateInject     `json:"injects"`
	MaxChatHistory  int                  `json:"max_chat_history"`
	PresetName      string               `json:"preset_name"`
	Tools           []GenerateTool       `json:"tools"`
	ToolChoice      string               `json:"tool_choice"`
	JSONSchema      *GenerateJSONSchema  `json:"json_schema"`
	CustomAPI       *llm.CustomAPIConfig `json:"custom_api"`
}

// GenerateToolCallFunction matches the TavernHelper tool_call function shape (arguments is a JSON string).
type GenerateToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// GenerateToolCall represents a model-requested tool call returned by Generate.
type GenerateToolCall struct {
	ID       string                   `json:"id"`
	Type     string                   `json:"type"` // "function"
	Function GenerateToolCallFunction `json:"function"`
}

// GenerateResult is the final payload for both non-streaming JSON and SSE event: done.
type GenerateResult struct {
	Text               string             `json:"text"`
	Reasoning          string             `json:"reasoning,omitempty"`
	ReasoningSignature string             `json:"reasoning_signature,omitempty"`
	ToolCalls          []GenerateToolCall `json:"tool_calls,omitempty"`
	Finish             string             `json:"finish,omitempty"`
}

// GenerateEvent is emitted on the channel returned by GenerateStream.
type GenerateEvent struct {
	Kind       string // "text" | "reasoning" | "tool_call" | "done" | "error"
	Delta      string
	ToolCall   *GenerateToolCall
	Result     *GenerateResult
	Err        error
	ErrCode    string
	ErrMessage string
}

var defaultOrderedPromptNames = []string{
	"world_info_before",
	"persona_description",
	"char_description",
	"char_personality",
	"scenario",
	"dialogue_examples",
	"world_info_after",
	"chat_history",
	"user_input",
}

// Generate performs a single-step, non-persisted generation and returns only the assistant text.
func (s *Service) Generate(ctx context.Context, chatID uint64, req GenerateRequest) (string, error) {
	res, err := s.GenerateWithResult(ctx, chatID, req)
	if err != nil {
		return "", err
	}
	return res.Text, nil
}

// GenerateWithResult performs a single-step, non-persisted generation and returns the full result.
func (s *Service) GenerateWithResult(ctx context.Context, chatID uint64, req GenerateRequest) (*GenerateResult, error) {
	evCh, err := s.GenerateStream(ctx, chatID, req)
	if err != nil {
		return nil, err
	}
	var res GenerateResult
	for ev := range evCh {
		switch ev.Kind {
		case "text":
			res.Text += ev.Delta
		case "reasoning":
			res.Reasoning += ev.Delta
		case "tool_call":
			if ev.ToolCall != nil {
				res.ToolCalls = append(res.ToolCalls, *ev.ToolCall)
			}
		case "error":
			if ev.Err != nil {
				return nil, ev.Err
			}
			return nil, errors.New(ev.ErrMessage)
		case "done":
			if ev.Result != nil {
				return ev.Result, nil
			}
			return &res, nil
		}
	}
	return &res, nil
}

// GenerateStream validates req, builds the prompt (with single-shot uncached injects),
// and streams structured events without persisting messages or running server-side tools.
func (s *Service) GenerateStream(ctx context.Context, chatID uint64, req GenerateRequest) (<-chan GenerateEvent, error) {
	mode := strings.TrimSpace(req.Mode)
	if mode != "generate" && mode != "raw" {
		return nil, fmt.Errorf("%w: invalid generate mode %q", ErrInvalidGenerateRequest, req.Mode)
	}

	presetName := strings.TrimSpace(req.PresetName)
	hasPresetRef := presetName != "" && presetName != "in_use"
	var secrets []string

	if req.CustomAPI != nil {
		secrets = append(secrets, req.CustomAPI.SecretValues()...)
		if err := llm.ValidateCustomAPI(*req.CustomAPI, hasPresetRef); err != nil {
			return nil, fmt.Errorf("%w: %s", ErrInvalidGenerateRequest, llm.SanitizeString(err.Error(), secrets...))
		}
	}

	var imgMIME string
	var imgData []byte
	if strings.TrimSpace(req.Image) != "" {
		var err error
		imgMIME, imgData, err = parseDataImageURL(req.Image)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidGenerateRequest, err)
		}
	}

	llmTools, toolChoice, err := convertGenerateTools(req.Tools, req.ToolChoice)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidGenerateRequest, err)
	}

	if req.JSONSchema != nil {
		trimmedSchema := bytes.TrimSpace(req.JSONSchema.Schema)
		if len(trimmedSchema) == 0 || !json.Valid(trimmedSchema) {
			return nil, fmt.Errorf("%w: json_schema.schema must be valid JSON", ErrInvalidGenerateRequest)
		}
	}

	genCtx, cancel := context.WithTimeout(ctx, generateTimeout)
	cancelOnErr := true
	defer func() {
		if cancelOnErr {
			cancel()
		}
	}()

	useCustomModel := req.CustomAPI != nil && strings.TrimSpace(req.CustomAPI.ProxyPreset) == "" && !hasPresetRef
	profileRef := ""
	if req.CustomAPI != nil && strings.TrimSpace(req.CustomAPI.ProxyPreset) != "" {
		profileRef = strings.TrimSpace(req.CustomAPI.ProxyPreset)
	} else if hasPresetRef {
		profileRef = presetName
	}

	var target *llm.Target
	var llmReq llm.Request

	if mode == "generate" {
		target, llmReq, err = s.prepareGenerateModeRequest(genCtx, chatID, req, useCustomModel, profileRef)
		if err != nil {
			return nil, llm.SanitizeError(err, secrets...)
		}
	} else {
		target, llmReq, err = s.prepareRawModeRequest(genCtx, chatID, req, useCustomModel, profileRef)
		if err != nil {
			return nil, llm.SanitizeError(err, secrets...)
		}
	}

	if target != nil {
		secrets = append(secrets, target.SecretValues()...)
	}

	if useCustomModel {
		customModel, customProviderOpts, mErr := llm.BuildCustomLanguageModel(genCtx, *req.CustomAPI)
		if mErr != nil {
			return nil, fmt.Errorf("%w: %s", ErrInvalidGenerateRequest, llm.SanitizeString(mErr.Error(), secrets...))
		}
		llmReq.CustomModel = customModel
		llmReq.CustomProviderOpts = customProviderOpts
		llmReq.CustomSecrets = req.CustomAPI.SecretValues()
		sampling := samplingFromCustomAPI(*req.CustomAPI)
		llmReq.Sampling = sampling
	}

	if req.JSONSchema != nil {
		llmReq.ResponseSchema = bytes.TrimSpace(req.JSONSchema.Schema)
		llmReq.ResponseSchemaName = strings.TrimSpace(req.JSONSchema.Name)
	}

	llmReq.Messages = applyGenerateInjects(llmReq.Messages, req.Injects)
	if len(imgData) > 0 {
		llmReq.Messages = attachImageToLastUser(llmReq.Messages, imgMIME, imgData)
	}

	if len(llmReq.Messages) == 0 {
		return nil, fmt.Errorf("%w: no prompt messages produced", ErrInvalidGenerateRequest)
	}

	// Single-step tool passthrough: maxSteps is always 1 so server never executes tools.
	evCh, err := s.resolveRunFunc()(genCtx, target, llmReq, llmTools, 1, toolChoice)
	if err != nil {
		return nil, llm.SanitizeError(err, secrets...)
	}

	out := make(chan GenerateEvent, 64)
	cancelOnErr = false
	go func() {
		defer close(out)
		defer cancel()

		var textBuf strings.Builder
		var reasonBuf strings.Builder
		var reasonSig string
		var toolCalls []GenerateToolCall
		var finish string

		send := func(ev GenerateEvent) bool {
			select {
			case out <- ev:
				return true
			case <-genCtx.Done():
				return false
			}
		}

		for ev := range evCh {
			switch ev.Kind {
			case llm.EventText:
				if ev.Text == "" {
					continue
				}
				textBuf.WriteString(ev.Text)
				if !send(GenerateEvent{Kind: "text", Delta: ev.Text}) {
					return
				}
			case llm.EventReasoning:
				if req.ReturnReasoning {
					if ev.ReasoningSignature != "" {
						reasonSig = ev.ReasoningSignature
					}
					if ev.Text != "" {
						reasonBuf.WriteString(ev.Text)
						if !send(GenerateEvent{Kind: "reasoning", Delta: ev.Text}) {
							return
						}
					}
				}
			case llm.EventToolCall:
				if ev.ToolCall == nil {
					continue
				}
				args := strings.TrimSpace(string(ev.ToolCall.Input))
				if args == "" {
					args = "{}"
				}
				tc := GenerateToolCall{
					ID:   ev.ToolCall.ID,
					Type: "function",
					Function: GenerateToolCallFunction{
						Name:      ev.ToolCall.Name,
						Arguments: args,
					},
				}
				toolCalls = append(toolCalls, tc)
				if !send(GenerateEvent{Kind: "tool_call", ToolCall: &tc}) {
					return
				}
			case llm.EventError:
				sErr := llm.SanitizeError(ev.Err, secrets...)
				send(GenerateEvent{
					Kind:       "error",
					Err:        sErr,
					ErrCode:    "upstream_error",
					ErrMessage: sErr.Error(),
				})
				return
			case llm.EventDone:
				finish = ev.Finish
				res := GenerateResult{
					Text:               textBuf.String(),
					ToolCalls:          toolCalls,
					Finish:             finish,
				}
				if req.ReturnReasoning {
					res.Reasoning = reasonBuf.String()
					res.ReasoningSignature = reasonSig
				}
				send(GenerateEvent{Kind: "done", Result: &res})
				return
			}
		}

		res := GenerateResult{
			Text:      textBuf.String(),
			ToolCalls: toolCalls,
			Finish:    finish,
		}
		if req.ReturnReasoning {
			res.Reasoning = reasonBuf.String()
			res.ReasoningSignature = reasonSig
		}
		send(GenerateEvent{Kind: "done", Result: &res})
	}()

	return out, nil
}

func (s *Service) resolveProfileByName(ctx context.Context, name string) (*resolvedProfile, error) {
	want := strings.TrimSpace(name)
	if want == "" {
		return nil, fmt.Errorf("%w: empty profile name", ErrInvalidGenerateRequest)
	}
	profs, err := s.store.ListProfiles(ctx)
	if err != nil {
		return nil, fmt.Errorf("list profiles: %w", err)
	}
	var matched *model.ModelProfile
	for i := range profs {
		if strings.TrimSpace(profs[i].Name) == want {
			if matched == nil || profs[i].ID < matched.ID {
				matched = &profs[i]
			}
		}
	}
	if matched == nil {
		return nil, fmt.Errorf("%w: profile %q not found", ErrInvalidGenerateRequest, want)
	}
	return s.resolveOneProfile(ctx, matched.ID)
}

func (s *Service) prepareGenerateModeRequest(
	ctx context.Context,
	chatID uint64,
	req GenerateRequest,
	useCustomModel bool,
	profileRef string,
) (*llm.Target, llm.Request, error) {
	tc, err := s.loadTurnContext(ctx, chatID)
	if err != nil {
		if !useCustomModel {
			return nil, llm.Request{}, err
		}
		// If custom_api is supplied and chat has no default profile, fail only on real DB errors.
		if !errors.Is(err, ErrNoProfile) {
			return nil, llm.Request{}, err
		}
		tc, err = s.loadTurnContextWithoutProfile(ctx, chatID)
		if err != nil {
			return nil, llm.Request{}, err
		}
	}

	target := tc.target
	if profileRef != "" {
		prof, pErr := s.resolveProfileByName(ctx, profileRef)
		if pErr != nil {
			return nil, llm.Request{}, pErr
		}
		target = prof.Target
	} else if useCustomModel {
		target = nil
	}

	var branch []model.Message
	if tc.chat.CurrentLeafID != nil {
		b, bErr := s.store.Branch(ctx, *tc.chat.CurrentLeafID)
		if bErr != nil {
			return nil, llm.Request{}, fmt.Errorf("load branch: %w", bErr)
		}
		branch = b
	}
	var activeMem *model.MemoryVersion
	if tc.chat.CurrentLeafID != nil {
		m, mErr := s.loadActiveMemory(ctx, *tc.chat.CurrentLeafID)
		if mErr != nil {
			return nil, llm.Request{}, mErr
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

	ws, err := s.loadWorkingState(ctx, tc.char.ID, tc.stateSchema, branch)
	if err != nil {
		return nil, llm.Request{}, err
	}
	var initData *state.OrderedValue
	if ws != nil && ws.HasState() {
		initData = ws.InitialData
	}
	renderer, chatVars, err := s.buildRenderer(ctx, tc.char, tc.chat.ID, tc.macros.User, tc.preset, initData, envBranch)
	if err != nil {
		return nil, llm.Request{}, err
	}
	modelName := ""
	if target != nil {
		modelName = target.Model
	} else if req.CustomAPI != nil {
		modelName = strings.TrimSpace(req.CustomAPI.Model)
	}
	genMacros := prompt.StaticMacrosFrom(tc.char, tc.persona, modelName)
	if genMacros.Char == "" {
		genMacros.Char = tc.macros.Char
	}
	if tc.persona == nil && tc.macros.User != "" {
		genMacros.User = tc.macros.User
	}
	ptRT := prompt.NewPTRuntime(renderer, tc.lorebooks, tc.lore, genMacros)
	ptRT.LoadStickyFromVars(chatVars)
	mEnv := prompt.MacroEnvFrom(genMacros, envBranch, renderer)
	macroEng := macro.New(mEnv)
	ptRT.SetMacroEngine(macroEng)
	kwStep := agent.ScanKeywordsWithPT(envBranch, rawWindow, tc.lore, genMacros, renderer.Render, ptRT)
	// Ensure preload/preprocessing still run when ScanKeywordsWithPT returns early (empty branch or lore).
	ptRT.RunPreload()
	_ = ptRT.RunPreprocessing()

	// If ordered_prompts or overrides are provided, assemble using the 9 built-in placeholders.
	if len(req.OrderedPrompts) > 0 || req.Overrides != nil {
		msgs, aErr := assembleOrderedPrompts(req, tc, kwStep, rawWindow, genMacros, macroEng, renderer, ptRT)
		if aErr != nil {
			return nil, llm.Request{}, aErr
		}
		return target, llm.Request{Messages: msgs}, nil
	}

	buildBranch := slices.Clone(rawWindow)
	if kwStep != nil && len(buildBranch) > 0 && buildBranch[len(buildBranch)-1].Role == "user" {
		kwJSON, mErr := json.Marshal(llm.ToolEvents{Steps: []llm.ToolStep{*kwStep}})
		if mErr != nil {
			return nil, llm.Request{}, fmt.Errorf("marshal keyword tool events: %w", mErr)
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
		Model:       modelName,
		Render:      renderer.Render,
		Renderer:    renderer,
		PT:          ptRT,
	})
	if err != nil {
		return nil, llm.Request{}, fmt.Errorf("build prompt: %w", err)
	}
	msgs := built.Request.Messages
	if req.MaxChatHistory > 0 {
		msgs = truncateConversationMessages(msgs, req.MaxChatHistory)
	}
	return target, llm.Request{Messages: msgs}, nil
}

func (s *Service) loadTurnContextWithoutProfile(ctx context.Context, chatID uint64) (*turnContext, error) {
	ch, err := s.store.GetChat(ctx, chatID)
	if err != nil {
		return nil, fmt.Errorf("load chat: %w", err)
	}
	char, err := s.store.GetCharacter(ctx, ch.CharacterID)
	if err != nil {
		return nil, fmt.Errorf("load character: %w", err)
	}
	var persona *model.Persona
	userName := "User"
	if ch.PersonaID != nil {
		p, err := s.store.GetPersona(ctx, *ch.PersonaID)
		if err != nil {
			return nil, fmt.Errorf("load persona: %w", err)
		}
		persona = p
		if p.Name != "" {
			userName = p.Name
		}
	}
	lore, lorebooks, err := s.store.ChatLoreEntries(ctx, ch.ID)
	if err != nil {
		return nil, fmt.Errorf("load chat lore entries: %w", err)
	}
	return &turnContext{
		chat:      ch,
		char:      char,
		persona:   persona,
		lore:      lore,
		lorebooks: lorebooks,
		macros:    prompt.Macros{Char: char.Name, User: userName},
	}, nil
}

func (s *Service) prepareRawModeRequest(
	ctx context.Context,
	chatID uint64,
	req GenerateRequest,
	useCustomModel bool,
	profileRef string,
) (*llm.Target, llm.Request, error) {
	ch, err := s.store.GetChat(ctx, chatID)
	if err != nil {
		return nil, llm.Request{}, fmt.Errorf("load chat: %w", err)
	}

	var target *llm.Target
	if profileRef != "" {
		prof, pErr := s.resolveProfileByName(ctx, profileRef)
		if pErr != nil {
			return nil, llm.Request{}, pErr
		}
		target = prof.Target
	} else if !useCustomModel {
		mainRes, _, pErr := s.resolveProfiles(ctx, ch)
		if pErr != nil {
			return nil, llm.Request{}, pErr
		}
		target = mainRes.Target
	}

	if len(req.OrderedPrompts) > 0 {
		// Allow raw callers using ordered_prompts with only literal message objects.
		msgs := make([]llm.Message, 0, len(req.OrderedPrompts)+1)
		var needsContext bool
		for _, raw := range req.OrderedPrompts {
			trimmed := bytes.TrimSpace(raw)
			if len(trimmed) > 0 && trimmed[0] == '"' {
				needsContext = true
				break
			}
		}
		if needsContext {
			return s.prepareGenerateModeRequest(ctx, chatID, req, useCustomModel, profileRef)
		}
		for _, raw := range req.OrderedPrompts {
			var pm PromptMessage
			if err := json.Unmarshal(raw, &pm); err != nil {
				return nil, llm.Request{}, fmt.Errorf("%w: invalid ordered_prompts entry: %v", ErrInvalidGenerateRequest, err)
			}
			role := strings.TrimSpace(pm.Role)
			if role != "system" && role != "user" && role != "assistant" {
				return nil, llm.Request{}, fmt.Errorf("%w: invalid prompt role %q", ErrInvalidGenerateRequest, pm.Role)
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
		return target, llm.Request{Messages: msgs}, nil
	}

	msgs := make([]llm.Message, 0, len(req.Prompts)+1)
	for _, pm := range req.Prompts {
		role := strings.TrimSpace(pm.Role)
		if role != "system" && role != "user" && role != "assistant" {
			return nil, llm.Request{}, fmt.Errorf("%w: invalid prompt role %q", ErrInvalidGenerateRequest, pm.Role)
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
	if len(msgs) == 0 && strings.TrimSpace(req.Image) == "" {
		return nil, llm.Request{}, fmt.Errorf("%w: raw mode requires prompts or user_input", ErrInvalidGenerateRequest)
	}
	return target, llm.Request{Messages: msgs}, nil
}

func assembleOrderedPrompts(
	req GenerateRequest,
	tc *turnContext,
	kwStep *llm.ToolStep,
	rawWindow []model.Message,
	genMacros prompt.StaticMacros,
	macroEng *macro.Engine,
	renderer *ejs.Renderer,
	ptRT *prompt.PTRuntime,
) ([]llm.Message, error) {
	worldInfoBefore, worldInfoAfter := resolveCompatLoreBuckets(tc.lore, kwStep, ptRT, macroEng, renderer)

	evalText := func(s string) string {
		if strings.TrimSpace(s) == "" {
			return ""
		}
		res := macroEng.Eval(s, macro.EvalOptions{Source: "compat:placeholder"})
		return res.Text
	}

	personaDesc := evalText(genMacros.Persona)
	charDesc := evalText(tc.char.Description)
	charPers := evalText(tc.char.Personality)
	scenario := evalText(tc.char.Scenario)
	examples := evalText(tc.char.MesExample)

	if ov := req.Overrides; ov != nil {
		if ov.WorldInfoBefore != nil {
			worldInfoBefore = *ov.WorldInfoBefore
		}
		if ov.WorldInfoAfter != nil {
			worldInfoAfter = *ov.WorldInfoAfter
		}
		if ov.PersonaDescription != nil {
			personaDesc = *ov.PersonaDescription
		}
		if ov.CharDescription != nil {
			charDesc = *ov.CharDescription
		}
		if ov.CharPersonality != nil {
			charPers = *ov.CharPersonality
		}
		if ov.Scenario != nil {
			scenario = *ov.Scenario
		}
		if ov.DialogueExamples != nil {
			examples = *ov.DialogueExamples
		}
	}

	buildHistoryMsgs := func() ([]llm.Message, error) {
		var hist []llm.Message
		if req.Overrides != nil && req.Overrides.ChatHistory != nil && req.Overrides.ChatHistory.Prompts != nil {
			// with_depth_entries and author_note are intentionally ignored per P1.2.
			for _, pm := range req.Overrides.ChatHistory.Prompts {
				role := strings.TrimSpace(pm.Role)
				if role != "system" && role != "user" && role != "assistant" {
					return nil, fmt.Errorf("%w: invalid chat_history override role %q", ErrInvalidGenerateRequest, pm.Role)
				}
				hist = append(hist, llm.Message{
					Role:  role,
					Parts: []llm.Part{{Text: pm.Content}},
				})
			}
		} else {
			src := rawWindow
			// Avoid duplicating req.UserInput if the caller also placed "user_input" in ordered_prompts.
			if strings.TrimSpace(req.UserInput) != "" && len(src) > 0 && src[len(src)-1].ID == 0 && src[len(src)-1].Role == "user" {
				src = src[:len(src)-1]
			}
			for _, m := range src {
				role := m.Role
				if role != "user" && role != "assistant" && role != "system" {
					continue
				}
				txt := string(m.Content)
				if txt == "" {
					continue
				}
				hist = append(hist, llm.Message{
					Role:  role,
					Parts: []llm.Part{{Text: txt}},
				})
			}
		}
		if req.MaxChatHistory > 0 && len(hist) > req.MaxChatHistory {
			hist = hist[len(hist)-req.MaxChatHistory:]
		}
		return hist, nil
	}

	entries := req.OrderedPrompts
	if len(entries) == 0 {
		entries = make([]json.RawMessage, len(defaultOrderedPromptNames))
		for i, name := range defaultOrderedPromptNames {
			b, _ := json.Marshal(name)
			entries[i] = b
		}
	}

	var msgs []llm.Message
	appendSys := func(text string) {
		if strings.TrimSpace(text) == "" {
			return
		}
		msgs = append(msgs, llm.Message{
			Role:  "system",
			Parts: []llm.Part{{Text: text}},
		})
	}

	for _, raw := range entries {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			continue
		}
		if trimmed[0] == '"' {
			var placeholder string
			if err := json.Unmarshal(trimmed, &placeholder); err != nil {
				return nil, fmt.Errorf("%w: invalid placeholder in ordered_prompts: %v", ErrInvalidGenerateRequest, err)
			}
			switch placeholder {
			case "world_info_before":
				appendSys(worldInfoBefore)
			case "world_info_after":
				appendSys(worldInfoAfter)
			case "persona_description":
				appendSys(personaDesc)
			case "char_description":
				appendSys(charDesc)
			case "char_personality":
				appendSys(charPers)
			case "scenario":
				appendSys(scenario)
			case "dialogue_examples":
				appendSys(examples)
			case "chat_history":
				hist, err := buildHistoryMsgs()
				if err != nil {
					return nil, err
				}
				msgs = append(msgs, hist...)
			case "user_input":
				if strings.TrimSpace(req.UserInput) != "" {
					msgs = append(msgs, llm.Message{
						Role:  "user",
						Parts: []llm.Part{{Text: req.UserInput}},
					})
				}
			default:
				return nil, fmt.Errorf("%w: unknown ordered_prompts placeholder %q", ErrInvalidGenerateRequest, placeholder)
			}
			continue
		}

		var pm PromptMessage
		if err := json.Unmarshal(trimmed, &pm); err != nil {
			return nil, fmt.Errorf("%w: invalid message in ordered_prompts: %v", ErrInvalidGenerateRequest, err)
		}
		role := strings.TrimSpace(pm.Role)
		if role != "system" && role != "user" && role != "assistant" {
			return nil, fmt.Errorf("%w: invalid prompt role %q", ErrInvalidGenerateRequest, pm.Role)
		}
		msgs = append(msgs, llm.Message{
			Role:  role,
			Parts: []llm.Part{{Text: pm.Content}},
		})
	}

	return msgs, nil
}

// resolveCompatLoreBuckets maps AgenTavern lore into world_info_before and world_info_after:
// - world_info_before: prefix-zone constant lore + current turn ScanKeywordsWithPT matched entries
// - world_info_after: tail-zone constant lore
func resolveCompatLoreBuckets(
	lore []model.LoreEntry,
	kwStep *llm.ToolStep,
	ptRT *prompt.PTRuntime,
	macroEng *macro.Engine,
	renderer *ejs.Renderer,
) (before, after string) {
	type orderedEntry struct {
		order int
		id    uint64
		text  string
	}
	var prefixItems []orderedEntry
	var tailItems []orderedEntry

	renderEntry := func(e model.LoreEntry, pt prompt.PTMeta) string {
		if pt.Preprocess && ptRT != nil {
			if pre, ok := ptRT.PreprocessedOutput(e.ID); ok {
				return strings.TrimSpace(pre)
			}
		}
		expanded, _, isEJS := prompt.PrepareLoreTemplateWithEngine(e, pt, macroEng)
		if isEJS && renderer != nil {
			if rendered, err := renderer.Render(expanded); err == nil {
				expanded = rendered
			}
		}
		return strings.TrimSpace(expanded)
	}

	for i, e := range lore {
		var pt prompt.PTMeta
		if ptRT != nil {
			pt = ptRT.MetaAt(i)
		} else {
			pt = prompt.ParsePT(e.Title, e.Content)
		}
		if pt.Render || pt.Initial || pt.OnlyPreload || pt.DontActivate {
			continue
		}
		if !pt.IsEnabled(e.Enabled) {
			continue
		}
		constant := e.Constant || pt.Activate
		if !constant {
			continue
		}
		if pt.IfExpr != "" && (ptRT == nil || !ptRT.EvalIf(i)) {
			continue
		}
		zone := e.Zone
		if pt.Activate && zone == "search" {
			if e.Position == 0 || e.Position == 1 {
				zone = "prefix"
			} else {
				zone = "tail"
			}
		}
		txt := renderEntry(e, pt)
		if txt == "" {
			continue
		}
		switch zone {
		case "prefix":
			prefixItems = append(prefixItems, orderedEntry{order: e.Order, id: e.ID, text: txt})
		case "tail":
			tailItems = append(tailItems, orderedEntry{order: e.Order, id: e.ID, text: txt})
		}
	}

	sortItems := func(items []orderedEntry) {
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].order != items[j].order {
				return items[i].order < items[j].order
			}
			return items[i].id < items[j].id
		})
	}
	sortItems(prefixItems)
	sortItems(tailItems)

	var beforeParts []string
	for _, it := range prefixItems {
		beforeParts = append(beforeParts, it.text)
	}
	if kwStep != nil {
		for _, res := range kwStep.Results {
			if out := strings.TrimSpace(res.Output); out != "" {
				beforeParts = append(beforeParts, out)
			}
		}
	}
	var afterParts []string
	for _, it := range tailItems {
		afterParts = append(afterParts, it.text)
	}
	return strings.Join(beforeParts, "\n\n"), strings.Join(afterParts, "\n\n")
}

func truncateConversationMessages(msgs []llm.Message, maxChatHistory int) []llm.Message {
	if maxChatHistory <= 0 {
		return msgs
	}
	var sysMsgs []llm.Message
	var convMsgs []llm.Message
	for _, m := range msgs {
		if m.Role == "system" {
			sysMsgs = append(sysMsgs, m)
		} else {
			convMsgs = append(convMsgs, m)
		}
	}
	if len(convMsgs) <= maxChatHistory {
		return msgs
	}
	out := make([]llm.Message, 0, len(sysMsgs)+maxChatHistory)
	out = append(out, sysMsgs...)
	out = append(out, convMsgs[len(convMsgs)-maxChatHistory:]...)
	return out
}

// applyGenerateInjects inserts single-shot, uncached inject messages into msgs.
// Supported positions: "before_prompt", "in_chat" (default, positioned by depth from end), "none" (ignored).
func applyGenerateInjects(msgs []llm.Message, injects []GenerateInject) []llm.Message {
	if len(injects) == 0 {
		return msgs
	}
	type indexedInject struct {
		idx   int
		order int
		seq   int
		msg   llm.Message
	}
	var beforePrompt []indexedInject
	var inChat []indexedInject

	for seq, inj := range injects {
		role := strings.TrimSpace(inj.Role)
		if role != "system" && role != "user" && role != "assistant" {
			continue
		}
		if strings.TrimSpace(inj.Content) == "" {
			continue
		}
		pos := strings.ToLower(strings.TrimSpace(inj.Position))
		switch pos {
		case "none":
			continue
		case "before_prompt":
			beforePrompt = append(beforePrompt, indexedInject{
				idx:   0,
				order: inj.Order,
				seq:   seq,
				msg:   llm.Message{Role: role, Parts: []llm.Part{{Text: inj.Content}}},
			})
		default: // "in_chat" or empty
			depth := inj.Depth
			if depth < 0 {
				depth = 0
			}
			insertIdx := len(msgs) - depth
			if insertIdx < 0 {
				insertIdx = 0
			}
			inChat = append(inChat, indexedInject{
				idx:   insertIdx,
				order: inj.Order,
				seq:   seq,
				msg:   llm.Message{Role: role, Parts: []llm.Part{{Text: inj.Content}}},
			})
		}
	}

	if len(beforePrompt) == 0 && len(inChat) == 0 {
		return msgs
	}

	sort.SliceStable(beforePrompt, func(i, j int) bool {
		if beforePrompt[i].order != beforePrompt[j].order {
			return beforePrompt[i].order < beforePrompt[j].order
		}
		return beforePrompt[i].seq < beforePrompt[j].seq
	})

	buckets := make(map[int][]indexedInject, len(inChat))
	for _, it := range inChat {
		buckets[it.idx] = append(buckets[it.idx], it)
	}
	for idx := range buckets {
		sort.SliceStable(buckets[idx], func(i, j int) bool {
			if buckets[idx][i].order != buckets[idx][j].order {
				return buckets[idx][i].order < buckets[idx][j].order
			}
			return buckets[idx][i].seq < buckets[idx][j].seq
		})
	}

	out := make([]llm.Message, 0, len(msgs)+len(beforePrompt)+len(inChat))
	for _, it := range beforePrompt {
		out = append(out, it.msg)
	}
	for i := 0; i <= len(msgs); i++ {
		if b, ok := buckets[i]; ok {
			for _, it := range b {
				out = append(out, it.msg)
			}
		}
		if i < len(msgs) {
			out = append(out, msgs[i])
		}
	}
	return out
}

func attachImageToLastUser(msgs []llm.Message, mime string, data []byte) []llm.Message {
	imgPart := llm.Part{
		ImageMIMEType: mime,
		ImageData:     data,
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			msgs[i].Parts = append(slices.Clone(msgs[i].Parts), imgPart)
			return msgs
		}
	}
	return append(msgs, llm.Message{
		Role:  "user",
		Parts: []llm.Part{imgPart},
	})
}

func parseDataImageURL(raw string) (string, []byte, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		return "", nil, errors.New("image must be a data:image/...;base64,... URL")
	}
	comma := strings.IndexByte(trimmed, ',')
	if comma < 0 {
		return "", nil, errors.New("invalid image data URL: missing comma separator")
	}
	meta := strings.ToLower(trimmed[len("data:"):comma])
	if !strings.HasSuffix(meta, ";base64") {
		return "", nil, errors.New("image data URL must be base64-encoded")
	}
	mime := strings.TrimSuffix(meta, ";base64")
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		return "", nil, fmt.Errorf("unsupported image MIME type %q", mime)
	}
	b64 := strings.NewReplacer("\r", "", "\n", "", " ", "", "\t", "").Replace(trimmed[comma+1:])
	if b64 == "" {
		return "", nil, errors.New("image data URL has empty payload")
	}
	// Pre-check approximate decoded size before allocating full buffer.
	if maxEncoded := ((maxCompatImageBytes + 2) / 3) * 4; len(b64) > maxEncoded+4 {
		return "", nil, errors.New("image exceeds 10 MiB limit")
	}
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", nil, fmt.Errorf("invalid image base64 payload: %w", err)
	}
	if len(decoded) == 0 {
		return "", nil, errors.New("image decoded payload is empty")
	}
	if len(decoded) > maxCompatImageBytes {
		return "", nil, errors.New("image exceeds 10 MiB limit")
	}
	return mime, decoded, nil
}

func convertGenerateTools(in []GenerateTool, toolChoice string) ([]llm.Tool, string, error) {
	if len(in) == 0 {
		return nil, "none", nil
	}
	tools := make([]llm.Tool, len(in))
	for i, gt := range in {
		if t := strings.ToLower(strings.TrimSpace(gt.Type)); t != "" && t != "function" {
			return nil, "", fmt.Errorf("unsupported tool type %q", gt.Type)
		}
		name := strings.TrimSpace(gt.Function.Name)
		if name == "" {
			return nil, "", fmt.Errorf("tool[%d].function.name is required", i)
		}
		schema := bytes.TrimSpace(gt.Function.Parameters)
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		} else if !json.Valid(schema) {
			return nil, "", fmt.Errorf("tool %q parameters must be valid JSON", name)
		}
		tools[i] = llm.Tool{
			Name:        name,
			Description: gt.Function.Description,
			Schema:      schema,
			Execute:     nil, // Single-step passthrough: never execute server-side.
		}
	}
	return tools, strings.TrimSpace(toolChoice), nil
}

func samplingFromCustomAPI(cfg llm.CustomAPIConfig) *llm.SamplingOverrides {
	s := &llm.SamplingOverrides{
		Temperature: cfg.Temperature,
		TopP:        cfg.TopP,
	}
	if cfg.MaxTokens > 0 {
		mt := cfg.MaxTokens
		s.MaxTokens = &mt
	}
	if s.Temperature == nil && s.TopP == nil && s.MaxTokens == nil {
		return nil
	}
	return s
}

var (
	thinkBlockRe = regexp.MustCompile(`(?is)<(think|thinking|reasoning|analysis)\b[^>]*>.*?</(?:think|thinking|reasoning|analysis)>`)
	mvuTagRe     = regexp.MustCompile(`<(UpdateVariable|VariableUpdate|Update|JSONPatch)\b`)
)

// detectMVUUpdateTag strips reasoning/think/analysis blocks and checks for MVU update tags.
func detectMVUUpdateTag(content string) bool {
	if content == "" {
		return false
	}
	stripped := thinkBlockRe.ReplaceAllString(content, "")
	return mvuTagRe.MatchString(stripped)
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func mergeExtraMVU(existing model.LongText, mvu map[string]any) model.LongText {
	obj := map[string]any{}
	if trimmed := bytes.TrimSpace([]byte(existing)); len(trimmed) > 0 && trimmed[0] == '{' {
		_ = json.Unmarshal(trimmed, &obj)
	}
	obj["mvu"] = mvu
	encoded, err := json.Marshal(obj)
	if err != nil {
		return existing
	}
	return model.LongText(encoded)
}
