// Package updater updates a standalone node (Linux or Windows, installed by the release's own
// installer; never a BOINC pilot or a container) to the latest release on its own, and rolls it back
// when the new release does not work.
//
// One loop (Updater.Step), the same on both systems; what differs (which file to download, how to
// install it, how to roll back) is a Platform:
//
//  1. Check: ask the node's gateway which release is the latest (release.Gateway, the endpoint the
//     local page's notice already reads). Newer than the installed one: fetch its MANIFEST,
//     MANIFEST.sig and SHA256SUMS from the release, and go on only when the manifest is signed by a
//     release key (manifest.Open), has not expired, is newer than the installed release, has no flag
//     this program does not know and pins the same models as this release (a new model is a manual
//     update), and SHA256SUMS is the one it names.
//  2. Wait: each node installs at a random time within Spread after it first saw the release, kept
//     across restarts, so that the network does not lose all its nodes at once.
//  3. Download the platform's file and check its SHA-256 and size against the signed manifest.
//  4. Hold: ask the agent to take no new requests (HoldFile) and wait until those in flight have
//     finished (AgentFile), at most HoldWait.
//  5. Apply: run the release's own installer (Platform.Apply), which keeps the node's settings.
//  6. Health: the new agent runs the speed test on its engine (VerifyFile) and must be connected to its
//     gateway within HealthWait. If not, roll back to the previous release (Platform.Rollback) and do
//     not install this release on its own again.
//
// Steps 5 and 6 may span processes: the installer replaces the updater itself (Windows stops it; the
// Linux unit restarts it), so the update in progress is kept in the state file (pending) and finished
// by whichever updater runs next. The state lives in a folder only root or the administrators can
// write (Options.StateDir); the files shared with the agent are in the agent's folder (files.go).
//
// SPDX-License-Identifier: Apache-2.0
package updater

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aisathome/aisathome/node/manifest"
	"github.com/aisathome/aisathome/node/release"
)

// Platform is what differs between the systems.
type Platform interface {
	// Name is the manifest's platform, "linux-amd64" or "windows-amd64".
	Name() string
	// Installed is the release installed now, read from disk (not this program's version: after an
	// install the program running may be the old one).
	Installed() (string, error)
	// Asset is the file to download for this machine, from the signed manifest and the release's
	// SHA256SUMS (already checked against it). A Size of 0 is unknown (capped by MaxAsset).
	Asset(m manifest.Manifest, sums map[string]string) (manifest.File, error)
	// Apply installs the downloaded file (the release's installer) over the installed release and
	// returns when the installer has ended. It may never return: on Windows the installer stops the
	// updater's service, and the next updater finishes the update.
	Apply(ctx context.Context, file string, m manifest.Manifest) error
	// Rollback installs the previous release again, like Apply.
	Rollback(ctx context.Context) error
}

// Fetcher downloads a release file: GET url into w, at most limit bytes (more is an error).
type Fetcher func(ctx context.Context, url string, w io.Writer, limit int64) error

// Options configure an Updater.
type Options struct {
	Platform Platform
	Source   release.Source // the latest release (release.Gateway)
	Fetch    Fetcher
	// BaseURL is where a release's files are: BaseURL/<tag>/<file>.
	BaseURL string
	// StateDir is the updater's own folder (state, downloads): root or administrators only.
	StateDir string
	// AgentDir is the agent's data folder: the files shared with it (files.go).
	AgentDir string
	// Enabled says whether the updater may install anything, and if not why (the setting, a container).
	Enabled func() (bool, string)
	// Pins are this release's model pins by tier (setup.Tiers): a release that pins others is a
	// manual update. For a release without a tier table (TierTableFile); Models decides for the others.
	Pins map[string]string
	// Models, when set, decides with the release's tier table: the node's own family's models, or a
	// move of the default family that this node can take (Models.Fits).
	Models *Models
	// MinTPS is passed to the new agent's speed test (Verify.MinTPS); 0 = the agent's own bar.
	MinTPS float64
	// Urgent reports, once, that a person asked for the update now (aisathome-node updater now): no random
	// wait, and a release whose update failed is tried again. A tag names the release to install in place
	// of the gateway's latest (a pre-release, for a test); its manifest is checked all the same.
	Urgent func() (bool, string)
	// Open checks a MANIFEST and its signature (default manifest.Open, the built-in release keys).
	Open func(msg, sig []byte) (manifest.Manifest, error)
	Log  *slog.Logger

	CheckEvery time.Duration // between checks (default 6 h)
	Retry      time.Duration // after a failed check (default 30 min)
	Spread     time.Duration // the random wait before an install (default 4 h)
	HoldWait   time.Duration // the most to wait for requests in flight (default 15 min)
	HealthWait time.Duration // for the new release's speed test and connection (default 30 min)
	MoveWait   time.Duration // HealthWait for an update to another model family (default 3 h)

	Now  func() time.Time
	Rand func(time.Duration) time.Duration // uniform in [0, d)
	Poll time.Duration                     // between reads of the agent's answer (default 5 s)
}

