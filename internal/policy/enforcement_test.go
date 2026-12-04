package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/external_gateway/internal/config"
)

func ws(p config.WorkspacePolicy) *config.Workspace {
	return &config.Workspace{Policy: p}
}

func TestValidateParamsRejectsUnknown(t *testing.T) {
	r := &OperationRegistry{}
	op := &Operation{Params: map[string]ParamDef{"a": {Type: "string"}}}
	err := r.ValidateParams(op, map[string]interface{}{"a": "x", "sudo": "root"}, ws(config.WorkspacePolicy{}))
	if err == nil {
		t.Fatal("expected unknown parameter to be rejected")
	}
	// env/cluster are always permitted even if not declared.
	if err := r.ValidateParams(op, map[string]interface{}{"a": "x", "env": "prod"}, ws(config.WorkspacePolicy{})); err != nil {
		t.Fatalf("env should be permitted: %v", err)
	}
}

func TestValidateParamsEnforcesRepoAllowlist(t *testing.T) {
	r := &OperationRegistry{}
	op := &Operation{Params: map[string]ParamDef{"repo": {Type: "enum", From: "$workspace.github_repos"}}}
	w := ws(config.WorkspacePolicy{GithubRepos: []string{"allowed-repo"}})

	if err := r.ValidateParams(op, map[string]interface{}{"repo": "allowed-repo"}, w); err != nil {
		t.Fatalf("allowed repo rejected: %v", err)
	}
	if err := r.ValidateParams(op, map[string]interface{}{"repo": "secret-repo"}, w); err == nil {
		t.Fatal("expected disallowed repo to be rejected")
	}
	// Unconfigured list => no restriction.
	if err := r.ValidateParams(op, map[string]interface{}{"repo": "anything"}, ws(config.WorkspacePolicy{})); err != nil {
		t.Fatalf("unconfigured allow-list must not restrict: %v", err)
	}
}

func TestValidateParamsIntMax(t *testing.T) {
	r := &OperationRegistry{}
	op := &Operation{Params: map[string]ParamDef{"n": {Type: "int", Max: 100}}}
	if err := r.ValidateParams(op, map[string]interface{}{"n": float64(50)}, ws(config.WorkspacePolicy{})); err != nil {
		t.Fatalf("value within max rejected: %v", err)
	}
	if err := r.ValidateParams(op, map[string]interface{}{"n": float64(100000)}, ws(config.WorkspacePolicy{})); err == nil {
		t.Fatal("expected value over max to be rejected")
	}
}

func TestValidateParamsIntWhole(t *testing.T) {
	r := &OperationRegistry{}
	op := &Operation{Params: map[string]ParamDef{"n": {Type: "int", Min: 1, Max: 1000}}}
	for _, v := range []float64{2, 2.0, 1, 1000} {
		if err := r.ValidateParams(op, map[string]interface{}{"n": v}, ws(config.WorkspacePolicy{})); err != nil {
			t.Errorf("%v refused: %v", v, err)
		}
	}
	for _, v := range []float64{1.5, 0.5, 999.999} {
		err := r.ValidateParams(op, map[string]interface{}{"n": v}, ws(config.WorkspacePolicy{}))
		if err == nil || !strings.Contains(err.Error(), "must be an integer") {
			t.Errorf("%v: error %v, want must be an integer", v, err)
		}
	}
}

func TestValidateParamsBoolRequiresJSONBoolean(t *testing.T) {
	r := &OperationRegistry{}
	op := &Operation{Params: map[string]ParamDef{"flag": {Type: "bool"}}}
	for _, val := range []interface{}{true, false} {
		if err := r.ValidateParams(op, map[string]interface{}{"flag": val}, ws(config.WorkspacePolicy{})); err != nil {
			t.Fatalf("boolean %v rejected: %v", val, err)
		}
	}
	for _, val := range []interface{}{"yes", "true", float64(1), nil} {
		if err := r.ValidateParams(op, map[string]interface{}{"flag": val}, ws(config.WorkspacePolicy{})); err == nil {
			t.Fatalf("expected non-boolean %#v to be rejected", val)
		}
	}
}

func TestValidateParamsStringPattern(t *testing.T) {
	r := &OperationRegistry{}
	op := &Operation{Params: map[string]ParamDef{"key": {Type: "string", Pattern: `^DESK-[0-9]+$`}}}
	if err := r.ValidateParams(op, map[string]interface{}{"key": "DESK-145220"}, ws(config.WorkspacePolicy{})); err != nil {
		t.Fatalf("matching key rejected: %v", err)
	}
	for _, val := range []string{"OTHER-1", "DESK-1/../OTHER-2", "desk-1", "DESK-", "xDESK-1", "DESK-1\n"} {
		if err := r.ValidateParams(op, map[string]interface{}{"key": val}, ws(config.WorkspacePolicy{})); err == nil {
			t.Fatalf("expected %q to be rejected", val)
		}
	}
}

func TestValidateParamsObjectKeys(t *testing.T) {
	r := &OperationRegistry{}
	op := &Operation{Params: map[string]ParamDef{"fields": {Type: "object", Keys: []string{"summary", "customfield_1"}}}}
	allowed := map[string]interface{}{"summary": "s", "customfield_1": map[string]interface{}{"id": "7"}}
	if err := r.ValidateParams(op, map[string]interface{}{"fields": allowed}, ws(config.WorkspacePolicy{})); err != nil {
		t.Fatalf("allowed keys rejected: %v", err)
	}
	extra := map[string]interface{}{"summary": "s", "assignee": "root"}
	if err := r.ValidateParams(op, map[string]interface{}{"fields": extra}, ws(config.WorkspacePolicy{})); err == nil {
		t.Fatal("expected undeclared key to be rejected")
	}
	for _, val := range []interface{}{`{"summary":"s"}`, []interface{}{"summary"}, float64(1)} {
		if err := r.ValidateParams(op, map[string]interface{}{"fields": val}, ws(config.WorkspacePolicy{})); err == nil {
			t.Fatalf("expected non-object %#v to be rejected", val)
		}
	}
}

