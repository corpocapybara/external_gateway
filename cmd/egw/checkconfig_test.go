package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckConfig(t *testing.T) {
	const agents = "agents:\n  - id: a\n    token_sha256: \"00\"\n"
	const goodCfg = agents + "audit: {dir: d}\n"
	const goodOps = "operations:\n  a.b:\n    connector: http-rest\n    site: a\n    method: GET\n    path: /x\n"
	// Each file loads, but a start refuses the pair (server.CheckConfigOps).
	const tunnelCfg = goodCfg + `workspaces:
  w:
    sites:
      tp: {environments: {prod: {host: h, tsh_path: 'C:\tsh.exe'}}}
      a: {environments: {prod: {teleport_app: {site: tp, env: prod, app: x}}}}
`
	for _, c := range []struct {
		name, cfg, ops string
		code           int
		want           string
	}{
		{"valid", goodCfg, goodOps, 0, "config check: ok"},
		{"config does not load", "agents: []\n", goodOps, 1, "no agents defined"},
		{"no audit dir", agents, goodOps, 1, "audit.dir is not set"},
		{"unknown op key", goodCfg, goodOps + "    newer_block: {x: 1}\n", 1, "newer_block"},
		{"pair a start accepts", tunnelCfg, goodOps, 0, "config check: ok"},
		{"pair a start refuses", tunnelCfg, strings.Replace(goodOps, "http-rest", "form-session", 1), 1, "cannot use teleport_app"},
		{"unknown connector", goodCfg, strings.Replace(goodOps, "http-rest", "nope", 1), 1, `unknown connector "nope"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			cfg, ops := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "operations.yaml")
			for p, s := range map[string]string{cfg: c.cfg, ops: c.ops} {
				if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var out bytes.Buffer
			if code := checkConfig(cfg, ops, &out); code != c.code || !strings.Contains(out.String(), c.want) {
				t.Errorf("code %d, output %q; want %d and %q", code, out.String(), c.code, c.want)
			}
		})
	}
	var out bytes.Buffer
	if code := checkConfig("", "x", &out); code != 1 || !strings.Contains(out.String(), "needs --config and --ops") {
		t.Errorf("no --config: code %d, output %q", code, out.String())
	}
}
