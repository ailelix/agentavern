package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

func openTestStore(t *testing.T) (*Store, *gorm.DB) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "store.db")
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if sqlDB, err := db.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	if err := model.Migrate(db); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return New(db), db
}

func TestBranchAndChildren(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	ch := &model.Character{Name: "TestChar"}
	if err := s.CreateCharacterGraph(ctx, &CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chat := &model.Chat{CharacterID: ch.ID, Title: "Chat 1"}
	if err := s.CreateChat(ctx, chat); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	u1 := &model.Message{ChatID: chat.ID, Role: "user", Content: "u1", Status: "committed"}
	if err := s.AppendMessage(ctx, u1); err != nil {
		t.Fatalf("Append u1: %v", err)
	}
	a1 := &model.Message{ChatID: chat.ID, ParentID: &u1.ID, Role: "assistant", Content: "a1", Status: "committed"}
	if err := s.AppendMessage(ctx, a1); err != nil {
		t.Fatalf("Append a1: %v", err)
	}
	u2 := &model.Message{ChatID: chat.ID, ParentID: &a1.ID, Role: "user", Content: "u2", Status: "committed"}
	if err := s.AppendMessage(ctx, u2); err != nil {
		t.Fatalf("Append u2: %v", err)
	}
	a2 := &model.Message{ChatID: chat.ID, ParentID: &u2.ID, Role: "assistant", Content: "a2-swipe1", Status: "committed"}
	if err := s.AppendMessage(ctx, a2); err != nil {
		t.Fatalf("Append a2: %v", err)
	}

	// Add a swipe under u2.
	a2Swipe := &model.Message{ChatID: chat.ID, ParentID: &u2.ID, Role: "assistant", Content: "a2-swipe2", Status: "committed"}
	if err := s.AppendMessage(ctx, a2Swipe); err != nil {
		t.Fatalf("Append a2Swipe: %v", err)
	}

	children, err := s.Children(ctx, &u2.ID, chat.ID)
	if err != nil {
		t.Fatalf("Children: %v", err)
	}
	if len(children) != 2 {
		t.Fatalf("expected 2 children (swipes), got %d", len(children))
	}
	if children[0].ID != a2.ID || children[1].ID != a2Swipe.ID {
		t.Fatalf("unexpected children order: %+v", children)
	}

	branch2, err := s.Branch(ctx, a2Swipe.ID)
	if err != nil {
		t.Fatalf("Branch(a2Swipe): %v", err)
	}
	if len(branch2) != 4 || branch2[0].ID != u1.ID || branch2[3].ID != a2Swipe.ID {
		t.Fatalf("unexpected branch2: %+v", branch2)
	}

	// Switch leaf back to a2 and verify Branch.
	if err := s.SetCurrentLeaf(ctx, chat.ID, &a2.ID); err != nil {
		t.Fatalf("SetCurrentLeaf: %v", err)
	}
	branch1, err := s.Branch(ctx, a2.ID)
	if err != nil {
		t.Fatalf("Branch(a2): %v", err)
	}
	if len(branch1) != 4 || branch1[3].Content != "a2-swipe1" {
		t.Fatalf("unexpected branch1: %+v", branch1)
	}
}

func TestProviderKeyURLBinding(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	const secret = "sk-super-secret-value-123"
	prov := &model.Provider{
		Name:    "Primary",
		Source:  model.SourceCustomOpenAIChat,
		BaseURL: "https://api.example.com/v1",
		Secrets: model.ProviderSecrets{APIKey: secret},
	}
	if err := s.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}

	// Changing only BaseURL without APIKey must fail.
	newURL := "https://evil.example.com/v1"
	err := s.UpdateProvider(ctx, prov.ID, ProviderPatch{BaseURL: &newURL})
	if !errors.Is(err, ErrKeyRequiredForURLChange) {
		t.Fatalf("expected ErrKeyRequiredForURLChange on BaseURL change, got %v", err)
	}

	// Changing BaseURL with a new APIKey must succeed.
	newKey := "sk-new-secret-456"
	if err := s.UpdateProvider(ctx, prov.ID, ProviderPatch{
		BaseURL: &newURL,
		Secrets: &model.ProviderSecrets{APIKey: newKey},
	}); err != nil {
		t.Fatalf("UpdateProvider BaseURL with key: %v", err)
	}

	// Changing Source without new required secret must fail.
	nextSource := model.SourceMistral
	err = s.UpdateProvider(ctx, prov.ID, ProviderPatch{Source: &nextSource})
	if !errors.Is(err, ErrKeyRequiredForURLChange) {
		t.Fatalf("expected ErrKeyRequiredForURLChange on Source change, got %v", err)
	}

	// Changing Source to Bedrock IAM with SecretAccessKey succeeds and wipes old APIKey.
	bedrockSource := model.SourceBedrock
	bedrockCfg := model.ProviderConfig{Region: "us-east-1", AuthMode: "iam", AccessKeyID: "AKIA123"}
	const iamSecret = "aws-secret-key-xyz"
	const iamSession = "aws-session-tok-abc"
	if err := s.UpdateProvider(ctx, prov.ID, ProviderPatch{
		Source:  &bedrockSource,
		Config:  &bedrockCfg,
		Secrets: &model.ProviderSecrets{APIKey: "should-be-wiped", SecretAccessKey: iamSecret, SessionToken: iamSession},
	}); err != nil {
		t.Fatalf("UpdateProvider to Bedrock IAM: %v", err)
	}
	gotBedrock, err := s.ProviderWithKey(ctx, prov.ID)
	if err != nil {
		t.Fatalf("ProviderWithKey: %v", err)
	}
	if gotBedrock.Secrets.APIKey != "" || gotBedrock.Secrets.SecretAccessKey != iamSecret || gotBedrock.Secrets.SessionToken != iamSession {
		t.Fatalf("unexpected secrets after source switch to Bedrock IAM: %+v", gotBedrock.Secrets)
	}

	// Bedrock switching AuthMode (iam -> bearer) without BearerToken must fail.
	bearerCfg := model.ProviderConfig{Region: "us-east-1", AuthMode: "bearer"}
	err = s.UpdateProvider(ctx, prov.ID, ProviderPatch{Config: &bearerCfg})
	if !errors.Is(err, ErrKeyRequiredForURLChange) {
		t.Fatalf("expected ErrKeyRequiredForURLChange on Bedrock auth_mode switch, got %v", err)
	}

	// Bedrock switching AuthMode (iam -> bearer) with BearerToken succeeds and wipes SecretAccessKey/SessionToken.
	const bearerTok = "bedrock-bearer-token-999"
	if err := s.UpdateProvider(ctx, prov.ID, ProviderPatch{
		Config:  &bearerCfg,
		Secrets: &model.ProviderSecrets{BearerToken: bearerTok},
	}); err != nil {
		t.Fatalf("UpdateProvider Bedrock bearer: %v", err)
	}
	gotBearer, err := s.ProviderWithKey(ctx, prov.ID)
	if err != nil {
		t.Fatalf("ProviderWithKey: %v", err)
	}
	if gotBearer.Secrets.SecretAccessKey != "" || gotBearer.Secrets.SessionToken != "" || gotBearer.Secrets.BearerToken != bearerTok {
		t.Fatalf("expected IAM secrets wiped on bearer switch, got %+v", gotBearer.Secrets)
	}

	// MiniMax changing Station (intl -> cn) without APIKey must fail; with APIKey succeeds.
	mm := &model.Provider{
		Name:    "MiniMax",
		Source:  model.SourceMiniMax,
		Config:  model.ProviderConfig{Station: "intl"},
		Secrets: model.ProviderSecrets{APIKey: "mm-intl-key"},
	}
	if err := s.CreateProvider(ctx, mm); err != nil {
		t.Fatalf("CreateProvider MiniMax: %v", err)
	}
	cnCfg := model.ProviderConfig{Station: "cn"}
	err = s.UpdateProvider(ctx, mm.ID, ProviderPatch{Config: &cnCfg})
	if !errors.Is(err, ErrKeyRequiredForURLChange) {
		t.Fatalf("expected ErrKeyRequiredForURLChange on MiniMax station change, got %v", err)
	}
	const mmCNKey = "mm-cn-key"
	if err := s.UpdateProvider(ctx, mm.ID, ProviderPatch{
		Config:  &cnCfg,
		Secrets: &model.ProviderSecrets{APIKey: mmCNKey},
	}); err != nil {
		t.Fatalf("UpdateProvider MiniMax cn with key: %v", err)
	}

	// Vertex switching AuthMode (service_account -> adc) succeeds without secret and wipes ServiceAccountJSON.
	const saPrivateKey = "-----BEGIN PRIVATE KEY-----\nSECRET_KEY_MATERIAL\n-----END PRIVATE KEY-----"
	const saKeyID = "key-id-42"
	saJSON := `{"type":"service_account","private_key_id":"` + saKeyID + `","private_key":"-----BEGIN PRIVATE KEY-----\nSECRET_KEY_MATERIAL\n-----END PRIVATE KEY-----"}`
	vtx := &model.Provider{
		Name:    "Vertex",
		Source:  model.SourceVertex,
		Config:  model.ProviderConfig{Project: "proj", Location: "us-central1", AuthMode: "service_account"},
		Secrets: model.ProviderSecrets{ServiceAccountJSON: saJSON},
	}
	if err := s.CreateProvider(ctx, vtx); err != nil {
		t.Fatalf("CreateProvider Vertex: %v", err)
	}

	// ListProviderSecrets returns all secrets including ServiceAccount private_key and private_key_id.
	secretsList, err := s.ListProviderSecrets(ctx)
	if err != nil {
		t.Fatalf("ListProviderSecrets: %v", err)
	}
	for _, wantSec := range []string{bearerTok, mmCNKey, saJSON, saPrivateKey, saKeyID} {
		if !slices.Contains(secretsList, wantSec) {
			t.Fatalf("ListProviderSecrets missing %q; got %v", wantSec, secretsList)
		}
	}

	adcCfg := model.ProviderConfig{Project: "proj", Location: "us-central1", AuthMode: "adc"}
	if err := s.UpdateProvider(ctx, vtx.ID, ProviderPatch{Config: &adcCfg}); err != nil {
		t.Fatalf("UpdateProvider Vertex service_account -> adc: %v", err)
	}
	gotADC, err := s.ProviderWithKey(ctx, vtx.ID)
	if err != nil {
		t.Fatalf("ProviderWithKey Vertex ADC: %v", err)
	}
	if !gotADC.Secrets.IsZero() {
		t.Fatalf("expected Vertex ADC secrets wiped, got %+v", gotADC.Secrets)
	}

	// Switching Vertex back adc -> service_account without JSON must fail.
	saCfg := model.ProviderConfig{Project: "proj", Location: "us-central1", AuthMode: "service_account"}
	err = s.UpdateProvider(ctx, vtx.ID, ProviderPatch{Config: &saCfg})
	if !errors.Is(err, ErrKeyRequiredForURLChange) {
		t.Fatalf("expected ErrKeyRequiredForURLChange on Vertex adc -> service_account without JSON, got %v", err)
	}

	// Verify ListProviders views: no secret leaked, SecretFields accurate (and [] when empty).
	views, err := s.ListProviders(ctx)
	if err != nil {
		t.Fatalf("ListProviders: %v", err)
	}
	if len(views) != 3 {
		t.Fatalf("expected 3 providers, got %d", len(views))
	}
	if !views[0].HasSecrets || !slices.Equal(views[0].SecretFields, []string{"bearer_token"}) {
		t.Fatalf("unexpected bedrock view: %+v", views[0])
	}
	if !views[1].HasSecrets || !slices.Equal(views[1].SecretFields, []string{"api_key"}) {
		t.Fatalf("unexpected minimax view: %+v", views[1])
	}
	if views[2].HasSecrets || views[2].SecretFields == nil || len(views[2].SecretFields) != 0 {
		t.Fatalf("unexpected vertex ADC view (SecretFields must be non-nil empty slice): %+v", views[2])
	}

	raw, err := json.Marshal(views)
	if err != nil {
		t.Fatalf("json.Marshal(views): %v", err)
	}
	rawStr := string(raw)
	for _, leak := range []string{secret, newKey, iamSecret, iamSession, bearerTok, "mm-intl-key", mmCNKey, saJSON, saPrivateKey, saKeyID} {
		if strings.Contains(rawStr, leak) {
			t.Fatalf("serialized providers leaked secret %q: %s", leak, rawStr)
		}
	}
	if !strings.Contains(rawStr, `"secret_fields":[]`) {
		t.Fatalf("expected empty secret_fields to marshal as [], got %s", rawStr)
	}
}

