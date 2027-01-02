// Command fetch-llama downloads a pinned upstream llama.cpp build (-build: windows-cuda, the
// default, the Windows node's; linux-vulkan or windows-vulkan, for AMD cards; muse-*, the Muse
// model family's newer release, for a developer's node), checks each file's
// size and SHA-256, and unpacks them into one folder: llama-server beside its libraries. CI runs
// it; the installer and the engine bundles ship the result (the node itself never downloads code).
// It runs on any platform.
//
//	go run ./node/packaging/windows/fetch-llama [-build B] -out <dir> [-smoke-model]
//	go run ./node/packaging/windows/fetch-llama [-build B] -info
//
// <dir>/download holds the archives (a rerun resumes and checks them again), <dir>/llama the
// unpacked build. -smoke-model also fetches a small pinned GGUF to <dir>/smoke-model.gguf, for
// running llama-server on a CPU in CI. -info downloads nothing: it prints the pinned build as
// key=value lines, the BUILD-INFO of its engine bundle (scripts/build-release.sh).
//
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/aisathome/aisathome/node/setup"
)

// smokeModel is a small model of the network's architecture family (qwen35, hybrid
// DeltaNet; the same thinking chat template, so the reasoning-budget flags take effect; head
// size 256, which the q4_0 KV cache splits): Qwen3.5-0.8B at Q4_0 from ggml-org, llama.cpp's
// own conversions, pinned to a commit (Checked 2026-11-13: the Hub's LFS pointer, and
// llama.cpp b12323 serves it as a text model). Licence Apache-2.0. CI only downloads it to
// test that llama-server loads and serves with our flags; it is never shipped. It replaced
// ggml-org's tinyopenjev test model, which b12323 classes as a decision model and refuses to
// generate text with.
var smokeModel = setup.Model{
	URL:    "https://huggingface.co/ggml-org/Qwen3.5-0.8B-GGUF/resolve/004fd086eccea9f7cf867aa07ba328773beef81d/Qwen3.5-0.8B-Q4_0.gguf",
	SHA256: "57d1997790d1744fba5b40a7317df71ea5e2acee28c47e78f0cce39c0703f8cf",
	Size:   563036064,
}

// builds are what -build names.
var builds = map[string]setup.LlamaBuild{
	"windows-cuda":   setup.WindowsLlama,
	"windows-vulkan": setup.WindowsVulkanLlama,
	"linux-vulkan":   setup.LinuxVulkanLlama,
	// The Muse model family's engine (llama.cpp b13681), for a node whose engine.model_family is
	// muse; the Windows installer ships muse-windows-cuda, the engine bundles the others.
	"muse-linux-cuda":     setup.MuseLinuxLlama,
	"muse-windows-cuda":   setup.MuseWindowsLlama,
	"muse-linux-vulkan":   setup.MuseLinuxVulkanLlama,
	"muse-windows-vulkan": setup.MuseWindowsVulkanLlama,
}

// buildNames is the -build values, for messages.
const buildNames = "windows-cuda, windows-vulkan, linux-vulkan, muse-linux-cuda, muse-windows-cuda, muse-linux-vulkan or muse-windows-vulkan"

func main() {
	name := flag.String("build", "windows-cuda", "which build: "+buildNames)
	out := flag.String("out", "", "output folder")
	withModel := flag.Bool("smoke-model", false, "also fetch the small test model")
	info := flag.Bool("info", false, "print the pinned build (key=value lines) and exit")
	flag.Parse()
	build, known := builds[*name]
	if known && *info && *out == "" && flag.NArg() == 0 {
		fmt.Print(buildInfo(build))
		return
	}
	if !known || *out == "" || flag.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "usage: fetch-llama [-build B] -out <dir> [-smoke-model] | -info\n  B: "+buildNames)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := fetch(ctx, build, *out, *withModel, setup.DownloadOptions{}); err != nil {
		fmt.Fprintln(os.Stderr, "fetch-llama:", err)
		os.Exit(1)
	}
}

// buildInfo is b as key=value lines: the release and its commit, the backend, a CUDA build's version
// and drivers, and each archive with its SHA-256.
func buildInfo(b setup.LlamaBuild) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "llama_cpp_tag=%s\nllama_cpp_commit=%s\nsource=upstream llama.cpp release (%s)\nbackend=%s\n", b.Tag, b.Commit, b.Name, b.GPU)
	if b.GPU == setup.CUDA {
		fmt.Fprintf(&sb, "cuda_version=%s\nmin_driver=%s\nmin_driver_ptx=%s\nmin_driver_cc12=%s\n",
			b.Driver.CUDA, b.Driver.MinDriver, b.Driver.MinDriverPTX, b.Driver.MinDriverCC12)
		fmt.Fprintf(&sb, "compute_caps=%s\nptx_from=%s\n", strings.Join(b.Driver.Native, " "), b.Driver.PTXFrom)
	}
	for i, f := range b.Files {
		fmt.Fprintf(&sb, "zip_%d=%s sha256=%s size=%d\n", i+1, f.URL, f.SHA256, f.Size)
	}
	return sb.String()
}

