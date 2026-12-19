package prompt

import (
	"slices"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/model"
)

func TestPTRuntimeMultiBookGetWI(t *testing.T) {
	r, err := ejs.NewRenderer(ejs.Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	books := map[uint64]string{
		1: "书A",
		2: "书B",
	}
	lore := []model.LoreEntry{
		{ID: 10, LorebookID: 1, Title: "条目", Content: "来自书A的内容", Enabled: true, Zone: "search"},
		{ID: 20, LorebookID: 2, Title: "条目", Content: "来自书B的内容", Enabled: true, Zone: "search"},
		{ID: 21, LorebookID: 2, Title: "独有条目", Content: "只在书B", Enabled: true, Zone: "search"},
	}

	rt := NewPTRuntime(r, books, lore, StaticMacros{})
	rt.RunPreload()

	gotB, err := r.Render(`<%- await getwi("书B", "条目") %>`)
	if err != nil {
		t.Fatalf("render getwi 书B: %v", err)
	}
	if gotB != "来自书B的内容" {
		t.Fatalf("getwi('书B', '条目') = %q, want %q", gotB, "来自书B的内容")
	}

	gotMissing, err := r.Render(`<%- await getwi("书A", "独有条目") %>`)
	if err != nil {
		t.Fatalf("render getwi missing: %v", err)
	}
	if gotMissing != "" {
		t.Fatalf("expected empty when entry not in 书A, got %q", gotMissing)
	}

	gotAny, err := r.Render(`<%- await getwi("", "独有条目") %>`)
	if err != nil {
		t.Fatalf("render getwi any: %v", err)
	}
	if gotAny != "只在书B" {
		t.Fatalf("getwi('', '独有条目') = %q, want %q", gotAny, "只在书B")
	}
}

func TestTailInjectPromptsNoDuplicateForPulledKey(t *testing.T) {
	r, err := ejs.NewRenderer(ejs.Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}
	rt := NewPTRuntime(r, nil, nil, StaticMacros{})

	out, err := r.Render(`<%
		injectPrompt('pulled_key', 'PULLED_TEXT', 10, 0, 'u1');
		injectPrompt('auto_key', 'AUTO_TEXT', 20, 0, 'u2');
		var hasPulled = hasPromptsInjected('pulled_key');
		var hasAuto = hasPromptsInjected('auto_key');
		var pulledText = getPromptsInjected('pulled_key');
		print(hasPulled, '|', hasAuto, '|', pulledText);
	%>`)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if out != "true|true|PULLED_TEXT" {
		t.Fatalf("unexpected render output: %q", out)
	}

	tail := rt.TailInjectPrompts()
	if !slices.Equal(tail, []string{"AUTO_TEXT"}) {
		t.Fatalf("TailInjectPrompts = %v, want [AUTO_TEXT]", tail)
	}
}

func TestGetWINestedCurrentBookInference(t *testing.T) {
	r, err := ejs.NewRenderer(ejs.Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	books := map[uint64]string{
		1: "书A",
		2: "书B",
	}
	lore := []model.LoreEntry{
		{ID: 1, LorebookID: 1, Title: "Shared", Content: "FROM_A", Enabled: true, Zone: "search"},
		{ID: 2, LorebookID: 2, Title: "Shared", Content: "FROM_B", Enabled: true, Zone: "search"},
		{ID: 3, LorebookID: 2, Title: "OnlyB", Content: "ONLY_B", Enabled: true, Zone: "search"},
		{
			ID:         4,
			LorebookID: 2,
			Title:      "RootB",
			Content:    `<%- await getwi('', 'Shared') %>|<%- await getwi('', 'OnlyB') %>`,
			Enabled:    true,
			Zone:       "search",
			HasEJS:     true,
		},
	}

	rt := NewPTRuntime(r, books, lore, StaticMacros{})
	rt.RunPreload()

	got, err := r.Render(`<%- await getwi('书B', 'RootB') %>`)
	if err != nil {
		t.Fatalf("Render nested getwi: %v", err)
	}
	if got != "FROM_B|ONLY_B" {
		t.Fatalf("nested getwi = %q, want FROM_B|ONLY_B", got)
	}
}

func TestActiveWIForceAndWorldInfoDataHelpers(t *testing.T) {
	r, err := ejs.NewRenderer(ejs.Env{
		UserName: "Alice",
	})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	depth := 3
	prob := 75
	logic := 3
	books := map[uint64]string{
		1: "BookOne",
		2: "BookTwo",
	}
	lore := []model.LoreEntry{
		{
			ID:            101,
			LorebookID:    1,
			SourceUID:     7,
			Title:         "DisabledEntry",
			Content:       "raw <%= 1+1 %>",
			Keys:          []string{"alpha"},
			SecondaryKeys: []string{"beta"},
			Enabled:       false,
			Constant:      false,
			Order:         42,
			Position:      4,
			Zone:          "search",
			STConfig: &model.LoreSTConfig{
				Depth:          &depth,
				Probability:    &prob,
				SelectiveLogic: &logic,
			},
		},
		{
			ID:         102,
			LorebookID: 1,
			SourceUID:  8,
			Title:      "DontActivateEntry",
			Content:    "@@dont_activate\nnever activate",
			Enabled:    false,
			Order:      50,
			Zone:       "search",
		},
		{
			ID:         103,
			LorebookID: 2,
			SourceUID:  9,
			Title:      "EnabledB2",
			Content:    "b2 content",
			Enabled:    true,
			Order:      60,
			Zone:       "search",
		},
	}

	rt := NewPTRuntime(r, books, lore, StaticMacros{User: "Alice"})
	rt.SetPreset([]model.PresetEntry{
		{Identifier: "p_macro", Name: "Preset Macro", Content: "HI_{{user}}_<%- 2+3 %>", Enabled: true, HasEJS: true},
	})

	out, err := r.Render(strings.Join([]string{
		`<%- String(await activewi('DisabledEntry')) %>`,
		`<%- String(await activewi('DisabledEntry', false)) %>`,
		`<%- (await activewi('DisabledEntry', true)).comment %>`,
		`<%- String(await activewi('DontActivateEntry', true)) %>`,
		`<% var d = getWorldInfoData('BookOne', 7); print(d.uid, ':', d.disable, ':', d.content, ':', d.depth, ':', d.probability, ':', d.selectiveLogic, ':', d.order, ':', d.position); %>`,
		`<%- String(getWorldInfoData('NoSuch')) %>`,
		`<%- getWorldInfoActivatedData().map(function(e){return e.comment;}).join(',') %>`,
		`<%- getEnabledWorldInfoEntries().map(function(e){return e.comment;}).join(',') %>`,
		`<%- getEnabledWorldInfoEntries('BookOne').length %>`,
		`<%- getpreset('p_macro') %>`,
	}, "|"))
	if err != nil {
		t.Fatalf("Render activewi/data helpers: %v", err)
	}
	want := `null|null|DisabledEntry|null|7:true:raw <%= 1+1 %>:3:75:3:42:4|null|DisabledEntry|EnabledB2|0|HI_Alice_5`
	if out != want {
		t.Fatalf("activewi/data helpers:\ngot  %q\nwant %q", out, want)
	}
}

func TestBuildForwardsMacroWritesToRenderer(t *testing.T) {
	ch := &model.Character{Name: "Alice"}
	preset := []model.PresetEntry{
		{ID: 1, Identifier: "set_m", Name: "SetMacro", Content: "{{setvar::mode::hard}}{{setglobalvar::theme::dark}}", Enabled: true, Order: 0, Zone: "before"},
		{ID: 2, Identifier: "chatHistory", Name: "Chat History", Enabled: true, Marker: true, Order: 1, Zone: "before"},
		{ID: 3, Identifier: "ejs_1", Name: "EJS1", Content: `<% setvar('mode', 'override', 'chat'); %>M1`, Enabled: true, Order: 2, Zone: "after", HasEJS: true},
		{ID: 4, Identifier: "ejs_2", Name: "EJS2", Content: `MODE=<%- getvar('mode', 'chat') %>`, Enabled: true, Order: 3, Zone: "after", HasEJS: true},
	}

	r, err := ejs.NewRenderer(ejs.Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	built, err := Build(Input{
		Character: ch,
		Preset:    preset,
		Branch:    []model.Message{{Role: "user", Content: "go"}},
		Renderer:  r,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !strings.Contains(built.Tail, "MODE=override") {
		t.Fatalf("expected macro sync not to clobber EJS override, tail:\n%s", built.Tail)
	}

	d := r.DirtyVars()
	if !d.ChatDirty || !d.GlobalDirty {
		t.Fatalf("expected ChatDirty and GlobalDirty true, got %+v", d)
	}
	if d.Chat["mode"] != "override" {
		t.Fatalf("expected dirty chat mode=override, got %+v", d.Chat)
	}
	if d.Global["theme"] != "dark" {
		t.Fatalf("expected dirty global theme=dark, got %+v", d.Global)
	}
}

func TestPTRuntimeActivateWIByKeywordsAndSelectEntries(t *testing.T) {
	books := map[uint64]string{
		1: "ChatBookA",
		2: "ChatBookB",
	}
	lore := []model.LoreEntry{
		{ID: 10, SourceUID: 100, LorebookID: 1, Title: "Dragon", Keys: []string{"dragon"}, Content: "Fire breather", Enabled: true, Zone: "search", Order: 20},
		{ID: 11, SourceUID: 101, LorebookID: 2, Title: "Knight", Keys: []string{"/knight\\b/i"}, Content: "Armored hero", Enabled: true, Zone: "search", Order: 10},
		{ID: 12, SourceUID: 102, LorebookID: 1, Title: "Secret", Keys: []string{"dragon"}, Content: "Hidden", Enabled: true, Zone: "search", Order: 5},
		{ID: 13, SourceUID: 103, LorebookID: 1, Title: "Inverted", Keys: []string{"rune"}, Content: "@@invert_enabled\nRune lore", Enabled: false, Zone: "search", Order: 15},
		{ID: 14, SourceUID: 104, LorebookID: 1, Title: "RenderOnly", Keys: []string{"dragon"}, Content: "@@render_before\n<div>no</div>", Enabled: true, Zone: "search", Order: 1},
	}
	// Mark Secret as @@dont_activate.
	lore[2].Content = "@@dont_activate\nHidden"

	r, err := ejs.NewRenderer(ejs.Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}
	rt := NewPTRuntime(r, books, lore, StaticMacros{})

	// Unsupported ST options (selectiveLogic, scanDepth, probability, includeGlobal) must be safely ignored.
	out, err := r.Render(`<%
		var hits = activateWorldInfoByKeywords("A KNIGHT faces a dragon rune", {
			selectiveLogic: 3,
			scanDepth: 99,
			probability: 1,
			includeGlobal: true
		});
		var names = hits.map(function(e) { return e.comment; });
		var picked = selectActivatedEntries(
			[
				{ comment: "Dragon" },
				{ uid: 9999, comment: "ExternalGlobalBookEntry" },
				{ comment: "RenderOnly" }
			],
			{ triggers: ["normal"], budget: 10, limit: 2 }
		).map(function(e) { return e.comment; });
		var bookOnly = activateWorldInfoByKeywords("dragon knight", { book: "ChatBookB" }).map(function(e) { return e.comment; });
	%><%- names.join(',') %>|<%- picked.join(',') %>|<%- bookOnly.join(',') %>`)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "Knight,Inverted,Dragon|Dragon|Knight"
	if out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
	if !rt.IsActivated(10) || !rt.IsActivated(11) || !rt.IsActivated(13) || rt.IsActivated(12) || rt.IsActivated(14) {
		t.Fatalf("unexpected activated IDs: %v", rt.ActivatedIDs())
	}
}

func TestPTRuntimeActivateRegexStagesDepthSticky(t *testing.T) {
	r, err := ejs.NewRenderer(ejs.Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}
	rt := NewPTRuntime(r, nil, nil, StaticMacros{})
	if _, err := r.Render(`<%
		activateRegex(/alpha/g, "TAIL_A", { stage: "generate", order: 1, sticky: 3, uuid: "r_gen" });
		activateRegex(/beta/g, "MSG_B", { stage: "message", depth: 0, order: 2, sticky: 2, uuid: "r_msg" });
		activateRegex(/gamma/g, "HTML_G", { stage: "html", depth: { min: 1, max: 2 }, order: 3, uuid: "r_html" });
		activateRegex(/delta/g, "BASIC_D", { stage: "basic", order: 4, uuid: "r_basic" });
	%>`); err != nil {
		t.Fatalf("Render: %v", err)
	}

	infos := rt.TempRegexes()
	if len(infos) != 4 {
		t.Fatalf("expected 4 temp regexes, got %d", len(infos))
	}
	if infos[0].Stage != "generate" || infos[0].Sticky != 3 {
		t.Fatalf("unexpected gen regex info: %+v", infos[0])
	}
	if infos[1].Stage != "message" || infos[1].Sticky != 2 || infos[1].MinDepth == nil || *infos[1].MinDepth != 0 {
		t.Fatalf("unexpected msg regex info: %+v", infos[1])
	}

	if got := rt.ApplyTailRegexes("alpha beta gamma delta"); got != "TAIL_A beta gamma BASIC_D" {
		t.Fatalf("ApplyTailRegexes = %q", got)
	}
	if got := rt.ApplyRenderRegexes("alpha beta gamma delta", 0); got != "alpha MSG_B gamma BASIC_D" {
		t.Fatalf("ApplyRenderRegexes(depth=0) = %q", got)
	}
	if got := rt.ApplyRenderRegexes("alpha beta gamma delta", 1); got != "alpha beta HTML_G BASIC_D" {
		t.Fatalf("ApplyRenderRegexes(depth=1) = %q", got)
	}
	if got := rt.ApplyRenderRegexes("alpha beta gamma delta", 3); got != "alpha beta gamma BASIC_D" {
		t.Fatalf("ApplyRenderRegexes(depth=3) = %q", got)
	}
}
