package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/external_gateway/internal/audit"
	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/connectors/httprest"
	"github.com/external_gateway/internal/policy"
	"github.com/rs/zerolog"
)

// TestGitLabOwnNotePrecheck: gitlab.mr_note_update GETs the note, then /user, and
// sends its PUT only when the note's author is the token's own user (EG0083).
func TestGitLabOwnNotePrecheck(t *testing.T) {
	if err := audit.Init(t.TempDir(), 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(audit.GetLogger().Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	prod, stg, dead := newRecUpstream(t), newRecUpstream(t), newRecUpstream(t)
	dead.srv.Close()

	const opID = "gitlab.mr_note_update"
	ops := map[string]*policy.Operation{opID: {
		ID: opID, Connector: "http-rest", Site: "gitlab", Method: "PUT",
		Path: "/projects/{project_id|urlencode}/merge_requests/{mr_iid}/notes/{note_id}",
		Params: map[string]policy.ParamDef{
			"project_id": {Type: "string", Required: true},
			"mr_iid":     {Type: "int", Required: true},
			"note_id":    {Type: "string", Required: true, Pattern: "^[0-9]+$"},
			"body":       {Type: "string", Required: true},
		},
		BodyTemplate: `{"body": "{{body}}"}`,
		Precheck:     policy.PrecheckGitLabOwnNote,
		Response: policy.ResponsePolicy{AllowFields: []string{
			"id", "body", "author.username", "created_at", "noteable_iid", "resolvable", "resolved",
		}},
	}}
	cfg := &config.Config{
		Workspaces: map[string]config.Workspace{"acme": {
			Sites: map[string]config.Site{"gitlab": {DefaultEnv: "prod", Environments: map[string]config.Environment{
				"prod": {BaseURL: prod.srv.URL}, "stg": {BaseURL: stg.srv.URL}, "dead": {BaseURL: dead.srv.URL},
			}}},
		}},
		Roles:  map[string]config.Role{"dev": {Operations: []string{opID}}},
		Agents: []config.Agent{{ID: "bot", TokenSHA: "bot-sha", Grants: []config.Grant{{Workspace: "acme", Role: "dev"}}}},
	}
	srv := &Server{logger: zerolog.Nop(), auditLog: audit.GetLogger(), httpClient: httprest.NewConnector()}
	srv.state.Store(&runtimeState{cfg: cfg, reg: &policy.OperationRegistry{Operations: ops}})

	const (
		N = "GET /projects/group%2Fproject/merge_requests/7/notes/55"
		U = "GET /user"
		P = "PUT /projects/group%2Fproject/merge_requests/7/notes/55"
	)
	// note builds a note GET body; author and system are raw JSON ("" = absent).
	note := func(id, system, author string) string {
		s := `{"id":` + id + `,"body":"old text"`
		if system != "" {
			s += `,"system":` + system
		}
		if author != "" {
			s += `,"author":` + author
		}
		return s + "}"
	}
	by := func(id string) string { return `{"id":` + id + `,"username":"mallory"}` }
	user := func(id string) string { return `{"id":` + id + `,"username":"me-bot","email":"me@example.test"}` }
	own, me := note("55", "false", `{"id":7,"username":"me-bot"}`), user("7")
	const putOK = `{"id":55,"body":"new","author":{"id":7,"username":"me-bot"},"created_at":"t","not_allowed":"stripped"}`

	type reply struct {
		status int
		body   string
	}
	const hangUp = -1 // close the connection without an answer
	var putBody []byte
	gl := func(n, u, p reply) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var rep reply
			switch {
			case r.Method == "GET" && r.URL.Path == "/user":
				rep = u
			case r.Method == "GET":
				rep = n
				if u.status == hangUp {
					// Fresh connection for /user: Go's transport retries only a reused one.
					w.Header().Set("Connection", "close")
				}
			default:
				putBody, _ = io.ReadAll(r.Body)
				rep = p
			}
			if rep.status == hangUp {
				conn, _, _ := w.(http.Hijacker).Hijack()
				conn.Close()
				return
			}
			w.WriteHeader(rep.status)
			w.Write([]byte(rep.body))
		}
	}
	ok := func(body string) reply { return reply{200, body} }
	allow := func(n string) http.HandlerFunc { return gl(ok(n), ok(me), ok(putOK)) }
	denyNote := func(n string) http.HandlerFunc { return gl(ok(n), ok(me), ok(putOK)) }
	denyUser := func(u reply) http.HandlerFunc { return gl(ok(own), u, ok(putOK)) }

	const newText = "Fixed \"typo\" <b>\nsecond line"
	call := func(extra string) string {
		b, _ := json.Marshal(newText)
		return `{"project_id":"group/project","mr_iid":7,"note_id":"55","body":` + string(b) + extra + `}`
	}
	cases := []struct {
		name    string
		handler http.HandlerFunc
		body    string
		dry     bool
		code    int      // HTTP status of the gateway response
		upstr   int      // upstream_status in a 200 response
		rule    string   // "" = not a deny; "error" = the upstream error response
		want    []string // recorded on the target server
		audit   string   // "deny", "allow" or "" (none expected)
	}{
		{name: "own note", handler: allow(own), body: call(""), code: 200, upstr: 200, want: []string{N, U, P}, audit: "allow"},
		{name: "system absent", handler: allow(note("55", "", `{"id":7}`)), body: call(""), code: 200, upstr: 200, want: []string{N, U, P}, audit: "allow"},
		{name: "author extra fields", handler: allow(note("55", "false", `{"id":7,"username":"me-bot","name":"Me","state":"active","web_url":"u"}`)), body: call(""), code: 200, upstr: 200, want: []string{N, U, P}, audit: "allow"},
		{name: "equal big ids", handler: gl(ok(note("55", "false", `{"id":9007199254740993}`)), ok(user("9007199254740993")), ok(putOK)), body: call(""), code: 200, upstr: 200, want: []string{N, U, P}, audit: "allow"},
		{name: "env stg", handler: allow(own), body: call(`,"env":"stg"`), code: 200, upstr: 200, want: []string{N, U, P}, audit: "allow"},
		{name: "cluster stg", handler: allow(own), body: call(`,"cluster":"stg"`), code: 200, upstr: 200, want: []string{N, U, P}, audit: "allow"},
		{name: "another author", handler: denyNote(note("55", "false", by("8"))), body: call(""), code: 403, rule: "constraint", want: []string{N, U}, audit: "deny"},
		{name: "big ids differ", handler: gl(ok(note("55", "false", `{"id":9007199254740993}`)), ok(user("9007199254740992")), ok(putOK)), body: call(""), code: 403, rule: "constraint", want: []string{N, U}, audit: "deny"},
		{name: "note GET 404", handler: gl(reply{404, `{"message":"404 Not found"}`}, ok(me), ok(putOK)), body: call(""), code: 200, upstr: 404, want: []string{N}, audit: "allow"},
		{name: "user GET 401", handler: denyUser(reply{401, `{"message":"401 Unauthorized"}`}), body: call(""), code: 200, upstr: 401, want: []string{N, U}, audit: "allow"},
		{name: "note GET transport error", body: call(`,"env":"dead"`), code: 200, rule: "error", audit: "allow"},
		{name: "user GET transport error", handler: denyUser(reply{hangUp, ""}), body: call(""), code: 200, rule: "error", want: []string{N, U}, audit: "allow"},
		{name: "note GET 302", handler: gl(reply{302, ""}, ok(me), ok(putOK)), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "note GET 302 with own body", handler: gl(reply{302, own}, ok(me), ok(putOK)), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "user GET 302", handler: denyUser(reply{302, ""}), body: call(""), code: 403, rule: "constraint", want: []string{N, U}, audit: "deny"},
		{name: "user GET 302 with body", handler: denyUser(reply{302, me}), body: call(""), code: 403, rule: "constraint", want: []string{N, U}, audit: "deny"},
		{name: "note an array", handler: denyNote("[" + own + "]"), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "note trailing data", handler: denyNote(own + `{"id":1}`), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "user not an object", handler: denyUser(ok(`"me-bot"`)), body: call(""), code: 403, rule: "constraint", want: []string{N, U}, audit: "deny"},
		{name: "another note id", handler: denyNote(note("56", "false", `{"id":7}`)), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "system true", handler: denyNote(note("55", "true", `{"id":7}`)), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "system string", handler: denyNote(note("55", `"true"`, `{"id":7}`)), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "author missing", handler: denyNote(note("55", "false", "")), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "author not an object", handler: denyNote(note("55", "false", `"me-bot"`)), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "author id null", handler: denyNote(note("55", "false", `{"id":null}`)), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "author id string", handler: denyNote(note("55", "false", `{"id":"7"}`)), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "author id 7.0", handler: denyNote(note("55", "false", `{"id":7.0}`)), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "author id 7e0", handler: denyNote(note("55", "false", `{"id":7e0}`)), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "author id -7", handler: denyNote(note("55", "false", `{"id":-7}`)), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "user id 7.0", handler: denyUser(ok(user("7.0"))), body: call(""), code: 403, rule: "constraint", want: []string{N, U}, audit: "deny"},
		{name: "user id missing", handler: denyUser(ok(`{"username":"me-bot"}`)), body: call(""), code: 403, rule: "constraint", want: []string{N, U}, audit: "deny"},
		{name: "PUT 403 after precheck", handler: gl(ok(own), ok(me), reply{403, `{"message":"403 Forbidden","not_allowed":"kept"}`}), body: call(""), code: 200, upstr: 403, want: []string{N, U, P}, audit: "allow"},
		{name: "PUT 200 not JSON", handler: gl(ok(own), ok(me), ok("OK")), body: call(""), code: 200, upstr: 200, want: []string{N, U, P}, audit: "allow"},
		{name: "note_id not digits", handler: allow(own), body: `{"project_id":"group/project","mr_iid":7,"note_id":"abc","body":"x"}`, code: 403, rule: "validation", audit: "deny"},
		{name: "body missing", handler: allow(own), body: `{"project_id":"group/project","mr_iid":7,"note_id":"55"}`, code: 403, rule: "validation", audit: "deny"},
		{name: "note id missing", handler: denyNote(`{"body":"old","system":false,"author":{"id":7}}`), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "note id a string", handler: denyNote(note(`"55"`, "false", `{"id":7}`)), body: call(""), code: 403, rule: "constraint", want: []string{N}, audit: "deny"},
		{name: "note GET 500", handler: gl(reply{500, `{"message":"500 Internal Server Error"}`}, ok(me), ok(putOK)), body: call(""), code: 200, upstr: 500, want: []string{N}, audit: "allow"},
		{name: "user trailing data", handler: denyUser(ok(me + `{}`)), body: call(""), code: 403, rule: "constraint", want: []string{N, U}, audit: "deny"},
		{name: "user an array", handler: denyUser(ok("[" + me + "]")), body: call(""), code: 403, rule: "constraint", want: []string{N, U}, audit: "deny"},
		{name: "dry run", handler: allow(own), body: call(""), dry: true, code: 200},
	}
	for _, c := range cases {
		prod.handler, stg.handler = c.handler, c.handler
		putBody = nil
		target := prod
		if strings.Contains(c.body, `"stg"`) {
			target = stg
		}
		r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/acme/op/"+opID, strings.NewReader(c.body))
		w := httptest.NewRecorder()
		if c.dry {
			srv.handleDryRun(w, r, "bot-sha", "acme", opID)
		} else {
			srv.executeOp(w, r, "bot-sha", "acme", opID)
		}
		var out map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Errorf("%s: response is not JSON: %v (%s)", c.name, err, w.Body.String())
			continue
		}
		if w.Code != c.code {
			t.Errorf("%s: HTTP %d, want %d (%v)", c.name, w.Code, c.code, out)
		}
		switch {
		case c.dry:
		case c.rule == "error":
			if e, _ := out["error"].(string); out["status"] != "error" || !strings.Contains(e, "upstream request failed") {
				t.Errorf("%s: body %v, want the upstream error response", c.name, out)
			}
		case c.rule == "":
			if st, _ := out["upstream_status"].(float64); int(st) != c.upstr {
				t.Errorf("%s: upstream_status %v, want %d", c.name, out["upstream_status"], c.upstr)
			}
		default:
			if out["rule"] != c.rule {
				t.Errorf("%s: rule %v, want %s (%v)", c.name, out["rule"], c.rule, out)
			}
		}
		if c.rule == "constraint" {
			if d, _ := out["detail"].(string); !strings.Contains(d, "note 55") {
				t.Errorf("%s: detail %q does not name note 55", c.name, d)
			}
		}
		// No upstream user data reaches the agent or the audit log.
		for _, leak := range []string{"mallory", "me-bot", "me@example.test"} {
			// Only an allowed PUT's own 200 reply may carry author.username (allow_fields).
			putReply := c.rule == "" && c.upstr == 200 && strings.HasSuffix(strings.Join(c.want, "|"), P)
			if strings.Contains(w.Body.String(), leak) && !(putReply && leak == "me-bot") {
				t.Errorf("%s: response echoes upstream %q: %s", c.name, leak, w.Body.String())
			}
		}
		got := target.take()
		if c.dry {
			got = append(got, stg.take()...)
		}
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: recorded %v, want %v", c.name, got, c.want)
		}
		other := stg
		if target != prod {
			other = prod
		}
		if p := other.take(); len(p) != 0 {
			t.Errorf("%s: the other env's server saw %v", c.name, p)
		}
		recs := auditRecords(t, w.Header().Get("X-Request-ID"))
		if c.audit != "" {
			if len(recs) != 1 || recs[0].Decision != c.audit {
				t.Errorf("%s: audit records %+v, want exactly one %s", c.name, recs, c.audit)
			} else {
				rec, _ := json.Marshal(recs[0])
				for _, leak := range []string{"mallory", "me-bot", "me@example.test"} {
					if strings.Contains(string(rec), leak) {
						t.Errorf("%s: audit record echoes upstream %q: %s", c.name, leak, rec)
					}
				}
				switch {
				case c.audit == "deny" && recs[0].Rule != c.rule:
					t.Errorf("%s: audit rule %q, want %s", c.name, recs[0].Rule, c.rule)
				case c.rule == "error" && recs[0].UpstreamStatus != 0:
					t.Errorf("%s: audit upstream_status %d, want 0", c.name, recs[0].UpstreamStatus)
				case c.audit == "allow" && c.rule == "" && recs[0].UpstreamStatus != c.upstr:
					t.Errorf("%s: audit upstream_status %d, want %d", c.name, recs[0].UpstreamStatus, c.upstr)
				}
			}
		}
		if c.name == "own note" {
			var sent struct {
				Body string `json:"body"`
			}
			if err := json.Unmarshal(putBody, &sent); err != nil || sent.Body != newText {
				t.Errorf("own note: PUT body %s (%v), want JSON with body %q", putBody, err, newText)
			}
			if _, kept := out["not_allowed"]; kept || out["body"] != "new" {
				t.Errorf("own note: response %v, want allow_fields applied (body kept, not_allowed stripped)", out)
			}
		}
		if c.name == "PUT 403 after precheck" && out["not_allowed"] != "kept" {
			t.Errorf("PUT 403: response %v, want the upstream error body unshaped", out)
		}
		if c.name == "PUT 200 not JSON" && out["upstream_body"] != "OK" {
			t.Errorf("PUT 200 not JSON: response %v, want upstream_body OK", out)
		}
	}
}
