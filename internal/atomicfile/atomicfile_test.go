// SPDX-License-Identifier: Apache-2.0
package atomicfile

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func TestWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "new" {
		t.Fatalf("content %q", b)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
			t.Errorf("mode %v, want 0600 (a secret's file stays private)", st.Mode().Perm())
		}
		if err := Write(path, []byte("shared"), 0o644); err != nil {
			t.Fatal(err)
		}
		if st, _ := os.Stat(path); st.Mode().Perm() != 0o644&^umask() {
			t.Errorf("mode %v, want 0644 less the umask (%v)", st.Mode().Perm(), umask())
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".*.tmp")); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

// A write that fails leaves the old file as it was and no temporary file behind.
func TestWriteFailsCleanly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Write(filepath.Join(dir, "missing", "x.json"), []byte("new"), 0o600); err == nil {
		t.Fatal("a write into a missing folder succeeded")
	}
	sub := filepath.Join(dir, "adir")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Write(sub, []byte("new"), 0o600); err == nil { // a rename over a non-empty folder fails
		t.Fatal("replacing a folder succeeded")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".*.tmp")); len(left) != 0 {
		t.Errorf("temporary files left after a failed rename: %v", left)
	}
	if b, err := os.ReadFile(filepath.Join(sub, "f")); err != nil || len(b) != 0 {
		t.Errorf("the failed replacement touched its target: %q, %v", b, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "old" {
		t.Errorf("the other file changed: %q", b)
	}
}

// Two writers of one file do not write into each other's temporary file (a fixed ".tmp" name did):
// the file ends as one writer's whole content.
func TestConcurrentWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	a, b := make([]byte, 1<<20), make([]byte, 1<<20)
	for i := range a {
		a[i], b[i] = 'a', 'b'
	}
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(d []byte) { defer wg.Done(); errs <- Write(path, d, 0o600) }([][]byte{a, b}[i%2])
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a writer failed: %v", err) // each has its own temporary file: none is in another's way
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(a) || (string(got) != string(a) && string(got) != string(b)) {
		t.Fatal("the file is a mix of two writers' content")
	}
}
