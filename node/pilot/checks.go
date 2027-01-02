// The checks a pilot makes before it serves, since no installer ran on the volunteer's machine:
// which tier it serves, whether the card the BOINC client assigned can hold that tier, and
// whether the card is fast enough (the installer's speed floor).
//
// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
)

// TierAuto picks the tier from the model file the pilot was given (each tier has its own file),
// and from the card when the file is none of the tiers' files.
const TierAuto = "auto"

// Device is the card as the engine sees it, from `llama-server --list-devices` under the task's
// environment, which with CUDA holds the CUDA_VISIBLE_DEVICES the BOINC client assigned (job.xml);
// parseDevices picks it. Memory is in MiB.
type Device struct {
	Name     string // the engine's device name ("CUDA0", "Vulkan0")
	Desc     string // the card ("NVIDIA GeForce RTX 4080")
	TotalMiB int
	FreeMiB  int
	Cards    int // with Vulkan, the identical AMD cards it was picked from, when there are several; else 0
	Card     int // its place among them, from 0
	// Cap is the card's compute capability ("7.5") with CUDA, from the engine's own log of the listing
	// (cudaDeviceLine); "" when it did not say.
	Cap string
}

// deviceLine is one line of llama.cpp's --list-devices ("  %s: %s (%zu MiB, %zu MiB free)",
// common/arg.cpp; the same in the node's bundles).
var deviceLine = regexp.MustCompile(`^\s+(\S+): (.+) \((\d+) MiB, (\d+) MiB free\)\s*$`)

// cudaDeviceLine is the line ggml's CUDA backend logs for each device it finds, on stderr, before the
// listing ("  Device 0: NVIDIA TITAN RTX, compute capability 7.5, VMM: yes, VRAM: 24217 MiB";
// ggml-cuda.cu, ggml_cuda_init): its number is the one in the listing's name (CUDA0).
var cudaDeviceLine = regexp.MustCompile(`\bDevice (\d+): .*, compute capability (\d+\.\d+), VMM: `)

// cudaCap is the compute capability ggml's log gives for the device named name (CUDA<n>), or "".
func cudaCap(log []byte, name string) string {
	n, ok := strings.CutPrefix(name, "CUDA")
	if !ok {
		return ""
	}
	for _, m := range cudaDeviceLine.FindAllSubmatch(log, -1) {
		if string(m[1]) == n {
			return string(m[2])
		}
	}
	return ""
}

// parseDevices returns the card to use from --list-devices' output: with CUDA the first device
// listed (CUDA_VISIBLE_DEVICES leaves only the assigned card), with Vulkan pickVulkan's.
func parseDevices(out []byte, b setup.Backend) (Device, error) {
	return pickFor(b)(listedDevices(out))
}

// pickFor is how the backend chooses the card from those listed.
func pickFor(b setup.Backend) func([]Device) (Device, error) {
	if b == setup.Vulkan {
		// The wrapper puts the assigned card's number here for every app version (job.xml).
		return func(devs []Device) (Device, error) { return pickVulkan(devs, os.Getenv("CUDA_VISIBLE_DEVICES")) }
	}
	return func(devs []Device) (Device, error) {
		if len(devs) == 0 {
			return Device{}, errNoGPU
		}
		return devs[0], nil
	}
}

