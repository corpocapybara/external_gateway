package teleport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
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
	// ErrShuttingDown is Acquire's answer on a closed supervisor.
	ErrShuttingDown = errors.New("gateway shutting down")

	errLoginNeeded = errors.New("call teleport.login") // marks a loginNeeded
	errLauncher    = errors.New("redirected to the Teleport launcher")
)

type loginNeeded string

func (e loginNeeded) Error() string { return string(e) }
func (loginNeeded) Unwrap() error   { return errLoginNeeded }

// SessionInvalid is the reply for an app session Teleport no longer takes.
func SessionInvalid(app, env string) error {
	return loginNeeded(fmt.Sprintf("Teleport app session for %s is not valid; call teleport.login with env %s", app, env))
}

// LauncherRedirect reports a 302 to Teleport's web login: the proxy host or
// the /web/launch path.
func LauncherRedirect(status int, location, proxyHost string) bool {
	if status != http.StatusFound {
		return false
	}
	u, err := url.Parse(location)
	return err == nil && (strings.EqualFold(u.Hostname(), proxyHost) || strings.HasPrefix(u.Path, "/web/launch"))
}

// ConnectionLost reports a request error that means the loopback connection was
// refused, reset or dropped. A timeout is not one.
func ConnectionLost(err error) bool {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var no syscall.Errno
	if !errors.As(err, &no) {
		return false
	}
	switch no {
	case syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.ECONNABORTED, syscall.EPIPE,
		10053, 10054, 10061: // Windows: WSAECONNABORTED, WSAECONNRESET, WSAECONNREFUSED
		return true
	}
	return false
}

// healthAnswer is a health request answered with another status than 200.
type healthAnswer struct {
	status   int
	location string
}

func (h healthAnswer) Error() string { return fmt.Sprintf("health answered %d", h.status) }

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
	// Log, when set, records a failed start step locally; never part of a reply.
	Log func(step string, err error)

	starts   sync.WaitGroup // start goroutines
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
		return healthAnswer{resp.StatusCode, resp.Header.Get("Location")}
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

// Lease is one use of one tunnel.
type Lease struct {
	Base string // the tunnel's base URL
	a    *AppTunnels
	t    *appTunnel
	once sync.Once
}

// Acquire returns a lease on app's tunnel on c, starting it when none runs. No
// error carries the port or tsh's output.
func (a *AppTunnels) Acquire(ctx context.Context, c Cluster, app string) (*Lease, error) {
	key := c.Proxy() + "|" + app
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil, ErrShuttingDown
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
			return a.lease(t), nil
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
		a.starts.Add(1)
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
				a.lease(call.t).Release()
			}
		}
		return nil, ctx.Err()
	}
	if call.err != nil {
		return nil, call.err
	}
	return a.lease(call.t), nil
}

// start runs one tunnel start and publishes its result to the waiters.
func (a *AppTunnels) start(ctx context.Context, call *tunnelStart, key string, c Cluster, app string) {
	defer a.starts.Done()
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

func (a *AppTunnels) log(step string, err error) {
	if a.Log != nil && err != nil {
		a.Log(step, err)
	}
}

// launch checks the login, logs into the app and starts the proxy until it is
// ready.
func (a *AppTunnels) launch(ctx context.Context, call *tunnelStart, c Cluster, app string) (*appTunnel, error) {
	st, err := a.Status(ctx, c)
	a.log("status", err)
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
		return nil, ErrShuttingDown
	}
	lctx, cancel := context.WithTimeout(ctx, StatusTimeout)
	_, stderr, err := a.Runner.Run(lctx, c.Tsh, []string{"--proxy=" + c.Proxy(), "apps", "login", app})
	cancel()
	if err != nil {
		a.log("apps login", fmt.Errorf("%w: %s", err, clip(strings.TrimSpace(string(stderr)))))
		return nil, loginNeeded(fmt.Sprintf("tsh apps login %s failed; call teleport.login with env %s", app, c.Env))
	}

	for try := 0; try < tunnelTries; try++ {
		if ctx.Err() != nil {
			return nil, ErrShuttingDown
		}
		port, err := a.PickPort()
		if err != nil {
			a.log("pick port", err)
			return nil, fmt.Errorf("tunnel to %s: no free loopback port", app)
		}
		proc, err := a.Runner.Start(ctx, c.Tsh, []string{"--proxy=" + c.Proxy(), "proxy", "app", app, "--port", strconv.Itoa(port)})
		if err != nil {
			a.log("start", err)
			if errors.Is(err, ErrNoDesktop) {
				return nil, ErrNoDesktop
			}
			return nil, fmt.Errorf("starting the tunnel to %s failed", app)
		}
		born := a.Clock.Now()
		a.mu.Lock()
		if call.finished { // Close ran while the process started
			a.mu.Unlock()
			proc.Kill()
			return nil, ErrShuttingDown
		}
		call.proc = proc
		a.mu.Unlock()

		ready, probeErr, err := a.awaitReady(ctx, proc, port, c.Host)
		if ready {
			return &appTunnel{base: "http://127.0.0.1:" + strconv.Itoa(port), proc: proc, born: born}, nil
		}
		proc.Kill()
		if ctx.Err() != nil {
			return nil, ErrShuttingDown
		}
		if probeErr == nil {
			probeErr = errors.New("tsh exited before any probe")
		}
		a.log("readiness probe", probeErr)
		if errors.Is(err, errLauncher) {
			return nil, SessionInvalid(app, c.Env)
		}
		if err != nil {
			return nil, fmt.Errorf("tunnel to %s did not become ready", app)
		}
	}
	return nil, fmt.Errorf("tunnel to %s did not become ready: tsh exited %d times", app, tunnelTries)
}

// awaitReady polls Probe: ready; not ready with err nil when the process exited
// (try again); or err for the time limit, shutdown or a launcher redirect.
// probeErr is the last probe failure.
func (a *AppTunnels) awaitReady(ctx context.Context, proc Proc, port int, proxyHost string) (ready bool, probeErr, err error) {
	limit := a.Clock.After(tunnelReady)
	for {
		select {
		case <-proc.Done():
			return false, probeErr, nil
		case <-limit:
			return false, probeErr, context.DeadlineExceeded
		case <-ctx.Done():
			return false, probeErr, ctx.Err()
		default:
		}
		perr := a.Probe(ctx, port, proc.Pid())
		if perr == nil && !exited(proc) {
			return true, nil, nil
		}
		if perr != nil {
			probeErr = perr
		}
		var h healthAnswer
		if errors.As(perr, &h) && LauncherRedirect(h.status, h.location, proxyHost) {
			return false, probeErr, errLauncher
		}
		select {
		case <-proc.Done():
		case <-limit:
			return false, probeErr, context.DeadlineExceeded
		case <-ctx.Done():
		case <-a.Clock.After(tunnelPoll):
		}
	}
}

func (a *AppTunnels) lease(t *appTunnel) *Lease {
	return &Lease{Base: t.base, a: a, t: t}
}

// Release ends this use; calling it again does nothing.
func (l *Lease) Release() {
	l.once.Do(func() {
		a, t := l.a, l.t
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

// Exited reports whether this lease's tsh has exited.
func (l *Lease) Exited() bool { return exited(l.t.proc) }

// Stop stops the tunnel this lease is on, and no other.
func (l *Lease) Stop() {
	l.a.mu.Lock()
	defer l.a.mu.Unlock()
	l.a.stopLocked(l.t)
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
		call.err = ErrShuttingDown
		call.finished = true
		close(call.done)
		delete(a.starting, key)
	}
}
