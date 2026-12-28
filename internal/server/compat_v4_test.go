package server_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/importer/st"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/server"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
)

func TestCompatV4ChatMessageDTOAndPatchMeta(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()
	charID, chatID, msgIDs := seedCompatCharacterAndChat(t, env)

	// Enable user profile so RecordEditSignal would record an "edit" signal on user edits.
	if err := env.store.UpdateCharacter(ctx, charID, store.CharacterPatch{
		Description: ptrString("desc"),
	}); err != nil {
		t.Fatalf("UpdateCharacter: %v", err)
	}
	if err := env.db.Model(&model.Character{}).Where("id = ?", charID).Update("user_profile_enabled", true).Error; err != nil {
		t.Fatalf("enable user profile: %v", err)
	}
	if err := env.store.PutSetting(ctx, store.SettingUserProfileEnabled, "1"); err != nil {
		t.Fatalf("PutSetting user profile global: %v", err)
	}

	// Add a swipe sibling on floor 1 to verify is_hidden sibling sync and swipe DTO fields.
	sib := &model.Message{
		ChatID:   chatID,
		ParentID: &msgIDs[0],
		Role:     "assistant",
		Content:  "Alt swipe",
		Status:   "committed",
	}
	if err := env.store.AppendMessage(ctx, sib); err != nil {
		t.Fatalf("AppendMessage sib: %v", err)
	}

	// GET /api/chats/:id?include_swipes=true normalizes empty extra to {} and exposes is_hidden + created_at.
	code, body := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/chats/"+strconv.FormatUint(chatID, 10)+"?include_swipes=true", nil)
	if code != http.StatusOK {
		t.Fatalf("GET chat: code=%d body=%s", code, body)
	}
	var detail struct {
		Messages []struct {
			ID       uint64          `json:"id"`
			IsHidden bool            `json:"is_hidden"`
			Extra    json.RawMessage `json:"extra"`
			Swipes   []struct {
				ID        uint64          `json:"id"`
				IsHidden  bool            `json:"is_hidden"`
				Extra     json.RawMessage `json:"extra"`
				CreatedAt time.Time       `json:"created_at"`
			} `json:"swipes"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatalf("unmarshal chat detail: %v", err)
	}
	if len(detail.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(detail.Messages))
	}
	f1 := detail.Messages[1]
	if f1.IsHidden || string(f1.Extra) != "{}" {
		t.Fatalf("expected default is_hidden=false and extra={}, got hidden=%v extra=%s", f1.IsHidden, f1.Extra)
	}
	if len(f1.Swipes) != 2 {
		t.Fatalf("expected 2 swipes on floor 1, got %d", len(f1.Swipes))
	}
	for _, sw := range f1.Swipes {
		if sw.IsHidden || string(sw.Extra) != "{}" || sw.CreatedAt.IsZero() {
			t.Fatalf("unexpected swipe DTO: %+v", sw)
		}
	}

	// Validation table for PATCH /api/messages/:id.
	patchURL := env.ts.URL + "/api/messages/" + strconv.FormatUint(msgIDs[1], 10)
	badCases := []struct {
		name string
		body map[string]any
	}{
		{"no fields", map[string]any{}},
		{"invalid source", map[string]any{"content": "x", "source": "bot"}},
		{"non-object extra", map[string]any{"extra": []int{1, 2}}},
	}
	for _, tc := range badCases {
		t.Run("patch_bad/"+tc.name, func(t *testing.T) {
			code, b := doJSON(t, env.client, http.MethodPatch, patchURL, tc.body)
			if code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d body=%s", code, b)
			}
		})
	}

	// is_hidden updates synchronize to all swipe siblings on the floor.
	code, body = doJSON(t, env.client, http.MethodPatch, patchURL, map[string]any{"is_hidden": true})
	if code != http.StatusOK {
		t.Fatalf("PATCH is_hidden: code=%d body=%s", code, body)
	}
	sibAfter, err := env.store.GetMessage(ctx, sib.ID)
	if err != nil {
		t.Fatalf("GetMessage sib: %v", err)
	}
	if !sibAfter.IsHidden {
		t.Fatalf("expected swipe sibling %d to inherit is_hidden=true", sib.ID)
	}

	// source: "script" updates content & extra while skipping RecordEditSignal.
	code, body = doJSON(t, env.client, http.MethodPatch, patchURL, map[string]any{
		"content": "Script updated content",
		"extra":   map[string]any{"mvu": map[string]any{"status": "applied"}},
		"source":  "script",
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH script content: code=%d body=%s", code, body)
	}
	var editCount int64
	if err := env.db.Model(&model.UserSignal{}).Where("kind = ? AND message_id = ?", "edit", msgIDs[1]).Count(&editCount).Error; err != nil {
		t.Fatalf("count signals: %v", err)
	}
	if editCount != 0 {
		t.Fatalf("expected 0 edit signals for source=script, got %d", editCount)
	}

	// source: "user" records an edit signal.
	code, body = doJSON(t, env.client, http.MethodPatch, patchURL, map[string]any{
		"content": "User edited content",
		"source":  "user",
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH user content: code=%d body=%s", code, body)
	}
	if err := env.db.Model(&model.UserSignal{}).Where("kind = ? AND message_id = ?", "edit", msgIDs[1]).Count(&editCount).Error; err != nil {
		t.Fatalf("count signals: %v", err)
	}
	if editCount != 1 {
		t.Fatalf("expected 1 edit signal for source=user, got %d", editCount)
	}
}

func TestCompatV4TreeSpliceInsertAndRotate(t *testing.T) {
	env := setupTestServer(t, "")
	_, chatID, msgIDs := seedCompatCharacterAndChat(t, env)
	base := env.ts.URL + "/api/chats/" + strconv.FormatUint(chatID, 10)

	// Append floor 2 with is_hidden and extra.
	code, body := doJSON(t, env.client, http.MethodPost, base+"/messages", map[string]any{
		"role":      "user",
		"content":   "floor-2",
		"is_hidden": true,
		"extra":     map[string]any{"tag": "f2"},
	})
	if code != http.StatusCreated {
		t.Fatalf("append floor 2: code=%d body=%s", code, body)
	}
	var m2 struct {
		ID       uint64          `json:"id"`
		IsHidden bool            `json:"is_hidden"`
		Extra    json.RawMessage `json:"extra"`
	}
	_ = json.Unmarshal(body, &m2)
	if !m2.IsHidden || string(m2.Extra) != `{"tag":"f2"}` {
		t.Fatalf("unexpected appended message: %+v", m2)
	}

	// Conflict table: stale leaf_id returns 409 Conflict with CodeConflict.
	staleLeaf := msgIDs[0]
	conflictCases := []struct {
		name string
		path string
		body map[string]any
	}{
		{"insert_at_stale", "/messages", map[string]any{"role": "user", "content": "x", "insert_at": 1, "leaf_id": staleLeaf}},
		{"insert_before_stale", "/messages", map[string]any{"role": "user", "content": "x", "insert_before": 1, "leaf_id": staleLeaf}},
		{"splice_delete_stale", "/messages/splice-delete", map[string]any{"leaf_id": staleLeaf, "floors": []int{1}}},
		{"rotate_stale", "/messages/rotate", map[string]any{"leaf_id": staleLeaf, "begin": 1, "middle": 2, "end": 3}},
	}
	for _, tc := range conflictCases {
		t.Run(tc.name, func(t *testing.T) {
			code, b := doJSON(t, env.client, http.MethodPost, base+tc.path, tc.body)
			if code != http.StatusConflict {
				t.Fatalf("expected 409, got %d body=%s", code, b)
			}
			var errResp server.ErrorResponse
			_ = json.Unmarshal(b, &errResp)
			if errResp.Code != server.CodeConflict {
				t.Fatalf("expected code=%s, got %q", server.CodeConflict, errResp.Code)
			}
		})
	}

	// Valid insert_before=1 splices a new floor before floor 1 (total 4 floors: 0, inserted, 1, 2).
	code, body = doJSON(t, env.client, http.MethodPost, base+"/messages", map[string]any{
		"role":          "system",
		"content":       "inserted-1",
		"insert_before": 1,
		"leaf_id":       m2.ID,
	})
	if code != http.StatusCreated {
		t.Fatalf("insert_before=1: code=%d body=%s", code, body)
	}

	// Cannot delete floor 0 -> 400.
	code, body = doJSON(t, env.client, http.MethodPost, base+"/messages/splice-delete", map[string]any{
		"leaf_id": m2.ID,
		"floors":  []int{0},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 deleting floor 0, got %d body=%s", code, body)
	}

	// Rotate [1, 2, 4) -> [floor-1, floor-2, inserted-1].
	code, body = doJSON(t, env.client, http.MethodPost, base+"/messages/rotate", map[string]any{
		"leaf_id": m2.ID,
		"begin":   1,
		"middle":  2,
		"end":     4,
	})
	if code != http.StatusOK {
		t.Fatalf("rotate: code=%d body=%s", code, body)
	}
	var rotResp struct {
		OK            bool   `json:"ok"`
		CurrentLeafID uint64 `json:"current_leaf_id"`
	}
	_ = json.Unmarshal(body, &rotResp)
	if !rotResp.OK || rotResp.CurrentLeafID == 0 {
		t.Fatalf("unexpected rotate response: %+v", rotResp)
	}

	// Verify rotated contents order.
	gotOrder := fetchBranchContents(t, env, chatID)
	wantOrder := []string{"Hello greeting", "Second message", "floor-2", "inserted-1"}
	if strings.Join(gotOrder, "|") != strings.Join(wantOrder, "|") {
		t.Fatalf("after rotate want=%v got=%v", wantOrder, gotOrder)
	}

	// Splice-delete floor 2 ("floor-2").
	code, body = doJSON(t, env.client, http.MethodPost, base+"/messages/splice-delete", map[string]any{
		"leaf_id": rotResp.CurrentLeafID,
		"floors":  []int{2},
	})
	if code != http.StatusOK {
		t.Fatalf("splice-delete: code=%d body=%s", code, body)
	}
	var delResp struct {
		DeletedFloors []int   `json:"deleted_floors"`
		CurrentLeafID *uint64 `json:"current_leaf_id"`
	}
	_ = json.Unmarshal(body, &delResp)
	if len(delResp.DeletedFloors) != 1 || delResp.DeletedFloors[0] != 2 || delResp.CurrentLeafID == nil {
		t.Fatalf("unexpected splice-delete response: %+v", delResp)
	}
	gotOrder = fetchBranchContents(t, env, chatID)
	wantOrder = []string{"Hello greeting", "Second message", "inserted-1"}
	if strings.Join(gotOrder, "|") != strings.Join(wantOrder, "|") {
		t.Fatalf("after splice-delete want=%v got=%v", wantOrder, gotOrder)
	}
}

func TestCompatV4CharactersPresetsScriptsRegex(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	// 1. POST /api/characters creates V3 character and exposes fields on detail + st-character.
	msTS := int64(1735689600000) // ms timestamp -> should normalize to 1735689600
	code, body := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/characters", map[string]any{
		"name":                 "V3Hero",
		"description":          "desc",
		"nickname":             "HeroNick",
		"creator":              "Author",
		"character_version":    "1.2.3",
		"group_only_greetings": []string{"Group hi"},
		"source":               []string{"https://example.com/card"},
		"assets":               []map[string]any{{"type": "icon", "uri": "ccdefault:", "name": "main", "ext": "png"}},
		"creation_date":        msTS,
		"modification_date":    int64(1735689700),
		"spec_version":         "3.0",
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /api/characters: code=%d body=%s", code, body)
	}
	var charDetail struct {
		ID                 uint64          `json:"id"`
		Nickname           string          `json:"nickname"`
		Creator            string          `json:"creator"`
		CharacterVersion   string          `json:"character_version"`
		GroupOnlyGreetings []string        `json:"group_only_greetings"`
		Source             []string        `json:"source"`
		Assets             json.RawMessage `json:"assets"`
		CreationDate       *int64          `json:"creation_date"`
		ModificationDate   *int64          `json:"modification_date"`
		SpecVersion        string          `json:"spec_version"`
	}
	if err := json.Unmarshal(body, &charDetail); err != nil {
		t.Fatalf("unmarshal characterDetail: %v", err)
	}
	if charDetail.Nickname != "HeroNick" || charDetail.Creator != "Author" || charDetail.CharacterVersion != "1.2.3" ||
		len(charDetail.GroupOnlyGreetings) != 1 || len(charDetail.Source) != 1 ||
		charDetail.CreationDate == nil || *charDetail.CreationDate != 1735689600 ||
		charDetail.ModificationDate == nil || *charDetail.ModificationDate != 1735689700 ||
		charDetail.SpecVersion != "3.0" {
		t.Fatalf("unexpected characterDetail: %+v", charDetail)
	}

	code, body = doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/characters/"+strconv.FormatUint(charDetail.ID, 10)+"/st-character", nil)
	if code != http.StatusOK {
		t.Fatalf("GET st-character: code=%d body=%s", code, body)
	}
	var stCard struct {
		SpecVersion string `json:"spec_version"`
		Data        struct {
			Nickname           string   `json:"nickname"`
			Creator            string   `json:"creator"`
			CharacterVersion   string   `json:"character_version"`
			GroupOnlyGreetings []string `json:"group_only_greetings"`
			Source             []string `json:"source"`
			Assets             []any    `json:"assets"`
			CreationDate       int64    `json:"creation_date"`
			ModificationDate   int64    `json:"modification_date"`
		} `json:"data"`
	}
	_ = json.Unmarshal(body, &stCard)
	if stCard.SpecVersion != "3.0" || stCard.Data.Nickname != "HeroNick" || stCard.Data.Creator != "Author" ||
		stCard.Data.CharacterVersion != "1.2.3" || len(stCard.Data.GroupOnlyGreetings) != 1 ||
		len(stCard.Data.Source) != 1 || len(stCard.Data.Assets) != 1 ||
		stCard.Data.CreationDate != 1735689600 || stCard.Data.ModificationDate != 1735689700 {
		t.Fatalf("unexpected st-character V3 metadata: %+v", stCard)
	}

	// 2. PUT /api/characters/:id/scripts replaces scripts cleanly.
	charScriptsURL := env.ts.URL + "/api/characters/" + strconv.FormatUint(charDetail.ID, 10) + "/scripts"
	code, body = doJSON(t, env.client, http.MethodPut, charScriptsURL, []map[string]any{
		{"name": "S1", "content": "console.log(1)", "enabled": true, "buttons": []map[string]any{{"name": "Btn", "visible": true}}},
	})
	if code != http.StatusOK {
		t.Fatalf("PUT char scripts: code=%d body=%s", code, body)
	}
	var charScripts []struct {
		Name    string `json:"name"`
		Content string `json:"content"`
		Enabled bool   `json:"enabled"`
	}
	_ = json.Unmarshal(body, &charScripts)
	if len(charScripts) != 1 || charScripts[0].Name != "S1" || !charScripts[0].Enabled {
		t.Fatalf("unexpected char scripts: %+v", charScripts)
	}

	// 3. POST /api/presets & duplicate 409 & PATCH /api/presets/:id & builtin protection.
	code, body = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/presets", map[string]any{
		"name":     "WriterOne",
		"raw_json": map[string]any{"temperature": 0.7, "extensions": map[string]any{"keep": true, "TavernHelper_scripts": []map[string]any{{"name": "Legacy", "content": "old()"}}}},
		"entries":  []map[string]any{{"identifier": "main", "name": "Main", "content": "Be helpful", "zone": "before"}},
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /api/presets: code=%d body=%s", code, body)
	}
	var preset struct {
		ID   uint64 `json:"id"`
		Name string `json:"name"`
	}
	_ = json.Unmarshal(body, &preset)

	// Duplicate writing preset name -> 409 Conflict.
	code, body = doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/presets", map[string]any{"name": "WriterOne"})
	if code != http.StatusConflict {
		t.Fatalf("expected 409 duplicate preset, got %d body=%s", code, body)
	}

	// PATCH rename & update raw_json.
	code, body = doJSON(t, env.client, http.MethodPatch, env.ts.URL+"/api/presets/"+strconv.FormatUint(preset.ID, 10), map[string]any{
		"name": "WriterRenamed",
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH preset rename: code=%d body=%s", code, body)
	}

	// Builtin preset PATCH rejected with 400.
	builtin := &model.Preset{Name: "BuiltinP", Kind: "writing", Builtin: true}
	if err := env.store.CreatePreset(ctx, builtin, nil, nil); err != nil {
		t.Fatalf("CreatePreset builtin: %v", err)
	}
	code, body = doJSON(t, env.client, http.MethodPatch, env.ts.URL+"/api/presets/"+strconv.FormatUint(builtin.ID, 10), map[string]any{"name": "Nope"})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 patching builtin preset, got %d body=%s", code, body)
	}

	// 4. PUT /api/presets/:id/scripts round-trip with GET /api/presets/:id/scripts (clears legacy TavernHelper_scripts & preserves extensions.keep).
	presetScriptsURL := env.ts.URL + "/api/presets/" + strconv.FormatUint(preset.ID, 10) + "/scripts"
	code, body = doJSON(t, env.client, http.MethodPut, presetScriptsURL, []map[string]any{
		{"name": "PS1", "content": "console.log('p')", "enabled": false, "buttons": []map[string]any{{"name": "Run", "visible": true}}},
	})
	if code != http.StatusOK {
		t.Fatalf("PUT preset scripts: code=%d body=%s", code, body)
	}
	code, body = doJSON(t, env.client, http.MethodGet, presetScriptsURL, nil)
	if code != http.StatusOK {
		t.Fatalf("GET preset scripts: code=%d body=%s", code, body)
	}
	var pScripts []struct {
		Key     string          `json:"key"`
		Name    string          `json:"name"`
		Content string          `json:"content"`
		Enabled bool            `json:"enabled"`
		Buttons json.RawMessage `json:"buttons"`
	}
	_ = json.Unmarshal(body, &pScripts)
	if len(pScripts) != 1 || pScripts[0].Name != "PS1" || pScripts[0].Content != "console.log('p')" || pScripts[0].Enabled || !strings.Contains(string(pScripts[0].Buttons), "Run") {
		t.Fatalf("unexpected preset scripts round-trip: %+v", pScripts)
	}
	reloadedPreset, err := env.store.GetPreset(ctx, preset.ID)
	if err != nil {
		t.Fatalf("GetPreset: %v", err)
	}
	if !strings.Contains(string(reloadedPreset.RawJSON), `"keep":true`) {
		t.Fatalf("expected unrelated extensions.keep preserved, got %s", reloadedPreset.RawJSON)
	}
	if strings.Contains(string(reloadedPreset.RawJSON), "TavernHelper_scripts") {
		t.Fatalf("expected legacy TavernHelper_scripts cleared, got %s", reloadedPreset.RawJSON)
	}

	// 5. PUT /api/regex round-trip across scopes.
	rxCases := []struct {
		name    string
		scope   string
		ownerID uint64
	}{
		{"global", "global", 0},
		{"character", "character", charDetail.ID},
		{"preset", "preset", preset.ID},
	}
	for _, tc := range rxCases {
		t.Run("put_regex/"+tc.name, func(t *testing.T) {
			u := fmt.Sprintf("%s/api/regex?scope=%s&owner_id=%d", env.ts.URL, tc.scope, tc.ownerID)
			code, b := doJSON(t, env.client, http.MethodPut, u, []map[string]any{
				{"name": "RuleA", "find_regex": "/foo/g", "replace_string": "bar", "display_only": true, "placement": []int{2}},
				{"name": "RuleB", "find_regex": "/baz/g", "replace_string": "qux", "prompt_only": true, "placement": []int{1}},
			})
			if code != http.StatusOK {
				t.Fatalf("PUT regex: code=%d body=%s", code, b)
			}
			// Replace again with single rule.
			code, b = doJSON(t, env.client, http.MethodPut, u, []map[string]any{
				{"name": "RuleOnly", "find_regex": "/only/g", "replace_string": "one"},
			})
			if code != http.StatusOK {
				t.Fatalf("PUT regex replace: code=%d body=%s", code, b)
			}
			var list []struct {
				Name    string `json:"name"`
				Scope   string `json:"scope"`
				OwnerID uint64 `json:"owner_id"`
			}
			_ = json.Unmarshal(b, &list)
			if len(list) != 1 || list[0].Name != "RuleOnly" || list[0].Scope != tc.scope || list[0].OwnerID != tc.ownerID {
				t.Fatalf("unexpected regex list after replace: %+v", list)
			}
		})
	}
}

func TestCompatV4BootstrapFilteringBudgetAndRedaction(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()
	charID, chatID, _ := seedCompatCharacterAndChat(t, env)

	// Add persona with sensitive query params in URL (edge check).
	persona := &model.Persona{Name: "Alice", Description: "hero", AvatarPath: "avatars/a.png"}
	if err := env.store.CreatePersona(ctx, persona); err != nil {
		t.Fatalf("CreatePersona: %v", err)
	}
	if err := env.store.UpdateChat(ctx, chatID, store.ChatPatch{PersonaID: &persona.ID}); err != nil {
		t.Fatalf("UpdateChat persona: %v", err)
	}

	// Add card script for character.
	if err := env.store.ReplaceCardScripts(ctx, charID, []model.CardScript{
		{Name: "CardScript", Content: "void 0;", Enabled: true, Buttons: json.RawMessage("[]")},
	}); err != nil {
		t.Fatalf("ReplaceCardScripts: %v", err)
	}

	// Writing preset with secret key and URL userinfo/query token.
	smallPreset := &model.Preset{
		Name: "ActiveWriter",
		Kind: "writing",
		RawJSON: model.LongText(`{
			"temperature": 0.6,
			"api_key": "sk-SUPER-SECRET",
			"proxy_password": "secret-password",
			"endpoint": "https://user:pass@example.com/v1?api_key=leak&token=leak2&ok=1",
			"extensions": {"tavern_helper": {"scripts": [{"id": "ps1", "name": "PresetScript", "content": "ok()", "enabled": true}]}}
		}`),
	}
	if err := env.store.CreatePreset(ctx, smallPreset, nil, nil); err != nil {
		t.Fatalf("CreatePreset small: %v", err)
	}

	// Background preset must be excluded from presets and writing_presets_raw.
	bgPreset := &model.Preset{
		Name:    "SecretBG",
		Kind:    "background",
		RawJSON: model.LongText(`{"bg":true}`),
	}
	if err := env.store.CreatePreset(ctx, bgPreset, nil, nil); err != nil {
		t.Fatalf("CreatePreset bg: %v", err)
	}

	// Oversized writing preset (>2MB) must be omitted from writing_presets_raw.
	bigBlob := strings.Repeat("x", (2*1024*1024)+1024)
	hugePreset := &model.Preset{
		Name:    "HugeWriter",
		Kind:    "writing",
		RawJSON: model.LongText(fmt.Sprintf(`{"pad":"%s"}`, bigBlob)),
	}
	if err := env.store.CreatePreset(ctx, hugePreset, nil, nil); err != nil {
		t.Fatalf("CreatePreset huge: %v", err)
	}

	// Wire writing profile + background profile.
	prov := &model.Provider{Name: "p2", Source: model.SourceCustomOpenAIChat, BaseURL: "http://localhost", Secrets: model.ProviderSecrets{APIKey: "sk-PROV-SECRET"}}
	if err := env.store.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	writeProf := &model.ModelProfile{Name: "MainWrite", ProviderID: prov.ID, ModelID: "m1", PresetID: &smallPreset.ID}
	if err := env.store.CreateProfile(ctx, writeProf); err != nil {
		t.Fatalf("CreateProfile write: %v", err)
	}
	bgProf := &model.ModelProfile{Name: "BgProfile", ProviderID: prov.ID, ModelID: "m2", PresetID: &bgPreset.ID}
	if err := env.store.CreateProfile(ctx, bgProf); err != nil {
		t.Fatalf("CreateProfile bg: %v", err)
	}
	if err := env.store.PutSetting(ctx, store.SettingBackgroundProviderID, strconv.FormatUint(prov.ID, 10)); err != nil {
		t.Fatalf("PutSetting bg provider: %v", err)
	}
	if err := env.store.PutSetting(ctx, store.SettingBackgroundModel, "m2"); err != nil {
		t.Fatalf("PutSetting bg model: %v", err)
	}
	if err := env.store.UpdateChat(ctx, chatID, store.ChatPatch{ProfileID: &writeProf.ID}); err != nil {
		t.Fatalf("UpdateChat profile: %v", err)
	}

	code, body := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/chats/"+strconv.FormatUint(chatID, 10)+"/compat-bootstrap", nil)
	if code != http.StatusOK {
		t.Fatalf("GET compat-bootstrap: code=%d body=%s", code, body)
	}
	bodyStr := string(body)
	for _, secret := range []string{"sk-SUPER-SECRET", "sk-PROV-SECRET", "secret-password", "user:pass@", "api_key=leak", "token=leak2", "SecretBG"} {
		if strings.Contains(bodyStr, secret) {
			t.Fatalf("bootstrap response leaked %q", secret)
		}
	}

	var boot struct {
		CurrentPersonaID *uint64 `json:"current_persona_id"`
		Presets          []struct {
			Name string `json:"name"`
		} `json:"presets"`
		InUsePresetID     *uint64                    `json:"in_use_preset_id"`
		InUsePresetRaw    map[string]any             `json:"in_use_preset_raw"`
		WritingPresetsRaw map[string]json.RawMessage `json:"writing_presets_raw"`
		Profiles          []string                   `json:"profiles"`
		BackgroundProfile string                     `json:"background_profile"`
		Characters        []struct {
			Name string `json:"name"`
		} `json:"characters"`
		ScriptTrees struct {
			Character []struct {
				Name string `json:"name"`
			} `json:"character"`
			Preset []struct {
				Name string `json:"name"`
			} `json:"preset"`
		} `json:"script_trees"`
	}
	if err := json.Unmarshal(body, &boot); err != nil {
		t.Fatalf("unmarshal bootstrap: %v", err)
	}
	if boot.CurrentPersonaID == nil || *boot.CurrentPersonaID != persona.ID {
		t.Fatalf("expected current_persona_id=%d, got %v", persona.ID, boot.CurrentPersonaID)
	}
	if boot.InUsePresetID == nil || *boot.InUsePresetID != smallPreset.ID {
		t.Fatalf("expected in_use_preset_id=%d, got %v", smallPreset.ID, boot.InUsePresetID)
	}
	if boot.BackgroundProfile != "" {
		t.Fatalf("expected background_profile=\"\" (deprecated), got %q", boot.BackgroundProfile)
	}
	if endpoint, _ := boot.InUsePresetRaw["endpoint"].(string); endpoint != "https://example.com/v1?ok=1" {
		t.Fatalf("expected sanitized endpoint URL, got %q", endpoint)
	}
	if _, ok := boot.WritingPresetsRaw["ActiveWriter"]; !ok {
		t.Fatalf("expected ActiveWriter in writing_presets_raw")
	}
	if _, ok := boot.WritingPresetsRaw["HugeWriter"]; ok {
		t.Fatalf("expected HugeWriter omitted due to 2MB cap")
	}
	if len(boot.ScriptTrees.Character) != 1 || boot.ScriptTrees.Character[0].Name != "CardScript" {
		t.Fatalf("unexpected character script tree: %+v", boot.ScriptTrees.Character)
	}
	if len(boot.ScriptTrees.Preset) != 1 || boot.ScriptTrees.Preset[0].Name != "PresetScript" {
		t.Fatalf("unexpected preset script tree: %+v", boot.ScriptTrees.Preset)
	}
}

func TestCompatV4MVUCommit(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()
	charID, chatID, msgIDs := seedCompatCharacterAndChat(t, env)
	msgID := msgIDs[1]

	// Enable user profile to ensure mvu-commit with content does NOT record edit signal.
	_ = env.db.Model(&model.Character{}).Where("id = ?", charID).Update("user_profile_enabled", true).Error
	_ = env.store.PutSetting(ctx, store.SettingUserProfileEnabled, "1")

	// Set a StateSchema with min/max and enum constraints.
	minHP, maxHP := 0.0, 100.0
	if err := env.store.SaveStateSchema(ctx, &model.StateSchema{
		ChatID: chatID,
		Schema: state.Schema{
			Root: &state.Node{
				Type: "object",
				Properties: map[string]*state.Node{
					"hp":   {Type: "number", Min: &minHP, Max: &maxHP, Described: true},
					"mood": {Type: "string", Enum: []any{"calm", "happy"}},
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveStateSchema: %v", err)
	}

	// Mark message Extra.mvu as pending with content_hash "abc123".
	extra := model.LongText(`{"mvu":{"status":"pending","content_hash":"abc123"}}`)
	if _, err := env.store.UpdateMessageMeta(ctx, msgID, nil, nil, &extra); err != nil {
		t.Fatalf("UpdateMessageMeta: %v", err)
	}
	origMsg, _ := env.store.GetMessage(ctx, msgID)
	origSnapID := origMsg.StateSnapshotID

	commitURL := env.ts.URL + "/api/messages/" + strconv.FormatUint(msgID, 10) + "/mvu-commit"

	// Wrong hash -> 409 Conflict.
	code, body := doJSON(t, env.client, http.MethodPost, commitURL, map[string]any{
		"expected_hash": "wrong",
		"data":          map[string]any{"hp": []any{80, "HP"}, "mood": "calm"},
	})
	if code != http.StatusConflict {
		t.Fatalf("expected 409 on hash mismatch, got %d body=%s", code, body)
	}

	// Schema violation (invalid enum) -> 400 Bad Request, status remains pending.
	code, body = doJSON(t, env.client, http.MethodPost, commitURL, map[string]any{
		"expected_hash": "abc123",
		"data":          map[string]any{"hp": []any{80, "HP"}, "mood": "angry"},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 on enum violation, got %d body=%s", code, body)
	}

	// Valid commit with hp > max (should clamp to 100) and updated content.
	code, body = doJSON(t, env.client, http.MethodPost, commitURL, map[string]any{
		"expected_hash": "abc123",
		"data":          map[string]any{"hp": []any{150, "HP"}, "mood": "happy"},
		"content":       "MVU finalized content",
	})
	if code != http.StatusOK {
		t.Fatalf("mvu-commit: code=%d body=%s", code, body)
	}
	var resp struct {
		OK              bool   `json:"ok"`
		StateSnapshotID uint64 `json:"state_snapshot_id"`
	}
	_ = json.Unmarshal(body, &resp)
	if !resp.OK || resp.StateSnapshotID == 0 || (origSnapID != nil && resp.StateSnapshotID == *origSnapID) {
		t.Fatalf("expected new copy-on-write snapshot ID, got %+v (orig=%v)", resp, origSnapID)
	}

	// Duplicate commit -> 409 Conflict.
	code, body = doJSON(t, env.client, http.MethodPost, commitURL, map[string]any{
		"expected_hash": "abc123",
		"data":          map[string]any{"hp": []any{80, "HP"}, "mood": "calm"},
	})
	if code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate commit, got %d body=%s", code, body)
	}

	// Verify persisted snapshot clamped hp to 100, content updated, Extra.mvu.status=="applied", and no edit signal recorded.
	snap, err := env.store.GetSnapshotByID(ctx, resp.StateSnapshotID)
	if err != nil {
		t.Fatalf("GetSnapshotByID: %v", err)
	}
	if !strings.Contains(string(snap.Data), "[100,\"HP\"]") {
		t.Fatalf("expected hp clamped to 100 in snapshot, got %s", snap.Data)
	}
	afterMsg, _ := env.store.GetMessage(ctx, msgID)
	if string(afterMsg.Content) != "MVU finalized content" || !strings.Contains(string(afterMsg.Extra), `"status":"applied"`) {
		t.Fatalf("unexpected message after mvu-commit: content=%q extra=%s", afterMsg.Content, afterMsg.Extra)
	}
	var editCount int64
	_ = env.db.Model(&model.UserSignal{}).Where("kind = ? AND message_id = ?", "edit", msgID).Count(&editCount).Error
	if editCount != 0 {
		t.Fatalf("expected 0 edit signals after mvu-commit, got %d", editCount)
	}
}

func fetchBranchContents(t *testing.T, env *testEnv, chatID uint64) []string {
	t.Helper()
	code, body := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/chats/"+strconv.FormatUint(chatID, 10), nil)
	if code != http.StatusOK {
		t.Fatalf("GET chat: code=%d body=%s", code, body)
	}
	var detail struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(body, &detail)
	out := make([]string, len(detail.Messages))
	for i, m := range detail.Messages {
		out[i] = m.Content
	}
	return out
}

func ptrString(s string) *string { return &s }

type sseEvent struct {
	Event string
	Data  string
}

func parseSSEStream(body []byte) []sseEvent {
	var events []sseEvent
	var cur sseEvent
	sc := bufio.NewScanner(bytes.NewReader(body))
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if cur.Event != "" || cur.Data != "" {
				events = append(events, cur)
				cur = sseEvent{}
			}
			continue
		}
		if strings.HasPrefix(line, "event: ") {
			cur.Event = strings.TrimPrefix(line, "event: ")
		} else if strings.HasPrefix(line, "data: ") {
			cur.Data = strings.TrimPrefix(line, "data: ")
		}
	}
	if cur.Event != "" || cur.Data != "" {
		events = append(events, cur)
	}
	return events
}

func TestCompatV4GenerateStreamAndSecurity(t *testing.T) {
	env := setupTestServer(t, "")
	_, chatID, _ := seedCompatCharacterAndChat(t, env)
	genURL := env.ts.URL + "/api/chats/" + strconv.FormatUint(chatID, 10) + "/generate"

	// 1. SSE stream sequence with reasoning, text, tool_call (JSON string args), and done.
	env.chat.SetRunFunc(func(_ context.Context, _ *llm.Target, _ llm.Request, tools []llm.Tool, maxSteps int, _ string) (<-chan llm.Event, error) {
		if maxSteps != 1 || len(tools) != 1 {
			t.Errorf("expected single-step tool passthrough (maxSteps=1, tools=1), got maxSteps=%d tools=%d", maxSteps, len(tools))
		}
		ch := make(chan llm.Event, 5)
		ch <- llm.Event{Kind: llm.EventReasoning, Text: "ponder", ReasoningSignature: "sig-xyz"}
		ch <- llm.Event{Kind: llm.EventText, Text: "Hello "}
		ch <- llm.Event{Kind: llm.EventText, Text: "world"}
		ch <- llm.Event{Kind: llm.EventToolCall, ToolCall: &llm.ToolCall{ID: "tc_1", Name: "roll", Input: json.RawMessage(`{"sides":20}`)}}
		ch <- llm.Event{Kind: llm.EventDone, Finish: "tool-calls"}
		close(ch)
		return ch, nil
	})

	code, body := doJSON(t, env.client, http.MethodPost, genURL, map[string]any{
		"mode":             "raw",
		"stream":           true,
		"return_reasoning": true,
		"user_input":       "roll a die",
		"tools": []map[string]any{
			{"type": "function", "function": map[string]any{"name": "roll", "parameters": map[string]any{"type": "object"}}},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("SSE generate status=%d body=%s", code, body)
	}
	events := parseSSEStream(body)
	var names []string
	for _, ev := range events {
		names = append(names, ev.Event)
	}
	wantNames := []string{"reasoning", "text", "text", "tool_call", "done"}
	if strings.Join(names, ",") != strings.Join(wantNames, ",") {
		t.Fatalf("SSE event sequence = %v, want %v (body=%s)", names, wantNames, body)
	}
	var tcPayload map[string]any
	if err := json.Unmarshal([]byte(events[3].Data), &tcPayload); err != nil {
		t.Fatalf("unmarshal tool_call: %v", err)
	}
	if tcPayload["id"] != "tc_1" || tcPayload["name"] != "roll" || tcPayload["arguments"] != `{"sides":20}` {
		t.Fatalf("unexpected tool_call SSE payload: %+v", tcPayload)
	}
	var donePayload map[string]any
	if err := json.Unmarshal([]byte(events[4].Data), &donePayload); err != nil {
		t.Fatalf("unmarshal done: %v", err)
	}
	if donePayload["text"] != "Hello world" || donePayload["reasoning"] != "ponder" || donePayload["reasoning_signature"] != "sig-xyz" {
		t.Fatalf("unexpected done SSE payload: %+v", donePayload)
	}

	// 2. Table-driven 400 validation errors & happy paths.
	env.chat.SetRunFunc(func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, maxSteps int, _ string) (<-chan llm.Event, error) {
		if maxSteps != 1 {
			t.Errorf("expected maxSteps=1, got %d", maxSteps)
		}
		ch := make(chan llm.Event, 2)
		ch <- llm.Event{Kind: llm.EventText, Text: "ok"}
		ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(ch)
		return ch, nil
	})
	tinyPNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4e, 0x47})
	validationCases := []struct {
		name string
		body map[string]any
		want int
	}{
		{
			name: "custom_api proxy_preset + apiurl returns 400",
			body: map[string]any{
				"mode":       "raw",
				"user_input": "hi",
				"custom_api": map[string]any{
					"proxy_preset": "Default",
					"apiurl":       "https://evil.example/v1",
				},
			},
			want: http.StatusBadRequest,
		},
		{
			name: "http image url returns 400",
			body: map[string]any{
				"mode":       "raw",
				"user_input": "look",
				"image":      "http://example.com/a.png",
			},
			want: http.StatusBadRequest,
		},
		{
			name: "data image url succeeds",
			body: map[string]any{
				"mode":       "raw",
				"user_input": "look",
				"image":      tinyPNG,
			},
			want: http.StatusOK,
		},
		{
			name: "json_schema valid succeeds",
			body: map[string]any{
				"mode":        "raw",
				"user_input":  "hi",
				"json_schema": map[string]any{"name": "obj", "schema": map[string]any{"type": "object"}},
			},
			want: http.StatusOK,
		},
	}
	for _, tc := range validationCases {
		t.Run(tc.name, func(t *testing.T) {
			c, b := doJSON(t, env.client, http.MethodPost, genURL, tc.body)
			if c != tc.want {
				t.Fatalf("status=%d want=%d body=%s", c, tc.want, b)
			}
		})
	}

	// 3. SSE error event redacts custom API key and custom header value.
	env.chat.SetRunFunc(func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, 1)
		ch <- llm.Event{Kind: llm.EventError, Err: fmt.Errorf("upstream failed with sk-super-secret and hdr-secret-999")}
		close(ch)
		return ch, nil
	})
	code, body = doJSON(t, env.client, http.MethodPost, genURL, map[string]any{
		"mode":       "raw",
		"stream":     true,
		"user_input": "err test",
		"custom_api": map[string]any{
			"apiurl": "http://127.0.0.1:1/v1",
			"key":    "sk-super-secret",
			"source": "openai",
			"model":  "m",
			"custom_include_headers": map[string]string{
				"X-Auth": "hdr-secret-999",
			},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("SSE error test status=%d body=%s", code, body)
	}
	if strings.Contains(string(body), "sk-super-secret") || strings.Contains(string(body), "hdr-secret-999") {
		t.Fatalf("secret leaked in SSE error body: %s", body)
	}
	errEvents := parseSSEStream(body)
	if len(errEvents) != 1 || errEvents[0].Event != "error" {
		t.Fatalf("expected single error SSE event, got %+v", errEvents)
	}
}

func TestCompatV4PresetBidirectionalSync(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	// 1. POST /api/presets with ST raw_json and empty entries populates PresetEntry rows.
	initialRaw := map[string]any{
		"temperature": 0.85,
		"extensions":  map[string]any{"keep": "yes", "nested": map[string]any{"flag": true}},
		"prompts": []map[string]any{
			{
				"identifier":        "sys-1",
				"name":              "System One",
				"role":              "system",
				"content":           "Hello <% getvar('x') %>",
				"marker":            false,
				"system_prompt":     true,
				"custom_meta":       "preserve-me",
				"injection_depth":   4,
				"injection_order":   100,
				"injection_trigger": []string{"normal"},
				"forbid_overrides":  true,
			},
			{
				"identifier": "chatHistory",
				"name":       "Chat History",
				"role":       "system",
				"content":    "",
				"marker":     true,
			},
			{
				"identifier":         "post-1",
				"name":               "Post One",
				"role":               "user",
				"content":            "After chat",
				"marker":             false,
				"injection_position": 1,
			},
		},
		"prompt_order": []map[string]any{
			{
				"character_id": 100001,
				"order": []map[string]any{
					{"identifier": "sys-1", "enabled": true},
					{"identifier": "chatHistory", "enabled": true},
					{"identifier": "post-1", "enabled": false},
				},
			},
			{
				"character_id": 100000,
				"order":        []map[string]any{{"identifier": "sys-1", "enabled": true}},
			},
		},
	}

	code, body := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/presets", map[string]any{
		"name":     "SyncPreset",
		"raw_json": initialRaw,
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /api/presets: code=%d body=%s", code, body)
	}
	var created struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(body, &created)

	entries, err := env.store.ListPresetEntries(ctx, created.ID)
	if err != nil {
		t.Fatalf("ListPresetEntries: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries populated from raw_json, got %d", len(entries))
	}
	if entries[0].Identifier != "sys-1" || !entries[0].HasEJS || entries[0].Zone != "before" || !entries[0].Enabled ||
		entries[0].InjectionDepth == nil || *entries[0].InjectionDepth != 4 ||
		entries[0].InjectionOrder == nil || *entries[0].InjectionOrder != 100 ||
		len(entries[0].InjectionTriggers) != 1 || entries[0].InjectionTriggers[0] != "normal" ||
		!entries[0].ForbidOverrides {
		t.Fatalf("unexpected sys-1 entry from raw_json: %+v", entries[0])
	}
	if entries[1].Identifier != "chatHistory" || !entries[1].Marker {
		t.Fatalf("unexpected chatHistory entry: %+v", entries[1])
	}
	if entries[2].Identifier != "post-1" || entries[2].Zone != "after" || entries[2].Enabled {
		t.Fatalf("unexpected post-1 entry: %+v", entries[2])
	}

	// 2. PATCH /api/presets/:id with updated raw_json atomically updates PresetEntry rows.
	updatedRaw := map[string]any{
		"temperature": 0.42,
		"extensions":  map[string]any{"keep": "still-yes"},
		"prompts": []map[string]any{
			{"identifier": "sys-1", "name": "Sys Updated", "role": "system", "content": "Updated content", "system_prompt": true, "custom_meta": "keep-meta"},
			{"identifier": "chatHistory", "name": "Chat History", "role": "system", "marker": true},
			{"identifier": "post-1", "name": "Post One", "role": "user", "content": "After updated", "injection_position": 1},
		},
		"prompt_order": []map[string]any{
			{
				"character_id": 100001,
				"order": []map[string]any{
					{"identifier": "sys-1", "enabled": false},
					{"identifier": "chatHistory", "enabled": true},
					{"identifier": "post-1", "enabled": true},
				},
			},
		},
	}
	presetURL := env.ts.URL + "/api/presets/" + strconv.FormatUint(created.ID, 10)
	code, body = doJSON(t, env.client, http.MethodPatch, presetURL, map[string]any{"raw_json": updatedRaw})
	if code != http.StatusOK {
		t.Fatalf("PATCH /api/presets/:id: code=%d body=%s", code, body)
	}
	entries, err = env.store.ListPresetEntries(ctx, created.ID)
	if err != nil {
		t.Fatalf("ListPresetEntries after PATCH raw_json: %v", err)
	}
	if len(entries) != 3 || entries[0].Name != "Sys Updated" || entries[0].Content != "Updated content" || entries[0].Enabled || !entries[2].Enabled {
		t.Fatalf("entries not synced from PATCH raw_json: %+v", entries)
	}

	// 3. UI POST /api/presets/:id/entries syncs back into Preset.RawJSON.
	code, body = doJSON(t, env.client, http.MethodPost, presetURL+"/entries", map[string]any{
		"identifier":    "ui-new",
		"name":          "UI Added",
		"content":       "Added via UI",
		"enabled":       true,
		"zone":          "after",
		"original_role": "system",
	})
	if code != http.StatusCreated {
		t.Fatalf("POST entry: code=%d body=%s", code, body)
	}
	var uiEntry struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(body, &uiEntry)

	// 4. UI PATCH /api/preset-entries/:id updates name/content/enabled in Preset.RawJSON while preserving unknown fields & extensions.
	code, body = doJSON(t, env.client, http.MethodPatch, env.ts.URL+"/api/preset-entries/"+strconv.FormatUint(entries[0].ID, 10), map[string]any{
		"name":    "Sys UI Edited",
		"content": "UI edited body",
		"enabled": true,
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH entry: code=%d body=%s", code, body)
	}

	// 5. UI reorder moves post-1 (which had injection_position: 1) into "before" zone and verifies round-trip.
	code, body = doJSON(t, env.client, http.MethodPut, presetURL+"/order", map[string]any{
		"entries": []map[string]any{
			{"id": entries[2].ID, "zone": "before"},
			{"id": entries[0].ID, "zone": "before"},
			{"id": entries[1].ID, "zone": "before"},
			{"id": uiEntry.ID, "zone": "after"},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("PUT preset order: code=%d body=%s", code, body)
	}

	// Verify RawJSON preserved top-level settings, extensions, unknown prompt fields, and round-trips through st.ParsePreset.
	reloaded, err := env.store.GetPreset(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetPreset: %v", err)
	}
	var rawMap map[string]any
	if err := json.Unmarshal([]byte(reloaded.RawJSON), &rawMap); err != nil {
		t.Fatalf("unmarshal reloaded RawJSON: %v", err)
	}
	if temp, _ := rawMap["temperature"].(float64); temp != 0.42 {
		t.Fatalf("expected temperature 0.42 preserved, got %v", rawMap["temperature"])
	}
	if exts, _ := rawMap["extensions"].(map[string]any); exts["keep"] != "still-yes" {
		t.Fatalf("expected extensions.keep preserved, got %v", rawMap["extensions"])
	}
	if !strings.Contains(string(reloaded.RawJSON), `"custom_meta":"keep-meta"`) || !strings.Contains(string(reloaded.RawJSON), `"system_prompt":true`) {
		t.Fatalf("expected unknown ST prompt fields preserved, got %s", reloaded.RawJSON)
	}
	rt, err := st.ParsePreset([]byte(reloaded.RawJSON))
	if err != nil {
		t.Fatalf("st.ParsePreset round-trip failed: %v (raw=%s)", err, reloaded.RawJSON)
	}
	if len(rt.Entries) != 4 {
		t.Fatalf("expected 4 round-tripped entries, got %d", len(rt.Entries))
	}
	if rt.Entries[0].Identifier != "post-1" || rt.Entries[0].Zone != "before" || !rt.Entries[0].Enabled {
		t.Fatalf("unexpected rt[0]: %+v", rt.Entries[0])
	}
	if rt.Entries[1].Identifier != "sys-1" || rt.Entries[1].Zone != "before" || rt.Entries[1].Name != "Sys UI Edited" || rt.Entries[1].Content != "UI edited body" || !rt.Entries[1].Enabled {
		t.Fatalf("unexpected rt[1]: %+v", rt.Entries[1])
	}
	if rt.Entries[2].Identifier != "chatHistory" || !rt.Entries[2].Marker {
		t.Fatalf("unexpected rt[2]: %+v", rt.Entries[2])
	}
	if rt.Entries[3].Identifier != "ui-new" || rt.Entries[3].Zone != "after" || rt.Entries[3].Content != "Added via UI" {
		t.Fatalf("unexpected rt[3]: %+v", rt.Entries[3])
	}

	// 6. UI DELETE removes entry from Preset.RawJSON prompts[] and prompt_order.
	code, body = doJSON(t, env.client, http.MethodDelete, env.ts.URL+"/api/preset-entries/"+strconv.FormatUint(uiEntry.ID, 10), nil)
	if code != http.StatusOK {
		t.Fatalf("DELETE entry: code=%d body=%s", code, body)
	}
	afterDel, err := env.store.GetPreset(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetPreset after delete: %v", err)
	}
	if strings.Contains(string(afterDel.RawJSON), "ui-new") {
		t.Fatalf("expected deleted entry removed from RawJSON, got %s", afterDel.RawJSON)
	}
	rtDel, err := st.ParsePreset([]byte(afterDel.RawJSON))
	if err != nil || len(rtDel.Entries) != 3 {
		t.Fatalf("expected 3 entries after delete round-trip, got len=%d err=%v", len(rtDel.Entries), err)
	}

	// 7. PATCH raw_json to null clears RawJSON without wiping entries.
	code, body = doJSON(t, env.client, http.MethodPatch, presetURL, map[string]any{"raw_json": nil})
	if code != http.StatusOK {
		t.Fatalf("PATCH raw_json null: code=%d body=%s", code, body)
	}
	afterNull, _ := env.store.GetPreset(ctx, created.ID)
	if afterNull.RawJSON != "" {
		t.Fatalf("expected cleared RawJSON, got %q", afterNull.RawJSON)
	}
	entriesAfterNull, _ := env.store.ListPresetEntries(ctx, created.ID)
	if len(entriesAfterNull) != 3 {
		t.Fatalf("expected 3 entries preserved after clearing raw_json, got %d", len(entriesAfterNull))
	}

	// 8. Concurrent duplicate POST /api/presets allows at most one 201 and returns 409 for the rest.
	const workers = 4
	results := make(chan int, workers)
	for range workers {
		go func() {
			c, _ := doJSON(t, env.client, http.MethodPost, env.ts.URL+"/api/presets", map[string]any{"name": "RacePreset"})
			results <- c
		}()
	}
	createdCount := 0
	conflictCount := 0
	for range workers {
		c := <-results
		switch c {
		case http.StatusCreated:
			createdCount++
		case http.StatusConflict:
			conflictCount++
		}
	}
	if createdCount != 1 {
		t.Fatalf("expected exactly 1 created preset in race, got created=%d conflict=%d", createdCount, conflictCount)
	}
}

func TestCompatV4BootstrapDeepSanitization(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()
	charID, chatID, _ := seedCompatCharacterAndChat(t, env)

	// Persona with embedded secret URL in description and secret query/fragment in avatar path.
	persona := &model.Persona{
		Name:        "Spy",
		Description: "Avatar: <img src=\"//puser:ppass@cdn.example.com/p.png?token=ptok&v=1#access_token=pfrag\"> and https://u:p@api.example.com/x?api_key=pkey.",
		AvatarPath:  "avatars/spy.png?api_key=avatarleak#access_token=avatarfrag",
	}
	if err := env.store.CreatePersona(ctx, persona); err != nil {
		t.Fatalf("CreatePersona: %v", err)
	}

	// Character script with embedded URLs in name, content, and buttons.
	if err := env.store.ReplaceCardScripts(ctx, charID, []model.CardScript{
		{
			Name:    "Script //cuser:cpass@host.example.com/n?key=cname",
			Content: "const u='wss://wuser:wpass@ws.example.com/s?token=wtok&room=1#sig=wsig'; const p='//proto:secret@relay.example.com/r?next=https://ok.example&api_key=pleak';",
			Enabled: true,
			Buttons: json.RawMessage(`[{"name":"Open","url":"https://buser:bpass@btn.example.com/?token=btok#access_token=bfrag","api_key":"btnsecret"}]`),
		},
	}); err != nil {
		t.Fatalf("ReplaceCardScripts: %v", err)
	}

	// Preset with embedded URLs, fragments, sensitive keys, benign keys, and preset script with secrets.
	preset := &model.Preset{
		Name: "DeepSanitizePreset",
		Kind: "writing",
		RawJSON: model.LongText(`{
			"key": "exact-key-secret",
			"token": "exact-token-secret",
			"service_key": "svc-key-secret",
			"bot_token": "bot-tok-secret",
			"myApiKey": "camel-apikey-secret",
			"db_secret": "db-secret-val",
			"custom_password": "pw-secret-val",
			"proxyAuthorization": "auth-secret-val",
			"serviceBearer": "bearer-secret-val",
			"userCredential": "cred-secret-val",
			"hotkey": "Ctrl+Enter",
			"max_tokens": 2048,
			"token_budget": 4096,
			"prompt_tokens": 120,
			"completion_tokens": 80,
			"keysecondary": ["foo"],
			"keys": ["bar"],
			"primary_key": "main-entry",
			"prompt_note": "See https://usr:pwd@note.example.com/a?api_key=nleak&ok=1#access_token=nfrag and [link](https://example.org/cb#/oauth?token=mleak&state=ok) and //rel:pw@cdn.example.org/js?secret=rleak.",
			"extensions": {
				"tavern_helper": {
					"scripts": [
						{
							"id": "ps-sec",
							"name": "PresetSec",
							"content": "fetch('https://suser:spass@scr.example.com/v1?api_key=scleak&ok=1#id_token=scfrag')",
							"enabled": true,
							"api_key": "script-obj-secret"
						}
					]
				}
			}
		}`),
	}
	if err := env.store.CreatePreset(ctx, preset, nil, nil); err != nil {
		t.Fatalf("CreatePreset: %v", err)
	}
	prov := &model.Provider{Name: "p3", Source: model.SourceCustomOpenAIChat, BaseURL: "https://example.com"}
	if err := env.store.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	prof := &model.ModelProfile{Name: "DeepWrite", ProviderID: prov.ID, ModelID: "m1", PresetID: &preset.ID}
	if err := env.store.CreateProfile(ctx, prof); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := env.store.UpdateChat(ctx, chatID, store.ChatPatch{ProfileID: &prof.ID}); err != nil {
		t.Fatalf("UpdateChat: %v", err)
	}

	code, body := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/chats/"+strconv.FormatUint(chatID, 10)+"/compat-bootstrap", nil)
	if code != http.StatusOK {
		t.Fatalf("GET compat-bootstrap: code=%d body=%s", code, body)
	}
	bodyStr := string(body)

	mustRedact := []string{
		"puser:ppass@", "token=ptok", "pfrag", "u:p@", "pkey", "avatarleak", "avatarfrag",
		"cuser:cpass@", "cname", "wuser:wpass@", "wtok", "wsig", "proto:secret@", "pleak",
		"buser:bpass@", "btok", "bfrag", "btnsecret",
		"exact-key-secret", "exact-token-secret", "svc-key-secret", "bot-tok-secret",
		"camel-apikey-secret", "db-secret-val", "pw-secret-val", "auth-secret-val",
		"bearer-secret-val", "cred-secret-val",
		"usr:pwd@", "nleak", "nfrag", "mleak", "rel:pw@", "rleak",
		"suser:spass@", "scleak", "scfrag", "script-obj-secret",
	}
	for _, secret := range mustRedact {
		if strings.Contains(bodyStr, secret) {
			t.Fatalf("compat-bootstrap leaked %q in body: %s", secret, bodyStr)
		}
	}

	mustKeep := []string{
		`"hotkey":"Ctrl+Enter"`,
		`"max_tokens":2048`,
		`"token_budget":4096`,
		`"prompt_tokens":120`,
		`"completion_tokens":80`,
		`"keysecondary":["foo"]`,
		`"keys":["bar"]`,
		`"primary_key":"main-entry"`,
		`#/oauth?state=ok`,
		`room=1`,
		`next=https%3A%2F%2Fok.example`,
		`ok=1`,
	}
	for _, want := range mustKeep {
		if !strings.Contains(bodyStr, want) {
			t.Fatalf("compat-bootstrap unexpectedly stripped benign content %s; body: %s", want, bodyStr)
		}
	}

	var boot struct {
		Personas []struct {
			Description string `json:"description"`
			AvatarURL   string `json:"avatar_url"`
		} `json:"personas"`
		ScriptTrees struct {
			Character []struct {
				Content string `json:"content"`
			} `json:"character"`
			Preset []struct {
				Content string `json:"content"`
			} `json:"preset"`
		} `json:"script_trees"`
	}
	if err := json.Unmarshal(body, &boot); err != nil {
		t.Fatalf("unmarshal bootstrap: %v", err)
	}
	if len(boot.ScriptTrees.Preset) != 1 || boot.ScriptTrees.Preset[0].Content != "fetch('https://scr.example.com/v1?ok=1')" {
		t.Fatalf("unexpected sanitized preset script content: %+v", boot.ScriptTrees.Preset)
	}
	if len(boot.Personas) != 1 || boot.Personas[0].AvatarURL != "/api/assets/avatars/spy.png" {
		t.Fatalf("unexpected sanitized persona avatar: %+v", boot.Personas)
	}
}

func TestCompatV4PatchMessageProtectsExtraMVU(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()
	_, _, msgIDs := seedCompatCharacterAndChat(t, env)

	// Message with server-owned pending extra.mvu.
	pendingID := msgIDs[1]
	origExtra := model.LongText(`{"mvu":{"status":"pending","content_hash":"srv-hash-1"},"keep":"old"}`)
	if _, err := env.store.UpdateMessageMeta(ctx, pendingID, nil, nil, &origExtra); err != nil {
		t.Fatalf("seed pending extra: %v", err)
	}
	patchPendingURL := env.ts.URL + "/api/messages/" + strconv.FormatUint(pendingID, 10)

	// 1. Caller attempts to erase extra.mvu with empty extra {}.
	code, body := doJSON(t, env.client, http.MethodPatch, patchPendingURL, map[string]any{
		"extra": map[string]any{},
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH empty extra: code=%d body=%s", code, body)
	}
	after, _ := env.store.GetMessage(ctx, pendingID)
	if !strings.Contains(string(after.Extra), `"status":"pending"`) || !strings.Contains(string(after.Extra), `"content_hash":"srv-hash-1"`) {
		t.Fatalf("expected server extra.mvu preserved after empty extra patch, got %s", after.Extra)
	}

	// 2. Caller attempts to overwrite extra.mvu status and content_hash.
	code, body = doJSON(t, env.client, http.MethodPatch, patchPendingURL, map[string]any{
		"extra": map[string]any{
			"mvu":  map[string]any{"status": "applied", "content_hash": "forged"},
			"note": "hello",
		},
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH overwrite mvu: code=%d body=%s", code, body)
	}
	after, _ = env.store.GetMessage(ctx, pendingID)
	var extraMap map[string]any
	if err := json.Unmarshal([]byte(after.Extra), &extraMap); err != nil {
		t.Fatalf("unmarshal extra: %v", err)
	}
	if extraMap["note"] != "hello" {
		t.Fatalf("expected caller field note=hello preserved, got %+v", extraMap)
	}
	mvuObj, _ := extraMap["mvu"].(map[string]any)
	if mvuObj["status"] != "pending" || mvuObj["content_hash"] != "srv-hash-1" {
		t.Fatalf("expected server extra.mvu untouched, got %+v", mvuObj)
	}

	// 3. Caller attempts to forge extra.mvu on a message that has none.
	cleanID := msgIDs[0]
	patchCleanURL := env.ts.URL + "/api/messages/" + strconv.FormatUint(cleanID, 10)
	code, body = doJSON(t, env.client, http.MethodPatch, patchCleanURL, map[string]any{
		"extra": map[string]any{
			"mvu": map[string]any{"status": "pending", "content_hash": "forged-hash"},
			"tag": "ok",
		},
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH forge mvu: code=%d body=%s", code, body)
	}
	afterClean, _ := env.store.GetMessage(ctx, cleanID)
	if strings.Contains(string(afterClean.Extra), `"mvu"`) {
		t.Fatalf("expected forged extra.mvu stripped, got %s", afterClean.Extra)
	}
	if !strings.Contains(string(afterClean.Extra), `"tag":"ok"`) {
		t.Fatalf("expected benign extra field kept, got %s", afterClean.Extra)
	}
}

func TestCompatV4MVUCommitEnhanced(t *testing.T) {
	env := setupTestServer(t, "")
	if sqlDB, err := env.db.DB(); err == nil {
		sqlDB.SetMaxOpenConns(1)
	}
	ctx := context.Background()
	charID, chatID, msgIDs := seedCompatCharacterAndChat(t, env)
	msgID := msgIDs[1]

	// Remove any chat StateSchema seeded by CreateChat so we truly exercise the Character StateTemplate fallback.
	if err := env.db.Where("chat_id = ?", chatID).Delete(&model.StateSchema{}).Error; err != nil {
		t.Fatalf("delete chat StateSchema: %v", err)
	}

	// Seed a Character StateTemplate (NO chat StateSchema row yet) to test fallback + strict validation.
	if err := env.store.SaveStateTemplate(ctx, &model.StateTemplate{
		CharacterID: charID,
		Initial:     model.LongText(`{"pair":[[1,2],"pair desc"],"name":"Hero"}`),
		Schema: state.Schema{
			Root: &state.Node{
				Type:       "object",
				Extensible: false,
				Required:   []string{"name", "pair"},
				Properties: map[string]*state.Node{
					"name": {Type: "string"},
					"pair": {
						Type:      "array",
						Described: true,
						Items:     &state.Node{Type: "number"},
					},
					"num": {
						Type:      "number",
						Described: true,
					},
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveStateTemplate: %v", err)
	}

	// Mark message pending with existing compat_vars to verify merge + stat_data stripping.
	origCV := json.RawMessage(`{"existing_key":"keep"}`)
	if err := env.store.PutMessageCompatVars(ctx, msgID, origCV); err != nil {
		t.Fatalf("PutMessageCompatVars: %v", err)
	}
	extra := model.LongText(`{"mvu":{"status":"pending","content_hash":"enh-hash"}}`)
	if _, err := env.store.UpdateMessageMeta(ctx, msgID, nil, nil, &extra); err != nil {
		t.Fatalf("UpdateMessageMeta: %v", err)
	}
	commitURL := env.ts.URL + "/api/messages/" + strconv.FormatUint(msgID, 10) + "/mvu-commit"

	// 1. Nested 2-element described array [[1,2],"desc"] must NOT stack-overflow when inner expects number -> clean 400.
	code, body := doJSON(t, env.client, http.MethodPost, commitURL, map[string]any{
		"expected_hash": "enh-hash",
		"data": map[string]any{
			"name": "Hero",
			"pair": []any{[]any{1, 2}, "desc"},
			"num":  []any{[]any{1, 2}, "desc"},
		},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 (no stack overflow) for described nested array on number node, got %d body=%s", code, body)
	}

	// 2. Non-object compat_vars -> 400 and status stays pending.
	code, body = doJSON(t, env.client, http.MethodPost, commitURL, map[string]any{
		"expected_hash": "enh-hash",
		"data":          map[string]any{"name": "Hero", "pair": []any{[]any{1, 2}, "desc"}},
		"compat_vars":   []int{1, 2},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-object compat_vars, got %d body=%s", code, body)
	}

	// 3. Extensible: false rejects unknown key with 400 and does NOT persist StateSchema.
	code, body = doJSON(t, env.client, http.MethodPost, commitURL, map[string]any{
		"expected_hash": "enh-hash",
		"data":          map[string]any{"name": "Hero", "pair": []any{[]any{1, 2}, "desc"}, "rogue": 123},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown key on non-extensible object, got %d body=%s", code, body)
	}
	if _, err := env.store.GetStateSchema(ctx, chatID); err == nil {
		t.Fatalf("expected StateSchema NOT created after rejected validation")
	}

	// 4. Required field missing -> 400.
	code, body = doJSON(t, env.client, http.MethodPost, commitURL, map[string]any{
		"expected_hash": "enh-hash",
		"data":          map[string]any{"pair": []any{[]any{1, 2}, "desc"}},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing required field, got %d body=%s", code, body)
	}

	// 5. Concurrent commits: 6 goroutines race on the same pending message.
	// Exactly 1 gets 200 OK, 5 get 409 Conflict, and only 1 StateSnapshot is created.
	var snapBefore int64
	env.db.Model(&model.StateSnapshot{}).Where("chat_id = ?", chatID).Count(&snapBefore)

	const workers = 6
	start := make(chan struct{})
	codes := make([]int, workers)
	bodies := make([][]byte, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			<-start
			c, b := doJSON(t, env.client, http.MethodPost, commitURL, map[string]any{
				"expected_hash": "enh-hash",
				"data": map[string]any{
					"name": "Hero",
					"pair": []any{[]any{1, 2}, "desc"},
				},
				"compat_vars": map[string]any{
					"stat_data": map[string]any{"should": "strip"},
					"delta":     "updated",
				},
			})
			codes[idx] = c
			bodies[idx] = b
		}(i)
	}
	close(start)
	wg.Wait()

	var okCount, conflictCount int
	for i := 0; i < workers; i++ {
		switch codes[i] {
		case http.StatusOK:
			okCount++
		case http.StatusConflict:
			conflictCount++
		default:
			t.Errorf("worker %d unexpected status %d body=%s", i, codes[i], bodies[i])
		}
	}
	if okCount != 1 || conflictCount != workers-1 {
		t.Fatalf("expected 1x 200 and %dx 409, got ok=%d conflict=%d codes=%v", workers-1, okCount, conflictCount, codes)
	}

	var snapAfter int64
	env.db.Model(&model.StateSnapshot{}).Where("chat_id = ?", chatID).Count(&snapAfter)
	if snapAfter-snapBefore != 1 {
		t.Fatalf("expected exactly 1 new StateSnapshot, got %d (before=%d after=%d)", snapAfter-snapBefore, snapBefore, snapAfter)
	}

	// Verify StateSchema was persisted from Character.StateTemplate fallback.
	persistedSS, err := env.store.GetStateSchema(ctx, chatID)
	if err != nil || persistedSS.Schema.Root == nil || persistedSS.Schema.Root.Extensible {
		t.Fatalf("expected persisted StateSchema from template with Extensible=false, got err=%v ss=%+v", err, persistedSS)
	}

	// Verify compat_vars merged atomically with stat_data stripped.
	rawCV, err := env.store.GetMessageCompatVars(ctx, msgID)
	if err != nil {
		t.Fatalf("GetMessageCompatVars: %v", err)
	}
	var cvMap map[string]any
	if err := json.Unmarshal(rawCV, &cvMap); err != nil {
		t.Fatalf("unmarshal compat_vars %s: %v", rawCV, err)
	}
	if _, hasStat := cvMap["stat_data"]; hasStat {
		t.Fatalf("expected stat_data stripped from compat_vars, got %s", rawCV)
	}
	if cvMap["existing_key"] != "keep" || cvMap["delta"] != "updated" {
		t.Fatalf("expected merged compat_vars {existing_key:keep, delta:updated}, got %s", rawCV)
	}
}

func TestPatchHiddenInvalidatesMemory(t *testing.T) {
	ctx := context.Background()
	env := setupTestServer(t, "")

	ch := &model.Character{Name: "Alice", FirstMes: "Hello"}
	if err := env.store.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	_ = env.store.PutSetting(ctx, store.SettingUserProfileEnabled, "1")
	_ = env.store.ApplyUserProfileScope(ctx, map[uint64]bool{ch.ID: true}, nil)

	chatObj, err := env.chat.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	rootID := *chatObj.CurrentLeafID
	u1 := &model.Message{ChatID: chatObj.ID, ParentID: &rootID, Role: "user", Content: "question", Status: "committed"}
	_ = env.store.AppendMessage(ctx, u1)
	a1 := &model.Message{ChatID: chatObj.ID, ParentID: &u1.ID, Role: "assistant", Content: "answer", Status: "committed"}
	_ = env.store.AppendMessage(ctx, a1)
	_ = env.store.SetCurrentLeaf(ctx, chatObj.ID, &a1.ID)

	mv := &model.MemoryVersion{
		ChatID:          chatObj.ID,
		AnchorMessageID: a1.ID,
		Pending:         false,
		Abstract:        "compacted before hide",
	}
	if err := env.store.SaveMemoryVersion(ctx, mv); err != nil {
		t.Fatalf("SaveMemoryVersion: %v", err)
	}
	if err := env.store.UpdateMessageMemoryVersion(ctx, a1.ID, &mv.ID); err != nil {
		t.Fatalf("UpdateMessageMemoryVersion: %v", err)
	}

	_, memBefore := doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d/memory", env.ts.URL, chatObj.ID), nil)
	if !strings.Contains(string(memBefore), "compacted before hide") {
		t.Fatalf("expected active memory before hide, got %s", memBefore)
	}

	code, raw := doJSON(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/messages/%d", env.ts.URL, u1.ID), map[string]any{
		"is_hidden": true,
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH is_hidden status=%d body=%s", code, raw)
	}

	_, memAfter := doJSON(t, env.client, http.MethodGet, fmt.Sprintf("%s/api/chats/%d/memory", env.ts.URL, chatObj.ID), nil)
	if strings.Contains(string(memAfter), "compacted before hide") {
		t.Fatalf("expected memory invalidated after hiding u1, got %s", memAfter)
	}

	cnt, err := env.store.CountUnprocessedSignals(ctx)
	if err != nil || cnt != 0 {
		t.Fatalf("expected 0 user_signals from toggling is_hidden, got cnt=%d err=%v", cnt, err)
	}
}

func TestERAApplyEndpoint(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()

	rawCard, err := os.ReadFile(filepath.Join("..", "importer", "testdata", "era_sample.json"))
	if err != nil {
		t.Fatalf("read era_sample.json: %v", err)
	}
	imp := importer.New(env.store, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	res, err := imp.ImportFile(ctx, "era_sample.json", rawCard)
	if err != nil {
		t.Fatalf("ImportFile: %v", err)
	}
	chatObj, err := env.chat.CreateChat(ctx, res.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	firstMsgID := *chatObj.CurrentLeafID

	u1 := &model.Message{ChatID: chatObj.ID, ParentID: &firstMsgID, Role: "user", Content: "hi", Status: "committed"}
	if err := env.store.AppendMessage(ctx, u1); err != nil {
		t.Fatalf("AppendMessage u1: %v", err)
	}
	a2 := &model.Message{ChatID: chatObj.ID, ParentID: &u1.ID, Role: "assistant", Content: "hello", Status: "committed"}
	if err := env.store.AppendMessage(ctx, a2); err != nil {
		t.Fatalf("AppendMessage a2: %v", err)
	}
	if err := env.store.SetCurrentLeaf(ctx, chatObj.ID, &a2.ID); err != nil {
		t.Fatalf("SetCurrentLeaf: %v", err)
	}

	// Older AI message rejected with 409.
	code, raw := doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/messages/%d/era-apply", env.ts.URL, firstMsgID), map[string]any{
		"text": `<VariableInsert>{"guild":{"Alex":{}}}</VariableInsert>`,
	})
	if code != http.StatusConflict {
		t.Fatalf("expected 409 for older AI message, got %d body=%s", code, raw)
	}

	// Latest AI message succeeds and applies guild.$template.
	code, raw = doJSON(t, env.client, http.MethodPost, fmt.Sprintf("%s/api/messages/%d/era-apply", env.ts.URL, a2.ID), map[string]any{
		"text": `<VariableInsert>{"guild":{"Alex":{}}}</VariableInsert>`,
	})
	if code != http.StatusOK {
		t.Fatalf("expected 200 for latest AI message, got %d body=%s", code, raw)
	}
	var resp struct {
		Data struct {
			Guild map[string]struct {
				Rank string `json:"rank"`
			} `json:"guild"`
		} `json:"data"`
		Issues []any `json:"issues"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal response: %v (raw=%s)", err, raw)
	}
	if resp.Data.Guild["Alex"].Rank != "Rookie" {
		t.Fatalf("expected guild.Alex.rank=Rookie, got %s", raw)
	}
}
