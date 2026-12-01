// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"fmt"
	"os"
	"syscall"
	"time"
)

//lint:ignore U1000 proc.go's field sys has this type on every platform; only Windows keeps something in it (proc_windows.go).
type sysProc struct{}

// startSys starts the engine in its own process group, so a stop reaches anything it started,
// and with SIGKILL as its parent-death signal, so it does not outlive the agent. (The signal
// follows the thread that started it; Go ends a thread only when a goroutine locked to it
// returns, and this package locks none.)
//
// With a sandbox, the agent starts the launcher (launcher_linux.go), its own executable, which
// confines its own process and then executes the engine in place: same pid, process group and
// parent-death signal, and only the launcher's thread's rights. The agent itself is never
// confined. The sandbox fails closed: if the kernel has Landlock and any of it cannot be applied,
// the launcher does not start the engine, and the start fails with why (the supervisor retries,
// and the pilot ends with the reason). Only a kernel without Landlock runs the engine with
// no_new_privs alone.
func (p *proc) startSys(sb *Sandbox) error {
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	if sb == nil {
		return p.cmd.Start()
	}
	started := false
	applied, err := launch(func(self string, files []*os.File) error {
		p.cmd.Args = append([]string{self, LauncherCommand, "--", p.cmd.Path}, p.cmd.Args[1:]...)
		p.cmd.Path = self
		p.cmd.ExtraFiles = files
		if err := p.cmd.Start(); err != nil {
			return err
		}
		started = true
		return nil
	}, sb)
	if err != nil {
		if started { // the launcher failed or hangs: nothing of the engine runs
			p.cmd.Process.Kill()
			p.cmd.Wait()
		}
		return fmt.Errorf("engine sandbox: %w", err)
	}
	p.sandbox = applied
	return nil
}

// stop asks the engine's process group to end (SIGTERM), kills it after wait, and waits for
// the process to be gone (at most wait again: a process stuck in the GPU driver may not go).
func (p *proc) stop(wait time.Duration) {
	pgid := p.pid()
	syscall.Kill(-pgid, syscall.SIGTERM)
	if p.wait(wait) {
		return
	}
	syscall.Kill(-pgid, syscall.SIGKILL)
	p.wait(wait)
}

func (p *proc) releaseSys() {}
