//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const unsafeSizeofSA = unsafe.Sizeof(windows.SecurityAttributes{})

type raised struct {
	sender string
	spec   toastSpec
}

// recorder stands in for Windows: notifications, the browser and the app's window.
type recorder struct {
	mu      sync.Mutex
	raised  []raised
	removed []string
	by      []string // the sender of each removal
	opened  []string
	ui      int
	fail    error
	shown   chan struct{} // one per openUIFn
	opening chan struct{} // one per openURL
}

func (r *recorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.raised, r.removed, r.by, r.opened, r.ui = nil, nil, nil, nil, 0
}

func (r *recorder) toasts() []raised { r.mu.Lock(); defer r.mu.Unlock(); return slices.Clone(r.raised) }
func (r *recorder) gone() []string   { r.mu.Lock(); defer r.mu.Unlock(); return slices.Clone(r.removed) }
func (r *recorder) urls() []string   { r.mu.Lock(); defer r.mu.Unlock(); return slices.Clone(r.opened) }
func (r *recorder) uiCount() int     { r.mu.Lock(); defer r.mu.Unlock(); return r.ui }
func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

func record(t *testing.T) *recorder {
	r := &recorder{shown: make(chan struct{}, 100), opening: make(chan struct{}, 100)}
	oldRaise, oldRemove, oldOpen, oldUI, oldState := raiseToast, removeToast, openURL, openUIFn, serviceState
	t.Cleanup(func() {
		raiseToast, removeToast, openURL, openUIFn, serviceState = oldRaise, oldRemove, oldOpen, oldUI, oldState
	})
	raiseToast = func(sender string, s toastSpec) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.raised = append(r.raised, raised{sender, s})
	}
	removeToast = func(sender, ws string) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.removed = append(r.removed, ws)
		r.by = append(r.by, sender)
	}
	openURL = func(u string) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.opened = append(r.opened, u)
		signal(r.opening)
		return r.fail
	}
	openUIFn = func(*app) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.ui++
		signal(r.shown)
	}
	serviceState = func(string) (bool, string) { return false, "not installed" }
	return r
}

// fakeGW is a workspace's gateway.
type fakeGW struct {
	mu             sync.Mutex
	srv            *httptest.Server
	health, status int
	body           string
	drop           bool // close the connection instead of answering the list
	asked          int
	entered, held  chan struct{} // the next list request waits for held
}

func newFakeGW(t *testing.T) *fakeGW {
	g := &fakeGW{}
	g.ok()
	g.srv = httptest.NewServer(g)
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGW) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	if r.URL.Path == "/healthz" {
		defer g.mu.Unlock()
		w.WriteHeader(g.health)
		return
	}
	if r.URL.Path != "/admin/oauth/consents" {
		g.mu.Unlock()
		io.WriteString(w, `{"secrets":[]}`)
		return
	}
	g.asked++
	status, body, drop, entered, held := g.status, g.body, g.drop, g.entered, g.held
	g.entered, g.held = nil, nil
	g.mu.Unlock()
	if held != nil {
		close(entered)
		<-held
	}
	if drop {
		c, _, _ := w.(http.Hijacker).Hijack()
		c.Close()
		return
	}
	w.WriteHeader(status)
	io.WriteString(w, body)
}

// block holds the next list request until release is closed; its answer is the one set now.
func (g *fakeGW) block() (entered, release chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.entered, g.held = make(chan struct{}), make(chan struct{})
	return g.entered, g.held
}

func (g *fakeGW) answer(status int, body string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.health, g.status, g.body, g.drop = 200, status, body, false
}

func (g *fakeGW) rows(rows ...consentRow) {
	if rows == nil {
		rows = []consentRow{}
	}
	data, _ := json.Marshal(map[string]any{"consents": rows})
	g.answer(200, string(data))
}

func (g *fakeGW) ok()   { g.rows() }
func (g *fakeGW) down() { g.mu.Lock(); g.health = 503; g.mu.Unlock() }
func (g *fakeGW) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.asked
}

// bench is an app with a fake gateway per workspace and a fixed clock.
type bench struct {
	t   *testing.T
	a   *app
	rec *recorder
	gw  map[string]*fakeGW
	mu  sync.Mutex
	at  time.Time
}

func (b *bench) now() time.Time { b.mu.Lock(); defer b.mu.Unlock(); return b.at }
func (b *bench) pass(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.at = b.at.Add(d)
}

// row is a link first seen now.
func (b *bench) row(site, name string) consentRow {
	return consentRow{Site: site, Env: "prod", ConsentURL: "https://accounts.example/" + name, ExpiresAt: b.now().Add(10 * time.Minute)}
}

const benchOAuth = "            oauth:\n              client_json_ref: secret://w/gjson\n              refresh_secret_ref: secret://w/gdocs-refresh\n"

func (b *bench) config(ws, oauth string) {
	b.t.Helper()
	text := fmt.Sprintf("server:\n  port: %d\nadmin_token_sha256: %s\nworkspaces:\n  %s:\n    sites:\n      gdocs:\n        environments:\n          prod:\n"+
		"            base_url: https://docs.googleapis.com\n            auth:\n              type: bearer\n            secret_ref: secret://w/gdocs\n%s",
		b.gw[ws].srv.Listener.Addr().(*net.TCPAddr).Port, sha256Hex("tok-"+ws), ws, oauth)
	if err := os.WriteFile(filepath.Join(b.a.buildDir, "config."+ws+".yaml"), []byte(text), 0600); err != nil {
		b.t.Fatal(err)
	}
}

