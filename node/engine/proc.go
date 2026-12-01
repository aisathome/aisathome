// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"context"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// proc is one running engine process.
type proc struct {
	cmd    *exec.Cmd
	done   chan error    // the process's exit, once
	exited chan struct{} // closed once the process has exited and been waited for
	sys    sysProc       // the platform's part (proc_*.go)
	once   sync.Once
	// What the Command's Sandbox applied (Linux), for the log.
	sandbox string
}

// start starts c with its output to out.
func start(c Command, out io.Writer) (*proc, error) { return startOut(c, out, out) }

// startOut starts c with its stdout and stderr to those writers (nil: discarded).
func startOut(c Command, stdout, stderr io.Writer) (*proc, error) {
	cmd := exec.Command(c.Path, c.Args...)
	// Later entries win, so c.Env overrides the agent's own environment.
	cmd.Env = append(os.Environ(), c.Env...)
	cmd.Dir = c.Dir
	cmd.Stdout, cmd.Stderr = stdout, stderr
	// The output is copied through a pipe; do not wait for it long after the process ended
	// (a process the engine started could hold the pipe open).
	cmd.WaitDelay = 5 * time.Second
	p := &proc{cmd: cmd, done: make(chan error, 1), exited: make(chan struct{})}
	if err := p.startSys(c.Sandbox); err != nil {
		return nil, err
	}
	go func() {
		p.done <- cmd.Wait()
		close(p.exited)
	}()
	return p, nil
}

// Run runs c once, as the supervisor starts the engine (in its Sandbox, if it has one), until it
// ends, with its stdout and stderr to those writers (nil: discarded). When ctx ends first, the
// process is stopped and ctx's error returned. A failed start is the start's error; an exit other
// than 0 is an *exec.ExitError. Run returns once the output is copied, except when the process
// could not be stopped: the writers must then allow writes from another goroutine.
func Run(ctx context.Context, c Command, stdout, stderr io.Writer) error {
	p, err := startOut(c, stdout, stderr)
	if err != nil {
		return err
	}
	defer p.release()
	select {
	case <-p.exited: // Wait returned: the output is copied
		err := <-p.done
		return err
	case <-ctx.Done():
		p.stop(time.Second)
		t := time.NewTimer(2 * p.cmd.WaitDelay)
		defer t.Stop()
		select {
		case <-p.exited:
		case <-t.C:
		}
		return ctx.Err()
	}
}

func (p *proc) pid() int { return p.cmd.Process.Pid }

// wait waits up to d for the process to end; it reports whether it did.
func (p *proc) wait(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case err := <-p.done:
		p.done <- err // keep it for a later wait
		return true
	case <-t.C:
		return false
	}
}

// release frees what the platform holds for the process, once it has ended or been stopped.
func (p *proc) release() { p.once.Do(p.releaseSys) }
