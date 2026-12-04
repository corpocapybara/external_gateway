package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/external_gateway/internal/audit"
	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/connectors/postgres"
	"github.com/external_gateway/internal/policy"
	"github.com/rs/zerolog"
)

func pgExecServer(t *testing.T, allowed []string) *Server {
	t.Helper()
	ops := map[string]*policy.Operation{
		"postgres.exec": {
			ID: "postgres.exec", Connector: "postgres", Site: "postgres",
			Params: map[string]policy.ParamDef{
				"env": {Type: "string", Required: true}, "db": {Type: "string", Required: true},
				"sql": {Type: "string", Required: true}, "max_rows": {Type: "int", Min: 1, Max: 1000, Default: 100},
				"preview": {Type: "bool"},
			},
			Constraints: []map[string]interface{}{{"type": "env_scope", "envs": []interface{}{"dev", "stg"}}},
		},
		"postgres.query": {
			ID: "postgres.query", Connector: "postgres", Site: "postgres",
			Params: map[string]policy.ParamDef{"env": {Type: "string", Required: true}, "db": {Type: "string", Required: true}, "sql": {Type: "string", Required: true}},
		},
	}
	envs := map[string]config.Environment{}
	for _, e := range []string{"dev", "stg", "prod-x"} {
		envs[e] = config.Environment{Host: "127.0.0.1", Port: 1, User: "u", SecretRef: "secret://acme/pg",
			Databases: map[string]config.Database{"app": {DB: "app", Schema: "public"}}}
	}
	cfg := &config.Config{
		Workspaces: map[string]config.Workspace{"acme": {
			Policy: config.WorkspacePolicy{PgAllowedTables: allowed},
			Sites:  map[string]config.Site{"postgres": {Environments: envs}},
		}},
		Roles:  map[string]config.Role{"dev": {Operations: []string{"postgres.exec", "postgres.query"}}},
		Agents: []config.Agent{{ID: "bot", TokenSHA: "bot-sha", Grants: []config.Grant{{Workspace: "acme", Role: "dev"}}}},
	}
	srv := &Server{logger: zerolog.Nop(), auditLog: audit.GetLogger()}
	srv.state.Store(&runtimeState{cfg: cfg, reg: &policy.OperationRegistry{Operations: ops}})
	return srv
}

