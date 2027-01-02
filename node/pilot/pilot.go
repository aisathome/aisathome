// Package pilot runs the node agent as a BOINC task: a "pilot" that serves the gateway for a
// bounded time and then ends. BOINC's stock wrapper starts `aisathome-node pilot` (job.xml in
// boinc/); the pilot starts llama-server itself, connects to the gateway over the node
// WebSocket with the credential it was given, and ends:
//
//   - after MaxServe (4 h): it pauses, lets requests in flight finish, leaves, exits 0;
//   - after IdleExit (30 min) with no request routed to it: leaves, exits 0;
//   - on SIGTERM (BOINC quits or preempts the task; the wrapper kills it 10 s later): it pauses at
//     once, so the gateway routes nothing new to it, lets requests in flight finish for all of
//     StopBudget but a reserve for leaving and stopping the engine, leaves and is gone within
//     StopBudget (on Windows the wrapper sends nothing and ends the pilot at once instead);
//   - when the model file is not a tier's pinned file (SHA-256, checked before anything of the
//     engine runs, even its device listing; a match is remembered for that file), the card cannot
//     hold its tier or is below the speed floor (checked before it connects, since no installer
//     ran): exits 1 without connecting, with the reason "engine" or "slow". On Linux a "slow" task
//     is postponed instead, until the card is tested again, and exits 0 (postpone.go);
//   - when the NVIDIA driver is too old for the engine on the card (the bundle's BUILD-INFO says what it
//     needs), or the engine has no code for the card: before the model loads, without connecting, with
//     the reason "driver"; the task is postponed for six hours, and exits 0, or exits 1 where it cannot
//     be (driver.go). A driver it cannot read does not stop it;
//   - when the engine runs on the CPU instead of the card (CUDA did not start in it, or it put fewer
//     layers on the card than all), at any start of it, the first or a restart while it serves: it
//     serves nothing from it, with the reason "cpu"; before it served, the task is postponed for an
//     hour, and exits 0, or exits 1 where it cannot be; once connected, it pauses at once, leaves
//     with "pilot: engine" and ends the task, not postponed (that close reason ends its credential),
//     with exit 0 when it served and 1 otherwise (cpufallback.go);
//   - when the engine runs out of the card's memory before it served: at once, without connecting or
//     starting the engine again, with the reason "gpu_memory"; the task is postponed for an hour, and
//     exits 0, or exits 1 where it cannot be (gpumem.go);
//   - when the engine lists no GPU in its sandbox (Linux, Windows), though it does outside it: exits
//     ExitNoGPU (3) without connecting, with the reason "no_gpu", before the model loads; when it
//     cannot list the GPUs there at all: exits 1 with the reason "sandbox";
//   - when the engine keeps failing: leaves, exits 1 (BOINC reports an error), unless it has
//     served an answer, in this run or an earlier run of the same task: then it exits 0, so that
//     BOINC validates the result and the work served earns its credit (the close reason and the
//     summary still say "engine").
//
// The connection closes with the reason ("pilot: idle", "pilot: time", "pilot: sigterm",
// "pilot: engine"). The pilot never opens BOINC's init_data.xml, which holds the volunteer's
// account key: nothing it needs is there, and nothing it reads can leak it. Of the client's files it
// reads only the two memory preference files (global_prefs.xml, global_prefs_override.xml), which
// hold no key, to keep its prompt cache within the client's memory limit (ram.go). It has no
// settings of its own; what a volunteer chooses lives on aisathome.org.
//
// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ulikunitz/xz"

	"github.com/aisathome/aisathome/internal/atomicfile"
	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/protocol"
)

// Why a pilot ended: the close reason it sends the gateway is protocol.PilotClosePrefix + the
// reason (only the first four reach the gateway: the others never connected).
const (
	ReasonSigterm = protocol.PilotReasonSigterm
	ReasonIdle    = protocol.PilotReasonIdle
	ReasonTime    = protocol.PilotReasonTime
	ReasonEngine  = protocol.PilotReasonEngine
	ReasonSlow    = "slow" // below the speed floor: it never connected
	// ReasonGPUMemory: the engine ran out of the card's memory before the pilot served (gpumem.go): it
	// never connected.
	ReasonGPUMemory = "gpu_memory"
	// ReasonNoGPU: the engine, run in its sandbox, lists no GPU, though it does outside it (CUDA
	// cannot start there): it never connected, and exits with ExitNoGPU.
	ReasonNoGPU = "no_gpu"
	// ReasonSandbox: the engine could not list the GPUs in its sandbox at all (the sandbox could
	// not be applied, the engine failed or did not answer in time): it never connected.
	ReasonSandbox = "sandbox"
	// ReasonCPU: the engine ran on the CPU, not the card (cpufallback.go). A pilot that served leaves
	// the gateway with ReasonEngine, the close reason the gateway knows.
	ReasonCPU = "cpu"
)

// ExitNoGPU is the pilot's exit code with ReasonNoGPU (unless the task served before: then 0, as
// with "engine"). BOINC's stock wrapper reports any other exit than 0 as its own failure (195),
// so the reason is told apart by the pilot's log and summary, not the result's exit status.
const ExitNoGPU = 3

// Options is one pilot's command line.
type Options struct {
	Gateway string // ws(s)://host/v1/node/connect
	// CredentialFile holds the pilot credential (never the command line: see boinc/docs/pilot.md). It
	// may be BOINC's soft-link file for the credential, or a symlink; the pilot follows the link
	// itself, and only into ProjectDir.
	CredentialFile string
	// ProjectDir is the BOINC project folder ($PROJECT_DIR in job.xml), the only place a link to the
	// credential may lead; "" = links are refused.
	ProjectDir string
	Model      string // the GGUF file (the wrapper resolves BOINC's soft link: boinc_resolve(model.gguf))
	// Tier is the engine settings' tier (node/setup AllTiers, of any family: the name implies the
	// family), or TierAuto (the default): the tier of the model file, else of the card.
	Tier string
	// Drafter is the tier's own draft model file, for a tier that has one (setup.Tier.Draft): the
	// wrapper resolves BOINC's soft link (boinc_resolve(drafter.gguf)). It is checked against the
	// tier's pinned SHA-256 like the model. A tier without a drafter ignores it, so job.xml may name
	// it for every work unit.
	Drafter string
	// The engine: EngineArchive, the node's Linux bundle (.tar.xz with bin/llama-server and
	// lib/), is unpacked once under EngineDir and reused by later pilots. LlamaServer instead
	// names a llama-server to run as it is.
	EngineArchive string
	EngineDir     string
	LlamaServer   string

	// MinTPS is the speed floor: decode tokens/s after a SpeedPromptTokens prompt. 0 = the
	// installer's (setup.MinDecodeTPS); negative = measure, never refuse (tests).
	MinTPS float64
	// EngineWait bounds the wait for the engine to load the model before the speed test;
	// default 15 min.
	EngineWait time.Duration
	// CacheRAMMiB is the engine's prompt cache in RAM (llama-server --cache-ram). 0 = by the BOINC
	// client's memory limit (boincCacheRAM); negative = none; positive = that many MiB, at most
	// maxCacheRAMMiB.
	CacheRAMMiB int
	// BOINCDir is the BOINC client's data folder, whose memory preferences size the cache; "" =
	// the folder the task's slot is in (the working folder is <data>/slots/<n>).
	BOINCDir string

	MaxServe  time.Duration // default 4 h
	IdleExit  time.Duration // default 30 min
	DrainWait time.Duration // at MaxServe: how long requests in flight may take to finish; default 10 min
	// StopBudget bounds the whole stop after SIGTERM; default 8 s, under the wrapper's 10 s (see
	// MaxStopBudget). Requests in flight may finish for all of it but stopReserve.
	StopBudget time.Duration
	// The checkpoint rule (fairness inside the BOINC client): the pilot touches Checkpoint only
	// when it has been idle for YieldIdle (default 5 min) past a Slice boundary (default 60 min,
	// the client's rotation period), so an idle pilot can be rotated out and a busy one cannot.
	Slice     time.Duration
	YieldIdle time.Duration

	Checkpoint   string // job.xml's <checkpoint_filename>; "" = none
	FractionDone string // job.xml's <fraction_done_filename>; "" = none
	Summary      string // the task's output file (a small JSON); "" = none
}

func (o *Options) defaults() {
	if o.Tier == "" {
		o.Tier = TierAuto
	}
	if o.MinTPS == 0 {
		o.MinTPS = setup.MinDecodeTPS
	}
	for _, d := range []struct {
		p *time.Duration
		v time.Duration
	}{{&o.MaxServe, 4 * time.Hour}, {&o.IdleExit, 30 * time.Minute}, {&o.DrainWait, 10 * time.Minute},
		{&o.StopBudget, DefaultStopBudget}, {&o.Slice, time.Hour}, {&o.YieldIdle, 5 * time.Minute},
		{&o.EngineWait, 15 * time.Minute}} {
		if *d.p <= 0 {
			*d.p = d.v
		}
	}
}

// Engine is the engine process: package engine's Supervisor.
type Engine interface {
	node.EngineControl
	Run(ctx context.Context) error
}