// pickVulkan is the AMD card to run on. Vulkan lists every GPU, integrated graphics too, which
// share the machine's RAM and so report more memory than a card has. assigned is the device number the
// BOINC client gave the task: it counts OpenCL's AMD devices, whose order may not be Vulkan's. Among
// identical cards that does not matter, as tasks with different numbers get different cards (another
// project's task may then share a card with this one). Among different cards it could be the wrong one: refused.
// The number may count integrated graphics too (1 and 2 for two cards behind them), so it wraps around;
// where that gives two tasks one card, the second finds no free memory there (checkCard).
func pickVulkan(devs []Device, assigned string) (Device, error) {
	var cards []Device
	var other []string
	for _, d := range devs {
		if setup.DiscreteAMD(d.Desc) {
			cards = append(cards, d)
		} else {
			other = append(other, d.Desc)
		}
	}
	switch {
	case len(cards) == 1:
		return cards[0], nil
	case len(cards) > 1:
		for _, c := range cards[1:] {
			if c.Desc != cards[0].Desc || c.TotalMiB != cards[0].TotalMiB {
				return Device{}, fmt.Errorf("the machine has %d AMD graphics cards that are not the same (%s, %d MiB; %s, %d MiB); the node supports several only when they are identical",
					len(cards), cards[0].Desc, cards[0].TotalMiB, c.Desc, c.TotalMiB)
			}
		}
		n, err := strconv.Atoi(assigned)
		if err != nil || n < 0 {
			return Device{}, fmt.Errorf("the machine has %d AMD graphics cards, and the BOINC client gave no device number (%q)", len(cards), assigned)
		}
		n %= len(cards)
		card := cards[n]
		card.Cards, card.Card = len(cards), n
		return card, nil
	case len(other) > 0:
		return Device{}, noAMDCard("the engine lists no AMD graphics card, only " + strings.Join(other, ", ") + "; integrated graphics cannot run the model")
	}
	return Device{}, noAMDCard("the engine lists no GPU (is the AMD driver installed, with Vulkan?)")
}

// noAMDCard is errNoGPU with Vulkan's words.
type noAMDCard string

func (e noAMDCard) Error() string        { return string(e) }
func (e noAMDCard) Is(target error) bool { return target == errNoGPU }

// listedDevices are the devices in --list-devices' output, which follow its "Available devices:" line.
func listedDevices(out []byte) []Device {
	var devs []Device
	sc := bufio.NewScanner(bytes.NewReader(out))
	listed := false
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "Available devices:" {
			listed = true
			continue
		}
		if !listed {
			continue
		}
		m := deviceLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		total, err1 := strconv.Atoi(m[3])
		free, err2 := strconv.Atoi(m[4])
		if err1 != nil || err2 != nil {
			continue
		}
		devs = append(devs, Device{Name: m[1], Desc: strings.TrimSpace(m[2]), TotalMiB: total, FreeMiB: free})
	}
	return devs
}

// errNoGPU: the engine ran and listed no GPU.
var errNoGPU = errors.New("the engine lists no GPU (is the NVIDIA driver installed, and did the BOINC client assign a GPU?)")

// listDevicesWait bounds `llama-server --list-devices` (it initialises CUDA, a few seconds).
const listDevicesWait = time.Minute

// listDevices runs the engine with --list-devices in the engine's own environment, and in cmd's
// Sandbox when it has one. Its own messages go to out (the engine's log, which stays on the
// machine), never into the error: the pilot's log is shown on the project's public result page,
// and a loader error names local paths (a failed start's error keeps only their last elements).
// errNoGPU when the engine ran and listed none; that error, and the one of an engine that ran and
// failed, is a listingError, whose digest says what of those messages the public log may hold.
func listDevices(ctx context.Context, cmd engine.Command, b setup.Backend, pick func([]Device) (Device, error), out io.Writer) (Device, error) {
	if pick == nil {
		pick = pickFor(b)
	}
	ctx, cancel := context.WithTimeout(ctx, listDevicesWait)
	defer cancel()
	c := engine.Command{Path: cmd.Path, Args: []string{"--list-devices"}, Env: cmd.Env, Dir: cmd.Dir, Sandbox: cmd.Sandbox}
	if b == setup.Vulkan {
		c.Env = append(slices.Clip(c.Env), envListVerbosity) // on stderr: what is parsed stays as it was
	}
	var stdout, stderr syncBuffer // a process that cannot be stopped may still write after Run
	errOut := io.Writer(&stderr)
	if out != nil {
		errOut = io.MultiWriter(&stderr, out) // the buffer first: a failing engine.log stops MultiWriter
	}
	err := engine.Run(ctx, c, &stdout, errOut)
	listed := stdout.Bytes()
	if out != nil {
		out.Write(listed)
	}
	// Why it listed no usable GPU, for the public log (listdigest.go).
	digest := func() listDigest {
		files := ""
		if runtime.GOOS == "windows" {
			files = bundleFiles(b, filepath.Dir(c.Path), systemLibDir())
		}
		return digestListing(append(append(listed, '\n'), stderr.Bytes()...), b, assignedShape(c.Env), files)
	}
	if d, perr := pick(listedDevices(listed)); perr == nil {
		if b == setup.CUDA {
			d.Cap = cudaCap(stderr.Bytes(), d.Name)
		}
		return d, nil
	} else if err == nil {
		if errors.Is(perr, errNoGPU) {
			return Device{}, &listingError{err: perr, digest: digest()}
		}
		return Device{}, perr
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return Device{}, &listingError{digest: digest(),
			err: fmt.Errorf("the engine could not list the GPUs (%s; its messages are in engine.log)", ee.ProcessState)}
	}
	if ctx.Err() != nil {
		return Device{}, fmt.Errorf("the engine could not list the GPUs within %s", listDevicesWait)
	}
	if out != nil {
		fmt.Fprintf(out, "the engine could not be started to list the GPUs: %v\n", err)
	}
	return Device{}, fmt.Errorf("the engine could not be started to list the GPUs: %s", basePaths(err.Error()))
}

