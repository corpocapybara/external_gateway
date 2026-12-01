package policy

import "testing"

// jiraMoveOp renders a jira-move op with the given action, param type,
// required flag and jira_key_scope issue_keys ("" drops the constraint).
func jiraMoveOp(path, typ, required, issueKeys string) string {
	op := "  jira.convert_subtask:\n    connector: jira-move\n    site: jira\n    path: " + path + "\n    params:\n" +
		"      key: {type: " + typ + ", required: " + required + "}\n" +
		"      parent: {type: string, required: true}\n"
	if issueKeys != "" {
		op += "    constraints:\n      - type: jira_key_scope\n        projects: $workspace.jira_projects\n        issue_keys: " + issueKeys + "\n"
	}
	return op
}

// TestJiraMoveOpLoad: a jira-move op loads only with its one action, required
// string key and parent, and a jira_key_scope naming both (EG0080).
func TestJiraMoveOpLoad(t *testing.T) {
	if _, err := NewRegistry(writeOps(t, jiraMoveOp("convert_subtask", "string", "true", "[key, parent]"))); err != nil {
		t.Fatalf("valid op: %v", err)
	}
	cases := map[string]struct{ op, want string }{
		"unknown action":   {jiraMoveOp("move", "string", "true", "[key, parent]"), `unknown jira-move action "move"`},
		"key not required": {jiraMoveOp("convert_subtask", "string", "false", "[key, parent]"), "required string param key"},
		"key not string":   {jiraMoveOp("convert_subtask", "int", "true", "[key, parent]"), "required string param key"},
		"no scope":         {jiraMoveOp("convert_subtask", "string", "true", ""), "jira_key_scope constraint with key and parent"},
		"parent unscoped":  {jiraMoveOp("convert_subtask", "string", "true", "[key]"), "jira_key_scope constraint with key and parent"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) { wantLoadError(t, writeOps(t, c.op), c.want) })
	}
}