// Defaults.
const (
	DefaultCheckEvery = 6 * time.Hour
	DefaultRetry      = 30 * time.Minute
	DefaultSpread     = 4 * time.Hour
	DefaultHoldWait   = 15 * time.Minute
	DefaultHealthWait = 30 * time.Minute
	// DefaultMoveWait: the new family's files may still be downloading when the new agent starts.
	DefaultMoveWait = 3 * time.Hour
	// noAgentWait: with no answer from the agent this long after the hold, it is not running (or is too
	// old to know the hold): nothing to wait for.
	noAgentWait = 2 * time.Minute
	// MaxAsset caps a download whose size the manifest does not give.
	MaxAsset = 4 << 30
)

// Release URL of the project's releases: BaseURL/<tag>/<file>.
const ReleaseDownloads = release.ReleasesURL + "/download"

// Updater is the update loop.
type Updater struct {
	o Options
}

// New returns an Updater; zero durations take the defaults.
func New(o Options) *Updater {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&o.CheckEvery, DefaultCheckEvery)
	def(&o.Retry, DefaultRetry)
	def(&o.Spread, DefaultSpread)
	def(&o.HoldWait, DefaultHoldWait)
	def(&o.HealthWait, DefaultHealthWait)
	def(&o.MoveWait, DefaultMoveWait)
	def(&o.Poll, 5*time.Second)
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Rand == nil {
		o.Rand = func(d time.Duration) time.Duration { return time.Duration(rand.Int64N(int64(d))) }
	}
	if o.BaseURL == "" {
		o.BaseURL = ReleaseDownloads
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Open == nil {
		o.Open = manifest.Open
	}
	return &Updater{o: o}
}

// state is the updater's state file.
type state struct {
	// Target is the newer release seen, installed at ApplyAt.
	Target  string    `json:"target,omitempty"`
	ApplyAt time.Time `json:"apply_at,omitzero"`
	// Pending is an update in progress (steps 5 and 6).
	Pending *pending `json:"pending,omitempty"`
	// Failed are releases whose update failed: never installed on their own again.
	Failed map[string]string `json:"failed,omitempty"`
	Last   *Result           `json:"last,omitempty"`
	// LastCheck, Latest and Waiting are the last check's, for the page.
	LastCheck time.Time `json:"last_check,omitzero"`
	Latest    string    `json:"latest,omitempty"`
	Waiting   string    `json:"waiting,omitempty"`
}

type pending struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Phase: "applying" (the installer runs or ran) or "rolling-back".
	Phase   string    `json:"phase"`
	Started time.Time `json:"started"`
	// HealthSince is when the health check began; HealthWait counts from it, across restarts.
	HealthSince time.Time `json:"health_since,omitzero"`
	Reason      string    `json:"reason,omitempty"` // why it is rolled back
	// InstallerErr: the installer ended with this error (seen by the updater that ran it).
	InstallerErr string `json:"installer_err,omitempty"`
	// Move: the release moves the node to another model family (MoveWait, not HealthWait).
	Move bool `json:"move,omitempty"`
}

// healthWait is how long the health check of p may take.
func (u *Updater) healthWait(p *pending) time.Duration {
	if p != nil && p.Move {
		return max(u.o.HealthWait, u.o.MoveWait)
	}
	return u.o.HealthWait
}

