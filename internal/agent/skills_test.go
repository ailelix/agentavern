package agent

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
)

func TestSkillCheckLine(t *testing.T) {
	if got := skillCheckLine(nil); got != "" {
		t.Fatalf("expected empty string, got %q", got)
	}
	got := skillCheckLine([]model.Skill{{Name: "a", Content: "x"}, {Name: "empty", Content: " "}, {Name: "b", Content: "y"}})
	want := "另外，请按已启用的技能（a、b）逐句检查文风，不符合的地方用 edit_draft 修改"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestPolishIncludesSkills(t *testing.T) {
	ctx := context.Background()
	st, _, ch, lore, chat, conn := setupTurnTest(t)

	u := &model.Message{ChatID: chat.ID, Role: "user", Content: "Hi.", Status: "committed"}
	_ = st.AppendMessage(ctx, u)
	a := &model.Message{ChatID: chat.ID, ParentID: &u.ID, Role: "assistant", Content: "Original draft line.", Status: "committed"}
	_ = st.AppendMessage(ctx, a)
	branch, _ := st.Branch(ctx, a.ID)

	skills := []model.Skill{{Name: "humanizer-zh", Content: "SKILL_BODY"}}

	runMode := func(mode, inst string) llm.Request {
		var captured llm.Request
		fakeRun := func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
			captured = req
			out := make(chan llm.Event, 4)
			go func() {
				defer close(out)
				out <- llm.Event{Kind: llm.EventStepEnd, Step: 1, HadToolCalls: false, Text: "ok"}
				out <- llm.Event{Kind: llm.EventDone}
			}()
			return out, nil
		}
		RunPolish(ctx, PolishInput{
			Store:       st,
			Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			RunFn:       fakeRun,
			Chat:        chat,
			Character:   ch,
			Lore:        lore,
			Branch:      branch,
			Target:      conn,
			TargetMsg:   a,
			Mode:        mode,
			Instruction: inst,
			Skills:      skills,
		}, func(Event) {})
		return captured
	}

	reqAllText := func(req llm.Request) string {
		var b strings.Builder
		for _, m := range req.Messages {
			for _, p := range m.Parts {
				b.WriteString(p.Text)
				b.WriteByte('\n')
			}
		}
		return b.String()
	}

	polishText := reqAllText(runMode("polish", ""))
	if !strings.Contains(polishText, skillCheckLine(skills)) {
		t.Fatalf("polish prompt missing skill check line:\n%s", polishText)
	}
	if !strings.Contains(polishText, "【技能：humanizer-zh】") {
		t.Fatalf("polish request missing skill block:\n%s", polishText)
	}

	fixText := reqAllText(runMode("fix", "改短一点"))
	if strings.Contains(fixText, skillCheckLine(skills)) {
		t.Fatalf("fix prompt must NOT include skill check line:\n%s", fixText)
	}
	if !strings.Contains(fixText, "【技能：humanizer-zh】") {
		t.Fatalf("fix request missing skill block:\n%s", fixText)
	}
}
