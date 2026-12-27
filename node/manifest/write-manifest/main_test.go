// SPDX-License-Identifier: Apache-2.0
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/node/manifest"
)

func fakeDist(t *testing.T, version string, files ...string) string {
	t.Helper()
	dir := t.TempDir()
	var sums strings.Builder
	for _, f := range files {
		body := []byte("contents of " + f)
		if err := os.WriteFile(filepath.Join(dir, f), body, 0o644); err != nil {
			t.Fatal(err)
		}
		d := sha256.Sum256(body)
		sums.WriteString(hex.EncodeToString(d[:]) + "  " + f + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The real install.sh: its model pins are read as they are.
const installSh = "../../packaging/linux/install.sh"

func TestBuild(t *testing.T) {
	now := time.Date(2027, 1, 5, 10, 0, 0, 0, time.UTC)
	dir := fakeDist(t, "v0.12.0", "aisathome-node-bundle-linux-amd64.tar.xz", "AIsAtHome-node-setup-v0.12.0.exe",
		"AIsAtHome-node-setup.exe", "aisathome-node-linux-amd64")
	m, err := build("v0.12.0", "v0.12.0", dir, installSh, now)
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "v0.12.0" || !m.Expires.Equal(now.Add(manifest.Lifetime)) ||
		m.Files["windows-amd64"].Name != "AIsAtHome-node-setup-v0.12.0.exe" || m.Files["linux-amd64"].Size != int64(len("contents of aisathome-node-bundle-linux-amd64.tar.xz")) {
		t.Fatalf("%+v", m)
	}
	if !strings.HasSuffix(m.Models["standard"].Name, ".gguf") || m.Models["big"].Size < 1<<30 {
		t.Fatalf("model pins %+v", m.Models)
	}
	sums, _ := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if d := sha256.Sum256(sums); m.SHA256SUMS.SHA256 != hex.EncodeToString(d[:]) {
		t.Fatal("sha256sums")
	}
}

func TestBuildRefuses(t *testing.T) {
	now := time.Now()
	linux, win := "aisathome-node-bundle-linux-amd64.tar.xz", "AIsAtHome-node-setup-v0.12.0.exe"
	if _, err := build("v0.12.0", "v0.12.0", fakeDist(t, "v0.12.0", linux), installSh, now); err == nil {
		t.Error("no Windows installer: built")
	}
	if _, err := build("v0.12.0", "v0.12.0", fakeDist(t, "v0.12.0", win), installSh, now); err == nil {
		t.Error("no Linux bundle: built")
	}
	if _, err := build("dev-abc", "dev-abc", fakeDist(t, "dev-abc", linux, "AIsAtHome-node-setup-dev-abc.exe"), installSh, now); err == nil {
		t.Error("not a version: built")
	}
	dry := fakeDist(t, "dev-abc", linux, "AIsAtHome-node-setup-dev-abc.exe")
	if m, err := build("v0.0.0-dryrun", "dev-abc", dry, installSh, now); err != nil || m.Files["windows-amd64"].Name != "AIsAtHome-node-setup-dev-abc.exe" {
		t.Errorf("a dry run's manifest: %+v, %v", m, err)
	}
	dir := fakeDist(t, "v0.12.0", linux, win)
	if err := os.WriteFile(filepath.Join(dir, win), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := build("v0.12.0", "v0.12.0", dir, installSh, now); err == nil {
		t.Error("a file that does not match SHA256SUMS: built")
	}
	sh := filepath.Join(t.TempDir(), "install.sh")
	if err := os.WriteFile(sh, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := build("v0.12.0", "v0.12.0", fakeDist(t, "v0.12.0", linux, win), sh, now); err == nil {
		t.Error("no model pins: built")
	}
}

func TestRenew(t *testing.T) {
	old := time.Date(2027, 1, 5, 10, 0, 0, 0, time.UTC)
	m, err := build("v0.12.0", "v0.12.0", fakeDist(t, "v0.12.0", "aisathome-node-bundle-linux-amd64.tar.xz", "AIsAtHome-node-setup-v0.12.0.exe"), installSh, old)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), manifest.Name)
	if err := os.WriteFile(path, m.Marshal(), 0o644); err != nil {
		t.Fatal(err)
	}
	now := old.Add(200 * 24 * time.Hour)
	if err := renewFile(path, now); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	r, err := manifest.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Released.Equal(old) || !r.Expires.Equal(now.Add(manifest.Lifetime)) || r.Version != m.Version {
		t.Fatalf("renewed %+v", r)
	}
}

// A move of the default family renames the pinned tiers: any tier name the manifest allows is read.
func TestModelPinsOtherNames(t *testing.T) {
	sha := strings.Repeat("e", 64)
	sh := "x\ntier_model() {\n  local base=https://h\n  case \"$1\" in\n    muse-small) echo \"$base/m.gguf " + sha + " 42\" ;;\n  esac\n}\n"
	pins, err := modelPins([]byte(sh))
	if err != nil || pins["muse-small"].SHA256 != sha || pins["muse-small"].Size != 42 {
		t.Fatalf("%v %+v", err, pins)
	}
}
