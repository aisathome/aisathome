// SPDX-License-Identifier: Apache-2.0
package setup

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestTierTable(t *testing.T) {
	seen, aliases := map[string]bool{}, map[string]bool{}
	last := map[Family]Tier{}
	for _, tr := range AllTiers {
		if seen[tr.Name] {
			t.Errorf("tier %q twice", tr.Name)
		}
		seen[tr.Name] = true
		// The gateway maps a model name to its tier (one file per name), across families.
		if aliases[tr.Alias] {
			t.Errorf("alias %q twice", tr.Alias)
		}
		aliases[tr.Alias] = true
		if p, ok := last[tr.Family]; ok && tr.MinTotalMiB <= p.MinTotalMiB {
			t.Errorf("tiers not ordered by card size: %s after %s", tr.Name, p.Name)
		}
		last[tr.Family] = tr
		if _, ok := Families[tr.Family]; !ok {
			t.Errorf("%s: family %q", tr.Name, tr.Family)
		}
		if tr.MinFreeMiB >= tr.MinTotalMiB {
			t.Errorf("%s: needs %d MiB free on a card of %d", tr.Name, tr.MinFreeMiB, tr.MinTotalMiB)
		}
		if tr.Family == FamilyQwen && (!strings.HasPrefix(tr.Model.URL, hfBase) || !strings.HasSuffix(tr.Model.File(), "-"+tr.Quant+".gguf")) {
			t.Errorf("%s: model %s is not the pinned repository's %s file", tr.Name, tr.Model.URL, tr.Quant)
		}
		pinned := regexp.MustCompile(`^https://huggingface\.co/[^/]+/[^/]+/resolve/[0-9a-f]{40}/`)
		if !pinned.MatchString(tr.Model.URL) || !strings.HasSuffix(tr.Model.File(), "-"+tr.Quant+".gguf") {
			t.Errorf("%s: model %s is not a %s file pinned to a commit", tr.Name, tr.Model.URL, tr.Quant)
		}
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(tr.Model.SHA256) || tr.Model.Size <= 0 {
			t.Errorf("%s: bad pin %q %d", tr.Name, tr.Model.SHA256, tr.Model.Size)
		}
		if d := tr.Draft; d != nil && (!pinned.MatchString(d.Model.URL) || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(d.Model.SHA256) ||
			d.Model.Size <= 0 || d.MinBuild != Families[tr.Family].MinLlamaBuild) {
			t.Errorf("%s: bad draft %+v", tr.Name, d)
		}
		if !regexp.MustCompile(`^[A-Za-z0-9._-]+$`).MatchString(tr.Alias) {
			t.Errorf("%s: bad alias %q", tr.Name, tr.Alias)
		}
		if got, ok := TierByNameIn(tr.Family, tr.Name); !ok || got.Name != tr.Name {
			t.Errorf("TierByNameIn(%q, %q) = %v, %v", tr.Family, tr.Name, got.Name, ok)
		}
		if _, ok := TierByName(tr.Name); ok != (tr.Family == FamilyQwen) {
			t.Errorf("TierByName(%q): found %v; only the default family's tiers", tr.Name, ok)
		}
		if got, ok := TierByNameAll(tr.Name); !ok || got.Name != tr.Name || got.Family != tr.Family {
			t.Errorf("TierByNameAll(%q) = %v of %v, %v", tr.Name, got.Name, got.Family, ok)
		}
	}
	if _, ok := TierByName("huge"); ok {
		t.Error("TierByName(huge) found a tier")
	}
	if _, ok := TierByNameAll("huge"); ok {
		t.Error("TierByNameAll(huge) found a tier")
	}
	if got := Tiers[0].Text(); got != "UD-Q3_K_XL, 80k context" {
		t.Errorf("Text() = %q", got)
	}
	if got := Tiers[1].Model.File(); got != "Qwen3.8-27B-UD-IQ4_XS.gguf" {
		t.Errorf("File() = %q", got)
	}
}

