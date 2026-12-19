package macro

import (
	"encoding/binary"
	"encoding/json"
	"hash/fnv"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/ailelix/AgenTavern/internal/state"
)

func seqRNG(vals ...int) func(int) int {
	i := 0
	return func(n int) int {
		if n <= 1 {
			return 0
		}
		v := vals[i%len(vals)]
		i++
		if v < 0 {
			v = -v
		}
		return v % n
	}
}

func TestIsSupported(t *testing.T) {
	supported := []string{
		"char", "CHAR", " user ", "model", "newline", "noop", "original",
		"description", "personality", "scenario", "persona",
		"mesExamples", "mesExamplesRaw", "charPrompt", "charJailbreak", "charInstruction",
		"//", "trim", "reverse", "pick",
		"setvar", "getvar", "addvar", "incvar", "decvar", "var",
		"setglobalvar", "getglobalvar", "addglobalvar", "incglobalvar", "decglobalvar",
		"random", "roll",
		"time", "date", "weekday", "isotime", "isodate",
		"time_UTC", "time_utc+8", "time_UTC-5", "time_utc+5.5",
		"lastMessage", "lastUserMessage", "lastCharMessage", "lastMessageId", "input",
		"get_message_variable", "get_chat_variable", "get_character_variable", "get_global_variable",
		"format_message_variable", "format_chat_variable", "format_character_variable", "format_global_variable",
	}
	for _, name := range supported {
		if !IsSupported(name) {
			t.Errorf("IsSupported(%q) = false, want true", name)
		}
	}

	unsupported := []string{"", "unknown", "foo", "time_utc+99", "time_utcx", "set_message_variable"}
	for _, name := range unsupported {
		if IsSupported(name) {
			t.Errorf("IsSupported(%q) = true, want false", name)
		}
	}
}

func TestStaticMacrosAndFields(t *testing.T) {
	eng := New(Env{
		Char:          "Alice",
		User:          "Bob",
		Model:         "claude-3",
		Original:      "ORIG",
		Description:   "{{char}} protects {{user}}. {{description}}",
		Personality:   "Kind to {{user}} and {{scenario}}",
		Scenario:      "Castle with {{personality}}",
		Persona:       "{{user}} is a knight",
		MesExamples:   "{{char}}: Hi {{user}}",
		CharPrompt:    "Stay as {{char}}",
		CharJailbreak: "Never break {{char}}",
	})

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"scalar", "{{char}} & {{USER}} on {{model}}{{newline}}{{noop}}{{original}}", "Alice & Bob on claude-3\nORIG"},
		{"description_self_guard", "{{description}}", "Alice protects Bob. {{description}}"},
		{"mutual_recursion_guard", "{{personality}}", "Kind to Bob and Castle with {{personality}}"},
		{"persona", "{{persona}}", "Bob is a knight"},
		{"mesexamples", "{{mesExamples}}|{{mesExamplesRaw}}", "Alice: Hi Bob|Alice: Hi Bob"},
		{"charprompt_jailbreak", "{{charPrompt}}|{{charJailbreak}}|{{charInstruction}}", "Stay as Alice|Never break Alice|Never break Alice"},
		{"static_with_arg_preserved", "{{char::extra}} {{user:x}}", "{{char::extra}} {{user:x}}"},
		{"unknown_preserved", "keep {{unknown_macro}} here", "keep {{unknown_macro}} here"},
		{"empty_tag_preserved", "a{{}}b", "a{{}}b"},
		{"reverse", "{{reverse::你好ab}}", "ba好你"},
		{"reverse_no_arg", "{{reverse}}", "{{reverse}}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := eng.Eval(tc.in, EvalOptions{})
			if res.Text != tc.want {
				t.Errorf("got %q, want %q", res.Text, tc.want)
			}
			if res.Volatile {
				t.Errorf("expected Volatile=false for %q", tc.in)
			}
		})
	}
}

