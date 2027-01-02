// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/protocol"
)

// What the engine writes when it loads the model onto the card (CUDA; Vulkan's is vkEngineLog), and
// when it falls back to the CPU: CUDA did not start, too few layers on the card, the model in RAM.
const (
	cudaGPULog = "0.00.100.000 I llama_model_load_from_file_impl: using device CUDA0 (NVIDIA GeForce RTX 3090) - 23800 MiB free\n" +
		"0.01.413.358 I load_tensors: offloaded 65/65 layers to GPU\n" +
		"0.01.413.361 I load_tensors:   CPU_Mapped model buffer size =   521.00 MiB\n" +
		"0.01.413.362 I load_tensors:        CUDA0 model buffer size = 13671.15 MiB\n" +
		"0.03.615.406 I llama_context:  CUDA_Host  output buffer size =     0.95 MiB\n"
	cudaInitFailedLog = "ggml_cuda_init: failed to initialize CUDA: OS call failed or operation not supported on this OS\n" +
		"load_tensors: offloaded 65/65 layers to GPU\n" +
		"load_tensors:   CPU_Mapped model buffer size = 14192.15 MiB\n" +
		"llama_context:        CPU  output buffer size =     0.95 MiB\n"
	partialLog = "load_tensors: offloaded 10/65 layers to GPU\r\n" +
		"load_tensors:   CPU_Mapped model buffer size = 11000.00 MiB\r\n" +
		"load_tensors:        CUDA0 model buffer size =  2192.15 MiB\r\n" +
		"llama_context:  CUDA_Host  output buffer size =     0.95 MiB\r\n"
	ramOnlyLog = "load_tensors: offloaded 65/65 layers to GPU\n" +
		"load_tensors:   CPU_Mapped model buffer size = 14192.15 MiB\n" +
		"llama_context:        CPU  output buffer size =     0.95 MiB\n"
)

func TestCPUWatch(t *testing.T) {
	for name, c := range map[string]struct {
		log, why string
		place    int
	}{
		"cuda on the card":   {cudaGPULog, "", placeGPU},
		"vulkan on the card": {vkEngineLog, "", placeGPU},
		"cuda did not start": {cudaInitFailedLog, "CUDA did not start", placeCPU},
		"some layers":        {partialLog, "only 10 of the model's 65 layers", placeCPU},
		"model in RAM":       {ramOnlyLog, "into the computer's memory, not onto the GPU", placeCPU},
		"no load yet":        {"main: loading model\nload_tensors: offloaded 65/65 layers to GPU\n", "", placeUnknown},
		"request log between the buffers": {"load_tensors: offloaded 65/65 layers to GPU\n" +
			"load_tensors:   CPU_Mapped model buffer size =   521.00 MiB\n" +
			"srv  log_server_r: request: GET /health 127.0.0.1 503\n" +
			"load_tensors:        CUDA0 model buffer size = 13671.15 MiB\n" +
			"llama_context:  CUDA_Host  output buffer size =     0.95 MiB\n", "", placeGPU},
		"other output": {"srv  log_server_r: request: GET /health 127.0.0.1 200\n", "", placeUnknown},
	} {
		var whys []string
		w := cpuWatch{onCPU: func(why string) { whys = append(whys, why) }}
		// In pieces, as a pipe gives it.
		for rest := c.log; rest != ""; {
			n := min(len(rest), 7)
			io.WriteString(&w, rest[:n])
			rest = rest[n:]
		}
		place, _, why := w.state()
		if place != c.place || (c.why == "") != (len(whys) == 0) || !strings.Contains(why, c.why) {
			t.Errorf("%s: place %d (want %d), why %q, called with %q", name, place, c.place, why, whys)
		}
		if len(whys) > 0 && !strings.Contains(whys[0], c.why) {
			t.Errorf("%s: called with %q, want %q", name, whys, c.why)
		}
	}
	// A restart forgets the last start; the next one says anew.
	w := cpuWatch{}
	io.WriteString(&w, cudaGPULog)
	w.restarted()
	if place, _, _ := w.state(); place != placeUnknown {
		t.Errorf("after a restart: %d", place)
	}
	io.WriteString(&w, partialLog)
	if place, layers, _ := w.state(); place != placeCPU || layers != "10/65" {
		t.Errorf("a restart on the CPU: %d %s", place, layers)
	}
	// A list of buffers still open when the engine answers is judged then.
	var called string
	w = cpuWatch{onCPU: func(why string) { called = why }}
	io.WriteString(&w, "load_tensors: offloaded 65/65 layers to GPU\nload_tensors:   CPU_Mapped model buffer size = 14192.15 MiB\n")
	if place, _, _ := w.state(); place != placeUnknown || called != "" {
		t.Errorf("judged before the list ended: %d %q", place, called)
	}
	w.settle()
	if place, _, _ := w.state(); place != placeCPU || !strings.Contains(called, "computer's memory") {
		t.Errorf("settled: %d %q", place, called)
	}
	// A line past the limit is not read.
	w = cpuWatch{onCPU: func(string) { t.Error("read a line past the limit") }}
	io.WriteString(&w, strings.Repeat("x", 2*maxFactLine)+" load_tensors: offloaded 1/65 layers to GPU\n")
}

