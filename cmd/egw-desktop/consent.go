//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/external_gateway/internal/config"
)

// consentPollInterval is how often the desktop asks each gateway for pending
// Google consents (EG0100 D3): a consent lives 10 min, the full check runs every 30.
const consentPollInterval = 30 * time.Second

// consentRow is one pending consent from GET /admin/oauth/consents.
type consentRow struct {
	Workspace  string    `json:"workspace"`
	Site       string    `json:"site"`
	Env        string    `json:"env"`
	ConsentURL string    `json:"consent_url"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// openURL opens a consent URL in the browser; a test replaces it (EG0100 D5).
var openURL func(string) error = openUnelevated

// parseConsents reads the endpoint's answer: rows for a valid 200, nil for
// anything else (an older gateway answers 404 "unknown admin endpoint").
func parseConsents(status int, body []byte) []consentRow {
	if status != http.StatusOK {
		return nil
	}
	var out struct {
		Consents []consentRow `json:"consents"`
	}
	if json.Unmarshal(body, &out) != nil {
		return nil
	}
	return out.Consents
}

// consentGate reports whether workspace key may have pending consents worth
// polling: some env uses oauth.client_json_ref, and the gateway is up with a
// valid admin token.
func consentGate(cfg *config.Config, key string, in workspaceInfo) bool {
	if cfg == nil || !in.GatewayUp || !in.AdminTokenOK {
		return false
	}
	ws, ok := cfg.Workspaces[key]
	if !ok {
		return false
	}
	for _, site := range ws.Sites {
		for _, env := range site.Environments {
			if env.OAuth != nil && env.OAuth.ClientJSONRef != "" {
				return true
			}
		}
	}
	return false
}

// consentTodos builds one To-do item per row still ahead of now (EG0100 D4).
func consentTodos(ws string, rows []consentRow, now time.Time) []todo {
	var out []todo
	for _, r := range rows {
		if !r.ExpiresAt.After(now) {
			continue
		}
		out = append(out, todo{
			Key:      ws + "/oauth-consent/" + r.Site + "/" + r.Env + "/" + r.ExpiresAt.UTC().Format(time.RFC3339),
			WS:       ws,
			Severity: "bad",
			Notify:   true,
			Title:    "Sign in to Google: " + r.Site + "/" + r.Env,
			Detail: "An agent is waiting for your Google sign-in. Open External Gateway > To-do and click Sign in to Google before " +
				r.ExpiresAt.Local().Format("15:04") + ".",
			Action: todoAction{Kind: "google-signin", WS: ws, Site: r.Site, Env: r.Env},
		})
	}
	return out
}

func sameConsents(a, b []consentRow) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Site != b[i].Site || a[i].Env != b[i].Env || a[i].ConsentURL != b[i].ConsentURL || !a[i].ExpiresAt.Equal(b[i].ExpiresAt) {
			return false
		}
	}
	return true
}

func (a *app) consentLoop() {
	time.Sleep(15 * time.Second)
	for {
		a.pollConsents()
		time.Sleep(consentPollInterval)
	}
}

// pollConsents refreshes the held consents of every workspace; one poll at a time.
func (a *app) pollConsents() {
	a.mu.Lock()
	if a.consentPolling {
		a.mu.Unlock()
		return
	}
	a.consentPolling = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.consentPolling = false
		a.mu.Unlock()
	}()

	changed := false
	for _, ws := range a.workspaceNames() {
		var rows []consentRow
		if in, cfg, err := a.info(ws); err == nil {
			key := workspaceKey(ws, cfg)
			if consentGate(cfg, key, in) {
				if status, body, err := a.gateway(ws, "GET", "/admin/oauth/consents?workspace="+key, nil); err == nil {
					rows = parseConsents(status, body)
				}
			}
		}
		a.mu.Lock()
		if !sameConsents(a.consents[ws], rows) {
			if a.consents == nil {
				a.consents = map[string][]consentRow{}
			}
			a.consents[ws] = rows
			changed = true
		}
		a.mu.Unlock()
	}
	if changed {
		a.changed()
		a.notifyNew()
	}
}

// openConsent opens the URL held for ws/site/env; the page never sends a URL.
func (a *app) openConsent(ws, site, env string) error {
	a.mu.Lock()
	u := ""
	for _, r := range a.consents[ws] {
		if r.Site == site && r.Env == env {
			u = r.ConsentURL
			break
		}
	}
	a.mu.Unlock()
	if u == "" {
		return fmt.Errorf("no pending Google sign-in for %s %s/%s", ws, site, env)
	}
	// Explorer runs whatever it is handed: only an https web address goes there.
	if p, err := url.Parse(u); err != nil || p.Scheme != "https" || p.Host == "" {
		return fmt.Errorf("the gateway's sign-in link for %s %s/%s is not an https address", ws, site, env)
	}
	return openURL(u)
}

func (a *app) apiConsentOpen(r *http.Request) (interface{}, error) {
	var req struct {
		WS   string `json:"ws"`
		Site string `json:"site"`
		Env  string `json:"env"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if err := a.openConsent(req.WS, req.Site, req.Env); err != nil {
		return nil, err
	}
	return ok(), nil
}
