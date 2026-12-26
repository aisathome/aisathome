// SPDX-License-Identifier: Apache-2.0
package setup

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestVersionAtLeast(t *testing.T) {
	for _, c := range []struct {
		have, want string
		ok         bool
	}{
		{"566.36", "527.41", true}, {"527.41", "527.41", true}, {"527.40", "527.41", false},
		{"570.65", "570.124.06", false}, {"570.124.06", "570.65", true}, {"535.183.01", "525.60.13", true},
		{"525.60.13", "525.60.13", true}, {"525.60", "525.60.13", false}, {"12.0", "5.0", true}, {"8.9", "12.0", false},
	} {
		if got := VersionAtLeast(c.have, c.want); got != c.ok {
			t.Errorf("VersionAtLeast(%s, %s) = %v", c.have, c.want, got)
		}
	}
}

func TestCheckDriverWindows(t *testing.T) {
	req := WindowsCUDA124
	for _, c := range []struct {
		name, drv, cap string
		want           string // "" = supported, else a part of the refusal
	}{
		{"RTX 4090", "566.36", "8.9", ""},
		{"RTX 3090", "528.02", "8.6", ""}, // native code: CUDA 12 minor-version compatibility
		{"RTX 3090", "522.25", "8.6", "NVIDIA driver 522.25 is too old for the node's llama-server (CUDA 12.4): it needs 527.41 or newer. Update it from nvidia.com/drivers"},
		{"Tesla T4", "538.78", "7.5", "needs NVIDIA driver 551.78 or newer for the node's llama-server (CUDA 12.4); this machine has 538.78"}, // PTX
		{"Tesla T4", "553.24", "7.5", ""},
		// The generations before the RTX 30 series run from PTX: every one from the build's own CUDA driver on,
		// and below it a refusal that names that driver, not the lower one the RTX 30 and 40 need.
		{"Tesla V100-SXM2-32GB", "551.78", "7.0", ""},
		{"TITAN RTX", "551.78", "7.5", ""},
		{"Quadro RTX 8000", "572.83", "7.5", ""},
		{"A100-SXM4-40GB", "551.78", "8.0", ""},
		{"TITAN RTX", "551.61", "7.5", "GPU 0 (TITAN RTX) needs NVIDIA driver 551.78 or newer for the node's llama-server (CUDA 12.4); this machine has 551.61. Update it from nvidia.com/drivers"},
		{"Tesla V100-SXM2-32GB", "527.41", "7.0", "needs NVIDIA driver 551.78 or newer"},
		{"A100-SXM4-40GB", "537.13", "8.0", "needs NVIDIA driver 551.78 or newer"},
		// Below every card's minimum too: the PTX one, which the card needs, not the lower one.
		{"TITAN RTX", "522.25", "7.5", "GPU 0 (TITAN RTX) needs NVIDIA driver 551.78 or newer for the node's llama-server (CUDA 12.4); this machine has 522.25"},
		{"RTX 5070 Ti", "522.25", "12.0", "needs NVIDIA driver 570.65 or newer; this machine has 522.25"},
		{"RTX 5070 Ti", "566.36", "12.0", "needs NVIDIA driver 570.65 or newer; this machine has 566.36"},
		{"RTX 5070 Ti", "576.88", "12.0", ""},
		{"GTX 780", "474.30", "3.5", "has compute capability 3.5"},
		{"GTX 780", "566.36", "3.5", "has compute capability 3.5; the node's llama-server supports compute capability 5.0 and newer"},
		{"RTX 4090", "[N/A]", "8.9", "cannot read the driver version"},
	} {
		err := CheckDriver(GPU{Name: c.name, Driver: c.drv, Cap: c.cap}, req)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s %s: %v", c.name, c.drv, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s %s: got %v, want %q", c.name, c.drv, err, c.want)
		}
	}
}

