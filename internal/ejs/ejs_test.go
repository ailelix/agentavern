package ejs

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ailelix/AgenTavern/internal/state"
)

func TestTagsTrimmingAndEscaping(t *testing.T) {
	r, err := NewRenderer(Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	tpl := `A<%# ignored comment %>B<%%raw%%><% print("!", 42) %>`
	got, err := r.Render(tpl)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != "AB<%raw%>!42" {
		t.Fatalf("got %q, want %q", got, "AB<%raw%>!42")
	}

	escTpl := `<%= "<div class=\"x\" data-k='a&b'>" %>|<%- "<b>ok</b>" %>`
	gotEsc, err := r.Render(escTpl)
	if err != nil {
		t.Fatalf("Render escape: %v", err)
	}
	wantEsc := `&lt;div class=&quot;x&quot; data-k=&#39;a&amp;b&#39;&gt;|<b>ok</b>`
	if gotEsc != wantEsc {
		t.Fatalf("got %q, want %q", gotEsc, wantEsc)
	}

	trimTpl := "hello   \n  <%_ var x = 'world'; _%>   \n  <%= x -%>\n!"
	gotTrim, err := r.Render(trimTpl)
	if err != nil {
		t.Fatalf("Render trim: %v", err)
	}
	if gotTrim != "helloworld!" {
		t.Fatalf("got %q, want %q", gotTrim, "helloworld!")
	}
}

func TestGetvarAndLodash(t *testing.T) {
	env := Env{
		Message: map[string]any{
			"stat_data": map[string]any{
				"理": map[string]any{
					"好感度": []any{33, "角色对user的好感"},
				},
			},
		},
		Chat: map[string]any{
			"weather": "rainy",
		},
	}
	r, err := NewRenderer(env)
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	tpl := `<%- _.VERSION %>|<%- getvar("stat_data").理.好感度[0] %>|<%- getvar("stat_data.理.好感度")[1] %>|<%- _.get(getvar("stat_data"), "理.好感度[0]") %>|<%- getvar("weather") %>|<%- getvar("missing", {defaults: "none"}) %>`
	got, err := r.Render(tpl)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "4.17.21|33|角色对user的好感|33|rainy|none"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSetvarDirtyTrackingAndUndefinedError(t *testing.T) {
	origMsg := map[string]any{"score": 10}
	origChat := map[string]any{"mode": "story"}

	r1, err := NewRenderer(Env{Message: origMsg, Chat: origChat})
	if err != nil {
		t.Fatalf("NewRenderer 1: %v", err)
	}

	out, err := r1.Render(`<% setvar("score", 99); incvar("score", 1); decvar("score", 5); %><%= getvar("score") %>`)
	if err != nil {
		t.Fatalf("Render setvar: %v", err)
	}
	if out != "95" {
		t.Fatalf("expected 95 inside render, got %q", out)
	}
	if origMsg["score"] != 10 {
		t.Fatalf("original Go Message map was mutated: %+v", origMsg)
	}

	dirty := r1.DirtyVars()
	if !dirty.MessageDirty || dirty.ChatDirty || dirty.GlobalDirty {
		t.Fatalf("unexpected dirty flags: %+v", dirty)
	}
	if dirty.Message["score"] != float64(95) {
		t.Fatalf("expected dirty message score=95, got %#v", dirty.Message)
	}
	if dirty.ChatBase["mode"] != "story" {
		t.Fatalf("expected ChatBase preserved in DirtyVars, got %#v", dirty.ChatBase)
	}

	// Fresh renderer without caller persistence sees original unmutated values.
	r2, err := NewRenderer(Env{Message: origMsg, Chat: origChat})
	if err != nil {
		t.Fatalf("NewRenderer 2: %v", err)
	}
	out2, err := r2.Render(`<%= getvar("score") %>`)
	if err != nil {
		t.Fatalf("Render r2: %v", err)
	}
	if out2 != "10" {
		t.Fatalf("expected original value 10, got %q", out2)
	}
	if d2 := r2.DirtyVars(); d2.MessageDirty || d2.ChatDirty || d2.GlobalDirty {
		t.Fatalf("expected clean dirty snapshot on read-only renderer, got %+v", d2)
	}

	if _, err := r2.Render(`<%= noSuchFunction() %>`); err == nil {
		t.Fatalf("expected error for undefined function")
	}
}

func TestTimeoutInterruptAndOutputLimit(t *testing.T) {
	r, err := NewRenderer(Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	start := time.Now()
	_, err = r.Render(`<% while (true) {} %>`)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected timeout error on infinite loop")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("timeout interrupt took too long: %v", elapsed)
	}

	// Renderer remains usable after interrupt is cleared.
	okOut, err := r.Render(`<%= 1 + 2 %>`)
	if err != nil || okOut != "3" {
		t.Fatalf("renderer broken after timeout: out=%q err=%v", okOut, err)
	}

	// Output > 64KB fails with ErrOutputLimitExceeded.
	_, err = r.Render(`<% for (var i = 0; i < 7000; i++) { print("0123456789"); } %>`)
	if !errors.Is(err, ErrOutputLimitExceeded) {
		t.Fatalf("expected ErrOutputLimitExceeded, got %v", err)
	}
}

func TestMacroHelpersRandomPickRollLastNow(t *testing.T) {
	fixedNow := time.Date(2026, 12, 6, 9, 5, 7, 0, time.Local) // Sunday
	env := Env{
		ChatID: 101,
		Now:    fixedNow,
		Messages: []EnvMessage{
			{Role: "assistant", Content: "Hello there"},
			{Role: "user", Content: "First user"},
			{Role: "assistant", Content: "Char reply"},
			{Role: "user", Content: "Current input"},
		},
	}

	r1, err := NewRenderer(env)
	if err != nil {
		t.Fatalf("NewRenderer 1: %v", err)
	}

	// __random returns one of the choices.
	choices := []string{"alpha", "beta", "gamma"}
	gotRand, err := r1.Render(`<%- __random(["alpha","beta","gamma"]) %>`)
	if err != nil || !slices.Contains(choices, gotRand) {
		t.Fatalf("__random = %q err=%v", gotRand, err)
	}

	// __pick is deterministic for same ChatID + key across renderers, and differs across ChatIDs.
	pickItems := `["p0","p1","p2","p3","p4","p5","p6","p7","p8","p9","p10","p11","p12","p13","p14","p15"]`
	p1a, err := r1.Render(`<%- __pick(` + pickItems + `, "lore:1#0") %>`)
	if err != nil {
		t.Fatalf("__pick 1a: %v", err)
	}
	r1b, err := NewRenderer(env)
	if err != nil {
		t.Fatalf("NewRenderer 1b: %v", err)
	}
	p1b, err := r1b.Render(`<%- __pick(` + pickItems + `, "lore:1#0") %>`)
	if err != nil || p1a != p1b {
		t.Fatalf("expected deterministic __pick for same ChatID: %q vs %q (err=%v)", p1a, p1b, err)
	}

	differs := false
	for cid := uint64(102); cid < 110; cid++ {
		envOther := env
		envOther.ChatID = cid
		rOther, err := NewRenderer(envOther)
		if err != nil {
			t.Fatalf("NewRenderer other: %v", err)
		}
		po, err := rOther.Render(`<%- __pick(` + pickItems + `, "lore:1#0") %>`)
		if err != nil {
			t.Fatalf("__pick other: %v", err)
		}
		if po != p1a {
			differs = true
			break
		}
	}
	if !differs {
		t.Fatalf("expected __pick to vary across different ChatIDs")
	}

	// __roll supports standard and large-sided ST dice and returns total sum.
	rollOut, err := r1.Render(`<%- __roll("2d1+3") %>|<%- __roll("1d999999") %>`)
	if err != nil {
		t.Fatalf("__roll: %v", err)
	}
	rollParts := strings.Split(rollOut, "|")
	if len(rollParts) != 2 || rollParts[0] != "5" {
		t.Fatalf("unexpected __roll output: %q", rollOut)
	}
	if n, err := strconv.Atoi(rollParts[1]); err != nil || n < 1 || n > 999999 {
		t.Fatalf("unexpected 1d999999 roll result: %q err=%v", rollParts[1], err)
	}

	// __last covers message, user, char, id, input.
	lastOut, err := r1.Render(`<%- __last("message") %>|<%- __last("user") %>|<%- __last("char") %>|<%- __last("id") %>|<%- __last("input") %>`)
	if err != nil {
		t.Fatalf("__last: %v", err)
	}
	if lastOut != "Current input|Current input|Char reply|3|Current input" {
		t.Fatalf("__last = %q", lastOut)
	}

	// __now covers time, date, weekday, isotime, isodate.
	nowOut, err := r1.Render(`<%- __now("time") %>|<%- __now("date") %>|<%- __now("weekday") %>|<%- __now("isotime") %>|<%- __now("isodate") %>`)
	if err != nil {
		t.Fatalf("__now: %v", err)
	}
	if nowOut != "09:05|2026年12月6日|星期日|09:05:07|2026-12-06" {
		t.Fatalf("__now = %q", nowOut)
	}
}

func TestMacroHelpersGetvAndFmtv(t *testing.T) {
	statData, err := state.ParseJSON([]byte(`{"z_last":[33,"好感度描述"],"a_first":{"nested":"ok"},"m_mid":[1,2]}`))
	if err != nil {
		t.Fatalf("ParseJSON: %v", err)
	}
	r, err := NewRenderer(Env{
		Message:   map[string]any{"stat_data": statData},
		Chat:      map[string]any{"weather": "sunny", "tags": []string{"a", "b"}},
		Character: map[string]any{"mood": "calm"},
		Global:    map[string]any{"theme": "dark"},
	})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	gotGetv, err := r.Render(`<%- __getv("message", "stat_data.z_last") %>|<%- __getv("chat", "weather") %>|<%- __getv("character", "mood") %>|<%- __getv("global", "theme") %>|<%- __getv("message", "stat_data.missing") %>`)
	if err != nil {
		t.Fatalf("__getv: %v", err)
	}
	wantGetv := `[33,"好感度描述"]|sunny|calm|dark|`
	if gotGetv != wantGetv {
		t.Fatalf("__getv = %q, want %q", gotGetv, wantGetv)
	}

	gotFmtv, err := r.Render(`<%- __fmtv("message", "stat_data") %>`)
	if err != nil {
		t.Fatalf("__fmtv: %v", err)
	}
	if strings.HasSuffix(gotFmtv, "\n") {
		t.Fatalf("expected __fmtv to trim trailing newline, got %q", gotFmtv)
	}
	idxZ := strings.Index(gotFmtv, "z_last:")
	idxA := strings.Index(gotFmtv, "a_first:")
	idxM := strings.Index(gotFmtv, "m_mid:")
	if !(idxZ >= 0 && idxZ < idxA && idxA < idxM) {
		t.Fatalf("expected __fmtv to preserve key order (z_last < a_first < m_mid), got:\n%s", gotFmtv)
	}

	missingFmtv, err := r.Render(`<%- __fmtv("global", "nope") %>`)
	if err != nil || missingFmtv != "" {
		t.Fatalf("expected empty string for missing __fmtv, got %q err=%v", missingFmtv, err)
	}
}

func TestPTVariablesMergeScopesAndDirtyFlags(t *testing.T) {
	env := Env{
		Global: map[string]any{
			"cfg":    map[string]any{"a": 1, "b": 2},
			"arr":    []any{1, 2},
			"scalar": "g",
		},
		Chat: map[string]any{
			"cfg":    map[string]any{"b": 20, "c": 30},
			"scalar": "c",
		},
		Message: map[string]any{
			"cfg": map[string]any{"c": 300},
			"arr": []any{9},
		},
		Initial: map[string]any{
			"hp": 100,
		},
		UserName: "Traveler",
		CharName: "Alice",
	}

	r1, err := NewRenderer(env)
	if err != nil {
		t.Fatalf("NewRenderer 1: %v", err)
	}

	out, err := r1.Render(`<%- variables.cfg.a %>|<%- variables.cfg.b %>|<%- variables.cfg.c %>|<%- JSON.stringify(variables.arr) %>|<%- getvar('scalar') %>|<%- getvar('scalar', 'global') %>|<%- getGlobalVar('scalar') %>|<%- getLocalVar('cfg.b') %>|<%- getvar('hp', 'initial') %>|<%- getvar('missing', {defaults: 'fb'}) %>|<%- JSON.stringify(getvar(null).cfg) %>|<%- runType %>|<%- is_user %>|<%- is_system %>|<%- SillyTavern.name1 %>|<%- SillyTavern.name2 %>`)
	if err != nil {
		t.Fatalf("Render merge/scopes: %v", err)
	}
	want := `1|20|300|[9,2]|c|g|g|20|100|fb|{"a":1,"b":20,"c":300}|generate|false|false|Traveler|Alice`
	if out != want {
		t.Fatalf("got %q, want %q", out, want)
	}

	// setvar, incvar, decvar, delvar, insvar mutate renderer copy and mark dirty message scope.
	mutOut, err := r1.Render(`<% setvar('tmp', 10); setvar('tmp', 99, 'nx'); incvar('tmp', 5); decvar('tmp', 2); setvar('list', ['x']); insvar('list', 'y'); delvar('list', 0); setvar('onlyCache', 7, 'cache'); %><%- getvar('tmp') %>|<%- variables.tmp %>|<%- JSON.stringify(getvar('list')) %>|<%- getvar('onlyCache', 'cache') %>`)
	if err != nil {
		t.Fatalf("Render mutations: %v", err)
	}
	if mutOut != `13|13|["y"]|7` {
		t.Fatalf("unexpected mutation output: %q", mutOut)
	}
	dirty := r1.DirtyVars()
	if !dirty.MessageDirty || dirty.ChatDirty || dirty.GlobalDirty {
		t.Fatalf("expected only MessageDirty=true, got %+v", dirty)
	}
	if dirty.Message["tmp"] != float64(13) {
		t.Fatalf("dirty.Message[tmp] = %#v, want 13", dirty.Message["tmp"])
	}
	if _, leaked := dirty.Message["onlyCache"]; leaked {
		t.Fatalf("cache-scoped write leaked into Message dirty map: %+v", dirty.Message)
	}

	// Fresh renderer sees none of the unpersisted mutations.
	r2, err := NewRenderer(env)
	if err != nil {
		t.Fatalf("NewRenderer 2: %v", err)
	}
	cleanOut, err := r2.Render(`<%- getvar('tmp', {defaults: 'gone'}) %>`)
	if err != nil || cleanOut != "gone" {
		t.Fatalf("expected unpersisted tmp, got %q err=%v", cleanOut, err)
	}
}

func TestPTGetChatMessagesDefineAsyncAndMissingFunc(t *testing.T) {
	r, err := NewRenderer(Env{
		Message: map[string]any{"hp": 77},
		Messages: []EnvMessage{
			{Role: "assistant", Content: "Greet"},
			{Role: "user", Content: "U1"},
			{Role: "assistant", Content: "A1"},
			{Role: "user", Content: "U2 target"},
		},
	})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	// getChatMessages overloads + .message compatibility + matchChatMessages
	msgOut, err := r.Render(`<%- JSON.stringify(getChatMessages(2)) %>|<%- JSON.stringify(getChatMessages(-1, 'user')) %>|<%- JSON.stringify(getChatMessages(0, 1)) %>|<%- JSON.stringify(getChatMessages(-1, -1, 'assistant')) %>|<%- getChatMessages(-1, -1, 'user')[0].message %>|<%- getChatMessage(-2, 'assistant') %>|<%- matchChatMessages('target') %>`)
	if err != nil {
		t.Fatalf("Render getChatMessages: %v", err)
	}
	wantMsg := `["A1","U2 target"]|["U2 target"]|["Greet","U1"]|["A1"]|U2 target|Greet|true`
	if msgOut != wantMsg {
		t.Fatalf("getChatMessages = %q, want %q", msgOut, wantMsg)
	}

	// define + this.getvar + async/await
	defOut, err := r.Render(`<% define('readHP', function() { return this.getvar('hp'); }); %><%- await Promise.resolve(readHP()) %>|<%- defines.readHP() %>`)
	if err != nil {
		t.Fatalf("Render define/async: %v", err)
	}
	if defOut != "77|77" {
		t.Fatalf("define/async = %q, want 77|77", defOut)
	}

	// getpreset returns empty string when not found (never throws ReferenceError).
	presetMissing, err := r.Render(`<%- getpreset('x') %>`)
	if err != nil || presetMissing != "" {
		t.Fatalf("expected empty string for missing getpreset, got %q err=%v", presetMissing, err)
	}

	// Unimplemented PT function still raises ReferenceError containing its name and increments ErrorCount.
	_, err = r.Render(`<%- __noSuchPTFunc('x') %>`)
	if err == nil || !strings.Contains(err.Error(), "__noSuchPTFunc") || r.ErrorCount() == 0 {
		t.Fatalf("expected ReferenceError mentioning __noSuchPTFunc, got err=%v errCount=%d", err, r.ErrorCount())
	}
}

func TestRendererEnvCopyAndNilSafety(t *testing.T) {
	var nilR *Renderer
	zeroEnv := nilR.Env()
	if zeroEnv.ChatID != 0 || len(zeroEnv.Messages) != 0 || zeroEnv.Message != nil {
		t.Fatalf("expected zero Env from nil renderer, got %+v", zeroEnv)
	}
	if err := nilR.SetLocalVars(map[string]string{"a": "1"}); err == nil {
		t.Fatalf("expected error from nil Renderer.SetLocalVars")
	}

	orig := Env{
		Message:   map[string]any{"hp": 10},
		Chat:      map[string]any{"tone": "warm"},
		Character: map[string]any{"mood": "calm"},
		Global:    map[string]any{"theme": "dark"},
		Initial:   map[string]any{"level": 1},
		Messages:  []EnvMessage{{Role: "user", Content: "hello"}},
		ChatID:    42,
		Now:       time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC),
		UserName:  "Alice",
		CharName:  "Bob",
	}
	r, err := NewRenderer(orig)
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	// Mutating original maps/slices after NewRenderer does not affect r.Env().
	orig.Message["hp"] = 999
	orig.Messages[0].Content = "mutated"

	got := r.Env()
	if got.Message["hp"] != 10 || got.Chat["tone"] != "warm" || got.Character["mood"] != "calm" ||
		got.Global["theme"] != "dark" || got.Initial["level"] != 1 ||
		got.ChatID != 42 || got.UserName != "Alice" || got.CharName != "Bob" ||
		len(got.Messages) != 1 || got.Messages[0].Content != "hello" {
		t.Fatalf("unexpected Env copy: %+v", got)
	}

	// Mutating the returned copy does not affect subsequent r.Env() calls.
	got.Chat["tone"] = "cold"
	got.Messages[0].Content = "changed"
	again := r.Env()
	if again.Chat["tone"] != "warm" || again.Messages[0].Content != "hello" {
		t.Fatalf("r.Env() was mutated through returned copy: %+v", again)
	}
}

func TestSetLocalVarsFallbackPrecedenceAndDefaults(t *testing.T) {
	r, err := NewRenderer(Env{
		Message: map[string]any{
			"stat_data": map[string]any{"hp": 80},
			"msg_key":   "from_message",
		},
		Chat: map[string]any{
			"chat_key": "from_chat",
		},
		Character: map[string]any{
			"char_key": "from_character",
		},
		Global: map[string]any{
			"global_key": "from_global",
		},
		Initial: map[string]any{
			"init_key": "from_initial",
		},
	})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	if err := r.SetLocalVars(map[string]string{
		"only_macro":  "macro_val",
		"empty_macro": "",
		"dotted.key":  "dot_val",
		"msg_key":     "macro_should_lose_msg",
		"chat_key":    "macro_should_lose_chat",
		"char_key":    "macro_should_lose_char",
		"global_key":  "macro_should_lose_global",
		"init_key":    "macro_init",
	}); err != nil {
		t.Fatalf("SetLocalVars: %v", err)
	}

	tpl := strings.Join([]string{
		`<%- getvar("only_macro") %>`,
		`<%- getvar("only_macro", {defaults: "fb"}) %>`,
		`<%- JSON.stringify(getvar("empty_macro", {defaults: "fb"})) %>`,
		`<%- getvar("dotted.key") %>`,
		`<%- getvar("missing", {defaults: "fb"}) %>`,
		`<%- getvar("msg_key") %>`,
		`<%- getvar("chat_key") %>`,
		`<%- getvar("char_key") %>`,
		`<%- getvar("global_key") %>`,
		`<%- getvar("init_key", "initial") %>`,
		`<%- String(getvar("only_macro", "message")) %>`,
		`<%- String(getvar("only_macro", "chat")) %>`,
		`<%- String(getvar("only_macro", "global")) %>`,
		`<%- String(getvar("only_macro", "cache")) %>`,
		`<%- String(variables.only_macro) %>`,
		`<%- String(getvar("stat_data").only_macro) %>`,
		`<%- getvar("stat_data.hp") %>`,
	}, "|")

	got, err := r.Render(tpl)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := strings.Join([]string{
		"macro_val",
		"macro_val",
		`""`,
		"dot_val",
		"fb",
		"from_message",
		"from_chat",
		"from_character",
		"from_global",
		"from_initial",
		"undefined",
		"undefined",
		"undefined",
		"undefined",
		"undefined",
		"undefined",
		"80",
	}, "|")
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}

	// Updating SetLocalVars replaces previous values, and nil clears them.
	if err := r.SetLocalVars(map[string]string{"only_macro": "updated"}); err != nil {
		t.Fatalf("SetLocalVars update: %v", err)
	}
	out2, err := r.Render(`<%- getvar("only_macro") %>|<%- getvar("dotted.key", {defaults: "cleared"}) %>`)
	if err != nil || out2 != "updated|cleared" {
		t.Fatalf("after update: out=%q err=%v", out2, err)
	}

	if err := r.SetLocalVars(nil); err != nil {
		t.Fatalf("SetLocalVars nil: %v", err)
	}
	out3, err := r.Render(`<%- getvar("only_macro", {defaults: "none"}) %>`)
	if err != nil || out3 != "none" {
		t.Fatalf("after nil clear: out=%q err=%v", out3, err)
	}
}

