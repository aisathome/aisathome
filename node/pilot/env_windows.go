// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"os"

	"golang.org/x/sys/windows"
)

// PrepareEnv completes the pilot's environment on Windows before anything else runs. BOINC's
// wrapper starts the task with job.xml's <setenv> entries alone (set_up_env_vars in
// samples/wrapper/wrapper.cpp builds the whole environment block from them), so the pilot starts
// without SystemRoot and windir. Winsock finds its service providers through %SystemRoot%, and
// without it every socket and name lookup fails (WSAEPROVIDERFAILEDINIT, "The requested service
// provider could not be loaded or initialized"): the pilot could reach neither its engine nor the
// gateway. It sets them from the system's own answer, only where they are missing; the engine
// inherits them. It returns the names it set, for the log.
func PrepareEnv() []string {
	var set []string
	dir, err := windows.GetSystemWindowsDirectory()
	if err != nil || dir == "" {
		return nil
	}
	for _, k := range []string{"SystemRoot", "windir"} {
		if os.Getenv(k) == "" {
			if os.Setenv(k, dir) == nil {
				set = append(set, k)
			}
		}
	}
	return set
}
