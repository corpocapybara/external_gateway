package teleport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type fakeProc struct {
	pid    int
	done   chan struct{}
	once   sync.Once
	mu     sync.Mutex
	killed bool
	onDone func() // when set, run by the next Done, which then reports "running"
}

func (p *fakeProc) Done() <-chan struct{} {
	p.mu.Lock()
	hook := p.onDone
	p.onDone = nil
	p.mu.Unlock()
	if hook != nil {
		hook()
		return make(chan struct{})
	}
	return p.done
}
func (p *fakeProc) Pid() int              { return p.pid }
func (p *fakeProc) exit()                 { p.once.Do(func() { close(p.done) }) }
func (p *fakeProc) Kill() {
	p.mu.Lock()
	p.killed = true
	p.mu.Unlock()
	p.exit()
}
func (p *fakeProc) wasKilled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.killed
}

type fakeTimer struct {
	c       *fakeClock
	at      time.Time
	f       func()
	stopped bool
}

func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := !t.stopped
	t.stopped = true
	return was
}

// fakeClock: the 250 ms poll fires at once and moves the time; other timers
// fire on advance.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
	afters []fakeAfter
}

type fakeAfter struct {
	at time.Time
	ch chan time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{c: c, at: c.now.Add(d), f: f}
	c.timers = append(c.timers, t)
	return t
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	if d == tunnelPoll {
		c.advance(d)
		ch <- c.Now()
		return ch
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.afters = append(c.afters, fakeAfter{c.now.Add(d), ch})
	return ch
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []func()
	for _, t := range c.timers {
		if !t.stopped && !t.at.After(c.now) {
			t.stopped = true
			due = append(due, t.f)
		}
	}
	rest := c.afters[:0]
	for _, a := range c.afters {
		if a.at.After(c.now) {
			rest = append(rest, a)
		} else {
			a.ch <- c.now
		}
	}
	c.afters = rest
	c.mu.Unlock()
	for _, f := range due {
		f()
	}
}

type tunnelRig struct {
	a     *AppTunnels
	clock *fakeClock

	mu       sync.Mutex
	runs     [][]string
	starts   [][]string
	procs    []*fakeProc
	port     int
	runErr   error
	invalid  bool
	probeFn  func(ctx context.Context, p *fakeProc) error
	probed   []int
	runFn    func()
	startFn  func()
	statusFn func() error
	startErr error
	pickErr  error
	probeCtl chan struct{} // when set, Probe waits for it
	probing  chan struct{} // one value per Probe call that waits
}

func (r *tunnelRig) Run(_ context.Context, _ string, args []string) ([]byte, []byte, error) {
	r.mu.Lock()
	hook := r.runFn
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs = append(r.runs, args)
	return []byte("tsh-secret-out"), []byte("tsh-secret-err"), r.runErr
}

func (r *tunnelRig) Helper(context.Context, []string, []byte) (func() (int, error), error) {
	return nil, errors.New("unused")
}

func (r *tunnelRig) Start(_ context.Context, _ string, args []string) (Proc, error) {
	r.mu.Lock()
	hook := r.startFn
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.starts = append(r.starts, args)
	if r.startErr != nil {
		return nil, r.startErr
	}
	p := &fakeProc{pid: 100 + len(r.procs), done: make(chan struct{})}
	r.procs = append(r.procs, p)
	return p, nil
}

func (r *tunnelRig) counts() (runs, starts int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.runs), len(r.starts)
}

func (r *tunnelRig) proc(i int) *fakeProc {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.procs[i]
}

