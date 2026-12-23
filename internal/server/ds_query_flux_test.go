package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// fluxBody is a request with one Flux query; extra keys win over the base ones.
func fluxBody(t *testing.T, text, extra string) string {
	t.Helper()
	quoted, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
	return dsBody(`{"datasource":{"uid":"flux"},"rawQuery":true,"query":` + string(quoted) + extra + `}`)
}

func TestGrafanaQueryFluxAllowed(t *testing.T) {
	g := newGrafanaHarness(t)
	const read = `from(bucket: "app-metrics") |> range(start: v.timeRangeStart, stop: v.timeRangeStop)`
	for i, q := range []string{
		read,
		read + "\n  |> filter(fn: (r) => r._measurement == \"http.duration\" and r[\"http.route\"] =~ /^api.v[12]$/ or r.host !~ /a|b/)" +
			"\n  |> aggregateWindow(every: v.windowPeriod, fn: mean, createEmpty: false)\n  |> yield(name: \"mean\")",
		read + ` |> map(fn: (r) => ({r with _value: r._value / 1000.0 / 2.0, note: "x |> to(bucket: \"y\") // no"}))`,
		read + ` |> map(fn: (r) => ({r with to: r["to"], from: "a"}))`,
		"import \"date\"\nimport s \"strings\"\nx = date.sub(from: now(), d: 1h30m)\ny = date.add(d: 1mo, to: 2026-12-01T00:00:00Z)\n" + read,
		"import \"influxdata/influxdb/schema\"\nschema.tagValues(bucket: \"app-metrics\", tag: \"host\")",
		"import \"experimental/aggregate\"\n" + read + " |> aggregate.rate(every: 1m, unit: 1s)",
		`import "array" array.from(rows: [{a: 1.5}])`,
		"// use from(host:) or to(\n" + read + " // \"to(\n  // |> to(bucket: \"c\")\n  |> last()",
		"buckets() |> limit(n: 5)",
		"import \"array\"\nimport \"date\"\nimport \"experimental/aggregate\"\nimport \"influxdata/influxdb/schema\"\nimport \"join\"\nimport m \"math\"\n" +
			"import \"regexp\"\nimport \"strings\"\nimport \"timezone\"\nimport \"types\"\n" + read,
		`x = "a\n\r\t\\\"b v.timeRangeStart" y = (r) => r.a / 2.0 / (r.b) / r.c[0] / 1 z = "s" / 1 ` + read,
		`g = (/a/) h = [/a/, /b/] k = if true then /a/ else /b/ f = (r) => { return r.a =~ /x/ } ` + read + ` |> filter(fn: (r) => regexp.matchRegexpString(r: /a/, v: r["to"]))`,
		`from ( bucket : "app-metrics" ) |> range(start: -5m) |> total()`,
		`k = (r) => { return /a/ } l = x and /a/ or /b/ m = not /a/ n = if /a/ then 1 else 2 o = exists /a/ ` + read,
		`x = 1 != 2 y = 1 < 2 z = 1 > 2 a = 1 <= 2 b = 1 >= 2 c = 1 + 2 * 3 % 4 ^ 5 - 1 s = "from" t = 2026-12-01T10:00:00.123+01:00 ` + read,
		"v.timeRangeStart\t|> yield()\r\n" + read + "\r\nx = v.windowPeriod",
	} {
		body := fluxBody(t, q, `,"refId":"A","intervalMs":1000,"maxDataPoints":500,"resultFormat":"time_series","hide":false`)
		code, out := g.call(t, "grafana.query", body)
		hits := g.hits()
		if code != 200 || len(hits) != i+1 {
			t.Fatalf("%s: %d %s", q, code, out)
		}
		sentAs(t, hits[i], body)
	}
	both := dsBody(dsRaw(""), `{"datasource":{"uid":"flux"},"rawQuery":true,"query":"buckets()"}`)
	if code, out := g.call(t, "grafana.query", both); code != 200 {
		t.Fatalf("InfluxQL and Flux together: %d %s", code, out)
	}
	hits := g.hits()
	sentAs(t, hits[len(hits)-1], both)
}

// sentAs asserts the upstream request carried the op's body unchanged.
func sentAs(t *testing.T, hit, body string) {
	t.Helper()
	var sent, want interface{}
	if err := json.Unmarshal([]byte(strings.SplitN(hit, " ", 3)[2]), &sent); err != nil {
		t.Fatalf("sent %q: %v", hit, err)
	}
	if err := json.Unmarshal([]byte(body), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("sent %q, want %s", hit, body)
	}
}

