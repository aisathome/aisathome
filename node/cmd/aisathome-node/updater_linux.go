// SPDX-License-Identifier: Apache-2.0
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aisathome/aisathome/node/manifest"
	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/node/updater"
)

// The Linux install (node/packaging/linux/install.sh). The updater runs as root from its systemd unit,
// aisathome-node-updater.service, which install.sh writes.
const (
	linuxOpt        = "/opt/aisathome-node"
	linuxUpdaterDir = "/var/lib/aisathome-node-updater"
	linuxAgentDir   = "/var/lib/aisathome-node"
	linuxConfig     = "/etc/aisathome-node/node.json"
	linuxRollback   = "/usr/local/sbin/aisathome-node-rollback"
)

// installLog is the installer's output when the updater runs it, in the updater's folder.
const installLog = "install.log"

func updaterLocations() (updaterPaths, error) {
	return updaterPaths{State: linuxUpdaterDir, Agent: linuxAgentDir, Config: linuxConfig}, nil
}

func updaterMayChange() error {
	if os.Geteuid() != 0 {
		return errors.New("run it as root (sudo)")
	}
	return nil
}

// restartUpdater restarts the updater's unit (it then checks at once).
func restartUpdater() error {
	if out, err := exec.Command("systemctl", "restart", "aisathome-node-updater.service").CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl restart aisathome-node-updater: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func runUpdaterService(p updaterPaths, stderr io.Writer) int {
	log := slog.New(slog.NewTextHandler(stderr, nil)) // the journal
	if os.Geteuid() != 0 {
		log.Error("the updater runs as root (from aisathome-node-updater.service)")
		return 1
	}
	if err := os.MkdirAll(p.State, 0o700); err != nil {
		log.Error("updater folder", "err", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	plat := &linuxPlatform{opt: linuxOpt, state: p.State, family: func() string { return modelFamilyOf(p.Config) },
		engineFamily: func() string { return engineFamilyOf(p.Config) }}
	u := newUpdater(p, plat, linuxEnabled, log)
	if err := u.Run(ctx, true); errors.Is(err, updater.ErrRestart) {
		// The unit restarts the updater (Restart=always) from the release now installed.
		log.Info("the installed release changed: restarting the updater from it")
	}
	return 0
}

// linuxEnabled: the updater's Linux reasons to be off.
func linuxEnabled() (bool, string) {
	if runtime.GOARCH != "amd64" {
		return false, "releases have no " + runtime.GOARCH + " bundle"
	}
	if inContainer() {
		return false, "in a container: update its image instead"
	}
	if fi, err := os.Lstat(filepath.Join(linuxOpt, "current")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return false, "not installed by the release installer (no " + linuxOpt + "/current)"
	}
	// An update starts the node: one its volunteer stopped is not updated until it runs again.
	if exec.Command("systemctl", "is-active", "--quiet", "aisathome-node").Run() != nil {
		return false, nodeStopped
	}
	return true, ""
}

// inContainer: a Docker or Podman container, or one systemd knows of (systemd-nspawn, LXC).
func inContainer() bool {
	for _, f := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(f); err == nil {
			return true
		}
	}
	b, err := os.ReadFile("/run/systemd/container")
	return err == nil && strings.TrimSpace(string(b)) != ""
}

// linuxPlatform is the updater's Platform on Linux.
type linuxPlatform struct {
	opt   string // /opt/aisathome-node
	state string // the updater's folder
	// run runs a command and returns its error (tests replace it).
	run func(name string, args ...string) error
	// family reads the node's model family setting ("" = the default family; nil: always "").
	family func() string
	// engineFamily reads node.json's engine.model_family, which install.sh does not keep (nil: none).
	engineFamily func() string
}

func (p *linuxPlatform) Name() string { return "linux-amd64" }

// buildInfo reads the installed release's BUILD-INFO (key=value lines).
func (p *linuxPlatform) buildInfo() (map[string]string, error) {
	f, err := os.Open(filepath.Join(p.opt, "BUILD-INFO"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(io.LimitReader(f, 64<<10))
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			out[k] = v
		}
	}
	return out, sc.Err()
}

func (p *linuxPlatform) Installed() (string, error) {
	bi, err := p.buildInfo()
	if err != nil {
		return "", err
	}
	v := bi["aisathome_version"]
	if v == "" {
		return "", errors.New("BUILD-INFO names no aisathome_version")
	}
	return v, nil
}

// oldCaps is the older NVIDIA generations' bundle (scripts/build-release.sh checks its BUILD-INFO so).
var oldCaps = regexp.MustCompile(`^(.* )?(7\.[0-9]|8\.0)( |$)`)

const linuxBundle = "aisathome-node-bundle-linux-amd64"

// Asset is the bundle of the installed kind: the node's model family's (a family other than qwen has
// bundles of its own, linuxBundle-<family>), and of those the one for the older generations when the
// installed engine was built for them, else the main one. Its install.sh checks the card again before
// it changes anything, and keeps the family (the file it records it in).
func (p *linuxPlatform) Asset(m manifest.Manifest, sums map[string]string) (manifest.File, error) {
	bi, err := p.buildInfo()
	if err != nil {
		return manifest.File{}, err
	}
	if p.engineFamily != nil {
		if f := p.engineFamily(); f != "" {
			return manifest.File{}, fmt.Errorf("node.json sets engine.model_family (%s), which the installer does not keep (it keeps install.sh --family): update by hand", f)
		}
	}
	name := linuxBundle
	if p.family != nil {
		switch f := p.family(); f {
		case "", string(setup.FamilyQwen):
		case string(setup.FamilyMuse):
			name += "-" + f
		default:
			return manifest.File{}, fmt.Errorf("no bundle for the model family %q", f)
		}
	}
	if oldCaps.MatchString(bi["compute_caps"]) {
		name += "-cuda-old"
	}
	name += ".tar.xz"
	sum, ok := sums[name]
	if !ok {
		return manifest.File{}, fmt.Errorf("the release has no %s", name)
	}
	f := manifest.File{Name: name, SHA256: sum}
	if mf := m.Files[p.Name()]; mf.Name == name {
		if !strings.EqualFold(mf.SHA256, sum) {
			return manifest.File{}, fmt.Errorf("%s: SHA256SUMS and the manifest disagree", name)
		}
		f.Size = mf.Size
	}
	return f, nil
}

func (p *linuxPlatform) runCmd(name string, args ...string) error {
	if p.run != nil {
		return p.run(name, args...)
	}
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(lastLines(string(out), 5)))
	}
	return nil
}

