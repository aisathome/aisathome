// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/aisathome/aisathome/node/setup"
)

// museTier is a tier of the bridge as the deployment makes it from node/setup/tiers.json: the node tier's
// model, and its drafter when it has one, with made-up MD5s (the node's table need not carry them).
func museTier(t *testing.T, name, app string) Tier {
	t.Helper()
	nt, ok := nodeTier(name)
	if !ok {
		t.Fatalf("node/setup/tiers.json has no tier %s", name)
	}
	tr := Tier{Name: name, App: app, Model: RemoteFile{URL: nt.Model.URL, NBytes: nt.Model.Size, MD5: strings.Repeat("c", 32)}}
	if nt.Draft != nil {
		tr.Draft = &RemoteFile{URL: nt.Draft.Model.URL, NBytes: nt.Draft.Model.Size, MD5: strings.Repeat("d", 32)}
	}
	return tr
}

// A muse-big work unit has the model and the drafter, both remote files, in the drafter template; the
// other Muse tiers' have the model alone in the ordinary template. (A Qwen tier's arguments are held
// byte for byte by TestExecToolsCreateWork and TestExecToolsCreateWorkInTheTiersApp.)
func TestExecToolsCreateWorkMuse(t *testing.T) {
	cfg := fakeProject(t, "")
	big := museTier(t, "muse-big", "pilot_muse_big")
	if big.Draft == nil {
		t.Fatal("node/setup/tiers.json's muse-big has no drafter")
	}
	if err := NewExecTools(cfg).CreateWork(ctx, "p-0123456789ab", "pc-p-0123456789ab-ff", big, 0); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{"--appname", "pilot_muse_big", "--wu_name", "p-0123456789ab", "--batch", "1",
		"--wu_template", "templates/pilot_draft_in", "--result_template", "templates/pilot_out",
		"--command_line", "--passthrough_child --tier muse-big",
		"--remote_file", big.Model.URL, strconv.FormatInt(big.Model.NBytes, 10), strings.Repeat("c", 32),
		"--remote_file", big.Draft.URL, strconv.FormatInt(big.Draft.NBytes, 10), strings.Repeat("d", 32),
		"pc-p-0123456789ab-ff", "--"}, "\n") + "\n"
	if got := argsLog(t, cfg); got != want {
		t.Errorf("create_work args for muse-big:\n%s\nwant:\n%s", got, want)
	}
	for _, c := range []struct{ tier, app string }{{"muse-std", "pilot_muse_std"}, {"muse-small", "pilot_muse_small"}} {
		cfg := fakeProject(t, "")
		tr := museTier(t, c.tier, c.app)
		if tr.Draft != nil {
			t.Fatalf("%s has a drafter in node/setup/tiers.json", c.tier)
		}
		if err := NewExecTools(cfg).CreateWork(ctx, "p-0123456789ab", "f", tr, 0); err != nil {
			t.Fatal(err)
		}
		want := strings.Join([]string{"--appname", c.app, "--wu_name", "p-0123456789ab", "--batch", "1",
			"--wu_template", "templates/pilot_in", "--result_template", "templates/pilot_out",
			"--command_line", "--passthrough_child --tier " + c.tier,
			"--remote_file", tr.Model.URL, strconv.FormatInt(tr.Model.NBytes, 10), strings.Repeat("c", 32), "f", "--"}, "\n") + "\n"
		if got := argsLog(t, cfg); got != want {
			t.Errorf("create_work args for %s:\n%s\nwant:\n%s", c.tier, got, want)
		}
	}
}

