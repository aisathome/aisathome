// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aisathome/aisathome/node/setup"
)

// An engine that cannot use the card runs on the CPU instead: llama.cpp does not fail when CUDA does
// not start, or when it puts fewer layers on the card than asked (-ngl all). Such an engine answers
// /health and passes nothing the network needs: a speed test after the long prompt takes an hour, and
// once the pilot serves, a restart of the engine (after a crash) that lands on the CPU would take
// requests at a fraction of the speed. So the pilot reads, at every start of the engine, where the
// engine put the model, and never serves from an engine on the CPU: before it serves, the task is
// postponed as a slow card's is (postpone.go); while it serves, it pauses at once (the gateway routes
// nothing more to it), leaves and ends the task, for the credit of what it served before.
//
// What tells it, in the engine's output (llama.cpp's load_tensors, the same for CUDA and Vulkan):
// "offloaded N/M layers to GPU" with N < M, then the model's buffers, none of them on a GPU device
// (CUDA0, Vulkan0; only CPU, CPU_Mapped, CUDA_Host...), and with CUDA "ggml_cuda_init: failed to
// initialize CUDA", which comes before the model loads. Only these facts are read, never a line as
// it is. An engine whose output says none of it (not the pinned engine) is served from, as before.

// cpuRetryAfter is how long a task whose engine ran on the CPU is postponed: a passing cause (another
// program holding the card, a driver just updated) may be gone by then.
const cpuRetryAfter = time.Hour

var (
	cudaInitFailed = regexp.MustCompile(`\bggml_cuda_init: (failed to initialize CUDA|found 0 CUDA devices)`)
	gpuBufferDev   = regexp.MustCompile(`^(CUDA|Vulkan)\d+$`)
	// loadDone is a line of what llama.cpp does after the model's buffers (the context, the KV cache,
	// the compute graph, a failed load): it ends the buffers' list. Other lines between them (the
	// server's request log, say) do not.
	loadDone = regexp.MustCompile(`\b(llama_context|llama_kv_cache\w*|llama_memory\w*|llama_init_from_model|init_rotation|sched_reserve|llama_model_load\w*|common_init\w*):`)
)

// Where the engine's current start put the model (cpuWatch.state).
const (
	placeUnknown = iota // not said yet
	placeGPU            // every layer, and the model's buffers, on the card
	placeCPU            // on the CPU, in part or in full
)

// cpuWatch reads the engine's output, as a writer beside engine.log, for where each start of the engine
// put the model, and calls onCPU (outside its lock) with why whenever a start puts it on the CPU.
type cpuWatch struct {
	onCPU func(why string)

	mu     sync.Mutex
	line   []byte // the last line so far, without its end
	skip   bool   // the line is longer than maxFactLine: not read
	place  int    // the current start's placeUnknown, placeGPU or placeCPU
	why    string // with placeCPU: why, for the volunteer
	inLoad bool   // between the offload line (or the first model buffer) and the line after the buffers
	layers string // the offload line's "N/M"; "" when it gave none
	bufs   int    // model buffers named in this load
	onGPU  bool   // one of them is on a GPU device
}

func (w *cpuWatch) Write(p []byte) (int, error) {
	var whys []string
	w.mu.Lock()
	for rest := p; len(rest) > 0; {
		part, after, ended := bytes.Cut(rest, []byte("\n"))
		rest = after
		if !w.skip {
			if len(w.line)+len(part) > maxFactLine {
				w.line, w.skip = nil, true
			} else {
				w.line = append(w.line, part...)
			}
		}
		if ended {
			if !w.skip {
				if why := w.read(strings.TrimRight(string(w.line), "\r")); why != "" {
					whys = append(whys, why)
				}
			}
			w.line, w.skip = w.line[:0], false
		}
	}
	w.mu.Unlock()
	if w.onCPU != nil {
		for _, why := range whys {
			w.onCPU(why)
		}
	}
	return len(p), nil
}

