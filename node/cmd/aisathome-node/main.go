// Command aisathome-node runs an AIs@home node agent next to a local llama-server, with a
// local web UI on 127.0.0.1. `aisathome-node status` prints the running agent's status.
// On Windows it also runs as a service, started by the Service Control Manager, and
// `aisathome-node service install|uninstall|stop` registers it (the installer runs these).
// `aisathome-node diagnose` writes a zip for finding out why a node does not work.
// `aisathome-node modelcheck` checks that the local engine and model compute like a published
// reference (package modelcheck).
// `aisathome-node pilot` runs the agent as a BOINC task (package pilot; boinc/ has the job file).
// `aisathome-node link` links the node to an account without pasting a token (package accountlink).
// `aisathome-node config preflight` is the Linux installer's check of node.json and the token.
// `aisathome-node updater` is the standalone node's automatic updater (package updater): its service runs
// `updater run`; `updater on|off|status` are for the volunteer.
//
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/localui"
	"github.com/aisathome/aisathome/node/release"
	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/node/setupflow"
	"github.com/aisathome/aisathome/node/updater"
	"github.com/aisathome/aisathome/protocol"
)

// maxLogBytes caps the service's log file; one older file is kept beside it.
const maxLogBytes = 8 << 20

func main() {
	// The pilot's sandboxed engine starts through this program (engine.LauncherCommand), before
	// anything else of the agent runs.
	if len(os.Args) > 1 && os.Args[1] == engine.LauncherCommand {
		os.Exit(engine.RunLauncher(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "status" {
		os.Exit(localui.RunStatus(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "diagnose" {
		os.Exit(runDiagnose(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "modelcheck" {
		os.Exit(runModelcheck(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "pilot" {
		os.Exit(runPilot(os.Args[2:], os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "link" {
		os.Exit(runLink(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "register" {
		os.Exit(runRegister(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "config" {
		os.Exit(runConfig(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "rollback" {
		os.Exit(runRollback(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "updater" {
		os.Exit(runUpdater(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "fetch-model" {
		os.Exit(runFetchModel(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "service" {
		os.Exit(runServiceCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	layout := node.DefaultLayout()
	cfgPath := flag.String("config", layout.Config, "config file (JSON)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	showFeatures := flag.Bool("features", false, "print what an installer may ask of this binary, one per line, and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("aisathome-node", node.Version)
		return
	}
	if *showFeatures {
		// One write: a reader that stops at its match (grep -q) must not cut the list short.
		fmt.Print(strings.Join(Features, "\n") + "\n")
		return
	}

	asService, err := runningAsService()
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot tell whether this runs as a service:", err)
		os.Exit(1)
	}
	if asService {
		// A service has no console: the log goes to a file in the agent's folder.
		os.Exit(runService(func(ctx context.Context) int {
			w, err := openLog(layout.LogFile, maxLogBytes)
			if err != nil {
				return 1
			}
			defer w.Close()
			return run(ctx, *cfgPath, layout, w, layout.EngineLogFile)
		}))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, *cfgPath, layout, os.Stderr, ""))
}

// run starts the agent and its local UI and serves until ctx ends. It returns the exit code.
// When the config has an engine, the agent runs it too, with its output to engineLog (a capped
// file; "" = the agent's log writer), and stops it before it returns. On a layout with a setup
// (Windows) the agent also runs without a complete config: then it serves the setup page and
// starts the node once the setup has written node.json (runWithSetup).
func run(ctx context.Context, cfgPath string, layout node.Layout, logw io.Writer, engineLog string) int {
	log := slog.New(slog.NewTextHandler(logw, nil))
	log.Info("starting", "version", node.Version)
	uiPort, err := localui.PortFromEnv(localui.DefaultPort)
	if err != nil {
		log.Error("local UI", "err", err)
		return 1
	}
	engineOut := logw
	if engineLog != "" {
		f, err := openLog(engineLog, maxLogBytes)
		if err != nil {
			log.Error("engine log", "err", err)
			return 1
		}
		defer f.Close()
		engineOut = f
	}
	r := &runner{cfgPath: cfgPath, layout: layout, log: log, engineOut: engineOut, uiPort: uiPort, pipe: localui.TrayPipe}
	r.releases = releaseCheck(os.Getenv, uiPort, r.gatewayURL)
	r.runNode = r.node
	if layout.Setup && uiPort != 0 {
		return r.withSetup(ctx)
	}
	code, _ := r.node(ctx, nil)
	return code
}

// runner runs the node with one config at a time.
type runner struct {
	cfgPath   string
	layout    node.Layout
	log       *slog.Logger
	engineOut io.Writer
	uiPort    int
	// pipe is the tray's pipe (localui.TrayPipe); "" = none.
	pipe string
	// releases: the latest release for the page's notice, kept across configs; nil = no check. It asks the
	// gateway of the config last read (gateway).
	releases *release.Cache
	gateway  atomic.Value                                               // string
	runNode  func(ctx context.Context, ui *localui.Server) (int, error) // r.node; tests replace it
}

// errConfig is a config the node cannot run with (the setup page can fix it).
type errConfig struct{ error }

// node runs the agent (and its engine) with the config file until ctx ends or the agent fails.
// With ui the agent is shown there; without, it starts its own local UI. A config it cannot
// run with returns an errConfig.
func (r *runner) node(ctx context.Context, ui *localui.Server) (int, error) {
	log := r.log
	cfg, err := loadConfig(r.cfgPath, os.Getenv, r.layout)
	if err != nil {
		log.Error("config", "err", err)
		return 1, errConfig{err}
	}
	r.gateway.Store(cfg.GatewayURL)
	exeDir := ""
	if cfg.Engine != nil {
		if exeDir, err = ownDir(); err != nil {
			log.Error("cannot find the agent's own program", "err", err)
			return 1, nil
		}
	}
	es, err := engineSettings(&cfg, r.layout, exeDir)
	if err != nil {
		log.Error("config", "err", err)
		return 1, errConfig{err}
	}
	var agent *node.Agent
	var sup *engine.Supervisor
	if es != nil {
		sup = newEngine(es, r.engineOut, log, func(err error, in time.Duration) { agent.EngineExited(err, in) })
		cfg.EngineControl = sup
	}
	agentDir := ""
	if cfg.StateFile != "" {
		agentDir = filepath.Dir(cfg.StateFile)
		if updaterOn(agentDir) {
			cfg.ExtraFeatures = append(cfg.ExtraFeatures, protocol.FeatureAutoUpdate)
		}
	}
	agent = node.New(cfg, log)
	if agentDir != "" {
		// The updater's requests (hold, speed test) to this agent, when one runs (standalone installs).
		side := &updater.AgentSide{Dir: agentDir, Version: node.Version, Agent: agent, Speed: speedTest(cfg),
			MinTPS: setup.MinDecodeTPS, Log: log.With("part", "update")}
		go side.Run(ctx)
	}
	if sup != nil {
		log.Info("running the engine", "program", es.Exe, "model", es.Model, "preset", cfg.Preset)
		// The engine stops with the agent: on ctx's end, or when the agent fails.
		ectx, cancel := context.WithCancel(ctx)
		done := runEngine(ectx, sup)
		defer func() {
			cancel()
			<-done
		}()
	}
	if ui != nil {
		ui.SetAgent(agent)
	} else if r.uiPort != 0 {
		ui := localui.New(agent, localui.Options{Port: r.uiPort, PasswordFile: passwordFile(os.Getenv, r.layout), Log: log, Releases: r.uiReleases(),
			UpdatesDir: agentDir})
		go func() {
			// The node keeps serving without its UI (e.g. the port is taken).
			if err := ui.ListenAndServe(ctx); err != nil {
				log.Error("local UI not available", "addr", localui.Addr(r.uiPort), "err", err)
			}
		}()
	}
	if err := agent.Run(ctx); err != nil && ctx.Err() == nil {
		log.Error("node stopped", "err", err)
		return 1, nil
	}
	return 0, nil
}

// withSetup serves the local UI with the setup page for the agent's whole life, and runs the
// node whenever node.json is complete and the volunteer is not running the setup. A new config
// from the setup restarts the node in this process; the engine is stopped between configs, so
// the setup's card check and speed test have the GPU to themselves.
func (r *runner) withSetup(ctx context.Context) int {
	log := r.log
	reload := make(chan bool, 1)
	mode := "run"
	if !setupflow.Configured(r.cfgPath, r.layout.Model) {
		mode = "setup"
	}
	dir, err := ownDir()
	if err != nil {
		log.Error("cannot find the agent's own program", "err", err)
		return 1
	}
	flow := setupflow.New(ctx, setupflow.Deps{
		ConfigPath: r.cfgPath, StateFile: r.layout.SetupStateFile, Model: r.layout.Model,
		Engine: filepath.Join(dir, r.layout.EngineProgram), FamilyEngines: familyEngines(dir, r.layout),
		SMI: setup.ExecSMI{}, Driver: setup.WindowsLlama.Driver,
		NewEngine: func(s setup.EngineSettings, onExit func(error, time.Duration)) setupflow.Runner {
			return newEngine(&s, r.engineOut, log, onExit)
		},
		Reload: func(setupMode bool) {
			select {
			case <-reload: // only the latest counts
			default:
			}
			reload <- setupMode
		},
		Log: log.With("part", "setup"),
	}, mode)
	pw := passwordFile(os.Getenv, r.layout)
	updates := ""
	if r.layout.StateFile != "" {
		updates = filepath.Dir(r.layout.StateFile)
	}
	ui := localui.New(r.waiting(), localui.Options{Port: r.uiPort, PasswordFile: pw, Log: log, Setup: flow, Pipe: r.pipe, Releases: r.uiReleases(),
		UpdatesDir: updates})
	// The UI ends with this function, also when the node fails and the agent must exit for the
	// service's recovery to restart it.
	uictx, stopUI := context.WithCancel(ctx)
	uiDone := make(chan struct{})
	go func() {
		defer close(uiDone)
		if err := ui.ListenAndServe(uictx); err != nil {
			log.Error("local UI not available: the setup cannot run", "addr", localui.Addr(r.uiPort), "err", err)
		}
	}()
	defer func() {
		stopUI()
		<-uiDone
	}()
	setupMode := mode == "setup"
	for {
		if setupMode {
			ui.SetAgent(r.waiting())
			log.Info("waiting for the setup; the node and its engine are stopped", "page", "http://"+localui.Addr(r.uiPort)+"/setup")
			select {
			case <-ctx.Done():
				return 0
			case setupMode = <-reload:
			}
			continue
		}
		nctx, cancel := context.WithCancel(ctx)
		res := make(chan [2]any, 1)
		go func() {
			code, err := r.runNode(nctx, ui)
			res <- [2]any{code, err}
		}()
		select {
		case out := <-res:
			cancel()
			if err, _ := out[1].(error); err != nil {
				// A config the node cannot run with: the setup page fixes it, not a restart.
				flow.Hold("node.json cannot be used: " + err.Error())
				setupMode = true
				continue
			}
			return out[0].(int) // the agent failed (e.g. the watchdog): the service restarts it
		case setupMode = <-reload:
			cancel()
			<-res
			log.Info("node.json changed or the setup started; restarting the node")
		case <-ctx.Done():
			cancel()
			return (<-res)[0].(int)
		}
	}
}

// speedTest is the update's speed test on the agent's engine (setup.SpeedTest, as the setup's): the
// decode speed after a long prompt.
func speedTest(cfg node.Config) func(context.Context) (float64, error) {
	return func(ctx context.Context) (float64, error) {
		e := setup.HTTPEngine{BaseURL: cfg.Upstream, Key: cfg.UpstreamKey, Client: &http.Client{Transport: cfg.UpstreamTransport}}
		s, err := setup.SpeedTest(ctx, e, setup.SpeedPromptTokens, setup.SpeedPredict)
		return s.TPS, err
	}
}

// gatewayURL is the gateway URL of the config last read, "" before one.
func (r *runner) gatewayURL() string {
	s, _ := r.gateway.Load().(string)
	return s
}

// uiReleases is r.releases for the page (a nil *release.Cache is no check, not a broken one).
func (r *runner) uiReleases() localui.Releases {
	if r.releases == nil {
		return nil
	}
	return r.releases
}

// waiting is the agent the page shows while the node waits for its setup: the config as far as
// it goes (node id, gateway), with the state file's history; it never connects.
func (r *runner) waiting() *node.Agent {
	cfg, _ := loadConfig(r.cfgPath, os.Getenv, r.layout)
	r.gateway.Store(cfg.GatewayURL)
	cfg.Engine, cfg.EngineControl = nil, nil
	return node.New(cfg, r.log)
}

// ownDir is the folder of the agent's own program (the engine is beside it).
func ownDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Dir(exe), nil
}

// familyEngines is the engine of each model family other than the default that this installation
// ships (an older installer ships none), for the setup's family choice.
func familyEngines(dir string, l node.Layout) map[setup.Family]string {
	m := map[setup.Family]string{}
	for fam := range setup.Families {
		if fam == setup.FamilyQwen || len(setup.FamilyTiers(fam)) == 0 {
			continue
		}
		p := filepath.Join(dir, l.EngineProgramFor(string(fam)))
		if p == filepath.Join(dir, l.EngineProgram) {
			continue // no folder of its own on this platform
		}
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			m[fam] = p
		}
	}
	return m
}