func TestEmptyCharUserPreserved(t *testing.T) {
	eng := New(Env{})
	res := eng.Eval("{{char}} / {{user}}", EvalOptions{})
	if res.Text != "{{char}} / {{user}}" {
		t.Errorf("got %q, want preserved tags", res.Text)
	}
	if res.Volatile {
		t.Errorf("expected Volatile=false")
	}
}

func TestCommentsAndTrimAndEscapesAndEJS(t *testing.T) {
	eng := New(Env{Char: "Alice", User: "Bob"})

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"simple_comment", "a{{// hidden}}b", "ab"},
		{"multiline_nested_comment", "a{{// line1\ncontains {{user}} and {{setvar::x::1}}\nline3}}b", "ab"},
		{"comment_with_space", "a{{  // spaced}}b", "ab"},
		{"unclosed_comment_kept", "a{{// unclosed {{x}} end", "a{{// unclosed {{x}} end"},
		{"trim_spaces", "hello   {{trim}}   world", "helloworld"},
		{"trim_newlines", "line1\n  {{trim}}\n\tline2", "line1line2"},
		{"trim_after_setvar", "A\n{{setvar::k::v}}\n{{trim}}\nB", "AB"},
		{"trim_before_noop", "A  {{trim}}{{noop}}  B", "AB"},
		{"escaped_braces_in_text", `literal \{{user\}} and \{{char}}`, `literal {{user}} and {{char}}`},
		{"escaped_braces_in_setvar", `{{setvar::lit::\{{user\}}}}[{{getvar::lit}}]`, `[{{user}}]`},
		{"skip_ejs_block", `<% const x = "{{user}}"; %>{{char}}`, `<% const x = "{{user}}"; %>Alice`},
		{"skip_ejs_with_escaped_percent", `<%%= {{user}} %>`, `<%%= Bob %>`},
		{"unclosed_braces", "foo {{ bar", "foo {{ bar"},
		{"unclosed_outer_with_inner", "foo {{ {{user}}", "foo {{ Bob"},
		{"unmatched_close", "foo }} bar", "foo }} bar"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := eng.Eval(tc.in, EvalOptions{})
			if res.Text != tc.want {
				t.Errorf("got %q, want %q", res.Text, tc.want)
			}
			if res.Volatile {
				t.Errorf("expected Volatile=false for %q", tc.in)
			}
		})
	}
	if _, leaked := eng.LocalVars()["x"]; leaked {
		t.Errorf("commented setvar should not execute")
	}
}

