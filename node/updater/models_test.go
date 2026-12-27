// SPDX-License-Identifier: Apache-2.0
package updater

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/node/manifest"
	"github.com/aisathome/aisathome/node/setup"
)

// table is a tiers.json with a qwen and a muse tier; edit changes the document's text.
func table(def string, qwenSHA, museSHA string) []byte {
	d := ""
	if def != "" {
		d = fmt.Sprintf(`"default_family": %q, `, def)
	}
	return []byte(fmt.Sprintf(`{"schema": 1, %s"newer_field": true, "tiers": [
		{"name": "big", "min_total_mib": 23000, "model": {"url": "https://h/q.gguf", "sha256": %q, "size": 10}},
		{"name": "muse-big", "family": "muse", "min_total_mib": 23000, "model": {"url": "https://h/m.gguf", "sha256": %q, "size": 20},
		 "draft": {"url": "https://h/d.gguf", "sha256": %q, "size": 5}}]}`, d, qwenSHA, museSHA, strings.Repeat("d", 64)))
}

var (
	shaA = strings.Repeat("a", 64)
	shaB = strings.Repeat("b", 64)
	shaC = strings.Repeat("c", 64)
)

func mustTable(t *testing.T, b []byte) TierTable {
	t.Helper()
	tt, err := ParseTierTable(b)
	if err != nil {
		t.Fatal(err)
	}
	return tt
}

