// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
)

// digestText is the digest as the pilot's log writes it.
func digestText(t *testing.T, d listDigest) string {
	t.Helper()
	var b bytes.Buffer
	logListing(slog.New(slog.NewTextHandler(&b, nil)), &listingError{err: errNoGPU, digest: d}, "first")
	return b.String()
}

// attr is the value of the digest's attribute key; "" without it.
func attr(d listDigest, key string) string {
	for i := 0; i+1 < len(d); i += 2 {
		if d[i] == key {
			return fmt.Sprint(d[i+1])
		}
	}
	return ""
}

// Nothing of these may reach the public log: folders, account and machine names, a GPU's UUID.
var private = []string{"Alice", "Smith", "alice", "Users", "BOINC", "ProgramData", "projects", "slots", "DESKTOP",
	"C:", "AB12CD", "/home", "GPU-5b7c", "5b7c1f0e", "0123456789abcdef"}

func noLeak(t *testing.T, name, text string) {
	t.Helper()
	for _, p := range private {
		if strings.Contains(text, p) {
			t.Errorf("%s: %q is in the public line: %s", name, p, text)
		}
	}
	if len(text) > digestBytes+200 { // the log's own time, level and message beside the digest
		t.Errorf("%s: %d bytes: %s", name, len(text), text)
	}
	if strings.Count(text, "\n") != 1 {
		t.Errorf("%s: not one line: %q", name, text)
	}
}