func TestProviderViewBaseURLSanitization(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"clean", "https://api.example.com/v1", "https://api.example.com/v1"},
		{"userinfo_and_query", "https://user:pass@api.example.com/v1?api_key=leak&token=leak2&region=us", "https://api.example.com/v1?region=us"},
		{"fragment_kv", "https://api.example.com/v1#access_token=secret&mode=fast", "https://api.example.com/v1#mode=fast"},
		{"fragment_route_query", "https://api.example.com/app#/cb?token=secret&ok=1", "https://api.example.com/app#/cb?ok=1"},
		{"fragment_only_secret", "https://api.example.com/v1#access_token=secret", "https://api.example.com/v1"},
		{"protocol_relative", "//user:pass@relay.example.com/v1?key=secret&ok=1#id_token=tok", "//relay.example.com/v1?ok=1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &model.Provider{
				Name:    tc.name,
				Source:  model.SourceCustomOpenAIChat,
				BaseURL: tc.raw,
			}
			if err := s.CreateProvider(ctx, p); err != nil {
				t.Fatalf("CreateProvider: %v", err)
			}
			view, err := s.GetProvider(ctx, p.ID)
			if err != nil {
				t.Fatalf("GetProvider: %v", err)
			}
			if view.BaseURL != tc.want {
				t.Fatalf("ProviderView.BaseURL = %q, want %q", view.BaseURL, tc.want)
			}
			rawProv, err := s.ProviderWithKey(ctx, p.ID)
			if err != nil {
				t.Fatalf("ProviderWithKey: %v", err)
			}
			if rawProv.BaseURL != tc.raw {
				t.Fatalf("expected ProviderWithKey to preserve raw BaseURL %q, got %q", tc.raw, rawProv.BaseURL)
			}
		})
	}
}

