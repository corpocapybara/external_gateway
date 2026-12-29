//go:build windows

package main

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The kinds of a banner message.
const (
	msgEnded = "ended"
	msgOpen  = "open"
	msgNone  = "none"
	msgFetch = "fetch"
)

// unknownWSKey holds the message for a workspace the app does not have.
const unknownWSKey = ""

// signinMessage is one message of the banner, as the page gets it (EG0131 D6).
type signinMessage struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Text  string `json:"text"`
}

type endedLink struct {
	site, env string
	at        time.Time
}

// signinMsg is the held message of a workspace. The text is built when read,
// since some sentences depend on whether a link is shown then.
type signinMsg struct {
	kind   string // ended, open, none, fetch
	reason string // fetch
	code   int    // fetch: the status
	err    string // fetch: the config error; open: the browser error, "" for a bad address

	site, env, url string // open

	links   []endedLink     // ended
	older   map[string]bool // ended: the links that were open beside them
	covered *signinMsg      // "no answer": the ended message it stands over
}

func (m *signinMsg) isNoAnswer() bool {
	return m != nil && m.kind == msgFetch && m.reason == reasonNoAnswer
}

func (a *app) setMessageLocked(ws string, m *signinMsg) {
	if m == nil {
		delete(a.messages, ws)
		return
	}
	a.messages[ws] = m
}

func (a *app) addEndedLocked(ws string, r consentRow, others []consentRow) {
	m := a.messages[ws]
	if m == nil || m.kind != msgEnded {
		m = &signinMsg{kind: msgEnded}
		a.messages[ws] = m
	}
	m.links = append(m.links, endedLink{r.Site, r.Env, r.ExpiresAt})
	m.older = map[string]bool{}
	for _, o := range others {
		m.older[o.ConsentURL] = true
	}
}

// noneLocked says that no sign-in is open; an ended message says more and stays.
func (a *app) noneLocked(ws string) {
	if m := a.messages[ws]; m == nil || m.kind != msgEnded {
		a.messages[ws] = &signinMsg{kind: msgNone}
	}
}

// answeredLocked ends what a valid answer ends; listed holds its live links.
func (a *app) answeredLocked(ws string, listed map[string]bool) {
	m := a.messages[ws]
	switch {
	case m == nil:
	case m.kind == msgOpen:
		if !listed[m.url] {
			delete(a.messages, ws)
		}
	case len(listed) == 0:
		if m.kind != msgFetch {
			return
		}
		if m.covered != nil {
			a.messages[ws] = m.covered
		} else {
			a.messages[ws] = &signinMsg{kind: msgNone}
		}
	default:
		if m.kind == msgFetch {
			m = m.covered
		}
		if m != nil && m.kind != msgEnded {
			m = nil
		}
		if m != nil {
			for u := range listed {
				if !m.older[u] { // a new link came
					m = nil
					break
				}
			}
		}
		a.setMessageLocked(ws, m)
	}
}

func andList(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// buildMessage words the message of ws; open and shown say whether another link
// is open and whether one is shown with its button.
func buildMessage(ws string, m *signinMsg, open, shown bool) signinMessage {
	out := signinMessage{Kind: m.kind}
	const again = "run the program that needs it again: a new link then appears here."
	switch m.kind {
	case msgEnded:
		var names []string
		var last time.Time
		for _, l := range m.links {
			names = append(names, l.site+"/"+l.env)
			if l.at.After(last) {
				last = l.at
			}
		}
		noun, lead := "link", "It ended at "
		if len(names) > 1 {
			noun, lead = "links", "The last one ended at "
		}
		out.Title = "The Google sign-in " + noun + " for " + ws + ": " + andList(names) + " ended"
		out.Text = lead + last.Local().Format("15:04") + " and External Gateway saw no sign-in. "
		if !open {
			out.Text += "No link is open now; a link lives 10 minutes. "
		}
		out.Text += "If Google access still fails, " + again
	case msgNone:
		out.Title = "No Google sign-in is open for " + ws
		out.Text = "A sign-in link lives 10 minutes. This one has ended or was already used, or the gateway was restarted. If Google access still fails, " + again
	case msgOpen:
		out.Title = "The Google sign-in for " + ws + ": " + m.site + "/" + m.env + " could not be opened"
		if m.err == "" {
			out.Text = "The sign-in link is not an https address, so it was not opened. Check auth_uri in the Google client JSON of " +
				m.site + ", then run the program that needs Google access again."
		} else {
			out.Text = "The browser did not start: " + m.err + ". Use the button of this sign-in above to try again."
		}
	default:
		out.Title = "The Google sign-in for " + ws + " could not be opened"
		gateway := "The gateway egw-" + ws
		switch m.reason {
		case reasonUnknownWS:
			out.Title = "The Google sign-in could not be opened"
			out.Text = "This notification names a workspace that External Gateway does not have."
			return out
		case reasonNoAnswer:
			out.Title = "Google sign-in for " + ws + " is not possible now"
			out.Text = gateway + " does not answer, and a sign-in needs it. Start or restart it on To-do or on the " + ws +
				" tab. Then run the program that needs Google access again."
			return out
		case reasonToken:
			out.Text = "External Gateway has no valid admin token for " + ws + ". Set it on the " + ws + " tab."
		case reason401:
			out.Text = "The gateway refused the admin token of " + ws + ". Set it on the " + ws + " tab."
		case reason404:
			out.Text = gateway + " is too old to list sign-ins. Re-deploy it from the tray menu."
		case reasonStatus:
			out.Text = gateway + " answered " + strconv.Itoa(m.code) + ". Restart it on the " + ws + " tab."
		case reasonUnreadable:
			out.Text = gateway + " gave an answer that could not be read. Restart it on the " + ws + " tab."
		case reasonConfig:
			out.Text = "The configuration of " + ws + " could not be read: " + m.err + ". Correct the file."
		}
		if shown {
			out.Text += " You can still try the button above."
		} else {
			out.Text += " An open sign-in then appears here. If none does, run the program that needs Google access again."
		}
	}
	return out
}

// signinMessages is the banner's messages by workspace; "" holds the one for an
// unknown workspace.
func (a *app) signinMessages() map[string]signinMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.clock()
	out := map[string]signinMessage{}
	for ws, m := range a.messages {
		open := false
		for _, r := range a.consents[ws] {
			open = open || r.ExpiresAt.After(now)
		}
		out[ws] = buildMessage(ws, m, open, open && !a.consentDown[ws])
	}
	return out
}

func (a *app) dismissMessage(ws string) {
	a.mu.Lock()
	a.initConsentLocked()
	if a.messages[ws].isNoAnswer() {
		a.noAnswerDismissed[ws] = true
	}
	delete(a.messages, ws)
	a.mu.Unlock()
	a.changed()
}

func (a *app) apiSigninDismiss(r *http.Request) (interface{}, error) {
	var req struct {
		WS string `json:"ws"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.WS != unknownWSKey && !validName.MatchString(req.WS) {
		return nil, fmt.Errorf("invalid workspace")
	}
	a.dismissMessage(req.WS)
	return ok(), nil
}
