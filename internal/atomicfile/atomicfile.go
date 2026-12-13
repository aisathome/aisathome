// Package atomicfile replaces a file so that a reader, and a crash, sees either the old content or
// the new, never part of it: the data goes to a temporary file of its own in the same folder, is
// flushed to disk, and is renamed over the old file.
//
// SPDX-License-Identifier: Apache-2.0
package atomicfile

import (
	"os"
	"path/filepath"
)

// Write replaces path with data, with the permission bits perm. The temporary file has a name of its
// own (two writers of one file never write into each other's) and starts private (0600); it gets perm
// before it takes path's place, so a secret is never readable by others on the way. If anything
// fails, the temporary file is removed and path is left as it was.
func Write(path string, data []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp") // mode 0600
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && perm.Perm() != 0o600 {
		err = os.Chmod(tmp, perm.Perm())
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
