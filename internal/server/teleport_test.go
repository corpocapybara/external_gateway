package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/connectors/teleport"
	"github.com/external_gateway/internal/policy"
)

const teleportOps = `operations:
  teleport.status:
    connector: teleport
    site: teleport
    method: STATUS
    params:
      env:
        type: string
    response:
      allow_fields: [clusters]
  teleport.login:
    connector: teleport
    site: teleport
    method: LOGIN
    params:
      env:
        type: string
      timeout_seconds:
        type: int
`

type teleportStub struct {
	mu       sync.Mutex
	status   string
	runErr   error
	runs     int
	deadline time.Time
	procs    []*stubProc
}

func (f *teleportStub) Start(context.Context, string, []string) (teleport.Proc, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := &stubProc{done: make(chan struct{})}
	f.procs = append(f.procs, p)
	return p, nil
}

func (f *teleportStub) Run(context.Context, string, []string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs++
	return []byte(f.status), nil, f.runErr
}

func (f *teleportStub) Helper(ctx context.Context, _ []string) (func() (int, error), error) {
	f.mu.Lock()
	f.deadline, _ = ctx.Deadline()
	f.mu.Unlock()
	return func() (int, error) { return 0, nil }, nil
}


func teleportHarness(t *testing.T, tsh string) (*credHarness, *teleportStub) {
	t.Helper()
	env := func(name, host string) string {
		return "          " + name + ":\n            host: " + host + "\n            port: 443\n            tsh_path: '" + tsh + "'\n"
	}
	h := newCredHarness(t, map[string]string{"w": "      teleport:\n        environments:\n" + env("dev", "a.example") + env("prod", "b.example")},
		[]string{"teleport.status", "teleport.login"}, teleportOps)
	f := &teleportStub{status: `{"active":{"profile_url":"https://a.example:443","username":"u@x","valid_until":"2000-01-01T00:00:00Z"},"profiles":[{"profile_url":"https://b.example:443","username":"u@x","valid_until":"2999-01-01T00:00:00Z"}]}`}
	h.s.teleport = &teleport.Service{Runner: f}
	return h, f
}

func teleportOp(t *testing.T, h *credHarness, op, body string) (int, map[string]interface{}) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/w/op/"+op, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+credAgentTok)
	w := httptest.NewRecorder()
	h.s.ServeHTTP(w, r)
	var out map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func clusterList(out map[string]interface{}) []map[string]interface{} {
	var cs []map[string]interface{}
	list, _ := out["clusters"].([]interface{})
	for _, c := range list {
		m, _ := c.(map[string]interface{})
		cs = append(cs, m)
	}
	return cs
}

func TestTeleportStatusOp(t *testing.T) {
	tsh, _ := filepath.Abs(os.Args[0])
	h, f := teleportHarness(t, tsh)
	code, out := teleportOp(t, h, "teleport.status", `{}`)
	cs := clusterList(out)
	if code != 200 || len(cs) != 2 || cs[0]["env"] != "dev" || cs[0]["valid"] != false || cs[1]["valid"] != true || cs[1]["user"] != "u@x" {
		t.Fatalf("%d %v", code, out)
	}
	if _, ok := out["upstream_body"]; ok {
		t.Errorf("unexpected wrapping: %v", out)
	}
	if _, out = teleportOp(t, h, "teleport.status", `{"env":"prod"}`); len(clusterList(out)) != 1 || clusterList(out)[0]["env"] != "prod" {
		t.Errorf("env prod: %v", out)
	}
	runs := f.runs
	if _, out = teleportOp(t, h, "teleport.status", `{"env":"qa"}`); !strings.Contains(asText(out), "unknown teleport env") || f.runs != runs {
		t.Errorf("unknown env: %v (runs %d)", out, f.runs)
	}
	f.runErr = teleport.ErrNoDesktop
	f.status = ""
	if _, out = teleportOp(t, h, "teleport.status", `{}`); !strings.Contains(asText(out), "no interactive desktop session") {
		t.Errorf("no desktop: %v", out)
	}
	for _, bad := range []string{"", "tsh.exe", filepath.Join(t.TempDir(), "none.exe")} {
		h, f := teleportHarness(t, bad)
		_, out := teleportOp(t, h, "teleport.status", `{}`)
		d := asText(out)
		if f.runs != 0 || !(strings.Contains(d, "tsh_path must be an absolute path") || strings.Contains(d, "tsh not found at")) {
			t.Errorf("tsh_path %q: %v (runs %d)", bad, out, f.runs)
		}
	}
}

func TestTeleportLoginOp(t *testing.T) {
	tsh, _ := filepath.Abs(os.Args[0])
	h, f := teleportHarness(t, tsh)
	for body, want := range map[string]time.Duration{`{"env":"dev"}`: 180 * time.Second, `{"env":"dev","timeout_seconds":5}`: 30 * time.Second, `{"env":"dev","timeout_seconds":9999}`: 600 * time.Second} {
		start := time.Now()
		code, out := teleportOp(t, h, "teleport.login", body)
		logins, _ := out["logins"].([]interface{})
		if code != 200 || len(logins) != 1 || logins[0].(map[string]interface{})["result"] != "ok" || len(clusterList(out)) != 2 {
			t.Fatalf("%s: %d %v", body, code, out)
		}
		if d := f.deadline.Sub(start) - 5*time.Second; d < want-time.Second || d > want+time.Second { // +5 s helper grace
			t.Errorf("%s: deadline in %v, want %v", body, d, want)
		}
	}
}

func TestTeleportWriteLimit(t *testing.T) {
	ws := &config.Workspace{Sites: map[string]config.Site{"teleport": {Environments: map[string]config.Environment{"dev": {}, "prod": {}}}}}
	login := &policy.Operation{Connector: "teleport", Site: "teleport", Method: "LOGIN"}
	// 2 clusters x (timeout + 10 s) + 2 x 20 s status + 30 s.
	for params, want := range map[float64]time.Duration{0: 150 * time.Second, 100: 290 * time.Second, 5000: 1290 * time.Second, 1e300: 1290 * time.Second, -1e300: 150 * time.Second} {
		p := map[string]interface{}{"timeout_seconds": params}
		if got := teleportWriteLimit(ws, login, p); got != want {
			t.Errorf("%v: %v, want %v", params, got, want)
		}
	}
	if got := teleportWriteLimit(ws, login, map[string]interface{}{}); got != 450*time.Second {
		t.Errorf("default: %v", got)
	}
	status := &policy.Operation{Connector: "teleport", Site: "teleport", Method: "STATUS"}
	if teleportWriteLimit(ws, status, nil) != 0 || teleportWriteLimit(ws, &policy.Operation{Connector: "http-rest"}, nil) != 0 {
		t.Error("non-login op got a limit")
	}
}

func asText(out map[string]interface{}) string {
	b, _ := json.Marshal(out)
	return string(b)
}
