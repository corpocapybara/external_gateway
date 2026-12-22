package main

import (
	"fmt"
	"io"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/policy"
)

// checkConfig is `egw --check-config` (EG0114): it loads both files the way a
// start does, plus the unknown-key check of policy.CheckOpsFile, and returns the
// exit code. It starts nothing and reads no secret. The result goes to stdout
// because PowerShell 5.1 turns redirected stderr of a native program into errors.
func checkConfig(cfgPath, opsPath string, out io.Writer) int {
	err := func() error {
		if cfgPath == "" || opsPath == "" {
			return fmt.Errorf("--check-config needs --config and --ops")
		}
		if _, err := config.Load(cfgPath); err != nil {
			return err
		}
		return policy.CheckOpsFile(opsPath)
	}()
	if err != nil {
		fmt.Fprintf(out, "config check failed: %v\n", err)
		return 1
	}
	fmt.Fprintln(out, "config check: ok")
	return 0
}
