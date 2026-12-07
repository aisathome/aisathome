// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"os"

	"golang.org/x/sys/windows"
)

// PrepareEnv completes the pilot's environment on Windows before anything else runs. BOINC's
// wrapper starts the task with job.xml's <setenv> entries alone (set_up_env_vars in
// samples/wrapper/wrapper.cpp builds the whole environment block from them), so the pilot starts
// without SystemRoot, windir or SystemDrive. Winsock finds its service providers and name-space
// providers through %SystemRoot%: without it every socket fails (WSAEPROVIDERFAILEDINIT, "The
// requested service provider could not be loaded or initialized") and so does every name lookup
// (WSANO_RECOVERY), and the pilot could reach neither its engine nor the gateway. It sets them
// from the system's own answer, only where they are missing; the engine inherits them. Go starts
// Winsock before main (internal/poll), with the environment as it was, so when it set anything it
// restarts Winsock once, before any socket exists, for the providers to load with it. It returns
// the names it set, for the log.
func PrepareEnv() []string {
	var set []string
	dir, err := windows.GetSystemWindowsDirectory()
	if err != nil || dir == "" {
		return nil
	}
	vals := map[string]string{"SystemRoot": dir, "windir": dir}
	if len(dir) >= 2 && dir[1] == ':' {
		vals["SystemDrive"] = dir[:2]
	}
	for _, k := range []string{"SystemRoot", "windir", "SystemDrive"} {
		if v, ok := vals[k]; ok && os.Getenv(k) == "" {
			if os.Setenv(k, v) == nil {
				set = append(set, k)
			}
		}
	}
	if len(set) > 0 {
		var d windows.WSAData
		if windows.WSACleanup() == nil {
			windows.WSAStartup(uint32(0x202), &d)
		}
	}
	return set
}
