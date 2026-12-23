// SPDX-License-Identifier: Apache-2.0
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
)

// With FAKE_LLAMA_SERVER set to a folder, this test binary stands in for llama-server: it
// writes its arguments and pid there, says hello on stderr and answers /health on the
// --host and --port it was given, until it is stopped.
func TestMain(m *testing.M) {
	// The pilot's sandboxed engine starts through this binary, as through main.
	if len(os.Args) > 1 && os.Args[1] == engine.LauncherCommand {
		os.Exit(engine.RunLauncher(os.Args[2:]))
	}
	// With AISATHOME_TEST_PILOT=1 it runs `aisathome-node pilot` (pilot_test.go); the engine
	// that pilot starts inherits the variable, and is told apart by llama-server's "-m".
	if os.Getenv("AISATHOME_TEST_PILOT") == "1" && (len(os.Args) < 2 || (os.Args[1] != "-m" && os.Args[1] != "--list-devices")) {
		args := os.Args[1:]
		if len(args) > 0 && args[0] == "pilot" { // as main does
			args = args[1:]
		}
		pilotModelPin = func(t setup.Tier) setup.Model { // the model file pilot_test.go writes
			sum := sha256.Sum256([]byte("GGUF"))
			t.Model.Size, t.Model.SHA256 = 4, hex.EncodeToString(sum[:])
			return t.Model
		}
		os.Exit(runPilot(args, os.Stderr))
	}
	if dir := os.Getenv("FAKE_LLAMA_SERVER"); dir != "" {
		fakeLlamaServer(dir, os.Args[1:])
		os.Exit(2)
	}
	os.Exit(m.Run())
}

