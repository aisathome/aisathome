// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// fileID names the file itself, apart from its path: its device and inode. A file replaced under
// the same path (BOINC downloading it again) has another. change is the inode's change time
// (st_ctime, ns): any write, chmod, chown, rename or new link sets it to now, and no system call
// lets a program set it back (utimensat sets the modification time, not this one).
func fileID(_ *os.File, fi os.FileInfo) (id string, change int64, err error) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return "", 0, errors.New("no file identity on this system")
	}
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino), st.Ctim.Nano(), nil
}
