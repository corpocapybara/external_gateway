package uonet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/external_gateway/internal/connectors/sessioncache"
	"github.com/external_gateway/internal/policy"
)

const testGUID = "0a1b2c3d-4e5f-6789-abcd-ef0123456789"

// call runs one action through Run on a fresh cache over the fake.
func (f *fake) call(action string, params map[string]interface{}) ([]byte, error) {
	return f.callOn(NewSessions(), action, params)
}

// callOn runs action on a shared cache, so a session can outlive one call.
func (f *fake) callOn(cache *sessioncache.Cache[*Session], action string, params map[string]interface{}) ([]byte, error) {
	var attempts atomic.Int32
	return Run(context.Background(), cache, Key("ws", "uonet", "prod"), f.loginFn(&attempts, f.opts()), action, params)
}

func jsonEq(t *testing.T, got, want string) {
	t.Helper()
	var g, w interface{}
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("got %q: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("want %q: %v", want, err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("body %s, want %s", got, want)
	}
}

func TestOpRequests(t *testing.T) {
	const stu, msg = "uonetplus-uczen.edu.test", "uonetplus-wiadomosciplus.edu.test"
	for _, tc := range []struct {
		name   string
		action string
		params map[string]interface{}
		method string
		host   string
		path   string // path with query
		body   string // JSON, "" for none
	}{
		{"students", "students", nil, "POST", stu, "/gdansk/inst1/UczenDziennik.mvc/Get", `{}`},
		{"grades default period", "grades", nil, "POST", stu, "/gdansk/inst1/Oceny.mvc/Get", `{"okres":11}`},
		{"grades period 12", "grades", map[string]interface{}{"period": float64(12)}, "POST", stu, "/gdansk/inst1/Oceny.mvc/Get", `{"okres":12}`},
		{"attendance today (Wednesday)", "attendance", nil, "POST", stu, "/gdansk/inst1/Frekwencja.mvc/Get", `{"idTypWpisuFrekwencji":-1,"data":"2026-11-23T00:00:00"}`},
		{"timetable Thursday", "timetable", map[string]interface{}{"date": "2026-11-26"}, "POST", stu, "/gdansk/inst1/PlanZajec.mvc/Get", `{"data":"2026-11-23T00:00:00"}`},
		{"timetable Sunday", "timetable", map[string]interface{}{"date": "2026-11-29"}, "POST", stu, "/gdansk/inst1/PlanZajec.mvc/Get", `{"data":"2026-11-23T00:00:00"}`},
		{"timetable Monday", "timetable", map[string]interface{}{"date": "2026-11-30"}, "POST", stu, "/gdansk/inst1/PlanZajec.mvc/Get", `{"data":"2026-11-30T00:00:00"}`},
		{"exams", "exams", map[string]interface{}{"date": "2026-12-02"}, "POST", stu, "/gdansk/inst1/Sprawdziany.mvc/Get", `{"data":"2026-11-30T00:00:00","rokSzkolny":2026}`},
		{"homework", "homework", map[string]interface{}{"date": "2026-12-05"}, "POST", stu, "/gdansk/inst1/Homework.mvc/Get", `{"date":"2026-11-30T00:00:00","schoolYear":2026,"statusFilter":-1}`},
		{"mailboxes", "mailboxes", nil, "GET", msg, "/gdansk/api/Skrzynki", ""},
		{"messages defaults", "messages", nil, "GET", msg, "/gdansk/api/Odebrane?idLastWiadomosc=0&pageSize=50", ""},
		{"messages params", "messages", map[string]interface{}{"last_id": float64(5), "page_size": float64(20)}, "GET", msg, "/gdansk/api/Odebrane?idLastWiadomosc=5&pageSize=20", ""},
		{"message", "message", map[string]interface{}{"api_global_key": testGUID}, "GET", msg, "/gdansk/api/WiadomoscSzczegoly?apiGlobalKey=" + testGUID, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			out, err := f.call(tc.action, tc.params)
			if err != nil {
				t.Fatal(err)
			}
			var r rec
			found := false
			for _, q := range f.requests() {
				if q.host == tc.host && q.uri == tc.path && q.method == tc.method {
					r, found = q, true
				}
			}
			if !found {
				t.Fatalf("no %s %s%s in %+v", tc.method, tc.host, tc.path, f.requests())
			}
			if tc.body == "" && r.body != "" {
				t.Errorf("unexpected body %q", r.body)
			}
			if tc.body != "" {
				jsonEq(t, r.body, tc.body)
			}
			// The result shape: student {"data": ...}, messages {"<name>": ...}.
			var res map[string]json.RawMessage
			if err := json.Unmarshal(out, &res); err != nil || len(res) != 1 {
				t.Fatalf("result %s: %v", out, err)
			}
			key := "data"
			if tc.host == msg {
				key = tc.action
			}
			if _, ok := res[key]; !ok {
				t.Errorf("result %s has no %q", out, key)
			}
			if tc.action == "message" {
				assertBoxesBeforeDetail(t, f) // EG0101 D4
			}
		})
	}

	// Default period (dates only, inclusive; today in Europe/Warsaw).
	periods := `[{"Id":1,"NumerOkresu":1,"DataOd":"2026-09-01T00:00:00","DataDo":"2026-12-31T00:00:00"},
	 {"Id":2,"NumerOkresu":2,"DataOd":"2027-01-01T00:00:00","DataDo":"2027-02-20T00:00:00"},
	 {"Id":3,"NumerOkresu":3,"DataOd":"2027-03-01T00:00:00","DataDo":"2027-06-30T00:00:00"}]`
	for _, tc := range []struct {
		name string
		now  time.Time
		want int
	}{
		{"inside a period", time.Date(2027, 3, 10, 9, 0, 0, 0, time.UTC), 3},
		{"first day (inclusive)", time.Date(2026, 9, 1, 9, 0, 0, 0, time.UTC), 1},
		{"last day (inclusive)", time.Date(2027, 2, 20, 23, 0, 0, 0, time.UTC), 2},
		{"in a gap: the latest that started", time.Date(2027, 2, 25, 9, 0, 0, 0, time.UTC), 2},
		{"before the first", time.Date(2026, 8, 20, 9, 0, 0, 0, time.UTC), 1},
		{"after the last", time.Date(2027, 8, 20, 9, 0, 0, 0, time.UTC), 3},
		{"Warsaw date, not UTC", time.Date(2026, 12, 31, 23, 30, 0, 0, time.UTC), 2},
	} {
		t.Run("period "+tc.name, func(t *testing.T) {
			f := newFake(t)
			f.students = strings.Replace(studentsJSON, `"Okresy":[{"Id":11`, `"Okresy":`+periods+`,"X":[{"Id":11`, 1)
			opts := f.opts()
			opts.Now = func() time.Time { return tc.now }
			s, err := Login(context.Background(), testBase, testUser, testPassword, opts)
			if err != nil {
				t.Fatal(err)
			}
			out, err := s.Do(context.Background(), "grades", nil)
			if err != nil {
				t.Fatal(err)
			}
			var res struct {
				Data struct{ Body struct{ Okres int } }
			}
			if err := json.Unmarshal(out, &res); err != nil || res.Data.Body.Okres != tc.want {
				t.Fatalf("grades result %s (%v), want okres %d", out, err, tc.want)
			}
		})
	}
	if _, err := defaultPeriod(nil, "2026-11-25"); err == nil {
		t.Error("no periods must be an error")
	}
	// A period that is not the child's is refused, naming the child's ids.
	f := newFake(t)
	_, err := f.call("grades", map[string]interface{}{"period": float64(99)})
	if err == nil || !strings.Contains(err.Error(), "period 99") || !strings.Contains(err.Error(), "11, 12") {
		t.Errorf("foreign period: %v", err)
	}
}

