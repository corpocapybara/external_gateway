package sessioncache

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestCacheInvalidateKeepsNewerCookie(t *testing.T) {
	s := New[string](errSentinel)
	k := Key("ws", "site", "prod")
	logins := 0
	login := func(c string) func() (string, error) {
		return func() (string, error) { logins++; return c, nil }
	}
	if c, _ := s.Get(k, login("old")); c != "old" {
		t.Fatalf("first cookie %q", c)
	}
	// A concurrent caller already re-logged in: the cache holds "new".
	s.Invalidate(k, "old")
	if c, _ := s.Get(k, login("new")); c != "new" {
		t.Fatalf("after re-login %q", c)
	}
	// A late Invalidate of the stale cookie must keep the newer one.
	s.Invalidate(k, "old")
	if c, _ := s.Get(k, login("third")); c != "new" || logins != 2 {
		t.Fatalf("cookie %q after %d logins, want new after 2", c, logins)
	}
	// A failed login is not cached.
	s.Clear()
	if _, err := s.Get(k, func() (string, error) { return "", errors.New("refused") }); err == nil {
		t.Fatal("want the login error")
	}
	if c, _ := s.Get(k, login("fresh")); c != "fresh" {
		t.Fatalf("after a failed login %q", c)
	}
	// Nil receiver: Cookie errors, Clear and Invalidate do nothing.
	var none *Cache[string]
	none.Clear()
	none.Invalidate(k, "x")
	if _, err := none.Get(k, login("x")); err == nil {
		t.Fatal("nil Sessions must refuse")
	}
}

// fakeClock is an injectable clock for the login backoff.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

var errSentinel = errors.New("test login refused")

func newClockedSessions() (*Cache[string], *fakeClock) {
	s := New[string](errSentinel)
	c := &fakeClock{t: time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)}
	s.SetNow(c.now)
	return s, c
}

var errRefused = fmt.Errorf("%w (status 401)", errSentinel)

// counting returns a login func that answers with err (or cookie on nil) and
// counts its calls.
func counting(n *int, cookie string, err error) func() (string, error) {
	return func() (string, error) {
		*n++
		if err != nil {
			return "", err
		}
		return cookie, nil
	}
}

func TestCacheBackoffAfterRefusal(t *testing.T) {
	s, clock := newClockedSessions()
	k := Key("ws", "site", "prod")
	logins := 0
	if _, err := s.Get(k, counting(&logins, "", errRefused)); err != errRefused {
		t.Fatalf("first call: %v", err)
	}
	_, err := s.Get(k, counting(&logins, "c", nil))
	if want := "test login refused (status 401); login not retried for 60s"; err == nil || err.Error() != want {
		t.Fatalf("in backoff: %v, want %q", err, want)
	}
	if !errors.Is(err, errSentinel) {
		t.Fatal("backoff error must wrap errSentinel")
	}
	clock.add(30 * time.Second)
	_, err = s.Get(k, counting(&logins, "c", nil))
	if want := "test login refused (status 401); login not retried for 30s"; err == nil || err.Error() != want {
		t.Fatalf("30 s later: %v, want %q", err, want)
	}
	if logins != 1 {
		t.Fatalf("logins %d, want 1", logins)
	}
}

func TestCacheBackoffExpires(t *testing.T) {
	k := Key("ws", "site", "prod")
	t.Run("boundary", func(t *testing.T) {
		s, clock := newClockedSessions()
		logins := 0
		s.Get(k, counting(&logins, "", errRefused))
		clock.add(59500 * time.Millisecond)
		_, err := s.Get(k, counting(&logins, "c", nil))
		if want := "test login refused (status 401); login not retried for 1s"; err == nil || err.Error() != want {
			t.Fatalf("at +59.5 s: %v, want %q", err, want)
		}
		clock.add(500 * time.Millisecond)
		if c, err := s.Get(k, counting(&logins, "c", nil)); err != nil || c != "c" || logins != 2 {
			t.Fatalf("at +60 s: %q, %v, %d logins", c, err, logins)
		}
		if s.entries[k].refused != nil {
			t.Fatal("a success must clear the backoff")
		}
	})
	t.Run("window starts when the login returns", func(t *testing.T) {
		s, clock := newClockedSessions()
		logins := 0
		slow := func() (string, error) { logins++; clock.add(10 * time.Second); return "", errRefused }
		s.Get(k, slow)
		clock.add(59 * time.Second)
		if _, err := s.Get(k, counting(&logins, "c", nil)); err == nil || logins != 1 {
			t.Fatalf("59 s after the login returned: %v, %d logins", err, logins)
		}
	})
	t.Run("other error after expiry clears", func(t *testing.T) {
		s, clock := newClockedSessions()
		logins := 0
		s.Get(k, counting(&logins, "", errRefused))
		clock.add(61 * time.Second)
		other := errors.New("secret resolve failed")
		if _, err := s.Get(k, counting(&logins, "", other)); err != other || logins != 2 {
			t.Fatalf("after expiry: %v, %d logins", err, logins)
		}
		if s.entries[k].refused != nil {
			t.Fatal("a non-refusal error must clear the backoff")
		}
	})
}

func TestCacheBackoffPerKey(t *testing.T) {
	s, _ := newClockedSessions()
	a, b := Key("ws", "site", "prod"), Key("ws", "site", "test")
	logins := 0
	s.Get(a, counting(&logins, "", errRefused))
	if c, err := s.Get(b, counting(&logins, "cb", nil)); err != nil || c != "cb" {
		t.Fatalf("other key: %q, %v", c, err)
	}
	if _, err := s.Get(a, counting(&logins, "ca", nil)); err == nil || logins != 2 {
		t.Fatalf("refused key: %v after %d logins, want backoff after 2", err, logins)
	}
}

func TestCacheBackoffConcurrent(t *testing.T) {
	const callers = 3
	s, _ := newClockedSessions()
	k := Key("ws", "site", "prod")
	arrived := make(chan struct{}, 16)
	s.SetWaitHook(func() { arrived <- struct{}{} })
	var mu sync.Mutex
	logins := 0
	login := func() (string, error) {
		mu.Lock()
		logins++
		mu.Unlock()
		deadline := time.After(5 * time.Second)
		for i := 0; i < callers; i++ {
			select {
			case <-arrived:
			case <-deadline:
				t.Errorf("only %d of %d callers arrived", i, callers)
				return "", errRefused
			}
		}
		return "", errRefused
	}
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.Get(k, login)
		}(i)
	}
	wg.Wait()
	if logins != 1 {
		t.Fatalf("logins %d, want 1", logins)
	}
	for i, err := range errs {
		if !errors.Is(err, errSentinel) {
			t.Errorf("caller %d: %v", i, err)
		}
	}
}

func TestCacheClearDuringRefusedLogin(t *testing.T) {
	s, _ := newClockedSessions()
	k := Key("ws", "site", "prod")
	entered, release := make(chan struct{}), make(chan struct{})
	logins := 0
	done := make(chan error)
	go func() {
		_, err := s.Get(k, func() (string, error) {
			logins++
			close(entered)
			<-release
			return "", errRefused
		})
		done <- err
	}()
	<-entered
	s.Clear()
	close(release)
	if err := <-done; err != errRefused {
		t.Fatalf("blocked caller: %v, want the refusal", err)
	}
	if c, err := s.Get(k, counting(&logins, "c", nil)); err != nil || c != "c" || logins != 2 {
		t.Fatalf("after Clear: %q, %v, %d logins", c, err, logins)
	}
}
