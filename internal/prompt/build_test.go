package prompt_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/assets"
	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/importer/st"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
)

func importCleanSamplesForTest(t *testing.T) (*model.Character, []model.PresetEntry, []model.LoreEntry, []model.RegexScript) {
	t.Helper()
	ctx := context.Background()

	dsn := filepath.Join(t.TempDir(), "prompt.db")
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

	st := store.New(db)
	as, err := assets.New(filepath.Join(t.TempDir(), "assets"))
	if err != nil {
		t.Fatalf("assets.New: %v", err)
	}
	im := importer.New(st, as, slog.New(slog.NewTextHandler(io.Discard, nil)))

	cardBytes, err := os.ReadFile(filepath.Join("..", "importer", "testdata", "mvu_card.json"))
	if err != nil {
		t.Fatalf("read mvu_card.json: %v", err)
	}
	cardRes, err := im.ImportFile(ctx, "mvu_card.json", cardBytes)
	if err != nil {
		t.Fatalf("import mvu_card.json: %v", err)
	}

	presetBytes, err := os.ReadFile(filepath.Join("..", "importer", "testdata", "preset.json"))
	if err != nil {
		t.Fatalf("read preset.json: %v", err)
	}
	presetRes, err := im.ImportFile(ctx, "preset.json", presetBytes)
	if err != nil {
		t.Fatalf("import preset.json: %v", err)
	}

	ch, err := st.GetCharacter(ctx, cardRes.ID)
	if err != nil {
		t.Fatalf("GetCharacter: %v", err)
	}
	presetEntries, err := st.ListPresetEntries(ctx, presetRes.ID)
	if err != nil {
		t.Fatalf("ListPresetEntries: %v", err)
	}
	var loreEntries []model.LoreEntry
	if ch.LorebookID != nil {
		loreEntries, err = st.ListLoreEntries(ctx, *ch.LorebookID)
		if err != nil {
			t.Fatalf("ListLoreEntries: %v", err)
		}
	}
	globalRx, _ := st.ListRegexScripts(ctx, "global", 0)
	presetRx, _ := st.ListRegexScripts(ctx, "preset", presetRes.ID)
	charRx, _ := st.ListRegexScripts(ctx, "character", ch.ID)
	var allRx []model.RegexScript
	allRx = append(allRx, globalRx...)
	allRx = append(allRx, presetRx...)
	allRx = append(allRx, charRx...)

	return ch, presetEntries, loreEntries, allRx
}

func TestBuildOrderingInvariant(t *testing.T) {
	ch, presetEntries, loreEntries, allRx := importCleanSamplesForTest(t)

	toolEventsJSON, err := json.Marshal(llm.ToolEvents{
		Steps: []llm.ToolStep{{
			Calls: []llm.ToolCall{{
				ID:    "kw_2_1",
				Name:  "lore_read",
				Input: json.RawMessage(`{"id":1}`),
			}},
			Results: []llm.ToolResult{{
				CallID: "kw_2_1",
				Name:   "lore_read",
				Output: "Library lore entry.",
			}},
		}},
	})
	if err != nil {
		t.Fatalf("marshal ToolEvents: %v", err)
	}

	branch1 := []model.Message{
		{Role: "assistant", Content: model.LongText(ch.FirstMes)},
		{Role: "user", Content: "Turn 1 user"},
		{Role: "assistant", Content: "Turn 1 assistant", ToolEvents: model.LongText(toolEventsJSON)},
		{Role: "user", Content: "Turn 2 user"},
	}
	built1, err := prompt.Build(prompt.Input{
		Character: ch,
		Persona:   &model.Persona{Name: "Tester", Description: "A curious reader."},
		Preset:    presetEntries,
		Lore:      loreEntries,
		Regex:     allRx,
		Branch:    branch1,
	})
	if err != nil {
		t.Fatalf("Build 1: %v", err)
	}

	branch2 := append(append([]model.Message(nil), branch1...),
		model.Message{Role: "assistant", Content: "Turn 2 assistant"},
		model.Message{Role: "user", Content: "Turn 3 user"},
	)
	built2, err := prompt.Build(prompt.Input{
		Character: ch,
		Persona:   &model.Persona{Name: "Tester", Description: "A curious reader."},
		Preset:    presetEntries,
		Lore:      loreEntries,
		Regex:     allRx,
		Branch:    branch2,
	})
	if err != nil {
		t.Fatalf("Build 2: %v", err)
	}

	if built1.Prefix == "" || built1.Prefix != built2.Prefix {
		t.Fatalf("Prefix changed between turns:\n1: %q\n2: %q", built1.Prefix, built2.Prefix)
	}
	if built1.Tail == "" {
		t.Fatalf("expected non-empty Tail")
	}

	// Every message in built1 except the last must appear verbatim in the same order in built2.
	if len(built2.Request.Messages) <= len(built1.Request.Messages) {
		t.Fatalf("expected built2 to have more messages than built1")
	}
	for i := 0; i < len(built1.Request.Messages)-1; i++ {
		if !reflect.DeepEqual(built1.Request.Messages[i], built2.Request.Messages[i]) {
			t.Fatalf("message[%d] drifted between turns:\n1: %+v\n2: %+v",
				i, built1.Request.Messages[i], built2.Request.Messages[i])
		}
	}

	// Verify ToolEvents expanded immediately before "Turn 1 assistant" prose.
	var proseIdx int = -1
	for i, m := range built1.Request.Messages {
		if m.Role == "assistant" && len(m.Parts) == 1 && m.Parts[0].Text == "Turn 1 assistant" {
			proseIdx = i
			break
		}
	}
	if proseIdx < 2 {
		t.Fatalf("expected expanded ToolEvents before Turn 1 assistant prose, got proseIdx=%d", proseIdx)
	}
	callMsg := built1.Request.Messages[proseIdx-2]
	resMsg := built1.Request.Messages[proseIdx-1]
	if callMsg.Role != "assistant" || len(callMsg.Parts) != 1 || callMsg.Parts[0].ToolCall == nil || callMsg.Parts[0].ToolCall.ID != "kw_2_1" {
		t.Fatalf("expected tool_call message at proseIdx-2, got %+v", callMsg)
	}
	if resMsg.Role != "tool" || len(resMsg.Parts) != 1 || resMsg.Parts[0].ToolResult == nil || resMsg.Parts[0].ToolResult.CallID != "kw_2_1" {
		t.Fatalf("expected tool_result message at proseIdx-1, got %+v", resMsg)
	}

	// ④ must appear only on the final user message.
	for i, m := range built2.Request.Messages {
		if i < len(built2.Request.Messages)-1 {
			if len(m.Parts) > 1 && m.Role != "system" {
				t.Fatalf("unexpected extra part on non-last message %d", i)
			}
			for _, p := range m.Parts {
				if strings.Contains(p.Text, built2.Tail) {
					t.Fatalf("tail leaked into message %d", i)
				}
			}
		} else {
			if len(m.Parts) != 2 || !m.Parts[0].CacheBreak || m.Parts[1].CacheBreak || m.Parts[1].Text != built2.Tail {
				t.Fatalf("unexpected final user parts: %+v", m.Parts)
			}
		}
	}
}

