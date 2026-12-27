// SPDX-License-Identifier: Apache-2.0
package setup

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The command from the tier: install.sh's flags (drift_test.go compares them on Linux), here
// the parts that come from the tier and the node's model entry, on every platform.
func TestEngineFromTier(t *testing.T) {
	tr, _ := TierByName("standard")
	e := tr.Engine(`C:\Program Files\AIsAtHome\llama-server.exe`, `C:\ProgramData\AIsAtHome\models\model.gguf`)
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	args := e.Args()
	for _, want := range [][]string{
		{"-m", `C:\ProgramData\AIsAtHome\models\model.gguf`}, {"--alias", "qwen3.8-27b-q3"},
		{"--host", "127.0.0.1"}, {"--port", "8000"}, {"--kv-unified-per-slot", "81920"},
		{"-ctk", "q4_0"}, {"-ctv", "q4_0"}, {"-np", "1"},
		{"--reasoning-budget", "8192"}, {"--reasoning-budget-message", "(Thinking budget reached; answering now.)"},
		{"--cache-ram", strconv.Itoa(CacheRAMFor(SystemRAMMiB()))},
	} {
		i := slices.Index(args, want[0])
		if i < 0 || i+1 >= len(args) || args[i+1] != want[1] {
			t.Errorf("%s: want %q in %q", want[0], want[1], args)
		}
	}
	if e.Upstream() != "http://127.0.0.1:8000" {
		t.Errorf("upstream %q", e.Upstream())
	}
	m := e.ModelInfo()
	if m.Name != "qwen3.8-27b-q3" || m.Slots != 1 || m.Ctx != 81920 || !slices.Equal(m.Roles, []string{"deep", "agent"}) {
		t.Errorf("model entry %+v", m)
	}
	if p := e.Preset("standard"); p != "standard: 1 x 81920 tokens, KV q4_0" {
		t.Errorf("preset %q", p)
	}
	if env := e.Env(); !slices.Equal(env, []string{"GGML_NO_BACKTRACE=1"}) {
		t.Errorf("env %q", env)
	}
	e.CUDADevice = "GPU-1234"
	if env := e.Env(); !slices.Contains(env, "CUDA_VISIBLE_DEVICES=GPU-1234") {
		t.Errorf("pinned env %q", env)
	}
	big, _ := TierByName("big")
	if b := big.Engine("x", "y"); b.CtxPerSlot != 196608 || b.Alias != "qwen3.8-27b" {
		t.Errorf("big tier engine %+v", b)
	}
}

// The pilot's key file goes last, as --api-key-file; without one the command is the installer's.
func TestEngineAPIKeyFile(t *testing.T) {
	tier, _ := TierByName("standard")
	e := tier.Engine("/x/llama-server", "/m.gguf")
	plain := e.Args()
	if slices.Contains(plain, "--api-key-file") {
		t.Errorf("an API key without a key file: %q", plain)
	}
	e.APIKeyFile = "/slot/engine.key"
	if got := e.Args(); !slices.Equal(got, append(plain, "--api-key-file", "/slot/engine.key")) {
		t.Errorf("args %q", got)
	}
}

func TestEngineValidate(t *testing.T) {
	tr, _ := TierByName("big")
	for name, change := range map[string]func(*EngineSettings){
		"no program": func(e *EngineSettings) { e.Exe = "" },
		"no model":   func(e *EngineSettings) { e.Model = "" },
		"alias":      func(e *EngineSettings) { e.Alias = "a b" },
		"port":       func(e *EngineSettings) { e.Port = 70000 },
		"slots":      func(e *EngineSettings) { e.Slots = 0 },
		"ctx":        func(e *EngineSettings) { e.CtxPerSlot = 0 },
		"kv":         func(e *EngineSettings) { e.KV = "q5_1" },
		"budget":     func(e *EngineSettings) { e.ReasoningBudget = -2 },
		"cache":      func(e *EngineSettings) { e.CacheRAMMiB = -1 },
	} {
		e := tr.Engine("llama-server", "model.gguf")
		change(&e)
		if err := e.Validate(); err == nil {
			t.Errorf("%s: accepted %+v", name, e)
		}
	}
	e := tr.Engine("llama-server", "model.gguf")
	e.ReasoningBudget, e.CacheRAMMiB = -1, 0 // unlimited thinking, no RAM cache: allowed
	if err := e.Validate(); err != nil {
		t.Error(err)
	}
	if !strings.Contains(strings.Join(e.Args(), " "), "--reasoning-budget -1") {
		t.Errorf("unlimited budget not passed: %q", e.Args())
	}
}