// The Linux bundle's BUILD-INFO (as scripts/bundle_test.sh writes it): native code only.
func TestReqFromBuildInfo(t *testing.T) {
	info := "llama_cpp_tag=v0.5.0\ncuda_version=12.8\ncompute_caps=8.6 8.9 12.0\nmin_driver=525.60.13\nmin_driver_cc12=570.26\nmin_driver=1\n"
	req, err := ReqFromBuildInfo(strings.NewReader(info))
	if err != nil {
		t.Fatal(err)
	}
	if req.MinDriver != "525.60.13" || req.MinDriverCC12 != "570.26" || req.CUDA != "12.8" || strings.Join(req.Native, " ") != "8.6 8.9 12.0" || req.PTXFrom != "" {
		t.Fatalf("got %+v", req)
	}
	if err := CheckDriver(GPU{Name: "RTX 3090", Driver: "535.183.01", Cap: "8.6"}, req); err != nil {
		t.Error(err)
	}
	if err := CheckDriver(GPU{Name: "Tesla T4", Driver: "535.183.01", Cap: "7.5"}, req); err == nil || !strings.Contains(err.Error(), "supports 8.6 8.9 12.0") {
		t.Errorf("T4 on the Linux bundle: %v", err)
	}
	if err := CheckDriver(GPU{Name: "RTX 5090", Driver: "565.57.01", Cap: "12.0"}, req); err == nil || !strings.Contains(err.Error(), "570.26 or newer") {
		t.Errorf("RTX 50 on 565: %v", err)
	}
	if _, err := ReqFromBuildInfo(strings.NewReader("cuda_version=12.8\n")); err == nil {
		t.Error("incomplete BUILD-INFO: no error")
	}
	// No RTX 50 minimum: the rest is still checked.
	if req, err := ReqFromBuildInfo(strings.NewReader("cuda_version=12.8\ncompute_caps=7.0 7.5 8.0\nmin_driver=525.60.13\n")); err != nil || req.MinDriverCC12 != "" {
		t.Errorf("without min_driver_cc12: %+v %v", req, err)
	} else if err := CheckDriver(GPU{Name: "TITAN RTX", Driver: "520.61.05", Cap: "7.5"}, req); err == nil {
		t.Error("without min_driver_cc12: a driver below min_driver passes")
	}

	// The Windows bundle's (fetch-llama): PTX from 5.0, with its own driver minimum.
	win := "backend=cuda\ncuda_version=12.4\nmin_driver=527.41\nmin_driver_ptx=551.78\nmin_driver_cc12=570.65\ncompute_caps=8.6 8.9\nptx_from=5.0\n"
	req, err = ReqFromBuildInfo(strings.NewReader(win))
	if err != nil {
		t.Fatal(err)
	}
	if req.PTXFrom != "5.0" || req.MinDriverPTX != "551.78" || req.MinDriver != "527.41" || strings.Join(req.Native, " ") != "8.6 8.9" {
		t.Fatalf("Windows BUILD-INFO: got %+v", req)
	}
	if _, err := ReqFromBuildInfo(strings.NewReader(strings.Replace(win, "min_driver_ptx=551.78\n", "", 1))); err == nil {
		t.Error("PTX without its driver minimum: no error")
	}
}

// CheckDriver's refusals carry the driver found and the one needed, or the card's compute capability.
func TestCheckDriverTyped(t *testing.T) {
	var old *DriverTooOld
	for _, c := range []struct{ drv, cap, need string }{
		{"538.78", "7.5", "551.78"}, {"522.25", "8.6", "527.41"}, {"566.36", "12.0", "570.65"}, {"522.25", "7.5", "551.78"}, {"540.00", "12.0", "570.65"},
	} {
		if err := CheckDriver(GPU{Name: "x", Driver: c.drv, Cap: c.cap}, WindowsCUDA124); !errors.As(err, &old) || old.Have != c.drv || old.Need != c.need {
			t.Errorf("%s on %s: %v (%+v)", c.cap, c.drv, err, old)
		}
	}
	var unsupported *CapUnsupported
	if err := CheckDriver(GPU{Name: "GTX 780", Driver: "566.36", Cap: "3.5"}, WindowsCUDA124); !errors.As(err, &unsupported) || unsupported.Cap != "3.5" {
		t.Errorf("GTX 780: %v", err)
	}
	if err := CheckDriverVersion("527.40", WindowsCUDA124); !errors.As(err, &old) || old.Need != "527.41" {
		t.Errorf("CheckDriverVersion below: %v", err)
	}
	if err := CheckDriverVersion("538.78", WindowsCUDA124); err != nil {
		t.Errorf("CheckDriverVersion: %v", err)
	}
}

func TestReadDriver(t *testing.T) {
	ctx := context.Background()
	q := "--query-gpu=driver_version,compute_cap,name"
	d, err := ReadDriver(ctx, fakeSMI{q: {out: "538.78, 8.6, NVIDIA GeForce RTX 3090\r\n538.78, 7.5, NVIDIA TITAN RTX\r\n"}})
	if err != nil || d.Version != "538.78" || strings.Join(d.Caps, " ") != "8.6 7.5" || d.Names[1] != "NVIDIA TITAN RTX" || d.SameCap() != "" {
		t.Errorf("two cards: %+v %v", d, err)
	}
	if d, _ := ReadDriver(ctx, fakeSMI{q: {out: "538.78, 7.5, A\n538.78, 7.5, B\n"}}); d.SameCap() != "7.5" {
		t.Errorf("alike cards: %+v", d)
	}
	// A driver too old to know compute_cap still gives its version.
	old := fakeSMI{q: {err: errors.New(`Field "compute_cap" is not a valid field to query.`)}, "--query-gpu=driver_version": {out: "472.12\n"}}
	if d, err := ReadDriver(ctx, old); err != nil || d.Version != "472.12" || len(d.Caps) != 0 || d.SameCap() != "" {
		t.Errorf("old driver: %+v %v", d, err)
	}
	for name, smi := range map[string]fakeSMI{
		"no nvidia-smi":  {q: {err: ErrNoSMI}},
		"failed":         {q: {err: errors.New("Failed to initialize NVML")}, "--query-gpu=driver_version": {err: errors.New("x")}},
		"two versions":   {q: {out: "538.78, 8.6, A\n551.86, 8.6, B\n"}},
		"not a version":  {q: {out: "[N/A], 8.6, A\n"}},
		"too few fields": {q: {out: "538.78\n"}},
		"no GPU":         {q: {out: "\n"}},
	} {
		if d, err := ReadDriver(ctx, smi); err == nil {
			t.Errorf("%s: %+v, want an error", name, d)
		}
	}
}
