package policy

import (
	"strings"
	"testing"

	"github.com/external_gateway/internal/config"
)

// TestPostgresExecLoad covers the env_scope / postgres exec load check (EG0081).
func TestPostgresExecLoad(t *testing.T) {
	const params = "params: {env: {type: string, required: true}, db: {type: string, required: true}, sql: {type: string, required: true}, max_rows: {type: int, min: 1, max: 1000, default: 100}}"
	const noCap = "params: {env: {type: string, required: true}, sql: {type: string, required: true}"
	const scope = "constraints: [{type: env_scope, envs: [dev, stg]}]"
	cases := []struct{ name, id, connector, body, want string }{
		{"valid", "postgres.exec", "postgres", params + "\n    " + scope, ""},
		{"valid other id", "pg.exec", "postgres", params + "\n    " + scope, ""},
		{"missing env_scope", "postgres.exec", "postgres", params, "exactly one env_scope"},
		{"pg.exec without env_scope", "pg.exec", "postgres", params, "exactly one env_scope"},
		{"two env_scopes", "postgres.exec", "postgres", params + "\n    constraints: [{type: env_scope, envs: [dev]}, {type: env_scope, envs: [stg]}]", "exactly one env_scope"},
		{"empty list", "postgres.exec", "postgres", params + "\n    constraints: [{type: env_scope, envs: []}]", "non-empty list"},
		{"envs not a list", "postgres.exec", "postgres", params + "\n    constraints: [{type: env_scope, envs: dev}]", "non-empty list"},
		{"empty env name", "postgres.exec", "postgres", params + "\n    constraints: [{type: env_scope, envs: [dev, '']}]", "empty name"},
		{"prod-x", "postgres.exec", "postgres", params + "\n    constraints: [{type: env_scope, envs: [dev, prod-x]}]", "prod"},
		{"PROD_x", "postgres.exec", "postgres", params + "\n    constraints: [{type: env_scope, envs: [PROD_x]}]", "prod"},
		{"env not required", "postgres.exec", "postgres", "params: {env: {type: string}, sql: {type: string, required: true}}\n    " + scope, "required env param"},
		{"env with default", "postgres.exec", "postgres", "params: {env: {type: string, required: true, default: dev}, sql: {type: string, required: true}}\n    " + scope, "required env param"},
		{"no env param", "postgres.exec", "postgres", "params: {sql: {type: string, required: true}}\n    " + scope, "required env param"},
		{"max_rows missing", "postgres.exec", "postgres", noCap + "}\n    " + scope, "max_rows"},
		{"max_rows no default", "postgres.exec", "postgres", noCap + ", max_rows: {type: int, min: 1, max: 1000}}\n    " + scope, "max_rows"},
		{"max_rows over 1000", "postgres.exec", "postgres", noCap + ", max_rows: {type: int, min: 1, max: 5000, default: 100}}\n    " + scope, "max_rows"},
		{"max_rows no min", "postgres.exec", "postgres", noCap + ", max_rows: {type: int, max: 1000, default: 100}}\n    " + scope, "max_rows"},
		{"max_rows string", "postgres.exec", "postgres", noCap + ", max_rows: {type: string, default: '100'}}\n    " + scope, "max_rows"},
		{"response block", "postgres.exec", "postgres", params + "\n    " + scope + "\n    response: {allow_fields: [affected]}", "response block"},
		{"env_scope on another op validated", "jira.x", "http-rest", "params: {env: {type: string}}\n    constraints: [{type: env_scope, envs: []}]", "non-empty list"},
		{"env_scope on another op may name prod", "jira.x", "http-rest", "params: {env: {type: string}}\n    constraints: [{type: env_scope, envs: [prod]}]", ""},
		{"postgres.query untouched", "postgres.query", "postgres", params, ""},
	}
	for _, c := range cases {
		path := writeOps(t, "  "+c.id+":\n    connector: "+c.connector+"\n    site: postgres\n    "+c.body+"\n")
		r := &OperationRegistry{Operations: map[string]*Operation{}}
		err := r.loadFromFile(path)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: unexpected load error: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.id) || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: error = %v, want one naming %s and containing %q", c.name, err, c.id, c.want)
		}
	}
}

// TestEnvScopeConstraint checks env_scope at request time: exact name match only.
func TestEnvScopeConstraint(t *testing.T) {
	r := &OperationRegistry{}
	op := &Operation{ID: "postgres.exec", Connector: "postgres",
		Constraints: []map[string]interface{}{{"type": "env_scope", "envs": []interface{}{"dev", "stg"}}}}
	w := &config.Workspace{}
	for _, env := range []interface{}{"dev", "stg"} {
		if err := r.CheckConstraints(op, map[string]interface{}{"env": env}, w); err != nil {
			t.Errorf("env %v refused: %v", env, err)
		}
	}
	for _, env := range []interface{}{"prod-alfa", "DEV", "dev ", "", nil, 5} {
		if err := r.CheckConstraints(op, map[string]interface{}{"env": env}, w); err == nil {
			t.Errorf("env %v allowed", env)
		}
	}
	bad := &Operation{ID: "x", Constraints: []map[string]interface{}{{"type": "env_scope"}}}
	if err := r.CheckConstraints(bad, map[string]interface{}{"env": "dev"}, w); err == nil {
		t.Error("env_scope without envs must fail closed")
	}
}
