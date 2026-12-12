//go:build !windows

package admintoken

import (
	"os"
	"syscall"
)

func ownerIsRoot(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0
}
