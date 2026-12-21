package server

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/external_gateway/internal/audit"
)

// dsBody is a request whose queries are the given JSON objects.
func dsBody(queries ...string) string {
	return `{"queries":[` + strings.Join(queries, ",") + `],"from":"now-1h","to":"now"}`
}

// dsRaw is an allowed query but for extra, whose keys win over the base ones.
func dsRaw(extra string) string {
	q := `{"datasource":{"uid":"metrics"},"rawQuery":true,"query":"SELECT 1"`
	if extra != "" {
		q += "," + extra
	}
	return q + "}"
}

// refused asserts each body is denied with 403, the rule and its text, and that
// nothing ran: no upstream request, no tsh.
func (g *grafanaHarness) refused(t *testing.T, rule string, cases [][2]string) {
	t.Helper()
	for _, c := range cases {
		code, out := g.call(t, "grafana.query", c[0])
		if code != 403 || !strings.Contains(out, `"rule":"`+rule+`"`) || !strings.Contains(out, c[1]) {
			t.Errorf("%s: want %s %q, got %d %s", c[0], rule, c[1], code, out)
		}
	}
	if hits := g.hits(); len(hits) != 0 || g.runner.runs != 0 || len(g.runner.procs) != 0 {
		t.Errorf("refused calls ran something: %d runs, %d starts, %q", g.runner.runs, len(g.runner.procs), hits)
	}
}

func TestGrafanaQueryDatasourceAllowList(t *testing.T) {
	g := newGrafanaHarness(t)
	const nested = "query 0: nested datasource reference not allowed"
	const legacy = "query 0: datasourceId is not accepted; use datasource.uid"
	const missing = "query 0: datasource uid missing"
	many := func(n int) []string { return slices.Repeat([]string{dsRaw("")}, n) }
	g.refused(t, "validation", [][2]string{
		{`{"queries":{},"from":"now-1h","to":"now"}`, "parameter queries must be a JSON array"},
		{dsBody(many(11)...), "parameter queries exceeds max 10 items"},
		{`{"queries":[` + dsRaw("") + `],"from":1,"to":"now"}`, "parameter from must be a string"},
	})
	g.refused(t, "constraint", [][2]string{
		{dsBody(dsRaw(`"datasource":{"uid":5}`)), missing},
		{dsBody(dsRaw(`"datasource":{"uid":null}`)), missing},
		{dsBody(dsRaw(`"datasource":null`)), missing},
		{dsBody(dsRaw(`"datasource":{"uid":"other"}`)), "query 0: datasource uid not allowed"},
		{dsBody(dsRaw(""), dsRaw(`"datasource":{"uid":"other"}`)), "query 1: datasource uid not allowed"},
		{dsBody(dsRaw(`"datasource":{"uid":"__expr__"}`)), "query 0: datasource uid not allowed"},
		{dsBody(`{"rawQuery":true,"query":"SELECT 1"}`), "query 0: datasource uid missing"},
		{dsBody(dsRaw(`"datasource":{"type":"influxdb"}`)), "query 0: datasource uid missing"},
		{dsBody(dsRaw(`"datasource":"metrics"`)), "query 0: datasource uid missing"},
		{dsBody(dsRaw(`"datasourceId":3`)), legacy},
		{dsBody(dsRaw(`"DatasourceID":3`)), legacy},
		{dsBody(`{"datasourceId":3,"rawQuery":true,"query":"SELECT 1"}`), legacy},
		{dsBody(dsRaw(`"model":{"x":{"datasource":{"uid":"other"}}}`)), nested},
		{dsBody(dsRaw(`"Datasource":{"uid":"other"}`)), nested},
		{dsBody(dsRaw(`"model":{"datasourceid":3}`)), nested},
		{dsBody(dsRaw(`"model":[{"DataSource":{"uid":"other"}}]`)), nested},
		{dsBody(dsRaw(`"datasource":{"uid":"metrics","datasource":"x"}`)), nested},
		{dsBody(`"x"`), "parameter queries item 0 must be a JSON object"},
		{dsBody(), "parameter queries must be a non-empty JSON array"},
	})

	code, out := g.call(t, "grafana.query", dsBody(dsRaw(`"intervalMs":1000,"refId":"A"`)))
	want := `application/json /api/ds/query {"from":"now-1h","queries":[{"datasource":{"uid":"metrics"},"intervalMs":1000,` +
		`"query":"SELECT 1","rawQuery":true,"refId":"A"}],"to":"now"}`
	if hits := g.hits(); code != 200 || len(hits) != 1 || hits[0] != want {
		t.Fatalf("%d %s %q", code, out, hits)
	}
	if code, out := g.call(t, "grafana.query", dsBody(many(10)...)); code != 200 || len(g.hits()) != 2 {
		t.Errorf("10 queries: %d %s", code, out)
	}
}

