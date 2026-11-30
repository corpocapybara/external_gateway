package uonet

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func (f *fake) loginFn(attempts *atomic.Int32, opts Options) func() (*Session, error) {
	return func() (*Session, error) {
		attempts.Add(1)
		return Login(context.Background(), testBase, testUser, testPassword, opts)
	}
}

func (f *fake) passwordPosts() int {
	n := 0
	for _, r := range f.requests() {
		if strings.Contains(r.body, "Password=") {
			n++
		}
	}
	return n
}

func TestLoginRefusedBackoff(t *testing.T) {
	ctx := context.Background()
	k := Key("ws", "uonet", "prod")
	newClock := func() (func() time.Time, func(time.Duration)) {
		var mu sync.Mutex
		now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
		return func() time.Time { mu.Lock(); defer mu.Unlock(); return now },
			func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	}

	t.Run("refused, backoff, expiry, per key", func(t *testing.T) {
		f := newFake(t)
		f.refuse = true
		clock, advance := newClock()
		cache := NewSessions()
		cache.SetNow(clock)
		var attempts atomic.Int32
		login := f.loginFn(&attempts, f.opts())
		_, err := Run(ctx, cache, k, login, "students", nil)
		if !errors.Is(err, ErrLoginRefused) || !strings.Contains(err.Error(), "login page came back") {
			t.Fatalf("first call: %v", err)
		}
		noSecret(t, "error", err.Error())
		_, err = Run(ctx, cache, k, login, "students", nil)
		if !errors.Is(err, ErrLoginRefused) || !strings.Contains(err.Error(), "login not retried for 60s") {
			t.Fatalf("in backoff: %v", err)
		}
		advance(59 * time.Second)
		if _, err = Run(ctx, cache, k, login, "students", nil); !errors.Is(err, ErrLoginRefused) || attempts.Load() != 1 || f.passwordPosts() != 1 {
			t.Fatalf("at 59 s: %v, %d attempts, %d password posts", err, attempts.Load(), f.passwordPosts())
		}
		// Another key logs in on its own (the fake still refuses, so it is refused itself).
		other := Key("ws", "uonet", "other")
		if _, err = Run(ctx, cache, other, login, "students", nil); !errors.Is(err, ErrLoginRefused) || attempts.Load() != 2 {
			t.Fatalf("other key: %v, %d attempts", err, attempts.Load())
		}
		// After 60 s the backoff ends: a new attempt, which now succeeds.
		f.refuse = false
		advance(time.Second)
		out, err := Run(ctx, cache, k, login, "students", nil)
		if err != nil || attempts.Load() != 3 || !strings.Contains(string(out), `"IdUczen":1001`) {
			t.Fatalf("after 60 s: %v, %d attempts, %s", err, attempts.Load(), out)
		}
	})

	// Failures that are not a refusal: an error without the password and no backoff.
	for _, tc := range []struct {
		name string
		hook func(w http.ResponseWriter, r *http.Request, host string) bool
		opts func(o *Options)
		want string
	}{
		{"5xx", func(w http.ResponseWriter, r *http.Request, host string) bool {
			if host == "cufs.edu.test" {
				w.WriteHeader(http.StatusInternalServerError)
				return true
			}
			return false
		}, nil, "status 500 from cufs.edu.test"},
		{"timeout", func(w http.ResponseWriter, r *http.Request, host string) bool {
			if host == "logowanie.edu.test" {
				// Hold the reply until the client's 50 ms timeout ends the
				// request: a sync point, not a sleep (EG0078); 10 s is a safety bound.
				select {
				case <-r.Context().Done():
				case <-time.After(10 * time.Second):
				}
			}
			return false
		}, func(o *Options) { o.Timeout = 50 * time.Millisecond }, "logowanie.edu.test"},
		{"broken hop", func(w http.ResponseWriter, r *http.Request, host string) bool {
			if host == "cufs.edu.test" {
				w.WriteHeader(http.StatusFound) // a redirect without Location
				return true
			}
			return false
		}, nil, "redirect without Location"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			f.loginHook = tc.hook
			opts := f.opts()
			if tc.opts != nil {
				tc.opts(&opts)
			}
			clock, _ := newClock()
			cache := NewSessions()
			cache.SetNow(clock)
			var attempts atomic.Int32
			login := f.loginFn(&attempts, opts)
			for i := 1; i <= 2; i++ {
				_, err := Run(ctx, cache, k, login, "students", nil)
				if err == nil || errors.Is(err, ErrLoginRefused) || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("call %d: %v, want %q", i, err, tc.want)
				}
				if strings.Contains(err.Error(), "not retried") {
					t.Fatalf("call %d: backoff after a non-refusal: %v", i, err)
				}
				noSecret(t, "error", err.Error())
				if int(attempts.Load()) != i {
					t.Fatalf("call %d: %d login attempts", i, attempts.Load())
				}
			}
		})
	}
}

