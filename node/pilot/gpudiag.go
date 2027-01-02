// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"bytes"
	"context"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
)

// What the pilot logs around the speed test of a Vulkan engine, to tell from a task's public result
// page why a card is slow: the driver features the engine found, where its buffers are, the card's
// memory and load as the operating system counts them, and the speed after a short prompt. With CUDA
// none of it runs.
//
// Only numbers and names the patterns below capture reach the log, never a line of the engine's
// output: it holds paths and, once the pilot serves, may tell of requests.

// Environment for the engine's log: it names the buffers it makes, and (from b13681 on) the layers it
// offloads, at verbosity 4; a Vulkan engine the driver's features at 5. Verbosity 5 also logs the
// prompts, so only the card's listing gets it.
const (
	envEngineVerbosity = "LLAMA_ARG_LOG_VERBOSITY=4"
	envListVerbosity   = "LLAMA_ARG_LOG_VERBOSITY=5"
)

// The short prompt's speed test, beside the 32,000-token one.
const (
	shortPromptTokens = 256
	shortPredict      = 64
)

// speedExtrasWait bounds speedExtras: at 3 tokens/s the short test takes about half a minute.
const speedExtrasWait = 2 * time.Minute

var (
	bufferLine = regexp.MustCompile(`\b(\w+): +([A-Za-z_]+\d*) +(\w+) buffer size = +(\d+(?:\.\d+)?) MiB\s*$`)
	layersLine = regexp.MustCompile(`\bload_tensors: offloaded (\d+/\d+) layers to GPU\s*$`)
	driverLine = regexp.MustCompile(`\bggml_vulkan: \d+ = (.+) \(([^()]+(?:\([^()]*\))?[^()]*)\) \| uma: (\w+) \| rebar: (\w+) \| fp16: (\w+) \| bf16: (\w+) ` +
		`\| fp4: \w+ \| warp size: (\d+) \| shared memory: \d+ \| int dot: (\w+) \| matrix cores: (\w+)\s*$`)
)

// maxFactLine bounds a line of the engine's output that engineFacts looks at.
const maxFactLine = 4096

// engineFacts reads the facts above from the engine's output, as a writer beside engine.log.
type engineFacts struct {
	mu      sync.Mutex
	line    []byte // the last line so far, without its end; nil with skip set while it is too long
	skip    bool
	buffers map[[3]string]float64 // what made it, device, kind → MiB; a restarted engine's replace them
	layers  string
	drivers map[string][]any // the card's name → log attributes
}

func (f *engineFacts) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for rest := p; len(rest) > 0; {
		part, after, ended := bytes.Cut(rest, []byte("\n"))
		rest = after
		if !f.skip {
			if len(f.line)+len(part) > maxFactLine {
				f.line, f.skip = nil, true
			} else {
				f.line = append(f.line, part...)
			}
		}
		if ended {
			if !f.skip {
				f.read(strings.TrimRight(string(f.line), "\r"))
			}
			f.line, f.skip = f.line[:0], false
		}
	}
	return len(p), nil
}

// read takes what one line says; f.mu is held.
func (f *engineFacts) read(l string) {
	if m := bufferLine.FindStringSubmatch(l); m != nil {
		if mib, err := strconv.ParseFloat(m[4], 64); err == nil {
			if f.buffers == nil {
				f.buffers = map[[3]string]float64{}
			}
			f.buffers[[3]string{m[1], m[2], m[3]}] = mib
		}
	} else if m := layersLine.FindStringSubmatch(l); m != nil {
		f.layers = m[1]
	} else if m := driverLine.FindStringSubmatch(l); m != nil {
		if f.drivers == nil {
			f.drivers = map[string][]any{}
		}
		f.drivers[m[1]] = []any{"driver", m[2], "uma", m[3], "rebar", m[4], "fp16", m[5], "bf16", m[6],
			"subgroup", m[7], "int_dot", m[8], "matrix_cores", m[9]}
	}
}

// driver is the log attributes of the card named desc, nil when the engine did not describe it.
func (f *engineFacts) driver(desc string) []any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.drivers[desc]
}

