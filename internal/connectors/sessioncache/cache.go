// Package sessioncache holds one login result per key with per-key locking
// and a backoff after a refused login. Shared by form-session (string cookie)
// and uonet (*Session).
package sessioncache

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// loginBackoff is how long a refused login (ErrLoginRefused) is not retried
// for its key (EG0043, owner 2026-11-20: fixed 60 s).
const loginBackoff = 60 * time.Second

// Cache caches one session value per key (workspace, site, environment).
// Each key has its own lock, so concurrent first calls on one key log in once
// while other keys are not held up. A login refused by the site (an error
// wrapping the cache's refused sentinel) is not retried for loginBackoff;
// other failures are not cached. The zero T means "none".
type Cache[T comparable] struct {
	refusedErr error
	mu         sync.Mutex
	entries    map[string]*sessionEntry[T]
	waitHook   func()
	now        func() time.Time
}

type sessionEntry[T comparable] struct {
	mu    sync.Mutex
	value T
	// refused is the last refused login's error, not retried before until.
	refused error
	until   time.Time
}

// New returns an empty cache whose backoff applies to errors wrapping refused.
func New[T comparable](refused error) *Cache[T] {
	return &Cache[T]{refusedErr: refused, entries: map[string]*sessionEntry[T]{}}
}

// Key builds the cache key for a workspace, site and resolved environment.
func Key(workspace, site, env string) string {
	return workspace + "\x00" + site + "\x00" + env
}

// Get returns the cached value for key, or calls login (with the key's
// lock held) and caches its result on success. After a login error wrapping
// the cache's refused sentinel, calls within loginBackoff return that error with a
// "login not retried for <N>s" suffix and do not call login.
func (s *Cache[T]) Get(key string, login func() (T, error)) (T, error) {
	var zero T
	if s == nil {
		return zero, errors.New("session cache not initialised")
	}
	s.mu.Lock()
	e, ok := s.entries[key]
	if !ok {
		e = &sessionEntry[T]{}
		s.entries[key] = e
	}
	hook := s.waitHook
	now := s.now
	s.mu.Unlock()
	if now == nil {
		now = time.Now
	}

	if hook != nil {
		hook()
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.value != zero {
		return e.value, nil
	}
	if e.refused != nil {
		if left := e.until.Sub(now()); left > 0 {
			secs := (left + time.Second - 1) / time.Second
			return zero, fmt.Errorf("%w; login not retried for %ds", e.refused, secs)
		}
	}
	v, err := login()
	if err != nil {
		if errors.Is(err, s.refusedErr) {
			e.refused, e.until = err, now().Add(loginBackoff)
		} else {
			e.refused = nil
		}
		return zero, err
	}
	e.refused = nil
	e.value = v
	return v, nil
}

// Invalidate drops key's value only if it is still stale, so a newer value
// stored by a concurrent re-login survives.
func (s *Cache[T]) Invalidate(key string, stale T) {
	if s == nil {
		return
	}
	s.mu.Lock()
	e, ok := s.entries[key]
	s.mu.Unlock()
	if !ok {
		return
	}
	e.mu.Lock()
	var zero T
	if e.value == stale {
		e.value = zero
	}
	e.mu.Unlock()
}

// Clear drops every session (config reload, secret write). A login in flight
// stores into its orphaned entry and is lost; the next call logs in again.
func (s *Cache[T]) Clear() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.entries = map[string]*sessionEntry[T]{}
	s.mu.Unlock()
}

// SetWaitHook is a test hook: f runs in Get after the entry is found and
// before its lock is taken. Test-only (the server package's tests use it, so
// it cannot live in an _test file); nil in production.
func (s *Cache[T]) SetWaitHook(f func()) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.waitHook = f
	s.mu.Unlock()
}

// SetNow is a test hook: f replaces time.Now for the login backoff.
// Test-only, like SetWaitHook; nil restores time.Now.
func (s *Cache[T]) SetNow(f func() time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.now = f
	s.mu.Unlock()
}
