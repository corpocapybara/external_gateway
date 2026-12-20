//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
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

// signinRow is one client-JSON env that needs a Google sign-in while no consent
// is pending for it (no refresh token stored, or Google refused it); the gateway
// lists them as signin_needed beside the consents.
type signinRow struct {
	Site   string `json:"site"`
	Env    string `json:"env"`
	Reason string `json:"reason"`
}

// consentPoll is one workspace's answer from GET /admin/oauth/consents.
type consentPoll struct {
	Consents []consentRow `json:"consents"`
	Signins  []signinRow  `json:"signin_needed"`
}

// openURL opens a consent URL in the browser; a test replaces it (EG0100 D5).
var openURL func(string) error = openUnelevated

// parseConsents reads the endpoint's answer: the lists for a valid 200, nil for
// anything else (an older gateway answers 404 "unknown admin endpoint"; one
// before the sign-in list leaves Signins empty).
func parseConsents(status int, body []byte) *consentPoll {
	if status != http.StatusOK {
		return nil
	}
	var out consentPoll
	if json.Unmarshal(body, &out) != nil || out.Consents == nil {
		return nil
	}
	return &out
}

// googleSecrets names the access and refresh secrets of workspace key's
// client-JSON envs: the sign-in stores them, so a missing one is a sign-in,
// not a value to paste.
func googleSecrets(cfg *config.Config, key string) map[string]bool {
	out := map[string]bool{}
	if cfg == nil {
		return out
	}
	for _, site := range cfg.Workspaces[key].Sites {
		for _, env := range site.Environments {
			if env.OAuth == nil || env.OAuth.ClientJSONRef == "" {
				continue
			}
			for _, ref := range []string{env.SecretRef, env.OAuth.RefreshSecretRef} {
				if i := strings.LastIndex(ref, "/"); i >= 0 && strings.HasPrefix(ref, "secret://") {
					out[ref[i+1:]] = true
				}
			}
		}
	}
	return out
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

// signinTodos builds one To-do item per env that needs a sign-in with no link
// pending; its button asks the gateway for a fresh link and opens it.
func signinTodos(ws string, rows []signinRow) []todo {
	var out []todo
	for _, r := range rows {
		out = append(out, todo{
			Key:      ws + "/oauth-signin/" + r.Site + "/" + r.Env,
			WS:       ws,
			Severity: "bad",
			Notify:   true,
			Title:    "Sign in to Google: " + r.Site + "/" + r.Env,
			Detail:   strings.TrimSpace(r.Reason + " Google operations fail until you sign in."),
			Action:   todoAction{Kind: "google-signin", WS: ws, Site: r.Site, Env: r.Env},
		})
	}
	return out
}

func sameSignins(a, b []signinRow) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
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
		var poll *consentPoll
		outdated := false
		var google map[string]bool
		if in, cfg, err := a.info(ws); err == nil {
			key := workspaceKey(ws, cfg)
			if consentGate(cfg, key, in) {
				if status, body, err := a.gateway(ws, "GET", "/admin/oauth/consents?workspace="+key, nil); err == nil {
					poll = parseConsents(status, body)
					outdated = status == http.StatusNotFound
					if poll != nil {
						google = googleSecrets(cfg, key)
					}
				}
			}
		}
		if poll == nil {
			poll = &consentPoll{}
		}
		a.mu.Lock()
		if a.consents == nil {
			a.consents = map[string][]consentRow{}
			a.signins = map[string][]signinRow{}
			a.consentOutdated = map[string]bool{}
			a.googleSecrets = map[string]map[string]bool{}
		}
		if !sameConsents(a.consents[ws], poll.Consents) || !sameSignins(a.signins[ws], poll.Signins) || a.consentOutdated[ws] != outdated {
			a.consents[ws] = poll.Consents
			a.signins[ws] = poll.Signins
			a.consentOutdated[ws] = outdated
			changed = true
		}
		a.googleSecrets[ws] = google
		a.mu.Unlock()
	}
	if changed {
		a.changed()
		a.notifyNew()
	}
}

// openConsent opens the URL held for ws/site/env; the page never sends a URL.
// With none held (the env needs a sign-in, or the link was used or expired) it
// asks the gateway to start one, so the owner never waits for an agent call.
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
		var err error
		if u, err = a.startConsent(ws, site, env); err != nil {
			return err
		}
		go a.pollConsents()
	}
	// Explorer runs whatever it is handed: only an https web address goes there.
	if p, err := url.Parse(u); err != nil || p.Scheme != "https" || p.Host == "" {
		return fmt.Errorf("the gateway's sign-in link for %s %s/%s is not an https address", ws, site, env)
	}
	return openURL(u)
}

// startConsent asks ws's gateway for a sign-in link of site/env (POST
// /admin/oauth/consents).
func (a *app) startConsent(ws, site, env string) (string, error) {
	_, cfg, err := a.info(ws)
	if err != nil {
		return "", err
	}
	status, body, err := a.gateway(ws, "POST", "/admin/oauth/consents",
		map[string]string{"workspace": workspaceKey(ws, cfg), "site": site, "env": env})
	if err != nil {
		return "", err
	}
	switch {
	case status == http.StatusOK:
	case status == http.StatusNotFound && strings.Contains(string(body), "unknown admin endpoint"),
		status == http.StatusMethodNotAllowed:
		return "", fmt.Errorf("the running gateway for %s cannot start a Google sign-in: deploy the new egw.exe, or run a Google operation and use the link it returns", ws)
	default:
		return "", fmt.Errorf("Google sign-in for %s %s/%s could not start (HTTP %d): %s", ws, site, env, status, strings.TrimSpace(string(body)))
	}
	var c consentRow
	if json.Unmarshal(body, &c) != nil || c.ConsentURL == "" {
		return "", fmt.Errorf("the gateway gave no sign-in link for %s %s/%s", ws, site, env)
	}
	return c.ConsentURL, nil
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