func TestSessions(t *testing.T) {
	ctx := context.Background()
	k := Key("ws", "uonet", "prod")

	t.Run("concurrent first calls log in once, two children read concurrently", func(t *testing.T) {
		f := newFake(t)
		cache := NewSessions()
		var attempts atomic.Int32
		login := f.loginFn(&attempts, f.opts())
		const n = 8
		var wg sync.WaitGroup
		errs := make(chan error, 2*n)
		for i := 0; i < n; i++ {
			for _, id := range []int{1001, 1002} {
				wg.Add(1)
				go func(id int) {
					defer wg.Done()
					_, err := Run(ctx, cache, k, login, "attendance", map[string]interface{}{"student": float64(id)})
					errs <- err
				}(id)
			}
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		if attempts.Load() != 1 || f.logins != 1 {
			t.Fatalf("%d login attempts, %d credential posts, want 1", attempts.Load(), f.logins)
		}
		counts := map[string]int{}
		for _, r := range f.requests() {
			if strings.HasPrefix(r.uri, "/gdansk/inst1/Frekwencja.mvc") {
				switch {
				case strings.Contains(r.cookie, "idBiezacyUczen=1001") && !strings.Contains(r.cookie, "idBiezacyUczen=1002"):
					counts["1001"]++
				case strings.Contains(r.cookie, "idBiezacyUczen=1002") && !strings.Contains(r.cookie, "idBiezacyUczen=1001"):
					counts["1002"]++
				default:
					t.Errorf("mixed or missing child cookie: %q", r.cookie)
				}
			}
		}
		if counts["1001"] != n || counts["1002"] != n {
			t.Fatalf("requests per child %v, want %d each", counts, n)
		}
	})

	t.Run("keys are kept apart", func(t *testing.T) {
		f := newFake(t)
		cache := NewSessions()
		var attempts atomic.Int32
		login := f.loginFn(&attempts, f.opts())
		a, err1 := cache.Get(Key("ws1", "uonet", "prod"), login)
		b, err2 := cache.Get(Key("ws2", "uonet", "prod"), login)
		c, err3 := cache.Get(Key("ws1", "other", "prod"), login)
		d, err4 := cache.Get(Key("ws1", "uonet", "test"), login)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			t.Fatal(err1, err2, err3, err4)
		}
		if a == b || a == c || a == d || b == c || attempts.Load() != 4 {
			t.Fatalf("sessions shared across keys (%d logins)", attempts.Load())
		}
		if again, _ := cache.Get(Key("ws1", "uonet", "prod"), login); again != a || attempts.Load() != 4 {
			t.Fatal("same key did not return the cached session")
		}
	})

	t.Run("invalidate keeps a newer session", func(t *testing.T) {
		f := newFake(t)
		cache := NewSessions()
		var attempts atomic.Int32
		login := f.loginFn(&attempts, f.opts())
		s1, _ := cache.Get(k, login)
		cache.Invalidate(k, s1)
		s2, _ := cache.Get(k, login)
		if s1 == s2 {
			t.Fatal("no new session after Invalidate")
		}
		cache.Invalidate(k, s1) // a late Invalidate of the stale one
		if s3, _ := cache.Get(k, login); s3 != s2 || attempts.Load() != 2 {
			t.Fatalf("newer session dropped (%d logins)", attempts.Load())
		}
	})

	t.Run("clear drops sessions and backoff", func(t *testing.T) {
		f := newFake(t)
		cache := NewSessions()
		var attempts atomic.Int32
		login := f.loginFn(&attempts, f.opts())
		s1, _ := cache.Get(k, login)
		cache.Clear()
		if s2, _ := cache.Get(k, login); s2 == s1 || attempts.Load() != 2 {
			t.Fatalf("Clear kept the session (%d logins)", attempts.Load())
		}
		g := newFake(t)
		g.refuse = true
		cache = NewSessions()
		login = g.loginFn(&attempts, g.opts())
		before := attempts.Load()
		if _, err := cache.Get(k, login); !errors.Is(err, ErrLoginRefused) {
			t.Fatal(err)
		}
		cache.Clear()
		g.refuse = false
		if s, err := cache.Get(k, login); err != nil || s == nil || attempts.Load() != before+2 {
			t.Fatalf("after Clear: %v, %d attempts since", err, attempts.Load()-before)
		}
	})

	t.Run("concurrent callers during backoff do not log in", func(t *testing.T) {
		f := newFake(t)
		f.refuse = true
		cache := NewSessions()
		var attempts atomic.Int32
		login := f.loginFn(&attempts, f.opts())
		if _, err := cache.Get(k, login); !errors.Is(err, ErrLoginRefused) {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := cache.Get(k, login); !errors.Is(err, ErrLoginRefused) {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		if attempts.Load() != 1 || f.passwordPosts() != 1 {
			t.Fatalf("%d attempts, %d password posts, want 1", attempts.Load(), f.passwordPosts())
		}
	})
}
