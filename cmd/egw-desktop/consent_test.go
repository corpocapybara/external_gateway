//go:build windows

package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/external_gateway/internal/config"
)

func TestConsentParse(t *testing.T) {
	body := []byte(`{"consents":[{"workspace":"w","site":"gdocs","env":"prod","consent_url":"https://accounts.example/auth?x=1","expires_at":"2026-12-12T10:10:00Z"}]}`)
	rows, res := parseConsents(200, body)
	if res != (fetchResult{}) || len(rows) != 1 || rows[0].Site != "gdocs" || rows[0].Env != "prod" || rows[0].ConsentURL != "https://accounts.example/auth?x=1" ||
		!rows[0].ExpiresAt.Equal(time.Date(2026, 12, 12, 10, 10, 0, 0, time.UTC)) {
		t.Fatalf("200 rows = %+v %+v", rows, res)
	}
	if rows, res := parseConsents(200, []byte(`{"consents":[]}`)); len(rows) != 0 || res != (fetchResult{}) {
		t.Fatalf("empty = %+v %+v", rows, res)
	}
	for _, c := range []struct {
		status int
		body   string
		want   fetchResult
	}{
		{404, "unknown admin endpoint\n", fetchResult{reason: reason404}},
		{405, "GET required", fetchResult{reason: reasonStatus, code: 405}},
		{500, "boom", fetchResult{reason: reasonStatus, code: 500}},
		{401, "unauthorized", fetchResult{reason: reason401}},
		{200, "not json", fetchResult{reason: reasonUnreadable}},
	} {
		if rows, res := parseConsents(c.status, []byte(c.body)); rows != nil || res != c.want {
			t.Errorf("status %d body %q = %+v %+v", c.status, c.body, rows, res)
		}
	}
}

