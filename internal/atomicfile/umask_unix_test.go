//go:build unix

// SPDX-License-Identifier: Apache-2.0
package atomicfile

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// umask is the process's umask (set and set back: the tests of this package do not run in parallel).
func umask() os.FileMode {
	m := syscall.Umask(0)
	syscall.Umask(m)
	return os.FileMode(m)
}

// The file's mode is perm less the umask, as os.WriteFile makes it: a strict umask keeps a file that
// would be 0644 private.
func TestWriteHonoursTheUmask(t *testing.T) {
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	path := filepath.Join(t.TempDir(), "credit")
	if err := Write(path, []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v under umask 077, want 0600", st.Mode().Perm())
	}
}
