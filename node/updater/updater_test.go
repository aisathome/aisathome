// SPDX-License-Identifier: Apache-2.0
package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aisathome/aisathome/node/manifest"
	"github.com/aisathome/aisathome/node/release"
)

var t0 = time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)

const (
	from = "v1.0.0"
	to   = "v1.1.0"
	base = "https://example.test/download"
)

func hexsum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// rel is a release's files as a fake download host serves them.
type rel struct {
	files map[string][]byte // by URL
}

// newRel makes release tag with an installer whose bytes are payload, signed ("good") unless sig says
// otherwise.
func newRel(tag string, payload []byte, edit func(*manifest.Manifest)) rel {
	sums := []byte(fmt.Sprintf("%s  installer-%s.exe\n%s  other.tar.xz\n", hexsum(payload), tag, hexsum([]byte("x"))))
	m := manifest.Manifest{
		Version: tag, Released: t0.Add(-time.Hour), Expires: t0.Add(manifest.Lifetime),
		SHA256SUMS: manifest.File{Name: "SHA256SUMS", SHA256: hexsum(sums), Size: int64(len(sums))},
		Files: map[string]manifest.File{
			"linux-amd64":   {Name: "other.tar.xz", SHA256: hexsum([]byte("x")), Size: 1},
			"windows-amd64": {Name: "installer-" + tag + ".exe", SHA256: hexsum(payload), Size: int64(len(payload))},
		},
		Models: map[string]manifest.File{
			"standard": {Name: "s.gguf", SHA256: strings.Repeat("a", 64), Size: 10},
			"big":      {Name: "b.gguf", SHA256: strings.Repeat("b", 64), Size: 20},
		},
	}
	if edit != nil {
		edit(&m)
	}
	u := base + "/" + tag + "/"
	return rel{files: map[string][]byte{
		u + "MANIFEST": m.Marshal(), u + "MANIFEST.sig": []byte("good"), u + "SHA256SUMS": sums,
		u + "installer-" + tag + ".exe": payload,
	}}
}

func fakeOpen(msg, sig []byte) (manifest.Manifest, error) {
	if string(sig) != "good" {
		return manifest.Manifest{}, manifest.ErrBadSignature
	}
	return manifest.Parse(msg)
}

type source struct{ v string }

func (s source) Latest(context.Context) (release.Release, error) {
	if s.v == "" {
		return release.Release{}, release.ErrUnknown
	}
	return release.Release{Version: s.v}, nil
}

// platform is a fake Platform: Apply and Rollback change installed and may play the new agent.
type platform struct {
	mu        sync.Mutex
	installed string
	applied   []string // files
	rollbacks int
	onApply   func(p *platform, file string) error
	onRoll    func(p *platform) error
}

func (p *platform) Name() string { return "windows-amd64" }
func (p *platform) Installed() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.installed, nil
}
func (p *platform) set(v string) { p.mu.Lock(); p.installed = v; p.mu.Unlock() }
func (p *platform) Asset(m manifest.Manifest, sums map[string]string) (manifest.File, error) {
	f := m.Files["windows-amd64"]
	if sums[f.Name] != f.SHA256 {
		return manifest.File{}, errors.New("not in SHA256SUMS")
	}
	return f, nil
}
func (p *platform) Apply(_ context.Context, file string, _ manifest.Manifest) error {
	p.applied = append(p.applied, filepath.Base(file))
	if p.onApply != nil {
		return p.onApply(p, file)
	}
	return nil
}
func (p *platform) Rollback(context.Context) error {
	p.rollbacks++
	if p.onRoll != nil {
		return p.onRoll(p)
	}
	return nil
}

type harness struct {
	t     *testing.T
	u     *Updater
	p     *platform
	clock atomic.Int64 // UnixNano
	src   *source
	files map[string][]byte
	agent string // the agent's folder
	state string
}

