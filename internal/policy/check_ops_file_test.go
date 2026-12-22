package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// CheckOpsFile refuses what a start refuses and also a key this build does not
// know, at any depth, which NewRegistry ignores (EG0114).
func TestCheckOpsFile(t *testing.T) {
	const op = "  a.b:\n    connector: http-rest\n    site: a\n    method: GET\n    path: /x\n"
	for _, c := range []struct{ name, body, want string }{
		{"valid", op, ""},
		{"unknown connector", "  a.b:\n    connector: nope\n", `operation a.b: unknown connector "nope"`},
		{"unknown op block", op + "    newer_block:\n      x: 1\n", "newer_block"},
		{"unknown param key", op + "    params:\n      p: {type: string, newer_key: 1}\n", "newer_key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := writeOps(t, c.body)
			_, err := CheckOpsFile(path)
			if c.want == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %v, want one containing %q", err, c.want)
			}
			if strings.HasPrefix(c.want, "newer") {
				if _, err := NewRegistry(path); err != nil {
					t.Errorf("a normal load must keep ignoring the key, got %v", err)
				}
			}
		})
	}

	empty := filepath.Join(t.TempDir(), "ops.yaml")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckOpsFile(empty); err != nil {
		t.Errorf("empty file, which a start accepts, refused: %v", err)
	}
	if _, err := CheckOpsFile(empty + ".missing"); err == nil {
		t.Error("missing file accepted")
	}
	for _, f := range []string{"operations.yaml", "operations.globex.yaml"} {
		if _, err := CheckOpsFile(filepath.Join("..", "..", "config.example", f)); err != nil {
			t.Errorf("config.example/%s refused: %v", f, err)
		}
	}
}
