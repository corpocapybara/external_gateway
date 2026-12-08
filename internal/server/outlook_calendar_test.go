package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/external_gateway/internal/audit"
	"github.com/rs/zerolog"
)

// EG0094: the outlook-calendar connector against a Graph stub.

type stubEvent struct {
	ID, Key string
	Body    map[string]interface{}
}

// graphStub emulates the Graph calendar endpoints egw uses. Its store is
// written before a POST is answered, and every field is guarded by mu.
type graphStub struct {
	srv     *httptest.Server
	mu      sync.Mutex
	valid   map[string]bool // accepted bearer tokens
	cals    []outlookCalendar
	calPage int // calendars per page (0: all on one page)
	evPage  int // lookup events per page (0: all)
	events  map[string][]stubEvent
	nextID  int
	posts   int
	deletes int
	reqs    []string // "METHOD path?query" of every request
	auths   []string
	prefers []string // Prefer header of every request
	// reject answers 401 to the first request it returns true for (then clears itself unless sticky).
	reject       func(r *http.Request) bool
	rejectSticky bool
	// onPost runs before a POST is stored (may block); postStatus/postBody replace the 201 reply after storing.
	onPost      func()
	postStatus  int
	postHijack  bool
	postEmpty   bool
	lookupErr   int            // status for every lookup GET
	deleteErr   map[string]int // event id -> status for its DELETE
	foreignNext string         // nextLink for page 1 of the next lookup or list
}

func newGraphStub(t *testing.T) *graphStub {
	g := &graphStub{valid: map[string]bool{"old": true}, events: map[string][]stubEvent{}, deleteErr: map[string]int{}}
	g.cals = []outlookCalendar{{ID: "CAL1", Name: "Main", IsDefaultCalendar: true, CanEdit: true}, {ID: "CAL2", Name: "School", CanEdit: true}}
	g.srv = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *graphStub) base() string { return g.srv.URL + "/v1.0" }

func (g *graphStub) counts() (posts, deletes int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.posts, g.deletes
}

func (g *graphStub) requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.reqs...)
}

func page(r *http.Request) int { n, _ := strconv.Atoi(r.URL.Query().Get("$skip")); return n }

func (g *graphStub) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	g.reqs = append(g.reqs, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	auth := r.Header.Get("Authorization")
	g.auths = append(g.auths, auth)
	g.prefers = append(g.prefers, r.Header.Get("Prefer"))
	ok := strings.HasPrefix(auth, "Bearer ") && g.valid[strings.TrimPrefix(auth, "Bearer ")]
	if ok && g.reject != nil && g.reject(r) {
		ok = false
		if !g.rejectSticky {
			g.reject = nil
		}
	}
	g.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":{"code":"InvalidAuthenticationToken"}}`))
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/v1.0")
	parts := strings.Split(strings.Trim(p, "/"), "/") // me calendars [id events [eid]]
	switch {
	case r.Method == http.MethodGet && p == "/me/calendars":
		g.mu.Lock()
		items, next := pageOf(g.cals, page(r), g.calPage)
		g.mu.Unlock()
		g.writePage(w, r, items, next)
	case r.Method == http.MethodGet && len(parts) == 4 && parts[3] == "events":
		g.mu.Lock()
		if g.lookupErr != 0 {
			st := g.lookupErr
			g.mu.Unlock()
			w.WriteHeader(st)
			w.Write([]byte(`{"error":"lookup"}`))
			return
		}
		key := filterKey(r.URL.Query().Get("$filter"))
		var hits []map[string]interface{}
		for _, e := range g.events[parts[2]] {
			if strings.EqualFold(e.Key, key) { // Graph's eq: case-insensitive here, so egw must recheck
				hits = append(hits, map[string]interface{}{"id": e.ID, "subject": e.Body["subject"],
					"singleValueExtendedProperties": []map[string]string{{"id": outlookKeyPropID, "value": e.Key}}})
			}
		}
		items, next := pageOf(hits, page(r), g.evPage)
		g.mu.Unlock()
		g.writePage(w, r, items, next)
	case r.Method == http.MethodPost && len(parts) == 4 && parts[3] == "events":
		var body map[string]interface{}
		json.NewDecoder(r.Body).Decode(&body)
		g.mu.Lock()
		onPost := g.onPost
		g.mu.Unlock()
		if onPost != nil {
			onPost()
		}
		key := ""
		if props, _ := body["singleValueExtendedProperties"].([]interface{}); len(props) == 1 {
			key, _ = props[0].(map[string]interface{})["value"].(string)
		}
		g.mu.Lock()
		g.posts++
		g.nextID++
		ev := stubEvent{ID: fmt.Sprintf("EV%d", g.nextID), Key: key, Body: body}
		g.events[parts[2]] = append(g.events[parts[2]], ev)
		st, hijack, empty := g.postStatus, g.postHijack, g.postEmpty
		g.postStatus, g.postHijack, g.postEmpty = 0, false, false
		g.mu.Unlock()
		switch {
		case hijack:
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
		case st != 0:
			w.WriteHeader(st)
		case empty:
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]interface{}{"id": ev.ID, "subject": body["subject"], "start": body["start"], "end": body["end"], "isAllDay": body["isAllDay"], "webLink": "https://outlook.live.com/x"})
		}
	case r.Method == http.MethodDelete && len(parts) == 5:
		g.mu.Lock()
		g.deletes++
		if st := g.deleteErr[parts[4]]; st != 0 {
			g.mu.Unlock()
			w.WriteHeader(st)
			return
		}
		evs := g.events[parts[2]]
		for i, e := range evs {
			if e.ID == parts[4] {
				g.events[parts[2]] = append(evs[:i:i], evs[i+1:]...)
				break
			}
		}
		g.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (g *graphStub) writePage(w http.ResponseWriter, r *http.Request, items interface{}, next int) {
	out := map[string]interface{}{"value": items}
	g.mu.Lock()
	foreign := g.foreignNext
	g.foreignNext = ""
	g.mu.Unlock()
	if foreign != "" {
		out["@odata.nextLink"] = foreign
	} else if next > 0 {
		q := r.URL.Query()
		q.Set("$skip", strconv.Itoa(next))
		out["@odata.nextLink"] = g.base() + strings.TrimPrefix(r.URL.Path, "/v1.0") + "?" + q.Encode()
	}
	json.NewEncoder(w).Encode(out)
}

