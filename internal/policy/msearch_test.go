package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMsearch(t *testing.T) {
	const good = `operations:
  grafana.es:
    connector: http-rest
    site: grafana
    method: POST
    path: /_msearch
    params:
      index: {type: string, required: true}
      query: {type: object, required: true}
    msearch: {index_pattern: 'logs-acme.*'}
`
	for _, c := range []struct {
		name, old, new string
		ok             bool
	}{
		{"valid", "", "", true},
		{"GET", "method: POST", "method: GET", false},
		{"no index", "      index: {type: string, required: true}\n", "", false},
		{"optional query", "query: {type: object, required: true}", "query: {type: object}", false},
		{"body_template", "    path: /_msearch\n", "    path: /_msearch\n    body_template: '{}'\n", false},
		{"slack", "site: grafana", "site: slack", false},
		{"other connector", "connector: http-rest", "connector: mcp", false},
		{"bad pattern", "logs-acme.*", "logs acme", false},
		{"star alone", "logs-acme.*", "*", false},
	} {
		path := filepath.Join(t.TempDir(), "ops.yaml")
		if err := os.WriteFile(path, []byte(strings.Replace(good, c.old, c.new, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := NewRegistry(path); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
