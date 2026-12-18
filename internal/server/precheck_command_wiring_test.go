package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/external_gateway/internal/audit"
	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/connectors/httprest"
	"github.com/external_gateway/internal/policy"
	"github.com/rs/zerolog"
)

// TestPrecheckCommandExecuteOp: through executeOp a denying command is a 403
// constraint audited as a deny with no upstream call; an allowing one reaches upstream.
func TestPrecheckCommandExecuteOp(t *testing.T) {
	if err := audit.Init(t.TempDir(), 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(audit.GetLogger().Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	up := newRecUpstream(t)
	up.handler = func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }
	ops := map[string]*policy.Operation{"jira.status": {
		ID: "jira.status", Connector: "http-rest", Site: "jira", Method: "POST", Path: "/rest/api/3/issue/{key}/transitions",
		Params:       map[string]policy.ParamDef{"key": {Type: "string", Required: true}, "transition_id": {Type: "string", Required: true}},
		BodyTemplate: `{"transition":{"id":"{{transition_id}}"}}`,
		Constraints:  []map[string]interface{}{{"type": "jira_key_scope", "projects": "$workspace.jira_projects", "issue_keys": []interface{}{"key"}}},
		Precheck:     policy.PrecheckCommand,
		PrecheckCommand: &policy.PrecheckCommandSpec{Exe: os.Args[0], Args: []string{"-test.run=TestPrecheckCommandHelperProcess"},
			TimeoutD: 10 * time.Second},
	}}
	cfg := &config.Config{
		Workspaces: map[string]config.Workspace{"acme": {
			Policy: config.WorkspacePolicy{JiraProjects: []string{"ACME"}},
			Sites: map[string]config.Site{"jira": {DefaultEnv: "prod", Environments: map[string]config.Environment{
				"prod": {BaseURL: up.srv.URL},
			}}},
		}},
		Roles:  map[string]config.Role{"dev": {Operations: []string{"jira.status"}}},
		Agents: []config.Agent{{ID: "bot", TokenSHA: "bot-sha", Grants: []config.Grant{{Workspace: "acme", Role: "dev"}}}},
	}
	srv := &Server{logger: zerolog.Nop(), auditLog: audit.GetLogger(), httpClient: httprest.NewConnector()}
	srv.state.Store(&runtimeState{cfg: cfg, reg: &policy.OperationRegistry{Operations: ops}})

	cases := []struct {
		mode, decision string
		code           int
		upstream       int
	}{
		{"deny", "deny", 403, 0},
		{"fail", "deny", 403, 0},
		{"allow", "allow", 200, 1},
	}
	for _, c := range cases {
		t.Setenv("EGW_PRECHECK_HELPER", c.mode)
		r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/acme/op/jira.status", strings.NewReader(`{"key":"ACME-1","transition_id":"31"}`))
		w := httptest.NewRecorder()
		srv.executeOp(w, r, "bot-sha", "acme", "jira.status")
		var out map[string]interface{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code != c.code {
			t.Errorf("%s: HTTP %d, want %d (%s)", c.mode, w.Code, c.code, w.Body.String())
		}
		if c.mode == "deny" && (out["rule"] != "constraint" || out["detail"] != "not groomed") {
			t.Errorf("deny: body %v, want rule constraint and detail %q", out, "not groomed")
		}
		if got := up.take(); len(got) != c.upstream {
			t.Errorf("%s: upstream saw %v, want %d calls", c.mode, got, c.upstream)
		}
		recs := auditRecords(t, w.Header().Get("X-Request-ID"))
		if len(recs) != 1 || recs[0].Decision != c.decision {
			t.Errorf("%s: audit %+v, want one %s", c.mode, recs, c.decision)
		}
	}
}
