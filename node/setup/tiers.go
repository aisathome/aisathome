// Package setup is the node's setup logic in Go: the tier table, the card choice from
// nvidia-smi, the free-memory and driver checks, the model download and the speed test. It
// is pure or HTTP-only, so it is tested without a GPU on Linux and Windows. The Windows node
// uses it; the tier table itself is data, tiers.json. The Linux installer
// (node/packaging/linux/install.sh) has its own copy in bash, and drift_test.go fails when it
// disagrees with tiers.json.
//
// SPDX-License-Identifier: Apache-2.0
package setup

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Model is a tier's model file: a pinned URL, its SHA-256 and its size in bytes.
type Model struct {
	URL    string
	SHA256 string
	Size   int64
}

// File is the model's file name, the last element of its URL.
func (m Model) File() string {
	u := m.URL
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	return u[strings.LastIndex(u, "/")+1:]
}

// Tier is one class of card: the file, context and model name its nodes serve. A tier never
// adapts to the machine: when it does not fit, the setup stops with the reason.
type Tier struct {
	Name        string // "standard" or "big", as install.sh's --tier
	MinTotalMiB int    // the smallest card (memory.total) in this tier
	Quant       string // the file's quantisation, for messages ("UD-Q3_K_XL")
	Ctx         int    // context per request (llama-server --kv-unified-per-slot)
	KV          string // KV cache type (-ctk, -ctv)
	MinFreeMiB  int    // free memory the card must have before the engine starts
	Alias       string // the model name the tier's nodes answer under
	Model       Model
	// Family is the model family ("qwen", the network's default, or "muse"): a node serves one
	// family, chosen by its setting, and takes the tier for its card from that family's tiers only.
	Family Family
	// Roles are the roles the tier's model entry announces (the gateway routes a request whose
	// model is a role to a node that announces it).
	Roles []string
	// Draft, when set, is the tier's own drafter: the tier always speculates with it (its
	// MinFreeMiB includes it), whatever the node's speculation setting.
	Draft *Drafter
}

// Family is a model family: the tiers of one family serve the same model in different sizes.
type Family string

// The families. Qwen is the default; every other family is opt-in, by a node setting.
const (
	FamilyQwen Family = "qwen"
	FamilyMuse Family = "muse"
)

// FamilyReq is what a family needs of the engine.
type FamilyReq struct {
	// MinLlamaBuild is the oldest llama.cpp release (its build number) the family's files run on;
	// 0: no requirement beyond the engine the node ships.
	MinLlamaBuild int
}

// NormFamily is the setting's family ("" is qwen), or an error for one tiers.json does not define.
func NormFamily(s string) (Family, error) {
	f := Family(strings.ToLower(strings.TrimSpace(s)))
	if f == "" {
		return FamilyQwen, nil
	}
	if _, ok := Families[f]; !ok {
		var names []string
		for _, n := range familyNames {
			names = append(names, string(n))
		}
		return "", fmt.Errorf("model family %q: must be %s", s, strings.Join(names, " or "))
	}
	return f, nil
}

// Text is the tier's file and context for messages, as install.sh's tier_text:
// "UD-Q3_K_XL, 80k context".
func (t Tier) Text() string { return fmt.Sprintf("%s, %dk context", t.Quant, t.Ctx/1024) }

// hfBase is the Hugging Face repository of the network's models, pinned to a commit (the tiers'
// files in tiers.json and the MTP draft model; TestTierTable checks the tiers').
const hfBase = "https://huggingface.co/unsloth/Qwen3.8-27B-GGUF/resolve/4ca720788d1e01f1bff70c033e0d0028fd02e502/"

// Tiers is the tier table, smallest cards first, as tiers.json defines it. The file is the one
// source of these facts: the node embeds it, install.sh's tier_* functions must match it
// (drift_test.go; see install.sh for the measurements behind each number), and deployments read it
// at the code commit they deploy. One model file per tier: the model check cannot tell close quants
// apart, so a tier never mixes files.
//
// Tiers is the default family's (qwen) tiers only: every caller that does not name a family (the
// installers, the BOINC pilot, the updater's pins, the gateway) sees the table it always saw.
// AllTiers is every family's.
var (
	AllTiers, Families, familyNames = mustTiers(tiersJSON)
	Tiers                           = FamilyTiers(FamilyQwen)
)

// FamilyTiers is family f's tiers, smallest cards first.
func FamilyTiers(f Family) []Tier {
	var ts []Tier
	for _, t := range AllTiers {
		if t.Family == f {
			ts = append(ts, t)
		}
	}
	return ts
}

