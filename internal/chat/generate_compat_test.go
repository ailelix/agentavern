package chat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
)

func fakeGenerateRunner(captureTarget **llm.Target, captureReq *llm.Request, reply string) func(context.Context, *llm.Target, llm.Request, []llm.Tool, int, string) (<-chan llm.Event, error) {
	return func(_ context.Context, target *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		if captureTarget != nil {
			*captureTarget = target
		}
		if captureReq != nil {
			*captureReq = req
		}
		ch := make(chan llm.Event, 2)
		ch <- llm.Event{Kind: llm.EventText, Text: reply}
		ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(ch)
		return ch, nil
	}
}

func flattenRequestText(req llm.Request) (sysText, allText string) {
	var sysBuf, allBuf strings.Builder
	for _, msg := range req.Messages {
		for _, part := range msg.Parts {
			if part.Text != "" {
				allBuf.WriteString(part.Text)
				allBuf.WriteByte('\n')
				if msg.Role == "system" {
					sysBuf.WriteString(part.Text)
					sysBuf.WriteByte('\n')
				}
			}
			if part.ToolCall != nil {
				allBuf.WriteString(part.ToolCall.Name)
				allBuf.WriteByte(' ')
				allBuf.Write(part.ToolCall.Input)
				allBuf.WriteByte('\n')
			}
			if part.ToolResult != nil {
				allBuf.WriteString(part.ToolResult.Output)
				allBuf.WriteByte('\n')
			}
		}
	}
	return sysBuf.String(), allBuf.String()
}

