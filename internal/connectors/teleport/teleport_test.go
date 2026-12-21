package teleport

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

const (
	future = "2026-12-21T20:00:00+01:00"
	past   = "2026-12-16T00:17:22+01:00"
)

func statusOut(active, other string) string {
	return `{"active":{"profile_url":"https://a.example:443","username":"u@x","valid_until":"` + active + `"},` +
		`"profiles":[{"profile_url":"https://b.example","username":"u@x","valid_until":"` + other + `"}]}`
}

var clusters = []Cluster{{Env: "dev", Host: "a.example", Tsh: "tsh"}, {Env: "prod", Host: "b.example", Port: 443, Tsh: "tsh"}}

type fakeRunner struct {
	mu        sync.Mutex
	status    []string
	stderr    string
	runErr    error
	deadline  time.Time
	runs      int
	starts    [][]string
	lines     []string
	exit      error
	block     chan struct{}
	started   chan struct{}
	startErr  error
	sawCancel bool
	opened    []string
	openErr   error
}

func (f *fakeRunner) Run(ctx context.Context, exe string, args []string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deadline, _ = ctx.Deadline()
	out := f.status[0]
	if len(f.status) > 1 {
		f.status = f.status[1:]
	}
	f.runs++
	return []byte(out), []byte(f.stderr), f.runErr
}

func (f *fakeRunner) Start(ctx context.Context, exe string, args []string, onLine func(string)) (func() error, error) {
	f.mu.Lock()
	f.starts = append(f.starts, args)
	lines, block, started, startErr := f.lines, f.block, f.started, f.startErr
	f.mu.Unlock()
	if startErr != nil {
		return nil, startErr
	}
	return func() error {
		for _, l := range lines {
			onLine(l)
		}
		if started != nil {
			close(started)
		}
		if block != nil {
			select {
			case <-block:
			case <-ctx.Done():
				f.mu.Lock()
				f.sawCancel = true
				f.mu.Unlock()
				return ctx.Err()
			}
		}
		return f.exit
	}, nil
}

func (f *fakeRunner) OpenURL(u string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, u)
	return f.openErr
}

func svc(f *fakeRunner) *Service { return &Service{Runner: f, Now: func() time.Time { return now }} }

func TestStatusValidAndExpired(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, future)}, stderr: "ERROR: Active profile expired.", runErr: errors.New("exit status 1")}
	st, err := svc(f).Status(context.Background(), clusters)
	if err != nil {
		t.Fatal(err)
	}
	if st[0].Valid || !st[0].LoggedIn || st[0].User != "u@x" || st[0].ValidUntil != past {
		t.Errorf("dev: %+v", st[0])
	}
	if !st[1].Valid || st[1].Proxy != "b.example:443" || st[1].LoginCommand != "tsh login --proxy=b.example:443" {
		t.Errorf("prod: %+v", st[1])
	}
}

func TestStatusProfileMatching(t *testing.T) {
	out := `{"active":null,"profiles":[{"profile_url":"https://b.example","username":"p","valid_until":"` + future + `"},` +
		`{"profile_url":"https://a.example:3080","username":"q","valid_until":"` + future + `"}]}`
	st, err := svc(&fakeRunner{status: []string{out}}).Status(context.Background(), clusters)
	if err != nil {
		t.Fatal(err)
	}
	if st[0].LoggedIn || st[0].Valid || st[0].User != "" {
		t.Errorf("dev on another port must not match: %+v", st[0])
	}
	if !st[1].LoggedIn || st[1].User != "p" {
		t.Errorf("prod without port matches 443: %+v", st[1])
	}
}

func TestStatusBadValidUntil(t *testing.T) {
	st, _ := svc(&fakeRunner{status: []string{statusOut("soon", "")}}).Status(context.Background(), clusters)
	if st[0].Valid || !st[0].LoggedIn || st[1].Valid {
		t.Errorf("%+v", st)
	}
}

func TestStatusNotLoggedIn(t *testing.T) {
	st, err := svc(&fakeRunner{status: []string{""}, stderr: "ERROR: Not logged in.", runErr: errors.New("exit status 1")}).Status(context.Background(), clusters)
	if err != nil || st[0].LoggedIn || st[1].LoggedIn {
		t.Errorf("%+v %v", st, err)
	}
	_, err = svc(&fakeRunner{status: []string{"garbage"}, stderr: strings.Repeat("e", 500) + "TAIL", runErr: errors.New("exit status 2")}).Status(context.Background(), clusters)
	if err == nil || !strings.HasSuffix(err.Error(), "TAIL") || len(err.Error()) > 360 {
		t.Errorf("unparsable: %v", err)
	}
}

func TestStatusTimeout(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(future, future)}}
	start := time.Now()
	svc(f).Status(context.Background(), clusters)
	if d := f.deadline.Sub(start); d < StatusTimeout-time.Second || d > StatusTimeout+time.Second {
		t.Errorf("deadline in %v, want %v", d, StatusTimeout)
	}
}

