//go:build windows

package teleportlogin

import (
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The window watch relies on the job holding every process it started.
func TestStartInJobTracksProcesses(t *testing.T) {
	job, err := startInJob("cmd.exe", "/c", "ping -n 2 127.0.0.1 >nul")
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(job)
	pids, n := jobPIDs(job)
	if n == 0 || len(pids) == 0 {
		t.Fatalf("job empty right after the start: %d %v", n, pids)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if pids, n = jobPIDs(job); n == 0 && len(pids) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("job still holds %v", pids)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
