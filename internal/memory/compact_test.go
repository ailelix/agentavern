package memory_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/agent"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/memory"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/store"
)

func setupMemoryTest(t *testing.T) (*store.Store, *gorm.DB, *model.Chat) {
	t.Helper()
	ctx := context.Background()

	dsn := filepath.Join(t.TempDir(), "memory.db")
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
	prov := &model.Provider{Name: "MemProv", Type: "openai_chat", APIKey: "sk-secret"}
	if err := st.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	prof := &model.ModelProfile{Name: "MemBG", ProviderID: prov.ID, ModelID: "gpt-mem"}
	if err := st.CreateProfile(ctx, prof); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := st.PutSetting(ctx, store.SettingDefaultProfile, strconv.FormatUint(prof.ID, 10)); err != nil {
		t.Fatalf("PutSetting main: %v", err)
	}

	ch := &model.Character{
		Name:        "Lyra",
		Description: "Archivist of the citadel.",
		FirstMes:    "欢迎来到图书馆。",
	}
	if err := st.CreateCharacterGraph(ctx, &store.CharacterGraph{Character: ch}); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}

	chatObj := &model.Chat{CharacterID: ch.ID, Title: ch.Name}
	if err := st.CreateChat(ctx, chatObj); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	greet := &model.Message{ChatID: chatObj.ID, Role: "assistant", Content: "欢迎来到图书馆。", Status: "committed"}
	if err := st.AppendMessage(ctx, greet); err != nil {
		t.Fatalf("AppendMessage greeting: %v", err)
	}
	return st, db, chatObj
}