func TestStatusOutputCap(t *testing.T) {
	_, err := svc(&fakeRunner{status: []string{strings.Repeat(" ", MaxStatusBytes+1)}}).Status(context.Background(), clusters)
	if err == nil || !strings.Contains(err.Error(), "over") {
		t.Errorf("err = %v", err)
	}
}

const loginLine = "Use the following URL to authenticate: http://127.0.0.1:5555/abc-123"

func TestLoginOK(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, future), statusOut(future, future)}, lines: []string{"Starting", loginLine, loginLine}}
	r, err := svc(f).Login(context.Background(), clusters, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Logins) != 1 || r.Logins[0] != (LoginResult{Env: "dev", Result: "ok", BrowserOpened: true}) {
		t.Errorf("logins %+v", r.Logins)
	}
	if strings.Join(f.starts[0], " ") != "login --proxy=a.example:443 --browser=none --user=u@x" {
		t.Errorf("args %v", f.starts[0])
	}
	if len(f.opened) != 1 || f.opened[0] != "http://127.0.0.1:5555/abc-123" {
		t.Errorf("opened %v", f.opened)
	}
	if !r.Clusters[0].Valid {
		t.Errorf("fresh status %+v", r.Clusters)
	}
}

func TestLoginTimeout(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, future)}, lines: []string{loginLine}, block: make(chan struct{})}
	r, err := svc(f).Login(context.Background(), clusters, "dev", 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if r.Logins[0].Result != "timed_out" || !r.Logins[0].BrowserOpened || !f.sawCancel {
		t.Errorf("%+v cancel=%v", r.Logins[0], f.sawCancel)
	}
}

func TestLoginFailed(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, future)}, lines: []string{loginLine, strings.Repeat("x", 400), "ERROR: access denied"}, exit: errors.New("exit status 1")}
	r, _ := svc(f).Login(context.Background(), clusters, "dev", time.Minute)
	l := r.Logins[0]
	if l.Result != "failed" || l.URL != "" || !l.BrowserOpened || len(l.Detail) > 300 || !strings.HasSuffix(l.Detail, "access denied") || strings.Contains(l.Detail, "127.0.0.1") {
		t.Errorf("%+v", l)
	}
}

func TestLoginNoURL(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, future)}, lines: []string{"already logged in"}}
	r, _ := svc(f).Login(context.Background(), clusters, "dev", time.Minute)
	if r.Logins[0] != (LoginResult{Env: "dev", Result: "ok"}) {
		t.Errorf("exit 0: %+v", r.Logins[0])
	}
	f = &fakeRunner{status: []string{statusOut(past, future)}, lines: []string{"bad proxy"}, exit: errors.New("exit status 1")}
	r, _ = svc(f).Login(context.Background(), clusters, "dev", time.Minute)
	if r.Logins[0].Result != "failed" || r.Logins[0].Detail != "bad proxy" {
		t.Errorf("exit 1: %+v", r.Logins[0])
	}
}

func TestLoginBrowserFails(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, future)}, lines: []string{loginLine}, openErr: errors.New("no session")}
	r, _ := svc(f).Login(context.Background(), clusters, "dev", time.Minute)
	l := r.Logins[0]
	if l.BrowserOpened || l.URL != "http://127.0.0.1:5555/abc-123" || l.Result != "ok" || !strings.Contains(l.Detail, "no session") {
		t.Errorf("%+v", l)
	}
}

func TestLoginSelection(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, past)}}
	r, _ := svc(f).Login(context.Background(), clusters, "", time.Minute)
	if len(r.Logins) != 2 || r.Logins[0].Env != "dev" || r.Logins[1].Env != "prod" {
		t.Errorf("both invalid: %+v", r.Logins)
	}
	f = &fakeRunner{status: []string{statusOut(future, future)}}
	r, _ = svc(f).Login(context.Background(), clusters, "", time.Minute)
	if r.Logins == nil || len(r.Logins) != 0 || len(f.starts) != 0 {
		t.Errorf("all valid: %+v starts %v", r.Logins, f.starts)
	}
	r, _ = svc(f).Login(context.Background(), clusters, "prod", time.Minute)
	if len(r.Logins) != 1 || r.Logins[0].Env != "prod" {
		t.Errorf("env given: %+v", r.Logins)
	}
	if _, err := svc(f).Login(context.Background(), clusters, "qa", time.Minute); err == nil {
		t.Error("unknown env accepted")
	}
}

