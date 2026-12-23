// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
)

// What a CUDA engine writes when the card cannot hold the model (llama.cpp).
const cudaOutOfMemory = "load_tensors: offloading 64 repeating layers to GPU\r\n" +
	"ggml_backend_cuda_buffer_type_alloc_buffer: allocating 11671.15 MiB on device 0: cudaMalloc failed: out of memory\r\n" +
	"alloc_tensor_range: failed to allocate CUDA0 buffer of size 12238078976\r\n" +
	"llama_model_load: error loading model: unable to allocate CUDA0 buffer\r\n" +
	"llama_model_load_from_file_impl: failed to load model\r\n" +
	"main: exiting due to model loading error\r\n"

func TestAllocFailure(t *testing.T) {
	for _, l := range []string{
		"ggml_backend_cuda_buffer_type_alloc_buffer: allocating 11671.15 MiB on device 0: cudaMalloc failed: out of memory",
		"CUDA error: out of memory",
		"ggml_vulkan: Device memory allocation of size 4294967296 failed.",
		"ggml_vulkan: vk::Device::allocateMemory: ErrorOutOfDeviceMemory",
		"llama_model_load: error loading model: unable to allocate Vulkan0 buffer",
		"ggml_gallocr_reserve_n: failed to allocate CUDA0 buffer of size 1342177280",
	} {
		if !allocFailure.MatchString(l) {
			t.Errorf("not matched: %q", l)
		}
	}
	for _, l := range []string{
		"llama_model_load: error loading model: tensor 'blk.0.attn_q.weight' data is not within the file bounds",
		"main: exiting due to model loading error",
		"load_tensors:        CUDA0 model buffer size = 11671.15 MiB",
		"llama_kv_cache: size = 1280.00 MiB (81920 cells, 64 layers, 1/1 seqs)",
		"llama_init_from_model: failed to initialize the context: failed to allocate buffer for kv cache",
		"ggml_backend_cpu_buffer_type_alloc_buffer: failed to allocate buffer of size 1342177280",
	} {
		if allocFailure.MatchString(l) {
			t.Errorf("matched: %q", l)
		}
	}
}

// The watch finds a line split across writes, keeps the first one, cuts paths, and reads no further.
func TestAllocWatch(t *testing.T) {
	var w allocWatch
	if _, ok := w.failed(); ok {
		t.Fatal("failed before any output")
	}
	io.WriteString(&w, "load_backend: loaded CUDA backend from C:\\Users\\someone\\BOINC\\ggml-cuda.dll\r\nggml_backend_cuda_buffer")
	io.WriteString(&w, "_type_alloc_buffer: allocating 11671.15 MiB on device 0: cudaMalloc failed: out of mem")
	if _, ok := w.failed(); ok {
		t.Fatal("matched half a line")
	}
	io.WriteString(&w, "ory\r\nCUDA error: out of memory\n")
	line, ok := w.failed()
	if !ok || line != "ggml_backend_cuda_buffer_type_alloc_buffer: allocating 11671.15 MiB on device 0: cudaMalloc failed: out of memory" {
		t.Errorf("line %q, %v", line, ok)
	}
	var p allocWatch
	io.WriteString(&p, "error loading C:\\Users\\someone\\model.gguf: unable to allocate CUDA0 buffer\n")
	if line, _ := p.failed(); strings.Contains(line, "someone") {
		t.Errorf("a path is in %q", line)
	}
	var long allocWatch
	io.WriteString(&long, strings.Repeat("x", 2*allocWatchLine)+" cudaMalloc failed: out of memory\n")
	if _, ok := long.failed(); ok || cap(long.part) > 2*allocWatchLine {
		t.Errorf("a line past the limit matched or was kept whole (%d)", cap(long.part))
	}
}

// memRig is a rig on a 16 GB card whose engine runs out of memory at its first start; after it the card
// offers freeAfter MiB (listErr: it cannot be listed).
func memRig(t *testing.T, free, freeAfter int, listErr error) *rig {
	r := newRig(t)
	r.dev = Device{Name: "CUDA0", Desc: "NVIDIA GeForce RTX 4080", TotalMiB: 16375, FreeMiB: free}
	r.eng.failRuns = 1
	r.eng.failOutput = cudaOutOfMemory
	var failed atomic.Bool
	exit := r.d.NewEngine
	r.d.NewEngine = func(cmd engine.Command, s setup.EngineSettings, out io.Writer, onExit func(error, time.Duration)) Engine {
		return exit(cmd, s, out, func(err error, in time.Duration) { failed.Store(true); onExit(err, in) })
	}
	r.d.Devices = func(context.Context, engine.Command) (Device, error) {
		if !failed.Load() {
			return r.dev, nil
		}
		if listErr != nil {
			return Device{}, listErr
		}
		d := r.dev
		d.FreeMiB = freeAfter
		return d, nil
	}
	return r
}

