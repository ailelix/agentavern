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
		"char", "CHAR", " user ", "model", "newline", "space", "noop", "original",
		"group", "groupNotMuted", "notChar", "charCreatorNotes", "charFirstMessage", "charVersion", "isMobile",
		"banned", "outlet", "hasExtension",
		"if", "IF", "#if", "else", "/if", "#/if",
		"description", "personality", "scenario", "persona",
		"mesExamples", "mesExamplesRaw", "charPrompt", "charJailbreak", "charInstruction",
		"//", "comment", "trim", "reverse", "pick",
		"setvar", "getvar", "addvar", "incvar", "decvar", "var", "flushvar", "hasvar", "deletevar",
		"setglobalvar", "getglobalvar", "addglobalvar", "incglobalvar", "decglobalvar", "flushglobalvar", "hasglobalvar", "deleteglobalvar",
		"xbgetvar", "xbgetvar_yaml", "xbgetvar_yaml_idx",
		".hp", ".stat_data.hp", "$theme",
		"random", "roll",
		"time", "date", "weekday", "isotime", "isodate", "idleDuration", "timeDiff", "datetimeformat",
		"time_UTC", "time_utc+8", "time_UTC-5", "time_utc+5.5",
		"lastMessage", "lastUserMessage", "lastCharMessage", "lastMessageId", "input",
		"lastSwipeId", "currentSwipeId", "firstIncludedMessageId", "firstDisplayedMessageId", "allChatRange",
		"maxPrompt", "maxContext", "maxResponse", "lastGenerationType",
		"get_message_variable", "get_chat_variable", "get_character_variable", "get_global_variable",
		"format_message_variable", "format_chat_variable", "format_character_variable", "format_global_variable",
	}
	for _, name := range supported {
		if !IsSupported(name) {
			t.Errorf("IsSupported(%q) = false, want true", name)
		}
	}

	unsupported := []string{"", "unknown", "foo", "time_utc+99", "time_utcx", "set_message_variable", ".", "$", ".5", "#unknown"}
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
	// incvar/decvar mutate and output counters -> Volatile=true (ADR-0003).
	res = eng.Eval("{{setvar::n::5}}{{addvar::n::3}}{{incvar::n}},{{decvar::n}},{{addvar::n::1.5}}{{getvar::n}}", EvalOptions{})
	if res.Text != "9,8,9.5" || !res.Volatile {
		t.Fatalf("numeric var ops failed: %+v", res)
	}
	// addvar on unset key reads external chat vars -> Volatile=true (ADR-0003).
	res = eng.Eval("{{addvar::str::foo}}{{addvar::str::bar}}{{getvar::str}}", EvalOptions{})
	if res.Text != "foobar" || !res.Volatile {
		t.Fatalf("string addvar failed: %+v", res)
	}
	res = eng.Eval("{{incvar::fresh}},{{decvar::fresh2}}", EvalOptions{})
	if res.Text != "1,-1" || !res.Volatile {
		t.Fatalf("fresh inc/dec failed: %+v", res)
	}

	// Global vars MUST mark Volatile=true (ADR-0003).
	res = eng.Eval("{{getglobalvar::preset_global}}|{{incglobalvar::nested.count}}|{{setglobalvar::gx::ok}}{{addglobalvar::gx::!}}{{getglobalvar::gx}}|{{decglobalvar::gnum}}", EvalOptions{})
	if res.Text != "G0|11|ok!|-1" || !res.Volatile {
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

func TestConditionalIfBlocks(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	t.Run("truthy_falsy_and_comparisons", func(t *testing.T) {
		eng := New(Env{
			Char: "Alice",
			Now:  now,
			Vars: Vars{
				Chat:   map[string]any{"hp": 80, "name": "Alice", "flag": false},
				Global: map[string]any{"mode": "hard"},
			},
		})
		cases := []struct {
			name     string
			in       string
			want     string
			volatile bool
		}{
			{"empty_cond", "{{if::}}Y{{else}}N{{/if}}", "N", false},
			{"false_literal", "{{if false}}Y{{else}}N{{/if}}", "N", false},
			{"FALSE_upper", "{{IF FALSE}}Y{{ELSE}}N{{/IF}}", "N", false},
			{"zero_literal", "{{if 0}}Y{{else}}N{{/if}}", "N", false},
			{"null_literal", "{{if null}}Y{{else}}N{{/if}}", "N", false},
			{"undefined_literal", "{{if undefined}}Y{{else}}N{{/if}}", "N", false},
			{"true_literal", "{{if true}}Y{{else}}N{{/if}}", "Y", false},
			{"one_literal", "{{if 1}}Y{{else}}N{{/if}}", "Y", false},
			{"nonempty_literal", "{{if hello}}Y{{else}}N{{/if}}", "Y", false},
			{"eq_numeric", "{{if 1 == 1.0}}Y{{else}}N{{/if}}", "Y", false},
			{"eq_string_macro", "{{if {{char}} == Alice}}Y{{else}}N{{/if}}", "Y", false},
			{"neq_string_quoted", `{{if "a" != "b"}}Y{{else}}N{{/if}}`, "Y", false},
			{"gt_numeric", "{{if 10 > 2}}Y{{else}}N{{/if}}", "Y", false},
			{"lt_numeric", "{{if 2 < 10}}Y{{else}}N{{/if}}", "Y", false},
			{"gte_numeric", "{{if 5 >= 5}}Y{{else}}N{{/if}}", "Y", false},
			{"lte_numeric", "{{if 4 <= 5}}Y{{else}}N{{/if}}", "Y", false},
			{"float_dot_literal", "{{if .5 > 0}}Y{{else}}N{{/if}}", "Y", false},
			{"nested_if", "{{if true}}{{if false}}A{{else}}B{{/if}}{{else}}C{{/if}}", "B", false},
			{"untaken_dynamic_branch_stays_static", "{{if false}}{{time}}{{else}}static{{/if}}", "static", false},
			{"taken_dynamic_branch_is_volatile", "{{if true}}{{time}}{{else}}static{{/if}}", "10:00", true},
			{"dynamic_cond_getvar", "{{if {{getvar::hp}} > 50}}healthy{{else}}hurt{{/if}}", "healthy", true},
			{"dynamic_cond_local_shorthand", "{{if .hp >= 80}}full{{else}}low{{/if}}", "full", true},
			{"dynamic_cond_local_shorthand_falsy", "{{if .flag}}on{{else}}off{{/if}}", "off", true},
			{"dynamic_cond_global_shorthand", "{{if $mode == hard}}HARD{{else}}EASY{{/if}}", "HARD", true},
			{"dynamic_cond_braced_shorthand", "{{if {{.name}} == Alice}}HI{{else}}BYE{{/if}}", "HI", true},
			{"dynamic_cond_hasvar", "{{if {{hasvar::hp}}}}yes{{else}}no{{/if}}", "yes", true},
			{"empty_then", "{{if true}}{{else}}N{{/if}}", "", false},
			{"empty_else", "{{if false}}Y{{else}}{{/if}}", "", false},
			{"unclosed_if_preserved", "a{{if true}}b", "a{{if true}}b", false},
			{"multiline_strip_true", "A\n{{if true}}\nB\n{{/if}}\nC", "A\nB\nC", false},
			{"multiline_strip_false_empty", "A\n{{if false}}\nB\n{{/if}}\nC", "A\nC", false},
			{"multiline_strip_else", "A\n{{if false}}\nno\n{{else}}\nyes\n{{/if}}\nC", "A\nyes\nC", false},
			{"hash_preserve_true", "A\n{{#if true}}\nB\n{{/if}}\nC", "A\n\nB\n\nC", false},
			{"hash_preserve_false", "A\n{{#if false}}\nB\n{{/if}}\nC", "A\n\nC", false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				res := eng.Eval(tc.in, EvalOptions{})
				if res.Text != tc.want || res.Volatile != tc.volatile {
					t.Errorf("Eval(%q) = %+v, want text=%q volatile=%v", tc.in, res, tc.want, tc.volatile)
				}
			})
		}
	})

	t.Run("lazy_branch_evaluation_no_side_effects", func(t *testing.T) {
		eng := New(Env{})
		res := eng.Eval("{{if false}}{{setvar::skip1::1}}{{incvar::skip2}}{{setglobalvar::skip3::1}}{{else}}{{setvar::ran::yes}}ok{{/if}}|{{if true}}hit{{else}}{{setvar::skip4::1}}{{/if}}|{{if true}}{{if false}}{{setvar::skip5::1}}{{else}}deep{{/if}}{{else}}{{setvar::skip6::1}}{{/if}}", EvalOptions{})
		if res.Text != "ok|hit|deep" {
			t.Fatalf("got %q, want %q", res.Text, "ok|hit|deep")
		}
		lv := eng.LocalVars()
		if lv["ran"] != "yes" || len(lv) != 1 {
			t.Fatalf("unexpected LocalVars (untaken branch executed?): %v", lv)
		}
		if len(eng.GlobalVars()) != 0 {
			t.Fatalf("unexpected GlobalVars (untaken branch executed?): %v", eng.GlobalVars())
		}
	})

	t.Run("static_only_and_dynamic_only", func(t *testing.T) {
		eng := New(Env{Char: "Alice"})
		stIn := "{{char}} {{if true}}{{setvar::x::1}}Y{{else}}N{{/if}}"
		stRes := eng.Eval(stIn, EvalOptions{StaticOnly: true})
		if stRes.Text != "Alice {{if true}}{{setvar::x::1}}Y{{else}}N{{/if}}" || stRes.Volatile {
			t.Errorf("StaticOnly got %+v", stRes)
		}
		if len(eng.LocalVars()) != 0 {
			t.Errorf("StaticOnly must not evaluate if branch, got %v", eng.LocalVars())
		}
		dynRes := eng.Eval("{{if true}}{{char}}!{{/if}}", EvalOptions{DynamicOnly: true})
		if dynRes.Text != "{{char}}!" || dynRes.Volatile {
			t.Errorf("DynamicOnly got %+v", dynRes)
		}
	})

	t.Run("hash_flag_non_if_macro", func(t *testing.T) {
		eng := New(Env{Char: "Alice"})
		res := eng.Eval("A\n{{#setvar::k::v}}\n{{#char}}\nB", EvalOptions{})
		if res.Text != "A\n\nAlice\nB" || res.Volatile {
			t.Errorf("hash flag non-if got %+v", res)
		}
		if eng.LocalVars()["k"] != "v" {
			t.Errorf("expected k=v in LocalVars, got %v", eng.LocalVars())
		}
	})
}