func pageOf[T any](all []T, skip, size int) ([]T, int) {
	if size <= 0 || skip+size >= len(all) {
		if skip > len(all) {
			skip = len(all)
		}
		return all[skip:], 0
	}
	return all[skip : skip+size], skip + size
}

// filterKey pulls the key out of egw's $filter.
func filterKey(f string) string {
	i := strings.Index(f, "ep/value eq '")
	if i < 0 {
		return "\x00none"
	}
	rest := f[i+len("ep/value eq '"):]
	return rest[:strings.Index(rest, "'")]
}

// outlookHarness: workspace w, site outlook-calendar on the stub (with an oauth
// block on tokenURL unless empty), the example ops, access token "old".
func outlookHarness(t *testing.T, g *graphStub, tokenURL string, extraSite string) *credHarness {
	ops, err := os.ReadFile("../../config.example/operations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	env := "            base_url: " + g.base() + "\n            auth:\n              type: bearer\n            secret_ref: secret://w/outlook-calendar\n"
	if tokenURL != "" {
		env += "            oauth:\n              token_url: " + tokenURL + "\n              client_id: cid\n              refresh_secret_ref: secret://w/outlook-calendar-refresh\n"
	}
	h := newCredHarness(t, map[string]string{"w": "      outlook:\n        environments:\n          prod:\n" + env + extraSite},
		[]string{"outlook.calendars", "outlook.event_create", "outlook.event_delete"}, string(ops))
	h.store.Set("w", "outlook-calendar", []byte("old"))
	h.store.Set("w", "outlook-calendar-refresh", []byte("r1"))
	return h
}

// call runs op through the full handler; it returns the status and the body.
// A connector error comes back as HTTP 200 with "status":"error"; call reports
// it as 502 so a failed op never reads as 200.
func (h *credHarness) call(t *testing.T, op, body string) (int, map[string]interface{}, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/w/op/"+op, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+credAgentTok)
	w := httptest.NewRecorder()
	h.s.ServeHTTP(w, r)
	var m map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &m)
	if w.Code == http.StatusOK && m["status"] == "error" {
		return http.StatusBadGateway, m, w.Body.String()
	}
	return w.Code, m, w.Body.String()
}