func TestBuildMarkerPlacement(t *testing.T) {
	ch := &model.Character{
		Name:        "Alice",
		Description: "CHAR_DESC",
	}
	preset := []model.PresetEntry{
		{Identifier: "a", Name: "A", Content: "ENTRY_A", Enabled: true, Order: 0, Zone: "before"},
		{Identifier: "charDescription", Enabled: true, Marker: true, Order: 1, Zone: "before"},
		{Identifier: "b", Name: "B", Content: "ENTRY_B", Enabled: true, Order: 2, Zone: "before"},
		{Identifier: "chatHistory", Enabled: true, Marker: true, Order: 3, Zone: "before"},
		{Identifier: "c", Name: "C", Content: "ENTRY_C", Enabled: true, Order: 4, Zone: "after"},
	}

	built, err := prompt.Build(prompt.Input{
		Character: ch,
		Preset:    preset,
		Branch:    []model.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	idxA := strings.Index(built.Prefix, "ENTRY_A")
	idxDesc := strings.Index(built.Prefix, "CHAR_DESC")
	idxB := strings.Index(built.Prefix, "ENTRY_B")
	if idxA < 0 || idxDesc < 0 || idxB < 0 || !(idxA < idxDesc && idxDesc < idxB) {
		t.Fatalf("unexpected ① order in Prefix:\n%s", built.Prefix)
	}
	if strings.Contains(built.Prefix, "ENTRY_C") {
		t.Fatalf("ENTRY_C leaked into Prefix")
	}
	if !strings.HasPrefix(built.Tail, "ENTRY_C\n\n") || !strings.Contains(built.Tail, "不需要搜索历史") {
		t.Fatalf("Tail = %q, want ENTRY_C followed by history range note", built.Tail)
	}
}

func TestBuildSkipsEJSInPrefix(t *testing.T) {
	ch := &model.Character{
		Name:        "Alice",
		Description: "Has EJS <% if (true) { %>secret<% } %>",
		Personality: "Gentle",
	}
	lore := []model.LoreEntry{
		{Title: "ejs-lore", Content: "EJS_LORE_HIDDEN", Constant: true, Enabled: true, Zone: "prefix", Position: 0, HasEJS: true},
		{Title: "plain-lore", Content: "PLAIN_LORE_VISIBLE", Constant: true, Enabled: true, Zone: "prefix", Position: 0},
	}
	preset := []model.PresetEntry{
		{Identifier: "ejs-p", Name: "EJS", Content: "EJS_PRESET_HIDDEN", Enabled: true, Order: 0, Zone: "before", HasEJS: true},
		{Identifier: "charDescription", Enabled: true, Marker: true, Order: 1, Zone: "before"},
		{Identifier: "charPersonality", Enabled: true, Marker: true, Order: 2, Zone: "before"},
		{Identifier: "worldInfoBefore", Enabled: true, Marker: true, Order: 3, Zone: "before"},
		{Identifier: "chatHistory", Enabled: true, Marker: true, Order: 4, Zone: "before"},
	}

	built, err := prompt.Build(prompt.Input{
		Character: ch,
		Preset:    preset,
		Lore:      lore,
		Branch:    []model.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	for _, forbidden := range []string{"Has EJS", "EJS_LORE_HIDDEN", "EJS_PRESET_HIDDEN"} {
		if strings.Contains(built.Prefix, forbidden) {
			t.Fatalf("forbidden EJS content %q appeared in Prefix:\n%s", forbidden, built.Prefix)
		}
	}
	if !strings.Contains(built.Prefix, "Gentle") || !strings.Contains(built.Prefix, "PLAIN_LORE_VISIBLE") {
		t.Fatalf("expected non-EJS content in Prefix:\n%s", built.Prefix)
	}
}

func TestBuildStartNewChatWhenGreetingFirst(t *testing.T) {
	ch := &model.Character{Name: "Alice"}
	built, err := prompt.Build(prompt.Input{
		Character: ch,
		Branch: []model.Message{
			{Role: "assistant", Content: "Hello {{user}}!"},
			{Role: "user", Content: "Hi {{char}}!"},
		},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	// Request.Messages: system, [Start a new chat], assistant, user.
	if len(built.Request.Messages) != 4 {
		t.Fatalf("expected 4 messages, got %d: %+v", len(built.Request.Messages), built.Request.Messages)
	}
	if built.Request.Messages[1].Role != "user" || built.Request.Messages[1].Parts[0].Text != prompt.StartNewChatPrompt {
		t.Fatalf("expected StartNewChatPrompt at index 1, got %+v", built.Request.Messages[1])
	}
	if built.Request.Messages[2].Parts[0].Text != "Hello User!" {
		t.Fatalf("expected macro-substituted greeting, got %q", built.Request.Messages[2].Parts[0].Text)
	}
}

func TestBuildMemorySummaryPart(t *testing.T) {
	ch := &model.Character{Name: "Alice"}
	built, err := prompt.Build(prompt.Input{
		Character: ch,
		Memory: &model.MemoryVersion{
			Abstract: "Summary so far.",
			Profiles: "Alice: hero",
		},
		Branch: []model.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	sys := built.Request.Messages[0]
	if sys.Role != "system" || len(sys.Parts) != 2 {
		t.Fatalf("expected 2 system parts (prefix + memory), got %+v", sys)
	}
	if !sys.Parts[0].CacheBreak || !sys.Parts[1].CacheBreak {
		t.Fatalf("expected both system parts to have CacheBreak=true: %+v", sys.Parts)
	}
	if !strings.Contains(sys.Parts[1].Text, "Summary so far.") || !strings.Contains(sys.Parts[1].Text, "Alice: hero") {
		t.Fatalf("unexpected memory part text: %q", sys.Parts[1].Text)
	}
}

func TestBuildAnthropicBreakpointsReplay(t *testing.T) {
	ch, presetEntries, loreEntries, allRx := importCleanSamplesForTest(t)

	built, err := prompt.Build(prompt.Input{
		Character: ch,
		Persona:   &model.Persona{Name: "Tester"},
		Preset:    presetEntries,
		Lore:      loreEntries,
		Regex:     allRx,
		Branch: []model.Message{
			{Role: "assistant", Content: "Greeting"},
			{Role: "user", Content: "Next turn"},
		},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"type":"message_start","message":{"id":"msg_1","model":"claude-sonnet-4","usage":{"input_tokens":10,"cache_read_input_tokens":5}}}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"type":"content_block_stop","index":0}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"type":"message_stop"}`+"\n\n")
	}))
	defer srv.Close()

	target := &llm.Target{
		Source:  model.SourceCustomAnthropic,
		BaseURL: srv.URL,
		Secrets: model.ProviderSecrets{APIKey: "sk-test"},
		Model:   "claude-sonnet-4",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	chEv, err := llm.Stream(ctx, target, built.Request)
	if err != nil {
		t.Fatalf("llm.Stream: %v", err)
	}
	for ev := range chEv {
		if ev.Kind == llm.EventError {
			t.Fatalf("stream error: %v", ev.Err)
		}
	}

	sysBlocks, _ := gotBody["system"].([]any)
	if len(sysBlocks) != 1 {
		t.Fatalf("expected 1 system block, got %d", len(sysBlocks))
	}
	if sysBlocks[0].(map[string]any)["cache_control"] == nil {
		t.Fatalf("expected cache_control on system block")
	}

	msgs, _ := gotBody["messages"].([]any)
	lastMsg := msgs[len(msgs)-1].(map[string]any)
	parts := lastMsg["content"].([]any)
	if len(parts) != 2 {
		t.Fatalf("expected 2 parts on final user message, got %d", len(parts))
	}
	if parts[0].(map[string]any)["cache_control"] == nil {
		t.Fatalf("expected cache_control on history part (③ end)")
	}
	if parts[1].(map[string]any)["cache_control"] != nil {
		t.Fatalf("expected NO cache_control on volatile tail (④)")
	}
}

func TestBuildPrependsStateViewToTail(t *testing.T) {
	ch := &model.Character{Name: "Alice"}
	built, err := prompt.Build(prompt.Input{
		Character: ch,
		Lore: []model.LoreEntry{
			{ID: 1, Title: "TailLore", Zone: "tail", Constant: true, Enabled: true, Content: "Tail lore content"},
		},
		Branch:    []model.Message{{Role: "user", Content: "hi"}},
		StateView: "【当前状态】\nhp: 100",
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !strings.HasPrefix(built.Tail, "【当前状态】\nhp: 100") {
		t.Fatalf("expected StateView at start of tail, got %q", built.Tail)
	}
	if !strings.Contains(built.Tail, "Tail lore content") {
		t.Fatalf("expected existing tail lore preserved, got %q", built.Tail)
	}
}

func TestBuildDynamicEJSLoreRelocatedAndUpdates(t *testing.T) {
	ch := &model.Character{
		Name:        "Alice",
		Description: "Static character desc",
	}
	lore := []model.LoreEntry{
		{
			ID:       1,
			Title:    "DynamicAffinity",
			Zone:     "prefix",
			Position: 0,
			Constant: true,
			Enabled:  true,
			HasEJS:   true,
			Content:  `当前好感度：<%- getvar("stat_data.好感度")[0] %>`,
		},
		{
			ID:       2,
			Title:    "BadEJS",
			Zone:     "prefix",
			Position: 1,
			Constant: true,
			Enabled:  true,
			HasEJS:   true,
			Content:  `<%= brokenFunc() %>`,
		},
		{
			ID:       3,
			Title:    "TailNote",
			Zone:     "tail",
			Constant: true,
			Enabled:  true,
			Content:  "Static tail note",
		},
	}

	buildForScore := func(score int) prompt.Built {
		r, err := ejs.NewRenderer(ejs.Env{
			Message: map[string]any{
				"stat_data": map[string]any{
					"好感度": []any{score, "好感描述"},
				},
			},
		})
		if err != nil {
			t.Fatalf("NewRenderer: %v", err)
		}
		built, err := prompt.Build(prompt.Input{
			Character: ch,
			Lore:      lore,
			Branch:    []model.Message{{Role: "user", Content: "hi"}},
			StateView: fmt.Sprintf("【当前状态】\n好感度: %d", score),
			Render:    r.Render,
		})
		if err != nil {
			t.Fatalf("Build(%d): %v", score, err)
		}
		return built
	}

	b1 := buildForScore(20)
	if strings.Contains(b1.Prefix, "当前好感度") || strings.Contains(b1.Prefix, "20") {
		t.Fatalf("expected EJS lore NOT in ① prefix, got %q", b1.Prefix)
	}
	if !strings.Contains(b1.Tail, "当前好感度：20") {
		t.Fatalf("expected rendered EJS lore in ④ tail, got %q", b1.Tail)
	}
	// Check ordering: StateView -> Dynamic from ① -> existing ④.
	idxState := strings.Index(b1.Tail, "【当前状态】")
	idxDyn := strings.Index(b1.Tail, "当前好感度：20")
	idxTail := strings.Index(b1.Tail, "Static tail note")
	if !(idxState >= 0 && idxState < idxDyn && idxDyn < idxTail) {
		t.Fatalf("unexpected ④ section order (state=%d dyn=%d tail=%d) in %q", idxState, idxDyn, idxTail, b1.Tail)
	}

	b2 := buildForScore(55)
	if b2.Prefix != b1.Prefix {
		t.Fatalf("expected ① prefix stable across state changes:\nprefix1=%q\nprefix2=%q", b1.Prefix, b2.Prefix)
	}
	if !strings.Contains(b2.Tail, "当前好感度：55") {
		t.Fatalf("expected updated EJS value 55 in ④ tail, got %q", b2.Tail)
	}
}

func TestBuildMacroIntegration(t *testing.T) {
	// 1. Before-zone preset with {{random::a::b}} relocates to ④; ① stays stable across two turns.
	ch := &model.Character{
		Name:        "Alice",
		Description: "Silver-haired mage",
	}
	preset := []model.PresetEntry{
		{ID: 1, Identifier: "desc", Name: "Desc", Content: "Profile: {{description}}", Enabled: true, Order: 0, Zone: "before"},
		{ID: 2, Identifier: "dyn", Name: "Dyn", Content: "CHOICE={{random::optA::optB}}", Enabled: true, Order: 1, Zone: "before"},
		{ID: 3, Identifier: "hist", Name: "Hist", Enabled: true, Marker: true, Order: 2, Zone: "before"},
	}

	buildRound := func(branch []model.Message, hp int) prompt.Built {
		statData, err := state.ParseJSON([]byte(fmt.Sprintf(`{"hp":[%d,"生命值"],"mood":"calm"}`, hp)))
		if err != nil {
			t.Fatalf("ParseJSON: %v", err)
		}
		r, err := ejs.NewRenderer(ejs.Env{
			Message: map[string]any{"stat_data": statData},
		})
		if err != nil {
			t.Fatalf("NewRenderer: %v", err)
		}
		lore := []model.LoreEntry{
			{
				ID:       10,
				Title:    "StatusYAML",
				Zone:     "tail",
				Constant: true,
				Enabled:  true,
				Content:  "状态:\n{{format_message_variable::stat_data}}",
			},
		}
		b, err := prompt.Build(prompt.Input{
			Character: ch,
			Preset:    preset,
			Lore:      lore,
			Branch:    branch,
			Render:    r.Render,
			Renderer:  r,
		})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		return b
	}

	branch1 := []model.Message{
		{Role: "assistant", Content: "History {{random}} and {{random::x::y}} by {{char}}."},
		{Role: "user", Content: "Hello"},
	}
	b1 := buildRound(branch1, 80)

	// (3) {{description}} expanded into ① prefix.
	if !strings.Contains(b1.Prefix, "Profile: Silver-haired mage") {
		t.Fatalf("expected {{description}} replaced in ① prefix, got:\n%s", b1.Prefix)
	}
	// (1) {{random::optA::optB}} relocated out of ① into ④.
	if strings.Contains(b1.Prefix, "CHOICE=") || strings.Contains(b1.Prefix, "optA") || strings.Contains(b1.Prefix, "optB") {
		t.Fatalf("expected dynamic macro excluded from ① prefix, got:\n%s", b1.Prefix)
	}
	if !strings.Contains(b1.Tail, "CHOICE=optA") && !strings.Contains(b1.Tail, "CHOICE=optB") {
		t.Fatalf("expected rendered {{random}} in ④ tail, got:\n%s", b1.Tail)
	}
	// (2) {{format_message_variable::stat_data}} rendered as YAML in ④.
	if !strings.Contains(b1.Tail, "hp:\n    - 80\n    - 生命值") || !strings.Contains(b1.Tail, "mood: calm") {
		t.Fatalf("expected YAML state in ④ tail, got:\n%s", b1.Tail)
	}
	// (4) History message keeps {{random}} / {{random::x::y}} verbatim while substituting static {{char}}.
	var histText string
	for _, m := range b1.Request.Messages {
		if m.Role == "assistant" {
			histText = m.Parts[0].Text
			break
		}
	}
	if histText != "History {{random}} and {{random::x::y}} by Alice." {
		t.Fatalf("unexpected history message text: %q", histText)
	}

	branch2 := append(append([]model.Message(nil), branch1...),
		model.Message{Role: "assistant", Content: "Reply"},
		model.Message{Role: "user", Content: "Next"},
	)
	b2 := buildRound(branch2, 45)
	if b2.Prefix != b1.Prefix {
		t.Fatalf("expected ① prefix identical across rounds:\n1: %q\n2: %q", b1.Prefix, b2.Prefix)
	}
	if !strings.Contains(b2.Tail, "- 45") || strings.Contains(b2.Tail, "- 80") {
		t.Fatalf("expected updated YAML state (45) in ④ tail on next round, got:\n%s", b2.Tail)
	}
}

func TestPTTier2WorldinfoOrchestration(t *testing.T) {
	ch := &model.Character{
		Name:                    "Alice",
		PostHistoryInstructions: "PHI_END",
	}
	lore := []model.LoreEntry{
		{
			ID:       1,
			Title:    "PreloadDefs",
			Zone:     "prefix",
			Constant: true,
			Enabled:  true,
			Content:  "@@only_preload\n<% define('greetHelper', function(n) { return 'Hi,' + n + ',hp=' + this.getvar('hp'); }); %>",
		},
		{
			ID:        2,
			SourceUID: 202,
			Title:     "HiddenTarget_Beta",
			Zone:      "search",
			Enabled:   false,
			Content:   "@@dont_activate\nSecret:<%= who %>",
		},
		{
			ID:       3,
			Title:    "CondTrue",
			Zone:     "prefix",
			Constant: true,
			Enabled:  true,
			Content:  "@@if getvar('hp') > 50\nCOND_YES",
		},
		{
			ID:       4,
			Title:    "CondFalse",
			Zone:     "tail",
			Constant: true,
			Enabled:  true,
			Content:  "@@if getvar('hp') < 10\nCOND_NO",
		},
		{
			ID:       5,
			Title:    "GenBefore",
			Zone:     "tail",
			Constant: true,
			Enabled:  true,
			Content:  "@@generate_before\nBEFORE_FOUR",
		},
		{
			ID:       6,
			Title:    "GenAfter",
			Zone:     "prefix",
			Constant: true,
			Enabled:  true,
			Content:  "@@generate_after\nAFTER_FOUR",
		},
		{
			ID:       7,
			Title:    "GetWICaller",
			Zone:     "tail",
			Constant: true,
			Enabled:  true,
			Content:  "<%- greetHelper('Bob') %>|<%- await getwi(202, {who:'UID'}) %>|<%- await getwi('MainBook', 'HiddenTarget_Beta', {who:'TITLE'}) %>|<%- await getwi(/^HiddenTarget_/, {who:'RE'}) %>",
		},
	}

	r, err := ejs.NewRenderer(ejs.Env{
		Message: map[string]any{"hp": 80},
	})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	built, err := prompt.Build(prompt.Input{
		Character: ch,
		Lore:      lore,
		Lorebooks: map[uint64]string{0: "MainBook"},
		StateView: "STATE_VIEW",
		Branch:    []model.Message{{Role: "user", Content: "hi"}},
		Renderer:  r,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	// @@only_preload and @@if entries must not appear in ① prefix.
	if strings.Contains(built.Prefix, "PreloadDefs") || strings.Contains(built.Prefix, "COND_YES") || strings.Contains(built.Prefix, "AFTER_FOUR") {
		t.Fatalf("unexpected PT entry in ① prefix:\n%s", built.Prefix)
	}
	if !strings.Contains(built.Tail, "COND_YES") || strings.Contains(built.Tail, "COND_NO") {
		t.Fatalf("unexpected @@if filtering in ④ tail:\n%s", built.Tail)
	}
	if !strings.Contains(built.Tail, "Hi,Bob,hp=80|Secret:UID|Secret:TITLE|Secret:RE") {
		t.Fatalf("unexpected getwi / preload define output in ④ tail:\n%s", built.Tail)
	}

	idxBefore := strings.Index(built.Tail, "BEFORE_FOUR")
	idxState := strings.Index(built.Tail, "STATE_VIEW")
	idxPHI := strings.Index(built.Tail, "PHI_END")
	idxAfter := strings.Index(built.Tail, "AFTER_FOUR")
	if !(idxBefore >= 0 && idxBefore < idxState && idxState < idxPHI && idxPHI < idxAfter) {
		t.Fatalf("unexpected ④ order (before=%d state=%d phi=%d after=%d) in:\n%s", idxBefore, idxState, idxPHI, idxAfter, built.Tail)
	}
}

func TestPTTier3ExactAndFlattenedInjectAndActivateRegex(t *testing.T) {
	ch := &model.Character{Name: "Alice"}
	lore := []model.LoreEntry{
		{
			ID:      1,
			Title:   "@INJECT target=user,index=-1,at=before,role=system,order=1",
			Enabled: true,
			Content: "EXACT_BEFORE",
		},
		{
			ID:      2,
			Title:   "@INJECT pos=-1,role=user,order=2",
			Enabled: true,
			Content: "EXACT_AFTER",
		},
		{
			ID:      3,
			Title:   "@INJECT target=assistant,index=1,at=after,role=assistant,order=3",
			Enabled: true,
			Content: "HIST_FLATTEN",
		},
		{
			ID:       4,
			Title:    "RegexMod",
			Zone:     "tail",
			Constant: true,
			Enabled:  true,
			Content:  `<% activateRegex(/REPLACE_ME/g, 'REPLACED'); %>TAIL_BASE REPLACE_ME`,
		},
	}

	r, err := ejs.NewRenderer(ejs.Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	built, err := prompt.Build(prompt.Input{
		Character: ch,
		Lore:      lore,
		Branch: []model.Message{
			{Role: "assistant", Content: "Greet"},
			{Role: "user", Content: "LATEST_USER"},
		},
		Renderer: r,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	lastMsg := built.Request.Messages[len(built.Request.Messages)-1]
	if lastMsg.Role != "user" || len(lastMsg.Parts) != 4 {
		t.Fatalf("expected 4 parts on latest user message (before, user, after, ④), got %+v", lastMsg.Parts)
	}
	if lastMsg.Parts[0].Text != "EXACT_BEFORE" || lastMsg.Parts[0].CacheBreak {
		t.Fatalf("unexpected part[0]: %+v", lastMsg.Parts[0])
	}
	if lastMsg.Parts[1].Text != "[上一条回复 #0，本条 #1]\nLATEST_USER" || !lastMsg.Parts[1].CacheBreak {
		t.Fatalf("expected CacheBreak=true only on user正文 part[1], got %+v", lastMsg.Parts[1])
	}
	if lastMsg.Parts[2].Text != "EXACT_AFTER" || lastMsg.Parts[2].CacheBreak {
		t.Fatalf("unexpected part[2]: %+v", lastMsg.Parts[2])
	}
	if lastMsg.Parts[3].CacheBreak || !strings.Contains(lastMsg.Parts[3].Text, "[assistant]\nHIST_FLATTEN") {
		t.Fatalf("expected flattened history injection in ④ part[3], got %+v", lastMsg.Parts[3])
	}
	if !strings.Contains(built.Tail, "TAIL_BASE REPLACED") || strings.Contains(built.Tail, "REPLACE_ME") {
		t.Fatalf("expected activateRegex applied to ④, got:\n%s", built.Tail)
	}
}

func TestPTTier4PlanBStripsEJSFromHistoryAndExcludesRenderEntries(t *testing.T) {
	ch := &model.Character{Name: "Alice"}
	lore := []model.LoreEntry{
		{ID: 1, Title: "[RENDER:BEFORE] Header", Constant: true, Enabled: true, Zone: "prefix", Content: "NEVER_PROMPT_1"},
		{ID: 2, Title: "RenderDec", Constant: true, Enabled: true, Zone: "tail", Content: "@@render_after\nNEVER_PROMPT_2"},
		{ID: 3, Title: "IframeDec", Constant: true, Enabled: true, Zone: "tail", Content: "@@iframe\nNEVER_PROMPT_3"},
		{ID: 4, Title: "MsgFmtDec", Constant: true, Enabled: true, Zone: "tail", Content: "@@message_formatting\nNEVER_PROMPT_4"},
	}
	r, err := ejs.NewRenderer(ejs.Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	built, err := prompt.Build(prompt.Input{
		Character: ch,
		Lore:      lore,
		Branch: []model.Message{
			{Role: "assistant", Content: "Hi <% setvar('secret', 999) %>there `<%= inline_code %>`\n```ejs\n<%= fenced_code %>\n```"},
			{Role: "user", Content: "User `<%= u %>` <% kept_in_user %>"},
		},
		Renderer: r,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	for _, forbidden := range []string{"NEVER_PROMPT_1", "NEVER_PROMPT_2", "NEVER_PROMPT_3", "NEVER_PROMPT_4"} {
		if strings.Contains(built.Prefix, forbidden) || strings.Contains(built.Tail, forbidden) {
			t.Fatalf("render entry %q leaked into prompt", forbidden)
		}
	}

	var gotAssistant string
	for _, m := range built.Request.Messages {
		if m.Role == "assistant" {
			gotAssistant = m.Parts[0].Text
			break
		}
	}
	wantAssistant := "Hi there `<%= inline_code %>`\n```ejs\n<%= fenced_code %>\n```"
	if gotAssistant != wantAssistant {
		t.Fatalf("assistant history = %q, want %q", gotAssistant, wantAssistant)
	}
	// Ensure setvar inside assistant message was never executed.
	val, err := r.Render(`<%- getvar('secret', {defaults: 'none'}) %>`)
	if err != nil || val != "none" {
		t.Fatalf("expected assistant EJS never executed, got %q err=%v", val, err)
	}
}

func TestStripPresetDirectives(t *testing.T) {
	in := "<<<|catgodml|menu:角色控制:😸情绪别太激烈>>>\n情绪不要太激烈 <<<| catgodml |enableMenu>>>"
	if got, want := prompt.StripPresetDirectives(in), "\n情绪不要太激烈 "; got != want {
		t.Fatalf("StripPresetDirectives = %q, want %q", got, want)
	}
	if got := prompt.StripPresetDirectives("a <<<|other|x>>> b"); got != "a <<<|other|x>>> b" {
		t.Fatalf("non-catgodml markers must be kept, got %q", got)
	}
}

func TestBuildScriptInjectsInTail(t *testing.T) {
	ch := &model.Character{
		Name:                    "Alice",
		PostHistoryInstructions: "PHI_MARKER",
	}
	lore := []model.LoreEntry{
		{
			ID:       1,
			Title:    "GenAfter",
			Zone:     "tail",
			Constant: true,
			Enabled:  true,
			Content:  "@@generate_after\nAFTER_MARKER",
		},
	}

	built, err := prompt.Build(prompt.Input{
		Character: ch,
		Lore:      lore,
		Branch:    []model.Message{{Role: "user", Content: "hi"}},
		ScriptInjects: []prompt.ScriptInject{
			{Role: "system", Content: "CLOTHING_INJECT"},
			{Role: "invalid", Content: "SKIPPED_ROLE"},
			{Role: "user", Content: "   "},
		},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	wantBlock := "[system]\nCLOTHING_INJECT"
	idxPHI := strings.Index(built.Tail, "PHI_MARKER")
	idxInj := strings.Index(built.Tail, wantBlock)
	idxAfter := strings.Index(built.Tail, "AFTER_MARKER")
	if !(idxPHI >= 0 && idxPHI < idxInj && idxInj < idxAfter) {
		t.Fatalf("unexpected ④ order (phi=%d inj=%d after=%d) in:\n%s", idxPHI, idxInj, idxAfter, built.Tail)
	}
	if strings.Contains(built.Tail, "SKIPPED_ROLE") {
		t.Fatalf("invalid role script inject leaked into tail:\n%s", built.Tail)
	}
}

func TestBuildUserProfileInMemoryPart(t *testing.T) {
	ch := &model.Character{
		Name:        "Alice",
		Description: "A guide",
	}
	profileSnap := "<user_profile>\n以下是屏幕前用户的阅读偏好，只影响写法，不改变角色设定和剧情事实；与角色卡或预设冲突时，以角色卡和预设为准\n\n### 偏好\n- 慢热\n</user_profile>"
	mem := &model.MemoryVersion{
		Abstract: "Earlier they met at the harbor.",
	}

	built, err := prompt.Build(prompt.Input{
		Character:   ch,
		Branch:      []model.Message{{Role: "user", Content: "hi"}},
		Memory:      mem,
		UserProfile: profileSnap,
	})
	if err != nil {
		t.Fatalf("Build with memory+profile: %v", err)
	}
	if len(built.Request.Messages) == 0 || built.Request.Messages[0].Role != "system" {
		t.Fatalf("expected system message first, got %+v", built.Request.Messages)
	}
	sysParts := built.Request.Messages[0].Parts
	if len(sysParts) != 2 {
		t.Fatalf("expected 2 system parts, got %d", len(sysParts))
	}
	if strings.Contains(sysParts[0].Text, "<user_profile>") {
		t.Fatalf("part 0 (①) must not contain user_profile")
	}
	if !strings.HasPrefix(sysParts[1].Text, profileSnap+"\n\n") {
		t.Fatalf("part 1 (②) should start with user_profile followed by blank line, got:\n%s", sysParts[1].Text)
	}
	if !strings.Contains(sysParts[1].Text, "Earlier they met at the harbor.") {
		t.Fatalf("part 1 (②) should include memory text, got:\n%s", sysParts[1].Text)
	}
	if !sysParts[1].CacheBreak {
		t.Fatalf("part 1 (②) must have CacheBreak=true")
	}
	if built.Sections["character"] <= 0 {
		t.Fatalf("expected user profile tokens accounted in character section, got %+v", built.Sections)
	}

	// Only user profile, no memory: still 2 system parts.
	builtOnly, err := prompt.Build(prompt.Input{
		Character:   ch,
		Branch:      []model.Message{{Role: "user", Content: "hi"}},
		UserProfile: profileSnap,
	})
	if err != nil {
		t.Fatalf("Build with profile only: %v", err)
	}
	sysPartsOnly := builtOnly.Request.Messages[0].Parts
	if len(sysPartsOnly) != 2 {
		t.Fatalf("expected 2 system parts when only profile present, got %d", len(sysPartsOnly))
	}
	if sysPartsOnly[1].Text != profileSnap || !sysPartsOnly[1].CacheBreak {
		t.Fatalf("unexpected part 1 when only profile present: %+v", sysPartsOnly[1])
	}
}

func TestBuildStripsThinkingFromAssistantHistory(t *testing.T) {
	ch := &model.Character{Name: "Alice"}
	built, err := prompt.Build(prompt.Input{
		Character: ch,
		Branch: []model.Message{
			{Role: "user", Content: "hi"},
			{Role: "assistant", Content: "<｜begin▁of▁thinking｜>secret plan<｜end▁of▁thinking｜>\n\nHello there."},
			{Role: "user", Content: "next"},
		},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var gotAssistant string
	for _, m := range built.Request.Messages {
		if m.Role == "assistant" {
			gotAssistant = m.Parts[0].Text
		}
	}
	if gotAssistant != "Hello there." {
		t.Fatalf("assistant history text = %q, want %q", gotAssistant, "Hello there.")
	}
}

func TestBuildPresetSwitchesAndPrefixCacheStability(t *testing.T) {
	ch := &model.Character{Name: "Alice"}
	persona := &model.Persona{Name: "旅人"}

	makePreset := func(useFirstPerson bool) []model.PresetEntry {
		return []model.PresetEntry{
			{
				ID:         1,
				Identifier: "pov_first",
				Name:       "第一人称",
				Content:    "{{setvar::pov::请用第一人称「我」来描写{{user}}所见的一切。}}",
				Enabled:    useFirstPerson,
				Order:      0,
				Zone:       "before",
			},
			{
				ID:         2,
				Identifier: "pov_second",
				Name:       "第二人称",
				Content:    "{{setvar::pov::请用第二人称「你」来描写{{user}}所见的一切。}}",
				Enabled:    !useFirstPerson,
				Order:      1,
				Zone:       "before",
			},
			{
				ID:         3,
				Identifier: "word_count",
				Name:       "字数调整",
				Content:    "{{setvar::word_count::800字}}{{// 内部注释：{{user}} 默认字数}}",
				Enabled:    true,
				Order:      2,
				Zone:       "before",
			},
			{
				ID:         4,
				Identifier: "rules",
				Name:       "写作规则",
				Content:    "视角要求：{{getvar::pov}}\n字数要求：{{getvar::word_count}}{{// 底部注释}}",
				Enabled:    true,
				Order:      3,
				Zone:       "before",
			},
			{
				ID:         5,
				Identifier: "chatHistory",
				Name:       "Chat History",
				Enabled:    true,
				Marker:     true,
				Order:      4,
				Zone:       "before",
			},
			{
				ID:         6,
				Identifier: "after_reminder",
				Name:       "结尾提醒",
				Content:    "结尾提醒：{{getvar::pov}}（{{getvar::word_count}}）",
				Enabled:    true,
				Order:      5,
				Zone:       "after",
			},
		}
	}

	branch1 := []model.Message{
		{Role: "assistant", Content: "欢迎来到酒馆。"},
		{Role: "user", Content: "你好"},
	}
	branch2 := append(append([]model.Message(nil), branch1...),
		model.Message{Role: "assistant", Content: "你想要喝点什么？"},
		model.Message{Role: "user", Content: "来杯麦酒"},
	)

	presetSecond := makePreset(false)
	b1, err := prompt.Build(prompt.Input{
		Character: ch,
		Persona:   persona,
		Preset:    presetSecond,
		Branch:    branch1,
	})
	if err != nil {
		t.Fatalf("Build round 1: %v", err)
	}
	b2, err := prompt.Build(prompt.Input{
		Character: ch,
		Persona:   persona,
		Preset:    presetSecond,
		Branch:    branch2,
	})
	if err != nil {
		t.Fatalf("Build round 2: %v", err)
	}

	wantSecond := "请用第二人称「你」来描写旅人所见的一切。"
	if !strings.Contains(b1.Prefix, "视角要求："+wantSecond) {
		t.Fatalf("expected second-person rule in ① Prefix, got:\n%s", b1.Prefix)
	}
	if !strings.Contains(b1.Prefix, "字数要求：800字") {
		t.Fatalf("expected word_count rule in ① Prefix, got:\n%s", b1.Prefix)
	}
	for _, forbidden := range []string{"{{setvar", "{{getvar", "{{//", "{{user}}", "内部注释", "底部注释", "第一人称"} {
		if strings.Contains(b1.Prefix, forbidden) {
			t.Fatalf("unexpected token %q in ① Prefix:\n%s", forbidden, b1.Prefix)
		}
	}
	// Pure preset {{setvar}}/{{getvar}} must stay in ① Prefix and not relocate to ④ Tail.
	if strings.Contains(b1.Tail, "视角要求：") || strings.Contains(b1.Tail, "字数要求：") {
		t.Fatalf("pure preset before entry leaked into ④ Tail:\n%s", b1.Tail)
	}
	wantTailSecond := "结尾提醒：" + wantSecond + "（800字）"
	if !strings.Contains(b1.Tail, wantTailSecond) {
		t.Fatalf("expected after entry to read before var in ④ Tail, want %q, got:\n%s", wantTailSecond, b1.Tail)
	}
	if b1.Prefix != b2.Prefix {
		t.Fatalf("expected ① Prefix byte-identical across turns:\n1: %q\n2: %q", b1.Prefix, b2.Prefix)
	}

	// Toggle switch: disable 第二人称, enable 第一人称.
	bFirst, err := prompt.Build(prompt.Input{
		Character: ch,
		Persona:   persona,
		Preset:    makePreset(true),
		Branch:    branch1,
	})
	if err != nil {
		t.Fatalf("Build switched to first person: %v", err)
	}
	wantFirst := "请用第一人称「我」来描写旅人所见的一切。"
	if !strings.Contains(bFirst.Prefix, "视角要求："+wantFirst) {
		t.Fatalf("expected first-person rule in ① Prefix after toggle, got:\n%s", bFirst.Prefix)
	}
	if strings.Contains(bFirst.Prefix, "第二人称") {
		t.Fatalf("second-person rule still present in ① Prefix after toggle:\n%s", bFirst.Prefix)
	}
	wantTailFirst := "结尾提醒：" + wantFirst + "（800字）"
	if !strings.Contains(bFirst.Tail, wantTailFirst) {
		t.Fatalf("expected first-person after entry in ④ Tail after toggle, want %q, got:\n%s", wantTailFirst, bFirst.Tail)
	}
}

func TestBuildExternalGetvarRelocatesToTail(t *testing.T) {
	ch := &model.Character{Name: "Alice"}
	preset := []model.PresetEntry{
		{ID: 1, Identifier: "static", Name: "Static", Content: "STATIC_HEADER", Enabled: true, Order: 0, Zone: "before"},
		{ID: 2, Identifier: "hp", Name: "HP", Content: "HP={{getvar::stat_data.hp}}", Enabled: true, Order: 1, Zone: "before"},
		{ID: 3, Identifier: "chatHistory", Name: "Chat History", Enabled: true, Marker: true, Order: 2, Zone: "before"},
	}

	buildWithHP := func(hp int, branch []model.Message) prompt.Built {
		r, err := ejs.NewRenderer(ejs.Env{
			Message: map[string]any{
				"stat_data": map[string]any{
					"hp": hp,
				},
			},
		})
		if err != nil {
			t.Fatalf("NewRenderer(%d): %v", hp, err)
		}
		b, err := prompt.Build(prompt.Input{
			Character: ch,
			Preset:    preset,
			Branch:    branch,
			Renderer:  r,
		})
		if err != nil {
			t.Fatalf("Build(%d): %v", hp, err)
		}
		return b
	}

	branch1 := []model.Message{{Role: "user", Content: "查看状态"}}
	branch2 := []model.Message{
		{Role: "user", Content: "查看状态"},
		{Role: "assistant", Content: "你受到了伤害。"},
		{Role: "user", Content: "再次查看状态"},
	}

	b1 := buildWithHP(100, branch1)
	b2 := buildWithHP(60, branch2)

	if !strings.Contains(b1.Prefix, "STATIC_HEADER") {
		t.Fatalf("expected STATIC_HEADER in ① Prefix, got:\n%s", b1.Prefix)
	}
	if strings.Contains(b1.Prefix, "HP=") || strings.Contains(b1.Prefix, "100") {
		t.Fatalf("external {{getvar::stat_data.hp}} should relocate out of ① Prefix, got:\n%s", b1.Prefix)
	}
	if b1.Prefix != b2.Prefix {
		t.Fatalf("expected ① Prefix unchanged when stat_data.hp changes:\n1: %q\n2: %q", b1.Prefix, b2.Prefix)
	}
	if !strings.Contains(b1.Tail, "HP=100") {
		t.Fatalf("expected HP=100 in ④ Tail, got:\n%s", b1.Tail)
	}
	if !strings.Contains(b2.Tail, "HP=60") || strings.Contains(b2.Tail, "HP=100") {
		t.Fatalf("expected HP=60 in round 2 ④ Tail, got:\n%s", b2.Tail)
	}
}

func TestBuildERAMacroRelocatesToTail(t *testing.T) {
	ch := &model.Character{Name: "Alice"}
	lore := []model.LoreEntry{
		{ID: 1, Title: "Static", Content: "STATIC_RULE", Constant: true, Enabled: true, Zone: "prefix"},
		{ID: 2, Title: "Status", Content: "当前体力 {{ERA:player.hp}}", Constant: true, Enabled: true, Zone: "prefix"},
	}

	buildWithHP := func(hp int, branch []model.Message) prompt.Built {
		r, err := ejs.NewRenderer(ejs.Env{
			Message: map[string]any{
				"stat_data": map[string]any{
					"player": map[string]any{"hp": hp},
				},
			},
		})
		if err != nil {
			t.Fatalf("NewRenderer(%d): %v", hp, err)
		}
		b, err := prompt.Build(prompt.Input{
			Character: ch,
			Lore:      lore,
			Branch:    branch,
			Renderer:  r,
		})
		if err != nil {
			t.Fatalf("Build(%d): %v", hp, err)
		}
		return b
	}

	branch1 := []model.Message{{Role: "user", Content: "查看状态"}}
	branch2 := []model.Message{
		{Role: "user", Content: "查看状态"},
		{Role: "assistant", Content: "受伤了"},
		{Role: "user", Content: "再看"},
	}

	b1 := buildWithHP(100, branch1)
	b2 := buildWithHP(80, branch2)

	if !strings.Contains(b1.Prefix, "STATIC_RULE") {
		t.Fatalf("expected STATIC_RULE in ① Prefix, got:\n%s", b1.Prefix)
	}
	if strings.Contains(b1.Prefix, "当前体力") || strings.Contains(b1.Prefix, "100") {
		t.Fatalf("{{ERA:player.hp}} should relocate out of ① Prefix, got:\n%s", b1.Prefix)
	}
	if b1.Prefix != b2.Prefix {
		t.Fatalf("expected ① Prefix unchanged:\n1: %q\n2: %q", b1.Prefix, b2.Prefix)
	}
	if !strings.Contains(b1.Tail, "当前体力 100") {
		t.Fatalf("expected 当前体力 100 in ④ Tail, got:\n%s", b1.Tail)
	}
	if !strings.Contains(b2.Tail, "当前体力 80") {
		t.Fatalf("expected 当前体力 80 in ④ Tail, got:\n%s", b2.Tail)
	}
}

func TestBuildMacroSetvarSharedWithEJSGetvar(t *testing.T) {
	ch := &model.Character{Name: "Alice"}
	preset := []model.PresetEntry{
		{ID: 1, Identifier: "set_mode", Name: "SetMode", Content: "{{setvar::mode::hard}}", Enabled: true, Order: 0, Zone: "before"},
		{ID: 2, Identifier: "read_mode", Name: "ReadMode", Content: `<% if (getvar("mode") === "hard") { %>HARD_MODE<% } %>|<%- getvar("mode") %>`, Enabled: true, Order: 1, Zone: "before", HasEJS: true},
		{ID: 3, Identifier: "chatHistory", Name: "Chat History", Enabled: true, Marker: true, Order: 2, Zone: "before"},
		{ID: 4, Identifier: "after_mode", Name: "AfterMode", Content: `AFTER=<%- getvar("mode") %>`, Enabled: true, Order: 3, Zone: "after", HasEJS: true},
	}

	r, err := ejs.NewRenderer(ejs.Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	b, err := prompt.Build(prompt.Input{
		Character: ch,
		Preset:    preset,
		Branch:    []model.Message{{Role: "user", Content: "start"}},
		Renderer:  r,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	if strings.Contains(b.Prefix, "{{setvar") || strings.Contains(b.Prefix, "HARD_MODE") || strings.Contains(b.Prefix, "<%") {
		t.Fatalf("unexpected macro/EJS content in ① Prefix:\n%s", b.Prefix)
	}
	if !strings.Contains(b.Tail, "HARD_MODE|hard") {
		t.Fatalf("expected EJS to read macro setvar and render HARD_MODE|hard in ④ Tail, got:\n%s", b.Tail)
	}
	if !strings.Contains(b.Tail, "AFTER=hard") {
		t.Fatalf("expected after-zone EJS to read before-zone macro setvar in ④ Tail, got:\n%s", b.Tail)
	}
}

func TestBuildRealPresetXiajinLyraRegression(t *testing.T) {
	path := filepath.Join("..", "..", ".temp", "testdata", "夏瑾 天琴座 Beta 3.4.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			t.Skipf("real preset fixture not found at %s", path)
		}
		t.Fatalf("read preset: %v", err)
	}

	parsed, err := st.ParsePreset(raw)
	if err != nil {
		t.Fatalf("st.ParsePreset: %v", err)
	}
	folded, _ := importer.FoldPreset(parsed.Entries)
	if len(folded) != len(parsed.Entries) {
		t.Fatalf("FoldPreset changed entry count: got %d, want %d", len(folded), len(parsed.Entries))
	}

	setvarCount := 0
	modelEntries := make([]model.PresetEntry, len(folded))
	for i, e := range folded {
		if !e.Marker && strings.Contains(parsed.Entries[i].Content, "{{setvar") {
			setvarCount++
			if e.Content != parsed.Entries[i].Content {
				t.Fatalf("FoldPreset mutated setvar entry %q:\ngot:  %q\nwant: %q", e.Name, e.Content, parsed.Entries[i].Content)
			}
		}
		modelEntries[i] = model.PresetEntry{
			ID:           uint64(i + 1),
			Identifier:   e.Identifier,
			Name:         e.Name,
			Content:      e.Content,
			Enabled:      e.Enabled,
			Marker:       e.Marker,
			Order:        e.Order,
			Zone:         e.Zone,
			OriginalRole: e.OriginalRole,
			HasEJS:       e.HasEJS,
		}
	}
	if setvarCount == 0 {
		t.Fatalf("expected at least one {{setvar}} entry in real preset fixture")
	}

	r, err := ejs.NewRenderer(ejs.Env{
		UserName: "测试玩家",
		CharName: "夏瑾",
	})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	built, err := prompt.Build(prompt.Input{
		Character: &model.Character{Name: "夏瑾"},
		Persona:   &model.Persona{Name: "测试玩家"},
		Preset:    modelEntries,
		Branch:    []model.Message{{Role: "user", Content: "你好"}},
		Renderer:  r,
	})
	if err != nil {
		t.Fatalf("prompt.Build: %v", err)
	}

	combined := built.Prefix + "\n" + built.Tail
	for _, forbidden := range []string{"{{setvar::", "{{getvar::", "{{trim}}", "{{//"} {
		if strings.Contains(combined, forbidden) {
			t.Fatalf("found unexpanded %s in built prompt", forbidden)
		}
	}
	if !strings.Contains(built.Prefix, "You are a helpful software engineer assistant") {
		t.Fatalf("expected {{getvar::JailbreakPrompt}} expanded into ① Prefix")
	}
	if strings.Contains(built.Tail, "You are a helpful software engineer assistant") {
		t.Fatalf("pure preset {{getvar::JailbreakPrompt}} should stay in ① Prefix, not ④ Tail")
	}
	if built.Prefix == "" {
		t.Fatalf("expected non-empty Prefix from real preset")
	}
	t.Logf("Xiajin Lyra preset: entries=%d setvarEntries=%d prefixLen=%d tailLen=%d",
		len(modelEntries), setvarCount, len(built.Prefix), len(built.Tail))
}

func TestBuildOriginalReplacementSemantics(t *testing.T) {
	baseBranch := []model.Message{{Role: "user", Content: "hi"}}

	t.Run("system_prompt_replaces_builtin_with_original", func(t *testing.T) {
		b, err := prompt.Build(prompt.Input{
			Character: &model.Character{
				Name:         "Alice",
				SystemPrompt: "CUSTOM_SYS [ORIG={{original}}]",
			},
			Branch: baseBranch,
		})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if !strings.Contains(b.Prefix, "CUSTOM_SYS [ORIG=你是这场角色扮演的叙事者和作者") {
			t.Fatalf("expected {{original}} to expand builtin prompt, got:\n%s", b.Prefix)
		}
		if strings.Count(b.Prefix, "你是这场角色扮演的叙事者和作者") != 1 {
			t.Fatalf("builtin prompt should appear exactly once inside {{original}}, got:\n%s", b.Prefix)
		}
	})

	t.Run("system_prompt_and_phi_replace_preset_main_and_jailbreak", func(t *testing.T) {
		preset := []model.PresetEntry{
			{ID: 1, Identifier: "main", Name: "Main", Content: "PRESET_MAIN({{char}})", Enabled: true, Order: 1, Zone: "before"},
			{ID: 2, Identifier: "chatHistory", Name: "History", Enabled: true, Marker: true, Order: 2, Zone: "before"},
			{ID: 3, Identifier: "jailbreak", Name: "JB", Content: "PRESET_JB({{user}})", Enabled: true, Order: 3, Zone: "after"},
		}
		b, err := prompt.Build(prompt.Input{
			Character: &model.Character{
				Name:                    "Alice",
				SystemPrompt:            "CHAR_MAIN<{{original}}>",
				PostHistoryInstructions: "CHAR_JB<{{original}}>",
			},
			Persona: &model.Persona{Name: "Bob"},
			Preset:  preset,
			Branch:  baseBranch,
		})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if !strings.Contains(b.Prefix, "CHAR_MAIN<PRESET_MAIN(Alice)>") {
			t.Fatalf("expected preset main replaced with {{original}}, got:\n%s", b.Prefix)
		}
		if strings.Count(b.Prefix, "PRESET_MAIN(Alice)") != 1 {
			t.Fatalf("preset main should not be duplicated, got:\n%s", b.Prefix)
		}
		if !strings.Contains(b.Tail, "CHAR_JB<PRESET_JB(Bob)>") {
			t.Fatalf("expected preset jailbreak replaced with {{original}}, got:\n%s", b.Tail)
		}
		if strings.Count(b.Tail, "PRESET_JB(Bob)") != 1 {
			t.Fatalf("preset jailbreak should not be duplicated, got:\n%s", b.Tail)
		}
	})

	t.Run("empty_system_prompt_and_phi_fallback_to_preset_and_forbid_overrides", func(t *testing.T) {
		preset := []model.PresetEntry{
			{ID: 1, Identifier: "main", Name: "Main", Content: "LOCKED_MAIN", Enabled: true, Order: 1, Zone: "before", ForbidOverrides: true},
			{ID: 2, Identifier: "chatHistory", Name: "History", Enabled: true, Marker: true, Order: 2, Zone: "before"},
			{ID: 3, Identifier: "jailbreak", Name: "JB", Content: "FALLBACK_JB", Enabled: true, Order: 3, Zone: "after"},
		}
		b, err := prompt.Build(prompt.Input{
			Character: &model.Character{
				Name:         "Alice",
				SystemPrompt: "SHOULD_NOT_OVERRIDE",
			},
			Preset: preset,
			Branch: baseBranch,
		})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if !strings.Contains(b.Prefix, "LOCKED_MAIN") || strings.Contains(b.Prefix, "SHOULD_NOT_OVERRIDE") {
			t.Fatalf("ForbidOverrides should preserve preset main, got:\n%s", b.Prefix)
		}
		if !strings.Contains(b.Tail, "FALLBACK_JB") {
			t.Fatalf("empty PostHistoryInstructions should fall back to preset jailbreak, got:\n%s", b.Tail)
		}
	})
}

func TestBuildADR0003PrefixStableAndDynamicMacrosInTail(t *testing.T) {
	now1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	now2 := now1.Add(30 * time.Minute)
	ch := &model.Character{
		Name:             "Aria",
		CreatorNotes:     "StaticNote",
		FirstMes:         "Hello!",
		CharacterVersion: "1.0.0",
	}
	lore := []model.LoreEntry{
		{ID: 1, Title: "StaticInfo", Zone: "prefix", Constant: true, Enabled: true, Order: 1, Content: "STATIC_PREFIX v={{charVersion}} ext={{hasExtension::MVU}}"},
		{ID: 2, Title: "IdleInfo", Zone: "prefix", Constant: true, Enabled: true, Order: 2, Content: "IDLE={{idleDuration}}"},
		{ID: 3, Title: "ShorthandInfo", Zone: "prefix", Constant: true, Enabled: true, Order: 3, Content: "VAR={{.mood}}"},
		{ID: 4, Title: "CondInfo", Zone: "prefix", Constant: true, Enabled: true, Order: 4, Content: "{{if {{.flag}}}}COND_TRUE{{else}}COND_FALSE{{/if}}"},
		{ID: 5, Title: "RenderExcluded", Zone: "prefix", Constant: true, Enabled: true, Order: 5, Content: "@@render_before\nRENDER_MUST_NOT_BE_IN_PROMPT"},
	}

	buildRound := func(now time.Time, mood, flag string, msgs []model.Message) prompt.Built {
		r, err := ejs.NewRenderer(ejs.Env{
			Chat:   map[string]any{"mood": mood, "flag": flag},
			ChatID: 42,
			Now:    now,
		})
		if err != nil {
			t.Fatalf("NewRenderer: %v", err)
		}
		b, err := prompt.Build(prompt.Input{
			Character: ch,
			Lore:      lore,
			Branch:    msgs,
			Renderer:  r,
		})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		return b
	}

	m1 := []model.Message{{Role: "user", Content: "Turn 1", CreatedAt: now1.Add(-5 * time.Minute)}}
	m2 := append(append([]model.Message(nil), m1...),
		model.Message{Role: "assistant", Content: "Reply 1", CreatedAt: now1},
		model.Message{Role: "user", Content: "Turn 2", CreatedAt: now2.Add(-12 * time.Minute)},
	)
	b1 := buildRound(now1, "calm", "1", m1)
	b2 := buildRound(now2, "excited", "", m2)

	if b1.Prefix != b2.Prefix {
		t.Fatalf("ADR-0003 violated: Prefix drifted across rounds:\n1: %q\n2: %q", b1.Prefix, b2.Prefix)
	}
	if !strings.Contains(b1.Prefix, "STATIC_PREFIX v=1.0.0 ext=true") {
		t.Fatalf("expected static macros in Prefix, got:\n%s", b1.Prefix)
	}
	for _, leaked := range []string{"IDLE=", "VAR=", "COND_TRUE", "COND_FALSE", "RENDER_MUST_NOT_BE_IN_PROMPT"} {
		if strings.Contains(b1.Prefix, leaked) || strings.Contains(b2.Prefix, leaked) {
			t.Fatalf("dynamic/render marker %q leaked into Prefix:\n%s", leaked, b1.Prefix)
		}
	}
	if !strings.Contains(b1.Tail, "IDLE=5m") || !strings.Contains(b1.Tail, "VAR=calm") || !strings.Contains(b1.Tail, "COND_TRUE") {
		t.Fatalf("expected dynamic macros relocated to Tail (round 1), got:\n%s", b1.Tail)
	}
	if !strings.Contains(b2.Tail, "IDLE=12m") || !strings.Contains(b2.Tail, "VAR=excited") || !strings.Contains(b2.Tail, "COND_FALSE") {
		t.Fatalf("expected dynamic macros relocated to Tail (round 2), got:\n%s", b2.Tail)
	}
}

func TestBuildTailInjectSortingAndSkillsLast(t *testing.T) {
	ch := &model.Character{Name: "Alice"}
	branch := []model.Message{
		{Role: "user", Content: "first"},
		{Role: "assistant", Content: "second"},
		{Role: "user", Content: "latest"},
	}
	b, err := prompt.Build(prompt.Input{
		Character: ch,
		Branch:    branch,
		Lore: []model.LoreEntry{
			{ID: 1, Title: "@INJECT target=user,index=1,role=system,order=15", Enabled: true, Zone: "search", Content: "FLAT_LORE_15"},
			{ID: 2, Title: "@INJECT target=user,index=-1,at=after,role=system", Enabled: true, Zone: "search", Content: "EXACT_LATEST_AFTER"},
		},
		ScriptInjects: []prompt.ScriptInject{
			{Role: "system", Content: "IN_CHAT_D2_O1", Position: "in_chat", Depth: 2, Order: 1},
			{Role: "system", Content: "IN_CHAT_D0_O20", Position: "in_chat", Depth: 0, Order: 20},
			{Role: "system", Content: "BEFORE_CHAR_O99", Position: "before_char", Depth: 5, Order: 99},
			{Role: "system", Content: "AFTER_CHAR_O1", Position: "after_char", Depth: 0, Order: 1},
		},
		Skills: []model.Skill{
			{Name: "helper", Description: "Helper skill", Content: "SKILL_BODY_LAST"},
		},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	// Verify exact placement on last user message still works.
	foundExact := false
	for _, m := range b.Request.Messages {
		if m.Role == "user" {
			for _, p := range m.Parts {
				if p.Text == "EXACT_LATEST_AFTER" {
					foundExact = true
				}
			}
		}
	}
	if !foundExact {
		t.Fatalf("expected EXACT_LATEST_AFTER on last user message")
	}

	// Verify deterministic tail ordering: before_char -> after_char -> in_chat(depth 0: lore 15 then script 20) -> in_chat(depth 2) -> skills.
	order := []string{
		"BEFORE_CHAR_O99",
		"AFTER_CHAR_O1",
		"FLAT_LORE_15",
		"IN_CHAT_D0_O20",
		"IN_CHAT_D2_O1",
		"helper",
	}
	prev := -1
	for _, tok := range order {
		idx := strings.Index(b.Tail, tok)
		if idx < 0 {
			t.Fatalf("missing %q in Tail:\n%s", tok, b.Tail)
		}
		if idx <= prev {
			t.Fatalf("out of order: %q (idx=%d) should appear after prev=%d in Tail:\n%s", tok, idx, prev, b.Tail)
		}
		prev = idx
	}

	// History mid-section must NOT contain any script inject.
	for i := 0; i < len(b.Request.Messages)-1; i++ {
		for _, p := range b.Request.Messages[i].Parts {
			if strings.Contains(p.Text, "IN_CHAT_D2_O1") || strings.Contains(p.Text, "BEFORE_CHAR_O99") {
				t.Fatalf("script inject leaked into non-tail message[%d]: %q", i, p.Text)
			}
		}
	}
}

func TestBuildHistorySkipsHidden(t *testing.T) {
	te, _ := json.Marshal(llm.ToolEvents{Steps: []llm.ToolStep{{
		Calls:   []llm.ToolCall{{ID: "c1", Name: "lore_read", Input: json.RawMessage(`{"id":9}`)}},
		Results: []llm.ToolResult{{CallID: "c1", Name: "lore_read", Output: "HIDDEN_TOOL_OUT"}},
	}}})

	// Case 1: hidden user2 + hidden asst2 (with ToolEvents) -> only user1, asst1, user3 remain.
	branch := []model.Message{
		{ID: 1, Role: "user", Content: "user1"},
		{ID: 2, Role: "assistant", Content: "asst1"},
		{ID: 3, Role: "user", Content: "user2_secret", IsHidden: true},
		{ID: 4, Role: "assistant", Content: "asst2_secret", IsHidden: true, ToolEvents: model.LongText(te)},
		{ID: 5, Role: "user", Content: "user3"},
	}
	res, err := prompt.Build(prompt.Input{
		Character: &model.Character{Name: "Alice"},
		Branch:    branch,
	})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	var allText strings.Builder
	for _, m := range res.Request.Messages {
		for _, p := range m.Parts {
			allText.WriteString(p.Text)
			allText.WriteByte('\n')
			if p.ToolResult != nil {
				allText.WriteString(p.ToolResult.Output)
				allText.WriteByte('\n')
			}
		}
	}
	joined := allText.String()
	for _, want := range []string{"user1", "asst1", "user3"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in prompt:\n%s", want, joined)
		}
	}
	for _, forbid := range []string{"user2_secret", "asst2_secret", "HIDDEN_TOOL_OUT"} {
		if strings.Contains(joined, forbid) {
			t.Fatalf("hidden content %q leaked into prompt:\n%s", forbid, joined)
		}
	}

	// Case 2: only user2 hidden -> consecutive asst1 and asst2 both kept without error.
	branch2 := []model.Message{
		{ID: 1, Role: "user", Content: "user1"},
		{ID: 2, Role: "assistant", Content: "asst1"},
		{ID: 3, Role: "user", Content: "user2_secret", IsHidden: true},
		{ID: 4, Role: "assistant", Content: "asst2"},
		{ID: 5, Role: "user", Content: "user3"},
	}
	res2, err := prompt.Build(prompt.Input{
		Character: &model.Character{Name: "Alice"},
		Branch:    branch2,
	})
	if err != nil {
		t.Fatalf("Build with consecutive assistants failed: %v", err)
	}
	var allText2 strings.Builder
	for _, m := range res2.Request.Messages {
		for _, p := range m.Parts {
			allText2.WriteString(p.Text)
			allText2.WriteByte('\n')
		}
	}
	j2 := allText2.String()
	if !strings.Contains(j2, "asst1") || !strings.Contains(j2, "asst2") || strings.Contains(j2, "user2_secret") {
		t.Fatalf("unexpected prompt for consecutive assistants:\n%s", j2)
	}
}

func TestBuildHistoryKeepsHiddenLastMessage(t *testing.T) {
	branch := []model.Message{
		{ID: 1, Role: "user", Content: "earlier"},
		{ID: 2, Role: "assistant", Content: "reply"},
		{ID: 3, Role: "user", Content: "latest_hidden_flag", IsHidden: true},
	}
	res, err := prompt.Build(prompt.Input{
		Character: &model.Character{Name: "Alice"},
		Branch:    branch,
	})
	if err != nil {
		t.Fatalf("Build failed when last message is hidden: %v", err)
	}
	last := res.Request.Messages[len(res.Request.Messages)-1]
	if last.Role != "user" || len(last.Parts) == 0 || !strings.Contains(last.Parts[0].Text, "latest_hidden_flag") {
		t.Fatalf("expected hidden last user message kept, got %+v", last)
	}
}
