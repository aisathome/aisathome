// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
)

func vkList(lines ...string) []byte {
	return []byte("Available devices:\n  " + strings.Join(lines, "\n  ") + "\n")
}

// With Vulkan the card is an AMD graphics card, wherever it is in the list: never the
// integrated graphics, which report a share of the machine's RAM as their memory.
func TestParseDevicesVulkan(t *testing.T) {
	const (
		igpu  = "Vulkan0: AMD Radeon(TM) Graphics (37138 MiB, 36000 MiB free)"
		xt    = "Vulkan1: AMD Radeon RX 9070 XT (16304 MiB, 15600 MiB free)"
		xtx   = "Vulkan0: AMD Radeon RX 7900 XTX (RADV NAVI31) (24560 MiB, 24000 MiB free)"
		nv    = "Vulkan0: NVIDIA GeForce RTX 4090 (24564 MiB, 23000 MiB free)"
		r9700 = "Vulkan2: AMD Radeon AI PRO R9700 (RADV GFX1201) (32624 MiB, 32000 MiB free)"
	)
	for name, c := range map[string]struct {
		out  []byte
		want Device
	}{
		"beside integrated graphics": {vkList(igpu, xt), Device{Name: "Vulkan1", Desc: "AMD Radeon RX 9070 XT", TotalMiB: 16304, FreeMiB: 15600}},
		"Mesa's name":                {vkList(xtx), Device{Name: "Vulkan0", Desc: "AMD Radeon RX 7900 XTX (RADV NAVI31)", TotalMiB: 24560, FreeMiB: 24000}},
		"beside an NVIDIA card":      {vkList(nv, xt), Device{Name: "Vulkan1", Desc: "AMD Radeon RX 9070 XT", TotalMiB: 16304, FreeMiB: 15600}},
		"workstation card":           {vkList(igpu, r9700), Device{Name: "Vulkan2", Desc: "AMD Radeon AI PRO R9700 (RADV GFX1201)", TotalMiB: 32624, FreeMiB: 32000}},
	} {
		if d, err := parseDevices(c.out, setup.Vulkan); err != nil || d != c.want {
			t.Errorf("%s: %+v %v, want %+v", name, d, err, c.want)
		}
	}
	for _, integrated := range []string{"AMD Radeon(TM) Graphics", "AMD Radeon(TM) 610M", "AMD Radeon 780M Graphics (RADV PHOENIX)",
		"AMD Radeon(TM) RX Vega 11 Graphics", "AMD Radeon Graphics (RADV RAPHAEL_MENDOCINO)", "Intel(R) UHD Graphics 770", "NVIDIA GeForce RTX 4090"} {
		_, err := parseDevices(vkList("Vulkan0: "+integrated+" (37138 MiB, 36000 MiB free)"), setup.Vulkan)
		if !errors.Is(err, errNoGPU) || !strings.Contains(err.Error(), integrated) {
			t.Errorf("%s: %v, want no GPU, naming it", integrated, err)
		}
	}
	// Identical cards: the one at the number that the client assigned, which may count integrated
	// graphics too (1 and 2 for two cards). Different ones are refused.
	const (
		pro0 = "Vulkan0: AMD Radeon Pro VII (RADV VEGA20) (16368 MiB, 16300 MiB free)"
		pro1 = "Vulkan2: AMD Radeon Pro VII (RADV VEGA20) (16368 MiB, 15900 MiB free)"
	)
	for assigned, want := range map[string]string{"0": "Vulkan0", "1": "Vulkan2", "2": "Vulkan0", "-1": "", "": ""} {
		t.Setenv("CUDA_VISIBLE_DEVICES", assigned)
		d, err := parseDevices(vkList(pro0, strings.Replace(igpu, "Vulkan0", "Vulkan1", 1), pro1), setup.Vulkan)
		if d.Name != want || (err == nil) != (want != "") || errors.Is(err, errNoGPU) {
			t.Errorf("identical cards, assigned %q: %+v %v, want %q", assigned, d, err, want)
		}
	}
	t.Setenv("CUDA_VISIBLE_DEVICES", "0")
	if _, err := parseDevices(vkList(xt, r9700), setup.Vulkan); err == nil || errors.Is(err, errNoGPU) || !strings.Contains(err.Error(), "2 AMD graphics cards that are not the same") {
		t.Errorf("different cards: %v", err)
	}
	if _, err := parseDevices([]byte("Available devices:\n"), setup.Vulkan); !errors.Is(err, errNoGPU) || strings.Contains(err.Error(), "NVIDIA") {
		t.Errorf("none: %v", err)
	}
}