const createBody = `{"calendar_id":"CAL1","key":"msg-1","subject":"Trip","start":"2027-01-10T08:00","end":"2027-01-10T09:30"}`

func wantCreated(t *testing.T, code int, m map[string]interface{}, raw string, created bool) string {
	t.Helper()
	if code != 200 || m["created"] != created {
		t.Fatalf("create: %d %s, want created=%v", code, raw, created)
	}
	return m["event"].(map[string]interface{})["id"].(string)
}

func TestOutlookCalendars(t *testing.T) {
	g := newGraphStub(t)
	g.calPage = 1
	h := outlookHarness(t, g, "", "")
	code, m, raw := h.call(t, "outlook.calendars", `{}`)
	cals, _ := m["calendars"].([]interface{})
	if code != 200 || len(cals) != 2 || cals[1].(map[string]interface{})["name"] != "School" || cals[0].(map[string]interface{})["isDefaultCalendar"] != true {
		t.Fatalf("calendars over two pages: %d %s", code, raw)
	}
	// 11 pages: refused, not truncated.
	g.mu.Lock()
	for i := 0; i < 9; i++ {
		g.cals = append(g.cals, outlookCalendar{ID: fmt.Sprintf("C%d", i), Name: "n"})
	}
	g.mu.Unlock()
	if code, _, raw := h.call(t, "outlook.calendars", `{}`); code == 200 || !strings.Contains(raw, "more than 10 pages") {
		t.Fatalf("11 pages: %d %s", code, raw)
	}
	// A nextLink to another host: refused, nothing sent there.
	var foreignHits atomic.Int32
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { foreignHits.Add(1) }))
	defer foreign.Close()
	g.mu.Lock()
	g.foreignNext = foreign.URL + "/v1.0/me/calendars?$skip=1"
	g.mu.Unlock()
	if code, _, raw := h.call(t, "outlook.calendars", `{}`); code == 200 || !strings.Contains(raw, "refusing nextLink outside base_url") {
		t.Fatalf("foreign nextLink: %d %s", code, raw)
	}
	if foreignHits.Load() != 0 {
		t.Fatal("a request reached the foreign nextLink host")
	}
}

func TestOutlookEventCreateIdempotent(t *testing.T) {
	g := newGraphStub(t)
	h := outlookHarness(t, g, "", "")
	code, m, raw := h.call(t, "outlook.event_create", createBody)
	id1 := wantCreated(t, code, m, raw, true)
	code, m, raw = h.call(t, "outlook.event_create", createBody)
	if id2 := wantCreated(t, code, m, raw, false); id2 != id1 {
		t.Fatalf("second call returned %s, want %s", id2, id1)
	}
	if p, _ := g.counts(); p != 1 {
		t.Fatalf("POSTs = %d, want 1", p)
	}
	// The POST carries egw's property; the lookup is the exact filter and expand.
	g.mu.Lock()
	body := g.events["CAL1"][0].Body
	g.mu.Unlock()
	props := body["singleValueExtendedProperties"].([]interface{})[0].(map[string]interface{})
	if props["id"] != "String {f844ddb7-fb76-48ce-a530-a450b2ce4221} Name egwKey" || props["value"] != "msg-1" {
		t.Fatalf("POST property = %v", props)
	}
	wantQ := "$filter=singleValueExtendedProperties%2FAny%28ep%3A%20ep%2Fid%20eq%20%27String%20%7Bf844ddb7-fb76-48ce-a530-a450b2ce4221%7D%20Name%20egwKey%27%20and%20ep%2Fvalue%20eq%20%27msg-1%27%29" +
		"&$select=id,subject,start,end,isAllDay,webLink&$expand=singleValueExtendedProperties%28%24filter%3Did%20eq%20%27String%20%7Bf844ddb7-fb76-48ce-a530-a450b2ce4221%7D%20Name%20egwKey%27%29"
	if reqs := g.requests(); reqs[0] != "GET /v1.0/me/calendars/CAL1/events?"+wantQ {
		t.Fatalf("lookup request = %s", reqs[0])
	}
	// Every create request asks for times in the event's zone, so a lookup hit
	// is not reported in UTC (default zone here; an explicit one below).
	g.mu.Lock()
	prefers := append([]string(nil), g.prefers...)
	g.mu.Unlock()
	for i, p := range prefers {
		if p != `outlook.timezone="Europe/Warsaw"` {
			t.Fatalf("request %d Prefer = %q, want outlook.timezone=\"Europe/Warsaw\"", i, p)
		}
	}

	t.Run("lookup asks for the caller's time_zone", func(t *testing.T) {
		g.mu.Lock()
		n := len(g.prefers)
		g.mu.Unlock()
		code, m, raw := h.call(t, "outlook.event_create", strings.Replace(createBody, `"subject"`, `"time_zone":"America/New_York","subject"`, 1))
		wantCreated(t, code, m, raw, false)
		g.mu.Lock()
		got := g.prefers[n]
		g.mu.Unlock()
		if got != `outlook.timezone="America/New_York"` {
			t.Fatalf("lookup Prefer = %q", got)
		}
	})

	t.Run("hit on lookup page 2", func(t *testing.T) {
		g.mu.Lock()
		g.evPage = 1
		g.events["CAL1"] = append([]stubEvent{{ID: "OTHER", Key: "MSG-1"}}, g.events["CAL1"]...) // case-variant first
		g.mu.Unlock()
		code, m, raw := h.call(t, "outlook.event_create", createBody)
		if id := wantCreated(t, code, m, raw, false); id != id1 {
			t.Fatalf("page-2 hit returned %s, want %s", id, id1)
		}
	})
	t.Run("case-variant key is not a hit", func(t *testing.T) {
		code, m, raw := h.call(t, "outlook.event_create", strings.Replace(createBody, "msg-1", "Msg-1", 1))
		wantCreated(t, code, m, raw, true)
	})
	t.Run("foreign nextLink on lookup", func(t *testing.T) {
		before, _ := g.counts()
		g.mu.Lock()
		g.foreignNext = "https://evil.example/v1.0/me/x"
		g.mu.Unlock()
		if code, _, raw := h.call(t, "outlook.event_create", strings.Replace(createBody, "msg-1", "msg-9", 1)); code == 200 || !strings.Contains(raw, "refusing nextLink") {
			t.Fatalf("foreign nextLink: %d %s", code, raw)
		}
		if p, _ := g.counts(); p != before {
			t.Fatal("POST sent after a refused nextLink")
		}
	})
}

