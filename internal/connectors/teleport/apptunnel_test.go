package teleport

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeProc struct {
	pid    int
	done   chan struct{}
	once   sync.Once
	mu     sync.Mutex
	killed bool
}

func (p *fakeProc) Done() <-chan struct{} { return p.done }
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
	probeFn  func(p *fakeProc) error
	probeCtl chan struct{} // when set, Probe waits for it
	probing  chan struct{} // one value per Probe call that waits
}

func (r *tunnelRig) Run(_ context.Context, _ string, args []string) ([]byte, []byte, error) {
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
	defer r.mu.Unlock()
	r.starts = append(r.starts, args)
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
			defer r.mu.Unlock()
			return ClusterStatus{Valid: !r.invalid}, nil
		},
		PickPort: func() (int, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.port++
			return r.port, nil
		},
		Probe: func(_ context.Context, _, pid int) error {
			r.mu.Lock()
			p, fn, ctl, probing := r.procs[pid-100], r.probeFn, r.probeCtl, r.probing
			r.mu.Unlock()
			if ctl != nil {
				probing <- struct{}{}
				<-ctl
			}
			if fn != nil {
				return fn(p)
			}
			return nil
		},
	}
	return r
}

// block makes every Probe wait until the returned channel is closed.
func (r *tunnelRig) block() (release chan struct{}, probing chan struct{}) {
	r.probeCtl, r.probing = make(chan struct{}), make(chan struct{}, 16)
	return r.probeCtl, r.probing
}

func (r *tunnelRig) acquire(t *testing.T) (string, func()) {
	t.Helper()
	base, release, err := r.a.Acquire(context.Background(), clusters[1], "grafana")
	if err != nil {
		t.Fatal(err)
	}
	return base, release
}

type acquired struct {
	base    string
	release func()
	err     error
}

func (r *tunnelRig) acquireAsync(ctx context.Context) chan acquired {
	ch := make(chan acquired, 1)
	go func() {
		base, release, err := r.a.Acquire(ctx, clusters[1], "grafana")
		ch <- acquired{base, release, err}
	}()
	return ch
}

// waiters yields until n callers wait on the start.
func (r *tunnelRig) waiters(n int) {
	for {
		r.a.mu.Lock()
		got := 0
		for _, c := range r.a.starting {
			got = c.waiters
		}
		r.a.mu.Unlock()
		if got == n {
			return
		}
		runtime.Gosched()
	}
}

func TestAppTunnelStartReuseIdleStop(t *testing.T) {
	r := newRig()
	base, rel1 := r.acquire(t)
	base2, rel2 := r.acquire(t)
	runs, starts := r.counts()
	if base != "http://127.0.0.1:4001" || base2 != base || runs != 1 || starts != 1 {
		t.Fatalf("%s %s runs %d starts %d", base, base2, runs, starts)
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
	r.waiters(8)
	close(release)
	for _, ch := range chs {
		if got := <-ch; got.err != nil || got.base != "http://127.0.0.1:4001" {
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

func TestAppTunnelRetryOnEarlyExit(t *testing.T) {
	r := newRig()
	r.probeFn = func(p *fakeProc) error {
		if p.pid == 100 {
			p.exit()
			return errors.New("not ready")
		}
		return nil
	}
	if base, _ := r.acquire(t); base != "http://127.0.0.1:4002" {
		t.Fatalf("base %s", base)
	}

	r = newRig()
	r.probeFn = func(p *fakeProc) error { p.exit(); return errors.New("not ready") }
	_, _, err := r.a.Acquire(context.Background(), clusters[1], "grafana")
	if _, starts := r.counts(); err == nil || starts != tunnelTries || strings.Contains(err.Error(), "400") {
		t.Fatalf("starts %d err %v", starts, err)
	}
}

func TestAppTunnelExitMidRequest(t *testing.T) {
	r := newRig()
	_, rel := r.acquire(t)
	r.proc(0).exit()
	base, _ := r.acquire(t)
	if _, starts := r.counts(); starts != 2 || base != "http://127.0.0.1:4002" {
		t.Fatalf("starts %d base %s", starts, base)
	}
	rel()
	r.clock.advance(tunnelIdle)
	if r.proc(1).wasKilled() {
		t.Error("the dead tunnel's release touched the new one")
	}
}

func TestAppTunnelNeedsValidLogin(t *testing.T) {
	r := newRig()
	r.invalid = true
	_, _, err := r.a.Acquire(context.Background(), clusters[1], "grafana")
	runs, starts := r.counts()
	if !errors.Is(err, ErrLoginNeeded) || !strings.Contains(err.Error(), "teleport.login with env prod") || runs+starts != 0 {
		t.Fatalf("%v runs %d starts %d", err, runs, starts)
	}
}

func TestAppTunnelAppsLoginFails(t *testing.T) {
	r := newRig()
	r.runErr = errors.New("exit status 1")
	_, _, err := r.a.Acquire(context.Background(), clusters[1], "grafana")
	if _, starts := r.counts(); !errors.Is(err, ErrLoginNeeded) || starts != 0 || strings.Contains(err.Error(), "tsh-secret") {
		t.Fatalf("%v starts %d", err, starts)
	}
}

func TestAppTunnelPortWaitTimeout(t *testing.T) {
	r := newRig()
	r.probeFn = func(*fakeProc) error { return errors.New("not ready") }
	_, _, err := r.a.Acquire(context.Background(), clusters[1], "grafana")
	if _, starts := r.counts(); err == nil || err.Error() != "tunnel to grafana did not become ready" || starts != 1 || !r.proc(0).wasKilled() {
		t.Fatalf("%v starts %d", err, starts)
	}
}

func TestAppTunnelCloseKillsAll(t *testing.T) {
	r := newRig()
	r.acquire(t)
	release, probing := r.block()
	ch := make(chan error, 1)
	go func() {
		_, _, err := r.a.Acquire(context.Background(), clusters[0], "grafana")
		ch <- err
	}()
	<-probing
	r.a.Close()
	if err := <-ch; !errors.Is(err, errShuttingDown) {
		t.Errorf("waiter: %v", err)
	}
	if !r.proc(0).wasKilled() || !r.proc(1).wasKilled() {
		t.Error("a process survived Close")
	}
	close(release)
	if _, _, err := r.a.Acquire(context.Background(), clusters[1], "grafana"); !errors.Is(err, errShuttingDown) {
		t.Errorf("after Close: %v", err)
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
	release, _ := r.block()
	ctx, cancel := context.WithCancel(context.Background())
	first := r.acquireAsync(ctx)
	r.waiters(1)
	second := r.acquireAsync(context.Background())
	r.waiters(2)
	cancel()
	if got := <-first; !errors.Is(got.err, context.Canceled) {
		t.Fatalf("first: %v", got.err)
	}
	close(release)
	got := <-second
	if got.err != nil {
		t.Fatal(got.err)
	}
	got.release()
	r.clock.advance(tunnelIdle)
	if !r.proc(0).wasKilled() {
		t.Error("the cancelled waiter still counts as in flight")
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