func newBench(t *testing.T, workspaces ...string) *bench {
	t.Helper()
	b := &bench{t: t, rec: record(t), gw: map[string]*fakeGW{}, at: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)}
	b.a = &app{buildDir: t.TempDir(), installDir: t.TempDir(), dataDir: t.TempDir(), sender: "own", clickID: "0123456789abcdef", now: b.now}
	b.a.settings.Notify = true
	keys := ""
	for _, ws := range workspaces {
		b.gw[ws] = newFakeGW(t)
		b.config(ws, benchOAuth)
		keys += "--- Key : [" + strings.ToUpper(ws) + " Admin] ---\n  Token: tok-" + ws + "\n"
	}
	if err := os.WriteFile(filepath.Join(b.a.buildDir, "agent-keys.txt"), []byte(keys), 0600); err != nil {
		t.Fatal(err)
	}
	return b
}

// stopService makes every service a stopped one; only a check of the app sees it.
func stopService() { serviceState = func(string) (bool, string) { return true, "stopped" } }

// stopped makes the service of ws a stopped one, with a check result saying so.
func (b *bench) stopped(ws string) {
	serviceState = func(string) (bool, string) { return true, "stopped" }
	b.a.results = map[string]*wsResult{ws: {Info: workspaceInfo{Name: ws, Service: "egw-" + ws, ServiceInstalled: true,
		ServiceState: "stopped", AdminConfigured: true, AdminTokenOK: true}}}
}

// poll sets what the gateway lists and polls it.
func (b *bench) poll(ws string, rows ...consentRow) {
	b.gw[ws].rows(rows...)
	b.a.pollConsent(ws)
}

func (b *bench) msg(ws string) signinMessage { return b.a.signinMessages()[ws] }

// links are the sites of the sign-in items of the To-do list.
func (b *bench) links() []string {
	var out []string
	for _, t := range b.a.todos() {
		if t.Action.Kind == "google-signin" {
			out = append(out, t.Action.Site)
		}
	}
	return out
}

func (b *bench) hasStart() bool {
	return slices.ContainsFunc(b.a.todos(), func(t todo) bool { return t.Action.Kind == "service" && t.Action.Arg == "start" })
}

