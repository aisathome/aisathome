// Package rollback finds the Windows node's previous installer, the one a rollback runs again.
//
// The installer (node/packaging/windows/aisathome-node.iss, KeepInstaller) keeps a copy of itself in the
// program folder's installers\ (Program Files: only administrators may write there), with two names in it:
// current.txt, the installer of the release that runs, and previous.txt, the last one before it whose install
// ended with the service set up and started (it has a <name>.ok beside it). Only those two installers are
// kept. The installer gives the folder to administrators alone (icacls), and Previous runs only what they
// alone can have written (AdminOnly), since a rollback runs it as administrator. A rollback runs the previous
// installer silently; once it has run, it is current and the one rolled away from is previous, so a second
// rollback goes forward again.
//
// SPDX-License-Identifier: Apache-2.0
package rollback

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Folder is the installers' folder in the program folder.
const Folder = "installers"

// installerName is a kept installer's file name.
var installerName = regexp.MustCompile(`^AIsAtHome-node-setup-[A-Za-z0-9._+-]{1,64}\.exe$`)

// ErrNoPrevious: there is no installer to roll back to (a first install, or one from before rollbacks).
var ErrNoPrevious = errors.New("no previous release to roll back to")

// readName reads one of the folder's name files: "" when it is missing.
func readName(dir, file string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, file))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(string(b))
	if name != "" && !installerName.MatchString(name) {
		return "", fmt.Errorf("%s names %q, not an installer", file, name)
	}
	return name, nil
}

// LogName is the rollback installer's log in the installers' folder.
const LogName = "rollback-setup.log"

// Previous is the path of the installer to roll back to, in dir (the installers' folder).
func Previous(dir string) (string, error) {
	if err := AdminOnly(dir); err != nil {
		return "", fmt.Errorf("the installers' folder is not safe to run from: %w", err)
	}
	prev, err := readName(dir, "previous.txt")
	if err != nil {
		return "", err
	}
	cur, err := readName(dir, "current.txt")
	if err != nil {
		return "", err
	}
	if prev == "" || strings.EqualFold(prev, cur) {
		return "", ErrNoPrevious
	}
	p := filepath.Join(dir, prev)
	if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return "", fmt.Errorf("%w: %s is missing", ErrNoPrevious, prev)
	}
	if err := AdminOnly(p); err != nil {
		return "", fmt.Errorf("the previous installer is not safe to run: %w", err)
	}
	return p, nil
}

// SilentArgs are the installer's arguments for an unattended install that writes its log to logFile.
func SilentArgs(logFile string) []string {
	return []string{"/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/LOG=" + logFile}
}
