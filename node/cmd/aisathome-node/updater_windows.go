// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/node/manifest"
	"github.com/aisathome/aisathome/node/rollback"
)

// updaterFolder is the updater's folder in the program folder (Program Files): its state, downloads and
// log, for SYSTEM and the administrators only (prepareUpdaterDir).
const updaterFolder = "updates"

func updaterLocations() (updaterPaths, error) {
	exe, err := os.Executable()
	if err != nil {
		return updaterPaths{}, err
	}
	layout := node.WindowsLayout(os.Getenv)
	return updaterPaths{State: filepath.Join(filepath.Dir(exe), updaterFolder), Agent: filepath.Dir(layout.Config), Config: layout.Config}, nil
}

func updaterMayChange() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("run it as administrator")
	}
	return nil
}

// restartUpdater restarts the updater's service (it then checks at once).
func restartUpdater() error {
	m, err := connectSCM()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(node.UpdaterServiceName)
	if err != nil {
		return fmt.Errorf("the updater's service: %w", err)
	}
	defer s.Close()
	if err := stopService(s, io.Discard); err != nil {
		return err
	}
	// stopService disabled it (an install's habit): automatic again, then started.
	if err := windows.ChangeServiceConfig(s.Handle, windows.SERVICE_NO_CHANGE, windows.SERVICE_AUTO_START,
		windows.SERVICE_NO_CHANGE, nil, nil, nil, nil, nil, nil, nil); err != nil {
		return fmt.Errorf("enabling the updater's service: %w", err)
	}
	return startService(s, io.Discard)
}

// runUpdaterService runs the updater as the Windows service the installer registers (`service install`).
func runUpdaterService(p updaterPaths, stderr io.Writer) int {
	asService, err := runningAsService()
	if err != nil || !asService {
		fmt.Fprintln(stderr, "aisathome-node updater run: only its service runs it (aisathome-node-updater)")
		return 1
	}
	return runService(func(ctx context.Context) int {
		if err := rollback.AdminOnly(p.State); err != nil {
			return 1 // not the folder the installer made: nothing runs from it
		}
		if exe, err := os.Executable(); err != nil || updaterTrusted(exe) != nil {
			return 1 // a program others could have replaced does not run as LocalSystem
		}
		w, err := openLog(filepath.Join(p.State, "updater.log"), maxLogBytes)
		if err != nil {
			return 1
		}
		defer w.Close()
		log := slog.New(slog.NewTextHandler(w, nil))
		exe, err := os.Executable()
		if err != nil {
			log.Error("cannot find the program", "err", err)
			return 1
		}
		plat := &windowsPlatform{app: filepath.Dir(exe), state: p.State, log: log}
		u := newUpdater(p, plat, nodeServiceRunning, log)
		// The installer stops this service and starts it again after an install: it never restarts itself.
		_ = u.Run(ctx, false)
		return 0
	})
}

// nodeServiceRunning: the installer starts the node's service, so one its volunteer stopped is not
// updated until it runs again.
func nodeServiceRunning() (bool, string) {
	m, err := mgr.Connect()
	if err != nil {
		return false, "cannot ask the Service Control Manager: " + err.Error()
	}
	defer m.Disconnect()
	s, err := m.OpenService(node.ServiceName)
	if err != nil {
		return false, "the node's service: " + err.Error()
	}
	defer s.Close()
	st, err := s.Query()
	if err != nil || st.State != svc.Running {
		return false, nodeStopped
	}
	return true, ""
}

// windowsPlatform is the updater's Platform on Windows.
type windowsPlatform struct {
	app   string // the program folder
	state string // the updater's folder
	log   *slog.Logger
}

func (p *windowsPlatform) Name() string { return "windows-amd64" }

// Installed asks the installed program for its version (after an install, this process may be the old one).
func (p *windowsPlatform) Installed() (string, error) {
	out, err := exec.Command(filepath.Join(p.app, "aisathome-node.exe"), "-version").Output()
	if err != nil {
		return "", fmt.Errorf("aisathome-node -version: %w", err)
	}
	f := strings.Fields(string(out))
	if len(f) != 2 || f[0] != "aisathome-node" {
		return "", fmt.Errorf("aisathome-node -version said %q", strings.TrimSpace(string(out)))
	}
	return f[1], nil
}

func (p *windowsPlatform) Asset(m manifest.Manifest, sums map[string]string) (manifest.File, error) {
	f, ok := m.Files[p.Name()]
	if !ok {
		return manifest.File{}, errors.New("the release has no Windows installer")
	}
	if !strings.EqualFold(sums[f.Name], f.SHA256) {
		return manifest.File{}, fmt.Errorf("%s: SHA256SUMS and the manifest disagree", f.Name)
	}
	return f, nil
}

// runSetup runs an installer silently, from a file only administrators can have written, and waits for
// it unless ctx ends first (the installer stops this service: it runs on, detached, and the next updater
// finishes the update).
func (p *windowsPlatform) runSetup(ctx context.Context, setup, logName string) error {
	if err := rollback.AdminOnly(setup); err != nil {
		return fmt.Errorf("not running the installer: %w", err)
	}
	cmd := exec.Command(setup, rollback.SilentArgs(filepath.Join(p.state, logName))...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
	// Setup's "service install" (as LocalSystem here) keeps the tray user's grant: updaterEnv.
	cmd.Env = append(os.Environ(), updaterEnv+"=1")
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("%s: %w (its log: %s)", filepath.Base(setup), err, logName)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Apply runs the release's installer, which stops both services, installs and starts them again.
func (p *windowsPlatform) Apply(ctx context.Context, file string, _ manifest.Manifest) error {
	return p.runSetup(ctx, file, "update-setup.log")
}

// Rollback runs the previous release's kept installer (package rollback), as `aisathome-node rollback`.
func (p *windowsPlatform) Rollback(ctx context.Context) error {
	setup, err := rollback.Previous(filepath.Join(p.app, rollback.Folder))
	if err != nil {
		return err
	}
	return p.runSetup(ctx, setup, "rollback-setup.log")
}

// installerKeepsFamily: the installer keeps node.json.
const installerKeepsFamily = true
