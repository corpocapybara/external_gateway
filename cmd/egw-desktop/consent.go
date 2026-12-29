//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/external_gateway/internal/config"
)

const (
	// consentPollInterval is how often the desktop asks each gateway for pending
	// Google consents (EG0100 D3): a consent lives 10 min, the full check runs every 30.
	consentPollInterval = 30 * time.Second
	// consentTickInterval is how often ended links are dropped and the gateways of
	// opened links are asked (EG0131 D10).
	consentTickInterval = 5 * time.Second
	consentFirstPoll    = 15 * time.Second
	consentTimeout      = 10 * time.Second
)

// consentRow is one pending consent from GET /admin/oauth/consents.
type consentRow struct {
	Workspace  string    `json:"workspace"`
	Site       string    `json:"site"`
	Env        string    `json:"env"`
	ConsentURL string    `json:"consent_url"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// Why a gateway gave no list; an empty reason is a valid answer.
const (
	reasonNoAnswer   = "noanswer"
	reasonToken      = "token"
	reason401        = "401"
	reason404        = "404"
	reasonStatus     = "status"
	reasonUnreadable = "unreadable"
	reasonConfig     = "config"
	reasonNoOAuth    = "nooauth"
	reasonUnknownWS  = "unknown" // messages only
)

type fetchResult struct {
	reason string
	code   int    // reasonStatus
	err    string // reasonConfig
}

// openURL opens a consent URL in the browser; a test replaces it (EG0100 D5).
var openURL func(string) error = openUnelevated

// openUIFn shows the app's window; a test replaces it.
var openUIFn = func(a *app) { a.openUI() }

// parseConsents reads the endpoint's answer: the rows, or why there are none (an
// older gateway answers 404 "unknown admin endpoint").
func parseConsents(status int, body []byte) ([]consentRow, fetchResult) {
	switch status {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, fetchResult{reason: reason401}
	case http.StatusNotFound:
		return nil, fetchResult{reason: reason404}
	default:
		return nil, fetchResult{reason: reasonStatus, code: status}
	}
	var out struct {
		Consents []consentRow `json:"consents"`
	}
	if json.Unmarshal(body, &out) != nil {
		return nil, fetchResult{reason: reasonUnreadable}
	}
	return out.Consents, fetchResult{}
}

// consentGate says why workspace key cannot be asked for pending consents, or ""
// when it can: some env uses oauth.client_json_ref, and the gateway is up with a
// valid admin token.
func consentGate(cfg *config.Config, key string, in workspaceInfo) string {
	if cfg == nil {
		return reasonConfig
	}
	oauth := false
	for _, site := range cfg.Workspaces[key].Sites {
		for _, env := range site.Environments {
			oauth = oauth || (env.OAuth != nil && env.OAuth.ClientJSONRef != "")
		}
	}
	switch {
	case !oauth:
		return reasonNoOAuth
	case !in.GatewayUp:
		return reasonNoAnswer
	case !in.AdminTokenOK:
		return reasonToken
	}
	return ""
}

// fetchConsents asks ws's gateway for its pending consents.
func (a *app) fetchConsents(ws string) ([]consentRow, fetchResult) {
	in, cfg, err := a.info(ws)
	if err != nil {
		return nil, fetchResult{reason: reasonConfig, err: err.Error()}
	}
	key := workspaceKey(ws, cfg)
	if r := consentGate(cfg, key, in); r != "" {
		return nil, fetchResult{reason: r}
	}
	token, _ := a.adminToken(ws)
	req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/admin/oauth/consents?workspace=%s", in.Port, url.QueryEscape(key)), nil)
	if err != nil {
		return nil, fetchResult{reason: reasonConfig, err: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	c := http.Client{Timeout: consentTimeout}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fetchResult{reason: reasonNoAnswer}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fetchResult{reason: reasonNoAnswer}
	}
	return parseConsents(resp.StatusCode, data)
}

// consentTodos builds one To-do item per row still ahead of now (EG0100 D4); the
// page draws them in the banner. opened holds the addresses the app opened.
func consentTodos(ws string, rows []consentRow, now time.Time, opened map[string]bool) []todo {
	var out []todo
	for _, r := range rows {
		if !r.ExpiresAt.After(now) {
			continue
		}
		until := r.ExpiresAt.Local().Format("15:04")
		detail := r.Site + "/" + r.Env + " does not work until you sign in. The link works until " + until + "."
		if opened[r.ConsentURL] {
			detail = "Finish the sign-in in your browser. The link works until " + until + "."
		}
		out = append(out, todo{
			Key:      ws + "/oauth-consent/" + r.Site + "/" + r.Env + "/" + r.ExpiresAt.UTC().Format(time.RFC3339),
			WS:       ws,
			Severity: "bad",
			Title:    "Sign in to Google for " + ws + ": " + r.Site + "/" + r.Env,
			Detail:   detail,
			Until:    r.ExpiresAt.UTC().Format(time.RFC3339),
			Opened:   opened[r.ConsentURL],
			Action:   todoAction{Kind: "google-signin", WS: ws, Site: r.Site, Env: r.Env},
		})
	}
	return out
}

func (a *app) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// scheduleConsents sets the first full round.
func (a *app) scheduleConsents(now time.Time) {
	a.mu.Lock()
	a.consentNext = now.Add(consentFirstPoll)
	a.mu.Unlock()
}

// consentDue gives the workspaces to ask at this tick: those with an opened link,
// and all of them every 30 s.
func (a *app) consentDue(now time.Time) []string {
	names := a.workspaceNames()
	a.mu.Lock()
	defer a.mu.Unlock()
	if !now.Before(a.consentNext) {
		a.consentNext = a.consentNext.Add(consentPollInterval)
		if !a.consentNext.After(now) {
			a.consentNext = now.Add(consentPollInterval)
		}
		return names
	}
	return slices.DeleteFunc(names, func(ws string) bool { return len(a.consentWatch[ws]) == 0 })
}

func (a *app) consentTick() {
	now := a.clock()
	if a.endExpired(now) {
		a.changed()
	}
	for _, ws := range a.consentDue(now) {
		go a.pollConsent(ws)
	}
}

func (a *app) consentLoop() {
	a.scheduleConsents(a.clock())
	for range time.Tick(consentTickInterval) {
		a.consentTick()
	}
}

// pollConsent refreshes the held consents of ws; one poll of a workspace at a time.
func (a *app) pollConsent(ws string) {
	a.mu.Lock()
	a.initConsentLocked()
	if a.consentPolling[ws] {
		a.mu.Unlock()
		return
	}
	a.consentPolling[ws] = true
	seq := a.consentSeq[ws]
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.consentPolling[ws] = false
		a.mu.Unlock()
		if a.afterPoll != nil {
			a.afterPoll(ws)
		}
	}()

	rows, res := a.fetchConsents(ws)
	e := a.applyConsents(ws, rows, res, a.clock(), false, seq)
	if e.changed {
		a.changed()
	}
	if e.down {
		a.refreshForNoAnswer(ws)
	}
}

// refreshForNoAnswer checks ws at once, so that To-do offers to start a stopped
// service. A gateway that hangs holds the status request far longer than a click
// can wait, so after consentTimeout the check goes on by itself.
func (a *app) refreshForNoAnswer(ws string) {
	done := make(chan struct{})
	go func() {
		a.refresh(ws, false)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(consentTimeout):
	}
}

// consentClick is what a click on the notification does (EG0131 D5).
func (a *app) consentClick(ws string) {
	a.clickMu.Lock()
	defer a.clickMu.Unlock()
	defer a.changed()
	if !slices.Contains(a.workspaceNames(), ws) {
		a.mu.Lock()
		a.initConsentLocked()
		a.messages[unknownWSKey] = &signinMsg{kind: msgFetch, reason: reasonUnknownWS}
		a.mu.Unlock()
		openUIFn(a)
		return
	}
	rows, res := a.fetchConsents(ws)
	var e consentEffect
	if res.reason == "" {
		e.live = a.holdConsents(ws, rows, a.clock(), true)
	} else {
		e = a.applyConsents(ws, nil, res, a.clock(), true, -1)
	}
	switch {
	case e.down:
		a.refreshForNoAnswer(ws)
	case res.reason != "":
	case len(e.live) == 1:
		if a.openConsentURL(ws, e.live[0]) == nil {
			return
		}
	case len(e.live) == 0:
		a.mu.Lock()
		a.noneLocked(ws)
		a.mu.Unlock()
	}
	openUIFn(a)
}

// openConsentURL opens a link with the address the gateway gave.
func (a *app) openConsentURL(ws string, r consentRow) error {
	failed := func(browserErr string, err error) error {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.initConsentLocked()
		a.messages[ws] = &signinMsg{kind: msgOpen, err: browserErr, site: r.Site, env: r.Env, url: r.ConsentURL}
		return err
	}
	// Explorer runs whatever it is handed: only an https web address goes there.
	if p, err := url.Parse(r.ConsentURL); err != nil || p.Scheme != "https" || p.Host == "" {
		return failed("", fmt.Errorf("the gateway's sign-in link for %s %s/%s is not an https address", ws, r.Site, r.Env))
	}
	if err := openURL(r.ConsentURL); err != nil {
		return failed(err.Error(), err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.initConsentLocked()
	if a.consentWatch[ws] == nil {
		a.consentWatch[ws] = map[string]*consentLink{}
	}
	a.consentWatch[ws][r.ConsentURL] = &consentLink{expires: r.ExpiresAt}
	if m := a.messages[ws]; m != nil && m.kind != msgEnded {
		a.setMessageLocked(ws, m.covered)
	}
	return nil
}

func findConsent(rows []consentRow, site, env string) (consentRow, bool) {
	for _, r := range rows {
		if r.Site == site && r.Env == env {
			return r, true
		}
	}
	return consentRow{}, false
}

// openConsent is the banner's button: it asks the gateway first, then opens the
// link of ws/site/env; the page never sends a URL.
func (a *app) openConsent(ws, site, env string) error {
	a.clickMu.Lock()
	defer a.clickMu.Unlock()
	defer a.changed()
	rows, res := a.fetchConsents(ws)
	now := a.clock()
	switch res.reason {
	case "":
		rows = a.holdConsents(ws, rows, now, true)
	case reasonNoAnswer:
		if a.applyConsents(ws, nil, res, now, true, -1).down {
			a.refreshForNoAnswer(ws)
		}
		return fmt.Errorf("the gateway egw-%s does not answer", ws)
	default: // the held link opens
		a.endExpired(now)
		a.mu.Lock()
		a.initConsentLocked()
		a.gatewayAnsweredLocked(ws, res.reason)
		rows = slices.Clone(a.consents[ws])
		a.mu.Unlock()
	}
	r, found := findConsent(rows, site, env)
	if !found {
		if res.reason == "" && len(rows) == 0 {
			a.mu.Lock()
			a.noneLocked(ws)
			a.mu.Unlock()
		}
		return fmt.Errorf("no pending Google sign-in for %s %s/%s", ws, site, env)
	}
	return a.openConsentURL(ws, r)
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
	if !validName.MatchString(req.WS) {
		return nil, fmt.Errorf("invalid workspace")
	}
	if err := a.openConsent(req.WS, req.Site, req.Env); err != nil {
		return nil, err
	}
	return ok(), nil
}

// apiConsentClick takes a click forwarded by another process (EG0131 D4). It
// answers at once: a slow gateway must not look like a dead app.
func (a *app) apiConsentClick(r *http.Request) (interface{}, error) {
	var req struct {
		WS string `json:"ws"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if !validName.MatchString(req.WS) {
		return nil, fmt.Errorf("invalid workspace")
	}
	go a.consentClick(req.WS)
	return ok(), nil
}
