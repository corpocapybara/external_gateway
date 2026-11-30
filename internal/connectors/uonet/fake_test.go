package uonet

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testBase     = "https://uonetplus.edu.test/gdansk"
	testUser     = "parent1"
	testPassword = "pw-S3cret!x&y"
)

const studentsJSON = `[
 {"Id":1,"IdUczen":1001,"UczenImie":"Ala","UczenNazwisko":"Testowa","IdDziennik":501,"IdPrzedszkoleDziennik":0,"IdWychowankowieDziennik":0,"DziennikRokSzkolny":2026,
  "Okresy":[{"Id":11,"NumerOkresu":1,"DataOd":"2026-09-01T00:00:00","DataDo":"2027-01-31T00:00:00"},{"Id":12,"NumerOkresu":2,"DataOd":"2027-02-01T00:00:00","DataDo":"2027-06-30T00:00:00"}]},
 {"Id":2,"IdUczen":1002,"UczenImie":"Olek","UczenNazwisko":"Testowy","IdDziennik":0,"IdPrzedszkoleDziennik":601,"IdWychowankowieDziennik":0,"DziennikRokSzkolny":2026,"Okresy":[]}
]`

// rec is one request the fake saw.
type rec struct{ host, method, uri, body, cookie string }

// fake is one TLS httptest server routed by Host header: portal, cufs, login,
// student and messages hosts under *.edu.test.
type fake struct {
	t   *testing.T
	srv *httptest.Server

	mu     sync.Mutex
	reqs   []rec
	logins int       // credential POSTs that carried the right user and password
	now    time.Time // the clock of opts(); advance moves it (EG0078)

	refuse    bool // the login page always comes back
	students  string
	loginHook func(w http.ResponseWriter, r *http.Request, host string) bool
	dataHook  func(w http.ResponseWriter, r *http.Request, host string) bool
}

func newFake(t *testing.T) *fake {
	f := &fake{t: t, students: studentsJSON, now: time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)} // a Wednesday
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// transport dials every name to the fake and accepts its certificate.
func (f *fake) transport() *http.Transport {
	addr := f.srv.Listener.Addr().String()
	return &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
}

func (f *fake) opts() Options {
	return Options{
		Transport: f.transport(),
		Timeout:   5 * time.Second,
		Now:       func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now },
	}
}

// advance moves the clock of opts().
func (f *fake) advance(d time.Duration) { f.mu.Lock(); f.now = f.now.Add(d); f.mu.Unlock() }

// loginCount reads logins under the lock.
func (f *fake) loginCount() int { f.mu.Lock(); defer f.mu.Unlock(); return f.logins }

func (f *fake) login(t *testing.T) *Session {
	t.Helper()
	s, err := Login(context.Background(), testBase, testUser, testPassword, f.opts())
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	return s
}

func (f *fake) record(r *http.Request, host string, body string) {
	f.mu.Lock()
	f.reqs = append(f.reqs, rec{host, r.Method, r.URL.RequestURI(), body, r.Header.Get("Cookie")})
	f.mu.Unlock()
}

func (f *fake) requests() []rec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]rec(nil), f.reqs...)
}

// last returns the newest request whose URI starts with prefix on host.
func (f *fake) last(host, prefix string) (rec, bool) {
	rs := f.requests()
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i].host == host && strings.HasPrefix(rs[i].uri, prefix) {
			return rs[i], true
		}
	}
	return rec{}, false
}

func hasCookie(r *http.Request, name string) bool {
	c, err := r.Cookie(name)
	return err == nil && c.Value != ""
}

func page(w http.ResponseWriter, html string) {
	w.Header().Set("Content-Type", "text/html")
	io.WriteString(w, "<html><body>"+html+"</body></html>")
}