// The engine's port must be free before it starts: a program already on it would get the
// node's requests (its /health may answer too).
func TestCheckPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	e := Tiers[0].Engine("llama-server", "m.gguf")
	e.Port = port
	if err := e.CheckPort(); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("port %d", port)) {
		t.Fatalf("taken port: %v", err)
	}
	ln.Close()
	if err := e.CheckPort(); err != nil {
		t.Fatalf("free port: %v", err)
	}
}

// The prompt cache: half the machine's RAM, at most 16384 MiB; 2048 when the RAM is unknown.
func TestCacheRAMFor(t *testing.T) {
	for _, c := range []struct{ total, want int }{
		{0, 2048}, {-1, 2048}, {4096, 2048}, {8192, 4096}, {16384, 8192}, {24576, 12288},
		{32104, 16052}, {32768, 16384}, {65536, 16384}, {131072, 16384},
	} {
		if got := CacheRAMFor(c.total); got != c.want {
			t.Errorf("CacheRAMFor(%d) = %d, want %d", c.total, got, c.want)
		}
	}
}

func TestMemTotalMiB(t *testing.T) {
	for in, want := range map[string]int{
		"MemTotal:       32874352 kB\nMemFree:         1234 kB\n": 32103,
		"MemFree: 1 kB\nMemTotal: 134217728 kB\n":                 131072,
		"MemFree: 1 kB\n": 0, "": 0, "MemTotal: x kB\n": 0,
	} {
		if got := memTotalMiB(in); got != want {
			t.Errorf("memTotalMiB(%q) = %d, want %d", in, got, want)
		}
	}
	if runtime.GOOS == "linux" && SystemRAMMiB() <= 0 {
		t.Error("SystemRAMMiB: no RAM size on Linux")
	}
}

// With a socket (the BOINC pilot on Windows) llama-server's --host is the socket's path, the
// agent's base URL is SocketUpstream, and the engine's client reaches the socket whatever host a
// request names. CheckPort refuses a socket something answers on and removes a stale one.
func TestEngineSocket(t *testing.T) {
	tr, _ := TierByName("standard")
	dir, err := os.MkdirTemp("", "sock") // short: a socket path has at most 107 bytes
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	e := tr.Engine("llama-server", "m.gguf")
	e.Port, e.Socket = 1, filepath.Join(dir, "engine.sock")
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	args := e.Args()
	if i := slices.Index(args, "--host"); i < 0 || args[i+1] != e.Socket {
		t.Errorf("args %q: want --host %s", args, e.Socket)
	}
	if e.Upstream() != SocketUpstream {
		t.Errorf("upstream %s", e.Upstream())
	}
	for _, bad := range []string{filepath.Join(dir, "engine"), "/" + strings.Repeat("x", 110) + ".sock", filepath.Join(dir, "a,b.sock")} {
		b := e
		b.Socket = bad
		if b.Validate() == nil {
			t.Errorf("socket %q accepted", bad)
		}
	}
	// A dial error does not name the socket's path.
	if _, err := e.Client().Get(e.Upstream() + "/health"); err == nil || strings.Contains(err.Error(), dir) {
		t.Errorf("dial error %v: want one without the path", err)
	}
	// A stale file is removed; then a server on the socket answers through Client, and CheckPort
	// refuses it.
	os.WriteFile(e.Socket, nil, 0o600)
	if err := e.CheckPort(); err != nil {
		t.Fatalf("stale socket: %v", err)
	}
	if _, err := os.Stat(e.Socket); err == nil {
		t.Fatal("the stale socket file is still there")
	}
	l, err := net.Listen("unix", e.Socket)
	if err != nil {
		t.Skipf("no Unix sockets here: %v", err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.URL.Path) })}
	go srv.Serve(l)
	defer srv.Close()
	resp, err := e.Client().Get(e.Upstream() + "/health")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "/health" {
		t.Errorf("answer %q", b)
	}
	if e.CheckPort() == nil {
		t.Error("CheckPort accepted a socket in use")
	}
	if tcp := (EngineSettings{Host: "127.0.0.1", Port: 1}); tcp.Transport() != nil || tcp.Client() != http.DefaultClient {
		t.Error("a TCP engine does not use the default transport")
	}
}

