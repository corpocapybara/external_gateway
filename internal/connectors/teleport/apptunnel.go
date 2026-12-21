package teleport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// The app tunnel's limits (EG0109 D3, D4).
const (
	tunnelIdle      = 2 * time.Minute  // stop this long after the last release
	tunnelMaxAge    = 30 * time.Minute // an older tunnel takes no new requests
	tunnelRetire    = 2 * time.Minute  // a retiring tunnel stops at the latest this much later
	tunnelPoll      = 250 * time.Millisecond
	tunnelReady     = 15 * time.Second
	tunnelTries     = 3
	tunnelHealthGet = 5 * time.Second

	// TunnelStartLimit is the longest a first Acquire can take: the status
	// read, apps login and every start try.
	TunnelStartLimit = 2*StatusTimeout + tunnelTries*(tunnelReady+tunnelHealthGet)
)

var (
	// ErrLoginNeeded marks an Acquire that needs teleport.login.
	ErrLoginNeeded = errors.New("call teleport.login")

	errShuttingDown = errors.New("gateway shutting down")
)

type loginNeeded string

func (e loginNeeded) Error() string { return string(e) }
func (loginNeeded) Unwrap() error   { return ErrLoginNeeded }

// Timer is a stoppable Clock.AfterFunc.
type Timer interface{ Stop() bool }

// Clock is the supervisor's time; tests replace it.
type Clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) Timer
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                            { return time.Now() }
func (realClock) AfterFunc(d time.Duration, f func()) Timer { return time.AfterFunc(d, f) }
func (realClock) After(d time.Duration) <-chan time.Time    { return time.After(d) }

type appTunnel struct {
	key      string
	base     string
	proc     Proc
	born     time.Time
	inflight int
	gen      uint64 // bumped on every acquire, so a stale idle callback does nothing
	idle     Timer
	age      Timer // max age, then the retire limit
	retiring bool
	dead     bool
}

type tunnelStart struct {
	done     chan struct{}
	cancel   context.CancelFunc
	waiters  int
	finished bool
	proc     Proc // the process of the running try
	t        *appTunnel
	err      error
}

// AppTunnels supervises one `tsh proxy app` tunnel per (proxy, app) (EG0109).
type AppTunnels struct {
	Runner   Runner
	Status   func(ctx context.Context, c Cluster) (ClusterStatus, error)
	Probe    func(ctx context.Context, port, pid int) error
	PickPort func() (int, error)
	Clock    Clock

	mu       sync.Mutex
	closed   bool
	tunnels  map[string]*appTunnel   // takes new requests
	live     map[*appTunnel]struct{} // every running one, retiring included
	starting map[string]*tunnelStart
}

// NewAppTunnels is the production supervisor.
func NewAppTunnels(r Runner, status func(context.Context, Cluster) (ClusterStatus, error)) *AppTunnels {
	return &AppTunnels{Runner: r, Status: status, Probe: probeApp, PickPort: pickLoopbackPort, Clock: realClock{}}
}

func pickLoopbackPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// listener is one listening IPv4 TCP socket.
type listener struct {
	addr      [4]byte
	port, pid int
}

// listenerOwnedBy reports whether port is listened on, only on 127.0.0.1 and
// only by pid.
func listenerOwnedBy(rows []listener, port, pid int) bool {
	found := false
	for _, r := range rows {
		if r.port != port {
			continue
		}
		if r.pid != pid || r.addr != [4]byte{127, 0, 0, 1} {
			return false
		}
		found = true
	}
	return found
}

// healthOK is the readiness request through the tunnel.
func healthOK(ctx context.Context, port int) error {
	client := &http.Client{
		Timeout:       tunnelHealthGet,
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/api/health", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health answered %d", resp.StatusCode)
	}
	return nil
}

func exited(p Proc) bool {
	select {
	case <-p.Done():
		return true
	default:
		return false
	}
}

