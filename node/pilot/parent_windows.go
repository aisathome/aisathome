// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"os"

	"golang.org/x/sys/windows"
)

// defaultParent tells whether the wrapper still runs. Windows never gives an orphan a new parent:
// os.Getppid keeps returning the dead wrapper's pid, which Windows may later give to another
// process. So the pilot opens a handle on its parent at the start (the wrapper waits for it then,
// so the pid is the wrapper's) and returns the wrapper's pid while the handle says it runs, 0 once
// it has ended. When the handle cannot be opened, it returns 0 from the start, and the pilot never
// takes the wrapper for gone (its other rules still end it).
func defaultParent() func() int {
	ppid := os.Getppid()
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(ppid))
	if err != nil {
		return func() int { return 0 }
	}
	// The handle stays open for the pilot's life, so the pid cannot name another process meanwhile.
	return func() int {
		if ev, err := windows.WaitForSingleObject(h, 0); err == nil && ev == windows.WAIT_OBJECT_0 {
			return 0
		}
		return ppid
	}
}
