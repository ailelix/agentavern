// Package jobs provides per-chat FIFO background job queues within a single process.
package jobs

import (
	"context"
	"log/slog"
	"sync"
)

type queuedJob struct {
	name string
	fn   func(ctx context.Context) error
}

type chatQueue struct {
	mu      sync.Mutex
	pending []queuedJob
	running bool
	idleCh  chan struct{}
}

// Queue runs submitted background tasks per chat in strict FIFO order.
type Queue struct {
	log   *slog.Logger
	mu    sync.Mutex
	chats map[uint64]*chatQueue
}

// NewQueue constructs a new in-process per-chat job queue.
func NewQueue(log *slog.Logger) *Queue {
	if log == nil {
		log = slog.Default()
	}
	return &Queue{
		log:   log,
		chats: make(map[uint64]*chatQueue),
	}
}

func (q *Queue) getOrCreate(chatID uint64) *chatQueue {
	q.mu.Lock()
	defer q.mu.Unlock()
	cq, ok := q.chats[chatID]
	if !ok {
		cq = &chatQueue{}
		q.chats[chatID] = cq
	}
	return cq
}

func (q *Queue) get(chatID uint64) *chatQueue {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.chats[chatID]
}

// Submit enqueues a background job onto chatID's FIFO queue.
func (q *Queue) Submit(chatID uint64, name string, fn func(ctx context.Context) error) {
	if fn == nil {
		return
	}
	cq := q.getOrCreate(chatID)
	cq.mu.Lock()
	cq.pending = append(cq.pending, queuedJob{name: name, fn: fn})
	if !cq.running {
		cq.running = true
		cq.idleCh = make(chan struct{})
		go q.runWorker(chatID, cq)
	}
	cq.mu.Unlock()
}

// Wait blocks until all currently running and queued jobs for chatID finish or ctx is canceled.
func (q *Queue) Wait(ctx context.Context, chatID uint64) error {
	cq := q.get(chatID)
	if cq == nil {
		return nil
	}
	for {
		cq.mu.Lock()
		if !cq.running && len(cq.pending) == 0 {
			cq.mu.Unlock()
			return nil
		}
		ch := cq.idleCh
		cq.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (q *Queue) runWorker(chatID uint64, cq *chatQueue) {
	for {
		cq.mu.Lock()
		if len(cq.pending) == 0 {
			cq.running = false
			if cq.idleCh != nil {
				close(cq.idleCh)
				cq.idleCh = nil
			}
			cq.mu.Unlock()
			return
		}
		job := cq.pending[0]
		cq.pending = cq.pending[1:]
		cq.mu.Unlock()

		q.execOne(chatID, job)
	}
}

func (q *Queue) execOne(chatID uint64, job queuedJob) {
	defer func() {
		if r := recover(); r != nil {
			q.log.Error("background job panicked", "chat_id", chatID, "job", job.name, "panic", r)
		}
	}()
	if err := job.fn(context.Background()); err != nil {
		q.log.Warn("background job failed", "chat_id", chatID, "job", job.name, "err", err)
	}
}
