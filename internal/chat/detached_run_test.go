package chat

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
)

func TestDetachedRunSurvivesCallerCancel(t *testing.T) {
	baseCtx := context.Background()
	svc, st, _, charID := setupChatTest(t)

	release := make(chan struct{})
	svc.stream = func(ctx context.Context, _ *llm.Target, _ llm.Request) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, 8)
		go func() {
			defer close(ch)
			for i := 1; i <= 3; i++ {
				select {
				case <-ctx.Done():
					ch <- llm.Event{Kind: llm.EventError, Err: ctx.Err()}
					return
				case ch <- llm.Event{Kind: llm.EventText, Text: fmt.Sprintf("part%d ", i)}:
				}
				if i == 1 {
					<-release
				}
			}
			ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return ch, nil
	}

	chatObj, err := svc.CreateChat(baseCtx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	reqCtx, cancel := context.WithCancel(baseCtx)
	sub, err := svc.Send(reqCtx, chatObj.ID, "Hello detached")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	// Wait for the first delta, then cancel caller ctx and unsubscribe.
	var first SeqEvent
	select {
	case ev, ok := <-sub.C:
		if !ok {
			t.Fatal("subscription closed before first event")
		}
		first = ev
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first event")
	}
	if first.Seq != 1 || first.Kind != "delta" {
		t.Fatalf("unexpected first event: %+v", first)
	}

	cancel()
	sub.Cancel()
	close(release)

	// Re-attach and wait for completion.
	sub2, info, ok := svc.Attach(chatObj.ID)
	if !ok {
		t.Fatal("expected live run to still be available")
	}
	if info.Kind != "send" {
		t.Fatalf("LiveInfo.Kind = %q, want send", info.Kind)
	}

	var doneMsg *model.Message
	for ev := range sub2.C {
		if ev.Kind == "error" {
			t.Fatalf("unexpected error after caller cancel: %v", ev.Err)
		}
		if ev.Kind == "done" {
			doneMsg = ev.Message
		}
	}
	if doneMsg == nil || string(doneMsg.Content) != "part1 part2 part3 " {
		t.Fatalf("unexpected committed message: %+v", doneMsg)
	}

	updated, err := st.GetChat(baseCtx, chatObj.ID)
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if updated.CurrentLeafID == nil || *updated.CurrentLeafID != doneMsg.ID {
		t.Fatalf("CurrentLeafID = %v, want %d", updated.CurrentLeafID, doneMsg.ID)
	}
}

func TestDetachedAttachReplaysThenStreams(t *testing.T) {
	ctx := context.Background()
	svc, _, _, charID := setupChatTest(t)

	halfway := make(chan struct{})
	proceed := make(chan struct{})
	svc.stream = func(_ context.Context, _ *llm.Target, _ llm.Request) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, 8)
		go func() {
			defer close(ch)
			ch <- llm.Event{Kind: llm.EventText, Text: "a"}
			ch <- llm.Event{Kind: llm.EventText, Text: "b"}
			close(halfway)
			<-proceed
			ch <- llm.Event{Kind: llm.EventText, Text: "c"}
			ch <- llm.Event{Kind: llm.EventText, Text: "d"}
			ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return ch, nil
	}

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	sub1, err := svc.Send(ctx, chatObj.ID, "Stream test")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	<-halfway

	// Ensure first two events are already buffered before attaching sub2.
	var evs1 []SeqEvent
	for len(evs1) < 2 {
		evs1 = append(evs1, <-sub1.C)
	}

	sub2, info, ok := svc.Attach(chatObj.ID)
	if !ok {
		t.Fatal("expected active live run")
	}
	if info.Done {
		t.Fatal("expected LiveInfo.Done == false while running")
	}

	close(proceed)

	var evs2 []SeqEvent
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for ev := range sub1.C {
			evs1 = append(evs1, ev)
		}
	}()
	go func() {
		defer wg.Done()
		for ev := range sub2.C {
			evs2 = append(evs2, ev)
		}
	}()
	wg.Wait()

	if len(evs1) == 0 || len(evs1) != len(evs2) {
		t.Fatalf("event count mismatch: sub1=%d sub2=%d", len(evs1), len(evs2))
	}
	for i := range evs1 {
		if evs1[i].Seq != i+1 || evs2[i].Seq != i+1 {
			t.Fatalf("seq mismatch at %d: sub1=%d sub2=%d want=%d", i, evs1[i].Seq, evs2[i].Seq, i+1)
		}
		if evs1[i].Kind != evs2[i].Kind || evs1[i].Text != evs2[i].Text {
			t.Fatalf("event mismatch at %d: sub1=%+v sub2=%+v", i, evs1[i], evs2[i])
		}
	}
	if evs2[len(evs2)-1].Kind != "done" {
		t.Fatalf("last event = %+v, want done", evs2[len(evs2)-1])
	}
}

