// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aisathome/aisathome/internal/atomicfile"
	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/node/release"
	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/node/updater"
)

const updaterUsage = `usage: aisathome-node updater on|off|now [<tag>]|status
  on, off   turn automatic updates on or off (as root, or as administrator on Windows); on is the default
  now       install the latest release now, without the random wait (also one whose update failed);
            with a tag, that release (a pre-release too), checked against the release key all the same
  status    what the updater last did and plans to do
(aisathome-node updater run is the updater itself, started by its service)
`

// updaterPaths are where the updater keeps its things (updater_linux.go, updater_windows.go).
type updaterPaths struct {
	State  string // the updater's own folder: root or administrators only
	Agent  string // the agent's data folder (the files shared with it)
	Config string // node.json (the gateway the updater asks)
}

// settingFile is the updater's settings in its own folder, key=value lines: "auto_update=off" turns
// automatic updates off (anything else, or no file, is on), and "min_tps=<n>" raises the new release's
// speed test bar above the network's (to test a rollback; it never lowers it). Not in node.json, which the
// node's setup and installers rewrite: a choice to turn updates off survives them.
const settingFile = "auto-update.conf"

// updaterEnv=1 marks an installer the updater started (Linux install.sh: no restart of the updater from
// inside it; Windows: Setup keeps the tray user's password grant).
const updaterEnv = "AISATHOME_UPDATER"

// nowFile asks the updater for the update now (aisathome-node updater now); it removes it.
const nowFile = "update-now"