func TestGenerateCompatPTLifecycleAndUserProfile(t *testing.T) {
	ctx := context.Background()
	svc, st, db, _ := setupChatTest(t)

	if err := st.PutSetting(ctx, store.SettingUserProfileEnabled, "1"); err != nil {
		t.Fatalf("enable user profile setting: %v", err)
	}
	if err := st.SaveUserProfileContent(ctx, "## 偏好\nLikes concise atmospheric prose."); err != nil {
		t.Fatalf("SaveUserProfileContent: %v", err)
	}

	lb := &model.Lorebook{
		Name: "CompatBook",
	}
	entries := []model.LoreEntry{
		{
			Title:    "PreloadDefs",
			Zone:     "prefix",
			Constant: true,
			Enabled:  true,
			Order:    1,
			Content:  "@@only_preload\n<% define('compatHelper', function(x) { return 'PRELOAD_OK:' + x; }); %>",
		},
		{
			Title:    "PreprocEntry",
			Zone:     "tail",
			Constant: true,
			Enabled:  true,
			Order:    2,
			Content:  "@@preprocessing\n<% await activewi('ActiveByPre', true); %>\nPREPROC_NOTE obsidian_sigil",
		},
		{
			Title:    "UsesPreload",
			Zone:     "prefix",
			Constant: true,
			Enabled:  true,
			Order:    3,
			Content:  "<%- compatHelper('ok') %>",
		},
		{
			Title:   "ObsidianLore",
			Keys:    []string{"obsidian_sigil"},
			Zone:    "search",
			Enabled: true,
			Order:   10,
			Content: "Matched obsidian lore secret",
		},
		{
			Title:   "ActiveByPre",
			Keys:    []string{"never_matches_directly"},
			Zone:    "search",
			Enabled: false,
			Order:   11,
			Content: "Activated by preprocessing activewi",
		},
	}
	if err := st.CreateLorebook(ctx, lb, entries); err != nil {
		t.Fatalf("CreateLorebook: %v", err)
	}

	ch := &model.Character{
		Name:               "CompatChar",
		Description:        "Test character",
		FirstMes:           "Welcome.",
		LorebookID:         &lb.ID,
		UserProfileEnabled: true,
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	chatObj, err := svc.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	// Seed sticky inject in chat vars to confirm read-only load does not mutate DB.
	stickySeed := `{"__pt_injects__":[{"key":"k1","content":"sticky-val","order":1,"sticky":1,"uid":"u1"}]}`
	if err := st.PutVariables(ctx, "chat", chatObj.ID, json.RawMessage(stickySeed)); err != nil {
		t.Fatalf("PutVariables: %v", err)
	}

	var gotTarget *llm.Target
	var gotReq llm.Request
	svc.SetRunFunc(fakeGenerateRunner(&gotTarget, &gotReq, "compat-reply"))

	out, err := svc.Generate(ctx, chatObj.ID, GenerateRequest{
		Mode:      "generate",
		UserInput: "Inspect the room",
	})
	if err != nil {
		t.Fatalf("Generate(generate): %v", err)
	}
	if out != "compat-reply" {
		t.Fatalf("Generate output = %q, want %q", out, "compat-reply")
	}

	sysText, allText := flattenRequestText(gotReq)
	if !strings.Contains(allText, "PRELOAD_OK:ok") {
		t.Fatalf("expected @@preload define output in prompt, got:\n%s", allText)
	}
	if !strings.Contains(sysText, "<user_profile>") || !strings.Contains(sysText, "Likes concise atmospheric prose.") {
		t.Fatalf("expected rendered UserProfile in system prompt, got:\n%s", sysText)
	}
	if !strings.Contains(allText, "PREPROC_NOTE") {
		t.Fatalf("expected @@preprocessing output in prompt, got:\n%s", allText)
	}

	var foundLoreCall, foundObsidian, foundActiveWI bool
	for _, msg := range gotReq.Messages {
		for _, part := range msg.Parts {
			if part.ToolCall != nil && part.ToolCall.Name == "lore_read" {
				foundLoreCall = true
			}
			if part.ToolResult != nil {
				if strings.Contains(part.ToolResult.Output, "Matched obsidian lore secret") {
					foundObsidian = true
				}
				if strings.Contains(part.ToolResult.Output, "Activated by preprocessing activewi") {
					foundActiveWI = true
				}
			}
		}
	}
	if !foundLoreCall {
		t.Fatalf("expected synthetic lore_read tool call in request, got %+v", gotReq.Messages)
	}
	if !foundObsidian {
		t.Fatalf("expected keyword lore triggered by @@preprocessing in tool result, got:\n%s", allText)
	}
	if !foundActiveWI {
		t.Fatalf("expected activewi lore triggered by @@preprocessing in tool result, got:\n%s", allText)
	}

	// Ensure Generate did not persist messages, AgentRun rows, or modify sticky variables.
	msgs, err := st.Branch(ctx, *chatObj.CurrentLeafID)
	if err != nil {
		t.Fatalf("Branch: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected only greeting message persisted, got %d", len(msgs))
	}
	var runCount int64
	if err := db.Model(&model.AgentRun{}).Where("chat_id = ?", chatObj.ID).Count(&runCount).Error; err != nil {
		t.Fatalf("count AgentRun: %v", err)
	}
	if runCount != 0 {
		t.Fatalf("expected 0 AgentRun rows for Generate, got %d", runCount)
	}
	rawVars, err := st.GetVariables(ctx, "chat", chatObj.ID)
	if err != nil {
		t.Fatalf("GetVariables: %v", err)
	}
	if !strings.Contains(string(rawVars), "sticky-val") {
		t.Fatalf("expected seeded sticky var untouched, got %s", rawVars)
	}

	// Verify per-chat user profile override "off" excludes <user_profile>.
	if err := st.ApplyUserProfileScope(ctx, nil, map[uint64]string{chatObj.ID: "off"}); err != nil {
		t.Fatalf("ApplyUserProfileScope: %v", err)
	}
	if _, err := svc.Generate(ctx, chatObj.ID, GenerateRequest{
		Mode:      "generate",
		UserInput: "Check again",
	}); err != nil {
		t.Fatalf("Generate(generate, up off): %v", err)
	}
	sysOff, _ := flattenRequestText(gotReq)
	if strings.Contains(sysOff, "<user_profile>") {
		t.Fatalf("expected <user_profile> omitted when chat mode is off, got:\n%s", sysOff)
	}
}

func TestGenerateCompatRawUsesChatProfile(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	profs, err := st.ListProfiles(ctx)
	if err != nil || len(profs) == 0 {
		t.Fatalf("ListProfiles: %v (len=%d)", err, len(profs))
	}
	provID := profs[0].ProviderID

	chatProf := &model.ModelProfile{
		Name:       "ChatCustom",
		ProviderID: provID,
		ModelID:    "gpt-chat-custom",
	}
	if err := st.CreateProfile(ctx, chatProf); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	chatCustom, err := svc.CreateChat(ctx, charID, nil, &chatProf.ID)
	if err != nil {
		t.Fatalf("CreateChat custom: %v", err)
	}

	var gotTarget *llm.Target
	var gotReq llm.Request
	svc.SetRunFunc(fakeGenerateRunner(&gotTarget, &gotReq, "raw-ok"))

	out, err := svc.Generate(ctx, chatCustom.ID, GenerateRequest{
		Mode: "raw",
		Prompts: []PromptMessage{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "hello"},
		},
	})
	if err != nil {
		t.Fatalf("Generate(raw): %v", err)
	}
	if out != "raw-ok" {
		t.Fatalf("Generate(raw) output = %q, want %q", out, "raw-ok")
	}
	if gotTarget == nil || gotTarget.Model != "gpt-chat-custom" {
		t.Fatalf("expected raw mode to use chat profile model gpt-chat-custom, got %+v", gotTarget)
	}

	// Chat without explicit profile falls back to global default profile (gpt-test).
	chatDefault, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat default: %v", err)
	}
	if _, err := svc.Generate(ctx, chatDefault.ID, GenerateRequest{
		Mode:      "raw",
		UserInput: "fallback",
	}); err != nil {
		t.Fatalf("Generate(raw default): %v", err)
	}
	if gotTarget == nil || gotTarget.Model != "gpt-test" {
		t.Fatalf("expected fallback to default profile model gpt-test, got %+v", gotTarget)
	}
}

