//go:build !windows

package claudesessions

import (
	"os"
	"time"
)

// fileBirthTime is the modification time: no portable creation time.
func fileBirthTime(_ string, st os.FileInfo) time.Time {
	return st.ModTime()
}