func TestDeleteCharacterCascade(t *testing.T) {
	ctx := context.Background()
	s, db := openTestStore(t)

	g := &CharacterGraph{
		Character: &model.Character{Name: "CascadeChar"},
		Lorebook:  &model.Lorebook{Name: "EmbeddedLB"},
		LoreEntries: []model.LoreEntry{
			{Title: "E1", Content: "c1", Zone: "prefix", Enabled: true},
		},
		RegexScripts: []model.RegexScript{
			{Name: "R1", FindRegex: "a", ReplaceString: "b"},
		},
		CardScripts: []model.CardScript{
			{Name: "S1", Content: "console.log(1)", Enabled: true, Buttons: json.RawMessage(`[]`), Raw: json.RawMessage(`{}`)},
		},
		StateTemplate: &model.StateTemplate{
			Schema:  state.Schema{Root: &state.Node{Type: "object"}},
			Initial: `{"hp":10}`,
		},
	}
	if err := s.CreateCharacterGraph(ctx, g); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	chat := &model.Chat{CharacterID: g.Character.ID, Title: "Test Chat"}
	if err := s.CreateChat(ctx, chat); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	msg := &model.Message{ChatID: chat.ID, Role: "assistant", Content: "hello", Status: "committed"}
	if err := s.AppendMessage(ctx, msg); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	if err := s.SaveStateSchema(ctx, &model.StateSchema{ChatID: chat.ID, Schema: g.StateTemplate.Schema}); err != nil {
		t.Fatalf("SaveStateSchema: %v", err)
	}
	if err := s.SaveSnapshot(ctx, &model.StateSnapshot{ChatID: chat.ID, MessageID: msg.ID, Data: `{"hp":10}`}); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	if err := s.SaveMemoryVersion(ctx, &model.MemoryVersion{ChatID: chat.ID, AnchorMessageID: msg.ID, Abstract: "abs"}); err != nil {
		t.Fatalf("SaveMemoryVersion: %v", err)
	}
	if err := s.CreateAgentRun(ctx, &model.AgentRun{ChatID: chat.ID, MessageID: &msg.ID, Kind: "turn", Status: "done"}); err != nil {
		t.Fatalf("CreateAgentRun: %v", err)
	}
	if err := s.PutVariables(ctx, "character", g.Character.ID, json.RawMessage(`{"k":"v"}`)); err != nil {
		t.Fatalf("PutVariables character: %v", err)
	}
	if err := s.PutVariables(ctx, "chat", chat.ID, json.RawMessage(`{"c":"1"}`)); err != nil {
		t.Fatalf("PutVariables chat: %v", err)
	}

	if err := s.DeleteCharacter(ctx, g.Character.ID); err != nil {
		t.Fatalf("DeleteCharacter: %v", err)
	}

	tables := []any{
		&model.Character{},
		&model.Lorebook{},
		&model.LoreEntry{},
		&model.RegexScript{},
		&model.CardScript{},
		&model.StateTemplate{},
		&model.Chat{},
		&model.Message{},
		&model.StateSchema{},
		&model.StateSnapshot{},
		&model.MemoryVersion{},
		&model.AgentRun{},
		&model.ScopedVariable{},
		&model.VariableBag{},
	}
	for _, tbl := range tables {
		var count int64
		if err := db.Model(tbl).Count(&count).Error; err != nil {
			t.Fatalf("count %T: %v", tbl, err)
		}
		if count != 0 {
			t.Fatalf("expected 0 rows in %T after cascade delete, got %d", tbl, count)
		}
	}
}

