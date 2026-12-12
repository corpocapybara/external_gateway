package uonet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Europe/Warsaw must load on a machine without zone data

	"github.com/external_gateway/internal/connectors/sessioncache"
)

// maxBodyBytes caps a data response (D9).
const maxBodyBytes = 8 << 20

// ErrSessionExpired: the upstream no longer accepts the session (D6).
var ErrSessionExpired = errors.New("uonet session expired")

// Okres is one period (term) of a child's school year.
type Okres struct {
	Id          int    `json:"Id"`
	NumerOkresu int    `json:"NumerOkresu"`
	DataOd      string `json:"DataOd"`
	DataDo      string `json:"DataDo"`
}

// Student is one child of the account, as UczenDziennik.mvc/Get lists it.
type Student struct {
	IdUczen                 int     `json:"IdUczen"`
	UczenImie               string  `json:"UczenImie"`
	UczenNazwisko           string  `json:"UczenNazwisko"`
	IdDziennik              int     `json:"IdDziennik"`
	IdPrzedszkoleDziennik   int     `json:"IdPrzedszkoleDziennik"`
	IdWychowankowieDziennik int     `json:"IdWychowankowieDziennik"`
	DziennikRokSzkolny      int     `json:"DziennikRokSzkolny"`
	Okresy                  []Okres `json:"Okresy"`
}

// Session is a logged-in UONET+ session: one cookie jar for both modules.
// It is read-only after Login, so concurrent data calls are safe.
type Session struct {
	opts         Options
	client       *http.Client
	studentBase  *url.URL
	messagesBase *url.URL
	// loggedIn is when Login finished (opts clock); Run uses it (EG0078).
	loggedIn time.Time
	// Students are the children read at login.
	Students []Student
}

// NewSessions returns the session cache; ErrLoginRefused drives its backoff.
func NewSessions() *sessioncache.Cache[*Session] {
	return sessioncache.New[*Session](ErrLoginRefused)
}

// Key builds the cache key for a workspace, site and resolved environment.
func Key(workspace, site, env string) string { return sessioncache.Key(workspace, site, env) }

// freshLogin: a session younger than this that is answered as expired is not
// logged in again (EG0078).
const freshLogin = 60 * time.Second

// errFreshExpiry: the site answered a session as expired right after its login.
var errFreshExpiry = errors.New("uonet session expired within 60 s of its login; no new login until it is 60 s old")

// Run executes action for params on the session cached under key (login on a
// miss). An expired session is invalidated and logged in again once (D6),
// unless it is under freshLogin old or was logged in by this call: then the
// site misbehaves, the session stays cached and the call fails, so a site that
// answers every call as expired costs one login a minute, not one per call
// (EG0078). It returns the op's result JSON.
func Run(ctx context.Context, cache *sessioncache.Cache[*Session], key string, login func() (*Session, error), action string, params map[string]interface{}) ([]byte, error) {
	if _, err := parseArgs(action, params); err != nil {
		return nil, err
	}
	for attempt := 0; ; attempt++ {
		sess, err := cache.Get(key, login)
		if err != nil {
			return nil, err
		}
		out, err := sess.Do(ctx, action, params)
		if !errors.Is(err, ErrSessionExpired) {
			return out, err
		}
		if attempt >= 1 || sess.opts.now().Sub(sess.loggedIn) < freshLogin {
			return nil, errFreshExpiry
		}
		cache.Invalidate(key, sess)
	}
}

type module int

const (
	moduleStudent module = iota
	moduleMessages
)

type endpoint struct {
	module module
	method string
	path   string
	// child: the student module's child cookies are sent and a child is chosen.
	child bool
	build func(a *args) (query url.Values, body any, err error)
}

