// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/protocol"
)

// engineSettings is the engine command for node.json's "engine" (nil when there is none): the
// tier's llama-server command, with the program beside the agent (exeDir) and the model in the
// layout's place unless the config names them. The engine also decides what the node offers:
// the agent's upstream, its model entry and the preset label come from it, so node.json must
// not set the first two.
func engineSettings(cfg *node.Config, layout node.Layout, exeDir string) (*setup.EngineSettings, error) {
	ec := cfg.Engine
	if ec == nil {
		return nil, nil
	}
	fam, err := setup.NormFamily(ec.ModelFamily)
	if err != nil {
		return nil, fmt.Errorf("engine.model_family: %w", err)
	}
	var tier setup.Tier
	if ec.Tier != "" || fam == setup.FamilyQwen {
		var ok bool
		if tier, ok = setup.TierByNameIn(fam, ec.Tier); !ok {
			var names []string
			for _, t := range setup.FamilyTiers(fam) {
				names = append(names, t.Name)
			}
			msg := fmt.Sprintf("engine.tier %q: must be %s", ec.Tier, strings.Join(names, " or "))
			for _, t := range setup.AllTiers {
				if t.Name == ec.Tier {
					msg += fmt.Sprintf(" (%s is a tier of the %s family: set engine.model_family to %s)", t.Name, t.Family, t.Family)
				}
			}
			if fam == setup.FamilyQwen {
				return nil, errors.New(msg)
			}
			return nil, errors.New(msg + ", or empty for the largest that fits the card")
		}
	}
	if cfg.Upstream != "" || len(cfg.Models) > 0 {
		return nil, errors.New(`with "engine", leave "upstream" and "models" out: the engine's tier sets them`)
	}
	// Configured paths may be relative to the agent's working directory; the engine runs in its
	// program's folder, so both become absolute here (the defaults already are).
	exe, model := ec.LlamaServer, ec.Model
	for _, p := range []*string{&exe, &model} {
		if *p != "" && !filepath.IsAbs(*p) {
			abs, err := filepath.Abs(*p)
			if err != nil {
				return nil, fmt.Errorf("engine: %w", err)
			}
			*p = abs
		}
	}
	if exe == "" {
		exe = filepath.Join(exeDir, layout.EngineProgramFor(string(fam)))
	}
	if model == "" {
		model = layout.Model
	}
	if model == "" {
		return nil, errors.New(`engine.model: no default model file on this platform; set it`)
	}
	pin := "" // a family other than qwen: the card its checks read, when nothing else names one
	if fam != setup.FamilyQwen {
		// A family other than the default: the card picks the tier when node.json does not, and
		// must have the tier's free memory (its drafter included); the engine must be a build
		// the family's files run on, and the model the tier's pinned file.
		g, err := engineCard(ec, "engine.model_family "+string(fam))
		if err != nil {
			return nil, err
		}
		if tier.Name == "" {
			var ok bool
			if tier, ok = setup.TierForTotalIn(fam, g.TotalMiB); !ok {
				small := setup.FamilyTiers(fam)[0]
				return nil, fmt.Errorf("engine.model_family %s: GPU %d (%s) has %d MiB of memory; the family's smallest tier, %s, needs %d",
					fam, g.Index, g.Name, g.TotalMiB, small.Name, small.MinTotalMiB)
			}
		}
		if g.TotalMiB < tier.MinTotalMiB {
			return nil, fmt.Errorf("engine.model_family %s: GPU %d (%s) has %d MiB of memory; the %s tier needs a card of %d MiB (leave engine.tier empty for the largest tier that fits)",
				fam, g.Index, g.Name, g.TotalMiB, tier.Name, tier.MinTotalMiB)
		}
		if g.FreeMiB < tier.MinFreeMiB {
			return nil, fmt.Errorf("engine.model_family %s: GPU %d (%s) has %d MiB free; the %s tier needs %d MiB free. Close programs that use the GPU",
				fam, g.Index, g.Name, g.FreeMiB, tier.Name, tier.MinFreeMiB)
		}
		if ec.LlamaServer == "" && runtime.GOOS == "windows" {
			if _, err := os.Stat(exe); err != nil {
				return nil, fmt.Errorf("engine.model_family %s: this installation has no engine for it (%s); install the current node release, or set engine.llama_server", fam, exe)
			}
		}
		if setup.Families[fam].MinLlamaBuild > 0 {
			if need, have, old := fam.BuildTooOld(llamaBuild(ec, exe)); old {
				return nil, fmt.Errorf("engine.model_family %s needs llama.cpp b%d or newer; the engine %s is %s. Fetch one (go run ./node/packaging/windows/fetch-llama -build muse-linux-cuda -out DIR) and set engine.llama_server to its llama-server",
					fam, need, exe, have)
			}
		}
		if _, set := os.LookupEnv("CUDA_VISIBLE_DEVICES"); ec.CUDADevice == "" && !set {
			// The checks read this card only: the engine must not spread onto the others.
			pin = g.UUID
		}
		if n, err := fileSize(model); err != nil || n != tier.Model.Size {
			return nil, fmt.Errorf("engine.model: %s is missing or not the %s tier's pinned file (%d bytes, sha256 %s); fetch it with: aisathome-node fetch-model -tier %s -dir %s",
				model, tier.Name, tier.Model.Size, tier.Model.SHA256, tier.Name, filepath.Dir(model))
		}
	}
	s := tier.Engine(exe, model)
	if d := tier.Draft; d != nil {
		// The tier's own drafter is always on: the node's speculation setting does not apply.
		if m, err := setup.NormSpec(ec.Speculation); err != nil || m != setup.SpecOff {
			return nil, fmt.Errorf("engine.speculation: the %s tier always speculates with its own drafter (%s); leave speculation out", tier.Name, d.SpecType)
		}
		draft := s.Draft
		if ec.DraftModel != "" {
			if draft, err = filepath.Abs(ec.DraftModel); err != nil {
				return nil, fmt.Errorf("engine: %w", err)
			}
		}
		if n, err := fileSize(draft); err != nil || n != d.Model.Size {
			return nil, fmt.Errorf("engine.draft_model: %s is missing or not the %s tier's pinned draft model (%d bytes, sha256 %s); fetch it with: aisathome-node fetch-model -tier %s -dir %s",
				draft, tier.Name, d.Model.Size, d.Model.SHA256, tier.Name, filepath.Dir(draft))
		}
		s = s.WithSpec(*d, draft)
	} else if ec.Speculation != "" {
		d, on, err := tier.SpecFor(ec.Speculation, llamaBuild(ec, exe))
		if err != nil {
			return nil, fmt.Errorf("engine.speculation: %w", err)
		}
		if on {
			draft := ec.DraftModel
			if draft == "" {
				draft = filepath.Join(filepath.Dir(model), d.Model.File())
			} else if !filepath.IsAbs(draft) {
				if draft, err = filepath.Abs(draft); err != nil {
					return nil, fmt.Errorf("engine: %w", err)
				}
			}
			if fi, err := os.Stat(draft); err != nil || fi.Size() != d.Model.Size {
				return nil, fmt.Errorf("engine.speculation %s: the draft model %s is missing or not the pinned file (%d bytes, sha256 %s, from %s)",
					d.Mode, draft, d.Model.Size, d.Model.SHA256, d.Model.URL)
			}
			// The drafter needs room on the card beyond the tier's (Linux: install.sh's pick_spec).
			// The node's own engine is not running yet, so the card's free memory is all there is.
			g, err := engineCard(ec, "engine.speculation "+d.Mode)
			if err != nil {
				return nil, err
			}
			if need := tier.MinFree(d); g.FreeMiB < need {
				return nil, fmt.Errorf("engine.speculation %s: GPU %d (%s) has %d MiB free; the %s tier with %s needs %d MiB free (%d without it). Close programs that use the GPU, or set speculation off",
					d.Mode, g.Index, g.Name, g.FreeMiB, tier.Name, d.Mode, need, tier.MinFreeMiB)
			}
			s = s.WithSpec(d, draft)
		}
	}
	s.CUDADevice = ec.CUDADevice
	if pin != "" {
		s.CUDADevice = pin
	}
	if ec.Port != 0 {
		s.Port = ec.Port
	}
	if err := s.Validate(); err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}
	cfg.Upstream = s.Upstream()
	cfg.Models = []protocol.ModelInfo{s.ModelInfo()}
	if cfg.Preset == "" {
		cfg.Preset = s.Preset(tier.Name)
	}
	return &s, nil
}

