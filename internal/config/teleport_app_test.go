package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTeleportAppValidate(t *testing.T) {
	const ok = "teleport_app: {site: teleport, env: prod, app: prod-grafana}"
	for _, c := range []struct{ name, env, want string }{
		{"valid", ok, ""},
		{"base_url", ok + "\n            base_url: http://x.example", "base_url or proxy_host"},
		{"proxy_host", ok + "\n            proxy_host: x.example", "base_url or proxy_host"},
		{"unknown site", "teleport_app: {site: nope, env: prod, app: a}", "not an environment"},
		{"unknown env", "teleport_app: {site: teleport, env: qa, app: a}", "not an environment"},
		{"not teleport", "teleport_app: {site: other, env: prod, app: a}", "not a teleport environment"},
		{"no tsh_path", "teleport_app: {site: teleport, env: dev, app: a}", "not a teleport environment"},
		{"bad app", "teleport_app: {site: teleport, env: prod, app: 'a b'}", "must match"},
		{"empty app", "teleport_app: {site: teleport, env: prod}", "must match"},
	} {
		yaml := `agents: [{id: a, token_sha256: x}]
workspaces:
  w:
    sites:
      teleport:
        environments:
          prod: {host: t.example, tsh_path: 'C:\tsh.exe'}
          dev: {host: d.example}
      other:
        environments:
          prod: {base_url: 'http://o.example'}
      grafana:
        environments:
          prod:
            ` + c.env + "\n"
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(path)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