func fakeLlamaServer(dir string, args []string) {
	if len(args) == 1 && args[0] == "--list-devices" { // as llama.cpp prints it, for a 24 GB card
		fmt.Fprintln(os.Stderr, "ggml_cuda_init: found 1 CUDA devices")
		fmt.Println("Available devices:\n  CUDA0: NVIDIA GeForce RTX 3090 (24135 MiB, 23800 MiB free)")
		os.WriteFile(filepath.Join(dir, "list-devices-env"), []byte("CUDA_VISIBLE_DEVICES="+os.Getenv("CUDA_VISIBLE_DEVICES")+
			"\nLD_LIBRARY_PATH="+os.Getenv("LD_LIBRARY_PATH")), 0o600)
		os.Exit(0)
	}
	os.WriteFile(filepath.Join(dir, "args"), []byte(strings.Join(args, "\n")), 0o600)
	os.WriteFile(filepath.Join(dir, "pid.tmp"), []byte(strconv.Itoa(os.Getpid())), 0o600)
	os.Rename(filepath.Join(dir, "pid.tmp"), filepath.Join(dir, "pid"))
	fmt.Fprintln(os.Stderr, "fake llama-server: GGML_NO_BACKTRACE="+os.Getenv("GGML_NO_BACKTRACE"))
	host, port, key := "", "", ""
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--host":
			host = args[i+1]
		case "--port":
			port = args[i+1]
		case "--api-key-file": // as llama-server: read at the start, one key per line
			b, err := os.ReadFile(args[i+1])
			if err != nil {
				fmt.Fprintln(os.Stderr, "fake llama-server: --api-key-file:", err)
				os.Exit(1)
			}
			key = strings.TrimSpace(string(b))
			if fi, err := os.Stat(args[i+1]); err == nil {
				os.WriteFile(filepath.Join(dir, "key-mode"), []byte(fi.Mode().Perm().String()), 0o600)
			}
		}
	}
	// What the engine's sandbox, if any, lets it read: the task's folder (its working folder's
	// parent's slots/0 in the pilot test) holds init_data.xml.
	if slot := os.Getenv("FAKE_LLAMA_SLOT"); slot != "" {
		res := "ok"
		if _, err := os.ReadFile(filepath.Join(slot, "init_data.xml")); errors.Is(err, syscall.EACCES) {
			res = "EACCES"
		} else if err != nil {
			res = err.Error()
		}
		os.WriteFile(filepath.Join(dir, "read-slot"), []byte(res), 0o600)
	}
	// With a key, every request but /health needs it (llama-server's public endpoints); a refused
	// request is recorded in "refused".
	mux := http.NewServeMux()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key != "" && r.URL.Path != "/health" && r.Header.Get("Authorization") != "Bearer "+key {
			f, _ := os.OpenFile(filepath.Join(dir, "refused"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
			fmt.Fprintln(f, r.URL.Path)
			f.Close()
			fmt.Fprintln(os.Stderr, "fake llama-server: refused", r.URL.Path)
			http.Error(w, `{"error":{"code":401,"message":"Invalid API Key"}}`, http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"status":"ok"}`) })
	// The speed test's two calls (node/setup SpeedTest), answered at once with 40 tokens/s.
	mux.HandleFunc("/tokenize", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"tokens":[1,2,3,4]}`) })
	mux.HandleFunc("/completion", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"timings":{"prompt_n":32000,"prompt_ms":17000,"predicted_n":256,"predicted_per_second":40}}`)
	})
	// A completion that streams until the client goes (the pilot's stop test).
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for {
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"x\"},\"finish_reason\":null}]}\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(50 * time.Millisecond): //nolint:forbidigo // paces the fake engine's stream
			}
		}
	})
	(&http.Server{Addr: net.JoinHostPort(host, port), Handler: handler}).ListenAndServe()
}

// freePort is a port free now that no listener on port 0 is handed before the test uses it (testkit).
func freePort(t *testing.T) int { return testkit.FreePort(t) }

// Without "engine" (the Linux node) nothing changes; with it, the tier's command, and the
// node's upstream, model entry and preset follow from it.
func TestEngineSettings(t *testing.T) {
	cfg := node.Config{NodeID: "n1", Upstream: "http://127.0.0.1:8000", Models: nil}
	if es, err := engineSettings(&cfg, node.LinuxLayout, "/opt"); es != nil || err != nil || cfg.Upstream != "http://127.0.0.1:8000" {
		t.Fatalf("no engine: %v %v %+v", es, err, cfg)
	}

	cfg = node.Config{Engine: &node.EngineConfig{Tier: "big", CUDADevice: "GPU-abc"}}
	es, err := engineSettings(&cfg, winLayout, "/opt/agent")
	if err != nil {
		t.Fatal(err)
	}
	if es.Exe != filepath.Join("/opt/agent", `engine\llama-server.exe`) || es.Model != `C:\ProgramData\AIsAtHome\models\model.gguf` {
		t.Errorf("default paths: %q %q", es.Exe, es.Model)
	}
	big, _ := setup.TierByName("big")
	want := big.Engine(es.Exe, es.Model)
	if !slices.Equal(es.Args(), want.Args()) || !slices.Contains(es.Env(), "CUDA_VISIBLE_DEVICES=GPU-abc") {
		t.Errorf("engine %+v", es)
	}
	if cfg.Upstream != "http://127.0.0.1:8000" || len(cfg.Models) != 1 || cfg.Models[0].Name != "qwen3.8-27b" ||
		cfg.Models[0].Ctx != 196608 || cfg.Preset != "big: 1 x 196608 tokens, KV q4_0" {
		t.Errorf("config from the engine: %+v", cfg)
	}

	// Absolute paths are used as they are. They come from TempDir: "/x/ls" is not absolute on
	// Windows (it has no drive), so there it would rightly become "D:\x\ls".
	absExe, absModel := filepath.Join(t.TempDir(), "x", "ls"), filepath.Join(t.TempDir(), "m.gguf")
	cfg = node.Config{Preset: "mine", Engine: &node.EngineConfig{Tier: "standard", LlamaServer: absExe, Model: absModel, Port: 8123}}
	if es, err = engineSettings(&cfg, node.LinuxLayout, "/opt"); err != nil || es.Exe != absExe || es.Model != absModel ||
		cfg.Upstream != "http://127.0.0.1:8123" || cfg.Preset != "mine" {
		t.Errorf("configured paths and port: %+v %v %+v", es, err, cfg)
	}

	// A rooted path without a drive (`\x\ls` on Windows) is made absolute too: on every
	// platform the engine gets absolute paths only.
	cfg = node.Config{Engine: &node.EngineConfig{Tier: "standard", LlamaServer: filepath.FromSlash("/x/ls"), Model: filepath.FromSlash("/m.gguf")}}
	if es, err = engineSettings(&cfg, node.LinuxLayout, "/opt"); err != nil || !filepath.IsAbs(es.Exe) || !filepath.IsAbs(es.Model) {
		t.Errorf("rooted paths: %+v %v", es, err)
	}

	// Relative paths in node.json are the agent's working directory's: the engine runs in its
	// program's folder, so a relative path would be looked up there instead (found in review).
	cfg = node.Config{Engine: &node.EngineConfig{Tier: "standard", LlamaServer: filepath.Join("llama", "ls"), Model: "m.gguf"}}
	wd, _ := os.Getwd()
	if es, err = engineSettings(&cfg, node.LinuxLayout, "/opt"); err != nil || es.Exe != filepath.Join(wd, "llama", "ls") ||
		es.Model != filepath.Join(wd, "m.gguf") {
		t.Errorf("relative paths: %+v %v", es, err)
	}

	for name, c := range map[string]node.Config{
		"unknown tier":     {Engine: &node.EngineConfig{Tier: "huge", Model: "/m"}},
		"upstream too":     {Upstream: "http://x", Engine: &node.EngineConfig{Tier: "standard", Model: "/m"}},
		"no model (Linux)": {Engine: &node.EngineConfig{Tier: "standard"}},
		"bad port":         {Engine: &node.EngineConfig{Tier: "standard", Model: "/m", Port: 99999}},
	} {
		if _, err := engineSettings(&c, node.LinuxLayout, "/opt"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// engine.speculation: the drafter's flags on the big tier when the build is new enough and the
// pinned draft file is in place (by default beside the model); otherwise the agent refuses,
// and says why, instead of starting a different engine than node.json asks for.
func TestEngineSpeculation(t *testing.T) {
	build := 12342
	old := engineBuild
	engineBuild = func(string) int { return build }
	t.Cleanup(func() { engineBuild = old })
	card := setup.GPU{Index: 0, UUID: "GPU-3090", Name: "NVIDIA GeForce RTX 3090", TotalMiB: 24576, FreeMiB: 24126}
	var cardErr error
	var asked []string
	oldGPU := engineGPU
	engineGPU = func(device string) (setup.GPU, error) { asked = append(asked, device); return card, cardErr }
	t.Cleanup(func() { engineGPU = oldGPU })
	t.Setenv("CUDA_VISIBLE_DEVICES", "") // the machine's own value must not leak in
	os.Unsetenv("CUDA_VISIBLE_DEVICES")

	dir := t.TempDir()
	model, exe := filepath.Join(dir, "model.gguf"), filepath.Join(dir, "llama-server")
	mtp := setup.Drafters[setup.SpecMTP]
	sized := func(path string, n int64) {
		t.Helper()
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(n); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	sized(filepath.Join(dir, mtp.Model.File()), mtp.Model.Size)

	cfg := node.Config{Engine: &node.EngineConfig{Tier: "big", Model: model, Speculation: "mtp"}}
	es, err := engineSettings(&cfg, node.LinuxLayout, dir)
	if err != nil {
		t.Fatal(err)
	}
	args := es.Args()
	if i := slices.Index(args, "-md"); i < 0 || args[i+1] != filepath.Join(dir, mtp.Model.File()) ||
		!slices.Contains(args, "draft-mtp") || cfg.Preset != "big: 1 x 196608 tokens, KV q4_0, speculation mtp" {
		t.Errorf("mtp: %q, preset %q", args, cfg.Preset)
	}

	// DFlash2 runs with its own type, draft-dflash2 (llama.cpp b12377 on).
	df := setup.Drafters[setup.SpecDFlash2]
	dfFile := filepath.Join(t.TempDir(), df.Model.File())
	sized(dfFile, df.Model.Size)
	build = 12774
	cfg = node.Config{Engine: &node.EngineConfig{Tier: "big", Model: model, Speculation: "dflash2", DraftModel: dfFile}}
	if es, err = engineSettings(&cfg, node.LinuxLayout, dir); err != nil || !slices.Contains(es.Args(), "draft-dflash2") ||
		slices.Contains(es.Args(), "draft-dflash") {
		t.Errorf("dflash2: %q %v", es.Args(), err)
	}
	build = 12342

	// "off" is the plain command.
	cfg = node.Config{Engine: &node.EngineConfig{Tier: "big", Model: model, Speculation: "off"}}
	if es, err = engineSettings(&cfg, node.LinuxLayout, dir); err != nil || slices.Contains(es.Args(), "--spec-type") {
		t.Errorf("off: %q %v", es.Args(), err)
	}

	// A configured draft file is used; a wrong size (not the pinned file) is refused.
	other := filepath.Join(dir, "other.gguf")
	sized(other, mtp.Model.Size)
	cfg = node.Config{Engine: &node.EngineConfig{Tier: "big", Model: model, Speculation: "mtp", DraftModel: other}}
	if es, err = engineSettings(&cfg, node.LinuxLayout, dir); err != nil || !slices.Contains(es.Args(), other) {
		t.Errorf("configured draft: %v", err)
	}
	sized(other, 1000)
	cfg = node.Config{Engine: &node.EngineConfig{Tier: "big", Model: model, Speculation: "mtp", DraftModel: other}}
	if _, err = engineSettings(&cfg, node.LinuxLayout, dir); err == nil || !strings.Contains(err.Error(), "not the pinned file") {
		t.Errorf("wrong draft file: %v", err)
	}

	for name, c := range map[string]struct {
		ec    node.EngineConfig
		build int
		want  string
	}{
		// An explicit llama_server: on Windows the default one is the pinned release, whatever
		// engineBuild says (review 2026-11-14: these cases failed there).
		"dflash2, b12323 (no #31533)":        {node.EngineConfig{Tier: "big", Model: model, LlamaServer: exe, Speculation: "dflash2"}, 12323, "needs llama.cpp b12377"},
		"dflash2, b12342 (no draft-dflash2)": {node.EngineConfig{Tier: "big", Model: model, LlamaServer: exe, Speculation: "dflash2"}, 12342, "needs llama.cpp b12377"},
		"dflash2, build unknown":             {node.EngineConfig{Tier: "big", Model: model, LlamaServer: exe, Speculation: "dflash2"}, 0, "unknown llama.cpp build"},
		"dflash2, no draft file":             {node.EngineConfig{Tier: "big", Model: model, LlamaServer: exe, Speculation: "dflash2"}, 12774, "missing"},
		"standard tier":                      {node.EngineConfig{Tier: "standard", Model: model, LlamaServer: exe, Speculation: "mtp"}, 12342, "big tier"},
		"unknown mode":                       {node.EngineConfig{Tier: "big", Model: model, LlamaServer: exe, Speculation: "eagle3"}, 12342, "off, mtp or dflash2"},
	} {
		build = c.build
		ec := c.ec
		cfg := node.Config{Engine: &ec}
		if _, err := engineSettings(&cfg, node.LinuxLayout, dir); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}

	// The card must have the tier's free memory plus the drafter's (review 2026-11-15:
	// MinFree was never checked, so a node short of room started an engine that failed to
	// allocate). Exactly enough runs; one MiB less, or no reading of the card, is refused.
	build = 12342
	big, _ := setup.TierByName("big")
	asked = nil
	card.FreeMiB = big.MinFree(mtp)
	cfg = node.Config{Engine: &node.EngineConfig{Tier: "big", Model: model, Speculation: "mtp", CUDADevice: "GPU-3090"}}
	if _, err = engineSettings(&cfg, node.LinuxLayout, dir); err != nil || !slices.Equal(asked, []string{"GPU-3090"}) {
		t.Errorf("exactly enough free memory: %v (asked %q)", err, asked)
	}
	card.FreeMiB = big.MinFree(mtp) - 1
	cfg = node.Config{Engine: &node.EngineConfig{Tier: "big", Model: model, Speculation: "mtp"}}
	if _, err = engineSettings(&cfg, node.LinuxLayout, dir); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("has %d MiB free", card.FreeMiB)) ||
		!strings.Contains(err.Error(), "set speculation off") {
		t.Errorf("too little free memory: %v", err)
	}
	card.FreeMiB, cardErr = 24126, setup.ErrNoSMI
	cfg = node.Config{Engine: &node.EngineConfig{Tier: "big", Model: model, Speculation: "mtp"}}
	if _, err = engineSettings(&cfg, node.LinuxLayout, dir); err == nil || !strings.Contains(err.Error(), "cannot read the GPU's free memory") {
		t.Errorf("no nvidia-smi: %v", err)
	}
	// The card the engine will use (review 2026-11-15: the check took the largest card
	// whatever CUDA_VISIBLE_DEVICES said): cuda_device, else the first visible device, else the
	// largest (no device named). An empty list leaves the engine no GPU.
	card.FreeMiB, cardErr = 24126, nil
	for _, c := range []struct {
		env    string // "-": unset
		device string
		want   []string
	}{
		{"-", "", []string{""}},
		{" GPU-b , GPU-a", "", []string{"GPU-b"}},
		{"1,0", "", []string{"1"}},
		{"GPU-b", "GPU-3090", []string{"GPU-3090"}},
	} {
		os.Unsetenv("CUDA_VISIBLE_DEVICES")
		if c.env != "-" {
			os.Setenv("CUDA_VISIBLE_DEVICES", c.env)
		}
		asked = nil
		cfg = node.Config{Engine: &node.EngineConfig{Tier: "big", Model: model, Speculation: "mtp", CUDADevice: c.device}}
		if _, err = engineSettings(&cfg, node.LinuxLayout, dir); err != nil || !slices.Equal(asked, c.want) {
			t.Errorf("CUDA_VISIBLE_DEVICES %q, cuda_device %q: asked %q, want %q (%v)", c.env, c.device, asked, c.want, err)
		}
	}
	os.Setenv("CUDA_VISIBLE_DEVICES", "")
	asked = nil
	cfg = node.Config{Engine: &node.EngineConfig{Tier: "big", Model: model, Speculation: "mtp"}}
	if _, err = engineSettings(&cfg, node.LinuxLayout, dir); err == nil || !strings.Contains(err.Error(), "CUDA_VISIBLE_DEVICES") || len(asked) != 0 {
		t.Errorf("no visible GPU: %v (asked %q)", err, asked)
	}
	os.Unsetenv("CUDA_VISIBLE_DEVICES")

	// Off never asks for the card.
	asked = nil
	cfg = node.Config{Engine: &node.EngineConfig{Tier: "big", Model: model, Speculation: "off"}}
	if _, err = engineSettings(&cfg, node.LinuxLayout, dir); err != nil || len(asked) != 0 {
		t.Errorf("off: %v (asked %q)", err, asked)
	}
}

// The card the engine runs on: cuda_device's (by UUID or index), else the largest, on a tie the
// one with more free memory.
func TestPickGPU(t *testing.T) {
	gpus := []setup.GPU{
		{Index: 0, UUID: "GPU-a", TotalMiB: 16376, FreeMiB: 16000},
		{Index: 1, UUID: "GPU-b", TotalMiB: 24576, FreeMiB: 20000},
		{Index: 2, UUID: "GPU-c", TotalMiB: 24576, FreeMiB: 23000},
	}
	for device, want := range map[string]string{"": "GPU-c", "GPU-a": "GPU-a", "1": "GPU-b"} {
		if g, err := pickGPU(gpus, device); err != nil || g.UUID != want {
			t.Errorf("%q: %s %v, want %s", device, g.UUID, err, want)
		}
	}
	if _, err := pickGPU(gpus, "GPU-x"); err == nil || !strings.Contains(err.Error(), "no GPU") {
		t.Errorf("unknown device: %v", err)
	}
	if _, err := pickGPU(nil, ""); err == nil {
		t.Error("no GPU: no error")
	}
}

// CUDA_VISIBLE_DEVICES: its first entry is the engine's card; an empty list, or a first entry
// CUDA rejects (-1), leaves no GPU. A UUID may be shortened to a unique prefix, as CUDA allows.
func TestVisibleDevice(t *testing.T) {
	for env, want := range map[string]string{"0,1": "0", " GPU-b , GPU-a": "GPU-b", "2": "2", "": "", " ": "", "-1": "", "-1,0": ""} {
		if got := visibleDevice(env); got != want {
			t.Errorf("%q: %q, want %q", env, got, want)
		}
	}
	gpus := []setup.GPU{{Index: 0, UUID: "GPU-8932f937-d72c"}, {Index: 1, UUID: "GPU-89ab0000-0000"}}
	if g, err := pickGPU(gpus, "GPU-8932"); err != nil || g.Index != 0 {
		t.Errorf("unique prefix: %v %v", g, err)
	}
	if _, err := pickGPU(gpus, "GPU-89"); err == nil {
		t.Error("ambiguous prefix: no error")
	}
}

// The build comes from a Linux bundle's BUILD-INFO first (its llama-server says "build 1": a
// shallow clone), else from --version; a build number below 1000 is unknown.
func TestEngineBuild(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "bin", "llama-server")
	os.MkdirAll(filepath.Dir(exe), 0o755)
	if n := engineBuild(exe); n != 0 {
		t.Errorf("no program, no BUILD-INFO: %d", n)
	}
	os.WriteFile(filepath.Join(dir, "BUILD-INFO"), []byte("llama_cpp_tag=b12323\nllama_cpp_commit=93cf736a8d1d46aa922e27eb64aa712bcd5ebc30\n"), 0o644)
	if n := engineBuild(exe); n != 12323 {
		t.Errorf("BUILD-INFO one folder up: %d", n)
	}
}

// syncBuffer is a log writer the test may read while the agent writes.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// The agent with an engine in node.json starts it with the tier's command, sends its output
// to the engine log, and stops it when the agent stops.
func TestRunStartsAndStopsEngine(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "fake")
	os.Mkdir(fake, 0o700)
	t.Setenv("FAKE_LLAMA_SERVER", fake)
	t.Setenv("AISATHOME_UI_PORT", "off")
	exe, _ := os.Executable()
	port := freePort(t)
	model := filepath.Join(dir, "model.gguf")
	cfgPath := writeConfig(t, fmt.Sprintf(`{"node_id":"n1","gateway_url":"ws://127.0.0.1:1/v1/node/connect","token":"t","token_gateway":"ws://127.0.0.1:1/v1/node/connect",
		"engine":{"tier":"standard","llama_server":%q,"model":%q,"port":%d}}`, exe, model, port))
	engineLog := filepath.Join(dir, "logs", "engine.log")

	ctx, cancel := context.WithCancel(context.Background())
	var logw syncBuffer
	code := make(chan int, 1)
	go func() { code <- run(ctx, cfgPath, node.LinuxLayout, &logw, engineLog) }()

	deadline := time.Now().Add(15 * time.Second)
	var pid int
	for pid == 0 && time.Now().Before(deadline) {
		b, _ := os.ReadFile(filepath.Join(fake, "pid"))
		pid, _ = strconv.Atoi(string(b))
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		cancel()
		t.Fatalf("the engine did not start; agent log:\n%s", logw.String())
	}
	b, _ := os.ReadFile(filepath.Join(fake, "args"))
	tier, _ := setup.TierByName("standard")
	want := tier.Engine(exe, model)
	want.Port = port
	if got := strings.Split(string(b), "\n"); !slices.Equal(got, want.Args()) {
		t.Errorf("engine arguments\n got %q\nwant %q", got, want.Args())
	}
	// The agent finds it healthy at its next health check, 5 s on (it then tries the gateway,
	// which is not there).
	for !strings.Contains(logw.String(), "engine healthy") && !strings.Contains(logw.String(), "disconnected from gateway") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case c := <-code:
		if c != 0 {
			t.Errorf("exit code %d; log:\n%s", c, logw.String())
		}
	case <-testkit.After(30 * time.Second):
		t.Fatal("the agent did not stop")
	}
	// run returns only after the engine is gone.
	if p, err := os.FindProcess(pid); err == nil && processAlive(p) {
		t.Error("the engine outlived the agent")
	}
	if lb, _ := os.ReadFile(engineLog); !strings.Contains(string(lb), "fake llama-server: GGML_NO_BACKTRACE=1") {
		t.Errorf("engine log: %q", lb)
	}
	if !strings.Contains(logw.String(), "running the engine") {
		t.Errorf("agent log:\n%s", logw.String())
	}
}

// processAlive reports whether p still runs (Unix; on Windows FindProcess already fails for a
// process that is gone, and Signal(0) is not supported).
func processAlive(p *os.Process) bool { return p.Signal(syscall.Signal(0)) == nil }