// llamaBuild is the llama.cpp build number of the engine node.json runs: on Windows the default one
// (no llama_server) is the installer's pinned upstream release of the config's family, else
// engineBuild's reading of exe.
func llamaBuild(ec *node.EngineConfig, exe string) int {
	if ec.LlamaServer == "" && runtime.GOOS == "windows" {
		fam, _ := setup.NormFamily(ec.ModelFamily) // checked by engineSettings; an unknown one reads as qwen's
		build, _ := setup.LlamaBuildNumber(setup.WindowsFamilyLlama(fam).Tag)
		return build
	}
	return engineBuild(exe)
}

// engineCard is the card the engine will run on, as nvidia-smi reports it now, for a check that
// needs its memory (what names the check, for messages). The card is the engine's: cuda_device
// (it replaces CUDA_VISIBLE_DEVICES in the engine's environment), else the first one
// CUDA_VISIBLE_DEVICES lets it see, else the largest.
func engineCard(ec *node.EngineConfig, what string) (setup.GPU, error) {
	device, from := ec.CUDADevice, "engine.cuda_device"
	if v, set := os.LookupEnv("CUDA_VISIBLE_DEVICES"); device == "" && set {
		if device, from = visibleDevice(v), "CUDA_VISIBLE_DEVICES"; device == "" {
			return setup.GPU{}, fmt.Errorf("%s: CUDA_VISIBLE_DEVICES=%q leaves the engine no GPU; set engine.cuda_device or fix the variable", what, v)
		}
	}
	g, err := engineGPU(device)
	if err != nil {
		if device != "" {
			err = fmt.Errorf("%w (%s)", err, from)
		}
		return setup.GPU{}, fmt.Errorf("%s: cannot read the GPU's free memory to check that the model fits: %w", what, err)
	}
	return g, nil
}

