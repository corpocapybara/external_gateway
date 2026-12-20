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
	"strings"
	"testing"
	"time"

	"github.com/external_gateway/internal/config"
)

func TestConsentParse(t *testing.T) {
	body := []byte(`{"consents":[{"workspace":"w","site":"gdocs","env":"prod","consent_url":"https://accounts.example/auth?x=1","expires_at":"2026-12-12T10:10:00Z"}],` +
		`"signin_needed":[{"workspace":"w","site":"gsheets","env":"prod","reason":"No Google refresh token is stored yet."}]}`)
	p := parseConsents(200, body)
	if p == nil {
		t.Fatal("nil")
	}
	rows := p.Consents
	if len(rows) != 1 || rows[0].Site != "gdocs" || rows[0].Env != "prod" || rows[0].ConsentURL != "https://accounts.example/auth?x=1" ||
		!rows[0].ExpiresAt.Equal(time.Date(2026, 12, 12, 10, 10, 0, 0, time.UTC)) {
		t.Fatalf("200 rows = %+v", rows)
	}
	if len(p.Signins) != 1 || p.Signins[0] != (signinRow{Site: "gsheets", Env: "prod", Reason: "No Google refresh token is stored yet."}) {
		t.Fatalf("signins = %+v", p.Signins)
	}
	// An older gateway: no signin_needed list.
	if p := parseConsents(200, []byte(`{"consents":[]}`)); p == nil || len(p.Consents) != 0 || len(p.Signins) != 0 {
		t.Fatalf("empty = %+v", p)
	}
	for _, c := range []struct {
		status int
		body   string
	}{{404, "unknown admin endpoint\n"}, {405, "GET required"}, {500, "boom"}, {401, "unauthorized"}, {200, "not json"}, {200, "{}"}} {
		if p := parseConsents(c.status, []byte(c.body)); p != nil {
			t.Errorf("status %d body %q = %+v, want nil", c.status, c.body, p)
		}
	}
}

func TestGoogleSecrets(t *testing.T) {
	cfg := &config.Config{Workspaces: map[string]config.Workspace{"w": {Sites: map[string]config.Site{
		"jira": {Environments: map[string]config.Environment{"prod": {SecretRef: "secret://w/jira"}}},
		"gdocs": {Environments: map[string]config.Environment{"prod": {SecretRef: "secret://w/gdocs",
			OAuth: &config.OAuthRefreshConfig{ClientJSONRef: "secret://w/gjson", RefreshSecretRef: "secret://w/gdocs-refresh"}}}},
	}}}}
	got := googleSecrets(cfg, "w")
	if len(got) != 2 || !got["gdocs"] || !got["gdocs-refresh"] {
		t.Fatalf("got %v", got)
	}
}

func TestSigninTodos(t *testing.T) {
	got := signinTodos("acme", []signinRow{{Site: "gdocs", Env: "prod", Reason: "Google refused the stored refresh token (revoked or expired)."}})
	if len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	g := got[0]
	if g.Title != "Sign in to Google: gdocs/prod" || g.Severity != "bad" || !g.Notify || g.Key != "acme/oauth-signin/gdocs/prod" ||
		g.Action != (todoAction{Kind: "google-signin", WS: "acme", Site: "gdocs", Env: "prod"}) || !strings.Contains(g.Detail, "refused") {
		t.Fatalf("item = %+v", g)
	}
}

