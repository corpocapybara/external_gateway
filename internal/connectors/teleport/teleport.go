// Package teleport reports and starts the desktop user's tsh logins (EG0107).
package teleport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	StatusTimeout  = 20 * time.Second
	MaxStatusBytes = 1 << 20
	MaxLineBytes   = 64 << 10
	maxDetail      = 300
	tailLines      = 40
)

var (
	ErrBusy      = errors.New("a teleport login is already running")
	ErrNoDesktop = errors.New("no interactive desktop session")
)

// Runner starts tsh and the browser; tests replace it.
type Runner interface {
	Run(ctx context.Context, exe string, args []string) (stdout, stderr []byte, err error)
	Start(ctx context.Context, exe string, args []string, onLine func(string)) (wait func() error, err error)
	OpenURL(rawURL string) error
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
	Env           string `json:"env"`
	Result        string `json:"result"`
	BrowserOpened bool   `json:"browser_opened"`
	URL           string `json:"url,omitempty"`
	Detail        string `json:"detail,omitempty"`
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

func (s *Service) loginOne(ctx context.Context, c Cluster, user string, timeout time.Duration) LoginResult {
	res := LoginResult{Env: c.Env}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := []string{"login", "--proxy=" + c.Proxy(), "--browser=none"}
	if user != "" {
		args = append(args, "--user="+user)
	}
	var mu sync.Mutex
	var tail []string
	var loginURL string
	urls := make(chan string, 1)
	onLine := func(line string) {
		mu.Lock()
		defer mu.Unlock()
		tail = append(tail, line)
		if len(tail) > tailLines {
			tail = tail[len(tail)-tailLines:]
		}
		if loginURL == "" {
			if u := LoginURL(line); u != "" && allowedURL(u, c) {
				loginURL = u
				urls <- u
			}
		}
	}
	wait, err := s.Runner.Start(ctx, c.Tsh, args, onLine)
	if err != nil {
		res.Result = "failed"
		res.Detail = clip(err.Error())
		return res
	}
	done := make(chan error, 1)
	go func() { done <- wait() }()
	open := func(u string) {
		if err := s.Runner.OpenURL(u); err != nil {
			res.URL = u
			res.Detail = clip("browser: " + err.Error())
		} else {
			res.BrowserOpened = true
		}
	}
	for {
		select {
		case u := <-urls:
			open(u)
		case werr := <-done:
			// tsh may print the URL and exit before the select saw it.
			select {
			case u := <-urls:
				open(u)
			default:
			}
			mu.Lock()
			out := detailOf(tail, loginURL)
			mu.Unlock()
			switch {
			case werr == nil:
				res.Result = "ok"
			case errors.Is(ctx.Err(), context.DeadlineExceeded):
				res.Result = "timed_out"
				res.Detail = clip(joinDetail(res.Detail, fmt.Sprintf("no login within %s", timeout)))
			default:
				res.Result = "failed"
				res.Detail = clip(joinDetail(res.Detail, out))
			}
			return res
		}
	}
}

func joinDetail(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "; " + b
}

func detailOf(tail []string, loginURL string) string {
	var keep []string
	for _, l := range tail {
		if loginURL != "" && strings.Contains(l, loginURL) {
			continue
		}
		if l = strings.TrimSpace(l); l != "" {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, " | ")
}

func clip(s string) string {
	if len(s) <= maxDetail {
		return s
	}
	return s[len(s)-maxDetail:]
}

// LoginURL returns the first http(s) URL in line, or "" (quotes and
// backslashes refuse a token).
func LoginURL(line string) string {
	for _, f := range strings.Fields(line) {
		f = strings.TrimRight(f, ".,;)")
		if !strings.HasPrefix(f, "http://") && !strings.HasPrefix(f, "https://") {
			continue
		}
		if strings.ContainsAny(f, "\"'`\\<>") {
			continue
		}
		u, err := url.Parse(f)
		if err != nil || u.Host == "" {
			continue
		}
		return f
	}
	return ""
}

// allowedURL accepts only the login URLs tsh prints: its loopback SSO
// redirector (http or https on 127.0.0.1, ::1 or localhost) or an https page
// on the cluster's own proxy host. Anything else (a docs link, text echoed
// from a server error) is never opened on the desktop.
func allowedURL(raw string, c Cluster) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if h == "127.0.0.1" || h == "::1" || h == "localhost" {
		return u.Scheme == "http" || u.Scheme == "https"
	}
	return u.Scheme == "https" && strings.EqualFold(h, c.Host)
}

// SortClusters orders clusters by env name.
func SortClusters(cs []Cluster) {
	sort.Slice(cs, func(i, j int) bool { return cs[i].Env < cs[j].Env })
}
