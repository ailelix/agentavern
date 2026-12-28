// Package jobs provides per-chat FIFO background job queues within a single process.
package jobs

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"
)

const (
	// LaneDefault runs turn-blocking background jobs such as state extraction and global user profile updates.
	LaneDefault = "default"
	// LaneCompaction runs memory compaction and every_reply memory updates independently of state extraction.
	LaneCompaction = "compaction"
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

type laneState struct {
	current *JobInfo
	pending []queuedJob
	running bool
	idleCh  chan struct{}
}

type chatQueue struct {
	mu    sync.Mutex
	lanes map[string]*laneState
	subs  map[*jobSub]struct{}
}

// Queue runs submitted background tasks per chat in strict FIFO order within each lane.
// Different lanes for the same chat execute concurrently.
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
			lanes: make(map[string]*laneState),
			subs:  make(map[*jobSub]struct{}),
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

func (cq *chatQueue) laneLocked(lane string) *laneState {
	if lane == "" {
		lane = LaneDefault
	}
	if cq.lanes == nil {
		cq.lanes = make(map[string]*laneState)
	}
	ls, ok := cq.lanes[lane]
	if !ok {
		ls = &laneState{}
		cq.lanes[lane] = ls
	}
	return ls
}

func (cq *chatQueue) laneNamesLocked() []string {
	names := make([]string, 0, len(cq.lanes))
	for k := range cq.lanes {
		names = append(names, k)
	}
	rank := func(l string) int {
		switch l {
		case LaneDefault:
			return 0
		case LaneCompaction:
			return 1
		default:
			return 2
		}
	}
	sort.Slice(names, func(i, j int) bool {
		ri, rj := rank(names[i]), rank(names[j])
		if ri != rj {
			return ri < rj
		}
		return names[i] < names[j]
	})
	return names
}

// Status returns the currently running and queued jobs for chatID across all lanes.
func (q *Queue) Status(chatID uint64) []JobInfo {
	cq := q.get(chatID)
	if cq == nil {
		return []JobInfo{}
	}
	cq.mu.Lock()
	defer cq.mu.Unlock()
	return cq.statusLocked()
}

// Subscribe registers a listener for job state transitions on chatID across all lanes.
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
	total := 0
	names := cq.laneNamesLocked()
	for _, lane := range names {
		ls := cq.lanes[lane]
		total += len(ls.pending)
		if ls.current != nil {
			total++
		}
	}
	out := make([]JobInfo, 0, total)
	for _, lane := range names {
		ls := cq.lanes[lane]
		if ls.current != nil {
			out = append(out, *ls.current)
		}
		for _, j := range ls.pending {
			out = append(out, JobInfo{
				Name:  j.name,
				State: "queued",
				Since: j.since,
			})
		}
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

// Submit enqueues a background job onto chatID's default FIFO lane.
func (q *Queue) Submit(chatID uint64, name string, fn func(ctx context.Context) error) {
	q.SubmitInLane(chatID, LaneDefault, name, fn)
}

// SubmitInLane enqueues a background job onto the named FIFO lane for chatID.
// Jobs in distinct lanes run concurrently; jobs in the same lane run strictly FIFO.
func (q *Queue) SubmitInLane(chatID uint64, lane, name string, fn func(ctx context.Context) error) {
	if fn == nil {
		return
	}
	if lane == "" {
		lane = LaneDefault
	}
	cq := q.getOrCreate(chatID)
	cq.mu.Lock()
	ls := cq.laneLocked(lane)
	ls.pending = append(ls.pending, queuedJob{
		name:  name,
		fn:    fn,
		since: time.Now(),
	})
	cq.notifyLocked()
	if !ls.running {
		ls.running = true
		ls.idleCh = make(chan struct{})
		go q.runWorker(chatID, lane, cq, ls)
	}
	cq.mu.Unlock()
}

// WaitLane blocks until all currently running and queued jobs in lane for chatID finish or ctx is canceled.
func (q *Queue) WaitLane(ctx context.Context, chatID uint64, lane string) error {
	if lane == "" {
		lane = LaneDefault
	}
	cq := q.get(chatID)
	if cq == nil {
		return nil
	}
	for {
		cq.mu.Lock()
		ls := cq.lanes[lane]
		if ls == nil || (!ls.running && len(ls.pending) == 0) {
			cq.mu.Unlock()
			return nil
		}
		ch := ls.idleCh
		cq.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Wait blocks until all currently running and queued jobs across all lanes for chatID finish or ctx is canceled.
func (q *Queue) Wait(ctx context.Context, chatID uint64) error {
	cq := q.get(chatID)
	if cq == nil {
		return nil
	}
	for {
		cq.mu.Lock()
		var ch chan struct{}
		for _, ls := range cq.lanes {
			if ls.running || len(ls.pending) > 0 {
				ch = ls.idleCh
				break
			}
		}
		cq.mu.Unlock()
		if ch == nil {
			return nil
		}

		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// WaitAll blocks until all lanes of all known chat queues drain or ctx is canceled.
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

func (q *Queue) runWorker(chatID uint64, lane string, cq *chatQueue, ls *laneState) {
	for {
		cq.mu.Lock()
		if len(ls.pending) == 0 {
			ls.current = nil
			ls.running = false
			if ls.idleCh != nil {
				close(ls.idleCh)
				ls.idleCh = nil
			}
			cq.notifyLocked()
			cq.mu.Unlock()
			return
		}
		job := ls.pending[0]
		ls.pending = ls.pending[1:]
		ls.current = &JobInfo{
			Name:  job.name,
			State: "running",
			Since: time.Now(),
		}
		cq.notifyLocked()
		cq.mu.Unlock()

		q.execOne(chatID, lane, job)
	}
}

func (q *Queue) execOne(chatID uint64, lane string, job queuedJob) {
	defer func() {
		if r := recover(); r != nil {
			q.log.Error("background job panicked", "chat_id", chatID, "lane", lane, "job", job.name, "panic", r)
		}
	}()
	if err := job.fn(context.Background()); err != nil {
		q.log.Warn("background job failed", "chat_id", chatID, "lane", lane, "job", job.name, "err", err)
	}
}