func TestConsentNoticeClick(t *testing.T) {
	const u = "https://accounts.example/"
	t.Run("one link opens", func(t *testing.T) {
		for _, c := range []struct{ name, site, link string }{
			{"the notification's link", "gdocs", "first"}, {"a newer link", "gdocs", "newer"}, {"another site's", "gsheets", "other"},
		} {
			b := newBench(t, "w")
			b.poll("w", b.row("gdocs", "first"))
			b.pass(time.Minute)
			b.gw["w"].rows(b.row(c.site, c.link))
			b.a.consentClick("w")
			if got := b.rec.urls(); !slices.Equal(got, []string{u + c.link}) || b.rec.uiCount() != 0 {
				t.Errorf("%s: opened %v ui %d", c.name, got, b.rec.uiCount())
			}
		}
	})
	t.Run("an app that polled nothing", func(t *testing.T) {
		b := newBench(t, "w")
		b.gw["w"].rows(b.row("gdocs", "first"))
		b.a.consentClick("w")
		if got := b.rec.urls(); !slices.Equal(got, []string{u + "first"}) {
			t.Fatalf("opened %v", got)
		}
	})
	t.Run("two links not polled yet", func(t *testing.T) {
		b := newBench(t, "w")
		b.gw["w"].rows(b.row("gdocs", "a"), b.row("gsheets", "b"))
		b.a.consentClick("w")
		if len(b.rec.urls()) != 0 || b.rec.uiCount() != 1 || !slices.Equal(b.links(), []string{"gdocs", "gsheets"}) {
			t.Fatalf("opened %v ui %d links %v", b.rec.urls(), b.rec.uiCount(), b.links())
		}
		if len(b.rec.toasts()) != 0 {
			t.Fatalf("a click raised %v", b.rec.toasts())
		}
	})
	t.Run("an older poll gives way", func(t *testing.T) {
		b := newBench(t, "w")
		b.gw["w"].rows(b.row("gdocs", "old"))
		entered, release := b.gw["w"].block()
		done := make(chan struct{})
		go func() { b.a.pollConsent("w"); close(done) }()
		<-entered
		b.gw["w"].rows(b.row("gdocs", "new"))
		b.a.consentClick("w")
		close(release)
		<-done
		if rows := b.a.consents["w"]; len(rows) != 1 || rows[0].ConsentURL != u+"new" || len(b.rec.gone()) != 0 {
			t.Fatalf("held %+v removed %v", rows, b.rec.gone())
		}
	})
	t.Run("two clicks at once", func(t *testing.T) {
		b := newBench(t, "w")
		b.gw["w"].rows(b.row("gdocs", "a"))
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() { defer wg.Done(); b.a.consentClick("w") }()
		}
		wg.Wait()
		if got := b.rec.urls(); !slices.Equal(got, []string{u + "a", u + "a"}) {
			t.Fatalf("opened %v", got)
		}
	})

	for _, c := range []struct {
		name, kind, title, text string
		set                     func(b *bench)
		opens                   int
	}{
		{"empty list", "none", "No Google sign-in is open for w", "A sign-in link lives 10 minutes.", func(b *bench) {}, 0},
		{"gateway down", "fetch", "Google sign-in for w is not possible now", "The gateway egw-w does not answer, and a sign-in needs it.",
			func(b *bench) { b.gw["w"].down(); stopService() }, 0},
		{"401", "fetch", "The Google sign-in for w could not be opened", "The gateway refused the admin token of w. Set it on the w tab. An open sign-in then appears here.",
			func(b *bench) { b.gw["w"].answer(401, "") }, 0},
		{"404", "fetch", "could not be opened", "The gateway egw-w is too old to list sign-ins. Re-deploy it from the tray menu. An open sign-in",
			func(b *bench) { b.gw["w"].answer(404, "") }, 0},
		{"500", "fetch", "could not be opened", "The gateway egw-w answered 500. Restart it on the w tab. An open sign-in",
			func(b *bench) { b.gw["w"].answer(500, "") }, 0},
		{"unreadable", "fetch", "could not be opened", "The gateway egw-w gave an answer that could not be read. Restart it on the w tab. An open sign-in",
			func(b *bench) { b.gw["w"].answer(200, "not json") }, 0},
		{"no admin token", "fetch", "could not be opened", "External Gateway has no valid admin token for w. Set it on the w tab. An open sign-in",
			func(b *bench) { os.Remove(filepath.Join(b.a.buildDir, "agent-keys.txt")) }, 0},
		{"unreadable config", "fetch", "could not be opened", "The configuration of w could not be read: ",
			func(b *bench) {
				os.WriteFile(filepath.Join(b.a.buildDir, "config.w.yaml"), []byte("a: [\n"), 0600)
			}, 0},
		{"not https", "open", "The Google sign-in for w: gdocs/prod could not be opened", "The sign-in link is not an https address",
			func(b *bench) {
				r := b.row("gdocs", "a")
				r.ConsentURL = "file:///C:/Windows/System32/calc.exe"
				b.gw["w"].rows(r)
			}, 0},
		{"the browser does not start", "open", "gdocs/prod could not be opened", "The browser did not start: explorer failed. Use the button",
			func(b *bench) { b.rec.fail = errors.New("explorer failed"); b.gw["w"].rows(b.row("gdocs", "a")) }, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newBench(t, "w")
			c.set(b)
			b.a.consentClick("w")
			m := b.msg("w")
			if m.Kind != c.kind || !strings.Contains(m.Title, c.title) || !strings.Contains(m.Text, c.text) {
				t.Errorf("message %+v", m)
			}
			if b.rec.uiCount() != 1 || len(b.rec.urls()) != c.opens {
				t.Errorf("ui %d opened %v", b.rec.uiCount(), b.rec.urls())
			}
			if c.name == "gateway down" && !b.hasStart() {
				t.Errorf("no Start service in %+v", b.a.todos())
			}
		})
	}

	t.Run("after a link ended", func(t *testing.T) {
		b := newBench(t, "w")
		b.poll("w", b.row("gdocs", "a"))
		b.pass(11 * time.Minute)
		b.gw["w"].rows()
		b.a.consentClick("w")
		if m := b.msg("w"); m.Kind != "ended" || b.rec.uiCount() != 1 || len(b.rec.urls()) != 0 {
			t.Fatalf("message %+v ui %d", m, b.rec.uiCount())
		}
	})
	t.Run("a request that carries a URL", func(t *testing.T) {
		b := newBench(t, "w")
		b.gw["w"].rows(b.row("gdocs", "a"))
		req := httptest.NewRequest("POST", "/api/consent-click",
			strings.NewReader(`{"ws":"w","url":"https://evil.example/x","consent_url":"https://evil.example/y"}`))
		if _, err := b.a.apiConsentClick(req); err != nil {
			t.Fatal(err)
		}
		<-b.rec.opening
		b.a.clickMu.Lock() // the click has finished
		defer b.a.clickMu.Unlock()
		if got := b.rec.urls(); !slices.Equal(got, []string{u + "a"}) {
			t.Fatalf("opened %v", got)
		}
	})
	t.Run("unknown workspace", func(t *testing.T) {
		b := newBench(t, "w")
		b.gw["w"].rows(b.row("gdocs", "a"))
		b.a.consentClick("elsewhere")
		m := b.msg("")
		if m.Title != "The Google sign-in could not be opened" || m.Text != "This notification names a workspace that External Gateway does not have." ||
			b.rec.uiCount() != 1 || len(b.rec.urls()) != 0 || b.gw["w"].count() != 0 {
			t.Fatalf("message %+v ui %d opened %v", m, b.rec.uiCount(), b.rec.urls())
		}
	})
}