// read takes what one line says, and returns why when it shows the engine on the CPU; w.mu is held.
func (w *cpuWatch) read(l string) string {
	if cudaInitFailed.MatchString(l) {
		return w.cpu("CUDA did not start in the engine, which then runs on the processor")
	}
	if m := layersLine.FindStringSubmatch(l); m != nil {
		w.inLoad, w.layers, w.bufs, w.onGPU = true, m[1], 0, false
		if n, total, ok := layerCounts(m[1]); ok && n < total {
			return w.cpu(fmt.Sprintf("the engine put only %d of the model's %d layers on it, the rest on the processor", n, total))
		}
		return ""
	}
	if m := bufferLine.FindStringSubmatch(l); m != nil && m[3] == "model" {
		if !w.inLoad { // no offload line before the buffers
			w.inLoad, w.layers, w.bufs, w.onGPU = true, "", 0, false
		}
		w.bufs++
		if gpuBufferDev.MatchString(m[2]) {
			w.onGPU = true
		}
		return ""
	}
	if !w.inLoad || w.bufs == 0 || !loadDone.MatchString(l) {
		return ""
	}
	return w.endLoad()
}

// endLoad judges the model's buffers once their list is over; w.mu is held.
func (w *cpuWatch) endLoad() string {
	w.inLoad = false
	if !w.onGPU {
		return w.cpu("the engine loaded the model into the computer's memory, not onto the GPU")
	}
	if w.place != placeCPU {
		w.place = placeGPU
	}
	return ""
}

// cpu notes that the current start runs on the CPU, for why (the first one it gives stays); w.mu is held.
func (w *cpuWatch) cpu(why string) string {
	if w.place != placeCPU {
		w.place, w.why = placeCPU, why
	}
	return why
}

// restarted forgets what the last start said: the engine ended, and the next start says it anew.
func (w *cpuWatch) restarted() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.place, w.why, w.inLoad, w.layers, w.bufs, w.onGPU = placeUnknown, "", false, "", 0, false
}

// state is where the current start put the model, with the offload line's "N/M" ("" when none) and,
// with placeCPU, why.
func (w *cpuWatch) state() (place int, layers, why string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.place, w.layers, w.why
}

// settle judges a list of model buffers still open (the engine answers, so its load is over), and
// calls onCPU when it shows the CPU.
func (w *cpuWatch) settle() {
	w.mu.Lock()
	why := ""
	if w.inLoad && w.bufs > 0 {
		why = w.endLoad()
	}
	w.mu.Unlock()
	if why != "" && w.onCPU != nil {
		w.onCPU(why)
	}
}

// layerCounts is N and M of an offload line's "N/M".
func layerCounts(s string) (n, total int, ok bool) {
	a, b, found := strings.Cut(s, "/")
	n, err1 := strconv.Atoi(a)
	total, err2 := strconv.Atoi(b)
	return n, total, found && err1 == nil && err2 == nil
}

// cpuFallback is the engine's output showing it on the CPU (cpuWatch.onCPU): the first time, it pauses
// the agent if it serves (the gateway routes nothing more here, and a request already on its way is
// refused, which the gateway retries elsewhere), and closes cpuDown, which ends the pilot (ready,
// watchRules).
func (r *pilotRun) cpuFallback(why string) {
	r.cpuOnce.Do(func() {
		r.mu.Lock()
		r.cpuWhy = why
		r.mu.Unlock()
		if r.serving.Load() {
			r.agent.Pause()
		}
		r.log.Warn("the engine runs on the CPU, not the GPU: not serving from it", "why", why)
		close(r.cpuDown)
	})
}

// cpuReason is why the engine ran on the CPU (cpuFallback).
func (r *pilotRun) cpuReason() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cpuWhy
}

// onCPU reports whether the engine ran on the CPU (cpuDown is closed).
func (r *pilotRun) onCPU() bool {
	select {
	case <-r.cpuDown:
		return true
	default:
		return false
	}
}

// cpuRefusal is the refusal of card d whose engine ran on the CPU, for why, at now.
func cpuRefusal(d Device, why string, now time.Time, b setup.Backend) refusal {
	return refusal{desc: d.Desc, totalMiB: d.TotalMiB, until: now.Add(cpuRetryAfter),
		cause: why, short: "the engine ran on the processor, not on this GPU",
		hint:   "If the GPU's driver was just updated, restart the computer.",
		detail: []any{"backend", string(b), "why", why}}
}