// settings reads settingFile.
func settings(stateDir string) map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(filepath.Join(stateDir, settingFile))
	if err != nil {
		return out
	}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && !strings.HasPrefix(strings.TrimSpace(k), "#") {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

// autoUpdate reads the setting: true unless turned off.
func autoUpdate(stateDir string) bool { return settings(stateDir)["auto_update"] != "off" }

// minTPS is the raised speed test bar, 0 when not set.
func minTPS(stateDir string) float64 {
	v, err := strconv.ParseFloat(settings(stateDir)["min_tps"], 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

// setAutoUpdate writes auto_update, keeping the file's other settings.
func setAutoUpdate(stateDir string, on bool) error {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	set := settings(stateDir)
	set["auto_update"] = map[bool]string{true: "on", false: "off"}[on]
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	b := []byte("# aisathome-node updater on|off; min_tps=<n> raises the speed test's bar (a rollback test)\n")
	for _, k := range keys {
		b = append(b, k+"="+set[k]+"\n"...)
	}
	return atomicfile.Write(filepath.Join(stateDir, settingFile), b, 0o600)
}

// runUpdater runs `aisathome-node updater ...`.
func runUpdater(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || len(args) > 2 || (len(args) == 2 && (args[0] != "now" || !release.ValidTag(args[1]))) {
		fmt.Fprint(stderr, updaterUsage)
		return 2
	}
	p, err := updaterLocations()
	if err != nil {
		fmt.Fprintln(stderr, "aisathome-node updater:", err)
		return 1
	}
	switch args[0] {
	case "run":
		return runUpdaterService(p, stderr)
	case "on", "off":
		if err := updaterMayChange(); err != nil {
			fmt.Fprintln(stderr, "aisathome-node updater:", err)
			return 1
		}
		if err := setAutoUpdate(p.State, args[0] == "on"); err != nil {
			fmt.Fprintln(stderr, "aisathome-node updater:", err)
			return 1
		}
		if args[0] == "on" {
			fmt.Fprintln(stdout, "Automatic updates are on: the node installs new releases by itself (checked against the release key) and rolls back one that does not work.")
		} else {
			fmt.Fprintln(stdout, "Automatic updates are off: update by hand (the local page says when a new release is out). `aisathome-node updater on` turns them on again.")
		}
		fmt.Fprintln(stdout, "The updater reads the setting at its next check (within a few hours); restarting its service applies it now.")
		return 0
	case "now":
		if err := updaterMayChange(); err != nil {
			fmt.Fprintln(stderr, "aisathome-node updater:", err)
			return 1
		}
		if !autoUpdate(p.State) {
			fmt.Fprintln(stderr, "aisathome-node updater: automatic updates are off (aisathome-node updater on)")
			return 1
		}
		err := os.MkdirAll(p.State, 0o700)
		if err == nil {
			err = atomicfile.Write(filepath.Join(p.State, nowFile), []byte(strings.Join(args[1:], "")+"\n"), 0o600)
		}
		if err == nil {
			err = restartUpdater()
		}
		if err != nil {
			fmt.Fprintln(stderr, "aisathome-node updater:", err)
			return 1
		}
		fmt.Fprintln(stdout, "The updater checks now and installs a newer release at once; `aisathome-node updater status` follows it.")
		return 0
	case "status":
		s, err := updater.ReadStatus(p.Agent)
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintln(stdout, "The updater has not run yet.")
			return 0
		}
		if err != nil {
			fmt.Fprintln(stderr, "aisathome-node updater:", err)
			return 1
		}
		fmt.Fprint(stdout, statusText(s))
		return 0
	}
	fmt.Fprint(stderr, updaterUsage)
	return 2
}

// statusText is the updater's status for a terminal.
func statusText(s updater.Status) string {
	var b strings.Builder
	at := func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }
	if s.Enabled {
		fmt.Fprintf(&b, "Automatic updates: on. Installed: %s.\n", s.Installed)
	} else {
		fmt.Fprintf(&b, "Automatic updates: off (%s). Installed: %s.\n", s.Off, s.Installed)
	}
	if s.LastCheck != nil {
		fmt.Fprintf(&b, "Last check: %s, latest release %s.\n", at(*s.LastCheck), s.Latest)
	}
	if s.Busy != "" {
		fmt.Fprintf(&b, "Now: %s.\n", s.Busy)
	}
	if s.Scheduled != nil {
		fmt.Fprintf(&b, "Installs %s at about %s.\n", s.Scheduled.Version, at(s.Scheduled.At))
	}
	if s.Waiting != "" {
		fmt.Fprintf(&b, "Not installed on its own: %s.\n", s.Waiting)
	}
	if s.Last != nil {
		res := "worked"
		if !s.Last.OK {
			res = "failed"
		}
		fmt.Fprintf(&b, "Last update, %s to %s at %s: %s (%s).\n", s.Last.From, s.Last.To, at(s.Last.At), res, s.Last.Text)
	}
	return b.String()
}

// gatewayOf reads the gateway URL from node.json at path ("" when there is none).
func gatewayOf(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var c struct {
		GatewayURL string `json:"gateway_url"`
	}
	if json.Unmarshal(b, &c) != nil {
		return ""
	}
	return c.GatewayURL
}

// nodeStopped: the updater's reason to wait while the node does not run (an install starts it).
const nodeStopped = "the node is stopped; updates wait until it runs again"

// modelFamilyOf is node.json's engine.model_family, else the family the Linux installer records beside
// node.json (familyFile; its node.json has no "engine"): "" = the default family; unreadable: "".
func modelFamilyOf(path string) string {
	if f := engineFamilyOf(path); f != "" {
		return f
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(path), familyFile))
	if err != nil || len(b) > 64 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(string(b)))
}

// familyFile is where install.sh keeps the model family a node chose (--family), beside node.json.
const familyFile = "model-family"

// engineFamilyOf is node.json's engine.model_family ("" when it names none or cannot be read).
func engineFamilyOf(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var c struct {
		Engine struct {
			ModelFamily string `json:"model_family"`
		} `json:"engine"`
	}
	if json.Unmarshal(b, &c) != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(c.Engine.ModelFamily))
}

// updaterModels is the updater's model policy: this release's tier table, the node's family setting,
// and whether this machine can take a tier of another family (when the default family moves).
func updaterModels(p updaterPaths) *updater.Models {
	local, err := updater.ParseTierTable(setup.TiersJSON())
	if err != nil {
		return nil // never: the embedded table is checked at start; Pins then decide alone
	}
	return &updater.Models{Local: local, Family: func() string { return modelFamilyOf(p.Config) }, KeepsFamily: installerKeepsFamily, Fits: func(tiers []updater.TableTier) error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		gpus, err := setup.ReadGPUs(ctx, setup.ExecSMI{})
		if err != nil {
			return fmt.Errorf("cannot read the card: %w", err)
		}
		c, err := setup.ChooseCard(gpus, nil)
		if err != nil {
			return err
		}
		dir := filepath.Join(p.Agent, "models")
		if _, err := os.Stat(dir); err != nil {
			dir = p.Agent
		}
		return tierFits(tiers, c.TotalMiB, func() (uint64, error) { return setup.DiskFree(dir) })
	}}
}

