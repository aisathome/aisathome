//go:build unix

package updater

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
)

// A named pipe in the agent's folder is refused at once, not waited on.
func TestReadJSONRefusesAPipe(t *testing.T) {
	p := filepath.Join(t.TempDir(), AgentFile)
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Skip(err)
	}
	done := make(chan error, 1)
	go func() { var r AgentReport; done <- readJSON(p, &r) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a pipe was read")
		}
	case <-testkit.After(5 * time.Second):
		t.Fatal("blocked on a pipe")
	}
}
