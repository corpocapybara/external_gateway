package policy

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// EG0102: Drive files.list lives on www.googleapis.com, so gdocs.list and
// gdocs.search run on the gdrive site, which shares the gdocs tokens.
func TestGdocsExampleOps(t *testing.T) {
	reg, err := NewRegistry("../../config.example/operations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for id, wantMax := range map[string]int{"gdocs.list": 50, "gdocs.search": 100} {
		op, ok := reg.Get(id)
		if !ok {
			t.Fatalf("%s missing", id)
		}
		if op.Connector != "http-rest" || op.Site != "gdrive" || op.Method != "GET" || op.Path != "/drive/v3/files" {
			t.Errorf("%s: %s %s %s %s, want http-rest gdrive GET /drive/v3/files", id, op.Connector, op.Site, op.Method, op.Path)
		}
		if op.Params["pageSize"].Max != wantMax {
			t.Errorf("%s: pageSize max %d, want %d", id, op.Params["pageSize"].Max, wantMax)
		}
		if _, ok := op.Params["pageToken"]; !ok {
			t.Errorf("%s: no pageToken param", id)
		}
		if d, _ := op.Params["fields"].Default.(string); !strings.HasPrefix(d, "nextPageToken,") {
			t.Errorf("%s: fields default %q", id, d)
		}
	}
	list, _ := reg.Get("gdocs.list")
	if d, _ := list.Params["q"].Default.(string); d != "mimeType='application/vnd.google-apps.document' and trashed=false" {
		t.Errorf("gdocs.list q default %q", d)
	}
	if d, _ := list.Params["orderBy"].Default.(string); d != "modifiedTime desc" {
		t.Errorf("gdocs.list orderBy default %q", d)
	}

	raw, err := os.ReadFile("../../config.example/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Workspaces map[string]struct {
			Sites map[string]struct {
				Environments map[string]struct {
					BaseURL   string `yaml:"base_url"`
					SecretRef string `yaml:"secret_ref"`
					OAuth     *struct {
						ClientJSONRef    string   `yaml:"client_json_ref"`
						RefreshSecretRef string   `yaml:"refresh_secret_ref"`
						Scopes           []string `yaml:"scopes"`
					} `yaml:"oauth"`
				} `yaml:"environments"`
			} `yaml:"sites"`
		} `yaml:"workspaces"`
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	found := false
	for ws, w := range cfg.Workspaces {
		dr, ok := w.Sites["gdrive"]
		if !ok {
			continue
		}
		found = true
		gd, gp := w.Sites["gdocs"].Environments["prod"], dr.Environments["prod"]
		if gp.BaseURL != "https://www.googleapis.com" {
			t.Errorf("%s gdrive base_url %q", ws, gp.BaseURL)
		}
		if gp.SecretRef == "" || gp.SecretRef != gd.SecretRef || gp.OAuth == nil || gd.OAuth == nil ||
			gp.OAuth.RefreshSecretRef != gd.OAuth.RefreshSecretRef || gp.OAuth.ClientJSONRef != gd.OAuth.ClientJSONRef ||
			len(gp.OAuth.Scopes) != len(gd.OAuth.Scopes) {
			t.Errorf("%s: gdrive prod does not share the gdocs secret_ref and oauth block", ws)
		}
	}
	if !found {
		t.Error("config.example/config.yaml has no gdrive site")
	}
}