func TestParseTierTable(t *testing.T) {
	own := mustTable(t, setup.TiersJSON())
	if own.Default != string(setup.DefaultFamily) || len(own.Family(own.Default)) != len(setup.Tiers) {
		t.Fatalf("the embedded table: default %q, %d tiers", own.Default, len(own.Family(own.Default)))
	}
	for _, tr := range setup.AllTiers {
		if len(own.Family(string(tr.Family))) == 0 {
			t.Errorf("family %s missing", tr.Family)
		}
	}
	// Before default_family and family: qwen. A newer field is no reason to refuse.
	old := mustTable(t, table("", shaA, shaB))
	if old.Default != "qwen" || len(old.Family("muse")) != 1 || len(old.Family("muse")[0].Files) != 2 {
		t.Fatalf("%+v", old)
	}
	for name, doc := range map[string]string{
		"schema":     `{"schema": 2, "tiers": [{"name": "big", "min_total_mib": 1, "model": {"url": "u", "sha256": "` + shaA + `", "size": 1}}]}`,
		"no default": `{"schema": 1, "default_family": "muse", "tiers": [{"name": "big", "min_total_mib": 1, "model": {"url": "u", "sha256": "` + shaA + `", "size": 1}}]}`,
		"twice":      `{"schema": 1, "tiers": [{"name": "big", "min_total_mib": 1, "model": {"url": "u", "sha256": "` + shaA + `", "size": 1}}, {"name": "big", "min_total_mib": 1, "model": {"url": "u", "sha256": "` + shaA + `", "size": 1}}]}`,
		"no sha":     `{"schema": 1, "tiers": [{"name": "big", "min_total_mib": 1, "model": {"url": "u", "size": 1}}]}`,
		"not JSON":   `schema: 1`,
	} {
		if _, err := ParseTierTable([]byte(doc)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestDecide(t *testing.T) {
	local := mustTable(t, table("qwen", shaA, shaB))
	fits := func([]TableTier) error { return nil }
	cases := []struct {
		name    string
		family  string
		remote  []byte
		fits    func([]TableTier) error
		move    bool
		err     string
		noFlag  bool // the MANIFEST lacks FlagFamilyMove
		noKeeps bool // the installer drops the family setting
	}{
		{"same", "", table("qwen", shaA, shaB), fits, false, "", false, false},
		{"default model changes", "", table("qwen", shaC, shaB), fits, false, "changes the qwen model (tier big)", false, false},
		{"another family's model changes", "", table("qwen", shaA, shaC), fits, false, "", false, false},
		{"own family's model changes", "muse", table("qwen", shaA, shaC), fits, false, "changes the muse model (tier muse-big)", false, false},
		{"default moves, fits", "", table("muse", shaA, shaB), fits, true, "", false, false},
		{"default moves, does not fit", "", table("muse", shaA, shaB), func([]TableTier) error { return errors.New("small card") }, false, "cannot take on its own (small card)", false, false},
		{"default moves, no fit check", "", table("muse", shaA, shaB), nil, false, "moves the default model family to muse", false, false},
		{"default moves, family set", "qwen", table("muse", shaA, shaB), fits, false, "", false, false},
		{"own family gone", "llama", table("qwen", shaA, shaB), fits, false, "no tiers", false, false},
		{"default moves, not flagged", "", table("muse", shaA, shaB), fits, false, "flag family-move", true, false},
		{"family set, installer drops it", "muse", table("qwen", shaA, shaB), fits, false, "would not keep the model family setting (muse)", false, true},
		{"no setting, installer drops settings", "", table("qwen", shaA, shaB), fits, false, "", false, true},
	}
	for _, c := range cases {
		fam := c.family
		m := &Models{Local: local, Family: func() string { return fam }, KeepsFamily: !c.noKeeps, Fits: c.fits}
		move, err := m.decide(mustTable(t, c.remote), !c.noFlag)
		if move != c.move || (c.err == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%s: move %v err %v; want %v %q", c.name, move, err, c.move, c.err)
		}
	}
}

// newRelTable is newRel with a tiers.json in its SHA256SUMS (and so in its MANIFEST). tamper: the
// release serves another tiers.json than the one SHA256SUMS lists.
func newRelTable(t *testing.T, tag string, doc []byte, tamper bool, flags ...string) rel {
	t.Helper()
	r := newRel(tag, []byte("setup"), nil)
	u := base + "/" + tag + "/"
	sums := append(append([]byte(nil), r.files[u+"SHA256SUMS"]...), []byte(hexsum(doc)+"  tiers.json\n")...)
	m, err := manifest.Parse(r.files[u+"MANIFEST"])
	if err != nil {
		t.Fatal(err)
	}
	m.SHA256SUMS.SHA256, m.SHA256SUMS.Size = hexsum(sums), int64(len(sums))
	m.Flags = flags
	r.files[u+"MANIFEST"], r.files[u+"SHA256SUMS"] = m.Marshal(), sums
	if tamper {
		doc = append(append([]byte(nil), doc...), ' ')
	}
	r.files[u+"tiers.json"] = doc
	return r
}

func TestUpdateMovesTheDefaultFamily(t *testing.T) {
	h := newHarness(t, newRelTable(t, to, table("muse", shaA, shaB), false, manifest.FlagFamilyMove))
	h.u.o.Rand = func(time.Duration) time.Duration { return 0 }
	var asked []TableTier
	h.u.o.Models = &Models{Local: mustTable(t, table("qwen", shaA, shaB)), Fits: func(ts []TableTier) error { asked = ts; return nil }}
	h.agentSays(AgentReport{Version: from, Holding: true})
	var during *pending
	h.p.onApply = func(p *platform, _ string) error {
		st, _ := h.u.load()
		during = st.Pending
		p.set(to)
		h.agentSays(AgentReport{Version: to, Holding: true, Connected: true, Speed: &SpeedResult{Version: to, OK: true, TPS: 30}})
		return nil
	}
	if _, restart := h.u.Step(context.Background()); !restart || len(h.p.applied) != 1 {
		t.Fatalf("restart %v applied %v (waiting %q)", restart, h.p.applied, h.status().Waiting)
	}
	if len(asked) != 1 || asked[0].Name != "muse-big" {
		t.Fatalf("fit asked for %+v", asked)
	}
	if during == nil || !during.Move || h.u.healthWait(during) != DefaultMoveWait {
		t.Fatalf("pending %+v", during)
	}
}

func TestTierTableMustMatchSums(t *testing.T) {
	h := newHarness(t, newRelTable(t, to, table("qwen", shaA, shaB), true))
	h.u.o.Rand = func(time.Duration) time.Duration { return 0 }
	h.u.o.Models = &Models{Local: mustTable(t, table("qwen", shaA, shaB))}
	h.u.Step(context.Background())
	if len(h.p.applied) != 0 || !strings.Contains(h.status().Waiting, "tiers.json is not the one") {
		t.Fatalf("applied %v waiting %q", h.p.applied, h.status().Waiting)
	}
	if exists(h.agent, HoldFile) || exists(h.state, "download") {
		t.Fatal("left something behind")
	}
}
