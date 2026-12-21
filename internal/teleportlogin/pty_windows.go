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
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	maxScreen = 64 << 10
	maxFresh  = 16 << 10
)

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
			raw := string(buf[:n])
			mu.Lock()
			if screen.Len() < maxScreen {
				screen.WriteString(StripANSI(raw))
			}
			// Strip the accumulated text, not each chunk: an escape can span
			// two reads. Keep only the recent part when tsh floods output.
			fresh.WriteString(raw)
			if fresh.Len() > maxFresh {
				keep := fresh.String()[fresh.Len()-maxFresh/2:]
				fresh.Reset()
				fresh.WriteString(keep)
			}
			reply := answer(StripANSI(fresh.String()))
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

// openWindow shows url in an Edge app window, else in the default browser.
// Edge relaunches itself on a fresh profile (the started process exits at
// once and a child carries the window), so the whole tree runs in a
// kill-on-close job: the window counts as closed once no process of the job
// has a visible top-level window (after one was seen) or the job is empty,
// and closing the job ends every Edge process the helper started.
func openWindow(url string) (<-chan struct{}, func(), error) {
	edge := findEdge()
	if edge == "" {
		err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "rundll32.exe"), "url.dll,FileProtocolHandler", url).Start()
		return nil, func() {}, err
	}
	sweepProfiles()
	dataDir, err := os.MkdirTemp("", "egw-teleport-login-")
	if err != nil {
		return nil, nil, err
	}
	job, err := startInJob(edge, "--app="+url, "--user-data-dir="+dataDir, "--no-first-run",
		"--no-default-browser-check", "--disable-sync", "--disable-background-mode", "--window-size=460,600")
	if err != nil {
		os.RemoveAll(dataDir)
		return nil, nil, err
	}
	closed := make(chan struct{})
	stop := make(chan struct{})
	go watchWindow(job, closed, stop)
	return closed, sync.OnceFunc(func() {
		close(stop)
		<-closed
		windows.TerminateJobObject(job, 1)
		windows.CloseHandle(job)
		// Edge's files stay locked for a moment after the kill.
		for i := 0; i < 10 && os.RemoveAll(dataDir) != nil; i++ {
			time.Sleep(200 * time.Millisecond)
		}
	}), nil
}

// sweepProfiles removes Edge profiles a killed helper left behind (older than
// any login can run).
func sweepProfiles() {
	old, _ := filepath.Glob(filepath.Join(os.TempDir(), "egw-teleport-login-*"))
	for _, d := range old {
		if st, err := os.Stat(d); err == nil && st.IsDir() && time.Since(st.ModTime()) > time.Hour {
			os.RemoveAll(d)
		}
	}
}

// startInJob starts exe suspended, puts it in a new kill-on-close job and
// resumes it, so no child it spawns escapes the job.
func startInJob(exe string, args ...string) (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{exe}, args...)))
	if err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	si := windows.StartupInfo{}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, line, nil, nil, false, windows.CREATE_SUSPENDED, nil, nil, &si, &pi); err != nil {
		windows.CloseHandle(job)
		return 0, fmt.Errorf("start edge: %w", err)
	}
	defer windows.CloseHandle(pi.Thread)
	defer windows.CloseHandle(pi.Process)
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		windows.TerminateProcess(pi.Process, 1)
		windows.CloseHandle(job)
		return 0, err
	}
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		windows.TerminateJobObject(job, 1)
		windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

const (
	windowPoll  = 300 * time.Millisecond
	windowStart = 30 * time.Second // no window by then counts as closed
	// closedMisses polls in a row without a window mean closed (Edge swaps
	// windows for a moment while it starts).
	closedMisses = 5
)

// watchWindow closes closed once the job's window is gone (closedMisses polls in a
// row after it showed; none within windowStart) or stop is closed.
// The first time a window shows it is raised topmost: the helper starts in
// the background, where Windows would leave it behind other windows.
func watchWindow(job windows.Handle, closed, stop chan struct{}) {
	defer close(closed)
	t := time.NewTicker(windowPoll)
	defer t.Stop()
	deadline := time.Now().Add(windowStart)
	seen, misses := false, 0
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		// The job is briefly empty right after the start (Edge hands over to
		// a relaunched child), so only windows decide.
		pids, n := jobPIDs(job)
		if pids == nil && n > 0 {
			continue // query failed: decide nothing this poll
		}
		wins := visibleWindows(pids)
		switch {
		case len(wins) > 0:
			misses = 0
			if !seen {
				seen = true
				for _, h := range wins {
					procSetWindowPos.Call(uintptr(h), hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
					procSetForegroundWindow.Call(uintptr(h))
				}
			}
		case seen:
			if misses++; misses >= closedMisses {
				return
			}
		case time.Now().After(deadline):
			return
		}
	}
}

// jobPIDs lists the job's process ids and its active process count.
func jobPIDs(job windows.Handle) (map[uint32]bool, uint32) {
	// JOBOBJECT_BASIC_PROCESS_ID_LIST with room for 256 ids.
	var buf struct {
		Assigned, Listed uint32
		IDs              [256]uintptr
	}
	if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList,
		uintptr(unsafe.Pointer(&buf)), uint32(unsafe.Sizeof(buf)), nil); err != nil && err != windows.ERROR_MORE_DATA {
		return nil, 1 // unknown: keep waiting
	}
	n := min(buf.Listed, uint32(len(buf.IDs)))
	pids := make(map[uint32]bool, n)
	for _, id := range buf.IDs[:n] {
		pids[uint32(id)] = true
	}
	return pids, buf.Assigned
}

var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	procSetWindowPos        = user32.NewProc("SetWindowPos")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	enumCB                  = windows.NewCallback(enumWindow)
	enumMu                  sync.Mutex
	enumPIDs                map[uint32]bool
	enumOut                 []windows.HWND
)

const (
	hwndTopmost   = ^uintptr(0) // HWND_TOPMOST (-1)
	swpNoSize     = 0x0001
	swpNoMove     = 0x0002
	swpShowWindow = 0x0040
)

func enumWindow(h windows.HWND, _ uintptr) uintptr {
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(h, &pid); err == nil && enumPIDs[pid] && windows.IsWindowVisible(h) {
		enumOut = append(enumOut, h)
	}
	return 1
}

// visibleWindows lists the visible top-level windows of pids.
func visibleWindows(pids map[uint32]bool) []windows.HWND {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumPIDs, enumOut = pids, nil
	windows.EnumWindows(enumCB, nil)
	out := enumOut
	enumPIDs, enumOut = nil, nil
	return out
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
