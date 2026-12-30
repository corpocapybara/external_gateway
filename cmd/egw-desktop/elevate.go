//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

type helperResult struct {
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
	Output string `json:"output,omitempty"`
}

// runElevated performs an admin-only action: in-process when already elevated, otherwise through
// a one-shot copy of this executable started via the UAC prompt.
func (a *app) runElevated(action, ws, svcAction string, restart bool) (helperResult, error) {
	if a.elevated {
		res := doHelper(a, action, ws, svcAction, restart)
		if !res.OK {
			return res, errors.New(res.Error)
		}
		return res, nil
	}
	resultFile := filepath.Join(os.TempDir(), "egw-desktop-"+randomToken(8)+".json")
	defer os.Remove(resultFile)
	args := []string{"-helper", action, "-result", resultFile, "-build-dir", a.buildDir, "-install-dir", a.installDir}
	if ws != "" {
		args = append(args, "-ws", ws)
	}
	if svcAction != "" {
		args = append(args, "-action", svcAction)
	}
	if restart {
		args = append(args, "-restart")
	}
	if err := relaunchElevated(args); err != nil {
		return helperResult{}, fmt.Errorf("administrator rights are needed for this (UAC prompt declined or failed: %v)", err)
	}
	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(resultFile); err == nil && len(data) > 0 {
			var res helperResult
			if err := json.Unmarshal(data, &res); err == nil {
				if !res.OK {
					return res, fmt.Errorf("%s", res.Error)
				}
				return res, nil
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
	return helperResult{}, fmt.Errorf("the elevated helper did not finish within 5 minutes")
}

func runHelper(a *app, action, resultFile, ws, svcAction string, restart bool) {
	res := doHelper(a, action, ws, svcAction, restart)
	data, _ := json.Marshal(res)
	tmp := resultFile + ".tmp"
	os.WriteFile(tmp, data, 0600)
	os.Rename(tmp, resultFile)
}

var validName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func doHelper(a *app, action, ws, svcAction string, restart bool) helperResult {
	fail := func(err error) helperResult { return helperResult{Error: err.Error()} }
	if ws != "" && !validName.MatchString(ws) {
		return fail(fmt.Errorf("invalid workspace name"))
	}
	switch action {
	case "deploy":
		script := filepath.Join(a.buildDir, "deploy", "update.ps1")
		// The user confirmed a deploy of every workspace's config, so every pending hunk is claimed (EG0123).
		cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script, "-AllHunks")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return helperResult{Error: fmt.Sprintf("%v\n%s", err, out), Output: string(out)}
		}
		return helperResult{OK: true, Output: string(out)}
	case "service":
		if svcAction != "start" && svcAction != "stop" && svcAction != "restart" {
			return fail(fmt.Errorf("unknown service action"))
		}
		if err := controlService("egw-"+ws, svcAction); err != nil {
			return fail(err)
		}
		return helperResult{OK: true}
	case "publish":
		if err := publishFiles(a, ws); err != nil {
			return fail(err)
		}
		if restart {
			if err := controlService("egw-"+ws, "restart"); err != nil {
				return fail(fmt.Errorf("published, but restart failed: %w", err))
			}
		}
		return helperResult{OK: true}
	}
	return fail(fmt.Errorf("unknown helper action %q", action))
}

// trailingBlanks matches what a deploy trims from a config or operations file (Go's yaml.v3 parser
// rejects it).
var trailingBlanks = regexp.MustCompile(`(?m)[\t ]+(\r?)$`)

// publishCheckTimeout bounds the installed egw.exe's --check-config run, which only reads two files.
var publishCheckTimeout = time.Minute

// publishFiles copies one workspace's source config and operations into the install dir the same
// way deploy\update.ps1 does (UTF-8 without BOM, trailing whitespace trimmed), once the installed
// egw.exe has accepted those same texts: a pair it refuses would leave the gateway down at its next
// start (EG0118). Nothing is written before that.
func publishFiles(a *app, ws string) error {
	var texts [2]string
	for i, src := range []string{a.repoConfigPath(ws), a.repoOpsPath(ws)} {
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		texts[i] = trailingBlanks.ReplaceAllString(strings.TrimPrefix(string(data), "\uFEFF"), "$1")
	}
	if err := checkWithInstalledExe(a.installDir, texts[0], texts[1]); err != nil {
		return fmt.Errorf("nothing published: %w", err)
	}
	dir := filepath.Join(a.installDir, ws)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return writePair(dir, texts[0], texts[1], 0644)
}

// writePair writes config.yaml, then operations.yaml, into dir.
func writePair(dir, config, ops string, perm os.FileMode) error {
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(config), perm); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "operations.yaml"), []byte(ops), perm)
}

// checkWithInstalledExe runs the installed egw.exe's --check-config (EG0114) on the two texts, staged
// in a temp folder. Any failure to run it and any non-zero exit refuses.
func checkWithInstalledExe(installDir, config, ops string) error {
	exe := filepath.Join(installDir, "egw.exe")
	if _, err := os.Stat(exe); err != nil {
		return fmt.Errorf("no installed egw.exe to check the config with, run Re-deploy (%v)", err)
	}
	stage, err := os.MkdirTemp("", "egw-publish-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := writePair(stage, config, ops, 0600); err != nil {
		return err
	}
	// Bounded: an exe that ignored the flag would serve instead of exiting.
	ctx, cancel := context.WithTimeout(context.Background(), publishCheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--check-config",
		"--config", filepath.Join(stage, "config.yaml"), "--ops", filepath.Join(stage, "operations.yaml"))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("the installed egw.exe did not finish checking the config within %s", publishCheckTimeout)
	}
	text := strings.TrimSpace(string(out))
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return fmt.Errorf("the installed egw.exe refuses these files: %s (if they need a newer egw.exe, run Re-deploy)", text)
	}
	// Exit 2 with the flag's usage text: an exe from before --check-config.
	first, _, _ := strings.Cut(text, "\n")
	return fmt.Errorf("the installed egw.exe cannot check a config, run Re-deploy (%v: %s)", err, strings.TrimSpace(first))
}
