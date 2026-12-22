package chat

import (
	"context"
	"sync"
	"time"
)

const (
	defaultLiveRetention = 2 * time.Minute
	liveSubBuffer        = 1024 // live events a subscriber may lag behind before it is dropped (it can re-attach and replay)
)

// LiveInfo describes a chat's active (or recently finished) generation.
type LiveInfo struct {
	Kind        string    `json:"kind"`              // "send" | "regenerate" | "polish"
	TargetMsgID uint64    `json:"target_message_id"` // send/regenerate: turn parent (user message); polish: target message
	StartedAt   time.Time `json:"started_at"`
	Done        bool      `json:"done"`
}

// SeqEvent wraps Event with a 1-based sequence number unique within a generation.
type SeqEvent struct {
	Seq int
	Event
}

// Subscription receives replayed events followed by live events until the generation
// finishes or the subscriber is disconnected/cancelled.
type Subscription struct {
	C      <-chan SeqEvent
	Cancel func() // unsubscribe without affecting the generation
}

type liveSub struct {
	ch chan SeqEvent
}

type liveRun struct {
	chatID      uint64
	kind        string
	targetMsgID uint64
	startedAt   time.Time
	cancel      context.CancelFunc

	mu      sync.Mutex
	events  []SeqEvent
	nextSeq int
	subs    map[*liveSub]struct{}
	done    bool
}

func (r *liveRun) infoLocked() LiveInfo {
	return LiveInfo{
		Kind:        r.kind,
		TargetMsgID: r.targetMsgID,
		StartedAt:   r.startedAt,
		Done:        r.done,
	}
}

func (r *liveRun) info() LiveInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.infoLocked()
}

func (r *liveRun) subscribe() (*Subscription, LiveInfo) {
	r.mu.Lock()
	info := r.infoLocked()
	capSize := liveSubBuffer
	if len(r.events) > 0 {
		capSize = len(r.events) + liveSubBuffer
	}
	sub := &liveSub{ch: make(chan SeqEvent, capSize)}
	for _, ev := range r.events {
		sub.ch <- ev
	}
	if r.done {
		close(sub.ch)
		r.mu.Unlock()
		return &Subscription{
			C:      sub.ch,
			Cancel: func() {},
		}, info
	}
	r.subs[sub] = struct{}{}
	r.mu.Unlock()
	return &Subscription{
		C: sub.ch,
		Cancel: func() {
			r.mu.Lock()
			if _, ok := r.subs[sub]; ok {
				delete(r.subs, sub)
				close(sub.ch)
			}
			r.mu.Unlock()
		},
	}, info
}

func (r *liveRun) stop() bool {
	r.mu.Lock()
	done := r.done
	cancel := r.cancel
	r.mu.Unlock()
	if done || cancel == nil {
		return false
	}
	cancel()
	return true
}

func (r *liveRun) setTargetMsgID(id uint64) {
	r.mu.Lock()
	r.targetMsgID = id
	r.mu.Unlock()
}

func (r *liveRun) emit(ev Event) {
	r.mu.Lock()
	r.nextSeq++
	seqEv := SeqEvent{
		Seq:   r.nextSeq,
		Event: ev,
	}
	r.events = append(r.events, seqEv)
	for sub := range r.subs {
		select {
		case sub.ch <- seqEv:
		default:
			delete(r.subs, sub)
			close(sub.ch)
		}
	}
	r.mu.Unlock()
}

func (r *liveRun) finish(s *Service, mu *sync.Mutex, cancel context.CancelFunc, finalErr error) {
	if finalErr != nil {
		r.emit(Event{Kind: "error", Err: finalErr})
	}
	if cancel != nil {
		cancel()
	}

	// Release the per-chat lock before closing subscriber channels so callers waiting
	// on sub.C can immediately start a new generation without hitting ErrBusy.
	mu.Unlock()

	r.mu.Lock()
	r.done = true
	for sub := range r.subs {
		delete(r.subs, sub)
		close(sub.ch)
	}
	r.mu.Unlock()

	ret := s.liveRetention()
	if ret > 0 {
		time.AfterFunc(ret, func() {
			s.live.CompareAndDelete(r.chatID, r)
		})
	} else {
		s.live.CompareAndDelete(r.chatID, r)
	}
}

func (r *liveRun) run(s *Service, mu *sync.Mutex, cancel context.CancelFunc, work func(out chan<- Event)) *Subscription {
	out := make(chan Event, 64)
	sub, _ := r.subscribe()

	go func() {
		for ev := range out {
			r.emit(ev)
		}
		r.finish(s, mu, cancel, nil)
	}()
	go func() {
		defer close(out)
		work(out)
	}()

	return sub
}

func (s *Service) liveRetention() time.Duration {
	if s.liveRetentionDur > 0 {
		return s.liveRetentionDur
	}
	return defaultLiveRetention
}

func (s *Service) beginLive(chatID uint64, kind string, targetMsgID uint64, cancel context.CancelFunc) *liveRun {
	r := &liveRun{
		chatID:      chatID,
		kind:        kind,
		targetMsgID: targetMsgID,
		startedAt:   time.Now(),
		cancel:      cancel,
		subs:        make(map[*liveSub]struct{}),
	}
	s.live.Store(chatID, r)
	return r
}

// Attach subscribes to an active or recently finished generation for chatID.
// Returns ok=false if no live run is currently held for chatID.
func (s *Service) Attach(chatID uint64) (*Subscription, LiveInfo, bool) {
	val, ok := s.live.Load(chatID)
	if !ok {
		return nil, LiveInfo{}, false
	}
	sub, info := val.(*liveRun).subscribe()
	return sub, info, true
}

// Live returns metadata about the active or recently finished generation for chatID.
func (s *Service) Live(chatID uint64) (LiveInfo, bool) {
	val, ok := s.live.Load(chatID)
	if !ok {
		return LiveInfo{}, false
	}
	return val.(*liveRun).info(), true
}

// Stop cancels an active generation for chatID. Returns true if one was running.
func (s *Service) Stop(chatID uint64) bool {
	val, ok := s.live.Load(chatID)
	if !ok {
		return false
	}
	return val.(*liveRun).stop()
}

// Close cancels all active generations (called during graceful shutdown).
func (s *Service) Close() {
	s.live.Range(func(_, val any) bool {
		val.(*liveRun).stop()
		return true
	})
}
