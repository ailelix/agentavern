package chat

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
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