func TestGenerateCompatPlaceholdersOverridesAndInjects(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	lb := &model.Lorebook{Name: "PlaceholderBook"}
	entries := []model.LoreEntry{
		{Title: "PrefixConst", Zone: "prefix", Constant: true, Enabled: true, Order: 1, Content: "PREFIX_LORE"},
		{Title: "TailConst", Zone: "tail", Constant: true, Enabled: true, Order: 2, Content: "TAIL_LORE"},
		{Title: "KeywordHit", Zone: "search", Keys: []string{"amber_rune"}, Enabled: true, Order: 3, Content: "KEYWORD_LORE"},
	}
	if err := st.CreateLorebook(ctx, lb, entries); err != nil {
		t.Fatalf("CreateLorebook: %v", err)
	}
	ch := &model.Character{
		Name:        "Lyra",
		Description: "CHAR_DESC",
		Personality: "CHAR_PERS",
		Scenario:    "CHAR_SCENARIO",
		MesExample:  "CHAR_EXAMPLES",
		FirstMes:    "GREETING_MSG",
		LorebookID:  &lb.ID,
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	persona := &model.Persona{Name: "Kai", Description: "PERSONA_DESC"}
	if err := st.CreatePersona(ctx, persona); err != nil {
		t.Fatalf("CreatePersona: %v", err)
	}
	chatObj, err := svc.CreateChat(ctx, ch.ID, &persona.ID, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	// Seed extra branch messages for max_chat_history truncation check.
	m1 := &model.Message{ChatID: chatObj.ID, ParentID: chatObj.CurrentLeafID, Role: "user", Content: "HIST_U1", Status: "committed"}
	if err := st.AppendMessage(ctx, m1); err != nil {
		t.Fatalf("AppendMessage m1: %v", err)
	}
	m2 := &model.Message{ChatID: chatObj.ID, ParentID: &m1.ID, Role: "assistant", Content: "HIST_A1", Status: "committed"}
	if err := st.AppendMessage(ctx, m2); err != nil {
		t.Fatalf("AppendMessage m2: %v", err)
	}

	var gotReq llm.Request
	svc.SetRunFunc(fakeGenerateRunner(nil, &gotReq, "ok"))

	ordered := []json.RawMessage{
		json.RawMessage(`"world_info_before"`),
		json.RawMessage(`"persona_description"`),
		json.RawMessage(`"char_description"`),
		json.RawMessage(`"char_personality"`),
		json.RawMessage(`"scenario"`),
		json.RawMessage(`"dialogue_examples"`),
		json.RawMessage(`"world_info_after"`),
		json.RawMessage(`"chat_history"`),
		json.RawMessage(`"user_input"`),
	}
	_, err = svc.Generate(ctx, chatObj.ID, GenerateRequest{
		Mode:           "generate",
		UserInput:      "Touch the amber_rune",
		OrderedPrompts: ordered,
		MaxChatHistory: 2, // keeps HIST_U1 and HIST_A1, drops GREETING_MSG
		Injects: []GenerateInject{
			{Role: "system", Content: "INJ_BEFORE", Position: "before_prompt", Order: 1},
			{Role: "system", Content: "INJ_D1", Position: "in_chat", Depth: 1, Order: 1},
			{Role: "system", Content: "INJ_D0_B", Position: "in_chat", Depth: 0, Order: 2},
			{Role: "system", Content: "INJ_D0_A", Position: "in_chat", Depth: 0, Order: 1},
			{Role: "system", Content: "INJ_NONE", Position: "none", Order: 0},
		},
	})
	if err != nil {
		t.Fatalf("Generate(ordered_prompts): %v", err)
	}

	var gotTexts []string
	for _, msg := range gotReq.Messages {
		gotTexts = append(gotTexts, msg.Role+":"+msg.Parts[0].Text)
	}
	wantTexts := []string{
		"system:INJ_BEFORE",
		"system:PREFIX_LORE\n\nKEYWORD_LORE",
		"system:PERSONA_DESC",
		"system:CHAR_DESC",
		"system:CHAR_PERS",
		"system:CHAR_SCENARIO",
		"system:CHAR_EXAMPLES",
		"system:TAIL_LORE",
		"user:HIST_U1",
		"assistant:HIST_A1",
		"system:INJ_D1",
		"user:Touch the amber_rune",
		"system:INJ_D0_A",
		"system:INJ_D0_B",
	}
	if !reflect.DeepEqual(gotTexts, wantTexts) {
		t.Fatalf("ordered prompts mismatch:\n got=%#v\nwant=%#v", gotTexts, wantTexts)
	}

	// Overrides replace placeholders and ignore P1.2 fields (with_depth_entries / author_note).
	ovWI := "OV_WI_BEFORE"
	ovChar := "OV_CHAR"
	withDepth := true
	authorNote := "IGNORED_AUTHOR_NOTE"
	_, err = svc.Generate(ctx, chatObj.ID, GenerateRequest{
		Mode:           "generate",
		UserInput:      "Override test",
		OrderedPrompts: []json.RawMessage{json.RawMessage(`"world_info_before"`), json.RawMessage(`"char_description"`), json.RawMessage(`"chat_history"`), json.RawMessage(`"user_input"`)},
		Overrides: &GenerateOverrides{
			WorldInfoBefore: &ovWI,
			CharDescription: &ovChar,
			ChatHistory: &GenerateChatHistoryOverride{
				Prompts:          []PromptMessage{{Role: "user", Content: "OV_HIST"}},
				WithDepthEntries: &withDepth,
				AuthorNote:       &authorNote,
			},
		},
	})
	if err != nil {
		t.Fatalf("Generate(overrides): %v", err)
	}
	var ovTexts []string
	for _, msg := range gotReq.Messages {
		ovTexts = append(ovTexts, msg.Role+":"+msg.Parts[0].Text)
	}
	wantOV := []string{
		"system:OV_WI_BEFORE",
		"system:OV_CHAR",
		"user:OV_HIST",
		"user:Override test",
	}
	if !reflect.DeepEqual(ovTexts, wantOV) {
		t.Fatalf("overrides mismatch:\n got=%#v\nwant=%#v", ovTexts, wantOV)
	}
}

func TestGenerateCompatValidationTable(t *testing.T) {
	ctx := context.Background()
	svc, _, _, charID := setupChatTest(t)
	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	var captured llm.Request
	svc.SetRunFunc(fakeGenerateRunner(nil, &captured, "ok"))

	tinyPNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4e, 0x47})
	oversized := "data:image/png;base64," + base64.StdEncoding.EncodeToString(make([]byte, maxCompatImageBytes+1))

	cases := []struct {
		name    string
		req     GenerateRequest
		wantErr bool
		checkFn func(t *testing.T, req llm.Request)
	}{
		{
			name: "accepts valid data png image",
			req: GenerateRequest{
				Mode:      "raw",
				UserInput: "look",
				Image:     tinyPNG,
			},
			checkFn: func(t *testing.T, req llm.Request) {
				t.Helper()
				if len(req.Messages) != 1 || len(req.Messages[0].Parts) != 2 {
					t.Fatalf("expected text+image parts, got %#v", req.Messages)
				}
				if req.Messages[0].Parts[1].ImageMIMEType != "image/png" || len(req.Messages[0].Parts[1].ImageData) != 4 {
					t.Fatalf("unexpected image part: %#v", req.Messages[0].Parts[1])
				}
			},
		},
		{
			name: "rejects http image url",
			req: GenerateRequest{
				Mode:      "raw",
				UserInput: "look",
				Image:     "http://169.254.169.254/latest/meta-data/",
			},
			wantErr: true,
		},
		{
			name: "rejects svg data url",
			req: GenerateRequest{
				Mode:      "raw",
				UserInput: "look",
				Image:     "data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=",
			},
			wantErr: true,
		},
		{
			name: "rejects image over 10MiB",
			req: GenerateRequest{
				Mode:      "raw",
				UserInput: "look",
				Image:     oversized,
			},
			wantErr: true,
		},
		{
			name: "rejects proxy_preset combined with apiurl",
			req: GenerateRequest{
				Mode:      "raw",
				UserInput: "hi",
				CustomAPI: &llm.CustomAPIConfig{
					ProxyPreset: "Default",
					APIURL:      "https://example.com/v1",
				},
			},
			wantErr: true,
		},
		{
			name: "rejects non-in_use preset_name combined with key",
			req: GenerateRequest{
				Mode:       "raw",
				UserInput:  "hi",
				PresetName: "OtherProfile",
				CustomAPI: &llm.CustomAPIConfig{
					Key: "sk-evil",
				},
			},
			wantErr: true,
		},
		{
			name: "rejects invalid json_schema",
			req: GenerateRequest{
				Mode:       "raw",
				UserInput:  "hi",
				JSONSchema: &GenerateJSONSchema{Name: "bad", Schema: json.RawMessage(`{broken`)},
			},
			wantErr: true,
		},
		{
			name: "accepts valid json_schema",
			req: GenerateRequest{
				Mode:       "raw",
				UserInput:  "hi",
				JSONSchema: &GenerateJSONSchema{Name: "card", Schema: json.RawMessage(`{"type":"object"}`)},
			},
			checkFn: func(t *testing.T, req llm.Request) {
				t.Helper()
				if string(req.ResponseSchema) != `{"type":"object"}` || req.ResponseSchemaName != "card" {
					t.Fatalf("unexpected response schema: name=%q schema=%s", req.ResponseSchemaName, req.ResponseSchema)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			captured = llm.Request{}
			_, err := svc.Generate(ctx, chatObj.ID, tc.req)
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidGenerateRequest) {
					t.Fatalf("expected ErrInvalidGenerateRequest, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.checkFn != nil {
				tc.checkFn(t, captured)
			}
		})
	}
}

func TestGenerateStreamToolCallsAndReasoning(t *testing.T) {
	ctx := context.Background()
	svc, _, _, charID := setupChatTest(t)
	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	var gotMaxSteps int
	var gotToolCount int
	var gotChoice string
	svc.SetRunFunc(func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, maxSteps int, toolChoice string) (<-chan llm.Event, error) {
		gotMaxSteps = maxSteps
		gotToolCount = len(tools)
		gotChoice = toolChoice
		ch := make(chan llm.Event, 5)
		ch <- llm.Event{Kind: llm.EventReasoning, Text: "thinking...", ReasoningSignature: "sig-123"}
		ch <- llm.Event{Kind: llm.EventText, Text: "hello "}
		ch <- llm.Event{Kind: llm.EventToolCall, ToolCall: &llm.ToolCall{ID: "call_1", Name: "lookup", Input: json.RawMessage(`{"q":"test"}`)}}
		ch <- llm.Event{Kind: llm.EventDone, Finish: "tool-calls"}
		close(ch)
		return ch, nil
	})

	evCh, err := svc.GenerateStream(ctx, chatObj.ID, GenerateRequest{
		Mode:            "raw",
		Stream:          true,
		ReturnReasoning: true,
		UserInput:       "go",
		ToolChoice:      "auto",
		Tools: []GenerateTool{
			{Type: "function", Function: GenerateToolFunction{Name: "lookup", Description: "d", Parameters: json.RawMessage(`{"type":"object"}`)}},
		},
	})
	if err != nil {
		t.Fatalf("GenerateStream: %v", err)
	}
	if gotMaxSteps != 1 || gotToolCount != 1 || gotChoice != "auto" {
		t.Fatalf("unexpected run args: maxSteps=%d tools=%d choice=%q", gotMaxSteps, gotToolCount, gotChoice)
	}

	var kinds []string
	var doneRes *GenerateResult
	for ev := range evCh {
		kinds = append(kinds, ev.Kind)
		if ev.Kind == "done" {
			doneRes = ev.Result
		}
	}
	wantKinds := []string{"reasoning", "text", "tool_call", "done"}
	if !reflect.DeepEqual(kinds, wantKinds) {
		t.Fatalf("event kinds = %v, want %v", kinds, wantKinds)
	}
	if doneRes == nil || doneRes.ReasoningSignature != "sig-123" || doneRes.Reasoning != "thinking..." {
		t.Fatalf("unexpected done reasoning: %+v", doneRes)
	}
	if len(doneRes.ToolCalls) != 1 || doneRes.ToolCalls[0].Type != "function" || doneRes.ToolCalls[0].Function.Arguments != `{"q":"test"}` {
		t.Fatalf("unexpected tool calls: %+v", doneRes.ToolCalls)
	}
}

