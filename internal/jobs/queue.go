// Package jobs provides per-chat FIFO background job queues within a single process.
package jobs

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// JobInfo describes a queued or currently running background job.
type JobInfo struct {
	Name  string    `json:"name"`
	State string    `json:"state"` // "queued" | "running"
	Since time.Time `json:"since"`
}

type queuedJob struct {
	name  string
	fn    func(ctx context.Context) error
	since time.Time
}

type jobSub struct {
	ch     chan []JobInfo
	closed bool
}

type chatQueue struct {
	mu      sync.Mutex
	current *JobInfo
	pending []queuedJob
	running bool
	idleCh  chan struct{}
	subs    map[*jobSub]struct{}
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
		cq = &chatQueue{
			subs: make(map[*jobSub]struct{}),
		}
		q.chats[chatID] = cq
	}
	return cq
}

func (q *Queue) get(chatID uint64) *chatQueue {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.chats[chatID]
}

// Status returns the currently running and queued jobs for chatID.
func (q *Queue) Status(chatID uint64) []JobInfo {
	cq := q.get(chatID)
	if cq == nil {
		return []JobInfo{}
	}
	cq.mu.Lock()
	defer cq.mu.Unlock()
	return cq.statusLocked()
}

// Subscribe registers a listener for job state transitions on chatID.
// The returned channel has capacity 1; newer snapshots overwrite unread ones so
// the queue is never blocked. Call the returned function to unsubscribe.
func (q *Queue) Subscribe(chatID uint64) (<-chan []JobInfo, func()) {
	cq := q.getOrCreate(chatID)
	sub := &jobSub{
		ch: make(chan []JobInfo, 1),
	}
	cq.mu.Lock()
	if cq.subs == nil {
		cq.subs = make(map[*jobSub]struct{})
	}
	cq.subs[sub] = struct{}{}
	cq.mu.Unlock()

	cancel := func() {
		cq.mu.Lock()
		defer cq.mu.Unlock()
		if sub.closed {
			return
		}
		sub.closed = true
		delete(cq.subs, sub)
		close(sub.ch)
	}
	return sub.ch, cancel
}

func (cq *chatQueue) statusLocked() []JobInfo {
	total := len(cq.pending)
	if cq.current != nil {
		total++
	}
	out := make([]JobInfo, 0, total)
	if cq.current != nil {
		out = append(out, *cq.current)
	}
	for _, j := range cq.pending {
		out = append(out, JobInfo{
			Name:  j.name,
			State: "queued",
			Since: j.since,
		})
	}
	return out
}

func (cq *chatQueue) notifyLocked() {
	if len(cq.subs) == 0 {
		return
	}
	snap := cq.statusLocked()
	for sub := range cq.subs {
		if sub.closed {
			continue
		}
		copied := make([]JobInfo, len(snap))
		copy(copied, snap)
		select {
		case sub.ch <- copied:
		default:
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- copied:
			default:
			}
		}
	}
}

// Submit enqueues a background job onto chatID's FIFO queue.
func (q *Queue) Submit(chatID uint64, name string, fn func(ctx context.Context) error) {
	if fn == nil {
		return
	}
	cq := q.getOrCreate(chatID)
	cq.mu.Lock()
	cq.pending = append(cq.pending, queuedJob{
		name:  name,
		fn:    fn,
		since: time.Now(),
	})
	cq.notifyLocked()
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

// WaitAll blocks until all known chat queues drain or ctx is canceled.
func (q *Queue) WaitAll(ctx context.Context) error {
	q.mu.Lock()
	ids := make([]uint64, 0, len(q.chats))
	for id := range q.chats {
		ids = append(ids, id)
	}
	q.mu.Unlock()

	for _, id := range ids {
		if err := q.Wait(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (q *Queue) runWorker(chatID uint64, cq *chatQueue) {
	for {
		cq.mu.Lock()
		if len(cq.pending) == 0 {
			cq.current = nil
			cq.running = false
			if cq.idleCh != nil {
				close(cq.idleCh)
				cq.idleCh = nil
			}
			cq.notifyLocked()
			cq.mu.Unlock()
			return
		}
		job := cq.pending[0]
		cq.pending = cq.pending[1:]
		cq.current = &JobInfo{
			Name:  job.name,
			State: "running",
			Since: time.Now(),
		}
		cq.notifyLocked()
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