// fileSize is the size of the file at path. A variable for tests: the Muse files are 2 to 16 GB, and
// a file extended by Truncate is not sparse on Windows.
var fileSize = func(path string) (int64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

// engineBuild is the llama.cpp build number of the llama-server at exe: a Linux bundle's
// BUILD-INFO (bin/llama-server beside it, or one folder up), else its --version output (0 when
// neither tells). A variable for tests.
var engineBuild = func(exe string) int {
	if n, ok := setup.LlamaBuildNumber(setup.BuildInfoTag(setup.ReadBuildInfo(exe))); ok {
		return n
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, exe, "--version").CombinedOutput()
	n, _ := setup.LlamaBuildNumber(string(out))
	return n
}

// engineGPU is the card the engine will run on, as nvidia-smi reports it now: the one device
// names (cuda_device or CUDA_VISIBLE_DEVICES' first entry: a UUID or an index), else the one the
// setup picks (the largest). A variable for tests.
var engineGPU = func(device string) (setup.GPU, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	gpus, err := setup.ReadGPUs(ctx, setup.ExecSMI{})
	if err != nil {
		return setup.GPU{}, err
	}
	return pickGPU(gpus, device)
}

// pickGPU is the card device names, or with no device the largest one (on a tie, the one with
// more free memory, as setup.ChooseCard). device is a UUID, or a prefix of one that names a
// single card (CUDA accepts both), or an index. The index is nvidia-smi's, which is CUDA's when
// CUDA_DEVICE_ORDER=PCI_BUS_ID or the cards are alike; the setup pins by UUID.
func pickGPU(gpus []setup.GPU, device string) (setup.GPU, error) {
	if device == "" {
		c, err := setup.ChooseCard(gpus, nil)
		if len(gpus) == 0 {
			return setup.GPU{}, err
		}
		return c.GPU, nil
	}
	var prefixed []setup.GPU
	for _, g := range gpus {
		if g.UUID == device || strconv.Itoa(g.Index) == device {
			return g, nil
		}
		if strings.HasPrefix(device, "GPU-") && strings.HasPrefix(g.UUID, device) {
			prefixed = append(prefixed, g)
		}
	}
	switch len(prefixed) {
	case 0:
		return setup.GPU{}, fmt.Errorf("nvidia-smi lists no GPU %q", device)
	case 1:
		return prefixed[0], nil
	}
	return setup.GPU{}, fmt.Errorf("%q matches %d GPUs; give more of the UUID", device, len(prefixed))
}

// visibleDevice is the first card a CUDA_VISIBLE_DEVICES value lets a program see, as written
// there (an index or a UUID), or "" when it hides them all (empty, or a negative first entry:
// CUDA stops at the first invalid entry).
func visibleDevice(v string) string {
	first := strings.TrimSpace(strings.SplitN(v, ",", 2)[0])
	if n, err := strconv.Atoi(first); err == nil && n < 0 {
		return ""
	}
	return first
}

// newEngine is the supervisor for the engine settings, with the engine's output to out.
func newEngine(s *setup.EngineSettings, out io.Writer, log *slog.Logger, onExit func(error, time.Duration)) *engine.Supervisor {
	return engine.New(engine.Command{Path: s.Exe, Args: s.Args(), Env: s.Env(), Dir: filepath.Dir(s.Exe)},
		engine.Options{Output: out, Log: log.With("part", "engine"), OnExit: onExit, PreStart: s.CheckPort})
}

// runEngine runs sup until ctx ends; the returned channel closes once the engine is gone.
func runEngine(ctx context.Context, sup *engine.Supervisor) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		sup.Run(ctx)
	}()
	return done
}