// localPath is an absolute path in an error message; winPath one on Windows (a drive letter or a
// \\server\share, then folders separated by backslashes or slashes). Windows folder names often
// have spaces (C:\Users\Alice Smith\...): a folder may have them, up to the last separator; only
// the last element ends at a space.
var (
	localPath = regexp.MustCompile(`(/[^/\s:'"]+)+/([^/\s:'"]*)`)
	winPath   = regexp.MustCompile(`(?:[A-Za-z]:|\\\\[^\\/\s:'"]+)(?:[\\/][^\\/:'"\r\n]*)*[\\/]([^\\/\s:'"]*)`)
)

// basePaths keeps only the last element of each absolute path in s, for the pilot's log, which is
// public: the folders above can name the volunteer (C:\Users\<name>\...).
func basePaths(s string) string {
	return localPath.ReplaceAllString(winPath.ReplaceAllString(s, `...\$1`), ".../$2")
}

// pickTier chooses the tier: the one named (of any family: tier names are unique, so the name
// implies the family), or with TierAuto the tier whose model file has the model's size (of any
// family), else the card's tier in the default family. It says how it chose ("flag", "file" or "card").
func pickTier(name string, modelSize int64, d Device) (setup.Tier, string, error) {
	if name != TierAuto {
		t, ok := setup.TierByNameAll(name)
		if !ok {
			return setup.Tier{}, "", fmt.Errorf("unknown tier %q", name)
		}
		return t, "flag", nil
	}
	for _, t := range setup.AllTiers {
		if t.Model.Size == modelSize {
			return t, "file", nil
		}
	}
	t, ok := setup.TierForTotal(d.TotalMiB)
	if !ok {
		return setup.Tier{}, "", fmt.Errorf("the GPU (%s) has %d MiB of memory; the network needs a card with 16 GB or more", d.Desc, d.TotalMiB)
	}
	return t, "card", nil
}

// checkBuild refuses an engine older than tier t's family needs (its bundle's BUILD-INFO names the
// llama.cpp release; an engine without one, a llama-server given by hand, counts as too old for a
// family with a requirement), as the installed node does (setup.Family.BuildTooOld).
func checkBuild(t setup.Tier, exe string) error {
	build, _ := setup.LlamaBuildNumber(setup.BuildInfoTag(setup.ReadBuildInfo(exe)))
	if need, have, old := t.Family.BuildTooOld(build); old {
		return fmt.Errorf("the %s tier (model family %s) needs llama.cpp b%d or newer; this engine bundle is %s: the app version's engine is too old for the task",
			t.Name, t.Family, need, have)
	}
	return nil
}

