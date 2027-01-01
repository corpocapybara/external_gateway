package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/external_gateway/internal/audit"
	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/policy"
	"github.com/rs/zerolog"
)

type exReq struct{ method, path, query, body string }

// TestExampleJiraAttachmentOp: the example Cloud attachment op loads with its
// api, cap and key scope (EG0082).
func TestExampleJiraAttachmentOp(t *testing.T) {
	reg, err := policy.NewRegistry("../../config.example/operations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	op := reg.Operations["jira.attachment_content"]
	if op == nil || !op.JiraAttachmentContent || op.JiraAttachmentAPI == nil || *op.JiraAttachmentAPI != "cloud" ||
		op.JiraAttachmentMaxBytes != 10485760 {
		t.Fatalf("example op = %+v", op)
	}
	scoped := false
	for _, c := range op.Constraints {
		keys, _ := c["issue_keys"].([]interface{})
		if c["type"] == "jira_key_scope" && len(keys) == 1 && keys[0] == "key" {
			scoped = true
		}
	}
	if !scoped {
		t.Fatalf("example op has no jira_key_scope on key: %v", op.Constraints)
	}
}

// TestExampleJiraOps drives the seven Jira ops of config.example/operations.yaml
// through the HTTP handler against a recording upstream.
func TestExampleJiraOps(t *testing.T) {
	if err := audit.Init(t.TempDir(), 1, 0); err != nil {
		t.Fatal(err)
	}
	reg, err := policy.NewRegistry("../../config.example/operations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var reqs []exReq
	var handler http.HandlerFunc
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		reqs = append(reqs, exReq{r.Method, r.URL.Path, r.URL.RawQuery, string(b)})
		mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(up.Close)
	take := func() []exReq {
		mu.Lock()
		defer mu.Unlock()
		r := reqs
		reqs = nil
		return r
	}

	ops := []string{"jira.create", "jira.edit", "jira.link", "jira.link_delete", "jira.versions", "jira.editmeta", "jira.issue", "jira.attachments"}
	cfg := &config.Config{
		Workspaces: map[string]config.Workspace{"acme": {
			Policy: config.WorkspacePolicy{JiraProjects: []string{"ACME"}},
			Sites:  map[string]config.Site{"jira": {Environments: map[string]config.Environment{"prod": {BaseURL: up.URL}}}},
		}},
		Roles:  map[string]config.Role{"dev": {Operations: ops}},
		Agents: []config.Agent{{ID: "bot", TokenSHA: tokenSHA("bot-tok"), Grants: []config.Grant{{Workspace: "acme", Role: "dev"}}}},
	}
	srv := New(cfg, reg, "", zerolog.Nop())

	call := func(op, body string) (int, map[string]interface{}) {
		r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/acme/op/"+op, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer bot-tok")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		var out map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: response not JSON: %v (%s)", op, err, w.Body.String())
		}
		return w.Code, out
	}
	ok200 := func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) }

	happy := []struct {
		name, op, body string
		handler        http.HandlerFunc
		want           []exReq
		check          func(t *testing.T, out map[string]interface{})
	}{
		{name: "create", op: "jira.create", body: `{"fields":{"project":{"key":"ACME"},"issuetype":{"name":"Bug"},"summary":"s"}}`,
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte(`{"id":"1","key":"ACME-9","self":"http://x/1"}`))
			},
			want: []exReq{{"POST", "/rest/api/2/issue", "", `{"fields":{"issuetype":{"name":"Bug"},"project":{"key":"ACME"},"summary":"s"},"update":{}}`}}},
		{name: "edit update only", op: "jira.edit", body: `{"key":"ACME-1","update":{"fixVersions":[{"add":{"name":"9.21.0"}}]}}`, handler: ok200,
			want: []exReq{{"PUT", "/rest/api/3/issue/ACME-1", "", `{"fields":{},"update":{"fixVersions":[{"add":{"name":"9.21.0"}}]}}`}}},
		{name: "edit fields only", op: "jira.edit", body: `{"key":"ACME-1","fields":{"summary":"n","parent":{"key":"ACME-2"}}}`, handler: ok200,
			want: []exReq{{"PUT", "/rest/api/3/issue/ACME-1", "", `{"fields":{"parent":{"key":"ACME-2"},"summary":"n"},"update":{}}`}}},
		{name: "link", op: "jira.link", body: `{"type":"Blocks","inward":"ACME-1","outward":"ACME-2"}`, handler: ok200,
			want: []exReq{{"POST", "/rest/api/2/issueLink", "", `{"type":{"name":"Blocks"},"inwardIssue":{"key":"ACME-1"},"outwardIssue":{"key":"ACME-2"}}`}}},
		{name: "link_delete", op: "jira.link_delete", body: `{"id":"10"}`,
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					w.Write([]byte(`{"id":"10","inwardIssue":{"key":"ACME-1"},"outwardIssue":{"key":"ACME-2"}}`))
					return
				}
				w.WriteHeader(204)
			},
			want: []exReq{{"GET", "/rest/api/2/issueLink/10", "", ""}, {"DELETE", "/rest/api/2/issueLink/10", "", ""}},
			check: func(t *testing.T, out map[string]interface{}) {
				// Pinned: what executeOp renders for an empty 204 today.
				if out["upstream_status"] != float64(204) || out["upstream_body"] != "" || out["operation"] != "jira.link_delete" || out["status"] != nil {
					t.Errorf("204 rendering changed: %v", out)
				}
			}},
		{name: "versions", op: "jira.versions", body: `{"project":"ACME"}`,
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte(`[{"id":"1","name":"9.21.0","released":false,"archived":false,"releaseDate":"2026-12-01","self":"http://x","description":"d"}]`))
			},
			want: []exReq{{"GET", "/rest/api/3/project/ACME/versions", "", ""}},
			check: func(t *testing.T, out map[string]interface{}) {
				// A bare-array upstream body is rendered as the shaped JSON text in upstream_body.
				b, _ := out["upstream_body"].(string)
				if strings.Contains(b, "self") || strings.Contains(b, "description") || !strings.Contains(b, `"name":"9.21.0"`) || !strings.Contains(b, "releaseDate") {
					t.Errorf("allow_fields not applied: %s", b)
				}
			}},
		{name: "editmeta", op: "jira.editmeta", body: `{"key":"ACME-1"}`, handler: ok200,
			want: []exReq{{"GET", "/rest/api/3/issue/ACME-1/editmeta", "", ""}}},
		{name: "attachments", op: "jira.attachments", body: `{"key":"ACME-1"}`,
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte(`{"id":"10100","key":"ACME-1","self":"http://x","fields":{"attachment":[{"id":"501","self":"http://x/501","filename":"a.png","size":12,"mimeType":"image/png","created":"2026-12-01T10:00:00.000+0100","content":"http://x/c/501","author":{"displayName":"N"}}]}}`))
			},
			want: []exReq{{"GET", "/rest/api/3/issue/ACME-1", "fields=attachment", ""}},
			check: func(t *testing.T, out map[string]interface{}) {
				// Metadata only: id, filename, size, mimeType, created; no download URL, self or author.
				att, _ := out["fields"].(map[string]interface{})["attachment"].([]interface{})
				if len(att) != 1 {
					t.Fatalf("jira.attachments answer = %v", out)
				}
				a := att[0].(map[string]interface{})
				if a["id"] != "501" || a["filename"] != "a.png" || a["size"] != float64(12) || a["mimeType"] != "image/png" ||
					a["created"] == nil || a["content"] != nil || a["self"] != nil || a["author"] != nil || out["self"] != nil {
					t.Errorf("attachment shaping = %v", out)
				}
			}},
		{name: "issue", op: "jira.issue", body: `{"key":"ACME-1"}`,
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte(`{"id":"10100","key":"ACME-1","self":"http://x/10100","fields":{"summary":"s","status":{"name":"Open","id":"1"}}}`))
			},
			want: []exReq{{"GET", "/rest/api/3/issue/ACME-1", "", ""}},
			check: func(t *testing.T, out map[string]interface{}) {
				// EG0080: the numeric id survives shaping; self and status.id do not.
				st, _ := out["fields"].(map[string]interface{})["status"].(map[string]interface{})
				if out["id"] != "10100" || out["key"] != "ACME-1" || out["self"] != nil || st["id"] != nil || st["name"] != "Open" {
					t.Errorf("jira.issue answer = %v", out)
				}
			}},
	}
	for _, c := range happy {
		handler = c.handler
		take()
		code, out := call(c.op, c.body)
		if code != 200 {
			t.Errorf("%s: HTTP %d: %v", c.name, code, out)
		}
		got := take()
		if len(got) != len(c.want) {
			t.Errorf("%s: upstream saw %v, want %v", c.name, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: request %d = %+v, want %+v", c.name, i, got[i], c.want[i])
			}
		}
		if c.check != nil {
			c.check(t, out)
		}
	}

	denied := []struct{ name, op, body, rule string }{
		{"edit key ABC-1", "jira.edit", `{"key":"ABC-1","fields":{"summary":"x"}}`, "constraint"},
		{"create project id", "jira.create", `{"fields":{"project":{"id":"10100"},"summary":"s"}}`, "constraint"},
		{"create project key+id", "jira.create", `{"fields":{"project":{"key":"ACME","id":"10100"},"summary":"s"}}`, "constraint"},
		{"create parent ABC-1", "jira.create", `{"fields":{"project":{"key":"ACME"},"parent":{"key":"ABC-1"}}}`, "constraint"},
		{"edit parent ABC-1", "jira.edit", `{"key":"ACME-1","fields":{"parent":{"key":"ABC-1"}}}`, "constraint"},
		{"create fields.issuelinks", "jira.create", `{"fields":{"project":{"key":"ACME"},"issuelinks":[]}}`, "constraint"},
		{"edit update.parent", "jira.edit", `{"key":"ACME-1","update":{"parent":[{"set":{"key":"ACME-2"}}]}}`, "constraint"},
		{"edit update.project", "jira.edit", `{"key":"ACME-1","update":{"project":[{"set":{"key":"ACME"}}]}}`, "constraint"},
		{"link outward ABC-1", "jira.link", `{"type":"Blocks","inward":"ACME-1","outward":"ABC-1"}`, "constraint"},
		{"link_delete id not numeric", "jira.link_delete", `{"id":"10/../x"}`, "validation"},
		{"create other project", "jira.create", `{"fields":{"project":{"key":"ABC"},"summary":"s"}}`, "constraint"},
		{"create without project", "jira.create", `{"fields":{"summary":"s"}}`, "constraint"},
		{"create update.issuelinks", "jira.create", `{"fields":{"project":{"key":"ACME"}},"update":{"issuelinks":[{"add":{}}]}}`, "constraint"},
		{"edit update.issuelinks", "jira.edit", `{"key":"ACME-1","update":{"issuelinks":[{"add":{}}]}}`, "constraint"},
		{"edit fields.project", "jira.edit", `{"key":"ACME-1","fields":{"project":{"key":"ACME"}}}`, "constraint"},
		{"link inward OPS-1", "jira.link", `{"type":"Blocks","inward":"OPS-1","outward":"ACME-2"}`, "constraint"},
		{"editmeta ABC-1", "jira.editmeta", `{"key":"ABC-1"}`, "constraint"},
		{"versions OPS", "jira.versions", `{"project":"OPS"}`, "validation"},
		{"update string", "jira.edit", `{"key":"ACME-1","update":"x"}`, "validation"},
		{"update null", "jira.edit", `{"key":"ACME-1","update":null}`, "validation"},
		{"update array", "jira.edit", `{"key":"ACME-1","update":[]}`, "validation"},
	}
	handler = ok200
	for _, c := range denied {
		take()
		code, out := call(c.op, c.body)
		if code != 403 || out["rule"] != c.rule {
			t.Errorf("%s: HTTP %d rule %v, want 403 %s (%v)", c.name, code, out["rule"], c.rule, out)
		}
		if got := take(); len(got) != 0 {
			t.Errorf("%s: denied call reached upstream: %v", c.name, got)
		}
	}
}

