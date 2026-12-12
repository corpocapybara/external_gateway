package policy

import (
	"os"
	"testing"

	"gopkg.in/yaml.v3"
)

// EG0099: Sheets ops. gsheets.list rides the gdrive site; the rest run on the
// gsheets site (sheets.googleapis.com), sharing the gdocs secret_ref and oauth block.
func TestGsheetsExampleOps(t *testing.T) {
	reg, err := NewRegistry("../../config.example/operations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]struct{ site, method string }{
		"gsheets.list":   {"gdrive", "GET"},
		"gsheets.get":    {"gsheets", "GET"},
		"gsheets.read":   {"gsheets", "GET"},
		"gsheets.update": {"gsheets", "PUT"},
		"gsheets.append": {"gsheets", "POST"},
	}
	for id, w := range want {
		op, ok := reg.Get(id)
		if !ok {
			t.Fatalf("%s missing", id)
		}
		if op.Connector != "http-rest" || op.Site != w.site || op.Method != w.method {
			t.Errorf("%s: %s %s %s", id, op.Connector, op.Site, op.Method)
		}
	}
	for _, id := range []string{"gsheets.update", "gsheets.append"} {
		op, _ := reg.Get(id)
		v := op.Params["values"]
		if d, _ := op.Params["valueInputOption"].Default.(string); d != "RAW" {
			t.Errorf("%s: valueInputOption default %q, want RAW", id, d)
		}
		if v.Type != "array" || !v.Rows || !v.Required || v.MaxItems != 500 {
			t.Errorf("%s: values def %+v", id, v)
		}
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
		sh, ok := w.Sites["gsheets"]
		if !ok {
			continue
		}
		found = true
		gd, gp := w.Sites["gdocs"].Environments["prod"], sh.Environments["prod"]
		if gp.BaseURL != "https://sheets.googleapis.com" {
			t.Errorf("%s gsheets base_url %q", ws, gp.BaseURL)
		}
		if gp.SecretRef == "" || gp.SecretRef != gd.SecretRef || gp.OAuth == nil || gd.OAuth == nil ||
			gp.OAuth.RefreshSecretRef != gd.OAuth.RefreshSecretRef || gp.OAuth.ClientJSONRef != gd.OAuth.ClientJSONRef ||
			len(gp.OAuth.Scopes) != len(gd.OAuth.Scopes) {
			t.Errorf("%s: gsheets prod does not share the gdocs secret_ref and oauth block", ws)
		}
	}
	if !found {
		t.Error("config.example/config.yaml has no gsheets site")
	}
}

func TestArrayParamValidation(t *testing.T) {
	op := &Operation{Params: map[string]ParamDef{"values": {Type: "array", MaxItems: 2}, "rows": {Type: "array", Rows: true, MaxItems: 2}}}
	reg := &OperationRegistry{}
	cases := []struct {
		name string
		val  interface{}
		ok   bool
	}{
		{"rows", []interface{}{[]interface{}{"a"}}, true},
		{"too many", []interface{}{1.0, 2.0, 3.0}, false},
		{"string", `[["a"]]`, false},
		{"object", map[string]interface{}{"a": 1.0}, false},
	}
	for _, c := range cases {
		err := reg.ValidateParams(op, map[string]interface{}{"values": c.val}, nil)
		if (err == nil) != c.ok {
			t.Errorf("%s: err=%v, want ok=%v", c.name, err, c.ok)
		}
	}
}

func TestRowsParamValidation(t *testing.T) {
	op := &Operation{Params: map[string]ParamDef{"v": {Type: "array", Rows: true, MaxItems: 2}}}
	reg := &OperationRegistry{}
	cases := []struct {
		name string
		val  interface{}
		ok   bool
	}{
		{"scalars", []interface{}{[]interface{}{"a", 1.0, true, nil}[:2]}, true},
		{"empty", []interface{}{}, true},
		{"flat row", []interface{}{"a"}, false},
		{"object cell", []interface{}{[]interface{}{map[string]interface{}{"a": 1.0}}}, false},
		{"nested cell", []interface{}{[]interface{}{[]interface{}{1.0}}}, false},
		{"too wide", []interface{}{[]interface{}{"a", "b", "c"}}, false},
	}
	for _, c := range cases {
		err := reg.ValidateParams(op, map[string]interface{}{"v": c.val}, nil)
		if (err == nil) != c.ok {
			t.Errorf("%s: err=%v, want ok=%v", c.name, err, c.ok)
		}
	}
}

func TestGsheetsRejectsBadSpreadsheetID(t *testing.T) {
	reg, err := NewRegistry("../../config.example/operations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	op, _ := reg.Get("gsheets.read")
	ok := map[string]interface{}{"spreadsheetId": "1pSNzJZiC0yD-vayiYfX3C2Y_Aav1xL6CG7dFUG4cSRA", "range": "A1:B2"}
	if err := reg.ValidateParams(op, ok, nil); err != nil {
		t.Fatalf("good id refused: %v", err)
	}
	for _, bad := range []string{"abc123:batchUpdate", "..", "a/b/c/d/e/f/g/h", "short"} {
		ok["spreadsheetId"] = bad
		if err := reg.ValidateParams(op, ok, nil); err == nil {
			t.Errorf("spreadsheetId %q accepted", bad)
		}
	}
}
