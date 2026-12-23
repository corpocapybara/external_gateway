package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/connectors/teleport"
	"github.com/external_gateway/internal/policy"
)

const grafanaOps = `operations:
  grafana.es:
    connector: http-rest
    site: grafana
    method: POST
    path: /api/datasources/proxy/uid/elasticsearch-api/_msearch
    headers:
      Content-Type: application/x-ndjson
    params:
      index: {type: string, required: true}
      query: {type: object, required: true}
    msearch: {index_pattern: 'logs-acme.*'}
  grafana.exact:
    connector: http-rest
    site: grafana
    method: POST
    path: /exact
    headers: {Content-Type: application/x-ndjson}
    params:
      index: {type: string, required: true}
      query: {type: object, required: true}
    msearch: {index_pattern: 'logs-acme.one'}
  grafana.query:
    connector: http-rest
    site: grafana
    method: POST
    path: /api/ds/query
    params:
      queries: {type: array, required: true, max_items: 10}
      from: {type: string, required: true}
      to: {type: string, required: true}
    ds_query: {datasource_uids: [metrics], flux_datasource_uids: [flux]}
`

type stubProc struct {
	done chan struct{}
	once sync.Once
}

func (p *stubProc) Done() <-chan struct{} { return p.done }
func (p *stubProc) Kill()                 { p.once.Do(func() { close(p.done) }) }
func (p *stubProc) Pid() int              { return 1 }
func (p *stubProc) dead() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

type grafanaHarness struct {
	*credHarness
	runner *teleportStub
	port   int
	up     *httptest.Server
	clock  *idleClock

	mu       sync.Mutex
	requests []string // "<content type> <url> <body>"
	answer   func(w http.ResponseWriter)
}

// newGrafanaHarness reaches an httptest server through a supervisor whose
// tunnel "port" is that server's.
func newGrafanaHarness(t *testing.T) *grafanaHarness {
	t.Helper()
	g := &grafanaHarness{answer: func(w http.ResponseWriter) { w.Write([]byte(`{"responses":[]}`)) }}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		g.mu.Lock()
		g.requests = append(g.requests, r.Header.Get("Content-Type")+" "+r.URL.String()+" "+string(body))
		answer := g.answer
		g.mu.Unlock()
		answer(w)
	}))
	t.Cleanup(up.Close)
	g.up = up
	g.port, _ = strconv.Atoi(up.URL[strings.LastIndex(up.URL, ":")+1:])
	tsh, _ := filepath.Abs(os.Args[0])
	g.credHarness = newCredHarness(t, map[string]string{"w": "      teleport:\n        environments:\n" +
		"          prod: {host: t.example, tsh_path: '" + tsh + "'}\n" +
		"      grafana:\n        environments:\n" +
		"          prod:\n            teleport_app: {site: teleport, env: prod, app: prod-grafana}\n"},
		[]string{"grafana.es", "grafana.exact", "grafana.query"}, grafanaOps)
	g.runner = &teleportStub{status: "tsh-secret-out"}
	g.s.teleport = &teleport.Service{Runner: g.runner}
	g.clock = &idleClock{}
	a := g.s.newAppTunnels()
	g.stub(a)
	g.s.appTunnels.Store(a)
	t.Cleanup(g.s.Close)
	return g
}

// stub points a supervisor at the upstream server.
func (g *grafanaHarness) stub(a *teleport.AppTunnels) {
	a.Status = func(context.Context, teleport.Cluster) (teleport.ClusterStatus, error) {
		return teleport.ClusterStatus{Valid: true}, nil
	}
	a.PickPort = func() (int, error) { return g.port, nil }
	a.Probe = func(context.Context, int, int) error { return nil }
	a.Clock = g.clock
}

// idleClock records the timers; only fireIdle runs them.
type idleClock struct {
	mu   sync.Mutex
	idle []func()
}

type noTimer struct{}

func (noTimer) Stop() bool                              { return true }
func (*idleClock) Now() time.Time                       { return credNoon }
func (*idleClock) After(time.Duration) <-chan time.Time { return nil }
func (c *idleClock) AfterFunc(d time.Duration, f func()) teleport.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d == 2*time.Minute {
		c.idle = append(c.idle, f)
	}
	return noTimer{}
}