// The gateway's per-tier demand creates each Muse tier's pilots in its app; only muse-big's carry the
// drafter.
func TestTieredDemandMuse(t *testing.T) {
	r := newRig(t, func(c *Config) {
		c.App, c.Model = "", RemoteFile{}
		c.Tiers = []Tier{museTier(t, "muse-small", "pilot_muse_small"), museTier(t, "muse-std", "pilot_muse_std"),
			museTier(t, "muse-big", "pilot_muse_big")}
	})
	r.gw.demand = Demand{Wanted: 4, Tiers: map[string]TierDemand{"muse-big": {Wanted: 2}, "muse-std": {Wanted: 1}, "muse-small": {Wanted: 1}}}
	if err := r.b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	byTier := map[string]int{}
	for _, id := range r.gw.ids() {
		p := r.gw.pilots[id]
		byTier[p.Tier]++
		app, draft := r.boinc.jobs[id].App, r.boinc.drafts[id]
		if want := "pilot_" + strings.ReplaceAll(p.Tier, "-", "_"); app != want {
			t.Errorf("%s pilot %s in app %q, want %q", p.Tier, id, app, want)
		}
		if (p.Tier == "muse-big") != (draft != "") {
			t.Errorf("%s pilot %s: drafter %q", p.Tier, id, draft)
		}
	}
	if byTier["muse-big"] != 2 || byTier["muse-std"] != 1 || byTier["muse-small"] != 1 {
		t.Errorf("pilots by tier: %v", byTier)
	}
}

// A Muse tier without an MD5 (tiers.json's md5 not yet added) stops the bridge at start with a reason, and
// muse-big's drafter must be there and be tiers.json's.
func TestLoadConfigMuseTiers(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) string {
		p := filepath.Join(dir, "bridge.json")
		os.WriteFile(p, []byte(s), 0o600)
		return p
	}
	big, _ := nodeTier("muse-big")
	std, _ := nodeTier("muse-std")
	file := func(url string, size int64, md5 string) string {
		return `{"url": "` + url + `", "nbytes": ` + strconv.FormatInt(size, 10) + `, "md5": "` + md5 + `"}`
	}
	h := strings.Repeat("0", 32)
	good := `{"gateway": "https://api.example.org/", "connector": "boinc", "key_file": "/run/bridge/key",
		"project_dir": "/home/boincadm/project", "batch": 1,
		"tiers": [{"name": "muse-std", "app": "pilot_muse_std", "model": ` + file(std.Model.URL, std.Model.Size, h) + `},
			{"name": "muse-big", "app": "pilot_muse_big", "model": ` + file(big.Model.URL, big.Model.Size, h) +
		`, "draft": ` + file(big.Draft.Model.URL, big.Draft.Model.Size, h) + `}],
		"web_url": "http://apache/project"}`
	c, err := LoadConfig(write(good))
	if err != nil {
		t.Fatal(err)
	}
	if c.DraftWUTemplate != "templates/pilot_draft_in" || c.wuTemplate(c.Tiers[0]) != "templates/pilot_in" ||
		c.wuTemplate(c.Tiers[1]) != "templates/pilot_draft_in" {
		t.Errorf("templates: %+v", c)
	}
	noDraft := `, "draft": ` + file(big.Draft.Model.URL, big.Draft.Model.Size, h)
	for _, bad := range []struct{ from, to, says string }{
		{file(std.Model.URL, std.Model.Size, h), file(std.Model.URL, std.Model.Size, ""), "tiers[0] (muse-std).model.md5: missing"},
		{file(big.Draft.Model.URL, big.Draft.Model.Size, h), file(big.Draft.Model.URL, big.Draft.Model.Size, ""), "tiers[1] (muse-big).draft.md5: missing"},
		{noDraft, "", "tiers[1] (muse-big).draft: missing"},
		{file(big.Draft.Model.URL, big.Draft.Model.Size, h), file(big.Draft.Model.URL, big.Draft.Model.Size+1, h), "tiers[1] (muse-big).draft: url and nbytes"},
		{`"model": ` + file(std.Model.URL, std.Model.Size, h), `"model": ` + file(std.Model.URL, std.Model.Size, h) + noDraft, "tiers[0] (muse-std).draft: the node's tier muse-std has no drafter"},
		{`"batch": 1`, `"batch": 1, "draft_wu_template": "/abs"`, "paths relative to project_dir"},
	} {
		if !strings.Contains(good, bad.from) {
			t.Fatalf("test: %q not in the config", bad.from)
		}
		_, err := LoadConfig(write(strings.Replace(good, bad.from, bad.to, 1)))
		if err == nil || !strings.Contains(err.Error(), bad.says) {
			t.Errorf("%s: %v, want %q", bad.to, err, bad.says)
		}
	}
}