func TestOutlookGraphErrors(t *testing.T) {
	cases := []struct {
		name string
		set  func(g *graphStub)
	}{
		{"500 after store", func(g *graphStub) { g.postStatus = 500 }},
		{"connection dropped after store", func(g *graphStub) { g.postHijack = true }},
		{"201 with empty body", func(g *graphStub) { g.postEmpty = true }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := newGraphStub(t)
			h := outlookHarness(t, g, "", "")
			g.mu.Lock()
			c.set(g)
			g.mu.Unlock()
			code, m, raw := h.call(t, "outlook.event_create", createBody)
			if code == 200 || m["created"] == true || !strings.Contains(raw, "retry with the same key") {
				t.Fatalf("lost reply: %d %s", code, raw)
			}
			code, m, raw = h.call(t, "outlook.event_create", createBody)
			wantCreated(t, code, m, raw, false)
			if p, _ := g.counts(); p != 1 {
				t.Fatalf("POSTs = %d, want 1", p)
			}
		})
	}
	for _, st := range []int{500, 429} {
		g := newGraphStub(t)
		h := outlookHarness(t, g, "", "")
		g.lookupErr = st
		if code, _, raw := h.call(t, "outlook.event_create", createBody); code == 200 || !strings.Contains(raw, "returned "+strconv.Itoa(st)) {
			t.Fatalf("lookup %d: %d %s", st, code, raw)
		}
		if p, _ := g.counts(); p != 0 {
			t.Fatalf("lookup %d: POST sent", st)
		}
	}
}

