// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
)

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// seedModelCheck remembers path as checked against pin, as a pilot that hashed it would have.
func seedModelCheck(t *testing.T, dir, path string, pin setup.Model) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := statOpen(f)
	if err != nil || st.FileID == "" {
		t.Fatalf("stat: %+v, %v", st, err)
	}
	if err := rememberModel(dir, filepath.Clean(path), modelPass{SHA256: pin.SHA256, Size: st.Size, ModTime: st.ModTime,
		Change: st.Change, FileID: st.FileID, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

// modelRig is a model file, its pin and a cache folder, with a log that counts the hashes.
type modelRig struct {
	t         *testing.T
	dir, path string
	pin       setup.Model
	log       bytes.Buffer
	mu        sync.Mutex
}

func newModelRig(t *testing.T, content string) *modelRig {
	m := &modelRig{t: t, dir: t.TempDir()}
	m.path = filepath.Join(t.TempDir(), "model.gguf")
	if err := os.WriteFile(m.path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	m.pin = setup.Model{SHA256: sha256Hex(content), Size: int64(len(content))}
	return m
}

func (m *modelRig) check(ctx context.Context) error {
	_, err := checkModel(ctx, m.dir, m.path, []tierPin{{Tier: "big", Model: m.pin}}, time.Now, m.logger())
	return err
}

func (m *modelRig) logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(lockedWriter{&m.mu, &m.log}, nil))
}

func (m *modelRig) logs() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.log.String()
}

// hashes is how many times the file was hashed.
func (m *modelRig) hashes() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Count(m.log.String(), "checking the model file's SHA-256")
}

// A file with the pinned SHA-256 passes, and is remembered: the next check does not read it.
func TestModelCheckPassRemembered(t *testing.T) {
	m := newModelRig(t, "GGUF model bytes")
	if err := m.check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.hashes() != 1 || !strings.Contains(m.log.String(), "took=") {
		t.Fatalf("log:\n%s", m.log.String())
	}
	if p, ok := readModelCache(m.dir)[filepath.Clean(m.path)]; !ok || p.SHA256 != m.pin.SHA256 || p.Size != m.pin.Size {
		t.Fatalf("not remembered: %+v", readModelCache(m.dir))
	}
	if err := m.check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.hashes() != 1 || !strings.Contains(m.log.String(), "model file checked before") {
		t.Errorf("hashed again:\n%s", m.log.String())
	}
	if left, _ := filepath.Glob(filepath.Join(m.dir, "*.lock")); len(left) != 0 {
		t.Errorf("lock left behind: %v", left)
	}
}

// A file written in place under the same size, with its modification time set back (touch -r),
// is hashed again, and refused: the remembered check is bound to the inode's change time too, which
// no program can set back.
func TestModelCheckChangedInPlace(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("no file identity: nothing is remembered")
	}
	m := newModelRig(t, "GGUF model bytes")
	if err := m.check(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The change time has the clock tick's resolution: the write comes a few ticks after the file's
	// last change, as any write after a 13-14 GB file's half-minute check does.
	time.Sleep(50 * time.Millisecond)
	fi, _ := os.Stat(m.path)
	f, err := os.OpenFile(m.path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteAt([]byte("XXXX"), 0)
	f.Close()
	if err := os.Chtimes(m.path, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if fi2, _ := os.Stat(m.path); fi2.Size() != fi.Size() || !fi2.ModTime().Equal(fi.ModTime()) {
		t.Fatalf("the test did not keep size and time: %v %v", fi2.Size(), fi2.ModTime())
	}
	err = m.check(context.Background())
	if err == nil || !strings.Contains(err.Error(), "SHA-256 is "+sha256Hex("XXXX model bytes")) {
		t.Errorf("a file changed in place passed: %v\n%s", err, m.logs())
	}
	if m.hashes() != 2 {
		t.Errorf("not hashed again:\n%s", m.logs())
	}
}

// A file that changes while it is hashed, in place or replaced at its path, is refused (the engine
// opens it by its path), and not remembered.
func TestModelCheckChangedWhileHashed(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, path string){
		"in place": func(t *testing.T, path string) {
			f, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			f.WriteAt([]byte("G"), 0) // the same byte: the content still matches, the file changed
			f.Close()
		},
		"replaced": func(t *testing.T, path string) {
			os.WriteFile(path+".new", []byte("GGUF model bytes"), 0o644)
			if err := os.Rename(path+".new", path); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "replaced" && runtime.GOOS == "windows" {
				// The pilot opens the file without FILE_SHARE_DELETE (os.Open): Windows refuses to
				// rename over it while the check holds it, so it cannot be replaced mid-hash there.
				t.Skip("Windows does not let a file the check holds open be replaced")
			}
			m := newModelRig(t, "GGUF model bytes")
			time.Sleep(20 * time.Millisecond) // so the write gets a later ctime than the file's
			modelHashed = func(path string) { change(t, path) }
			t.Cleanup(func() { modelHashed = func(string) {} })
			err := m.check(context.Background())
			if err == nil || !strings.Contains(err.Error(), "changed while it was checked") {
				t.Errorf("got %v", err)
			}
			if len(readModelCache(m.dir)) != 0 {
				t.Errorf("remembered: %+v", readModelCache(m.dir))
			}
		})
	}
}