func newRig() *tunnelRig {
	r := &tunnelRig{clock: &fakeClock{now: now}, port: 4000}
	r.a = &AppTunnels{
		Runner: r,
		Clock:  r.clock,
		Status: func(context.Context, Cluster) (ClusterStatus, error) {
			r.mu.Lock()
			hook, invalid := r.statusFn, r.invalid
			r.mu.Unlock()
			if hook != nil {
				if err := hook(); err != nil {
					return ClusterStatus{}, err
				}
			}
			return ClusterStatus{Valid: !invalid}, nil
		},
		PickPort: func() (int, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.port++
			return r.port, r.pickErr
		},
		Probe: func(ctx context.Context, port, pid int) error {
			r.mu.Lock()
			p, fn, ctl, probing := r.procs[pid-100], r.probeFn, r.probeCtl, r.probing
			r.probed = append(r.probed, port)
			r.mu.Unlock()
			if ctl != nil {
				probing <- struct{}{}
				<-ctl
			}
			if fn != nil {
				return fn(ctx, p)
			}
			return nil
		},
	}
	return r
}

// recv is a receive that fails the test instead of hanging.
func recv[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("nothing received")
		panic("unreachable")
	}
}

// startsDone waits for every start goroutine to end.
func (r *tunnelRig) startsDone(t *testing.T) {
	t.Helper()
	done := make(chan struct{})
	go func() { r.a.starts.Wait(); close(done) }()
	recv(t, done)
}

// eventually yields until cond holds.
func eventually(t *testing.T, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !cond(); runtime.Gosched() {
		if time.Now().After(end) {
			t.Fatal("condition never held")
		}
	}
}

// block makes every Probe wait until the returned channel is closed.
func (r *tunnelRig) block() (release chan struct{}, probing chan struct{}) {
	r.probeCtl, r.probing = make(chan struct{}), make(chan struct{}, 16)
	return r.probeCtl, r.probing
}

func (r *tunnelRig) lease(t *testing.T) *Lease {
	t.Helper()
	got := recv(t, r.acquireAsync(context.Background()))
	if got.err != nil {
		t.Fatal(got.err)
	}
	return got.lease
}

func (r *tunnelRig) acquire(t *testing.T) (string, func()) {
	t.Helper()
	l := r.lease(t)
	return l.Base, l.Release
}

// fail is an Acquire that must fail.
func (r *tunnelRig) fail(t *testing.T) error {
	t.Helper()
	got := recv(t, r.acquireAsync(context.Background()))
	if got.err == nil {
		t.Fatal("acquire succeeded")
	}
	return got.err
}

type acquired struct {
	lease *Lease
	err   error
}

func (r *tunnelRig) acquireAsync(ctx context.Context) chan acquired {
	ch := make(chan acquired, 1)
	go func() {
		l, err := r.a.Acquire(ctx, clusters[1], "grafana")
		ch <- acquired{l, err}
	}()
	return ch
}

// waiters yields until n callers wait on the start.
func (r *tunnelRig) waiters(t *testing.T, n int) {
	t.Helper()
	eventually(t, func() bool {
		r.a.mu.Lock()
		defer r.a.mu.Unlock()
		got := 0
		for _, c := range r.a.starting {
			got = c.waiters
		}
		return got == n
	})
}

func TestAppTunnelStartReuseIdleStop(t *testing.T) {
	r := newRig()
	base, rel1 := r.acquire(t)
	base2, rel2 := r.acquire(t)
	runs, starts := r.counts()
	if base != "http://127.0.0.1:4001" || base2 != base || runs != 1 || starts != 1 {
		t.Fatalf("%s %s runs %d starts %d", base, base2, runs, starts)
	}
	if len(r.probed) != 1 || r.probed[0] != 4001 {
		t.Errorf("probed %v", r.probed)
	}
	if got := strings.Join(r.runs[0], " "); got != "--proxy=b.example:443 apps login grafana" {
		t.Errorf("login args %q", got)
	}
	if got := strings.Join(r.starts[0], " "); got != "--proxy=b.example:443 proxy app grafana --port 4001" {
		t.Errorf("start args %q", got)
	}
	rel1()
	rel2()
	r.clock.advance(tunnelIdle - time.Second)
	if r.proc(0).wasKilled() {
		t.Fatal("stopped before the idle limit")
	}
	r.clock.advance(time.Second)
	if !r.proc(0).wasKilled() {
		t.Fatal("idle tunnel not stopped")
	}
	if base, _ = r.acquire(t); base != "http://127.0.0.1:4002" {
		t.Errorf("restart: %s", base)
	}
}

