//go:build !linux && !windows

// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"errors"
	"os"
)

// fileID: the node is built for Linux and Windows only; elsewhere a file has no identity here,
// so a model check is never remembered (every pilot hashes the file).
func fileID(*os.File, os.FileInfo) (string, int64, error) {
	return "", 0, errors.New("no file identity on this system")
}
