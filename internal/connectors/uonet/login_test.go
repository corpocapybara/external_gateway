package uonet

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func noSecret(t *testing.T, what, s string) {
	t.Helper()
	for _, bad := range []string{testPassword, url.QueryEscape(testPassword), "S3cret"} {
		if strings.Contains(s, bad) {
			t.Errorf("%s contains the password: %q", what, s)
		}
	}
}

func TestLoginChain(t *testing.T) {
	f := newFake(t)
	var mu sync.Mutex
	var logs []string
	opts := f.opts()
	opts.Logf = func(format string, args ...any) {
		mu.Lock()
		logs = append(logs, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	s, err := Login(context.Background(), testBase, testUser, testPassword, opts)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if len(s.Students) != 2 || s.Students[0].IdUczen != 1001 || s.Students[1].IdPrzedszkoleDziennik != 601 {
		t.Fatalf("students %+v", s.Students)
	}
	if f.logins != 1 {
		t.Fatalf("credential posts %d, want 1", f.logins)
	}

	// Username and Password go in a form-encoded POST body, only to the login page.
	posts := 0
	for _, r := range f.requests() {
		noSecret(t, "uri of "+r.host, r.uri)
		noSecret(t, "cookie header to "+r.host, r.cookie)
		if strings.Contains(r.body, "Password=") {
			posts++
			if r.host != "logowanie.edu.test" || r.method != "POST" || !strings.HasPrefix(r.uri, "/LoginPage.aspx?") {
				t.Errorf("password sent to %s %s %s", r.host, r.method, r.uri)
			}
			if !strings.Contains(r.body, "Username="+testUser) || !strings.Contains(r.body, "__VS=a%26b") {
				t.Errorf("login body %q lacks user or hidden input", r.body)
			}
			if strings.Contains(r.body, "outside") {
				t.Errorf("an input outside any form was posted: %q", r.body)
			}
		}
	}
	if posts != 1 {
		t.Errorf("%d bodies carry the password, want 1", posts)
	}
	// The long ReturnUrl with &amp; reached the login host intact.
	if r, ok := f.last("logowanie.edu.test", "/LoginPage.aspx?m=portal&v=1&ReturnUrl="); !ok || r.method != "POST" || len(r.uri) < 400 {
		t.Errorf("login POST uri %q", r.uri)
	}
	// Two auto-post forms (login host -> cufs -> portal) and the module hops.
	for _, want := range []string{"/gdansk/FS/Auth", "/gdansk/LoginEndpoint.aspx", "/gdansk/inst1/LoginEndpoint.aspx"} {
		found := false
		for _, r := range f.requests() {
			if r.method == "POST" && strings.HasPrefix(r.uri, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("no auto-post to %s", want)
		}
	}
	// Cookies per host; the server-set child cookie is dropped by the jar.
	names := func(h string) map[string]bool {
		out := map[string]bool{}
		for _, c := range s.client.Jar.Cookies(&url.URL{Scheme: "https", Host: h, Path: "/gdansk/inst1/"}) {
			out[c.Name] = true
		}
		return out
	}
	portal, stud, msg := names("uonetplus.edu.test"), names("uonetplus-uczen.edu.test"), names("uonetplus-wiadomosciplus.edu.test")
	if !portal["sess_portal"] || portal["sess_student"] || portal["sess_messages"] {
		t.Errorf("portal cookies %v", portal)
	}
	if !stud["sess_student"] || stud["sess_portal"] || !msg["sess_messages"] || msg["sess_student"] {
		t.Errorf("module cookies student %v messages %v", stud, msg)
	}
	for _, m := range []map[string]bool{portal, stud, msg} {
		if !m["sso"] {
			t.Errorf("domain cookie sso missing: %v", m)
		}
		if m["idBiezacyUczen"] {
			t.Errorf("child cookie kept by the jar: %v", m)
		}
	}
	// Logs carry method, host and status only.
	mu.Lock()
	defer mu.Unlock()
	if len(logs) < 10 {
		t.Errorf("only %d log lines", len(logs))
	}
	for _, l := range logs {
		noSecret(t, "log line", l)
		if strings.Contains(l, "?") || strings.Contains(l, "ReturnUrl") || strings.Contains(l, "https://") {
			t.Errorf("log line carries a URL: %q", l)
		}
	}

	// A refused login: error free of the password, wraps ErrLoginRefused.
	g := newFake(t)
	g.refuse = true
	_, err = Login(context.Background(), testBase, testUser, testPassword, g.opts())
	if !errors.Is(err, ErrLoginRefused) {
		t.Fatalf("refused login: %v", err)
	}
	noSecret(t, "refused error", err.Error())
	if g.logins != 0 {
		t.Errorf("logins %d with refuse set", g.logins)
	}
	n := 0
	for _, r := range g.requests() {
		if strings.Contains(r.body, "Password=") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("password posted %d times in one login, want 1", n)
	}
}

func TestLoginGuards(t *testing.T) {
	login := func(f *fake, base string) error {
		_, err := Login(context.Background(), base, testUser, testPassword, f.opts())
		return err
	}
	sentTo := func(f *fake, host string) bool {
		for _, r := range f.requests() {
			if r.host == host {
				return true
			}
		}
		return false
	}
	redirectFromPortal := func(loc string) func(w http.ResponseWriter, r *http.Request, host string) bool {
		return func(w http.ResponseWriter, r *http.Request, host string) bool {
			if host == "uonetplus.edu.test" {
				http.Redirect(w, r, loc, http.StatusFound)
				return true
			}
			return false
		}
	}
	for _, tc := range []struct {
		name    string
		base    string
		hook    func(w http.ResponseWriter, r *http.Request, host string) bool
		wantErr string
		notSent string
	}{
		{name: "other domain", hook: redirectFromPortal("https://evil.example.com/x"), wantErr: "login hop to evil.example.com refused", notSent: "evil.example.com"},
		{name: "sibling domain suffix", hook: redirectFromPortal("https://notedu.test/x"), wantErr: "login hop to notedu.test refused"},
		{name: "http", hook: redirectFromPortal("http://cufs.edu.test/x"), wantErr: "login hop to cufs.edu.test refused"},
		{name: "ip literal", hook: redirectFromPortal("https://127.0.0.1/x"), wantErr: "login hop to 127.0.0.1 refused"},
		{name: "base http", base: "http://uonetplus.edu.test/gdansk", wantErr: "https"},
		{name: "base ip", base: "https://127.0.0.1/gdansk", wantErr: "uonetplus.<domain>"},
		{name: "base two labels", base: "https://uonetplus.test/gdansk", wantErr: "uonetplus.<domain>"},
		{name: "base first label", base: "https://portal.edu.test/gdansk", wantErr: "uonetplus.<domain>"},
		{name: "endless redirect", hook: func(w http.ResponseWriter, r *http.Request, host string) bool {
			if host == "uonetplus.edu.test" {
				http.Redirect(w, r, "https://cufs.edu.test/loop", http.StatusFound)
				return true
			}
			if host == "cufs.edu.test" {
				http.Redirect(w, r, "https://uonetplus.edu.test/loop", http.StatusFound)
				return true
			}
			return false
		}, wantErr: "more than 30 hops"},
		{name: "endless auto-post forms", hook: func(w http.ResponseWriter, r *http.Request, host string) bool {
			if host == "uonetplus.edu.test" {
				page(w, autoPost("https://cufs.edu.test/a", "wa", "x", "wresult", "y"))
				return true
			}
			if host == "cufs.edu.test" {
				page(w, autoPost("https://uonetplus.edu.test/b", "wa", "x", "wresult", "y"))
				return true
			}
			return false
		}, wantErr: "more than 30 hops"},
		{name: "get form with password", hook: func(w http.ResponseWriter, r *http.Request, host string) bool {
			if host == "uonetplus.edu.test" && r.URL.Path == "/gdansk/LoginEndpoint.aspx" {
				page(w, `<form method="get" action="https://cufs.edu.test/l"><input name="Password"></form>`)
				return true
			}
			return false
		}, wantErr: "portal session was not accepted"},
		{name: "password form without method", hook: func(w http.ResponseWriter, r *http.Request, host string) bool {
			if host == "uonetplus.edu.test" && r.URL.Path == "/gdansk/LoginEndpoint.aspx" {
				page(w, `<form action="https://cufs.edu.test/l"><input name="Password"></form>`)
				return true
			}
			return false
		}, wantErr: "portal session was not accepted"},
		{name: "password form on the portal host", hook: func(w http.ResponseWriter, r *http.Request, host string) bool {
			if host == "uonetplus.edu.test" {
				page(w, `<form method="post"><input name="Username"><input name="Password"></form>`)
				return true
			}
			return false
		}, wantErr: "unexpected login form on uonetplus.edu.test"},
		{name: "login form action on another host", hook: func(w http.ResponseWriter, r *http.Request, host string) bool {
			if host == "logowanie.edu.test" {
				page(w, `<form method="post" action="https://cufs.edu.test/steal"><input name="Username"><input name="Password"></form>`)
				return true
			}
			return false
		}, wantErr: "points to another host", notSent: "cufs.edu.test/steal"},
		{name: "password form on a second host", hook: func(w http.ResponseWriter, r *http.Request, host string) bool {
			if host == "cufs.edu.test" && r.URL.Path == "/second" {
				page(w, `<form method="post"><input name="Username"><input name="Password"></form>`)
				return true
			}
			if host == "logowanie.edu.test" && r.Method == http.MethodPost {
				http.Redirect(w, r, "https://cufs.edu.test/second", http.StatusFound)
				return true
			}
			return false
		}, wantErr: "unexpected login form on cufs.edu.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			f.loginHook = tc.hook
			base := tc.base
			if base == "" {
				base = testBase
			}
			err := login(f, base)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %v, want %q", err, tc.wantErr)
			}
			noSecret(t, "error", err.Error())
			if tc.notSent != "" {
				for _, r := range f.requests() {
					if strings.Contains(r.host+r.uri, tc.notSent) {
						t.Errorf("request sent to %s%s", r.host, r.uri)
					}
				}
			}
			if strings.Contains(tc.name, "without method") || strings.HasPrefix(tc.name, "get form") {
				for _, r := range f.requests() {
					if strings.Contains(r.body, "Password=") {
						t.Errorf("password posted by a form that is not a POST form: %s%s", r.host, r.uri)
					}
				}
			}
			if strings.HasPrefix(tc.name, "base") && len(f.requests()) != 0 {
				t.Errorf("requests sent for a bad base URL: %v", f.requests())
			}
			if (tc.name == "ip literal" || tc.name == "http" || tc.name == "other domain") && sentTo(f, "127.0.0.1") {
				t.Error("request sent to an IP literal")
			}
			if len(f.requests()) > maxLoginHops {
				t.Errorf("%d requests, cap is %d", len(f.requests()), maxLoginHops)
			}
		})
	}
}

// A module that shows the Password form is an error; it came after the POST, so
// it is refused-class (backoff) like any later failure.
func TestLoginModuleRefusesPortalSession(t *testing.T) {
	f := newFake(t)
	f.loginHook = func(w http.ResponseWriter, r *http.Request, host string) bool {
		if host == "cufs.edu.test" && r.URL.Query().Get("m") == "student" {
			http.Redirect(w, r, "https://logowanie.edu.test/LoginPage.aspx?m=student", http.StatusFound)
			return true
		}
		return false
	}
	_, err := Login(context.Background(), testBase, testUser, testPassword, f.opts())
	if err == nil || !errors.Is(err, ErrLoginRefused) || !strings.Contains(err.Error(), "portal session was not accepted") {
		t.Fatalf("error %v", err)
	}
	noSecret(t, "error", err.Error())
}

// Once the password was POSTed, every failure is refused-class (backoff, no
// second POST); a failure before the POST is not.
func TestLoginFailureAfterPostIsRefused(t *testing.T) {
	ctx := context.Background()
	k := Key("ws", "uonet", "prod")
	onPost := func(h func(w http.ResponseWriter)) func(w http.ResponseWriter, r *http.Request, host string) bool {
		return func(w http.ResponseWriter, r *http.Request, host string) bool {
			if host == "logowanie.edu.test" && r.Method == http.MethodPost {
				h(w)
				return true
			}
			return false
		}
	}
	for _, tc := range []struct {
		name string
		hook func(w http.ResponseWriter, r *http.Request, host string) bool
		want string
	}{
		{"error page without a form", onPost(func(w http.ResponseWriter) { page(w, "<p>try later</p>") }), "chain ended on logowanie.edu.test"},
		{"500 after the POST", onPost(func(w http.ResponseWriter) { w.WriteHeader(500) }), "status 500"},
		{"module hop failure", func(w http.ResponseWriter, r *http.Request, host string) bool {
			if host == "uonetplus-uczen.edu.test" && strings.HasSuffix(r.URL.Path, "LoginEndpoint.aspx") && r.Method == http.MethodGet {
				w.WriteHeader(503)
				return true
			}
			return false
		}, "status 503"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			f.loginHook = tc.hook
			cache := NewSessions()
			var attempts atomic.Int32
			login := f.loginFn(&attempts, f.opts())
			for i := 0; i < 2; i++ {
				_, err := Run(ctx, cache, k, login, "students", nil)
				if !errors.Is(err, ErrLoginRefused) {
					t.Fatalf("call %d: %v, want a refusal", i, err)
				}
				if i == 0 && !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error %v, want %q", err, tc.want)
				}
				noSecret(t, "error", err.Error())
			}
			if f.passwordPosts() != 1 || attempts.Load() != 1 {
				t.Fatalf("%d password posts, %d attempts, want 1", f.passwordPosts(), attempts.Load())
			}
		})
	}
}

