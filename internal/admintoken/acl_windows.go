//go:build windows

package admintoken

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// tokenSDDL: protected DACL (no inheritance), SYSTEM and Administrators full control, nobody else.
const tokenSDDL = "D:P(A;;FA;;;SY)(A;;FA;;;BA)"

// createLocked creates path (it must not exist) with tokenSDDL applied at creation, so no other principal can
// ever open it, and writes data.
func createLocked(path string, data []byte) error {
	if insecure {
		return createPlain(path, data)
	}
	sd, err := windows.SecurityDescriptorFromString(tokenSDDL)
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var n uint32
	if err := windows.WriteFile(h, data, &n, nil); err != nil {
		return err
	}
	return windows.FlushFileBuffers(h)
}

// ownedByAdmins reports whether path's owner is SYSTEM, Administrators or TrustedInstaller.
func ownedByAdmins(path string) (bool, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false, err
	}
	if owner.IsWellKnown(windows.WinLocalSystemSid) || owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return true, nil
	}
	ti, err := windows.StringToSid("S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464")
	return err == nil && owner.Equals(ti), nil
}