func (c *idleClock) fireIdle() {
	c.mu.Lock()
	fs := c.idle
	c.idle = nil
	c.mu.Unlock()
	for _, f := range fs {
		f()
	}
}

func (g *grafanaHarness) set(answer func(w http.ResponseWriter)) {
	g.mu.Lock()
	g.answer = answer
	g.mu.Unlock()
}

func (g *grafanaHarness) hits() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.requests...)
}

// call posts an op and fails when the reply names the tunnel's port.
func (g *grafanaHarness) call(t *testing.T, op, body string) (int, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/w/op/"+op, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+credAgentTok)
	w := httptest.NewRecorder()
	g.s.ServeHTTP(w, r)
	if strings.Contains(w.Body.String(), strconv.Itoa(g.port)) {
		t.Errorf("reply names the port: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), "tsh-secret") {
		t.Errorf("reply carries tsh output: %s", w.Body.String())
	}
	return w.Code, w.Body.String()
}

const esBody = `{"index":"logs-acme.app","query":{"size":1}}`

func TestGrafanaESBuildsMsearch(t *testing.T) {
	g := newGrafanaHarness(t)
	code, out := g.call(t, "grafana.es", `{"index":"logs-acme.app-1","query":{"size":1,"q":"a\nb"}}`)
	want := "application/x-ndjson /api/datasources/proxy/uid/elasticsearch-api/_msearch " +
		`{"index":"logs-acme.app-1"}` + "\n" + `{"q":"a\nb","size":1}` + "\n"
	if hits := g.hits(); code != 200 || len(hits) != 1 || hits[0] != want {
		t.Fatalf("%d %s %q", code, out, hits)
	}
	// A wildcard inside the pattern is sent as given (owner 2026-12-21).
	code, out = g.call(t, "grafana.es", `{"index":"logs-acme.app-*","query":{"size":1}}`)
	if hits := g.hits(); code != 200 || len(hits) != 2 || !strings.Contains(hits[1], `{"index":"logs-acme.app-*"}`+"\n") {
		t.Fatalf("wildcard index: %d %s %q", code, out, hits)
	}
	for _, index := range []string{`logs-*`, `*`, `logs-acme*`, `logs-x`, `logs-acme.a,b`, `logs-acme.a\n`, `xlogs-acme.a`, `logs-acme.é`, `logs-acme.a b`, `logs-acme.a\r`, `logs-acme.a\t`, ``} {
		if code, out := g.call(t, "grafana.es", `{"index":"`+index+`","query":{}}`); code == 200 || !strings.Contains(out, "index must be") {
			t.Errorf("index %q: %d %s", index, code, out)
		}
	}
	for _, query := range []string{`[]`, `"x"`, `null`} {
		if code, out := g.call(t, "grafana.es", `{"index":"logs-acme.a","query":`+query+`}`); code == 200 || !strings.Contains(out, "parameter query must be a JSON object") {
			t.Errorf("query %s: %d %s", query, code, out)
		}
	}
	if code, _ := g.call(t, "grafana.exact", `{"index":"logs-acme.onex","query":{}}`); code == 200 {
		t.Error("pattern without * matched a longer name")
	}
	if n := len(g.hits()); n != 2 { // the two accepted calls above
		t.Errorf("refused calls reached upstream: %d requests", n)
	}
	if code, out := g.call(t, "grafana.exact", `{"index":"logs-acme.one","query":{}}`); code != 200 {
		t.Errorf("exact: %d %s", code, out)
	}
}

func TestGrafanaRefusedIndexStartsNoTunnel(t *testing.T) {
	g := newGrafanaHarness(t)
	if code, out := g.call(t, "grafana.es", `{"index":"logs-x","query":{}}`); code != 403 {
		t.Errorf("%d %s", code, out)
	}
	if len(g.runner.procs) != 0 || g.runner.runs != 0 {
		t.Errorf("a refused index ran tsh: %d runs, %d starts", g.runner.runs, len(g.runner.procs))
	}
}

// A dry run refuses the index the real call refuses (EG0113).
func TestGrafanaESDryRun(t *testing.T) {
	g := newGrafanaHarness(t)
	code, out := g.call(t, "grafana.es?dry_run=true", `{"index":"logs-x","query":{}}`)
	if code != 403 || !strings.Contains(out, `"rule":"constraint"`) || !strings.Contains(out, "index must be") {
		t.Errorf("refused index: %d %s", code, out)
	}
	if code, out := g.call(t, "grafana.es?dry_run=true", esBody); code != 200 || !strings.Contains(out, `"decision":"allow"`) {
		t.Errorf("allowed: %d %s", code, out)
	}
	if len(g.hits()) != 0 || g.runner.runs != 0 || len(g.runner.procs) != 0 {
		t.Errorf("dry run ran something: %q", g.hits())
	}
}

// Integers above 2^53 keep every digit, to the upstream and back (EG0111).
func TestGrafanaBigIntegerExact(t *testing.T) {
	g := newGrafanaHarness(t)
	g.set(func(w http.ResponseWriter) { w.Write([]byte(`{"responses":[{"hits":[{"sort":[9007199254740993]}]}]}`)) })
	// Not g.call: its port check could match digits of the number.
	post := func(op, body string) string {
		r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/w/op/"+op, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+credAgentTok)
		w := httptest.NewRecorder()
		g.s.ServeHTTP(w, r)
		return w.Body.String()
	}
	const query = `{"search_after":[9007199254740993,-9007199254740993],"x":{"y":[9007199254740993]}}`
	out := post("grafana.es", `{"index":"logs-acme.app","query":`+query+`}`)
	if !strings.Contains(out, `"sort":[9007199254740993]`) {
		t.Errorf("reply: %s", out)
	}
	post("grafana.query", dsBody(dsRaw(`"maxDataPoints":9007199254740993,"model":{"n":[-9007199254740993]}`)))
	want := []string{
		"application/x-ndjson /api/datasources/proxy/uid/elasticsearch-api/_msearch " + `{"index":"logs-acme.app"}` + "\n" + query + "\n",
		`application/json /api/ds/query {"from":"now-1h","queries":[{"datasource":{"uid":"metrics"},"maxDataPoints":9007199254740993,` +
			`"model":{"n":[-9007199254740993]},"query":"SELECT 1","rawQuery":true}],"to":"now"}`,
	}
	if hits := g.hits(); len(hits) != 2 || hits[0] != want[0] || hits[1] != want[1] {
		t.Errorf("sent %q", hits)
	}
}

// An upstream body that is not one JSON object is answered as text.
func TestOpResponseNotJSONObject(t *testing.T) {
	g := newGrafanaHarness(t)
	for body, want := range map[string]string{
		"plain text": `"upstream_body":"plain text"`,
		`{"a":1} x`:  `"upstream_body":"{\"a\":1} x"`,
		`null`:       `"upstream_body":"null"`,
	} {
		g.set(func(w http.ResponseWriter) { w.Write([]byte(body)) })
		if code, out := g.call(t, "grafana.es", esBody); code != 200 || !strings.Contains(out, want) {
			t.Errorf("%s: %d %s", body, code, out)
		}
	}
}

// The handler releases its use: the idle timer then stops the tunnel.
func TestGrafanaTunnelReleasedAfterOp(t *testing.T) {
	g := newGrafanaHarness(t)
	g.call(t, "grafana.es", esBody)
	if g.runner.procs[0].dead() {
		t.Fatal("stopped right after the op")
	}
	g.clock.fireIdle()
	if !g.runner.procs[0].dead() {
		t.Error("the idle timer did not stop the tunnel: the op kept its use")
	}
}

func TestServerCloseStopsTunnels(t *testing.T) {
	g := newGrafanaHarness(t)
	g.call(t, "grafana.es", esBody)
	g.s.Close()
	if !g.runner.procs[0].dead() {
		t.Error("tunnel survived Close")
	}
}

func TestGrafanaResponseLimit(t *testing.T) {
	g := newGrafanaHarness(t)
	g.set(func(w http.ResponseWriter) { w.Write(make([]byte, 20<<20+1)) })
	if _, out := g.call(t, "grafana.es", esBody); !strings.Contains(out, "response exceeds 20971520 bytes") {
		t.Errorf("%.300s", out)
	}
}

func TestGrafanaTunnelExpiredSession(t *testing.T) {
	for _, c := range []struct {
		location string
		expired  bool
	}{
		{"https://grafana.t.example/web/launch/grafana.t.example", true},
		{"https://t.example:443/anything", true},
		{"https://T.EXAMPLE/x", true},
		{"https://other.example/login", false},
		{"/login", false},
	} {
		g := newGrafanaHarness(t)
		g.set(func(w http.ResponseWriter) {
			w.Header().Set("Location", c.location)
			w.WriteHeader(http.StatusFound)
		})
		_, out := g.call(t, "grafana.es", esBody)
		hint := strings.Contains(out, "call teleport.login with env prod")
		if hint != c.expired || len(g.runner.procs) != 1 || g.runner.procs[0].dead() != c.expired {
			t.Errorf("%s: %s", c.location, out)
		}
	}
}

func TestGrafanaAppsLoginFails(t *testing.T) {
	g := newGrafanaHarness(t)
	g.runner.runErr = errors.New("tsh-secret-err")
	_, out := g.call(t, "grafana.es", esBody)
	if !strings.Contains(out, "call teleport.login with env prod") || len(g.runner.procs) != 0 {
		t.Errorf("%s", out)
	}
}

// A timeout is an upstream error and leaves the tunnel, and the other request on
// it, running.
func TestGrafanaTunnelSurvivesTimeout(t *testing.T) {
	g := newGrafanaHarness(t)
	arrived, hang := make(chan struct{}, 1), make(chan struct{})
	g.set(func(http.ResponseWriter) { arrived <- struct{}{}; <-hang })
	t.Cleanup(func() { close(hang) }) // runs before up.Close
	g.s.httpClient.SetTimeout(time.Second)
	slow := make(chan string, 1)
	go func() {
		_, out := g.call(t, "grafana.es", esBody)
		slow <- out
	}()
	<-arrived
	// The second request starts while the first hangs, without the short limit.
	g.s.httpClient.SetTimeout(30 * time.Second)
	second, answer := make(chan struct{}), make(chan struct{})
	g.set(func(w http.ResponseWriter) { close(second); <-answer; w.Write([]byte(`{"responses":[]}`)) })
	other := make(chan string, 1)
	go func() {
		_, out := g.call(t, "grafana.es", esBody)
		other <- out
	}()
	<-second
	out := <-slow
	if !strings.Contains(out, "upstream request failed") || !strings.Contains(out, "Client.Timeout") || strings.Contains(out, "127.0.0.1") {
		t.Errorf("slow: %s", out)
	}
	if len(g.runner.procs) != 1 || g.runner.procs[0].dead() {
		t.Error("a timeout stopped the tunnel")
	}
	close(answer)
	if out := <-other; !strings.Contains(out, `"responses"`) {
		t.Errorf("second: %s", out)
	}
}

func TestGrafanaTunnelRefusedConnection(t *testing.T) {
	g := newGrafanaHarness(t)
	g.call(t, "grafana.es", esBody)
	g.up.Close()
	_, out := g.call(t, "grafana.es", esBody)
	if !strings.Contains(out, "tunnel to prod-grafana closed; retry the op") || !g.runner.procs[0].dead() {
		t.Errorf("%s", out)
	}
}

// tsh exits and the request then times out: the exit alone decides.
func TestGrafanaTunnelExitedProcess(t *testing.T) {
	g := newGrafanaHarness(t)
	hang := make(chan struct{})
	g.set(func(http.ResponseWriter) { g.runner.procs[0].Kill(); <-hang })
	t.Cleanup(func() { close(hang) })
	g.s.httpClient.SetTimeout(time.Second)
	if _, out := g.call(t, "grafana.es", esBody); !strings.Contains(out, "tunnel to prod-grafana closed; retry the op") {
		t.Errorf("%s", out)
	}
}

func TestGrafanaDisabledTeleportSite(t *testing.T) {
	g := newGrafanaHarness(t)
	ws := g.s.cfg().Workspaces["w"]
	site := ws.Sites["teleport"]
	site.Disabled = true
	ws.Sites["teleport"] = site
	_, out := g.call(t, "grafana.es", esBody)
	if !strings.Contains(out, "site teleport is disabled") || g.runner.runs != 0 || len(g.runner.procs) != 0 {
		t.Errorf("%s", out)
	}
}

// A reload closes the supervisor a request already holds: it uses the new one.
func TestGrafanaTunnelReloadRace(t *testing.T) {
	g := newGrafanaHarness(t)
	old := g.s.appTunnels.Load()
	reached, resume := make(chan struct{}), make(chan struct{})
	old.Status = func(context.Context, teleport.Cluster) (teleport.ClusterStatus, error) {
		close(reached)
		<-resume
		return teleport.ClusterStatus{Valid: true}, nil
	}
	done := make(chan string, 1)
	go func() {
		_, out := g.call(t, "grafana.es", esBody)
		done <- out
	}()
	<-reached
	next := g.s.newAppTunnels()
	g.stub(next)
	g.s.appTunnels.Swap(next).Close()
	select {
	case out := <-done:
		if !strings.Contains(out, `"responses"`) {
			t.Errorf("%s", out)
		}
	case <-time.After(10 * time.Second):
		t.Error("no reply")
	}
	close(resume)
}

func TestTeleportAppWriteLimit(t *testing.T) {
	ws := &config.Workspace{Sites: map[string]config.Site{
		"grafana": {Environments: map[string]config.Environment{"prod": {TeleportApp: &config.TeleportApp{}}}},
		"other":   {Environments: map[string]config.Environment{"prod": {}}},
	}}
	for _, c := range []struct {
		connector, site string
		long            bool
	}{{"http-rest", "grafana", true}, {"http-rest", "other", false}, {"mcp", "grafana", false}} {
		got := teleportAppWriteLimit(ws, &policy.Operation{Connector: c.connector, Site: c.site})
		if (got > teleport.TunnelStartLimit) != c.long || (!c.long && got != 0) {
			t.Errorf("%s %s: %s", c.connector, c.site, got)
		}
	}
}

func TestGrafanaTunnelClosedMidRequest(t *testing.T) {
	g := newGrafanaHarness(t)
	g.set(func(http.ResponseWriter) { panic(http.ErrAbortHandler) })
	_, out := g.call(t, "grafana.es", esBody)
	if !strings.Contains(out, "tunnel to prod-grafana closed; retry the op") || !g.runner.procs[0].dead() {
		t.Errorf("%s", out)
	}
}

func (g *grafanaHarness) reload() (int, string) {
	r := httptest.NewRequest(http.MethodPost, "/admin/reload", nil)
	r.Header.Set("Authorization", "Bearer "+adminTok)
	w := httptest.NewRecorder()
	g.s.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestGrafanaTunnelReloadStops(t *testing.T) {
	g := newGrafanaHarness(t)
	if code, out := g.call(t, "grafana.es", esBody); code != 200 {
		t.Fatalf("%d %s", code, out)
	}
	old := g.s.appTunnels.Load()
	if code, out := g.reload(); code != 200 {
		t.Fatalf("reload: %d %s", code, out)
	}
	if g.s.appTunnels.Load() == old || !g.runner.procs[0].dead() {
		t.Error("reload kept the old tunnels")
	}
	g.stub(g.s.appTunnels.Load())
	if _, out := g.call(t, "grafana.es", esBody); !strings.Contains(out, `"responses"`) || len(g.runner.procs) != 2 {
		t.Errorf("after reload: %d starts, %s", len(g.runner.procs), out)
	}
}

func TestTeleportAppOpsCheck(t *testing.T) {
	g := newGrafanaHarness(t)
	bad := grafanaOps +
		"  grafana.mcp:\n    connector: mcp\n    site: grafana\n    method: POST\n    path: tools/list\n" +
		"  grafana.file:\n    connector: http-rest\n    site: grafana\n    method: GET\n    slack_file_content: true\n" +
		"  grafana.att:\n    connector: http-rest\n    site: grafana\n    method: GET\n    jira_attachment_content: true\n" +
		"    params:\n      key: {type: string, required: true}\n      id: {type: string, required: true}\n"
	opsPath := filepath.Join(g.dir, "ops.yaml")
	if err := os.WriteFile(opsPath, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	reg, err := policy.NewRegistry(opsPath)
	if err != nil {
		t.Fatal(err)
	}
	err = checkTeleportAppOps(g.s.cfg(), reg)
	for _, want := range []string{"grafana.mcp: connector mcp", "grafana.file: slack_file_content", "grafana.att: jira_attachment_content"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q in %v", want, err)
		}
	}
	if err := checkTeleportAppOps(g.s.cfg(), g.s.registry()); err != nil {
		t.Errorf("good ops: %v", err)
	}
	before := g.s.registry()
	if code, out := g.reload(); code == 200 || !strings.Contains(out, "cannot use teleport_app") || g.s.registry() != before {
		t.Errorf("reload: %d %s", code, out)
	}
}
