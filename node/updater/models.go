// SPDX-License-Identifier: Apache-2.0
package updater

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/aisathome/aisathome/node/manifest"
)

// TierTableFile is the release file with the release's tier table (node/setup/tiers.json): SHA256SUMS
// lists it, so the signed MANIFEST covers it. Releases before it have none.
const TierTableFile = "tiers.json"

// tierTableLimit caps its download.
const tierTableLimit = 1 << 20

// TierTable is a release's tier table, as far as an updater needs it. It is read leniently (a newer
// release may add fields), unlike the node's own reading of the table it embeds.
type TierTable struct {
	Default string // the family of a node whose setting names none
	Tiers   []TableTier
}

// TableTier is one tier: its family, the card it needs and the files it downloads (model, draft).
type TableTier struct {
	Name        string
	Family      string
	MinTotalMiB int
	Files       []TableFile
}

// TableFile is a model file a tier downloads.
type TableFile struct {
	URL    string
	SHA256 string
	Size   int64
}

// Name is the file's name (the last part of its URL).
func (f TableFile) Name() string { return f.URL[strings.LastIndexByte(f.URL, '/')+1:] }

// tableSchema is the tiers.json schema an updater reads (setup.TiersSchema).
const tableSchema = 1

// ParseTierTable reads a tiers.json. A tier without a family is "qwen", and a table without a
// default_family has "qwen" as its default: the tables before both fields.
func ParseTierTable(b []byte) (TierTable, error) {
	var f struct {
		Schema        int    `json:"schema"`
		DefaultFamily string `json:"default_family"`
		Tiers         []struct {
			Name        string `json:"name"`
			Family      string `json:"family"`
			MinTotalMiB int    `json:"min_total_mib"`
			Model       struct {
				URL    string `json:"url"`
				SHA256 string `json:"sha256"`
				Size   int64  `json:"size"`
			} `json:"model"`
			Draft *struct {
				URL    string `json:"url"`
				SHA256 string `json:"sha256"`
				Size   int64  `json:"size"`
			} `json:"draft"`
		} `json:"tiers"`
	}
	if err := json.NewDecoder(bytes.NewReader(b)).Decode(&f); err != nil {
		return TierTable{}, fmt.Errorf("tiers.json: %w", err)
	}
	if f.Schema != tableSchema {
		return TierTable{}, fmt.Errorf("tiers.json: schema %d, this updater reads %d", f.Schema, tableSchema)
	}
	t := TierTable{Default: f.DefaultFamily}
	if t.Default == "" {
		t.Default = "qwen"
	}
	names := map[string]bool{}
	for _, x := range f.Tiers {
		tt := TableTier{Name: x.Name, Family: x.Family, MinTotalMiB: x.MinTotalMiB}
		if tt.Family == "" {
			tt.Family = "qwen"
		}
		if tt.Name == "" || names[tt.Name] || tt.MinTotalMiB <= 0 {
			return TierTable{}, fmt.Errorf("tiers.json: tier %q: no name, twice, or no min_total_mib", x.Name)
		}
		names[tt.Name] = true
		files := []TableFile{{URL: x.Model.URL, SHA256: x.Model.SHA256, Size: x.Model.Size}}
		if d := x.Draft; d != nil {
			files = append(files, TableFile{URL: d.URL, SHA256: d.SHA256, Size: d.Size})
		}
		for _, f := range files {
			if len(f.SHA256) != 64 || f.Size <= 0 || f.URL == "" {
				return TierTable{}, fmt.Errorf("tiers.json: tier %q: a file without url, sha256 or size", x.Name)
			}
		}
		tt.Files = files
		t.Tiers = append(t.Tiers, tt)
	}
	if len(t.Family(t.Default)) == 0 {
		return TierTable{}, fmt.Errorf("tiers.json: no tier of the default family %q", t.Default)
	}
	return t, nil
}

// Family is family f's tiers, in the table's order (smallest cards first).
func (t TierTable) Family(f string) []TableTier {
	var out []TableTier
	for _, x := range t.Tiers {
		if x.Family == f {
			out = append(out, x)
		}
	}
	return out
}

// Models says which models this node serves, so that the updater installs on its own only a release
// that keeps them, or one that moves the default family to a family this node can take.
type Models struct {
	// Local is this release's tier table (the node's embedded tiers.json).
	Local TierTable
	// Family reads the node's setting (engine.model_family) at each check; "" follows the default
	// family. Nil: always "".
	Family func() string
	// KeepsFamily: the platform's installer keeps a family setting through an update (Windows keeps
	// node.json; Linux install.sh writes a new one). Without it a node with a setting updates by hand.
	KeepsFamily bool
	// Fits says whether this node can take one of the family's tiers (its card reaches one, the disk
	// holds the files): nil, or why not. Asked only when the default family moves.
	Fits func(tiers []TableTier) error
}

// decide is the update's model step against the release's table: nil (the same models), or why it is
// an update by hand. move: the release moves this node to another family (the default moved), which
// downloads new files. flagged: the release's MANIFEST has manifest.FlagFamilyMove (its installers carry
// out a move).
func (m *Models) decide(remote TierTable, flagged bool) (move bool, err error) {
	fam := ""
	if m.Family != nil {
		fam = m.Family()
	}
	if fam != "" && !m.KeepsFamily {
		return false, fmt.Errorf("would not keep the model family setting (%s) of this node", fam)
	}
	if fam == "" {
		fam = remote.Default
		if fam != m.Local.Default {
			tiers := remote.Family(fam)
			if !flagged {
				return false, fmt.Errorf("moves the default model family to %s without saying its installers carry out the move (flag %s)", fam, manifest.FlagFamilyMove)
			}
			if m.Fits == nil {
				return false, fmt.Errorf("moves the default model family to %s", fam)
			}
			if err := m.Fits(tiers); err != nil {
				return false, fmt.Errorf("moves the default model family to %s, which this node cannot take on its own (%v)", fam, err)
			}
			return true, nil
		}
	}
	if why := tierChange(m.Local.Family(fam), remote.Family(fam)); why != "" {
		return false, fmt.Errorf("changes the %s model (%s)", fam, why)
	}
	return false, nil
}

// tierChange says how two releases' tiers of one family differ in their files ("" = the same).
func tierChange(old, new []TableTier) string {
	key := func(t TableTier) string {
		var s []string
		for _, f := range t.Files {
			s = append(s, strings.ToLower(f.SHA256))
		}
		return strings.Join(s, " ")
	}
	was := map[string]string{}
	for _, t := range old {
		was[t.Name] = key(t)
	}
	var names []string
	for _, t := range new {
		k, ok := was[t.Name]
		if !ok || k != key(t) {
			names = append(names, "tier "+t.Name)
		}
		delete(was, t.Name)
	}
	for name := range was {
		names = append(names, "no tier "+name)
	}
	if len(names) == 0 && len(new) == 0 {
		return "no tiers"
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}