func fixedMemoryJSON(abs string, from, to int) string {
	doc := memory.Document{
		Abstract: abs,
		Profiles: []memory.Profile{{Name: "Lyra", Traits: "细心"}},
		Relationships: []memory.Relationship{
			{A: "Lyra", B: "User", Relation: "同行者"},
		},
		Timeline: []memory.TimelineChapter{
			{
				Chapter: "序章",
				Entries: []memory.TimelineEntry{{Summary: "探索图书馆", From: from, To: to}},
			},
		},
		Items: []memory.Item{{Name: "银钥匙", Holder: "User", Note: "书库钥匙"}},
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

func streamTextOnce(text string) (<-chan llm.Event, error) {
	ch := make(chan llm.Event, 2)
	go func() {
		defer close(ch)
		ch <- llm.Event{Kind: llm.EventText, Text: text}
		ch <- llm.Event{Kind: llm.EventDone, Finish: "stop", Usage: model.TokenUsage{Input: 10, Output: 5}}
	}()
	return ch, nil
}

func TestCompactionHistoryReadAndBranchIsolation(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)

	// Tiny thresholds so compaction triggers cleanly on the first chunk (greet+u1+a1 = ~47),
	// leaving Turn 2 + Turn 3 (~61 <= 50+15) in the raw window.
	_ = st.PutSetting(ctx, store.SettingRawWindowTokens, "50")
	_ = st.PutSetting(ctx, store.SettingCompactionChunkTokens, "15")

	// Append 3 full turns onto branch after greeting (#0 assistant).
	appendTurn := func(userText, asstText string) (*model.Message, *model.Message) {
		cur, _ := st.GetChat(ctx, chatObj.ID)
		u := &model.Message{ChatID: chatObj.ID, ParentID: cur.CurrentLeafID, Role: "user", Content: model.LongText(userText), Status: "committed"}
		if err := st.AppendMessage(ctx, u); err != nil {
			t.Fatalf("append user: %v", err)
		}
		a := &model.Message{ChatID: chatObj.ID, ParentID: &u.ID, Role: "assistant", Content: model.LongText(asstText), Status: "committed"}
		if err := st.AppendMessage(ctx, a); err != nil {
			t.Fatalf("append assistant: %v", err)
		}
		return u, a
	}

	u1, a1 := appendTurn("第一回合的用户消息包含足够多的中文字用来测试压缩", "第一回合的回复同样包含较多中文叙述")
	_, a2 := appendTurn("第二回合继续探索地下室中的古老密室与书架", "第二回合发现了那把重要的钥匙和笔记")
	_, a3 := appendTurn("第三回合询问现在的最新线索", "第三回合的回答保持简短清晰")

	comp := memory.NewCompactor(st, nil, func(_ context.Context, _ *llm.Target, req llm.Request, tools []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		if len(tools) != 0 {
			t.Fatalf("expected 0 tools during compaction, got %d", len(tools))
		}
		return streamTextOnce(fixedMemoryJSON("压缩摘要：在旧图书馆开启了密室探索。", 0, 2))
	})
	if err := comp.MaybeCompact(ctx, chatObj.ID); err != nil {
		t.Fatalf("MaybeCompact: %v", err)
	}

	activeMem, err := st.LatestMemoryOnBranch(ctx, a3.ID)
	if err != nil {
		t.Fatalf("LatestMemoryOnBranch: %v", err)
	}
	if activeMem.Pending {
		t.Fatalf("expected non-Pending MemoryVersion")
	}
	if activeMem.AnchorMessageID != a1.ID {
		t.Fatalf("expected compaction anchor on assistant #2 (ID=%d), got %d (a2=%d)", a1.ID, activeMem.AnchorMessageID, a2.ID)
	}

	// Next prompt assembly: ② contains 【摘要】 and ③ only contains messages after anchor (no compacted messages).
	fullBranch, err := st.Branch(ctx, a3.ID)
	if err != nil {
		t.Fatalf("Branch: %v", err)
	}
	rawWin := append(memory.RawWindow(fullBranch, activeMem), model.Message{Role: "user", Content: "下一步怎么做？"})
	charObj, _ := st.GetCharacter(ctx, chatObj.CharacterID)
	built, err := prompt.Build(prompt.Input{
		Character: charObj,
		Branch:    rawWin,
		Memory:    activeMem,
	})
	if err != nil {
		t.Fatalf("prompt.Build: %v", err)
	}
	sys := built.Request.Messages[0]
	if len(sys.Parts) < 2 || !strings.Contains(sys.Parts[1].Text, "【摘要】") || !strings.Contains(sys.Parts[1].Text, "压缩摘要") {
		t.Fatalf("expected 【摘要】 in ② system part 1, got %+v", sys.Parts)
	}
	for _, msg := range built.Request.Messages {
		if msg.Role == "user" || msg.Role == "assistant" {
			for _, p := range msg.Parts {
				if strings.Contains(p.Text, "第一回合的用户消息") || strings.Contains(p.Text, "欢迎来到图书馆") {
					t.Fatalf("compacted message leaked into ③ history: %q", p.Text)
				}
			}
		}
	}

	// 2. history_read still reads compacted floor #0 and #1 by original floor numbers on full branch.
	tb := &agent.Toolbox{Branch: fullBranch}
	var histRead llm.Tool
	for _, tl := range tb.MainTurnTools() {
		if tl.Name == "history_read" {
			histRead = tl
		}
	}
	readOut, err := histRead.Execute(ctx, json.RawMessage(`{"from":0,"to":2}`))
	if err != nil {
		t.Fatalf("history_read: %v", err)
	}
	if !strings.Contains(readOut, "#0 assistant：欢迎来到图书馆") || !strings.Contains(readOut, "#1 user：第一回合的用户消息") {
		t.Fatalf("expected compacted floors readable via history_read, got %q", readOut)
	}

	// 5. Branching: Swipe under u1 (before compaction anchor a1) cannot see a1's MemoryVersion.
	altAsst := &model.Message{ChatID: chatObj.ID, ParentID: &u1.ID, Role: "assistant", Content: "分歧路线回复", Status: "committed"}
	if err := st.AppendMessage(ctx, altAsst); err != nil {
		t.Fatalf("append alt swipe: %v", err)
	}
	if mv, err := st.LatestMemoryOnBranch(ctx, altAsst.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expected ErrRecordNotFound on pre-anchor swipe branch, got mv=%+v err=%v", mv, err)
	}

	var compRuns int64
	db.Model(&model.AgentRun{}).Where("chat_id = ? AND kind = ? AND status = ?", chatObj.ID, "compaction", "done").Count(&compRuns)
	if compRuns != 1 {
		t.Fatalf("expected 1 completed compaction run, got %d", compRuns)
	}
}

func TestCompactionJSONRetryAndDoubleFailure(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)
	_ = st.PutSetting(ctx, store.SettingRawWindowTokens, "12")
	_ = st.PutSetting(ctx, store.SettingCompactionChunkTokens, "12")

	ch, _ := st.GetChat(ctx, chatObj.ID)
	u1 := &model.Message{ChatID: chatObj.ID, ParentID: ch.CurrentLeafID, Role: "user", Content: "一二三四五六七八九十", Status: "committed"}
	_ = st.AppendMessage(ctx, u1)
	a1 := &model.Message{ChatID: chatObj.ID, ParentID: &u1.ID, Role: "assistant", Content: "一二三四五六七八九十", Status: "committed"}
	_ = st.AppendMessage(ctx, a1)
	u2 := &model.Message{ChatID: chatObj.ID, ParentID: &a1.ID, Role: "user", Content: "最近一轮问题文本内容", Status: "committed"}
	_ = st.AppendMessage(ctx, u2)
	a2 := &model.Message{ChatID: chatObj.ID, ParentID: &u2.ID, Role: "assistant", Content: "最近一轮回复文本内容", Status: "committed"}
	_ = st.AppendMessage(ctx, a2)

	// Case A: fail twice -> returns error, no MemoryVersion created, AgentRun status=error.
	var failCalls atomic.Int32
	failComp := memory.NewCompactor(st, nil, func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		failCalls.Add(1)
		return streamTextOnce("NOT_JSON_AT_ALL")
	})
	if err := failComp.MaybeCompact(ctx, chatObj.ID); err == nil {
		t.Fatalf("expected error after double JSON parse failure")
	}
	if failCalls.Load() != 2 {
		t.Fatalf("expected 2 LLM attempts (initial + 1 retry), got %d", failCalls.Load())
	}
	var mvCnt int64
	db.Model(&model.MemoryVersion{}).Where("chat_id = ?", chatObj.ID).Count(&mvCnt)
	if mvCnt != 0 {
		t.Fatalf("expected 0 MemoryVersion after failure, got %d", mvCnt)
	}
	var errRuns int64
	db.Model(&model.AgentRun{}).Where("chat_id = ? AND kind = ? AND status = ?", chatObj.ID, "compaction", "error").Count(&errRuns)
	if errRuns != 1 {
		t.Fatalf("expected 1 error AgentRun, got %d", errRuns)
	}

	// Case B: first invalid JSON, second retry valid JSON -> succeeds.
	var retryCalls atomic.Int32
	retryComp := memory.NewCompactor(st, nil, func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		n := retryCalls.Add(1)
		if n == 1 {
			return streamTextOnce("oops invalid")
		}
		last := req.Messages[len(req.Messages)-1].Parts[0].Text
		if !strings.Contains(last, "不是合法 JSON") {
			t.Fatalf("expected retry correction prompt, got %q", last)
		}
		return streamTextOnce(fixedMemoryJSON("重试成功摘要", 0, 2))
	})
	if err := retryComp.MaybeCompact(ctx, chatObj.ID); err != nil {
		t.Fatalf("MaybeCompact retry should succeed: %v", err)
	}
	db.Model(&model.MemoryVersion{}).Where("chat_id = ?", chatObj.ID).Count(&mvCnt)
	if mvCnt != 1 {
		t.Fatalf("expected 1 MemoryVersion after retry success, got %d", mvCnt)
	}
}

