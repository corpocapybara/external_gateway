package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeOps(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ops.yaml")
	if err := os.WriteFile(p, []byte("operations:\n"+body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func wantLoadError(t *testing.T, path, want string) {
	t.Helper()
	reg, err := NewRegistry(path)
	if err == nil {
		t.Fatalf("NewRegistry: nil error, registry %v; want an error containing %q", reg, want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("NewRegistry error %q, want it to contain %q", err, want)
	}
}

// `a.b: {}` unmarshals to a non-nil op with no connector; the EG0023 nil guard
// misses it, so the connector check must refuse it by name (EG0041).
func TestLoadEmptyOperation(t *testing.T) {
	wantLoadError(t, writeOps(t, "  a.b: {}\n"), `operation a.b: unknown connector ""`)
}

func TestLoadEmptyConnector(t *testing.T) {
	wantLoadError(t, writeOps(t, "  a.b:\n    connector: \"\"\n    site: s\n    method: GET\n    path: /x\n"),
		`operation a.b: unknown connector ""`)
}

func TestLoadUnknownConnector(t *testing.T) {
	wantLoadError(t, writeOps(t, "  a.b:\n    connector: http_rest\n    site: s\n    method: GET\n    path: /x\n"),
		`operation a.b: unknown connector "http_rest"`)
}

// Every connector the server dispatches (internal/server/dispatch.go) loads. The
// names are pinned here, not read from KnownConnectors(), so a name dropped from
// or added to the list fails this test until it is changed on purpose.
func TestLoadKnownConnectors(t *testing.T) {
	want := []string{"http-rest", "form-session", "postgres", "local-service", "mcp", "email", "jira-worklog", "jira-move", "uonet", "outlook-calendar", "teleport", "claude-sessions"}
	if got := KnownConnectors(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("KnownConnectors() = %v, want %v (keep it in step with the server dispatch map)", got, want)
	}
	KnownConnectors()[0] = "changed" // a copy: the caller cannot change the list
	if got := KnownConnectors()[0]; got != "http-rest" {
		t.Fatalf("KnownConnectors()[0] = %q after a caller wrote to its copy, want http-rest", got)
	}
	for _, c := range want {
		op := "  a.b:\n    connector: " + c + "\n    site: s\n    method: GET\n    path: /x\n"
		if c == "jira-move" { // checkJiraMove needs its action, params and scope
			op = jiraMoveOp("convert_subtask", "string", "true", "[key, parent]")
		}
		if c == "outlook-calendar" { // checkOutlookCalendar needs a known action
			op = "  a.b:\n    connector: " + c + "\n    site: s\n    method: GET\n    path: calendars\n"
		}
		if c == "teleport" { // STATUS or LOGIN only
			op = "  a.b:\n    connector: " + c + "\n    site: s\n    method: STATUS\n"
		}
		if c == "claude-sessions" { // site claude, method USAGE only
			op = "  claude.b:\n    connector: " + c + "\n    site: claude\n    method: USAGE\n" +
				"    params:\n      start: {type: string, required: true, format: rfc3339}\n      end: {type: string, required: true, format: rfc3339}\n"
		}
		p := writeOps(t, op)
		if _, err := NewRegistry(p); err != nil {
			t.Errorf("connector %s: NewRegistry error %v", c, err)
		}
	}
}

// EG0107: teleport ops load with STATUS or LOGIN only.
func TestLoadTeleportMethods(t *testing.T) {
	for _, m := range []string{"STATUS", "LOGIN"} {
		if _, err := NewRegistry(writeOps(t, "  t.x:\n    connector: teleport\n    site: s\n    method: "+m+"\n")); err != nil {
			t.Errorf("%s: %v", m, err)
		}
	}
	wantLoadError(t, writeOps(t, "  t.x:\n    connector: teleport\n    site: s\n    method: GET\n"), `operation t.x: unknown teleport method "GET"`)
}

// With several bad ops the error always names the first id in sort order, not
// whichever one map iteration reaches first (EG0041).
func TestLoadErrorNamesFirstSortedOp(t *testing.T) {
	var b strings.Builder
	for _, id := range []string{"z.z", "m.m", "c.c", "q.q", "b.b", "x.x", "d.d", "a.a", "k.k"} {
		b.WriteString("  " + id + ":\n    connector: nope\n")
	}
	p := writeOps(t, b.String())
	for i := 0; i < 20; i++ {
		wantLoadError(t, p, `operation a.a: unknown connector "nope"`)
	}
}

// A value below min is refused; min applies only when set.
func TestParamMin(t *testing.T) {
	reg := &OperationRegistry{}
	op := &Operation{Params: map[string]ParamDef{"n": {Type: "int", Min: 1, Max: 100}, "free": {Type: "int"}}}
	for _, tc := range []struct {
		params map[string]interface{}
		ok     bool
	}{
		{map[string]interface{}{"n": float64(1)}, true},
		{map[string]interface{}{"n": float64(100)}, true},
		{map[string]interface{}{"n": float64(0)}, false},
		{map[string]interface{}{"n": float64(-5)}, false},
		{map[string]interface{}{"n": float64(101)}, false},
		{map[string]interface{}{"free": float64(-5)}, true},
	} {
		if err := reg.ValidateParams(op, tc.params, nil); (err == nil) != tc.ok {
			t.Errorf("%v: error %v, want ok=%v", tc.params, err, tc.ok)
		}
	}
}