func TestStudentSelection(t *testing.T) {
	cookieFor := func(f *fake) string {
		r, ok := f.last("uonetplus-uczen.edu.test", "/gdansk/inst1/Frekwencja.mvc")
		if !ok {
			t.Fatal("no attendance request")
		}
		return r.cookie
	}
	wantAll := func(t *testing.T, cookie string, kv ...string) {
		t.Helper()
		for _, w := range kv {
			if !strings.Contains(cookie, w) {
				t.Errorf("cookie header %q lacks %s", cookie, w)
			}
		}
		if strings.Contains(cookie, "idBiezacyUczen=999") {
			t.Errorf("the server-set child cookie was sent: %q", cookie)
		}
	}
	t.Run("default is the first child with a school diary", func(t *testing.T) {
		f := newFake(t)
		if _, err := f.call("attendance", nil); err != nil {
			t.Fatal(err)
		}
		wantAll(t, cookieFor(f), "idBiezacyUczen=1001", "idBiezacyDziennik=501", "idBiezacyDziennikPrzedszkole=0", "idBiezacyDziennikWychowankowie=0", "biezacyRokSzkolny=2026")
	})
	t.Run("a preschool child chosen explicitly", func(t *testing.T) {
		f := newFake(t)
		if _, err := f.call("attendance", map[string]interface{}{"student": float64(1002)}); err != nil {
			t.Fatal(err)
		}
		wantAll(t, cookieFor(f), "idBiezacyUczen=1002", "idBiezacyDziennik=0", "idBiezacyDziennikPrzedszkole=601", "biezacyRokSzkolny=2026")
	})
	t.Run("unknown student: error naming the ids, no data call", func(t *testing.T) {
		f := newFake(t)
		_, err := f.call("attendance", map[string]interface{}{"student": float64(4242)})
		if err == nil || !strings.Contains(err.Error(), "student 4242 not found (one of 1001, 1002)") {
			t.Fatalf("error %v", err)
		}
		if _, ok := f.last("uonetplus-uczen.edu.test", "/gdansk/inst1/Frekwencja.mvc"); ok {
			t.Error("a data call was made")
		}
	})
	t.Run("no child with a school diary", func(t *testing.T) {
		f := newFake(t)
		f.students = strings.Replace(studentsJSON, `"IdDziennik":501`, `"IdDziennik":0`, 1)
		_, err := f.call("attendance", nil)
		if err == nil || !strings.Contains(err.Error(), "no child with a school diary (students: 1001, 1002)") {
			t.Fatalf("error %v", err)
		}
		if _, ok := f.last("uonetplus-uczen.edu.test", "/gdansk/inst1/Frekwencja.mvc"); ok {
			t.Error("a data call was made")
		}
		if _, err := f.call("attendance", map[string]interface{}{"student": float64(1001)}); err != nil {
			t.Fatalf("explicit student: %v", err)
		}
	})
}

