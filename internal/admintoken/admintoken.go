// Package admintoken is the machine admin token: a random token the gateway creates on start in a file only
// SYSTEM and Administrators can open. egw-admin reads it, so an elevated shell needs no token flag.
//
// Trust model: the file lives in %ProgramFiles%\external_gateway (admin-only writable), is created with its DACL
// set atomically (no window with an inherited ACL), and is trusted only when it and its directory are owned by
// SYSTEM, Administrators or TrustedInstaller, it is not a reparse point, and it holds a 64-hex token. A file
// failing those checks is ignored by Read and replaced by Ensure.
package admintoken

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	pathOverride string
	insecure     bool // tests only: skip owner checks and the restrictive DACL
)

// UseForTest points the package at path and disables the Windows owner/DACL handling (a non-elevated test
// process cannot work with SYSTEM-owned files). Tests only; returns a restore func.
func UseForTest(path string) (restore func()) {
	oldP, oldI := pathOverride, insecure
	pathOverride, insecure = path, true
	return func() { pathOverride, insecure = oldP, oldI }
}

// Path is %ProgramFiles%\external_gateway\admin-token. Deliberately not overridable by environment: the gateway
// must never be pointed at a file someone else controls.
func Path() string {
	if pathOverride != "" {
		return pathOverride
	}
	base := os.Getenv("ProgramW6432") // 64-bit Program Files even from a 32-bit process
	if base == "" {
		base = os.Getenv("ProgramFiles")
	}
	if base == "" {
		base = `C:\Program Files`
	}
	return filepath.Join(base, "external_gateway", "admin-token")
}

var tokenRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Read returns the token. It returns "" with no error when the file is missing or not trustworthy (wrong owner,
// reparse point, malformed content), and an error when it cannot be read (e.g. access denied when not elevated).
func Read() (string, error) {
	p := Path()
	fi, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", nil // symlink, junction or other reparse point
	}
	if !insecure {
		ok, err := ownedByAdmins(filepath.Dir(p))
		if err != nil || !ok {
			return "", err
		}
		if ok, err = ownedByAdmins(p); err != nil || !ok {
			return "", err
		}
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(b))
	if !tokenRE.MatchString(tok) {
		return "", nil
	}
	return tok, nil
}

// Ensure makes sure a trusted token file exists. It refuses (error, no file) when the directory is missing or not
// owned by SYSTEM/Administrators; it replaces an existing file that is untrusted or malformed. The new token is
// written to a temp file created with the restrictive DACL, then renamed into place, so readers never see a
// partial token and concurrent instances simply race to an equally valid file.
func Ensure() error {
	p := Path()
	dir := filepath.Dir(p)
	if !insecure {
		if err := os.MkdirAll(dir, 0o755); err != nil { // inherits Program Files' admin-only ACL
			return err
		}
		ok, err := ownedByAdmins(dir)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%s is not owned by SYSTEM or Administrators; refusing to create the admin token there", dir)
		}
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tok, err := Read()
	if err != nil {
		return err // never rotate a token we merely failed to read
	}
	if tok != "" {
		return nil
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%x.tmp", p, raw[:4])
	if err := createLocked(tmp, []byte(hex.EncodeToString(raw))); err != nil {
		os.Remove(tmp)
		return err
	}
	if fi, err := os.Lstat(p); err == nil && !fi.Mode().IsRegular() {
		os.Remove(p) // drop a planted symlink/junction rather than rename onto it
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
