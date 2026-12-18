package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/policy"
)

// TestPrecheckCommandHelperProcess is the child process of TestPrecheckCommand.
func TestPrecheckCommandHelperProcess(t *testing.T) {
	mode := os.Getenv("EGW_PRECHECK_HELPER")
	if mode == "" {
		return
	}
	in, _ := io.ReadAll(os.Stdin)
	if f := os.Getenv("EGW_PRECHECK_STDIN"); f != "" {
		os.WriteFile(f, in, 0o600)
	}
	switch mode {
	case "allow":
		os.Exit(0)
	case "deny":
		fmt.Println("  not groomed  \nsecond line")
		os.Exit(1)
	case "deny_empty":
		os.Exit(1)
	case "fail":
		fmt.Fprintln(os.Stderr, "secret stderr")
		os.Exit(2)
	case "sleep":
		time.Sleep(10 * time.Second)
	}
	os.Exit(0)
}

// TestPrecheckCommand: exit 0 allows, exit 1 denies with the first stdout line,
// any other exit, a timeout or a start error denies as failed; stdin carries the
// workspace, op, env and params.
func TestPrecheckCommand(t *testing.T) {
	stdinFile := t.TempDir() + "/stdin.json"
	cases := []struct {
		name, mode, exe string
		timeout         time.Duration
		want            string // "" = allowed
	}{
		{name: "exit 0", mode: "allow"},
		{name: "exit 1", mode: "deny", want: "not groomed"},
		{name: "exit 1 empty", mode: "deny_empty", want: "denied by precheck command"},
		{name: "exit 2", mode: "fail", want: "precheck command failed: exit status 2"},
		{name: "timeout", mode: "sleep", timeout: 300 * time.Millisecond, want: "precheck command failed: timeout"},
		{name: "start error", mode: "allow", exe: "C:/nonexistent/tool.exe", want: "precheck command failed: cannot start"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("EGW_PRECHECK_HELPER", c.mode)
			t.Setenv("EGW_PRECHECK_STDIN", stdinFile)
			exe := c.exe
			if exe == "" {
				exe = os.Args[0]
			}
			to := c.timeout
			if to == 0 {
				to = 10 * time.Second
			}
			op := &policy.Operation{ID: "jira.status", Connector: "http-rest", Site: "jira",
				PrecheckCommand: &policy.PrecheckCommandSpec{Exe: exe, Args: []string{"-test.run=TestPrecheckCommandHelperProcess"}, TimeoutD: to}}
			ws := &config.Workspace{Sites: map[string]config.Site{"jira": {DefaultEnv: "prod", Environments: map[string]config.Environment{"prod": {}}}}}
			err := runPrecheckCommand(context.Background(), ws, op, map[string]interface{}{"key": "ACME-1"}, "acme")
			if c.want == "" {
				if err != nil {
					t.Fatalf("err = %v, want allow", err)
				}
				return
			}
			var cd *policy.ConstraintDenied
			if err == nil || !asDenied(err, &cd) || cd.Detail != c.want {
				t.Fatalf("err = %v, want ConstraintDenied %q", err, c.want)
			}
			if strings.Contains(cd.Detail, "secret stderr") {
				t.Errorf("detail echoes stderr: %q", cd.Detail)
			}
		})
	}
	t.Run("stdin", func(t *testing.T) {
		t.Setenv("EGW_PRECHECK_HELPER", "allow")
		t.Setenv("EGW_PRECHECK_STDIN", stdinFile)
		op := &policy.Operation{ID: "jira.status", Connector: "http-rest", Site: "jira",
			PrecheckCommand: &policy.PrecheckCommandSpec{Exe: os.Args[0], Args: []string{"-test.run=TestPrecheckCommandHelperProcess"}, TimeoutD: 10 * time.Second}}
		ws := &config.Workspace{Sites: map[string]config.Site{"jira": {DefaultEnv: "prod", Environments: map[string]config.Environment{"prod": {}}}}}
		if err := runPrecheckCommand(context.Background(), ws, op, map[string]interface{}{"key": "ACME-1"}, "acme"); err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(stdinFile)
		var got struct {
			Workspace, Op, Env string
			Params             map[string]interface{}
		}
		if json.Unmarshal(raw, &got) != nil || got.Workspace != "acme" || got.Op != "jira.status" || got.Env != "prod" || got.Params["key"] != "ACME-1" {
			t.Errorf("stdin = %s", raw)
		}
	})
}

func asDenied(err error, cd **policy.ConstraintDenied) bool {
	d, ok := err.(*policy.ConstraintDenied)
	*cd = d
	return ok
}