func TestVarShorthandAndCommentsAndSpace(t *testing.T) {
	eng := New(Env{
		Vars: Vars{
			Chat:   map[string]any{"Mood": "happy", "nested": map[string]any{"lv": 3}},
			Global: map[string]any{"UserTheme": "dark", "shared": "G"},
		},
		ChatVarsRaw: map[string]any{"rawOnly": "R1"},
	})

	// Shorthands always mark Volatile=true, even for local/global overlays set on Engine.
	if res := eng.Eval("{{setvar::LocalX::42}}{{.LocalX}}|{{.Mood}}|{{.nested.lv}}|{{.rawOnly}}|{{.UserTheme}}", EvalOptions{}); res.Text != "42|happy|3|R1|" || !res.Volatile {
		t.Errorf("local shorthand got %+v, want '42|happy|3|R1|' (volatile=true)", res)
	}
	if res := eng.Eval("{{setglobalvar::GlobalX::ok}}{{$GlobalX}}|{{$UserTheme}}|{{$Mood}}", EvalOptions{}); res.Text != "ok|dark|" || !res.Volatile {
		t.Errorf("global shorthand got %+v, want 'ok|dark|' (volatile=true)", res)
	}
	// Deleted via deletevar / deleteglobalvar.
	if res := eng.Eval("{{deletevar::Mood}}{{.Mood}}|{{deleteglobalvar::UserTheme}}{{$UserTheme}}", EvalOptions{}); res.Text != "|" || !res.Volatile {
		t.Errorf("deleted shorthand got %+v, want '|' (volatile=true)", res)
	}

	// Comments, space, and comment side-effect suppression.
	eng2 := New(Env{Char: "Alice"})
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"comment_macro", "a{{comment::hidden {{setvar::leaked::1}} end}}b", "ab"},
		{"comment_space_form", "a{{comment hidden note}}b", "ab"},
		{"comment_preserves_commentary", "{{commentary}}", "{{commentary}}"},
		{"space_single", "a{{space}}b", "a b"},
		{"space_count_colons", "a{{space::4}}b", "a    b"},
		{"space_count_space", "a{{space 3}}b", "a   b"},
		{"space_zero", "a{{space::0}}b", "ab"},
		{"space_invalid_neg", "a{{space::-1}}b", "a{{space::-1}}b"},
		{"space_invalid_text", "a{{space::abc}}b", "a{{space::abc}}b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := eng2.Eval(tc.in, EvalOptions{})
			if res.Text != tc.want || res.Volatile {
				t.Errorf("got %+v, want %q (volatile=false)", res, tc.want)
			}
		})
	}
	if _, leaked := eng2.LocalVars()["leaked"]; leaked {
		t.Errorf("comment:: setvar should not execute")
	}
	if res := eng2.Eval("{{comment::keep me}}", EvalOptions{StaticOnly: true}); res.Text != "{{comment::keep me}}" || res.Volatile {
		t.Errorf("StaticOnly comment:: got %+v", res)
	}
}

