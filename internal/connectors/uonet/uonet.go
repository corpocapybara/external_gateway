// Package uonet reads the Vulcan UONET+ e-diary (edu.gdansk.pl): a WS-Fed login
// follower, a session that talks to the student and messages modules, and a
// fixed table of read endpoints (EG0077). It has no server imports.
package uonet

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// maxLoginHops caps the requests of one login (all follow() calls together).
const maxLoginHops = 30

// maxPageBytes caps a login page read for its forms and links.
const maxPageBytes = 2 << 20

const userAgent = "Mozilla/5.0 (compatible; external_gateway uonet)"

// ErrLoginRefused: after the credential POST the login page came back.
var ErrLoginRefused = errors.New("uonet login refused")

// Options are the seams of Login and of a session's data calls. The zero value
// is production: a clone of http.DefaultTransport, 30 s per request, time.Now,
// no logging. Logf receives only method, host and status of each login hop.
type Options struct {
	Transport http.RoundTripper
	Timeout   time.Duration // per request, default 30 s
	// LoginTimeout bounds a whole Login (default 2 min), so a slow chain cannot
	// hold the per-key cache lock for every hop's full Timeout.
	LoginTimeout time.Duration
	Now          func() time.Time
	Logf         func(format string, args ...any)
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o Options) newClient() *http.Client {
	tr := o.Transport
	if tr == nil {
		tr = http.DefaultTransport.(*http.Transport).Clone()
	}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		Jar:       childCookieJar{jar},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// hosts are derived from the env's base URL (D3).
type hosts struct {
	domain       string // base host minus its first label
	symbol       string // first path segment of the base URL
	portal       string // base host
	base         *url.URL
	studentHost  string
	messagesHost string
}

func parseBase(baseURL string) (*hosts, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, errors.New("uonet: base_url must be an https URL")
	}
	host := strings.ToLower(u.Hostname())
	labels := strings.Split(host, ".")
	if net.ParseIP(host) != nil || len(labels) < 3 || labels[0] != "uonetplus" {
		return nil, errors.New("uonet: base_url host must be uonetplus.<domain>")
	}
	symbol := strings.Trim(u.Path, "/")
	if i := strings.IndexByte(symbol, '/'); i >= 0 {
		symbol = symbol[:i]
	}
	if symbol == "" {
		return nil, errors.New("uonet: base_url needs a path segment (the symbol)")
	}
	domain := strings.Join(labels[1:], ".")
	return &hosts{
		domain: domain, symbol: symbol, portal: host,
		base:         &url.URL{Scheme: "https", Host: u.Host, Path: "/" + symbol},
		studentHost:  "uonetplus-uczen." + domain,
		messagesHost: "uonetplus-wiadomosciplus." + domain,
	}, nil
}

// allowed reports whether host is the domain or one of its subdomains and not
// an IP literal.
func (h *hosts) allowed(host string) bool {
	host = strings.ToLower(host)
	if net.ParseIP(host) != nil {
		return false
	}
	return host == h.domain || strings.HasSuffix(host, "."+h.domain)
}

type loginer struct {
	h        *hosts
	client   *http.Client
	opts     Options
	hops     int
	loginURL string // login host, fixed by the first Password form
	posted   bool
	modules  bool // the portal session exists: a Password form is an error
	password string
	user     string
}

// Login follows the WS-Fed chain for user and returns the session (D4).
// Errors never carry the password, a body or a form value.
func Login(ctx context.Context, baseURL, user, password string, opts Options) (*Session, error) {
	h, err := parseBase(baseURL)
	if err != nil {
		return nil, err
	}
	lt := opts.LoginTimeout
	if lt <= 0 {
		lt = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, lt)
	defer cancel()
	l := &loginer{h: h, client: opts.newClient(), opts: opts, user: user, password: password}
	s, err := l.run(ctx)
	// Once the password has been POSTed, any failure counts as refused-class, so
	// the cache's backoff keeps a possibly wrong password from being retried
	// against an account lockout.
	if err != nil && l.posted && !errors.Is(err, ErrLoginRefused) {
		err = fmt.Errorf("%w: %v", ErrLoginRefused, err)
	}
	return s, err
}

