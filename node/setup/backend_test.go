// SPDX-License-Identifier: Apache-2.0
package setup

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestBackendFromBuildInfo(t *testing.T) {
	for info, want := range map[string]Backend{
		"": CUDA, // a llama-server given by hand
		"llama_cpp_tag=b12774\ncuda_version=12.8": CUDA, // a bundle from before the field
		"backend=cuda\n": CUDA,
		"llama_cpp_tag=b12774\r\nbackend=vulkan\r\n": Vulkan,
		"backend=rocm\n": "",
	} {
		if got, err := BackendFromBuildInfo(info); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v, want %q", info, got, err, want)
		}
	}
}

// BackendOf reads the BUILD-INFO of a bundle (one folder above bin/) or beside the program.
func TestBackendOf(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.MkdirAll(bin, 0o755)
	exe := filepath.Join(bin, "llama-server")
	if b, err := BackendOf(exe); b != CUDA || err != nil {
		t.Errorf("no BUILD-INFO: %q %v", b, err)
	}
	os.WriteFile(filepath.Join(dir, "BUILD-INFO"), []byte("backend=vulkan\n"), 0o644)
	if b, err := BackendOf(exe); b != Vulkan || err != nil {
		t.Errorf("bundle: %q %v", b, err)
	}
	os.WriteFile(filepath.Join(bin, "BUILD-INFO"), []byte("backend=cuda\n"), 0o644)
	if b, err := BackendOf(exe); b != CUDA || err != nil {
		t.Errorf("beside: %q %v", b, err)
	}
}

func TestEngineDeviceArg(t *testing.T) {
	e := Tiers[0].Engine("llama-server", "m.gguf")
	if slices.Contains(e.Args(), "--device") {
		t.Errorf("--device without one set: %q", e.Args())
	}
	e.Device = "Vulkan1"
	if a := e.Args(); !slices.Contains(a, "--device") || a[slices.Index(a, "--device")+1] != "Vulkan1" {
		t.Errorf("args %q", a)
	}
}