func TestConsentGate(t *testing.T) {
	withJSON := &config.Config{Workspaces: map[string]config.Workspace{"w": {Sites: map[string]config.Site{
		"jira":  {Environments: map[string]config.Environment{"prod": {}}},
		"gdocs": {Environments: map[string]config.Environment{"prod": {OAuth: &config.OAuthRefreshConfig{ClientJSONRef: "secret://w/gjson"}}}},
	}}}}
	noJSON := &config.Config{Workspaces: map[string]config.Workspace{"w": {Sites: map[string]config.Site{
		"onedrive": {Environments: map[string]config.Environment{"prod": {OAuth: &config.OAuthRefreshConfig{TokenURL: "https://t"}}}},
	}}}}
	up := workspaceInfo{GatewayUp: true, AdminTokenOK: true}
	cases := []struct {
		name string
		cfg  *config.Config
		key  string
		in   workspaceInfo
		want string
	}{
		{"client json env", withJSON, "w", up, ""},
		{"no client json env", noJSON, "w", up, reasonNoOAuth},
		{"unknown workspace key", withJSON, "x", up, reasonNoOAuth},
		{"gateway down", withJSON, "w", workspaceInfo{AdminTokenOK: true}, reasonNoAnswer},
		{"admin token invalid", withJSON, "w", workspaceInfo{GatewayUp: true}, reasonToken},
		{"no config", nil, "w", up, reasonConfig},
	}
	for _, c := range cases {
		if got := consentGate(c.cfg, c.key, c.in); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestConsentTodos(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	exp := now.Add(8 * time.Minute)
	rows := []consentRow{
		{Site: "gdocs", Env: "prod", ConsentURL: "https://u1", ExpiresAt: exp},
		{Site: "gcal", Env: "test", ConsentURL: "https://u2", ExpiresAt: exp.Add(time.Minute)},
		{Site: "old", Env: "prod", ConsentURL: "https://u3", ExpiresAt: now},
	}
	got := consentTodos("acme", rows, now, map[string]bool{"https://u2": true})
	if len(got) != 2 {
		t.Fatalf("got %d items %+v, want 2 (expired row dropped)", len(got), got)
	}
	g := got[0]
	if g.Title != "Sign in to Google for acme: gdocs/prod" || g.Severity != "bad" || g.WS != "acme" || g.Notify || len(g.Sites) != 0 {
		t.Fatalf("item = %+v", g)
	}
	if g.Action != (todoAction{Kind: "google-signin", WS: "acme", Site: "gdocs", Env: "prod"}) {
		t.Fatalf("action = %+v", g.Action)
	}
	if g.Detail != "gdocs/prod does not work until you sign in. The link works until "+exp.Local().Format("15:04")+"." {
		t.Fatalf("detail = %q", g.Detail)
	}
	if g.Until != "2026-12-12T10:08:00Z" || g.Opened {
		t.Fatalf("until %q opened %v", g.Until, g.Opened)
	}
	if o := got[1]; !o.Opened || o.Until != "2026-12-12T10:09:00Z" || o.Notify ||
		o.Detail != "Finish the sign-in in your browser. The link works until "+exp.Add(time.Minute).Local().Format("15:04")+"." {
		t.Fatalf("opened item = %+v", o)
	}
	if g.Key != "acme/oauth-consent/gdocs/prod/2026-12-12T10:08:00Z" {
		t.Fatalf("key = %q", g.Key)
	}
	later := consentTodos("acme", []consentRow{{Site: "gdocs", Env: "prod", ExpiresAt: exp.Add(10 * time.Minute)}}, now, nil)
	if len(later) != 1 || later[0].Key == g.Key {
		t.Fatalf("a later consent must get a new key: %+v vs %q", later, g.Key)
	}
}

func TestConsentTodosFirstInWorkspace(t *testing.T) {
	build := t.TempDir()
	if err := os.WriteFile(filepath.Join(build, "config.w.yaml"), []byte("workspaces: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	row := consentRow{Site: "gdocs", Env: "prod", ConsentURL: "https://u", ExpiresAt: time.Now().Add(5 * time.Minute)}
	a := &app{buildDir: build, installDir: t.TempDir(), consents: map[string][]consentRow{"w": {row}},
		results: map[string]*wsResult{"w": {Info: workspaceInfo{Name: "w", Service: "egw-w", ServiceInstalled: true, ServiceState: "stopped",
			AdminConfigured: true, AdminTokenOK: true}}}}
	list := a.todos()
	if len(list) < 2 || list[0].Action.Kind != "google-signin" || list[1].Key != "w/service" {
		t.Fatalf("todos = %+v", list)
	}
	a.results = map[string]*wsResult{}
	if list := a.todos(); len(list) != 1 || list[0].Action.Kind != "google-signin" {
		t.Fatalf("without a check result: %+v", list)
	}
}

func TestConsentExplorerCmdLine(t *testing.T) {
	line, err := explorerCmdLine("https://accounts.google.com/o/oauth2/auth?a=1&scope=x,y")
	if err != nil || line != `explorer.exe "https://accounts.google.com/o/oauth2/auth?a=1&scope=x,y"` {
		t.Fatalf("line %q err %v", line, err)
	}
	for _, bad := range []string{`https://x/" /select,C:\`, "https://x/\r\n", "https://x/\r", "https://x/\n", `https://x/\`} {
		if _, err := explorerCmdLine(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestConsentOpen(t *testing.T) {
	const u = "https://accounts.example/"
	// held polls one link of gdocs/prod, then lets the gateway answer as set.
	held := func(t *testing.T) *bench {
		b := newBench(t, "w")
		b.poll("w", b.row("gdocs", "held"))
		return b
	}
	open := func(b *bench) error { return b.a.openConsent("w", "gdocs", "prod") }

	b := held(t)
	if err := open(b); err != nil || !slices.Equal(b.rec.urls(), []string{u + "held"}) {
		t.Fatalf("held: err %v opened %v", err, b.rec.urls())
	}
	for _, c := range [][3]string{{"w", "gsheets", "prod"}, {"w", "gdocs", "test"}, {"x", "gdocs", "prod"}} {
		if err := b.a.openConsent(c[0], c[1], c[2]); err == nil {
			t.Errorf("%v: no error", c)
		}
	}
	if len(b.rec.urls()) != 1 {
		t.Fatalf("unknown triples opened %v", b.rec.urls())
	}
	for _, bad := range []string{"file:///C:/Windows/System32/calc.exe", "calc:", "C:/Windows/notepad.exe", "http://accounts.example/auth", "https://"} {
		r := b.row("gdocs", "x")
		r.ConsentURL = bad
		b.gw["w"].rows(r)
		if err := open(b); err == nil || b.msg("w").Kind != "open" {
			t.Errorf("%q opened", bad)
		}
	}
	if len(b.rec.urls()) != 1 {
		t.Fatalf("non-https URLs reached openURL: %v", b.rec.urls())
	}
	b.gw["w"].rows(b.row("gdocs", "held"))
	b.rec.fail = errors.New("explorer failed")
	if err := open(b); err == nil || err.Error() != "explorer failed" || b.msg("w").Kind != "open" {
		t.Fatalf("open failure = %v, message %+v", err, b.msg("w"))
	}

	b = held(t)
	b.gw["w"].down()
	if err := open(b); err == nil || len(b.rec.urls()) != 0 || b.msg("w").Title != "Google sign-in for w is not possible now" {
		t.Fatalf("no answer: err %v opened %v message %+v", err, b.rec.urls(), b.msg("w"))
	}

	b = held(t)
	b.gw["w"].rows()
	if err := open(b); err == nil || len(b.rec.urls()) != 0 || b.msg("w").Kind != "none" {
		t.Fatalf("link gone: err %v opened %v message %+v", err, b.rec.urls(), b.msg("w"))
	}

	b = held(t)
	b.gw["w"].rows(b.row("gdocs", "newer"))
	if err := open(b); err != nil || !slices.Equal(b.rec.urls(), []string{u + "newer"}) {
		t.Fatalf("newer link: err %v opened %v", err, b.rec.urls())
	}

	b = held(t)
	b.gw["w"].rows(b.row("gsheets", "other"))
	if err := open(b); err == nil || len(b.rec.urls()) != 0 || b.msg("w").Kind != "" || !slices.Equal(b.links(), []string{"gsheets"}) {
		t.Fatalf("another site: err %v opened %v message %+v", err, b.rec.urls(), b.msg("w"))
	}

	b = held(t)
	b.gw["w"].answer(500, "boom")
	if err := open(b); err != nil || !slices.Equal(b.rec.urls(), []string{u + "held"}) {
		t.Fatalf("500: err %v opened %v", err, b.rec.urls())
	}
}

// pollConsents asks every workspace's gateway, one after the other.
func (a *app) pollConsents() {
	for _, ws := range a.workspaceNames() {
		a.pollConsent(ws)
	}
}

// TestConsentPoll drives pollConsents against a fake gateway on the config's port:
// rows held and onChange fired on a change, none on a repeat, dropped on a 404 and
// when the gate closes (EG0100 acceptance 4).
func TestConsentPoll(t *testing.T) {
	status := 200
	body := `{"consents":[{"workspace":"w","site":"gdocs","env":"prod","consent_url":"https://accounts.example/a","expires_at":"2099-01-01T00:00:00Z"}]}`
	var asked []string
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			return
		}
		asked = append(asked, r.URL.RequestURI()+" "+r.Header.Get("Authorization"))
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	defer gw.Close()
	port := gw.Listener.Addr().(*net.TCPAddr).Port
	build := t.TempDir()
	cfgText := func(oauth string) string {
		return fmt.Sprintf("server:\n  port: %d\nadmin_token_sha256: %s\nworkspaces:\n  w:\n    sites:\n      gdocs:\n        environments:\n          prod:\n"+
			"            base_url: https://docs.googleapis.com\n            auth:\n              type: bearer\n            secret_ref: secret://w/gdocs\n%s",
			port, sha256Hex("admintok"), oauth)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(build, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("config.w.yaml", cfgText("            oauth:\n              client_json_ref: secret://w/gjson\n              refresh_secret_ref: secret://w/gdocs-refresh\n"))
	write("agent-keys.txt", "--- Key : [W Admin] ---\n  Token: admintok\n")
	changes := 0
	a := &app{buildDir: build, installDir: t.TempDir(), dataDir: t.TempDir(), onChange: func() { changes++ }}

	a.pollConsents()
	if len(a.consents["w"]) != 1 || a.consents["w"][0].ConsentURL != "https://accounts.example/a" || changes != 1 {
		t.Fatalf("first poll: consents %+v changes %d asked %v", a.consents, changes, asked)
	}
	if len(asked) != 1 || asked[0] != "/admin/oauth/consents?workspace=w Bearer admintok" {
		t.Fatalf("gateway asked %v", asked)
	}
	a.pollConsents()
	if changes != 1 {
		t.Fatalf("an unchanged list fired onChange (%d)", changes)
	}
	status, body = 404, "unknown admin endpoint\n"
	a.pollConsents()
	if len(a.consents["w"]) != 0 || changes != 2 {
		t.Fatalf("older gateway: consents %+v changes %d", a.consents, changes)
	}
	status, body = 200, `{"consents":[{"site":"gdocs","env":"prod","consent_url":"https://accounts.example/b","expires_at":"2099-01-01T00:00:00Z"}]}`
	a.pollConsents()
	n := len(asked)
	write("config.w.yaml", cfgText("")) // no client_json_ref env: gate closed
	a.pollConsents()
	if len(a.consents["w"]) != 0 || len(asked) != n || changes != 4 {
		t.Fatalf("gate closed: consents %+v asked %d->%d changes %d", a.consents, n, len(asked), changes)
	}
}
