// Package teleport reports and starts the desktop user's tsh logins (EG0107).
package teleport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	StatusTimeout  = 20 * time.Second
	MaxStatusBytes = 1 << 20
	MaxStderrBytes = 64 << 10
	maxDetail      = 300
)

var (
	ErrBusy      = errors.New("a teleport login is already running")
	ErrNoDesktop = errors.New("no interactive desktop session")
)

// Runner runs tsh as the desktop user; tests replace it.
type Runner interface {
	// Run runs tsh hidden and returns its output (tsh status).
	Run(ctx context.Context, exe string, args []string) (stdout, stderr []byte, err error)
	// Helper starts `egw teleport-login args...` on the desktop user's screen;
	// wait returns its exit code, or ctx's error once ctx ended (the helper
	// and its window are killed).
	Helper(ctx context.Context, args []string) (wait func() (int, error), err error)
	// Start starts a long-running tsh, hidden, as the desktop user; nothing of
	// its output is kept. ctx bounds only the start (EG0109 D2).
	Start(ctx context.Context, exe string, args []string) (Proc, error)
}

// Proc is a process Start started, with its whole tree.
type Proc interface {
	Done() <-chan struct{} // closed when the process exits
	Kill()                 // ends the tree; safe to call again
	Pid() int
}

// Cluster is one configured Teleport proxy.
type Cluster struct {
	Env  string
	Host string
	Port int
	Tsh  string
}

func (c Cluster) Proxy() string {
	port := c.Port
	if port == 0 {
		port = 443
	}
	return net.JoinHostPort(c.Host, strconv.Itoa(port))
}

type profile struct {
	ProfileURL string `json:"profile_url"`
	Username   string `json:"username"`
	ValidUntil string `json:"valid_until"`
}

type statusJSON struct {
	Active   *profile  `json:"active"`
	Profiles []profile `json:"profiles"`
}

// ClusterStatus is one cluster's login state.
type ClusterStatus struct {
	Env          string `json:"env"`
	Proxy        string `json:"proxy"`
	LoggedIn     bool   `json:"logged_in"`
	Valid        bool   `json:"valid"`
	User         string `json:"user,omitempty"`
	ValidUntil   string `json:"valid_until,omitempty"`
	LoginCommand string `json:"login_command"`
}

// LoginResult is the outcome of one cluster's login.
type LoginResult struct {
	Env    string `json:"env"`
	Result string `json:"result"`
	Detail string `json:"detail,omitempty"`
}

// LoginReply is the login op's answer.
type LoginReply struct {
	Logins   []LoginResult   `json:"logins"`
	Clusters []ClusterStatus `json:"clusters"`
	// StatusError is set when the status read after the logins failed;
	// Clusters is then empty but Logins still reports what ran.
	StatusError string `json:"status_error,omitempty"`
}

