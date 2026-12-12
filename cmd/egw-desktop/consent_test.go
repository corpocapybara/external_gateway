//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/external_gateway/internal/config"
)

func TestConsentParse(t *testing.T) {
	body := []byte(`{"consents":[{"workspace":"w","site":"gdocs","env":"prod","consent_url":"https://accounts.example/auth?x=1","expires_at":"2026-12-12T10:10:00Z"}]}`)
	rows := parseConsents(200, body)
	if len(rows) != 1 || rows[0].Site != "gdocs" || rows[0].Env != "prod" || rows[0].ConsentURL != "https://accounts.example/auth?x=1" ||
		!rows[0].ExpiresAt.Equal(time.Date(2026, 12, 12, 10, 10, 0, 0, time.UTC)) {
		t.Fatalf("200 rows = %+v", rows)
	}
	if rows := parseConsents(200, []byte(`{"consents":[]}`)); len(rows) != 0 {
		t.Fatalf("empty = %+v", rows)
	}
	for _, c := range []struct {
		status int
		body   string
	}{{404, "unknown admin endpoint\n"}, {405, "GET required"}, {500, "boom"}, {401, "unauthorized"}, {200, "not json"}} {
		if rows := parseConsents(c.status, []byte(c.body)); rows != nil {
			t.Errorf("status %d body %q = %+v, want nil", c.status, c.body, rows)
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