func TestOpsFileParams(t *testing.T) {
	reg, err := policy.NewRegistry("../../../config.example/operations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"students": nil, "grades": {"student", "period"}, "attendance": {"student", "date"},
		"timetable": {"student", "date"}, "exams": {"student", "date"}, "homework": {"student", "date"},
		"mailboxes": nil, "messages": {"last_id", "page_size"}, "message": {"api_global_key"},
	}
	if len(want) != len(endpoints) {
		t.Fatalf("%d ops expected, %d endpoints", len(want), len(endpoints))
	}
	for action, params := range want {
		op, ok := reg.Get("uonet." + action)
		if !ok {
			t.Errorf("uonet.%s missing", action)
			continue
		}
		if op.Connector != "uonet" || op.Site != "uonet" || op.Path != action || op.Method != endpoints[action].method {
			t.Errorf("uonet.%s: connector %q site %q path %q method %q", action, op.Connector, op.Site, op.Path, op.Method)
		}
		if def := op.Params["env"]; def.Type != "string" || !def.Required {
			t.Errorf("uonet.%s: env param %+v", action, def)
		}
		if len(op.Params) != len(params)+1 {
			t.Errorf("uonet.%s: params %v, want env and %v", action, op.Params, params)
		}
		for _, p := range params {
			if _, ok := op.Params[p]; !ok {
				t.Errorf("uonet.%s: param %s missing", action, p)
			}
		}
	}
	get := func(id string) *policy.Operation {
		op, _ := reg.Get(id)
		return op
	}
	if d := get("uonet.timetable").Params["date"]; d.Type != "string" || d.Pattern != "^[0-9]{4}-[0-9]{2}-[0-9]{2}$" {
		t.Errorf("date def %+v", d)
	}
	if d := get("uonet.message").Params["api_global_key"]; d.Type != "string" || !d.Required || d.Pattern == "" {
		t.Errorf("api_global_key def %+v", d)
	}
	if d := get("uonet.messages").Params["page_size"]; d.Type != "int" || d.Max != 100 || d.Min != 1 {
		t.Errorf("page_size def %+v", d)
	}
	for _, id := range []string{"uonet.grades"} {
		if d := get(id).Params["student"]; d.Type != "int" {
			t.Errorf("%s student def %+v", id, d)
		}
	}
	if d := get("uonet.grades").Params["period"]; d.Type != "int" {
		t.Errorf("period def %+v", d)
	}
	if d := get("uonet.messages").Params["last_id"]; d.Type != "int" {
		t.Errorf("last_id def %+v", d)
	}

	for _, tc := range []struct {
		op     string
		params map[string]interface{}
		ok     bool
	}{
		{"uonet.timetable", map[string]interface{}{"env": "p", "date": "2026-11-25", "student": float64(1)}, true},
		{"uonet.timetable", map[string]interface{}{"env": "p", "date": "2026-1-25"}, false},
		{"uonet.timetable", map[string]interface{}{"env": "p", "date": "2026-11-25T00:00:00"}, false},
		{"uonet.timetable", map[string]interface{}{"env": "p", "date": "../x"}, false},
		{"uonet.timetable", map[string]interface{}{"env": "p", "student": "1"}, false},
		{"uonet.grades", map[string]interface{}{"env": "p", "period": "x"}, false},
		{"uonet.grades", map[string]interface{}{"env": "p", "period": float64(3)}, true},
		{"uonet.messages", map[string]interface{}{"env": "p", "page_size": float64(100), "last_id": float64(0)}, true},
		{"uonet.messages", map[string]interface{}{"env": "p", "page_size": float64(101)}, false},
		{"uonet.messages", map[string]interface{}{"env": "p", "last_id": "1"}, false},
		{"uonet.message", map[string]interface{}{"env": "p", "api_global_key": testGUID}, true},
		{"uonet.message", map[string]interface{}{"env": "p", "api_global_key": "../" + testGUID}, false},
		{"uonet.message", map[string]interface{}{"env": "p", "api_global_key": testGUID + "/x"}, false},
		{"uonet.message", map[string]interface{}{"env": "p"}, false},
		{"uonet.students", map[string]interface{}{"env": "p", "path": "/etc"}, false},
		{"uonet.students", map[string]interface{}{}, false},
	} {
		err := reg.ValidateParams(get(tc.op), tc.params, nil)
		if (err == nil) != tc.ok {
			t.Errorf("%s %v: error %v, want ok=%v", tc.op, tc.params, err, tc.ok)
		}
	}
	if err := reg.ValidateParams(get("uonet.messages"), map[string]interface{}{"env": "p", "page_size": float64(0)}, nil); err == nil {
		t.Error("page_size 0 must be refused by policy")
	}
	// The connector refuses it too.
	if _, err := parseArgs("messages", map[string]interface{}{"page_size": float64(0)}); err == nil {
		t.Error("page_size 0 must be refused by the connector")
	}
}

