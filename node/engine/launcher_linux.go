// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// The launcher's file descriptors (LauncherCommand): the Sandbox as JSON, and the status pipe it
// writes "applied <what>" or "error <why>" lines to. The status pipe closes on exec.
const (
	launcherSandboxFD = 3
	launcherStatusFD  = 4
	// launcherWait bounds the launcher's start, up to the engine's exec.
	launcherWait = 30 * time.Second
)

// RunLauncher is LauncherCommand: args are "--", the engine's program and its arguments. It returns
// only on failure, with the exit code, after writing why to the status pipe.
func RunLauncher(args []string) int {
	if _, err := unix.FcntlInt(launcherStatusFD, unix.F_GETFD, 0); err != nil {
		fmt.Fprintln(os.Stderr, LauncherCommand+" is the agent's own: it starts the engine in its sandbox")
		return 2
	}
	unix.CloseOnExec(launcherStatusFD)
	unix.CloseOnExec(launcherSandboxFD)
	status := os.NewFile(launcherStatusFD, "engine-status")
	fail := func(err error) int {
		fmt.Fprintf(status, "error %s\n", strings.ReplaceAll(err.Error(), "\n", " "))
		return 126
	}
	if len(args) < 2 || args[0] != "--" {
		return fail(errors.New("usage: " + LauncherCommand + " -- <program> [<args>]"))
	}
	spec := os.NewFile(launcherSandboxFD, "engine-sandbox")
	b, err := io.ReadAll(io.LimitReader(spec, 1<<20))
	spec.Close()
	if err != nil {
		return fail(fmt.Errorf("reading the sandbox: %w", err))
	}
	var sb Sandbox
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sb); err != nil {
		return fail(fmt.Errorf("reading the sandbox: %w", err))
	}
	if err := checkSandbox(sb); err != nil {
		return fail(err)
	}
	abi, err := landlockABI()
	if err != nil {
		return fail(err)
	}
	// The rules apply to this thread, which then executes the engine: the engine is this process,
	// with this pid, and has only this thread's rights.
	runtime.LockOSThread()
	applied, err := restrictThread(buildRuleset(abi, sb))
	if err != nil {
		return fail(err)
	}
	fmt.Fprintf(status, "applied %s\n", applied)
	err = unix.Exec(args[1], args[1:], os.Environ())
	return fail(fmt.Errorf("starting %s: %w", filepath.Base(args[1]), err))
}

// launch starts cmd through the launcher, the agent's own executable, with sb, and waits until
// the launcher has started the engine (the status pipe closes on exec) or failed. It returns what
// the sandbox applied.
func launch(start func(self string, files []*os.File) error, sb *Sandbox) (string, error) {
	if err := checkSandbox(*sb); err != nil {
		return "", err
	}
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("the launcher (this program): %w", err)
	}
	spec, err := json.Marshal(sb)
	if err != nil {
		return "", err
	}
	specR, specW, err := os.Pipe()
	if err != nil {
		return "", err
	}
	defer specR.Close()
	statusR, statusW, err := os.Pipe()
	if err != nil {
		specW.Close()
		return "", err
	}
	defer statusR.Close()
	// A few kB: within the pipe's buffer, so it is written before the launcher runs.
	_, err = specW.Write(spec)
	specW.Close()
	if err != nil {
		statusW.Close()
		return "", err
	}
	err = start(self, []*os.File{specR, statusW}) // fds 3 and 4 in the launcher
	statusW.Close()
	if err != nil {
		return "", err
	}
	statusR.SetReadDeadline(time.Now().Add(launcherWait))
	out, err := io.ReadAll(io.LimitReader(statusR, 64<<10))
	return launchStatus(out, err)
}

// launchStatus reads the launcher's status lines: what applied, or why it failed.
func launchStatus(out []byte, readErr error) (string, error) {
	applied, started := "", false
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), " ")
		switch k {
		case "error":
			return "", errors.New(v)
		case "applied":
			applied, started = v, true
		}
	}
	if readErr != nil {
		return "", fmt.Errorf("the launcher did not start the engine: %w", readErr)
	}
	if !started {
		return "", errors.New("the launcher ended before it started the engine")
	}
	return applied, nil
}