const (
	phaseApplying    = "applying"
	phaseRollingBack = "rolling-back"
)

func (u *Updater) statePath() string { return filepath.Join(u.o.StateDir, "state.json") }

func (u *Updater) load() (*state, error) {
	st := &state{}
	if err := readJSON(u.statePath(), st); err != nil && !errors.Is(err, os.ErrNotExist) {
		// A broken state file is not a reason to stop updating; an update in progress is then lost,
		// and the installed release is whatever the installers left.
		u.o.Log.Warn("updater state unreadable; starting afresh", "err", err)
		return &state{}, nil
	}
	return st, nil
}

func (u *Updater) save(st *state) error { return writeJSON(u.statePath(), st, 0o600) }

// publish writes the page's status file (readable by the agent).
func (u *Updater) publish(st *state, enabled bool, off, busy string) {
	installed, _ := u.o.Platform.Installed()
	s := Status{Enabled: enabled, Off: off, Installed: installed, Latest: st.Latest, Waiting: st.Waiting, Busy: busy, Last: st.Last}
	if !st.LastCheck.IsZero() {
		t := st.LastCheck
		s.LastCheck = &t
	}
	if st.Target != "" && enabled {
		s.Scheduled = &Scheduled{Version: st.Target, At: st.ApplyAt}
	}
	if err := writeJSON(filepath.Join(u.o.AgentDir, StatusFile), s, 0o644); err != nil {
		u.o.Log.Warn("cannot write the update status for the local page", "err", err)
	}
}

// Step does what is due now and returns how long to wait before the next Step. restart: the
// installed release changed and this program should exit so that its service manager starts the
// installed one (Run returns ErrRestart).
func (u *Updater) Step(ctx context.Context) (wait time.Duration, restart bool) {
	st, _ := u.load()
	if st.Pending != nil {
		u.finish(ctx, st)
		return 0, true
	}
	enabled, off := true, ""
	if u.o.Enabled != nil {
		enabled, off = u.o.Enabled()
	}
	if !enabled {
		st.Target = ""
		u.publish(st, false, off, "")
		return u.o.CheckEvery, false
	}
	wait, applied := u.check(ctx, st)
	if applied {
		return 0, true
	}
	return wait, false
}

// ErrRestart: Run ends because the installed release changed (see Step).
var ErrRestart = errors.New("updater: the installed release changed; restart")

// Run steps until ctx ends (nil) or an update changed the installed release (ErrRestart).
// restartAfterChange false (Windows) keeps looping instead: there the installer restarts the service.
func (u *Updater) Run(ctx context.Context, restartAfterChange bool) error {
	for {
		wait, restart := u.Step(ctx)
		if restart && restartAfterChange {
			return ErrRestart
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-t.C:
		}
	}
}

