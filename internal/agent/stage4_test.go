package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
)

func TestHistoryToolVerbatimGuardrails(t *testing.T) {
	branch := []model.Message{
		{ID: 1, Role: "assistant", Content: "SECRET_ZERO keyword"},
		{ID: 2, Role: "user", Content: "SECRET_ONE keyword"},
		{ID: 3, Role: "assistant", Content: "HIDDEN_TWO keyword", IsHidden: true},
		{ID: 4, Role: "assistant", Content: "SECRET_THREE keyword"},
		{ID: 5, Role: "user", Content: "VERBATIM_FOUR keyword"},
		{ID: 6, Role: "assistant", Content: "VERBATIM_FIVE keyword"},
	}

	callTool := func(tb *Toolbox, name, input string) string {
		t.Helper()
		for _, tl := range tb.Tools() {
			if tl.Name == name {
				out, err := tl.Execute(context.Background(), json.RawMessage(input))
				if err != nil {
					t.Fatalf("%s error: %v", name, err)
				}
				return out
			}
		}
		t.Fatalf("tool %s not found", name)
		return ""
	}

	// Case 1: no summary (VerbatimStartFloor = 0) -> never repeats or searches verbatim text.
	tbAll := &Toolbox{
		Branch:              branch,
		Phase:               PhaseMain,
		HasVerbatimBoundary: true,
		VerbatimStartFloor:  0,
	}
	if got := callTool(tbAll, "history_search", `{"query":"keyword"}`); got != "全部原文已在上文，不需要搜索历史。" {
		t.Fatalf("history_search(all verbatim) = %q", got)
	}
	if got := callTool(tbAll, "history_read", `{"from":0,"to":5}`); got != "全部原文已在上文，不需要读取历史。" {
		t.Fatalf("history_read(all verbatim) = %q", got)
	}

	// Verify tool list order is unchanged regardless of HasVerbatimBoundary.
	tbNoBound := &Toolbox{Branch: branch, Phase: PhaseMain}
	namesA := make([]string, 0)
	for _, tl := range tbAll.Tools() {
		namesA = append(namesA, tl.Name)
	}
	namesB := make([]string, 0)
	for _, tl := range tbNoBound.Tools() {
		namesB = append(namesB, tl.Name)
	}
	if strings.Join(namesA, ",") != strings.Join(namesB, ",") {
		t.Fatalf("tool declarations differed: %v vs %v", namesA, namesB)
	}

	// Case 2: summary anchored at #3 (VerbatimStartFloor = 4).
	tbSum := &Toolbox{
		Branch:              branch,
		Phase:               PhaseMain,
		HasVerbatimBoundary: true,
		VerbatimStartFloor:  4,
	}
	searchOut := callTool(tbSum, "history_search", `{"query":"keyword"}`)
	if !strings.Contains(searchOut, "SECRET_ZERO") || !strings.Contains(searchOut, "SECRET_THREE") {
		t.Fatalf("history_search missing summarized floors: %q", searchOut)
	}
	if strings.Contains(searchOut, "VERBATIM_FOUR") || strings.Contains(searchOut, "VERBATIM_FIVE") {
		t.Fatalf("history_search leaked verbatim floor text: %q", searchOut)
	}
	if !strings.Contains(searchOut, "#4") || !strings.Contains(searchOut, "#5") {
		t.Fatalf("history_search missing verbatim floor number hint: %q", searchOut)
	}

	readMix := callTool(tbSum, "history_read", `{"from":2,"to":5}`)
	if !strings.Contains(readMix, "SECRET_THREE") {
		t.Fatalf("history_read missing summarized #3: %q", readMix)
	}
	if strings.Contains(readMix, "HIDDEN_TWO") {
		t.Fatalf("history_read leaked hidden #2: %q", readMix)
	}
	if strings.Contains(readMix, "VERBATIM_FOUR") || strings.Contains(readMix, "VERBATIM_FIVE") {
		t.Fatalf("history_read leaked verbatim floor text: %q", readMix)
	}
	if !strings.Contains(readMix, "#4–#5") {
		t.Fatalf("history_read missing verbatim range note: %q", readMix)
	}

	readOnlyVerb := callTool(tbSum, "history_read", `{"from":4,"to":5}`)
	if strings.Contains(readOnlyVerb, "VERBATIM_") || !strings.Contains(readOnlyVerb, "#4–#5") {
		t.Fatalf("history_read(only verbatim) = %q", readOnlyVerb)
	}
}

func TestRunTurnRecordsPruneAnchorAndReviewInstruction(t *testing.T) {
	if strings.Contains(reviewInstruction, "必要时使用 history_search") {
		t.Fatalf("reviewInstruction not updated for I.4: %q", reviewInstruction)
	}
	if !strings.Contains(reviewInstruction, "楼层范围说明") {
		t.Fatalf("reviewInstruction missing range note reference: %q", reviewInstruction)
	}

	ctx := context.Background()
	st, db, ch, lore, chat, conn := setupTurnTest(t)
	a0 := &model.Message{ChatID: chat.ID, Role: "assistant", Content: "Hi", Status: "committed", StatePatchPruneAnchor: true}
	_ = st.AppendMessage(ctx, a0)
	u1 := &model.Message{ChatID: chat.ID, ParentID: &a0.ID, Role: "user", Content: "Go", Status: "committed"}
	_ = st.AppendMessage(ctx, u1)
	branch, _ := st.Branch(ctx, u1.ID)

	fakeRun := func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		out := make(chan llm.Event, 2)
		out <- llm.Event{Kind: llm.EventText, Step: 1, Text: "Done."}
		out <- llm.Event{Kind: llm.EventDone}
		close(out)
		return out, nil
	}
	RunTurn(ctx, TurnInput{
		Store:                   st,
		Log:                     slog.New(slog.NewTextHandler(io.Discard, nil)),
		RunFn:                   fakeRun,
		Chat:                    chat,
		Character:               ch,
		Lore:                    lore,
		Branch:                  branch,
		StatePatchPruneAnchorID: a0.ID,
		Target:                  conn,
		Model:                   conn.Model,
		ParentMsgID:             u1.ID,
		MaxSteps:                2,
	}, func(Event) {})

	var run model.AgentRun
	if err := db.Where("kind = ? AND message_id = ?", "turn", u1.ID).First(&run).Error; err != nil {
		t.Fatalf("query run: %v", err)
	}
	if run.StatePatchPruneAnchorID == nil || *run.StatePatchPruneAnchorID != a0.ID {
		t.Fatalf("StatePatchPruneAnchorID = %v, want %d", run.StatePatchPruneAnchorID, a0.ID)
	}
}