func TestEndpointAllowlist(t *testing.T) {
	badValues := map[string][]interface{}{
		"student":        {"-0", "+1", " 1", math.Copysign(0, -1), "1/../2", "%2e", "1?x=2", "1.5", float64(1.5), float64(-1), "https://evil.example/", true},
		"period":         {"1/2", "..", "0x10", "1&x=2"},
		"last_id":        {"1&pageSize=1", "-1", "../1"},
		"page_size":      {"5/../", float64(0), float64(101), "1000", "1e2"},
		"date":           {"2026-11-25/../x", "../..", "2026-11-25?x", "%2e%2e", "2026-13-40", "2026-11-25T00:00:00", "26-11-25", float64(20261125)},
		"api_global_key": {"..", "%2e%2e", "https://evil.example/x", testGUID + "/x", testGUID + "?a=b", "/" + testGUID, "evil.example", strings.ToUpper(testGUID) + "%2e"},
	}
	actionFor := map[string]string{"student": "attendance", "period": "grades", "last_id": "messages", "page_size": "messages", "date": "timetable", "api_global_key": "message"}
	f := newFake(t)
	var attempts atomic.Int32
	login := f.loginFn(&attempts, f.opts())
	cache := NewSessions()
	run := func(action string, params map[string]interface{}) error {
		_, err := Run(context.Background(), cache, Key("ws", "uonet", "prod"), login, action, params)
		return err
	}
	for _, action := range []string{"nope", "", "../students", "students/../x", "Oceny.mvc/Get", "api/Skrzynki", "https://evil.example/", "GRADES", "grades ", "%2e%2e"} {
		if err := run(action, nil); err == nil || !strings.Contains(err.Error(), "unknown action") {
			t.Errorf("action %q: error %v", action, err)
		}
	}
	for name, vals := range badValues {
		for _, v := range vals {
			params := map[string]interface{}{name: v}
			if name == "api_global_key" {
				params["api_global_key"] = v
			}
			if err := run(actionFor[name], params); err == nil {
				t.Errorf("%s=%v: accepted", name, v)
			}
		}
	}
	if attempts.Load() != 0 || len(f.requests()) != 0 {
		t.Fatalf("a refused call reached the upstream: %d logins, %d requests", attempts.Load(), len(f.requests()))
	}
	// A key does not smuggle a path or host: a valid call only touches table paths.
	for action := range endpoints {
		params := map[string]interface{}{}
		if action == "message" {
			params["api_global_key"] = testGUID
		}
		if err := run(action, params); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	allowed := map[string]bool{}
	for _, ep := range endpoints {
		if ep.module == moduleStudent {
			allowed["uonetplus-uczen.edu.test/gdansk/inst1/"+ep.path] = true
		} else {
			allowed["uonetplus-wiadomosciplus.edu.test/gdansk/"+ep.path] = true
		}
	}
	for _, r := range f.requests() {
		if !strings.HasSuffix(r.uri, "LoginEndpoint.aspx") && (r.host == "uonetplus-uczen.edu.test" || r.host == "uonetplus-wiadomosciplus.edu.test") {
			u, _ := url.Parse(r.uri)
			if !allowed[r.host+u.Path] {
				t.Errorf("request outside the table: %s%s", r.host, r.uri)
			}
		}
	}
	if len(endpoints) != 9 {
		t.Errorf("%d endpoints, want 9", len(endpoints))
	}
}

func TestRelogin(t *testing.T) {
	expired := map[string]func(w http.ResponseWriter, r *http.Request){
		"302": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://cufs.edu.test/gdansk/FS/LS?m=x", http.StatusFound)
		},
		"401":  func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
		"html": func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "\xef\xbb\xbf  <html>sign in</html>") },
		// Messages module only (EG0095); a student 409 is a plain error (TestUpstreamFailures).
		"409": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusConflict) },
	}
	for _, mod := range []struct {
		name, action string
		params       map[string]interface{}
		host, marker string
	}{
		{"student", "attendance", nil, "uonetplus-uczen.edu.test", "Frekwencja.mvc"},
		{"messages", "mailboxes", nil, "uonetplus-wiadomosciplus.edu.test", "api/Skrzynki"},
	} {
		for kind, answer := range expired {
			if kind == "409" && mod.name == "student" {
				continue
			}
			for _, failures := range []int{1, 2} {
				t.Run(fmt.Sprintf("%s %s x%d", mod.name, kind, failures), func(t *testing.T) {
					f := newFake(t)
					var armed atomic.Bool
					var n atomic.Int32
					f.dataHook = func(w http.ResponseWriter, r *http.Request, host string) bool {
						if armed.Load() && host == mod.host && strings.Contains(r.URL.Path, mod.marker) && int(n.Add(1)) <= failures {
							answer(w, r)
							return true
						}
						return false
					}
					// Warm up a session, then age it past freshLogin (EG0078).
					cache := NewSessions()
					if _, err := f.callOn(cache, mod.action, mod.params); err != nil {
						t.Fatalf("warm-up: %v", err)
					}
					f.advance(61 * time.Second)
					base := f.loginCount()
					armed.Store(true)
					out, err := f.callOn(cache, mod.action, mod.params)
					logins := f.loginCount() - base
					if failures == 1 {
						if err != nil || logins != 1 || n.Load() != 2 {
							t.Fatalf("one expiry: %v, %d new logins, %d data calls, %s", err, logins, n.Load(), out)
						}
						return
					}
					if !errors.Is(err, errFreshExpiry) || logins != 1 || n.Load() != 2 {
						t.Fatalf("two expiries: %v, %d new logins, %d data calls", err, logins, n.Load())
					}
				})
			}
		}
		for name, body := range map[string]string{"empty": "", "null": "null"} {
			t.Run(mod.name+" "+name+" body is an error without relogin", func(t *testing.T) {
				f := newFake(t)
				f.dataHook = func(w http.ResponseWriter, r *http.Request, host string) bool {
					if host == mod.host && strings.Contains(r.URL.Path, mod.marker) {
						fmt.Fprint(w, body)
						return true
					}
					return false
				}
				if _, err := f.call(mod.action, mod.params); err == nil || f.logins != 1 {
					t.Fatalf("%v, %d logins", err, f.logins)
				}
			})
		}
	}
}

