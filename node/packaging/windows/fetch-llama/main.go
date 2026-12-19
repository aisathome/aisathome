// Command fetch-llama downloads the pinned upstream llama.cpp build for the Windows node
// (setup.WindowsLlama), checks each file's size and SHA-256, and unpacks the zips into one
// folder: llama-server.exe beside its DLLs. CI runs it; the installer ships the result (the
// node itself never downloads code). It runs on any platform.
//
//	go run ./node/packaging/windows/fetch-llama -out <dir> [-smoke-model]
//	go run ./node/packaging/windows/fetch-llama -info
//
// <dir>/download holds the zips (a rerun resumes and checks them again), <dir>/llama the
// unpacked build. -smoke-model also fetches a small pinned GGUF to <dir>/smoke-model.gguf, for
// running llama-server on a CPU in CI. -info downloads nothing: it prints the pinned build as
// key=value lines, the BUILD-INFO of the Windows engine bundle (scripts/build-release.sh).
//
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"archive/zip"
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

func main() {
	out := flag.String("out", "", "output folder")
	withModel := flag.Bool("smoke-model", false, "also fetch the small test model")
	info := flag.Bool("info", false, "print the pinned build (key=value lines) and exit")
	flag.Parse()
	if *info && *out == "" && flag.NArg() == 0 {
		fmt.Print(buildInfo(setup.WindowsLlama))
		return
	}
	if *out == "" || flag.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "usage: fetch-llama -out <dir> [-smoke-model] | -info")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := fetch(ctx, setup.WindowsLlama, *out, *withModel, setup.DownloadOptions{}); err != nil {
		fmt.Fprintln(os.Stderr, "fetch-llama:", err)
		os.Exit(1)
	}
}

// buildInfo is b as key=value lines: the release and its commit, the CUDA version and drivers,
// and each zip with its SHA-256.
func buildInfo(b setup.LlamaBuild) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "llama_cpp_tag=%s\nllama_cpp_commit=%s\nsource=upstream llama.cpp release (Windows x64, CUDA)\n", b.Tag, b.Commit)
	fmt.Fprintf(&sb, "backend=%s\n", setup.CUDA)
	fmt.Fprintf(&sb, "cuda_version=%s\nmin_driver=%s\nmin_driver_ptx=%s\nmin_driver_cc12=%s\n",
		b.Driver.CUDA, b.Driver.MinDriver, b.Driver.MinDriverPTX, b.Driver.MinDriverCC12)
	fmt.Fprintf(&sb, "compute_caps=%s\nptx_from=%s\n", strings.Join(b.Driver.Native, " "), b.Driver.PTXFrom)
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
		n, err := unzipFlat(p, dest)
		if err != nil {
			return fmt.Errorf("%s: %w", f.File(), err)
		}
		fmt.Printf("  checked; %d files unpacked\n", n)
	}
	if _, err := os.Stat(filepath.Join(dest, "llama-server.exe")); err != nil {
		return fmt.Errorf("no llama-server.exe in the build: %w", err)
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
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\:`) {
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