// TestJiraAttachUpload drives the example jira.attach op (EG0140) through the
// HTTP handler: one multipart POST with the Atlassian no-check header, the
// answer shaped to the attachment metadata, and refusals that never go upstream.
func TestJiraAttachUpload(t *testing.T) {
	if err := audit.Init(t.TempDir(), 1, 0); err != nil {
		t.Fatal(err)
	}
	reg, err := policy.NewRegistry("../../config.example/operations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	type upReq struct {
		method, path, token, field, filename string
		content                              []byte
	}
	var mu sync.Mutex
	var reqs []upReq
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := upReq{method: r.Method, path: r.URL.Path, token: r.Header.Get("X-Atlassian-Token")}
		if _, mp, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil {
			if part, err := multipart.NewReader(r.Body, mp["boundary"]).NextPart(); err == nil {
				got.field, got.filename = part.FormName(), part.FileName()
				got.content, _ = io.ReadAll(part)
			}
		}
		mu.Lock()
		reqs = append(reqs, got)
		mu.Unlock()
		w.Write([]byte(`[{"self":"http://x/att/601","id":"601","filename":"log.txt","author":{"displayName":"N"},"created":"2027-01-01T10:00:00.000+0100","size":9,"mimeType":"text/plain","content":"http://x/c/601"}]`))
	}))
	t.Cleanup(up.Close)
	take := func() []upReq {
		mu.Lock()
		defer mu.Unlock()
		r := reqs
		reqs = nil
		return r
	}

	cfg := &config.Config{
		Workspaces: map[string]config.Workspace{"acme": {
			Policy: config.WorkspacePolicy{JiraProjects: []string{"ACME"}},
			Sites:  map[string]config.Site{"jira": {Environments: map[string]config.Environment{"prod": {BaseURL: up.URL}}}},
		}},
		Roles:  map[string]config.Role{"dev": {Operations: []string{"jira.attach"}}},
		Agents: []config.Agent{{ID: "bot", TokenSHA: tokenSHA("bot-tok"), Grants: []config.Grant{{Workspace: "acme", Role: "dev"}}}},
	}
	srv := New(cfg, reg, "", zerolog.Nop())
	call := func(body map[string]string) (int, map[string]interface{}) {
		b, _ := json.Marshal(body)
		r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/acme/op/jira.attach", strings.NewReader(string(b)))
		r.Header.Set("Authorization", "Bearer bot-tok")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		var out map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("response not JSON: %v (%s)", err, w.Body.String())
		}
		return w.Code, out
	}

	content := []byte("line 1\n\x00x")
	code, out := call(map[string]string{"key": "ACME-1", "filename": "log.txt", "content_base64": base64.StdEncoding.EncodeToString(content)})
	if code != 200 {
		t.Fatalf("upload: HTTP %d: %v", code, out)
	}
	got := take()
	if len(got) != 1 {
		t.Fatalf("upstream saw %d requests, want 1: %+v", len(got), got)
	}
	g := got[0]
	if g.method != "POST" || g.path != "/rest/api/3/issue/ACME-1/attachments" || g.token != "no-check" ||
		g.field != "file" || g.filename != "log.txt" || string(g.content) != string(content) {
		t.Errorf("upstream request = %+v", g)
	}
	body, _ := out["upstream_body"].(string)
	var atts []map[string]interface{}
	if err := json.Unmarshal([]byte(body), &atts); err != nil || len(atts) != 1 {
		t.Fatalf("upstream_body = %q (%v)", body, err)
	}
	a := atts[0]
	if a["id"] != "601" || a["filename"] != "log.txt" || a["size"] != float64(9) || a["mimeType"] != "text/plain" ||
		a["created"] == nil || a["self"] != nil || a["content"] != nil || a["author"] != nil {
		t.Errorf("attachment shaping = %v", a)
	}

	code, out = call(map[string]string{"key": "ABC-1", "filename": "log.txt", "content_base64": base64.StdEncoding.EncodeToString(content)})
	if code != 403 || out["rule"] != "constraint" {
		t.Errorf("out-of-scope key: HTTP %d %v, want 403 constraint", code, out)
	}
	if got := take(); len(got) != 0 {
		t.Errorf("out-of-scope key reached upstream: %+v", got)
	}

	code, out = call(map[string]string{"key": "ACME-1", "filename": "log.txt", "content_base64": "not base64!"})
	if out["status"] != "error" || !strings.Contains(fmt.Sprint(out), "not valid base64") {
		t.Errorf("invalid base64: HTTP %d %v, want status error naming not valid base64", code, out)
	}
	if got := take(); len(got) != 0 {
		t.Errorf("invalid base64 reached upstream: %+v", got)
	}
}
