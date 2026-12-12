//go:build !windows

package admintoken

import "os"

func createLocked(path string, data []byte) error { return createPlain(path, data) }

// ownedByAdmins: root-owned on non-Windows.
func ownedByAdmins(path string) (bool, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	return ownerIsRoot(fi), nil
}
