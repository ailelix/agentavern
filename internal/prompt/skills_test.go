package prompt_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
)

func TestFormatSkills(t *testing.T) {
	if got := prompt.FormatSkills(nil); got != "" {
		t.Fatalf("expected empty string for nil skills, got %q", got)
	}
	got := prompt.FormatSkills([]model.Skill{
		{Name: "a", Content: "body-a"},
		{Name: "b", Content: "  body-b\n"},
	})
	want := "【技能：a】\n" +
		"以下技能用来约束本轮正文的写法，写作和审稿时都要遵守。其中提到的工具、向用户提问、输出修改说明等流程不适用，非小说文体的段落也可以忽略，只取它对文字本身的要求\n\n" +
		"body-a\n\n" +
		"【技能：b】\n" +
		"以下技能用来约束本轮正文的写法，写作和审稿时都要遵守。其中提到的工具、向用户提问、输出修改说明等流程不适用，非小说文体的段落也可以忽略，只取它对文字本身的要求\n\n" +
		"body-b"
	if got != want {
		t.Fatalf("FormatSkills mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestSkillsAtEndOfTail(t *testing.T) {
	skills := []model.Skill{{Name: "humanizer-zh", Content: "SKILL_BODY"}}
	built, err := prompt.Build(prompt.Input{
		Character: &model.Character{Name: "Alice"},
		Preset: []model.PresetEntry{
			{ID: 1, Zone: "after", Order: 1, Enabled: true, Content: "PRESET_AFTER"},
		},
		Lore: []model.LoreEntry{
			{ID: 2, Title: "@@generate_after", Zone: "tail", Constant: true, Enabled: true, Content: "GEN_AFTER"},
		},
		Branch: []model.Message{
			{Role: "user", Content: "Hello"},
		},
		Skills: skills,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	msgs := built.Request.Messages
	lastMsg := msgs[len(msgs)-1]
	lastText := lastMsg.Parts[len(lastMsg.Parts)-1].Text
	wantBlock := prompt.FormatSkills(skills)
	if !strings.Contains(lastText, wantBlock) {
		t.Fatalf("expected last part to contain skill block, got:\n%s", lastText)
	}
	idxPreset := strings.Index(lastText, "PRESET_AFTER")
	idxGenAfter := strings.Index(lastText, "GEN_AFTER")
	idxSkill := strings.Index(lastText, wantBlock)
	idxRange := strings.Index(lastText, "现在是第 0 楼。")
	if idxPreset < 0 || idxGenAfter < 0 || idxSkill <= idxPreset || idxSkill <= idxGenAfter || idxRange <= idxSkill {
		t.Fatalf("ordering wrong: preset=%d genAfter=%d skill=%d range=%d\ntext:\n%s", idxPreset, idxGenAfter, idxSkill, idxRange, lastText)
	}
}

func TestSkillsBypassMacrosAndTailRegex(t *testing.T) {
	r, err := ejs.NewRenderer(ejs.Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}
	built, err := prompt.Build(prompt.Input{
		Character: &model.Character{Name: "Alice"},
		Lore: []model.LoreEntry{
			{ID: 1, Title: "RegexMod", Zone: "tail", Constant: true, Enabled: true, Content: `<% activateRegex(/FOO/g, 'BAR'); %>TAIL_FOO`},
		},
		Branch: []model.Message{
			{Role: "user", Content: "Hi"},
		},
		Renderer: r,
		Skills: []model.Skill{
			{Name: "raw", Content: "{{char}} <% print(1) %> FOO"},
		},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !strings.Contains(built.Tail, "TAIL_BAR") {
		t.Fatalf("expected tail regex to apply to normal tail, got:\n%s", built.Tail)
	}
	if !strings.Contains(built.Tail, "{{char}} <% print(1) %> FOO") {
		t.Fatalf("expected skill body untouched, got:\n%s", built.Tail)
	}
}

func TestSkillsDoNotTouchPrefix(t *testing.T) {
	base := prompt.Input{
		Character: &model.Character{Name: "Alice", Description: "A girl."},
		Branch: []model.Message{
			{Role: "assistant", Content: "Welcome"},
			{Role: "user", Content: "Next"},
		},
	}
	without, err := prompt.Build(base)
	if err != nil {
		t.Fatalf("Build without: %v", err)
	}
	withInput := base
	withInput.Skills = []model.Skill{{Name: "s", Content: "style rule"}}
	with, err := prompt.Build(withInput)
	if err != nil {
		t.Fatalf("Build with: %v", err)
	}
	if with.Prefix != without.Prefix {
		t.Fatalf("prefix changed with skills")
	}
	// Compare system message and all history parts (excluding the volatile tail part appended to last user message).
	if len(with.Request.Messages) != len(without.Request.Messages) {
		t.Fatalf("message count changed: %d vs %d", len(with.Request.Messages), len(without.Request.Messages))
	}
	for i := 0; i < len(without.Request.Messages)-1; i++ {
		if !reflect.DeepEqual(with.Request.Messages[i].Parts, without.Request.Messages[i].Parts) {
			t.Fatalf("message %d changed", i)
		}
	}
	lastWithout := without.Request.Messages[len(without.Request.Messages)-1]
	lastWith := with.Request.Messages[len(with.Request.Messages)-1]
	// Both builds now include the volatile tail part (history range note); skills append into that tail part.
	if len(lastWith.Parts) != len(lastWithout.Parts) {
		t.Fatalf("expected same part count with tail range note present, got %d vs %d", len(lastWith.Parts), len(lastWithout.Parts))
	}
	if !reflect.DeepEqual(lastWith.Parts[:len(lastWithout.Parts)-1], lastWithout.Parts[:len(lastWithout.Parts)-1]) {
		t.Fatalf("history part of last user message changed")
	}
	if !strings.Contains(lastWith.Parts[len(lastWith.Parts)-1].Text, "style rule") {
		t.Fatalf("expected skills in volatile tail part, got %q", lastWith.Parts[len(lastWith.Parts)-1].Text)
	}
}

func TestSkillsAfterKeywordToolResult(t *testing.T) {
	toolEvents, err := json.Marshal(llm.ToolEvents{
		Steps: []llm.ToolStep{{
			Calls:   []llm.ToolCall{{ID: "c1", Name: "lore_read", Input: json.RawMessage(`{"title":"K"}`)}},
			Results: []llm.ToolResult{{CallID: "c1", Name: "lore_read", Output: "lore text"}},
		}},
	})
	if err != nil {
		t.Fatalf("marshal toolEvents: %v", err)
	}
	skills := []model.Skill{{Name: "s", Content: "STYLE"}}
	built, err := prompt.Build(prompt.Input{
		Character: &model.Character{Name: "Alice"},
		Branch: []model.Message{
			{Role: "user", Content: "Ask", ToolEvents: model.LongText(toolEvents)},
		},
		Skills: skills,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	last := built.Request.Messages[len(built.Request.Messages)-1]
	if last.Role != "user" {
		t.Fatalf("expected appended final user message, got role=%q", last.Role)
	}
	lastText := last.Parts[len(last.Parts)-1].Text
	if !strings.HasPrefix(lastText, prompt.FormatSkills(skills)) || !strings.Contains(lastText, "不需要搜索历史") {
		t.Fatalf("unexpected final user message text: %q", lastText)
	}
}
