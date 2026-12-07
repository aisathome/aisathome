// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The engine's sandbox on Windows, where neither Landlock nor no_new_privs exist. A Command with a
// Sandbox runs at low integrity, in a Job object that holds only it:
//
//   - Low integrity (a copy of the agent's own token with its mandatory label lowered to Low,
//     S-1-16-4096): Windows' mandatory integrity control lets it write no file, folder or
//     registry key that is not labelled Low (all of the volunteer's files, the BOINC client's data
//     folder, the project folder, the task's slot), open no process of a higher level for anything
//     but a few queries (it cannot write into the agent's or the BOINC client's memory, nor
//     duplicate their handles), and send no window message to their windows (UIPI). The folders in
//     Sandbox.Write are labelled Low before the start, so it can write there (its scratch folder),
//     and kept to the agent's own user (a protected DACL), so no other account can enter them.
//   - The Job object: one active process (it cannot start a program, so a flaw in it cannot run
//     one), no access to the clipboard, global atoms, other processes' window handles, desktops,
//     display settings or system parameters, and on top of what every engine's job has (kill on
//     close, die on an unhandled exception).
//
// What it does not do: low integrity does not stop reads (no-read-up is not set on files by
// default), so the engine can read whatever the volunteer's account can, and it can open network
// connections. The files in Sandbox.Hide (the task's own secrets: the client's init_data.xml with
// the account key, the pilot credential) get a Medium no-read-up label, so a low-integrity engine
// cannot read them; that needs the right to change the file's label, which the volunteer's account
// normally has on the client's files, and a file it cannot label is reported, not fatal (the
// agent, which already read them, and the client run at Medium and are not affected). Landlock
// limits both on Linux; on Windows that would take an AppContainer, which the engine (its GPU access, its socket)
// has not been tested in. The BOINC pilot's llama-server listens on a Unix socket in the scratch
// folder (a loopback port is not exclusive on Windows), and wants its key for anything but
// /health.
//
// The sandbox fails closed: if the token or the label cannot be made, the engine does not start,
// and the start fails with why.

// sandboxApplied is what a Windows sandbox applies, for the log.
const sandboxApplied = "low integrity; job: one process, no UI access, kill on close"

// lowIntegrityToken is a primary token like the agent's own, with its integrity level set to Low.
// Starting a process with a copy of one's own token needs no privilege (it is the documented way
// to start a program at low integrity).
func lowIntegrityToken() (windows.Token, error) {
	var own windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(),
		windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ADJUST_DEFAULT|windows.TOKEN_ASSIGN_PRIMARY, &own); err != nil {
		return 0, fmt.Errorf("opening the agent's token: %w", err)
	}
	defer own.Close()
	var tok windows.Token
	if err := windows.DuplicateTokenEx(own, 0, nil, windows.SecurityImpersonation, windows.TokenPrimary, &tok); err != nil {
		return 0, fmt.Errorf("copying the agent's token: %w", err)
	}
	low, err := windows.CreateWellKnownSid(windows.WinLowLabelSid)
	if err != nil {
		tok.Close()
		return 0, err
	}
	tml := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: low, Attributes: windows.SE_GROUP_INTEGRITY}}
	if err := windows.SetTokenInformation(tok, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&tml)), tml.Size()); err != nil {
		tok.Close()
		return 0, fmt.Errorf("setting the token's integrity level to Low: %w", err)
	}
	return tok, nil
}

// labelLow gives the folder at path a Low mandatory label that its files and folders inherit, so
// a low-integrity engine may create and write files in it. Lowering a label on a folder the agent
// owns needs no privilege.
func labelLow(path string) error {
	sd, err := windows.SecurityDescriptorFromString("S:(ML;OICI;NW;;;LW)")
	if err != nil {
		return err
	}
	sacl, _, err := sd.SACL()
	if err != nil {
		return err
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.LABEL_SECURITY_INFORMATION, nil, nil, nil, sacl); err != nil {
		return fmt.Errorf("labelling the engine's folder Low: %w", err)
	}
	return nil
}