// The default family is the table every caller without a family sees: Qwen's two tiers, as before
// the families, announcing deep and agent, with no drafter of their own.
func TestQwenTiersUnchanged(t *testing.T) {
	var names []string
	for _, tr := range Tiers {
		names = append(names, tr.Name)
		if tr.Family != FamilyQwen || !slices.Equal(tr.Roles, []string{"deep", "agent"}) || tr.Draft != nil {
			t.Errorf("%s: family %q, roles %q, draft %v", tr.Name, tr.Family, tr.Roles, tr.Draft)
		}
	}
	if !slices.Equal(names, []string{"standard", "big"}) || Families[FamilyQwen].MinLlamaBuild != 0 {
		t.Errorf("default tiers %q, requirement %+v", names, Families[FamilyQwen])
	}
}

// The Muse family: three tiers, announcing only agent-muse (so the network's "agent" traffic never
// reaches them), on llama.cpp b13681 or newer; only the 24 GB tier has a drafter, DFlash.
func TestMuseTiers(t *testing.T) {
	for _, c := range []struct {
		name, alias, quant string
		ctx, minTotal      int
		draft              bool
	}{
		{"muse-small", "muse-glimmer-1.5-30b-iq2", "IQ2_XXS", 81920, 11500, false},
		{"muse-std", "muse-glimmer-1.5-30b-iq3", "UD-IQ3_M", 81920, 15500, false},
		{"muse-big", "muse-glimmer-1.5-30b", "INT4-Q4_K", 196608, 23000, true},
	} {
		tr, ok := TierByNameIn(FamilyMuse, c.name)
		if !ok || tr.Alias != c.alias || tr.Quant != c.quant || tr.Ctx != c.ctx || tr.MinTotalMiB != c.minTotal || tr.KV != "q8_0" ||
			!slices.Equal(tr.Roles, []string{"agent-muse"}) || (tr.Draft != nil) != c.draft {
			t.Errorf("%s: %+v", c.name, tr)
		}
	}
	big, _ := TierByNameIn(FamilyMuse, "muse-big")
	if d := big.Draft; d.Mode != "dflash" || d.SpecType != "draft-dflash" || d.DraftMax != 7 || d.MinBuild != 13681 ||
		d.Model.File() != "dflash-Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf" {
		t.Errorf("muse-big draft %+v", d)
	}
	if len(FamilyTiers(FamilyMuse)) != 3 || Families[FamilyMuse].MinLlamaBuild != 13681 {
		t.Errorf("muse family: %d tiers, %+v", len(FamilyTiers(FamilyMuse)), Families[FamilyMuse])
	}
}

