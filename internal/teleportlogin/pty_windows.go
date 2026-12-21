//go:build windows

package teleportlogin

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const maxScreen = 64 << 10

// ptyRun runs exe under a ConPTY, feeding answer's replies to its input.
func ptyRun(ctx context.Context, exe string, args []string, answer func(string) string) (int, string, error) {
	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
		return -1, "", err
	}
	defer windows.CloseHandle(inW)
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		windows.CloseHandle(inR)
		return -1, "", err
	}
	defer windows.CloseHandle(outR)
	var pc windows.Handle
	err := windows.CreatePseudoConsole(windows.Coord{X: 120, Y: 30}, inR, outW, 0, &pc)
	// The pseudo console holds its own copies of these ends.
	windows.CloseHandle(inR)
	windows.CloseHandle(outW)
	if err != nil {
		return -1, "", fmt.Errorf("pseudo console: %w", err)
	}
	closePC := sync.OnceFunc(func() { windows.ClosePseudoConsole(pc) })
	defer closePC()

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return -1, "", err
	}
	defer attrs.Delete()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&pc)), unsafe.Sizeof(pc)); err != nil {
		return -1, "", err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	// Without STARTF_USESTDHANDLES the child inherits this process's std
	// handles instead of the pseudo console (tsh then sees no terminal).
	si.Flags |= windows.STARTF_USESTDHANDLES
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{exe}, args...)))
	if err != nil {
		return -1, "", err
	}
	var dir *uint16
	if home, err := os.UserHomeDir(); err == nil {
		dir, _ = windows.UTF16PtrFromString(home)
	}
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, dir, &si.StartupInfo, &pi); err != nil {
		return -1, "", fmt.Errorf("start tsh: %w", err)
	}
	windows.CloseHandle(pi.Thread)
	defer windows.CloseHandle(pi.Process)

	var mu sync.Mutex
	var screen, fresh strings.Builder
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 4096)
		for {
			var n uint32
			if err := windows.ReadFile(outR, buf, &n, nil); err != nil || n == 0 {
				return
			}
			text := StripANSI(string(buf[:n]))
			mu.Lock()
			if screen.Len() < maxScreen {
				screen.WriteString(text)
			}
			fresh.WriteString(text)
			reply := answer(fresh.String())
			if reply != "" {
				fresh.Reset()
			}
			mu.Unlock()
			if reply != "" {
				var w uint32
				windows.WriteFile(inW, []byte(reply), &w, nil)
			}
		}
	}()

	exited := make(chan struct{})
	go func() {
		windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		close(exited)
	}()
	var waitErr error
	select {
	case <-exited:
	case <-ctx.Done():
		windows.TerminateProcess(pi.Process, 1)
		<-exited
		waitErr = ctx.Err()
	}
	// Closing the pseudo console flushes and ends the reader.
	closePC()
	<-readDone
	var code uint32
	if err := windows.GetExitCodeProcess(pi.Process, &code); err != nil && waitErr == nil {
		waitErr = err
	}
	mu.Lock()
	defer mu.Unlock()
	return int(code), screen.String(), waitErr
}

// openWindow shows url in an Edge app window (its own browser instance, so
// closing the window ends the process), else in the default browser.
func openWindow(url string) (<-chan struct{}, func(), error) {
	edge := findEdge()
	if edge == "" {
		err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "rundll32.exe"), "url.dll,FileProtocolHandler", url).Start()
		return nil, func() {}, err
	}
	dataDir, err := os.MkdirTemp("", "egw-teleport-login-")
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.Command(edge, "--app="+url, "--user-data-dir="+dataDir, "--no-first-run",
		"--no-default-browser-check", "--disable-sync", "--window-size=460,600")
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dataDir)
		return nil, nil, err
	}
	closed := make(chan struct{})
	go func() {
		cmd.Wait()
		close(closed)
	}()
	return closed, func() {
		cmd.Process.Kill()
		<-closed
		os.RemoveAll(dataDir)
	}, nil
}

func findEdge() string {
	for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA")} {
		if base == "" {
			continue
		}
		p := filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}