// An engine that loads the model onto the CPU before the pilot served: no speed test, no connection,
// the task postponed for an hour with the reason.
func TestCPUFallbackBeforeServing(t *testing.T) {
	for name, log := range map[string]string{"cuda did not start": cudaInitFailedLog, "some layers": partialLog} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.eng.startOutput = log
			r.eng.loading.Store(true) // as llama-server: /health says 503 while it loads, and the watch ends the wait
			says := "AIs@home could not use this GPU (NVIDIA GeForce RTX 3090): "
			refused(t, r, ReasonCPU, says)
			if s := r.summary().Error; !strings.Contains(s, "restart the computer") || (canPostpone && !strings.Contains(s, "The task is postponed")) {
				t.Errorf("summary error %q", s)
			}
			if r.speedRuns.Load() != 0 {
				t.Error("a speed test ran on the CPU")
			}
			if !r.eng.stopped.Load() {
				t.Error("the engine on the CPU still runs")
			}
			if !canPostpone {
				return
			}
			d, why := postponement(t, r)
			if d < cpuRetryAfter || d > cpuRetryAfter+2*time.Minute || !strings.HasPrefix(why, "the engine ran on the processor, not on this GPU; tried again after ") {
				t.Errorf("postponed %s: %q", d, why)
			}
		})
	}
}

// An engine on the card serves; the log says so.
func TestGPULoadServes(t *testing.T) {
	r := newRig(t)
	r.eng.startOutput = cudaGPULog
	r.o.IdleExit = 300 * time.Millisecond
	if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonIdle {
		t.Fatalf("result %+v; log:\n%s", res, r.logs())
	}
	if logs := r.logs(); !strings.Contains(logs, "engine loaded the model onto the GPU") || !strings.Contains(logs, "layers=65/65") {
		t.Errorf("log:\n%s", logs)
	}
}

// The engine crashes during the speed test and its restart lands on the CPU: the pilot stops at once,
// without testing again.
func TestCPUFallbackDuringSpeedTest(t *testing.T) {
	r := newRig(t)
	var once sync.Once
	r.speedHook = func(ctx context.Context, base string) (setup.Speed, error) {
		once.Do(func() {
			r.eng.onExit(errors.New("exit status 1"), time.Millisecond)
			io.WriteString(r.eng.out, partialLog)
		})
		<-ctx.Done() // the watch cancels the test
		return setup.Speed{}, ctx.Err()
	}
	refused(t, r, ReasonCPU, "only 10 of the model's 65 layers")
	if n := r.speedRuns.Load(); n != 1 {
		t.Errorf("%d speed tests", n)
	}
}

// While it serves, a restart of the engine that lands on the CPU pauses the pilot at once, and it leaves
// with "pilot: engine"; the task ends for the credit of what it served, not postponed.
func TestCPUFallbackAfterRestartWhileServing(t *testing.T) {
	r := newRig(t)
	ch := r.run(context.Background())
	connected(t, r.gw)
	r.gw.request(t, "one")
	r.gw.until(t, "the answer to end", func() bool { return r.gw.done["one"] == protocol.TypeDone })
	r.gw.until(t, "the served marker", func() bool { _, err := os.Stat(r.o.Checkpoint + ".served"); return err == nil })
	r.eng.onExit(errors.New("exit status 1"), time.Millisecond)
	io.WriteString(r.eng.out, ramOnlyLog)
	res := wait(t, ch, 10*time.Second)
	if res.Reason != ReasonCPU || res.Code != 0 {
		t.Fatalf("result %+v, want cpu, 0; log:\n%s", res, r.logs())
	}
	if got := r.gw.closeReason(t); got != "pilot: engine" {
		t.Errorf("close reason %q", got)
	}
	s := r.summary()
	if s.Reason != ReasonCPU || s.Requests != 1 || !s.Connected ||
		!strings.Contains(s.Error, "into the computer's memory, not onto the GPU") || !strings.Contains(s.Error, "what it served before still counts") {
		t.Errorf("summary %+v", s)
	}
	if logs := r.logs(); !strings.Contains(logs, "paused: no new requests") {
		t.Errorf("the agent was not paused:\n%s", logs)
	}
	if d, _ := postponement(t, r); d != 0 {
		t.Error("a task that served was postponed")
	}
}

// A restart onto the card while it serves changes nothing.
func TestGPURestartWhileServing(t *testing.T) {
	r := newRig(t)
	r.o.IdleExit = testkit.D(time.Second)
	ch := r.run(context.Background())
	connected(t, r.gw)
	r.eng.onExit(errors.New("exit status 1"), time.Millisecond)
	io.WriteString(r.eng.out, cudaGPULog)
	if res := wait(t, ch, 10*time.Second); res.Reason != ReasonIdle {
		t.Fatalf("result %+v", res)
	}
}

// Connected but not yet served: a restart on the CPU ends the task, not postponed: the pilot left with
// "pilot: engine", which ends its credential, so a task run again could not connect.
func TestCPUFallbackAfterConnectingNotPostponed(t *testing.T) {
	r := newRig(t)
	ch := r.run(context.Background())
	connected(t, r.gw)
	// The gateway's welcome is sent; the agent is in its session once it sends a frame after its hello
	// (a heartbeat): only then does leaving send the reason.
	r.gw.until(t, "a frame after the hello", func() bool { return len(r.gw.frames) >= 2 })
	r.eng.onExit(errors.New("exit status 1"), time.Millisecond)
	io.WriteString(r.eng.out, partialLog)
	res := wait(t, ch, 10*time.Second)
	if res.Reason != ReasonCPU || res.Code != 1 {
		t.Fatalf("result %+v, want cpu, 1; log:\n%s", res, r.logs())
	}
	if got := r.gw.closeReason(t); got != "pilot: engine" {
		t.Errorf("close reason %q", got)
	}
	if s := r.summary(); !strings.Contains(s.Error, "The task ends with an error.") {
		t.Errorf("summary %+v", s)
	}
	if d, _ := postponement(t, r); d != 0 {
		t.Error("a task that connected was postponed")
	}
}