func TestSetvarFlagsResultsAndDryRun(t *testing.T) {
	r, err := NewRenderer(Env{
		Global:  map[string]any{"g_exist": "g1", "g_empty": ""},
		Chat:    map[string]any{"c_exist": "c1"},
		Message: map[string]any{"m_exist": "m1", "m_empty": "", "arr": []any{"a", "b"}, "num": 10},
	})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	// dryRun: true suppresses persistent scope mutation & dirty marking across all mutation helpers.
	dryOut, err := r.Render(strings.Join([]string{
		`<%- setvar('m_exist', 'NEW', {dryRun: true}) %>`,
		`<%- setvar('m_exist', 'NEW2', {dryRun: true, results: 'old'}) %>`,
		`<%- getvar('m_exist', 'message') %>`,
		`<%- incvar('num', 5, {dryRun: true}) %>`,
		`<%- decvar('num', 3, {dryRun: true}) %>`,
		`<%- getvar('num', 'message') %>`,
		`<%- JSON.stringify(insvar('arr', 'c', undefined, {dryRun: true})) %>`,
		`<%- JSON.stringify(delvar('arr', 0, {dryRun: true})) %>`,
		`<%- JSON.stringify(getvar('arr', 'message')) %>`,
		`<%- setvar('g_new', 'nope', {scope: 'global', dryRun: true}) %>`,
		`<%- String(getvar('g_new', 'global')) %>`,
		`<%- setvar('c_new', 'nope', {scope: 'local', dryRun: true}) %>`,
		`<%- String(getvar('c_new', 'local')) %>`,
		`<%- setvar('tmp_cache', 42, 'cache') %>`,
		`<%- getvar('tmp_cache', 'cache') %>`,
	}, "|"))
	if err != nil {
		t.Fatalf("Render dryRun: %v", err)
	}
	wantDry := `NEW|m1|m1|15|7|10|["a","b","c"]|["b"]|["a","b"]|nope|undefined|nope|undefined|42|42`
	if dryOut != wantDry {
		t.Fatalf("dryRun output:\ngot  %q\nwant %q", dryOut, wantDry)
	}
	if d := r.DirtyVars(); d.GlobalDirty || d.ChatDirty || d.MessageDirty {
		t.Fatalf("expected NO dirty flags after dryRun and cache writes, got %+v", d)
	}

	// Test flags (n, nx/xx check merged cache; nxs/xxs check target scope) and results (new, old, fullcache).
	flagOut, err := r.Render(strings.Join([]string{
		`<%- String(setvar('g_exist', 'blocked_nx', {scope: 'global', flags: 'nx'})) %>`,
		`<%- String(setvar('c_exist', 'blocked_nx_by_cache', {scope: 'global', flags: 'nx'})) %>`,
		`<%- setvar('c_exist', 'ok_nxs_scope_only', {scope: 'global', flags: 'nxs'}) %>`,
		`<%- String(setvar('g_missing', 'blocked_xx', {scope: 'global', flags: 'xx'})) %>`,
		`<%- setvar('g_exist', 'updated_xx', {scope: 'global', flags: 'xx', results: 'old'}) %>`,
		`<%- getvar('g_exist', 'global') %>`,
		`<%- String(setvar('g_empty', 'blocked_nxs_empty_exists', {scope: 'global', flags: 'nxs'})) %>`,
		`<%- String(setvar('g_only_in_chat', 'blocked_xxs', {scope: 'global', flags: 'xxs'})) %>`,
		`<%- setvar('m_exist', 'updated_xxs', {scope: 'message', flags: 'xxs'}) %>`,
		`<%- setvar('c_exist', 'c2', {scope: 'local', results: 'fullcache'}).c_exist %>`,
	}, "|"))
	if err != nil {
		t.Fatalf("Render flags/results: %v", err)
	}
	wantFlag := `undefined|undefined|ok_nxs_scope_only|undefined|g1|updated_xx|undefined|undefined|updated_xxs|c2`
	if flagOut != wantFlag {
		t.Fatalf("flags/results output:\ngot  %q\nwant %q", flagOut, wantFlag)
	}

	// Test RecordMacroWrite / RecordMacroDelete (including literal dotted keys).
	r.RecordMacroWrite("chat", "macro.key", "mv")
	r.RecordMacroWrite("global", "mg", "gv")
	r.RecordMacroWrite("chat", "temp_del", "x")
	r.RecordMacroDelete("chat", "temp_del")

	d := r.DirtyVars()
	if !d.GlobalDirty || !d.ChatDirty || !d.MessageDirty {
		t.Fatalf("expected all 3 dirty flags true, got %+v", d)
	}
	if d.Global["g_exist"] != "updated_xx" || d.Global["c_exist"] != "ok_nxs_scope_only" || d.Global["mg"] != "gv" {
		t.Fatalf("unexpected dirty Global: %+v", d.Global)
	}
	if d.Chat["c_exist"] != "c2" || d.Chat["macro.key"] != "mv" {
		t.Fatalf("unexpected dirty Chat: %+v", d.Chat)
	}
	if _, exists := d.Chat["temp_del"]; exists {
		t.Fatalf("expected temp_del removed from dirty Chat: %+v", d.Chat)
	}
	if d.Message["m_exist"] != "updated_xxs" || d.Message["m_empty"] != "" {
		t.Fatalf("unexpected dirty Message: %+v", d.Message)
	}
}

