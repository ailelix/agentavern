package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
)

func seedCompatCharacterAndChat(t *testing.T, env *testEnv) (uint64, uint64, []uint64) {
	t.Helper()
	ctx := context.Background()

	initRaw, _ := json.Marshal(map[string]any{"hp": []any{100, "HP"}})
	tplSchema := state.Schema{
		Root: &state.Node{
			Type:  "object",
			Order: []string{"hp"},
			Properties: map[string]*state.Node{
				"hp": {Type: "number", Described: true, Description: "HP", Rule: "keep 0-100"},
			},
		},
	}

	ch := &model.Character{
		Name:         "CompatChar",
		FirstMes:     "Hello greeting",
		SourceFormat: "v2",
	}
	err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{
		Character: ch,
		StateTemplate: &model.StateTemplate{
			Schema:  tplSchema,
			Initial: model.LongText(initRaw),
		},
	})
	if err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	prov := &model.Provider{
		Name:    "test-prov",
		Source:  model.SourceCustomOpenAIChat,
		BaseURL: "http://localhost/mock",
		Secrets: model.ProviderSecrets{APIKey: "dummy"},
	}
	if err := env.store.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	prof := &model.ModelProfile{
		Name:       "test-prof",
		ProviderID: prov.ID,
		ModelID:    "gpt-mock",
	}
	if err := env.store.CreateProfile(ctx, prof); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := env.store.PutSetting(ctx, store.SettingDefaultProfile, strconv.FormatUint(prof.ID, 10)); err != nil {
		t.Fatalf("PutSetting: %v", err)
	}

	chatObj, err := env.chat.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	if chatObj.CurrentLeafID == nil {
		t.Fatalf("expected non-nil CurrentLeafID after CreateChat")
	}

	// Share initial snapshot with a newly appended message so copy-on-write is exercised.
	msg1, err := env.store.GetMessage(ctx, *chatObj.CurrentLeafID)
	if err != nil {
		t.Fatalf("GetMessage(leaf): %v", err)
	}
	msg2 := &model.Message{
		ChatID:          chatObj.ID,
		ParentID:        &msg1.ID,
		Role:            "assistant",
		Content:         model.LongText("Second message"),
		Status:          "committed",
		StateSnapshotID: msg1.StateSnapshotID,
	}
	if err := env.store.AppendMessage(ctx, msg2); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}

	return ch.ID, chatObj.ID, []uint64{msg1.ID, msg2.ID}
}

func TestVariablesAPI(t *testing.T) {
	env := setupTestServer(t, "")
	_, chatID, _ := seedCompatCharacterAndChat(t, env)

	// Global variables default empty and persist on PUT.
	code, body := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/variables?scope=global", nil)
	if code != http.StatusOK {
		t.Fatalf("GET global vars status=%d body=%s", code, body)
	}

	code, body = doJSON(t, env.client, http.MethodPut, env.ts.URL+"/api/variables?scope=global", map[string]any{
		"data": map[string]any{"flag": true, "score": 42},
	})
	if code != http.StatusOK {
		t.Fatalf("PUT global vars status=%d body=%s", code, body)
	}

	code, body = doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/variables?scope=global", nil)
	if code != http.StatusOK {
		t.Fatalf("GET global vars status=%d body=%s", code, body)
	}
	var got struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Data["flag"] != true || got.Data["score"] != float64(42) {
		t.Fatalf("unexpected global vars: %#v", got)
	}

	// Chat-scoped variables.
	chatURL := env.ts.URL + "/api/variables?scope=chat&owner=" + strconv.FormatUint(chatID, 10)
	code, body = doJSON(t, env.client, http.MethodPut, chatURL, map[string]any{
		"data": map[string]any{"turn": 3},
	})
	if code != http.StatusOK {
		t.Fatalf("PUT chat vars status=%d body=%s", code, body)
	}
	code, body = doJSON(t, env.client, http.MethodGet, chatURL, nil)
	if code != http.StatusOK {
		t.Fatalf("GET chat vars status=%d body=%s", code, body)
	}
	var gotChat struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &gotChat); err != nil {
		t.Fatalf("unmarshal chat vars: %v", err)
	}
	if gotChat.Data["turn"] != float64(3) {
		t.Fatalf("unexpected chat vars: %#v", gotChat)
	}
}

