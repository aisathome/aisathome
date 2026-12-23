// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
)

// vkEngineLog is what the pinned engine (b12774) logs at envEngineVerbosity, with the lines around it
// that must not reach the pilot's log.
const vkEngineLog = `0.00.087.280 I cmn  common_param:   - Vulkan0 : AMD Radeon RX 9070 XT (16304 MiB, 15419 MiB free)
0.00.105.437 I srv    load_model: loading model 'C:\Users\Alice Smith\BOINC\model.gguf'
0.01.413.358 I load_tensors: offloaded 66/66 layers to GPU
0.01.413.361 I load_tensors:   CPU_Mapped model buffer size =   521.00 MiB
0.01.413.362 I load_tensors:      Vulkan0 model buffer size = 11671.15 MiB
0.03.615.406 I llama_context: Vulkan_Host  output buffer size =     0.95 MiB
0.03.659.982 I llama_kv_cache:    Vulkan0 KV buffer size =  1440.00 MiB
0.03.660.520 I init_rotation:    Vulkan0 rotation buffer size =     4.25 MiB
0.03.666.963 I llama_memory_recurrent:    Vulkan0 RS buffer size =   149.62 MiB
0.03.722.083 I sched_reserve:    Vulkan0 compute buffer size =   232.02 MiB
0.03.722.086 I sched_reserve: Vulkan_Host compute buffer size =   120.02 MiB
0.04.250.910 I slot       select: id  0 | task -1 | a request's text
`

const vkDriverLine = "0.00.066.843 D ggml_vulkan: 0 = %s (%s) | uma: 0 | rebar: 1 | fp16: dot2 | bf16: 0 | fp4: 0 | warp size: 64 | shared memory: 32768 | int dot: 1 | matrix cores: KHR_coopmat\n"

func TestEngineFacts(t *testing.T) {
	var f engineFacts
	if f.memory("Vulkan0") != nil || f.driver("x") != nil {
		t.Error("facts from no output")
	}
	// Whatever pieces it comes in, and with Windows' line ends; a restarted engine counts once.
	out := strings.ReplaceAll(vkEngineLog, "\n", "\r\n")
	for range 2 {
		for i := 0; i < len(out); i += 7 {
			io.WriteString(&f, out[i:min(i+7, len(out))])
		}
	}
	want := []any{"layers_on_gpu", "66/66", "gpu_mib", 13497.0, "host_mib", 642.0}
	if got := f.memory("Vulkan0"); !reflect.DeepEqual(got, want) {
		t.Errorf("memory %v, want %v", got, want)
	}
	for _, c := range [][2]string{
		{"AMD Radeon RX 9070 XT", "AMD proprietary driver"},
		{"AMD Radeon RX 7900 XTX (RADV NAVI31)", "radv"},
		{"AMD Radeon RX 6800", "AMD driver (open source)"},
	} {
		fmt.Fprintf(&f, vkDriverLine, c[0], c[1])
		want := []any{"driver", c[1], "uma", "0", "rebar", "1", "fp16", "dot2", "bf16", "0", "subgroup", "64", "int_dot", "1", "matrix_cores", "KHR_coopmat"}
		if got := f.driver(c[0]); !reflect.DeepEqual(got, want) {
			t.Errorf("driver of %s: %v, want %v", c[0], got, want)
		}
	}
}

// A line without an end does not grow the memory, nor does its end count as a line of its own.
func TestEngineFactsLongLine(t *testing.T) {
	var f engineFacts
	for range 100 {
		io.WriteString(&f, strings.Repeat("x", 1000))
	}
	if n := cap(f.line); n > 2*maxFactLine {
		t.Errorf("%d bytes kept of one line", n)
	}
	io.WriteString(&f, "load_tensors: offloaded 1/66 layers to GPU\nload_tensors:  Vulkan0 model buffer size = 5.00 MiB\n")
	if f.layers != "" || len(f.buffers) != 1 {
		t.Errorf("layers %q, buffers %v", f.layers, f.buffers)
	}
}

