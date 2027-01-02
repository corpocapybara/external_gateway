package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every environment of the claude site is checked at load (EG0142 D9).
func TestClaudeSessionsConfig(t *testing.T) {
	for _, c := range []struct{ name, env, want string }{
		{"valid", "{transcripts_root: 'C:/data/projects', include: ['C--dev-acme*'], exclude: ['C--dev-acme-dev-tools*']}", ""},
		{"valid without exclude", "{transcripts_root: '/data/projects', include: ['x']}", ""},
		{"nothing set", "{}", "transcripts_root must be an absolute path"},
		{"no environments", "-", "needs an environment"},
		{"empty root", "{transcripts_root: '', include: ['x']}", "transcripts_root must be an absolute path"},
		{"relative root", "{transcripts_root: 'projects', include: ['x']}", "transcripts_root must be an absolute path"},
		{"empty include", "{transcripts_root: 'C:/p', include: []}", "include needs"},
		{"blank include", "{transcripts_root: 'C:/p', include: ['']}", "include needs"},
		{"bad include glob", "{transcripts_root: 'C:/p', include: ['C--dev-[']}", "bad folder-name glob"},
		{"bad exclude glob", "{transcripts_root: 'C:/p', include: ['x'], exclude: ['[']}", "bad folder-name glob"},
	} {
		if c.name == "valid without exclude" && filepath.Separator == '\\' {
			c.env = "{transcripts_root: 'D:/data/projects', include: ['x']}"
		}
		yaml := `agents: [{id: a, token_sha256: x}]
workspaces:
  w:
    sites:
      claude:
        environments:
          local: ` + c.env + "\n"
		if c.env == "-" {
			yaml = "agents: [{id: a, token_sha256: x}]\nworkspaces:\n  w:\n    sites:\n      claude: {}\n"
		}
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(path)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