// downloadReserve is the disk space a model download keeps free: install.sh's reserve (4 GiB), the
// larger of the installers' (setup.DownloadOptions.Reserve is 2 GiB).
const downloadReserve = 4 << 30

// tierFits says whether a card with totalMiB reaches one of tiers (the largest it reaches is the one an
// install takes) and the disk holds that tier's files beside the installed ones: nil, or why not.
func tierFits(tiers []updater.TableTier, totalMiB int, free func() (uint64, error)) error {
	var pick *updater.TableTier
	for i := range tiers {
		if tiers[i].MinTotalMiB <= totalMiB && (pick == nil || tiers[i].MinTotalMiB > pick.MinTotalMiB) {
			pick = &tiers[i]
		}
	}
	if pick == nil {
		least := 0
		for _, t := range tiers {
			if least == 0 || t.MinTotalMiB < least {
				least = t.MinTotalMiB
			}
		}
		return fmt.Errorf("the card has %d MiB, the smallest tier needs %d", totalMiB, least)
	}
	var need int64 = downloadReserve
	for _, f := range pick.Files {
		need += f.Size
	}
	have, err := free()
	if err != nil {
		return fmt.Errorf("cannot read the free disk space: %w", err)
	}
	if have < uint64(need) {
		return fmt.Errorf("tier %s needs %.1f GB of free disk, %.1f GB free", pick.Name, float64(need)/1e9, float64(have)/1e9)
	}
	return nil
}

// tierPins are this release's model pins by tier of the node's family (fam; "" or one this release does
// not know: the default family's): the updater installs on its own only a release that pins the same
// models. They decide only for a release without a tier table.
func tierPins(fam string) map[string]string {
	f, err := setup.NormFamily(fam)
	if err != nil {
		f = setup.FamilyQwen
	}
	m := map[string]string{}
	for _, t := range setup.FamilyTiers(f) {
		m[t.Name] = t.Model.SHA256
	}
	return m
}

// newUpdater is the updater for a platform; enabled adds the platform's own reasons to be off.
func newUpdater(p updaterPaths, plat updater.Platform, enabled func() (bool, string), log *slog.Logger) *updater.Updater {
	return updater.New(updater.Options{
		Platform: plat,
		Source:   release.Gateway{GatewayURL: func() string { return gatewayOf(p.Config) }, UserAgent: "aisathome-node-updater/" + node.Version},
		Fetch:    updater.HTTPFetch("aisathome-node-updater/" + node.Version),
		StateDir: p.State,
		AgentDir: p.Agent,
		Pins:     tierPins(modelFamilyOf(p.Config)),
		Models:   updaterModels(p),
		Log:      log,
		MinTPS:   minTPS(p.State),
		Urgent: func() (bool, string) {
			f := filepath.Join(p.State, nowFile)
			b, err := os.ReadFile(f)
			if err != nil || os.Remove(f) != nil {
				return false, ""
			}
			if tag := strings.TrimSpace(string(b)); release.ValidTag(tag) {
				return true, tag
			}
			return true, ""
		},
		Enabled: func() (bool, string) {
			if !autoUpdate(p.State) {
				return false, "turned off: aisathome-node updater on turns them on"
			}
			if _, ok := release.Compare(node.Version, node.Version); !ok {
				return false, "a development build (" + node.Version + ") is never updated on its own"
			}
			return enabled()
		},
	})
}

// updaterOn reports whether the updater last said it is on (the agent: whether to announce
// protocol.FeatureAutoUpdate).
func updaterOn(agentDir string) bool {
	s, err := updater.ReadStatus(agentDir)
	return err == nil && s.Enabled
}