func TestGPUCounters(t *testing.T) {
	const card, igpu = "_luid_0x00000000_0x0000D503_phys_0", "_luid_0x00000000_0x0000E001_phys_0"
	c := gpuCounters{
		dedicated: map[string]float64{"pid_42" + card: 9 << 30, "pid_7" + card: 1 << 30, "pid_8" + card: 512 << 20, "pid_8" + igpu: 2 << 30, "pid_42" + igpu: 0, "odd": 1},
		shared:    map[string]float64{"pid_42" + card: 4 << 30, "pid_7" + card: 9 << 30},
		busy: map[string]float64{
			"pid_42" + card + "_eng_1_engtype_Compute_0": 97, "pid_42" + card + "_eng_0_engtype_3D": 1,
			"pid_7" + card + "_eng_0_engtype_3D": 30, "pid_8" + card + "_eng_0_engtype_3D": 12.4, "pid_7" + card + "_eng_4_engtype_VideoDecode": 20,
			"pid_7" + igpu + "_eng_0_engtype_3D": 88,
		},
	}
	want := []any{"engine_vram_mib", 9216.0, "engine_ram_mib", 4096.0, "others_vram_mib", 1536.0, "engine_busy_pct", 97.0, "others_busy_pct", 42.0}
	if got, err := c.summary(42); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("summary %v %v, want %v", got, err, want)
	}
	c.busy = map[string]float64{"pid_7_luid_0x0_0x9_phys_0_eng_0_engtype_3D": 50}
	if got, err := c.summary(42); err != nil || !reflect.DeepEqual(got, want[:6]) {
		t.Errorf("load of another adapter only: %v %v, want none", got, err)
	}
	c.busy = nil
	if got, err := c.summary(42); err != nil || !reflect.DeepEqual(got, want[:6]) {
		t.Errorf("without the load: %v %v", got, err)
	}
	if got, err := c.summary(4); err == nil {
		t.Errorf("a process that is not counted: %v", got)
	}
}

// With a Vulkan engine the log says what the card and its driver are and do, whether the card passes
// or not; with CUDA nothing is added.
func TestVulkanDiagnostics(t *testing.T) {
	for _, c := range []struct {
		name   string
		vulkan bool
		tps    float64
		watch  error
	}{{"fast", true, 40, nil}, {"slow", true, 11.8, nil}, {"no counters", true, 11.8, errors.New(`C:\Users\Alice Smith\pdh.dll: gone`)}, {"cuda", false, 11.8, nil}} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.o.Tier = "standard"
			r.speedHook = func(context.Context, string) (setup.Speed, error) {
				return setup.Speed{TPS: c.tps, PromptTokens: setup.SpeedPromptTokens, PromptSeconds: 133}, nil
			}
			r.d.WatchGPU = func(pid func() int) (gpuStop, error) {
				return func() ([]any, error) { return []any{"engine_vram_mib", 9216, "engine_ram_mib", 4096}, nil }, c.watch
			}
			var env []string
			if c.vulkan {
				r.dev = Device{Name: "Vulkan0", Desc: "AMD Radeon RX 9070 XT", TotalMiB: 16304, FreeMiB: 1700}
				os.WriteFile(filepath.Join(filepath.Dir(r.o.LlamaServer), "BUILD-INFO"), []byte("backend=vulkan\n"), 0o644)
				free := 15419
				r.d.Devices = func(context.Context, engine.Command) (Device, error) {
					d := r.dev
					if env == nil { // the engine does not run yet
						d.FreeMiB = free
					}
					return d, nil
				}
			}
			newEngine := r.d.NewEngine
			r.d.NewEngine = func(cmd engine.Command, s setup.EngineSettings, out io.Writer, onExit func(error, time.Duration)) Engine {
				env = cmd.Env
				io.WriteString(out, vkEngineLog+fmt.Sprintf(vkDriverLine, r.dev.Desc, "AMD proprietary driver"))
				return newEngine(cmd, s, out, onExit)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := r.run(ctx)
			if c.tps >= 20 {
				connected(t, r.gw)
				cancel()
			}
			res := wait(t, done, 15*time.Second)
			if c.tps < 20 && res.Reason != ReasonSlow {
				t.Errorf("result %+v, want slow", res)
			}
			logs := r.logs()
			if got := strings.Contains(strings.Join(env, " "), envEngineVerbosity); got != c.vulkan {
				t.Errorf("verbosity set %v, want %v: %q", got, c.vulkan, env)
			}
			use := `msg="gpu use during the speed test" engine_vram_mib=9216 engine_ram_mib=4096`
			if c.watch != nil {
				use = `msg="gpu use during the speed test: not available"`
			}
			for _, l := range []string{
				`msg="vulkan driver" driver="AMD proprietary driver" uma=0 rebar=1 fp16=dot2 bf16=0 subgroup=64 int_dot=1 matrix_cores=KHR_coopmat`,
				`msg="engine memory" layers_on_gpu=66/66 gpu_mib=13497 host_mib=642`,
				`msg="gpu memory offered to a new process" when="before the speed test" free_mib=1700 total_mib=16304`,
				`msg="gpu memory offered to a new process" when="after the speed test" free_mib=1700 total_mib=16304`,
				`msg="short prompt" tps=44 prompt_tokens=256 prompt_s=0.5`, use,
			} {
				if got := strings.Contains(logs, l); got != c.vulkan {
					t.Errorf("%s: in the log %v, want %v", l, got, c.vulkan)
				}
			}
			for _, secret := range []string{"Alice", "a request's text"} {
				if strings.Contains(logs, secret) {
					t.Errorf("the log has %q", secret)
				}
			}
			if t.Failed() {
				t.Log(logs)
			}
		})
	}
}

