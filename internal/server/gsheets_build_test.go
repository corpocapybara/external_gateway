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
	got, err := expandPathTemplate("/v4/spreadsheets/{spreadsheetId}/values/{range|urlencode}:append?insertDataOption=INSERT_ROWS", nil, params, defs)
	if err != nil {
		t.Fatal(err)
	}
	if want := "/v4/spreadsheets/abc123/values/My%20Sheet%21A1:B2:append?insertDataOption=INSERT_ROWS"; got != want {
		// url.PathEscape leaves "!" alone; accept either form.
		if alt := "/v4/spreadsheets/abc123/values/My%20Sheet!A1:B2:append?insertDataOption=INSERT_ROWS"; got != alt {
			t.Errorf("path %q", got)
		}
	}
	if _, err := expandPathTemplate("/v/{range|urlencode}", nil, map[string]interface{}{"range": ".."}, defs); err == nil {
		t.Error(".. range accepted")
	}
	if p, _ := expandPathTemplate("/v/{range|urlencode}", nil, map[string]interface{}{"range": "a/b?x=1"}, defs); p != "/v/a%2Fb%3Fx=1" {
		t.Errorf("range with / and ? escaped to %q", p)
	}

	s := &Server{}
	vals := []interface{}{[]interface{}{"a\"}],[", 1.0, true}}
	body, err := s.buildBody(`{"range":"{{range}}","majorDimension":"ROWS","values":{{values}}}`,
		map[string]interface{}{"range": `S"!A1`, "values": vals})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("body not JSON: %v: %s", err, body)
	}
	if m["range"] != `S"!A1` || len(m["values"].([]interface{})) != 1 {
		t.Errorf("body %s", body)
	}
}