// Service runs status and login; one login at a time.
type Service struct {
	Runner Runner
	Now    func() time.Time
	mu     sync.Mutex
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Status reads `tsh status --format=json` with the first cluster's tsh.
func (s *Service) Status(ctx context.Context, clusters []Cluster) ([]ClusterStatus, error) {
	profiles, err := s.profiles(ctx, clusters)
	if err != nil {
		return nil, err
	}
	return states(profiles, clusters, s.now()), nil
}

func (s *Service) profiles(ctx context.Context, clusters []Cluster) ([]profile, error) {
	if len(clusters) == 0 {
		return nil, errors.New("no teleport clusters configured")
	}
	ctx, cancel := context.WithTimeout(ctx, StatusTimeout)
	defer cancel()
	stdout, stderr, runErr := s.Runner.Run(ctx, clusters[0].Tsh, []string{"status", "--format=json"})
	return parseStatus(stdout, stderr, runErr)
}

func parseStatus(stdout, stderr []byte, runErr error) ([]profile, error) {
	if len(stdout) > MaxStatusBytes {
		return nil, fmt.Errorf("tsh status output over %d bytes", MaxStatusBytes)
	}
	var st statusJSON
	if len(strings.TrimSpace(string(stdout))) > 0 {
		if err := json.Unmarshal(stdout, &st); err == nil {
			var out []profile
			if st.Active != nil {
				out = append(out, *st.Active)
			}
			return append(out, st.Profiles...), nil
		}
	}
	if strings.Contains(string(stderr), "Not logged in") {
		return nil, nil
	}
	msg := clip(strings.TrimSpace(string(stderr)))
	if runErr != nil && msg == "" {
		return nil, fmt.Errorf("tsh status failed: %w", runErr)
	}
	if runErr != nil {
		return nil, fmt.Errorf("tsh status failed: %v: %s", runErr, msg)
	}
	return nil, fmt.Errorf("tsh status gave no JSON: %s", msg)
}

func states(profiles []profile, clusters []Cluster, now time.Time) []ClusterStatus {
	out := make([]ClusterStatus, 0, len(clusters))
	for _, c := range clusters {
		cs := ClusterStatus{Env: c.Env, Proxy: c.Proxy(), LoginCommand: "tsh login --proxy=" + c.Proxy()}
		if p, ok := match(profiles, c); ok {
			cs.LoggedIn = true
			cs.User = p.Username
			cs.ValidUntil = p.ValidUntil
			until, err := time.Parse(time.RFC3339Nano, p.ValidUntil)
			cs.Valid = err == nil && until.After(now)
		}
		out = append(out, cs)
	}
	return out
}

func match(profiles []profile, c Cluster) (profile, bool) {
	for _, p := range profiles {
		u, err := url.Parse(p.ProfileURL)
		if err != nil || u.Hostname() == "" {
			continue
		}
		port := u.Port()
		if port == "" {
			port = "443"
		}
		if strings.EqualFold(net.JoinHostPort(u.Hostname(), port), c.Proxy()) {
			return p, true
		}
	}
	return profile{}, false
}

func userFor(profiles []profile, c Cluster) string {
	if p, ok := match(profiles, c); ok && p.Username != "" {
		return p.Username
	}
	for _, p := range profiles {
		if p.Username != "" {
			return p.Username
		}
	}
	return ""
}

// Login logs in env (any validity), or with env empty every cluster whose
// login is not valid, then reads the status again.
func (s *Service) Login(ctx context.Context, clusters []Cluster, env string, timeout time.Duration) (*LoginReply, error) {
	if !s.mu.TryLock() {
		return nil, ErrBusy
	}
	defer s.mu.Unlock()
	profiles, err := s.profiles(ctx, clusters)
	if err != nil {
		return nil, err
	}
	var todo []Cluster
	if env != "" {
		for _, c := range clusters {
			if c.Env == env {
				todo = append(todo, c)
			}
		}
		if len(todo) == 0 {
			return nil, fmt.Errorf("unknown teleport env %q", env)
		}
	} else {
		for i, st := range states(profiles, clusters, s.now()) {
			if !st.Valid {
				todo = append(todo, clusters[i])
			}
		}
	}
	reply := &LoginReply{Logins: []LoginResult{}}
	for _, c := range todo {
		reply.Logins = append(reply.Logins, s.loginOne(ctx, c, userFor(profiles, c), timeout))
	}
	reply.Clusters, err = s.Status(ctx, clusters)
	if err != nil {
		reply.Clusters = []ClusterStatus{}
		reply.StatusError = clip(err.Error())
	}
	return reply, nil
}

// Helper exit codes (internal/teleportlogin).
const (
	helperOK        = 0
	helperCancelled = 2
	helperTimedOut  = 3
	helperStart     = 4
)

// helperGrace is how much longer than the helper's own timeout the gateway
// waits before killing it.
const helperGrace = 5 * time.Second

func (s *Service) loginOne(ctx context.Context, c Cluster, user string, timeout time.Duration) LoginResult {
	res := LoginResult{Env: c.Env, Result: "failed"}
	if user != "" && !safeArg.MatchString(user) {
		user = ""
	}
	ctx, cancel := context.WithTimeout(ctx, timeout+helperGrace)
	defer cancel()
	args := []string{"teleport-login", "--env", c.Env, "--proxy", c.Proxy(), "--tsh", c.Tsh,
		"--timeout", timeout.String()}
	if user != "" {
		args = append(args, "--user", user)
	}
	wait, err := s.Runner.Helper(ctx, args)
	if err != nil {
		res.Detail = clip("login window: " + err.Error())
		return res
	}
	code, werr := wait()
	switch {
	case werr != nil && errors.Is(ctx.Err(), context.DeadlineExceeded), werr == nil && code == helperTimedOut:
		res.Result = "timed_out"
		res.Detail = fmt.Sprintf("no sign-in within %s; the login window was closed", timeout)
	case werr != nil:
		res.Detail = clip("login window: " + werr.Error())
	case code == helperOK:
		res.Result = "ok"
	case code == helperCancelled:
		res.Result = "cancelled"
		res.Detail = "the owner cancelled or closed the login window"
	case code == helperStart:
		res.Detail = "the login window could not start (no loopback listener or browser)"
	default:
		res.Detail = fmt.Sprintf("login helper exited %d", code)
	}
	return res
}

func clip(s string) string {
	if len(s) <= maxDetail {
		return s
	}
	return s[len(s)-maxDetail:]
}

// safeArg is the user name a profile may prefill (the helper checks it too).
var safeArg = regexp.MustCompile(`^[A-Za-z0-9@._:+-]+$`)

// SortClusters orders clusters by env name.
func SortClusters(cs []Cluster) {
	sort.Slice(cs, func(i, j int) bool { return cs[i].Env < cs[j].Env })
}