// fetch downloads and checks b's files into out/download, unpacks them into out/llama (a fresh
// folder each time) and, with withModel, fetches the smoke model.
func fetch(ctx context.Context, b setup.LlamaBuild, out string, withModel bool, o setup.DownloadOptions) error {
	dl := filepath.Join(out, "download")
	if err := os.MkdirAll(dl, 0o755); err != nil {
		return err
	}
	dest := filepath.Join(out, "llama")
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	for _, f := range b.Files {
		p := filepath.Join(dl, f.File())
		fmt.Printf("%s (%d bytes, sha256 %s)\n", f.URL, f.Size, f.SHA256)
		if err := setup.Download(ctx, f, p, o); err != nil {
			return fmt.Errorf("%s: %w", f.File(), err)
		}
		unpack := unzipFlat
		if strings.HasSuffix(p, ".tar.gz") {
			unpack = untarFlat
		}
		n, err := unpack(p, dest)
		if err != nil {
			return fmt.Errorf("%s: %w", f.File(), err)
		}
		fmt.Printf("  checked; %d files unpacked\n", n)
	}
	if _, err := os.Stat(filepath.Join(dest, b.Exe)); err != nil {
		return fmt.Errorf("no %s in the build: %w", b.Exe, err)
	}
	if withModel {
		p := filepath.Join(out, "smoke-model.gguf")
		fmt.Printf("%s (%d bytes, sha256 %s)\n", smokeModel.URL, smokeModel.Size, smokeModel.SHA256)
		if err := setup.Download(ctx, smokeModel, p, o); err != nil {
			return fmt.Errorf("smoke model: %w", err)
		}
	}
	return nil
}

// unzipFlat unpacks the zip's files into dir. The upstream zips are flat; an entry with a
// folder, an absolute path, "..", or a name another entry already used is refused, so nothing
// lands outside dir or replaces another file of the build.
func unzipFlat(zipPath, dir string) (int, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	n := 0
	for _, f := range r.File {
		name := f.Name
		if !plainName(name) {
			return n, fmt.Errorf("unexpected path %q in the zip", name)
		}
		if !f.Mode().IsRegular() {
			return n, fmt.Errorf("%q is not a regular file", name)
		}
		if err := extract(f, filepath.Join(dir, name)); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func extract(f *zip.File, path string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	// O_EXCL: a second file of the same name (in this zip or the other) is an error.
	w, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s: two files of that name in the build", f.Name)
	}
	if err != nil {
		return err
	}
	// The zip's own CRC-32 is checked by the reader at the end of the copy.
	if _, err := io.Copy(w, rc); err != nil {
		w.Close()
		return fmt.Errorf("%s: %w", f.Name, err)
	}
	return w.Close()
}

// untarFlat unpacks the .tar.gz's files into dir. Upstream's hold one folder of files and of symbolic
// links between them (libllama.so.1 -> libllama.so.1.1.0); anything deeper, a link to anywhere else, a
// name another entry already used or another kind of entry is refused.
func untarFlat(path, dir string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return 0, err
	}
	top, n := "", 0
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
		folder, name, _ := strings.Cut(h.Name, "/")
		if top == "" {
			top = folder
		}
		if folder != top || !plainName(folder) || (name != "" && !plainName(name)) {
			return n, fmt.Errorf("unexpected path %q in the archive", h.Name)
		}
		dest := filepath.Join(dir, name)
		switch {
		case h.Typeflag == tar.TypeDir && name == "":
			continue
		case h.Typeflag == tar.TypeSymlink && name != "" && plainName(h.Linkname):
			err = os.Symlink(h.Linkname, dest)
		case h.Typeflag == tar.TypeReg && name != "":
			err = writeNew(dest, tr, 0o644|os.FileMode(h.Mode)&0o111)
		default:
			return n, fmt.Errorf("unexpected entry %q in the archive", h.Name)
		}
		if err != nil {
			return n, fmt.Errorf("%s: %w", name, err)
		}
		n++
	}
}

// plainName: a file name alone, no path.
func plainName(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, `/\:`)
}

// writeNew writes r to a file that must not exist yet.
func writeNew(path string, r io.Reader, mode os.FileMode) error {
	w, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, r); err != nil {
		w.Close()
		return err
	}
	return w.Close()
}
