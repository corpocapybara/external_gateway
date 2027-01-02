//go:build windows

package claudesessions

import (
	"os"
	"syscall"
	"time"
)

// fileBirthTime is the file's creation time; the modification time when the
// platform data is missing.
func fileBirthTime(_ string, st os.FileInfo) time.Time {
	if d, ok := st.Sys().(*syscall.Win32FileAttributeData); ok {
		return time.Unix(0, d.CreationTime.Nanoseconds())
	}
	return st.ModTime()
}