func TestNewStaticBuiltins(t *testing.T) {
	eng := New(Env{
		Char:                "Alice",
		User:                "Bob",
		Group:               "Alice, Carol",
		GroupNotMuted:       "Alice",
		NotChar:             "Bob, Carol",
		CharCreatorNotes:    "Made for {{char}}",
		CharFirstMessage:    "Hello {{user}}!",
		CharVersion:         "2.1.0",
		Original:            "BASE_PROMPT",
		IsMobile:            true,
		InstalledExtensions: map[string]bool{"LittleWhiteBox": true, "DisabledExt": false},
	})

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"original", "{{original}}", "BASE_PROMPT"},
		{"group", "{{group}}", "Alice, Carol"},
		{"groupNotMuted", "{{groupNotMuted}}", "Alice"},
		{"notChar", "{{notChar}}", "Bob, Carol"},
		{"charCreatorNotes", "{{charCreatorNotes}}", "Made for Alice"},
		{"charFirstMessage", "{{charFirstMessage}}", "Hello Bob!"},
		{"charVersion", "{{charVersion}}", "2.1.0"},
		{"isMobile_true", "{{isMobile}}", "true"},
		{"hasExtension_exact", "{{hasExtension::LittleWhiteBox}}", "true"},
		{"hasExtension_case_insensitive", "{{hasExtension::littlewhitebox}}", "true"},
		{"hasExtension_disabled", "{{hasExtension::DisabledExt}}", "false"},
		{"hasExtension_missing", "{{hasExtension::NonExistent}}", "false"},
		{"banned_empty", "{{banned}}", ""},
		{"banned_arg", "{{banned::spoiler}}", ""},
		{"outlet_arg", "{{outlet::my_outlet}}", ""},
		{"outlet_empty", "{{outlet}}", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := eng.Eval(tc.in, EvalOptions{})
			if res.Text != tc.want {
				t.Errorf("%s -> got %q, want %q", tc.in, res.Text, tc.want)
			}
			if res.Volatile {
				t.Errorf("%s -> expected Volatile=false", tc.in)
			}
		})
	}

	engDesktop := New(Env{IsMobile: false})
	if res := engDesktop.Eval("{{isMobile}}", EvalOptions{}); res.Text != "false" || res.Volatile {
		t.Errorf("isMobile=false got %+v", res)
	}
}

