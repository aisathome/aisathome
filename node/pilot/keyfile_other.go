//go:build !windows

// SPDX-License-Identifier: Apache-2.0
package pilot

import "os"

// createOwnerOnly creates the new file at path, readable and writable by its owner only (on
// Windows, keyfile_windows.go sets an owner-only DACL instead).
func createOwnerOnly(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}
