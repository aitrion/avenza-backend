// Package ratelimit provides in-memory, fixed-window rate limiting and
// failure lockouts for a single API instance. Limits reset on restart and
// are not shared between instances; move to a shared store before scaling
// out (see docs/AUTH_DESIGN.md).
package ratelimit

import (
	"fmt"
	"math"
	"sync"
	"time"
)

// ExceededError is returned when a limit is hit. The HTTP layer turns it
// into 429 rate_limited with a Retry-After header.
type ExceededError struct {
	RetryAfter time.Duration
}

func (e *ExceededError) Error() string {
	return fmt.Sprintf("rate limit exceeded; retry after %s", e.RetryAfter)
}

// RetryAfterSeconds returns RetryAfter rounded up to whole seconds, at least 1.
func (e *ExceededError) RetryAfterSeconds() int {
	return max(1, int(math.Ceil(e.RetryAfter.Seconds())))
}

// Option configures a Limiter or Lockout.
type Option func(*clock)

// WithClock overrides the time source (for tests).
func WithClock(now func() time.Time) Option {
	return func(c *clock) { c.now = now }
}

type clock struct{ now func() time.Time }

func newClock(opts []Option) clock {
	c := clock{now: time.Now}
	for _, o := range opts {
		o(&c)
	}
	return c
}

// sweepEvery is how many operations pass between removals of expired entries.
const sweepEvery = 1024

type window struct {
	count   int
	resetAt time.Time
}

// Limiter allows at most limit events per key in each fixed window.
type Limiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	clock   clock
	entries map[string]*window
	ops     int
}

// New creates a limiter allowing limit events per key per window.
func New(limit int, per time.Duration, opts ...Option) *Limiter {
	return &Limiter{limit: limit, window: per, clock: newClock(opts), entries: map[string]*window{}}
}

// Allow records one event for key. It returns *ExceededError if the key has
// already used its limit in the current window.
func (l *Limiter) Allow(key string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.clock.now()
	l.maybeSweep(now)

	w, ok := l.entries[key]
	if !ok || !now.Before(w.resetAt) {
		l.entries[key] = &window{count: 1, resetAt: now.Add(l.window)}
		return nil
	}
	if w.count >= l.limit {
		return &ExceededError{RetryAfter: w.resetAt.Sub(now)}
	}
	w.count++
	return nil
}

// Reset forgets key.
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

func (l *Limiter) maybeSweep(now time.Time) {
	l.ops++
	if l.ops < sweepEvery {
		return
	}
	l.ops = 0
	for k, w := range l.entries {
		if !now.Before(w.resetAt) {
			delete(l.entries, k)
		}
	}
}

type failures struct {
	count       int
	windowEnds  time.Time
	lockedUntil time.Time
}

// Lockout locks a key for lockFor after maxFailures failures within window.
type Lockout struct {
	mu          sync.Mutex
	maxFailures int
	window      time.Duration
	lockFor     time.Duration
	clock       clock
	entries     map[string]*failures
	ops         int
}

// NewLockout creates a lockout policy.
func NewLockout(maxFailures int, window, lockFor time.Duration, opts ...Option) *Lockout {
	return &Lockout{
		maxFailures: maxFailures, window: window, lockFor: lockFor,
		clock: newClock(opts), entries: map[string]*failures{},
	}
}

// Check returns *ExceededError while key is locked.
func (l *Lockout) Check(key string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock.now()
	if f, ok := l.entries[key]; ok && now.Before(f.lockedUntil) {
		return &ExceededError{RetryAfter: f.lockedUntil.Sub(now)}
	}
	return nil
}

// Fail records a failure for key and reports whether this failure locked it.
func (l *Lockout) Fail(key string) (lockedNow bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.clock.now()
	l.sweep(now)

	f, ok := l.entries[key]
	if !ok || !now.Before(f.windowEnds) {
		f = &failures{windowEnds: now.Add(l.window)}
		l.entries[key] = f
	}
	if now.Before(f.lockedUntil) {
		return false
	}
	f.count++
	if f.count >= l.maxFailures {
		f.lockedUntil = now.Add(l.lockFor)
		f.count = 0
		f.windowEnds = f.lockedUntil
		return true
	}
	return false
}

// Reset clears failures for key (after a successful attempt).
func (l *Lockout) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

func (l *Lockout) sweep(now time.Time) {
	l.ops++
	if l.ops < sweepEvery {
		return
	}
	l.ops = 0
	for k, f := range l.entries {
		if !now.Before(f.windowEnds) && !now.Before(f.lockedUntil) {
			delete(l.entries, k)
		}
	}
}
