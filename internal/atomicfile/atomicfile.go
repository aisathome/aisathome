// Package atomicfile replaces a file so that a reader, and a crash, sees either the old content or
// the new, never part of it: the data goes to a temporary file of its own in the same folder, is
// flushed to disk, and is renamed over the old file, and the folder is flushed after the rename.
//
// SPDX-License-Identifier: Apache-2.0
package atomicfile

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

// Write replaces path with data. The temporary file is created with the permission bits perm, less
// the process's umask, as os.WriteFile would create it; it has a name of its own, so two writers of
// one file never write into each other's. If anything fails before the rename, the temporary file
// is removed and path is left as it was. After the rename the folder is flushed, where the system
// allows it, so that a power loss does not undo a write that returned nil.
func Write(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	var f *os.File
	var tmp string
	for i := 0; ; i++ {
		b := make([]byte, 6)
		rand.Read(b)
		tmp = filepath.Join(dir, "."+filepath.Base(path)+"."+hex.EncodeToString(b)+".tmp")
		var err error
		if f, err = os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm.Perm()); err == nil {
			break
		} else if !errors.Is(err, os.ErrExist) || i == 9 {
			return err
		}
	}
	_, err := f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	syncDir(dir)
	return nil
}

// syncDir flushes a folder's entries (the rename) to disk. Best effort: Windows cannot open a folder
// for this, and the write itself has succeeded either way.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}