func TestConsentQuietHour(t *testing.T) {
	// seen holds a link first seen now and returns how many notifications it raised.
	seen := func(b *bench, ws, site, name string) int {
		n := len(b.rec.toasts())
		b.a.holdConsents(ws, []consentRow{b.row(site, name)}, b.now(), false)
		return len(b.rec.toasts()) - n
	}
	start := func(t *testing.T) *bench {
		b := newBench(t, "w", "v")
		if seen(b, "w", "gdocs", "first") != 1 {
			t.Fatal("the first link raised nothing")
		}
		return b
	}
	for _, c := range []struct {
		after time.Duration // since the latest expiry
		want  int
	}{{2 * time.Minute, 0}, {59 * time.Minute, 0}, {time.Hour, 1}, {61 * time.Minute, 1}} {
		b := start(t)
		b.pass(10*time.Minute + c.after)
		if got := seen(b, "w", "gdocs", "next"); got != c.want {
			t.Errorf("%v after the expiry: %d", c.after, got)
		}
	}

	b := start(t)
	n := 0
	for i := range 18 { // links in a row for 3 hours
		b.pass(10 * time.Minute)
		n += seen(b, "w", "gdocs", fmt.Sprint(i))
	}
	if n != 0 {
		t.Errorf("links in a row raised %d more", n)
	}

	b = start(t)
	b.pass(2 * time.Minute)
	if seen(b, "w", "gsheets", "other") != 0 {
		t.Error("another site raised")
	}

	b = start(t)
	b.pass(time.Minute)
	b.poll("w") // the gateway was restarted
	b.pass(5 * time.Minute)
	if seen(b, "w", "gdocs", "after") != 0 {
		t.Error("a link after a restart raised")
	}

	b = start(t)
	for range 12 { // only failed polls for 2 hours
		b.pass(10 * time.Minute)
		b.gw["w"].answer(500, "")
		b.a.pollConsent("w")
	}
	if seen(b, "w", "gdocs", "late") != 1 {
		t.Error("after 2 hours of failures: nothing raised")
	}

	for _, same := range []bool{true, false} {
		b = start(t)
		row := b.row("gdocs", "first")
		b.gw["w"].down()
		for range 5 {
			b.pass(2 * time.Minute)
			b.a.pollConsent("w")
		}
		before := len(b.rec.toasts())
		if !same {
			row = b.row("gdocs", "next")
		} else {
			row.ExpiresAt = b.now().Add(time.Minute)
		}
		b.poll("w", row)
		if len(b.rec.toasts()) != before {
			t.Errorf("after 10 minutes of failures (same %v): raised", same)
		}
	}

	restart := func(b *bench) {
		b.a = &app{buildDir: b.a.buildDir, installDir: b.a.installDir, dataDir: b.a.dataDir, now: b.now}
		b.a.settings.Notify = true
		b.a.loadState()
	}
	b = start(t)
	b.pass(30 * time.Minute)
	restart(b)
	if seen(b, "w", "gdocs", "soon") != 0 {
		t.Error("restarted within the hour: raised")
	}
	b.pass(70 * time.Minute)
	restart(b)
	if seen(b, "w", "gdocs", "later") != 1 {
		t.Error("restarted after the hour: nothing")
	}

	b = start(t)
	if seen(b, "v", "gdocs", "v") != 1 {
		t.Error("the second workspace raised nothing")
	}

	b = newBench(t, "w")
	rows := []consentRow{b.row("gdocs", "a")}
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			b.a.holdConsents("w", rows, b.now(), false)
		}()
	}
	close(gate)
	wg.Wait()
	if len(b.rec.toasts()) != 1 {
		t.Errorf("two checks at once raised %d", len(b.rec.toasts()))
	}

	for _, c := range []struct {
		name, state string
		want        int
	}{
		{"the present version with a sign-in key", `{"notified":{"w/oauth-consent/gdocs/prod/2026-12-29T10:10:00Z":true}}`, 1},
		{"missing", "", 1},
		{"broken", `{"consent":{`, 1},
		{"consent without notified", `{"consent":{"w":{"latest_expiry":"2026-12-29T10:05:00Z","shown":true}}}`, 0},
	} {
		b = newBench(t, "w")
		if c.state != "" {
			os.WriteFile(filepath.Join(b.a.dataDir, "state.json"), []byte(c.state), 0600)
		}
		b.a.notified = map[string]bool{}
		b.a.loadState()
		if got := seen(b, "w", "gdocs", "open"); got != c.want {
			t.Errorf("state.json %s: %d", c.name, got)
		}
	}

	b = newBench(t, "w")
	b.pass(30 * time.Minute)
	seen(b, "w", "gdocs", "ahead")
	b.pass(-30 * time.Minute)
	if seen(b, "w", "gdocs", "back") != 1 {
		t.Error("the clock set back by 30 minutes: nothing")
	}

	b = newBench(t, "w")
	b.a.holdConsents("w", []consentRow{b.row("gdocs", "clicked")}, b.now(), true)
	b.pass(time.Minute)
	if seen(b, "w", "gdocs", "newer") != 0 || len(b.rec.toasts()) != 0 {
		t.Error("a click must set shown without a notification")
	}
}