// The default family's commands, written out in full: the families must not change a flag, the
// model name or the roles of either Qwen tier.
func TestQwenEngineUnchanged(t *testing.T) {
	cache := strconv.Itoa(CacheRAMFor(SystemRAMMiB()))
	for _, c := range []struct{ tier, alias, ctx string }{
		{"standard", "qwen3.8-27b-q3", "81920"},
		{"big", "qwen3.8-27b", "196608"},
	} {
		tr, ok := TierByName(c.tier)
		if !ok {
			t.Fatalf("no %s tier", c.tier)
		}
		e := tr.Engine("/opt/llama-server", "/m/model.gguf")
		want := []string{
			"-m", "/m/model.gguf", "--alias", c.alias,
			"--host", "127.0.0.1", "--port", "8000", "-ngl", "all", "-fa", "on",
			"-np", "1", "--kv-unified-per-slot", c.ctx,
			"--reasoning-budget", "8192",
			"--reasoning-budget-message", "(Thinking budget reached; answering now.)", "--no-reasoning-preserve",
			"-ctk", "q4_0", "-ctv", "q4_0", "--cache-prompt", "--cache-ram", cache, "--metrics",
		}
		if got := e.Args(); !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", c.tier, got, want)
		}
		m := e.ModelInfo()
		if m.Name != c.alias || !slices.Equal(m.Roles, []string{"deep", "agent"}) || strconv.Itoa(m.Ctx) != c.ctx || m.Slots != 1 {
			t.Errorf("%s: model entry %+v", c.tier, m)
		}
		if p := e.Preset(c.tier); p != c.tier+": 1 x "+c.ctx+" tokens, KV q4_0" {
			t.Errorf("%s: preset %q", c.tier, p)
		}
	}
}

// A Muse tier: its own model name, KV q8_0, the agent-muse role only; muse-big always drafts with
// its DFlash file, beside the model by default.
func TestMuseEngine(t *testing.T) {
	big, _ := TierByNameIn(FamilyMuse, "muse-big")
	e := big.Engine("/opt/llama-server", filepath.FromSlash("/m/model.gguf"))
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	args := e.Args()
	draft := filepath.Join(filepath.FromSlash("/m"), "dflash-Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf")
	for _, want := range [][]string{
		{"--alias", "muse-glimmer-1.5-30b"}, {"--kv-unified-per-slot", "196608"}, {"-ctk", "q8_0"}, {"-ctv", "q8_0"},
		{"--spec-type", "draft-dflash"}, {"-md", draft}, {"--spec-draft-n-max", "7"}, {"-fa", "on"},
	} {
		i := slices.Index(args, want[0])
		if i < 0 || i+1 >= len(args) || args[i+1] != want[1] {
			t.Errorf("%s: want %q in %q", want[0], want[1], args)
		}
	}
	if m := e.ModelInfo(); m.Name != "muse-glimmer-1.5-30b" || !slices.Equal(m.Roles, []string{"agent-muse"}) || m.Ctx != 196608 {
		t.Errorf("model entry %+v", m)
	}
	if p := e.Preset("muse-big"); p != "muse-big: 1 x 196608 tokens, KV q8_0, speculation dflash" {
		t.Errorf("preset %q", p)
	}
	for _, name := range []string{"muse-std", "muse-small"} {
		tr, _ := TierByNameIn(FamilyMuse, name)
		e := tr.Engine("x", "y")
		if slices.Contains(e.Args(), "--spec-type") || e.KV != "q8_0" || !slices.Equal(e.ModelInfo().Roles, []string{"agent-muse"}) {
			t.Errorf("%s: %q", name, e.Args())
		}
	}
}