func TestAppTunnelSingleFlight(t *testing.T) {
	r := newRig()
	release, _ := r.block()
	var chs []chan acquired
	for i := 0; i < 8; i++ {
		chs = append(chs, r.acquireAsync(context.Background()))
	}
	r.waiters(t, 8)
	close(release)
	for _, ch := range chs {
		if got := recv(t, ch); got.err != nil || got.lease.Base != "http://127.0.0.1:4001" {
			t.Fatalf("%+v", got)
		}
	}
	if runs, starts := r.counts(); runs != 1 || starts != 1 {
		t.Errorf("runs %d starts %d", runs, starts)
	}
}

func TestAppTunnelInFlightDefersIdle(t *testing.T) {
	r := newRig()
	_, rel1 := r.acquire(t)
	_, rel2 := r.acquire(t)
	rel1()
	r.clock.advance(10 * time.Minute)
	if r.proc(0).wasKilled() {
		t.Fatal("stopped with a request in flight")
	}
	rel2()
	r.clock.advance(tunnelIdle)
	if !r.proc(0).wasKilled() {
		t.Fatal("not stopped after the last release")
	}
}

func TestAppTunnelMaxLifetime(t *testing.T) {
	r := newRig()
	_, rel := r.acquire(t)
	r.clock.advance(tunnelMaxAge)
	base, _ := r.acquire(t)
	if _, starts := r.counts(); starts != 2 || base != "http://127.0.0.1:4002" {
		t.Fatalf("starts %d base %s", starts, base)
	}
	if r.proc(0).wasKilled() {
		t.Fatal("old tunnel stopped with a request in flight")
	}
	rel()
	if !r.proc(0).wasKilled() || r.proc(1).wasKilled() {
		t.Fatal("want only the old tunnel stopped")
	}
}

func TestAppTunnelRetiringHungRequest(t *testing.T) {
	r := newRig()
	r.acquire(t)
	r.clock.advance(tunnelMaxAge)
	r.clock.advance(tunnelRetire - time.Second)
	if r.proc(0).wasKilled() {
		t.Fatal("stopped early")
	}
	r.clock.advance(time.Second)
	if !r.proc(0).wasKilled() {
		t.Fatal("hung request keeps the retiring tunnel alive")
	}
}

func TestAppTunnelAgeCheckOnAcquire(t *testing.T) {
	r := newRig()
	_, rel := r.acquire(t)
	rel()
	r.clock.mu.Lock()
	r.clock.now = r.clock.now.Add(tunnelMaxAge) // no timer fires
	r.clock.mu.Unlock()
	if base, _ := r.acquire(t); base != "http://127.0.0.1:4002" || !r.proc(0).wasKilled() {
		t.Fatalf("an over-age tunnel was reused: %s", base)
	}
}

func TestAppTunnelAgeCountsFromProcessStart(t *testing.T) {
	r := newRig()
	r.probeFn = func(context.Context, *fakeProc) error {
		r.clock.advance(10 * time.Second) // a slow start
		return nil
	}
	r.acquire(t)
	r.clock.advance(tunnelMaxAge - 10*time.Second)
	r.a.mu.Lock()
	defer r.a.mu.Unlock()
	if len(r.a.tunnels) != 0 {
		t.Error("30 minutes after the start the tunnel still takes requests")
	}
}

func TestAppTunnelRetryOnEarlyExit(t *testing.T) {
	r := newRig()
	r.probeFn = func(_ context.Context, p *fakeProc) error {
		if p.pid == 100 {
			p.exit() // gone although the probe answered
		}
		return nil
	}
	if base, _ := r.acquire(t); base != "http://127.0.0.1:4002" {
		t.Fatalf("base %s", base)
	}

	r = newRig()
	r.probeFn = func(_ context.Context, p *fakeProc) error { p.exit(); return errors.New("not ready") }
	err := r.fail(t)
	if _, starts := r.counts(); starts != tunnelTries || strings.Contains(err.Error(), "400") {
		t.Fatalf("starts %d err %v", starts, err)
	}
}

