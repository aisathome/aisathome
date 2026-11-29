//go:build !windows

// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// fileID names the file itself, apart from its path: its device and inode. A file replaced under
// the same path (BOINC downloading it again) has another.
func fileID(_ *os.File, fi os.FileInfo) (string, error) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return "", errors.New("no file identity on this system")
	}
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino), nil
}
