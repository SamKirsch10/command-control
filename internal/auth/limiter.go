package auth

import (
	"sync"
	"time"
)

// maxLimitEntries caps tracked keys in LoginLimiter so a distributed spray
// cannot exhaust memory.
const maxLimitEntries = 50000

// LoginLimiter blocks a key (client IP or username) after too many failed
// logins within a window. State is per process; with several replicas the
// effective limit is multiplied, which is acceptable for brute-force damping.
type LoginLimiter struct {
	max    int
	window time.Duration

	mu        sync.Mutex
	entries   map[string]*limitEntry
	lastSweep time.Time
}

type limitEntry struct {
	failures int
	start    time.Time
}

// NewLoginLimiter allows max failures per key per window.
func NewLoginLimiter(max int, window time.Duration) *LoginLimiter {
	return &LoginLimiter{max: max, window: window, entries: map[string]*limitEntry{}}
}

// Blocked reports whether any of keys has exhausted its failures.
func (l *LoginLimiter) Blocked(now time.Time, keys ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		if e := l.entry(k, now); e != nil && e.failures >= l.max {
			return true
		}
	}
	return false
}

// Fail records a failed attempt for each key.
func (l *LoginLimiter) Fail(now time.Time, keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.entries) > 10000 && now.Sub(l.lastSweep) >= time.Minute {
		l.sweep(now)
		l.lastSweep = now
	}
	for _, k := range keys {
		e := l.entry(k, now)
		if e == nil {
			if len(l.entries) >= maxLimitEntries {
				continue
			}
			e = &limitEntry{start: now}
			l.entries[k] = e
		}
		e.failures++
	}
}

// Reset clears a key after a successful login.
func (l *LoginLimiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

// entry returns the live entry for k, dropping it if its window has passed.
func (l *LoginLimiter) entry(k string, now time.Time) *limitEntry {
	e := l.entries[k]
	if e != nil && now.Sub(e.start) >= l.window {
		delete(l.entries, k)
		return nil
	}
	return e
}

func (l *LoginLimiter) sweep(now time.Time) {
	for k, e := range l.entries {
		if now.Sub(e.start) >= l.window {
			delete(l.entries, k)
		}
	}
}
