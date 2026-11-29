// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fileBasicInfo is FILE_BASIC_INFO (GetFileInformationByHandleEx, FileBasicInfo).
type fileBasicInfo struct {
	CreationTime, LastAccessTime, LastWriteTime, ChangeTime int64
	FileAttributes                                          uint32
	_                                                       uint32
}

// fileID names the file itself, apart from its path: its volume's serial number and its file index
// (Windows' inode). A file replaced under the same path (BOINC downloading it again) has another.
// change is the file's ChangeTime, which NTFS sets on any write or change of its attributes;
// SetFileInformationByHandle can set it, unlike Linux's ctime (see the cache's note in model.go).
func fileID(f *os.File, _ os.FileInfo) (id string, change int64, err error) {
	h := windows.Handle(f.Fd())
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return "", 0, err
	}
	var basic fileBasicInfo
	if err := windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)),
		uint32(unsafe.Sizeof(basic))); err != nil {
		return "", 0, err
	}
	return fmt.Sprintf("%d:%d:%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), basic.ChangeTime, nil
}
