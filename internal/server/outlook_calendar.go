package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/connectors"
	"github.com/external_gateway/internal/policy"
	"github.com/external_gateway/internal/secrets"
)

// The outlook-calendar connector (EG0094, docs/design/EG0094-outlook-calendar.md):
// Outlook.com calendars through Microsoft Graph. The action is op.Path.
// event_create is idempotent per calendar on the caller's key, which egw stores
// in its own single-value extended property; event_delete removes only events
// carrying that property.

// outlookKeyPropID is egw's extended property holding the idempotency key.
const outlookKeyPropID = "String {f844ddb7-fb76-48ce-a530-a450b2ce4221} Name egwKey"

const (
	outlookMaxPages           = 10
	outlookDefaultTimeZone    = "Europe/Warsaw"
	outlookCalendarWriteLimit = 2 * time.Minute
	outlookErrBodyBytes       = 300
)

var (
	outlookKeyRe   = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	outlookCalIDRe = regexp.MustCompile(`^[A-Za-z0-9_=+-]{1,512}$`)
	outlookTZRe    = regexp.MustCompile(`^[A-Za-z_]+(/[A-Za-z0-9_+-]+){0,2}$`)
)

// keyLocks serialises work per key: callers with different keys never wait on
// each other. The zero value is ready to use.
type keyLocks struct {
	mu sync.Mutex
	m  map[string]*keyLock
}

type keyLock struct {
	mu   sync.Mutex
	refs int
}

// acquire locks key and returns its unlock. hook (a test seam, nil in
// production) runs only when the lock is already held, just before waiting.
func (k *keyLocks) acquire(key string, hook func(string)) func() {
	k.mu.Lock()
	if k.m == nil {
		k.m = map[string]*keyLock{}
	}
	l := k.m[key]
	if l == nil {
		l = &keyLock{}
		k.m[key] = l
	}
	l.refs++
	k.mu.Unlock()
	if !l.mu.TryLock() {
		if hook != nil {
			hook(key)
		}
		l.mu.Lock()
	}
	return func() {
		l.mu.Unlock()
		k.mu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(k.m, key)
		}
		k.mu.Unlock()
	}
}

// graphClient sends Graph requests for one op call with the env's bearer token,
// refreshing it once on a 401 when the env has an oauth block.
type graphClient struct {
	s         *Server
	env       *config.Environment
	workspace string
	base      string // base_url without a trailing slash
	baseURL   *url.URL
	token     string
	// timeZone, when set, asks Graph for event times in it (Prefer: outlook.timezone),
	// so a lookup hit reports start/end like the create reply instead of in UTC.
	// Only a value validated by outlookTZRe (no quotes) is set here.
	timeZone string
}

func (s *Server) newGraphClient(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, workspace string) (*graphClient, error) {
	site, ok := ws.Sites[op.Site]
	if !ok {
		return nil, fmt.Errorf("site %s not found in workspace", op.Site)
	}
	envName, env, err := resolveEnv(site, op.Site, params)
	if err != nil {
		return nil, err
	}
	if env.BaseURL == "" {
		return nil, fmt.Errorf("no base_url configured for environment %q", envName)
	}
	if env.Auth.Type != "bearer" || env.SecretRef == "" {
		return nil, fmt.Errorf("outlook-calendar environment %q needs auth.type bearer and a secret_ref", envName)
	}
	base := strings.TrimSuffix(env.BaseURL, "/")
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("outlook-calendar environment %q: base_url is not an absolute URL", envName)
	}
	c := &graphClient{s: s, env: env, workspace: workspace, base: base, baseURL: u}
	if err := c.loadToken(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *graphClient) loadToken() error {
	wsName, secretName := parseSecretRef(c.env.SecretRef)
	secret, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, c.workspace)
	if err != nil {
		c.s.logger.Error().Err(err).Str("secret_ref", c.env.SecretRef).Msg("failed to resolve secret")
		return fmt.Errorf("resolving credentials for %s: %w", c.env.SecretRef, err)
	}
	c.token = strings.TrimSpace(string(secret))
	return nil
}

