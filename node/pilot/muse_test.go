// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
)

// The pilot takes a tier of any family by its name, and by its file's size with --tier auto; the
// card's tier stays the default family's.
func TestPickTierAcrossFamilies(t *testing.T) {
	museStd, museBig := tierNamed(t, "muse-std"), tierNamed(t, "muse-big")
	if tr, how, err := pickTier("muse-big", 4, card3090); err != nil || tr.Name != "muse-big" || tr.Family != setup.FamilyMuse || how != "flag" {
		t.Errorf("flag: %s %s %s %v", tr.Name, tr.Family, how, err)
	}
	if tr, how, err := pickTier(TierAuto, museStd.Model.Size, card4080); err != nil || tr.Name != "muse-std" || how != "file" {
		t.Errorf("muse-std file: %s %s %v", tr.Name, how, err)
	}
	if tr, _, _ := pickTier(TierAuto, 4, card3090); tr.Family != setup.FamilyQwen {
		t.Errorf("card's tier %s of %s, want the default family's", tr.Name, tr.Family)
	}
	pins, err := modelPins("muse-big", func(t setup.Tier) setup.Model { return t.Model })
	if err != nil || len(pins) != 1 || pins[0].SHA256 != museBig.Model.SHA256 {
		t.Errorf("muse-big pins %+v, %v", pins, err)
	}
	pins, _ = modelPins(TierAuto, func(t setup.Tier) setup.Model { return t.Model })
	if len(pins) != len(setup.AllTiers) {
		t.Errorf("auto: %d pins for %d tiers", len(pins), len(setup.AllTiers))
	}
}

// writeBuildInfo puts a bundle's BUILD-INFO with llama.cpp release tag beside exe ("" removes it).
func writeBuildInfo(t *testing.T, exe, tag string) {
	t.Helper()
	p := filepath.Join(filepath.Dir(exe), "BUILD-INFO")
	if tag == "" {
		os.Remove(p)
		return
	}
	if err := os.WriteFile(p, []byte("llama_cpp_tag="+tag+"\nbackend=cuda\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckBuild(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "llama-server")
	muse, qwen := tierNamed(t, "muse-std"), tierNamed(t, "standard")
	for _, c := range []struct {
		tag      string
		tier     setup.Tier
		refusing string
	}{
		{"b12774", muse, "needs llama.cpp b13681 or newer; this engine bundle is llama.cpp b12774"},
		{"", muse, "this engine bundle is an unknown llama.cpp build"},
		{"b13681", muse, ""},
		{"b14000", muse, ""},
		{"", qwen, ""},
		{"b12774", qwen, ""},
	} {
		writeBuildInfo(t, exe, c.tag)
		err := checkBuild(c.tier, exe)
		if (c.refusing == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.refusing)) {
			t.Errorf("%s on %s: %v, want %q", c.tier.Name, c.tag, err, c.refusing)
		}
	}
}

// museRig is a rig for the muse-big tier, with an engine bundle that says which llama.cpp release it is
// (tag). Its model file and drafter are small files pinned as muse-big's (no file of the real size:
// Windows makes no sparse files); the other tiers keep their real pins, so that --tier auto finds the
// model's size in muse-big's pin only.
func museRig(t *testing.T, tag string) *rig {
	r := newRig(t)
	r.d.ModelPin = func(t setup.Tier) setup.Model {
		if t.Name == "muse-big" {
			t.Model.Size, t.Model.SHA256 = int64(len("GGUF")), sha256Hex("GGUF")
		}
		return t.Model
	}
	r.o.Drafter = filepath.Join(r.slot, "drafter.gguf")
	if err := os.WriteFile(r.o.Drafter, []byte("DRAFT"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.d.DraftPin = func(t setup.Tier) setup.Model {
		m := t.Draft.Model
		m.Size, m.SHA256 = int64(len("DRAFT")), sha256Hex("DRAFT")
		return m
	}
	r.o.Tier = "muse-big"
	writeBuildInfo(t, r.o.LlamaServer, tag)
	return r
}

// muse-big serves under its own model name and role, with its DFlash drafter from the file the task
// brought, which the engine's sandbox may read.
func TestMuseBigServes(t *testing.T) {
	r := museRig(t, "b13681")
	r.o.IdleExit = 300 * time.Millisecond
	var cmd engine.Command
	var s setup.EngineSettings
	newEngine := r.d.NewEngine
	r.d.NewEngine = func(c engine.Command, es setup.EngineSettings, out io.Writer, onExit func(error, time.Duration)) Engine {
		cmd, s = c, es
		return newEngine(c, es, out, onExit)
	}
	ch := r.run(context.Background())
	connected(t, r.gw)
	m := helloModel(t, r.gw)
	if m["name"] != "muse-glimmer-1.5-30b" || m["ctx"] != float64(196608) || !slices.Equal(m["roles"].([]any), []any{"agent-muse"}) {
		t.Errorf("model entry %v", m)
	}
	if res := wait(t, ch, 10*time.Second); res.Reason != ReasonIdle {
		t.Fatalf("result %+v; log:\n%s", res, r.logs())
	}
	args := strings.Join(cmd.Args, " ")
	if !strings.Contains(args, "--spec-type draft-dflash -md "+r.o.Drafter+" --spec-draft-n-max 7") || s.Spec != "dflash" {
		t.Errorf("engine arguments %s", args)
	}
	if sb := cmd.Sandbox; sb == nil || !slices.Contains(sb.Read, r.o.Drafter) {
		t.Errorf("the sandbox does not let the engine read the drafter: %+v", sb)
	}
	if logs := r.logs(); !strings.Contains(logs, "drafter file checked") || !strings.Contains(logs, "tier=muse-big") {
		t.Errorf("log:\n%s", logs)
	}
}

// A Muse tier on an engine older than the family needs is refused before the model's hash.
func TestMuseOldEngineRefused(t *testing.T) {
	r := museRig(t, "b12774")
	refused(t, r, ReasonEngine, "needs llama.cpp b13681 or newer; this engine bundle is llama.cpp b12774")
	if logs := r.logs(); strings.Contains(logs, "model file") {
		t.Errorf("the model was checked first:\n%s", logs)
	}
}

// With --tier auto, a file whose size only Muse tiers have is refused on an old engine before its hash too.
func TestMuseOldEngineRefusedAuto(t *testing.T) {
	r := museRig(t, "b12774")
	r.o.Tier = TierAuto
	refused(t, r, ReasonEngine, "needs llama.cpp b13681 or newer")
	if logs := r.logs(); strings.Contains(logs, "model file") {
		t.Errorf("the model was checked first:\n%s", logs)
	}
}

// muse-big needs its drafter: none, or one that is not the pinned file, is refused.
func TestMuseDrafterRefusals(t *testing.T) {
	r := museRig(t, "b13681")
	r.o.Drafter = ""
	refused(t, r, ReasonEngine, "was given none (--drafter)")

	r = museRig(t, "b13681")
	os.WriteFile(r.o.Drafter, []byte("not the drafter"), 0o644)
	refused(t, r, ReasonEngine, "the drafter file has 15 bytes; the muse-big tier's drafter file has ")
}

// A tier without a drafter ignores --drafter, so job.xml may name it for every work unit (BOINC resolves
// a file the work unit does not have to its own name).
func TestDrafterIgnoredWithoutOne(t *testing.T) {
	r := newRig(t)
	r.o.Drafter = "drafter.gguf" // not there
	r.o.IdleExit = 300 * time.Millisecond
	if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonIdle {
		t.Fatalf("result %+v; log:\n%s", res, r.logs())
	}
}