// A task stopped during the measurements after the speed test keeps its result: the next one does not
// test again.
func TestVulkanExtrasKeepTheResult(t *testing.T) {
	for _, tps := range []float64{40, 11.8} {
		r := newRig(t)
		r.o.Tier = "standard"
		r.dev = Device{Name: "Vulkan0", Desc: "AMD Radeon RX 9070 XT", TotalMiB: 16304, FreeMiB: 15419}
		r.o.EngineDir = filepath.Join(r.slot, "engine")
		os.MkdirAll(r.o.EngineDir, 0o755)
		os.WriteFile(filepath.Join(filepath.Dir(r.o.LlamaServer), "BUILD-INFO"), []byte("backend=vulkan\n"), 0o644)
		r.speedHook = func(context.Context, string) (setup.Speed, error) {
			return setup.Speed{TPS: tps, PromptTokens: setup.SpeedPromptTokens, PromptSeconds: 133}, nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r.d.ShortSpeedTest = func(ctx context.Context, _ string) (setup.Speed, error) {
			if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > speedExtrasWait {
				t.Error("the short test has no bound")
			}
			cancel() // SIGTERM
			<-ctx.Done()
			return setup.Speed{}, ctx.Err()
		}
		wait(t, r.run(ctx), 15*time.Second)
		b, _ := os.ReadFile(filepath.Join(r.o.EngineDir, speedCacheFile))
		if !strings.Contains(string(b), fmt.Sprint(tps)) || strings.Contains(string(b), "slow|") != (tps < 20) {
			t.Errorf("%v tokens/s not remembered: %s\n%s", tps, b, r.logs())
		}
	}
}

// The real engine, its card and the whole pilot up to the speed test, by hand on a GPU host:
// AISATHOME_LLAMA_SERVER=<bundle>/bin/llama-server AISATHOME_SMOKE_MODEL=<the 16 GB tier's file>
// AISATHOME_VULKAN_DEVICE=Vulkan0 go test -count=1 -v -run '^TestVulkanDiagnosticsGPU$' ./node/pilot/
// Any card will do: the pilot's own choice (AMD cards only) is replaced, and the engine runs without its
// sandbox, which has a test of its own (node/engine TestLlamaServerSandboxed).
func TestVulkanDiagnosticsGPU(t *testing.T) {
	exe, model, name := os.Getenv("AISATHOME_LLAMA_SERVER"), os.Getenv("AISATHOME_SMOKE_MODEL"), os.Getenv("AISATHOME_VULKAN_DEVICE")
	if exe == "" || model == "" || name == "" {
		t.Skip("by hand: AISATHOME_LLAMA_SERVER, AISATHOME_SMOKE_MODEL, AISATHOME_VULKAN_DEVICE")
	}
	if b, _ := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(exe)), "BUILD-INFO")); !strings.Contains(string(b), "backend=vulkan") {
		t.Fatal("not a Vulkan bundle (BUILD-INFO)")
	}
	r := newRig(t)
	r.o.LlamaServer, r.o.Model, r.o.Tier = exe, model, "standard"
	d := Deps{WorkDir: r.slot, Log: r.d.Log, AgentConfig: r.d.AgentConfig}
	d.command = func(c *engine.Command) { c.Sandbox = nil }
	d.pick = func(devs []Device) (Device, error) {
		for _, d := range devs {
			if d.Name == name {
				return d, nil
			}
		}
		return Device{}, errNoGPU
	}
	r.d = d
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := r.run(ctx)
	select {
	case <-r.gw.ready:
		cancel()
	case res := <-done:
		t.Fatalf("the pilot ended: %+v\n%s", res, r.logs())
	case <-testkit.After(10 * time.Minute):
		t.Fatalf("the pilot did not connect\n%s", r.logs())
	}
	wait(t, done, time.Minute)
	logs := r.logs()
	t.Log("\n" + logs)
	for _, l := range []string{`msg="vulkan driver" driver=`, `msg="engine memory" layers_on_gpu=`, `msg="short prompt" tps=`, `when="after the speed test"`} {
		if !strings.Contains(logs, l) {
			t.Errorf("not in the log: %s", l)
		}
	}
}