func (c *graphClient) send(method, target string, body []byte) (*connectors.Response, error) {
	headers := map[string]string{"Accept": "application/json", "Authorization": "Bearer " + c.token}
	if body != nil {
		headers["Content-Type"] = "application/json"
	}
	if c.timeZone != "" {
		headers["Prefer"] = `outlook.timezone="` + c.timeZone + `"`
	}
	return c.s.httpClient.Execute(context.Background(), &connectors.Request{
		Method: method, Path: target, Headers: headers, Body: body, Insecure: c.env.InsecureSkipVerify,
	})
}

// pathOnly is target without its query string, for logs and errors.
func pathOnly(target string) string { return strings.SplitN(target, "?", 2)[0] }

// do sends one request to target (an absolute URL under base_url) and decodes a
// JSON reply into out. A status >= 400 is an error carrying the start of
// Graph's reply; a 2xx that out cannot decode is an error too. The status is
// returned with the error so callers can tell a 404 apart.
func (c *graphClient) do(method, target string, in, out interface{}) (int, error) {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return 0, err
		}
	}
	c.s.logger.Info().Str("method", method).Str("path", pathOnly(target)).Msg("graph request")
	resp, err := c.send(method, target, body)
	if err != nil {
		return 0, fmt.Errorf("graph %s %s: %w", method, pathOnly(target), err)
	}
	if resp.StatusCode == http.StatusUnauthorized && c.env.OAuth != nil {
		res := c.s.refreshOAuthToken(c.env, c.workspace, c.token)
		switch res.outcome {
		case refreshRetry:
			if err := c.loadToken(); err != nil {
				return 0, err
			}
			resp, err = c.send(method, target, body)
			if err != nil {
				return 0, fmt.Errorf("graph %s %s after OAuth token refresh: %w", method, pathOnly(target), err)
			}
			if resp.StatusCode == http.StatusUnauthorized {
				c.s.oauthCooldown.start(cooldownKey(c.workspace, c.env), res.gen, cooldownWindow(c.env))
				return resp.StatusCode, fmt.Errorf("graph %s %s still returned 401 after OAuth token refresh", method, pathOnly(target))
			}
		case refreshCooling:
			return resp.StatusCode, fmt.Errorf("graph %s %s returned 401; OAuth token refresh skipped (cooldown)", method, pathOnly(target))
		default:
			return resp.StatusCode, fmt.Errorf("graph %s %s returned 401; OAuth token refresh failed", method, pathOnly(target))
		}
	}
	if resp.StatusCode >= 400 {
		return resp.StatusCode, fmt.Errorf("graph %s %s returned %d: %s", method, pathOnly(target), resp.StatusCode,
			string(resp.Body[:min(outlookErrBodyBytes, len(resp.Body))]))
	}
	if out != nil {
		if len(resp.Body) == 0 || json.Unmarshal(resp.Body, out) != nil {
			return resp.StatusCode, fmt.Errorf("graph %s %s returned an unreadable reply (status %d)", method, pathOnly(target), resp.StatusCode)
		}
	}
	return resp.StatusCode, nil
}

// checkNext accepts a nextLink only under base_url (same scheme and host), so
// the bearer token never leaves the Graph host.
func (c *graphClient) checkNext(link string) error {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != c.baseURL.Scheme || u.Host != c.baseURL.Host || !strings.HasPrefix(link, c.base+"/") {
		return errors.New("refusing nextLink outside base_url")
	}
	return nil
}

// listAll GETs path and follows @odata.nextLink, at most outlookMaxPages pages.
func (c *graphClient) listAll(path string) ([]json.RawMessage, error) {
	var all []json.RawMessage
	next := c.base + path
	for page := 0; next != ""; page++ {
		if page == outlookMaxPages {
			return nil, fmt.Errorf("graph GET %s: more than %d pages", pathOnly(c.base+path), outlookMaxPages)
		}
		var pg struct {
			Value []json.RawMessage `json:"value"`
			Next  string            `json:"@odata.nextLink"`
		}
		if _, err := c.do(http.MethodGet, next, nil, &pg); err != nil {
			return nil, err
		}
		all = append(all, pg.Value...)
		if pg.Next != "" {
			if err := c.checkNext(pg.Next); err != nil {
				return nil, err
			}
		}
		next = pg.Next
	}
	return all, nil
}