func TestGrafanaQueryFluxRefused(t *testing.T) {
	g := newGrafanaHarness(t)
	const read = `from(bucket: "b") |> range(start: -1m) `
	const (
		to       = "query 0: Flux: to is not accepted"
		from     = "query 0: Flux: from must read"
		buckets  = "query 0: Flux: buckets must read buckets()"
		imported = "query 0: Flux: import "
		macro    = "query 0: Flux: of Grafana's variables"
		str      = "query 0: Flux: a string is not closed"
		regex    = "query 0: Flux: a regex must close"
		slash    = "query 0: Flux: a / here could divide or open a regex"
		number   = "query 0: Flux: a number runs into a name"
		needs    = "query 0: a Flux query needs rawQuery true and a query text"
		guarded  = "query 0: Flux: the string "
		key      = "is not accepted on a Flux datasource"
	)
	var cases [][2]string
	for _, c := range [][2]string{
		{read + `|> to(bucket: "c")`, to},
		{read + "|>to\n(bucket: \"c\")", to},
		{"x = to\n" + read + `|> x(bucket: "c")`, to},
		{`f = (w) => w(bucket: "c") f(w: to)`, to},
		{`x = {a: 1, b: 2} y = [to: 1]`, to},
		{`y = ["a": 1, to: 2]`, to},
		{"influxdb.to()", to},
		{`{to with a: 1}`, to},
		{read + `|> wideTo(bucket: "c")`, "query 0: Flux: wideTo is not accepted"},
		{`cardinality(bucket: "b", host: "http://x", start: -1m)`, "query 0: Flux: cardinality is not accepted"},
		{`from(bucket: "b", host: "http://x", token: "t")`, from},
		{`from(host: "http://x", bucket: "b")`, from},
		{`from(bucket: b)`, from},
		{`from(bucketID: "b")`, from},
		{`x = from x(bucket: "b", host: "http://x")`, from},
		{`x = {from}`, from},
		{`import "influxdata/influxdb/schema" schema._from(bucket: "b", host: "http://x")`, from},
		{`schema._from(bucket: "b")`, from},
		{`foo.from(host: "http://x")`, from},
		{`schema.from(rows: [{a: 1}])`, from},
		{`f = array.from`, from},
		{`buckets(host: "http://x")`, buckets},
		{`x = buckets`, buckets},
		{`import "http" http.post(url: "http://x")`, imported + `"http"`},
		{`import m "math" import e "experimental" e.to(bucket: "c")`, imported + `"experimental"`},
		{`import "sql"`, imported + `"sql"`},
		{`import "influxdata/influxdb"`, imported + `"influxdata/influxdb"`},
		{`import "influxdata/influxdb/monitor"`, imported},
		{`import to`, imported},
		{`option now = () => 2026-01-01T00:00:00Z ` + read, "query 0: Flux: option is not accepted"},
		{`package x ` + read, "query 0: Flux: package is not accepted"},
		{`builtin y : int`, "query 0: Flux: builtin is not accepted"},
		{`testcase z {}`, "query 0: Flux: testcase is not accepted"},
		{`x = 5mto(bucket: "c")`, number},
		{`x = 1.to(bucket: "c")`, number},
		{`x = 1to(bucket: "c")`, number},
		{`x = 5m3`, number},
		{`x = 2026-12-01to(bucket: "c")`, number},
		{`from(bucket: v.bucket)`, macro},
		{`from(bucket: v.defaultBucket)`, macro},
		{`x = v.organization`, macro},
		{read + `|> filter(fn: (r) => r.bucket == "x")`, macro},
		{`x = v.bucketto(bucket: "c")`, macro},
		{`x = v.timeRangeStartto(bucket: "c") y = v.timeRangeStart`, macro},
		{`x = rv.timeRangeStart`, macro},
		{`x = "v.bucket"`, macro},
		{"n = \"m\"\na = \"$\\\\\" b = \" from(bucket: n) |> to(bucket: n) d = /\" + 1 / 1", str},
		{`x = "${to(bucket: \"c\")}"`, str},
		{`x = "a\x22"`, str},
		{`x = "a`, str},
		{`x = r.a =~ /"/ ` + read + ` |> to() y = r.a =~ /"/`, regex},
		{`x = r.a =~ /a\/ |> to(bucket: "c")/`, regex},
		{"x = r.a =~ /a\nb/", regex},
		{`x = r.a =~ /a`, regex},
		{"import \"math\"\n/x/", slash},
		{"import m \"math\"\n/x/", slash},
		{`f = (r) => { return r } /x/`, slash},
		{`/x/`, slash},
		{"x = 1 // \"\n|> to(bucket: \"c\") // \"", to},
		{"x = 1 // a\r|> b\n|> to(bucket: \"c\")", to},
		{`x = r.a =~ /a// to(bucket: "c")`, to},
		{`x = 1; y = 2`, `query 0: Flux: character ';'`},
		{`@edition("2022.1") x = 1`, `query 0: Flux: character '@'`},
		{`x = тo()`, `query 0: Flux: character 'т'`},
		{`x = 1) + (2`, "query 0: Flux: unbalanced brackets"},
		{`x = (1`, "query 0: Flux: unbalanced brackets"},
		{`x = (1]`, "query 0: Flux: unbalanced brackets"},
		{`x = {a: (1}`, "query 0: Flux: unbalanced brackets"},
		{`x = _to`, "query 0: Flux: _to is not accepted"},
		{`__to(bucket: "c")`, "query 0: Flux: __to is not accepted"},
		{`import array "influxdata/influxdb/schema" array._from(bucket: "b", host: "http://x")`, from},
		{`import "influxdata/influxdb/schema" schema["_from"](bucket: "b", host: "http://x")`, guarded},
		{`s = schema t = s["__to"]`, guarded},
		{`x = ["_buckets"]`, guarded},
		{`x = (t=<- /a/) => t`, slash},
		{`x = r./a/`, slash},
		{`x = 1_to(bucket: "c")`, number},
		{`x = a ? b`, `query 0: Flux: character '?'`},
		{`x = a \ b`, `query 0: Flux: character `},
		{read + `|> aggregateWindow(every: $__interval, fn: mean)`, `query 0: Flux: character '$'`},
		{`x = x.v.timeRangeStart`, macro},
		{`x = v.timeRangeStart_`, macro},
		{`x = v.windowPeriod1`, macro},
		{" \n", needs},
	} {
		cases = append(cases, [2]string{fluxBody(t, c[0], ""), c[1]})
	}
	// After a keyword a / opens a regex, so the // behind it is no comment.
	for _, keyword := range strings.Fields("return and or not if then else exists") {
		cases = append(cases, [2]string{fluxBody(t, "x = "+keyword+` /a//to(bucket: "c")`, ""), to})
	}
	cases = append(cases, [][2]string{
		{fluxBody(t, "buckets()", `,"options":{"bucket":"x\") |> to(bucket:\"y"}`), `key \"options\" ` + key},
		{fluxBody(t, "buckets()", `,"Options":{}`), `key \"Options\" ` + key},
		{fluxBody(t, "buckets()", `,"Query":"x"`), `key \"Query\" ` + key},
		{fluxBody(t, "buckets()", `,"rawSql":"x"`), `key \"rawSql\" ` + key},
		{fluxBody(t, "buckets()", `,"rawQuery":"true"`), needs},
		{fluxBody(t, "buckets()", `,"query":5`), needs},
		{fluxBody(t, "buckets()", `,"rawQuery":false`), needs},
		{dsBody(`{"datasource":{"uid":"flux"},"query":"buckets()"}`), needs},
		{dsBody(`{"datasource":{"uid":"flux"},"rawQuery":true}`), needs},
		{dsBody(`{"datasource":{"uid":"flux"},"rawQuery":true,"query":"buckets()"}`, `{"datasource":{"uid":"flux"},"rawQuery":true,"query":"to()"}`), "query 1: Flux: to is not accepted"},
		{dsBody(dsRaw(""), `{"datasource":{"uid":"flux"},"rawQuery":true,"query":"to()"}`), "query 1: Flux: to is not accepted"},
		{dsBody(`{"datasource":{"uid":"flux"},"rawQuery":true,"query":"buckets()"}`, dsRaw(`"query":"SELECT 1 INTO x"`)), "query 1: only raw InfluxQL SELECT/SHOW is allowed"},
		{fluxBody(t, "buckets()", `,"datasourceId":3`), "query 0: datasourceId is not accepted"},
		{fluxBody(t, "buckets()", `,"hide":{"datasource":{"uid":"x"}}`), "query 0: nested datasource reference not allowed"},
		{dsBody(dsRaw(`"query":"buckets()"`)), "query 0: only raw InfluxQL SELECT/SHOW is allowed"},
	}...)
	for i := range cases {
		cases[i][1] = strings.ReplaceAll(cases[i][1], `import "`, `import \"`)
		if strings.HasPrefix(cases[i][1], imported) {
			cases[i][1] = strings.TrimSuffix(cases[i][1], `"`)
		}
	}
	g.refused(t, "constraint", cases)
}

func TestGrafanaQueryFluxDryRun(t *testing.T) {
	g := newGrafanaHarness(t)
	write := fluxBody(t, `from(bucket: "b") |> range(start: -1m) |> to(bucket: "c")`, "")
	if code, out := g.call(t, "grafana.query?dry_run=true", write); code != 403 || !strings.Contains(out, "Flux: to is not accepted") {
		t.Errorf("write: %d %s", code, out)
	}
	if code, out := g.call(t, "grafana.query?dry_run=true", fluxBody(t, "buckets()", "")); code != 200 || !strings.Contains(out, `"decision":"allow"`) {
		t.Errorf("read: %d %s", code, out)
	}
	if len(g.hits()) != 0 || g.runner.runs != 0 || len(g.runner.procs) != 0 {
		t.Errorf("dry run ran something: %d runs, %d starts, %q", g.runner.runs, len(g.runner.procs), g.hits())
	}
}
