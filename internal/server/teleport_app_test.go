package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/rs/zerolog"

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
    params:
      index: {type: string, required: true}
      query: {type: object, required: true}
    msearch: {index_pattern: 'logs-acme.one'}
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
	g.port, _ = strconv.Atoi(up.URL[strings.LastIndex(up.URL, ":")+1:])
	tsh, _ := filepath.Abs(os.Args[0])
	g.credHarness = newCredHarness(t, map[string]string{"w": "      teleport:\n        environments:\n" +
		"          prod: {host: t.example, tsh_path: '" + tsh + "'}\n" +
		"      grafana:\n        environments:\n" +
		"          prod:\n            teleport_app: {site: teleport, env: prod, app: prod-grafana}\n"},
		[]string{"grafana.es", "grafana.exact"}, grafanaOps)
	g.runner = &teleportStub{}
	g.s.teleport = &teleport.Service{Runner: g.runner}
	a := teleport.NewAppTunnels(g.runner, func(context.Context, teleport.Cluster) (teleport.ClusterStatus, error) {
		return teleport.ClusterStatus{Valid: true}, nil
	})
	a.PickPort = func() (int, error) { return g.port, nil }
	a.Probe = func(context.Context, int, int) error { return nil }
	g.s.appTunnels.Store(a)
	t.Cleanup(g.s.Close)
	return g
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
	for _, index := range []string{`logs-x`, `logs-acme.a,b`, `logs-acme.a\n`, `xlogs-acme.a`, `logs-acme.é`, `logs-acme.a b`, ``} {
		if code, out := g.call(t, "grafana.es", `{"index":"`+index+`","query":{}}`); code == 200 || !strings.Contains(out, "index must be") {
			t.Errorf("index %q: %d %s", index, code, out)
		}
	}
	for _, query := range []string{`[]`, `"x"`, `null`} {
		if code, out := g.call(t, "grafana.es", `{"index":"logs-acme.a","query":`+query+`}`); code == 200 {
			t.Errorf("query %s: %d %s", query, code, out)
		}
	}
	if code, _ := g.call(t, "grafana.exact", `{"index":"logs-acme.onex","query":{}}`); code == 200 {
		t.Error("pattern without * matched a longer name")
	}
	if n := len(g.hits()); n != 1 {
		t.Errorf("refused calls reached upstream: %d requests", n)
	}
	if code, out := g.call(t, "grafana.exact", `{"index":"logs-acme.one","query":{}}`); code != 200 {
		t.Errorf("exact: %d %s", code, out)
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
}

func TestTeleportAppOpsCheck(t *testing.T) {
	g := newGrafanaHarness(t)
	bad := grafanaOps + "  grafana.mcp:\n    connector: mcp\n    site: grafana\n    method: POST\n    path: tools/list\n"
	opsPath := filepath.Join(g.dir, "ops.yaml")
	if err := os.WriteFile(opsPath, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	before := g.s.registry()
	if code, out := g.reload(); code == 200 || !strings.Contains(out, "cannot use teleport_app") || g.s.registry() != before {
		t.Errorf("reload: %d %s", code, out)
	}
	cfg, err := config.Load(filepath.Join(g.dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := policy.NewRegistry(opsPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if recover() == nil {
			t.Error("New accepted a non-http-rest op on a teleport_app site")
		}
	}()
	New(cfg, reg, opsPath, zerolog.Nop())
}
