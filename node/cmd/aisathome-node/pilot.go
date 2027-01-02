// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/aisathome/aisathome/node/pilot"
	"github.com/aisathome/aisathome/node/setup"
)

// workUnitMark ends boinc/job.xml's command line, which is part of the signed app version. The
// wrapper appends what follows --passthrough_child in the work unit's command line after it
// (<append_cmdline_args/>), and the client appends the volunteer's app_config.xml <cmdline> to
// that. The work unit's part comes from the project's server, which signs nothing, so after the
// mark the pilot takes only workUnitFlags: the tier (one of the signed tier table's, whose pinned
// SHA-256 the model file must then have) and the prompt cache's size (a volunteer's setting,
// documented in boinc/docs/files.md, capped by the work unit's declared memory bound). Everything that
// names a file, a program or a host (the gateway, the model and the drafter, the engine, its bundle and folder, the
// credential and the project folder it may link into, the summary, the checkpoint and log files,
// the client's folder) and the other limits come from job.xml alone; any other argument after the
// mark is refused, and the pilot starts nothing. The one exception is --gateway with exactly
// job.xml's own value: work units made before the bridge stopped sending it carry it, and it
// changes nothing. Without the mark (the pilot run by hand) every argument is the caller's own.
const workUnitMark = "--work-unit"

// workUnitFlags are the flags a work unit may set (workUnitMark).
var workUnitFlags = []string{"tier", "cache-ram"}

// splitWorkUnit splits args at the first workUnitMark: job.xml's own arguments, and the work
// unit's (nil without the mark).
func splitWorkUnit(args []string) (own, wu []string, marked bool) {
	for i, a := range args {
		if a == workUnitMark {
			return args[:i], args[i+1:], true
		}
	}
	return args, nil, false
}

