// SPDX-License-Identifier: Apache-2.0
package rollback

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestPrevious runs on Linux (AdminOnly is a no-op there); the Windows installer test checks the rest.
func TestPrevious(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("t.TempDir() is the user's own, so AdminOnly refuses it; installer_test.ps1 covers Windows")
	}
	a, b := "AIsAtHome-node-setup-v0.12.0.exe", "AIsAtHome-node-setup-v0.13.0.exe"
	for _, c := range []struct {
		name          string
		files         map[string]string
		want          string
		noPrev, other bool
	}{
		{"kept", map[string]string{"current.txt": b + "\r\n", "previous.txt": a + "\r\n", a: "x", b: "x"}, a, false, false},
		{"first install", map[string]string{"current.txt": b, b: "x"}, "", true, false},
		{"empty folder", map[string]string{}, "", true, false},
		{"previous is current", map[string]string{"current.txt": a, "previous.txt": a, a: "x"}, "", true, false},
		{"previous missing", map[string]string{"current.txt": b, "previous.txt": a, b: "x"}, "", true, false},
		{"previous empty", map[string]string{"current.txt": b, "previous.txt": a, a: "", b: "x"}, "", true, false},
		{"not an installer", map[string]string{"current.txt": b, "previous.txt": `..\evil.exe`, b: "x"}, "", false, true},
		{"other program", map[string]string{"current.txt": b, "previous.txt": "cmd.exe", b: "x"}, "", false, true},
	} {
		dir := t.TempDir()
		for n, body := range c.files {
			write(t, dir, n, body)
		}
		got, err := Previous(dir)
		switch {
		case c.noPrev:
			if !errors.Is(err, ErrNoPrevious) {
				t.Errorf("%s: %q, %v; want ErrNoPrevious", c.name, got, err)
			}
		case c.other:
			if err == nil || errors.Is(err, ErrNoPrevious) {
				t.Errorf("%s: %q, %v; want another error", c.name, got, err)
			}
		default:
			if err != nil || got != filepath.Join(dir, c.want) {
				t.Errorf("%s: %q, %v; want %s", c.name, got, err, c.want)
			}
		}
	}
}