func TestDetachedAttachAfterDoneWithinRetention(t *testing.T) {
	ctx := context.Background()
	svc, _, _, charID := setupChatTest(t)
	svc.liveRetentionDur = 120 * time.Millisecond

	stubSimpleReply(svc, "All done")
	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	sub, err := svc.Send(ctx, chatObj.ID, "Hello")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	var orig []SeqEvent
	for ev := range sub.C {
		orig = append(orig, ev)
	}
	if len(orig) == 0 || orig[len(orig)-1].Kind != "done" {
		t.Fatalf("expected original stream ending with done, got %+v", orig)
	}

	// Immediately attach within retention window.
	replaySub, info, ok := svc.Attach(chatObj.ID)
	if !ok {
		t.Fatal("expected Attach to succeed within retention window")
	}
	if !info.Done {
		t.Fatal("expected LiveInfo.Done == true after completion")
	}

	var replayed []SeqEvent
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev := range replaySub.C {
			replayed = append(replayed, ev)
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Attach after done hung instead of closing after replay")
	}

	if len(replayed) != len(orig) {
		t.Fatalf("replayed len = %d, want %d", len(replayed), len(orig))
	}
	for i := range orig {
		if replayed[i].Seq != orig[i].Seq || replayed[i].Kind != orig[i].Kind || replayed[i].Text != orig[i].Text {
			t.Fatalf("replay[%d] = %+v, want %+v", i, replayed[i], orig[i])
		}
	}

	// Wait for retention to expire.
	time.Sleep(220 * time.Millisecond)
	if _, _, ok := svc.Attach(chatObj.ID); ok {
		t.Fatal("expected Attach to return false after retention expired")
	}
	if _, ok := svc.Live(chatObj.ID); ok {
		t.Fatal("expected Live to return false after retention expired")
	}
}

func TestDetachedStopCancels(t *testing.T) {
	ctx := context.Background()
	svc, _, db, charID := setupChatTest(t)

	started := make(chan struct{})
	svc.stream = func(runCtx context.Context, _ *llm.Target, _ llm.Request) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, 2)
		go func() {
			defer close(ch)
			ch <- llm.Event{Kind: llm.EventText, Text: "partial"}
			close(started)
			<-runCtx.Done()
			ch <- llm.Event{Kind: llm.EventError, Err: runCtx.Err()}
		}()
		return ch, nil
	}

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	sub, err := svc.Send(ctx, chatObj.ID, "Long turn")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	<-started

	if !svc.Stop(chatObj.ID) {
		t.Fatal("expected Stop to return true during active run")
	}

	var gotErr bool
	for ev := range sub.C {
		if ev.Kind == "error" {
			gotErr = true
		}
	}
	if !gotErr {
		t.Fatal("expected error event after Stop")
	}

	var run model.AgentRun
	if err := db.Where("chat_id = ?", chatObj.ID).First(&run).Error; err != nil {
		t.Fatalf("query AgentRun: %v", err)
	}
	if run.Status != "cancelled" {
		t.Fatalf("AgentRun.Status = %q, want cancelled", run.Status)
	}

	if svc.Stop(chatObj.ID) {
		t.Fatal("expected Stop to return false after completion")
	}

	// Must be able to immediately Send again.
	stubSimpleReply(svc, "Recovered")
	sub2, err := svc.Send(ctx, chatObj.ID, "After stop")
	if err != nil {
		t.Fatalf("Send immediately after Stop failed: %v", err)
	}
	var gotDone bool
	for ev := range sub2.C {
		if ev.Kind == "done" {
			gotDone = true
		}
	}
	if !gotDone {
		t.Fatal("expected second Send after Stop to finish with done")
	}
}

func TestDetachedSlowSubscriberDoesNotBlock(t *testing.T) {
	ctx := context.Background()
	svc, _, _, charID := setupChatTest(t)

	const totalDeltas = 400
	proceed := make(chan struct{})
	svc.stream = func(_ context.Context, _ *llm.Target, _ llm.Request) (<-chan llm.Event, error) {
		ch := make(chan llm.Event, totalDeltas+2)
		go func() {
			defer close(ch)
			<-proceed
			for i := 0; i < totalDeltas; i++ {
				ch <- llm.Event{Kind: llm.EventText, Text: "x"}
			}
			ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		}()
		return ch, nil
	}

	chatObj, err := svc.CreateChat(ctx, charID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	// Slow subscriber: never reads from subSlow.C.
	subSlow, err := svc.Send(ctx, chatObj.ID, "Burst")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	_ = subSlow

	// Fast subscriber.
	subFast, _, ok := svc.Attach(chatObj.ID)
	if !ok {
		t.Fatal("expected Attach to succeed")
	}

	close(proceed)

	deltas := 0
	var gotDone bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev := range subFast.C {
			switch ev.Kind {
			case "delta":
				deltas++
			case "done":
				gotDone = true
			case "error":
				t.Errorf("unexpected error: %v", ev.Err)
			}
		}
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("slow subscriber blocked the live run or fast subscriber")
	}
	if deltas != totalDeltas || !gotDone {
		t.Fatalf("fast subscriber got deltas=%d gotDone=%v, want %d and true", deltas, gotDone, totalDeltas)
	}
}
