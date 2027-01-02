package policy

import "testing"

// EG0142 D9: load checks of claude-sessions ops and of the format param field.
func TestClaudeSessionsConfig(t *testing.T) {
	const params = "    params:\n      start: {type: string, required: true, format: rfc3339}\n      end: {type: string, required: true, format: rfc3339}\n"
	ok := "  claude.session_usage:\n    connector: claude-sessions\n    site: claude\n    method: USAGE\n" + params
	if _, err := NewRegistry(writeOps(t, ok)); err != nil {
		t.Fatalf("valid op refused: %v", err)
	}
	wantLoadError(t, writeOps(t, "  other.u:\n    connector: claude-sessions\n    site: other\n    method: USAGE\n"+params),
		"a claude-sessions op needs site claude")
	wantLoadError(t, writeOps(t, "  claude.u:\n    connector: claude-sessions\n    site: claude\n    method: GET\n"+params),
		`unknown claude-sessions method "GET"`)
	wantLoadError(t, writeOps(t, "  claude.u:\n    connector: claude-sessions\n    site: claude\n    method: USAGE\n"+
		"    params:\n      n: {type: int, format: rfc3339}\n"), "format needs type string")
	wantLoadError(t, writeOps(t, "  claude.u:\n    connector: claude-sessions\n    site: claude\n    method: USAGE\n"+
		"    params:\n      start: {type: string, required: true, format: rfc3339}\n      end: {type: string, format: rfc3339}\n"),
		"needs param end")
	wantLoadError(t, writeOps(t, "  claude.u:\n    connector: claude-sessions\n    site: claude\n    method: USAGE\n"+
		"    params:\n      end: {type: string, required: true, format: rfc3339}\n"), "needs param start")
	wantLoadError(t, writeOps(t, "  claude.u:\n    connector: claude-sessions\n    site: claude\n    method: USAGE\n"+
		"    params:\n      d: {type: string, format: date}\n"), `unknown format "date"`)
}

func TestValidateParamsRFC3339(t *testing.T) {
	reg, err := NewRegistry(writeOps(t, "  claude.session_usage:\n    connector: claude-sessions\n    site: claude\n    method: USAGE\n"+
		"    params:\n      start: {type: string, required: true, format: rfc3339}\n      end: {type: string, required: true, format: rfc3339}\n"))
	if err != nil {
		t.Fatal(err)
	}
	op := reg.Operations["claude.session_usage"]
	for v, ok := range map[string]bool{"2027-01-02T00:00:00Z": true, "2027-01-02T00:00:00.5+02:00": true,
		"2027-02-30T00:00:00Z": false, "2027-01-02": false, "x": false} {
		err := reg.ValidateParams(op, map[string]interface{}{"start": v, "end": "2027-01-03T00:00:00Z"}, nil)
		if (err == nil) != ok {
			t.Errorf("%s: err = %v, want ok=%v", v, err, ok)
		}
	}
}