// Deps is what a pilot runs with; the zero value is the real thing (tests replace parts).
type Deps struct {
	Log          *slog.Logger // the pilot's and the agent's log (BOINC uploads stderr: keep it free of secrets)
	EngineOutput io.Writer    // llama-server's output; nil discards it
	// NewEngine returns the engine for cmd, with its output to out; default: an engine.Supervisor.
	NewEngine func(cmd engine.Command, s setup.EngineSettings, out io.Writer, onExit func(error, time.Duration)) Engine
	Tick      time.Duration // how often the pilot checks its exit rules; default 1 s
	// Parent is the parent's pid (the wrapper), which changes when the wrapper is gone; default
	// os.Getppid on Linux, and on Windows (which never gives an orphan a new parent) the wrapper's
	// pid while a handle on its process says it runs, then 0 (parent_windows.go).
	Parent func() int
	Now    func() time.Time
	// AgentConfig, when set, adjusts the agent's config (tests: shorter timeouts).
	AgentConfig func(*node.Config)
	// Devices lists the card the engine would use (cmd is the engine's command, without
	// arguments); default: `llama-server --list-devices` in the engine's environment. It runs the
	// engine, so only after the model file's check.
	Devices func(ctx context.Context, cmd engine.Command) (Device, error)
	// Driver reads the machine's NVIDIA driver for the engine's driver requirement (driver.go); default:
	// setup.ReadDriver with nvidia-smi.
	Driver func(ctx context.Context) (setup.Driver, error)
	// SpeedTest measures the running engine at its base URL; default: setup.SpeedTest.
	SpeedTest func(ctx context.Context, base string) (setup.Speed, error)
	// ShortSpeedTest is the same after a short prompt, and WatchGPU watches the card's use until the
	// function it returns is called (enginePID is the engine's process then). Both are for a Vulkan
	// engine's log only (gpudiag.go); defaults: setup.SpeedTest, the operating system's counters.
	ShortSpeedTest func(ctx context.Context, base string) (setup.Speed, error)
	WatchGPU       func(enginePID func() int) (gpuStop, error)
	// ModelPin is the model file the tier must have (size and SHA-256); default: the tier's own,
	// from node/setup/tiers.json. Tests pin their small files.
	ModelPin func(t setup.Tier) setup.Model
	// DraftPin is the draft model file a tier with a drafter must have; default: the tier's own.
	DraftPin func(t setup.Tier) setup.Model
	// pick, when set, chooses the card from the engine's listing (a test on a card that the
	// backend's own choice leaves out).
	pick func([]Device) (Device, error)
	// command, when set, changes the engine's command before its first use (the same test: the Vulkan
	// sandbox hides an NVIDIA card).
	command func(*engine.Command)
	// endWrapper ends the wrapper, the process pid, with exit code 0, so that the client postpones a slow
	// card's task (postpone.go); default: endWrapper (Windows; an error elsewhere).
	endWrapper func(pid int) error
	// WorkDir is the pilot's own folder, where the engine's API key file lives while the pilot runs
	// (engineKeyFile); default: the working folder, the task's slot.
	WorkDir string
}

// Result is how a pilot ended.
type Result struct {
	Reason string
	Code   int // the process's exit code
}

