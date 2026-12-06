package ejs

import (
	"errors"
	"slices"
	"strconv"
	"strings"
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

func TestSetvarNotPersistentAndUndefinedError(t *testing.T) {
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

	// Fresh renderer sees original unmutated values.
	r2, err := NewRenderer(Env{Message: origMsg, Chat: origChat})
	if err != nil {
		t.Fatalf("NewRenderer 2: %v", err)
	}
	out2, err := r2.Render(`<%= getvar("score") %>`)
	if err != nil {
		t.Fatalf("Render r2: %v", err)
	}
	if out2 != "10" {
		t.Fatalf("expected unpersisted original value 10, got %q", out2)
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

func TestPTVariablesMergeScopesAndSetvarEphemeral(t *testing.T) {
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

	// setvar, incvar, decvar, delvar, insvar mutate only this renderer's copy.
	mutOut, err := r1.Render(`<% setvar('tmp', 10); setvar('tmp', 99, 'nx'); incvar('tmp', 5); decvar('tmp', 2); setvar('list', ['x']); insvar('list', 'y'); delvar('list', 0); %><%- getvar('tmp') %>|<%- variables.tmp %>|<%- JSON.stringify(getvar('list')) %>`)
	if err != nil {
		t.Fatalf("Render mutations: %v", err)
	}
	if mutOut != `13|13|["y"]` {
		t.Fatalf("unexpected mutation output: %q", mutOut)
	}

	// Fresh renderer sees none of the ephemeral mutations.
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

	// Unimplemented PT function raises ReferenceError containing its name and increments ErrorCount.
	_, err = r.Render(`<%- getpreset('x') %>`)
	if err == nil || !strings.Contains(err.Error(), "getpreset") || r.ErrorCount() == 0 {
		t.Fatalf("expected ReferenceError mentioning getpreset, got err=%v errCount=%d", err, r.ErrorCount())
	}
}