func TestConsentWatch(t *testing.T) {
	opened := func(t *testing.T) (*bench, consentRow) {
		t.Helper()
		b := newBench(t, "w")
		r := b.row("gdocs", "a")
		b.gw["w"].rows(r)
		b.a.consentClick("w")
		if len(b.rec.urls()) != 1 {
			t.Fatalf("opened %v", b.rec.urls())
		}
		return b, r
	}
	removed := func(b *bench, want int, name string) {
		b.t.Helper()
		if got := b.rec.gone(); len(got) != want {
			b.t.Errorf("%s: removed %v, want %d", name, got, want)
		}
	}

	b, _ := opened(t)
	b.pass(time.Minute)
	b.poll("w")
	removed(b, 1, "opened then gone")
	if !slices.Equal(b.rec.by, []string{"own"}) || !slices.Equal(b.rec.gone(), []string{"w"}) {
		t.Errorf("removed %v under %v", b.rec.gone(), b.rec.by)
	}

	b, r := opened(t)
	other := b.row("gsheets", "b")
	b.poll("w", r, other)
	b.poll("w", other)
	removed(b, 0, "a second link open")

	b, _ = opened(t)
	b.pass(11 * time.Minute)
	b.a.consentTick()
	b.poll("w")
	removed(b, 0, "expired")

	b = newBench(t, "w")
	b.poll("w", b.row("gdocs", "a"))
	b.poll("w")
	removed(b, 0, "never opened")

	// One by click, one by banner; one gone: the other is still asked every 5 s.
	b, r = opened(t)
	other = b.row("gsheets", "b")
	b.gw["w"].rows(r, other)
	if err := b.a.openConsent("w", "gsheets", "prod"); err != nil {
		t.Fatal(err)
	}
	b.a.scheduleConsents(b.now())
	b.poll("w", other)
	removed(b, 0, "one of two gone")
	if due := b.a.consentDue(b.now().Add(5 * time.Second)); !slices.Equal(due, []string{"w"}) {
		t.Errorf("due %v", due)
	}
	b.poll("w")
	removed(b, 1, "both gone")
	if due := b.a.consentDue(b.now().Add(10 * time.Second)); len(due) != 0 {
		t.Errorf("still due %v", due)
	}

	b = newBench(t, "w", "v")
	at := b.now()
	b.a.scheduleConsents(at)
	due := func(seconds int) []string { return b.a.consentDue(at.Add(time.Duration(seconds) * time.Second)) }
	all := []string{"v", "w"}
	for _, c := range []struct {
		s    int
		want []string
	}{{5, nil}, {10, nil}, {15, all}, {20, nil}, {40, nil}, {45, all}, {50, nil}} {
		if got := due(c.s); !slices.Equal(got, c.want) {
			t.Errorf("none opened, at %d s: %v", c.s, got)
		}
	}
	// A long gap (the machine slept) gives one full round, not one per tick.
	b.a.scheduleConsents(at)
	for _, c := range []struct {
		s    int
		want []string
	}{{600, all}, {605, nil}, {625, nil}, {630, all}} {
		if got := due(c.s); !slices.Equal(got, c.want) {
			t.Errorf("after a gap, at %d s: %v", c.s, got)
		}
	}
	b.a.scheduleConsents(at)
	b.gw["w"].rows(b.row("gdocs", "a"))
	b.a.consentClick("w")
	if got := due(5); !slices.Equal(got, []string{"w"}) {
		t.Errorf("a watched link before the first round: %v", got)
	}

	for _, stop := range []func(*fakeGW){(*fakeGW).down, func(g *fakeGW) { g.mu.Lock(); g.drop = true; g.mu.Unlock() }} {
		b, r = opened(t)
		b.a.scheduleConsents(b.now())
		stop(b.gw["w"])
		b.a.pollConsent("w")
		if due := b.a.consentDue(b.now().Add(5 * time.Second)); !slices.Equal(due, []string{"w"}) {
			t.Errorf("not answering: due %v", due)
		}
		b.poll("w")
		removed(b, 0, "gone after no answer")

		b, r = opened(t)
		stop(b.gw["w"])
		b.a.pollConsent("w")
		b.poll("w", r)
		b.poll("w")
		removed(b, 1, "back with the link, then gone")
	}

	// A gateway that hangs delays no other, and is not asked twice at a time.
	b = newBench(t, "w", "v")
	polled := make(chan string, 10)
	b.a.afterPoll = func(ws string) { polled <- ws }
	b.gw["v"].rows(b.row("gdocs", "v"))
	entered, release := b.gw["w"].block()
	b.a.consentTick()
	<-entered
	if ws := <-polled; ws != "v" || len(b.a.consents["v"]) != 1 {
		t.Fatalf("first done %q", ws)
	}
	b.pass(30 * time.Second)
	b.a.consentTick()
	<-polled // v again; the skipped poll of w returns without the hook
	b.a.pollConsent("w")
	if b.gw["w"].count() != 1 {
		t.Errorf("w asked %d times at once", b.gw["w"].count())
	}
	close(release)
	if ws := <-polled; ws != "w" {
		t.Errorf("after the release: %q", ws)
	}
}

