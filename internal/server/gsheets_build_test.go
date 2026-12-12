package server

import (
	"encoding/json"
	"testing"

	"github.com/external_gateway/internal/policy"
)

// EG0099: an A1 range travels as one escaped path segment; values ride the body as JSON.
func TestGsheetsPathAndBody(t *testing.T) {
	defs := map[string]policy.ParamDef{"spreadsheetId": {Type: "string"}, "range": {Type: "string"}}
	params := map[string]interface{}{"spreadsheetId": "abc123", "range": "My Sheet!A1:B2"}
	reg, err := policy.NewRegistry("../../config.example/operations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	app, _ := reg.Get("gsheets.append")
	upd, _ := reg.Get("gsheets.update")
	got, err := expandPathTemplate(app.Path, nil, params, defs)
	if err != nil {
		t.Fatal(err)
	}
	if want := "/v4/spreadsheets/abc123/values/My%20Sheet%21A1:B2:append?insertDataOption=INSERT_ROWS"; got != want {
		t.Errorf("path %q, want %q", got, want)
	}
	if got, _ := expandPathTemplate(upd.Path, nil, params, defs); got != "/v4/spreadsheets/abc123/values/My%20Sheet%21A1:B2" {
		t.Errorf("update path %q", got)
	}
	if _, err := expandPathTemplate("/v/{range|urlencode}", nil, map[string]interface{}{"range": ".."}, defs); err == nil {
		t.Error(".. range accepted")
	}
	if p, _ := expandPathTemplate("/v/{range|urlencode}", nil, map[string]interface{}{"range": "a/b?x=1"}, defs); p != "/v/a%2Fb%3Fx=1" {
		t.Errorf("range with / and ? escaped to %q", p)
	}

	s := &Server{}
	vals := []interface{}{[]interface{}{"a\"}],[", 1.0, true}}
	body, err := s.buildBody(upd.BodyTemplate,
		map[string]interface{}{"range": "S\"!A1\n\\", "values": vals})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("body not JSON: %v: %s", err, body)
	}
	if ab, _ := s.buildBody(app.BodyTemplate, map[string]interface{}{"values": vals}); json.Unmarshal(ab, &map[string]interface{}{}) != nil {
		t.Errorf("append body not JSON: %s", ab)
	}
	if m["range"] != "S\"!A1\n\\" || len(m["values"].([]interface{})) != 1 {
		t.Errorf("body %s", body)
	}
}