// EG0078: a session answered as expired within freshLogin of its login is not
// logged in again; it stays cached until it is old enough, then one relogin.
func TestFreshSessionExpiry(t *testing.T) {
	f := newFake(t)
	var armed atomic.Bool
	f.dataHook = func(w http.ResponseWriter, r *http.Request, host string) bool {
		if armed.Load() && host == "uonetplus-wiadomosciplus.edu.test" && strings.Contains(r.URL.Path, "api/Skrzynki") {
			fmt.Fprint(w, "<html>sign in</html>")
			return true
		}
		return false
	}
	cache := NewSessions()
	if _, err := f.callOn(cache, "mailboxes", nil); err != nil {
		t.Fatalf("warm-up: %v", err)
	}
	k := Key("ws", "uonet", "prod")
	noLogin := func() (*Session, error) { return nil, errors.New("unexpected login") }
	first, err := cache.Get(k, noLogin)
	if err != nil {
		t.Fatalf("no cached session after warm-up: %v", err)
	}
	base := f.loginCount()
	armed.Store(true)
	// 0 s, 30 s and 59 s after the login: no new login.
	for i, step := range []time.Duration{0, 30 * time.Second, 29 * time.Second} {
		f.advance(step)
		_, err := f.callOn(cache, "mailboxes", nil)
		if !errors.Is(err, errFreshExpiry) || err.Error() != "uonet session expired within 60 s of its login; no new login until it is 60 s old" {
			t.Fatalf("call %d: %v, want the fresh-session error", i+1, err)
		}
		if errors.Is(err, ErrSessionExpired) || errors.Is(err, ErrLoginRefused) {
			t.Fatalf("call %d: the fresh-session error wraps %v", i+1, err)
		}
		if n := f.loginCount() - base; n != 0 {
			t.Fatalf("call %d: %d new logins, want 0", i+1, n)
		}
		if s, err := cache.Get(k, noLogin); err != nil || s != first {
			t.Fatalf("call %d: the session left the cache (%v)", i+1, err)
		}
	}
	f.advance(2 * time.Second) // 61 s after the login
	if _, err := f.callOn(cache, "mailboxes", nil); !errors.Is(err, errFreshExpiry) {
		t.Fatalf("after 61 s: %v, want the fresh-session error from the new session", err)
	}
	if n := f.loginCount() - base; n != 1 {
		t.Fatalf("after 61 s: %d new logins, want 1", n)
	}
	if s, err := cache.Get(k, noLogin); err != nil || s == first {
		t.Fatalf("after 61 s: the old session was not replaced (%v)", err)
	}

	// Exactly 60 s old is no longer fresh: one relogin, which then succeeds.
	t.Run("boundary 60 s", func(t *testing.T) {
		f := newFake(t)
		var armed atomic.Bool
		var n atomic.Int32
		f.dataHook = func(w http.ResponseWriter, r *http.Request, host string) bool {
			if armed.Load() && host == "uonetplus-wiadomosciplus.edu.test" && strings.Contains(r.URL.Path, "api/Skrzynki") && n.Add(1) == 1 {
				fmt.Fprint(w, "<html>sign in</html>")
				return true
			}
			return false
		}
		cache := NewSessions()
		if _, err := f.callOn(cache, "mailboxes", nil); err != nil {
			t.Fatalf("warm-up: %v", err)
		}
		f.advance(freshLogin)
		base := f.loginCount()
		armed.Store(true)
		if _, err := f.callOn(cache, "mailboxes", nil); err != nil || f.loginCount()-base != 1 {
			t.Fatalf("at 60 s: %v, %d new logins, want success after 1", err, f.loginCount()-base)
		}
	})

	// A session this call logged in is not logged in again even when the clock
	// passes freshLogin during the call (a slow data call): without the attempt
	// guard it would log in on every expiry.
	t.Run("logged in by this call", func(t *testing.T) {
		f := newFake(t)
		var armed atomic.Bool
		var n atomic.Int32
		f.dataHook = func(w http.ResponseWriter, r *http.Request, host string) bool {
			if armed.Load() && host == "uonetplus-wiadomosciplus.edu.test" && strings.Contains(r.URL.Path, "api/Skrzynki") && n.Add(1) <= 2 {
				f.advance(61 * time.Second)
				fmt.Fprint(w, "<html>sign in</html>")
				return true
			}
			return false
		}
		cache := NewSessions()
		if _, err := f.callOn(cache, "mailboxes", nil); err != nil {
			t.Fatalf("warm-up: %v", err)
		}
		f.advance(61 * time.Second)
		base := f.loginCount()
		armed.Store(true)
		if _, err := f.callOn(cache, "mailboxes", nil); !errors.Is(err, errFreshExpiry) || f.loginCount()-base != 1 || n.Load() != 2 {
			t.Fatalf("%v, %d new logins, %d data calls; want the fresh-session error after 1 login and 2 calls", err, f.loginCount()-base, n.Load())
		}
	})
}