func autoPost(action string, fields ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<form method="post" action="%s">`, action)
	for i := 0; i+1 < len(fields); i += 2 {
		fmt.Fprintf(&b, `<input type="hidden" name="%s" value="%s"/>`, fields[i], fields[i+1])
	}
	b.WriteString(`</form>`)
	return b.String()
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	var body string
	if r.Method == http.MethodPost {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		r.Body = io.NopCloser(strings.NewReader(body))
	}
	f.record(r, host, body)
	if f.loginHook != nil && f.loginHook(w, r, host) {
		return
	}
	switch host {
	case "logowanie.edu.test":
		f.serveLoginPage(w, r)
	case "cufs.edu.test":
		f.serveCufs(w, r)
	case "uonetplus.edu.test":
		f.serveRP(w, r, "portal", "/gdansk")
	case "uonetplus-uczen.edu.test":
		if strings.HasSuffix(r.URL.Path, "LoginEndpoint.aspx") {
			f.serveRP(w, r, "student", "/gdansk/inst1")
			return
		}
		f.serveStudentData(w, r, host)
	case "uonetplus-wiadomosciplus.edu.test":
		if strings.HasSuffix(r.URL.Path, "LoginEndpoint.aspx") {
			f.serveRP(w, r, "messages", "/gdansk")
			return
		}
		f.serveMessagesData(w, r, host)
	default:
		http.NotFound(w, r)
	}
}

// serveLoginPage: the login page; a POST with the right credentials answers with
// the first auto-post form, else the page again.
func (f *fake) serveLoginPage(w http.ResponseWriter, r *http.Request) {
	m := r.URL.Query().Get("m")
	if r.Method == http.MethodPost {
		r.ParseForm()
		okForm := r.PostForm.Get("__VS") == "a&b" && r.URL.Query().Get("v") == "1" && r.URL.Query().Get("ReturnUrl") != ""
		if !f.refuse && okForm && r.PostForm.Get("Username") == testUser && r.PostForm.Get("Password") == testPassword {
			f.mu.Lock()
			f.logins++
			f.mu.Unlock()
			http.SetCookie(w, &http.Cookie{Name: "loginok", Value: "1", Path: "/"})
			page(w, autoPost("https://cufs.edu.test/gdansk/FS/Auth?m="+m, "wa", "wsignin1.0", "wresult", "r1", "wctx", "c"))
			return
		}
	}
	ru := url.QueryEscape("/gdansk/FS/LS?wa=wsignin1.0&wtrealm=https%3a%2f%2fuonetplus.edu.test%2fgdansk&wctx=" + strings.Repeat("x", 300))
	page(w, `<INPUT type="hidden" name="outside" value="x">
<form method="GET" action="/search"><input name="q"></form>
<FORM Method="POST" ACTION="LoginPage.aspx?m=`+m+`&amp;v=1&amp;ReturnUrl=`+url.QueryEscape(ru)+`">
<Input Type="hidden" Name="__VS" Value="a&amp;b"><input name="Username"><input type="password" name="Password"></FORM>`)
}

func (f *fake) serveCufs(w http.ResponseWriter, r *http.Request) {
	m := r.URL.Query().Get("m")
	rp := map[string]string{
		"portal":   "https://uonetplus.edu.test/gdansk/LoginEndpoint.aspx",
		"student":  "https://uonetplus-uczen.edu.test/gdansk/inst1/LoginEndpoint.aspx",
		"messages": "https://uonetplus-wiadomosciplus.edu.test/gdansk/LoginEndpoint.aspx",
	}[m]
	switch {
	case strings.HasSuffix(r.URL.Path, "/FS/Auth"):
		http.SetCookie(w, &http.Cookie{Name: "sso", Value: "1", Path: "/", Domain: "edu.test"})
		page(w, autoPost(rp, "wa", "wsignin1.0", "wresult", "r2", "wctx", "c"))
	case hasCookie(r, "sso"):
		page(w, autoPost(rp, "wa", "wsignin1.0", "wresult", "r3", "wctx", "c"))
	default:
		http.Redirect(w, r, "https://logowanie.edu.test/LoginPage.aspx?m="+m, http.StatusFound)
	}
}

// serveRP: a relying party (portal or module) LoginEndpoint.aspx and Start.mvc.
func (f *fake) serveRP(w http.ResponseWriter, r *http.Request, name, base string) {
	cookie := "sess_" + name
	switch {
	case r.Method == http.MethodPost:
		http.SetCookie(w, &http.Cookie{Name: cookie, Value: "1", Path: "/"})
		if name == "portal" {
			// A server-set child cookie the jar must drop.
			http.SetCookie(w, &http.Cookie{Name: "idBiezacyUczen", Value: "999", Path: "/", Domain: "edu.test"})
		}
		http.Redirect(w, r, "https://"+r.Host+r.URL.Path, http.StatusFound)
	case !hasCookie(r, cookie):
		http.Redirect(w, r, "https://cufs.edu.test/gdansk/FS/LS?m="+name, http.StatusFound)
	case strings.HasSuffix(r.URL.Path, "Start.mvc"):
		page(w, `<a href="https://uonetplus-wiadomosciplus.edu.test/gdansk/LoginEndpoint.aspx">m</a>
<a href="https://uonetplus-uczen.edu.test/gdansk/inst1/LoginEndpoint.aspx?x=1&amp;y=2">s</a>`)
	default:
		page(w, "ok")
	}
}

func (f *fake) serveStudentData(w http.ResponseWriter, r *http.Request, host string) {
	if f.dataHook != nil && f.dataHook(w, r, host) {
		return
	}
	if !hasCookie(r, "sess_student") {
		http.Redirect(w, r, "https://cufs.edu.test/gdansk/FS/LS?m=student", http.StatusFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "UczenDziennik.mvc/Get") {
		fmt.Fprintf(w, `{"data":%s,"success":true,"feedback":null}`, f.students)
		return
	}
	b, _ := io.ReadAll(r.Body)
	fmt.Fprintf(w, `{"data":{"path":%q,"body":%s},"success":true,"feedback":null}`, r.URL.Path, string(b))
}

func (f *fake) serveMessagesData(w http.ResponseWriter, r *http.Request, host string) {
	if f.dataHook != nil && f.dataHook(w, r, host) {
		return
	}
	if !hasCookie(r, "sess_messages") {
		http.Redirect(w, r, "https://cufs.edu.test/gdansk/FS/LS?m=messages", http.StatusFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `[{"path":%q,"query":%q}]`, r.URL.Path, r.URL.RawQuery)
}