func TestFilterScriptInjectsPreservesPositionDepthOrder(t *testing.T) {
	in := []prompt.ScriptInject{
		{Role: "system", Content: "keep", Position: "in_chat", Depth: 2, Order: 7},
		{Role: "invalid", Content: "drop", Position: "in_chat", Depth: 1, Order: 1},
		{Role: "user", Content: "   ", Position: "in_chat", Depth: 1, Order: 1},
	}
	got := filterScriptInjects(in)
	if len(got) != 1 {
		t.Fatalf("expected 1 filtered inject, got %d: %+v", len(got), got)
	}
	if got[0].Position != "in_chat" || got[0].Depth != 2 || got[0].Order != 7 {
		t.Fatalf("expected position/depth/order preserved, got %+v", got[0])
	}
}

func TestOnCommittedMVUPendingAndSkipStateExtract(t *testing.T) {
	ctx := context.Background()
	svc, st, db, _ := setupChatTest(t)

	// Enable state extractor on default profile.
	profs, err := st.ListProfiles(ctx)
	if err != nil || len(profs) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	enableExt := true
	if err := st.UpdateProfile(ctx, profs[0].ID, store.ProfilePatch{StateExtractorEnabled: &enableExt}); err != nil {
		t.Fatalf("UpdateProfile: %v", err)
	}

	ch := &model.Character{
		Name:     "MVUChar",
		FirstMes: "Start.",
		Report:   model.ImportReport{MVU: &model.MVUReport{Signals: []string{"mvu"}}},
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	// Seed a chat state schema so state_extract would normally run.
	chatObj, err := svc.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	parsedSchema, err := state.ParseJSON([]byte(`{"hp":100}`))
	if err != nil {
		t.Fatalf("ParseJSON: %v", err)
	}
	if err := st.SaveStateSchema(ctx, &model.StateSchema{
		ChatID: chatObj.ID,
		Schema: state.MergeInferred(state.Schema{}, parsedSchema),
	}); err != nil {
		t.Fatalf("SaveStateSchema: %v", err)
	}

	// Case 1: MVU tag outside think block, no MainPatches -> Extra.mvu.status=="pending" and skip state_extract.
	mvuReply := "<think>plan</think>Prose.\n<UpdateVariable>hp - 5</UpdateVariable>"
	svc.SetRunFunc(fakeGenerateRunner(nil, nil, mvuReply))
	evCh, err := svc.Send(ctx, chatObj.ID, "hit me")
	if err != nil {
		t.Fatalf("Send 1: %v", err)
	}
	var doneMsg1 *model.Message
	for ev := range evCh.C {
		if ev.Kind == "done" {
			doneMsg1 = ev.Message
		}
	}
	if err := svc.WaitJobs(ctx, chatObj.ID); err != nil {
		t.Fatalf("WaitJobs 1: %v", err)
	}
	if doneMsg1 == nil {
		t.Fatal("expected done message 1")
	}
	gotMsg1, err := st.GetMessage(ctx, doneMsg1.ID)
	if err != nil {
		t.Fatalf("GetMessage 1: %v", err)
	}
	var extra1 map[string]map[string]any
	if err := json.Unmarshal([]byte(gotMsg1.Extra), &extra1); err != nil {
		t.Fatalf("unmarshal extra1 %s: %v", gotMsg1.Extra, err)
	}
	if extra1["mvu"]["status"] != "pending" || extra1["mvu"]["content_hash"] != sha256Hex(string(gotMsg1.Content)) {
		t.Fatalf("unexpected mvu extra1: %+v (content=%q)", extra1, gotMsg1.Content)
	}
	var extractCount int64
	db.Model(&model.AgentRun{}).Where("chat_id = ? AND kind = ?", chatObj.ID, "state_extract").Count(&extractCount)
	if extractCount != 0 {
		t.Fatalf("expected 0 state_extract runs when MVU is pending, got %d", extractCount)
	}

	// Case 2: MVU tag ONLY inside <think> block -> NOT marked pending.
	thinkOnlyReply := "<think>consider <UpdateVariable>foo</UpdateVariable></think>Normal prose."
	svc.SetRunFunc(fakeGenerateRunner(nil, nil, thinkOnlyReply))
	evCh, err = svc.Send(ctx, chatObj.ID, "just think")
	if err != nil {
		t.Fatalf("Send 2: %v", err)
	}
	var doneMsg2 *model.Message
	for ev := range evCh.C {
		if ev.Kind == "done" {
			doneMsg2 = ev.Message
		}
	}
	if err := svc.WaitJobs(ctx, chatObj.ID); err != nil {
		t.Fatalf("WaitJobs 2: %v", err)
	}
	gotMsg2, _ := st.GetMessage(ctx, doneMsg2.ID)
	if strings.Contains(string(gotMsg2.Extra), `"pending"`) {
		t.Fatalf("did not expect pending status for tag inside <think>, got extra=%s", gotMsg2.Extra)
	}
}

func TestGenerateCompatPreserveSystemOrderAndAssemblyFixes(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	lb := &model.Lorebook{Name: "FixBook"}
	entries := []model.LoreEntry{
		{Title: "PrefixConst", Zone: "prefix", Constant: true, Enabled: true, Order: 1, Content: "ORIG_PREFIX_LORE"},
		{Title: "TailConst", Zone: "tail", Constant: true, Enabled: true, Order: 2, Content: "ORIG_TAIL_LORE"},
		{Title: "KwHit", Zone: "search", Keys: []string{"dragon_egg"}, Enabled: true, Order: 3, Content: "DRAGON_LORE_CONTENT"},
	}
	if err := st.CreateLorebook(ctx, lb, entries); err != nil {
		t.Fatalf("CreateLorebook: %v", err)
	}
	presetA := &model.Preset{Name: "WritingPresetA", Kind: "writing"}
	if err := st.CreatePreset(ctx, presetA, []model.PresetEntry{
		{Identifier: "main", Name: "Main", Content: "PRESET_A_MARKER", Enabled: true, Order: 1, Zone: "before", OriginalRole: "system"},
		{Identifier: "worldInfoBefore", Name: "WI Before", Marker: true, Enabled: true, Order: 2, Zone: "before"},
		{Identifier: "personaDescription", Name: "Persona", Marker: true, Enabled: true, Order: 3, Zone: "before"},
		{Identifier: "charDescription", Name: "Char Desc", Marker: true, Enabled: true, Order: 4, Zone: "before"},
		{Identifier: "charPersonality", Name: "Char Pers", Marker: true, Enabled: true, Order: 5, Zone: "before"},
		{Identifier: "scenario", Name: "Scenario", Marker: true, Enabled: true, Order: 6, Zone: "before"},
		{Identifier: "worldInfoAfter", Name: "WI After", Marker: true, Enabled: true, Order: 7, Zone: "before"},
		{Identifier: "dialogueExamples", Name: "Examples", Marker: true, Enabled: true, Order: 8, Zone: "before"},
	}, nil); err != nil {
		t.Fatalf("CreatePreset: %v", err)
	}

	ch := &model.Character{
		Name:        "Aria",
		Description: "ORIG_CHAR_DESC",
		Personality: "ORIG_CHAR_PERS",
		Scenario:    "ORIG_SCENARIO",
		MesExample:  "ORIG_EXAMPLES",
		FirstMes:    "GREETING_0",
		LorebookID:  &lb.ID,
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	persona := &model.Persona{Name: "Robin", Description: "ORIG_PERSONA"}
	if err := st.CreatePersona(ctx, persona); err != nil {
		t.Fatalf("CreatePersona: %v", err)
	}
	chatObj, err := svc.CreateChat(ctx, ch.ID, &persona.ID, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	u1 := &model.Message{ChatID: chatObj.ID, ParentID: chatObj.CurrentLeafID, Role: "user", Content: "HIST_U1", Status: "committed"}
	if err := st.AppendMessage(ctx, u1); err != nil {
		t.Fatalf("AppendMessage u1: %v", err)
	}
	a1 := &model.Message{ChatID: chatObj.ID, ParentID: &u1.ID, Role: "assistant", Content: "HIST_A1", Status: "committed"}
	if err := st.AppendMessage(ctx, a1); err != nil {
		t.Fatalf("AppendMessage a1: %v", err)
	}

	var gotTarget *llm.Target
	var gotReq llm.Request
	svc.SetRunFunc(fakeGenerateRunner(&gotTarget, &gotReq, "ok"))

	// 1. ordered_prompts without "user_input" still appends UserInput; trailing system stays in place;
	// PreserveSystemOrder is true; deep in_chat inject clamps after leading system messages.
	_, err = svc.Generate(ctx, chatObj.ID, GenerateRequest{
		Mode:      "generate",
		UserInput: "UNDECLARED_USER_INPUT",
		OrderedPrompts: []json.RawMessage{
			json.RawMessage(`"char_description"`),
			json.RawMessage(`"chat_history"`),
			json.RawMessage(`{"role":"system","content":"TRAILING_SYS"}`),
		},
		Injects: []GenerateInject{
			{Role: "system", Content: "DEEP_CLAMPED", Position: "in_chat", Depth: 99, Order: 1},
			{Role: "system", Content: "DEPTH_ZERO", Position: "in_chat", Depth: 0, Order: 1},
		},
	})
	if err != nil {
		t.Fatalf("Generate ordered_prompts: %v", err)
	}
	if !gotReq.PreserveSystemOrder {
		t.Fatal("expected PreserveSystemOrder=true for compat generate")
	}
	var gotOrder []string
	for _, m := range gotReq.Messages {
		gotOrder = append(gotOrder, m.Role+":"+m.Parts[0].Text)
	}
	wantOrder := []string{
		"system:ORIG_CHAR_DESC",
		"system:DEEP_CLAMPED",
		"assistant:GREETING_0",
		"user:HIST_U1",
		"assistant:HIST_A1",
		"system:TRAILING_SYS",
		"user:UNDECLARED_USER_INPUT",
		"system:DEPTH_ZERO",
	}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("ordered messages mismatch:\n got=%#v\nwant=%#v", gotOrder, wantOrder)
	}

	// 2. max_chat_history: 1 with keyword hits preserves user_input and kwStep (never drops user_input).
	_, err = svc.Generate(ctx, chatObj.ID, GenerateRequest{
		Mode:           "generate",
		UserInput:      "Look at the dragon_egg",
		MaxChatHistory: 1,
	})
	if err != nil {
		t.Fatalf("Generate max_chat_history=1: %v", err)
	}
	_, allText := flattenRequestText(gotReq)
	if !strings.Contains(allText, "Look at the dragon_egg") {
		t.Fatalf("expected user_input preserved with max_chat_history=1, got:\n%s", allText)
	}
	if !strings.Contains(allText, "DRAGON_LORE_CONTENT") {
		t.Fatalf("expected keyword lore step preserved with max_chat_history=1, got:\n%s", allText)
	}
	if strings.Contains(allText, "GREETING_0") || strings.Contains(allText, "HIST_U1") {
		t.Fatalf("expected older history truncated with max_chat_history=1, got:\n%s", allText)
	}
	if !strings.Contains(allText, "HIST_A1") {
		t.Fatalf("expected last history turn HIST_A1 kept with max_chat_history=1, got:\n%s", allText)
	}

	// 3. overrides without ordered_prompts still runs prompt.Build (keeps preset entries) and applies overrides.
	ovDesc := "OV_CHAR_DESC_ONLY"
	ovPers := "OV_CHAR_PERS_ONLY"
	ovScen := "OV_SCEN_ONLY"
	ovPersona := "OV_PERSONA_ONLY"
	ovWIB := "OV_WI_BEFORE_ONLY"
	ovWIA := "OV_WI_AFTER_ONLY"
	ovEx := "OV_EXAMPLES_ONLY"
	_, err = svc.Generate(ctx, chatObj.ID, GenerateRequest{
		Mode:       "generate",
		PresetName: "WritingPresetA",
		UserInput:  "Test overrides with dragon_egg",
		Overrides: &GenerateOverrides{
			CharDescription:    &ovDesc,
			CharPersonality:    &ovPers,
			Scenario:           &ovScen,
			PersonaDescription: &ovPersona,
			WorldInfoBefore:    &ovWIB,
			WorldInfoAfter:     &ovWIA,
			DialogueExamples:   &ovEx,
			ChatHistory: &GenerateChatHistoryOverride{
				Prompts: []PromptMessage{{Role: "user", Content: "OV_HIST_TURN"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("Generate overrides+preset_name: %v", err)
	}
	if gotTarget == nil || gotTarget.Model != "gpt-test" {
		t.Fatalf("expected writing preset_name to preserve default chat target gpt-test, got %+v", gotTarget)
	}
	_, ovAll := flattenRequestText(gotReq)
	for _, want := range []string{"PRESET_A_MARKER", ovDesc, ovPers, ovScen, ovPersona, ovWIB, ovWIA, ovEx, "OV_HIST_TURN"} {
		if !strings.Contains(ovAll, want) {
			t.Fatalf("expected %q in prompt.Build output with overrides, got:\n%s", want, ovAll)
		}
	}
	for _, unwanted := range []string{"ORIG_CHAR_DESC", "ORIG_PREFIX_LORE", "ORIG_TAIL_LORE", "DRAGON_LORE_CONTENT", "HIST_U1"} {
		if strings.Contains(ovAll, unwanted) {
			t.Fatalf("did not expect %q after override, got:\n%s", unwanted, ovAll)
		}
	}
}

func TestGenerateCompatPresetProfileAndSamplingOverrides(t *testing.T) {
	ctx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	profs, err := st.ListProfiles(ctx)
	if err != nil || len(profs) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	altProf := &model.ModelProfile{
		Name:       "ProxyAlt",
		ProviderID: profs[0].ProviderID,
		ModelID:    "alt-base-model",
	}
	if err := st.CreateProfile(ctx, altProf); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	var gotTarget *llm.Target
	var gotReq llm.Request
	svc.SetRunFunc(fakeGenerateRunner(&gotTarget, &gotReq, "ok"))

	// 1. Default target with top-level model/sampling/stop overrides.
	temp := 0.3
	topP := 0.85
	maxTok := 256
	_, err = svc.Generate(ctx, chatObj.ID, GenerateRequest{
		Mode:        "raw",
		UserInput:   "hi",
		Model:       "override-model",
		Temperature: &temp,
		TopP:        &topP,
		MaxTokens:   &maxTok,
		Stop:        []string{"END"},
	})
	if err != nil {
		t.Fatalf("Generate default overrides: %v", err)
	}
	if gotTarget == nil || gotTarget.Model != "override-model" {
		t.Fatalf("gotTarget.Model = %+v, want override-model", gotTarget)
	}
	if gotReq.Sampling == nil || *gotReq.Sampling.Temperature != 0.3 || *gotReq.Sampling.TopP != 0.85 || *gotReq.Sampling.MaxTokens != 256 || !reflect.DeepEqual(gotReq.Sampling.StopSequences, []string{"END"}) {
		t.Fatalf("unexpected sampling overrides: %+v", gotReq.Sampling)
	}

	// 2. custom_api.proxy_preset resolves profile and applies custom_api sampling/model overrides.
	pTemp := 0.55
	pTopP := 0.9
	_, err = svc.Generate(ctx, chatObj.ID, GenerateRequest{
		Mode:      "raw",
		UserInput: "proxy",
		CustomAPI: &llm.CustomAPIConfig{
			ProxyPreset: "ProxyAlt",
			Model:       "proxy-override-model",
			Temperature: &pTemp,
			TopP:        &pTopP,
			MaxTokens:   128,
		},
	})
	if err != nil {
		t.Fatalf("Generate proxy_preset: %v", err)
	}
	if gotTarget == nil || gotTarget.Model != "proxy-override-model" {
		t.Fatalf("gotTarget.Model = %+v, want proxy-override-model", gotTarget)
	}
	if gotReq.Sampling == nil || *gotReq.Sampling.Temperature != 0.55 || *gotReq.Sampling.TopP != 0.9 || *gotReq.Sampling.MaxTokens != 128 {
		t.Fatalf("unexpected proxy sampling: %+v", gotReq.Sampling)
	}

	// 3. preset_name falls back to ModelProfile name when no writing preset matches.
	_, err = svc.Generate(ctx, chatObj.ID, GenerateRequest{
		Mode:       "raw",
		UserInput:  "fallback",
		PresetName: "ProxyAlt",
	})
	if err != nil {
		t.Fatalf("Generate preset_name profile fallback: %v", err)
	}
	if gotTarget == nil || gotTarget.Model != "alt-base-model" {
		t.Fatalf("expected fallback to ProxyAlt profile model alt-base-model, got %+v", gotTarget)
	}
}

func TestDetectMVUUpdateTag(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    bool
	}{
		{"plain prose", "Hello world.", false},
		{"closed think hides tag", "<think>plan <UpdateVariable>x</UpdateVariable></think>Prose.", false},
		{"unclosed think hides tag", "Prose <think>truncated <UpdateVariable>x", false},
		{"unclosed thinking hides tag", "<thinking>cut off <JSONPatch>[]", false},
		{"unclosed reasoning hides tag", "<reasoning>cut off <VariableUpdate>x", false},
		{"unclosed thought hides tag", "<thought>cut off <Update>x", false},
		{"unclosed analysis hides tag", "<analysis>cut off <updatevariable>x", false},
		{"closed thought hides tag", "<thought>a <jsonpatch>[]</thought>ok", false},
		{"closed think then unclosed think", "<think>ok</think> text <think>cut <UpdateVariable>", false},
		{"closed think then tag then unclosed think", "<think>a</think> <UpdateVariable>x</UpdateVariable> <think>cut", true},
		{"closed think then tag then prose", "<think>a</think> mid <updatevariable>x</updatevariable> <think>b", true},
		{"lowercase updatevariable", "<updatevariable>hp=1</updatevariable>", true},
		{"lowercase variableupdate", "<variableupdate>hp=1</variableupdate>", true},
		{"lowercase update", "<update>hp=1</update>", true},
		{"lowercase jsonpatch", "<jsonpatch>[]</jsonpatch>", true},
		{"uppercase UPDATEVARIABLE", "<UPDATEVARIABLE>hp=1</UPDATEVARIABLE>", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := detectMVUUpdateTag(tc.content); got != tc.want {
				t.Fatalf("detectMVUUpdateTag(%q) = %v, want %v", tc.content, got, tc.want)
			}
		})
	}
}

func TestOnCommittedMVUCancelledParentContext(t *testing.T) {
	ctx := context.Background()
	svc, st, db, _ := setupChatTest(t)

	ch := &model.Character{
		Name:     "MVUCancelChar",
		FirstMes: "Start.",
		Report:   model.ImportReport{MVU: &model.MVUReport{Signals: []string{"mvu"}}},
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chatObj, err := svc.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	turnCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Cancel turnCtx deterministically right before agent.RunTurn invokes OnCommitted
	// (when FinishAgentRunWithMetrics updates agent_runs).
	const cbName = "test_cancel_before_mvu_on_committed"
	if err := db.Callback().Update().Before("gorm:update").Register(cbName, func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "agent_runs" {
			cancel()
		}
	}); err != nil {
		t.Fatalf("register gorm callback: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Callback().Update().Remove(cbName)
	})

	svc.SetRunFunc(fakeGenerateRunner(nil, nil, "Done.\n<updatevariable>hp - 1</updatevariable>"))
	evCh, err := svc.Send(turnCtx, chatObj.ID, "go")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	for range evCh.C {
	}

	var msgs []model.Message
	if err := db.Where("chat_id = ? AND role = ?", chatObj.ID, "assistant").Order("id DESC").Find(&msgs).Error; err != nil {
		t.Fatalf("load assistant msgs: %v", err)
	}
	if len(msgs) == 0 {
		t.Fatal("expected committed assistant message")
	}
	latest := msgs[0]
	var extra map[string]map[string]any
	if err := json.Unmarshal([]byte(latest.Extra), &extra); err != nil {
		t.Fatalf("unmarshal extra %q: %v", latest.Extra, err)
	}
	if extra["mvu"]["status"] != "pending" || extra["mvu"]["content_hash"] != sha256Hex(string(latest.Content)) {
		t.Fatalf("expected extra.mvu pending persisted despite cancelled parent ctx, got %+v", extra)
	}
}