// sizedBuildCheck is checkBuild before the hash with TierAuto: when every tier whose pinned file has the
// model's size needs a newer engine than exe, the first of their refusals; nil when any of them runs on
// it, or none has that size (the hash refuses the file then).
func sizedBuildCheck(pins []tierPin, size int64, exe string) error {
	var first error
	for _, p := range pins {
		if p.Size != size {
			continue
		}
		t, ok := setup.TierByNameAll(p.Tier)
		if !ok {
			continue
		}
		err := checkBuild(t, exe)
		if err == nil {
			return nil
		}
		if first == nil {
			first = err
		}
	}
	return first
}

// checkCard refuses a card that cannot hold the tier: too small a card (the tier came from the
// model file the task brought), or too little free memory now (the installer's check: other
// programs hold memory on the card, such as a desktop).
func checkCard(t setup.Tier, d Device) error {
	if d.TotalMiB < t.MinTotalMiB {
		return fmt.Errorf("the GPU (%s) has %d MiB of memory; the %s tier (%s) needs a card with at least %d MiB",
			d.Desc, d.TotalMiB, t.Name, t.Text(), t.MinTotalMiB)
	}
	if d.FreeMiB < t.MinFreeMiB {
		return fmt.Errorf("the GPU (%s) has %d MiB free of %d; the %s tier (%s) needs %d MiB free: other programs hold memory on it (a desktop, a game, another GPU task)",
			d.Desc, d.FreeMiB, d.TotalMiB, t.Name, t.Text(), t.MinFreeMiB)
	}
	return nil
}

// speedTest is the installer's speed test against the engine at base, with its API key
// (setup.SpeedTest).
func speedTest(ctx context.Context, c *http.Client, base, key string, promptTokens, nPredict int) (setup.Speed, error) {
	return setup.SpeedTest(ctx, setup.HTTPEngine{BaseURL: base, Client: c, Key: key}, promptTokens, nPredict)
}