// DefaultFamily is tiers.json's default_family: the family of a node whose setting names none.
var DefaultFamily = func() Family {
	var f struct {
		DefaultFamily Family `json:"default_family"`
	}
	if err := json.Unmarshal(tiersJSON, &f); err != nil || f.DefaultFamily == "" {
		panic("tiers.json: no default_family")
	}
	return f.DefaultFamily
}()

// TiersJSON is tiers.json as embedded (the release publishes the same file, for the updater).
func TiersJSON() []byte { return slices.Clone(tiersJSON) }

// tiersJSON is tiers.json, the tier table as data.
//
//go:embed tiers.json
var tiersJSON []byte

// TiersSchema is the tiers.json schema this code reads. It changes only when a field is renamed or
// removed or its meaning changes; new fields may be added without it.
const TiersSchema = 1

// tierFile is tiers.json. model.md5 is for BOINC's remote files; the node checks only the SHA-256.
type tierFile struct {
	Schema int    `json:"schema"`
	About  string `json:"about"`
	// DefaultFamily is the family a node serves when its setting names none (the release's updater
	// reads it from the release's tiers.json: a change is a move of every such node). It must equal
	// FamilyQwen, the node's own fallback, until the code follows it (TestDefaultFamily).
	DefaultFamily Family `json:"default_family"`
	// Families: what each family needs of the engine. A tier without "family" is qwen's.
	Families map[Family]struct {
		MinLlamaBuild int `json:"min_llama_build"`
	} `json:"families"`
	Tiers []struct {
		Name        string   `json:"name"`
		MinTotalMiB int      `json:"min_total_mib"`
		Quant       string   `json:"quant"`
		Ctx         int      `json:"ctx"`
		KV          string   `json:"kv"`
		MinFreeMiB  int      `json:"min_free_mib"`
		Alias       string   `json:"alias"`
		Family      Family   `json:"family"`
		Roles       []string `json:"roles"`
		Model       struct {
			URL    string `json:"url"`
			SHA256 string `json:"sha256"`
			Size   int64  `json:"size"`
			MD5    string `json:"md5"` // optional: only tiers a BOINC deployment serves need it
		} `json:"model"`
		Draft *struct {
			URL      string `json:"url"`
			SHA256   string `json:"sha256"`
			Size     int64  `json:"size"`
			MD5      string `json:"md5"`       // optional: for a BOINC work unit that carries the drafter
			SpecType string `json:"spec_type"` // --spec-type
			NMax     int    `json:"n_max"`     // --spec-draft-n-max
		} `json:"draft"`
	} `json:"tiers"`
}

// parseTiers reads a tier table in the tiers.json format. Unknown fields are refused, so a
// misspelt one cannot leave a tier with a zero value. It returns the tiers, the families and the
// family names in a fixed order (qwen first).
func parseTiers(b []byte) ([]Tier, map[Family]FamilyReq, []Family, error) {
	var f tierFile
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&f); err != nil {
		return nil, nil, nil, fmt.Errorf("tiers.json: %w", err)
	}
	if f.Schema != TiersSchema {
		return nil, nil, nil, fmt.Errorf("tiers.json: schema %d, this code reads %d", f.Schema, TiersSchema)
	}
	if len(f.Tiers) == 0 {
		return nil, nil, nil, fmt.Errorf("tiers.json: no tiers")
	}
	fams := map[Family]FamilyReq{FamilyQwen: {}}
	for name, r := range f.Families {
		if name == "" || r.MinLlamaBuild < 0 {
			return nil, nil, nil, fmt.Errorf("tiers.json: family %q: bad entry", name)
		}
		fams[name] = FamilyReq{MinLlamaBuild: r.MinLlamaBuild}
	}
	names := []Family{FamilyQwen}
	for name := range fams {
		if name != FamilyQwen {
			names = append(names, name)
		}
	}
	slices.Sort(names[1:])
	if _, ok := fams[f.DefaultFamily]; f.DefaultFamily != "" && !ok {
		return nil, nil, nil, fmt.Errorf("tiers.json: default_family %q is not in families", f.DefaultFamily)
	}
	var ts []Tier
	for _, t := range f.Tiers {
		tr := Tier{
			Name: t.Name, MinTotalMiB: t.MinTotalMiB, Quant: t.Quant, Ctx: t.Ctx, KV: t.KV,
			MinFreeMiB: t.MinFreeMiB, Alias: t.Alias, Family: t.Family, Roles: t.Roles,
			Model: Model{URL: t.Model.URL, SHA256: t.Model.SHA256, Size: t.Model.Size},
		}
		if tr.Family == "" {
			tr.Family = FamilyQwen
		}
		if _, ok := fams[tr.Family]; !ok {
			return nil, nil, nil, fmt.Errorf("tiers.json: tier %q: family %q is not in families", t.Name, t.Family)
		}
		if len(tr.Roles) == 0 {
			return nil, nil, nil, fmt.Errorf("tiers.json: tier %q: no roles", t.Name)
		}
		if dr := t.Draft; dr != nil {
			mode, ok := strings.CutPrefix(dr.SpecType, "draft-")
			if !ok || mode == "" || dr.NMax < 1 || dr.URL == "" || dr.Size <= 0 || len(dr.SHA256) != 64 {
				return nil, nil, nil, fmt.Errorf("tiers.json: tier %q: draft needs url, sha256, size, spec_type (draft-...) and n_max", t.Name)
			}
			tr.Draft = &Drafter{
				Mode: mode, SpecType: dr.SpecType, DraftMax: dr.NMax, MinBuild: fams[tr.Family].MinLlamaBuild,
				Model: Model{URL: dr.URL, SHA256: dr.SHA256, Size: dr.Size},
			}
		}
		ts = append(ts, tr)
	}
	return ts, fams, names, nil
}