func newHarness(t *testing.T, latest rel) *harness {
	h := &harness{t: t, p: &platform{installed: from}, src: &source{v: to}, files: latest.files,
		agent: t.TempDir(), state: t.TempDir()}
	h.set(t0)
	h.u = New(Options{
		Platform: h.p, Source: h.src, BaseURL: base, StateDir: h.state, AgentDir: h.agent,
		Fetch: func(_ context.Context, url string, w io.Writer, limit int64) error {
			b, ok := h.files[url]
			if !ok {
				return errors.New("HTTP 404")
			}
			if int64(len(b)) > limit {
				return errors.New("too big")
			}
			_, err := w.Write(b)
			return err
		},
		Open: fakeOpen,
		Pins: map[string]string{"standard": strings.Repeat("a", 64), "big": strings.Repeat("b", 64)},
		Now:  h.now,
		Rand: func(d time.Duration) time.Duration { return d / 2 },
		Poll: time.Millisecond,
		// The fake agent answers at once; these only bound the tests that leave it silent.
		HoldWait: time.Hour, HealthWait: time.Hour,
	})
	return h
}

func (h *harness) now() time.Time      { return time.Unix(0, h.clock.Load()).UTC() }
func (h *harness) set(t time.Time)     { h.clock.Store(t.UnixNano()) }
func (h *harness) add(d time.Duration) { h.clock.Add(int64(d)) }

// ticking is a clock that moves on by d at each reading.
func (h *harness) ticking(d time.Duration) func() time.Time {
	return func() time.Time { h.add(d); return h.now() }
}

