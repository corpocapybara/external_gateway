package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"time"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/policy"
)

const (
	precheckCommandOutputCap = 64 << 10
	precheckCommandDetailCap = 500
)

// capBuffer keeps the first precheckCommandOutputCap bytes and drops the rest.
type capBuffer struct{ bytes.Buffer }

func (b *capBuffer) Write(p []byte) (int, error) {
	if room := precheckCommandOutputCap - b.Len(); room > 0 {
		if room > len(p) {
			room = len(p)
		}
		b.Buffer.Write(p[:room])
	}
	return len(p), nil
}

// runPrecheckCommand runs the op's precheck_command (no shell) with a JSON
// object on stdin: workspace, op, env and the validated params. Exit 0 allows,
// exit 1 denies with the first stdout line, anything else denies as failed.
func runPrecheckCommand(ctx context.Context, ws *config.Workspace, op *policy.Operation, params map[string]interface{}, workspace string) error {
	spec := op.PrecheckCommand
	envName := ""
	if site, ok := ws.Sites[op.Site]; ok {
		envName, _, _ = resolveEnv(site, op.Site, params)
	}
	in, err := json.Marshal(map[string]interface{}{"workspace": workspace, "op": op.ID, "env": envName, "params": params})
	if err != nil {
		return &policy.ConstraintDenied{Detail: "precheck command failed: cannot encode params"}
	}
	ctx, cancel := context.WithTimeout(ctx, spec.TimeoutD)
	defer cancel()
	cmd := exec.CommandContext(ctx, spec.Exe, spec.Args...)
	cmd.Stdin = bytes.NewReader(in)
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr capBuffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if err == nil {
		return nil
	}
	var ee *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return &policy.ConstraintDenied{Detail: "precheck command failed: timeout"}
	case errors.As(err, &ee) && ee.ExitCode() == 1:
		line := strings.TrimSpace(stdout.String())
		if i := strings.IndexAny(line, "\r\n"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		if len(line) > precheckCommandDetailCap {
			line = line[:precheckCommandDetailCap]
		}
		if line == "" {
			line = "denied by precheck command"
		}
		return &policy.ConstraintDenied{Detail: line}
	case errors.As(err, &ee):
		return &policy.ConstraintDenied{Detail: "precheck command failed: exit status " + strings.TrimPrefix(ee.ProcessState.String(), "exit status ")}
	default:
		return &policy.ConstraintDenied{Detail: "precheck command failed: cannot start"}
	}
}