// inputTemplate is a work-unit input template (boinc/templates) as create_work reads it.
type inputTemplate struct {
	Files []struct {
		Number int       `xml:"number"`
		Sticky *struct{} `xml:"sticky"`
	} `xml:"file_info"`
	WU struct {
		Refs []struct {
			Number int    `xml:"file_number"`
			Open   string `xml:"open_name"`
		} `xml:"file_ref"`
		FpopsEst   string `xml:"rsc_fpops_est"`
		FpopsBound string `xml:"rsc_fpops_bound"`
		Memory     string `xml:"rsc_memory_bound"`
		Disk       string `xml:"rsc_disk_bound"`
		Delay      string `xml:"delay_bound"`
		Quorum     string `xml:"min_quorum"`
		Target     string `xml:"target_nresults"`
		MaxError   string `xml:"max_error_results"`
		MaxTotal   string `xml:"max_total_results"`
		MaxSuccess string `xml:"max_success_results"`
	} `xml:"workunit"`
}

func readTemplate(t *testing.T, name string) inputTemplate {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "templates", name))
	if err != nil {
		t.Fatal(err)
	}
	var it inputTemplate
	if err := xml.Unmarshal(b, &it); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return it
}

// The drafter template is pilot_in.xml with the drafter as a second sticky file and a disk bound that covers
// every drafted tier's two files with pilot_in.xml's headroom; pilot_in.xml's bound covers every other tier's
// model; and every job file hands the pilot the drafter.
func TestDraftTemplate(t *testing.T) {
	in, dr := readTemplate(t, "pilot_in.xml"), readTemplate(t, "pilot_draft_in.xml")
	num := func(s string) float64 {
		v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil || v <= 0 {
			t.Fatalf("template number %q", s)
		}
		return v
	}
	same := in.WU
	same.Refs, same.Disk = nil, ""
	other := dr.WU
	other.Refs, other.Disk = nil, ""
	if !reflect.DeepEqual(same, other) {
		t.Errorf("pilot_draft_in.xml's work unit differs from pilot_in.xml's beyond its files and disk bound:\n%+v\n%+v", other, same)
	}
	if len(dr.Files) != 3 || dr.Files[0].Sticky == nil || dr.Files[1].Sticky == nil || dr.Files[2].Sticky != nil {
		t.Errorf("pilot_draft_in.xml's files: %+v (want the model and the drafter sticky, then the credential)", dr.Files)
	}
	opens := []string{}
	for i, r := range dr.WU.Refs {
		if r.Number != i {
			t.Errorf("file_ref %d names file %d", i, r.Number)
		}
		opens = append(opens, r.Open)
	}
	if strings.Join(opens, " ") != "model.gguf drafter.gguf credential" {
		t.Errorf("pilot_draft_in.xml's open names: %v", opens)
	}
	inBound, drBound := num(in.WU.Disk), num(dr.WU.Disk)
	var largest int64
	for _, nt := range setup.AllTiers {
		if nt.Draft == nil {
			largest = max(largest, nt.Model.Size)
			if float64(nt.Model.Size) >= inBound {
				t.Errorf("pilot_in.xml's rsc_disk_bound %g does not hold tier %s's model (%d bytes)", inBound, nt.Name, nt.Model.Size)
			}
		}
	}
	headroom := inBound - float64(largest)
	drafted := 0
	for _, nt := range setup.AllTiers {
		if nt.Draft != nil {
			drafted++
			if need := float64(nt.Model.Size+nt.Draft.Model.Size) + headroom; drBound < need {
				t.Errorf("pilot_draft_in.xml's rsc_disk_bound %g: tier %s needs %g (model, drafter and pilot_in.xml's headroom %g)",
					drBound, nt.Name, need, headroom)
			}
		}
	}
	if drafted == 0 {
		t.Error("no tier in node/setup/tiers.json has a drafter")
	}
	if drBound > 25e9 {
		t.Errorf("pilot_draft_in.xml's rsc_disk_bound %g: far above what its tiers need", drBound)
	}
	for _, name := range []string{"job.xml", "job-staging.xml", "job-windows.xml", "job-windows-staging.xml"} {
		b, err := os.ReadFile(filepath.Join("..", name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), " --drafter boinc_resolve(drafter.gguf) --work-unit<") {
			t.Errorf("%s does not hand the pilot the drafter before --work-unit", name)
		}
	}
}