func (l *loginer) run(ctx context.Context) (*Session, error) {
	h, opts := l.h, l.opts
	final, _, err := l.follow(ctx, h.base.String()+"/LoginEndpoint.aspx")
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(final.Hostname(), h.portal) {
		return nil, fmt.Errorf("uonet login: chain ended on %s, not the portal", final.Hostname())
	}
	l.modules = true
	startURL, start, err := l.follow(ctx, h.base.String()+"/Start.mvc")
	if err != nil {
		return nil, err
	}
	instance, err := studentInstance(start, startURL, h)
	if err != nil {
		return nil, err
	}
	studentBase := &url.URL{Scheme: "https", Host: h.studentHost, Path: "/" + h.symbol + "/" + instance}
	final, _, err = l.follow(ctx, studentBase.String()+"/LoginEndpoint.aspx")
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(final.Hostname(), h.studentHost) {
		return nil, fmt.Errorf("uonet login: student module chain ended on %s", final.Hostname())
	}
	messagesBase := &url.URL{Scheme: "https", Host: h.messagesHost, Path: "/" + h.symbol}
	final, _, err = l.follow(ctx, messagesBase.String()+"/LoginEndpoint.aspx")
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(final.Hostname(), h.messagesHost) {
		return nil, fmt.Errorf("uonet login: messages module chain ended on %s", final.Hostname())
	}
	s := &Session{opts: opts, client: l.client, studentBase: studentBase, messagesBase: messagesBase}
	students, err := s.fetchStudents(ctx)
	if err != nil {
		return nil, fmt.Errorf("uonet login: reading children: %w", err)
	}
	s.Students = students
	s.loggedIn = opts.now()
	return s, nil
}

var hrefRe = regexp.MustCompile(`(?i)href\s*=\s*["']([^"']+)["']`)

// studentInstance reads the instance segment from the first href of the
// Start.mvc page (resolved against its URL) pointing at
// <student host>/<symbol>/<instance>/LoginEndpoint.aspx.
func studentInstance(page []byte, pageURL *url.URL, h *hosts) (string, error) {
	re := regexp.MustCompile(`^/` + regexp.QuoteMeta(h.symbol) + `/([^/]+)/LoginEndpoint\.aspx$`)
	for _, m := range hrefRe.FindAllSubmatch(page, -1) {
		u, err := pageURL.Parse(html.UnescapeString(string(m[1])))
		if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), h.studentHost) {
			continue
		}
		if g := re.FindStringSubmatch(u.Path); g != nil {
			return g[1], nil
		}
	}
	return "", errors.New("uonet login: no student module link")
}

func (l *loginer) logf(format string, args ...any) {
	if l.opts.Logf != nil {
		l.opts.Logf(format, args...)
	}
}

// check refuses a URL the login may not visit, before anything is sent.
func (l *loginer) check(u *url.URL) error {
	if u.Scheme != "https" || !l.h.allowed(u.Hostname()) {
		return fmt.Errorf("login hop to %s refused", u.Hostname())
	}
	return nil
}