func TestMessageRawStateAPIAndCopyOnWrite(t *testing.T) {
	env := setupTestServer(t, "")
	_, _, msgIDs := seedCompatCharacterAndChat(t, env)
	msg1URL := env.ts.URL + "/api/messages/" + strconv.FormatUint(msgIDs[0], 10) + "/state/raw"
	msg2URL := env.ts.URL + "/api/messages/" + strconv.FormatUint(msgIDs[1], 10) + "/state/raw"

	code, body := doJSON(t, env.client, http.MethodGet, msg1URL, nil)
	if code != http.StatusOK {
		t.Fatalf("GET raw state status=%d body=%s", code, body)
	}
	var rawResp struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &rawResp); err != nil {
		t.Fatalf("unmarshal raw state: %v", err)
	}
	tuple, ok := rawResp.Data["hp"].([]any)
	if !ok || len(tuple) != 2 || tuple[0] != float64(100) || tuple[1] != "HP" {
		t.Fatalf("expected MVU tuple [100, HP], got %#v", rawResp.Data)
	}

	// Modify msg2 raw state; copy-on-write must leave msg1 snapshot untouched.
	code, body = doJSON(t, env.client, http.MethodPut, msg2URL, map[string]any{
		"data": map[string]any{"hp": []any{75, "HP"}},
	})
	if code != http.StatusOK {
		t.Fatalf("PUT raw state status=%d body=%s", code, body)
	}

	_, body1 := doJSON(t, env.client, http.MethodGet, msg1URL, nil)
	_, body2 := doJSON(t, env.client, http.MethodGet, msg2URL, nil)
	var r1, r2 struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(body1, &r1)
	_ = json.Unmarshal(body2, &r2)

	t1 := r1.Data["hp"].([]any)
	t2 := r2.Data["hp"].([]any)
	if t1[0] != float64(100) || t2[0] != float64(75) {
		t.Fatalf("copy-on-write failed: msg1=%v, msg2=%v", t1, t2)
	}
}