func TestOutlookEventCreateConcurrent(t *testing.T) {
	t.Run("same key", func(t *testing.T) {
		g := newGraphStub(t)
		h := outlookHarness(t, g, "", "")
		inPost, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		g.onPost = func() { once.Do(func() { close(inPost); <-release }) }
		blocked := make(chan string, 1)
		h.s.calendarLockHook = func(k string) { blocked <- k }
		res := make(chan map[string]interface{}, 2)
		go func() { _, m, _ := h.call(t, "outlook.event_create", createBody); res <- m }()
		<-inPost // caller 1 holds the lock inside its POST
		go func() { _, m, _ := h.call(t, "outlook.event_create", createBody); res <- m }()
		select {
		case <-blocked: // caller 2 is waiting behind caller 1
		case <-time.After(5 * time.Second):
			t.Fatal("second caller never blocked on the per-key lock")
		}
		close(release)
		a, b := <-res, <-res
		if p, _ := g.counts(); p != 1 || a["created"] == b["created"] {
			t.Fatalf("POSTs = %d, replies %v / %v; want one POST, one created", p, a, b)
		}
	})
	t.Run("different keys run together", func(t *testing.T) {
		g := newGraphStub(t)
		h := outlookHarness(t, g, "", "")
		var arrived sync.WaitGroup
		arrived.Add(2)
		both := make(chan struct{})
		go func() { arrived.Wait(); close(both) }()
		g.onPost = func() {
			arrived.Done()
			select {
			case <-both:
			case <-time.After(5 * time.Second):
			}
		}
		h.s.calendarLockHook = func(string) { t.Error("different keys contended") }
		done := make(chan bool, 2)
		for _, k := range []string{"k-a", "k-b"} {
			body := strings.Replace(createBody, "msg-1", k, 1)
			go func() { code, _, _ := h.call(t, "outlook.event_create", body); done <- code == 200 }()
		}
		select {
		case <-both:
		case <-time.After(5 * time.Second):
			t.Fatal("the two POSTs were never in flight together")
		}
		if !<-done || !<-done {
			t.Fatal("a create failed")
		}
	})
}

func TestOutlookCalendarSelect(t *testing.T) {
	g := newGraphStub(t)
	g.cals = append(g.cals, outlookCalendar{ID: "CAL3", Name: "Dup"}, outlookCalendar{ID: "CAL4", Name: "Dup"})
	h := outlookHarness(t, g, "", "")
	body := func(sel string) string {
		return `{` + sel + `"key":"k1","subject":"s","date":"2027-01-10"}`
	}
	code, m, raw := h.call(t, "outlook.event_create", body(`"calendar_name":"School",`))
	wantCreated(t, code, m, raw, true)
	g.mu.Lock()
	n := len(g.events["CAL2"])
	g.mu.Unlock()
	if n != 1 {
		t.Fatalf("event not created in the named calendar CAL2")
	}
	for sel, want := range map[string]string{
		`"calendar_name":"school",`:                      `no calendar named \"school\"`,
		`"calendar_name":"Dup",`:                         `2 calendars named \"Dup\"; use calendar_id`,
		`"calendar_name":"School","calendar_id":"CAL2",`: "pass exactly one of calendar_id or calendar_name",
		``: "pass exactly one of calendar_id or calendar_name",
	} {
		if code, _, raw := h.call(t, "outlook.event_create", body(sel)); code == 200 || !strings.Contains(raw, want) {
			t.Errorf("%s: %d %s, want %q", sel, code, raw, want)
		}
	}
	if p, _ := g.counts(); p != 1 {
		t.Fatalf("POSTs = %d, want 1", p)
	}
}

