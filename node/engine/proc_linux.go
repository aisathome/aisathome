// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"
)

//lint:ignore U1000 proc.go's field sys has this type on every platform; only Windows keeps something in it (proc_windows.go).
type sysProc struct{}

// startSys starts the engine in its own process group, so a stop reaches anything it started,
// and with SIGKILL as its parent-death signal, so it does not outlive the agent. (The signal
// follows the thread that started it; Go ends a thread only when a goroutine locked to it
// returns, which this package does only once the engine has exited, below.)
//
// With a sandbox, the engine starts from a thread of its own, never the main thread
// (goOffMainThread): locked to one goroutine, given no_new_privs and the Landlock rules
// (restrictThread), which the engine inherits, and kept until the engine has exited, for the
// parent-death signal. The thread is never unlocked, so no other
// goroutine runs on it with the restrictions; the Go runtime creates new threads from a template
// thread, never from a locked one. The sandbox fails closed: if the kernel has Landlock and any of
// it cannot be applied, the engine does not start, and the start fails with why (the supervisor
// retries, and the pilot ends with the reason). Only a kernel without Landlock runs the engine with
// no_new_privs alone.
func (p *proc) startSys(sb *Sandbox) error {
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	if sb == nil {
		return p.cmd.Start()
	}
	abi, err := landlockABI()
	if err != nil {
		return fmt.Errorf("engine sandbox: %w", err)
	}
	rules := buildRuleset(abi, *sb)
	started := make(chan error, 1)
	goOffMainThread(func() {
		// Never unlocked: the thread ends with this goroutine.
		if onMainThread() {
			started <- errors.New("engine sandbox: on the main thread") // goOffMainThread prevents it
			return
		}
		applied, err := restrictThread(rules)
		if err != nil {
			started <- fmt.Errorf("engine sandbox: %w", err) // nothing started; the thread ends
			return
		}
		p.sandbox = applied
		err = p.cmd.Start()
		started <- err
		if err == nil {
			<-p.exited
		}
	})
	return <-started
}

// onMainThread reports whether the calling goroutine runs on the process's main thread, the thread
// group leader.
func onMainThread() bool { return syscall.Gettid() == syscall.Getpid() }

// goOffMainThread runs work in a new goroutine locked to an OS thread that is not the main thread,
// and leaves it locked: the thread ends when work returns. The sandbox must never be applied to the
// main thread. It is the thread group leader, whose Landlock domain decides who may signal the
// whole process (a process-directed signal is checked against the leader), so the engine could
// then signal the agent; and Go never ends that thread, so it would stay restricted. A goroutine
// that locks itself can land on the main thread (once in 300 starts, measured): offMainThread.
func goOffMainThread(work func()) {
	go func() {
		runtime.LockOSThread()
		offMainThread(work)
	}()
}

// offMainThread runs work on the calling goroutine, which is locked to its thread, unless that is the
// main thread: then it keeps the main thread locked, so no other goroutine can run on it, while a
// second goroutine locks another thread and runs work there; once that one is locked, it unlocks
// the main thread (nothing was applied to it) and returns.
func offMainThread(work func()) {
	if !onMainThread() {
		work()
		return
	}
	locked := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		close(locked)
		work()
	}()
	<-locked
	runtime.UnlockOSThread()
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