func TestDigestListing(t *testing.T) {
	winDir := `C:\Users\Alice Smith\AppData\BOINC\projects\example.org\engine-1\`
	for _, c := range []struct {
		name     string
		out      string
		backend  setup.Backend
		want     map[string]string
		withheld string
	}{
		{"devices listed, none usable",
			"load_backend: loaded CUDA backend from " + winDir + "ggml-cuda.dll\r\n" +
				"load_backend: loaded CPU backend from " + winDir + "ggml-cpu-haswell.dll\r\n" +
				"ggml_cuda_init: found 2 CUDA devices (Total VRAM: 48352 MiB):\r\n" +
				"  Device 0: NVIDIA GeForce RTX 3090, compute capability 8.6, VMM: yes, VRAM: 24135 MiB\r\n" +
				"Available devices:\r\n  CUDA0: NVIDIA GeForce RTX 3090 (24135 MiB, 23800 MiB free)\r\n" +
				"  CUDA1: NVIDIA GeForce RTX 3090 (24135 MiB, 23800 MiB free)\r\n  Vulkan0: Intel(R) UHD Graphics (16000 MiB, 15000 MiB free)\r\n",
			setup.CUDA,
			map[string]string{"backend": "cuda", "listed": "CUDA:2 Vulkan:1", "loaded": "CUDA CPU", "engine": "ggml_cuda_init: found 2 CUDA devices"}, "0"},
		{"CUDA cannot start",
			"load_backend: loaded CUDA backend from " + winDir + "ggml-cuda.dll\n" +
				"ggml_cuda_init: failed to initialize CUDA: no CUDA-capable device is detected\n" +
				"load_backend: loaded CPU backend from " + winDir + "ggml-cpu-haswell.dll\n" +
				"Available devices:\n  (none)\n",
			setup.CUDA,
			map[string]string{"listed": "none", "loaded": "CUDA CPU",
				"engine": "ggml_cuda_init: failed to initialize CUDA: no CUDA-capable device is detected"}, "0"},
		{"the CUDA library does not load, silently",
			"load_backend: loaded CPU backend from " + winDir + "ggml-cpu-haswell.dll\nAvailable devices:\n",
			setup.CUDA, map[string]string{"listed": "none", "loaded": "CPU", "engine": ""}, "0"},
		{"a loader error with a Windows path, a user name and spaces",
			"load_backend: failed to load " + winDir + "ggml-cuda.dll: \r\n" +
				"ggml_backend_load_best: failed to load " + winDir + "ggml-cuda.dll: The specified module could not be found in " + winDir + "\r\n" +
				"load_backend: failed to find ggml_backend_init in " + winDir + "ggml-cuda.dll\r\n" +
				`note: searched \\DESKTOP-AB12CD\share\Alice Smith\engine and C:\Users\Alice Smith` + "\r\n" +
				"Available devices:\r\n",
			setup.CUDA,
			map[string]string{"listed": "none", "loaded": "none",
				"engine": "failed to load ggml-cuda.dll | failed to load ggml-cuda.dll: The specified module could not be found in <path> | failed to find ggml_backend_init in ggml-cuda.dll"}, "1"},
		{"a Linux loader error",
			"load_backend: failed to load /home/alice/BOINC/projects/x/lib/libggml-cuda.so: libcuda.so.1: cannot open shared object file: No such file or directory\n" +
				"/home/alice/BOINC/slots/0/llama-server: error while loading shared libraries: libgomp.so.1: cannot open shared object file: No such file or directory\n",
			setup.CUDA,
			map[string]string{"listed": "no listing",
				"engine": "failed to load libggml-cuda.so: libcuda.so.1: cannot open shared object file: No such file or directory | " +
					"error while loading shared libraries: libgomp.so.1: cannot open shared object file: No such file or directory"}, "0"},
		{"paths in a message: a folder with a space, a relative one",
			"load_backend: failed to load /opt/x/libggml-cuda.so: /mnt/Alice Smith/libcuda.so.1: cannot open shared object file\n" +
				"CUDA error: cannot read Alice Smith/cache.bin\n" +
				`CUDA error: cannot read "C:\Users\Alice Smith\cache.bin" now` + "\n",
			setup.CUDA,
			map[string]string{"engine": "failed to load libggml-cuda.so: <path> | CUDA error: cannot read <path>"}, "1"},
		{"Vulkan",
			"ggml_vulkan: error ErrorIncompatibleDriver at /home/alice/src/ggml-vulkan.cpp:439\nggml_vulkan: No devices found.\nAvailable devices:\n",
			setup.Vulkan,
			map[string]string{"backend": "vulkan", "listed": "none", "engine": "ggml_vulkan: error ErrorIncompatibleDriver | ggml_vulkan: no devices found"}, "0"},
		{"a UUID, a name that is no library, text that is not plain",
			"ggml_cuda_init: failed to initialize CUDA: device GPU-5b7c1f0e-aaaa-bbbb-cccc-0123456789abcdef is busy\n" +
				"load_backend: failed to load /home/alice/secret notes.txt: nope\n" +
				"CUDA error: out of memory for alice@DESKTOP-AB12CD\n" +
				"CUDA error: unknown error\n",
			setup.CUDA,
			map[string]string{"engine": "failed to load a file: nope | CUDA error: unknown error"}, "2"},
		{"binary junk",
			"\x00\x01\xff\xfeAlice Smith\x1b[31m C:\\Users\\Alice Smith\\x\n\xff\xff\xff\nggml_cuda_init: failed to initialize CUDA: \xffAlice\n" + strings.Repeat("\x00", 5000) + "\n",
			setup.CUDA, map[string]string{"listed": "no listing", "loaded": "none", "engine": ""}, "4"},
	} {
		d := digestListing([]byte(c.out), c.backend, "index 0", "ggml-cuda:yes cudart:yes cublas:yes nvcuda:no")
		for k, v := range c.want {
			if got := attr(d, k); got != v {
				t.Errorf("%s: %s = %q, want %q", c.name, k, got, v)
			}
		}
		if got := attr(d, "withheld"); got != c.withheld {
			t.Errorf("%s: withheld %s, want %s", c.name, got, c.withheld)
		}
		noLeak(t, c.name, digestText(t, d))
	}
}

// A very long output: the digest stays one bounded line, and says that it did not read it all.
func TestDigestListingLong(t *testing.T) {
	var b strings.Builder
	for i := 0; b.Len() < 2*digestRead; i++ {
		fmt.Fprintf(&b, "load_backend: failed to load /home/alice/BOINC/lib%d/libggml-x%d.so: libsome%d.so.1: cannot open shared object file: No such file or directory\n", i, i, i)
		fmt.Fprintf(&b, "load_backend: loaded B%d backend from /home/alice/BOINC/x.so\n", i)
		b.WriteString(`C:\Users\Alice Smith\BOINC\slots\0\engine.log says something long ` + strings.Repeat("x", 300) + "\n")
	}
	d := digestListing([]byte(b.String()), setup.CUDA, assignedShape([]string{"CUDA_VISIBLE_DEVICES=0,1"}), "")
	text := digestText(t, d)
	noLeak(t, "long", text)
	if attr(d, "cut") != "true" || attr(d, "assigned") != "2 indexes" || !strings.Contains(attr(d, "engine"), "failed to load libggml-x0.so: libsome0.so.1") {
		t.Errorf("%s", text)
	}
	if n := strings.Count(attr(d, "engine"), " | "); n > digestSaid-1 {
		t.Errorf("%d engine lines quoted", n+1)
	}
	if n := len(strings.Fields(attr(d, "loaded"))); n != 8 {
		t.Errorf("%d backends named: %s", n, text)
	}
	// One line longer than the digest looks at.
	d = digestListing([]byte("ggml_cuda_init: failed to initialize CUDA: "+strings.Repeat("a ", 5000)), setup.CUDA, "", "")
	if attr(d, "engine") != "" || attr(d, "withheld") != "1" {
		t.Errorf("a long line: %v", d)
	}
}

func TestAssignedShape(t *testing.T) {
	for v, want := range map[string]string{
		"0": "index 0", "12": "index 12", "": "empty", "0,1": "2 indexes", "1234": "other", "-1": "other",
		"GPU-5b7c1f0e-aaaa-bbbb-cccc-0123456789ab": "uuid", "$GPU_DEVICE_NUM": "other", "Alice": "other",
	} {
		if got := assignedShape([]string{"X=1", "CUDA_VISIBLE_DEVICES=" + v}); got != want {
			t.Errorf("%q: %q, want %q", v, got, want)
		}
	}
	t.Setenv("CUDA_VISIBLE_DEVICES", "3")
	if got := assignedShape(nil); got != "index 3" {
		t.Errorf("from the pilot's environment: %q", got)
	}
	os.Unsetenv("CUDA_VISIBLE_DEVICES")
	if got := assignedShape([]string{"PATH=/bin"}); got != "unset" {
		t.Errorf("unset: %q", got)
	}
}

func TestBundleFiles(t *testing.T) {
	dir, sys := filepath.Join(t.TempDir(), "BOINC [GPU]"), t.TempDir()
	os.MkdirAll(dir, 0o755)
	for _, f := range []string{"ggml-cuda.dll", "cudart64_12.dll", "cublasLt64_12.dll", "ggml-vulkan.dll"} {
		os.WriteFile(filepath.Join(dir, f), nil, 0o644)
	}
	os.WriteFile(filepath.Join(sys, "nvcuda.dll"), nil, 0o644)
	if got, want := bundleFiles(setup.CUDA, dir, sys), "ggml-cuda:yes cudart:yes cublas:no cublaslt:yes nvcuda:yes"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := bundleFiles(setup.Vulkan, dir, sys), "ggml-vulkan:yes vulkan-1:no"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := bundleFiles(setup.CUDA, filepath.Join(dir, "none"), ""), "ggml-cuda:no cudart:no cublas:no cublaslt:no"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

// The listing's error carries the digest, keeps its own text, and is still errNoGPU; the pilot logs
// the digest where it logs the error.
func TestListDevicesDigest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	dir := filepath.Join(t.TempDir(), "Alice Smith")
	os.MkdirAll(dir, 0o755)
	script := func(name, body string) engine.Command {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755)
		return engine.Command{Path: p, Env: []string{"CUDA_VISIBLE_DEVICES=1"}, Dir: dir}
	}
	var engineLog bytes.Buffer
	none := script("none", `echo "load_backend: loaded CUDA backend from $0.so" >&2
echo "ggml_cuda_init: failed to initialize CUDA: no CUDA-capable device is detected" >&2
echo "something else about $0" >&2
printf 'Available devices:\n  (none)\n'
`)
	_, err := listDevices(context.Background(), none, setup.CUDA, nil, &engineLog)
	var le *listingError
	if !errors.Is(err, errNoGPU) || err.Error() != errNoGPU.Error() || !errors.As(err, &le) {
		t.Fatalf("%v", err)
	}
	if !strings.Contains(engineLog.String(), "Alice Smith") {
		t.Errorf("engine.log keeps the engine's own lines: %q", engineLog.String())
	}
	var b bytes.Buffer
	log := slog.New(slog.NewTextHandler(&b, nil))
	logListing(log, fmt.Errorf("in the sandbox: %w", err), "sandbox")
	text := b.String()
	noLeak(t, "no GPU", text)
	for _, want := range []string{`msg="gpu listing"`, "check=sandbox", "backend=cuda", "listed=none", "loaded=CUDA", `assigned="index 1"`,
		`engine="ggml_cuda_init: failed to initialize CUDA: no CUDA-capable device is detected"`, "withheld=1"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %s in %s", want, text)
		}
	}
	// An engine that ran and failed has one too; one that could not run, or an error without one, has none.
	bad := script("bad", `echo "$0: error while loading shared libraries: libgomp.so.1: cannot open shared object file: No such file or directory" >&2; exit 127
`)
	_, err = listDevices(context.Background(), bad, setup.CUDA, nil, nil)
	b.Reset()
	logListing(log, err, "first")
	noLeak(t, "failed", b.String())
	if errors.Is(err, errNoGPU) || !strings.Contains(b.String(), `listed="no listing"`) || !strings.Contains(b.String(), "libgomp.so.1: cannot open shared object file") {
		t.Errorf("%v: %s", err, b.String())
	}
	_, err = listDevices(context.Background(), engine.Command{Path: filepath.Join(dir, "missing")}, setup.CUDA, nil, nil)
	b.Reset()
	logListing(log, err, "first")
	logListing(log, errNoGPU, "first")
	if b.Len() != 0 {
		t.Errorf("a digest without a listing: %s", b.String())
	}
}

// A pilot whose listing gives no GPU logs the digest beside the error, at the first listing and at
// the sandbox's; the summary's error and the result are as without one.
func TestPilotLogsListingDigest(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("the sandbox is Linux's and Windows'")
	}
	noGPU := &listingError{err: errNoGPU, digest: digestListing([]byte(
		"ggml_cuda_init: failed to initialize CUDA: no CUDA-capable device is detected\nAvailable devices:\n"), setup.CUDA, "index 0", "")}
	for _, c := range []struct {
		name       string
		inSandbox  bool
		reason     string
		code       int
		msg, check string
	}{
		{"first", false, ReasonEngine, 1, "pilot cannot start", "check=first"},
		{"sandbox", true, ReasonNoGPU, ExitNoGPU, "pilot cannot serve", "check=sandbox"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.d.Devices = func(_ context.Context, cmd engine.Command) (Device, error) {
				if (cmd.Sandbox != nil) == c.inSandbox {
					return Device{}, noGPU
				}
				return r.dev, nil
			}
			res := wait(t, r.run(context.Background()), 15*time.Second)
			l := r.logs()
			if res.Reason != c.reason || res.Code != c.code {
				t.Fatalf("result %+v, want %s, %d; log:\n%s", res, c.reason, c.code, l)
			}
			for _, want := range []string{`msg="gpu listing"`, c.check, `assigned="index 0"`, "failed to initialize CUDA: no CUDA-capable device is detected", c.msg} {
				if !strings.Contains(l, want) {
					t.Errorf("no %s in the log:\n%s", want, l)
				}
			}
			if s := r.summary(); !strings.Contains(s.Error, errNoGPU.Error()) || strings.Contains(s.Error, "no CUDA-capable") {
				t.Errorf("summary %+v", s)
			}
		})
	}
}
