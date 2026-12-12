package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// EG0097: oauth.client_json_ref needs refresh_secret_ref and at least one scope.
func TestOAuthClientJSONValidate(t *testing.T) {
	cfg := func(oauth string) *Config {
		var env Environment
		if err := yaml.Unmarshal([]byte("secret_ref: secret://acme/gdocs\noauth:\n"+oauth), &env); err != nil {
			t.Fatalf("decoding: %v", err)
		}
		return &Config{
			Agents: []Agent{{ID: "bot", TokenSHA: "sha"}},
			Workspaces: map[string]Workspace{"acme": {Sites: map[string]Site{"gdocs": {
				Environments: map[string]Environment{"prod": env},
			}}}},
		}
	}
	ok := "  client_json_ref: secret://acme/gjson\n  refresh_secret_ref: secret://acme/gdocs-refresh\n  scopes: [https://www.googleapis.com/auth/documents]\n"
	c := cfg(ok)
	if err := c.Validate(); err != nil {
		t.Fatalf("valid: %v", err)
	}
	if o := c.Workspaces["acme"].Sites["gdocs"].Environments["prod"].OAuth; o.ClientJSONRef != "secret://acme/gjson" || len(o.Scopes) != 1 {
		t.Fatalf("decoded oauth = %+v", o)
	}
	for name, tc := range map[string]struct{ oauth, want string }{
		"no refresh_secret_ref": {"  client_json_ref: secret://acme/gjson\n  scopes: [x]\n", "needs refresh_secret_ref"},
		"empty scopes":          {"  client_json_ref: secret://acme/gjson\n  refresh_secret_ref: secret://acme/r\n  scopes: [\"  \"]\n", "at least one scope"},
		"no scopes":             {"  client_json_ref: secret://acme/gjson\n  refresh_secret_ref: secret://acme/r\n", "at least one scope"},
	} {
		err := cfg(tc.oauth).Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "workspace acme site gdocs env prod") {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}
