package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGitLabOwnNoteLoad: precheck gitlab_own_note loads only on an http-rest op
// with project_id (required string), mr_iid (required int) and note_id (required
// string, pattern ^[0-9]+$); every other shape is refused naming the op (EG0083).
func TestGitLabOwnNoteLoad(t *testing.T) {
	const (
		pid  = "project_id: {type: string, required: true}"
		iid  = "mr_iid: {type: int, required: true}"
		note = "note_id: {type: string, required: true, pattern: '^[0-9]+$'}"
		body = "body: {type: string, required: true}"
	)
	params := func(ps ...string) string { return "params: {" + strings.Join(ps, ", ") + "}" }
	valid := params(pid, iid, note, body)
	cases := []struct{ name, connector, method, op, want string }{
		{"valid", "", "", valid, ""},
		{"valid DELETE", "", "DELETE", params(pid, iid, note), ""},
		{"wrong connector", "postgres", "", valid, "http-rest"},
		{"multipart", "", "", params(pid, iid, note, "f: {type: string}", "c: {type: string}") + "\n    multipart: {field: file, filename_param: f, content_param: c}", "multipart"},
		{"slack_file_content", "", "", valid + "\n    slack_file_content: true", "slack_file_content"},
		{"jira_attachment_content", "", "", valid + "\n    jira_attachment_content: true", "jira_attachment_content"},
		{"project_id missing", "", "", params(iid, note), "project_id"},
		{"project_id not string", "", "", params("project_id: {type: int, required: true}", iid, note), "project_id"},
		{"project_id not required", "", "", params("project_id: {type: string}", iid, note), "project_id"},
		{"mr_iid missing", "", "", params(pid, note), "mr_iid"},
		{"mr_iid not int", "", "", params(pid, "mr_iid: {type: string, required: true}", note), "mr_iid"},
		{"mr_iid not required", "", "", params(pid, "mr_iid: {type: int}", note), "mr_iid"},
		{"note_id missing", "", "", params(pid, iid), "note_id"},
		{"note_id not string", "", "", params(pid, iid, "note_id: {type: int, required: true, pattern: '^[0-9]+$'}"), "note_id"},
		{"note_id not required", "", "", params(pid, iid, "note_id: {type: string, pattern: '^[0-9]+$'}"), "note_id"},
		{"note_id no pattern", "", "", params(pid, iid, "note_id: {type: string, required: true}"), "note_id"},
		{"note_id other pattern", "", "", params(pid, iid, "note_id: {type: string, required: true, pattern: '^[0-9]*$'}"), "note_id"},
	}
	dir := t.TempDir()
	for _, c := range cases {
		connector, method := "http-rest", "PUT"
		if c.connector != "" {
			connector = c.connector
		}
		if c.method != "" {
			method = c.method
		}
		path := filepath.Join(dir, "ops.yaml")
		yml := "operations:\n  gitlab.x:\n    connector: " + connector + "\n    site: gitlab\n    method: " + method +
			"\n    path: /projects/{project_id|urlencode}/merge_requests/{mr_iid}/notes/{note_id}\n    precheck: gitlab_own_note\n    " + c.op + "\n"
		if err := os.WriteFile(path, []byte(yml), 0600); err != nil {
			t.Fatal(err)
		}
		r := &OperationRegistry{Operations: map[string]*Operation{}}
		err := r.loadFromFile(path)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: unexpected load error: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), "gitlab.x") ||
			!strings.Contains(err.Error(), "gitlab_own_note") || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: error = %v, want one naming gitlab.x, gitlab_own_note and %q", c.name, err, c.want)
		}
	}
}