func TestOutlookEventCreateValidation(t *testing.T) {
	g := newGraphStub(t)
	h := outlookHarness(t, g, "", "")
	base := map[string]interface{}{"calendar_id": "CAL1", "key": "k1", "subject": "s", "date": "2027-01-10"}
	with := func(kv ...interface{}) string {
		m := map[string]interface{}{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			if kv[i+1] == nil {
				delete(m, kv[i].(string))
			} else {
				m[kv[i].(string)] = kv[i+1]
			}
		}
		b, _ := json.Marshal(m)
		return string(b)
	}
	long := func(n int) string { return strings.Repeat("a", n) }
	cases := []struct{ name, body string }{
		{"key with quote", with("key", "a'b")},
		{"key too long", with("key", long(129))},
		{"calendar_id with slash", with("calendar_id", "A/B")},
		{"calendar_name too long", with("calendar_id", nil, "calendar_name", long(256))},
		{"subject missing", with("subject", nil)},
		{"subject too long", with("subject", long(256))},
		{"location too long", with("location", long(256))},
		{"body too long", with("body", long(8001))},
		{"windows time zone", with("time_zone", "Central European Standard Time")},
		{"bad date format", with("date", "10.01.2027")},
		{"impossible date", with("date", "2027-02-30")},
		{"end_date before date", with("end_date", "2027-01-09")},
		{"mixed modes", with("start", "2027-01-10T08:00", "end", "2027-01-10T09:00")},
		{"neither mode", with("date", nil)},
		{"end_date without date", with("date", nil, "end_date", "2027-01-10")},
		{"timed end equal start", with("date", nil, "start", "2027-01-10T08:00", "end", "2027-01-10T08:00")},
		{"timed end before start across midnight", with("date", nil, "start", "2027-01-10T23:30", "end", "2027-01-10T00:30")},
		{"timed start only", with("date", nil, "start", "2027-01-10T08:00")},
	}
	for _, c := range cases {
		if code, _, raw := h.call(t, "outlook.event_create", c.body); code == 200 {
			t.Errorf("%s: accepted: %s", c.name, raw)
		}
	}
	if reqs := g.requests(); len(reqs) != 0 {
		t.Fatalf("refusals reached Graph: %v", reqs)
	}
	// The bodies sent for a timed and an all-day event.
	code, m, raw := h.call(t, "outlook.event_create", with("date", nil, "key", "t1", "start", "2027-01-10T23:30", "end", "2027-01-11T00:30:15", "time_zone", "America/New_York", "location", "Room", "body", "<b>x</b>"))
	wantCreated(t, code, m, raw, true)
	code, m, raw = h.call(t, "outlook.event_create", with("key", "d1", "end_date", "2027-01-12"))
	wantCreated(t, code, m, raw, true)
	g.mu.Lock()
	timed, day := g.events["CAL1"][0].Body, g.events["CAL1"][1].Body
	g.mu.Unlock()
	js := func(v interface{}) string { b, _ := json.Marshal(v); return string(b) }
	if js(timed["start"]) != `{"dateTime":"2027-01-10T23:30:00","timeZone":"America/New_York"}` ||
		js(timed["end"]) != `{"dateTime":"2027-01-11T00:30:15","timeZone":"America/New_York"}` || timed["isAllDay"] != false ||
		js(timed["body"]) != js(map[string]string{"content": "<b>x</b>", "contentType": "text"}) || js(timed["location"]) != `{"displayName":"Room"}` {
		t.Fatalf("timed body = %s\nstart %s end %s body %s loc %s", js(timed), js(timed["start"]), js(timed["end"]), js(timed["body"]), js(timed["location"]))
	}
	if js(day["start"]) != `{"dateTime":"2027-01-10T00:00:00","timeZone":"Europe/Warsaw"}` ||
		js(day["end"]) != `{"dateTime":"2027-01-13T00:00:00","timeZone":"Europe/Warsaw"}` || day["isAllDay"] != true || day["location"] != nil {
		t.Fatalf("all-day body = %s", js(day))
	}
}

func TestOutlookEventDelete(t *testing.T) {
	g := newGraphStub(t)
	h := outlookHarness(t, g, "", "")
	seed := func(cal string, evs ...stubEvent) {
		g.mu.Lock()
		g.events[cal] = append(g.events[cal], evs...)
		g.mu.Unlock()
	}
	seed("CAL1", stubEvent{ID: "E1", Key: "k1"}, stubEvent{ID: "E2", Key: "k2"}, stubEvent{ID: "E3", Key: "k2"}, stubEvent{ID: "E4", Key: "k3"}, stubEvent{ID: "E5", Key: "k3"})
	seed("CAL2", stubEvent{ID: "X1", Key: "k1"})
	del := func(key string) (int, map[string]interface{}, string) {
		return h.call(t, "outlook.event_delete", `{"calendar_id":"CAL1","key":"`+key+`"}`)
	}
	if code, m, raw := del("k1"); code != 200 || m["deleted"] != true || m["count"] != 1.0 {
		t.Fatalf("delete k1: %d %s", code, raw)
	}
	if reqs := g.requests(); reqs[len(reqs)-1] != "DELETE /v1.0/me/calendars/CAL1/events/E1?" {
		t.Fatalf("DELETE request = %s", reqs[len(reqs)-1])
	}
	g.mu.Lock()
	other := len(g.events["CAL2"])
	g.mu.Unlock()
	if other != 1 {
		t.Fatal("the same key in another calendar was deleted")
	}
	_, d0 := g.counts()
	if code, m, raw := del("nope"); code != 200 || m["deleted"] != false || m["count"] != 0.0 {
		t.Fatalf("unknown key: %d %s", code, raw)
	}
	g.mu.Lock()
	g.evPage = 1 // the second hit is on lookup page 2
	g.mu.Unlock()
	if code, m, raw := del("k2"); code != 200 || m["count"] != 2.0 {
		t.Fatalf("two hits: %d %s", code, raw)
	}
	if _, d1 := g.counts(); d1 != d0+2 {
		t.Fatalf("DELETEs = %d, want %d", d1, d0+2)
	}
	g.mu.Lock()
	g.evPage = 0
	g.deleteErr["E4"] = 404 // already gone: counted
	g.deleteErr["E5"] = 500
	g.mu.Unlock()
	if code, _, raw := del("k3"); code == 200 || !strings.Contains(raw, "deleted 1 of 2 events") {
		t.Fatalf("500 on the second DELETE: %d %s", code, raw)
	}
}