// A bundle whose BUILD-INFO says vulkan: the engine's command names the card, and its sandbox has no
// NVIDIA device files. Without the field everything is as before (no --device).
func TestPilotBackend(t *testing.T) {
	card := Device{Name: "Vulkan1", Desc: "AMD Radeon RX 9070 XT", TotalMiB: 16304, FreeMiB: 15600}
	for _, c := range []struct{ name, b, inSandbox string }{
		{"no backend", "", ""},
		{"vulkan", "vulkan", "Vulkan1"},
		// The sandbox hides an NVIDIA card, listed first outside it: the AMD card's number changes.
		{"vulkan, another number in the sandbox", "vulkan", "Vulkan0"},
	} {
		b := c.b
		t.Run(c.name, func(t *testing.T) {
			if c.inSandbox == "Vulkan0" && runtime.GOOS != "linux" && runtime.GOOS != "windows" {
				t.Skip("the sandbox is Linux's and Windows'")
			}
			r := newRig(t)
			if b != "" {
				r.dev = card
				r.d.Devices = func(_ context.Context, cmd engine.Command) (Device, error) {
					d := card
					if cmd.Sandbox != nil {
						d.Name = c.inSandbox
					}
					return d, nil
				}
				os.WriteFile(filepath.Join(filepath.Dir(r.o.LlamaServer), "BUILD-INFO"), []byte("backend="+b+"\n"), 0o644)
			}
			r.o.Tier = "standard"
			var mu sync.Mutex
			var got engine.Command
			newEngine := r.d.NewEngine
			r.d.NewEngine = func(cmd engine.Command, s setup.EngineSettings, out io.Writer, onExit func(error, time.Duration)) Engine {
				mu.Lock()
				got = cmd
				mu.Unlock()
				return newEngine(cmd, s, out, onExit)
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := r.run(ctx)
			select {
			case <-r.gw.ready:
			case <-testkit.After(15 * time.Second):
				t.Errorf("the pilot never connected:\n%s", r.logs())
			}
			cancel()
			wait(t, done, 15*time.Second)
			mu.Lock()
			defer mu.Unlock()
			i := slices.Index(got.Args, "--device")
			if b == "" {
				if i >= 0 {
					t.Errorf("--device with CUDA: %q", got.Args)
				}
				return
			}
			if i < 0 || got.Args[i+1] != c.inSandbox {
				t.Errorf("args %q, want --device %s", got.Args, c.inSandbox)
			}
			if !slices.ContainsFunc(got.Env, func(e string) bool { return strings.HasPrefix(e, "MESA_SHADER_CACHE_DIR=") }) {
				t.Errorf("env %q", got.Env)
			}
			for _, d := range got.Sandbox.Devices {
				if strings.HasPrefix(d, "/dev/nvidia") {
					t.Errorf("the sandbox opens %s", d)
				}
			}
		})
	}
}

// A sandbox that hides one of two identical cards ends the pilot: the assigned number could then mean the
// card of another task.
func TestPilotSandboxHidesACard(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("the sandbox is Linux's and Windows'")
	}
	r := newRig(t)
	os.WriteFile(filepath.Join(filepath.Dir(r.o.LlamaServer), "BUILD-INFO"), []byte("backend=vulkan\n"), 0o644)
	r.o.Tier = "standard"
	r.d.Devices = func(_ context.Context, cmd engine.Command) (Device, error) {
		d := Device{Name: "Vulkan1", Desc: "AMD Radeon Pro VII", TotalMiB: 16368, FreeMiB: 16300, Cards: 2}
		if cmd.Sandbox != nil {
			d.Name, d.Cards = "Vulkan0", 0
		}
		return d, nil
	}
	refused(t, r, ReasonSandbox, "another number of identical AMD cards (1) than outside it (2)")
}

// Each of several identical cards passes the speed test for itself; a machine's one card keeps its key.
func TestSpeedKeyPerCard(t *testing.T) {
	one := Device{Name: "Vulkan0", Desc: "AMD Radeon Pro VII", TotalMiB: 16368}
	a, b := one, one
	a.Cards, b.Cards, b.Card, b.Name = 2, 2, 1, "Vulkan1"
	if speedKey(a, "standard", "e") == speedKey(b, "standard", "e") {
		t.Error("two cards share a key")
	}
	// Another GPU before them is gone: the second card now has the first one's old name.
	moved := b
	a.Name, b.Name, moved.Name = "Vulkan1", "Vulkan2", "Vulkan1"
	if k := speedKey(moved, "standard", "e"); k != speedKey(b, "standard", "e") || k == speedKey(a, "standard", "e") {
		t.Errorf("a card's key follows Vulkan's number: %q", k)
	}
	if k := speedKey(one, "standard", "e"); k != "AMD Radeon Pro VII|16368|standard|e" {
		t.Errorf("one card: %q", k)
	}
}

// An engine for a backend this node does not know ends the pilot before the engine starts.
func TestPilotUnknownBackend(t *testing.T) {
	r := newRig(t)
	os.WriteFile(filepath.Join(filepath.Dir(r.o.LlamaServer), "BUILD-INFO"), []byte("backend=rocm\n"), 0o644)
	refused(t, r, ReasonEngine, "update the node")
}
