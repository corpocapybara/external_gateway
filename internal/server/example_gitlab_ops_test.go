package server

import (
	"encoding/json"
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

// TestExampleGitlabReadOps drives the three GitLab read ops of config.example/operations.yaml
// through the HTTP handler against a recording upstream: paging on gitlab.mr_discussions and
// gitlab.mr_comments, the dates each op lets through, and the url-encoded project path (EG0120, EG0121).
func TestExampleGitlabReadOps(t *testing.T) {
	if err := audit.Init(t.TempDir(), 1, 0); err != nil {
		t.Fatal(err)
	}
	reg, err := policy.NewRegistry("../../config.example/operations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var reqs []string // "<escaped path>?<raw query>"
	reply := ""
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, r.Method+" "+r.URL.EscapedPath()+"?"+r.URL.RawQuery)
		body := reply
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body))
	}))
	t.Cleanup(up.Close)
	take := func() []string {
		mu.Lock()
		defer mu.Unlock()
		r := reqs
		reqs = nil
		return r
	}

	cfg := &config.Config{
		Workspaces: map[string]config.Workspace{"acme": {
			Sites: map[string]config.Site{"gitlab": {Environments: map[string]config.Environment{"prod": {BaseURL: up.URL}}}},
		}},
		Roles:  map[string]config.Role{"dev": {Operations: []string{"gitlab.mr", "gitlab.mr_comments", "gitlab.mr_discussions"}}},
		Agents: []config.Agent{{ID: "bot", TokenSHA: tokenSHA("bot-tok"), Grants: []config.Grant{{Workspace: "acme", Role: "dev"}}}},
	}
	srv := New(cfg, reg, "", zerolog.Nop())
	call := func(op, body, upstream string) (int, map[string]interface{}) {
		mu.Lock()
		reply = upstream
		mu.Unlock()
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
	// A bare-array upstream reply comes back as the shaped JSON text in upstream_body.
	array := func(out map[string]interface{}) []interface{} {
		t.Helper()
		var items []interface{}
		s, _ := out["upstream_body"].(string)
		if err := json.Unmarshal([]byte(s), &items); err != nil || out["upstream_status"] != float64(200) {
			t.Fatalf("no array reply with upstream_status 200: %v", out)
		}
		return items
	}
	wantReq := func(name, want string) {
		t.Helper()
		if got := take(); len(got) != 1 || got[0] != want {
			t.Errorf("%s: upstream saw %v, want [%s]", name, got, want)
		}
	}

	const discussions = `[{"id":"d1","individual_note":false,"notes":[{"id":11,"type":"DiffNote","body":"b",` +
		`"author":{"username":"ann","email":"a@x"},"created_at":"2026-12-01T10:00:00.000Z","updated_at":"2026-12-02T10:00:00.000Z",` +
		`"system":false,"resolvable":true,"resolved":false,"position":{"new_path":"a.go","new_line":3,"head_sha":"abc"}}]}]`

	code, out := call("gitlab.mr_discussions", `{"project_id":"acmeco/core","mr_iid":7,"page":2}`, discussions)
	wantReq("discussions page 2", "GET /projects/acmeco%2Fcore/merge_requests/7/discussions?page=2&per_page=100")
	if code != 200 {
		t.Fatalf("discussions page 2: HTTP %d: %v", code, out)
	}
	got, _ := json.Marshal(array(out))
	want := `[{"id":"d1","notes":[{"author":{"username":"ann"},"body":"b","created_at":"2026-12-01T10:00:00.000Z","id":11,` +
		`"position":{"new_line":3,"new_path":"a.go"},"resolvable":true,"resolved":false,"system":false}]}]`
	if string(got) != want {
		t.Errorf("discussions shaping:\n got %s\nwant %s", got, want)
	}

	// The caller's per_page is forwarded, page defaults to 1, and 100 is still inside the max.
	for perPage, query := range map[string]string{"1": "page=1&per_page=1", "100": "page=1&per_page=100"} {
		if code, out = call("gitlab.mr_discussions", `{"project_id":"acmeco/core","mr_iid":7,"per_page":`+perPage+`}`, `[]`); code != 200 {
			t.Errorf("discussions per_page %s: HTTP %d: %v", perPage, code, out)
		}
		wantReq("discussions per_page "+perPage, "GET /projects/acmeco%2Fcore/merge_requests/7/discussions?"+query)
	}

	code, out = call("gitlab.mr", `{"project_id":"acmeco/core","mr_iid":7}`,
		`{"id":1,"iid":7,"title":"t","state":"merged","created_at":"2026-12-01T10:00:00.000Z","merged_at":"2026-12-03T09:00:00.000Z","merge_commit_sha":"abc"}`)
	wantReq("mr", "GET /projects/acmeco%2Fcore/merge_requests/7?")
	if code != 200 || out["merged_at"] != "2026-12-03T09:00:00.000Z" || out["created_at"] == nil || out["merge_commit_sha"] != nil {
		t.Errorf("gitlab.mr: HTTP %d: %v", code, out)
	}

	code, out = call("gitlab.mr_comments", `{"project_id":"acmeco/core","mr_iid":7}`,
		`[{"id":11,"body":"b","author":{"username":"ann","email":"a@x"},"created_at":"2026-12-01T10:00:00.000Z","noteable_id":5}]`)
	wantReq("mr_comments", "GET /projects/acmeco%2Fcore/merge_requests/7/notes?page=1&per_page=100")
	got, _ = json.Marshal(array(out))
	if want = `[{"author":{"username":"ann"},"body":"b","created_at":"2026-12-01T10:00:00.000Z","id":11}]`; code != 200 || string(got) != want {
		t.Errorf("mr_comments: HTTP %d\n got %s\nwant %s", code, got, want)
	}
	if code, out = call("gitlab.mr_comments", `{"project_id":"acmeco/core","mr_iid":7,"page":2,"per_page":1}`, `[]`); code != 200 {
		t.Errorf("mr_comments page 2: HTTP %d: %v", code, out)
	}
	wantReq("mr_comments page 2", "GET /projects/acmeco%2Fcore/merge_requests/7/notes?page=2&per_page=1")

	for _, op := range []string{"gitlab.mr_discussions", "gitlab.mr_comments"} {
		for _, body := range []string{
			`{"project_id":"acmeco/core","mr_iid":7,"page":"x"}`,
			`{"project_id":"acmeco/core","mr_iid":7,"per_page":101}`,
		} {
			code, out = call(op, body, `[]`)
			if code != 403 || out["rule"] != "validation" {
				t.Errorf("%s %s: HTTP %d: %v, want 403 validation", op, body, code, out)
			}
			if got := take(); len(got) != 0 {
				t.Errorf("%s %s: upstream was called: %v", op, body, got)
			}
		}
	}
}
