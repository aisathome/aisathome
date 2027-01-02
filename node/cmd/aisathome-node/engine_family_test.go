// SPDX-License-Identifier: Apache-2.0
package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/node/setup"
)

// fakeSizes makes fileSize answer from sizes (a missing path does not exist), so that no test writes
// multi-GB files (Truncate does not make a sparse file on Windows). sized adds one.
func fakeSizes(t *testing.T) (sized func(path string, n int64)) {
	sizes := map[string]int64{}
	old := fileSize
	fileSize = func(path string) (int64, error) {
		if n, ok := sizes[path]; ok {
			return n, nil
		}
		return 0, os.ErrNotExist
	}
	t.Cleanup(func() { fileSize = old })
	return func(path string, n int64) { sizes[path] = n }
}

// engine.model_family muse: the tier is a Muse one (named, or the largest the card reaches), the
// node announces agent-muse under the tier's name, muse-big drafts with its own DFlash file
// whatever the speculation setting, and the agent refuses an engine older than b13681, a missing
// model or draft, or a card without the tier's free memory.
func TestEngineMuseFamily(t *testing.T) {
	build := 13681
	oldBuild := engineBuild
	engineBuild = func(string) int { return build }
	t.Cleanup(func() { engineBuild = oldBuild })
	card := setup.GPU{Index: 0, UUID: "GPU-4090", Name: "NVIDIA GeForce RTX 4090", TotalMiB: 24564, FreeMiB: 23000}
	var cardErr error
	oldGPU := engineGPU
	engineGPU = func(string) (setup.GPU, error) { return card, cardErr }
	t.Cleanup(func() { engineGPU = oldGPU })
	t.Setenv("CUDA_VISIBLE_DEVICES", "")
	os.Unsetenv("CUDA_VISIBLE_DEVICES")

	big, _ := setup.TierByNameIn(setup.FamilyMuse, "muse-big")
	std, _ := setup.TierByNameIn(setup.FamilyMuse, "muse-std")
	dir := t.TempDir()
	exe := filepath.Join(dir, "llama-server")
	model := filepath.Join(dir, big.Model.File())
	draft := filepath.Join(dir, big.Draft.Model.File())
	sized := fakeSizes(t)
	sized(model, big.Model.Size)
	sized(draft, big.Draft.Model.Size)
	stdModel := filepath.Join(dir, std.Model.File())
	sized(stdModel, std.Model.Size)

	run := func(ec node.EngineConfig) (*setup.EngineSettings, node.Config, error) {
		if ec.LlamaServer == "" {
			ec.LlamaServer = exe
		}
		cfg := node.Config{Engine: &ec}
		es, err := engineSettings(&cfg, node.LinuxLayout, dir)
		return es, cfg, err
	}

	// No tier: the card's, the largest Muse tier it reaches; the engine is pinned to that card.
	es, cfg, err := run(node.EngineConfig{ModelFamily: "muse", Model: model})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(es.Env(), "CUDA_VISIBLE_DEVICES=GPU-4090") {
		t.Errorf("no pin to the checked card: %q", es.Env())
	}
	if es, _, err = run(node.EngineConfig{ModelFamily: "muse", Model: model, CUDADevice: "GPU-other"}); err != nil || !slices.Contains(es.Env(), "CUDA_VISIBLE_DEVICES=GPU-other") {
		t.Errorf("cuda_device: %q %v", es.Env(), err)
	}
	os.Setenv("CUDA_VISIBLE_DEVICES", "1")
	if es, _, err = run(node.EngineConfig{ModelFamily: "muse", Model: model}); err != nil || slices.ContainsFunc(es.Env(), func(v string) bool { return strings.HasPrefix(v, "CUDA_VISIBLE_DEVICES") }) {
		t.Errorf("CUDA_VISIBLE_DEVICES set: %q %v", es.Env(), err)
	}
	os.Unsetenv("CUDA_VISIBLE_DEVICES")
	args := es.Args()
	if i := slices.Index(args, "-md"); i < 0 || args[i+1] != draft || !slices.Contains(args, "draft-dflash") ||
		!slices.Contains(args, "muse-glimmer-1.5-30b") {
		t.Errorf("muse-big command %q", args)
	}
	if len(cfg.Models) != 1 || cfg.Models[0].Name != "muse-glimmer-1.5-30b" || !slices.Equal(cfg.Models[0].Roles, []string{"agent-muse"}) ||
		cfg.Models[0].Ctx != 196608 || cfg.Preset != "muse-big: 1 x 196608 tokens, KV q8_0, speculation dflash" {
		t.Errorf("config from the engine: %+v", cfg)
	}

	// A named tier; a 16 GB card picks muse-std; off is the same as no speculation setting.
	if es, _, err = run(node.EngineConfig{ModelFamily: "muse", Tier: "muse-big", Model: model, Speculation: "off"}); err != nil || !slices.Contains(es.Args(), "draft-dflash") {
		t.Errorf("named muse-big: %v", err)
	}
	card.TotalMiB, card.FreeMiB = 16303, 15000
	if es, cfg, err = run(node.EngineConfig{ModelFamily: "MUSE", Model: stdModel}); err != nil || cfg.Models[0].Name != "muse-glimmer-1.5-30b-iq3" ||
		slices.Contains(es.Args(), "--spec-type") {
		t.Errorf("16 GB card: %+v %v", cfg.Models, err)
	}
	card.TotalMiB, card.FreeMiB = 24564, 23000

	for name, c := range map[string]struct {
		ec    node.EngineConfig
		build int
		want  string
	}{
		"qwen tier in muse":      {node.EngineConfig{ModelFamily: "muse", Tier: "big", Model: model}, 13681, `must be muse-small or muse-std or muse-big`},
		"muse tier without it":   {node.EngineConfig{Tier: "muse-big", Model: model}, 13681, "set engine.model_family to muse"},
		"unknown family":         {node.EngineConfig{ModelFamily: "llama", Tier: "big", Model: model}, 13681, "must be qwen or muse"},
		"old engine":             {node.EngineConfig{ModelFamily: "muse", Model: model}, 12774, "needs llama.cpp b13681 or newer"},
		"unknown build":          {node.EngineConfig{ModelFamily: "muse", Model: model}, 0, "unknown llama.cpp build"},
		"speculation set":        {node.EngineConfig{ModelFamily: "muse", Model: model, Speculation: "dflash2"}, 13681, "own drafter"},
		"no model":               {node.EngineConfig{ModelFamily: "muse", Model: filepath.Join(dir, "none.gguf")}, 13681, "fetch-model -tier muse-big"},
		"wrong model":            {node.EngineConfig{ModelFamily: "muse", Model: stdModel}, 13681, "not the muse-big tier's pinned file"},
		"no draft":               {node.EngineConfig{ModelFamily: "muse", Model: model, DraftModel: filepath.Join(dir, "none.gguf")}, 13681, "pinned draft model"},
		"muse std on a big card": {node.EngineConfig{ModelFamily: "muse", Tier: "muse-std", Model: model}, 13681, "not the muse-std tier's pinned file"},
		"muse big on 20 GB":      {node.EngineConfig{ModelFamily: "muse", Tier: "muse-big", Model: model}, 13681, "needs a card of 23000 MiB"},
	} {
		build = c.build
		if name == "muse big on 20 GB" { // with the free memory muse-big asks for, but not its card size
			card.TotalMiB, card.FreeMiB = 20470, 19000
		}
		if _, _, err := run(c.ec); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		card.TotalMiB, card.FreeMiB = 24564, 23000
	}
	build = 13681

	// The card: the tier's free memory (its drafter included) exactly; one MiB less, a card below
	// every Muse tier, or no reading of the card is refused.
	card.FreeMiB = big.MinFreeMiB
	if _, _, err = run(node.EngineConfig{ModelFamily: "muse", Model: model}); err != nil {
		t.Errorf("exactly enough free memory: %v", err)
	}
	card.FreeMiB = big.MinFreeMiB - 1
	if _, _, err = run(node.EngineConfig{ModelFamily: "muse", Model: model}); err == nil || !strings.Contains(err.Error(), "needs 18900 MiB free") {
		t.Errorf("too little free memory: %v", err)
	}
	card.TotalMiB, card.FreeMiB = 8192, 8000
	if _, _, err = run(node.EngineConfig{ModelFamily: "muse", Model: model}); err == nil || !strings.Contains(err.Error(), "smallest tier, muse-small, needs 11500") {
		t.Errorf("small card: %v", err)
	}
	card.TotalMiB, card.FreeMiB, cardErr = 24564, 23000, setup.ErrNoSMI
	if _, _, err = run(node.EngineConfig{ModelFamily: "muse", Model: model}); err == nil || !strings.Contains(err.Error(), "cannot read the GPU's free memory") {
		t.Errorf("no nvidia-smi: %v", err)
	}
	cardErr = nil

	// The default engine of a family with a folder of its own (the Windows installer's engine-muse): the
	// agent runs it, not the default family's engine.
	famLayout := node.LinuxLayout
	famLayout.EngineProgram, famLayout.FamilyEngineDir = `engine\llama-server.exe`, "engine-"
	museExe := filepath.Join(dir, famLayout.EngineProgramFor("muse"))
	if runtime.GOOS == "windows" {
		// There the build is the installer's pin for the family (b13681), read without running it; an
		// installation without the folder (an older installer) is refused with what to do.
		engineBuild = func(string) int { t.Error("engineBuild called for the installer's engine"); return 0 }
		cfg := node.Config{Engine: &node.EngineConfig{ModelFamily: "muse", Model: model}}
		if _, err := engineSettings(&cfg, famLayout, dir); err == nil || !strings.Contains(err.Error(), "has no engine for it") {
			t.Errorf("windows without the Muse engine: %v", err)
		}
		if err := os.MkdirAll(filepath.Dir(museExe), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(museExe, []byte("exe"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg = node.Config{Engine: &node.EngineConfig{ModelFamily: "muse", Model: model}}
	if es, err := engineSettings(&cfg, famLayout, dir); err != nil || es.Exe != museExe {
		t.Errorf("the family's own engine: %v %+v", err, es)
	}
	if runtime.GOOS == "windows" {
		if got := llamaBuild(&node.EngineConfig{ModelFamily: "muse"}, museExe); got != 13681 {
			t.Errorf("windows muse build %d", got)
		}
		if got := llamaBuild(&node.EngineConfig{}, "x"); got != 12774 {
			t.Errorf("windows qwen build %d", got)
		}
	}
}

// The default family never reads the card or the engine's build for a plain command: what
// node.json without model_family did before, it still does.
func TestEngineQwenFamilyUnchanged(t *testing.T) {
	oldBuild, oldGPU := engineBuild, engineGPU
	engineBuild = func(string) int { t.Error("engineBuild called"); return 0 }
	engineGPU = func(string) (setup.GPU, error) { t.Error("engineGPU called"); return setup.GPU{}, errors.New("no") }
	t.Cleanup(func() { engineBuild, engineGPU = oldBuild, oldGPU })
	for _, fam := range []string{"", "qwen"} {
		for _, name := range []string{"standard", "big"} {
			tier, _ := setup.TierByName(name)
			cfg := node.Config{Engine: &node.EngineConfig{Tier: name, ModelFamily: fam, LlamaServer: "/opt/ls", Model: "/m/model.gguf"}}
			es, err := engineSettings(&cfg, node.LinuxLayout, "/opt")
			if err != nil {
				t.Fatal(err)
			}
			want := tier.Engine(es.Exe, es.Model)
			if !slices.Equal(es.Args(), want.Args()) || slices.Contains(es.Args(), "--spec-type") || len(cfg.Models) != 1 ||
				cfg.Models[0].Name != tier.Alias || !slices.Equal(cfg.Models[0].Roles, []string{"deep", "agent"}) {
				t.Errorf("%q/%s: %q %+v", fam, name, es.Args(), cfg.Models)
			}
		}
	}
	cfg := node.Config{Engine: &node.EngineConfig{Model: "/m"}}
	if _, err := engineSettings(&cfg, node.LinuxLayout, "/opt"); err == nil || !strings.Contains(err.Error(), `engine.tier "": must be standard or big`) {
		t.Errorf("no tier: %v", err)
	}
}

// fetch-model downloads the tier's model and, for muse-big, its drafter, into the folder under
// their own names.
func TestFetchModel(t *testing.T) {
	var got []string
	old := fetchModelDownload
	fetchModelDownload = func(_ context.Context, m setup.Model, dest string, _ setup.DownloadOptions) error {
		got = append(got, m.SHA256+" "+dest)
		return nil
	}
	t.Cleanup(func() { fetchModelDownload = old })
	dir := t.TempDir()
	var out, errb bytes.Buffer
	if code := runFetchModel([]string{"-tier", "muse-big", "-dir", dir}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	big, _ := setup.TierByNameIn(setup.FamilyMuse, "muse-big")
	want := []string{
		big.Model.SHA256 + " " + filepath.Join(dir, "Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf"),
		big.Draft.Model.SHA256 + " " + filepath.Join(dir, "dflash-Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf"),
	}
	if !slices.Equal(got, want) || !strings.Contains(out.String(), "serves as muse-glimmer-1.5-30b") {
		t.Errorf("downloads %q, output %s", got, out.String())
	}
	got = nil
	if code := runFetchModel([]string{"-tier", "muse-small", "-dir", dir}, &out, &errb); code != 0 || len(got) != 1 ||
		!strings.HasSuffix(got[0], "Muse-Glimmer-1.5-30B-IQ2_XXS.gguf") {
		t.Errorf("muse-small: %d %q", code, got)
	}
	for _, args := range [][]string{{"-tier", "huge", "-dir", dir}, {"-tier", "big"}, {}} {
		if code := runFetchModel(args, &out, &errb); code != 2 {
			t.Errorf("%q: exit %d", args, code)
		}
	}
	fetchModelDownload = func(context.Context, setup.Model, string, setup.DownloadOptions) error {
		return errors.New("sha256 mismatch")
	}
	if code := runFetchModel([]string{"-tier", "muse-std", "-dir", dir}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "sha256 mismatch") {
		t.Errorf("failed download: exit %d, %s", code, errb.String())
	}
}
