package websearch

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	minHostInterval = 1 * time.Second
	hostCooldownDur = 5 * time.Minute
)

var errHostCooldown = errors.New("host in cooldown")

type hostState struct {
	mu            sync.Mutex
	lastDone      time.Time
	cooldownUntil time.Time
}

type hostLimiter struct {
	mu    sync.Mutex
	hosts map[string]*hostState

	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

func newHostLimiter() *hostLimiter {
	return &hostLimiter{
		hosts: make(map[string]*hostState),
		now:   time.Now,
		sleep: sleepWithContext,
	}
}

func (l *hostLimiter) state(host string) *hostState {
	key := strings.ToLower(host)
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.hosts[key]
	if !ok {
		st = &hostState{}
		l.hosts[key] = st
	}
	return st
}

// acquire serializes access per host, checks cooldown, and enforces minHostInterval.
// The returned release function MUST be called with the HTTP status code (or 0 on transport error).
func (l *hostLimiter) acquire(ctx context.Context, host string) (func(statusCode int), error) {
	st := l.state(host)
	st.mu.Lock()

	now := l.now()
	if now.Before(st.cooldownUntil) {
		st.mu.Unlock()
		return nil, errHostCooldown
	}

	if !st.lastDone.IsZero() {
		wait := minHostInterval - now.Sub(st.lastDone)
		if wait > 0 {
			if err := l.sleep(ctx, wait); err != nil {
				st.mu.Unlock()
				return nil, err
			}
		}
	}

	return func(statusCode int) {
		doneAt := l.now()
		st.lastDone = doneAt
		if statusCode == http.StatusForbidden || statusCode == http.StatusTooManyRequests || statusCode == http.StatusServiceUnavailable {
			st.cooldownUntil = doneAt.Add(hostCooldownDur)
		}
		st.mu.Unlock()
	}, nil
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