func TestConsentMessages(t *testing.T) {
	const endedTail = "External Gateway saw no sign-in. No link is open now; a link lives 10 minutes. If Google access still fails, run the program that needs it again: a new link then appears here."
	// held is a bench with one polled link of gdocs/prod per workspace.
	held := func(t *testing.T, workspaces ...string) (*bench, consentRow) {
		b := newBench(t, workspaces...)
		r := b.row("gdocs", "a")
		for _, ws := range workspaces {
			b.poll(ws, r)
		}
		return b, r
	}
	end := func(b *bench) {
		b.pass(11 * time.Minute)
		b.a.endExpired(b.now())
	}
	kind := func(b *bench, want, name string) {
		b.t.Helper()
		if m := b.msg("w"); m.Kind != want {
			b.t.Errorf("%s: message %+v, want %q", name, m, want)
		}
	}

	b, r := held(t, "w")
	at := r.ExpiresAt.Local().Format("15:04")
	end(b)
	if m := b.msg("w"); m.Kind != "ended" || m.Title != "The Google sign-in link for w: gdocs/prod ended" || m.Text != "It ended at "+at+" and "+endedTail {
		t.Fatalf("ended: %+v", m)
	}
	b.poll("w")
	kind(b, "ended", "an empty list after the end")
	b.poll("w", b.row("gdocs", "new"))
	kind(b, "", "a new link")

	b, _ = held(t, "w")
	b.a.consentClick("w") // opened
	b.pass(time.Minute)
	b.poll("w")
	kind(b, "", "gone after it was opened")

	b, _ = held(t, "w")
	b.pass(time.Minute)
	b.poll("w")
	kind(b, "", "gone early, not opened")

	b = newBench(t, "w")
	first := b.row("gdocs", "a")
	b.pass(time.Minute)
	second := b.row("gsheets", "b")
	b.poll("w", first, second)
	b.pass(9*time.Minute + 30*time.Second)
	b.a.endExpired(b.now())
	if m := b.msg("w"); m.Kind != "ended" || strings.Contains(m.Text, "No link is open now") || !strings.Contains(m.Text, "If Google access still fails") {
		t.Fatalf("one ended, one open: %+v", m)
	}
	b.poll("w", second)
	kind(b, "ended", "the older link stays")
	b.pass(time.Minute)
	b.a.endExpired(b.now())
	if m := b.msg("w"); m.Title != "The Google sign-in links for w: gdocs/prod and gsheets/prod ended" ||
		m.Text != "The last one ended at "+second.ExpiresAt.Local().Format("15:04")+" and "+endedTail {
		t.Fatalf("two ended: %+v", m)
	}

	b, _ = held(t, "w")
	b.gw["w"].answer(401, "")
	b.a.consentClick("w")
	if m := b.msg("w"); !strings.HasSuffix(m.Text, "You can still try the button above.") {
		t.Fatalf("fetch beside a link: %+v", m)
	}
	b.poll("w")
	kind(b, "none", "fetch then an empty answer")
	b, r = held(t, "w")
	b.gw["w"].answer(401, "")
	b.a.consentClick("w")
	b.poll("w", r)
	kind(b, "", "fetch then the same link")

	// No answer while a link is held: the message replaces its line.
	noAnswer := func(t *testing.T) (*bench, consentRow) {
		b, r := held(t, "w")
		stopService()
		b.gw["w"].down()
		b.a.pollConsent("w")
		if m := b.msg("w"); m.Title != "Google sign-in for w is not possible now" || len(b.links()) != 0 || !b.hasStart() {
			t.Fatalf("no answer: %+v links %v todos %+v", m, b.links(), b.a.todos())
		}
		return b, r
	}
	b, r = noAnswer(t)
	b.poll("w", r)
	kind(b, "", "back with the link")
	if !slices.Equal(b.links(), []string{"gdocs"}) {
		t.Errorf("back: links %v", b.links())
	}
	b, _ = noAnswer(t)
	b.poll("w")
	kind(b, "none", "back without it")

	b, _ = noAnswer(t)
	end(b)
	kind(b, "fetch", "the end passes meanwhile")
	b.poll("w")
	kind(b, "none", "after the end passed")

	b, r = noAnswer(t)
	b.a.dismissMessage("w")
	b.a.pollConsent("w")
	kind(b, "", "dismissed stays away")
	if len(b.links()) != 0 {
		t.Errorf("dismissed: links %v", b.links())
	}
	b.poll("w", r)
	b.gw["w"].down()
	b.a.pollConsent("w")
	kind(b, "fetch", "stops answering again")

	b = newBench(t, "w")
	r = b.row("gdocs", "a")
	other := b.row("gsheets", "b")
	b.poll("w", r, other)
	b.gw["w"].down()
	b.a.pollConsent("w")
	b.poll("w", other)
	kind(b, "", "back with one of two links")

	// An ended message is covered, and shows again.
	b, _ = held(t, "w")
	end(b)
	b.gw["w"].down()
	b.a.consentClick("w")
	kind(b, "fetch", "no answer over ended")
	b.poll("w")
	kind(b, "ended", "ended shown again")
	b.gw["w"].down()
	b.a.consentClick("w")
	b.a.dismissMessage("w")
	b.poll("w")
	kind(b, "", "dismissed with what it covered")

	b = newBench(t, "w")
	b.gw["w"].down()
	b.a.pollConsent("w")
	kind(b, "", "no answer with no link held")

	b, _ = held(t, "w")
	b.pass(11 * time.Minute)
	b.poll("w") // stored after the end, before a tick
	kind(b, "ended", "an answer before the tick")

	b, r = held(t, "w")
	b.rec.fail = errors.New("x")
	b.a.consentClick("w")
	kind(b, "open", "the browser fails")
	b.poll("w", r)
	kind(b, "open", "open stays with its link")
	end(b)
	kind(b, "ended", "open ends with its link")
	b.a.dismissMessage("w")
	kind(b, "", "dismissed")

	b, _ = held(t, "w", "v")
	b.gw["w"].answer(401, "")
	b.a.consentClick("w")
	b.pass(time.Minute)
	b.poll("v")
	kind(b, "fetch", "two workspaces")
	if m := b.msg("v"); m.Kind != "" || len(b.links()) != 1 {
		t.Errorf("two workspaces: %+v %v", m, b.links())
	}

	// The table of what happens to the held links (D10).
	for _, c := range []struct {
		name, message string
		shown, kept   bool
		set           func(b *bench)
	}{
		{"healthz fails", "fetch", false, true, func(b *bench) { b.gw["w"].down() }},
		{"no answer", "fetch", false, true, func(b *bench) { g := b.gw["w"]; g.mu.Lock(); g.drop = true; g.mu.Unlock() }},
		{"500", "", true, true, func(b *bench) { b.gw["w"].answer(500, "") }},
		{"401", "", true, true, func(b *bench) { b.gw["w"].answer(401, "") }},
		{"unreadable", "", true, true, func(b *bench) { b.gw["w"].answer(200, "?") }},
		{"no token", "", true, true, func(b *bench) { os.Remove(filepath.Join(b.a.buildDir, "agent-keys.txt")) }},
		{"config not readable", "", true, true, func(b *bench) { os.WriteFile(filepath.Join(b.a.buildDir, "config.w.yaml"), []byte("a: [\n"), 0600) }},
		{"404", "", false, false, func(b *bench) { b.gw["w"].answer(404, "") }},
		{"another status", "", false, false, func(b *bench) { b.gw["w"].answer(405, "") }},
		{"no OAuth env", "", false, false, func(b *bench) { b.config("w", "") }},
	} {
		b, _ := held(t, "w")
		b.a.consentClick("w")
		c.set(b)
		b.a.pollConsent("w")
		if (len(b.a.consents["w"]) == 1) != c.kept || (len(b.a.consentWatch["w"]) == 1) != c.kept || (len(b.links()) == 1) != c.shown {
			t.Errorf("%s: held %v watched %v links %v", c.name, b.a.consents["w"], b.a.consentWatch["w"], b.links())
		}
		kind(b, c.message, c.name)
		if len(b.rec.gone()) != 0 {
			t.Errorf("%s: removed %v", c.name, b.rec.gone())
		}
	}
}