// runPilot is `aisathome-node pilot`: the agent as a BOINC task (package pilot), started by
// BOINC's wrapper with boinc/job.xml. Its log goes to stderr, which BOINC uploads with the
// result; llama-server's output goes to a capped file in the task's folder instead.
func runPilot(args []string, stderr io.Writer) int {
	// Windows: the wrapper gives the task only job.xml's <setenv> entries; without SystemRoot no
	// socket works (pilot.PrepareEnv). First, before anything could open one.
	envSet := pilot.PrepareEnv()
	args, wuArgs, marked := splitWorkUnit(args)
	fs := flag.NewFlagSet("pilot", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var o pilot.Options
	fs.StringVar(&o.Gateway, "gateway", "", "the gateway's node URL (wss://host/v1/node/connect)")
	fs.StringVar(&o.CredentialFile, "credential-file", "", "file holding the pilot credential")
	fs.StringVar(&o.ProjectDir, "project-dir", "", "the BOINC project folder: a linked credential must be in it")
	ofModel := fs.Bool("project-dir-of-model", false, "the BOINC project folder is --model's folder (BOINC keeps the model there; "+
		"job-windows.xml): no absolute path on the command line, which BOINC shows on the public result page. "+
		"--engine-dir defaults to its engine folder")
	fs.StringVar(&o.Model, "model", "", "the GGUF model file")
	fs.StringVar(&o.Drafter, "drafter", "", "the tier's own draft model file, for a tier that has one (muse-big); ignored for the others")
	fs.StringVar(&o.Tier, "tier", pilot.TierAuto, "engine settings tier: a tier of node/setup/tiers.json of any family (standard, big, muse-std...), "+
		"or auto (the model file's tier, else the card's)")
	fs.StringVar(&o.EngineArchive, "engine-archive", "", "the node's Linux bundle (.tar.xz), unpacked once under --engine-dir")
	fs.StringVar(&o.EngineDir, "engine-dir", "", "where the bundle is unpacked (the BOINC project folder)")
	fs.StringVar(&o.LlamaServer, "llama-server", "", "run this llama-server instead of the bundle's")
	fs.DurationVar(&o.MaxServe, "max-serve", 0, "serve at most this long (default 4h)")
	fs.DurationVar(&o.IdleExit, "idle-exit", 0, "end after this long without a request (default 30m)")
	fs.DurationVar(&o.StopBudget, "stop-budget", pilot.DefaultStopBudget,
		"after SIGTERM, be gone within this long; requests in flight finish for all of it but 2.5 s. Above 8s only "+
			"with a wrapper that waits longer than BOINC's stock one (10 s) before it kills the task")
	fs.StringVar(&o.Checkpoint, "checkpoint", "", "job.xml's checkpoint file")
	fs.StringVar(&o.FractionDone, "fraction-done", "", "job.xml's fraction-done file")
	fs.StringVar(&o.Summary, "summary", "", "the task's output file (JSON summary)")
	minTPS := fs.Float64("min-tps", setup.MinDecodeTPS, "speed floor: decode tokens/s after a 32k-token prompt (0: measure, never refuse)")
	cacheRAM := fs.Int("cache-ram", -1, "the engine's prompt cache in RAM, MiB (0: none; default: within half of what the BOINC client lets its tasks use)")
	fs.StringVar(&o.BOINCDir, "boinc-dir", "", "the BOINC client's data folder, for its memory limit (default: the one the task's slot folder is in)")
	engineLog := fs.String("engine-log", "engine.log", "llama-server's output (a capped file; \"\" discards it)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "pilot: unexpected arguments %q\n", fs.Args())
		return 2
	}
	if *ofModel {
		// --model comes from job.xml (boinc_resolve: the client's link into the project folder);
		// the work unit cannot set it (workUnitFlags).
		if o.ProjectDir != "" || o.Model == "" {
			fmt.Fprintln(stderr, "pilot: --project-dir-of-model needs --model, and no --project-dir")
			return 2
		}
		m, err := filepath.Abs(o.Model)
		if err != nil {
			fmt.Fprintf(stderr, "pilot: --model: %v\n", err)
			return 2
		}
		o.ProjectDir = filepath.Dir(m)
		if o.EngineDir == "" {
			o.EngineDir = filepath.Join(o.ProjectDir, "engine")
		}
	}
	if marked {
		if o.ProjectDir == "" {
			fmt.Fprintln(stderr, "pilot: job.xml must set --project-dir or --project-dir-of-model before "+workUnitMark)
			return 2
		}
		if code := parseWorkUnit(fs, wuArgs, o.Gateway, stderr); code != 0 {
			return code
		}
	}
	if o.StopBudget < 3*time.Second || o.StopBudget > pilot.MaxStopBudget {
		fmt.Fprintf(stderr, "pilot: --stop-budget must be between 3s and %s (BOINC's client kills a task 60 s after asking it to quit)\n",
			pilot.MaxStopBudget)
		return 2
	}
	if *minTPS < 0 {
		fmt.Fprintln(stderr, "pilot: --min-tps must not be negative")
		return 2
	}
	o.MinTPS = *minTPS
	if o.MinTPS == 0 {
		o.MinTPS = -1 // measure, never refuse
	}
	switch {
	case *cacheRAM < -1:
		fmt.Fprintln(stderr, "pilot: --cache-ram must be 0 or more MiB")
		return 2
	case *cacheRAM == 0:
		o.CacheRAMMiB = -1 // none
	case *cacheRAM > 0:
		o.CacheRAMMiB = *cacheRAM
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	if len(envSet) > 0 {
		log.Info("environment completed", "set", envSet)
	}
	var engineOut io.Writer
	if *engineLog != "" {
		f, err := openLog(*engineLog, maxLogBytes)
		if err != nil {
			log.Error("engine log", "err", err)
			return 1
		}
		defer f.Close()
		engineOut = f
	}
	// BOINC's wrapper asks the task to end with SIGTERM and kills it 10 s later (--stop-budget). On
	// Windows it sends nothing: it ends the pilot and the engine with TerminateProcess at once
	// (kill_descendants in BOINC's lib/proc_control.cpp), so there is no drain there.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return pilot.Run(ctx, o, pilot.Deps{Log: log, EngineOutput: engineOut, ModelPin: pilotModelPin}).Code
}

// parseWorkUnit parses the work unit's arguments (after workUnitMark) into fs's values: only
// workUnitFlags are defined, plus --gateway, which must repeat job.xml's (gateway). It returns 0, or
// the exit code after saying why it refused.
func parseWorkUnit(fs *flag.FlagSet, args []string, gateway string, stderr io.Writer) int {
	wfs := flag.NewFlagSet("pilot (work unit)", flag.ContinueOnError)
	wfs.SetOutput(io.Discard)
	fs.VisitAll(func(f *flag.Flag) {
		if slices.Contains(workUnitFlags, f.Name) {
			wfs.Var(f.Value, f.Name, f.Usage)
		}
	})
	wuGateway := wfs.String("gateway", "", "")
	err := wfs.Parse(args)
	if err == nil && wfs.NArg() > 0 {
		err = fmt.Errorf("unexpected arguments %q", wfs.Args())
	}
	if err == nil {
		wfs.Visit(func(f *flag.Flag) {
			if f.Name == "gateway" && *wuGateway != gateway {
				err = errors.New("--gateway: the gateway is the app version's (job.xml), not the work unit's")
			}
		})
	}
	if err != nil {
		fmt.Fprintf(stderr, "pilot: the work unit's command line may set only --%s: %v\n",
			strings.Join(workUnitFlags, ", --"), err)
		return 2
	}
	return 0
}

// pilotModelPin is nil (the tiers' own pins) but in this package's tests, whose pilot runs with a
// small fake model file.
var pilotModelPin func(setup.Tier) setup.Model