func TestLoginBusy(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, future)}, block: make(chan struct{}), started: make(chan struct{})}
	s := svc(f)
	done := make(chan struct{})
	go func() {
		s.Login(context.Background(), clusters, "dev", time.Minute)
		close(done)
	}()
	<-f.started
	if _, err := s.Login(context.Background(), clusters, "dev", time.Minute); !errors.Is(err, ErrBusy) {
		t.Fatalf("second login: %v", err)
	}
	f.mu.Lock()
	n := len(f.starts)
	f.mu.Unlock()
	if n != 1 {
		t.Errorf("starts = %d", n)
	}
	close(f.block)
	<-done
	f.mu.Lock()
	f.block, f.started, f.startErr = nil, nil, errors.New("no tsh")
	f.mu.Unlock()
	r, err := s.Login(context.Background(), clusters, "dev", time.Minute)
	if err != nil || r.Logins[0].Result != "failed" {
		t.Fatalf("after first: %+v %v", r, err)
	}
	var calls atomic.Int32
	f.startErr = nil
	for i := 0; i < 2; i++ {
		if _, err := s.Login(context.Background(), clusters, "dev", time.Minute); err == nil {
			calls.Add(1)
		}
	}
	if calls.Load() != 2 {
		t.Error("lock not released after a start error")
	}
}

func TestLoginURL(t *testing.T) {
	for in, want := range map[string]string{
		loginLine:                         "http://127.0.0.1:5555/abc-123",
		"open https://sso.example/x?a=1.": "https://sso.example/x?a=1",
		"no url here":                     "",
		`bad "http://x.example/"`:         "",
		"http://":                         "",
		"ftp://x.example/":                "",
	} {
		if got := LoginURL(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestLineCap(t *testing.T) {
	var got []string
	ReadLines(strings.NewReader(strings.Repeat("a", MaxLineBytes+5000)+"\nnext\nlast"), func(l string) { got = append(got, l) })
	if len(got) != 3 || len(got[0]) != MaxLineBytes || got[1] != "next" || got[2] != "last" {
		t.Errorf("%d lines, first %d bytes, %v", len(got), len(got[0]), got[1:])
	}
}

// The fake prints the URL and exits at once, so done and the URL are ready
// together; the URL must still be opened every time (review finding).
func TestLoginURLThenFastExit(t *testing.T) {
	for i := 0; i < 300; i++ {
		f := &fakeRunner{status: []string{statusOut(past, future)}, lines: []string{loginLine}}
		r, _ := svc(f).Login(context.Background(), clusters, "dev", time.Minute)
		if !r.Logins[0].BrowserOpened || len(f.opened) != 1 {
			t.Fatalf("run %d: %+v opened %v", i, r.Logins[0], f.opened)
		}
	}
}

func TestLoginOpensOnlyAllowedURL(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, future)}, lines: []string{
		"see https://docs.example/upgrade", "error from https://evil.example/sso", "http://a.example/web/login", "open https://A.EXAMPLE/web/login"}}
	r, _ := svc(f).Login(context.Background(), clusters, "dev", time.Minute)
	if len(f.opened) != 1 || f.opened[0] != "https://A.EXAMPLE/web/login" || !r.Logins[0].BrowserOpened {
		t.Errorf("opened %v, %+v", f.opened, r.Logins[0])
	}
}

func TestAllowedURL(t *testing.T) {
	c := Cluster{Host: "a.example"}
	for u, want := range map[string]bool{
		"http://127.0.0.1:5555/x": true, "https://localhost:1/x": true, "http://[::1]:2/x": true,
		"https://a.example/web": true, "https://A.example:443/web": true,
		"http://a.example/web": false, "https://b.example/web": false, "https://a.example.evil/x": false, "ftp://127.0.0.1/": false,
	} {
		if got := allowedURL(u, c); got != want {
			t.Errorf("%s: %v, want %v", u, got, want)
		}
	}
}

func TestLoginKeepsLoginsWhenFinalStatusFails(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, future), "garbage"}, lines: []string{loginLine}}
	r, err := svc(f).Login(context.Background(), clusters, "dev", time.Minute)
	if err != nil || len(r.Logins) != 1 || r.Logins[0].Result != "ok" || r.Clusters == nil || len(r.Clusters) != 0 || !strings.Contains(r.StatusError, "no JSON") {
		t.Errorf("%+v %v", r, err)
	}
}

func TestLoginTimeoutDetail(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, future)}, block: make(chan struct{})}
	r, _ := svc(f).Login(context.Background(), clusters, "dev", 50*time.Millisecond)
	l := r.Logins[0]
	if l.Result != "timed_out" || l.BrowserOpened || l.URL != "" || !strings.Contains(l.Detail, "no login within 50ms") {
		t.Errorf("%+v", l)
	}
}

func TestStatusHostCase(t *testing.T) {
	st, _ := svc(&fakeRunner{status: []string{statusOut(future, future)}}).Status(context.Background(), []Cluster{{Env: "dev", Host: "A.Example"}})
	if !st[0].LoggedIn || !st[0].Valid {
		t.Errorf("%+v", st[0])
	}
}
