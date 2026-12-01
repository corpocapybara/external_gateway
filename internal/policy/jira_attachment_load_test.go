package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T0008: ops loading rules for jira_attachment_content.
func TestJiraAttachmentContentLoad(t *testing.T) {
	const keyID = "    params:\n      key: {type: string, required: true}\n      id: {type: string, required: true}\n"
	op := func(connector, extra, params string) string {
		return "operations:\n  a.b:\n    connector: " + connector + "\n    site: s\n    method: GET\n    path: /x\n" +
			"    jira_attachment_content: true\n" + extra + params
	}
	const shape = "operation a.b: jira_attachment_content needs an http-rest op without slack_file_content, multipart, body_template, response.allow_fields or precheck"
	cases := []struct{ name, body, want string }{
		{"valid", op("http-rest", "", keyID), ""},
		{"postgres", op("postgres", "", keyID), shape},
		{"slack_file_content", op("http-rest", "    slack_file_content: true\n", keyID), shape},
		{"multipart", op("http-rest", "    multipart: {field: f, filename_param: key, content_param: id}\n", keyID), shape},
		{"body_template", op("http-rest", "    body_template: '{}'\n", keyID), shape},
		{"allow_fields", op("http-rest", "    response:\n      allow_fields: [x]\n", keyID), shape},
		{"key missing", op("http-rest", "", "    params:\n      id: {type: string, required: true}\n"), "operation a.b: jira_attachment_content needs a required key param"},
		{"key optional", op("http-rest", "", "    params:\n      key: {type: string}\n      id: {type: string, required: true}\n"), "needs a required key param"},
		{"id missing", op("http-rest", "", "    params:\n      key: {type: string, required: true}\n"), "operation a.b: jira_attachment_content needs a required id param"},
		{"id optional", op("http-rest", "", "    params:\n      key: {type: string, required: true}\n      id: {type: string, required: false}\n"), "needs a required id param"},
		// A jira_issue_link precheck op with the field is refused by the precheck guard, which names it.
		{"precheck", op("http-rest", "    precheck: jira_issue_link\n    constraints:\n      - type: jira_key_scope\n        projects: [PROJ]\n        issue_keys: [key]\n",
			"    params:\n      key: {type: string, required: true}\n      id: {type: string, required: true, pattern: '^[0-9]+$'}\n"),
			"operation a.b: precheck jira_issue_link needs an http-rest op without slack_file_content, multipart or jira_attachment_content"},
	}
	// EG0082: jira_attachment_api, jira_attachment_max_bytes and the filename param.
	const apiMsg = "operation a.b: jira_attachment_api must be server or cloud"
	const maxMsg = "operation a.b: jira_attachment_max_bytes must be an integer from 1 to 10485760"
	const both = "operation a.b: jira_attachment_content with both id and filename needs both optional"
	plain := "operations:\n  a.b:\n    connector: http-rest\n    site: s\n    method: GET\n    path: /x\n"
	params := func(p string) string { return "    params:\n" + p }
	keyReq := "      key: {type: string, required: true}\n"
	scope := "    constraints:\n      - type: jira_key_scope\n        projects: [PROJ]\n        issue_keys: [key]\n"
	cases = append(cases, []struct{ name, body, want string }{
		{"api cloud", op("http-rest", "    jira_attachment_api: cloud\n", keyID), ""},
		{"api server", op("http-rest", "    jira_attachment_api: server\n", keyID), ""},
		{"api null", op("http-rest", "    jira_attachment_api: null\n", keyID), ""},
		{"api Cloud", op("http-rest", "    jira_attachment_api: Cloud\n", keyID), apiMsg + `, got "Cloud"`},
		{"api v3", op("http-rest", "    jira_attachment_api: v3\n", keyID), apiMsg},
		{"api empty", op("http-rest", "    jira_attachment_api: ''\n", keyID), apiMsg + `, got ""`},
		{"max 1", op("http-rest", "    jira_attachment_max_bytes: 1\n", keyID), ""},
		{"max limit", op("http-rest", "    jira_attachment_max_bytes: 10485760\n", keyID), ""},
		{"max 0", op("http-rest", "    jira_attachment_max_bytes: 0\n", keyID), maxMsg},
		{"max -1", op("http-rest", "    jira_attachment_max_bytes: -1\n", keyID), maxMsg},
		{"max over", op("http-rest", "    jira_attachment_max_bytes: 10485761\n", keyID), maxMsg},
		{"max string", op("http-rest", "    jira_attachment_max_bytes: x\n", keyID), maxMsg},
		{"max quoted int", op("http-rest", "    jira_attachment_max_bytes: '5'\n", keyID), maxMsg},
		{"max float", op("http-rest", "    jira_attachment_max_bytes: 1.5\n", keyID), maxMsg},
		{"max float whole", op("http-rest", "    jira_attachment_max_bytes: 5.0\n", keyID), maxMsg},
		{"max bool", op("http-rest", "    jira_attachment_max_bytes: true\n", keyID), maxMsg},
		{"max beyond int", op("http-rest", "    jira_attachment_max_bytes: 99999999999999999999\n", keyID), maxMsg},
		{"api without content", plain + "    jira_attachment_api: cloud\n" + keyID, "operation a.b: jira_attachment_api needs jira_attachment_content"},
		{"max without content", plain + "    jira_attachment_max_bytes: 5\n" + keyID, "operation a.b: jira_attachment_max_bytes needs jira_attachment_content"},
		{"filename only required", op("http-rest", "", params(keyReq+"      filename: {type: string, required: true}\n")), ""},
		{"filename only optional", op("http-rest", "", params(keyReq+"      filename: {type: string}\n")), ""},
		{"both optional", op("http-rest", "", params(keyReq+"      id: {type: string}\n      filename: {type: string}\n")), ""},
		{"both, id required", op("http-rest", "", params(keyReq+"      id: {type: string, required: true}\n      filename: {type: string}\n")), both},
		{"both, filename required", op("http-rest", "", params(keyReq+"      id: {type: string}\n      filename: {type: string, required: true}\n")), both},
		{"filename without key", op("http-rest", "", params("      filename: {type: string, required: true}\n")), "operation a.b: jira_attachment_content needs a required key param"},
		{"id with default", op("http-rest", "", params(keyReq+"      id: {type: string, default: '1'}\n      filename: {type: string}\n")),
			"operation a.b: jira_attachment_content needs id to be type string without a default"},
		{"filename int", op("http-rest", "", params(keyReq+"      filename: {type: int}\n")),
			"operation a.b: jira_attachment_content needs filename to be type string without a default"},
		{"filename with key scope", op("http-rest", "    jira_attachment_api: cloud\n    jira_attachment_max_bytes: 10485760\n"+scope,
			params(keyReq+"      id: {type: string}\n      filename: {type: string, maxlen: 255}\n")), ""},
	}...)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "ops.yaml")
			if err := os.WriteFile(p, []byte(c.body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := NewRegistry(p)
			if c.want == "" {
				if err != nil {
					t.Fatalf("valid op refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// EG0082: the cap reaches the op as JiraAttachmentMaxBytes (0 when unset).
func TestJiraAttachmentMaxBytesResolved(t *testing.T) {
	body := "operations:\n" +
		"  a.b:\n    connector: http-rest\n    site: s\n    method: GET\n    path: /x\n    jira_attachment_content: true\n" +
		"    jira_attachment_max_bytes: 1024\n    params:\n      key: {type: string, required: true}\n      id: {type: string, required: true}\n" +
		"  a.c:\n    connector: http-rest\n    site: s\n    method: GET\n    path: /x\n    jira_attachment_content: true\n" +
		"    params:\n      key: {type: string, required: true}\n      id: {type: string, required: true}\n"
	p := filepath.Join(t.TempDir(), "ops.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := NewRegistry(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Operations["a.b"].JiraAttachmentMaxBytes; got != 1024 {
		t.Errorf("a.b cap = %d, want 1024", got)
	}
	if got := r.Operations["a.c"].JiraAttachmentMaxBytes; got != 0 {
		t.Errorf("a.c cap = %d, want 0", got)
	}
}
