// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/node/setup"
)

// TestLlamaServerSandboxed runs a real llama-server as the BOINC pilot does: the standard tier's
// command with a small context, an API key file, and LlamaSandbox (no_new_privs, Landlock where the
// kernel has it). It loads the model, answers a chat with the key and refuses /slots without it.
// With a GPU named in CUDA_VISIBLE_DEVICES (the GPU check before an app version ships), the card
// must be listed in the sandbox and the serving engine itself must hold at least half the model's
// size in GPU memory (nvidia-smi), so a CPU fallback fails it. It needs AISATHOME_LLAMA_SERVER and
// AISATHOME_SMOKE_MODEL, and AISATHOME_LLAMA_LIB for a bundle's lib/ folder; otherwise it is skipped.
// AISATHOME_VULKAN_DEVICE (a name of --list-devices, "Vulkan0") is the same check for a Vulkan engine,
// in its sandbox (ForVulkan): the device must be listed there, and the engine serves with --device. Without
// an AMD card, Mesa's software driver stands in: VK_ICD_FILENAMES=.../lvp_icd.x86_64.json
// GGML_VK_VISIBLE_DEVICES=0.
func TestLlamaServerSandboxed(t *testing.T) {
	exe, model := os.Getenv("AISATHOME_LLAMA_SERVER"), os.Getenv("AISATHOME_SMOKE_MODEL")
	if exe == "" || model == "" {
		t.Skip("AISATHOME_LLAMA_SERVER and AISATHOME_SMOKE_MODEL not set")
	}
	// llama-server reads LLAMA_ARG_* as arguments (LLAMA_ARG_DEVICE=none would keep it off the
	// GPU): none from the caller's environment.
	for _, kv := range os.Environ() {
		if k, v, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "LLAMA_ARG_") {
			os.Unsetenv(k)
			t.Cleanup(func() { os.Setenv(k, v) })
		}
	}
	lib := os.Getenv("AISATHOME_LLAMA_LIB")
	dir := t.TempDir()
	key := "sandbox-test-key"
	keyFile := filepath.Join(dir, "engine.key")
	os.WriteFile(keyFile, []byte(key+"\n"), 0o600)
	scratch := filepath.Join(dir, "engine-tmp")
	os.Mkdir(scratch, 0o700)

	e := setup.Tiers[0].Engine(exe, model)
	e.Port, e.CtxPerSlot, e.CacheRAMMiB, e.APIKeyFile = freePort(t), 4096, 0, keyFile
	cmd := Command{Path: exe, Args: e.Args(), Env: append(e.Env(), "TMPDIR="+scratch), Dir: filepath.Dir(exe),
		Sandbox: LlamaSandbox(exe, lib, []string{model, keyFile}, scratch, e.Port)}
	if lib != "" {
		cmd.Env = append(cmd.Env, "LD_LIBRARY_PATH="+lib)
	}
	device := "CUDA0"
	vulkan := os.Getenv("AISATHOME_VULKAN_DEVICE")
	if vulkan != "" {
		device, e.Device = vulkan, vulkan
		cmd.Args = e.Args()
		cmd.Sandbox = cmd.Sandbox.ForVulkan()
		cmd.Env = append(cmd.Env, "MESA_SHADER_CACHE_DIR="+scratch)
	}
	// With a GPU named, the driver works in the sandbox: the engine lists the card.
	if gpu := os.Getenv("CUDA_VISIBLE_DEVICES"); gpu != "" || vulkan != "" {
		lc := cmd
		lc.Args = []string{"--list-devices"}
		w := &lockedWriter{}
		p, err := start(lc, w)
		if err != nil {
			t.Fatal(err)
		}
		if !p.wait(time.Minute) {
			p.stop(time.Second)
		}
		w.mu.Lock()
		listed := w.b.String()
		w.mu.Unlock()
		if !strings.Contains(listed, device+":") {
			t.Fatalf("no %s listed in the sandbox (CUDA_VISIBLE_DEVICES=%s):\n%s", device, gpu, listed)
		}
		t.Logf("in the sandbox: %s", strings.TrimSpace(listed[strings.Index(listed, device+":"):]))
	}
	var logs lockedBuffer
	out := &lockedWriter{}
	s := New(cmd, Options{Output: out, Log: newTextLogger(&logs)})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	defer func() {
		cancel()
		<-done
		if t.Failed() || testing.Verbose() {
			out.mu.Lock()
			t.Logf("llama-server's output:\n%s", out.b.String())
			out.mu.Unlock()
		}
	}()
	base := e.Upstream()
	deadline := time.Now().Add(3 * time.Minute)
	for {
		if st := s.Status(); st.State == StateRestarting {
			t.Fatalf("llama-server ended in its sandbox: %s", st.LastExit)
		}
		if resp, err := http.Get(base + "/health"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("llama-server not healthy after 3 minutes in its sandbox")
		}
		time.Sleep(200 * time.Millisecond)
	}
	status, _ := os.ReadFile("/proc/" + strconv.Itoa(s.Status().PID) + "/status")
	if !strings.Contains(string(status), "NoNewPrivs:\t1") {
		t.Error("llama-server runs without no_new_privs")
	}
	if os.Getenv("CUDA_VISIBLE_DEVICES") != "" && vulkan == "" {
		fi, _ := os.Stat(model)
		used, err := gpuMiB(s.Status().PID)
		if err != nil {
			t.Fatalf("GPU memory of the engine: %v", err)
		}
		if want := int(fi.Size() >> 21); used < want { // half the model, in MiB
			t.Errorf("the serving engine holds %d MiB on the GPU, want at least %d: it runs on the CPU", used, want)
		}
		t.Logf("the serving engine holds %d MiB on the GPU", used)
	}
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/chat/completions",
		strings.NewReader(`{"messages":[{"role":"user","content":"Name three rivers."}],"max_tokens":16,"temperature":0}`))
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"completion_tokens"`) {
		t.Errorf("chat with the key: %d %.300s", resp.StatusCode, b)
	}
	if resp, err := http.Get(base + "/slots"); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("/slots without the key: %v %v", resp, err)
	} else {
		resp.Body.Close()
	}
	out.mu.Lock()
	o := out.b.String()
	out.mu.Unlock()
	if strings.Contains(o, "ermission denied") {
		t.Errorf("llama-server was denied something in its sandbox:\n%s", o)
	}
	t.Logf("%s", strings.TrimSpace(logs.String()))
	if abi, _ := landlockABI(); abi > 0 && !strings.Contains(logs.String(), fmt.Sprintf("Landlock ABI %d", abi)) {
		t.Errorf("the kernel has Landlock ABI %d, but the engine's sandbox did not apply it", abi)
	}
}

// gpuMiB is the GPU memory process pid holds, by nvidia-smi.
func gpuMiB(pid int) (int, error) {
	out, err := exec.Command("nvidia-smi", "--query-compute-apps=pid,used_memory", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return 0, fmt.Errorf("nvidia-smi: %w", err)
	}
	total := 0
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		p, m, _ := strings.Cut(l, ",")
		if strings.TrimSpace(p) == strconv.Itoa(pid) {
			n, _ := strconv.Atoi(strings.TrimSpace(m))
			total += n
		}
	}
	return total, nil
}