func TestNormFamily(t *testing.T) {
	for in, want := range map[string]Family{"": FamilyQwen, "qwen": FamilyQwen, " Muse ": FamilyMuse} {
		if got, err := NormFamily(in); err != nil || got != want {
			t.Errorf("NormFamily(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := NormFamily("llama"); err == nil || !strings.Contains(err.Error(), "must be qwen or muse") {
		t.Errorf("unknown family: %v", err)
	}
}

// tiers.json is the published tier table: deployments read it as data, so every tier must carry
// the fields they use (the BOINC model's MD5 among them), and the parser must refuse what it does
// not know rather than read a zero.
func TestTiersJSON(t *testing.T) {
	var f struct {
		Schema int
		Tiers  []struct {
			Name  string
			Model struct{ MD5 string }
			Draft *struct{ MD5 string }
		}
	}
	if err := json.Unmarshal(tiersJSON, &f); err != nil {
		t.Fatal(err)
	}
	if f.Schema != TiersSchema || len(f.Tiers) != len(AllTiers) {
		t.Fatalf("schema %d with %d tiers; AllTiers has %d", f.Schema, len(f.Tiers), len(AllTiers))
	}
	for i, tr := range f.Tiers {
		if tr.Name != AllTiers[i].Name {
			t.Errorf("tier %d: %q in the file, %q in AllTiers", i, tr.Name, AllTiers[i].Name)
		}
		// Every tier is a BOINC tier, so every model file and drafter has its MD5.
		md5 := regexp.MustCompile(`^[0-9a-f]{32}$`)
		if !md5.MatchString(tr.Model.MD5) {
			t.Errorf("%s: model md5 %q", tr.Name, tr.Model.MD5)
		}
		if tr.Draft != nil && !md5.MatchString(tr.Draft.MD5) {
			t.Errorf("%s: draft md5 %q", tr.Name, tr.Draft.MD5)
		}
	}
	for _, tr := range AllTiers {
		if tr.Ctx <= 0 || tr.MinTotalMiB <= 0 || tr.MinFreeMiB <= 0 || tr.Quant == "" || tr.KV == "" {
			t.Errorf("%s: a field is missing: %+v", tr.Name, tr)
		}
	}

	for _, c := range []struct{ name, doc, want string }{
		{"unknown field", `{"schema": 1, "tiers": [{"name": "x", "contxt": 1}]}`, "unknown field"},
		{"other schema", `{"schema": 2, "tiers": [{"name": "x"}]}`, "schema 2"},
		{"no tiers", `{"schema": 1, "tiers": []}`, "no tiers"},
		{"not JSON", `schema: 1`, "tiers.json"},
		{"unknown family", `{"schema": 1, "tiers": [{"name": "x", "family": "llama", "roles": ["a"]}]}`, "not in families"},
		{"no roles", `{"schema": 1, "tiers": [{"name": "x"}]}`, "no roles"},
		{"unknown default family", `{"schema": 1, "default_family": "llama", "tiers": [{"name": "x", "roles": ["a"]}]}`, "default_family"},
		{"bad draft", `{"schema": 1, "tiers": [{"name": "x", "roles": ["a"], "draft": {"url": "u", "spec_type": "dflash", "n_max": 7}}]}`, "draft needs"},
		{"draft field", `{"schema": 1, "tiers": [{"name": "x", "roles": ["a"], "draft": {"nmax": 7}}]}`, "unknown field"},
	} {
		if _, _, _, err := parseTiers([]byte(c.doc)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", c.name, err, c.want)
		}
	}
}

// A family's own table: the largest of its tiers the card reaches; a card too small for every Muse
// tier has none, whatever Qwen's table says.
func TestTierForTotalIn(t *testing.T) {
	for _, c := range []struct {
		mib  int
		want string
	}{
		{8192, ""}, {11499, ""}, {11500, "muse-small"}, {12288, "muse-small"}, {15499, "muse-small"},
		{15500, "muse-std"}, {16376, "muse-std"}, {22999, "muse-std"}, {23000, "muse-big"}, {24564, "muse-big"}, {32607, "muse-big"},
	} {
		got, ok := TierForTotalIn(FamilyMuse, c.mib)
		if got.Name != c.want || ok != (c.want != "") {
			t.Errorf("TierForTotalIn(muse, %d) = %q, %v; want %q", c.mib, got.Name, ok, c.want)
		}
	}
	if got, ok := TierForTotalIn("llama", 24564); ok {
		t.Errorf("unknown family: %q", got.Name)
	}
}

func TestTierForTotal(t *testing.T) {
	for _, c := range []struct {
		mib  int
		want string
	}{
		{0, ""}, {8192, ""}, {12288, ""}, {15499, ""},
		{15500, "standard"}, {15839, "standard"}, {16303, "standard"}, {16376, "standard"}, {22999, "standard"},
		{23000, "big"}, {24564, "big"}, {32607, "big"}, {81920, "big"},
	} {
		got, ok := TierForTotal(c.mib)
		if got.Name != c.want || ok != (c.want != "") {
			t.Errorf("TierForTotal(%d) = %q, %v; want %q", c.mib, got.Name, ok, c.want)
		}
	}
}

// The pinned llama.cpp zips: one release, https, a SHA-256 and a size each.
func TestWindowsLlamaPins(t *testing.T) {
	b := WindowsLlama
	if !regexp.MustCompile(`^b[0-9]+$`).MatchString(b.Tag) || !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(b.Commit) || len(b.Files) == 0 {
		t.Fatalf("build %+v", b)
	}
	for _, f := range b.Files {
		if !strings.HasPrefix(f.URL, llamaRelease+b.Tag+"/") || !strings.HasSuffix(f.URL, ".zip") ||
			!regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(f.SHA256) || f.Size <= 0 {
			t.Errorf("bad pin %+v", f)
		}
	}
	for _, v := range []LlamaBuild{LinuxVulkanLlama, WindowsVulkanLlama} {
		if v.GPU != Vulkan || v.Tag != b.Tag || v.Commit != b.Commit || len(v.Files) != 1 {
			t.Fatalf("build %+v", v)
		}
		if f := v.Files[0]; !strings.HasPrefix(f.URL, llamaRelease+b.Tag+"/llama-"+b.Tag+"-") || !strings.Contains(f.URL, "vulkan-x64") ||
			!regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(f.SHA256) || f.Size <= 0 {
			t.Errorf("bad pin %+v", f)
		}
	}
	if b.Driver.CUDA != "12.4" || !strings.Contains(b.Files[0].File(), "cuda-12.4") {
		t.Errorf("driver requirement for CUDA %s, files %v", b.Driver.CUDA, b.Files)
	}
}

// The Windows installer carries the CUDA runtime DLLs once, for every family's engine
// (node/packaging/windows/build-installer.ps1), which holds only while each family's CUDA build pins
// the same runtime zip. A pin that needs another runtime must change the installer first.
func TestWindowsFamiliesShareCUDARuntime(t *testing.T) {
	runtime := func(b LlamaBuild) Model {
		var rt []Model
		for _, f := range b.Files {
			if strings.HasPrefix(f.File(), "cudart-") {
				rt = append(rt, f)
			}
		}
		if len(rt) != 1 {
			t.Fatalf("%s: %d CUDA runtime zips, want 1: %v", b.Name, len(rt), b.Files)
		}
		return rt[0]
	}
	want := runtime(WindowsFamilyLlama(FamilyQwen))
	for _, f := range []Family{FamilyMuse} {
		if got := runtime(WindowsFamilyLlama(f)); got.SHA256 != want.SHA256 || got.Size != want.Size {
			t.Errorf("family %s: CUDA runtime %s (%s), the default family's %s (%s); the installer ships one",
				f, got.File(), got.SHA256, want.File(), want.SHA256)
		}
	}
}

// The node falls back to FamilyQwen when its setting names no family; tiers.json says which family that
// is for the release's updater. The two must agree (a move of the default changes both, and install.sh).
func TestDefaultFamily(t *testing.T) {
	if DefaultFamily != FamilyQwen {
		t.Fatalf("tiers.json default_family %q, the node falls back to %q", DefaultFamily, FamilyQwen)
	}
	if f, err := NormFamily(""); err != nil || f != DefaultFamily {
		t.Fatalf("NormFamily(\"\") = %q, %v", f, err)
	}
	if len(Tiers) == 0 || Tiers[0].Family != DefaultFamily {
		t.Fatalf("Tiers is not the default family's: %+v", Tiers)
	}
}

func TestBuildTooOld(t *testing.T) {
	for _, c := range []struct {
		f     Family
		build int
		have  string
		old   bool
	}{
		{FamilyMuse, 12774, "llama.cpp b12774", true},
		{FamilyMuse, 0, "an unknown llama.cpp build", true},
		{FamilyMuse, Families[FamilyMuse].MinLlamaBuild, "", false},
		{FamilyQwen, 0, "", false},
	} {
		need, have, old := c.f.BuildTooOld(c.build)
		if old != c.old || need != Families[c.f].MinLlamaBuild || (c.have != "" && have != c.have) {
			t.Errorf("%s at %d: %d %q %v", c.f, c.build, need, have, old)
		}
	}
}