func TestEveryReplyModePromotesPendingWithoutExtraLLM(t *testing.T) {
	ctx := context.Background()
	st, db, chatObj := setupMemoryTest(t)

	_ = st.PutSetting(ctx, store.SettingMemoryUpdateMode, "every_reply")
	_ = st.PutSetting(ctx, store.SettingRawWindowTokens, "18")
	_ = st.PutSetting(ctx, store.SettingCompactionChunkTokens, "10")

	var llmCalls atomic.Int32
	comp := memory.NewCompactor(st, nil, func(_ context.Context, _ *llm.Target, _ llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		n := int(llmCalls.Add(1))
		return streamTextOnce(fixedMemoryJSON("增量摘要 v"+strconv.Itoa(n), 0, n*2))
	})

	// Turn 1: still below compaction threshold -> Pending created, active non-Pending memory absent.
	ch, _ := st.GetChat(ctx, chatObj.ID)
	u1 := &model.Message{ChatID: chatObj.ID, ParentID: ch.CurrentLeafID, Role: "user", Content: "第一轮对话较短的内容", Status: "committed"}
	_ = st.AppendMessage(ctx, u1)
	a1 := &model.Message{ChatID: chatObj.ID, ParentID: &u1.ID, Role: "assistant", Content: "第一轮较短的回复内容", Status: "committed"}
	_ = st.AppendMessage(ctx, a1)
	if err := comp.ProcessAfterTurn(ctx, chatObj.ID, a1.ID); err != nil {
		t.Fatalf("ProcessAfterTurn 1: %v", err)
	}
	if llmCalls.Load() != 1 {
		t.Fatalf("expected 1 LLM call (memory_update) on turn 1, got %d", llmCalls.Load())
	}
	if _, err := st.LatestMemoryOnBranch(ctx, a1.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expected ② active memory unchanged (Pending excluded), got err=%v", err)
	}
	pending1, err := st.LatestAnyMemoryOnBranch(ctx, a1.ID)
	if err != nil || !pending1.Pending {
		t.Fatalf("expected Pending MemoryVersion on turn 1, got mv=%+v err=%v", pending1, err)
	}

	// Turn 2 crosses threshold (raw > 28): triggers memory_update (LLM call #2),
	// then promotes Pending -> Pending=false WITHOUT a 3rd LLM call!
	u2 := &model.Message{ChatID: chatObj.ID, ParentID: &a1.ID, Role: "user", Content: "第二轮用户发出足够长的消息内容来超出窗口限制阈值", Status: "committed"}
	_ = st.AppendMessage(ctx, u2)
	a2 := &model.Message{ChatID: chatObj.ID, ParentID: &u2.ID, Role: "assistant", Content: "第二轮回复也写出更多内容以确保达到压缩阈值", Status: "committed"}
	_ = st.AppendMessage(ctx, a2)

	// Keep raw window smaller than total so MaybeCompact promotes pending after turn 2 while leaving turn 2 remaining; add Turn 3 as latest uncompacted turn.
	u3 := &model.Message{ChatID: chatObj.ID, ParentID: &a2.ID, Role: "user", Content: "第三轮新问题", Status: "committed"}
	_ = st.AppendMessage(ctx, u3)
	a3 := &model.Message{ChatID: chatObj.ID, ParentID: &u3.ID, Role: "assistant", Content: "第三轮新回复", Status: "committed"}
	_ = st.AppendMessage(ctx, a3)

	if err := comp.ProcessAfterTurn(ctx, chatObj.ID, a3.ID); err != nil {
		t.Fatalf("ProcessAfterTurn 2: %v", err)
	}
	if llmCalls.Load() != 2 {
		t.Fatalf("expected promotion without extra LLM call (total calls=2), got %d", llmCalls.Load())
	}

	committed, err := st.LatestMemoryOnBranch(ctx, a3.ID)
	if err != nil || committed.Pending {
		t.Fatalf("expected promoted non-Pending memory version, got mv=%+v err=%v", committed, err)
	}
	if committed.Abstract != "增量摘要 v2" {
		t.Fatalf("expected promoted Abstract from latest Pending version, got %q", committed.Abstract)
	}

	var updateRuns int64
	db.Model(&model.AgentRun{}).Where("chat_id = ? AND kind = ? AND status = ?", chatObj.ID, "memory_update", "done").Count(&updateRuns)
	if updateRuns != 2 {
		t.Fatalf("expected 2 memory_update runs, got %d", updateRuns)
	}
}