func TestNotifySeparatesConsent(t *testing.T) {
	const signIn = "Sign in to Google for w"
	secret := func(name string) secretRow { return secretRow{Name: name} }
	for _, c := range []struct {
		name    string
		secrets []secretRow
		stopped bool
		title   string // of the problems' own notification
	}{
		{"sign-in alone", nil, false, ""},
		{"with one other problem", nil, true, "w: Gateway service egw-w is stopped"},
		{"with several", []secretRow{secret("a"), secret("b")}, true, "External Gateway: 3 new problems"},
	} {
		b := newBench(t, "w")
		if c.stopped {
			b.stopped("w")
			b.a.results["w"].Secrets = c.secrets
		}
		b.poll("w", b.row("gdocs", "a"))
		b.a.notifyNew()
		var titles []string
		for _, r := range b.rec.toasts() {
			titles = append(titles, r.spec.Title)
		}
		want := []string{signIn}
		if c.title != "" {
			want = append(want, c.title)
		}
		if !slices.Equal(titles, want) {
			t.Errorf("%s: %q, want %q", c.name, titles, want)
		}
	}

	// Off, then on with none shown before: the open link gives none, the next one does.
	b := newBench(t, "w")
	b.a.settings.Notify = false
	first := b.row("gdocs", "a")
	b.poll("w", first)
	b.a.redeployDone(nil)
	b.a.redeployDone(errors.New("boom"))
	if got := b.rec.toasts(); len(got) != 2 || got[0].spec.Body != "Re-deployed; the gateways were restarted" || got[1].spec.Body != "boom" {
		t.Fatalf("off: %+v", got)
	}
	b.rec.reset()
	b.a.settings.Notify = true
	b.poll("w", first)
	if n := len(b.rec.toasts()); n != 0 {
		t.Fatalf("the link held back raised %d", n)
	}
	b.pass(time.Minute)
	b.poll("w", first, b.row("gsheets", "b"))
	if n := len(b.rec.toasts()); n != 1 {
		t.Fatalf("the next new link raised %d", n)
	}

	// Off, then on after one was shown: none within the hour.
	b = newBench(t, "w")
	b.poll("w", b.row("gdocs", "a"))
	b.a.settings.Notify = false
	b.pass(15 * time.Minute)
	b.poll("w", b.row("gdocs", "b"))
	b.a.settings.Notify = true
	b.pass(15 * time.Minute)
	b.poll("w", b.row("gdocs", "c"))
	if n := len(b.rec.toasts()); n != 1 {
		t.Fatalf("raised %d, want only the first", n)
	}
}

func TestConsentAnswerAfterNoAnswer(t *testing.T) {
	answers := []struct {
		name string
		set  func(b *bench)
	}{
		{"401", func(b *bench) { b.gw["w"].answer(401, "") }},
		{"500", func(b *bench) { b.gw["w"].answer(500, "") }},
		{"unreadable", func(b *bench) { b.gw["w"].answer(200, "?") }},
		{"config", func(b *bench) {
			os.WriteFile(filepath.Join(b.a.buildDir, "config.w.yaml"), []byte("server: [\n"), 0600)
		}},
		{"no token", func(b *bench) {
			b.gw["w"].ok()
			os.Remove(filepath.Join(b.a.buildDir, "agent-keys.txt"))
		}},
	}
	for _, c := range answers {
		for _, covered := range []bool{false, true} {
			b := newBench(t, "w")
			b.poll("w", b.row("gdocs", "a"))
			if covered { // one link ended, another is held
				b.pass(9 * time.Minute)
				b.poll("w", b.a.consents["w"][0], b.row("gsheets", "b"))
				b.pass(2 * time.Minute)
				b.a.endExpired(b.now())
			}
			b.gw["w"].down()
			b.a.pollConsent("w")
			if b.msg("w").Title != "Google sign-in for w is not possible now" || len(b.links()) != 0 {
				t.Fatalf("%s: not down: %+v", c.name, b.msg("w"))
			}
			c.set(b)
			b.a.pollConsent("w")
			want := ""
			if covered {
				want = msgEnded
			}
			if m := b.msg("w"); m.Kind != want || len(b.links()) != 1 || strings.Contains(m.Text, "does not answer") {
				t.Errorf("%s covered %v: %+v links %v", c.name, covered, m, b.links())
			}
			b.pass(11 * time.Minute)
			b.a.endExpired(b.now())
			if m := b.msg("w"); m.Kind != msgEnded {
				t.Errorf("%s covered %v: after the expiry %+v", c.name, covered, m)
			}
		}
	}
	// The banner's button gets the answer too.
	b := newBench(t, "w")
	b.poll("w", b.row("gdocs", "a"))
	b.gw["w"].down()
	b.a.pollConsent("w")
	b.gw["w"].answer(500, "")
	if err := b.a.openConsent("w", "gdocs", "prod"); err != nil {
		t.Fatal(err)
	}
	if b.msg("w").Kind != "" || len(b.links()) != 1 {
		t.Errorf("button: %+v links %v", b.msg("w"), b.links())
	}
}

