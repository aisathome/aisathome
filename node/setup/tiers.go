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
var Tiers = mustTiers(tiersJSON)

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
	Tiers  []struct {
		Name        string `json:"name"`
		MinTotalMiB int    `json:"min_total_mib"`
		Quant       string `json:"quant"`
		Ctx         int    `json:"ctx"`
		KV          string `json:"kv"`
		MinFreeMiB  int    `json:"min_free_mib"`
		Alias       string `json:"alias"`
		Model       struct {
			URL    string `json:"url"`
			SHA256 string `json:"sha256"`
			Size   int64  `json:"size"`
			MD5    string `json:"md5"`
		} `json:"model"`
	} `json:"tiers"`
}

// parseTiers reads a tier table in the tiers.json format. Unknown fields are refused, so a
// misspelt one cannot leave a tier with a zero value.
func parseTiers(b []byte) ([]Tier, error) {
	var f tierFile
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&f); err != nil {
		return nil, fmt.Errorf("tiers.json: %w", err)
	}
	if f.Schema != TiersSchema {
		return nil, fmt.Errorf("tiers.json: schema %d, this code reads %d", f.Schema, TiersSchema)
	}
	if len(f.Tiers) == 0 {
		return nil, fmt.Errorf("tiers.json: no tiers")
	}
	var ts []Tier
	for _, t := range f.Tiers {
		ts = append(ts, Tier{
			Name: t.Name, MinTotalMiB: t.MinTotalMiB, Quant: t.Quant, Ctx: t.Ctx, KV: t.KV,
			MinFreeMiB: t.MinFreeMiB, Alias: t.Alias,
			Model: Model{URL: t.Model.URL, SHA256: t.Model.SHA256, Size: t.Model.Size},
		})
	}
	return ts, nil
}

func mustTiers(b []byte) []Tier {
	ts, err := parseTiers(b)
	if err != nil {
		panic(err)
	}
	return ts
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

// TierByName is the tier called name, or false.
func TierByName(name string) (Tier, bool) {
	for _, t := range Tiers {
		if t.Name == name {
			return t, true
		}
	}
	return Tier{}, false
}

// TierForTotal is the tier for a card with totalMiB of memory: the largest tier whose
// MinTotalMiB it reaches, or false when the card is too small for any.
func TierForTotal(totalMiB int) (Tier, bool) {
	var best Tier
	ok := false
	for _, t := range Tiers {
		if totalMiB >= t.MinTotalMiB && (!ok || t.MinTotalMiB > best.MinTotalMiB) {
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
