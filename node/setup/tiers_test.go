// SPDX-License-Identifier: Apache-2.0
package setup

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

func TestTierTable(t *testing.T) {
	seen := map[string]bool{}
	for i, tr := range Tiers {
		if seen[tr.Name] {
			t.Errorf("tier %q twice", tr.Name)
		}
		seen[tr.Name] = true
		if i > 0 && tr.MinTotalMiB <= Tiers[i-1].MinTotalMiB {
			t.Errorf("tiers not ordered by card size: %s after %s", tr.Name, Tiers[i-1].Name)
		}
		if tr.MinFreeMiB >= tr.MinTotalMiB {
			t.Errorf("%s: needs %d MiB free on a card of %d", tr.Name, tr.MinFreeMiB, tr.MinTotalMiB)
		}
		if !strings.HasPrefix(tr.Model.URL, hfBase) || !strings.HasSuffix(tr.Model.File(), "-"+tr.Quant+".gguf") {
			t.Errorf("%s: model %s is not the pinned repository's %s file", tr.Name, tr.Model.URL, tr.Quant)
		}
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(tr.Model.SHA256) || tr.Model.Size <= 0 {
			t.Errorf("%s: bad pin %q %d", tr.Name, tr.Model.SHA256, tr.Model.Size)
		}
		if !regexp.MustCompile(`^[A-Za-z0-9._-]+$`).MatchString(tr.Alias) {
			t.Errorf("%s: bad alias %q", tr.Name, tr.Alias)
		}
		if got, ok := TierByName(tr.Name); !ok || got.Name != tr.Name {
			t.Errorf("TierByName(%q) = %v, %v", tr.Name, got.Name, ok)
		}
	}
	if _, ok := TierByName("huge"); ok {
		t.Error("TierByName(huge) found a tier")
	}
	if got := Tiers[0].Text(); got != "UD-Q3_K_XL, 80k context" {
		t.Errorf("Text() = %q", got)
	}
	if got := Tiers[1].Model.File(); got != "Qwen3.8-27B-UD-IQ4_XS.gguf" {
		t.Errorf("File() = %q", got)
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
		}
	}
	if err := json.Unmarshal(tiersJSON, &f); err != nil {
		t.Fatal(err)
	}
	if f.Schema != TiersSchema || len(f.Tiers) != len(Tiers) {
		t.Fatalf("schema %d with %d tiers; Tiers has %d", f.Schema, len(f.Tiers), len(Tiers))
	}
	for i, tr := range f.Tiers {
		if tr.Name != Tiers[i].Name {
			t.Errorf("tier %d: %q in the file, %q in Tiers", i, tr.Name, Tiers[i].Name)
		}
		if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(tr.Model.MD5) {
			t.Errorf("%s: model md5 %q", tr.Name, tr.Model.MD5)
		}
	}
	for _, tr := range Tiers {
		if tr.Ctx <= 0 || tr.MinTotalMiB <= 0 || tr.MinFreeMiB <= 0 || tr.Quant == "" || tr.KV == "" {
			t.Errorf("%s: a field is missing: %+v", tr.Name, tr)
		}
	}

	for _, c := range []struct{ name, doc, want string }{
		{"unknown field", `{"schema": 1, "tiers": [{"name": "x", "contxt": 1}]}`, "unknown field"},
		{"other schema", `{"schema": 2, "tiers": [{"name": "x"}]}`, "schema 2"},
		{"no tiers", `{"schema": 1, "tiers": []}`, "no tiers"},
		{"not JSON", `schema: 1`, "tiers.json"},
	} {
		if _, err := parseTiers([]byte(c.doc)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", c.name, err, c.want)
		}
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