// A missing Google token secret is not a "Fix secret" item once the gateway
// answers the consents endpoint; the sign-in item stands for it.
func TestTodosGoogleSecretMissing(t *testing.T) {
	build := t.TempDir()
	if err := os.WriteFile(filepath.Join(build, "config.w.yaml"), []byte("workspaces: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	res := &wsResult{Info: workspaceInfo{Name: "w", AdminConfigured: true, AdminTokenOK: true},
		Secrets: []secretRow{{Name: "gdocs-refresh", Role: "oauth-refresh"}, {Name: "jira", Role: "primary"}}}
	a := &app{buildDir: build, installDir: t.TempDir(), results: map[string]*wsResult{"w": res},
		signins:       map[string][]signinRow{"w": {{Site: "gdocs", Env: "prod", Reason: "No Google refresh token is stored yet."}}},
		googleSecrets: map[string]map[string]bool{"w": {"gdocs": true, "gdocs-refresh": true}}}
	var keys []string
	for _, td := range a.todos() {
		keys = append(keys, td.Key)
	}
	want := "w/oauth-signin/gdocs/prod w/secret/jira/missing"
	if strings.Join(keys, " ") != want {
		t.Fatalf("keys %v, want %s", keys, want)
	}
	a.googleSecrets = nil // older gateway: the plain secret item stays
	if n := len(a.todos()); n != 3 {
		t.Fatalf("without the endpoint: %d items", n)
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
		want bool
	}{
		{"client json env", withJSON, "w", up, true},
		{"no client json env", noJSON, "w", up, false},
		{"unknown workspace key", withJSON, "x", up, false},
		{"gateway down", withJSON, "w", workspaceInfo{AdminTokenOK: true}, false},
		{"admin token invalid", withJSON, "w", workspaceInfo{GatewayUp: true}, false},
		{"no config", nil, "w", up, false},
	}
	for _, c := range cases {
		if got := consentGate(c.cfg, c.key, c.in); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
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
	got := consentTodos("acme", rows, now)
	if len(got) != 2 {
		t.Fatalf("got %d items %+v, want 2 (expired row dropped)", len(got), got)
	}
	g := got[0]
	if g.Title != "Sign in to Google: gdocs/prod" || g.Severity != "bad" || g.WS != "acme" || !g.Notify || len(g.Sites) != 0 {
		t.Fatalf("item = %+v", g)
	}
	if g.Action != (todoAction{Kind: "google-signin", WS: "acme", Site: "gdocs", Env: "prod"}) {
		t.Fatalf("action = %+v", g.Action)
	}
	if !strings.Contains(g.Detail, "before "+exp.Local().Format("15:04")) || strings.Contains(g.Detail, "https://") {
		t.Fatalf("detail = %q", g.Detail)
	}
	if g.Key != "acme/oauth-consent/gdocs/prod/2026-12-12T10:08:00Z" {
		t.Fatalf("key = %q", g.Key)
	}
	later := consentTodos("acme", []consentRow{{Site: "gdocs", Env: "prod", ExpiresAt: exp.Add(10 * time.Minute)}}, now)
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
	var opened []string
	var fail error
	old := openURL
	openURL = func(u string) error { opened = append(opened, u); return fail }
	t.Cleanup(func() { openURL = old })
	a := &app{consents: map[string][]consentRow{"w": {{Site: "gdocs", Env: "prod", ConsentURL: "https://held"}}}}

	if err := a.openConsent("w", "gdocs", "prod"); err != nil || len(opened) != 1 || opened[0] != "https://held" {
		t.Fatalf("held: err %v opened %v", err, opened)
	}
	for _, c := range [][3]string{{"w", "gsheets", "prod"}, {"w", "gdocs", "test"}, {"x", "gdocs", "prod"}} {
		if err := a.openConsent(c[0], c[1], c[2]); err == nil {
			t.Errorf("%v: no error", c)
		}
	}
	if len(opened) != 1 {
		t.Fatalf("unknown triples opened %v", opened)
	}
	for _, bad := range []string{"file:///C:/Windows/System32/calc.exe", "calc:", "C:/Windows/notepad.exe", "http://accounts.example/auth", "https://"} {
		a.consents["w"] = []consentRow{{Site: "gdocs", Env: "prod", ConsentURL: bad}}
		if err := a.openConsent("w", "gdocs", "prod"); err == nil {
			t.Errorf("%q opened", bad)
		}
	}
	if len(opened) != 1 {
		t.Fatalf("non-https URLs reached openURL: %v", opened)
	}
	a.consents["w"] = []consentRow{{Site: "gdocs", Env: "prod", ConsentURL: "https://held"}}
	fail = errors.New("explorer failed")
	if err := a.openConsent("w", "gdocs", "prod"); err == nil || err.Error() != "explorer failed" {
		t.Fatalf("open failure = %v", err)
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
	if len(a.consents["w"]) != 0 || changes != 2 || !a.consentOutdated["w"] {
		t.Fatalf("older gateway: consents %+v changes %d outdated %v", a.consents, changes, a.consentOutdated)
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

// TestConsentStartFromDesktop: with no link held, Sign in to Google asks the
// gateway to start one (POST /admin/oauth/consents) and opens the answer.
func TestConsentStartFromDesktop(t *testing.T) {
	var opened []string
	old := openURL
	openURL = func(u string) error { opened = append(opened, u); return nil }
	t.Cleanup(func() { openURL = old })
	status, answer := 200, `{"workspace":"w","site":"gdocs","env":"prod","consent_url":"https://accounts.example/new","expires_at":"2099-01-01T00:00:00Z"}`
	var posted []string
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			return
		}
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			posted = append(posted, r.URL.Path+" "+string(b)+" "+r.Header.Get("Authorization"))
			w.WriteHeader(status)
			io.WriteString(w, answer)
			return
		}
		io.WriteString(w, `{"consents":[],"signin_needed":[]}`)
	}))
	defer gw.Close()
	port := gw.Listener.Addr().(*net.TCPAddr).Port
	build := t.TempDir()
	cfg := fmt.Sprintf("server:\n  port: %d\nadmin_token_sha256: %s\nworkspaces:\n  w:\n    sites:\n      gdocs:\n        environments:\n          prod:\n"+
		"            base_url: https://docs.googleapis.com\n            auth:\n              type: bearer\n            secret_ref: secret://w/gdocs\n"+
		"            oauth:\n              client_json_ref: secret://w/gjson\n              refresh_secret_ref: secret://w/gdocs-refresh\n",
		port, sha256Hex("admintok"))
	os.WriteFile(filepath.Join(build, "config.w.yaml"), []byte(cfg), 0600)
	os.WriteFile(filepath.Join(build, "agent-keys.txt"), []byte("--- Key : [W Admin] ---\n  Token: admintok\n"), 0600)
	a := &app{buildDir: build, installDir: t.TempDir(), dataDir: t.TempDir()}

	if err := a.openConsent("w", "gdocs", "prod"); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || opened[0] != "https://accounts.example/new" {
		t.Fatalf("opened %v", opened)
	}
	if len(posted) != 1 || posted[0] != `/admin/oauth/consents {"env":"prod","site":"gdocs","workspace":"w"} Bearer admintok` {
		t.Fatalf("posted %v", posted)
	}
	for _, c := range []struct {
		status int
		body   string
		want   string
	}{
		{404, "unknown admin endpoint\n", "deploy the new egw.exe"},
		{502, "Google sign-in needed but the client JSON is unusable", "client JSON is unusable"},
		{200, `{"consent_url":"file:///C:/x"}`, "not an https address"},
	} {
		status, answer = c.status, c.body
		if err := a.openConsent("w", "gdocs", "prod"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("status %d: err %v, want %q", c.status, err, c.want)
		}
	}
	if len(opened) != 1 {
		t.Fatalf("a failed start opened %v", opened)
	}
}
