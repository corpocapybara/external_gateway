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
    headers: {Content-Type: application/x-ndjson}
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
		{"every logs index", "logs-acme.*", "logs-*", true},
		{"GET", "method: POST", "method: GET", false},
		{"no index", "      index: {type: string, required: true}\n", "", false},
		{"optional query", "query: {type: object, required: true}", "query: {type: object}", false},
		{"body_template", "    path: /_msearch\n", "    path: /_msearch\n    body_template: '{}'\n", false},
		{"slack", "site: grafana", "site: slack", false},
		{"other connector", "connector: http-rest", "connector: mcp", false},
		{"bad pattern", "logs-acme.*", "logs acme", false},
		{"star alone", "logs-acme.*", "*", false},
		{"multipart", "    path: /_msearch\n", "    path: /_msearch\n    multipart: {field: f, filename_param: index, content_param: query}\n", false},
		{"index type", "index: {type: string", "index: {type: int", false},
		{"query type", "query: {type: object", "query: {type: string", false},
		{"no content type", "    headers: {Content-Type: application/x-ndjson}\n", "", false},
		{"other content type", "application/x-ndjson", "application/json", false},
		{"other key spelling", "{Content-Type:", "{content-type:", false},
	} {
		path := filepath.Join(t.TempDir(), "ops.yaml")
		if err := os.WriteFile(path, []byte(strings.Replace(good, c.old, c.new, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := NewRegistry(path)
		if (err == nil) != c.ok || (err != nil && !strings.Contains(err.Error(), "msearch")) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// A wildcard index passes only when it cannot reach outside the pattern.
func TestMsearchMatchesWildcard(t *testing.T) {
	for _, c := range []struct {
		pattern, index string
		want           bool
	}{
		{"logs-acme.*", "logs-acme.app", true},
		{"logs-acme.*", "logs-acme.*", true},
		{"logs-acme.*", "logs-acme.app-*", true},
		{"logs-acme.*", "logs-acme.*-2026.*", true},
		{"logs-acme.*", "logs-*", false},
		{"logs-acme.*", "logs-acme*", false},
		{"logs-acme.*", "*", false},
		{"logs-acme.*", "*logs-acme.app", false},
		{"logs-acme.*", "logs-acme.a?", false},
		{"logs-acme.*", "logs-acme.a,logs-b", false},
		{"logs-*-acme", "logs-*", false},
		{"logs-*-acme", "logs-a*-acme", true},
		{"logs-*", "logs-*", true},
		{"logs-*", "logs-postgresql.log-*", true},
		{"logs-*", "*", false},
		{"logs-*", "logstash-x", false},
		{"logs-*", "logs*", false},
		{"logs-*", "metrics-*", false},
		{"logs-*", ".kibana", false},
		{"logs-*", "logs-a,logs-b", false},
		{"logs-acme.one", "logs-acme.*", false},
		{"logs-acme.one", "logs-acme.one", true},
	} {
		m := &MsearchSpec{IndexPattern: c.pattern}
		m.compile()
		if got := m.Matches(c.index); got != c.want {
			t.Errorf("pattern %q index %q: got %v", c.pattern, c.index, got)
		}
	}
}

func TestExampleGrafanaESOp(t *testing.T) {
	reg, err := NewRegistry(filepath.Join("..", "..", "config.example", "operations.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	op, ok := reg.Get("grafana.es")
	if !ok || op.Path != "/api/datasources/proxy/uid/elasticsearch-api/_msearch" || op.Method != "POST" ||
		op.Headers["Content-Type"] != "application/x-ndjson" || op.Msearch == nil ||
		!op.Msearch.Matches("logs-acme.app") || op.Msearch.Matches("other") {
		t.Fatalf("%+v", op)
	}
}
