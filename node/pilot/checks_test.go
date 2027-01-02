// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
)

var (
	card4080 = Device{Name: "CUDA0", Desc: "NVIDIA GeForce RTX 4080", TotalMiB: 16375, FreeMiB: 15800}
	card3090 = Device{Name: "CUDA0", Desc: "NVIDIA GeForce RTX 3090", TotalMiB: 24135, FreeMiB: 23800}
)

func tierNamed(t *testing.T, name string) setup.Tier {
	t.Helper()
	tr, ok := setup.TierByNameAll(name)
	if !ok {
		t.Fatalf("no tier %s", name)
	}
	return tr
}

// --list-devices' output as llama.cpp prints it: ggml's own lines on stderr, the list on stdout.
func TestParseDevices(t *testing.T) {
	good := "Available devices:\n  CUDA0: NVIDIA GeForce RTX 4080 (16375 MiB, 15800 MiB free)\n"
	d, err := parseDevices([]byte(good), setup.CUDA)
	if err != nil || d != card4080 {
		t.Fatalf("%+v %v", d, err)
	}
	two := "ggml_cuda_init: found 2 CUDA devices\nAvailable devices:\n  CUDA0: NVIDIA GeForce RTX 3090 (24135 MiB, 23800 MiB free)\n" +
		"  CUDA1: NVIDIA GeForce RTX 4080 (16375 MiB, 15800 MiB free)\n"
	if d, err := parseDevices([]byte(two), setup.CUDA); err != nil || d != card3090 {
		t.Errorf("two devices: %+v %v, want the first", d, err)
	}
	for name, out := range map[string]string{
		"empty":          "",
		"no devices":     "Available devices:\n",
		"no header":      "  CUDA0: NVIDIA GeForce RTX 4080 (16375 MiB, 15800 MiB free)\n",
		"junk":           "Available devices:\n  CUDA0: NVIDIA GeForce RTX 4080 (lots of memory)\n",
		"number too big": "Available devices:\n  CUDA0: X (99999999999999999999999 MiB, 1 MiB free)\n",
	} {
		if d, err := parseDevices([]byte(out), setup.CUDA); err == nil {
			t.Errorf("%s: %+v, want an error", name, d)
		}
	}
}

func TestPickTier(t *testing.T) {
	std, big := tierNamed(t, "standard"), tierNamed(t, "big")
	for _, c := range []struct {
		name string
		flag string
		size int64
		dev  Device
		want string
		how  string
	}{
		{"Q3 file", TierAuto, std.Model.Size, card3090, "standard", "file"}, // a 24 GB host that took a 16 GB task
		{"IQ4_XS file", TierAuto, big.Model.Size, card4080, "big", "file"},  // checkCard refuses it later
		{"other file, 16 GB card", TierAuto, 4, card4080, "standard", "card"},
		{"other file, 24 GB card", TierAuto, 4, card3090, "big", "card"},
		{"flag", "standard", big.Model.Size, card3090, "standard", "flag"},
	} {
		tr, how, err := pickTier(c.flag, c.size, c.dev)
		if err != nil || tr.Name != c.want || how != c.how {
			t.Errorf("%s: %s %s %v, want %s %s", c.name, tr.Name, how, err, c.want, c.how)
		}
	}
	if _, _, err := pickTier(TierAuto, 4, Device{Desc: "small", TotalMiB: 12000, FreeMiB: 11000}); err == nil {
		t.Error("a 12 GB card with an unknown file got a tier")
	}
	if _, _, err := pickTier("huge", 4, card3090); err == nil {
		t.Error("an unknown tier name was taken")
	}
}

func TestCheckCard(t *testing.T) {
	std, big := tierNamed(t, "standard"), tierNamed(t, "big")
	if err := checkCard(std, card4080); err != nil {
		t.Errorf("4080, standard: %v", err)
	}
	if err := checkCard(big, card3090); err != nil {
		t.Errorf("3090, big: %v", err)
	}
	err := checkCard(big, card4080)
	if err == nil || !strings.Contains(err.Error(), "16375 MiB") || !strings.Contains(err.Error(), "big tier") {
		t.Errorf("4080, big: %v", err)
	}
	busy := card4080
	busy.FreeMiB = 13000 // a desktop of about 3 GB on the card
	if err := checkCard(std, busy); err == nil || !strings.Contains(err.Error(), "13000 MiB free") {
		t.Errorf("busy 4080, standard: %v", err)
	}
	edge := card4080
	edge.FreeMiB = std.MinFreeMiB
	if err := checkCard(std, edge); err != nil {
		t.Errorf("exactly the free memory needed: %v", err)
	}
}

// sparseModel makes a model file of the given size without writing it.
func sparseModel(t *testing.T, dir string, size int64) string {
	t.Helper()
	p := filepath.Join(dir, "model-sized.gguf")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return p
}

// pinnedModel gives the rig a file of the tier's size, checked against its real pin before (the
// sparse file is not the model, and the check comes before the card's).
func pinnedModel(t *testing.T, r *rig, tier string) {
	t.Helper()
	r.o.Model = sparseModel(t, r.slot, tierNamed(t, tier).Model.Size)
	r.o.EngineDir = filepath.Join(r.slot, "engine")
	r.d.ModelPin = nil
	seedModelCheck(t, r.o.EngineDir, r.o.Model, tierNamed(t, tier).Model)
}

// helloModel is the model entry the pilot announced to the gateway.
func helloModel(t *testing.T, g *gateway) map[string]any {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.frames) == 0 {
		t.Fatal("no hello")
	}
	var h struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(g.frames[0], &h); err != nil || len(h.Models) != 1 {
		t.Fatalf("hello %s: %v", g.frames[0], err)
	}
	return h.Models[0]
}

