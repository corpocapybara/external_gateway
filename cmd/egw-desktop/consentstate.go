//go:build windows

// The sign-in links held per workspace, what happens to them, and the quiet hour
// (EG0131 D7, D10).

package main

import (
	"fmt"
	"sort"
	"time"
)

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
	ended := a.endExpiredLocked(now) // other workspaces' links too
	if click {
		a.consentSeq[ws]++
		delete(a.noAnswerDismissed, ws)
	}
	a.gatewayAnsweredLocked(ws, res.reason)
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
			a.messages[ws] = &signinMsg{kind: msgFetch, reason: res.reason, code: res.code, err: res.err}
		}
	case res.reason == reason404 || res.reason == reasonNoOAuth || (res.reason == reasonStatus && res.code < 500):
		a.dropLocked(ws)
	}
	e.changed = ended || before != a.consentViewLocked(ws)
	a.mu.Unlock()

	if raise {
		raiseToast(a.senderID(), a.signinSpec(ws, e.live))
	}
	if remove {
		removeToast(a.senderID(), ws)
	}
	return e
}

// gatewayAnsweredLocked ends "no answer" after an HTTP error answer, a missing
// token with the gateway up, or an unreadable workspace config: the links are
// shown again (the table of EG0131 D10).
// A valid answer does the same in storeRowsLocked.
func (a *app) gatewayAnsweredLocked(ws, reason string) {
	switch reason {
	case reasonToken, reason401, reason404, reasonStatus, reasonUnreadable, reasonConfig:
	default:
		return
	}
	delete(a.consentDown, ws)
	if m := a.messages[ws]; m.isNoAnswer() {
		a.setMessageLocked(ws, m.covered)
	}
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
	n := &signinMsg{kind: msgFetch, reason: reasonNoAnswer}
	if m != nil && m.kind == msgEnded {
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
	} else if m != nil && m.kind == msgOpen {
		delete(a.messages, ws)
	}
}