// endpoints is the allowlist: the only upstream paths the connector builds (D2).
var endpoints = map[string]endpoint{
	"students": {moduleStudent, http.MethodPost, "UczenDziennik.mvc/Get", false,
		func(a *args) (url.Values, any, error) { return nil, struct{}{}, nil }},
	"grades": {moduleStudent, http.MethodPost, "Oceny.mvc/Get", true,
		func(a *args) (url.Values, any, error) {
			id, err := a.period()
			return nil, map[string]any{"okres": id}, err
		}},
	"attendance": {moduleStudent, http.MethodPost, "Frekwencja.mvc/Get", true,
		func(a *args) (url.Values, any, error) {
			return nil, map[string]any{"idTypWpisuFrekwencji": -1, "data": a.monday}, nil
		}},
	"timetable": {moduleStudent, http.MethodPost, "PlanZajec.mvc/Get", true,
		func(a *args) (url.Values, any, error) { return nil, map[string]any{"data": a.monday}, nil }},
	"exams": {moduleStudent, http.MethodPost, "Sprawdziany.mvc/Get", true,
		func(a *args) (url.Values, any, error) {
			return nil, map[string]any{"data": a.monday, "rokSzkolny": a.child.DziennikRokSzkolny}, nil
		}},
	"homework": {moduleStudent, http.MethodPost, "Homework.mvc/Get", true,
		func(a *args) (url.Values, any, error) {
			return nil, map[string]any{"date": a.monday, "schoolYear": a.child.DziennikRokSzkolny, "statusFilter": -1}, nil
		}},
	"mailboxes": {moduleMessages, http.MethodGet, "api/Skrzynki", false,
		func(a *args) (url.Values, any, error) { return nil, nil, nil }},
	"messages": {moduleMessages, http.MethodGet, "api/Odebrane", false,
		func(a *args) (url.Values, any, error) {
			q := url.Values{}
			q.Set("idLastWiadomosc", strconv.Itoa(a.lastID))
			q.Set("pageSize", strconv.Itoa(a.pageSize))
			return q, nil, nil
		}},
	"message": {moduleMessages, http.MethodGet, "api/WiadomoscSzczegoly", false,
		func(a *args) (url.Values, any, error) {
			q := url.Values{}
			q.Set("apiGlobalKey", a.key)
			return q, nil, nil
		}},
}

// resultKey is the key the messages module's JSON is wrapped under (D9).
var resultKey = map[string]string{"mailboxes": "mailboxes", "messages": "messages", "message": "message"}

var digitsRe = regexp.MustCompile(`^[0-9]{1,12}$`)

var guidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// args are the validated params of one call. Values are re-checked here, so a
// `/`, `..`, `%2e`, `?` or a host in a value never reaches a URL.
type args struct {
	action   string
	ep       endpoint
	hasStud  bool
	student  int
	hasPer   bool
	period_  int
	dateStr  string // validated YYYY-MM-DD or ""
	monday   string // filled by Do for week endpoints
	lastID   int
	pageSize int
	key      string
	child    *Student
	now      time.Time
}

func parseArgs(action string, params map[string]interface{}) (*args, error) {
	ep, ok := endpoints[action]
	if !ok {
		return nil, fmt.Errorf("uonet: unknown action %q", action)
	}
	a := &args{action: action, ep: ep, pageSize: 50}
	var err error
	if v, ok := params["student"]; ok {
		if a.student, err = intParam("student", v); err != nil {
			return nil, err
		}
		a.hasStud = true
	}
	if v, ok := params["period"]; ok {
		if a.period_, err = intParam("period", v); err != nil {
			return nil, err
		}
		a.hasPer = true
	}
	if v, ok := params["last_id"]; ok {
		if a.lastID, err = intParam("last_id", v); err != nil {
			return nil, err
		}
	}
	if v, ok := params["page_size"]; ok {
		if a.pageSize, err = intParam("page_size", v); err != nil {
			return nil, err
		}
		if a.pageSize < 1 || a.pageSize > 100 {
			return nil, errors.New("uonet: page_size must be 1..100")
		}
	}
	if v, ok := params["date"]; ok {
		s, isStr := v.(string)
		if !isStr {
			return nil, errors.New("uonet: date must be a string YYYY-MM-DD")
		}
		if _, err := time.Parse("2006-01-02", s); err != nil || len(s) != 10 {
			return nil, errors.New("uonet: date must be YYYY-MM-DD")
		}
		a.dateStr = s
	}
	if v, ok := params["api_global_key"]; ok {
		s, isStr := v.(string)
		if !isStr || !guidRe.MatchString(s) {
			return nil, errors.New("uonet: api_global_key must be a GUID")
		}
		a.key = s
	}
	if action == "message" && a.key == "" {
		return nil, errors.New("uonet: message needs api_global_key")
	}
	return a, nil
}

