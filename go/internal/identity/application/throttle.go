package application

import (
	"context"
	"sync"
	"time"
)

// LoginThrottle limits repeated failed login attempts. The service passes an
// opaque key (already hashed so adapters never store emails in clear text).
//
// Check returns how long the caller must wait before retrying; 0 means the
// attempt may proceed. RecordFailure is called after a failed credential
// verification (unknown user, wrong password, disabled account or missing
// membership). Reset is called after a successful login.
//
// The threshold and lock duration are policy configured on the adapter so a
// deployment can tune them without changing the use case.
type LoginThrottle interface {
	Check(ctx context.Context, key string, now time.Time) (time.Duration, error)
	RecordFailure(ctx context.Context, key string, now time.Time) error
	Reset(ctx context.Context, key string) error
}

// MemoryThrottle is an in-process LoginThrottle. It is for tests and the
// in-memory development build; in a multi-replica deployment a shared adapter
// (PostgreSQL) must be used, otherwise each replica counts separately.
type MemoryThrottle struct {
	mu           sync.Mutex
	maxFailures  int
	window       time.Duration
	lockDuration time.Duration
	entries      map[string]*throttleEntry
}

type throttleEntry struct {
	failures    int
	windowStart time.Time
	lockedUntil time.Time
}

// NewMemoryThrottle builds an in-memory throttle. maxFailures <= 0 defaults to
// 5; window <= 0 defaults to 15 minutes. Once the threshold is reached the key
// is locked for lockDuration (default: window).
func NewMemoryThrottle(maxFailures int, window time.Duration, lockDuration time.Duration) *MemoryThrottle {
	if maxFailures <= 0 {
		maxFailures = 5
	}
	if window <= 0 {
		window = 15 * time.Minute
	}
	if lockDuration <= 0 {
		lockDuration = window
	}
	return &MemoryThrottle{maxFailures: maxFailures, window: window, lockDuration: lockDuration, entries: map[string]*throttleEntry{}}
}

func (t *MemoryThrottle) Check(_ context.Context, key string, now time.Time) (time.Duration, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.entries[key]
	if e == nil || e.lockedUntil.IsZero() {
		return 0, nil
	}
	if !now.Before(e.lockedUntil) {
		// Lock expired. The next failure starts a fresh window; an expired
		// entry must not grow the map when the caller never fails again.
		delete(t.entries, key)
		return 0, nil
	}
	return e.lockedUntil.Sub(now), nil
}

func (t *MemoryThrottle) RecordFailure(_ context.Context, key string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.entries[key]
	switch {
	case e == nil, now.Sub(e.windowStart) > t.window, !e.lockedUntil.IsZero() && !now.Before(e.lockedUntil):
		e = &throttleEntry{failures: 1, windowStart: now}
		t.entries[key] = e
	default:
		e.failures++
	}
	if e.failures >= t.maxFailures {
		e.lockedUntil = now.Add(t.lockDuration)
	}
	return nil
}

func (t *MemoryThrottle) Reset(_ context.Context, key string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.entries, key)
	return nil
}

var _ LoginThrottle = (*MemoryThrottle)(nil)