func (h *harness) status() Status {
	h.t.Helper()
	s, err := ReadStatus(h.agent)
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

// agentSays writes the new agent's answer (as AgentSide would).
func (h *harness) agentSays(r AgentReport) {
	h.t.Helper()
	if r.At.IsZero() {
		r.At = h.now().Add(time.Second)
	}
	if err := writeJSON(filepath.Join(h.agent, AgentFile), r, 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func TestUpToDate(t *testing.T) {
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	h.src.v = from
	wait, restart := h.u.Step(context.Background())
	if restart || wait != DefaultCheckEvery {
		t.Fatalf("wait %v restart %v", wait, restart)
	}
	s := h.status()
	if !s.Enabled || s.Installed != from || s.Latest != from || s.Scheduled != nil || s.Waiting != "" {
		t.Fatalf("status %+v", s)
	}
}

func TestUpdateAtARandomTimeThenHealthy(t *testing.T) {
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	// Step 1: seen, scheduled at now + Spread/2, nothing installed yet.
	wait, restart := h.u.Step(context.Background())
	if restart || wait != DefaultSpread/2 {
		t.Fatalf("wait %v restart %v", wait, restart)
	}
	if s := h.status(); s.Scheduled == nil || s.Scheduled.Version != to || !s.Scheduled.At.Equal(t0.Add(DefaultSpread/2)) {
		t.Fatalf("status %+v", s)
	}
	// A restart keeps the time (no new draw).
	h.set(t0.Add(time.Hour))
	if wait, _ := h.u.Step(context.Background()); wait != DefaultSpread/2-time.Hour {
		t.Fatalf("wait %v after an hour", wait)
	}
	// Due: the agent holds with nothing in flight; the installer installs; the new agent passes.
	h.set(t0.Add(DefaultSpread))
	h.agentSays(AgentReport{Version: from, Holding: true})
	h.p.onApply = func(p *platform, file string) error {
		if b, _ := os.ReadFile(file); string(b) != "setup" {
			t.Errorf("installer content %q", b)
		}
		if !exists(h.agent, HoldFile) || !exists(h.agent, VerifyFile) {
			t.Error("no hold or verify request during the install")
		}
		p.set(to)
		h.agentSays(AgentReport{Version: to, Holding: true, Connected: true, Speed: &SpeedResult{Version: to, OK: true, TPS: 30}})
		return nil
	}
	_, restart = h.u.Step(context.Background())
	if !restart || len(h.p.applied) != 1 || h.p.applied[0] != "installer-"+to+".exe" || h.p.rollbacks != 0 {
		t.Fatalf("restart %v applied %v rollbacks %d", restart, h.p.applied, h.p.rollbacks)
	}
	s := h.status()
	if s.Last == nil || !s.Last.OK || s.Last.To != to || s.Installed != to || s.Busy != "" {
		t.Fatalf("status %+v last %+v", s, s.Last)
	}
	for _, f := range []string{HoldFile, VerifyFile, AgentFile} {
		if exists(h.agent, f) {
			t.Errorf("%s left behind", f)
		}
	}
	if exists(h.state, "download") {
		t.Error("download left behind")
	}
}

func TestFailedSpeedTestRollsBackAndIsNotRetried(t *testing.T) {
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	h.u.o.Rand = func(time.Duration) time.Duration { return 0 }
	h.agentSays(AgentReport{Version: from, Holding: true})
	h.p.onApply = func(p *platform, _ string) error {
		p.set(to)
		h.agentSays(AgentReport{Version: to, Connected: true, Speed: &SpeedResult{Version: to, Error: "7.0 tokens/s"}})
		return nil
	}
	h.p.onRoll = func(p *platform) error { p.set(from); return nil }
	if _, restart := h.u.Step(context.Background()); !restart {
		t.Fatal("no restart after an update")
	}
	if h.p.rollbacks != 1 {
		t.Fatalf("rollbacks %d", h.p.rollbacks)
	}
	s := h.status()
	if s.Last == nil || s.Last.OK || !strings.Contains(s.Last.Text, "speed test failed: 7.0 tokens/s") || !strings.Contains(s.Last.Text, "rolled back to "+from) {
		t.Fatalf("last %+v", s.Last)
	}
	// The next check does not install it again.
	if _, restart := h.u.Step(context.Background()); restart || len(h.p.applied) != 1 {
		t.Fatalf("installed again: %v", h.p.applied)
	}
	if s := h.status(); !strings.Contains(s.Waiting, "update by hand") || s.Scheduled != nil {
		t.Fatalf("status %+v", s)
	}
}

func TestNoConnectionWithinTheWaitRollsBack(t *testing.T) {
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	h.u.o.Rand = func(time.Duration) time.Duration { return 0 }
	h.u.o.HealthWait = time.Minute
	h.agentSays(AgentReport{Version: from, Holding: true})
	h.p.onApply = func(p *platform, _ string) error {
		p.set(to)
		h.agentSays(AgentReport{Version: to, Speed: &SpeedResult{Version: to, OK: true}})
		h.u.o.Now = h.ticking(10 * time.Second) // the health check's wait runs out
		return nil
	}
	h.p.onRoll = func(p *platform) error { p.set(from); return nil }
	h.u.Step(context.Background())
	if s := h.status(); s.Last == nil || !strings.Contains(s.Last.Text, "did not connect") {
		t.Fatalf("last %+v", s.Last)
	}
}

func TestPendingIsFinishedByTheNextUpdater(t *testing.T) {
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	st := &state{Pending: &pending{From: from, To: to, Phase: phaseApplying, Started: t0}}
	if err := h.u.save(st); err != nil {
		t.Fatal(err)
	}
	h.p.set(to)
	h.agentSays(AgentReport{Version: to, Connected: true, Speed: &SpeedResult{Version: to, OK: true}})
	if _, restart := h.u.Step(context.Background()); !restart {
		t.Fatal("no restart")
	}
	if s := h.status(); s.Last == nil || !s.Last.OK {
		t.Fatalf("last %+v", s.Last)
	}
	// A rollback that the installer of the old release finished (Windows: a new process).
	st = &state{Pending: &pending{From: from, To: to, Phase: phaseRollingBack, Started: t0, Reason: "its speed test failed"}}
	h.u.save(st)
	h.p.set(from)
	h.u.Step(context.Background())
	s := h.status()
	if s.Last == nil || s.Last.OK || s.Last.Text != "its speed test failed; rolled back to "+from {
		t.Fatalf("last %+v", s.Last)
	}
}

func TestInstallerThatDidNotInstall(t *testing.T) {
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	h.u.o.Rand = func(time.Duration) time.Duration { return 0 }
	h.agentSays(AgentReport{Version: from, Holding: true})
	h.p.onApply = func(*platform, string) error { return errors.New("exit code 1") }
	h.u.Step(context.Background())
	if h.p.rollbacks != 0 {
		t.Fatal("rolled back an install that did not happen")
	}
	if s := h.status(); s.Last == nil || s.Last.OK || !strings.Contains(s.Last.Text, "did not install") {
		t.Fatalf("last %+v", s.Last)
	}
}

func TestRefusals(t *testing.T) {
	for _, c := range []struct {
		name string
		rel  rel
		want string
	}{
		{"bad signature", func() rel {
			r := newRel(to, []byte("setup"), nil)
			r.files[base+"/"+to+"/MANIFEST.sig"] = []byte("forged")
			return r
		}(), "bad signature"},
		{"expired", newRel(to, []byte("setup"), func(m *manifest.Manifest) { m.Expires = t0.Add(-time.Minute) }), "expired"},
		{"another version", newRel(to, []byte("setup"), func(m *manifest.Manifest) { m.Version = "v1.2.0" }), "is for v1.2.0"},
		{"new model", newRel(to, []byte("setup"), func(m *manifest.Manifest) {
			m.Models["big"] = manifest.File{Name: "c.gguf", SHA256: strings.Repeat("c", 64), Size: 1}
		}), "changes the model (tier big)"},
		{"unknown flag", newRel(to, []byte("setup"), func(m *manifest.Manifest) { m.Flags = []string{"needs-reboot"} }), "update by hand (needs-reboot)"},
		{"other SHA256SUMS", func() rel {
			r := newRel(to, []byte("setup"), nil)
			r.files[base+"/"+to+"/SHA256SUMS"] = append([]byte(nil), r.files[base+"/"+to+"/SHA256SUMS"]...)
			r.files[base+"/"+to+"/SHA256SUMS"][0] ^= 1
			return r
		}(), "SHA256SUMS is not the one"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, c.rel)
			h.u.o.Rand = func(time.Duration) time.Duration { return 0 }
			if _, restart := h.u.Step(context.Background()); restart || len(h.p.applied) != 0 {
				t.Fatalf("applied %v", h.p.applied)
			}
			if s := h.status(); !strings.Contains(s.Waiting, c.want) || s.Scheduled != nil {
				t.Fatalf("waiting %q, want %q", s.Waiting, c.want)
			}
		})
	}
}

func TestBadDownloadInstallsNothing(t *testing.T) {
	r := newRel(to, []byte("setup"), nil)
	r.files[base+"/"+to+"/installer-"+to+".exe"] = []byte("setuq")
	h := newHarness(t, r)
	h.u.o.Rand = func(time.Duration) time.Duration { return 0 }
	wait, restart := h.u.Step(context.Background())
	if restart || wait != DefaultRetry || len(h.p.applied) != 0 {
		t.Fatalf("wait %v restart %v applied %v", wait, restart, h.p.applied)
	}
	if s := h.status(); !strings.Contains(s.Waiting, "SHA-256 is not the signed one") {
		t.Fatalf("waiting %q", s.Waiting)
	}
	if exists(h.agent, HoldFile) {
		t.Fatal("the agent was asked to hold for nothing")
	}
}

func TestDisabledAsksNothing(t *testing.T) {
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	h.u.o.Enabled = func() (bool, string) { return false, "turned off" }
	h.u.o.Fetch = func(context.Context, string, io.Writer, int64) error { t.Fatal("fetched"); return nil }
	h.u.Step(context.Background())
	if s := h.status(); s.Enabled || s.Off != "turned off" {
		t.Fatalf("status %+v", s)
	}
}

func TestSilentAgentDoesNotBlockTheInstall(t *testing.T) {
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	h.u.o.Rand = func(time.Duration) time.Duration { return 0 }
	h.u.o.Now = h.ticking(10 * time.Second) // no answer while time passes
	h.p.onApply = func(p *platform, _ string) error {
		p.set(to)
		h.agentSays(AgentReport{Version: to, Connected: true, Speed: &SpeedResult{Version: to, OK: true}})
		return nil
	}
	h.u.Step(context.Background())
	if len(h.p.applied) != 1 {
		t.Fatal("not installed")
	}
}

func TestParseSums(t *testing.T) {
	a := strings.Repeat("a", 64)
	got, err := parseSums([]byte(a + "  one\n" + strings.ToUpper(a) + " *two\n"))
	if err != nil || got["one"] != a || got["two"] != a {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := parseSums([]byte("zz  one\n")); err == nil {
		t.Fatal("bad line accepted")
	}
}

func TestDownloadRefusesPathNames(t *testing.T) {
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	for _, n := range []string{"../x", `a\b`, "..", ""} {
		if _, err := h.u.download(context.Background(), to, manifest.File{Name: n}); err == nil {
			t.Errorf("%q accepted", n)
		}
	}
}

// "updater now": no random wait, and a release that failed before is tried again; the raised speed bar
// reaches the new agent.
func TestUrgentRetriesAndRaisedBar(t *testing.T) {
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	st := &state{Failed: map[string]string{to: "its speed test failed"}}
	h.u.save(st)
	urgent := true
	h.u.o.Urgent = func() (bool, string) { u := urgent; urgent = false; return u, "" }
	h.u.o.MinTPS = 1000
	h.agentSays(AgentReport{Version: from, Holding: true})
	h.p.onApply = func(p *platform, _ string) error {
		var v Verify
		if err := readJSON(filepath.Join(h.agent, VerifyFile), &v); err != nil || v.MinTPS != 1000 || v.Version != to {
			t.Errorf("verify %+v %v", v, err)
		}
		p.set(to)
		h.agentSays(AgentReport{Version: to, Connected: true, Speed: &SpeedResult{Version: to, OK: true}})
		return nil
	}
	if _, restart := h.u.Step(context.Background()); !restart || len(h.p.applied) != 1 {
		t.Fatalf("restart %v applied %v", restart, h.p.applied)
	}
	if s := h.status(); s.Last == nil || !s.Last.OK {
		t.Fatalf("last %+v", s.Last)
	}
}

// "updater now <tag>": that release, not the gateway's latest (a pre-release, for a test).
func TestUrgentTag(t *testing.T) {
	const rc = "v1.1.0-rc.2"
	h := newHarness(t, newRel(rc, []byte("setup"), nil))
	h.src.v = "" // the gateway knows nothing
	asked := true
	h.u.o.Urgent = func() (bool, string) { a := asked; asked = false; return a, rc }
	h.agentSays(AgentReport{Version: from, Holding: true})
	h.p.onApply = func(p *platform, _ string) error {
		p.set(rc)
		h.agentSays(AgentReport{Version: rc, Connected: true, Speed: &SpeedResult{Version: rc, OK: true}})
		return nil
	}
	h.u.Step(context.Background())
	if len(h.p.applied) != 1 || h.p.applied[0] != "installer-"+rc+".exe" {
		t.Fatalf("applied %v", h.p.applied)
	}
}

// An installer that installed the release and then failed (Linux: its own speed test) is rolled back at
// once, without the health check's wait.
func TestInstallerFailedAfterInstalling(t *testing.T) {
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	h.u.o.Rand = func(time.Duration) time.Duration { return 0 }
	h.agentSays(AgentReport{Version: from, Holding: true})
	h.p.onApply = func(p *platform, _ string) error { p.set(to); return errors.New("exit status 1") }
	h.p.onRoll = func(p *platform) error { p.set(from); return nil }
	h.u.Step(context.Background())
	if h.p.rollbacks != 1 {
		t.Fatalf("rollbacks %d", h.p.rollbacks)
	}
	if s := h.status(); s.Last == nil || s.Last.Text != "the installer failed: exit status 1; rolled back to "+from {
		t.Fatalf("last %+v", s.Last)
	}
}

// seq answers Latest with its versions in turn, the last one from then on.
type seq struct {
	mu sync.Mutex
	vs []string
}

func (s *seq) Latest(context.Context) (release.Release, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.vs[0]
	if len(s.vs) > 1 {
		s.vs = s.vs[1:]
	}
	if v == "" {
		return release.Release{}, release.ErrUnknown
	}
	return release.Release{Version: v}, nil
}

// A release the maintainer withdrew while the node waited or drained is not installed.
func TestWithdrawnMeanwhileIsNotInstalled(t *testing.T) {
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	h.u.o.Rand = func(time.Duration) time.Duration { return 0 }
	h.u.o.Source = &seq{vs: []string{to, from}}
	h.agentSays(AgentReport{Version: from, Holding: true})
	h.u.Step(context.Background())
	if len(h.p.applied) != 0 {
		t.Fatalf("applied %v", h.p.applied)
	}
	if _, err := os.Stat(filepath.Join(h.agent, HoldFile)); !os.IsNotExist(err) {
		t.Fatalf("the hold stays: %v", err)
	}
}

// Without a record of the update, the installer does not run: the next updater could not check it.
func TestUnrecordedUpdateDoesNotRun(t *testing.T) {
	if os.Getuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("a read-only folder: not for root, and not by mode bits on Windows")
	}
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	h.u.o.Rand = func(time.Duration) time.Duration { return 0 }
	h.agentSays(AgentReport{Version: from, Holding: true})
	h.p.onApply = func(*platform, string) error { t.Fatal("the installer ran"); return nil }
	// The state folder turns read-only once the download is there (the drain is the last step before).
	orig := h.u.o.Source
	h.u.o.Source = sourceFunc(func(ctx context.Context) (release.Release, error) {
		if _, err := os.Stat(filepath.Join(h.state, "download")); err == nil {
			os.Chmod(h.state, 0o500)
			t.Cleanup(func() { os.Chmod(h.state, 0o700) })
		}
		return orig.Latest(ctx)
	})
	h.u.Step(context.Background())
	if len(h.p.applied) != 0 {
		t.Fatalf("applied %v", h.p.applied)
	}
}

type sourceFunc func(context.Context) (release.Release, error)

func (f sourceFunc) Latest(ctx context.Context) (release.Release, error) { return f(ctx) }

// Stopped mid-download (a restart or a shutdown) is not a failure: the page shows no reason to wait.
// An asked-for retry of a failed release stopped while fetching its manifest still clears the failure.
func TestStoppedDownloadShowsNoWait(t *testing.T) {
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	h.u.o.Rand = func(time.Duration) time.Duration { return 0 }
	h.agentSays(AgentReport{Version: from, Holding: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fetch := h.u.o.Fetch
	h.u.o.Fetch = func(c context.Context, url string, w io.Writer, limit int64) error {
		if strings.HasSuffix(url, ".exe") {
			cancel()
			return c.Err()
		}
		return fetch(c, url, w, limit)
	}
	h.u.Step(ctx)
	if len(h.p.applied) != 0 {
		t.Fatalf("applied %v", h.p.applied)
	}
	if s := h.status(); s.Waiting != "" {
		t.Fatalf("waiting %q", s.Waiting)
	}
	// The next run installs it.
	h.u.o.Fetch = fetch
	h.agentSays(AgentReport{Version: from, Holding: true})
	h.p.onApply = func(p *platform, _ string) error {
		p.set(to)
		h.agentSays(AgentReport{Version: to, Holding: true, Connected: true, Speed: &SpeedResult{Version: to, OK: true, TPS: 30}})
		return nil
	}
	if _, restart := h.u.Step(context.Background()); !restart || len(h.p.applied) != 1 {
		t.Fatalf("restart %v applied %v", restart, h.p.applied)
	}
}

func TestStoppedRetryKeepsItsClearedFailure(t *testing.T) {
	h := newHarness(t, newRel(to, []byte("setup"), nil))
	if err := h.u.save(&state{Failed: map[string]string{to: "slow"}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.u.o.Urgent = func() (bool, string) { return true, "" }
	h.u.o.Fetch = func(c context.Context, _ string, _ io.Writer, _ int64) error { cancel(); return c.Err() }
	h.u.Step(ctx)
	st, err := h.u.load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Failed[to]; ok {
		t.Fatalf("failed %v", st.Failed)
	}
}