func TestAppTunnelExitMidRequest(t *testing.T) {
	r := newRig()
	old := r.lease(t)
	r.proc(0).exit()
	eventually(t, r.proc(0).wasKilled) // the watcher drops it without another Acquire
	if !old.Exited() {
		t.Error("lease does not report the exit")
	}
	fresh := r.lease(t)
	if _, starts := r.counts(); starts != 2 || fresh.Base != "http://127.0.0.1:4002" {
		t.Fatalf("starts %d base %s", starts, fresh.Base)
	}
	old.Stop()
	old.Release()
	if r.proc(1).wasKilled() {
		t.Fatal("the dead tunnel's lease touched the new one")
	}
	fresh.Release()
	r.clock.advance(tunnelIdle)
	if !r.proc(1).wasKilled() {
		t.Error("new tunnel not idle-stopped")
	}
}

func TestAppTunnelStopIsPerTunnel(t *testing.T) {
	r := newRig()
	r.a.PickPort = func() (int, error) { return 4001, nil } // a reused port
	old := r.lease(t)
	old.Stop()
	fresh := r.lease(t)
	old.Stop()
	if old.Base != fresh.Base || r.proc(1).wasKilled() {
		t.Fatal("a stale lease stopped the newer tunnel")
	}
}

func TestAppTunnelFailedStartIsForgotten(t *testing.T) {
	r := newRig()
	r.invalid = true
	r.fail(t)
	r.mu.Lock()
	r.invalid = false
	r.mu.Unlock()
	r.acquire(t)
}

func TestAppTunnelNeedsValidLogin(t *testing.T) {
	r := newRig()
	r.invalid = true
	err := r.fail(t)
	runs, starts := r.counts()
	if !errors.Is(err, errLoginNeeded) || !strings.Contains(err.Error(), "teleport.login with env prod") || runs+starts != 0 {
		t.Fatalf("%v runs %d starts %d", err, runs, starts)
	}
}

func TestAppTunnelAppsLoginFails(t *testing.T) {
	r := newRig()
	r.runErr = errors.New("exit status 1")
	var logged []string
	r.a.Log = func(step string, err error) { logged = append(logged, step+": "+err.Error()) }
	err := r.fail(t)
	if _, starts := r.counts(); !errors.Is(err, errLoginNeeded) || starts != 0 || strings.Contains(err.Error(), "tsh-secret") {
		t.Fatalf("%v starts %d", err, starts)
	}
	if len(logged) != 1 || logged[0] != "apps login: exit status 1: tsh-secret-err" {
		t.Errorf("logged %q", logged)
	}
}

func TestAppTunnelStartErrors(t *testing.T) {
	detail := errors.New("detail 127.0.0.1:4001 tsh-secret")
	for _, c := range []struct {
		name, want, logged string
		set                func(r *tunnelRig)
	}{
		{"status", "teleport status for env prod failed; see teleport.status", "status",
			func(r *tunnelRig) { r.statusFn = func() error { return detail } }},
		{"no desktop", ErrNoDesktop.Error(), "status",
			func(r *tunnelRig) { r.statusFn = func() error { return ErrNoDesktop } }},
		{"start", "starting the tunnel to grafana failed", "start",
			func(r *tunnelRig) { r.startErr = detail }},
		{"start without desktop", ErrNoDesktop.Error(), "start",
			func(r *tunnelRig) { r.startErr = ErrNoDesktop }},
		{"port", "tunnel to grafana: no free loopback port", "pick port",
			func(r *tunnelRig) { r.pickErr = detail }},
		{"probe", "tunnel to grafana did not become ready", "readiness probe",
			func(r *tunnelRig) { r.probeFn = func(context.Context, *fakeProc) error { return detail } }},
	} {
		r := newRig()
		var steps []string
		r.a.Log = func(step string, _ error) { steps = append(steps, step) }
		c.set(r)
		if err := r.fail(t); err.Error() != c.want || len(steps) != 1 || steps[0] != c.logged {
			t.Errorf("%s: %v, logged %v", c.name, err, steps)
		}
	}
}