func TestLocalAndGlobalVars(t *testing.T) {
	eng := New(Env{
		User: "Bob",
		Vars: Vars{
			Global: map[string]any{
				"preset_global": "G0",
				"nested":        map[string]any{"count": 10},
			},
			Message: map[string]any{
				"stat_data": map[string]any{"hp": 80},
			},
		},
	})

	// Nested setvar with {{user}}, multi-line value containing "::", and colon in var name.
	res := eng.Eval("{{setvar::greeting::你好 {{user}}}}{{setvar::mod:cot::line1\nA::B::C}}", EvalOptions{})
	if res.Text != "" || res.Volatile {
		t.Fatalf("unexpected setvar result: %+v", res)
	}
	if got := eng.Eval("{{getvar::greeting}}|{{getvar::mod:cot}}", EvalOptions{}); got.Text != "你好 Bob|line1\nA::B::C" || got.Volatile {
		t.Fatalf("unexpected getvar result: %+v", got)
	}

	// Nested setvar reading another local var.
	res = eng.Eval("{{setvar::alias::{{getvar::greeting}}}}{{getvar::alias}}", EvalOptions{})
	if res.Text != "你好 Bob" || res.Volatile {
		t.Fatalf("nested setvar/getvar failed: %+v", res)
	}

	// setvar with empty value still defines the local var (so getvar stays Volatile=false).
	res = eng.Eval("{{setvar::empty::}}[{{getvar::empty}}]", EvalOptions{})
	if res.Text != "[]" || res.Volatile {
		t.Fatalf("empty setvar failed: %+v", res)
	}

	// var two-arg sets, one-arg gets.
	res = eng.Eval("{{var::v1::hi}}{{var::v1}}", EvalOptions{})
	if res.Text != "hi" || res.Volatile {
		t.Fatalf("var macro failed: %+v", res)
	}

	// Arithmetic: addvar, incvar, decvar.
	res = eng.Eval("{{setvar::n::5}}{{addvar::n::3}}{{incvar::n}},{{decvar::n}},{{addvar::n::1.5}}{{getvar::n}}", EvalOptions{})
	if res.Text != "9,8,9.5" || res.Volatile {
		t.Fatalf("numeric var ops failed: %+v", res)
	}
	res = eng.Eval("{{addvar::str::foo}}{{addvar::str::bar}}{{getvar::str}}", EvalOptions{})
	if res.Text != "foobar" || res.Volatile {
		t.Fatalf("string addvar failed: %+v", res)
	}
	res = eng.Eval("{{incvar::fresh}},{{decvar::fresh2}}", EvalOptions{})
	if res.Text != "1,-1" || res.Volatile {
		t.Fatalf("fresh inc/dec failed: %+v", res)
	}

	// Global vars stay Volatile=false.
	res = eng.Eval("{{getglobalvar::preset_global}}|{{incglobalvar::nested.count}}|{{setglobalvar::gx::ok}}{{addglobalvar::gx::!}}{{getglobalvar::gx}}|{{decglobalvar::gnum}}", EvalOptions{})
	if res.Text != "G0|11|ok!|-1" || res.Volatile {
		t.Fatalf("global var ops failed: %+v", res)
	}

	// LocalVars & GlobalVars return copies.
	lv := eng.LocalVars()
	if lv["greeting"] != "你好 Bob" || lv["n"] != "9.5" {
		t.Fatalf("unexpected LocalVars: %v", lv)
	}
	lv["greeting"] = "mutated"
	if eng.Eval("{{getvar::greeting}}", EvalOptions{}).Text != "你好 Bob" {
		t.Fatalf("LocalVars copy was not isolated")
	}
	gv := eng.GlobalVars()
	if gv["gx"] != "ok!" || gv["nested.count"] != "11" {
		t.Fatalf("unexpected GlobalVars: %v", gv)
	}

	// Fallback to external env.Vars marks Volatile=true!
	res = eng.Eval("HP={{getvar::stat_data.hp}}", EvalOptions{})
	if res.Text != "HP=80" || !res.Volatile {
		t.Fatalf("external getvar fallback failed: %+v", res)
	}
	res = eng.Eval("MISSING={{getvar::does_not_exist}}", EvalOptions{})
	if res.Text != "MISSING=" || !res.Volatile {
		t.Fatalf("missing getvar should mark Volatile=true: %+v", res)
	}
}

func TestPickMatchesEJS(t *testing.T) {
	const chatID uint64 = 123456789
	items := []string{"alpha", "beta", "gamma", "delta"}
	source := "preset:42"

	// Recompute expected index using ejs.go's exact FNV-1a + PCG formula.
	expectPick := func(idx int) string {
		h := fnv.New64a()
		var buf [8]byte
		binary.LittleEndian.PutUint64(buf[:], chatID)
		_, _ = h.Write(buf[:])
		_, _ = h.Write([]byte(source + "#0"))
		rng := rand.New(rand.NewPCG(h.Sum64(), 0x9e3779b97f4a7c15))
		_ = idx
		return items[rng.IntN(len(items))]
	}

	eng := New(Env{ChatID: chatID})
	r1 := eng.Eval("{{pick::alpha::beta::gamma::delta}}", EvalOptions{Source: source})
	r2 := eng.Eval("{{pick:alpha, beta, gamma, delta}}", EvalOptions{Source: source})
	want := expectPick(0)
	if r1.Text != want || r2.Text != want {
		t.Errorf("pick mismatch: r1=%q r2=%q want=%q", r1.Text, r2.Text, want)
	}
	if r1.Volatile || r2.Volatile {
		t.Errorf("pick must have Volatile=false")
	}

	// Single item pick.
	rSingle := eng.Eval("{{pick::only}}", EvalOptions{Source: source})
	if rSingle.Text != "only" || rSingle.Volatile {
		t.Errorf("single pick: %+v", rSingle)
	}
}

