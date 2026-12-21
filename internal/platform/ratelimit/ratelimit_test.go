package ratelimit

import (
	"errors"
	"testing"
	"time"
)

type fakeClock struct{ t time.Time }

func (f *fakeClock) now() time.Time          { return f.t }
func (f *fakeClock) advance(d time.Duration) { f.t = f.t.Add(d) }

func TestLimiter(t *testing.T) {
	tests := []struct {
		name      string
		limit     int
		calls     int
		advance   time.Duration // before the final call
		wantError bool
	}{
		{"under limit", 3, 3, 0, false},
		{"over limit", 3, 4, 0, true},
		{"window resets", 3, 4, time.Minute, false},
		{"just before reset", 3, 4, time.Minute - time.Second, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clk := &fakeClock{t: time.Unix(1_700_000_000, 0)}
			l := New(tt.limit, time.Minute, WithClock(clk.now))
			var err error
			for i := range tt.calls {
				if i == tt.calls-1 {
					clk.advance(tt.advance)
				}
				err = l.Allow("k")
			}
			var ex *ExceededError
			if got := errors.As(err, &ex); got != tt.wantError {
				t.Fatalf("exceeded = %v, want %v (err %v)", got, tt.wantError, err)
			}
			if tt.wantError && (ex.RetryAfter <= 0 || ex.RetryAfter > time.Minute) {
				t.Errorf("RetryAfter = %v, want within (0, 1m]", ex.RetryAfter)
			}
		})
	}
}

func TestLimiterKeysAreIndependent(t *testing.T) {
	l := New(1, time.Minute)
	if err := l.Allow("a"); err != nil {
		t.Fatal(err)
	}
	if err := l.Allow("b"); err != nil {
		t.Fatalf("key b limited by key a: %v", err)
	}
	if err := l.Allow("a"); err == nil {
		t.Fatal("second event for a was allowed")
	}
	l.Reset("a")
	if err := l.Allow("a"); err != nil {
		t.Fatalf("after reset: %v", err)
	}
}

func TestRetryAfterSeconds(t *testing.T) {
	for _, tt := range []struct {
		d    time.Duration
		want int
	}{{100 * time.Millisecond, 1}, {time.Second, 1}, {1500 * time.Millisecond, 2}, {0, 1}} {
		if got := (&ExceededError{RetryAfter: tt.d}).RetryAfterSeconds(); got != tt.want {
			t.Errorf("RetryAfterSeconds(%v) = %d, want %d", tt.d, got, tt.want)
		}
	}
}

func TestLockout(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	l := NewLockout(3, 15*time.Minute, 15*time.Minute, WithClock(clk.now))

	for i := range 2 {
		if l.Fail("u") {
			t.Fatalf("locked after %d failures", i+1)
		}
	}
	if err := l.Check("u"); err != nil {
		t.Fatalf("locked before the limit: %v", err)
	}
	if !l.Fail("u") {
		t.Fatal("third failure did not lock")
	}
	if err := l.Check("u"); err == nil {
		t.Fatal("Check passed while locked")
	}
	if l.Fail("u") {
		t.Error("a failure while locked reported a new lock")
	}

	clk.advance(15 * time.Minute)
	if err := l.Check("u"); err != nil {
		t.Fatalf("still locked after the lock period: %v", err)
	}
}

func TestLockoutWindowExpiresAndReset(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	l := NewLockout(2, time.Minute, time.Hour, WithClock(clk.now))

	l.Fail("u")
	clk.advance(2 * time.Minute)
	if l.Fail("u") {
		t.Fatal("failures from an expired window counted")
	}
	l.Reset("u")
	if l.Fail("u") {
		t.Fatal("failures counted after reset")
	}
}