func mustTiers(b []byte) ([]Tier, map[Family]FamilyReq, []Family) {
	ts, fams, names, err := parseTiers(b)
	if err != nil {
		panic(err)
	}
	return ts, fams, names
}

// The speed test (install.sh's speed_probe and min_tps): decode speed after a long prompt,
// because a short one misranks cards. Measured at 32k: RTX 4080 35.6 tokens/s, RTX 3090 35.1,
// RTX 5070 Ti 28.9, RTX 5060 Ti 13.8; a 5070 Ti with locked clocks 16.6; with Vulkan, Radeon Pro VII 18.4.
// The floor, the same for the installed node and a BOINC pilot, takes all of these.
const (
	SpeedPromptTokens = 32000
	SpeedPredict      = 256
	MinDecodeTPS      = 12.0
)

// TierByName is the default family's tier called name, or false.
func TierByName(name string) (Tier, bool) { return TierByNameIn(FamilyQwen, name) }

// TierByNameIn is family f's tier called name, or false.
func TierByNameIn(f Family, name string) (Tier, bool) {
	for _, t := range AllTiers {
		if t.Family == f && t.Name == name {
			return t, true
		}
	}
	return Tier{}, false
}

// TierByNameAll is the tier called name in any family, or false: tier names are unique across
// families (TestTierTable), so the name implies the family (the BOINC pilot's --tier).
func TierByNameAll(name string) (Tier, bool) {
	for _, t := range AllTiers {
		if t.Name == name {
			return t, true
		}
	}
	return Tier{}, false
}

// BuildTooOld reports whether an engine of llama.cpp build (0: not known) is older than family f
// needs, with the build f needs and the engine's for messages ("llama.cpp b12774", or "an unknown
// llama.cpp build"). An unknown build is too old for a family with a requirement.
func (f Family) BuildTooOld(build int) (need int, have string, old bool) {
	need = Families[f].MinLlamaBuild
	have = "an unknown llama.cpp build"
	if build > 0 {
		have = fmt.Sprintf("llama.cpp b%d", build)
	}
	return need, have, need > 0 && build < need
}

// TierForTotal is the default family's tier for a card with totalMiB of memory: the largest tier
// whose MinTotalMiB it reaches, or false when the card is too small for any.
func TierForTotal(totalMiB int) (Tier, bool) { return TierForTotalIn(FamilyQwen, totalMiB) }

// TierForTotalIn is TierForTotal over family f's tiers.
func TierForTotalIn(f Family, totalMiB int) (Tier, bool) {
	var best Tier
	ok := false
	for _, t := range AllTiers {
		if t.Family == f && totalMiB >= t.MinTotalMiB && (!ok || t.MinTotalMiB > best.MinTotalMiB) {
			best, ok = t, true
		}
	}
	return best, ok
}

// TooSmall is the refusal for a card below every tier.
func TooSmall(g GPU) error {
	return fmt.Errorf("GPU %d (%s) has %d MiB of memory; the network needs a card with 16 GB or more (standard tier: 80k context on 16 GB cards; big tier: 192k on 24 GB and more)",
		g.Index, g.Name, g.TotalMiB)
}