type outlookCalendar struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	IsDefaultCalendar bool   `json:"isDefaultCalendar"`
	CanEdit           bool   `json:"canEdit"`
}

type graphDateTime struct {
	DateTime string `json:"dateTime"`
	TimeZone string `json:"timeZone"`
}

type outlookEvent struct {
	ID       string         `json:"id"`
	Subject  string         `json:"subject"`
	Start    *graphDateTime `json:"start,omitempty"`
	End      *graphDateTime `json:"end,omitempty"`
	IsAllDay bool           `json:"isAllDay"`
	WebLink  string         `json:"webLink,omitempty"`
	Props    []struct {
		ID    string `json:"id"`
		Value string `json:"value"`
	} `json:"singleValueExtendedProperties,omitempty"`
}

// reply is the event as egw returns it (without the extended properties).
func (e outlookEvent) reply() map[string]interface{} {
	return map[string]interface{}{"id": e.ID, "subject": e.Subject, "start": e.Start, "end": e.End, "isAllDay": e.IsAllDay, "webLink": e.WebLink}
}

// hasKey: the event carries egw's property with exactly this value (Graph's
// eq may compare case-insensitively; egw does not).
func (e outlookEvent) hasKey(key string) bool {
	for _, p := range e.Props {
		if strings.EqualFold(p.ID, outlookKeyPropID) && p.Value == key {
			return true
		}
	}
	return false
}

func (c *graphClient) calendars() ([]outlookCalendar, error) {
	raws, err := c.listAll("/me/calendars?$select=id,name,isDefaultCalendar,canEdit&$top=50")
	if err != nil {
		return nil, err
	}
	out := make([]outlookCalendar, 0, len(raws))
	for _, r := range raws {
		var cal outlookCalendar
		if err := json.Unmarshal(r, &cal); err != nil {
			return nil, fmt.Errorf("graph GET /me/calendars returned an unreadable calendar: %w", err)
		}
		out = append(out, cal)
	}
	return out, nil
}

