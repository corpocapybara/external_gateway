package main

import (
	"fmt"
	"io"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/policy"
	"github.com/external_gateway/internal/server"
)

// checkConfig is `egw --check-config` (EG0114): it loads both files and checks
// them against each other the way a start does, refuses unknown op keys too
// (policy.CheckOpsFile), and returns the exit code. It starts nothing and reads no secret. The result goes to stdout
// because PowerShell 5.1 turns redirected stderr of a native program into errors.
func checkConfig(cfgPath, opsPath string, out io.Writer) int {
	err := func() error {
		if cfgPath == "" || opsPath == "" {
			return fmt.Errorf("--check-config needs --config and --ops")
		}
		cfg, err := config.Load(cfgPath)
		if err != nil {
			return err
		}
		// A start fails to create it (audit.Init); whether a set path can be
		// created depends on the machine and is not checked.
		if cfg.Audit.Dir == "" {
			return fmt.Errorf("audit.dir is not set")
		}
		reg, err := policy.CheckOpsFile(opsPath)
		if err != nil {
			return err
		}
		return server.CheckConfigOps(cfg, reg)
	}()
	if err != nil {
		fmt.Fprintf(out, "config check failed: %v\n", err)
		return 1
	}
	fmt.Fprintln(out, "config check: ok")
	return 0
}