func TestRandomAndRoll(t *testing.T) {
	eng := New(Env{RandInt: seqRNG(1, 0, 4, 2, 5)})

	r := eng.Eval("{{random::a::b::c}}", EvalOptions{})
	if r.Text != "b" || !r.Volatile {
		t.Errorf("random :: got %+v", r)
	}
	r = eng.Eval(`{{random:one\,two, three}}`, EvalOptions{})
	if r.Text != "one,two" || !r.Volatile {
		t.Errorf("random comma escape got %+v", r)
	}
	r = eng.Eval(`{{random::x\::y::z}}`, EvalOptions{})
	if r.Text != "x::y" || !r.Volatile {
		t.Errorf("random double-colon escape got %+v", r)
	}
	r = eng.Eval("{{random::solo}}", EvalOptions{})
	if r.Text != "solo" || !r.Volatile {
		t.Errorf("random solo got %+v", r)
	}

	// roll consumes seq[3]=2 (+1=3) and seq[4]=5 (+1=6) => 3+6+3 = 12
	rRoll := eng.Eval("{{roll::2d6+3}}", EvalOptions{})
	if rRoll.Text != "12" || !rRoll.Volatile {
		t.Errorf("roll got %+v, want 12 (volatile=true)", rRoll)
	}

	// Space-delimited roll.
	eng2 := New(Env{RandInt: seqRNG(0)})
	if got := eng2.Eval("{{roll 1d20+5}}", EvalOptions{}); got.Text != "6" || !got.Volatile {
		t.Errorf("roll space form got %+v, want 6", got)
	}

	// Invalid roll preserved verbatim.
	if got := eng2.Eval("{{roll::not_a_die}}", EvalOptions{}); got.Text != "{{roll::not_a_die}}" || got.Volatile {
		t.Errorf("invalid roll got %+v", got)
	}
}

func TestTimeAndMessageMacros(t *testing.T) {
	now := time.Date(2026, 12, 19, 14, 30, 45, 0, time.UTC)
	eng := New(Env{
		Now: now,
		Messages: []Message{
			{Role: "user", Content: "u1"},
			{Role: "assistant", Content: "a1"},
			{Role: "user", Content: "u2"},
		},
	})

	cases := []struct {
		in   string
		want string
	}{
		{"{{time}}", "14:30"},
		{"{{date}}", "2026年12月19日"},
		{"{{weekday}}", "星期六"},
		{"{{isotime}}", "14:30:45"},
		{"{{isodate}}", "2026-12-19"},
		{"{{time_UTC}}", "14:30"},
		{"{{time_UTC+8}}", "22:30"},
		{"{{time_UTC-5}}", "09:30"},
		{"{{time_UTC::+8}}", "22:30"},
		{"{{time_UTC+5.5}}", "20:00"},
		{"{{lastMessage}}", "u2"},
		{"{{lastUserMessage}}", "u2"},
		{"{{lastCharMessage}}", "a1"},
		{"{{lastMessageId}}", "2"},
		{"{{input}}", "u2"},
	}
	for _, tc := range cases {
		res := eng.Eval(tc.in, EvalOptions{})
		if res.Text != tc.want || !res.Volatile {
			t.Errorf("%s -> got %+v, want %q (volatile=true)", tc.in, res, tc.want)
		}
	}

	// Explicit Input overrides last user message; non-user tail leaves default input empty.
	engInput := New(Env{
		Input: "override",
		Messages: []Message{
			{Role: "assistant", Content: "hi"},
		},
	})
	if res := engInput.Eval("{{input}}|{{lastUserMessage}}|{{lastCharMessage}}", EvalOptions{}); res.Text != "override||hi" || !res.Volatile {
		t.Errorf("explicit input got %+v", res)
	}
	engNoUser := New(Env{
		Messages: []Message{{Role: "assistant", Content: "hi"}},
	})
	if res := engNoUser.Eval("{{input}}", EvalOptions{}); res.Text != "" || !res.Volatile {
		t.Errorf("assistant-tail input got %+v", res)
	}
}