// A 16 GB card with the Q3 task serves the standard tier, under its own model name and context.
// Its file's check against the real pin was remembered (the sparse file is not the model).
func TestStandardTierFromModelFile(t *testing.T) {
	r := newRig(t)
	r.dev = card4080
	r.o.Model = sparseModel(t, r.slot, tierNamed(t, "standard").Model.Size)
	r.o.EngineDir = filepath.Join(r.slot, "engine")
	r.d.ModelPin = nil
	seedModelCheck(t, r.o.EngineDir, r.o.Model, tierNamed(t, "standard").Model)
	r.o.IdleExit = 300 * time.Millisecond
	ch := r.run(context.Background())
	connected(t, r.gw)
	m := helloModel(t, r.gw)
	if m["name"] != "qwen3.8-27b-q3" || m["ctx"] != float64(81920) {
		t.Errorf("model entry %v, want qwen3.8-27b-q3 with 81920", m)
	}
	if res := wait(t, ch, 10*time.Second); res.Reason != ReasonIdle {
		t.Fatalf("result %+v", res)
	}
	if s := r.summary(); s.Tier != "standard" || s.SpeedTPS != 40 {
		t.Errorf("summary %+v", s)
	}
	if !strings.Contains(r.logs(), "chosen_by=file") {
		t.Errorf("log does not say how the tier was chosen:\n%s", r.logs())
	}
	if !strings.Contains(r.logs(), "model file checked before") {
		t.Errorf("the remembered model check was not used:\n%s", r.logs())
	}
}

// A file that is no tier's takes the card's tier: the big one on a 24 GB card.
func TestTierFromCard(t *testing.T) {
	r := newRig(t)
	r.o.IdleExit = 300 * time.Millisecond
	ch := r.run(context.Background())
	connected(t, r.gw)
	if m := helloModel(t, r.gw); m["name"] != "qwen3.8-27b" || m["ctx"] != float64(196608) {
		t.Errorf("model entry %v", m)
	}
	wait(t, ch, 10*time.Second)
	if !strings.Contains(r.logs(), "chosen_by=card") {
		t.Errorf("log:\n%s", r.logs())
	}
}

// refused runs a pilot that must not serve: exit 1, never connected, the reason in its summary.
func refused(t *testing.T, r *rig, reason, says string) {
	t.Helper()
	res := wait(t, r.run(context.Background()), 15*time.Second)
	code := 1
	if (reason == ReasonSlow || reason == ReasonGPUMemory || reason == ReasonDriver || reason == ReasonCPU) && canPostpone {
		code = 0 // the task is postponed (TestSlowPostpones, TestOutOfMemoryPostpones)
	}
	if res.Reason != reason || res.Code != code {
		t.Fatalf("result %+v, want %s, %d; log:\n%s", res, reason, code, r.logs())
	}
	select {
	case <-r.gw.ready:
		t.Error("the pilot connected")
	default:
	}
	if s := r.summary(); s.Reason != reason || !strings.Contains(s.Error, says) {
		t.Errorf("summary %+v, want reason %s and %q", s, reason, says)
	}
}

// Refused before the engine starts: the big tier's file on a 16 GB card, too little free memory,
// no GPU listed.
func TestCardRefusals(t *testing.T) {
	t.Run("big file on 16 GB", func(t *testing.T) {
		r := newRig(t)
		r.dev = card4080
		pinnedModel(t, r, "big")
		refused(t, r, ReasonEngine, "needs a card with at least 23000 MiB")
	})
	t.Run("not enough free", func(t *testing.T) {
		r := newRig(t)
		r.dev = card4080
		r.dev.FreeMiB = 12000
		pinnedModel(t, r, "standard")
		refused(t, r, ReasonEngine, "12000 MiB free")
	})
	t.Run("no GPU", func(t *testing.T) {
		r := newRig(t)
		r.d.Devices = func(context.Context, engine.Command) (Device, error) {
			return Device{}, errors.New("the engine lists no GPU")
		}
		refused(t, r, ReasonEngine, "lists no GPU")
	})
	t.Run("a task that served before exits 0", func(t *testing.T) {
		r := newRig(t)
		r.dev.FreeMiB = 1000
		os.WriteFile(r.o.Checkpoint+".served", nil, 0o644)
		if res := wait(t, r.run(context.Background()), 15*time.Second); res.Code != 0 {
			t.Errorf("result %+v, want code 0", res)
		}
	})
}

// The engine lists the card outside its sandbox but not in it (a driver that needs what the
// sandbox does not allow): the pilot ends at once with no_gpu and ExitNoGPU (0 for a task that
// served before), before the engine starts, the speed test runs or it connects. A listing that
// fails in the sandbox for another reason (the sandbox, a timeout) ends it with "sandbox", exit 1,
// and that error.
func TestNoGPUInSandbox(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("the sandbox is Linux's and Windows'")
	}
	for _, c := range []struct {
		name         string
		err          error
		servedBefore bool
		reason       string
		code         int
		says         string
	}{
		{"no GPU", errNoGPU, false, ReasonNoGPU, ExitNoGPU, "CUDA does not start in the engine's sandbox"},
		{"no GPU, served before", errNoGPU, true, ReasonNoGPU, 0, "CUDA does not start in the engine's sandbox"},
		{"sandbox failed", errors.New("the engine could not be started to list the GPUs: engine sandbox: landlock rule for .../m: permission denied"),
			false, ReasonSandbox, 1, "could not list the GPUs in its sandbox: the engine could not be started to list the GPUs: engine sandbox: landlock rule"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			var calls []bool // whether each listing had a sandbox
			var mu sync.Mutex
			r.d.Devices = func(_ context.Context, cmd engine.Command) (Device, error) {
				mu.Lock()
				defer mu.Unlock()
				calls = append(calls, cmd.Sandbox != nil)
				if cmd.Sandbox != nil {
					return Device{}, c.err
				}
				return r.dev, nil
			}
			if c.servedBefore {
				os.WriteFile(r.o.Checkpoint+".served", nil, 0o644)
			}
			started := time.Now()
			res := wait(t, r.run(context.Background()), 15*time.Second)
			if res.Reason != c.reason || res.Code != c.code {
				t.Fatalf("result %+v, want %s, %d; log:\n%s", res, c.reason, c.code, r.logs())
			}
			if time.Since(started) > 10*time.Second {
				t.Errorf("took %s", time.Since(started))
			}
			mu.Lock()
			if !slices.Equal(calls, []bool{false, true}) {
				t.Errorf("listings (sandboxed or not) %v, want outside then inside", calls)
			}
			mu.Unlock()
			select {
			case <-r.gw.ready:
				t.Error("the pilot connected")
			default:
			}
			if r.eng.port != 0 || r.speedRuns.Load() != 0 {
				t.Errorf("the engine started (port %d) or the speed test ran (%d)", r.eng.port, r.speedRuns.Load())
			}
			if s := r.summary(); s.Reason != c.reason || !strings.Contains(s.Error, c.says) {
				t.Errorf("summary %+v, want %q", s, c.says)
			}
			if l := r.logs(); !strings.Contains(l, "reason="+c.reason) {
				t.Errorf("log:\n%s", l)
			}
		})
	}
}