func TestNewDynamicBuiltinsAndVolatileFlags(t *testing.T) {
	now := time.Date(2026, 12, 19, 14, 5, 9, 0, time.UTC)
	ov, err := state.ParseJSON([]byte(`{"hp":120,"items":["sword",{"name":"ring","qty":2}],"meta":{"ok":true}}`))
	if err != nil {
		t.Fatalf("parse json: %v", err)
	}
	eng := New(Env{
		Now:                     now,
		LastMessageTime:         now.Add(-(2*time.Hour + 15*time.Minute)),
		Messages:                []Message{{Role: "user", Content: "hi"}, {Role: "assistant", Content: "yo"}, {Role: "user", Content: "next"}},
		MaxPrompt:               8192,
		MaxContext:              32768,
		MaxResponse:             1024,
		LastSwipeID:             3,
		CurrentSwipeID:          1,
		FirstIncludedMessageID:  2,
		FirstDisplayedMessageID: 0,
		LastGenerationType:      "normal",
		Vars: Vars{
			Chat:   map[string]any{"chatOnly": "c1", "fallback": "from_chat"},
			Global: map[string]any{"globOnly": "g1"},
		},
		ChatVarsRaw: map[string]any{
			"stat": ov,
			"list": []any{"alpha", "beta"},
		},
	})

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"idleDuration", "{{idleDuration}}", "2h 15m"},
		{"timeDiff_iso", "{{timeDiff::2026-12-19T10:00:00Z::2026-12-19T12:30:00Z}}", "2h 30m"},
		{"timeDiff_reversed", "{{timeDiff::2026-12-21T10:00:00Z::2026-12-19T06:00:00Z}}", "2d 4h"},
		{"timeDiff_unix_sec", "{{timeDiff::1700000000::1700000045}}", "45s"},
		{"timeDiff_unix_ms", "{{timeDiff::1700000000000::1700000300000}}", "5m"},
		{"datetimeformat_full", "{{datetimeformat::YYYY-MM-DD HH:mm:ss}}", "2026-12-19 14:05:09"},
		{"datetimeformat_12h_ampm", "{{datetimeformat::hh:mm A [UTC]Z}}", "02:05 PM UTC+00:00"},
		{"datetimeformat_weekday_month", "{{datetimeformat::dddd, MMMM D, YYYY}}", "Saturday, December 19, 2026"},
		{"lastGenerationType", "{{lastGenerationType}}", "normal"},
		{"currentSwipeId", "{{currentSwipeId}}", "1"},
		{"lastSwipeId", "{{lastSwipeId}}", "3"},
		{"firstIncludedMessageId", "{{firstIncludedMessageId}}", "2"},
		{"firstDisplayedMessageId", "{{firstDisplayedMessageId}}", "0"},
		{"allChatRange", "{{allChatRange}}", "0-2"},
		{"maxPrompt", "{{maxPrompt}}", "8192"},
		{"maxContext", "{{maxContext}}", "32768"},
		{"maxResponse", "{{maxResponse}}", "1024"},
		{"hasvar_chat_true", "{{hasvar::chatOnly}}", "true"},
		{"hasvar_raw_true", "{{hasvar::stat.hp}}", "true"},
		{"hasvar_global_false", "{{hasvar::globOnly}}", "false"},
		{"hasvar_missing_false", "{{hasvar::nope}}", "false"},
		{"hasglobalvar_true", "{{hasglobalvar::globOnly}}", "true"},
		{"hasglobalvar_chat_false", "{{hasglobalvar::chatOnly}}", "false"},
		{"xbgetvar_scalar", "{{xbgetvar::stat.hp}}", "120"},
		{"xbgetvar_nested_bracket", "{{xbgetvar::stat.items[1].name}}", "ring"},
		{"xbgetvar_object_json", "{{xbgetvar::stat.meta}}", `{"ok":true}`},
		{"xbgetvar_array_json", "{{xbgetvar::list}}", `["alpha","beta"]`},
		{"xbgetvar_fallback_chat", "{{xbgetvar::fallback}}", "from_chat"},
		{"xbgetvar_missing", "{{xbgetvar::no.such.path}}", ""},
		{"xbgetvar_yaml", "{{xbgetvar_yaml::stat.meta}}", "ok: true"},
		{"shorthand_local", "{{.chatOnly}}", "c1"},
		{"shorthand_global", "{{$globOnly}}", "g1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := eng.Eval(tc.in, EvalOptions{})
			if res.Text != tc.want {
				t.Errorf("%s -> got %q, want %q", tc.in, res.Text, tc.want)
			}
			if !res.Volatile {
				t.Errorf("%s -> MUST have Volatile=true (ADR-0003)", tc.in)
			}
		})
	}

	// xbgetvar_yaml_idx must emit # [0] and # [1] array index comments and set Volatile=true.
	idxRes := eng.Eval("{{xbgetvar_yaml_idx::stat.items}}", EvalOptions{})
	if !idxRes.Volatile {
		t.Errorf("xbgetvar_yaml_idx MUST have Volatile=true")
	}
	if !strings.Contains(idxRes.Text, "# [0]") || !strings.Contains(idxRes.Text, "# [1]") || !strings.Contains(idxRes.Text, "sword") || !strings.Contains(idxRes.Text, "name: ring") {
		t.Errorf("xbgetvar_yaml_idx unexpected output:\n%s", idxRes.Text)
	}

	// deletevar / deleteglobalvar mark Volatile=true and record deletions.
	delRes := eng.Eval("{{deletevar::chatOnly}}{{hasvar::chatOnly}}|{{deleteglobalvar::globOnly}}{{hasglobalvar::globOnly}}", EvalOptions{})
	if delRes.Text != "false|false" || !delRes.Volatile {
		t.Errorf("deletevar/deleteglobalvar got %+v, want 'false|false' (volatile=true)", delRes)
	}
	delWrites := eng.VarWrites()
	if len(delWrites) != 2 || delWrites[0] != (VarWrite{Scope: "chat", Key: "chatOnly", Deleted: true}) || delWrites[1] != (VarWrite{Scope: "global", Key: "globOnly", Deleted: true}) {
		t.Errorf("unexpected VarWrites after deletevar/deleteglobalvar: %+v", delWrites)
	}

	// Isolated Volatile check for deletevar and deleteglobalvar individually.
	if r := New(Env{}).Eval("{{deletevar::x}}", EvalOptions{}); !r.Volatile {
		t.Errorf("deletevar MUST set Volatile=true")
	}
	if r := New(Env{}).Eval("{{deleteglobalvar::x}}", EvalOptions{}); !r.Volatile {
		t.Errorf("deleteglobalvar MUST set Volatile=true")
	}

	// Edge cases: empty Messages allChatRange, zero LastMessageTime idleDuration.
	emptyEng := New(Env{Now: now})
	if r := emptyEng.Eval("{{allChatRange}}", EvalOptions{}); r.Text != "" || !r.Volatile {
		t.Errorf("empty allChatRange got %+v", r)
	}
	if r := emptyEng.Eval("{{idleDuration}}", EvalOptions{}); r.Text != "" || !r.Volatile {
		t.Errorf("zero idleDuration got %+v", r)
	}
	// xbgetvar sees local overlay written via setvar.
	localEng := New(Env{ChatVarsRaw: map[string]any{"k": "old"}})
	if r := localEng.Eval("{{setvar::k::new}}{{xbgetvar::k}}", EvalOptions{}); r.Text != "new" || !r.Volatile {
		t.Errorf("xbgetvar local overlay got %+v", r)
	}
}

