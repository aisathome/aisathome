// SPDX-License-Identifier: Apache-2.0
package setup

// DiskFree is the space an unprivileged user may use on dir's file system, in bytes.
func DiskFree(dir string) (uint64, error) { return diskFree(dir) }