// waitHealthy waits until the engine at base answers /health with 200 (it answers 503 while it
// loads the model), at most d. It stops when ctx ends. llama-server answers /health without its
// API key; the pilot sends it anyway, as on every request to the engine.
func waitHealthy(ctx context.Context, c *http.Client, base, key string, d, poll time.Duration) error {
	if c == nil {
		c = http.DefaultClient
	}
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", nil)
		req.Header.Set("Authorization", "Bearer "+key)
		if resp, err := c.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

// speedCacheFile, in the engine folder (the BOINC project folder), remembers passed speed tests
// for speedCacheFor, so that a task the client restarts, and the next pilots on the same card,
// do not test again. A refusal below the floor is remembered too, for slowCacheFor and for that one
// card (the BOINC device it was given): the next pilots BOINC sends for it refuse at once, before
// they load the model, instead of spending minutes of the GPU on a test that fails again (at 3
// tokens/s the 32k-token prompt alone takes over 3 minutes). Short, since a refusal may have a
// passing cause, another program on the card during the test; after it the card is tested again.
const (
	speedCacheFile = "speed-checks.json"
	speedCacheFor  = 7 * 24 * time.Hour
	slowCacheFor   = 6 * time.Hour
	speedCacheMax  = 32
)

type speedPass struct {
	TPS float64   `json:"tps"`
	At  time.Time `json:"at"`
	// A refusal's: the memory other programs held on the card, in MiB, and when it was counted (othersDuring,
	// othersBefore); none when it was not counted or was less than othersMaterialMiB (othersOn).
	OthersMiB  int    `json:"others_mib,omitempty"`
	OthersWhen string `json:"others_when,omitempty"`
}

// othersMaterialMiB is the least memory of other programs on the card that a refusal names: below it is
// a desktop's, and no reason for a slow card.
const othersMaterialMiB = 1024

// When the other programs' memory was counted: during the speed test, by the operating system per
// process, or before the engine loaded the model, as the memory the card did not offer then.
const (
	othersDuring = "during"
	othersBefore = "before"
)

// othersOn is the memory other programs held on the card dev for a refusal, and when it was counted
// (speedPass.OthersWhen); 0 and "" when it was not counted or is not material. during is their memory
// during the speed test, -1 when the system does not count it per process: Windows does (gpuinst.go);
// Linux's sysfs counts the card's memory only, the engine's included (gpuuse_linux.go), and CUDA is not
// watched. Without it, it is what the card's listing before the engine loaded did not offer (total minus
// free, chooseTier's Device): every program's but the engine's, which did not run yet.
func othersOn(during int, dev Device) (int, string) {
	mib, when := during, othersDuring
	if during < 0 {
		mib, when = dev.TotalMiB-dev.FreeMiB, othersBefore
	}
	if mib < othersMaterialMiB || dev.TotalMiB <= 0 {
		return 0, ""
	}
	return mib, when
}

// gb is MiB in GB with one decimal, as a card's memory is written (16 GB).
func gb(mib int) string { return strconv.FormatFloat(float64(mib)/1024, 'f', 1, 64) }

// speedKey names one card, tier and engine for the cache. Of several identical AMD cards each has its
// own: one may be slower, behind a narrower slot for example. It is the card's place among them, as Vulkan's
// name for it (Vulkan1) changes when another GPU comes or goes.
func speedKey(d Device, tier, engineID string) string {
	k := fmt.Sprintf("%s|%d|%s|%s", d.Desc, d.TotalMiB, tier, engineID)
	if d.Cards > 1 {
		k += "|card=" + strconv.Itoa(d.Card)
	}
	return k
}

// slowKey names a refusal of one card, tier and engine for the cache: also by the BOINC device the
// card is (gpu, the CUDA_VISIBLE_DEVICES the client assigned, or Vulkan's device name), so that one slow card of a machine
// does not stop its other cards of the same model.
func slowKey(d Device, tier, engineID, gpu string) string {
	return "slow|" + speedKey(d, tier, engineID) + "|gpu=" + gpu
}

// engineID names the engine for the cache: the unpacked bundle's folder (named after the archive,
// which is named after its SHA-256), else the program's path, size and time.
func engineID(o Options, exe string) string {
	if o.LlamaServer == "" && o.EngineArchive != "" {
		return strings.TrimSuffix(strings.TrimSuffix(filepath.Base(o.EngineArchive), ".xz"), ".tar")
	}
	if fi, err := os.Stat(exe); err == nil {
		return fmt.Sprintf("%s|%d|%d", exe, fi.Size(), fi.ModTime().UnixNano())
	}
	return exe
}

func readSpeedCache(dir string) map[string]speedPass {
	m := map[string]speedPass{}
	if dir == "" {
		return m
	}
	if b, err := os.ReadFile(filepath.Join(dir, speedCacheFile)); err == nil {
		if json.Unmarshal(b, &m) != nil || m == nil { // junk, or "null"
			m = map[string]speedPass{}
		}
	}
	return m
}

// cachedPass returns the pass remembered for key, if it is recent.
func cachedPass(dir, key string, now time.Time) (speedPass, bool) {
	p, ok := readSpeedCache(dir)[key]
	if !ok || now.Sub(p.At) >= speedCacheFor || now.Before(p.At.Add(-time.Hour)) || p.TPS <= 0 {
		return speedPass{}, false
	}
	return p, true
}

// cachedSlow returns the refusal remembered for key (a slowKey), if it is recent.
func cachedSlow(dir, key string, now time.Time) (speedPass, bool) {
	p, ok := readSpeedCache(dir)[key]
	if !ok || now.Sub(p.At) >= slowCacheFor || now.Before(p.At.Add(-time.Hour)) {
		return speedPass{}, false
	}
	return p, true
}

// rememberPass records a pass for key, and forgets the refusal slow (a slowKey) of the same card.
func rememberPass(dir, key, slow string, p speedPass) error {
	return rememberSpeed(dir, key, p, slow)
}

// rememberSlow records a refusal for key (a slowKey).
func rememberSlow(dir, key string, p speedPass) error {
	return rememberSpeed(dir, key, p, "")
}

// The cache's lock: pilots on other GPUs of the same machine read, change and replace the file at
// the same time, and without it the last one would drop the others' entries. A lock file made with
// O_EXCL (any platform); one older than speedLockStale was left by a pilot that died holding it.
const (
	speedLockWait  = 5 * time.Second
	speedLockStale = 30 * time.Second
	speedLockPoll  = 10 * time.Millisecond
)

// lockBusy reports whether err, from creating the lock file, means another pilot holds the lock (or
// is just letting it go) rather than a real failure. On Windows creating a file that another pilot
// is deleting fails with "access denied" (it is pending deletion), and one it still has open can fail
// with a sharing violation; both pass within milliseconds. Something else in the lock's place (a
// folder: Linux says "exists", Windows "is a directory") holds it too, and is stale like a lock file
// left behind. A real permission problem then ends as the wait's timeout, an error the caller only
// logs.
func lockBusy(err error) bool {
	return errors.Is(err, fs.ErrExist) || errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EISDIR) || lockBusyOS(err)
}

