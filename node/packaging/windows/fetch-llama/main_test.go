// SPDX-License-Identifier: Apache-2.0
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/node/setup"
)

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, body := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(body))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// release serves the given files over https and returns a build pinning them.
func release(t *testing.T, files map[string][]byte) (setup.LlamaBuild, setup.DownloadOptions) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
	}))
	t.Cleanup(srv.Close)
	b := setup.LlamaBuild{Exe: "llama-server.exe"}
	for _, name := range []string{"llama.zip", "cudart.zip"} {
		body, ok := files[name]
		if !ok {
			continue
		}
		sum := sha256.Sum256(body)
		b.Files = append(b.Files, setup.Model{URL: srv.URL + "/" + name, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body))})
	}
	return b, setup.DownloadOptions{Client: srv.Client(), Attempts: 1, RetryDelay: time.Millisecond}
}

// Both zips are checked and unpacked into one folder.
func TestFetch(t *testing.T) {
	b, o := release(t, map[string][]byte{
		"llama.zip":  makeZip(t, map[string]string{"llama-server.exe": "MZ server", "ggml-cuda.dll": "MZ cuda"}),
		"cudart.zip": makeZip(t, map[string]string{"cudart64_12.dll": "MZ cudart"}),
	})
	out := t.TempDir()
	if err := fetch(context.Background(), b, out, false, o); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"llama-server.exe": "MZ server", "ggml-cuda.dll": "MZ cuda", "cudart64_12.dll": "MZ cudart"} {
		if got, err := os.ReadFile(filepath.Join(out, "llama", name)); err != nil || string(got) != want {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
	// A rerun starts from a fresh folder and checks the downloads again.
	os.WriteFile(filepath.Join(out, "llama", "stale.dll"), nil, 0o644)
	if err := fetch(context.Background(), b, out, false, o); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "llama", "stale.dll")); err == nil {
		t.Error("a file from an earlier run survived")
	}
}

// A file that is not the pinned one is refused before anything is unpacked.
func TestFetchRefusesWrongFile(t *testing.T) {
	b, o := release(t, map[string][]byte{"llama.zip": makeZip(t, map[string]string{"llama-server.exe": "MZ"})})
	b.Files[0].SHA256 = strings.Repeat("0", 64)
	out := t.TempDir()
	if err := fetch(context.Background(), b, out, false, o); err == nil || !strings.Contains(err.Error(), "llama.zip") {
		t.Fatalf("a wrong file was accepted: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(out, "llama")); len(entries) != 0 {
		t.Fatalf("unpacked %d files of a wrong download", len(entries))
	}
}

// Entries that would leave the folder, sit in a folder, or replace another file are refused;
// so is a build without llama-server.exe.
func TestFetchRefusesBadZips(t *testing.T) {
	for name, files := range map[string]map[string][]byte{
		"parent":          {"llama.zip": makeZip(t, map[string]string{"../evil.dll": "x", "llama-server.exe": "MZ"})},
		"folder":          {"llama.zip": makeZip(t, map[string]string{"sub/evil.dll": "x", "llama-server.exe": "MZ"})},
		"backslash":       {"llama.zip": makeZip(t, map[string]string{`..\evil.dll`: "x", "llama-server.exe": "MZ"})},
		"drive":           {"llama.zip": makeZip(t, map[string]string{`C:evil.dll`: "x", "llama-server.exe": "MZ"})},
		"duplicate":       {"llama.zip": makeZip(t, map[string]string{"llama-server.exe": "MZ"}), "cudart.zip": makeZip(t, map[string]string{"llama-server.exe": "evil"})},
		"no llama-server": {"llama.zip": makeZip(t, map[string]string{"llama.exe": "MZ"})},
	} {
		b, o := release(t, files)
		out := t.TempDir()
		err := fetch(context.Background(), b, out, false, o)
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if want := map[string]string{"duplicate": "two files", "no llama-server": "no llama-server.exe"}[name]; !strings.Contains(err.Error(), cmp.Or(want, "unexpected path")) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(out, "evil.dll")); err == nil {
			t.Errorf("%s: wrote outside the build folder", name)
		}
	}
}