// intParam accepts a JSON number with an integral value or a string of digits.
func intParam(name string, v interface{}) (int, error) {
	switch x := v.(type) {
	case float64:
		if x != float64(int(x)) || x < 0 || math.Signbit(x) || x > 1e12 {
			return 0, fmt.Errorf("uonet: %s must be a non-negative integer", name)
		}
		return int(x), nil
	case int:
		if x < 0 {
			return 0, fmt.Errorf("uonet: %s must be a non-negative integer", name)
		}
		return x, nil
	case string:
		n, err := strconv.Atoi(x)
		if err != nil || !digitsRe.MatchString(x) {
			return 0, fmt.Errorf("uonet: %s must be a non-negative integer", name)
		}
		return n, nil
	}
	return 0, fmt.Errorf("uonet: %s must be an integer", name)
}

func warsaw() *time.Location {
	loc, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		return time.UTC
	}
	return loc
}

// today is the current date (YYYY-MM-DD) in Europe/Warsaw.
func today(now time.Time) string { return now.In(warsaw()).Format("2006-01-02") }

// weekMonday is the Monday of date's ISO week (Sunday goes back 6 days) in the
// upstream's format.
func weekMonday(date string) (string, error) {
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return "", err
	}
	back := (int(t.Weekday()) + 6) % 7
	return t.AddDate(0, 0, -back).Format("2006-01-02T00:00:00"), nil
}

func datePart(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

// defaultPeriod picks the period holding today; in a gap the latest that
// started before today; before the first, the first (dates only, inclusive).
func defaultPeriod(periods []Okres, today string) (Okres, error) {
	if len(periods) == 0 {
		return Okres{}, errors.New("uonet: the child has no periods")
	}
	for _, p := range periods {
		if datePart(p.DataOd) <= today && today <= datePart(p.DataDo) {
			return p, nil
		}
	}
	var best *Okres
	for i := range periods {
		p := &periods[i]
		if datePart(p.DataOd) < today && (best == nil || datePart(p.DataOd) > datePart(best.DataOd)) {
			best = p
		}
	}
	if best != nil {
		return *best, nil
	}
	first := &periods[0]
	for i := range periods {
		if datePart(periods[i].DataOd) < datePart(first.DataOd) {
			first = &periods[i]
		}
	}
	return *first, nil
}

// period returns the chosen period id: the param (must be one of the child's)
// or the default.
func (a *args) period() (int, error) {
	if a.hasPer {
		var ids []string
		for _, p := range a.child.Okresy {
			if p.Id == a.period_ {
				return p.Id, nil
			}
			ids = append(ids, strconv.Itoa(p.Id))
		}
		return 0, fmt.Errorf("uonet: period %d is not a period of student %d (one of %s)", a.period_, a.child.IdUczen, strings.Join(ids, ", "))
	}
	p, err := defaultPeriod(a.child.Okresy, today(a.now))
	return p.Id, err
}

// selectChild applies D7: the student param, else the first child with a school diary.
func selectChild(students []Student, id int, has bool) (*Student, error) {
	ids := make([]string, 0, len(students))
	for _, s := range students {
		ids = append(ids, strconv.Itoa(s.IdUczen))
	}
	if has {
		for i := range students {
			if students[i].IdUczen == id {
				return &students[i], nil
			}
		}
		return nil, fmt.Errorf("student %d not found (one of %s)", id, strings.Join(ids, ", "))
	}
	for i := range students {
		if students[i].IdDziennik != 0 {
			return &students[i], nil
		}
	}
	return nil, fmt.Errorf("no child with a school diary (students: %s)", strings.Join(ids, ", "))
}

// Do runs one action on the session and returns the result JSON. A session the
// upstream no longer accepts yields ErrSessionExpired (D6).
func (s *Session) Do(ctx context.Context, action string, params map[string]interface{}) ([]byte, error) {
	a, err := parseArgs(action, params)
	if err != nil {
		return nil, err
	}
	a.now = s.opts.now()
	if action == "students" {
		students, err := s.fetchStudents(ctx)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"data": students})
	}
	if a.ep.child {
		if a.child, err = selectChild(s.Students, a.student, a.hasStud); err != nil {
			return nil, fmt.Errorf("uonet %s: %w", action, err)
		}
		d := a.dateStr
		if d == "" {
			d = today(a.now)
		}
		if a.monday, err = weekMonday(d); err != nil {
			return nil, err
		}
	}
	q, body, err := a.ep.build(a)
	if err != nil {
		return nil, fmt.Errorf("uonet %s: %w", action, err)
	}
	var own map[string]bool
	if action == "message" {
		// The account's mailboxes first, so a failure leaves the message
		// unopened (no read side effect) (EG0101 D4).
		boxes, err := s.call(ctx, endpoints["mailboxes"], nil, nil, nil)
		if err != nil {
			return nil, err
		}
		own = ownMailboxes(boxes)
	}
	raw, err := s.call(ctx, a.ep, q, body, a.child)
	if err != nil {
		return nil, err
	}
	if a.ep.module == moduleMessages {
		return wrapMessages(action, raw, own)
	}
	data, err := unwrapEnvelope(action, raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"data": json.RawMessage(data)})
}