func TestUpstreamFailures(t *testing.T) {
	big := `"` + strings.Repeat("a", maxBodyBytes) + `"`
	for _, tc := range []struct {
		name   string
		action string
		params map[string]interface{}
		answer func(w http.ResponseWriter)
		want   string
		logins int
	}{
		{"success false with a message", "timetable", nil, func(w http.ResponseWriter) {
			fmt.Fprint(w, `{"data":null,"success":false,"feedback":{"Message":"Brak dostepu do planu"}}`)
		}, "uonet timetable: Brak dostepu do planu", 1},
		{"success false, empty message", "timetable", nil, func(w http.ResponseWriter) {
			fmt.Fprint(w, `{"data":null,"success":false,"feedback":{"Message":""}}`)
		}, "uonet timetable: request failed", 1},
		{"success false, no feedback", "timetable", nil, func(w http.ResponseWriter) {
			fmt.Fprint(w, `{"data":null,"success":false}`)
		}, "uonet timetable: request failed", 1},
		{"success missing", "timetable", nil, func(w http.ResponseWriter) { fmt.Fprint(w, `{"data":[1]}`) }, "request failed", 1},
		{"malformed JSON", "timetable", nil, func(w http.ResponseWriter) { fmt.Fprint(w, `{"data":[1,`) }, "not valid JSON", 1},
		{"non-envelope JSON", "timetable", nil, func(w http.ResponseWriter) { fmt.Fprint(w, `[1,2]`) }, "unexpected response shape", 1},
		{"student 500", "timetable", nil, func(w http.ResponseWriter) { w.WriteHeader(500) }, "status 500", 1},
		{"student 403", "timetable", nil, func(w http.ResponseWriter) { w.WriteHeader(403) }, "status 403", 1},
		{"student 404", "timetable", nil, func(w http.ResponseWriter) { w.WriteHeader(404) }, "status 404", 1},
		{"student 409", "timetable", nil, func(w http.ResponseWriter) { w.WriteHeader(409) }, "status 409", 1},
		{"messages 409", "mailboxes", nil, func(w http.ResponseWriter) { w.WriteHeader(409) }, "expired within 60 s of its login", 1},
		{"messages HTML", "mailboxes", nil, func(w http.ResponseWriter) { fmt.Fprint(w, "<html>Error</html>") }, "expired within 60 s of its login", 1},
		{"messages 500", "mailboxes", nil, func(w http.ResponseWriter) { w.WriteHeader(502) }, "status 502", 1},
		{"messages malformed", "messages", nil, func(w http.ResponseWriter) { fmt.Fprint(w, `[{"a":`) }, "not valid JSON", 1},
		{"messages too large", "mailboxes", nil, func(w http.ResponseWriter) { fmt.Fprint(w, big) }, "larger than", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			f.dataHook = func(w http.ResponseWriter, r *http.Request, host string) bool {
				if strings.Contains(r.URL.Path, "UczenDziennik") || strings.HasSuffix(r.URL.Path, "LoginEndpoint.aspx") {
					return false
				}
				if host == "uonetplus-uczen.edu.test" || host == "uonetplus-wiadomosciplus.edu.test" {
					tc.answer(w)
					return true
				}
				return false
			}
			out, err := f.call(tc.action, tc.params)
			if err == nil || out != nil {
				t.Fatalf("got result %s, error %v; want an error and no data", out, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q, want %q", err, tc.want)
			}
			if f.logins != tc.logins {
				t.Errorf("%d logins, want %d", f.logins, tc.logins)
			}
			if errors.Is(err, ErrLoginRefused) || strings.Contains(err.Error(), "<html>") || strings.Contains(err.Error(), "aaaaaaaa") {
				t.Errorf("error leaks a body or is a refusal: %.120s", err)
			}
		})
	}
}
