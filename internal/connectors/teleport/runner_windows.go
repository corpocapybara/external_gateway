//go:build windows

package teleport

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type desktopRunner struct{}

// DesktopRunner runs tsh as the interactive console user; the caller must be
// LocalSystem (SeTcbPrivilege).
func DesktopRunner() Runner { return desktopRunner{} }

func consoleToken() (windows.Token, error) {
	session := windows.WTSGetActiveConsoleSessionId()
	if session == 0xFFFFFFFF {
		return 0, ErrNoDesktop
	}
	var tok windows.Token
	if err := windows.WTSQueryUserToken(session, &tok); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrNoDesktop, err)
	}
	return tok, nil
}

func userProfile(env []string) string {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "USERPROFILE") {
			return v
		}
	}
	return ""
}

type capped struct {
	bytes.Buffer
	limit int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.limit + 1 - c.Len(); room > 0 {
		if len(p) > room {
			c.Buffer.Write(p[:room])
		} else {
			c.Buffer.Write(p)
		}
	}
	return len(p), nil
}

// Run runs tsh hidden as the console user and returns its output (status).
func (desktopRunner) Run(ctx context.Context, exe string, args []string) ([]byte, []byte, error) {
	tok, err := consoleToken()
	if err != nil {
		return nil, nil, err
	}
	defer tok.Close()
	env, err := tok.Environ(false)
	if err != nil {
		return nil, nil, fmt.Errorf("user environment: %w", err)
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = env
	cmd.Dir = userProfile(env)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Token:         syscall.Token(tok),
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	cmd.WaitDelay = 5 * time.Second
	stdout := &capped{limit: MaxStatusBytes}
	stderr := &capped{limit: MaxStderrBytes}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

type winProc struct {
	job  windows.Handle
	pid  int
	done chan struct{}
	once sync.Once
}

func (p *winProc) Done() <-chan struct{} { return p.done }
func (p *winProc) Pid() int              { return p.pid }

func (p *winProc) Kill() {
	p.once.Do(func() {
		windows.TerminateJobObject(p.job, 1)
		windows.CloseHandle(p.job)
	})
}

// Start starts exe hidden as the console user in its own kill-on-close job,
// inheriting no handle.
func (desktopRunner) Start(ctx context.Context, exe string, args []string) (Proc, error) {
	tok, err := consoleToken()
	if err != nil {
		return nil, err
	}
	defer tok.Close()
	env, err := tok.Environ(false)
	if err != nil {
		return nil, fmt.Errorf("user environment: %w", err)
	}
	var block *uint16
	if err := windows.CreateEnvironmentBlock(&block, tok, false); err != nil {
		return nil, fmt.Errorf("user environment: %w", err)
	}
	defer windows.DestroyEnvironmentBlock(block)
	appPtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return nil, err
	}
	cmdLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{exe}, args...)))
	if err != nil {
		return nil, err
	}
	var dir *uint16
	if p := userProfile(env); p != "" {
		if dir, err = windows.UTF16PtrFromString(p); err != nil {
			return nil, err
		}
	}
	desktop, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	job, err := killOnCloseJob()
	if err != nil {
		return nil, err
	}
	si := windows.StartupInfo{Desktop: desktop}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED)
	if err := windows.CreateProcessAsUser(tok, appPtr, cmdLine, nil, nil, false, flags, block, dir, &si, &pi); err != nil {
		windows.CloseHandle(job)
		return nil, fmt.Errorf("start: %w", err)
	}
	defer windows.CloseHandle(pi.Thread)
	err = windows.AssignProcessToJobObject(job, pi.Process)
	if err == nil {
		_, err = windows.ResumeThread(pi.Thread)
	}
	if err != nil {
		windows.TerminateProcess(pi.Process, 1)
		windows.CloseHandle(pi.Process)
		windows.CloseHandle(job)
		return nil, fmt.Errorf("start: %w", err)
	}
	p := &winProc{job: job, pid: int(pi.ProcessId), done: make(chan struct{})}
	go func() {
		windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		windows.CloseHandle(pi.Process)
		close(p.done)
	}()
	return p, nil
}

// killOnCloseJob is a job object whose processes end when its handle closes.
func killOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("job object: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return 0, fmt.Errorf("job object: %w", err)
	}
	return job, nil
}

// Helper starts this executable with args as the console user on its
// desktop (winsta0\default, so the login window it opens is visible), with no
// console of its own. The process tree sits in a kill-on-close job, so ending
// ctx, or the helper exiting, closes every window it opened.
func (desktopRunner) Helper(ctx context.Context, args []string) (func() (int, error), error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	tok, err := consoleToken()
	if err != nil {
		return nil, err
	}
	defer tok.Close()
	env, err := tok.Environ(false)
	if err != nil {
		return nil, fmt.Errorf("user environment: %w", err)
	}
	var block *uint16
	if err := windows.CreateEnvironmentBlock(&block, tok, false); err != nil {
		return nil, fmt.Errorf("user environment: %w", err)
	}
	defer windows.DestroyEnvironmentBlock(block)
	appPtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return nil, err
	}
	// ComposeCommandLine quotes each argument for CommandLineToArgv; no shell.
	cmdLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{exe}, args...)))
	if err != nil {
		return nil, err
	}
	var dir *uint16
	if p := userProfile(env); p != "" {
		if dir, err = windows.UTF16PtrFromString(p); err != nil {
			return nil, err
		}
	}
	desktop, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return nil, err
	}

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("job object: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return nil, fmt.Errorf("job object: %w", err)
	}

	si := windows.StartupInfo{Desktop: desktop}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED)
	if err := windows.CreateProcessAsUser(tok, appPtr, cmdLine, nil, nil, false, flags, block, dir, &si, &pi); err != nil {
		windows.CloseHandle(job)
		return nil, fmt.Errorf("start helper: %w", err)
	}
	defer windows.CloseHandle(pi.Thread)
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		windows.TerminateProcess(pi.Process, 1)
		windows.CloseHandle(pi.Process)
		windows.CloseHandle(job)
		return nil, fmt.Errorf("job object: %w", err)
	}
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		windows.TerminateJobObject(job, 1)
		windows.CloseHandle(pi.Process)
		windows.CloseHandle(job)
		return nil, fmt.Errorf("start helper: %w", err)
	}

	return func() (int, error) {
		defer windows.CloseHandle(job) // kill-on-close ends any leftover child
		defer windows.CloseHandle(pi.Process)
		exited := make(chan struct{})
		go func() {
			windows.WaitForSingleObject(pi.Process, windows.INFINITE)
			close(exited)
		}()
		select {
		case <-exited:
		case <-ctx.Done():
			windows.TerminateJobObject(job, 1)
			<-exited
			return -1, ctx.Err()
		}
		var code uint32
		if err := windows.GetExitCodeProcess(pi.Process, &code); err != nil {
			return -1, fmt.Errorf("exit code: %w", err)
		}
		return int(code), nil
	}, nil
}