// A check that cannot be remembered (the cache's rename fails) passes, and the warning names no
// path: the log is on the public result page.
func TestModelCheckNotRememberedPathless(t *testing.T) {
	m := newModelRig(t, "GGUF model bytes")
	if err := os.MkdirAll(filepath.Join(m.dir, modelCacheFile, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.check(context.Background()); err != nil {
		t.Fatal(err)
	}
	log := m.logs()
	if !strings.Contains(log, "model check not remembered") {
		t.Fatalf("log:\n%s", log)
	}
	if strings.Contains(log, m.dir) || strings.Contains(log, os.TempDir()) {
		t.Errorf("a path in the log:\n%s", log)
	}
	le := &os.LinkError{Op: "rename", Old: "/home/someone/a", New: "/home/someone/b", Err: errors.New("busy")}
	if got := pathless(fmt.Errorf("x: %w", le)); got.Error() != "busy" {
		t.Errorf("pathless(LinkError) = %v", got)
	}
}

// A file that is not the pin's: another size (refused without reading it) or another SHA-256.
// Neither is remembered.
func TestModelCheckMismatch(t *testing.T) {
	m := newModelRig(t, "GGUF model bytes")
	m.pin.Size++
	if err := m.check(context.Background()); err == nil || !strings.Contains(err.Error(), "the big tier's file has 17") {
		t.Errorf("size: %v", err)
	}
	if m.hashes() != 0 {
		t.Errorf("hashed a file of the wrong size:\n%s", m.log.String())
	}
	m.pin = setup.Model{SHA256: sha256Hex("other bytes here"), Size: m.pin.Size - 1}
	err := m.check(context.Background())
	if err == nil || !strings.Contains(err.Error(), "SHA-256 is "+sha256Hex("GGUF model bytes")) || !strings.Contains(err.Error(), m.pin.SHA256) {
		t.Errorf("sha: %v", err)
	}
	if strings.Contains(err.Error(), m.path) || strings.Contains(m.log.String(), m.path) {
		t.Errorf("the path appears in the error or log: %v\n%s", err, m.log.String())
	}
	if len(readModelCache(m.dir)) != 0 {
		t.Errorf("a mismatch was remembered: %+v", readModelCache(m.dir))
	}
	if err := m.check(context.Background()); err == nil || m.hashes() != 2 {
		t.Errorf("the second check: %v, %d hashes", err, m.hashes())
	}
}

// A remembered check holds only for the same file: a new modification time, a file replaced under
// the same path (another inode or file index) and a new pin are hashed again; so is a change of
// size or of the change time (matches).
func TestModelCheckInvalidated(t *testing.T) {
	m := newModelRig(t, "GGUF model bytes")
	if err := m.check(context.Background()); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	os.Chtimes(m.path, later, later)
	if err := m.check(context.Background()); err != nil || m.hashes() != 2 {
		t.Fatalf("new mtime: %v, %d hashes", err, m.hashes())
	}
	// Replaced: a new file renamed over it, with the same content and time.
	tmp := m.path + ".new"
	os.WriteFile(tmp, []byte("GGUF model bytes"), 0o644)
	os.Chtimes(tmp, later, later)
	if err := os.Rename(tmp, m.path); err != nil {
		t.Fatal(err)
	}
	if err := m.check(context.Background()); err != nil || m.hashes() != 3 {
		t.Fatalf("replaced: %v, %d hashes", err, m.hashes())
	}
	if err := m.check(context.Background()); err != nil || m.hashes() != 3 {
		t.Fatalf("unchanged: %v, %d hashes", err, m.hashes())
	}
	// A new pin of the same size: hashed, and refused.
	m.pin.SHA256 = sha256Hex("GGUF model bytez")
	if err := m.check(context.Background()); err == nil || m.hashes() != 4 {
		t.Fatalf("new pin: %v, %d hashes", err, m.hashes())
	}

	p := modelPass{SHA256: "a", Size: 10, ModTime: 5, Change: 7, FileID: "1:2"}
	st := fileState{Size: 10, ModTime: 5, Change: 7, FileID: "1:2"}
	if !p.matches(st, "a") {
		t.Error("same file: no match")
	}
	for name, c := range map[string]struct {
		st  fileState
		sha string
	}{
		"size": {fileState{Size: 11, ModTime: 5, Change: 7, FileID: "1:2"}, "a"}, "mtime": {fileState{Size: 10, ModTime: 6, Change: 7, FileID: "1:2"}, "a"},
		"ctime": {fileState{Size: 10, ModTime: 5, Change: 8, FileID: "1:2"}, "a"},
		"inode": {fileState{Size: 10, ModTime: 5, Change: 7, FileID: "1:3"}, "a"}, "pin": {st, "b"},
		"no identity": {fileState{Size: 10, ModTime: 5, Change: 7}, "a"},
	} {
		q := p
		if name == "no identity" {
			q.FileID = ""
		}
		if q.matches(c.st, c.sha) {
			t.Errorf("%s: match", name)
		}
	}
}

// The file's identity is the file's, not the path's: the same through two handles, another for
// another file. On Windows this is the volume and file index.
func TestFileID(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	os.WriteFile(a, []byte("x"), 0o644)
	os.WriteFile(b, []byte("x"), 0o644)
	id := func(p string) string {
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		st, err := statOpen(f)
		if err != nil || st.FileID == "" {
			t.Fatalf("%s: %+v, %v", p, st, err)
		}
		return st.FileID
	}
	a1, a2, b1 := id(a), id(a), id(b)
	if a1 != a2 || a1 == b1 {
		t.Errorf("a %s, a %s, b %s", a1, a2, b1)
	}
}

// SIGTERM during the hash ends it, and nothing is remembered.
func TestModelCheckCancelled(t *testing.T) {
	m := newModelRig(t, strings.Repeat("x", 3*hashChunk))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.check(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if len(readModelCache(m.dir)) != 0 {
		t.Error("remembered")
	}
	// Cancelled after the hash has started: it ends at the next chunk, not at the end of the file
	// (this one has none).
	ctx, cancel = context.WithCancel(context.Background())
	endless := readerFunc(func(p []byte) (int, error) { cancel(); return len(p), nil })
	done := make(chan error, 1)
	go func() { _, err := hashFile(ctx, endless); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("mid-hash: got %v", err)
		}
	case <-testkit.After(5 * time.Second):
		t.Fatal("the hash did not stop when cancelled mid-file")
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// Pilots on several GPUs of one machine check their files at the same time, some the same file:
// every check passes, and no file's entry is lost.
func TestModelCheckConcurrentPilots(t *testing.T) {
	const files, pilotsPerFile = 4, 3
	for round := 0; round < 5; round++ {
		dir := t.TempDir()
		var ms []*modelRig
		for i := 0; i < files; i++ {
			m := newModelRig(t, "GGUF "+strconv.Itoa(i))
			m.dir = dir
			ms = append(ms, m)
		}
		var wg sync.WaitGroup
		for _, m := range ms {
			for j := 0; j < pilotsPerFile; j++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if err := m.check(context.Background()); err != nil {
						t.Error(err)
					}
				}()
			}
		}
		wg.Wait()
		c := readModelCache(dir)
		for _, m := range ms {
			if p, ok := c[filepath.Clean(m.path)]; !ok || p.SHA256 != m.pin.SHA256 {
				t.Fatalf("round %d: %s not remembered: %+v", round, m.path, c)
			}
			if strings.Contains(m.log.String(), "not remembered") {
				t.Errorf("round %d:\n%s", round, m.log.String())
			}
		}
		if left, _ := filepath.Glob(filepath.Join(dir, "*.lock")); len(left) != 0 {
			t.Fatalf("lock left behind: %v", left)
		}
		if left, _ := filepath.Glob(filepath.Join(dir, ".model-checks-*")); len(left) != 0 {
			t.Fatalf("temporary file left behind: %v", left)
		}
	}
}

// The cache keeps the newest modelCacheMax files.
func TestModelCacheBounded(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for i := 0; i < modelCacheMax+3; i++ {
		if err := rememberModel(dir, "f"+strconv.Itoa(i), modelPass{SHA256: "s", At: now.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	c := readModelCache(dir)
	if _, ok := c["f2"]; len(c) != modelCacheMax || ok {
		t.Errorf("%d entries, f2 kept %v", len(c), ok)
	}
	os.WriteFile(filepath.Join(dir, modelCacheFile), []byte("junk"), 0o644)
	if len(readModelCache(dir)) != 0 {
		t.Error("junk read as entries")
	}
}

// probes counts the pilot's device listings (llama-server --list-devices: the engine's binary runs).
func probes(r *rig) *atomic.Int32 {
	var n atomic.Int32
	orig := r.d.Devices
	r.d.Devices = func(ctx context.Context, cmd engine.Command) (Device, error) {
		n.Add(1)
		return orig(ctx, cmd)
	}
	return &n
}

// A pilot whose model file is not its tier's pinned one ends before anything of the engine runs,
// even its device listing: reason engine, exit 1, never connected, the SHA-256s in the summary.
// With the real pins, a file of no tier's size is refused the same way, without reading it.
func TestModelRefused(t *testing.T) {
	newEngine := func(r *rig, started *atomic.Bool) {
		orig := r.d.NewEngine
		r.d.NewEngine = func(cmd engine.Command, s setup.EngineSettings, out io.Writer, onExit func(error, time.Duration)) Engine {
			started.Store(true)
			return orig(cmd, s, out, onExit)
		}
	}
	t.Run("sha256", func(t *testing.T) {
		r := newRig(t)
		r.o.EngineDir = filepath.Join(r.slot, "engine")
		r.d.ModelPin = func(t setup.Tier) setup.Model {
			t.Model.Size, t.Model.SHA256 = 4, sha256Hex("GGUG")
			return t.Model
		}
		var started atomic.Bool
		newEngine(r, &started)
		probed := probes(r)
		refused(t, r, ReasonEngine, "the model file's SHA-256 is "+sha256Hex("GGUF"))
		if started.Load() || r.speedRuns.Load() != 0 {
			t.Error("the engine was started")
		}
		if probed.Load() != 0 {
			t.Error("the engine listed its devices before the model file was checked")
		}
		if !strings.Contains(r.logs(), "checking the model file's SHA-256") {
			t.Errorf("log:\n%s", r.logs())
		}
	})
	t.Run("no tier's file", func(t *testing.T) {
		r := newRig(t)
		r.d.ModelPin = nil
		var started atomic.Bool
		newEngine(r, &started)
		probed := probes(r)
		refused(t, r, ReasonEngine, "the model file has 4 bytes; the standard tier's file has "+
			strconv.FormatInt(tierNamed(t, "standard").Model.Size, 10)+", the big tier's file has")
		if started.Load() || probed.Load() != 0 {
			t.Error("the engine was run")
		}
	})
}

// A pilot with the pinned file checks it once: the next pilot on the same file uses the check.
func TestModelCheckedOncePerFile(t *testing.T) {
	dir := t.TempDir() // the engine folder, which the bundle's unpacking makes
	prev := ""
	for i, want := range []string{"checking the model file's SHA-256", "model file checked before"} {
		r := newRig(t)
		r.o.EngineDir = dir
		r.o.IdleExit = 200 * time.Millisecond
		if i == 1 {
			r.o.Model = prev
		}
		prev = r.o.Model
		if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonIdle {
			t.Fatalf("pilot %d: %+v\n%s", i, res, r.logs())
		}
		if !strings.Contains(r.logs(), want) {
			t.Errorf("pilot %d: no %q in the log:\n%s", i, want, r.logs())
		}
	}
}

// A wrapper killed without a SIGTERM while the pilot hashes its model file: the pilot stops at
// once, as for SIGTERM, rather than read the rest of the file as an orphan.
func TestModelCheckWrapperGone(t *testing.T) {
	r := newRig(t)
	const size = 16 << 30 // sparse: seconds to hash
	r.o.Model = sparseModel(t, r.slot, size)
	r.d.ModelPin = func(t setup.Tier) setup.Model {
		t.Model.Size, t.Model.SHA256 = size, sha256Hex("not this")
		return t.Model
	}
	var calls atomic.Int32
	r.d.Parent = func() int {
		if calls.Add(1) == 1 {
			return 4242 // the wrapper, when the pilot starts
		}
		return 1
	}
	probed := probes(r)
	start := time.Now()
	res := wait(t, r.run(context.Background()), 30*time.Second)
	if res.Reason != ReasonSigterm || res.Code != 0 {
		t.Fatalf("result %+v, want sigterm; log:\n%s", res, r.logs())
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("stopped after %s: the hash went on", took)
	}
	if probed.Load() != 0 {
		t.Error("the engine listed its devices")
	}
	if !strings.Contains(r.logs(), "the wrapper is gone") {
		t.Errorf("log:\n%s", r.logs())
	}
}