func TestAppTunnelLauncherDuringReadiness(t *testing.T) {
	r := newRig()
	r.probeFn = func(context.Context, *fakeProc) error {
		return healthAnswer{302, "https://grafana.b.example/web/launch/grafana"}
	}
	err := r.fail(t)
	if !errors.Is(err, errLoginNeeded) || err.Error() != SessionInvalid("grafana", "prod").Error() || !r.proc(0).wasKilled() {
		t.Fatalf("%v", err)
	}
	if len(r.probed) != 1 {
		t.Errorf("probed %d times", len(r.probed))
	}
}

func TestAppTunnelPortWaitTimeout(t *testing.T) {
	r := newRig()
	r.probeFn = func(context.Context, *fakeProc) error { return errors.New("not ready") }
	err := r.fail(t)
	if _, starts := r.counts(); err.Error() != "tunnel to grafana did not become ready" || starts != 1 || !r.proc(0).wasKilled() {
		t.Fatalf("%v starts %d", err, starts)
	}
}

func TestAppTunnelCloseKillsAll(t *testing.T) {
	r := newRig()
	r.acquire(t)
	release, probing := r.block()
	ch := make(chan error, 1)
	go func() {
		_, err := r.a.Acquire(context.Background(), clusters[0], "grafana")
		ch <- err
	}()
	recv(t, probing)
	r.a.Close()
	if err := recv(t, ch); !errors.Is(err, ErrShuttingDown) {
		t.Errorf("waiter: %v", err)
	}
	if !r.proc(0).wasKilled() || !r.proc(1).wasKilled() {
		t.Error("a process survived Close")
	}
	close(release)
	if err := r.fail(t); !errors.Is(err, ErrShuttingDown) {
		t.Errorf("after Close: %v", err)
	}
}

// Close at each point of a start: the waiter fails and no process survives.
func TestAppTunnelCloseDuringStart(t *testing.T) {
	for _, c := range []struct {
		name   string
		starts int
		set    func(r *tunnelRig, pause func())
	}{
		{"status", 0, func(r *tunnelRig, pause func()) { r.statusFn = func() error { pause(); return nil } }},
		{"apps login", 0, func(r *tunnelRig, pause func()) { r.runFn = pause }},
		{"start", 1, func(r *tunnelRig, pause func()) { r.startFn = pause }},
		{"ready, not published", 1, func(r *tunnelRig, pause func()) {
			r.probeFn = func(_ context.Context, p *fakeProc) error {
				p.mu.Lock()
				p.onDone = pause // the exit check right after this probe
				p.mu.Unlock()
				return nil
			}
		}},
	} {
		r := newRig()
		reached, resume := make(chan struct{}), make(chan struct{})
		c.set(r, func() { close(reached); <-resume })
		ch := r.acquireAsync(context.Background())
		recv(t, reached)
		r.a.Close()
		if got := recv(t, ch); !errors.Is(got.err, ErrShuttingDown) {
			t.Errorf("%s: %v", c.name, got.err)
		}
		close(resume)
		r.startsDone(t)
		if _, starts := r.counts(); starts != c.starts {
			t.Errorf("%s: %d starts", c.name, starts)
		}
		for _, p := range r.procs {
			if !p.wasKilled() {
				t.Errorf("%s: a process survived", c.name)
			}
		}
		if len(r.a.live) != 0 {
			t.Errorf("%s: a tunnel was published", c.name)
		}
	}
}