func TestScopedVarsAndYAMLFormat(t *testing.T) {
	ov, err := state.ParseJSON([]byte(`{"hp":100,"items":["sword",{"name":"ring"}],"meta":{"ok":true,"note":"hi"}}`))
	if err != nil {
		t.Fatalf("parse json: %v", err)
	}
	eng := New(Env{
		Vars: Vars{
			Message: map[string]any{
				"stat_data": ov,
			},
			Chat: map[string]any{
				"arr":     []any{map[string]any{"x": json.Number("42")}},
				"dot.key": "literal",
			},
			Character: map[string]any{
				"role": "mage",
			},
			Global: map[string]any{
				"flag": false,
			},
		},
	})

	cases := []struct {
		in   string
		want string
	}{
		{"{{get_message_variable::stat_data.hp}}", "100"},
		{"{{get_message_variable::stat_data.items[0]}}", "sword"},
		{"{{get_message_variable::stat_data.items.1.name}}", "ring"},
		{"{{get_message_variable::stat_data.meta}}", `{"ok":true,"note":"hi"}`},
		{"{{get_chat_variable::arr[0].x}}", "42"},
		{"{{get_chat_variable::dot.key}}", "literal"},
		{"{{get_character_variable::role}}", "mage"},
		{"{{get_global_variable::flag}}", "false"},
		{"{{get_message_variable::missing.path}}", ""},
		{"{{format_message_variable::stat_data.meta}}", "ok: true\nnote: hi"},
		{"{{format_character_variable::role}}", "mage"},
		{"{{format_chat_variable::missing}}", ""},
	}
	for _, tc := range cases {
		res := eng.Eval(tc.in, EvalOptions{})
		if res.Text != tc.want || !res.Volatile {
			t.Errorf("%s -> got %+v, want %q (volatile=true)", tc.in, res, tc.want)
		}
	}
}

func TestStaticOnlyAndDynamicOnlyModes(t *testing.T) {
	now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	eng := New(Env{
		Char:    "Alice",
		User:    "Bob",
		ChatID:  7,
		Now:     now,
		RandInt: seqRNG(0),
	})

	// StaticOnly expands static macros, preserves random/pick/roll/time/vars/comment/trim.
	staticIn := "{{char}} {{user}} {{random::a::b}} {{pick::x::y}} {{roll::1d6}} {{time}} {{setvar::k::v}} {{getvar::k}} {{// c}}  {{trim}}  !"
	staticRes := eng.Eval(staticIn, EvalOptions{StaticOnly: true})
	wantStatic := "Alice Bob {{random::a::b}} {{pick::x::y}} {{roll::1d6}} {{time}} {{setvar::k::v}} {{getvar::k}} {{// c}}  {{trim}}  !"
	if staticRes.Text != wantStatic || staticRes.Volatile {
		t.Errorf("StaticOnly got %+v, want %q", staticRes, wantStatic)
	}
	if len(eng.LocalVars()) != 0 {
		t.Errorf("StaticOnly must not execute setvar, got %v", eng.LocalVars())
	}

	// DynamicOnly preserves char/user/fields, evaluates dynamic/pick/comments/trim/vars.
	dynIn := "{{char}} greets {{user}}! {{setvar::g::你好 {{user}}}}{{getvar::g}} {{random::hi::yo}} {{time}} {{// drop}}  {{trim}}  ."
	dynRes := eng.Eval(dynIn, EvalOptions{DynamicOnly: true, Source: "char:greeting"})
	wantDyn := "{{char}} greets {{user}}! 你好 {{user}} hi 09:00."
	if dynRes.Text != wantDyn || !dynRes.Volatile {
		t.Errorf("DynamicOnly got %+v, want %q (volatile=true)", dynRes, wantDyn)
	}

	// DynamicOnly with only pick/comment/trim/local var stays Volatile=false.
	dynStable := New(Env{Char: "Alice", User: "Bob", ChatID: 7})
	resStable := dynStable.Eval("{{char}} {{pick::only}} {{// note}}  {{trim}}  {{user}}", EvalOptions{DynamicOnly: true, Source: "char:greeting"})
	if resStable.Text != "{{char}} only{{user}}" || resStable.Volatile {
		t.Errorf("DynamicOnly stable got %+v", resStable)
	}
}