// Summary is the pilot's output file: what BOINC uploads as the task's result. It holds no
// credential, account or node identity; the gateway's pilot record is the source of truth.
type Summary struct {
	Agent            string  `json:"agent"`
	Reason           string  `json:"reason"`
	ServedSeconds    int64   `json:"served_s"`
	Connected        bool    `json:"connected"` // the gateway accepted the pilot at least once
	Requests         int64   `json:"requests"`
	Failed           int64   `json:"failed"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	Tier             string  `json:"tier,omitempty"`      // the tier it served (node/setup)
	SpeedTPS         float64 `json:"speed_tps,omitempty"` // its speed test, when it ran one this run
	Error            string  `json:"error,omitempty"`     // why the pilot could not start
}

// engineFailures is how many times the engine may end on its own before the pilot gives up.
const engineFailures = 3

// The stop after SIGTERM. BOINC's client asks a GPU task to quit when it suspends or preempts it
// (another project's deadline, the volunteer's activity) and when the client itself exits; it
// kills the task if it is still there 60 s later (QUIT_TIMEOUT). The stock wrapper, on that quit,
// sends the pilot SIGTERM and kills the pilot and everything it started 10 s later
// (kill_descendants in BOINC's lib/proc_control.cpp; not configurable). So the default budget is
// 8 s, and a larger one is only for a wrapper that waits longer: MaxStopBudget stays under the
// client's 60 s with room for the wrapper's 1 s polling.
const (
	DefaultStopBudget = 8 * time.Second
	MaxStopBudget     = 50 * time.Second
	// stopReserve is the part of StopBudget kept for leaving the gateway (at most 2 s for the close
	// handshake) and stopping the engine (it has nothing in flight by then, and takes well under a
	// second: 0.1 s on the 3090 in BOINC on 2026-11-28); the rest is for requests in flight.
	stopReserve = 2500 * time.Millisecond
)

// sigtermDrain is how long requests in flight may run after SIGTERM within budget: all of it but
// stopReserve, and at least half (a small budget, in tests).
func sigtermDrain(budget time.Duration) time.Duration {
	return max(budget-stopReserve, budget/2)
}

// errWrapperGone ends a model check whose wrapper went away (checkModelWatched).
var errWrapperGone = errors.New("the wrapper is gone")

// pilotRun is one run of the pilot: its options and dependencies with their defaults filled in,
// and what each phase of Run leaves for the phases after it.
type pilotRun struct {
	o     Options
	d     Deps
	log   *slog.Logger
	start time.Time
	// parent is the wrapper, as it was when the pilot started: if it goes away during the checks,
	// the pilot must not take its new parent for it.
	parent int
	// key is the engine's API key: a new one for each run, which only this pilot and the engine know.
	key string
	// servedMark: this task's served marker is written (Config.AfterDone, or the tick loop).
	servedMark atomic.Bool
	// engineClient reaches the engine (over its Unix socket on Windows); set once the engine's
	// settings are made, before anything asks it.
	engineClient *http.Client

	// From resolve: the credential, and the engine's program and library folder.
	cred        string
	exe, libDir string
	backend     setup.Backend // the engine's, from its bundle
	// From verifyModel: the model file's size and SHA-256.
	modelSize int64
	modelSum  string
	// From chooseTier: the card, its tier, and the engine's id and slowKey for the speed cache.
	dev       Device
	tier      setup.Tier
	eid, slow string
	slowPass  speedPass   // ready's refusal of the card: its speed, when, and the other programs' memory
	slowTest  setup.Speed // the speed test behind slowPass
	// othersDuring is the memory other programs held on the card during the speed test, in MiB, where
	// the system counts it per process (testedWithUse); -1 when it was not counted.
	othersDuring int
	// From engineSettings, engineScratch and engineCommand.
	s       setup.EngineSettings
	scratch string
	cmd     engine.Command

	// From makeEngine, makeAgent and startEngine. mu guards exits, lastExit, down and outOfMemory.
	mu    sync.Mutex
	exits int
	// down: engineDown is closed. outOfMemory: the engine ran out of the card's memory before the pilot
	// served (alloc, gpumem.go), which ended it at once.
	down, outOfMemory bool
	// tail is the end of the engine's output since its last exit; serving is set once the pilot
	// connects (serve): from then on the output may tell of requests, and stays out of the log.
	tail  engineTail
	facts engineFacts // what a Vulkan engine's output says of the card (gpudiag.go)
	cpu   cpuWatch    // where each start of the engine put the model (cpufallback.go)
	// cpuDown closes when a start of the engine ran on the CPU (cpuFallback, once); cpuWhy says why
	// (under mu).
	cpuDown    chan struct{}
	cpuOnce    sync.Once
	cpuWhy     string
	alloc      allocWatch // the engine's first line of an allocation on the card that failed (gpumem.go)
	serving    atomic.Bool
	lastExit   error // why the engine last ended or could not start (its sandbox, say)
	engineDown chan struct{}
	eng        Engine
	agent      *node.Agent
	stopEngine context.CancelFunc
	engineDone chan struct{}
	// From awaitReady: the speed measured (0 when no test ran).
	speed float64
}

// newPilotRun fills in the defaults of o and d and notes when the pilot started and under which
// wrapper.
func newPilotRun(o Options, d Deps) *pilotRun {
	o.defaults()
	if d.Log == nil {
		d.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if d.Tick <= 0 {
		d.Tick = time.Second
	}
	if d.Parent == nil {
		d.Parent = defaultParent()
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	r := &pilotRun{key: newEngineKey(), othersDuring: -1}
	if d.Devices == nil {
		out := io.Writer(&r.facts)
		if d.EngineOutput != nil {
			out = io.MultiWriter(d.EngineOutput, &r.facts)
		}
		d.Devices = func(ctx context.Context, cmd engine.Command) (Device, error) {
			return listDevices(ctx, cmd, r.backend, d.pick, out)
		}
	}
	if d.Driver == nil {
		d.Driver = boundedDriver(func(ctx context.Context) (setup.Driver, error) { return setup.ReadDriver(ctx, setup.ExecSMI{}) }, driverWait)
	}
	if d.SpeedTest == nil {
		d.SpeedTest = func(ctx context.Context, base string) (setup.Speed, error) {
			return speedTest(ctx, r.engineClient, base, r.key, setup.SpeedPromptTokens, setup.SpeedPredict)
		}
	}
	if d.ShortSpeedTest == nil {
		d.ShortSpeedTest = func(ctx context.Context, base string) (setup.Speed, error) {
			return speedTest(ctx, r.engineClient, base, r.key, shortPromptTokens, shortPredict)
		}
	}
	if d.WatchGPU == nil {
		d.WatchGPU = watchGPU
	}
	if d.ModelPin == nil {
		d.ModelPin = func(t setup.Tier) setup.Model { return t.Model }
	}
	if d.DraftPin == nil {
		d.DraftPin = func(t setup.Tier) setup.Model {
			if t.Draft == nil {
				return setup.Model{}
			}
			return t.Draft.Model
		}
	}
	if d.endWrapper == nil {
		d.endWrapper = endWrapper
	}
	r.o, r.d, r.log = o, d, d.Log
	r.start = d.Now()
	r.parent = d.Parent()
	return r
}

// fail ends a pilot that cannot start.
func (r *pilotRun) fail(err error) Result {
	// The log and the summary are public: no folder above a file's name (C:\Users\<name>\...).
	msg := basePaths(err.Error())
	logListing(r.log, err, "first")
	r.log.Error("pilot cannot start", "err", msg)
	writeSummary(r.o.Summary, Summary{Agent: node.AgentVersion(), Reason: ReasonEngine, Error: msg}, r.log)
	return Result{Reason: ReasonEngine, Code: engineExitCode(servedBefore(r.o))}
}

// stopped ends a pilot on SIGTERM before it served (nothing of the engine runs).
func (r *pilotRun) stopped() Result {
	r.log.Info("pilot ended before serving", "reason", ReasonSigterm)
	writeSummary(r.o.Summary, Summary{Agent: node.AgentVersion(), Reason: ReasonSigterm,
		ServedSeconds: int64(r.d.Now().Sub(r.start) / time.Second)}, r.log)
	return Result{Reason: ReasonSigterm}
}

// checkModelWatched is checkModel, ended early when the wrapper (parent) goes away: a wrapper
// killed without sending SIGTERM leaves the pilot an orphan, which must not keep reading 13-14 GB
// for minutes.
func (r *pilotRun) checkModelWatched(ctx context.Context, path string, pins []tierPin) (string, error) {
	hctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		t := time.NewTicker(r.d.Tick)
		defer t.Stop()
		for {
			select {
			case <-hctx.Done():
				return
			case <-t.C:
				if r.d.Parent() != r.parent {
					cancel(errWrapperGone)
					return
				}
			}
		}
	}()
	sum, err := checkModel(hctx, r.o.EngineDir, path, pins, r.d.Now, r.log)
	if err != nil && ctx.Err() == nil && errors.Is(context.Cause(hctx), errWrapperGone) {
		r.log.Warn("the wrapper is gone; stopping")
		return "", errWrapperGone
	}
	return sum, err
}

// Run runs one pilot until it ends by one of its rules or ctx ends (SIGTERM). It returns why.
//
// Each phase returns the pilot's result and true when the pilot ends there. The engine's key file
// and scratch folder are removed when Run returns, the scratch folder first.
func Run(ctx context.Context, o Options, d Deps) Result {
	r := newPilotRun(o, d)
	if res, ended := r.resolve(ctx); ended {
		return res
	}
	if res, ended := r.verifyModel(ctx); ended {
		return res
	}
	if res, ended := r.chooseTier(ctx); ended {
		return res
	}
	if res, ended := r.engineSettings(); ended {
		return res
	}
	defer os.Remove(r.s.APIKeyFile)
	if res, ended := r.engineScratch(); ended {
		return res
	}
	defer os.RemoveAll(r.scratch)
	if res, ended := r.engineCommand(); ended {
		return res
	}
	if res, ended := r.checkSandbox(ctx); ended {
		return res
	}
	r.makeEngine()
	r.makeAgent()
	r.startEngine()
	if res, ended := r.awaitReady(ctx); ended {
		return res
	}
	return r.serve(ctx)
}

// resolve checks the gateway's URL, reads the credential, makes the options' paths absolute and
// finds the engine's program, unpacking its archive when there is one.
func (r *pilotRun) resolve(ctx context.Context) (Result, bool) {
	o := &r.o
	if !strings.HasPrefix(o.Gateway, "wss://") && !strings.HasPrefix(o.Gateway, "ws://") {
		return r.fail(fmt.Errorf("--gateway must be a ws:// or wss:// URL")), true
	}
	var err error
	if r.cred, err = readCredential(o.CredentialFile, o.ProjectDir); err != nil {
		return r.fail(err), true
	}
	// BOINC gives the task's files as paths relative to its slot folder (boinc_resolve), and
	// llama-server runs in its own folder: make every path absolute first.
	for _, p := range []*string{&o.Model, &o.Drafter, &o.LlamaServer, &o.EngineArchive, &o.EngineDir} {
		if *p != "" {
			if *p, err = filepath.Abs(*p); err != nil {
				return r.fail(err), true
			}
		}
	}
	r.exe, r.libDir = o.LlamaServer, ""
	if r.exe == "" {
		if r.exe, r.libDir, err = Unpack(ctx, o.EngineArchive, o.EngineDir); err != nil {
			if ctx.Err() != nil {
				// SIGTERM during the first unpack: nothing runs yet, and the partial unpack is gone.
				r.log.Info("pilot ended while unpacking the engine", "reason", ReasonSigterm)
				writeSummary(o.Summary, Summary{Agent: node.AgentVersion(), Reason: ReasonSigterm,
					ServedSeconds: int64(r.d.Now().Sub(r.start) / time.Second)}, r.log)
				return Result{Reason: ReasonSigterm}, true
			}
			return r.fail(err), true
		}
	}
	if r.backend, err = setup.BackendOf(r.exe); err != nil {
		return r.fail(err), true
	}
	return Result{}, false
}

// verifyModel checks the model file BOINC brought against the pinned SHA-256 of a tier it may
// serve (or a match remembered for this very file): the work unit's MD5 comes from the project's
// server, not the signed app. This comes first, before anything of the engine runs (even
// --list-devices), and before the card's checks, which need the engine: on a card it then refuses,
// the first task spends a hash it did not need, which later tasks on the same file find remembered.
func (r *pilotRun) verifyModel(ctx context.Context) (Result, bool) {
	mi, err := os.Stat(r.o.Model)
	if err != nil {
		return r.fail(fmt.Errorf("model: %w", pathless(err))), true
	}
	r.modelSize = mi.Size()
	pins, err := modelPins(r.o.Tier, r.d.ModelPin)
	if err != nil {
		return r.fail(err), true
	}
	// A tier named on the command line: its family's engine requirement before the hash, which takes
	// minutes on a first task (with TierAuto, chooseTier checks it).
	if t, ok := setup.TierByNameAll(r.o.Tier); ok {
		if err := checkBuild(t, r.exe); err != nil {
			return r.fail(err), true
		}
	} else if err := sizedBuildCheck(pins, r.modelSize, r.exe); err != nil {
		return r.fail(err), true
	}
	if r.modelSum, err = r.checkModelWatched(ctx, r.o.Model, pins); err != nil {
		if errors.Is(err, errWrapperGone) || ctx.Err() != nil {
			return r.stopped(), true
		}
		return r.fail(err), true
	}
	if r.d.Parent() != r.parent { // gone while the file was hashed
		r.log.Warn("the wrapper is gone; stopping")
		return r.stopped(), true
	}
	return Result{}, false
}

// chooseTier lists the card, checks the NVIDIA driver against the engine's requirement (driver.go), picks
// the tier and checks that the model file and the card are the tier's. A card refused below the speed
// floor recently is refused again here.
func (r *pilotRun) chooseTier(ctx context.Context) (Result, bool) {
	o, d, log := r.o, r.d, r.log
	// Before the listing: a driver too old for CUDA to start fails it.
	drv, req, checkDrv := r.readDriver(ctx)
	// The card as the engine will see it: the same program, libraries and CUDA_VISIBLE_DEVICES.
	devCmd := engine.Command{Path: r.exe, Env: []string{"GGML_NO_BACKTRACE=1"}, Dir: filepath.Dir(r.exe)}
	if r.libDir != "" {
		devCmd.Env = append(devCmd.Env, "LD_LIBRARY_PATH="+r.libDir)
	}
	dev, err := d.Devices(ctx, devCmd)
	if err != nil {
		if ctx.Err() != nil {
			return r.stopped(), true
		}
		if checkDrv {
			if f, refused := r.checkDriver(drv, req, Device{}, false); refused {
				return r.driverRefused(f), true
			}
		}
		return r.fail(err), true
	}
	if checkDrv {
		if f, refused := r.checkDriver(drv, req, dev, true); refused {
			if ctx.Err() != nil { // SIGTERM meanwhile: the client is stopping the task, not to postpone it
				return r.stopped(), true
			}
			return r.driverRefused(f), true
		}
	}
	tier, how, err := pickTier(o.Tier, r.modelSize, dev)
	if err != nil {
		return r.fail(err), true
	}
	r.dev, r.tier = dev, tier
	log.Info("pilot tier", "tier", tier.Name, "chosen_by", how, "model", tier.Alias, "ctx", tier.Ctx,
		"gpu", dev.Desc, "total_mib", dev.TotalMiB, "free_mib", dev.FreeMiB)
	if p := d.ModelPin(tier); p.SHA256 != r.modelSum || p.Size != r.modelSize {
		// --tier auto on a card whose tier is not the file's (only with pins of the same size).
		return r.fail(fmt.Errorf("the model file is not the %s tier's pinned file (%s)", tier.Name, p.SHA256)), true
	}
	if err := checkBuild(tier, r.exe); err != nil {
		return r.fail(err), true
	}
	if res, ended := r.verifyDrafter(ctx); ended {
		return res, true
	}
	// A refusal below the speed floor on this card, recently: refuse again before loading the model, and
	// before the free memory is checked, so that a task the client starts again during the postponement
	// postpones again even when other programs took the card's memory meanwhile.
	r.eid = engineID(o, r.exe)
	gpu := os.Getenv("CUDA_VISIBLE_DEVICES")
	if r.backend == setup.Vulkan {
		gpu = dev.Name
	}
	r.slow = slowKey(dev, tier.Name, r.eid, gpu)
	if p, ok := cachedSlow(o.EngineDir, r.slow, d.Now()); ok && o.MinTPS > 0 && p.TPS < o.MinTPS {
		code := r.refuse(slowRefusal(dev, p, nil, o.MinTPS), Summary{Agent: node.AgentVersion(), Reason: ReasonSlow,
			ServedSeconds: int64(d.Now().Sub(r.start) / time.Second), Tier: tier.Name})
		log.Info("pilot ended", "reason", ReasonSlow, "requests", 0, "code", code)
		return Result{Reason: ReasonSlow, Code: code}, true
	}
	if err := checkCard(tier, dev); err != nil {
		return r.fail(err), true
	}
	return Result{}, false
}

// verifyDrafter checks the tier's own draft model file (Options.Drafter), for a tier that has one,
// against its pinned SHA-256, as verifyModel checks the model: BOINC brings it as a second file of
// the work unit, checked only against the MD5 the project's server gives.
func (r *pilotRun) verifyDrafter(ctx context.Context) (Result, bool) {
	t := r.tier
	if t.Draft == nil {
		return Result{}, false
	}
	if r.o.Drafter == "" {
		return r.fail(fmt.Errorf("the %s tier speculates with its own draft model (%s), and the pilot was given none (--drafter)", t.Name, t.Draft.SpecType)), true
	}
	if _, err := r.checkModelWatched(ctx, r.o.Drafter, []tierPin{{Tier: t.Name, Kind: "drafter", Model: r.d.DraftPin(t)}}); err != nil {
		if errors.Is(err, errWrapperGone) || ctx.Err() != nil {
			return r.stopped(), true
		}
		return r.fail(err), true
	}
	if r.d.Parent() != r.parent { // gone while the file was hashed
		r.log.Warn("the wrapper is gone; stopping")
		return r.stopped(), true
	}
	return Result{}, false
}

// engineFiles are the files the engine reads beside its program and libraries (its sandbox): the
// model, the drafter when the tier has one, and its key file.
func (r *pilotRun) engineFiles() []string {
	files := []string{r.o.Model}
	if r.tier.Draft != nil {
		files = append(files, r.o.Drafter)
	}
	return append(files, r.s.APIKeyFile)
}

// engineSettings makes the tier's engine settings, with the prompt cache, the port and the key
// file. When it does not end the pilot, the key file is written: Run removes it.
func (r *pilotRun) engineSettings() (Result, bool) {
	r.s = r.tier.Engine(r.exe, r.o.Model)
	if d := r.tier.Draft; d != nil {
		// The tier's own drafter, always on, from the file the task brought (verifyDrafter).
		r.s = r.s.WithSpec(*d, r.o.Drafter)
	}
	var cacheFrom string
	r.s.CacheRAMMiB, cacheFrom = cacheRAM(r.o, setup.SystemRAMMiB())
	r.log.Info("prompt cache", "cache_ram_mib", r.s.CacheRAMMiB, "from", cacheFrom)
	// Several pilots (one per GPU) and the volunteer's own programs share 127.0.0.1: take a
	// free port rather than the node's fixed 8000. On Windows the engine listens on a Unix socket
	// instead (engineCommand); llama-server still wants a --port, which it then ignores.
	var err error
	if runtime.GOOS == "windows" {
		r.s.Port = 1
	} else if r.s.Port, err = freePort(); err != nil {
		return r.fail(err), true
	}
	// Every request but /health needs the key: other programs of the machine's users, which can
	// reach 127.0.0.1 too, cannot use the engine or read its /slots and /metrics.
	if r.s.APIKeyFile, err = writeEngineKey(r.d.WorkDir, r.key); err != nil {
		return r.fail(fmt.Errorf("engine key file: %w", err)), true
	}
	return Result{}, false
}

// engineScratch makes the engine's scratch folder beside its key file. When it does not end the
// pilot, the folder is there: Run removes it.
func (r *pilotRun) engineScratch() (Result, bool) {
	var err error
	if r.scratch, err = makeScratch(filepath.Dir(r.s.APIKeyFile)); err != nil {
		return r.fail(fmt.Errorf("engine scratch folder: %w", err)), true
	}
	return Result{}, false
}

// engineCommand completes the engine's settings, makes the checkpoint file and builds the
// engine's command with its sandbox.
func (r *pilotRun) engineCommand() (Result, bool) {
	o, s := r.o, &r.s
	// On Windows a loopback port is not exclusive (llama-server sets SO_REUSEADDR, and Windows then
	// lets a program of another account bind the same port and take requests, with the key): the
	// engine listens on a Unix socket in its scratch folder, which only the volunteer's account may
	// enter (its DACL, set with its Low label by the sandbox). Too long a path fails here: the
	// pilot never falls back to a port.
	if runtime.GOOS == "windows" {
		s.Socket = filepath.Join(r.scratch, engineSocket)
	}
	if r.backend == setup.Vulkan {
		s.Device = r.dev.Name // not the integrated graphics beside it
	}
	if err := s.Validate(); err != nil {
		return r.fail(fmt.Errorf("engine: %w", err)), true
	}
	r.engineClient = s.Client()
	// The wrapper reports a checkpoint when the file's time changes, not when it first appears:
	// it must exist before the first one counts.
	if err := touch(o.Checkpoint); err != nil {
		return r.fail(fmt.Errorf("checkpoint file: %w", err)), true
	}
	// The wrapper sets CUDA_VISIBLE_DEVICES to the GPU the client assigned (job.xml); the
	// engine inherits it with the rest of the environment.
	// On Linux the engine runs confined (engine.LlamaSandbox): no_new_privs, and where the kernel
	// has Landlock, only its own program and libraries, the system's, the model and its key file,
	// /proc and /sys to read (and its own threads' files in /proc to write), the GPU's device
	// files, a scratch folder to write in, and its port. It starts through the launcher, this
	// program (engine.LauncherCommand). On Windows it runs at low integrity, so it may write only
	// in its scratch folder and cannot read the task's secrets (Hide), in a Job object of that one
	// process (node/engine sandbox_windows.go); other reads and the network are not limited there.
	// It holds the model's
	// output and parses what people send; whatever goes wrong in it stays out of the volunteer's
	// files, the BOINC client's folder (account keys) and the project folder (other tasks'
	// credentials). The card's listing in chooseTier runs without it: the driver may need to load its
	// modules the first time (nvidia-modprobe, a setuid program), which no_new_privs would stop.
	r.cmd = engine.Command{Path: r.exe, Args: s.Args(), Env: append(s.Env(), "TMPDIR="+r.scratch, "CUDA_CACHE_PATH="+r.scratch),
		Dir: filepath.Dir(r.exe), Sandbox: engine.LlamaSandbox(r.exe, r.libDir, r.engineFiles(), r.scratch, s.Port)}
	// Every engine logs at envEngineVerbosity: where it put the model (load_tensors' layers and
	// buffers, which cpuWatch and gpudiag read) is at verbosity 4 from b13681 on, with CUDA too.
	r.cmd.Env = append(r.cmd.Env, envEngineVerbosity)
	if r.backend == setup.Vulkan {
		r.cmd.Sandbox = r.cmd.Sandbox.ForVulkan()
		// Mesa's shader cache is in the home folder otherwise, which the sandbox closes.
		r.cmd.Env = append(r.cmd.Env, "MESA_SHADER_CACHE_DIR="+r.scratch)
	}
	if runtime.GOOS == "windows" {
		r.cmd.Env = append(r.cmd.Env, "TEMP="+r.scratch, "TMP="+r.scratch)
		// Reads are not limited there: hide the secrets from the engine (the client's
		// init_data.xml in the slot and its account files hold the account key; the credential).
		r.cmd.Sandbox.Hide = secretFiles(r.d.WorkDir, o.CredentialFile, o.ProjectDir)
	}
	if r.libDir != "" {
		r.cmd.Env = append(r.cmd.Env, "LD_LIBRARY_PATH="+r.libDir)
	}
	if r.d.command != nil {
		r.d.command(&r.cmd)
	}
	return Result{}, false
}

// checkSandbox lists the card once more, in the engine's sandbox: a driver that needs something
// the sandbox does not allow fails CUDA there, and llama-server would serve from the CPU, fail the
// speed test after the long prompt and end the task an hour later with the GPU idle. A few seconds
// now. On Windows the same holds for low integrity: CUDA there is not tested on every driver.
func (r *pilotRun) checkSandbox(ctx context.Context) (Result, bool) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		return Result{}, false
	}
	o, d, log, cmd := r.o, r.d, r.log, r.cmd
	dev, err := d.Devices(ctx, engine.Command{Path: cmd.Path, Env: cmd.Env, Dir: cmd.Dir, Sandbox: cmd.Sandbox})
	if err == nil && dev.Cards != r.dev.Cards {
		// With another number of cards to choose from, the assigned number may mean another task's card.
		err = fmt.Errorf("it shows another number of identical AMD cards (%d) than outside it (%d)", max(dev.Cards, 1), max(r.dev.Cards, 1))
	}
	if err == nil && r.backend == setup.Vulkan && dev.Name != r.s.Device {
		// Vulkan numbers the devices it finds, and the sandbox hides some (an NVIDIA card beside the
		// AMD one): the engine gets the card's name there. It is the same card: the machine's one, or
		// the one at the same place among as many identical ones.
		log.Info("the card has another name in the engine's sandbox", "outside", r.s.Device, "inside", dev.Name)
		r.s.Device = dev.Name
		r.cmd.Args = r.s.Args()
	}
	if err == nil {
		return Result{}, false
	}
	if ctx.Err() != nil {
		return r.stopped(), true
	}
	reason, code := ReasonSandbox, engineExitCode(servedBefore(o))
	if errors.Is(err, errNoGPU) {
		reason = ReasonNoGPU
		err = fmt.Errorf("%s does not start in the engine's sandbox: the engine lists the GPU outside "+
			"it but not in it (its messages are in engine.log): %w", r.backend.Label(), err)
		if code != 0 {
			code = ExitNoGPU
		}
	} else {
		err = fmt.Errorf("the engine could not list the GPUs in its sandbox: %w", err)
	}
	logListing(log, err, "sandbox")
	log.Error("pilot cannot serve", "reason", reason, "err", err)
	writeSummary(o.Summary, Summary{Agent: node.AgentVersion(), Reason: reason,
		ServedSeconds: int64(d.Now().Sub(r.start) / time.Second), Tier: r.tier.Name, Error: err.Error()}, log)
	log.Info("pilot ended", "reason", reason, "requests", 0, "code", code)
	return Result{Reason: reason, Code: code}, true
}

// engineExited counts the engine ending on its own (the engine's OnExit): at engineFailures the
// pilot gives up, and at once when the engine ran out of the card's memory before the pilot served.
func (r *pilotRun) engineExited(err error, in time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.exits++
	r.cpu.restarted() // the next start says anew where it put the model
	// The log and the summary are public, and a failed start names the program's full path (on Windows
	// with the account's name).
	err = errors.New(basePaths(err.Error()))
	r.lastExit = err
	r.log.Warn("engine ended", "err", err, "restart_in", in, "count", r.exits)
	// Before it served, the engine's own last lines are the only account of why it ended that
	// reaches the project (engine.log goes with the slot folder): a start that fails every time
	// ("exit status 1": a model, memory or socket error) is otherwise not diagnosable.
	if tail := r.tail.take(); tail != "" && !r.serving.Load() {
		for _, l := range strings.Split(tail, "\n") {
			r.log.Warn("engine output", "line", l)
		}
	}
	if line, ok := r.alloc.failed(); ok && !r.serving.Load() && !r.down {
		r.outOfMemory = true
		r.log.Warn("the engine ran out of the GPU's memory; not starting it again", "line", line)
		// Now, inside OnExit: the supervisor reads the request before its restart timer, which would
		// otherwise start the engine again if awaitReady comes later than the back-off (ready may still
		// wait for a device listing to end). Stop only queues the request.
		r.eng.Stop()
	}
	if !r.down && (r.exits >= engineFailures || r.outOfMemory) {
		r.down = true
		close(r.engineDown)
	}
}

// downReason is why engineDown is closed: ReasonGPUMemory or ReasonEngine.
func (r *pilotRun) downReason() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.outOfMemory {
		return ReasonGPUMemory
	}
	return ReasonEngine
}

// withLastExit adds to err why the engine last ended on its own, if it did.
func (r *pilotRun) withLastExit(err error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lastExit == nil {
		return err
	}
	return fmt.Errorf("%w (last: %v)", err, r.lastExit)
}

// makeEngine makes the engine for the command; it does not run yet.
func (r *pilotRun) makeEngine() {
	r.engineDown = make(chan struct{})
	r.cpuDown = make(chan struct{})
	r.cpu.onCPU = r.cpuFallback
	newEngine := r.d.NewEngine
	if newEngine == nil {
		newEngine = func(cmd engine.Command, s setup.EngineSettings, out io.Writer, onExit func(error, time.Duration)) Engine {
			return engine.New(cmd, engine.Options{Output: out, Log: r.log.With("part", "engine"),
				OnExit: onExit, PreStart: s.CheckPort, StopWait: 2 * time.Second})
		}
	}
	outs := []io.Writer{&r.tail, &r.alloc, &r.cpu}
	if r.d.EngineOutput != nil {
		outs = append(outs, r.d.EngineOutput)
	}
	if r.backend == setup.Vulkan {
		outs = append(outs, &r.facts)
	}
	out := io.MultiWriter(outs...)
	r.eng = newEngine(r.cmd, r.s, out, r.engineExited)
}

// makeAgent makes the node agent that will serve the gateway from the engine; it does not run yet.
func (r *pilotRun) makeAgent() {
	o, s, log := r.o, r.s, r.log
	cfg := node.Config{GatewayURL: o.Gateway, Token: r.cred, Upstream: s.Upstream(), UpstreamKey: r.key, UpstreamTransport: s.Transport(),
		Models: []protocol.ModelInfo{s.ModelInfo()}, Preset: s.Preset(r.tier.Name), EngineControl: r.eng,
		Watchdog: -1, // a dead gateway ends the pilot by the idle rule, not by a restart
		// The served marker goes in as soon as the first answer's done message is sent: on Windows
		// the wrapper may end the pilot with TerminateProcess at any moment.
		AfterDone: func() {
			if !r.servedMark.Load() && markServed(o, log, false) {
				r.servedMark.Store(true)
			}
		}}
	if r.d.AgentConfig != nil {
		r.d.AgentConfig(&cfg)
	}
	r.agent = node.New(cfg, log)
}

// startEngine runs the engine until stopEngine; engineDone closes when it has ended.
func (r *pilotRun) startEngine() {
	var ectx context.Context
	ectx, r.stopEngine = context.WithCancel(context.Background())
	r.engineDone = make(chan struct{})
	eng, done := r.eng, r.engineDone
	go func() {
		defer close(done)
		eng.Run(ectx)
	}()
}

// awaitReady waits until the pilot may connect: the engine loads the model, then the speed floor
// (or a recent pass on this card, tier and engine). The engine is stopped again on a refusal or
// SIGTERM, and the pilot ends.
func (r *pilotRun) awaitReady(ctx context.Context) (Result, bool) {
	o, d, log := r.o, r.d, r.log
	speed, why, err := r.ready(ctx)
	if why == "" && d.Parent() != r.parent { // gone between ready's own checks
		log.Warn("the wrapper is gone; stopping")
		why = ReasonSigterm
	}
	r.speed = speed
	if why == "" {
		return Result{}, false
	}
	r.stopEngine()
	select {
	case <-r.engineDone:
	case <-time.After(o.StopBudget):
		log.Warn("engine still stopping; leaving it to its parent-death signal")
	}
	sum := Summary{Agent: node.AgentVersion(), Reason: why, ServedSeconds: int64(d.Now().Sub(r.start) / time.Second),
		Tier: r.tier.Name, SpeedTPS: speed}
	code := 0
	switch why {
	case ReasonSlow, ReasonGPUMemory, ReasonCPU:
		var f refusal
		switch why {
		case ReasonSlow:
			f = slowRefusal(r.dev, r.slowPass, &r.slowTest, o.MinTPS)
		case ReasonGPUMemory:
			f = memoryRefusal(r.dev, r.tier, r.memoryOthers(ctx))
		case ReasonCPU:
			f = cpuRefusal(r.dev, r.cpuReason(), d.Now(), r.backend)
		}
		// Run's own cleanup, now: on Windows a postponement ends the wrapper, after which the client may
		// end the pilot at any time.
		os.Remove(r.s.APIKeyFile)
		os.RemoveAll(r.scratch)
		code = r.refuse(f, sum)
	default:
		if why != ReasonSigterm {
			if why == ReasonEngine {
				err = r.withLastExit(err)
			}
			sum.Error = err.Error()
			log.Error("pilot cannot serve", "reason", why, "err", err)
			code = engineExitCode(servedBefore(o))
		}
		writeSummary(o.Summary, sum, log)
	}
	log.Info("pilot ended", "reason", why, "requests", 0, "code", code)
	return Result{Reason: why, Code: code}, true
}

// serve connects the agent to the gateway, serves until one of the pilot's rules ends it, stops
// and reports.
func (r *pilotRun) serve(ctx context.Context) Result {
	actx, stopAgent := context.WithCancel(context.Background())
	agentDone := make(chan error, 1)
	r.serving.Store(true)
	go func() { agentDone <- r.agent.Run(actx) }()
	r.log.Info("pilot started", "agent", node.AgentVersion(), "tier", r.tier.Name, "max_serve", r.o.MaxServe, "idle_exit", r.o.IdleExit)

	tick := time.NewTicker(r.d.Tick)
	defer tick.Stop()
	w := watch{o: r.o, start: r.start, lastActive: r.start, nextSlice: r.start.Add(r.o.Slice)}
	reason, gone, marked := r.watchRules(ctx, tick.C, &w, agentDone)
	reason = r.stop(ctx, reason, gone, stopAgent, agentDone)
	return r.finish(reason, w.connected, marked)
}

// watchRules applies the pilot's rules at each tick until one ends it, and returns the reason.
// gone: the wrapper is gone (the client killed it and may give the GPU to another task now).
// marked: this task's served marker is written.
func (r *pilotRun) watchRules(ctx context.Context, tick <-chan time.Time, w *watch, agentDone chan error) (reason string, gone, marked bool) {
	d, log := r.d, r.log
	// The served marker is written once the gateway is sent the first answer's done message
	// (AfterDone), not only at the end: on Windows the wrapper ends the pilot with TerminateProcess
	// (no SIGTERM, no end), and a later run of the task must still know that this one served. A
	// write that failed there is tried again at each tick (and logged once).
	markWarned := false
	// The secrets hidden from the engine (Windows), hidden again every hideEvery: the client writes
	// init_data.xml anew when the project's preferences change.
	var hide []string
	if r.cmd.Sandbox != nil {
		hide = r.cmd.Sandbox.Hide
	}
	nextHide := d.Now().Add(hideEvery)
	for reason == "" {
		select {
		case <-ctx.Done():
			reason = ReasonSigterm
		case <-r.engineDown:
			reason = ReasonEngine
		case <-r.cpuDown: // a restart landed on the CPU: the agent is paused already (cpuFallback)
			reason = ReasonCPU
		case err := <-agentDone:
			// Watchdog off and no Leave yet: only a bug ends the agent here.
			log.Error("the agent ended", "err", err)
			agentDone <- err
			reason = ReasonEngine
		case <-tick:
			if p := d.Parent(); p != r.parent {
				log.Warn("the wrapper is gone; stopping")
				reason, gone = ReasonSigterm, true
				break
			}
			st := r.agent.Status()
			reason = w.step(d.Now(), st, log)
			if !marked && st.Total.Requests > 0 {
				marked = r.servedMark.Load() || markServed(r.o, log, !markWarned)
				markWarned = true
			}
			if len(hide) > 0 && !d.Now().Before(nextHide) {
				engine.Hide(hide)
				nextHide = d.Now().Add(hideEvery)
			}
		}
	}
	return reason, gone, marked
}

// stop stops the pilot: pause first (the gateway routes nothing new here, and a request already on
// its way is refused, which the gateway retries elsewhere), let those in flight finish as long as
// the reason allows, leave with the reason, stop the engine. The stop's deadlines are wall-clock
// time, like the wrapper's kill and the time.Until that measures them, not d.Now's. It returns the
// reason the pilot left with: ReasonSigterm when SIGTERM came during the drain at the time limit.
func (r *pilotRun) stop(ctx context.Context, reason string, gone bool, stopAgent context.CancelFunc, agentDone <-chan error) string {
	o, log, agent := r.o, r.log, r.agent
	now := time.Now()
	deadline := now.Add(o.StopBudget)
	drain := sigtermDrain(o.StopBudget)
	switch {
	case reason == ReasonTime:
		drain, deadline = o.DrainWait, now.Add(o.DrainWait+o.StopBudget)
	case reason == ReasonEngine || reason == ReasonCPU || gone: // nothing to wait for, or no time: the GPU is wanted now
		drain = 0
	}
	log.Info("pilot stopping", "reason", reason, "drain", drain)
	agent.Pause()
	poll := r.d.Tick/4 + time.Millisecond
	// Only the long drain at the time limit gives way to SIGTERM; the others end within the budget.
	dctx := context.Background()
	if reason == ReasonTime {
		dctx = ctx
	}
	if !waitIdle(dctx, agent, drain, poll) {
		// SIGTERM during the drain at the time limit: the wrapper's kill counts from now, and
		// requests still in flight get the same drain as at any SIGTERM.
		reason, deadline, drain = ReasonSigterm, time.Now().Add(o.StopBudget), sigtermDrain(o.StopBudget)
		log.Info("pilot stopping", "reason", reason, "drain", drain)
		waitIdle(context.Background(), agent, drain, poll)
	}
	if n := agent.Status().SlotsInUse; n > 0 {
		log.Warn("requests still in flight; leaving anyway", "requests", n)
	}
	closeReason := reason
	if reason == ReasonCPU {
		closeReason = ReasonEngine // the close reason the gateway knows: its engine failed
	}
	agent.Leave(protocol.PilotClosePrefix+closeReason, min(2*time.Second, time.Until(deadline)))
	stopAgent()
	select {
	case <-agentDone:
	case <-time.After(max(time.Until(deadline)/4, 0)):
	}
	r.stopEngine()
	select {
	case <-r.engineDone:
	case <-time.After(max(time.Until(deadline), 0)):
		log.Warn("engine still stopping; leaving it to its parent-death signal")
	}
	return reason
}

// finish writes the summary of a pilot that served, with the fraction done and the served marker,
// and returns its result.
func (r *pilotRun) finish(reason string, connected, marked bool) Result {
	o, log := r.o, r.log
	st := r.agent.Status()
	sum := Summary{Agent: node.AgentVersion(), Reason: reason, ServedSeconds: int64(r.d.Now().Sub(r.start) / time.Second),
		Connected: connected, Requests: st.Total.Requests, Failed: st.Total.Failed,
		PromptTokens: st.Total.PromptTokens, CompletionTokens: st.Total.CompletionTokens, Tier: r.tier.Name, SpeedTPS: r.speed}
	served := sum.Requests > 0
	if reason == ReasonCPU {
		// The served marker first: a task that served is not postponed (refuse), it ends for its credit.
		if served && !marked {
			markServed(o, log, true)
		}
		// Not postponed: it left with "pilot: engine", which ends its credential for good.
		code := r.refuseOr(cpuRefusal(r.dev, r.cpuReason(), r.d.Now(), r.backend), sum, false)
		if served {
			code = 0 // its work counts, even where no marker could be written
		}
		log.Info("pilot ended", "reason", reason, "requests", sum.Requests, "served_s", sum.ServedSeconds, "code", code)
		return Result{Reason: reason, Code: code}
	}
	select {
	case <-r.engineDown:
		if reason == ReasonEngine {
			sum.Error = r.withLastExit(errors.New("the engine kept failing while the pilot served")).Error()
		}
	default: // the agent ended by itself: the engine is not why
	}
	writeSummary(o.Summary, sum, log)
	if reason == ReasonTime || reason == ReasonIdle {
		writeFraction(o.FractionDone, 1)
	}
	if served && !marked {
		markServed(o, log, true)
	}
	code := 0
	if reason == ReasonEngine {
		code = engineExitCode(served || servedBefore(o))
	}
	log.Info("pilot ended", "reason", reason, "requests", sum.Requests, "served_s", sum.ServedSeconds, "code", code)
	return Result{Reason: reason, Code: code}
}

// engineDownErr is ready's result when the engine failed for good before the pilot could serve, for
// downReason's reason: ReasonGPUMemory's refusal comes later, once the card is listed again (awaitReady).
func engineDownErr(reason string) (float64, string, error) {
	if reason == ReasonGPUMemory {
		return 0, ReasonGPUMemory, nil
	}
	return 0, ReasonEngine, errors.New("the engine kept failing before the pilot could serve")
}

// ready waits for the engine to load the model and applies the speed floor, unless this card, tier
// and engine passed it within speedCacheFor. It returns the speed measured (0 when none ran) and,
// when the pilot must not serve, the reason (ReasonSigterm, ReasonEngine, ReasonGPUMemory or ReasonSlow)
// and why (none with ReasonSlow and ReasonGPUMemory: awaitReady's refusal tells). A
// refusal below the floor is remembered under the run's slowKey, a pass forgets it. SIGTERM, the
// engine failing for good and the wrapper going away end it at once.
func (r *pilotRun) ready(ctx context.Context) (float64, string, error) {
	o, d, s, log := r.o, r.d, r.s, r.log
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	why := ReasonSigterm
	var mu sync.Mutex
	go func() {
		t := time.NewTicker(d.Tick)
		defer t.Stop()
		for {
			select {
			case <-pctx.Done():
				return
			case <-r.engineDown:
				mu.Lock()
				why = ReasonEngine
				mu.Unlock()
				cancel()
				return
			case <-r.cpuDown:
				mu.Lock()
				why = ReasonCPU
				mu.Unlock()
				cancel()
				return
			case <-t.C:
				if d.Parent() != r.parent {
					log.Warn("the wrapper is gone; stopping")
					cancel()
					return
				}
			}
		}
	}()
	// ended: pctx ended (SIGTERM, the wrapper gone, or the engine failing for good).
	ended := func() (float64, string, error) {
		mu.Lock()
		defer mu.Unlock()
		if why == ReasonEngine {
			return engineDownErr(r.downReason())
		}
		if why == ReasonCPU {
			return 0, ReasonCPU, nil
		}
		return 0, ReasonSigterm, nil
	}
	if err := waitHealthy(pctx, s.Client(), s.Upstream(), r.key, o.EngineWait, min(250*time.Millisecond, d.Tick*25)); err != nil {
		if pctx.Err() == nil {
			return 0, ReasonEngine, fmt.Errorf("the engine did not load the model within %s", o.EngineWait)
		}
		return ended()
	}
	r.cpu.settle() // the engine answers: its load is over
	select {
	case <-r.engineDown: // the engine gave up, and a restart answered before the watch above saw it
		return engineDownErr(r.downReason())
	case <-r.cpuDown: // the same for an engine on the CPU
		return 0, ReasonCPU, nil
	default:
	}
	switch place, layers, _ := r.cpu.state(); place {
	case placeGPU:
		log.Info("engine loaded the model onto the GPU", "layers", layers)
	case placeUnknown:
		// Not the pinned engine's output, or not read yet: a later line on the CPU still ends the pilot.
		log.Info("engine loaded the model; its output did not say where yet")
	}
	key := speedKey(r.dev, r.tier.Name, r.eid)
	// A pass counts only under the floor in force now; with no floor the test always runs.
	if p, ok := cachedPass(o.EngineDir, key, d.Now()); ok && o.MinTPS > 0 && p.TPS >= o.MinTPS {
		log.Info("speed floor passed recently; no test", "tps", p.TPS, "at", p.At.UTC().Format(time.RFC3339))
		return 0, "", nil
	}
	log.Info("speed test", "prompt_tokens", setup.SpeedPromptTokens, "min_tps", max(o.MinTPS, 0))
	sp, over, err := r.testedWithUse(pctx)
	if over {
		return ended()
	}
	if err != nil {
		return 0, ReasonEngine, err
	}
	log.Info("speed test done", "tps", sp.TPS, "prompt_tokens", sp.PromptTokens, "prompt_s", sp.PromptSeconds)
	if o.MinTPS > 0 && sp.TPS < o.MinTPS {
		r.slowPass = speedPass{TPS: sp.TPS, At: d.Now()}
		r.slowPass.OthersMiB, r.slowPass.OthersWhen = othersOn(r.othersDuring, r.dev)
		if sp.TPS > 0 {
			if err := rememberSlow(o.EngineDir, r.slow, r.slowPass); err != nil {
				log.Warn("cannot remember the speed test", "err", err)
			}
		}
		r.slowTest = sp
		r.speedExtras(pctx)
		return sp.TPS, ReasonSlow, nil
	}
	if o.MinTPS > 0 {
		if err := rememberPass(o.EngineDir, key, r.slow, speedPass{TPS: sp.TPS, At: d.Now()}); err != nil {
			log.Warn("cannot remember the speed test", "err", err)
		}
	}
	// SIGTERM or the engine's end during the extras ends the pilot as during the test itself.
	if r.speedExtras(pctx); pctx.Err() != nil {
		return ended()
	}
	if r.onCPU() { // a restart during the test landed on the CPU, and the watch above has not seen it yet
		return sp.TPS, ReasonCPU, nil
	}
	return sp.TPS, "", nil
}

// speedTested runs the speed test for ready. The engine supervisor restarts a crashed engine: the
// test runs again once the engine answers, until pctx ends (over: SIGTERM, the wrapper gone, or
// the engine failing for good) or the test failed engineFailures times (err, as when the engine
// does not come back).
func (r *pilotRun) speedTested(pctx context.Context) (sp setup.Speed, over bool, err error) {
	o, d, s := r.o, r.d, r.s
	for try := 1; ; try++ {
		if sp, err = d.SpeedTest(pctx, s.Upstream()); err == nil {
			return sp, false, nil
		}
		if pctx.Err() != nil {
			return sp, true, nil
		}
		if try == engineFailures {
			return sp, false, fmt.Errorf("speed test: %w", err)
		}
		r.log.Warn("speed test failed; trying again once the engine answers", "err", err, "try", try)
		if err := waitHealthy(pctx, s.Client(), s.Upstream(), r.key, o.EngineWait, min(250*time.Millisecond, d.Tick*25)); err != nil {
			if pctx.Err() == nil {
				return sp, false, fmt.Errorf("the engine did not come back within %s", o.EngineWait)
			}
			return sp, true, nil
		}
	}
}

// cacheRAM is the engine's prompt cache in MiB for a machine with ramMiB of RAM, and what decided
// it: the option, or the BOINC client's memory limit (clientRAMPct, boincCacheRAM).
func cacheRAM(o Options, ramMiB int) (int, string) {
	switch {
	case o.CacheRAMMiB < 0:
		return 0, "--cache-ram 0"
	case o.CacheRAMMiB > maxCacheRAMMiB:
		return maxCacheRAMMiB, fmt.Sprintf("--cache-ram %d, capped at %d MiB: the task declares %d MiB to BOINC",
			o.CacheRAMMiB, maxCacheRAMMiB, pilotMemoryBoundMiB)
	case o.CacheRAMMiB > 0:
		return o.CacheRAMMiB, "--cache-ram"
	}
	dir := o.BOINCDir
	if dir == "" {
		if wd, err := os.Getwd(); err == nil {
			dir = clientDir(wd)
		}
	}
	pct, from := clientRAMPct(dir)
	return boincCacheRAM(ramMiB, pct), fmt.Sprintf("%g%% of %d MiB, the BOINC client's limit (%s)", pct, ramMiB, from)
}

// engineKeyFile is the engine's API key file (llama-server --api-key-file), in the pilot's own
// folder (Deps.WorkDir), readable by its owner only, and removed when the pilot ends.
const engineKeyFile = "engine.key"

// newEngineKey is a new random API key for the engine: 32 bytes, hex.
func newEngineKey() string {
	b := make([]byte, 32)
	rand.Read(b) // never fails (crypto/rand)
	return hex.EncodeToString(b)
}

// writeEngineKey writes key into engineKeyFile in dir ("" = the working folder), a new file only its
// owner may read, and returns its absolute path (the engine runs in its own folder).
func writeEngineKey(dir, key string) (string, error) {
	if dir == "" {
		dir = "."
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, engineKeyFile)
	// A file left by a run that was killed, or anything else in its place, goes first: the new
	// file must be this run's, with this mode.
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", pathless(err)
	}
	// Owner-only from its creation (on Windows by its DACL, set as it is created).
	f, err := createOwnerOnly(p)
	if err != nil {
		return "", pathless(err)
	}
	_, err = f.WriteString(key + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(p)
		return "", pathless(err)
	}
	return p, nil
}

// engineScratchDir is the engine's own folder for temporary files (TMPDIR, the CUDA cache), beside
// its key file: the only place its sandbox lets it write. It is made empty for each run and
// removed when the pilot ends.
const engineScratchDir = "engine-tmp"

// engineSocket is the engine's Unix socket in its scratch folder, on Windows (setup.EngineSettings.Socket).
const engineSocket = "engine.sock"

// makeScratch makes engineScratchDir in dir, empty and for its owner only, and returns its path.
func makeScratch(dir string) (string, error) {
	p := filepath.Join(dir, engineScratchDir)
	if err := os.RemoveAll(p); err != nil {
		return "", pathless(err)
	}
	if err := os.Mkdir(p, 0o700); err != nil {
		return "", pathless(err)
	}
	return p, nil
}

// servedMarker is a file in the task's folder, next to the checkpoint, that says an earlier run of
// this task served an answer: a task that BOINC restarted (after a suspend, say) runs the pilot
// again in the same folder, and the gateway's record, not the pilot's summary, adds up its runs.
func servedMarker(o Options) string {
	if o.Checkpoint == "" {
		return ""
	}
	return o.Checkpoint + ".served"
}

// markServed writes this task's served marker; false: it could not (logged when warn is set).
func markServed(o Options, log *slog.Logger, warn bool) bool {
	if p := servedMarker(o); p != "" {
		if err := touch(p); err != nil {
			if warn {
				log.Warn("cannot record that this task served", "err", err)
			}
			return false
		}
	}
	return true
}

func servedBefore(o Options) bool {
	p := servedMarker(o)
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

// engineExitCode: an engine failure is an error for BOINC (exit 1) unless the task served an
// answer: then exit 0, so that BOINC validates the result and the served work earns its credit.
func engineExitCode(served bool) int {
	if served {
		return 0
	}
	return 1
}

// watch applies the time, idle and checkpoint rules to the agent's status, one tick at a time.
type watch struct {
	o          Options
	start      time.Time
	lastActive time.Time
	lastCount  int64
	nextSlice  time.Time
	lastFrac   time.Time
	connected  bool
}

// step returns the reason to stop, or "".
func (w *watch) step(now time.Time, st node.Status, log *slog.Logger) string {
	if st.Connected {
		w.connected = true
	}
	if n := st.Total.Requests + st.Total.Failed; st.SlotsInUse > 0 || n != w.lastCount {
		w.lastActive, w.lastCount = now, n
	}
	elapsed := now.Sub(w.start)
	if now.Sub(w.lastFrac) >= 10*time.Second || w.lastFrac.IsZero() {
		writeFraction(w.o.FractionDone, min(float64(elapsed)/float64(w.o.MaxServe), 0.99))
		w.lastFrac = now
	}
	if elapsed >= w.o.MaxServe {
		return ReasonTime
	}
	idle := now.Sub(w.lastActive)
	if idle >= w.o.IdleExit {
		return ReasonIdle
	}
	if due, next := checkpointDue(now, w.nextSlice, idle, w.o.Slice, w.o.YieldIdle); due {
		w.nextSlice = next
		if err := touch(w.o.Checkpoint); err != nil {
			log.Warn("checkpoint file", "err", err)
		}
	}
	return ""
}

// checkpointDue reports whether the pilot should report a checkpoint now: past the slice
// boundary nextSlice and idle for at least yieldIdle. A busy pilot never checkpoints, so the
// client keeps it running; an idle one lets the client rotate to the volunteer's other projects.
// next is the boundary after now.
func checkpointDue(now, nextSlice time.Time, idle, slice, yieldIdle time.Duration) (due bool, next time.Time) {
	if now.Before(nextSlice) || idle < yieldIdle {
		return false, nextSlice
	}
	next = nextSlice
	for !next.After(now) {
		next = next.Add(slice)
	}
	return true, next
}

// waitIdle waits until the agent has no request in flight, at most d. It returns false when
// ctx ends first (SIGTERM).
func waitIdle(ctx context.Context, a *node.Agent, d, poll time.Duration) bool {
	end := time.Now().Add(d)
	for a.Status().SlotsInUse > 0 && time.Now().Before(end) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(poll):
		}
	}
	return true
}

// maxCredentialFile bounds what the pilot reads of the credential file, or of BOINC's soft-link
// file in its place: a pilot credential is 59 bytes, a soft-link file a path.
const maxCredentialFile = 4096

// readCredential reads the pilot credential from its file: exactly the form the gateway issues
// (node.IssuedPilotCredential), on one line. The file may be BOINC's soft-link file in the slot
// folder (`<soft_link>../../projects/…/name</soft_link>`, or a symlink): the pilot follows it itself
// rather than through the wrapper's boinc_resolve(), which would print the credential's physical
// name (also its download URL) into the stderr that BOINC shows on the public result page. For the
// same reason no error names a file. A link is followed only to a file inside projectDir (the BOINC
// project folder, from job.xml), after resolving every symlink on the way: the work unit, which the
// project's server makes and nobody signs, could otherwise bring a soft-link file of its own that
// points at any file the volunteer's account can read, and the pilot would send its content to the
// gateway. Without projectDir a link is refused.
func readCredential(path, projectDir string) (string, error) {
	if path == "" {
		return "", errors.New("--credential-file is required")
	}
	b, err := readCredentialFile(path, projectDir)
	if err != nil {
		return "", fmt.Errorf("credential file: %w", err)
	}
	if c := strings.TrimSpace(string(b)); node.IssuedPilotCredential(c) {
		return c, nil
	}
	return "", errors.New("credential file: must hold one pilot credential (pc-<12 hex digits>.<43 characters>) on one line")
}

// readCredentialFile reads the credential file at path, following a BOINC link (a symlink, or a
// soft-link file) only into projectDir.
func readCredentialFile(path, projectDir string) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, pathless(err)
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		// A symlink (BOINC makes them on Unix only) is followed as the system follows it: resolved,
		// so a ".." after a linked folder in it means what it means to the system.
		real, err := resolvedAbs(path)
		if err != nil {
			return nil, err
		}
		return readInProject(real, projectDir)
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	b, err := readSmall(func() (*os.File, error) { return os.Open(path) })
	if err != nil {
		return nil, err
	}
	if link, ok := softLink(b); ok {
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(path), link)
		}
		b, err = readInProject(link, projectDir)
		if err != nil {
			return nil, fmt.Errorf("(soft link) %w", err)
		}
	}
	return b, nil
}

// secretFiles are the task's files the engine must not read, those that exist: the client's
// init_data.xml in the slot folder (it holds the volunteer's account key, which the pilot never
// reads), the credential file and, if it is a BOINC link, the file in the project folder it leads
// to (the one readCredential read). When slot is a BOINC slot folder, also the client's own files
// that hold the same key or control it (clientSecrets).
func secretFiles(slot, credential, projectDir string) []string {
	var out []string
	add := func(p string) {
		if p == "" {
			return
		}
		if abs, err := filepath.Abs(p); err == nil {
			if fi, err := os.Stat(abs); err == nil && fi.Mode().IsRegular() && !slices.Contains(out, abs) {
				out = append(out, abs)
			}
		}
	}
	add(filepath.Join(slot, "init_data.xml"))
	for _, p := range clientSecrets(slot) {
		add(p)
	}
	if credential == "" {
		return out
	}
	add(credential)
	if target, ok := linkTarget(credential); ok && projectDir != "" {
		if rel, ok := inProject(target, projectDir); ok {
			// The label goes on the file a path names when engine.Hide runs, again later: by its
			// resolved path, so no folder link on the way, changed later, leads the label elsewhere;
			// by the path as named only when it does not resolve (a junction Go cannot follow).
			if real, err := resolvedAbs(target); err == nil {
				add(real)
			} else if abs, err := filepath.Abs(projectDir); err == nil {
				add(filepath.Join(abs, rel))
			}
		}
	}
	return out
}

// clientSecrets are the BOINC client's files in its data folder (slot's grandparent, when slot is
// <data>/slots/N beside a client_state.xml) that the engine must not read: every attached project's
// account key (account_*.xml, and sched_request_*.xml, which the client writes before each
// scheduler request), and the GUI RPC password (gui_rpc_auth.cfg), which would let a program that
// can reach 127.0.0.1 run the client. Those that appear after the pilot starts (a project attached
// later) are not included.
func clientSecrets(slot string) []string {
	abs, err := filepath.Abs(slot)
	if err != nil {
		return nil
	}
	slots := filepath.Dir(abs)
	if !strings.EqualFold(filepath.Base(slots), "slots") {
		return nil
	}
	data := filepath.Dir(slots)
	if fi, err := os.Stat(filepath.Join(data, "client_state.xml")); err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	var out []string
	for _, pat := range []string{"account_*.xml", "sched_request_*.xml"} {
		m, _ := filepath.Glob(filepath.Join(data, pat))
		out = append(out, m...)
	}
	return append(out, filepath.Join(data, "gui_rpc_auth.cfg"))
}

// errOutsideProject: a link to the credential leads out of the project folder.
var errOutsideProject = errors.New("it links to a file outside the BOINC project folder")

// errProjectFolder: the project folder (from job.xml) cannot be opened. The text is for the volunteer.
var errProjectFolder = errors.New("the BOINC project folder for AIs@home cannot be opened as a folder: if it, " +
	"or a folder above it, was moved or made a link, move it back or reset the project in BOINC Manager " +
	"(Projects, Reset project)")

// readInProject reads the file target names, if it is in projectDir. The read goes through an
// os.Root at the project folder, so no symlink on the way, also one swapped in after the check,
// leads out of it. The project folder itself is opened as it is named, not resolved first: a folder
// that is, or is under, a link or a Windows junction (a BOINC folder moved to another drive) is
// still the project folder. target is matched to it by path first, then with every symlink in both
// resolved (a link inside the folder that os.Root does not follow, such as an absolute one, or a
// route to the same folder by another name).
func readInProject(target, projectDir string) ([]byte, error) {
	if projectDir == "" {
		return nil, errors.New("it is a link, and no --project-dir says where it may lead")
	}
	r, err := os.OpenRoot(projectDir)
	if err != nil {
		return nil, errProjectFolder
	}
	defer r.Close()
	err = errOutsideProject
	if rel, ok := relIn(target, projectDir, filepath.Abs); ok {
		var b []byte
		if b, err = readRegular(r, rel); err == nil {
			return b, nil
		}
	}
	if rel, ok := relIn(target, projectDir, resolvedAbs); ok {
		root, rerr := resolvedAbs(projectDir)
		if rerr == nil {
			if rr, rerr := os.OpenRoot(root); rerr == nil {
				defer rr.Close()
				return readRegular(rr, rel)
			}
		}
	}
	return nil, err
}

// readRegular reads rel in r if it is a regular file: its type is checked before it is opened (a
// FIFO would block the open) and again on the open file.
func readRegular(r *os.Root, rel string) ([]byte, error) {
	if fi, err := r.Stat(rel); err != nil {
		return nil, pathless(err)
	} else if !fi.Mode().IsRegular() {
		return nil, errors.New("it links to something that is not a regular file")
	}
	f, err := r.Open(rel)
	if err != nil {
		return nil, pathless(err)
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return nil, pathless(err)
	} else if !fi.Mode().IsRegular() {
		return nil, errors.New("it links to something that is not a regular file")
	}
	return readSmall(func() (*os.File, error) { return f, nil })
}

// relIn is target's name relative to projectDir, both made absolute by abs, if it is in it.
func relIn(target, projectDir string, abs func(string) (string, error)) (string, bool) {
	t, err := abs(target)
	if err != nil {
		return "", false
	}
	root, err := abs(projectDir)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(root, t)
	return rel, err == nil && filepath.IsLocal(rel)
}

// inProject is target's name relative to projectDir, if it is in it: by path, else resolved
// (readInProject).
func inProject(target, projectDir string) (string, bool) {
	if rel, ok := relIn(target, projectDir, filepath.Abs); ok {
		return rel, true
	}
	return relIn(target, projectDir, resolvedAbs)
}

// linkTarget is where the file at path leads, if it is a link: a symlink resolved, or a BOINC
// soft-link file's path, made relative to path's folder.
func linkTarget(path string) (string, bool) {
	fi, err := os.Lstat(path)
	if err != nil {
		return "", false
	}
	var link string
	if fi.Mode()&fs.ModeSymlink != 0 {
		real, err := resolvedAbs(path)
		return real, err == nil
	} else if b, err := readSmall(func() (*os.File, error) { return os.Open(path) }); err != nil {
		return "", false
	} else if l, ok := softLink(b); ok {
		link = l
	} else {
		return "", false
	}
	if !filepath.IsAbs(link) {
		link = filepath.Join(filepath.Dir(path), link)
	}
	return link, true
}

// resolvedAbs is p made absolute with every symlink in it resolved and cleaned.
func resolvedAbs(p string) (string, error) {
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if p, err = filepath.EvalSymlinks(p); err != nil {
		return "", pathless(err)
	}
	return filepath.Clean(p), nil
}

// readSmall reads at most maxCredentialFile bytes of the file open returns; a longer file is an
// error. No error names the file.
func readSmall(open func() (*os.File, error)) ([]byte, error) {
	f, err := open()
	if err != nil {
		return nil, pathless(err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxCredentialFile+1))
	if err != nil {
		return nil, pathless(err)
	}
	if len(b) > maxCredentialFile {
		return nil, fmt.Errorf("larger than %d bytes", maxCredentialFile)
	}
	return b, nil
}

// softLink returns the target of a BOINC soft-link file: its first line is
// <soft_link>path</soft_link> (client/app_start.cpp, make_soft_link), relative to the slot folder.
func softLink(b []byte) (string, bool) {
	line, _, _ := bytes.Cut(b, []byte("\n"))
	rest, ok := strings.CutPrefix(strings.TrimSpace(string(line)), "<soft_link>")
	if !ok {
		return "", false
	}
	p, ok := strings.CutSuffix(rest, "</soft_link>")
	return p, ok && p != ""
}

// Unpack unpacks the node's Linux bundle (a .tar.xz holding <dir>/bin/llama-server and
// <dir>/lib) once into a folder under dir named after the archive, and returns its llama-server
// and lib folder. A folder already unpacked is reused; pilots that unpack at the same time each
// use their own temporary folder and the first rename wins. It runs no tar or xz program: the
// wrapper starts the pilot with only job.xml's <setenv> variables (no PATH unless job.xml sets
// one), and a volunteer's machine or container may have no xz. When ctx ends (SIGTERM) it stops
// and removes the partial unpack.
func Unpack(ctx context.Context, archive, dir string) (exe, lib string, err error) {
	if archive == "" || dir == "" {
		return "", "", errors.New("--engine-archive and --engine-dir (or --llama-server) are required")
	}
	name := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(archive), ".xz"), ".tar")
	dest := filepath.Join(dir, name)
	// Partial unpacks of killed pilots go first, also when the engine is already unpacked: they
	// would otherwise stay there for good once every later pilot reuses the finished copy.
	removeStaleUnpacks(dir, time.Now().Add(-staleUnpack))
	if exe, lib, err := findEngine(dest); err == nil {
		return exe, lib, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", fmt.Errorf("engine folder: %w", err)
	}
	tmp, err := os.MkdirTemp(dir, ".unpack-")
	if err != nil {
		return "", "", fmt.Errorf("engine folder: %w", err)
	}
	defer os.RemoveAll(tmp)
	if err := extract(ctx, archive, tmp); err != nil {
		return "", "", fmt.Errorf("unpacking the engine: %w", err)
	}
	if _, _, err := findEngine(tmp); err != nil {
		return "", "", fmt.Errorf("the engine archive: %w", err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		// Another pilot finished first: use its copy.
		if exe, lib, err2 := findEngine(dest); err2 == nil {
			return exe, lib, nil
		}
		return "", "", fmt.Errorf("engine folder: %w", err)
	}
	return findEngine(dest)
}

// staleUnpack: an unpack folder older than this is left from a pilot that was killed (SIGKILL on
// Linux, TerminateProcess on Windows: no deferred removal runs); an unpack takes minutes.
const staleUnpack = time.Hour

// hideEvery is how often a running pilot hides its secrets from the engine again (engine.Hide).
const hideEvery = 10 * time.Second

// removeStaleUnpacks removes the .unpack-* folders in dir last changed before cutoff: left by
// killed pilots, each would otherwise keep a partial engine (up to 1.4 GB on Windows) for good.
func removeStaleUnpacks(dir string, cutoff time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), ".unpack-") {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.ModTime().Before(cutoff) {
			os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// openArchive opens the engine archive (a variable so that tests can make it slow).
var openArchive = func(path string) (io.ReadCloser, error) { return os.Open(path) }

// extract unpacks the .tar.xz archive into dest. Everything is written through an os.Root, so no
// entry, symlink or hard link can reach outside dest; symlinks must point inside it too (the
// bundle's lib/ has library symlinks). It checks ctx between reads.
func extract(ctx context.Context, archive, dest string) error {
	f, err := openArchive(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	xr, err := xz.NewReader(ctxReader{ctx, bufio.NewReaderSize(f, 1<<20)})
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	tr := tar.NewReader(ctxReader{ctx, xr})
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.FromSlash(h.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("%q: not a relative path inside the archive", h.Name)
		}
		name = filepath.Clean(name)
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(name, 0o755)
		case tar.TypeReg:
			err = writeEntry(root, name, h.FileInfo().Mode().Perm()&0o755, tr)
		case tar.TypeSymlink:
			target := filepath.FromSlash(h.Linkname)
			if filepath.IsAbs(target) || !filepath.IsLocal(filepath.Join(filepath.Dir(name), target)) {
				return fmt.Errorf("%q: symlink out of the archive", h.Name)
			}
			if err = mkParent(root, name); err == nil {
				err = root.Symlink(target, name)
			}
		case tar.TypeLink:
			old := filepath.FromSlash(h.Linkname)
			if !filepath.IsLocal(old) {
				return fmt.Errorf("%q: hard link out of the archive", h.Name)
			}
			if err = mkParent(root, name); err == nil {
				err = root.Link(filepath.Clean(old), name)
			}
		case tar.TypeXGlobalHeader:
		default:
			return fmt.Errorf("%q: unsupported entry type %q", h.Name, h.Typeflag)
		}
		if err != nil {
			return err
		}
	}
}

func writeEntry(root *os.Root, name string, mode fs.FileMode, r io.Reader) error {
	if err := mkParent(root, name); err != nil {
		return err
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func mkParent(root *os.Root, name string) error {
	if d := filepath.Dir(name); d != "." {
		return root.MkdirAll(d, 0o755)
	}
	return nil
}

// ctxReader fails its reads once ctx has ended.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// findEngine finds bin/llama-server in root or in its one top-level folder (the bundle's). On
// Windows it is bin/llama-server.exe, with its DLLs beside it in bin/ (where Windows looks first),
// and lib is "".
func findEngine(root string) (exe, lib string, err error) {
	for _, base := range []string{root, ""} {
		if base == "" {
			ents, err := os.ReadDir(root)
			if err != nil || len(ents) != 1 || !ents[0].IsDir() {
				break
			}
			base = filepath.Join(root, ents[0].Name())
		}
		exe = filepath.Join(base, "bin", engineProgram)
		if fi, err := os.Stat(exe); err == nil && fi.Mode().IsRegular() && executable(fi) {
			if runtime.GOOS == "windows" {
				return exe, "", nil
			}
			return exe, filepath.Join(base, "lib"), nil
		}
	}
	return "", "", fmt.Errorf("no bin/%s in it", engineProgram)
}

// engineProgram is llama-server's file name in the bundle's bin/.
var engineProgram = map[bool]string{false: "llama-server", true: "llama-server.exe"}[runtime.GOOS == "windows"]

// executable: a file mode with an execute bit (Windows has none: any .exe runs).
func executable(fi fs.FileInfo) bool { return runtime.GOOS == "windows" || fi.Mode()&0o111 != 0 }

// freePort is a free TCP port on 127.0.0.1 (the engine's PreStart check catches a race).
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// writeFraction writes the fraction done for the wrapper (it reads the file's last number).
func writeFraction(path string, f float64) {
	if path != "" {
		writeFile(path, []byte(fmt.Sprintf("%.4f\n", f)))
	}
}

func writeSummary(path string, s Summary, log *slog.Logger) {
	if path == "" {
		return
	}
	b, _ := json.Marshal(s)
	if err := writeFile(path, append(b, '\n')); err != nil {
		log.Warn("summary file", "err", err)
	}
}

// writeFile replaces path's content. BOINC's soft-link files are resolved by the wrapper
// (boinc_resolve in job.xml), so path is the real file.
func writeFile(path string, b []byte) error { return atomicfile.Write(path, b, 0o644) }

func touch(path string) error {
	if path == "" {
		return nil
	}
	now := time.Now()
	if err := os.Chtimes(path, now, now); err == nil {
		return nil
	}
	return os.WriteFile(path, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o644)
}
