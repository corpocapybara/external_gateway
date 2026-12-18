package policy

import (
	"fmt"
	"path/filepath"
	"time"
)

// Bounds of precheck_command.timeout; DefaultPrecheckCommandTimeout applies when it is empty.
const (
	DefaultPrecheckCommandTimeout = 30 * time.Second
	minPrecheckCommandTimeout     = time.Second
	maxPrecheckCommandTimeout     = 120 * time.Second
)

// PrecheckCommandSpec is the executable of precheck: command. Exe must be an
// absolute path; Timeout is a Go duration string (1s..120s, default 30s).
type PrecheckCommandSpec struct {
	Exe     string   `yaml:"exe"`
	Args    []string `yaml:"args"`
	Timeout string   `yaml:"timeout"`
	// TimeoutD is Timeout parsed at load.
	TimeoutD time.Duration `yaml:"-"`
}

// checkPrecheckCommand is the load-time check of an op with precheck: command;
// it sets PrecheckCommand.TimeoutD.
func checkPrecheckCommand(id string, op *Operation) error {
	c := op.PrecheckCommand
	if c == nil {
		return fmt.Errorf("operation %s: precheck command needs a precheck_command block", id)
	}
	if c.Exe == "" || !filepath.IsAbs(c.Exe) {
		return fmt.Errorf("operation %s: precheck_command.exe must be an absolute path", id)
	}
	c.TimeoutD = DefaultPrecheckCommandTimeout
	if c.Timeout != "" {
		d, err := time.ParseDuration(c.Timeout)
		if err != nil || d < minPrecheckCommandTimeout || d > maxPrecheckCommandTimeout {
			return fmt.Errorf("operation %s: precheck_command.timeout %q must be a duration between 1s and 120s", id, c.Timeout)
		}
		c.TimeoutD = d
	}
	return nil
}