// check is steps 1 to 5. applied: an install ran (and finished, Step 6 included).
func (u *Updater) check(ctx context.Context, st *state) (time.Duration, bool) {
	now := u.o.Now()
	installed, err := u.o.Platform.Installed()
	if err != nil {
		st.Waiting = "cannot tell the installed release: " + err.Error()
		u.saveAndPublish(st, "")
		return u.o.Retry, false
	}
	urgent, tag := false, ""
	if u.o.Urgent != nil {
		urgent, tag = u.o.Urgent()
	}
	var rel release.Release
	if urgent && tag != "" {
		rel = release.Release{Version: tag}
	} else if rel, err = u.o.Source.Latest(ctx); err != nil {
		st.LastCheck = now
		u.o.Log.Info("update check: the latest release is not known", "err", err)
		u.saveAndPublish(st, "")
		return u.o.Retry, false
	}
	st.LastCheck = now
	st.Latest = rel.Version
	if !release.Newer(rel.Version, installed) {
		st.Target, st.Waiting = "", ""
		u.saveAndPublish(st, "")
		return u.o.CheckEvery, false
	}
	if urgent {
		delete(st.Failed, rel.Version)
	}
	if why, ok := st.Failed[rel.Version]; ok {
		st.Target = ""
		st.Waiting = fmt.Sprintf("the update to %s failed (%s) and was rolled back: update by hand", rel.Version, why)
		u.saveAndPublish(st, "")
		return u.o.CheckEvery, false
	}
	m, sums, move, err := u.manifest(ctx, rel.Version, installed)
	if err != nil && ctx.Err() != nil {
		// Stopped while fetching: not a reason to show, the next run checks again. The state is
		// saved all the same (an asked-for retry has cleared Failed above).
		u.o.Log.Info("update check stopped", "release", rel.Version, "err", err)
		u.saveAndPublish(st, "")
		return u.o.Retry, false
	}
	if err != nil {
		st.Target = ""
		st.Waiting = err.Error()
		u.o.Log.Info("update check: not installing on its own", "release", rel.Version, "why", err)
		u.saveAndPublish(st, "")
		return u.o.CheckEvery, false
	}
	asset, err := u.o.Platform.Asset(m, sums)
	if err != nil {
		st.Target = ""
		st.Waiting = rel.Version + ": " + err.Error()
		u.saveAndPublish(st, "")
		return u.o.CheckEvery, false
	}
	st.Waiting = ""
	switch {
	case urgent:
		st.Target, st.ApplyAt = m.Version, now
		u.o.Log.Info("a newer release: installing it now, as asked", "release", m.Version)
	case st.Target != m.Version:
		st.Target, st.ApplyAt = m.Version, now.Add(u.o.Rand(u.o.Spread))
		u.o.Log.Info("a newer release: installing it at a random time", "release", m.Version, "at", st.ApplyAt)
	}
	if now.Before(st.ApplyAt) {
		u.saveAndPublish(st, "")
		return min(st.ApplyAt.Sub(now), u.o.CheckEvery), false
	}
	if err := u.apply(ctx, st, installed, m, asset, urgent && tag != "", move); err != nil {
		// Nothing was installed (a download or the hold failed): try again at the next check.
		u.release()
		if ctx.Err() != nil {
			// Stopped (a restart or a shutdown), not failed: keep what the page showed.
			u.o.Log.Info("update stopped before it was installed", "release", m.Version, "err", err)
			u.saveAndPublish(st, "")
			return u.o.Retry, false
		}
		u.o.Log.Warn("update not applied", "release", m.Version, "err", err)
		st.Waiting = fmt.Sprintf("%s: %v (tried again later)", m.Version, err)
		u.saveAndPublish(st, "")
		return u.o.Retry, false
	}
	return 0, true
}

func (u *Updater) saveAndPublish(st *state, busy string) {
	if err := u.save(st); err != nil {
		u.o.Log.Warn("cannot save the updater state", "err", err)
	}
	u.publish(st, true, "", busy)
}

// manifest fetches and checks a release's MANIFEST (signed, unexpired, newer, flags and models known)
// and SHA256SUMS (the one the manifest names); sums are SHA256SUMS by file name. move: the release
// moves this node to another model family (models).
func (u *Updater) manifest(ctx context.Context, tag, installed string) (manifest.Manifest, map[string]string, bool, error) {
	var msg, sig, sumsB bytes.Buffer
	for _, f := range []struct {
		name  string
		w     *bytes.Buffer
		limit int64
	}{{"MANIFEST", &msg, 64 << 10}, {"MANIFEST.sig", &sig, 16 << 10}, {"SHA256SUMS", &sumsB, 1 << 20}} {
		if err := u.o.Fetch(ctx, u.o.BaseURL+"/"+tag+"/"+f.name, f.w, f.limit); err != nil {
			return manifest.Manifest{}, nil, false, fmt.Errorf("%s: cannot fetch %s: %w", tag, f.name, err)
		}
	}
	m, err := u.o.Open(msg.Bytes(), sig.Bytes())
	if err != nil {
		return manifest.Manifest{}, nil, false, fmt.Errorf("%s: %w", tag, err)
	}
	if m.Version != tag {
		return manifest.Manifest{}, nil, false, fmt.Errorf("%s: its MANIFEST is for %s", tag, m.Version)
	}
	if err := m.Check(installed, u.o.Now()); err != nil {
		return manifest.Manifest{}, nil, false, fmt.Errorf("%s: %w", tag, err)
	}
	if f := m.UnknownFlags(); len(f) > 0 {
		return manifest.Manifest{}, nil, false, fmt.Errorf("%s needs an update by hand (%s)", tag, strings.Join(f, ", "))
	}
	sum := sha256.Sum256(sumsB.Bytes())
	if hex.EncodeToString(sum[:]) != m.SHA256SUMS.SHA256 || int64(sumsB.Len()) != m.SHA256SUMS.Size {
		return manifest.Manifest{}, nil, false, fmt.Errorf("%s: SHA256SUMS is not the one its MANIFEST names", tag)
	}
	sums, err := parseSums(sumsB.Bytes())
	if err != nil {
		return manifest.Manifest{}, nil, false, fmt.Errorf("%s: SHA256SUMS: %w", tag, err)
	}
	move, err := u.models(ctx, tag, m, sums)
	if err != nil {
		return manifest.Manifest{}, nil, false, err
	}
	return m, sums, move, nil
}

