//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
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

// consentLink is a link the app opened; its gateway is asked every 5 s (EG0131 D10).
type consentLink struct {
	expires  time.Time
	noAnswer bool // the gateway has not answered since this link was last listed
}

// quietEntry is what the quiet hour keeps per workspace in state.json (EG0131 D7).
type quietEntry struct {
	LatestExpiry time.Time `json:"latest_expiry"`
	Shown        bool      `json:"shown"`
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
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, fetchResult{reason: reason401}
	case http.StatusNotFound:
		return nil, fetchResult{reason: reason404}
	default:
		return nil, fetchResult{reason: reasonStatus, code: resp.StatusCode}
	}
	var out struct {
		Consents []consentRow `json:"consents"`
	}
	if json.Unmarshal(data, &out) != nil {
		return nil, fetchResult{reason: reasonUnreadable}
	}
	return out.Consents, fetchResult{}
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

// initConsentLocked makes the consent maps; a.mu is held.
func (a *app) initConsentLocked() {
	if a.consents == nil {
		a.consents = map[string][]consentRow{}
	}
	if a.consentDown == nil {
		a.consentDown = map[string]bool{}
	}
	if a.consentWatch == nil {
		a.consentWatch = map[string]map[string]*consentLink{}
	}
	if a.consentPolling == nil {
		a.consentPolling = map[string]bool{}
	}
	if a.consentSeq == nil {
		a.consentSeq = map[string]int{}
	}
	if a.messages == nil {
		a.messages = map[string]*signinMsg{}
	}
	if a.noAnswerDismissed == nil {
		a.noAnswerDismissed = map[string]bool{}
	}
	if a.quiet == nil {
		a.quiet = map[string]quietEntry{}
	}
}

// endExpired drops the held and watched links whose time is over and reports
// whether anything changed (EG0131 D10).
func (a *app) endExpired(now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.initConsentLocked()
	return a.endExpiredLocked(now)
}

func (a *app) endExpiredLocked(now time.Time) bool {
	changed := false
	for ws, rows := range a.consents {
		var live, ended []consentRow
		for _, r := range rows {
			if r.ExpiresAt.After(now) {
				live = append(live, r)
			} else {
				ended = append(ended, r)
			}
		}
		if len(ended) == 0 {
			continue
		}
		changed = true
		a.setRowsLocked(ws, live)
		if a.consentDown[ws] { // "no answer" stays instead
			continue
		}
		sort.SliceStable(ended, func(i, j int) bool { return ended[i].ExpiresAt.Before(ended[j].ExpiresAt) })
		for _, r := range ended {
			a.addEndedLocked(ws, r, live)
		}
	}
	for _, links := range a.consentWatch {
		for u, l := range links {
			if !l.expires.After(now) {
				delete(links, u)
				changed = true
			}
		}
	}
	return changed
}

func (a *app) setRowsLocked(ws string, rows []consentRow) {
	if len(rows) == 0 {
		delete(a.consents, ws)
		return
	}
	a.consents[ws] = rows
}

type consentEffect struct {
	live    []consentRow
	changed bool
	down    bool // "no answer" is newly set
}

// holdConsents stores a gateway's valid answer and decides about the notification
// (EG0131 D7). click is true when the owner asked. It returns the live rows.
func (a *app) holdConsents(ws string, rows []consentRow, now time.Time, click bool) []consentRow {
	return a.applyConsents(ws, rows, fetchResult{}, now, click, -1).live
}

// applyConsents applies the outcome of one request in one step under a.mu. A poll
// passes the counter it read before asking: a click's answer stored since wins.
func (a *app) applyConsents(ws string, rows []consentRow, res fetchResult, now time.Time, click bool, seq int) consentEffect {
	var e consentEffect
	raise, remove := false, false
	a.mu.Lock()
	a.initConsentLocked()
	if !click && seq >= 0 && a.consentSeq[ws] != seq {
		a.mu.Unlock()
		return e
	}
	before := a.consentViewLocked(ws)
	a.endExpiredLocked(now)
	if click {
		a.consentSeq[ws]++
		delete(a.noAnswerDismissed, ws)
	}
	switch {
	case res.reason == "":
		for _, r := range rows {
			if r.ExpiresAt.After(now) {
				e.live = append(e.live, r)
			}
		}
		remove = a.storeRowsLocked(ws, e.live)
		raise = a.quietLocked(ws, e.live, now, click)
	case res.reason == reasonNoAnswer:
		e.down = a.noAnswerLocked(ws, click)
	case click:
		if res.reason == reasonNoOAuth {
			a.noneLocked(ws)
		} else {
			a.messages[ws] = &signinMsg{kind: "fetch", reason: res.reason, code: res.code, err: res.err}
		}
	case res.reason == reason404 || res.reason == reasonNoOAuth || (res.reason == reasonStatus && res.code < 500):
		a.dropLocked(ws)
	}
	e.changed = before != a.consentViewLocked(ws)
	a.mu.Unlock()

	if raise {
		raiseToast(a.senderID(), a.signinSpec(ws, e.live))
	}
	if remove {
		removeToast(a.senderID(), ws)
	}
	return e
}