// follow walks redirects and auto-post forms from start. It returns the last
// page URL and its body.
func (l *loginer) follow(ctx context.Context, start string) (*url.URL, []byte, error) {
	cur, err := url.Parse(start)
	if err != nil {
		return nil, nil, errors.New("uonet login: bad URL")
	}
	method := http.MethodGet
	var form url.Values
	for {
		if err := l.check(cur); err != nil {
			return nil, nil, err
		}
		if l.hops >= maxLoginHops {
			return nil, nil, fmt.Errorf("uonet login: more than %d hops", maxLoginHops)
		}
		l.hops++
		status, loc, body, err := l.send(ctx, method, cur, form)
		if err != nil {
			return nil, nil, err
		}
		l.logf("uonet login hop: %s %s -> %d", method, cur.Hostname(), status)
		switch {
		case status >= 300 && status < 400:
			if loc == "" {
				return nil, nil, fmt.Errorf("uonet login: redirect without Location from %s", cur.Hostname())
			}
			next, err := cur.Parse(loc)
			if err != nil {
				return nil, nil, fmt.Errorf("uonet login: bad redirect from %s", cur.Hostname())
			}
			cur, method, form = next, http.MethodGet, nil
		case status >= 400:
			return nil, nil, fmt.Errorf("uonet login: status %d from %s", status, cur.Hostname())
		default:
			next, vals, ok, err := l.nextPost(cur, parseForms(body))
			if err != nil {
				if errors.Is(err, ErrLoginRefused) {
					// Say why, from the page itself: a captcha (never solved here)
					// or the site's own message. Never form values.
					if hint := refusalHint(body, l.user); hint != "" {
						err = fmt.Errorf("%w (%s)", err, hint)
					}
				}
				return nil, nil, err
			}
			if !ok {
				return cur, body, nil
			}
			cur, method, form = next, http.MethodPost, vals
		}
	}
}

// nextPost decides which form of the page is posted next, if any.
func (l *loginer) nextPost(page *url.URL, forms []htmlForm) (*url.URL, url.Values, bool, error) {
	for _, f := range forms {
		if !f.isPost() {
			continue
		}
		action := page
		if f.hasAction {
			a, err := page.Parse(f.action)
			if err != nil {
				return nil, nil, false, fmt.Errorf("uonet login: bad form action on %s", page.Hostname())
			}
			action = a
		}
		switch {
		case f.has("Password"):
			host := strings.ToLower(page.Hostname())
			if l.modules {
				return nil, nil, false, errors.New("uonet login: the portal session was not accepted by a module")
			}
			if l.loginURL == "" {
				// The portal and module hosts are relying parties, never the login page.
				if host == l.h.portal || host == l.h.studentHost || host == l.h.messagesHost {
					return nil, nil, false, fmt.Errorf("unexpected login form on %s", host)
				}
				l.loginURL = host
			}
			if host != l.loginURL {
				return nil, nil, false, fmt.Errorf("unexpected login form on %s", host)
			}
			if l.posted {
				return nil, nil, false, fmt.Errorf("%w: the login page came back", ErrLoginRefused)
			}
			if !strings.EqualFold(action.Hostname(), page.Hostname()) {
				return nil, nil, false, fmt.Errorf("login form action on %s points to another host", host)
			}
			vals := url.Values{}
			for _, in := range f.inputs {
				if in.typ == "hidden" {
					vals.Set(in.name, in.value)
				}
			}
			vals.Set("Username", l.user)
			vals.Set("Password", l.password)
			l.posted = true
			return action, vals, true, nil
		case f.has("wa") && f.has("wresult"):
			vals := url.Values{}
			for _, in := range f.inputs {
				vals.Set(in.name, in.value)
			}
			return action, vals, true, nil
		}
	}
	return nil, nil, false, nil
}

// send performs one request without following redirects. It returns the
// status, the Location header and (for a non-redirect) the page body.
func (l *loginer) send(ctx context.Context, method string, u *url.URL, form url.Values) (int, string, []byte, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return 0, "", nil, errors.New("uonet login: bad request")
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := l.client.Do(req)
	if err != nil {
		return 0, "", nil, transportErr(method, u.Hostname(), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return resp.StatusCode, resp.Header.Get("Location"), nil, nil
	}
	page, err := io.ReadAll(io.LimitReader(resp.Body, maxPageBytes))
	if err != nil {
		return 0, "", nil, transportErr(method, u.Hostname(), err)
	}
	return resp.StatusCode, "", page, nil
}

// transportErr reports a transport failure with method and host only: a
// *url.Error carries the full URL, which may hold a long query.
func transportErr(method, host string, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("uonet: %s %s: %w", method, host, err)
}