// graphTokenEndpoint is a stub OAuth token endpoint answering with status and body, counting hits.
func graphTokenEndpoint(t *testing.T, status int, body string) (*httptest.Server, *atomic.Int32) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func TestOutlookCalendarOAuthRefresh(t *testing.T) {
	const okToken = `{"access_token":"new-access","refresh_token":"r2-rotated"}`
	isGet := func(r *http.Request) bool { return r.Method == http.MethodGet && r.URL.Query().Get("$skip") == "" }
	steps := []struct {
		name, op, body string
		reject         func(r *http.Request) bool
		calPage, evPg  int
	}{
		{"list", "outlook.calendars", `{}`, isGet, 0, 0},
		{"list page 2", "outlook.calendars", `{}`, func(r *http.Request) bool { return r.URL.Query().Get("$skip") != "" }, 1, 0},
		{"lookup", "outlook.event_create", createBody, isGet, 0, 0},
		{"POST", "outlook.event_create", createBody, func(r *http.Request) bool { return r.Method == http.MethodPost }, 0, 0},
		{"DELETE", "outlook.event_delete", `{"calendar_id":"CAL1","key":"msg-1"}`, func(r *http.Request) bool { return r.Method == http.MethodDelete }, 0, 0},
	}
	for _, st := range steps {
		t.Run(st.name, func(t *testing.T) {
			g := newGraphStub(t)
			g.valid["new-access"] = true
			g.calPage = st.calPage
			if st.op == "outlook.event_delete" {
				g.events["CAL1"] = []stubEvent{{ID: "E1", Key: "msg-1"}}
			}
			tok, hits := graphTokenEndpoint(t, 200, okToken)
			h := outlookHarness(t, g, tok.URL, "")
			var logs syncBuf
			h.s.logger = zerolog.New(&logs).Level(zerolog.DebugLevel)
			g.reject = st.reject
			code, _, raw := h.call(t, st.op, st.body)
			if code != 200 || hits.Load() != 1 {
				t.Fatalf("%d %s; token endpoint hits %d, want success after one refresh", code, raw, hits.Load())
			}
			// The retry carried the refreshed token, and both new secrets were stored.
			g.mu.Lock()
			last := g.auths[len(g.auths)-1]
			g.mu.Unlock()
			acc, _ := h.store.Resolve("w", "outlook-calendar")
			ref, _ := h.store.Resolve("w", "outlook-calendar-refresh")
			if last != "Bearer new-access" || string(acc) != "new-access" || string(ref) != "r2-rotated" {
				t.Fatalf("after refresh: last auth %q, stored access %q, refresh %q", last, acc, ref)
			}
			if st.name == "list page 2" {
				reqs := g.requests()
				if !strings.Contains(reqs[1], "skip=1") || reqs[1] != reqs[2] {
					t.Fatalf("page-2 retry went to %v", reqs)
				}
			}
			if st.name == "POST" {
				g.mu.Lock()
				n := len(g.events["CAL1"])
				g.mu.Unlock()
				if n != 1 {
					t.Fatalf("stored events = %d, want 1", n)
				}
			}
			for _, secret := range []string{"old", "new-access", "r1", "r2-rotated"} {
				if strings.Contains(raw, "Bearer "+secret) || strings.Contains(logs.String(), secret+`"`) || strings.Contains(logs.String(), "Bearer") {
					t.Fatalf("token %q leaked: reply %s log %s", secret, raw, logs.String())
				}
			}
		})
	}
	t.Run("still 401 then cooldown", func(t *testing.T) {
		g := newGraphStub(t)
		g.valid["new-access"] = true
		tok, hits := graphTokenEndpoint(t, 200, okToken)
		h := outlookHarness(t, g, tok.URL, "")
		g.reject, g.rejectSticky = func(r *http.Request) bool { return r.Method == http.MethodPost }, true
		if code, _, raw := h.call(t, "outlook.event_create", createBody); code == 200 || !strings.Contains(raw, "still returned 401 after OAuth token") { // "refresh" may be taint-redacted by other tests' secrets
			t.Fatalf("second 401: %d %s", code, raw)
		}
		if code, _, raw := h.call(t, "outlook.event_create", createBody); code == 200 || !strings.Contains(raw, "skipped (cooldown)") || hits.Load() != 1 {
			t.Fatalf("inside cooldown: %d %s, token hits %d", code, raw, hits.Load())
		}
	})
	t.Run("invalid_grant", func(t *testing.T) {
		g := newGraphStub(t)
		tok, _ := graphTokenEndpoint(t, 400, `{"error":"invalid_grant"}`)
		h := outlookHarness(t, g, tok.URL, "")
		g.reject = isGet
		if code, _, raw := h.call(t, "outlook.calendars", `{}`); code == 200 || !strings.Contains(raw, "returned 401; OAuth token") || !strings.Contains(raw, ` failed"`) || strings.Contains(raw, "r1") {
			t.Fatalf("refresh failure: %d %s", code, raw)
		}
	})
	t.Run("no oauth block", func(t *testing.T) {
		g := newGraphStub(t)
		h := outlookHarness(t, g, "", "")
		g.reject = isGet
		if code, _, raw := h.call(t, "outlook.calendars", `{}`); code == 200 || !strings.Contains(raw, "returned 401") {
			t.Fatalf("plain 401: %d %s", code, raw)
		}
	})
}