// consentViewLocked is what the page and the tray show of ws, to tell a change.
func (a *app) consentViewLocked(ws string) string {
	s := fmt.Sprint(a.consentDown[ws], len(a.consentWatch[ws]))
	for _, r := range a.consents[ws] {
		s += fmt.Sprint("|", r.Site, r.Env, r.ConsentURL, r.ExpiresAt.UnixNano())
	}
	if m := a.messages[ws]; m != nil {
		s += fmt.Sprint("#", m.kind, m.reason, m.code, len(m.links))
	}
	return s
}

// storeRowsLocked takes over a valid answer and reports whether the workspace's
// notification is to be removed (the table of EG0131 D10).
func (a *app) storeRowsLocked(ws string, live []consentRow) bool {
	listed := map[string]bool{}
	for _, r := range live {
		listed[r.ConsentURL] = true
	}
	signedIn := false
	for u, l := range a.consentWatch[ws] {
		if listed[u] {
			l.noAnswer = false
			continue
		}
		signedIn = signedIn || !l.noAnswer
		delete(a.consentWatch[ws], u)
	}
	a.setRowsLocked(ws, live)
	delete(a.consentDown, ws)
	delete(a.noAnswerDismissed, ws)
	a.answeredLocked(ws, listed)
	return signedIn && len(live) == 0
}

// quietLocked keeps the quiet hour of ws and says whether to notify (EG0131 D7).
func (a *app) quietLocked(ws string, live []consentRow, now time.Time, click bool) bool {
	if len(live) == 0 {
		return false
	}
	old, had := a.quiet[ws]
	q := old
	// An entry far ahead of now means the clock was set back: a link lives 10 min.
	if !had || !now.Before(q.LatestExpiry.Add(time.Hour)) || q.LatestExpiry.After(now.Add(15*time.Minute)) {
		q = quietEntry{}
	}
	latest := live[0].ExpiresAt
	for _, r := range live[1:] {
		if r.ExpiresAt.After(latest) {
			latest = r.ExpiresAt
		}
	}
	fresh := latest.After(q.LatestExpiry)
	if fresh {
		q.LatestExpiry = latest
	}
	raise := false
	switch {
	case click:
		q.Shown = true
	case !q.Shown && fresh && a.settings.Notify:
		q.Shown, raise = true, true
	}
	if !had || q.Shown != old.Shown || !q.LatestExpiry.Equal(old.LatestExpiry) {
		a.quiet[ws] = q
		a.saveState() // before the notification is raised
	}
	return raise
}

// noAnswerLocked records a gateway that does not answer and reports whether the
// message "no answer" is newly set. A poll sets it only while a link is held.
func (a *app) noAnswerLocked(ws string, click bool) bool {
	a.consentDown[ws] = true
	for _, l := range a.consentWatch[ws] {
		l.noAnswer = true
	}
	if !click && (len(a.consents[ws]) == 0 || a.noAnswerDismissed[ws]) {
		return false
	}
	m := a.messages[ws]
	if m.isNoAnswer() {
		return click
	}
	n := &signinMsg{kind: "fetch", reason: reasonNoAnswer}
	if m != nil && m.kind == "ended" {
		n.covered = m
	}
	a.messages[ws] = n
	return true
}

// dropLocked forgets the links of a gateway that cannot list any.
func (a *app) dropLocked(ws string) {
	delete(a.consents, ws)
	delete(a.consentWatch, ws)
	delete(a.consentDown, ws)
	delete(a.noAnswerDismissed, ws)
	if m := a.messages[ws]; m.isNoAnswer() {
		a.setMessageLocked(ws, m.covered)
	} else if m != nil && m.kind == "open" {
		delete(a.messages, ws)
	}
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

// pollConsents asks every workspace's gateway, one after the other.
func (a *app) pollConsents() {
	for _, ws := range a.workspaceNames() {
		a.pollConsent(ws)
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
		a.messages[""] = &signinMsg{kind: "fetch", reason: reasonUnknownWS}
		a.mu.Unlock()
		openUIFn(a)
		return
	}
	rows, res := a.fetchConsents(ws)
	e := a.applyConsents(ws, rows, res, a.clock(), true, -1)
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
		a.messages[ws] = &signinMsg{kind: "open", err: browserErr, site: r.Site, env: r.Env, url: r.ConsentURL}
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
	if m := a.messages[ws]; m != nil && m.kind != "ended" {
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
