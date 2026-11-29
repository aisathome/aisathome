// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"errors"
	"syscall"
)

// Windows errors from creating the speed cache's lock file while another pilot still has it open or
// is deleting it (winerror.h): ERROR_SHARING_VIOLATION and ERROR_LOCK_VIOLATION.
const (
	errorSharingViolation syscall.Errno = 32
	errorLockViolation    syscall.Errno = 33
)

func lockBusyOS(err error) bool {
	return errors.Is(err, errorSharingViolation) || errors.Is(err, errorLockViolation)
}