// Acquire returns the base URL of app's tunnel on c, starting it when none
// runs, and the func that releases this use of it. No error carries the port or
// tsh's output.
func (a *AppTunnels) Acquire(ctx context.Context, c Cluster, app string) (string, func(), error) {
	key := c.Proxy() + "|" + app
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return "", nil, errShuttingDown
	}
	if t := a.tunnels[key]; t != nil {
		switch {
		case exited(t.proc):
			a.stopLocked(t)
		case a.Clock.Now().Sub(t.born) >= tunnelMaxAge:
			a.retireLocked(t)
		default:
			t.inflight++
			t.gen++
			if t.idle != nil {
				t.idle.Stop()
			}
			a.mu.Unlock()
			return t.base, a.releaseFunc(t), nil
		}
	}
	call := a.starting[key]
	if call == nil {
		// Detached: the first caller's cancel must not fail the others.
		sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		call = &tunnelStart{done: make(chan struct{}), cancel: cancel}
		if a.starting == nil {
			a.starting = map[string]*tunnelStart{}
		}
		a.starting[key] = call
		go a.start(sctx, call, key, c, app)
	}
	call.waiters++
	a.mu.Unlock()

	select {
	case <-call.done:
	case <-ctx.Done():
		a.mu.Lock()
		if !call.finished {
			call.waiters--
			a.mu.Unlock()
		} else {
			a.mu.Unlock()
			if call.err == nil {
				a.releaseFunc(call.t)()
			}
		}
		return "", nil, ctx.Err()
	}
	if call.err != nil {
		return "", nil, call.err
	}
	return call.t.base, a.releaseFunc(call.t), nil
}

// start runs one tunnel start and publishes its result to the waiters.
func (a *AppTunnels) start(ctx context.Context, call *tunnelStart, key string, c Cluster, app string) {
	defer call.cancel()
	t, err := a.launch(ctx, call, c, app)

	a.mu.Lock()
	defer a.mu.Unlock()
	if call.finished { // Close answered the waiters already
		if t != nil {
			t.proc.Kill()
		}
		return
	}
	call.finished = true
	delete(a.starting, key)
	defer close(call.done)
	if err != nil {
		call.err = err
		return
	}
	t.key = key
	t.inflight = call.waiters // counted here, so no timer can stop it before they use it
	call.t = t
	if a.tunnels == nil {
		a.tunnels = map[string]*appTunnel{}
		a.live = map[*appTunnel]struct{}{}
	}
	a.tunnels[key] = t
	a.live[t] = struct{}{}
	t.age = a.Clock.AfterFunc(tunnelMaxAge-a.Clock.Now().Sub(t.born), func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.retireLocked(t)
	})
	if t.inflight == 0 {
		a.armIdleLocked(t)
	}
	go func() {
		<-t.proc.Done()
		a.mu.Lock()
		defer a.mu.Unlock()
		a.stopLocked(t)
	}()
}

// launch checks the login, logs into the app and starts the proxy until it is
// ready.
func (a *AppTunnels) launch(ctx context.Context, call *tunnelStart, c Cluster, app string) (*appTunnel, error) {
	st, err := a.Status(ctx, c)
	if errors.Is(err, ErrNoDesktop) {
		return nil, ErrNoDesktop
	}
	if err != nil {
		return nil, fmt.Errorf("teleport status for env %s failed; see teleport.status", c.Env)
	}
	if !st.Valid {
		return nil, loginNeeded(fmt.Sprintf("teleport login for %s is not valid; call teleport.login with env %s", c.Env, c.Env))
	}
	if ctx.Err() != nil {
		return nil, errShuttingDown
	}
	lctx, cancel := context.WithTimeout(ctx, StatusTimeout)
	_, _, err = a.Runner.Run(lctx, c.Tsh, []string{"--proxy=" + c.Proxy(), "apps", "login", app})
	cancel()
	if err != nil {
		return nil, loginNeeded(fmt.Sprintf("tsh apps login %s failed; call teleport.login with env %s", app, c.Env))
	}

	for try := 0; try < tunnelTries; try++ {
		if ctx.Err() != nil {
			return nil, errShuttingDown
		}
		port, err := a.PickPort()
		if err != nil {
			return nil, fmt.Errorf("tunnel to %s: no free loopback port", app)
		}
		proc, err := a.Runner.Start(ctx, c.Tsh, []string{"--proxy=" + c.Proxy(), "proxy", "app", app, "--port", strconv.Itoa(port)})
		if err != nil {
			return nil, fmt.Errorf("starting the tunnel to %s: %w", app, err)
		}
		born := a.Clock.Now()
		a.mu.Lock()
		if call.finished { // Close ran while the process started
			a.mu.Unlock()
			proc.Kill()
			return nil, errShuttingDown
		}
		call.proc = proc
		a.mu.Unlock()

		ready, err := a.awaitReady(ctx, proc, port)
		if ready {
			return &appTunnel{base: "http://127.0.0.1:" + strconv.Itoa(port), proc: proc, born: born}, nil
		}
		proc.Kill()
		if ctx.Err() != nil {
			return nil, errShuttingDown
		}
		if err != nil {
			return nil, fmt.Errorf("tunnel to %s did not become ready", app)
		}
	}
	return nil, fmt.Errorf("tunnel to %s did not become ready: tsh exited %d times", app, tunnelTries)
}