// The first allocation failure before the pilot served ends it, without a restart, and postpones the
// task for an hour; the refusal names the memory other programs hold on the card once the engine stopped.
func TestOutOfMemoryPostpones(t *testing.T) {
	r := memRig(t, 15000, 12280, nil)
	says := "AIs@home could not use this GPU (NVIDIA GeForce RTX 4080): it ran out of memory while loading the model. " +
		"Other programs use 4.0 GB of its 16.0 GB of memory: close them (a game, a browser, another GPU task). The task "
	if canPostpone {
		says += "is postponed; AIs@home tries this GPU again after "
	} else {
		says += "ends with an error."
	}
	refused(t, r, ReasonGPUMemory, says)
	if logs := r.logs(); !strings.Contains(logs, "tier=standard") || !strings.Contains(logs, "needs_free_mib=14300") || !strings.Contains(logs, "others_when=after") {
		t.Errorf("the log line lacks the tier's figures:\n%s", logs)
	}
	if logs := r.logs(); !strings.Contains(logs, "not starting it again") || strings.Count(logs, `msg="engine ended"`) != 1 {
		t.Errorf("the engine was not ended at its first failure:\n%s", logs)
	}
	if r.speedRuns.Load() != 0 {
		t.Error("a speed test ran")
	}
	if !r.eng.stoppedAtExit.Load() {
		t.Error("the engine was not stopped at its failure: its supervisor would start it again after the back-off")
	}
	if !canPostpone {
		return
	}
	d, why := postponement(t, r)
	if d < memoryRetryAfter || d > memoryRetryAfter+2*time.Minute ||
		!strings.HasPrefix(why, "this GPU ran out of memory loading the model; other programs use 4.0 of its 16.0 GB; tried again after ") {
		t.Errorf("postponed %s: %q", d, why)
	}
}

// Other programs' memory as the card was listed before the engine started, when it cannot be listed after;
// the general advice when it is less than a desktop's.
func TestOutOfMemoryOthers(t *testing.T) {
	r := memRig(t, 14500, 0, errors.New("no answer"))
	refused(t, r, ReasonGPUMemory, "while loading the model. Other programs use 1.8 GB of its 16.0 GB of memory: close them")
	if logs := r.logs(); !strings.Contains(logs, "others_when=before") {
		t.Errorf("not counted before the engine started:\n%s", logs)
	}
	r = memRig(t, 15800, 15500, nil)
	refused(t, r, ReasonGPUMemory, "while loading the model. The task ")
	if strings.Contains(r.summary().Error, "Other programs") {
		t.Errorf("names less than a desktop's memory: %s", r.summary().Error)
	}
}

// A Vulkan card's listing gives the driver's budget for one process, not what other programs hold: none is
// named, from the listing after the failure or before the engine started.
func TestOutOfMemoryVulkanNamesNone(t *testing.T) {
	for _, listErr := range []error{nil, errors.New("no answer")} {
		r := memRig(t, 14500, 9000, listErr)
		r.dev.Name, r.dev.Desc = "Vulkan0", "AMD Radeon RX 9070 XT"
		os.WriteFile(filepath.Join(filepath.Dir(r.o.LlamaServer), "BUILD-INFO"), []byte("backend=vulkan\n"), 0o644)
		refused(t, r, ReasonGPUMemory, "AIs@home could not use this GPU (AMD Radeon RX 9070 XT): it ran out of memory while loading the model. The task ")
		if s := r.summary().Error; strings.Contains(s, "Other programs") {
			t.Errorf("listing error %v: names other programs' memory: %s", listErr, s)
		}
	}
}

// Once the pilot connected, an allocation failure is an engine failure like any other: the pilot does not
// stop the engine, so its supervisor starts it again.
func TestOutOfMemoryAfterServing(t *testing.T) {
	r := newRig(t)
	ch := r.run(context.Background())
	connected(t, r.gw)
	io.WriteString(r.eng.out, cudaOutOfMemory)
	r.eng.onExit(errors.New("exit status 1"), time.Millisecond)
	if n := r.eng.stops.Load(); n != 0 {
		t.Errorf("the engine was stopped %d times at a failure after the pilot connected: its supervisor would not start it again", n)
	}
	select {
	case res := <-ch:
		t.Fatalf("the pilot ended at one failure after it connected: %+v", res)
	case <-testkit.After(300 * time.Millisecond):
	}
	for i := 1; i < engineFailures; i++ {
		r.eng.onExit(errors.New("exit status 1"), time.Millisecond)
	}
	if res := wait(t, ch, 10*time.Second); res.Reason != ReasonEngine {
		t.Errorf("result %+v, want engine", res)
	}
}