// lockSpeedCache takes the speed cache's lock in dir; the function it returns lets it go.
func lockSpeedCache(dir string) (func(), error) { return lockCache(dir, speedCacheFile) }

// lockCache takes the lock of the cache file name in dir (the speed cache, the model checks); the
// function it returns lets it go.
func lockCache(dir, name string) (func(), error) { return lockCacheWait(dir, name, speedLockWait) }

// lockCacheWait is lockCache waiting at most wait. A stale lock it cannot remove (a folder in its
// place, a file it may not delete) counts as busy: it waits for it, sleeping between tries, and
// gives up at the deadline.
func lockCacheWait(dir, name string, wait time.Duration) (func(), error) {
	lock := filepath.Join(dir, name+".lock")
	end := time.Now().Add(wait)
	for {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			f.Close()
			return func() { os.Remove(lock) }, nil
		}
		if !lockBusy(err) {
			return nil, err
		}
		if fi, serr := os.Stat(lock); serr == nil && time.Since(fi.ModTime()) > speedLockStale {
			// Left by a pilot that died holding it.
			if rerr := os.Remove(lock); rerr == nil || errors.Is(rerr, fs.ErrNotExist) {
				continue
			}
		}
		if time.Now().After(end) {
			return nil, fmt.Errorf("%s stayed locked for %s", name, wait)
		}
		time.Sleep(speedLockPoll)
	}
}

// writeCache replaces the cache file name in dir with b, through a temporary file and a rename, so
// that a reader never sees half of it. The caller holds its lock. On Windows the rename fails
// while a pilot that does not take the lock (a reader) has the file open; that passes within
// milliseconds, so a busy rename (access denied, a sharing violation) is tried again for a while.
// An existing folder in the file's place is no such wait: that fails at once.
func writeCache(dir, name string, b []byte) error {
	f, err := os.CreateTemp(dir, "."+strings.TrimSuffix(name, ".json")+"-*")
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		end := time.Now().Add(speedLockWait)
		for {
			err = os.Rename(f.Name(), filepath.Join(dir, name))
			if err == nil || !(errors.Is(err, fs.ErrPermission) || lockBusyOS(err)) || time.Now().After(end) {
				break
			}
			time.Sleep(speedLockPoll)
		}
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// rememberSpeed records p for key and deletes forget, dropping expired entries (and the oldest beyond
// speedCacheMax), under the cache's lock. The file is replaced whole (writeCache).
func rememberSpeed(dir, key string, p speedPass, forget string) error {
	if dir == "" {
		return nil
	}
	unlock, err := lockSpeedCache(dir)
	if err != nil {
		return err
	}
	defer unlock()
	m := readSpeedCache(dir)
	for k, v := range m {
		if p.At.Sub(v.At) >= speedCacheFor {
			delete(m, k)
		}
	}
	if forget != "" {
		delete(m, forget)
	}
	m[key] = p
	for len(m) > speedCacheMax {
		oldest := ""
		for k, v := range m {
			if oldest == "" || v.At.Before(m[oldest].At) {
				oldest = k
			}
		}
		delete(m, oldest)
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return writeCache(dir, speedCacheFile, b)
}

// syncBuffer is a bytes.Buffer that one goroutine may write while another reads a copy.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

// Bytes is a copy of what was written so far.
func (s *syncBuffer) Bytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Clone(s.b.Bytes())
}