func TestBasePaths(t *testing.T) {
	for in, want := range map[string]string{
		"engine sandbox: landlock rule for /home/alice/boinc/slots/0/model.gguf: permission denied": "engine sandbox: landlock rule for .../model.gguf: permission denied",
		"fork/exec /tmp/x/none: no such file or directory":                                          "fork/exec .../none: no such file or directory",
		"no path here":    "no path here",
		"/proc/self/task": ".../task",
		`engine sandbox: labelling C:\Users\alice\BOINC\slots\0\engine-tmp: Access is denied.`: `engine sandbox: labelling ...\engine-tmp: Access is denied.`,
		`fork/exec C:/ProgramData/BOINC/projects/x/engine/bin/llama-server.exe: not found`:     `fork/exec ...\llama-server.exe: not found`,
		`open \\nas\boinc\slots\1\x.gguf: denied`:                                              `open ...\x.gguf: denied`,
		`fork/exec C:\Users\Alice Smith\BOINC\engine\llama-server.exe: not found`:              `fork/exec ...\llama-server.exe: not found`,
		`open C:\Users\Alice Smith\BOINC\x.gguf failed`:                                        `open ...\x.gguf failed`,
		`copy C:\a b\c to D:\e f\g`:                                                            `copy ...\c to ...\g`,
	} {
		if got := basePaths(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// Below the speed floor: reason slow, the speed in the summary, never connected, and the engine stopped.
func TestSpeedFloor(t *testing.T) {
	r := newRig(t)
	r.o.EngineDir = filepath.Join(r.slot, "engine")
	os.MkdirAll(r.o.EngineDir, 0o755)
	r.speedHook = func(context.Context, string) (setup.Speed, error) {
		return setup.Speed{TPS: 11.8, PromptTokens: 32000}, nil
	}
	refused(t, r, ReasonSlow, "11.8 tokens/s")
	if s := r.summary(); s.SpeedTPS != 11.8 {
		t.Errorf("summary %+v", s)
	}
	if !r.eng.stopped.Load() {
		t.Error("the engine still runs")
	}
	if _, ok := cachedSlow(r.o.EngineDir, slowKey(r.dev, "big", engineID(r.o, r.o.LlamaServer), ""), time.Now()); !ok {
		t.Error("the refusal was not remembered")
	}
	if _, ok := cachedPass(r.o.EngineDir, speedKey(r.dev, "big", engineID(r.o, r.o.LlamaServer)), time.Now()); ok {
		t.Error("a failed speed test was remembered as a pass")
	}

	// A negative floor measures and never refuses.
	r2 := newRig(t)
	r2.o.MinTPS, r2.o.IdleExit = -1, 300*time.Millisecond
	r2.speedHook = r.speedHook
	if res := wait(t, r2.run(context.Background()), 10*time.Second); res.Reason != ReasonIdle {
		t.Errorf("no floor: %+v", res)
	}
}

// A pass is remembered per card, tier and engine for a week.
func TestSpeedCache(t *testing.T) {
	r := newRig(t)
	r.o.EngineDir = filepath.Join(r.slot, "engine")
	os.MkdirAll(r.o.EngineDir, 0o755)
	r.o.IdleExit = 200 * time.Millisecond
	run := func(what string, wantRuns int32) {
		t.Helper()
		r.gw = newGateway(t)
		r.o.Gateway = r.gw.url()
		if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonIdle {
			t.Fatalf("%s: %+v", what, res)
		}
		if got := r.speedRuns.Load(); got != wantRuns {
			t.Errorf("%s: %d speed tests, want %d", what, got, wantRuns)
		}
	}
	run("first", 1)
	run("again", 1)
	r.dev.Desc = "NVIDIA GeForce RTX 4090"
	run("another card", 2)
	r.o.Tier = "standard"
	r.dev.FreeMiB = 23800
	run("another tier", 3)
	os.WriteFile(r.o.LlamaServer, []byte("#!/bin/sh\n# another build\n"), 0o600)
	run("another engine", 4)
	run("same again", 4)
	r.jump(speedCacheFor + time.Minute)
	run("a week later", 5)

	b, _ := os.ReadFile(filepath.Join(r.o.EngineDir, speedCacheFile))
	var m map[string]speedPass
	if err := json.Unmarshal(b, &m); err != nil || len(m) != 1 {
		t.Errorf("cache file %s: %v (expired entries should be gone)", b, err)
	}
}

// A refusal below the floor is remembered for that card for slowCacheFor: the next pilots on it
// refuse at once, without loading the model or testing, and say until when; another card of the
// same model, a lower floor or the end of slowCacheFor tests again, and a pass then forgets it.
func TestSlowRefusalRemembered(t *testing.T) {
	t.Setenv("CUDA_VISIBLE_DEVICES", "0")
	r := newRig(t)
	r.o.EngineDir = filepath.Join(r.slot, "engine")
	os.MkdirAll(r.o.EngineDir, 0o755)
	tps := 3.1
	r.speedHook = func(context.Context, string) (setup.Speed, error) {
		return setup.Speed{TPS: tps, PromptTokens: 32000}, nil
	}
	engines := 0
	newEngine := r.d.NewEngine
	r.d.NewEngine = func(cmd engine.Command, s setup.EngineSettings, out io.Writer, onExit func(error, time.Duration)) Engine {
		engines++
		return newEngine(cmd, s, out, onExit)
	}
	again := func(what string, wantTests int32, wantEngines int, says string) {
		t.Helper()
		r.gw = newGateway(t)
		r.o.Gateway = r.gw.url()
		refused(t, r, ReasonSlow, says)
		if n := r.speedRuns.Load(); n != wantTests {
			t.Errorf("%s: %d speed tests, want %d", what, n, wantTests)
		}
		if engines != wantEngines {
			t.Errorf("%s: %d engines started, want %d", what, engines, wantEngines)
		}
	}
	again("first", 1, 1, "writes 3.1 tokens/s")
	again("next pilot", 1, 1, "wrote 3.1 tokens/s at its speed test")
	if s := r.summary(); !strings.Contains(s.Error, "AIs@home could not use this GPU") || s.Tier != "big" {
		t.Errorf("summary %+v", s)
	}
	t.Setenv("CUDA_VISIBLE_DEVICES", "1")
	again("the machine's other card", 2, 2, "writes 3.1 tokens/s")
	t.Setenv("CUDA_VISIBLE_DEVICES", "0")
	again("the first card again", 2, 2, "wrote 3.1 tokens/s")
	r.jump(slowCacheFor + time.Minute)
	again("after the hold", 3, 3, "writes 3.1 tokens/s")

	// A lower floor than the speed remembered tests again.
	r.o.MinTPS = 3
	r.o.IdleExit = 200 * time.Millisecond
	r.gw = newGateway(t)
	r.o.Gateway = r.gw.url()
	if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonIdle {
		t.Fatalf("under a floor of 3: %+v", res)
	}
	if n := r.speedRuns.Load(); n != 4 {
		t.Errorf("under a floor of 3: %d speed tests, want 4", n)
	}
	// That pass forgot the refusal: back under the usual floor the card is tested again.
	if _, ok := cachedSlow(r.o.EngineDir, slowKey(r.dev, "big", engineID(r.o, r.o.LlamaServer), "0"), r.d.Now()); ok {
		t.Error("a pass kept the refusal")
	}
	r.o.MinTPS = 0
	tps = 40
	r.gw = newGateway(t)
	r.o.Gateway = r.gw.url()
	if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonIdle {
		t.Fatalf("a fixed card: %+v", res)
	}
	if n := r.speedRuns.Load(); n != 5 {
		t.Errorf("a fixed card: %d speed tests, want 5", n)
	}
}

func TestSpeedCacheBounded(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for i := range speedCacheMax + 5 {
		if err := rememberPass(dir, strings.Repeat("k", i+1), "", speedPass{TPS: 30, At: now.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(readSpeedCache(dir)); n != speedCacheMax {
		t.Errorf("%d entries", n)
	}
	if _, ok := cachedPass(dir, "k", now); ok {
		t.Error("the oldest entry was kept")
	}
	os.WriteFile(filepath.Join(dir, speedCacheFile), []byte("junk"), 0o644)
	if _, ok := cachedPass(dir, "kk", now); ok {
		t.Error("a junk file gave a pass")
	}
	if _, ok := cachedPass("", "k", now); ok {
		t.Error("no folder gave a pass")
	}
}

// SIGTERM during the speed test stops the pilot within its stop budget, as a pilot that served
// nothing (exit 0).
func TestSigtermDuringSpeedTest(t *testing.T) {
	r := newRig(t)
	started := make(chan struct{})
	r.speedHook = func(ctx context.Context, _ string) (setup.Speed, error) {
		close(started)
		<-ctx.Done()
		return setup.Speed{}, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch := r.run(ctx)
	select {
	case <-started:
	case <-testkit.After(10 * time.Second):
		t.Fatal("no speed test")
	}
	t0 := time.Now()
	cancel()
	res := wait(t, ch, 10*time.Second)
	if res.Reason != ReasonSigterm || res.Code != 0 {
		t.Fatalf("result %+v", res)
	}
	if took := time.Since(t0); took > 8*time.Second {
		t.Errorf("stop took %s", took)
	}
	if !r.eng.stopped.Load() {
		t.Error("the engine still runs")
	}
}

// An engine that never finishes loading ends the pilot as an engine failure, without a speed test.
func TestEngineNeverLoads(t *testing.T) {
	r := newRig(t)
	r.eng.loading.Store(true)
	r.o.EngineWait = 300 * time.Millisecond
	refused(t, r, ReasonEngine, "did not load the model")
	if r.speedRuns.Load() != 0 {
		t.Error("a speed test ran")
	}
}

// A pass counts only under the floor in force now, and never when the floor is off (measure).
func TestSpeedCacheUnderAnotherFloor(t *testing.T) {
	r := newRig(t)
	r.o.EngineDir = filepath.Join(r.slot, "engine")
	os.MkdirAll(r.o.EngineDir, 0o755)
	r.o.IdleExit = 200 * time.Millisecond
	r.speedHook = func(context.Context, string) (setup.Speed, error) {
		return setup.Speed{TPS: 15, PromptTokens: 32000}, nil
	}
	r.o.MinTPS = 10
	if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonIdle {
		t.Fatalf("floor 10: %+v", res)
	}
	r.o.MinTPS = 20
	r.gw = newGateway(t)
	r.o.Gateway = r.gw.url()
	if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonSlow {
		t.Errorf("floor 20 after a pass at 15 under 10: %+v", res)
	}
	r.o.MinTPS = -1
	r.gw = newGateway(t)
	r.o.Gateway = r.gw.url()
	wait(t, r.run(context.Background()), 10*time.Second)
	if n := r.speedRuns.Load(); n != 3 {
		t.Errorf("%d speed tests, want 3", n)
	}
}

// A speed test that fails while the engine restarts is tried again; three failures end the pilot.
func TestSpeedTestRetried(t *testing.T) {
	r := newRig(t)
	r.o.IdleExit = 200 * time.Millisecond
	fails := atomic.Int32{}
	fails.Store(1)
	r.speedHook = func(context.Context, string) (setup.Speed, error) {
		if fails.Add(-1) >= 0 {
			return setup.Speed{}, errors.New("connection reset")
		}
		return setup.Speed{TPS: 40, PromptTokens: 32000}, nil
	}
	if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonIdle {
		t.Fatalf("one failure: %+v", res)
	}
	r2 := newRig(t)
	r2.speedHook = func(context.Context, string) (setup.Speed, error) {
		return setup.Speed{}, errors.New("connection reset")
	}
	refused(t, r2, ReasonEngine, "connection reset")
	if n := r2.speedRuns.Load(); n != engineFailures {
		t.Errorf("%d tries, want %d", n, engineFailures)
	}
}

// The wrapper going away during the card check is noticed: the pilot never serves as an orphan.
func TestParentGoneDuringChecks(t *testing.T) {
	r := newRig(t)
	gone := atomic.Bool{}
	r.d.Parent = func() int {
		if gone.Load() {
			return 1
		}
		return 4242
	}
	dev := r.d.Devices
	r.d.Devices = func(ctx context.Context, c engine.Command) (Device, error) {
		gone.Store(true)
		return dev(ctx, c)
	}
	res := wait(t, r.run(context.Background()), 10*time.Second)
	if res.Reason != ReasonSigterm {
		t.Fatalf("result %+v", res)
	}
	select {
	case <-r.gw.ready:
		t.Error("the pilot connected")
	default:
	}
}

func TestSpeedCacheNull(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, speedCacheFile), []byte("null\n"), 0o644)
	if err := rememberPass(dir, "k", "", speedPass{TPS: 30, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, ok := cachedPass(dir, "k", time.Now()); !ok {
		t.Error("no pass after a null file")
	}
}

// The real --list-devices call: the list from stdout; a failing engine's messages (which may name
// local paths) go to the engine's log, not into the error the public log shows.
func TestListDevices(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	dir := t.TempDir()
	script := func(name, body string) engine.Command {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755)
		return engine.Command{Path: p, Env: []string{"CUDA_VISIBLE_DEVICES=1"}, Dir: dir}
	}
	var out bytes.Buffer
	ok := script("ok", `[ "$1" = --list-devices ] && [ "$CUDA_VISIBLE_DEVICES" = 1 ] || exit 3
echo "ggml_cuda_init: found 1 CUDA devices" >&2
printf 'Available devices:\n  CUDA0: NVIDIA GeForce RTX 4080 (16375 MiB, 15800 MiB free)\n'
`)
	if d, err := listDevices(context.Background(), ok, setup.CUDA, nil, &out); err != nil || d != card4080 {
		t.Fatalf("%+v %v", d, err)
	}
	if !strings.Contains(out.String(), "found 1 CUDA devices") {
		t.Errorf("engine log %q", out.String())
	}
	out.Reset()
	// ggml's line for the device gives its compute capability; another device's does not.
	withCap := script("cap", `echo "ggml_cuda_init: found 1 CUDA devices (Total VRAM: 24217 MiB):" >&2
echo "  Device 0: NVIDIA TITAN RTX, compute capability 7.5, VMM: yes, VRAM: 24217 MiB" >&2
echo "  Device 1: NVIDIA GeForce RTX 3090, compute capability 8.6, VMM: yes, VRAM: 24135 MiB" >&2
printf 'Available devices:\n  CUDA0: NVIDIA TITAN RTX (24217 MiB, 23900 MiB free)\n'
`)
	if d, err := listDevices(context.Background(), withCap, setup.CUDA, nil, nil); err != nil || d.Cap != "7.5" || d.Desc != "NVIDIA TITAN RTX" {
		t.Errorf("with ggml's device line: %+v %v", d, err)
	}
	if c := cudaCap([]byte("  Device 1: X, compute capability 8.6, VMM: yes\n"), "CUDA0"); c != "" {
		t.Errorf("another device's line: %q", c)
	}
	out.Reset()
	bad := script("bad", `echo "/home/alice/boinc/projects/x/llama-server: error while loading shared libraries" >&2; exit 127
`)
	_, err := listDevices(context.Background(), bad, setup.CUDA, nil, &out)
	if err == nil || strings.Contains(err.Error(), "alice") || !strings.Contains(out.String(), "alice") {
		t.Errorf("err %v, log %q", err, out.String())
	}
	if _, err := listDevices(context.Background(), engine.Command{Path: filepath.Join(dir, "none")}, setup.CUDA, nil, nil); err == nil || strings.Contains(err.Error(), dir) {
		t.Errorf("missing program: %v", err)
	}
	none := script("none", "echo 'Available devices:'\n")
	if _, err := listDevices(context.Background(), none, setup.CUDA, nil, nil); !errors.Is(err, errNoGPU) {
		t.Errorf("no device listed: %v", err)
	}
	if _, err := listDevices(context.Background(), bad, setup.CUDA, nil, nil); errors.Is(err, errNoGPU) {
		t.Errorf("a failing engine is not one that lists no GPU: %v", err)
	}
}

// Pilots on several GPUs of one machine write the cache at the same time: no entry is lost.
func TestSpeedCacheConcurrentWriters(t *testing.T) {
	const writers = 12 // under speedCacheMax
	for round := 0; round < 5; round++ {
		dir := t.TempDir()
		now := time.Now()
		var wg sync.WaitGroup
		for i := 0; i < writers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				if err := rememberPass(dir, "card-"+strconv.Itoa(i), "", speedPass{TPS: 30, At: now}); err != nil {
					t.Error(err)
				}
			}(i)
		}
		wg.Wait()
		if m := readSpeedCache(dir); len(m) != writers {
			t.Fatalf("round %d: %d of %d entries kept", round, len(m), writers)
		}
		if left, _ := filepath.Glob(filepath.Join(dir, "*.lock")); len(left) != 0 {
			t.Fatalf("lock left behind: %v", left)
		}
	}
}

// The lock file's create errors that mean "busy, try again": an existing file everywhere; on Windows
// also a file pending deletion (access denied) and a sharing violation. Others are real failures.
func TestLockBusy(t *testing.T) {
	for _, err := range []error{fs.ErrExist, fs.ErrPermission, &fs.PathError{Op: "open", Path: "x", Err: fs.ErrExist},
		&fs.PathError{Op: "open", Path: "x", Err: fs.ErrPermission}, &fs.PathError{Op: "open", Path: "x", Err: syscall.EISDIR}} {
		if !lockBusy(err) {
			t.Errorf("%v: not busy", err)
		}
	}
	for _, err := range []error{fs.ErrNotExist, errors.New("disk full"), &fs.PathError{Op: "open", Path: "x", Err: fs.ErrNotExist}} {
		if lockBusy(err) {
			t.Errorf("%v: busy", err)
		}
	}
}

// A lock left by a pilot that died while it held it does not stop the next one for long.
func TestSpeedCacheStaleLock(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, speedCacheFile+".lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * speedLockStale)
	os.Chtimes(lock, old, old)
	if err := rememberPass(dir, "k", "", speedPass{TPS: 30, At: time.Now()}); err != nil {
		t.Fatalf("with a stale lock: %v", err)
	}
	if _, ok := cachedPass(dir, "k", time.Now()); !ok {
		t.Error("not written")
	}
}

// A stale lock that cannot be removed (here a folder with a file in it) is waited for until the
// deadline, sleeping between tries, and then given up: never a spin that blocks the pilot.
func TestStaleLockNotRemovable(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, modelCacheFile+".lock")
	if err := os.MkdirAll(filepath.Join(lock, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * speedLockStale)
	os.Chtimes(lock, old, old)
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		unlock, err := lockCacheWait(dir, modelCacheFile, 200*time.Millisecond)
		if err == nil {
			unlock()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "stayed locked") {
			t.Errorf("got %v", err)
		}
		if took := time.Since(start); took < 200*time.Millisecond {
			t.Errorf("gave up after %s, before the deadline", took)
		}
	case <-testkit.After(5 * time.Second):
		t.Fatal("the lock wait did not end at its deadline")
	}
}

// The files the Windows sandbox hides from the engine: the slot's init_data.xml (the account key),
// the client's own files with account keys or its GUI RPC password, and the credential, with the project file a BOINC soft link leads to; never a file outside the
// project folder, which the pilot would not have read either, nor a file that does not exist.
func TestSecretFiles(t *testing.T) {
	base := t.TempDir()
	slot, project := filepath.Join(base, "slots", "0"), filepath.Join(base, "projects", "example.org_x")
	for _, d := range []string{slot, project} {
		os.MkdirAll(d, 0o755)
	}
	os.WriteFile(filepath.Join(slot, "init_data.xml"), []byte("<app_init_data/>"), 0o644)
	os.WriteFile(filepath.Join(project, "pc_abc"), []byte(testCred+"\n"), 0o600)
	os.WriteFile(filepath.Join(base, "home"), []byte("x"), 0o600)
	link := func(name, target string) string {
		p := filepath.Join(slot, name)
		os.WriteFile(p, []byte("<soft_link>"+target+"</soft_link>\n"), 0o644)
		return p
	}
	abs := func(ps ...string) []string {
		var out []string
		for _, p := range ps {
			a, _ := filepath.Abs(p)
			if r, err := filepath.EvalSymlinks(a); err == nil {
				a = r
			}
			out = append(out, a)
		}
		return out
	}
	norm := func(ps []string) []string {
		var out []string
		for _, p := range ps {
			out = append(out, abs(p)...)
		}
		return out
	}
	cred := link("credential", "../../projects/example.org_x/pc_abc")
	if got, want := norm(secretFiles(slot, cred, project)), abs(filepath.Join(slot, "init_data.xml"), cred, filepath.Join(project, "pc_abc")); !slices.Equal(got, want) {
		t.Errorf("soft link: %q, want %q", got, want)
	}
	out := link("out", "../../home")
	if got, want := norm(secretFiles(slot, out, project)), abs(filepath.Join(slot, "init_data.xml"), out); !slices.Equal(got, want) {
		t.Errorf("a link out of the project: %q, want %q", got, want)
	}
	if got := secretFiles(filepath.Join(base, "none"), "", project); len(got) != 0 {
		t.Errorf("nothing there: %q", got)
	}
	// In a BOINC data folder (a client_state.xml beside slots/), the client's account files,
	// scheduler requests and GUI RPC password too; not its other files.
	for _, f := range []string{"client_state.xml", "account_example.org_x.xml", "account_other.net.xml",
		"sched_request_example.org_x.xml", "gui_rpc_auth.cfg", "statistics_example.org_x.xml"} {
		os.WriteFile(filepath.Join(base, f), []byte("x"), 0o600)
	}
	got := norm(secretFiles(slot, "", project))
	want := abs(filepath.Join(slot, "init_data.xml"), filepath.Join(base, "account_example.org_x.xml"),
		filepath.Join(base, "account_other.net.xml"), filepath.Join(base, "sched_request_example.org_x.xml"),
		filepath.Join(base, "gui_rpc_auth.cfg"))
	if !slices.Equal(got, want) {
		t.Errorf("in a BOINC data folder: %q, want %q", got, want)
	}
}

// Unpack folders left by killed pilots go once they are old; a fresh one (another pilot unpacking
// now) and the engine folders stay.
func TestRemoveStaleUnpacks(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{".unpack-old", ".unpack-new", "aisathome-node-bundle-linux-amd64_abc"} {
		os.MkdirAll(filepath.Join(dir, n, "bin"), 0o755)
	}
	old := time.Now().Add(-2 * staleUnpack)
	os.Chtimes(filepath.Join(dir, ".unpack-old"), old, old)
	removeStaleUnpacks(dir, time.Now().Add(-staleUnpack))
	for n, want := range map[string]bool{".unpack-old": false, ".unpack-new": true, "aisathome-node-bundle-linux-amd64_abc": true} {
		if _, err := os.Stat(filepath.Join(dir, n)); (err == nil) != want {
			t.Errorf("%s: exists %v, want %v", n, err == nil, want)
		}
	}
}

// A refusal names the other programs' memory on the card when it was counted and is material: during the
// test where the system counts it per process, else what the card did not offer before the engine loaded.
func TestOthersOn(t *testing.T) {
	xt := Device{TotalMiB: 16304, FreeMiB: 15600} // 704 MiB not offered: a desktop's
	busy := Device{TotalMiB: 16304, FreeMiB: 13000}
	for _, c := range []struct {
		name   string
		during int
		dev    Device
		mib    int
		when   string
	}{
		{"counted during the test", 9830, xt, 9830, othersDuring},
		{"little during the test", 900, busy, 0, ""},
		{"none during the test, whatever the listing", 0, busy, 0, ""},
		{"not counted: the listing", -1, busy, 3304, othersBefore},
		{"not counted, a desktop", -1, xt, 0, ""},
		{"no card", -1, Device{}, 0, ""},
	} {
		if mib, when := othersOn(c.during, c.dev); mib != c.mib || when != c.when {
			t.Errorf("%s: %d %q, want %d %q", c.name, mib, when, c.mib, c.when)
		}
	}
}

// The texts a volunteer reads, in one frame for every refusal: what happened, the other programs' memory when
// it was counted, what became of the task; and the client's "Postponed:" line.
func TestRefusalTexts(t *testing.T) {
	amd := Device{Desc: "AMD Radeon RX 9070 XT", TotalMiB: 16304}
	nv := Device{Desc: "NVIDIA GeForce RTX 4080", TotalMiB: 16375}
	at := time.Date(2026, 1, 2, 12, 4, 0, 0, time.UTC)
	s := setup.Speed{TPS: 5.2, PromptTokens: 32000}
	during := speedPass{TPS: 5.2, At: at, OthersMiB: 9830, OthersWhen: othersDuring}
	none := speedPass{TPS: 5.2, At: at}
	mem := speedPass{At: at, OthersMiB: 4095, OthersWhen: othersAfter}
	const (
		slow   = "AIs@home could not use this GPU (AMD Radeon RX 9070 XT): it writes 5.2 tokens/s after a 32000-token prompt, the network needs at least 12."
		again  = "AIs@home could not use this GPU (AMD Radeon RX 9070 XT): it wrote 5.2 tokens/s at its speed test at 2 Jan 12:04 UTC, the network needs at least 12."
		oom    = "AIs@home could not use this GPU (NVIDIA GeForce RTX 4080): it ran out of memory while loading the model."
		others = " Other programs use 9.6 GB of its 15.9 GB of memory: close them (a game, a browser, another GPU task)."
		clocks = " If its clocks or power limit are lowered, undo that."
		then   = " Other programs used 9.6 GB of its 15.9 GB of memory during that test: close them (a game, a browser, another GPU task)."
		later  = " The task is postponed; AIs@home tries this GPU again after 2 Jan 18:04 UTC."
	)
	for _, c := range []struct {
		f        refusal
		how      outcome
		want, pp string
	}{
		{slowRefusal(amd, during, &s, 12), postponed, slow + others + later,
			"this GPU writes 5.2 tokens/s after a long prompt, AIs@home needs 12; other programs use 9.6 of its 15.9 GB; tried again after 2 Jan 18:04 UTC"},
		{slowRefusal(amd, none, &s, 12), endedError, slow + clocks + " The task ends with an error.",
			"this GPU writes 5.2 tokens/s after a long prompt, AIs@home needs 12; tried again after 2 Jan 18:04 UTC"},
		{slowRefusal(amd, during, nil, 12), postponed, again + then + later, ""},
		{slowRefusal(amd, none, nil, 12), endedServed, again + clocks + " The task ends; what it served before still counts.", ""},
		{slowRefusal(amd, none, nil, 12), postponed, again + clocks + later, ""},
		{memoryRefusal(nv, setup.Tiers[0], mem), postponed, oom + " Other programs use 4.0 GB of its 16.0 GB of memory: close them " +
			"(a game, a browser, another GPU task). The task is postponed; AIs@home tries this GPU again after 2 Jan 13:04 UTC.",
			"this GPU ran out of memory loading the model; other programs use 4.0 of its 16.0 GB; tried again after 2 Jan 13:04 UTC"},
		{memoryRefusal(nv, setup.Tiers[0], speedPass{At: at}), endedError, oom + " The task ends with an error.",
			"this GPU ran out of memory loading the model; tried again after 2 Jan 13:04 UTC"},
	} {
		if got := c.f.message(c.how); got != c.want {
			t.Errorf("got  %s\nwant %s", got, c.want)
		}
		if got := c.f.postponeReason(); c.pp != "" && got != c.pp {
			t.Errorf("postponed: got  %s\nwant %s", got, c.pp)
		}
	}
}

// A Vulkan card refused with other programs' memory on it during the test says so, and so does the next
// pilot, from the remembered refusal; the postponement too.
func TestSlowRefusalNamesOthers(t *testing.T) {
	r := slowRig(t, 5.2)
	r.o.Tier = "standard"
	r.dev = Device{Name: "Vulkan0", Desc: "AMD Radeon RX 9070 XT", TotalMiB: 16304, FreeMiB: 15419}
	os.WriteFile(filepath.Join(filepath.Dir(r.o.LlamaServer), "BUILD-INFO"), []byte("backend=vulkan\n"), 0o644)
	r.d.WatchGPU = func(func() int) (gpuStop, error) {
		return func() ([]any, error) {
			return []any{"engine_vram_mib", 8192.0, "engine_ram_mib", 5632.0, "others_vram_mib", 9830.0}, nil
		}, nil
	}
	const says = "Other programs use 9.6 GB of its 15.9 GB of memory: close them"
	refused(t, r, ReasonSlow, says)
	if _, why := postponement(t, r); canPostpone && !strings.Contains(why, "other programs use 9.6 of its 15.9 GB") {
		t.Errorf("postponed: %q", why)
	}
	os.Remove(filepath.Join(r.slot, temporaryExitFile))
	r.gw = newGateway(t)
	r.o.Gateway = r.gw.url()
	refused(t, r, ReasonSlow, "wrote 5.2 tokens/s at its speed test")
	if s := r.summary(); !strings.Contains(s.Error, "Other programs used 9.6 GB of its 15.9 GB of memory during that test: close them") {
		t.Errorf("the remembered refusal: %s", s.Error)
	}
	// Started again during the postponement with a game on the card: still the remembered refusal, not
	// too little free memory (an error).
	os.Remove(filepath.Join(r.slot, temporaryExitFile))
	r.dev.FreeMiB = 2000
	r.gw = newGateway(t)
	r.o.Gateway = r.gw.url()
	refused(t, r, ReasonSlow, "wrote 5.2 tokens/s at its speed test")
	if n := r.speedRuns.Load(); n != 1 {
		t.Errorf("%d speed tests, want 1", n)
	}
}

func TestAttrMiB(t *testing.T) {
	a := []any{"engine_vram_mib", 8192.0, "others_vram_mib", 9830.0, "n", 7, "bad", -1.0, "s", "x"}
	for _, c := range []struct {
		name string
		mib  int
		ok   bool
	}{{"others_vram_mib", 9830, true}, {"n", 7, true}, {"bad", 0, false}, {"s", 0, false}, {"none", 0, false}} {
		if mib, ok := attrMiB(a, c.name); mib != c.mib || ok != c.ok {
			t.Errorf("%s: %d %v", c.name, mib, ok)
		}
	}
}

// The engine bundles' BUILD-INFO, as fetch-llama (Windows: native code and PTX) and scripts/build-llama.sh
// (Linux: native code only) write them.
const (
	windowsBuildInfo  = "backend=cuda\ncuda_version=12.4\nmin_driver=527.41\nmin_driver_ptx=551.78\nmin_driver_cc12=570.65\ncompute_caps=8.6 8.9\nptx_from=5.0\n"
	linuxOldBuildInfo = "backend=cuda\ncuda_version=12.8\ncompute_caps=7.0 7.5 8.0\nmin_driver=525.60.13\nmin_driver_cc12=570.26\n"
)

// The NVIDIA driver against the engine bundle's requirement (driver.go): a driver below it refuses before
// the engine starts, naming the driver found and the one needed, and postpones the task; a driver that
// cannot be read, or a bundle that names no requirement, goes on as before. On a machine with several
// cards the assigned card's compute capability is the engine listing's.
func TestDriverCheck(t *testing.T) {
	titan := Device{Name: "CUDA0", Desc: "NVIDIA TITAN RTX", TotalMiB: 24217, FreeMiB: 23900}
	for _, c := range []struct {
		name   string
		info   string // the bundle's BUILD-INFO; "" = none
		drv    setup.Driver
		drvErr error
		cap    string // the engine listing's compute capability for the card
		listed bool   // false: the engine lists no GPU (CUDA did not start)
		says   string // the refusal; "" = it serves
	}{
		{"PTX card below the PTX floor", windowsBuildInfo, setup.Driver{Version: "538.78", Caps: []string{"7.5"}, Names: []string{"NVIDIA TITAN RTX"}}, nil, "7.5", true,
			"AIs@home could not use this GPU (NVIDIA TITAN RTX): its NVIDIA driver 538.78 is too old, and AIs@home needs 551.78 or newer for this card."},
		{"PTX card at the floor", windowsBuildInfo, setup.Driver{Version: "551.78", Caps: []string{"7.5"}}, nil, "7.5", true, ""},
		{"native card on the same driver", windowsBuildInfo, setup.Driver{Version: "538.78", Caps: []string{"8.6"}}, nil, "8.6", true, ""},
		{"driver unknown", windowsBuildInfo, setup.Driver{}, errors.New("nvidia-smi not found"), "7.5", true, ""},
		{"no requirement in the bundle", "", setup.Driver{Version: "450.80.02", Caps: []string{"7.5"}}, nil, "7.5", true, ""},
		// Two cards: the assigned one is the engine's (CUDA order), whatever nvidia-smi's order.
		{"two cards, the PTX one assigned", windowsBuildInfo, setup.Driver{Version: "538.78", Caps: []string{"8.6", "7.5"}, Names: []string{"NVIDIA GeForce RTX 3090", "NVIDIA TITAN RTX"}}, nil, "7.5", true,
			"needs 551.78 or newer"},
		{"two cards, the native one assigned", windowsBuildInfo, setup.Driver{Version: "538.78", Caps: []string{"7.5", "8.6"}}, nil, "8.6", true, ""},
		// Without the engine's word, nvidia-smi's only when every card has it; else the floor for every card.
		{"cap from nvidia-smi, cards alike", windowsBuildInfo, setup.Driver{Version: "538.78", Caps: []string{"7.5", "7.5"}}, nil, "", true, "needs 551.78 or newer"},
		{"cap unknown, cards differ", windowsBuildInfo, setup.Driver{Version: "538.78", Caps: []string{"8.6", "7.5"}}, nil, "", true, ""},
		{"cap unknown, below every card's floor", windowsBuildInfo, setup.Driver{Version: "522.25", Caps: []string{"8.6", "7.5"}}, nil, "", true, "its NVIDIA driver 522.25 is too old, and AIs@home needs 527.41 or newer"},
		// CUDA does not start under a driver below the floor for every card: the driver is named, not the listing.
		{"too old to list", linuxOldBuildInfo, setup.Driver{Version: "470.256.02", Names: []string{"Tesla V100-SXM2-32GB"}}, nil, "", false,
			"AIs@home could not use this GPU (Tesla V100-SXM2-32GB): its NVIDIA driver 470.256.02 is too old, and AIs@home needs 525.60.13 or newer for this card."},
		{"no code for the card", linuxOldBuildInfo, setup.Driver{Version: "570.172.08", Caps: []string{"6.1"}}, nil, "6.1", true,
			"it has compute capability 6.1, and the engine this task brought supports 7.0, 7.5 and 8.0 only."},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.o.IdleExit = 200 * time.Millisecond
			if c.info != "" {
				os.WriteFile(filepath.Join(r.slot, "BUILD-INFO"), []byte(c.info), 0o644)
			}
			r.dev = titan
			r.dev.Cap = c.cap
			var asked atomic.Int32
			r.d.Driver = func(context.Context) (setup.Driver, error) { asked.Add(1); return c.drv, c.drvErr }
			if !c.listed {
				r.d.Devices = func(context.Context, engine.Command) (Device, error) { return Device{}, errNoGPU }
			}
			if c.says == "" {
				if res := wait(t, r.run(context.Background()), 15*time.Second); res.Reason != ReasonIdle {
					t.Fatalf("result %+v, want it to serve; log:\n%s", res, r.logs())
				}
				select {
				case <-r.gw.ready:
				default:
					t.Errorf("the pilot never connected; log:\n%s", r.logs())
				}
			} else {
				refused(t, r, ReasonDriver, c.says)
				if r.eng.port != 0 || r.speedRuns.Load() != 0 {
					t.Errorf("the engine started (port %d) or the speed test ran (%d)", r.eng.port, r.speedRuns.Load())
				}
				if s := r.summary(); canPostpone && !strings.Contains(s.Error, "The task is postponed") {
					t.Errorf("summary %+v", s)
				}
				if canPostpone { // the client's postponement: the delay in seconds, then the reason
					b, err := os.ReadFile(filepath.Join(r.slot, temporaryExitFile))
					delay, reason, _ := strings.Cut(string(b), "\n")
					if n, aerr := strconv.Atoi(delay); err != nil || aerr != nil || n < 21590 || n > 21660 || !strings.Contains(reason, "; tried again after ") {
						t.Errorf("postponement %q (%v)", b, err)
					}
				}
			}
			if want := int32(1); c.info == "" {
				if asked.Load() != 0 {
					t.Error("nvidia-smi was asked for a bundle with no requirement")
				}
			} else if asked.Load() != want {
				t.Errorf("nvidia-smi asked %d times", asked.Load())
			}
		})
	}
}

// Reading the driver is given up after its wait, even when the query never returns.
func TestBoundedDriver(t *testing.T) {
	stuck := make(chan struct{})
	defer close(stuck)
	read := boundedDriver(func(context.Context) (setup.Driver, error) { <-stuck; return setup.Driver{}, nil }, 50*time.Millisecond)
	if _, err := read(context.Background()); err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Errorf("stuck query: %v", err)
	}
	ok := boundedDriver(func(context.Context) (setup.Driver, error) { return setup.Driver{Version: "551.78"}, nil }, time.Minute)
	if d, err := ok(context.Background()); err != nil || d.Version != "551.78" {
		t.Errorf("%+v %v", d, err)
	}
}
