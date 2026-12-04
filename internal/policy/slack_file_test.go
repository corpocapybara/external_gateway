package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/external_gateway/internal/config"
)

func TestSlackFileOpFromExampleCatalog(t *testing.T) {
	r, err := NewRegistry(filepath.Join("..", "..", "config.example", "operations.yaml"))
	if err != nil {
		t.Fatalf("loading example catalog: %v", err)
	}
	op, ok := r.Get("slack.file")
	if !ok {
		t.Fatal("slack.file is not declared")
	}
	if op.Method != "GET" || op.Path != "/files.info" || op.Site != "slack" {
		t.Fatalf("unexpected op shape: %s %s on %s", op.Method, op.Path, op.Site)
	}
	w := ws(config.WorkspacePolicy{})
	if err := r.ValidateParams(op, map[string]interface{}{"file": "F0FILE123"}, w); err != nil {
		t.Fatalf("valid file id rejected: %v", err)
	}
	for _, bad := range []string{"", "f0file123", "F0FILE123&token=x", "../F0FILE123", "https://files.slack.com/files-pri/T1-F1/x"} {
		if err := r.ValidateParams(op, map[string]interface{}{"file": bad}, w); err == nil {
			t.Fatalf("file %q should be rejected", bad)
		}
	}
	if err := r.ValidateParams(op, map[string]interface{}{}, w); err == nil {
		t.Fatal("missing file should be rejected")
	}
}

func TestSlackFileContentOpFromExampleCatalog(t *testing.T) {
	r, err := NewRegistry(filepath.Join("..", "..", "config.example", "operations.yaml"))
	if err != nil {
		t.Fatalf("loading example catalog: %v", err)
	}
	op, ok := r.Get("slack.file_content")
	if !ok {
		t.Fatal("slack.file_content is not declared")
	}
	if !op.SlackFileContent || op.Method != "GET" || op.Site != "slack" {
		t.Fatalf("unexpected op shape: %+v", op)
	}
	w := ws(config.WorkspacePolicy{})
	if err := r.ValidateParams(op, map[string]interface{}{"file": "F0FILE123"}, w); err != nil {
		t.Fatalf("valid file id rejected: %v", err)
	}
	if err := r.ValidateParams(op, map[string]interface{}{"file": "https://files.slack.com/files-pri/T1-F1/x"}, w); err == nil {
		t.Fatal("a url must be rejected")
	}
	if err := r.ValidateParams(op, map[string]interface{}{"file": "F1", "url": "https://evil.example"}, w); err == nil {
		t.Fatal("an extra url param must be rejected")
	}
}

// EG0085: loading rules for slack_file_max_bytes.
func TestSlackFileMaxBytesLoad(t *testing.T) {
	head := "operations:\n  a.b:\n    connector: http-rest\n    site: s\n    method: GET\n    path: /x\n"
	fileParam := "    params:\n      file: {type: string, required: true}\n"
	slack := func(extra string) string { return head + "    slack_file_content: true\n" + extra + fileParam }
	jira := head + "    jira_attachment_content: true\n    slack_file_max_bytes: 5\n" +
		"    params:\n      key: {type: string, required: true}\n      id: {type: string, required: true}\n"
	const maxMsg = "operation a.b: slack_file_max_bytes must be an integer from 1 to 10485760"
	const needs = "operation a.b: slack_file_max_bytes needs slack_file_content"
	cases := []struct{ name, body, want string }{
		{"absent", slack(""), ""},
		{"1", slack("    slack_file_max_bytes: 1\n"), ""},
		{"limit", slack("    slack_file_max_bytes: 10485760\n"), ""},
		{"0", slack("    slack_file_max_bytes: 0\n"), maxMsg},
		{"over", slack("    slack_file_max_bytes: 10485761\n"), maxMsg},
		{"string", slack("    slack_file_max_bytes: x\n"), maxMsg},
		{"quoted int", slack("    slack_file_max_bytes: '5'\n"), maxMsg},
		{"float", slack("    slack_file_max_bytes: 1.5\n"), maxMsg},
		{"float whole", slack("    slack_file_max_bytes: 1.0\n"), maxMsg},
		{"negative", slack("    slack_file_max_bytes: -5\n"), maxMsg},
		{"beyond int", slack("    slack_file_max_bytes: 99999999999999999999\n"), maxMsg},
		{"bool", slack("    slack_file_max_bytes: true\n"), maxMsg},
		{"plain op", head + "    slack_file_max_bytes: 5\n" + fileParam, needs},
		{"jira op", jira, needs},
	}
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

// EG0085: the cap reaches the op as SlackFileMaxBytes (0 when unset).
func TestSlackFileMaxBytesResolved(t *testing.T) {
	op := func(id, extra string) string {
		return "  " + id + ":\n    connector: http-rest\n    site: s\n    method: GET\n    path: /x\n    slack_file_content: true\n" +
			extra + "    params:\n      file: {type: string, required: true}\n"
	}
	p := filepath.Join(t.TempDir(), "ops.yaml")
	if err := os.WriteFile(p, []byte("operations:\n"+op("a.b", "    slack_file_max_bytes: 2048\n")+op("a.c", "")), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := NewRegistry(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Operations["a.b"].SlackFileMaxBytes; got != 2048 {
		t.Errorf("a.b cap = %d, want 2048", got)
	}
	if got := r.Operations["a.c"].SlackFileMaxBytes; got != 0 {
		t.Errorf("a.c cap = %d, want 0", got)
	}
}
