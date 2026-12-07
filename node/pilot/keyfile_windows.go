// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// createOwnerOnly creates the new file at path with a protected DACL of one entry, full access for
// the pilot's own user, set as the file is created: Windows ignores the 0600 mode, and a slot folder
// under %ProgramData%\BOINC may let the machine's other users read what is in it. No other account
// can open the file at any moment, and while the pilot holds it open nobody else can (no sharing).
// The engine runs as the same user (at low integrity, which may still read), so it can read its key.
func createOwnerOnly(path string) (*os.File, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + u.User.Sid.String() + ")")
	if err != nil {
		return nil, err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, &sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "create", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}