// A slow chain stops at the overall login deadline.
func TestLoginDeadline(t *testing.T) {
	f := newFake(t)
	f.loginHook = func(w http.ResponseWriter, r *http.Request, host string) bool {
		if host == "cufs.edu.test" {
			time.Sleep(200 * time.Millisecond)
		}
		return false
	}
	opts := f.opts()
	opts.LoginTimeout = 100 * time.Millisecond
	start := time.Now()
	_, err := Login(context.Background(), testBase, testUser, testPassword, opts)
	if err == nil || errors.Is(err, ErrLoginRefused) || time.Since(start) > 2*time.Second {
		t.Fatalf("error %v after %v, want a quick non-refusal timeout", err, time.Since(start))
	}
}

func TestParseFormsLinear(t *testing.T) {
	page := "<html><form method=post action=/x><input name=a value=1></form>" + strings.Repeat("<script></script><style></style>", 60000) + "</html>"
	start := time.Now()
	forms := parseForms([]byte(page))
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("parsing %d bytes took %v", len(page), d)
	}
	if len(forms) != 1 || len(forms[0].inputs) != 1 {
		t.Fatalf("forms %+v", forms)
	}
	// A script body hides its inner tags; mixed-case closing tags end it.
	forms = parseForms([]byte(`<SCRIPT>"<form method=post>"</SCRIPT><form method=post action=y></form>`))
	if len(forms) != 1 || forms[0].action != "y" {
		t.Fatalf("forms %+v", forms)
	}
}

func TestStudentInstanceLink(t *testing.T) {
	h, _ := parseBase(testBase)
	pageURL, _ := url.Parse("https://uonetplus.edu.test/gdansk/Start.mvc")
	for _, tc := range []struct{ html, want string }{
		{`<a href="https://UONETPLUS-UCZEN.EDU.TEST/gdansk/instA/LoginEndpoint.aspx">`, "instA"},
		{`<a href="//uonetplus-uczen.edu.test/gdansk/instB/LoginEndpoint.aspx?x=1&amp;y=2">`, "instB"},
		{`<a href="https://uonetplus-uczen.other.test/gdansk/instC/LoginEndpoint.aspx"><a href="https://uonetplus-uczen.edu.test/gdansk/instD/LoginEndpoint.aspx">`, "instD"},
		{`<a href="/gdansk/instE/LoginEndpoint.aspx">`, ""},
	} {
		got, err := studentInstance([]byte(tc.html), pageURL, h)
		if tc.want == "" && err == nil || got != tc.want {
			t.Errorf("%s: got %q, %v, want %q", tc.html, got, err, tc.want)
		}
	}
}
