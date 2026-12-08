package policy

import (
	"os"
	"strings"
	"testing"
)

// outlookOp builds one outlook-calendar op with the given action and params block.
func outlookOp(action, params string) string {
	return "  outlook.x:\n    connector: outlook-calendar\n    site: cal\n    method: POST\n    path: " + action + "\n" + params
}

const outlookKeyParam = "    params:\n      key:\n        type: string\n        required: true\n        pattern: '^[A-Za-z0-9._:-]{1,128}$'\n"

// EG0094: the load-time shape check of outlook-calendar ops.
func TestOutlookOpsLoad(t *testing.T) {
	ok := []string{
		outlookOp("calendars", ""),
		outlookOp("event_create", outlookKeyParam+"      subject:\n        type: string\n"),
		outlookOp("event_delete", outlookKeyParam+"      calendar_id:\n        type: string\n      calendar_name:\n        type: string\n"),
	}
	for _, op := range ok {
		if _, err := NewRegistry(writeOps(t, op)); err != nil {
			t.Errorf("valid op refused: %v\n%s", err, op)
		}
	}
	bad := []struct{ op, want string }{
		{outlookOp("events", ""), `unknown outlook-calendar action "events"`},
		{outlookOp("event_create", ""), "needs a required string param key with a pattern"},
		{outlookOp("event_create", "    params:\n      key:\n        type: string\n        required: true\n"), "needs a required string param key with a pattern"},
		{outlookOp("event_create", "    params:\n      key:\n        type: string\n        pattern: '^a$'\n"), "needs a required string param key with a pattern"},
		{outlookOp("event_delete", outlookKeyParam+"      event_id:\n        type: string\n"), "may declare only env, calendar_id, calendar_name and key (not event_id)"},
	}
	for _, b := range bad {
		wantLoadError(t, writeOps(t, b.op), b.want)
	}
}

// The example files carry the connector: three ops and a site.
func TestOutlookExampleConfig(t *testing.T) {
	reg, err := NewRegistry("../../config.example/operations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"outlook.calendars", "outlook.event_create", "outlook.event_delete"} {
		op, ok := reg.Get(id)
		if !ok || op.Connector != "outlook-calendar" {
			t.Errorf("%s: missing or not an outlook-calendar op", id)
		}
	}
	cfg, err := os.ReadFile("../../config.example/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfg), "outlook-calendar:") {
		t.Error("config.example/config.yaml has no outlook-calendar site")
	}
}