func TestGrafanaQueryDryRun(t *testing.T) {
	g := newGrafanaHarness(t)
	dry := func(body string) (int, string) { return g.call(t, "grafana.query?dry_run=true", body) }
	for _, c := range [][2]string{
		{dsBody(dsRaw(`"datasource":{"uid":"other"}`)), "datasource uid not allowed"},
		{dsBody(dsRaw(`"query":"DROP DATABASE x"`)), "only raw InfluxQL"},
	} {
		if code, out := dry(c[0]); code != 403 || !strings.Contains(out, `"rule":"constraint"`) || !strings.Contains(out, c[1]) {
			t.Errorf("%s: %d %s", c[0], code, out)
		}
	}
	if code, out := dry(dsBody(dsRaw(""))); code != 200 || !strings.Contains(out, `"decision":"allow"`) {
		t.Errorf("allowed: %d %s", code, out)
	}
	if len(g.hits()) != 0 || g.runner.runs != 0 || len(g.runner.procs) != 0 {
		t.Errorf("dry run ran something: %q", g.hits())
	}
}

func TestGrafanaQueryReadOnlyGuard(t *testing.T) {
	g := newGrafanaHarness(t)
	const only = "query 0: only raw InfluxQL SELECT/SHOW is allowed"
	text := func(q string) [2]string { return [2]string{dsBody(dsRaw(`"query":"` + q + `"`)), only} }
	g.refused(t, "constraint", [][2]string{
		text("DROP MEASUREMENT select"),
		text("SELECT * FROM x WHERE a='into'"),
		text("/* */ SELECT 1"),
		text("SELECT 1 --;DROP x"),
		text("SELECT 1 |> x"),
		text(`select = 1\nfrom(bucket: \"b\") |> to(bucket: \"c\")`),
		{dsBody(dsRaw(`"rawSql":"DROP TABLE x"`)), only},
		{dsBody(dsRaw(`"RawSQL":""`)), only},
		text("SELECT * INTO y FROM x"),
		text("select x into y from z"),
		text(`SELECT v*1INTO \"y\" FROM x`),
		text("SELECT v*1sinto y FROM x"),
		text("DROP DATABASE x"),
		text("DELETE FROM x"),
		text("SELECT 1; DROP x"),
		text("SELECTX"),
		text(`from(bucket: \"b\") |> to(bucket: \"c\")`),
		text(""),
		text(" ; "),
		{dsBody(dsRaw(`"rawQuery":false`)), only},
		{dsBody(dsRaw(`"rawQuery":"true"`)), only},
		{dsBody(`{"datasource":{"uid":"metrics"},"query":"SELECT 1"}`), only},
		{dsBody(`{"datasource":{"uid":"metrics"},"rawQuery":true}`), only},
		{dsBody(dsRaw(`"query":5`)), only},
		{dsBody(dsRaw(`"DatasourceID":1`)), "query 0: datasourceId is not accepted; use datasource.uid"},
	})
	for _, q := range []string{"SHOW MEASUREMENTS", "SELECT 1; select 2;", "SELECT intox FROM intox_total", "SELECT 1 -- note"} {
		if code, out := g.call(t, "grafana.query", dsBody(dsRaw(`"query":"`+q+`"`))); code != 200 || !strings.Contains(out, `"responses"`) {
			t.Errorf("%s: %d %s", q, code, out)
		}
	}
	two := dsBody(dsRaw(""), dsRaw(`"query":"SHOW TAG KEYS"`))
	if code, out := g.call(t, "grafana.query", two); code != 200 || len(g.hits()) != 5 {
		t.Errorf("two queries: %d %s", code, out)
	}
}

func TestGrafanaQueryResponseLimit(t *testing.T) {
	g := newGrafanaHarness(t)
	g.set(func(w http.ResponseWriter) { w.Write(make([]byte, 20<<20+1)) })
	// The audit logger is shared by the tests: its directory may be gone by now.
	if err := os.MkdirAll(audit.GetLogger().Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	const marker = "now-4242s"
	_, out := g.call(t, "grafana.query", `{"queries":[`+dsRaw("")+`],"from":"`+marker+`","to":"now"}`)
	if !strings.Contains(out, "response exceeds 20971520 bytes") {
		t.Errorf("%.300s", out)
	}
	files, _ := filepath.Glob(filepath.Join(audit.GetLogger().Dir(), "audit_*.log"))
	audited := false
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(data), "\n") {
			audited = audited || strings.Contains(line, marker) && strings.Contains(line, "grafana.query")
		}
	}
	if !audited {
		t.Error("the over-limit call was not audited")
	}
}
