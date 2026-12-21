//go:build windows

package teleport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type desktopRunner struct{}

// DesktopRunner runs tsh as the interactive console user and opens URLs on
// that user's desktop; the caller must be LocalSystem (SeTcbPrivilege).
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

func userCommand(ctx context.Context, exe string, args []string) (*exec.Cmd, windows.Token, error) {
	tok, err := consoleToken()
	if err != nil {
		return nil, 0, err
	}
	env, err := tok.Environ(false)
	if err != nil {
		tok.Close()
		return nil, 0, fmt.Errorf("user environment: %w", err)
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = env
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "USERPROFILE") {
			cmd.Dir = v
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Token:         syscall.Token(tok),
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd, tok, nil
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

func (desktopRunner) Run(ctx context.Context, exe string, args []string) ([]byte, []byte, error) {
	cmd, tok, err := userCommand(ctx, exe, args)
	if err != nil {
		return nil, nil, err
	}
	defer tok.Close()
	stdout := &capped{limit: MaxStatusBytes}
	stderr := &capped{limit: MaxLineBytes}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func (desktopRunner) Start(ctx context.Context, exe string, args []string, onLine func(string)) (func() error, error) {
	cmd, tok, err := userCommand(ctx, exe, args)
	if err != nil {
		return nil, err
	}
	defer tok.Close()
	// io.Pipe writers (not *os.File) make exec copy the output itself, so
	// cmd.Wait returns after WaitDelay even when a grandchild of tsh keeps
	// the OS pipe open; the readers then end on the closed io.Pipe.
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	cmd.Stdout, cmd.Stderr = outW, errW
	if err := cmd.Start(); err != nil {
		outW.Close()
		errW.Close()
		return nil, fmt.Errorf("start tsh: %w", err)
	}
	var wg sync.WaitGroup
	for _, r := range []io.Reader{outR, errR} {
		wg.Add(1)
		go func(r io.Reader) {
			defer wg.Done()
			ReadLines(r, onLine)
		}(r)
	}
	return func() error {
		err := cmd.Wait()
		// tsh exited 0 but a child of it kept the pipe past WaitDelay: the
		// login itself succeeded.
		if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
			err = nil
		}
		outW.Close()
		errW.Close()
		wg.Wait()
		return err
	}, nil
}

func (desktopRunner) OpenURL(rawURL string) error {
	if LoginURL(rawURL) != rawURL {
		return fmt.Errorf("refusing URL %q", rawURL)
	}
	tok, err := consoleToken()
	if err != nil {
		return err
	}
	defer tok.Close()
	var block *uint16
	if err := windows.CreateEnvironmentBlock(&block, tok, false); err != nil {
		return fmt.Errorf("user environment: %w", err)
	}
	defer windows.DestroyEnvironmentBlock(block)
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	app := filepath.Join(sys, "rundll32.exe")
	appPtr, err := windows.UTF16PtrFromString(app)
	if err != nil {
		return err
	}
	cmdLine, err := windows.UTF16PtrFromString(`"` + app + `" url.dll,FileProtocolHandler ` + rawURL)
	if err != nil {
		return err
	}
	desktop, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return err
	}
	si := windows.StartupInfo{Desktop: desktop}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(tok, appPtr, cmdLine, nil, nil, false,
		windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_NO_WINDOW, block, nil, &si, &pi); err != nil {
		return fmt.Errorf("open browser: %w", err)
	}
	windows.CloseHandle(pi.Thread)
	windows.CloseHandle(pi.Process)
	return nil
}