// awaitReady polls Probe: (true, nil) ready, (false, nil) the process exited
// (try again), (false, err) the time limit or shutdown.
func (a *AppTunnels) awaitReady(ctx context.Context, proc Proc, port int) (bool, error) {
	limit := a.Clock.After(tunnelReady)
	for {
		select {
		case <-proc.Done():
			return false, nil
		case <-limit:
			return false, context.DeadlineExceeded
		case <-ctx.Done():
			return false, ctx.Err()
		default:
		}
		if a.Probe(ctx, port, proc.Pid()) == nil && !exited(proc) {
			return true, nil
		}
		select {
		case <-proc.Done():
		case <-limit:
			return false, context.DeadlineExceeded
		case <-ctx.Done():
		case <-a.Clock.After(tunnelPoll):
		}
	}
}

func (a *AppTunnels) releaseFunc(t *appTunnel) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			t.inflight--
			switch {
			case t.dead || t.inflight > 0:
			case t.retiring:
				a.stopLocked(t)
			default:
				a.armIdleLocked(t)
			}
		})
	}
}

func (a *AppTunnels) armIdleLocked(t *appTunnel) {
	gen := t.gen
	t.idle = a.Clock.AfterFunc(tunnelIdle, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if t.inflight == 0 && t.gen == gen {
			a.stopLocked(t)
		}
	})
}

// retireLocked takes t out of service: it stops once idle, at the latest after
// tunnelRetire.
func (a *AppTunnels) retireLocked(t *appTunnel) {
	if t.dead || t.retiring {
		return
	}
	t.retiring = true
	if a.tunnels[t.key] == t {
		delete(a.tunnels, t.key)
	}
	if t.inflight == 0 {
		a.stopLocked(t)
		return
	}
	if t.age != nil {
		t.age.Stop()
	}
	t.age = a.Clock.AfterFunc(tunnelRetire, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.stopLocked(t)
	})
}

func (a *AppTunnels) stopLocked(t *appTunnel) {
	if t.dead {
		return
	}
	t.dead = true
	if t.idle != nil {
		t.idle.Stop()
	}
	if t.age != nil {
		t.age.Stop()
	}
	if a.tunnels[t.key] == t {
		delete(a.tunnels, t.key)
	}
	delete(a.live, t)
	t.proc.Kill()
}

// Stop stops the tunnel with this base URL, if it still runs.
func (a *AppTunnels) Stop(base string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for t := range a.live {
		if t.base == base {
			a.stopLocked(t)
		}
	}
}

// Close kills every tunnel, one being started too, and fails later acquires.
func (a *AppTunnels) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	for t := range a.live {
		a.stopLocked(t)
	}
	for key, call := range a.starting {
		call.cancel()
		if call.proc != nil {
			call.proc.Kill()
		}
		call.err = errShuttingDown
		call.finished = true
		close(call.done)
		delete(a.starting, key)
	}
}