// The pinned files: the build and the CUDA runtime, and the smoke model.
func TestPins(t *testing.T) {
	var names []string
	for _, f := range setup.WindowsLlama.Files {
		names = append(names, f.File())
	}
	if strings.Join(names, " ") != "llama-b12774-bin-win-cuda-12.4-x64.zip cudart-llama-bin-win-cuda-12.4-x64.zip" {
		t.Errorf("files %v", names)
	}
	// The Muse family's builds: release b13681, every archive of that release pinned.
	for _, name := range []string{"muse-linux-cuda", "muse-windows-cuda", "muse-linux-vulkan", "muse-windows-vulkan"} {
		b, ok := builds[name]
		if !ok || b.Tag != "b13681" || b.Commit != "1d113fe07aaf9ab8cd2348b386df10c6df711374" || len(b.Files) == 0 {
			t.Fatalf("%s: %+v", name, b)
		}
		for _, f := range b.Files {
			if !strings.HasPrefix(f.URL, "https://github.com/ggml-org/llama.cpp/releases/download/b13681/") || len(f.SHA256) != 64 || f.Size <= 0 {
				t.Errorf("%s: bad pin %+v", name, f)
			}
		}
	}
	if f := builds["muse-linux-cuda"].Files; len(f) != 2 || f[0].File() != "llama-b13681-bin-ubuntu-cuda-12.8-x64.tar.gz" ||
		f[1].File() != "cudart-llama-b13681-bin-ubuntu-cuda-12.8-x64.tar.gz" {
		t.Errorf("muse-linux-cuda files %+v", f)
	}
	if smokeModel.File() != "Qwen3.5-0.8B-Q4_0.gguf" || len(smokeModel.SHA256) != 64 || smokeModel.Size <= 0 {
		t.Errorf("smoke model %+v", smokeModel)
	}
}

// makeTar is a .tar.gz of entries in order: a name ending in "/" is a folder, a body "-> x" a link to x.
func makeTar(t *testing.T, entries ...[2]string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e[0], Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(e[1]))}
		body := e[1]
		if strings.HasSuffix(e[0], "/") {
			h.Typeflag = tar.TypeDir
		} else if to, ok := strings.CutPrefix(body, "-> "); ok {
			h.Typeflag, h.Linkname, h.Size, body = tar.TypeSymlink, to, 0, ""
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	w.Close()
	gz.Close()
	return b.Bytes()
}

func TestUntarFlat(t *testing.T) {
	unpack := func(entries ...[2]string) (string, error) {
		p := filepath.Join(t.TempDir(), "llama.tar.gz")
		os.WriteFile(p, makeTar(t, entries...), 0o644)
		dir := filepath.Join(t.TempDir(), "llama")
		os.Mkdir(dir, 0o755)
		_, err := untarFlat(p, dir)
		return dir, err
	}
	dir, err := unpack([2]string{"llama-b1/", ""}, [2]string{"llama-b1/llama-server", "ELF"},
		[2]string{"llama-b1/libllama.so.1", "-> libllama.so.1.1.0"}, [2]string{"llama-b1/libllama.so.1.1.0", "lib"})
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "libllama.so.1")); err != nil || string(b) != "lib" {
		t.Errorf("through the link: %q %v", b, err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "llama-server")); err != nil || fi.Mode()&0o100 == 0 && os.PathSeparator == '/' {
		t.Errorf("llama-server: %v %v, want executable", fi, err)
	}
	for name, e := range map[string][][2]string{
		"parent":         {{"llama-b1/../evil", "x"}},
		"absolute":       {{"/evil", "x"}},
		"deeper":         {{"llama-b1/sub/evil", "x"}},
		"another folder": {{"llama-b1/a", "x"}, {"other/evil", "x"}},
		"no folder":      {{"evil", "x"}},
		"link outside":   {{"llama-b1/evil", "-> ../../evil"}},
		"through a link": {{"llama-b1/evil", "-> a"}, {"llama-b1/evil", "x"}},
	} {
		if _, err := unpack(e...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// BUILD-INFO names the backend the node reads (setup.BackendFromBuildInfo), and only a CUDA build has
// CUDA's lines.
func TestBuildInfoBackend(t *testing.T) {
	for name, b := range builds {
		info := buildInfo(b)
		if got, err := setup.BackendFromBuildInfo(info); err != nil || got != b.GPU || strings.HasSuffix(name, "vulkan") != (got == setup.Vulkan) {
			t.Errorf("%s: %q %v", name, got, err)
		}
		if strings.Contains(info, "cuda_version=") != (b.GPU == setup.CUDA) {
			t.Errorf("%s:\n%s", name, info)
		}
	}
}