// wrapMessages wraps a messages-module answer under its result key; list items
// get "pupil" and a detail gets "pupils" (own: the account's mailbox names) after
// the empty-response check (EG0101 D1).
func wrapMessages(action string, raw []byte, own map[string]bool) ([]byte, error) {
	if string(raw) == "null" {
		return nil, fmt.Errorf("uonet %s: empty response", action)
	}
	switch action {
	case "messages":
		raw = addPupil(raw)
	case "message":
		raw = addPupils(raw, own)
	}
	return json.Marshal(map[string]any{resultKey[action]: json.RawMessage(raw)})
}


// unwrapEnvelope reads {"data","success","feedback"} (D9).
func unwrapEnvelope(action string, raw []byte) (json.RawMessage, error) {
	var env struct {
		Data     json.RawMessage `json:"data"`
		Success  bool            `json:"success"`
		Feedback *struct {
			Message string `json:"Message"`
		} `json:"feedback"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("uonet %s: unexpected response shape", action)
	}
	if !env.Success {
		if env.Feedback != nil && env.Feedback.Message != "" {
			return nil, fmt.Errorf("uonet %s: %s", action, env.Feedback.Message)
		}
		return nil, fmt.Errorf("uonet %s: request failed", action)
	}
	if len(env.Data) == 0 {
		return json.RawMessage("null"), nil
	}
	return env.Data, nil
}

// fetchStudents reads the children fresh from UczenDziennik.mvc/Get.
func (s *Session) fetchStudents(ctx context.Context) ([]Student, error) {
	raw, err := s.call(ctx, endpoints["students"], nil, struct{}{}, nil)
	if err != nil {
		return nil, err
	}
	data, err := unwrapEnvelope("students", raw)
	if err != nil {
		return nil, err
	}
	var students []Student
	if err := json.Unmarshal(data, &students); err != nil {
		return nil, errors.New("uonet students: unexpected response shape")
	}
	if students == nil {
		students = []Student{}
	}
	return students, nil
}

// call sends one data request and returns the validated JSON body (D6).
func (s *Session) call(ctx context.Context, ep endpoint, query url.Values, body any, child *Student) ([]byte, error) {
	base := s.studentBase
	if ep.module == moduleMessages {
		base = s.messagesBase
	}
	u := *base
	u.Path = strings.TrimRight(base.Path, "/") + "/" + ep.path
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, errors.New("uonet: cannot encode request")
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, ep.method, u.String(), rd)
	if err != nil {
		return nil, errors.New("uonet: bad request")
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	}
	if child != nil && ep.module == moduleStudent {
		for _, c := range []struct {
			name string
			v    int
		}{
			{"idBiezacyUczen", child.IdUczen},
			{"idBiezacyDziennik", child.IdDziennik},
			{"idBiezacyDziennikPrzedszkole", child.IdPrzedszkoleDziennik},
			{"idBiezacyDziennikWychowankowie", child.IdWychowankowieDziennik},
			{"biezacyRokSzkolny", child.DziennikRokSzkolny},
		} {
			req.AddCookie(&http.Cookie{Name: c.name, Value: strconv.Itoa(c.v)})
		}
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, transportErr(ep.method, u.Hostname(), err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400, resp.StatusCode == http.StatusUnauthorized:
		return nil, ErrSessionExpired
	case resp.StatusCode == http.StatusConflict && ep.module == moduleMessages:
		// The messages host answers a stale (long idle) session with 409; a
		// new login cures it (EG0095).
		return nil, ErrSessionExpired
	case resp.StatusCode >= 400:
		return nil, fmt.Errorf("uonet: status %d from %s", resp.StatusCode, u.Hostname())
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, transportErr(ep.method, u.Hostname(), err)
	}
	if len(raw) > maxBodyBytes {
		return nil, fmt.Errorf("uonet: response from %s larger than %d bytes", u.Hostname(), maxBodyBytes)
	}
	raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
	if len(raw) > 0 && raw[0] == '<' {
		return nil, ErrSessionExpired
	}
	if !json.Valid(raw) {
		return nil, fmt.Errorf("uonet: response from %s is not valid JSON", u.Hostname())
	}
	return raw, nil
}

// pupilOf returns the pupil part of a Vulcan mailbox name
// "<parent> - R - <pupil surname> <first name> - (<school>)": the third
// " - " part, trimmed, verbatim (EG0101 D2). Fewer than 4 parts or a blank
// third part: false.
func pupilOf(s string) (string, bool) {
	parts := strings.Split(s, " - ")
	if len(parts) < 4 {
		return "", false
	}
	p := strings.TrimSpace(parts[2])
	return p, p != ""
}

// spliceField appends "key":value before the closing brace of a JSON object
// held in obj, so its other fields keep their bytes and order (EG0101 D3).
// obj must be a non-empty object.
func spliceField(obj json.RawMessage, key string, value []byte) json.RawMessage {
	b := bytes.TrimRight(obj, " \t\r\n")
	out := make([]byte, 0, len(b)+len(key)+len(value)+4)
	out = append(out, b[:len(b)-1]...)
	out = append(out, ',', '"')
	out = append(out, key...)
	out = append(out, '"', ':')
	out = append(out, value...)
	return append(out, '}')
}

// addPupil adds "pupil" to each api/Odebrane item whose "skrzynka" names a
// pupil; anything it does not understand is returned unchanged (EG0101 D3, D5).
func addPupil(raw []byte) []byte {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || items == nil {
		return raw
	}
	changed := false
	for i, it := range items {
		var obj map[string]json.RawMessage
		if json.Unmarshal(it, &obj) != nil || obj == nil {
			continue
		}
		if _, has := obj["pupil"]; has {
			continue
		}
		var box string
		if json.Unmarshal(obj["skrzynka"], &box) != nil {
			continue
		}
		p, ok := pupilOf(box)
		if !ok {
			continue
		}
		v, err := json.Marshal(p)
		if err != nil {
			continue
		}
		items[i] = spliceField(it, "pupil", v)
		changed = true
	}
	if !changed {
		return raw
	}
	out := []byte{'['}
	for i, it := range items {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, it...)
	}
	return append(out, ']')
}

// ownMailboxes reads the api/Skrzynki answer into the set of mailbox names;
// a body it cannot read gives an empty set, never an error (EG0101 D4).
func ownMailboxes(raw []byte) map[string]bool {
	own := map[string]bool{}
	var boxes []map[string]json.RawMessage
	if json.Unmarshal(raw, &boxes) != nil {
		return own
	}
	for _, b := range boxes {
		var name string
		if json.Unmarshal(b["nazwa"], &name) == nil {
			own[name] = true
		}
	}
	return own
}

// addPupils adds "pupils" to an api/WiadomoscSzczegoly object: the pupil part
// of each "odbiorcy" entry that is one of the account's own mailboxes, in
// order; otherwise the detail is returned unchanged (EG0101 D4, D5).
func addPupils(raw []byte, own map[string]bool) []byte {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return raw
	}
	if _, has := obj["pupils"]; has {
		return raw
	}
	var recipients []json.RawMessage
	if json.Unmarshal(obj["odbiorcy"], &recipients) != nil {
		return raw
	}
	pupils := []string{}
	for _, r := range recipients {
		var name string
		if json.Unmarshal(r, &name) != nil || !own[name] {
			continue
		}
		if p, ok := pupilOf(name); ok {
			pupils = append(pupils, p)
		}
	}
	if len(pupils) == 0 {
		return raw
	}
	v, err := json.Marshal(pupils)
	if err != nil {
		return raw
	}
	return spliceField(bytes.TrimSpace(raw), "pupils", v)
}