func TestADR0003VarVolatility(t *testing.T) {
	now := time.Date(2026, 12, 20, 7, 0, 0, 0, time.UTC)
	baseEnv := func() Env {
		return Env{
			Now: now,
			Vars: Vars{
				Chat:   map[string]any{"turn": "3", "chatKey": "c"},
				Global: map[string]any{"mode": "hard", "gcount": "10"},
			},
		}
	}

	// Each of these macros must individually set Volatile=true.
	volatileMacros := []struct {
		name string
		in   string
		want string
	}{
		{"getglobalvar", "{{getglobalvar::mode}}", "hard"},
		{"incglobalvar", "{{incglobalvar::gcount}}", "11"},
		{"decglobalvar", "{{decglobalvar::gcount}}", "9"},
		{"setglobalvar", "{{setglobalvar::gx::v}}", ""},
		{"addglobalvar", "{{addglobalvar::gcount::2}}", ""},
		{"flushglobalvar", "{{flushglobalvar::mode}}", ""},
		{"incvar", "{{incvar::turn}}", "4"},
		{"decvar", "{{decvar::turn}}", "2"},
		{"incvar_fresh", "{{incvar::newc}}", "1"},
		{"decvar_fresh", "{{decvar::newc}}", "-1"},
		{"addvar_unset_reads_chat", "{{addvar::turn::5}}", ""},
		{"flushvar", "{{flushvar::chatKey}}", ""},
		{"getvar_external", "{{getvar::chatKey}}", "c"},
	}
	for _, tc := range volatileMacros {
		t.Run(tc.name, func(t *testing.T) {
			res := New(baseEnv()).Eval(tc.in, EvalOptions{})
			if res.Text != tc.want || !res.Volatile {
				t.Errorf("Eval(%q) = %+v, want text=%q volatile=true", tc.in, res, tc.want)
			}
		})
	}

	// Pure preset setvar -> getvar stays non-volatile across Eval calls.
	t.Run("pure_preset_local_stays_static", func(t *testing.T) {
		eng := New(baseEnv())
		if r := eng.Eval("{{setvar::pov::first}}", EvalOptions{}); r.Text != "" || r.Volatile {
			t.Fatalf("setvar static got %+v", r)
		}
		if r := eng.Eval("{{addvar::pov::_person}}", EvalOptions{}); r.Text != "" || r.Volatile {
			t.Fatalf("addvar on clean local got %+v", r)
		}
		if r := eng.Eval("{{getvar::pov}}", EvalOptions{}); r.Text != "first_person" || r.Volatile {
			t.Fatalf("getvar clean local got %+v", r)
		}
	})

	// Local var written from a dynamic macro stays tainted across Eval calls; clean overwrite clears taint.
	t.Run("tainted_local_propagates_and_clears", func(t *testing.T) {
		eng := New(baseEnv())
		if r := eng.Eval("{{setvar::t::{{time}}}}", EvalOptions{}); !r.Volatile {
			t.Fatalf("dynamic setvar must be volatile: %+v", r)
		}
		if r := eng.Eval("{{getvar::t}}", EvalOptions{}); r.Text != "07:00" || !r.Volatile {
			t.Fatalf("getvar of dynamically set local must be volatile: %+v", r)
		}
		if r := eng.Eval("{{addvar::t::!}}", EvalOptions{}); !r.Volatile {
			t.Fatalf("addvar on tainted local must stay volatile: %+v", r)
		}
		if r := eng.Eval("{{getvar::t}}", EvalOptions{}); r.Text != "07:00!" || !r.Volatile {
			t.Fatalf("getvar after tainted addvar must stay volatile: %+v", r)
		}
		if r := eng.Eval("{{setvar::t::static}}", EvalOptions{}); r.Volatile {
			t.Fatalf("clean overwrite should be non-volatile: %+v", r)
		}
		if r := eng.Eval("{{getvar::t}}", EvalOptions{}); r.Text != "static" || r.Volatile {
			t.Fatalf("getvar after clean overwrite should be non-volatile: %+v", r)
		}
	})

	// Flushed local var read via getvar must be volatile.
	t.Run("flushed_local_getvar_volatile", func(t *testing.T) {
		eng := New(baseEnv())
		if r := eng.Eval("{{setvar::tmp::val}}{{flushvar::tmp}}", EvalOptions{}); !r.Volatile {
			t.Fatalf("flushvar must be volatile: %+v", r)
		}
		if r := eng.Eval("{{getvar::tmp}}", EvalOptions{}); r.Text != "" || !r.Volatile {
			t.Fatalf("getvar of flushed local must be volatile: %+v", r)
		}
	})

	// Local var mutated by incvar/decvar stays tainted for later getvar.
	t.Run("incvar_taints_subsequent_getvar", func(t *testing.T) {
		eng := New(baseEnv())
		if r := eng.Eval("{{setvar::cnt::1}}", EvalOptions{}); r.Volatile {
			t.Fatalf("clean setvar got %+v", r)
		}
		if r := eng.Eval("{{incvar::cnt}}", EvalOptions{}); r.Text != "2" || !r.Volatile {
			t.Fatalf("incvar got %+v", r)
		}
		if r := eng.Eval("{{getvar::cnt}}", EvalOptions{}); r.Text != "2" || !r.Volatile {
			t.Fatalf("getvar after incvar must be volatile: %+v", r)
		}
	})
}

