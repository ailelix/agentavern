package jobs

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestQueueFIFOAndWait(t *testing.T) {
	q := NewQueue(nil)

	var mu sync.Mutex
	var order []int
	gate := make(chan struct{})

	q.Submit(1, "j1", func(ctx context.Context) error {
		<-gate
		mu.Lock()
		order = append(order, 1)
		mu.Unlock()
		return nil
	})
	q.Submit(1, "j2", func(ctx context.Context) error {
		mu.Lock()
		order = append(order, 2)
		mu.Unlock()
		return nil
	})
	q.Submit(1, "j3", func(ctx context.Context) error {
		mu.Lock()
		order = append(order, 3)
		mu.Unlock()
		return errors.New("non-fatal error")
	})

	// Wait timeout while j1 is blocked.
	shortCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := q.Wait(shortCtx, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}

	// Unblock j1 and wait for all jobs on chat 1.
	close(gate)
	waitCtx, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	if err := q.Wait(waitCtx, 1); err != nil {
		t.Fatalf("Wait failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(order) != 3 || order[0] != 1 || order[1] != 2 || order[2] != 3 {
		t.Fatalf("expected FIFO [1 2 3], got %v", order)
	}
	// Waiting on chat with no jobs returns immediately.
	if err := q.Wait(context.Background(), 999); err != nil {
		t.Fatalf("empty Wait failed: %v", err)
	}
}

func TestQueueSubscribeAndStatus(t *testing.T) {
	q := NewQueue(nil)

	if got := q.Status(42); len(got) != 0 {
		t.Fatalf("expected empty initial status, got %+v", got)
	}

	// Hold a setup blocker so the tracked job deterministically transitions queued -> running -> empty.
	blockerGate := make(chan struct{})
	blockerStarted := make(chan struct{})
	q.Submit(42, "state_extract", func(ctx context.Context) error {
		close(blockerStarted)
		<-blockerGate
		return nil
	})
	<-blockerStarted

	ch, unsub := q.Subscribe(42)
	defer unsub()

	jobGate := make(chan struct{})
	q.Submit(42, "memory_compaction", func(ctx context.Context) error {
		<-jobGate
		return nil
	})

	snapQueued := recvJobSnap(t, ch)
	if len(snapQueued) != 2 ||
		snapQueued[0].Name != "state_extract" || snapQueued[0].State != "running" ||
		snapQueued[1].Name != "memory_compaction" || snapQueued[1].State != "queued" {
		t.Fatalf("unexpected queued snapshot: %+v", snapQueued)
	}

	// Finish blocker so memory_compaction starts running.
	close(blockerGate)
	snapRunning := recvJobSnap(t, ch)
	if len(snapRunning) != 1 || snapRunning[0].Name != "memory_compaction" || snapRunning[0].State != "running" {
		t.Fatalf("unexpected running snapshot: %+v", snapRunning)
	}

	// Finish memory_compaction so queue becomes empty.
	close(jobGate)
	snapDone := recvJobSnap(t, ch)
	if len(snapDone) != 0 {
		t.Fatalf("expected empty snapshot after completion, got %+v", snapDone)
	}

	// Verify slow/unread subscriber never blocks queue due to capacity-1 overwrite.
	chSlow, unsubSlow := q.Subscribe(77)
	defer unsubSlow()
	slowGate := make(chan struct{})
	q.Submit(77, "memory_update", func(ctx context.Context) error {
		<-slowGate
		return nil
	})
	q.Submit(77, "state_extract", func(ctx context.Context) error { return nil })
	close(slowGate)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := q.WaitAll(ctx); err != nil {
		t.Fatalf("WaitAll: %v", err)
	}
	lastSlow := recvJobSnap(t, chSlow)
	if len(lastSlow) != 0 {
		t.Fatalf("expected latest overwritten snapshot to be empty, got %+v", lastSlow)
	}
}

func TestQueueSeparateLanesRunConcurrently(t *testing.T) {
	q := NewQueue(nil)

	compStarted := make(chan struct{})
	compRelease := make(chan struct{})
	extractDone := make(chan struct{})

	q.SubmitInLane(7, LaneCompaction, "memory_compaction", func(ctx context.Context) error {
		close(compStarted)
		<-compRelease
		return nil
	})
	<-compStarted

	ch, unsub := q.Subscribe(7)
	defer unsub()

	// Submit state_extract on LaneDefault while LaneCompaction is blocked.
	q.Submit(7, "state_extract", func(ctx context.Context) error {
		close(extractDone)
		return nil
	})

	// state_extract must complete without waiting for compaction.
	select {
	case <-extractDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("state_extract on LaneDefault was blocked by LaneCompaction")
	}

	// WaitLane(LaneDefault) must return promptly while compaction is still running.
	waitDefaultCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if err := q.WaitLane(waitDefaultCtx, 7, LaneDefault); err != nil {
		t.Fatalf("WaitLane(LaneDefault) failed while compaction blocked: %v", err)
	}

	// Status must still show the running compaction job.
	status := q.Status(7)
	if len(status) != 1 || status[0].Name != "memory_compaction" || status[0].State != "running" {
		t.Fatalf("unexpected status while compaction blocked: %+v", status)
	}

	// Wait (and WaitAll) must block until compaction also finishes.
	shortCtx, cancelShort := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancelShort()
	if err := q.Wait(shortCtx, 7); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected Wait to block on running compaction, got %v", err)
	}

	close(compRelease)
	waitAllCtx, cancelAll := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelAll()
	if err := q.WaitAll(waitAllCtx); err != nil {
		t.Fatalf("WaitAll failed: %v", err)
	}

	// Subscriber must eventually receive an empty snapshot once both lanes finish.
	for {
		snap := recvJobSnap(t, ch)
		if len(snap) == 0 {
			break
		}
	}
}

func recvJobSnap(t *testing.T, ch <-chan []JobInfo) []JobInfo {
	t.Helper()
	select {
	case snap, ok := <-ch:
		if !ok {
			t.Fatalf("subscription channel closed unexpectedly")
		}
		return snap
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for job subscription snapshot")
		return nil
	}
}