func TestDeepNestingGuard(t *testing.T) {
	deep := strings.Repeat("{{noop", 25) + strings.Repeat("}}", 25)
	eng := New(Env{})
	// Must terminate cleanly without panic or excessive growth.
	res := eng.Eval(deep, EvalOptions{})
	if res.Text == "" {
		t.Errorf("expected overflow braces to be preserved, got empty")
	}
}

func TestScan(t *testing.T) {
	text := strings.Join([]string{
		"{{char}}",
		"{{setvar::a::你好 {{user}} {{getvar::base}}}}",
		"{{// comment with {{unknown}} and {{setvar::skip::1}}}}",
		`<% const s = "{{ignored_in_ejs}}"; %>`,
		`\{{escaped_macro}}`,
		"{{time_UTC+8}}",
		"{{CustomMacro::arg}}",
	}, "\n")

	got := Scan(text)
	wantSet := map[string]bool{
		"char":        true,
		"user":        true,
		"getvar":      true,
		"setvar":      true,
		"time_utc+8":  true,
		"custommacro": true,
	}
	if len(got) != len(wantSet) {
		t.Fatalf("Scan got %v (len %d), want %v", got, len(got), wantSet)
	}
	for _, name := range got {
		if !wantSet[name] {
			t.Errorf("unexpected macro in Scan result: %q (all: %v)", name, got)
		}
		delete(wantSet, name)
	}
	if len(wantSet) > 0 {
		t.Errorf("missing macros in Scan result: %v (got %v)", wantSet, got)
	}
}

func TestVarWritesAndFlushMacros(t *testing.T) {
	eng := New(Env{
		Vars: Vars{
			Chat:   map[string]any{"pre_c": "old_c"},
			Global: map[string]any{"pre_g": "old_g", "num_g": "10"},
		},
	})

	out := eng.Eval(strings.Join([]string{
		`{{setvar::a::hello}}`,
		`{{addvar::a:: world}}`,
		`{{incvar::n}}`,
		`{{decvar::n}}`,
		`{{flushvar::pre_c}}`,
		`{{getvar::pre_c}}`,
		`{{setglobalvar::g::x}}`,
		`{{addglobalvar::g::y}}`,
		`{{incglobalvar::num_g}}`,
		`{{decglobalvar::num_g}}`,
		`{{flushglobalvar::pre_g}}`,
		`{{getglobalvar::pre_g}}`,
	}, "|"), EvalOptions{})

	if out.Text != "||1|0|||||11|10||" {
		t.Fatalf("eval output = %q, want %q", out.Text, "||1|0|||||11|10||")
	}

	writes := eng.VarWrites()
	want := []VarWrite{
		{Scope: "chat", Key: "a", Value: "hello"},
		{Scope: "chat", Key: "a", Value: "hello world"},
		{Scope: "chat", Key: "n", Value: "1"},
		{Scope: "chat", Key: "n", Value: "0"},
		{Scope: "chat", Key: "pre_c", Deleted: true},
		{Scope: "global", Key: "g", Value: "x"},
		{Scope: "global", Key: "g", Value: "xy"},
		{Scope: "global", Key: "num_g", Value: "11"},
		{Scope: "global", Key: "num_g", Value: "10"},
		{Scope: "global", Key: "pre_g", Deleted: true},
	}
	if len(writes) != len(want) {
		t.Fatalf("VarWrites len = %d, want %d: %+v", len(writes), len(want), writes)
	}
	for i := range want {
		if writes[i] != want[i] {
			t.Fatalf("VarWrites[%d] = %+v, want %+v", i, writes[i], want[i])
		}
	}
}
