package teleport

import (
	"context"
	"errors"
	"strings"
	"sync"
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

var clusters = []Cluster{{Env: "dev", Host: "a.example", Tsh: "C:/t/tsh.exe"}, {Env: "prod", Host: "b.example", Port: 443, Tsh: "C:/t/tsh.exe"}}

type fakeRunner struct {
	mu       sync.Mutex
	status   []string
	stderr   string
	runErr   error
	deadline time.Time
	runs     int
	helpers  [][]string
	code     int
	block    chan struct{}
	started  chan struct{}
	startErr error
	waitErr  error
	helperDL time.Time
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

func (f *fakeRunner) Start(context.Context, string, []string) (Proc, error) {
	return nil, errors.New("unused")
}

func (f *fakeRunner) Helper(ctx context.Context, args []string) (func() (int, error), error) {
	f.mu.Lock()
	f.helpers = append(f.helpers, args)
	f.helperDL, _ = ctx.Deadline()
	code, block, started, startErr, waitErr := f.code, f.block, f.started, f.startErr, f.waitErr
	f.mu.Unlock()
	if startErr != nil {
		return nil, startErr
	}
	return func() (int, error) {
		if started != nil {
			close(started)
		}
		if block != nil {
			select {
			case <-block:
			case <-ctx.Done():
				return -1, ctx.Err()
			}
		}
		return code, waitErr
	}, nil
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

func TestLoginOK(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, future), statusOut(future, future)}}
	start := time.Now()
	r, err := svc(f).Login(context.Background(), clusters, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Logins) != 1 || r.Logins[0] != (LoginResult{Env: "dev", Result: "ok"}) {
		t.Errorf("logins %+v", r.Logins)
	}
	want := "teleport-login --env dev --proxy a.example:443 --tsh C:/t/tsh.exe --timeout 1m0s --user u@x"
	if len(f.helpers) != 1 || strings.Join(f.helpers[0], " ") != want {
		t.Errorf("args %v", f.helpers)
	}
	if d := f.helperDL.Sub(start); d < time.Minute+helperGrace-time.Second || d > time.Minute+helperGrace+time.Second {
		t.Errorf("helper deadline in %v", d)
	}
	if !r.Clusters[0].Valid {
		t.Errorf("fresh status %+v", r.Clusters)
	}
}

func TestLoginExitCodes(t *testing.T) {
	for code, want := range map[int]LoginResult{
		2: {Env: "dev", Result: "cancelled", Detail: "the owner cancelled or closed the login window"},
		3: {Env: "dev", Result: "timed_out", Detail: "no sign-in within 1m0s; the login window was closed"},
		4: {Env: "dev", Result: "failed", Detail: "the login window could not start (no loopback listener or browser)"},
		9: {Env: "dev", Result: "failed", Detail: "login helper exited 9"},
	} {
		f := &fakeRunner{status: []string{statusOut(past, future)}, code: code}
		r, _ := svc(f).Login(context.Background(), clusters, "dev", time.Minute)
		if r.Logins[0] != want {
			t.Errorf("code %d: %+v", code, r.Logins[0])
		}
	}
}

func TestLoginTimeout(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, future)}, block: make(chan struct{})}
	r, err := svc(f).Login(context.Background(), clusters, "dev", 10*time.Millisecond-helperGrace)
	if err != nil {
		t.Fatal(err)
	}
	if r.Logins[0].Result != "timed_out" || !strings.Contains(r.Logins[0].Detail, "no sign-in within") {
		t.Errorf("%+v", r.Logins[0])
	}
}

func TestLoginStartAndWaitErrors(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, future)}, startErr: ErrNoDesktop}
	r, _ := svc(f).Login(context.Background(), clusters, "dev", time.Minute)
	if r.Logins[0].Result != "failed" || !strings.Contains(r.Logins[0].Detail, "no interactive desktop session") {
		t.Errorf("start: %+v", r.Logins[0])
	}
	f = &fakeRunner{status: []string{statusOut(past, future)}, waitErr: errors.New("exit code: boom")}
	r, _ = svc(f).Login(context.Background(), clusters, "dev", time.Minute)
	if r.Logins[0].Result != "failed" || !strings.Contains(r.Logins[0].Detail, "boom") {
		t.Errorf("wait: %+v", r.Logins[0])
	}
}

func TestLoginUnsafeProfileUser(t *testing.T) {
	out := `{"active":{"profile_url":"https://a.example","username":"a b\"&x","valid_until":"` + past + `"}}`
	f := &fakeRunner{status: []string{out}}
	svc(f).Login(context.Background(), clusters, "dev", time.Minute)
	if strings.Contains(strings.Join(f.helpers[0], " "), "--user") {
		t.Errorf("unsafe user passed: %v", f.helpers[0])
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
	if r.Logins == nil || len(r.Logins) != 0 || len(f.helpers) != 0 {
		t.Errorf("all valid: %+v helpers %v", r.Logins, f.helpers)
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
	close(f.block)
	<-done
	f.mu.Lock()
	f.block, f.started, f.startErr = nil, nil, errors.New("no helper")
	f.mu.Unlock()
	if r, err := s.Login(context.Background(), clusters, "dev", time.Minute); err != nil || r.Logins[0].Result != "failed" {
		t.Fatalf("after first: %+v %v", r, err)
	}
	if _, err := s.Login(context.Background(), clusters, "dev", time.Minute); errors.Is(err, ErrBusy) {
		t.Error("lock not released after a start error")
	}
}

func TestLoginKeepsLoginsWhenFinalStatusFails(t *testing.T) {
	f := &fakeRunner{status: []string{statusOut(past, future), "garbage"}}
	r, err := svc(f).Login(context.Background(), clusters, "dev", time.Minute)
	if err != nil || len(r.Logins) != 1 || r.Logins[0].Result != "ok" || r.Clusters == nil || len(r.Clusters) != 0 || !strings.Contains(r.StatusError, "no JSON") {
		t.Errorf("%+v %v", r, err)
	}
}

func TestStatusHostCase(t *testing.T) {
	st, _ := svc(&fakeRunner{status: []string{statusOut(future, future)}}).Status(context.Background(), []Cluster{{Env: "dev", Host: "A.Example"}})
	if !st[0].LoggedIn || !st[0].Valid {
		t.Errorf("%+v", st[0])
	}
}
