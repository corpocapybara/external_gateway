package policy

import "testing"

// TestPrecheckCommandLoad: precheck: command needs an absolute exe and a sane
// timeout, and precheck_command needs precheck: command.
func TestPrecheckCommandLoad(t *testing.T) {
	op := func(extra string) string {
		return "  x.run:\n    connector: http-rest\n    site: jira\n    method: GET\n    path: /x\n" + extra
	}
	if reg, err := NewRegistry(writeOps(t, op("    precheck: command\n    precheck_command: {exe: C:/tools/gate.exe, args: [a], timeout: 5s}\n"))); err != nil {
		t.Fatalf("valid op: %v", err)
	} else if d := reg.Operations["x.run"].PrecheckCommand.TimeoutD; d.Seconds() != 5 {
		t.Errorf("timeout = %v, want 5s", d)
	}
	cases := map[string]struct{ extra, want string }{
		"missing block":     {"    precheck: command\n", "needs a precheck_command block"},
		"missing exe":       {"    precheck: command\n    precheck_command: {args: [a]}\n", "must be an absolute path"},
		"relative exe":      {"    precheck: command\n    precheck_command: {exe: tools/gate.exe}\n", "must be an absolute path"},
		"bad timeout":       {"    precheck: command\n    precheck_command: {exe: C:/t.exe, timeout: soon}\n", "between 1s and 120s"},
		"timeout too long":  {"    precheck: command\n    precheck_command: {exe: C:/t.exe, timeout: 5m}\n", "between 1s and 120s"},
		"timeout too short": {"    precheck: command\n    precheck_command: {exe: C:/t.exe, timeout: 10ms}\n", "between 1s and 120s"},
		"no precheck":       {"    precheck_command: {exe: C:/t.exe}\n", "needs precheck: command"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) { wantLoadError(t, writeOps(t, op(c.extra)), c.want) })
	}
}
