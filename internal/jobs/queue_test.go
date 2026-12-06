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
