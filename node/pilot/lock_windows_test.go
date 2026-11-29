// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"io/fs"
	"syscall"
	"testing"
)

// What Windows answers while another pilot has the lock file open or is deleting it: busy, not a
// failure. ERROR_ACCESS_DENIED is fs.ErrPermission (TestLockBusy).
func TestLockBusyWindows(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.ERROR_ACCESS_DENIED, errorSharingViolation, errorLockViolation} {
		if err := (&fs.PathError{Op: "open", Path: "x", Err: errno}); !lockBusy(err) {
			t.Errorf("%v: not busy", err)
		}
	}
}