// models is the model step: with the release's tier table (Models and a TierTableFile in SHA256SUMS)
// the node's own family, or a move of the default family; else the MANIFEST's pins (Pins).
func (u *Updater) models(ctx context.Context, tag string, m manifest.Manifest, sums map[string]string) (bool, error) {
	want, listed := sums[TierTableFile]
	if u.o.Models == nil || !listed {
		if why := u.modelChange(m); why != "" {
			return false, fmt.Errorf("%s changes the model (%s): update by hand", tag, why)
		}
		return false, nil
	}
	var b bytes.Buffer
	if err := u.o.Fetch(ctx, u.o.BaseURL+"/"+tag+"/"+TierTableFile, &b, tierTableLimit); err != nil {
		return false, fmt.Errorf("%s: cannot fetch %s: %w", tag, TierTableFile, err)
	}
	if got := sha256.Sum256(b.Bytes()); !strings.EqualFold(hex.EncodeToString(got[:]), want) {
		return false, fmt.Errorf("%s: %s is not the one its SHA256SUMS lists", tag, TierTableFile)
	}
	t, err := ParseTierTable(b.Bytes())
	if err != nil {
		return false, fmt.Errorf("%s: %w: update by hand", tag, err)
	}
	move, err := u.o.Models.decide(t, slices.Contains(m.Flags, manifest.FlagFamilyMove))
	if err != nil {
		return false, fmt.Errorf("%s %w: update by hand", tag, err)
	}
	return move, nil
}

// modelChange says how the release's model pins differ from this release's ("" = the same).
func (u *Updater) modelChange(m manifest.Manifest) string {
	if u.o.Pins == nil {
		return ""
	}
	for tier, f := range m.Models {
		if pin, ok := u.o.Pins[tier]; !ok || !strings.EqualFold(pin, f.SHA256) {
			return "tier " + tier
		}
	}
	for tier := range u.o.Pins {
		if _, ok := m.Models[tier]; !ok {
			return "no tier " + tier
		}
	}
	return ""
}

// parseSums reads sha256sum's output: "<hex>  <name>" (or " *<name>") a line.
func parseSums(b []byte) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		sum, name, ok := strings.Cut(line, " ")
		name = strings.TrimPrefix(strings.TrimPrefix(name, " "), "*")
		if _, err := hex.DecodeString(sum); !ok || err != nil || len(sum) != 64 || name == "" {
			return nil, fmt.Errorf("not a sha256sum line: %q", line)
		}
		out[name] = strings.ToLower(sum)
	}
	return out, sc.Err()
}