// A poll of one workspace that ends another's link tells the page and the tray.
func TestConsentChangedForAnotherWorkspace(t *testing.T) {
	b := newBench(t, "w", "v")
	b.poll("v", b.row("gdocs", "v"))
	b.poll("w")
	changes := 0
	b.a.onChange = func() { changes++ }
	b.pass(11 * time.Minute)
	b.a.pollConsent("w")
	if changes != 1 {
		t.Fatalf("changes %d", changes)
	}
}

func TestConsentTodosOpened(t *testing.T) {
	for name, open := range map[string]func(b *bench){
		"click":  func(b *bench) { b.a.consentClick("w") },
		"button": func(b *bench) { b.a.openConsent("w", "gdocs", "prod") },
	} {
		b := newBench(t, "w")
		b.poll("w", b.row("gdocs", "a"))
		if list := b.a.todos(); len(list) != 1 || list[0].Opened {
			t.Fatalf("%s before: %+v", name, list)
		}
		open(b)
		if list := b.a.todos(); len(list) != 1 || !list[0].Opened || !strings.HasPrefix(list[0].Detail, "Finish the sign-in") {
			t.Errorf("%s after: %+v", name, list)
		}
	}
}

func TestConsentClickLock(t *testing.T) {
	for name, act := range map[string]func(b *bench){
		"click":  func(b *bench) { b.a.consentClick("w") },
		"button": func(b *bench) { b.a.openConsent("w", "gdocs", "prod") },
	} {
		b := newBench(t, "w")
		b.gw["w"].rows(b.row("gdocs", "a"))
		changes := 0
		b.a.onChange = func() { changes++ }
		entered, release := b.gw["w"].block()
		done := make(chan struct{})
		go func() { act(b); close(done) }()
		<-entered
		// While it asks the gateway, no second click can run.
		if b.a.clickMu.TryLock() {
			b.a.clickMu.Unlock()
			t.Errorf("%s: not serialized", name)
		}
		close(release)
		<-done
		if changes != 1 {
			t.Errorf("%s: changed called %d times", name, changes)
		}
	}
}

func TestConsentOpenClearsMessage(t *testing.T) {
	for name, open := range map[string]func(b *bench){
		"click":  func(b *bench) { b.a.consentClick("w") },
		"button": func(b *bench) { b.a.openConsent("w", "gdocs", "prod") },
	} {
		b := newBench(t, "w")
		b.gw["w"].rows(b.row("gdocs", "a"))
		b.rec.fail = errors.New("x")
		open(b)
		if b.msg("w").Kind != msgOpen {
			t.Fatalf("%s: %+v", name, b.msg("w"))
		}
		b.rec.fail = nil
		open(b)
		if m := b.msg("w"); m.Kind != "" {
			t.Errorf("%s: kept %+v", name, m)
		}
	}
}

func TestConsentHTTP(t *testing.T) {
	b := newBench(t, "w")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	b.a.port, b.a.session = l.Addr().(*net.TCPAddr).Port, "real-session-0123456789"
	go b.a.serve(l)
	call := func(path, body string) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d%s", b.a.port, path), strings.NewReader(body))
		req.Header.Set("X-Session", b.a.session)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, data
	}
	type overview struct {
		Todos    []todo                   `json:"todos"`
		Messages map[string]signinMessage `json:"messages"`
	}
	get := func() (o overview) {
		t.Helper()
		code, data := call("/api/overview", "{}")
		if code != 200 || json.Unmarshal(data, &o) != nil {
			t.Fatalf("overview %d %s", code, data)
		}
		return o
	}
	b.poll("w", b.row("gdocs", "a"))
	if code, data := call("/api/oauth-consent/open", `{"ws":"w","site":"gdocs","env":"prod"}`); code != 200 ||
		!slices.Equal(b.rec.urls(), []string{"https://accounts.example/a"}) {
		t.Fatalf("open %d %s %v", code, data, b.rec.urls())
	}
	if code, data := call("/api/oauth-consent/open", `{"ws":"../w","site":"gdocs","env":"prod"}`); code != 400 || !strings.Contains(string(data), "invalid workspace") {
		t.Errorf("open invalid: %d %s", code, data)
	}
	if o := get(); len(o.Todos) != 1 || !o.Todos[0].Opened || o.Todos[0].Until == "" || len(o.Messages) != 0 {
		t.Fatalf("overview %+v", o)
	}
	b.pass(11 * time.Minute)
	if o := get(); len(o.Todos) != 0 || o.Messages["w"].Kind != msgEnded || o.Messages["w"].Title == "" || o.Messages["w"].Text == "" {
		t.Fatalf("overview after the end %+v", o)
	}
	if code, _ := call("/api/signin-message/dismiss", `{"ws":"../w"}`); code != 400 {
		t.Errorf("dismiss invalid: %d", code)
	}
	if code, _ := call("/api/signin-message/dismiss", `{"ws":"w"}`); code != 200 || len(get().Messages) != 0 {
		t.Errorf("dismiss: %d %+v", code, get().Messages)
	}
	b.a.consentClick("elsewhere")
	if code, _ := call("/api/signin-message/dismiss", `{"ws":""}`); code != 200 || len(get().Messages) != 0 {
		t.Errorf("dismiss unknown: %d %+v", code, get().Messages)
	}
}