// sandboxJob adds the sandbox's limits to the engine's job: one active process, and the UI
// restrictions.
func sandboxJob(job windows.Handle) error {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE |
		windows.JOB_OBJECT_LIMIT_DIE_ON_UNHANDLED_EXCEPTION | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS
	info.BasicLimitInformation.ActiveProcessLimit = 1
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return fmt.Errorf("limiting the engine's job to one process: %w", err)
	}
	ui := windows.JOBOBJECT_BASIC_UI_RESTRICTIONS{UIRestrictionsClass: windows.JOB_OBJECT_UILIMIT_DESKTOP |
		windows.JOB_OBJECT_UILIMIT_DISPLAYSETTINGS | windows.JOB_OBJECT_UILIMIT_EXITWINDOWS |
		windows.JOB_OBJECT_UILIMIT_GLOBALATOMS | windows.JOB_OBJECT_UILIMIT_HANDLES |
		windows.JOB_OBJECT_UILIMIT_READCLIPBOARD | windows.JOB_OBJECT_UILIMIT_SYSTEMPARAMETERS |
		windows.JOB_OBJECT_UILIMIT_WRITECLIPBOARD}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectBasicUIRestrictions,
		uintptr(unsafe.Pointer(&ui)), uint32(unsafe.Sizeof(ui))); err != nil {
		return fmt.Errorf("restricting the engine's job from the desktop: %w", err)
	}
	return nil
}

// ownerOnlyDir gives the folder at path a protected DACL of one entry, inherited by everything
// in it: full access for the agent's own user (whom the low-integrity engine runs as). No other
// account may enter it, so none can reach what the engine makes there: its Unix socket (the BOINC
// pilot's; connecting needs write access to the socket's file), its temporary files. A slot
// folder under %ProgramData%\BOINC may otherwise let the machine's other users in.
func ownerOnlyDir(path string) error {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + u.User.Sid.String() + ")")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		return fmt.Errorf("keeping the engine's folder to its owner: %w", err)
	}
	return nil
}

// labelNoReadUp gives the file at path a Medium mandatory label with no-read-up and no-write-up,
// not inherited: a process below Medium (the sandboxed engine) can neither read nor write it.
func labelNoReadUp(path string) error {
	sd, err := windows.SecurityDescriptorFromString("S:(ML;;NWNR;;;ME)")
	if err != nil {
		return err
	}
	sacl, _, err := sd.SACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.LABEL_SECURITY_INFORMATION, nil, nil, nil, sacl)
}

// prepareSandbox makes what a sandboxed start needs: the low-integrity token (the caller closes
// it once the process is started), the Low label on the folders the engine may write, and the
// no-read-up label on the files it must not read. applied says what it did, for the log.
func prepareSandbox(sb *Sandbox) (tok windows.Token, applied string, err error) {
	for _, d := range sb.Write {
		if err := ownerOnlyDir(d); err != nil {
			return 0, "", err
		}
		if err := labelLow(d); err != nil {
			return 0, "", err
		}
	}
	applied = sandboxApplied
	if len(sb.Hide) > 0 {
		hidden, failed := Hide(sb.Hide)
		applied += fmt.Sprintf("; %d of %d secret files hidden", hidden, len(sb.Hide))
		if len(failed) > 0 {
			applied += " (not: " + strings.Join(failed, "; ") + ")"
		}
	}
	tok, err = lowIntegrityToken()
	return tok, applied, err
}

// Hide gives each file in paths the no-read-up label (Sandbox.Hide), again if it has it: the BOINC
// client writes init_data.xml anew when the project's preferences change, and the new file has no
// label. It returns how many it labelled and, for the others, why not, by position (never a file
// name: the credential's physical name is its download URL's secret, and the log is public).
func Hide(paths []string) (hidden int, failed []string) {
	for i, f := range paths {
		if err := labelNoReadUp(f); err != nil {
			failed = append(failed, fmt.Sprintf("file %d: %v", i+1, err))
			continue
		}
		hidden++
	}
	return hidden, failed
}