// apply is steps 3 to 5, then 6. An error means nothing was installed.
// pinned: a person named this release (updater now <tag>).
// move: the release moves the node to another model family.
func (u *Updater) apply(ctx context.Context, st *state, installed string, m manifest.Manifest, asset manifest.File, pinned, move bool) error {
	u.publish(st, true, "", "downloading "+m.Version)
	file, err := u.download(ctx, m.Version, asset)
	if err != nil {
		return err
	}
	u.publish(st, true, "", "waiting for requests in flight to finish before installing "+m.Version)
	now := u.o.Now()
	p := &pending{From: installed, To: m.Version, Phase: phaseApplying, Move: move}
	// A move's installer may download the new family's files before the health check starts.
	hold := Hold{To: m.Version, Until: now.Add(u.o.HoldWait + u.healthWait(p) + time.Hour)}
	if move {
		hold.Until = hold.Until.Add(u.healthWait(p))
	}
	if err := writeJSON(filepath.Join(u.o.AgentDir, HoldFile), hold, 0o644); err != nil {
		return fmt.Errorf("cannot ask the agent to hold: %w", err)
	}
	u.waitIdle(ctx, now)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := writeJSON(filepath.Join(u.o.AgentDir, VerifyFile), Verify{Version: m.Version, Requested: u.o.Now(), MinTPS: u.o.MinTPS}, 0o644); err != nil {
		return fmt.Errorf("cannot ask the new agent for its speed test: %w", err)
	}
	// Withdrawn meanwhile (the maintainer turned it into a pre-release)? Not for a tag a person named.
	if !pinned {
		if rel, err := u.o.Source.Latest(ctx); err != nil || rel.Version != m.Version {
			return fmt.Errorf("the gateway no longer offers %s as the latest release", m.Version)
		}
	}
	p.Started = u.o.Now()
	st.Pending = p
	st.Target = ""
	// Without the record, the next updater (the installer replaces this one) could not check or roll back.
	if err := u.save(st); err != nil {
		st.Pending = nil
		return fmt.Errorf("cannot record the update: %w", err)
	}
	u.publish(st, true, "", "installing "+m.Version)
	u.o.Log.Info("installing", "release", m.Version, "file", filepath.Base(file))
	err = u.o.Platform.Apply(ctx, file, m)
	if ctx.Err() != nil {
		return nil // stopped while the installer runs (it stops this service): the next updater finishes
	}
	if err != nil {
		u.o.Log.Warn("the installer failed", "release", m.Version, "err", err)
		st.Pending.InstallerErr = err.Error()
	}
	// Here when the installer has ended and this updater still runs (Linux; Windows when the installer
	// failed before it stopped the service): finish now.
	u.finish(ctx, st)
	return nil
}

