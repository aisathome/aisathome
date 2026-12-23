//go:build unix

package pilot

import (
	"github.com/aisathome/aisathome/internal/testkit"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// The cases a check by path alone would get wrong: a FIFO is refused without being opened (an open
// would block), an absolute symlink inside the project folder to a file in it is followed, and a
// symlink credential is resolved as the system resolves it (a ".." after a linked folder).
func TestCredentialProjectLinkCases(t *testing.T) {
	linuxBundle(t) // symlinks and FIFOs
	base := t.TempDir()
	slot, project := filepath.Join(base, "slots", "0"), filepath.Join(base, "projects", "example.org_x")
	for _, d := range []string{slot, filepath.Join(project, "deep", "er"), filepath.Join(project, "other")} {
		os.MkdirAll(d, 0o755)
	}
	soft := func(target string) string {
		p := filepath.Join(slot, "credential")
		os.Remove(p)
		os.WriteFile(p, []byte("<soft_link>"+target+"</soft_link>\n"), 0o644)
		return p
	}
	if err := syscall.Mkfifo(filepath.Join(project, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := readCredential(soft("../../projects/example.org_x/fifo"), project); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a FIFO was read")
		}
	case <-testkit.After(5 * time.Second):
		t.Fatal("a FIFO blocked the credential read")
	}

	os.WriteFile(filepath.Join(project, "pc_abc"), []byte(testCred+"\n"), 0o600)
	os.Symlink(filepath.Join(project, "pc_abc"), filepath.Join(project, "abs"))
	if c, err := readCredential(soft("../../projects/example.org_x/abs"), project); err != nil || c != testCred {
		t.Errorf("an absolute symlink to a file in the project folder: %q %v", c, err)
	}

	// other/link -> ../deep/er; the symlink credential other/link/../pc names deep/pc to the
	// system, other/pc by path
	os.Symlink("../deep/er", filepath.Join(project, "other", "link"))
	os.WriteFile(filepath.Join(project, "deep", "pc"), []byte(testCred+"\n"), 0o600)
	os.WriteFile(filepath.Join(project, "other", "pc"), []byte(pilotCred("wrongfile")+"\n"), 0o600)
	cred := filepath.Join(slot, "symcred")
	os.Symlink(project+"/other/link/../pc", cred) // not filepath.Join, which would drop the ".."
	if c, err := readCredential(cred, project); err != nil || c != testCred {
		t.Errorf("a symlink resolved as the system resolves it: %q %v", c, err)
	}
}
