package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDsQuery(t *testing.T) {
	const good = `operations:
  grafana.query:
    connector: http-rest
    site: grafana
    method: POST
    path: /api/ds/query
    params:
      queries: {type: array, required: true, max_items: 10}
      from: {type: string, required: true}
      to: {type: string, required: true}
    ds_query: {datasource_uids: [metrics]}
`
	after := func(line string) string { return "    path: /api/ds/query\n" + line }
	const path = "    path: /api/ds/query\n"
	for _, c := range []struct {
		name, old, new string
		ok             bool
	}{
		{"valid", "", "", true},
		{"GET", "method: POST", "method: GET", false},
		{"other path", "/api/ds/query", "/api/ds/query/x", false},
		{"other connector", "connector: http-rest", "connector: mcp", false},
		{"slack", "site: grafana", "site: slack", false},
		{"empty list", "[metrics]", "[]", false},
		{"no list", "{datasource_uids: [metrics]}", "{}", false},
		{"empty uid", "[metrics]", "[metrics, '']", false},
		{"flux list", "[metrics]", "[metrics], flux_datasource_uids: [flux]", true},
		{"flux list alone", "datasource_uids", "flux_datasource_uids", false},
		{"empty flux uid", "[metrics]", "[metrics], flux_datasource_uids: ['']", false},
		{"uid in both lists", "[metrics]", "[metrics], flux_datasource_uids: [flux, metrics]", false},
		{"no queries", "      queries: {type: array, required: true, max_items: 10}\n", "", false},
		{"no from", "      from: {type: string, required: true}\n", "", false},
		{"no to", "      to: {type: string, required: true}\n", "", false},
		{"no max_items", ", max_items: 10", "", false},
		{"negative max_items", "max_items: 10", "max_items: -1", false},
		{"max_items over the limit", "max_items: 10", "max_items: 11", false},
		{"lower max_items", "max_items: 10", "max_items: 1", true},
		{"queries type", "type: array", "type: object", false},
		{"from type", "from: {type: string", "from: {type: int", false},
		{"optional to", "to: {type: string, required: true}", "to: {type: string}", false},
		{"body_template", path, after("    body_template: '{}'\n"), false},
		{"multipart", path, after("    multipart: {field: f, filename_param: from, content_param: to}\n"), false},
		{"msearch", "      to: {type: string, required: true}\n", "      to: {type: string, required: true}\n" +
			"      index: {type: string, required: true}\n      query: {type: object, required: true}\n" +
			"    headers: {Content-Type: application/x-ndjson}\n    msearch: {index_pattern: 'logs-acme.*'}\n", false},
		{"json content type", path, after("    headers: {Content-Type: application/json}\n"), true},
		{"unrelated header", path, after("    headers: {X-Grafana-Org-Id: '1'}\n"), true},
		{"other content type", path, after("    headers: {Content-Type: text/plain}\n"), false},
		{"content type with charset", path, after("    headers: {Content-Type: application/json; charset=utf-8}\n"), false},
		{"lowercase content type", path, after("    headers: {content-type: application/json}\n"), false},
		{"two content types", path, after("    headers: {Content-Type: application/json, content-type: application/json}\n"), false},
		{"slack file", path, after("    slack_file_content: true\n"), false},
		{"jira attachment", "      to: {type: string, required: true}\n", "      to: {type: string, required: true}\n" +
			"      key: {type: string, required: true}\n      id: {type: string, required: true}\n" +
			"    jira_attachment_content: true\n", false},
	} {
		file := filepath.Join(t.TempDir(), "ops.yaml")
		if err := os.WriteFile(file, []byte(strings.Replace(good, c.old, c.new, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := NewRegistry(file)
		if (err == nil) != c.ok || (err != nil && !strings.Contains(err.Error(), "ds_query")) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestExampleGrafanaQueryOp(t *testing.T) {
	reg, err := NewRegistry(filepath.Join("..", "..", "config.example", "operations.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	op, ok := reg.Get("grafana.query")
	if !ok || op.Site != "grafana" || op.Path != "/api/ds/query" || op.Method != "POST" || op.Params["queries"].MaxItems != 10 ||
		op.DsQuery == nil || !op.DsQuery.Allows("influxdb-metrics") || op.DsQuery.Allows("other") ||
		op.DsQuery.IsFlux("influxdb-metrics") || !op.DsQuery.Allows("influxdb-metrics-flux") || !op.DsQuery.IsFlux("influxdb-metrics-flux") {
		t.Fatalf("%+v", op)
	}
}