// download fetches the asset into the state folder and checks it; it returns its path.
func (u *Updater) download(ctx context.Context, tag string, a manifest.File) (string, error) {
	if a.Name == "" || strings.ContainsAny(a.Name, `/\`) || a.Name == "." || a.Name == ".." {
		return "", fmt.Errorf("not a file name: %q", a.Name)
	}
	dir := filepath.Join(u.o.StateDir, "download")
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, a.Name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	limit := a.Size
	if limit <= 0 {
		limit = MaxAsset
	}
	err = u.o.Fetch(ctx, u.o.BaseURL+"/"+tag+"/"+a.Name, io.MultiWriter(f, h), limit)
	fi, serr := f.Stat()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = serr
	}
	if err == nil && a.Size > 0 && fi.Size() != a.Size {
		err = fmt.Errorf("%s: %d bytes, the manifest says %d", a.Name, fi.Size(), a.Size)
	}
	if err == nil && !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), a.SHA256) {
		err = fmt.Errorf("%s: its SHA-256 is not the signed one", a.Name)
	}
	if err != nil {
		os.Remove(path)
		return "", fmt.Errorf("download: %w", err)
	}
	return path, nil
}

// waitIdle waits until the agent holds with no request in flight (its answer newer than since), at
// most HoldWait; without any answer for noAgentWait, the agent does not run and there is nothing
// to wait for.
func (u *Updater) waitIdle(ctx context.Context, since time.Time) {
	for {
		var r AgentReport
		err := readJSON(filepath.Join(u.o.AgentDir, AgentFile), &r)
		fresh := err == nil && r.At.After(since)
		if fresh && r.Holding && r.InFlight == 0 {
			return
		}
		waited := u.o.Now().Sub(since)
		if waited >= u.o.HoldWait || (!fresh && waited >= noAgentWait) {
			if fresh {
				u.o.Log.Warn("requests still in flight after the wait; installing anyway", "in_flight", r.InFlight)
			}
			return
		}
		if !sleep(ctx, u.o.Poll) {
			return
		}
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// release ends the hold and the speed test request, and removes the download.
func (u *Updater) release() {
	for _, f := range []string{HoldFile, VerifyFile, AgentFile} {
		if err := remove(filepath.Join(u.o.AgentDir, f)); err != nil {
			u.o.Log.Warn("cannot remove", "file", f, "err", err)
		}
	}
	os.RemoveAll(filepath.Join(u.o.StateDir, "download"))
}

// finish is step 6 for st.Pending, and the rollback when it fails.
func (u *Updater) finish(ctx context.Context, st *state) {
	p := st.Pending
	installed, err := u.o.Platform.Installed()
	if err != nil {
		installed = "unknown (" + err.Error() + ")"
	}
	done := func(ok bool, text string) {
		u.o.Log.Info("update finished", "from", p.From, "to", p.To, "ok", ok, "text", text)
		st.Last = &Result{From: p.From, To: p.To, At: u.o.Now(), OK: ok, Text: text}
		if !ok {
			if st.Failed == nil {
				st.Failed = map[string]string{}
			}
			st.Failed[p.To] = text
		}
		st.Pending = nil
		u.release()
		u.saveAndPublish(st, "")
	}
	switch {
	case p.Phase == phaseApplying && installed == p.To:
		if p.HealthSince.IsZero() {
			p.HealthSince = u.o.Now()
			u.saveAndPublish(st, "checking "+p.To)
		}
		// An installer that failed after it installed the release (its speed test, say) left it not
		// running: roll back now rather than wait for it.
		why := "the installer failed: " + p.InstallerErr
		if p.InstallerErr == "" {
			why = u.health(ctx, p)
		}
		if why == "" {
			done(true, "updated from "+p.From)
			return
		}
		if ctx.Err() != nil {
			return // stopped during the check: the next updater goes on with it
		}
		u.o.Log.Warn("the new release does not work: rolling back", "release", p.To, "why", why)
		p.Phase, p.Reason = phaseRollingBack, why
		u.saveAndPublish(st, "rolling back from "+p.To)
		if err := u.o.Platform.Rollback(ctx); err != nil {
			u.o.Log.Warn("rollback failed", "err", err)
		}
		if ctx.Err() != nil {
			return // stopped by the rollback's installer (Windows): the next updater records the outcome
		}
		u.finishRollback(st, done)
	case p.Phase == phaseApplying && installed == p.From:
		done(false, "the installer did not install it (see the updater's log)")
	case p.Phase == phaseApplying:
		done(false, "after the installer, the installed release is "+installed)
	default:
		u.finishRollback(st, done)
	}
}

func (u *Updater) finishRollback(st *state, done func(bool, string)) {
	p := st.Pending
	installed, err := u.o.Platform.Installed()
	if err != nil {
		installed = "unknown (" + err.Error() + ")"
	}
	if installed == p.From {
		done(false, p.Reason+"; rolled back to "+p.From)
		return
	}
	done(false, p.Reason+"; the rollback did not work, the installed release is "+installed+": install a release by hand")
}

// health waits for the new agent's speed test and connection; "" = it works, else why not.
func (u *Updater) health(ctx context.Context, p *pending) string {
	path := filepath.Join(u.o.AgentDir, AgentFile)
	last := "the new agent did not answer"
	for {
		var r AgentReport
		if err := readJSON(path, &r); err == nil && r.Version == p.To {
			switch s := r.Speed; {
			case s != nil && s.Version == p.To && !s.OK:
				return "its speed test failed: " + s.Error
			case s != nil && s.Version == p.To && r.Connected:
				return ""
			case s != nil && s.Version == p.To:
				last = "the new agent passed its speed test but did not connect to its gateway"
			default:
				last = "the new agent did not finish its speed test"
			}
		}
		if wait := u.healthWait(p); u.o.Now().Sub(p.HealthSince) >= wait {
			return last + " within " + wait.String()
		}
		if !sleep(ctx, u.o.Poll) {
			return "stopped"
		}
	}
}
