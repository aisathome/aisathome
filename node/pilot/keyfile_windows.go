// SPDX-License-Identifier: Apache-2.0
package pilot

import "golang.org/x/sys/windows"

// ownerOnly gives the file at path a protected DACL with one entry: full access for the pilot's own
// user. Windows ignores the 0600 mode the key file is created with, and a slot folder under
// %ProgramData%\BOINC may let the machine's other users read it. The engine runs as the same user
// (at low integrity, which may still read), so it can read its key; other users and programs of
// other accounts cannot.
func ownerOnly(path string) error {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(u.User.Sid)},
	}}, nil)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}