func TestParseJSONJsonPatchAndPatchVariables(t *testing.T) {
	r, err := NewRenderer(Env{
		Message: map[string]any{
			"doc": map[string]any{
				"a/b":  "slash",
				"m~n":  "tilde",
				"list": []any{1, 2},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	// parseJSON handles strict JSON, JSON5 comments/trailing commas, YAML, invalid -> null, passthrough.
	pjOut, err := r.Render(strings.Join([]string{
		`<%- JSON.stringify(parseJSON('{"a":1}')) %>`,
		`<%- JSON.stringify(parseJSON('// comment\n{"a": 2, "b": "ok",}')) %>`,
		`<%- JSON.stringify(parseJSON("name: alice\nhp: 50\n")) %>`,
		`<%- String(parseJSON('{not valid')) %>`,
		`<%- String(parseJSON('')) %>`,
		`<%- JSON.stringify(parseJSON({x: 3})) %>`,
	}, "|"))
	if err != nil {
		t.Fatalf("Render parseJSON: %v", err)
	}
	wantPJ := `{"a":1}|{"a":2,"b":"ok"}|{"name":"alice","hp":50}|null|null|{"x":3}`
	if pjOut != wantPJ {
		t.Fatalf("parseJSON:\ngot  %q\nwant %q", pjOut, wantPJ)
	}

	// jsonPatch immutability + all 6 RFC 6902 ops + ~1/~0 escaping + '-' append.
	jpOut, err := r.Render(`<%
		var orig = getvar('doc', 'message');
		var patched = jsonPatch(orig, [
			{ op: 'test', path: '/a~1b', value: 'slash' },
			{ op: 'test', path: '/m~0n', value: 'tilde' },
			{ op: 'replace', path: '/a~1b', value: 'updated' },
			{ op: 'add', path: '/list/-', value: 3 },
			{ op: 'add', path: '/added', value: { nested: true } },
			{ op: 'copy', from: '/added', path: '/copied' },
			{ op: 'move', from: '/m~0n', path: '/moved' },
			{ op: 'remove', path: '/list/0' }
		]);
		print(orig['a/b'], '|', orig.list.length, '|', patched['a/b'], '|', patched.moved, '|', JSON.stringify(patched.list), '|', patched.copied.nested);
	%>`)
	if err != nil {
		t.Fatalf("Render jsonPatch: %v", err)
	}
	wantJP := `slash|2|updated|tilde|[2,3]|true`
	if jpOut != wantJP {
		t.Fatalf("jsonPatch = %q, want %q", jpOut, wantJP)
	}
	if d := r.DirtyVars(); d.MessageDirty {
		t.Fatalf("jsonPatch should not mutate or mark dirty")
	}

	// Failed test op throws.
	if _, err := r.Render(`<% jsonPatch({a: 1}, [{op: 'test', path: '/a', value: 2}]); %>`); err == nil {
		t.Fatalf("expected jsonPatch test failure error")
	}

	// patchVariables respects dryRun and updates dirty state when not dryRun.
	if _, err := r.Render(`<% patchVariables('doc', [{op: 'add', path: '/dry', value: 1}], {dryRun: true}); %>`); err != nil {
		t.Fatalf("patchVariables dryRun: %v", err)
	}
	if d := r.DirtyVars(); d.MessageDirty {
		t.Fatalf("expected no dirty flag for patchVariables dryRun")
	}
	pvOut, err := r.Render(`<%- patchVariables('doc', [{op: 'add', path: '/list/-', value: 99}], {scope: 'message'}).list.join(',') %>`)
	if err != nil || pvOut != "1,2,99" {
		t.Fatalf("patchVariables = %q err=%v", pvOut, err)
	}
	if d := r.DirtyVars(); !d.MessageDirty {
		t.Fatalf("expected MessageDirty=true after patchVariables")
	}
}

func TestEvalTemplateGetCharAndGetPreset(t *testing.T) {
	r, err := NewRenderer(Env{
		CharName: "Elena",
		CharData: &EnvCharData{
			Name:                    "Elena",
			Description:             "Archmage",
			Personality:             "Curious",
			Scenario:                "Academy",
			FirstMes:                "Greetings.",
			MesExample:              "Example",
			SystemPrompt:            "Sys",
			PostHistoryInstructions: "PHI",
			CreatorNotes:            "Note",
			Tags:                    []string{"magic", "rpg"},
		},
		Preset: []EnvPresetEntry{
			{Identifier: "main", Name: "Main Prompt", Content: "MAIN:<%- getchar().name %>", Enabled: true, HasEJS: true},
			{Identifier: "rec", Name: "Recursive", Content: "<%- evalTemplate(getpreset('rec')) %>", Enabled: true, HasEJS: true},
		},
	})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	out, err := r.Render(strings.Join([]string{
		`<%- evalTemplate('HI <%= who %>', { who: 'World' }) %>`,
		`<%- getchar().description %>`,
		`<%- getChara().tags.join(',') %>`,
		`<%- getCharData().creator_notes %>`,
		`<% var c = getchar(); c.name = 'HACK'; %><%- getchar().name %>`,
		`<%- getpreset('main') %>`,
		`<%- getPresetPrompt('Main Prompt') %>`,
		`<%- getpreset('does_not_exist') %>`,
	}, "|"))
	if err != nil {
		t.Fatalf("Render builtins: %v", err)
	}
	want := `HI World|Archmage|magic,rpg|Note|Elena|MAIN:Elena|MAIN:Elena|`
	if out != want {
		t.Fatalf("builtins:\ngot  %q\nwant %q", out, want)
	}

	// Self-recursive evalTemplate hits depth cap cleanly instead of overflowing stack.
	_, err = r.Render(`<%- evalTemplate('<%- evalTemplate(code, { code: code }) %>', { code: '<%- evalTemplate(code, { code: code }) %>' }) %>`)
	if err == nil || !strings.Contains(err.Error(), "recursion depth") {
		t.Fatalf("expected recursion depth error from evalTemplate, got %v", err)
	}

	// Recursive getpreset hits depth cap cleanly.
	_, err = r.Render(`<%- getpreset('rec') %>`)
	if err == nil || !strings.Contains(err.Error(), "recursion depth") {
		t.Fatalf("expected recursion depth error from getpreset, got %v", err)
	}

	// evalTemplate respects 64KB output limit.
	_, err = r.Render(`<% evalTemplate('<% for (var i = 0; i < 7000; i++) print("0123456789"); %>'); %>`)
	if !errors.Is(err, ErrOutputLimitExceeded) {
		t.Fatalf("expected ErrOutputLimitExceeded from evalTemplate, got %v", err)
	}
}

func TestPrecompiledProgramsIsolation(t *testing.T) {
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for i := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			r, err := NewRenderer(Env{
				Message:   map[string]any{"id": id},
				MessageID: id,
				RunType:   "render",
				DryRun:    true,
			})
			if err != nil {
				errs <- err
				return
			}
			// Mutate lodash/globals inside this VM; other VMs must remain unaffected.
			got, err := r.Render(`<% _.customMarker = message_id; %><%- _.VERSION %>|<%- _.customMarker %>|<%- getvar('id') %>|<%- runType %>|<%- dryRun %>`)
			if err != nil {
				errs <- err
				return
			}
			want := "4.17.21|" + strconv.Itoa(id) + "|" + strconv.Itoa(id) + "|render|true"
			if got != want {
				errs <- errors.New("worker " + strconv.Itoa(id) + ": got " + got + " want " + want)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent isolation failure: %v", err)
	}
}

func TestEnvMetadataRunTypeAndRenderWithLocals(t *testing.T) {
	cases := []struct {
		name string
		env  Env
		want string
	}{
		{
			name: "defaults",
			env:  Env{},
			want: "generate|0|0|false|false|false||User|false",
		},
		{
			name: "explicit_render_metadata",
			env: Env{
				RunType:   "render",
				MessageID: 7,
				SwipeID:   2,
				IsLast:    true,
				IsUser:    true,
				IsSystem:  false,
				CharName:  "Alice",
				UserName:  "Bob",
				DryRun:    true,
			},
			want: "render|7|2|true|true|false|Alice|Bob|true",
		},
		{
			name: "preparation_system",
			env: Env{
				RunType:  "preparation",
				IsSystem: true,
				CharName: "Guide",
				UserName: "Traveler",
			},
			want: "preparation|0|0|false|false|true|Guide|Traveler|false",
		},
		{
			name: "render_permanent",
			env: Env{
				RunType:   "render_permanent",
				MessageID: 3,
			},
			want: "render_permanent|3|0|false|false|false||User|false",
		},
	}

	tpl := `<%- runType %>|<%- message_id %>|<%- swipe_id %>|<%- is_last %>|<%- is_user %>|<%- is_system %>|<%- charName %>|<%- userName %>|<%- dryRun %>`
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := NewRenderer(tc.env)
			if err != nil {
				t.Fatalf("NewRenderer: %v", err)
			}
			got, err := r.Render(tpl)
			if err != nil {
				t.Fatalf("Render: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}

	// RenderWithLocals temporarily overrides metadata globals (including for defined functions) and restores them.
	r, err := NewRenderer(Env{
		RunType:   "generate",
		MessageID: 9,
		SwipeID:   1,
		IsLast:    false,
		IsUser:    false,
		IsSystem:  false,
		CharName:  "BaseChar",
		UserName:  "BaseUser",
		DryRun:    false,
	})
	if err != nil {
		t.Fatalf("NewRenderer reuse: %v", err)
	}
	if _, err := r.Render(`<% define('readMeta', function() { return [runType, message_id, swipe_id, is_last, is_user, is_system, charName, userName, dryRun].join('|'); }); %>`); err != nil {
		t.Fatalf("define readMeta: %v", err)
	}
	overridden, err := r.RenderWithLocals(`<%- readMeta() %>|<%- tag %>`, map[string]any{
		"runType":    "render",
		"message_id": 2,
		"swipe_id":   4,
		"is_last":    true,
		"is_user":    true,
		"is_system":  true,
		"charName":   "TempChar",
		"userName":   "TempUser",
		"dryRun":     true,
		"tag":        "batch",
	})
	if err != nil {
		t.Fatalf("RenderWithLocals: %v", err)
	}
	wantOverride := "render|2|4|true|true|true|TempChar|TempUser|true|batch"
	if overridden != wantOverride {
		t.Fatalf("RenderWithLocals got %q, want %q", overridden, wantOverride)
	}
	restored, err := r.Render(`<%- readMeta() %>`)
	if err != nil {
		t.Fatalf("Render after restore: %v", err)
	}
	wantRestored := "generate|9|1|false|false|false|BaseChar|BaseUser|false"
	if restored != wantRestored {
		t.Fatalf("after restore got %q, want %q", restored, wantRestored)
	}
}

func TestEnvDryRunBlocksAllDirtyWrites(t *testing.T) {
	r, err := NewRenderer(Env{
		DryRun:  true,
		Global:  map[string]any{"g": 1},
		Chat:    map[string]any{"c": 2},
		Message: map[string]any{"m": 3, "arr": []any{"x"}, "doc": map[string]any{"k": "v"}},
	})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	out, err := r.Render(`<% dryRun = false; %>` + strings.Join([]string{
		`<%- setvar('m', 99) %>`,
		`<%- setvar('m', 100, {dryRun: false}) %>`,
		`<%- incvar('m', 5) %>`,
		`<%- decvar('m', 1) %>`,
		`<%- JSON.stringify(insvar('arr', 'y')) %>`,
		`<%- JSON.stringify(delvar('arr', 0)) %>`,
		`<%- setvar('g', 88, {scope: 'global', dryRun: false}) %>`,
		`<%- setvar('c', 77, {scope: 'local'}) %>`,
		`<%- patchVariables('doc', [{op: 'replace', path: '/k', value: 'new'}]).k %>`,
		`<%- getvar('m', 'message') %>`,
		`<%- getvar('g', 'global') %>`,
		`<%- getvar('c', 'local') %>`,
		`<%- JSON.stringify(getvar('arr', 'message')) %>`,
		`<%- getvar('doc.k', 'message') %>`,
	}, "|"))
	if err != nil {
		t.Fatalf("Render dryRun env: %v", err)
	}
	want := `99|100|8|2|["x","y"]|[]|88|77|new|3|1|2|["x"]|v`
	if out != want {
		t.Fatalf("Env.DryRun output:\ngot  %q\nwant %q", out, want)
	}

	// RenderWithLocals dryRun:false cannot override Env.DryRun=true.
	bypassOut, err := r.RenderWithLocals(`<% setvar('m', 555, {dryRun: false}); %><%- dryRun ? 'locked' : 'unlocked' %>`, map[string]any{"dryRun": false})
	if err != nil {
		t.Fatalf("RenderWithLocals dryRun bypass attempt: %v", err)
	}
	if bypassOut != "locked" {
		t.Fatalf("expected locked during RenderWithLocals dryRun:false, got %q", bypassOut)
	}
	r.RecordMacroWrite("chat", "macro_k", "val")
	r.RecordMacroDelete("global", "g")

	if d := r.DirtyVars(); d.GlobalDirty || d.ChatDirty || d.MessageDirty {
		t.Fatalf("expected NO dirty vars when Env.DryRun=true, got %+v", d)
	}
	check, err := r.Render(`<%- getvar('m', 'message') %>|<%- getvar('c', 'local') %>|<%- getvar('g', 'global') %>`)
	if err != nil {
		t.Fatalf("Render verify unmutated: %v", err)
	}
	if check != "3|2|1" {
		t.Fatalf("unexpected verify output: %q", check)
	}
}

func TestVarNoCacheAndWithMsgOptions(t *testing.T) {
	r, err := NewRenderer(Env{
		Global:    map[string]any{"g_only": "gv", "shared": "from_g"},
		Chat:      map[string]any{"c_only": "cv", "shared": "from_c"},
		Message:   map[string]any{"m_only": "mv", "shared": "from_m", "cnt": 10, "list": []any{"a", "b"}},
		Messages:  []EnvMessage{{Role: "assistant", Content: "m0"}, {Role: "user", Content: "m1"}},
		MessageID: 1,
	})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	// noCache bypasses merged `variables` cache on reads and writes.
	out, err := r.Render(`<% setvar('cached_only', 'from_cache', 'cache'); %>` + strings.Join([]string{
		`<%- getvar('cached_only') %>`,
		`<%- String(getvar('cached_only', {noCache: true})) %>`,
		`<% setvar('nc_key', 'direct', {noCache: true}); %><%- String(getvar('nc_key')) %>`,
		`<%- getvar('nc_key', {noCache: true}) %>`,
		`<%- incvar('cnt', 5, {noCache: true}) %>`,
		`<%- getvar('cnt') %>`,
		`<%- getvar('cnt', {noCache: true}) %>`,
		`<%- decvar('cnt', 2, {noCache: true}) %>`,
		`<%- getvar('cnt', {noCache: true}) %>`,
		`<%- JSON.stringify(insvar('list', 'c', undefined, {noCache: true})) %>`,
		`<%- JSON.stringify(getvar('list')) %>`,
		`<%- JSON.stringify(getvar('list', {noCache: true})) %>`,
		`<%- JSON.stringify(delvar('list', 0, {noCache: true})) %>`,
		`<%- JSON.stringify(getvar('list', {noCache: true})) %>`,
		// nx with noCache checks underlying scopes instead of cache-only entry.
		`<%- setvar('cached_only', 'ok_under', {scope: 'global', flags: 'nx', noCache: true}) %>`,
	}, "|"))
	if err != nil {
		t.Fatalf("Render noCache: %v", err)
	}
	wantNoCache := strings.Join([]string{
		"from_cache",
		"undefined",
		"undefined",
		"direct",
		"15",
		"10",
		"15",
		"13",
		"13",
		`["a","b","c"]`,
		`["a","b"]`,
		`["a","b","c"]`,
		`["b","c"]`,
		`["b","c"]`,
		"ok_under",
	}, "|")
	if out != wantNoCache {
		t.Fatalf("noCache output:\ngot  %q\nwant %q", out, wantNoCache)
	}

	// withMsg & index handling (never throws for missing/out-of-range floors).
	msgCases, err := r.Render(strings.Join([]string{
		`<%- getvar('m_only', {withMsg: true}) %>`,
		`<%- String(getvar('m_only', {withMsg: false})) %>`,
		`<%- getvar('shared', {withMsg: false}) %>`,
		`<%- getvar('m_only', {withMsg: true, index: 1}) %>`,
		`<%- getvar('m_only', {withMsg: true, index: -1}) %>`,
		`<%- getvar('m_only', {withMsg: true, index: 0, defaults: 'other_floor'}) %>`,
		`<%- getvar('m_only', {withMsg: true, index: 99, defaults: 'oob'}) %>`,
		`<%- getvar('c_only', {withMsg: true, index: 0}) %>`,
		`<%- String(setvar('m_only', 'should_skip', {withMsg: true, index: 99})) %>`,
		`<%- String(setvar('m_only', 'should_skip2', {withMsg: true, index: 0})) %>`,
		`<%- getvar('m_only', {withMsg: true, noCache: true}) %>`,
	}, "|"))
	if err != nil {
		t.Fatalf("Render withMsg: %v", err)
	}
	wantWithMsg := "mv|undefined|from_c|mv|mv|other_floor|oob|cv|undefined|undefined|mv"
	if msgCases != wantWithMsg {
		t.Fatalf("withMsg output:\ngot  %q\nwant %q", msgCases, wantWithMsg)
	}
}

func TestBuiltinGetQR(t *testing.T) {
	qr := map[string]string{
		"SetA:Greet":  "/echo hi",
		"SetB::Wave":  "/echo wave",
		"SetC/Jump":   "/echo jump",
		"SetD.Run":    "/echo run",
		"OnlyLabel":   "/echo label",
		"SingleEntry": "/echo single",
	}
	r, err := NewRenderer(Env{QuickReplies: qr})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}
	// Mutating original map does not affect renderer copy.
	qr["SetA:Greet"] = "mutated"

	cases := []struct {
		name string
		tpl  string
		want string
	}{
		{"colon_key", `<%- getqr('SetA', 'Greet') %>`, "/echo hi"},
		{"alias_getQuickReply", `<%- getQuickReply('SetB', 'Wave') %>`, "/echo wave"},
		{"slash_key", `<%- getqr('SetC', 'Jump') %>`, "/echo jump"},
		{"dot_key", `<%- getqr('SetD', 'Run') %>`, "/echo run"},
		{"fallback_label", `<%- getqr('AnySet', 'OnlyLabel') %>`, "/echo label"},
		{"single_arg", `<%- getqr('SingleEntry') %>`, "/echo single"},
		{"missing_returns_empty", `<%- JSON.stringify(getqr('NoSet', 'NoLabel')) %>`, `""`},
		{"data_found", `<%- JSON.stringify(getQuickReplyData('SetA', 'Greet')) %>`, `{"label":"Greet","message":"/echo hi"}`},
		{"data_missing_null", `<%- String(getQuickReplyData('NoSet', 'NoLabel')) %>`, "null"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := r.Render(tc.tpl)
			if err != nil {
				t.Fatalf("Render(%s): %v", tc.tpl, err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuiltinExecuteAndSetVariableSchema(t *testing.T) {
	var called []string
	execFn := func(cmd string) (string, error) {
		called = append(called, cmd)
		return "ran:" + cmd, nil
	}

	cases := []struct {
		name      string
		env       Env
		locals    map[string]any
		tpl       string
		want      string
		wantCalls int
	}{
		{
			name:      "generate_sync",
			env:       Env{RunType: "generate", ExecuteFn: execFn},
			tpl:       `<%- execute('/echo hello') %>`,
			want:      "ran:/echo hello",
			wantCalls: 1,
		},
		{
			name:      "generate_await",
			env:       Env{RunType: "generate", ExecuteFn: execFn},
			tpl:       `<%- await execute('/echo async') %>`,
			want:      "ran:/echo async",
			wantCalls: 1,
		},
		{
			name:      "render_disabled",
			env:       Env{RunType: "render", ExecuteFn: execFn},
			tpl:       `<%- JSON.stringify(execute('/echo blocked')) %>`,
			want:      `""`,
			wantCalls: 0,
		},
		{
			name:      "locals_render_override_disabled",
			env:       Env{RunType: "generate", ExecuteFn: execFn},
			locals:    map[string]any{"runType": "render"},
			tpl:       `<%- JSON.stringify(execute('/echo blocked2')) %>`,
			want:      `""`,
			wantCalls: 0,
		},
		{
			name:      "nil_execute_fn",
			env:       Env{RunType: "generate"},
			tpl:       `<%- JSON.stringify(execute('/echo noop')) %>`,
			want:      `""`,
			wantCalls: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			called = nil
			r, err := NewRenderer(tc.env)
			if err != nil {
				t.Fatalf("NewRenderer: %v", err)
			}
			got, err := r.RenderWithLocals(tc.tpl, tc.locals)
			if err != nil {
				t.Fatalf("RenderWithLocals: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if len(called) != tc.wantCalls {
				t.Fatalf("ExecuteFn called %d times (%v), want %d", len(called), called, tc.wantCalls)
			}
		})
	}

	// setVariableSchema saves schema, returns object/true, and never throws on null or circular objects.
	r, err := NewRenderer(Env{})
	if err != nil {
		t.Fatalf("NewRenderer schema: %v", err)
	}
	schemaOut, err := r.Render(`<% var ret = setVariableSchema({type: 'object', properties: {hp: {type: 'number'}}}); %><%- ret.type %>|<%- ret.properties.hp.type %>`)
	if err != nil || schemaOut != "object|number" {
		t.Fatalf("setVariableSchema got %q err=%v", schemaOut, err)
	}
	schemaMap, ok := r.VariableSchema().(map[string]any)
	if !ok || schemaMap["type"] != "object" {
		t.Fatalf("unexpected saved VariableSchema: %#v", r.VariableSchema())
	}
	clearOut, err := r.Render(`<% var c = {}; c.self = c; var r1 = setVariableSchema(c); var r2 = setVariableSchema(null); %><%- typeof r1 %>|<%- r2 %>`)
	if err != nil || clearOut != "object|true" {
		t.Fatalf("setVariableSchema edge cases got %q err=%v", clearOut, err)
	}
	if r.VariableSchema() != nil {
		t.Fatalf("expected nil VariableSchema after clearing, got %#v", r.VariableSchema())
	}
}