func TestAppTunnelReleaseRules(t *testing.T) {
	timers := func(r *tunnelRig) int {
		r.clock.mu.Lock()
		defer r.clock.mu.Unlock()
		return len(r.clock.timers)
	}

	r := newRig()
	_, rel1 := r.acquire(t)
	_, rel2 := r.acquire(t)
	rel1()
	rel1()
	r.clock.advance(tunnelIdle)
	if r.proc(0).wasKilled() {
		t.Fatal("a double release counted twice")
	}
	rel2()
	stale := r.clock.timers[len(r.clock.timers)-1].f
	_, rel3 := r.acquire(t)
	rel3()
	stale()
	if r.proc(0).wasKilled() {
		t.Fatal("a stale idle callback stopped the tunnel")
	}

	_, rel := r.acquire(t)
	r.a.Close()
	n := timers(r)
	rel()
	if timers(r) != n {
		t.Error("release after Close armed a timer")
	}

	r = newRig()
	_, rel = r.acquire(t)
	r.proc(0).exit()
	r.acquire(t) // sees the exit and replaces the tunnel
	n = timers(r)
	rel()
	if timers(r) != n {
		t.Error("release after Done armed a timer")
	}
}

func TestAppTunnelWaiterCancel(t *testing.T) {
	r := newRig()
	release, probing := r.block()
	r.probeFn = func(ctx context.Context, _ *fakeProc) error { return ctx.Err() }
	ctx, cancel := context.WithCancel(context.Background())
	first := r.acquireAsync(ctx)
	r.waiters(t, 1)
	second := r.acquireAsync(context.Background())
	r.waiters(t, 2)
	recv(t, probing)
	cancel()
	if got := recv(t, first); !errors.Is(got.err, context.Canceled) {
		t.Fatalf("first: %v", got.err)
	}
	close(release)
	got := recv(t, second)
	if got.err != nil {
		t.Fatal(got.err)
	}
	got.lease.Release()
	r.clock.advance(tunnelIdle)
	if !r.proc(0).wasKilled() {
		t.Error("the cancelled waiter still counts as in flight")
	}
}

func TestHealthOK(t *testing.T) {
	status, followed := 200, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(status)
		case "/elsewhere":
			followed = true
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	if err := healthOK(context.Background(), port); err != nil {
		t.Fatal(err)
	}
	for _, status = range []int{204, 302, 500} {
		var h healthAnswer
		if err := healthOK(context.Background(), port); !errors.As(err, &h) || h.status != status || h.location != "/elsewhere" {
			t.Errorf("%d: %v", status, err)
		}
	}
	if followed {
		t.Error("redirect followed")
	}
}

func TestConnectionLost(t *testing.T) {
	op := func(e error) error { return fmt.Errorf("x: %w", &net.OpError{Op: "read", Err: e}) }
	for _, c := range []struct {
		err  error
		want bool
	}{
		{op(syscall.ECONNREFUSED), true},
		{op(syscall.ECONNRESET), true},
		{op(os.NewSyscallError("connectex", syscall.Errno(10061))), true},
		{fmt.Errorf("x: %w", io.EOF), true},
		{fmt.Errorf("x: %w", io.ErrUnexpectedEOF), true},
		{op(os.ErrDeadlineExceeded), false},
		{fmt.Errorf("x: %w", context.DeadlineExceeded), false},
		{errors.New("response exceeds 1 bytes"), false},
		{op(syscall.EACCES), false},
	} {
		if got := ConnectionLost(c.err); got != c.want {
			t.Errorf("%v: %v", c.err, got)
		}
	}
}

func TestListenerOwnedBy(t *testing.T) {
	lo, any := [4]byte{127, 0, 0, 1}, [4]byte{}
	for _, c := range []struct {
		name string
		rows []listener
		want bool
	}{
		{"owner", []listener{{lo, 80, 7}, {any, 81, 9}}, true},
		{"other pid", []listener{{lo, 80, 8}}, false},
		{"wildcard too", []listener{{lo, 80, 7}, {any, 80, 7}}, false},
		{"none", nil, false},
	} {
		if got := listenerOwnedBy(c.rows, 80, 7); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
