// SPDX-License-Identifier: Apache-2.0
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/aisathome/aisathome/node/rollback"
)

// runRollback: `aisathome-node rollback`, as administrator: runs the previous release's installer silently
// (package rollback), which installs that release over this one and keeps the node's data and settings.
func runRollback(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: aisathome-node rollback   (as administrator)")
		return 2
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		fmt.Fprintln(stderr, "aisathome-node rollback: run it as administrator")
		return 1
	}
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(stderr, "aisathome-node rollback:", err)
		return 1
	}
	dir := filepath.Join(filepath.Dir(self), rollback.Folder)
	setup, err := rollback.Previous(dir)
	if err != nil {
		if errors.Is(err, rollback.ErrNoPrevious) {
			fmt.Fprintln(stderr, "aisathome-node rollback:", err, "(installed before rollbacks, or a first install: run an older installer by hand)")
		} else {
			fmt.Fprintln(stderr, "aisathome-node rollback:", err)
		}
		return 1
	}
	// The updater's service runs this program's file too: stopped first, as an installer from before the updater
	// stops only the node's service (one that has it starts it again after the install).
	if err := stopUpdaterService(stdout); err != nil {
		fmt.Fprintln(stderr, "aisathome-node rollback:", err)
		return 1
	}
	// In the installers' folder, which only administrators may write: never a path the service could redirect.
	logFile := filepath.Join(dir, rollback.LogName)
	// Started, not waited for: the installer replaces this program's own file, which Windows keeps locked while
	// it runs, so this command ends first. The installer stops the service, installs and starts it again.
	cmd := exec.Command(setup, rollback.SilentArgs(logFile)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(stderr, "aisathome-node rollback:", err)
		return 1
	}
	fmt.Fprintf(stdout, "Rolling back: %s runs silently as process %d; its log: %s\n", filepath.Base(setup), cmd.Process.Pid, logFile)
	fmt.Fprintln(stdout, "When it ends, the node runs the previous release; `aisathome-node rollback` again goes forward.")
	_ = cmd.Process.Release()
	return 0
}
