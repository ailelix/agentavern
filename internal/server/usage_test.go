package server_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/ailelix/AgenTavern/internal/agent"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func seedUsageChat(t *testing.T, env *testEnv) (*model.Chat, *model.Message, *model.Message) {
	t.Helper()
	ctx := context.Background()

	g := &store.CharacterGraph{
		Character: &model.Character{Name: "Alice"},
	}
	if err := env.store.CreateCharacterGraph(ctx, g); err != nil {
		t.Fatalf("CreateCharacterGraph: %v", err)
	}
	chat := &model.Chat{CharacterID: g.Character.ID, Title: "Usage Chat"}
	if err := env.store.CreateChat(ctx, chat); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	user1 := &model.Message{ChatID: chat.ID, Role: "user", Content: "Hi", Status: "committed"}
	if err := env.store.AppendMessage(ctx, user1); err != nil {
		t.Fatalf("AppendMessage user1: %v", err)
	}
	asst1 := &model.Message{ChatID: chat.ID, ParentID: &user1.ID, Role: "assistant", Content: "Hello!", Status: "committed"}
	if err := env.store.AppendMessage(ctx, asst1); err != nil {
		t.Fatalf("AppendMessage asst1: %v", err)
	}
	user2 := &model.Message{ChatID: chat.ID, ParentID: &asst1.ID, Role: "user", Content: "Next?", Status: "committed"}
	if err := env.store.AppendMessage(ctx, user2); err != nil {
		t.Fatalf("AppendMessage user2: %v", err)
	}
	asst2 := &model.Message{ChatID: chat.ID, ParentID: &user2.ID, Role: "assistant", Content: "Sure.", Status: "committed"}
	if err := env.store.AppendMessage(ctx, asst2); err != nil {
		t.Fatalf("AppendMessage asst2: %v", err)
	}

	return chat, asst1, asst2
}

