// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"fmt"
	"os"
	"syscall"
)

// fileID names the file itself, apart from its path: its volume's serial number and its file index
// (Windows' inode). A file replaced under the same path (BOINC downloading it again) has another.
func fileID(f *os.File, _ os.FileInfo) (string, error) {
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &info); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d:%d:%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), nil
}
