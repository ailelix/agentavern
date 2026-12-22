package chat

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
)

func drainChatEvents(t *testing.T, sub *Subscription) (*model.Message, error) {
	t.Helper()
	var msg *model.Message
	var retErr error
	for ev := range sub.C {
		switch ev.Kind {
		case "done":
			msg = ev.Message
		case "error":
			retErr = ev.Err
		}
	}
	return msg, retErr
}

func TestPTSetvarPersistenceAcrossTwoTurns(t *testing.T) {
	ctx := context.Background()
	svc, st, db, _ := setupChatTest(t)

	lb := &model.Lorebook{Name: "PersistBook"}
	entries := []model.LoreEntry{
		{
			Title:    "TurnScript",
			Zone:     "tail",
			Constant: true,
			Enabled:  true,
			Order:    1,
			HasEJS:   true,
			Content: `<%
var turn = Number(getvar('turn_num', 'chat') || 0) + 1;
setvar('turn_num', turn, 'chat');
if (turn === 1) {
	setvar('g_key', 'g_val', 'global');
	setvar('c_key', 'c_val', 'chat');
	setvar('m_key', 'm_val', 'message');
	injectPrompt('sticky_k', 'STICKY_BODY', 50, 2, 'u1');
	print('TURN1_SET');
} else {
	print('TURN2_READ|g=' + getvar('g_key', 'global') +
		'|mg=' + getvar('macro_g', 'global') +
		'|c=' + getvar('c_key', 'chat') +
		'|mc=' + getvar('macro_c', 'chat') +
		'|m=' + getvar('m_key', 'message') +
		'|hp=' + getvar('stat_data.hp') +
		'|char=' + getchar().name +
		'|preset=' + getpreset('helper_p'));
}
%>`,
		},
	}
	if err := st.CreateLorebook(ctx, lb, entries); err != nil {
		t.Fatalf("CreateLorebook: %v", err)
	}

	ch := &model.Character{
		Name:        "PersistHero",
		Description: "Brave explorer",
		FirstMes:    "Start.",
		LorebookID:  &lb.ID,
		Tags:        []string{"persist"},
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	// Create state template so stat_data is tracked via StateSnapshot.
	schema := state.Schema{
		Root: &state.Node{
			Type: "object",
			Properties: map[string]*state.Node{
				"hp": {Type: "number"},
			},
		},
	}
	if err := st.SaveStateTemplate(ctx, &model.StateTemplate{
		CharacterID: ch.ID,
		Schema:      schema,
		Initial:     model.LongText(`{"hp":100}`),
	}); err != nil {
		t.Fatalf("SaveStateTemplate: %v", err)
	}

	// Attach a preset with macro {{setvar}} / {{setglobalvar}} and a helper entry for getpreset().
	var prof model.ModelProfile
	if err := db.First(&prof).Error; err != nil {
		t.Fatalf("load default profile: %v", err)
	}
	preset := &model.Preset{Name: "PersistPreset", Kind: "writing"}
	if err := st.CreatePreset(ctx, preset, []model.PresetEntry{
		{
			Identifier: "macro_set",
			Name:       "MacroSet",
			Content:    "{{setvar::macro_c::mc_val}}{{setglobalvar::macro_g::mg_val}}",
			Enabled:    true,
			Order:      0,
			Zone:       "before",
		},
		{
			Identifier: "helper_p",
			Name:       "Helper Preset",
			Content:    "PRESET_OK_<%- getchar().tags[0] %>",
			Enabled:    false,
			Order:      1,
			Zone:       "before",
			HasEJS:     true,
		},
		{
			Identifier: "chatHistory",
			Name:       "Chat History",
			Enabled:    true,
			Marker:     true,
			Order:      2,
			Zone:       "before",
		},
	}, nil); err != nil {
		t.Fatalf("CreatePreset: %v", err)
	}
	if err := db.Model(&prof).Update("preset_id", preset.ID).Error; err != nil {
		t.Fatalf("bind preset to profile: %v", err)
	}

	chatObj, err := svc.CreateChat(ctx, ch.ID, nil, &prof.ID)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	var lastReq llm.Request
	svc.SetRunFunc(fakeGenerateRunner(nil, &lastReq, "reply"))

	// Turn 1
	ev1, err := svc.Send(ctx, chatObj.ID, "hello turn 1")
	if err != nil {
		t.Fatalf("Send turn 1: %v", err)
	}
	msg1, err := drainChatEvents(t, ev1)
	if err != nil || msg1 == nil {
		t.Fatalf("turn 1 failed: msg=%v err=%v", msg1, err)
	}
	if err := svc.WaitJobs(ctx, chatObj.ID); err != nil {
		t.Fatalf("WaitJobs turn 1: %v", err)
	}
	_, all1 := flattenRequestText(lastReq)
	if !strings.Contains(all1, "TURN1_SET") {
		t.Fatalf("expected TURN1_SET in turn 1 prompt:\n%s", all1)
	}

	// Verify DB state across all 3 scopes + sticky inject preservation + stat_data exclusion.
	rawGlobal, err := st.GetVariables(ctx, "global", 0)
	if err != nil {
		t.Fatalf("GetVariables global: %v", err)
	}
	var gMap map[string]any
	if err := json.Unmarshal(rawGlobal, &gMap); err != nil {
		t.Fatalf("unmarshal global: %v", err)
	}
	if gMap["g_key"] != "g_val" || gMap["macro_g"] != "mg_val" {
		t.Fatalf("unexpected persisted global vars: %+v", gMap)
	}

	rawChat, err := st.GetVariables(ctx, "chat", chatObj.ID)
	if err != nil {
		t.Fatalf("GetVariables chat: %v", err)
	}
	var cMap map[string]any
	if err := json.Unmarshal(rawChat, &cMap); err != nil {
		t.Fatalf("unmarshal chat: %v", err)
	}
	if cMap["c_key"] != "c_val" || cMap["macro_c"] != "mc_val" {
		t.Fatalf("unexpected persisted chat vars: %+v", cMap)
	}
	if _, hasSticky := cMap["__pt_injects__"]; !hasSticky {
		t.Fatalf("expected __pt_injects__ preserved in chat vars: %+v", cMap)
	}

	rawMsgCompat, err := st.GetMessageCompatVars(ctx, msg1.ID)
	if err != nil {
		t.Fatalf("GetMessageCompatVars: %v", err)
	}
	var mMap map[string]any
	if err := json.Unmarshal(rawMsgCompat, &mMap); err != nil {
		t.Fatalf("unmarshal compat vars: %v", err)
	}
	if mMap["m_key"] != "m_val" {
		t.Fatalf("unexpected persisted message compat vars: %+v", mMap)
	}
	if _, hasStatData := mMap["stat_data"]; hasStatData {
		t.Fatalf("stat_data must be stripped from Message.CompatVars: %+v", mMap)
	}

	// Turn 2: verify EJS reads back all persisted scopes + stat_data + getchar + getpreset.
	ev2, err := svc.Send(ctx, chatObj.ID, "hello turn 2")
	if err != nil {
		t.Fatalf("Send turn 2: %v", err)
	}
	msg2, err := drainChatEvents(t, ev2)
	if err != nil || msg2 == nil {
		t.Fatalf("turn 2 failed: msg=%v err=%v", msg2, err)
	}
	if err := svc.WaitJobs(ctx, chatObj.ID); err != nil {
		t.Fatalf("WaitJobs turn 2: %v", err)
	}
	_, all2 := flattenRequestText(lastReq)
	want := "TURN2_READ|g=g_val|mg=mg_val|c=c_val|mc=mc_val|m=m_val|hp=100|char=PersistHero|preset=PRESET_OK_persist"
	if !strings.Contains(all2, want) {
		t.Fatalf("turn 2 prompt missing %q\ngot:\n%s", want, all2)
	}
}

func TestGenerateAndFailedSendDoNotPersistDirtyVars(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	lb := &model.Lorebook{Name: "DryBook"}
	entries := []model.LoreEntry{
		{
			Title:    "MutateAll",
			Zone:     "tail",
			Constant: true,
			Enabled:  true,
			Order:    1,
			HasEJS:   true,
			Content:  `<% setvar('g_leak', 'bad', 'global'); setvar('c_leak', 'bad', 'chat'); setvar('m_leak', 'bad', 'message'); %>MUT`,
		},
	}
	if err := st.CreateLorebook(ctx, lb, entries); err != nil {
		t.Fatalf("CreateLorebook: %v", err)
	}
	ch := &model.Character{
		Name:       "DryChar",
		FirstMes:   "Hi.",
		LorebookID: &lb.ID,
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chatObj, err := svc.CreateChat(ctx, ch.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	// Non-persisted Generate(mode="generate") must NOT persist dirty vars.
	svc.SetRunFunc(fakeGenerateRunner(nil, nil, "ok"))
	if _, err := svc.Generate(ctx, chatObj.ID, GenerateRequest{Mode: "generate", UserInput: "dry"}); err != nil {
		t.Fatalf("Generate: %v", err)
	}

	assertNoLeaks := func(stage string) {
		t.Helper()
		rawG, _ := st.GetVariables(ctx, "global", 0)
		rawC, _ := st.GetVariables(ctx, "chat", chatObj.ID)
		if strings.Contains(string(rawG), "g_leak") {
			t.Fatalf("%s leaked global var: %s", stage, rawG)
		}
		if strings.Contains(string(rawC), "c_leak") {
			t.Fatalf("%s leaked chat var: %s", stage, rawC)
		}
	}
	assertNoLeaks("Generate")

	// Failed Send turn must NOT persist dirty vars.
	svc.SetRunFunc(func(context.Context, *llm.Target, llm.Request, []llm.Tool, int, string) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, 1)
		ch <- llm.Event{Kind: llm.EventError, Err: errors.New("upstream boom")}
		close(ch)
		return ch, nil
	})
	ev, err := svc.Send(ctx, chatObj.ID, "fail please")
	if err != nil {
		t.Fatalf("Send failed turn: %v", err)
	}
	if _, err := drainChatEvents(t, ev); err == nil {
		t.Fatalf("expected error from failed Send")
	}
	assertNoLeaks("failed Send")
}

func TestMergeScopeDelta(t *testing.T) {
	cases := []struct {
		name    string
		base    map[string]any
		dirty   map[string]any
		current map[string]any
		skip    []string
		want    map[string]any
	}{
		{
			name:    "writes changed and added keys",
			base:    map[string]any{"a": float64(1)},
			dirty:   map[string]any{"a": float64(2), "b": "new"},
			current: map[string]any{"a": float64(1)},
			want:    map[string]any{"a": float64(2), "b": "new"},
		},
		{
			name:    "preserves concurrent update on untouched key",
			base:    map[string]any{"a": float64(1), "unchanged": "old"},
			dirty:   map[string]any{"a": float64(1), "unchanged": "old", "counter": float64(1)},
			current: map[string]any{"a": float64(1), "unchanged": "new_from_script", "ui_tab": "bag"},
			want:    map[string]any{"a": float64(1), "unchanged": "new_from_script", "ui_tab": "bag", "counter": float64(1)},
		},
		{
			name:    "deletes keys removed relative to base",
			base:    map[string]any{"keep": "k", "drop": "d"},
			dirty:   map[string]any{"keep": "k"},
			current: map[string]any{"keep": "k", "drop": "d", "other": "o"},
			want:    map[string]any{"keep": "k", "other": "o"},
		},
		{
			name:    "skip keys always preserve current",
			base:    map[string]any{"__pt_injects__": "old", "x": float64(1)},
			dirty:   map[string]any{"x": float64(2)},
			current: map[string]any{"__pt_injects__": "fresh", "x": float64(1)},
			skip:    []string{"__pt_injects__"},
			want:    map[string]any{"__pt_injects__": "fresh", "x": float64(2)},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mergeScopeDelta(tc.base, tc.dirty, tc.current, tc.skip...)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestPersistDirtyVarsKeepsConcurrentScriptWrites(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := setupChatTest(t)

	const chatID uint64 = 42
	if err := st.PutVariables(ctx, "chat", chatID, json.RawMessage(`{"a":1}`)); err != nil {
		t.Fatalf("seed chat vars: %v", err)
	}
	baseRaw, err := st.GetVariables(ctx, "chat", chatID)
	if err != nil {
		t.Fatalf("GetVariables: %v", err)
	}
	var baseMap map[string]any
	if err := json.Unmarshal(baseRaw, &baseMap); err != nil {
		t.Fatalf("unmarshal base: %v", err)
	}

	r, err := ejs.NewRenderer(ejs.Env{Chat: baseMap})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}
	if _, err := r.Render(`<% setvar('counter', 1, 'chat'); %>`); err != nil {
		t.Fatalf("Render: %v", err)
	}
	dirty := r.DirtyVars()

	// Simulate a card script writing ui_tab concurrently before the turn persists dirty vars.
	if _, err := st.PutScopedVariables(ctx, "chat", chatID, "", json.RawMessage(`{"a":1,"ui_tab":"bag"}`), nil); err != nil {
		t.Fatalf("concurrent PutScopedVariables: %v", err)
	}

	svc.persistDirtyVars(ctx, chatID, nil, dirty)

	gotRaw, err := st.GetVariables(ctx, "chat", chatID)
	if err != nil {
		t.Fatalf("GetVariables after persist: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(gotRaw, &got); err != nil {
		t.Fatalf("unmarshal got: %v", err)
	}
	want := map[string]any{
		"a":       float64(1),
		"counter": float64(1),
		"ui_tab":  "bag",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("chat vars after persist = %#v, want %#v", got, want)
	}
}