func TestChatUsageMixedModels(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()
	chat, asst1, asst2 := seedUsageChat(t, env)

	bd1, _ := json.Marshal(agent.ContextBreakdown{
		PromptTokens: 100,
		Exact:        true,
		Categories:   map[string]int64{"system": 40, "history": 60},
		Requests:     1,
	})
	bd2, _ := json.Marshal(agent.ContextBreakdown{
		PromptTokens: 240,
		Exact:        true,
		Categories:   map[string]int64{"system": 40, "history": 200},
		Requests:     2,
		ReviewUsage:  model.TokenUsage{Input: 50, Output: 10},
	})

	costA := 0.5
	costComp := 0.1
	earlier := asst1.CreatedAt.Add(-time.Second)
	earlier2 := asst2.CreatedAt.Add(-time.Second)

	runs := []*model.AgentRun{
		{
			CreatedAt:        earlier,
			ChatID:           chat.ID,
			MessageID:        asst1.ParentID,
			Kind:             "turn",
			Status:           "done",
			Model:            "a",
			Usage:            model.TokenUsage{Input: 80, CacheRead: 20, Output: 15},
			CostUSD:          &costA,
			CostSource:       "upstream",
			ContextBreakdown: model.LongText(bd1),
		},
		{
			CreatedAt:        earlier2,
			ChatID:           chat.ID,
			MessageID:        asst2.ParentID,
			Kind:             "turn",
			Status:           "done",
			Model:            "b",
			Usage:            model.TokenUsage{Input: 240, Output: 25},
			CostUSD:          nil,
			ContextBreakdown: model.LongText(bd2),
		},
		{
			ChatID:  chat.ID,
			Kind:    "compaction",
			Status:  "done",
			Model:   "a",
			Usage:   model.TokenUsage{Input: 100, Output: 30},
			CostUSD: &costComp,
			// Legacy empty CostSource must be treated as estimated.
		},
	}
	for _, r := range runs {
		if err := env.store.CreateAgentRun(ctx, r); err != nil {
			t.Fatalf("CreateAgentRun: %v", err)
		}
	}

	code, body := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/chats/"+strconv.FormatUint(chat.ID, 10)+"/usage", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /usage status = %d, body = %s", code, body)
	}

	var resp struct {
		Context *struct {
			MessageID         uint64                 `json:"message_id"`
			Floor             int                    `json:"floor"`
			Model             string                 `json:"model"`
			Breakdown         agent.ContextBreakdown `json:"breakdown"`
			ContextWindow     *int                   `json:"context_window"`
			CompactionTrigger *int                   `json:"compaction_trigger"`
		} `json:"context"`
		Totals struct {
			Turns        int              `json:"turns"`
			Runs         int              `json:"runs"`
			Usage        model.TokenUsage `json:"usage"`
			CostUSD      *float64         `json:"cost_usd"`
			CostSource   string           `json:"cost_source"`
			UnpricedRuns int              `json:"unpriced_runs"`
			CacheHitRate *float64         `json:"cache_hit_rate"`
		} `json:"totals"`
		ByModel []struct {
			Model      string           `json:"model"`
			Turns      int              `json:"turns"`
			Runs       int              `json:"runs"`
			Usage      model.TokenUsage `json:"usage"`
			CostUSD    *float64         `json:"cost_usd"`
			CostSource string           `json:"cost_source"`
		} `json:"by_model"`
		ByKind []struct {
			Kind       string           `json:"kind"`
			Runs       int              `json:"runs"`
			Usage      model.TokenUsage `json:"usage"`
			CostUSD    *float64         `json:"cost_usd"`
			CostSource string           `json:"cost_source"`
		} `json:"by_kind"`
		ReviewUsage model.TokenUsage `json:"review_usage"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("unmarshal usage: %v", err)
	}

	if resp.Totals.Turns != 2 || resp.Totals.Runs != 3 {
		t.Fatalf("totals turns/runs = %d/%d, want 2/3", resp.Totals.Turns, resp.Totals.Runs)
	}
	if resp.Totals.CostUSD == nil || math.Abs(*resp.Totals.CostUSD-0.6) > 1e-9 {
		t.Fatalf("totals.cost_usd = %v, want 0.6", resp.Totals.CostUSD)
	}
	if resp.Totals.CostSource != "mixed" {
		t.Fatalf("totals.cost_source = %q, want mixed (upstream + legacy empty)", resp.Totals.CostSource)
	}
	if resp.Totals.UnpricedRuns != 1 {
		t.Fatalf("totals.unpriced_runs = %d, want 1", resp.Totals.UnpricedRuns)
	}
	if len(resp.ByModel) != 2 || resp.ByModel[0].Model != "a" {
		t.Fatalf("by_model = %+v, want [0].model == a", resp.ByModel)
	}
	if resp.ByModel[0].CostSource != "mixed" {
		t.Fatalf("by_model[0].cost_source = %q, want mixed", resp.ByModel[0].CostSource)
	}
	for _, k := range resp.ByKind {
		if k.Kind == "turn" && k.CostSource != "upstream" {
			t.Fatalf("by_kind turn cost_source = %q, want upstream", k.CostSource)
		}
		if k.Kind == "compaction" && k.CostSource != "estimated" {
			t.Fatalf("by_kind compaction cost_source = %q, want estimated (legacy empty)", k.CostSource)
		}
	}
	if resp.Context == nil || resp.Context.MessageID != asst2.ID {
		t.Fatalf("context = %+v, want message_id = %d", resp.Context, asst2.ID)
	}
	if resp.ReviewUsage.Input != 50 || resp.ReviewUsage.Output != 10 {
		t.Fatalf("review_usage = %+v, want {Input:50 Output:10}", resp.ReviewUsage)
	}
}

func TestMessageMetricsContext(t *testing.T) {
	env := setupTestServer(t, "")
	ctx := context.Background()
	chat, asst1, asst2 := seedUsageChat(t, env)

	bd1, _ := json.Marshal(agent.ContextBreakdown{
		PromptTokens: 123,
		Exact:        true,
		Categories:   map[string]int64{"system": 123},
		Requests:     1,
	})

	if err := env.store.CreateAgentRun(ctx, &model.AgentRun{
		CreatedAt:        asst1.CreatedAt.Add(-time.Second),
		ChatID:           chat.ID,
		MessageID:        asst1.ParentID,
		Kind:             "turn",
		Status:           "done",
		Model:            "m1",
		Usage:            model.TokenUsage{Input: 123, Output: 5},
		ContextBreakdown: model.LongText(bd1),
	}); err != nil {
		t.Fatalf("CreateAgentRun 1: %v", err)
	}
	if err := env.store.CreateAgentRun(ctx, &model.AgentRun{
		CreatedAt: asst2.CreatedAt.Add(-time.Second),
		ChatID:    chat.ID,
		MessageID: asst2.ParentID,
		Kind:      "turn",
		Status:    "done",
		Model:     "m1",
		Usage:     model.TokenUsage{Input: 50, Output: 5},
	}); err != nil {
		t.Fatalf("CreateAgentRun 2: %v", err)
	}

	code, body := doJSON(t, env.client, http.MethodGet, env.ts.URL+"/api/chats/"+strconv.FormatUint(chat.ID, 10), nil)
	if code != http.StatusOK {
		t.Fatalf("GET /chats/:id status = %d, body = %s", code, body)
	}

	var detail struct {
		Messages []struct {
			ID      uint64 `json:"id"`
			Role    string `json:"role"`
			Metrics *struct {
				Context json.RawMessage `json:"context"`
			} `json:"metrics"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatalf("unmarshal chat detail: %v", err)
	}

	var saw1, saw2 bool
	for _, m := range detail.Messages {
		if m.ID == asst1.ID {
			saw1 = true
			if m.Metrics == nil {
				t.Fatalf("asst1 metrics is nil")
			}
			var bd agent.ContextBreakdown
			if err := json.Unmarshal(m.Metrics.Context, &bd); err != nil || bd.PromptTokens != 123 {
				t.Fatalf("asst1 metrics.context = %s, want prompt_tokens=123", string(m.Metrics.Context))
			}
		}
		if m.ID == asst2.ID {
			saw2 = true
			if m.Metrics == nil {
				t.Fatalf("asst2 metrics is nil")
			}
			if string(m.Metrics.Context) != "null" {
				t.Fatalf("asst2 metrics.context = %s, want null", string(m.Metrics.Context))
			}
		}
	}
	if !saw1 || !saw2 {
		t.Fatalf("missing assistant messages in response: saw1=%v saw2=%v", saw1, saw2)
	}
}