func TestCreateChatMessagesAPI(t *testing.T) {
	env := setupTestServer(t, "")
	_, chatID, _ := seedCompatCharacterAndChat(t, env)

	url := env.ts.URL + "/api/chats/" + strconv.FormatUint(chatID, 10) + "/messages"
	code, body := doJSON(t, env.client, http.MethodPost, url, map[string]any{
		"role":    "user",
		"content": "Knock knock",
	})
	if code != http.StatusCreated {
		t.Fatalf("POST message status=%d body=%s", code, body)
	}
	var created struct {
		ID      uint64 `json:"id"`
		Role    string `json:"role"`
		Content string `json:"content"`
		Floor   int    `json:"floor"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("unmarshal created message: %v", err)
	}
	if created.Role != "user" || created.Content != "Knock knock" || created.Floor != 2 {
		t.Fatalf("unexpected created message: %+v", created)
	}
}

func TestGenerateCompatAPI(t *testing.T) {
	env := setupTestServer(t, "")
	_, chatID, _ := seedCompatCharacterAndChat(t, env)

	var seenRequests []llm.Request
	env.chat.SetRunFunc(func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		seenRequests = append(seenRequests, req)
		ch := make(chan llm.Event, 2)
		ch <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Generated reply"}
		close(ch)
		return ch, nil
	})

	genURL := env.ts.URL + "/api/chats/" + strconv.FormatUint(chatID, 10) + "/generate"

	// mode=generate
	code, body := doJSON(t, env.client, http.MethodPost, genURL, map[string]any{
		"mode":       "generate",
		"user_input": "say hello",
	})
	if code != http.StatusOK {
		t.Fatalf("generate mode=generate status=%d body=%s", code, body)
	}
	var gResp struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(body, &gResp)
	if gResp.Text != "Generated reply" {
		t.Fatalf("unexpected generate text: %q", gResp.Text)
	}

	// mode=raw
	code, body = doJSON(t, env.client, http.MethodPost, genURL, map[string]any{
		"mode": "raw",
		"prompts": []map[string]string{
			{"role": "system", "content": "sys instruction"},
			{"role": "user", "content": "raw question"},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("generate mode=raw status=%d body=%s", code, body)
	}
	_ = json.Unmarshal(body, &gResp)
	if gResp.Text != "Generated reply" {
		t.Fatalf("unexpected raw generate text: %q", gResp.Text)
	}
	if len(seenRequests) != 2 || len(seenRequests[1].Messages) != 2 || len(seenRequests[1].Messages[1].Parts) == 0 || seenRequests[1].Messages[1].Parts[0].Text != "raw question" {
		t.Fatalf("expected raw prompts passed through, got %#v", seenRequests)
	}

	// Ephemeral generate must not persist extra messages into chat.
	_, chatBody := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/chats/"+strconv.FormatUint(chatID, 10), nil)
	var chatDetail struct {
		Messages []any `json:"messages"`
	}
	_ = json.Unmarshal(chatBody, &chatDetail)
	if len(chatDetail.Messages) != 2 {
		t.Fatalf("expected chat message count still 2, got %d", len(chatDetail.Messages))
	}
}

func TestPutCharacterStateSchemaAPI(t *testing.T) {
	env := setupTestServer(t, "")
	charID, chatID, _ := seedCompatCharacterAndChat(t, env)
	ctx := context.Background()

	url := env.ts.URL + "/api/characters/" + strconv.FormatUint(charID, 10) + "/state-schema"
	code, body := doJSON(t, env.client, http.MethodPut, url, map[string]any{
		"json_schema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"hp": map[string]any{"type": "number", "minimum": 0, "maximum": 100},
			},
			"required":             []string{"hp"},
			"additionalProperties": false,
		},
	})
	if code != http.StatusOK {
		t.Fatalf("PUT state-schema status=%d body=%s", code, body)
	}

	tpl, err := env.store.GetStateTemplate(ctx, charID)
	if err != nil {
		t.Fatalf("GetStateTemplate: %v", err)
	}
	hpNode := tpl.Schema.Root.Properties["hp"]
	if hpNode == nil || hpNode.Min == nil || *hpNode.Min != 0 || hpNode.Max == nil || *hpNode.Max != 100 {
		t.Fatalf("expected min=0/max=100 in template, got %#v", hpNode)
	}
	if !hpNode.Described || hpNode.Rule != "keep 0-100" {
		t.Fatalf("expected Described & Rule preserved, got %#v", hpNode)
	}

	// Existing chat's StateSchema must stay unchanged.
	ss, err := env.store.GetStateSchema(ctx, chatID)
	if err != nil {
		t.Fatalf("GetStateSchema: %v", err)
	}
	chatHP := ss.Schema.Root.Properties["hp"]
	if chatHP == nil || chatHP.Min != nil || chatHP.Max != nil {
		t.Fatalf("expected existing chat schema untouched, got %#v", chatHP)
	}
}

func TestCardScriptButtonsAndSTCharacter(t *testing.T) {
	env := setupTestServer(t, "")
	card := `{"spec":"chara_card_v3","spec_version":"3.0","name":"Ark","data":{
		"name":"Ark","first_mes":"hi","character_version":"V1.0",
		"extensions":{
			"story_stage":{"format":"ark-v1"},
			"tavern_helper":{"scripts":[
				{"type":"script","enabled":true,"id":"a","name":"Player","content":"console.log(1)",
				 "button":{"enabled":true,"buttons":[{"name":"Open","visible":true}]}},
				{"type":"script","enabled":true,"id":"b","name":"Hidden","content":"console.log(2)",
				 "button":{"enabled":false,"buttons":[{"name":"Nope","visible":true}]}}
			]}
		}}}`
	_, charID := importTestFile(t, env, "ark.json", []byte(card))

	type scriptDTO struct {
		ID      uint64          `json:"id"`
		Name    string          `json:"name"`
		Buttons json.RawMessage `json:"buttons"`
	}
	listScripts := func() []scriptDTO {
		t.Helper()
		code, raw := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/characters/"+strconv.FormatUint(charID, 10)+"/scripts", nil)
		if code != http.StatusOK {
			t.Fatalf("GET scripts status = %d: %s", code, raw)
		}
		var out []scriptDTO
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal scripts: %v", err)
		}
		return out
	}
	want := map[string]string{"Player": `[{"name":"Open","visible":true}]`, "Hidden": `[]`}
	check := func(scripts []scriptDTO) {
		t.Helper()
		if len(scripts) != 2 {
			t.Fatalf("want 2 scripts, got %d", len(scripts))
		}
		for _, sc := range scripts {
			if string(sc.Buttons) != want[sc.Name] {
				t.Fatalf("script %s buttons = %s, want %s", sc.Name, sc.Buttons, want[sc.Name])
			}
		}
	}
	check(listScripts())

	// Rows imported before button.buttons was read have NULL buttons; they are derived from raw.
	if err := env.db.Exec("UPDATE card_scripts SET buttons = NULL").Error; err != nil {
		t.Fatalf("clear buttons: %v", err)
	}
	check(listScripts())

	code, raw := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/characters/"+strconv.FormatUint(charID, 10)+"/st-character", nil)
	if code != http.StatusOK {
		t.Fatalf("GET st-character status = %d: %s", code, raw)
	}
	var stChar struct {
		Name string `json:"name"`
		Data struct {
			CharacterVersion string `json:"character_version"`
			Extensions       struct {
				StoryStage   map[string]any `json:"story_stage"`
				TavernHelper struct {
					Scripts []struct {
						Content string `json:"content"`
					} `json:"scripts"`
				} `json:"tavern_helper"`
			} `json:"extensions"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &stChar); err != nil {
		t.Fatalf("unmarshal st-character: %v", err)
	}
	if stChar.Name != "Ark" || stChar.Data.CharacterVersion != "V1.0" || stChar.Data.Extensions.StoryStage["format"] != "ark-v1" {
		t.Fatalf("unexpected st-character: %s", raw)
	}
	for _, sc := range stChar.Data.Extensions.TavernHelper.Scripts {
		if sc.Content != "" {
			t.Fatalf("script content should be stripped: %s", raw)
		}
	}
}