func TestCopyAndReplaceChatLorebookSourceMarker(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	orig := &model.Lorebook{Name: "CharBook", RawJSON: `{"ok":true}`}
	if err := s.CreateLorebook(ctx, orig, []model.LoreEntry{{Title: "e1", Content: "c1"}}); err != nil {
		t.Fatalf("CreateLorebook: %v", err)
	}
	ch := &model.Character{Name: "Hero", LorebookID: &orig.ID}
	if err := s.CreateCharacterGraph(ctx, &CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chat := &model.Chat{CharacterID: ch.ID, Title: "Chat"}
	if err := s.CreateChat(ctx, chat); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	if err := s.SetChatLorebooks(ctx, chat.ID, []uint64{orig.ID}); err != nil {
		t.Fatalf("SetChatLorebooks: %v", err)
	}

	cp1, err := s.CopyAndReplaceChatLorebook(ctx, chat.ID, orig.ID)
	if err != nil {
		t.Fatalf("CopyAndReplaceChatLorebook cp1: %v", err)
	}
	if cp1.SourceLorebookID == nil || *cp1.SourceLorebookID != orig.ID {
		t.Fatalf("cp1.SourceLorebookID = %v, want %d", cp1.SourceLorebookID, orig.ID)
	}

	// Copying a copy preserves the root source lorebook ID.
	cp2, err := s.CopyAndReplaceChatLorebook(ctx, chat.ID, cp1.ID)
	if err != nil {
		t.Fatalf("CopyAndReplaceChatLorebook cp2: %v", err)
	}
	if cp2.SourceLorebookID == nil || *cp2.SourceLorebookID != orig.ID {
		t.Fatalf("cp2.SourceLorebookID = %v, want %d", cp2.SourceLorebookID, orig.ID)
	}

	// Exposed through ChatLorebooks and ListLorebooksWithStats.
	bound, err := s.ChatLorebooks(ctx, chat.ID)
	if err != nil {
		t.Fatalf("ChatLorebooks: %v", err)
	}
	if len(bound) != 1 || bound[0].SourceLorebookID == nil || *bound[0].SourceLorebookID != orig.ID {
		t.Fatalf("bound[0].SourceLorebookID = %+v, want %d", bound, orig.ID)
	}
	list, err := s.ListLorebooksWithStats(ctx)
	if err != nil {
		t.Fatalf("ListLorebooksWithStats: %v", err)
	}
	var foundCopy bool
	for _, item := range list {
		if item.ID == cp2.ID {
			foundCopy = true
			if item.SourceLorebookID == nil || *item.SourceLorebookID != orig.ID {
				t.Fatalf("list cp2.SourceLorebookID = %v, want %d", item.SourceLorebookID, orig.ID)
			}
		}
	}
	if !foundCopy {
		t.Fatalf("cp2 missing from ListLorebooksWithStats")
	}

	// Deleting the source clears SourceLorebookID on copies.
	if err := s.DeleteLorebook(ctx, orig.ID); err != nil {
		t.Fatalf("DeleteLorebook: %v", err)
	}
	reloaded, err := s.GetLorebook(ctx, cp2.ID)
	if err != nil {
		t.Fatalf("GetLorebook cp2: %v", err)
	}
	if reloaded.SourceLorebookID != nil {
		t.Fatalf("expected SourceLorebookID cleared after deleting orig, got %v", *reloaded.SourceLorebookID)
	}
}