func TestOutlookCalendarGates(t *testing.T) {
	g := newGraphStub(t)
	tok, hits := graphTokenEndpoint(t, 200, `{}`)
	h := outlookHarness(t, g, tok.URL, "")
	r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/w/op/outlook.event_create?dry_run=true", strings.NewReader(createBody))
	r.Header.Set("Authorization", "Bearer "+credAgentTok)
	w := httptest.NewRecorder()
	h.s.ServeHTTP(w, r)
	if w.Code != 200 || len(g.requests()) != 0 || hits.Load() != 0 {
		t.Fatalf("dry run: %d %s; graph requests %v, token hits %d", w.Code, w.Body.String(), g.requests(), hits.Load())
	}
	// Dry-run applies the ops file's param checks: a quote in key is refused.
	r = httptest.NewRequest(http.MethodPost, "/v1/workspaces/w/op/outlook.event_create?dry_run=true", strings.NewReader(strings.Replace(createBody, "msg-1", "a'b", 1)))
	r.Header.Set("Authorization", "Bearer "+credAgentTok)
	w = httptest.NewRecorder()
	h.s.ServeHTTP(w, r)
	if w.Code != 403 || !strings.Contains(w.Body.String(), `"validation"`) || len(g.requests()) != 0 {
		t.Fatalf("dry run with a bad key: %d %s", w.Code, w.Body.String())
	}
	// The audit record of a real create keeps the key. audit.Init is process-global
	// (first call wins), so its dir may be an earlier test's removed TempDir.
	if err := os.MkdirAll(audit.GetLogger().Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest(http.MethodPost, "/v1/workspaces/w/op/outlook.event_create", strings.NewReader(createBody))
	r.Header.Set("Authorization", "Bearer "+credAgentTok)
	w = httptest.NewRecorder()
	h.s.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"created":true`) {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	recs := auditRecords(t, w.Header().Get("X-Request-ID"))
	if len(recs) == 0 || recs[0].Params["key"] != "msg-1" {
		t.Fatalf("audit records %+v, want key msg-1", recs)
	}
	// A disabled site is denied.
	g2 := newGraphStub(t)
	h2 := outlookHarness(t, g2, "", "        disabled: true\n")
	if code, m, raw := h2.call(t, "outlook.event_create", createBody); code != 403 || m["rule"] != "disabled" || len(g2.requests()) != 0 {
		t.Fatalf("disabled: %d %s", code, raw)
	}
}
