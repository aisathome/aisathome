// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aisathome/aisathome/node/manifest"
)

func linuxTestPlatform(t *testing.T, buildInfo string) (*linuxPlatform, *[][]string) {
	t.Helper()
	opt := t.TempDir()
	os.WriteFile(filepath.Join(opt, "BUILD-INFO"), []byte(buildInfo), 0o644)
	var calls [][]string
	p := &linuxPlatform{opt: opt, state: t.TempDir()}
	p.run = func(name string, args ...string) error {
		calls = append(calls, append([]string{name}, args...))
		if name == "tar" { // really unpack: Apply looks for the bundle's install.sh
			return exec.Command(name, args...).Run()
		}
		return nil
	}
	return p, &calls
}

func TestLinuxInstalledAndAsset(t *testing.T) {
	sums := map[string]string{linuxBundle + ".tar.xz": strings.Repeat("a", 64), linuxBundle + "-cuda-old.tar.xz": strings.Repeat("b", 64)}
	m := manifest.Manifest{Files: map[string]manifest.File{"linux-amd64": {Name: linuxBundle + ".tar.xz", SHA256: strings.Repeat("a", 64), Size: 42}}}
	p, _ := linuxTestPlatform(t, "llama_tag=b1\ncompute_caps=8.6 8.9 12.0\naisathome_version=v1.2.0\n")
	if v, err := p.Installed(); err != nil || v != "v1.2.0" {
		t.Fatalf("installed %q %v", v, err)
	}
	if f, err := p.Asset(m, sums); err != nil || f.Name != linuxBundle+".tar.xz" || f.Size != 42 {
		t.Fatalf("asset %+v %v", f, err)
	}
	old, _ := linuxTestPlatform(t, "compute_caps=7.0 7.5 8.0\naisathome_version=v1.2.0\n")
	if f, err := old.Asset(m, sums); err != nil || f.Name != linuxBundle+"-cuda-old.tar.xz" || f.Size != 0 || f.SHA256 != strings.Repeat("b", 64) {
		t.Fatalf("old cards' asset %+v %v", f, err)
	}
	bad := map[string]string{linuxBundle + ".tar.xz": strings.Repeat("c", 64)}
	if _, err := p.Asset(m, bad); err == nil {
		t.Fatal("SHA256SUMS and manifest disagree, accepted")
	}
	if _, err := old.Asset(m, bad); err == nil {
		t.Fatal("no cuda-old bundle, accepted")
	}
	// A Muse node takes the Muse bundle of its kind.
	for _, c := range []struct{ caps, want string }{{"8.6 8.9 12.0", linuxBundle + "-muse.tar.xz"}, {"7.0 7.5 8.0", linuxBundle + "-muse-cuda-old.tar.xz"}} {
		mp, _ := linuxTestPlatform(t, "compute_caps="+c.caps+"\naisathome_version=v1.2.0\n")
		mp.family = func() string { return "muse" }
		if _, err := mp.Asset(m, sums); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("muse, %s: no Muse bundle in the release, asset accepted or wrong error: %v", c.caps, err)
		}
		withMuse := map[string]string{c.want: strings.Repeat("d", 64)}
		for k, v := range sums {
			withMuse[k] = v
		}
		if f, err := mp.Asset(m, withMuse); err != nil || f.Name != c.want || f.SHA256 != strings.Repeat("d", 64) || f.Size != 0 {
			t.Fatalf("muse, %s: asset %+v %v, want %s", c.caps, f, err, c.want)
		}
	}
	for fam, want := range map[string]string{"": linuxBundle + ".tar.xz", "qwen": linuxBundle + ".tar.xz"} {
		p.family = func() string { return fam }
		if f, err := p.Asset(m, sums); err != nil || f.Name != want || f.Size != 42 {
			t.Fatalf("family %q: asset %+v %v", fam, f, err)
		}
	}
	p.family = func() string { return "other" }
	if _, err := p.Asset(m, sums); err == nil {
		t.Fatal("an unknown family's bundle, accepted")
	}
	p.family = nil
	// A family set in node.json's engine only: the installer would not keep it, so no bundle is taken.
	p.engineFamily = func() string { return "muse" }
	if _, err := p.Asset(m, sums); err == nil || !strings.Contains(err.Error(), "update by hand") {
		t.Fatalf("engine.model_family: %v", err)
	}
	p.engineFamily = nil
	none, _ := linuxTestPlatform(t, "compute_caps=8.6\n")
	if _, err := none.Installed(); err == nil {
		t.Fatal("no version, accepted")
	}
}

func TestLinuxApplyRunsTheBundlesInstaller(t *testing.T) {
	p, calls := linuxTestPlatform(t, "aisathome_version=v1.0.0\n")
	src := t.TempDir()
	b := filepath.Join(src, linuxBundle)
	os.MkdirAll(b, 0o755)
	os.WriteFile(filepath.Join(b, "install.sh"), []byte("#!/bin/sh\n"), 0o755)
	file := filepath.Join(t.TempDir(), linuxBundle+".tar.xz")
	if out, err := exec.Command("tar", "-cJf", file, "-C", src, linuxBundle).CombinedOutput(); err != nil {
		t.Fatalf("tar: %v %s", err, out)
	}
	if err := p.Apply(context.Background(), file, manifest.Manifest{Version: "v1.1.0"}); err != nil {
		t.Fatal(err)
	}
	run := (*calls)[len(*calls)-1]
	joined := strings.Join(run, " ")
	if run[0] != "systemd-run" || !strings.Contains(joined, "--wait") || !strings.Contains(joined, "--setenv=AISATHOME_UPDATER=1") ||
		!strings.HasSuffix(joined, filepath.Join(p.state, "stage", linuxBundle, "install.sh")+" --keep-token") {
		t.Fatalf("ran %q", joined)
	}
	if _, err := os.Stat(filepath.Join(p.state, "stage")); !os.IsNotExist(err) {
		t.Fatal("the unpacked bundle was left behind")
	}
	if err := p.Rollback(context.Background()); err != nil {
		t.Fatal(err)
	}
	if run := (*calls)[len(*calls)-1]; run[0] != "systemd-run" || run[len(run)-1] != linuxRollback {
		t.Fatalf("rollback ran %q", run)
	}
	// A bundle without install.sh is not run.
	os.Remove(filepath.Join(b, "install.sh"))
	exec.Command("tar", "-cJf", file, "-C", src, linuxBundle).Run()
	if err := p.Apply(context.Background(), file, manifest.Manifest{Version: "v1.1.0"}); err == nil || !strings.Contains(err.Error(), "no install.sh") {
		t.Fatalf("no install.sh: %v", err)
	}
}