func lastLines(s string, n int) string {
	l := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, "\n")
}

// detached runs a program as a transient systemd service and waits for it: install.sh restarts the
// node's units, and must not end with this updater (which it does not restart: AISATHOME_UPDATER).
// Its output goes to installLog.
func (p *linuxPlatform) detached(prog string, args ...string) error {
	log := filepath.Join(p.state, installLog)
	a := []string{"--unit", "aisathome-node-update-" + strconv.FormatInt(time.Now().Unix(), 10), "--collect", "--wait", "--quiet",
		"--service-type=exec", "-p", "StandardOutput=append:" + log, "-p", "StandardError=append:" + log,
		"--setenv=" + updaterEnv + "=1", prog}
	return p.runCmd("systemd-run", append(a, args...)...)
}

// Apply unpacks the bundle (checked against the signed manifest) and runs its install.sh as an update:
// it keeps the node's token and settings, checks the card, runs the speed test and switches the release.
func (p *linuxPlatform) Apply(_ context.Context, file string, m manifest.Manifest) error {
	stage := filepath.Join(p.state, "stage")
	if err := os.RemoveAll(stage); err != nil {
		return err
	}
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return err
	}
	if err := p.runCmd("tar", "-xJf", file, "-C", stage, "--no-same-owner"); err != nil {
		return err
	}
	dir := filepath.Join(stage, strings.TrimSuffix(filepath.Base(file), ".tar.xz"))
	install := filepath.Join(dir, "install.sh")
	if fi, err := os.Lstat(install); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s has no install.sh", filepath.Base(file))
	}
	p.note("installing " + m.Version)
	err := p.detached(install, "--keep-token")
	os.RemoveAll(stage)
	return err
}

// Rollback runs aisathome-node-rollback: the previous release's own install.sh.
func (p *linuxPlatform) Rollback(context.Context) error {
	p.note("rolling back")
	return p.detached(linuxRollback)
}

// note marks the installer's log, which keeps the output of each run (the older half is dropped past
// 1 MiB).
func (p *linuxPlatform) note(what string) {
	path := filepath.Join(p.state, installLog)
	if fi, err := os.Stat(path); err == nil && fi.Size() > 1<<20 {
		os.Rename(path, path+".old")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	fmt.Fprintf(f, "\n==== %s: updater: %s\n", time.Now().UTC().Format(time.RFC3339), what)
	f.Close()
}

// installerKeepsFamily: install.sh writes a new node.json on an update, but keeps the family the node
// chose in familyFile beside it, and the updater takes that family's bundle (Asset).
const installerKeepsFamily = true