// odataQ escapes a query value with spaces as %20.
func odataQ(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

// outlookLookupPath is the key lookup in one calendar.
func outlookLookupPath(calID, key string) string {
	filter := "singleValueExtendedProperties/Any(ep: ep/id eq '" + outlookKeyPropID + "' and ep/value eq '" + key + "')"
	expand := "singleValueExtendedProperties($filter=id eq '" + outlookKeyPropID + "')"
	return "/me/calendars/" + url.PathEscape(calID) + "/events?$filter=" + odataQ(filter) +
		"&$select=id,subject,start,end,isAllDay,webLink&$expand=" + odataQ(expand)
}

func (c *graphClient) lookup(calID, key string) ([]outlookEvent, error) {
	raws, err := c.listAll(outlookLookupPath(calID, key))
	if err != nil {
		return nil, err
	}
	var hits []outlookEvent
	for _, r := range raws {
		var ev outlookEvent
		if err := json.Unmarshal(r, &ev); err != nil {
			return nil, fmt.Errorf("graph event lookup returned an unreadable event: %w", err)
		}
		if ev.hasKey(key) {
			if err := graphIDSafe(ev.ID); err != nil {
				return nil, err
			}
			hits = append(hits, ev)
		}
	}
	return hits, nil
}

func strParam(params map[string]interface{}, name string) string {
	v, _ := params[name].(string)
	return v
}

// resolveCalendar returns the calendar id from exactly one of calendar_id and
// calendar_name (an exact, case-sensitive, unique name).
func (c *graphClient) resolveCalendar(params map[string]interface{}) (string, error) {
	id, name := strParam(params, "calendar_id"), strParam(params, "calendar_name")
	if (id == "") == (name == "") {
		return "", errors.New("pass exactly one of calendar_id or calendar_name")
	}
	if id != "" {
		return id, nil
	}
	cals, err := c.calendars()
	if err != nil {
		return "", err
	}
	var found []string
	for _, cal := range cals {
		if cal.Name == name {
			found = append(found, cal.ID)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("no calendar named %q", name)
	case 1:
		return found[0], graphIDSafe(found[0])
	default:
		return "", fmt.Errorf("%d calendars named %q; use calendar_id", len(found), name)
	}
}

// checkOutlookTarget rechecks key and calendar_id in the executor (defence when
// an ops file omits the patterns): neither may leave its OData literal or path segment.
func checkOutlookTarget(params map[string]interface{}) (string, error) {
	key := strParam(params, "key")
	if !outlookKeyRe.MatchString(key) {
		return "", fmt.Errorf("key must match %s", outlookKeyRe)
	}
	if id := strParam(params, "calendar_id"); id != "" && !outlookCalIDRe.MatchString(id) {
		return "", fmt.Errorf("calendar_id must match %s", outlookCalIDRe)
	}
	return key, nil
}

// graphIDSafe rejects an id from a Graph reply that would change the URL path
// it is put into (".", ".."; PathEscape keeps them as they are).
func graphIDSafe(id string) error {
	if id == "" || id == "." || id == ".." {
		return fmt.Errorf("graph returned an unusable id %q", id)
	}
	return nil
}

// calendarLockKey is the per-key lock of create and delete.
func calendarLockKey(workspace, calID, key string) string {
	return workspace + "\x00" + calID + "\x00" + key
}

// outlookEventTimes turns the timed (start, end) or all-day (date, end_date)
// params into Graph start/end. Nothing here calls Graph.
func outlookEventTimes(params map[string]interface{}) (start, end graphDateTime, allDay bool, err error) {
	tz := strParam(params, "time_zone")
	if tz == "" {
		tz = outlookDefaultTimeZone
	}
	if !outlookTZRe.MatchString(tz) {
		return start, end, false, fmt.Errorf("time_zone must be an IANA name matching %s", outlookTZRe)
	}
	s, e, d, ed := strParam(params, "start"), strParam(params, "end"), strParam(params, "date"), strParam(params, "end_date")
	timed, day := s != "" || e != "", d != "" || ed != ""
	switch {
	case timed && day:
		return start, end, false, errors.New("pass either start and end (timed) or date and optional end_date (all-day), not both")
	case timed:
		if s == "" || e == "" {
			return start, end, false, errors.New("a timed event needs both start and end")
		}
		st, err := parseLocalDateTime(s)
		if err != nil {
			return start, end, false, fmt.Errorf("start: %w", err)
		}
		et, err := parseLocalDateTime(e)
		if err != nil {
			return start, end, false, fmt.Errorf("end: %w", err)
		}
		if !et.After(st) {
			return start, end, false, errors.New("end must be after start")
		}
		const out = "2006-01-02T15:04:05"
		return graphDateTime{st.Format(out), tz}, graphDateTime{et.Format(out), tz}, false, nil
	case day:
		if d == "" {
			return start, end, false, errors.New("an all-day event needs date (end_date is optional)")
		}
		dt, err := time.Parse("2006-01-02", d)
		if err != nil {
			return start, end, false, fmt.Errorf("date: %w", err)
		}
		edt := dt
		if ed != "" {
			if edt, err = time.Parse("2006-01-02", ed); err != nil {
				return start, end, false, fmt.Errorf("end_date: %w", err)
			}
			if edt.Before(dt) {
				return start, end, false, errors.New("end_date must not be before date")
			}
		}
		const out = "2006-01-02T00:00:00"
		return graphDateTime{dt.Format(out), tz}, graphDateTime{edt.AddDate(0, 0, 1).Format(out), tz}, true, nil
	default:
		return start, end, false, errors.New("pass start and end (timed) or date (all-day)")
	}
}

func parseLocalDateTime(v string) (time.Time, error) {
	if t, err := time.Parse("2006-01-02T15:04:05", v); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02T15:04", v)
}

// executeOutlookCalendar runs an outlook-calendar op (EG0094).
func (s *Server) executeOutlookCalendar(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, workspace string) (int, []byte, error) {
	var reply interface{}
	var err error
	switch op.Path {
	case policy.OutlookCalendars:
		reply, err = s.outlookCalendars(ws, op, params, workspace)
	case policy.OutlookEventCreate:
		reply, err = s.outlookEventCreate(ws, op, params, workspace)
	case policy.OutlookEventDelete:
		reply, err = s.outlookEventDelete(ws, op, params, workspace)
	default:
		err = fmt.Errorf("unknown outlook-calendar action %q", op.Path)
	}
	if err != nil {
		return 0, nil, err
	}
	body, err := json.Marshal(reply)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, body, nil
}

func (s *Server) outlookCalendars(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, workspace string) (interface{}, error) {
	c, err := s.newGraphClient(ws, op, params, workspace)
	if err != nil {
		return nil, err
	}
	cals, err := c.calendars()
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{"calendars": cals}, nil
}

func (s *Server) outlookEventCreate(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, workspace string) (interface{}, error) {
	key, err := checkOutlookTarget(params)
	if err != nil {
		return nil, err
	}
	start, end, allDay, err := outlookEventTimes(params)
	if err != nil {
		return nil, err
	}
	subject := strParam(params, "subject")
	if subject == "" {
		return nil, errors.New("subject is required")
	}
	c, err := s.newGraphClient(ws, op, params, workspace)
	if err != nil {
		return nil, err
	}
	c.timeZone = start.TimeZone // validated by outlookEventTimes
	calID, err := c.resolveCalendar(params)
	if err != nil {
		return nil, err
	}
	unlock := s.calendarLocks.acquire(calendarLockKey(workspace, calID, key), s.calendarLockHook)
	defer unlock()
	hits, err := c.lookup(calID, key)
	if err != nil {
		return nil, err
	}
	if len(hits) > 0 {
		return map[string]interface{}{"created": false, "event": hits[0].reply()}, nil
	}
	ev := map[string]interface{}{
		"subject":                       subject,
		"body":                          map[string]string{"contentType": "text", "content": strParam(params, "body")},
		"start":                         start,
		"end":                           end,
		"isAllDay":                      allDay,
		"singleValueExtendedProperties": []map[string]string{{"id": outlookKeyPropID, "value": key}},
	}
	if loc := strParam(params, "location"); loc != "" {
		ev["location"] = map[string]string{"displayName": loc}
	}
	var created outlookEvent
	if _, err := c.do(http.MethodPost, c.base+"/me/calendars/"+url.PathEscape(calID)+"/events", ev, &created); err != nil {
		return nil, fmt.Errorf("event create failed (it may still have been stored: retry with the same key): %w", err)
	}
	if created.ID == "" {
		return nil, errors.New("event create failed (it may still have been stored: retry with the same key): graph reply has no event id")
	}
	return map[string]interface{}{"created": true, "event": created.reply()}, nil
}

func (s *Server) outlookEventDelete(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, workspace string) (interface{}, error) {
	key, err := checkOutlookTarget(params)
	if err != nil {
		return nil, err
	}
	c, err := s.newGraphClient(ws, op, params, workspace)
	if err != nil {
		return nil, err
	}
	calID, err := c.resolveCalendar(params)
	if err != nil {
		return nil, err
	}
	unlock := s.calendarLocks.acquire(calendarLockKey(workspace, calID, key), s.calendarLockHook)
	defer unlock()
	hits, err := c.lookup(calID, key)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, h := range hits {
		target := c.base + "/me/calendars/" + url.PathEscape(calID) + "/events/" + url.PathEscape(h.ID)
		status, err := c.do(http.MethodDelete, target, nil, nil)
		if err != nil && status != http.StatusNotFound {
			return nil, fmt.Errorf("deleted %d of %d events with this key, then: %w", n, len(hits), err)
		}
		n++
	}
	return map[string]interface{}{"deleted": n > 0, "count": n}, nil
}