func TestCompactionUsesProvidedPrompt(t *testing.T) {
	ctx := context.Background()
	st, _, chatObj := setupMemoryTest(t)

	_ = st.PutSetting(ctx, store.SettingRawWindowTokens, "20")
	_ = st.PutSetting(ctx, store.SettingCompactionChunkTokens, "10")

	cur, _ := st.GetChat(ctx, chatObj.ID)
	u1 := &model.Message{ChatID: chatObj.ID, ParentID: cur.CurrentLeafID, Role: "user", Content: model.LongText(strings.Repeat("对话内容", 20)), Status: "committed"}
	_ = st.AppendMessage(ctx, u1)
	a1 := &model.Message{ChatID: chatObj.ID, ParentID: &u1.ID, Role: "assistant", Content: model.LongText(strings.Repeat("回复内容", 20)), Status: "committed"}
	_ = st.AppendMessage(ctx, a1)
	u2 := &model.Message{ChatID: chatObj.ID, ParentID: &a1.ID, Role: "user", Content: "第二回合问题", Status: "committed"}
	_ = st.AppendMessage(ctx, u2)
	a2 := &model.Message{ChatID: chatObj.ID, ParentID: &u2.ID, Role: "assistant", Content: "第二回合回答", Status: "committed"}
	_ = st.AppendMessage(ctx, a2)

	const customPrompt = "CUSTOM COMPACTION SYSTEM PROMPT"
	var gotSystem string
	comp := memory.NewCompactor(st, nil, func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		if len(req.Messages) > 0 && req.Messages[0].Role == "system" && len(req.Messages[0].Parts) > 0 {
			gotSystem = req.Messages[0].Parts[0].Text
		}
		return streamTextOnce(fixedMemoryJSON("custom", 0, 1))
	})
	comp.SystemPrompt = customPrompt

	if err := comp.MaybeCompact(ctx, chatObj.ID); err != nil {
		t.Fatalf("MaybeCompact: %v", err)
	}
	if gotSystem != customPrompt {
		t.Fatalf("system prompt = %q, want %q", gotSystem, customPrompt)
	}
}
