package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/external_gateway/internal/config"
	"github.com/rs/zerolog"
)

// TestStopClosesAppTunnels: after the service stop the supervisor is closed, so
// an op on a teleport_app site starts nothing.
func TestStopClosesAppTunnels(t *testing.T) {
	dir, err := os.MkdirTemp("", "egw-stop-*") // the audit logger keeps its file open
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	self, _ := filepath.Abs(os.Args[0])
	cfgYAML := fmt.Sprintf(`audit: {dir: '%s', max_size_mb: 1}
agents: [{id: a, token_sha256: %x, grants: [{workspace: w, role: r}]}]
roles: {r: {operations: [grafana.es]}}
workspaces:
  w:
    sites:
      teleport: {environments: {prod: {host: t.example, tsh_path: '%s'}}}
      grafana: {environments: {prod: {teleport_app: {site: teleport, env: prod, app: g}}}}
`, dir, sha256.Sum256([]byte("tok")), self)
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	srv, ln, httpSrv := setup(cfg, filepath.Join("..", "..", "config.example", "operations.yaml"), 0, zerolog.Nop())
	ln.Close()
	p := &program{httpSrv: httpSrv, ln: ln, logger: zerolog.Nop(), srv: srv}
	if err := p.Stop(nil); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/w/op/grafana.es", strings.NewReader(`{"index":"logs-acme.a","query":{}}`))
	r.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), "gateway shutting down") {
		t.Errorf("%d %s", w.Code, w.Body.String())
	}
}