func TestERAMacros(t *testing.T) {
	eng := New(Env{
		Vars: Vars{
			Message: map[string]any{
				"stat_data": map[string]any{
					"player": map[string]any{"hp": 100, "name": "Alex", "alive": true},
					"items":  []any{"sword", "shield"},
					"a.b":    map[string]any{"c": 1},
				},
			},
		},
	})
	cases := []struct {
		in   string
		want string
	}{
		{`{{ERA:player.hp}}`, `100`},
		{`{{ERA:player.name}}`, `Alex`},
		{`{{ERA:player.alive}}`, `true`},
		{`{{ERA:items[0]}}`, `sword`},
		{`{{ era : player }}`, `{"alive":true,"hp":100,"name":"Alex"}`},
		{`{{ERA-withmeta:player.hp}}`, `100`},
		{`{{ERA:$ALLDATA}}`, `{"a.b":{"c":1},"items":["sword","shield"],"player":{"alive":true,"hp":100,"name":"Alex"}}`},
		{`{{ERA:missing.path}}`, ``},
		{`{{ERA:a.b.c}}`, `1`},
		{`{{ERA-schema}}`, ``},
		{`{{ERA-issues}}`, ``},
		{`{{ERA-tools}}`, ``},
		{`{{ERA-toolResults}}`, ``},
		{`{{ERA-exprFns}}`, ``},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			res := eng.Eval(tc.in, EvalOptions{})
			if res.Text != tc.want {
				t.Fatalf("Eval(%q).Text = %q, want %q", tc.in, res.Text, tc.want)
			}
			if !res.Volatile {
				t.Fatalf("Eval(%q).Volatile = false, want true", tc.in)
			}
		})
	}
}