func TestPostgresExec(t *testing.T) {
	if err := audit.Init(t.TempDir(), 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(audit.GetLogger().Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	type call struct {
		t       pgTarget
		sql     string
		max     int
		preview bool
	}
	var calls []call
	var stubRes *postgres.WriteResult
	var stubErr error
	orig := pgExecWrite
	t.Cleanup(func() { pgExecWrite = orig })
	pgExecWrite = func(tg pgTarget, q string, max int, preview bool) (*postgres.WriteResult, error) {
		calls = append(calls, call{tg, q, max, preview})
		return stubRes, stubErr
	}

	const del = `DELETE FROM waves WHERE id = 1`
	body := func(extra string) string {
		return `{"env":"dev","db":"app","sql":"` + del + `"` + extra + `}`
	}
	cases := []struct {
		name      string
		allowed   []string
		op        string
		body      string
		dry       bool
		res       *postgres.WriteResult
		err       error
		code      int
		rule      string // deny rule; "" = 200
		calls     int
		wantMax   int
		affected  interface{} // audit: nil = key absent
		committed interface{} // audit: nil = key absent
		decision  string
	}{
		{name: "env prod", body: `{"env":"prod-x","db":"app","sql":"` + del + `"}`, code: 403, rule: "constraint", decision: "deny"},
		{name: "env unknown", body: `{"env":"qa","db":"app","sql":"` + del + `"}`, code: 403, rule: "constraint", decision: "deny"},
		{name: "sql select", body: `{"env":"dev","db":"app","sql":"SELECT 1"}`, code: 403, rule: "constraint", decision: "deny"},
		{name: "sql other table", body: `{"env":"dev","db":"app","sql":"DELETE FROM secrets WHERE id = 1"}`, code: 403, rule: "constraint", decision: "deny"},
		{name: "empty allow-list", allowed: []string{}, body: body(""), code: 403, rule: "constraint", decision: "deny"},
		{name: "max_rows 0", body: body(`,"max_rows":0`), code: 403, rule: "validation", decision: "deny"},
		{name: "max_rows -1", body: body(`,"max_rows":-1`), code: 403, rule: "validation", decision: "deny"},
		{name: "max_rows 1001", body: body(`,"max_rows":1001`), code: 403, rule: "validation", decision: "deny"},
		{name: "max_rows 1.5", body: body(`,"max_rows":1.5`), code: 403, rule: "validation", decision: "deny"},
		{name: "max_rows 1", body: body(`,"max_rows":1`), res: &postgres.WriteResult{Affected: 1, Committed: true}, code: 200, calls: 1, wantMax: 1, affected: 1.0, committed: true, decision: "allow"},
		{name: "max_rows 1000", body: body(`,"max_rows":1000`), res: &postgres.WriteResult{Affected: 0, Committed: true}, code: 200, calls: 1, wantMax: 1000, affected: 0.0, committed: true, decision: "allow"},
		{name: "commit default cap", body: body(""), res: &postgres.WriteResult{Affected: 3, Committed: true}, code: 200, calls: 1, wantMax: 100, affected: 3.0, committed: true, decision: "allow"},
		{name: "preview", body: body(`,"preview":true`), res: &postgres.WriteResult{Affected: 3, Committed: false}, code: 200, calls: 1, wantMax: 100, affected: 3.0, committed: false, decision: "allow"},
		{name: "cap breach", body: body(""), err: &postgres.CapExceeded{Affected: 150, Max: 100}, code: 403, rule: "constraint", calls: 1, wantMax: 100, decision: "deny"},
		{name: "exec error", body: body(""), err: errors.New("connecting to postgres: refused"), code: 200, rule: "error", calls: 1, wantMax: 100, committed: false, decision: "allow"},
		{name: "dry run", body: body(""), dry: true, code: 200, decision: ""},
		{name: "dry run unchecked sql", body: `{"env":"dev","db":"app","sql":"SELECT 1"}`, dry: true, code: 200, decision: ""},
		{name: "dry run env prod", body: `{"env":"prod-x","db":"app","sql":"` + del + `"}`, dry: true, code: 403, rule: "constraint", decision: ""},
	}
	for _, c := range cases {
		allowed := []string{"waves"}
		if c.allowed != nil {
			allowed = c.allowed
		}
		srv := pgExecServer(t, allowed)
		calls, stubRes, stubErr = nil, c.res, c.err
		r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/acme/op/postgres.exec", strings.NewReader(c.body))
		w := httptest.NewRecorder()
		if c.dry {
			srv.handleDryRun(w, r, "bot-sha", "acme", "postgres.exec")
		} else {
			srv.executeOp(w, r, "bot-sha", "acme", "postgres.exec")
		}
		var out map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Errorf("%s: response not JSON: %v (%s)", c.name, err, w.Body.String())
			continue
		}
		if w.Code != c.code {
			t.Errorf("%s: HTTP %d, want %d (%v)", c.name, w.Code, c.code, out)
		}
		switch c.rule {
		case "":
			if !c.dry && (out["affected"] != c.affected || out["committed"] != c.committed) {
				t.Errorf("%s: body %v, want affected %v committed %v", c.name, out, c.affected, c.committed)
			}
		case "error":
			if out["status"] != "error" {
				t.Errorf("%s: body %v, want the error response", c.name, out)
			}
		default:
			if out["rule"] != c.rule {
				t.Errorf("%s: rule %v, want %s (%v)", c.name, out["rule"], c.rule, out)
			}
		}
		if len(calls) != c.calls {
			t.Errorf("%s: %d connections, want %d", c.name, len(calls), c.calls)
		}
		if c.calls == 1 {
			got := calls[0]
			wantPreview := strings.Contains(c.body, `"preview":true`)
			if got.max != c.wantMax || got.preview != wantPreview || got.sql != del || got.t.db != "app" || got.t.workspace != "acme" {
				t.Errorf("%s: write call %+v, want max %d preview %v", c.name, got, c.wantMax, wantPreview)
			}
		}
		if c.decision == "" {
			// A dry run never writes an outcome: no record with affected/committed.
			for _, rec := range auditRecords(t, w.Header().Get("X-Request-ID")) {
				if rec.Affected != nil || rec.Committed != nil {
					t.Errorf("%s: dry-run audit record %+v has a write outcome", c.name, rec)
				}
			}
			continue
		}
		recs := auditRecords(t, w.Header().Get("X-Request-ID"))
		if len(recs) != 1 || recs[0].Decision != c.decision {
			t.Errorf("%s: audit %+v, want one %s record", c.name, recs, c.decision)
			continue
		}
		rec := recs[0]
		if c.decision == "deny" {
			if rec.Rule != c.rule || rec.Affected != nil || rec.Committed != nil {
				t.Errorf("%s: deny record %+v, want rule %s and no affected/committed", c.name, rec, c.rule)
			}
			if c.name == "cap breach" && !strings.Contains(rec.Detail, "150") {
				t.Errorf("%s: deny detail %q, want the row count", c.name, rec.Detail)
			}
			continue
		}
		if rec.Params["sql"] != del || rec.Params["env"] != "dev" || rec.Params["db"] != "app" {
			t.Errorf("%s: audit params %v, want sql/env/db", c.name, rec.Params)
		}
		switch {
		case c.affected == nil && rec.Affected != nil:
			t.Errorf("%s: audit affected %d, want absent", c.name, *rec.Affected)
		case c.affected != nil && (rec.Affected == nil || float64(*rec.Affected) != c.affected.(float64)):
			t.Errorf("%s: audit affected %v, want %v", c.name, rec.Affected, c.affected)
		}
		if rec.Committed == nil || *rec.Committed != c.committed.(bool) {
			t.Errorf("%s: audit committed %v, want %v", c.name, rec.Committed, c.committed)
		}
		if wantErr := c.rule == "error"; wantErr != strings.Contains(rec.Error, "refused") {
			t.Errorf("%s: audit error %q (error row: %v)", c.name, rec.Error, wantErr)
		}
	}

	// A postgres.query allow record carries neither key (raw JSON, not the struct).
	srv := pgExecServer(t, []string{"waves"})
	r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/acme/op/postgres.query", strings.NewReader(`{"env":"dev","db":"app","sql":"SELECT 1"}`))
	w := httptest.NewRecorder()
	srv.executeOp(w, r, "bot-sha", "acme", "postgres.query")
	id := w.Header().Get("X-Request-ID")
	files, _ := filepath.Glob(filepath.Join(audit.GetLogger().Dir(), "audit_*.log"))
	var raw []byte
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, b...)
	}
	found := false
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, `"request_id":"`+id+`"`) {
			found = true
			if strings.Contains(line, `"affected"`) || strings.Contains(line, `"committed"`) {
				t.Errorf("postgres.query audit record has write fields: %s", line)
			}
		}
	}
	if !found {
		t.Errorf("no audit record for postgres.query request %s", id)
	}
}