func TestJQLScopeInjectsFilter(t *testing.T) {
	c := &JQLScopeConstraint{}
	w := ws(config.WorkspacePolicy{JiraProjects: []string{"MD", "PROJ"}})
	params := map[string]interface{}{"jql": "project = SECRET OR status = Open"}
	if err := c.Check(nil, params, w); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, _ := params["jql"].(string)
	want := "(project = SECRET OR status = Open) AND project in (MD,PROJ)"
	if got != want {
		t.Fatalf("jql = %q, want %q", got, want)
	}
}

func TestJQLScopeLiteralProjectsOverrideWorkspace(t *testing.T) {
	r := &OperationRegistry{}
	w := ws(config.WorkspacePolicy{JiraProjects: []string{"MD"}})
	op := &Operation{ID: "corp.search", Constraints: []map[string]interface{}{
		{"type": "jql_scope", "projects": []interface{}{"DESK"}},
	}}
	params := map[string]interface{}{"jql": "status = Open ORDER BY created DESC"}
	if err := r.CheckConstraints(op, params, w); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got, want := params["jql"], "(status = Open) AND project in (DESK) ORDER BY created DESC"; got != want {
		t.Fatalf("jql = %q, want %q", got, want)
	}
	empty := &Operation{ID: "corp.search", Constraints: []map[string]interface{}{
		{"type": "jql_scope", "projects": []interface{}{}},
	}}
	if err := r.CheckConstraints(empty, map[string]interface{}{"jql": "status = Open"}, w); err == nil {
		t.Fatal("expected an empty literal project list to deny, not unscope")
	}
}

func TestLoadRejectsBadMultipartSpec(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ops.yaml")
	ops := "operations:\n  x.attach:\n    connector: http-rest\n    site: x\n    method: POST\n    path: /a\n    multipart:\n      field: file\n      filename_param: filename\n      content_param: content\n    params:\n      filename:\n        type: string\n"
	if err := os.WriteFile(path, []byte(ops), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := NewRegistry(path)
	if err == nil {
		t.Fatal("expected a multipart op without its content param to be rejected at load")
	}
	if !strings.Contains(err.Error(), "multipart") {
		t.Fatalf("NewRegistry error %q, want the multipart rule's error", err)
	}
}

func TestJQLScopeNoProjectsNoop(t *testing.T) {
	c := &JQLScopeConstraint{}
	params := map[string]interface{}{"jql": "status = Open"}
	if err := c.Check(nil, params, ws(config.WorkspacePolicy{})); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := params["jql"].(string); got != "status = Open" {
		t.Fatalf("jql should be unchanged when no projects configured, got %q", got)
	}
}

func TestJQLScopeKeepsTrailingOrderBy(t *testing.T) {
	c := &JQLScopeConstraint{}
	w := ws(config.WorkspacePolicy{JiraProjects: []string{"MD", "PROJ"}})
	cases := []struct{ name, jql, want string }{
		{"desc", `status = Open ORDER BY updated DESC`, `(status = Open) AND project in (MD,PROJ) ORDER BY updated DESC`},
		{"lowercase multi", `status = Open order by priority desc, created`, `(status = Open) AND project in (MD,PROJ) order by priority desc, created`},
		{"custom field", `status = Open ORDER BY cf[10117] ASC, "Story Points" DESC`, `(status = Open) AND project in (MD,PROJ) ORDER BY cf[10117] ASC, "Story Points" DESC`},
		{"only order by", `ORDER BY created DESC`, `project in (MD,PROJ) ORDER BY created DESC`},
		{"order by in string", `summary ~ "x ORDER BY y"`, `(summary ~ "x ORDER BY y") AND project in (MD,PROJ)`},
		{"word ending in or", `labels = color ORDER BY key`, `(labels = color) AND project in (MD,PROJ) ORDER BY key`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			params := map[string]interface{}{"jql": tc.jql}
			if err := c.Check(nil, params, w); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := params["jql"].(string); got != tc.want {
				t.Fatalf("jql = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestJQLScopeRejectsScopeEscapes(t *testing.T) {
	c := &JQLScopeConstraint{}
	w := ws(config.WorkspacePolicy{JiraProjects: []string{"MD"}})
	for name, jql := range map[string]string{
		"stray close paren":   `project = SECRET) OR (project = SECRET`,
		"unclosed paren":      `(project = MD`,
		"unclosed quote":      `summary ~ "abc`,
		"paren in order by":   `status = Open ORDER BY created) OR (project = SECRET`,
		"predicate in order":  `status = Open ORDER BY created, project = SECRET`,
		"function in order":   `status = Open ORDER BY now()`,
		"second order by":     `status = Open ORDER BY created ORDER BY key`,
		"order by no field":   `status = Open ORDER BY`,
		"order by then query": `status = Open ORDER BY created DESC OR project = SECRET`,
	} {
		t.Run(name, func(t *testing.T) {
			params := map[string]interface{}{"jql": jql}
			if err := c.Check(nil, params, w); err == nil {
				t.Fatalf("expected %q to be rejected, got jql %q", jql, params["jql"])
			}
		})
	}
}