// memory is the log attributes of the engine's buffers, with those on device apart from all others
// (the machine's RAM); nil when the engine named none.
func (f *engineFacts) memory(device string) []any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.buffers) == 0 {
		return nil
	}
	var gpu, host float64
	for k, mib := range f.buffers {
		if k[1] == device {
			gpu += mib
		} else {
			host += mib
		}
	}
	return []any{"layers_on_gpu", f.layers, "gpu_mib", math.Round(gpu), "host_mib", math.Round(host)}
}

// testedWithUse runs the speed test (speedTested) and, with a Vulkan engine, logs around it what may
// explain the result; speedExtras logs the rest once the result is remembered. Nothing here fails the
// pilot: what cannot be read is logged as such.
func (r *pilotRun) testedWithUse(ctx context.Context) (sp setup.Speed, over bool, err error) {
	if r.backend != setup.Vulkan {
		return r.speedTested(ctx)
	}
	log := r.log
	if a := r.facts.driver(r.dev.Desc); a != nil {
		log.Info("vulkan driver", a...)
	} else {
		log.Info("vulkan driver: the engine did not describe it")
	}
	if a := r.facts.memory(r.s.Device); a != nil {
		log.Info("engine memory", a...)
	} else {
		log.Info("engine memory: the engine did not name its buffers")
	}
	r.logFree(ctx, "before the speed test")
	stop, werr := r.d.WatchGPU(func() int { return r.eng.Status().PID })
	sp, over, err = r.speedTested(ctx)
	if werr == nil {
		var use []any
		if use, werr = stop(); werr == nil {
			log.Info("gpu use during the speed test", use...)
			if mib, ok := attrMiB(use, "others_vram_mib"); ok {
				r.othersDuring = mib
			}
		}
	}
	if werr != nil {
		log.Info("gpu use during the speed test: not available", "err", basePaths(werr.Error()))
	}
	return sp, over, err
}

// speedExtras logs what is measured after the speed test of a Vulkan engine: the memory again and the
// speed after a short prompt (last, so that the long one measures what it always did). It runs after
// the result is logged and remembered, so a task stopped here does not lose it, and takes at most
// speedExtrasWait.
func (r *pilotRun) speedExtras(ctx context.Context) {
	if r.backend != setup.Vulkan {
		return
	}
	log := r.log
	ctx, cancel := context.WithTimeout(ctx, speedExtrasWait)
	defer cancel()
	r.logFree(ctx, "after the speed test")
	if s, serr := r.d.ShortSpeedTest(ctx, r.s.Upstream()); serr == nil {
		log.Info("short prompt", "tps", s.TPS, "prompt_tokens", s.PromptTokens, "prompt_s", s.PromptSeconds)
	} else if !errors.Is(ctx.Err(), context.Canceled) {
		log.Info("short prompt: no result", "err", basePaths(serr.Error()))
	}
}

// logFree logs the memory the driver offers a new process (the engine's listing in one of its own). It is
// an estimate per process: a driver may offer memory that the running engine already fills, so the
// counters of watchGPU, not this, tell where the engine's memory is.
func (r *pilotRun) logFree(ctx context.Context, when string) {
	c := r.cmd
	d, err := r.d.Devices(ctx, engine.Command{Path: c.Path, Env: c.Env, Dir: c.Dir, Sandbox: c.Sandbox})
	if err != nil {
		if ctx.Err() == nil {
			r.log.Info("gpu memory offered to a new process: not available", "when", when, "err", err)
		}
		return
	}
	r.log.Info("gpu memory offered to a new process", "when", when, "free_mib", d.FreeMiB, "total_mib", d.TotalMiB)
}

// attrMiB is the value of the log attribute name in a (key, value pairs), a number of MiB; false
// without it.
func attrMiB(a []any, name string) (int, bool) {
	for i := 0; i+1 < len(a); i += 2 {
		if a[i] != name {
			continue
		}
		switch v := a[i+1].(type) {
		case float64:
			if v >= 0 && v < math.MaxInt32 {
				return int(math.Round(v)), true
			}
		case int:
			return v, v >= 0
		}
		return 0, false
	}
	return 0, false
}

// gpuStop ends a watch and returns its log attributes.
type gpuStop func() ([]any, error)

// watchEvery is how often a watch samples values that have no running total.
const watchEvery = time.Second
