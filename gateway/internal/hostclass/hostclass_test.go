// SPDX-License-Identifier: Apache-2.0
package hostclass

import (
	"reflect"
	"strings"
	"testing"
)

// A class comes from what was reported: the tier's file by the model name, the backend from the report, the
// plan class or the card's vendor, the OS family, the memory band, and the engine from the build, the app
// version or the node software. Anything not reported is unknown.
func TestClassDerivation(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		r    Report
		want Class
	}{
		"nothing reported": {Report{Node: "p-0123456789ab"},
			Class{KindPilot, Unknown, Unknown, Unknown, Unknown, Unknown, Unknown, Unknown}},
		"a pilot with its node software only": {Report{Node: "p-0123456789ab", Model: "qwen3.8-27b-q3", Agent: "aisathome-node/0.11.0"},
			Class{KindPilot, "qwen3.8-27b-q3", "UD-Q3_K_XL", Unknown, Unknown, Unknown, Unknown, "node 0.11.0"}},
		"a BOINC AMD host": {Report{Node: "p-0123456789ab", Model: "qwen3.8-27b-q3", OS: "Microsoft Windows", GPU: "AMD  Radeon RX 7800 XT",
			VRAMMiB: 16368, PlanClass: "amd_std", AppVersion: "113", Agent: "aisathome-node/0.11.0"},
			Class{KindPilot, "qwen3.8-27b-q3", "UD-Q3_K_XL", "vulkan", "windows", "16-23 GB", "AMD Radeon RX 7800 XT", "app 113"}},
		"the plan class over the card": {Report{Node: "n-1", Model: "qwen3.8-27b", GPU: "NVIDIA GeForce RTX 4090", PlanClass: "cuda_big", Platform: "x86_64-pc-linux-gnu", VRAMMiB: 24564},
			Class{KindNode, "qwen3.8-27b", "UD-IQ4_XS", "cuda", "linux", "24-31 GB", "NVIDIA GeForce RTX 4090", Unknown}},
		"a backend reported beats the card": {Report{Node: "n-1", GPU: "NVIDIA GeForce RTX 3090", Backend: "Vulkan", Engine: "b12342", OS: "Ubuntu 24.04.1 LTS"},
			Class{KindNode, Unknown, Unknown, "vulkan", "linux", Unknown, "NVIDIA GeForce RTX 3090", "b12342"}},
		"a model name no tier has": {Report{Node: "cfg", Model: "my-own-model", OS: "Darwin", VRAMMiB: 12288, Agent: "other/1"},
			Class{KindConfig, "my-own-model", Unknown, Unknown, "macos", "under 16 GB", Unknown, "other/1"}},
	} {
		if got := tc.r.Class(); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
	// A reported string cannot break a table or reach a terminal as an escape: control and format
	// characters become spaces, and it is bounded.
	odd := Report{Node: "n-1", Model: "evil\tmodel\nrow\x1b[31m", GPU: strings.Repeat("x", 300), Agent: "aisathome-node/1\u202e2"}.Class()
	if odd.Model != "evil model row [31m" || len([]rune(odd.GPU)) != maxReported || odd.Engine != "node 1 2" {
		t.Errorf("cleaned %+v", odd)
	}
	c := Report{Node: "a-1", Model: "qwen3.8-27b", OS: "Windows 11 (26100)", VRAMMiB: 49152, GPU: "RTX 6000"}.Class()
	if c.Kind != KindAnon || c.OS != "windows" || c.VRAM != "48 GB+" || c.Backend != "cuda" {
		t.Errorf("%+v", c)
	}
	if cell := c.Cell(); cell.GPU != "" || cell.VRAM != "" || cell.Engine != "" || cell.Backend != "cuda" || cell.File != "UD-IQ4_XS" {
		t.Errorf("cell %+v", cell)
	}
}

// The host file: lines per node and per connector host, comments and blank lines skipped; a node's own line
// wins over its host's, and neither overrides what the gateway itself knows.
func TestHostFile(t *testing.T) {
	t.Parallel()
	hf, err := ReadHostFile(strings.NewReader(`# from the BOINC database
{"connector":"boinc","host":"7","os":"Linux","gpu":"NVIDIA GeForce RTX 4060 Ti","vram_mib":16380}

{"node":"p-0123456789ab","plan_class":"cuda_std","app_version":"113","os":"Microsoft Windows"}
{"node":"p-00000000000c","connector":"boinc","host":"7"}
`))
	if err != nil {
		t.Fatal(err)
	}
	if hf.Len() != 3 {
		t.Errorf("len %d", hf.Len())
	}
	got := hf.Fill(Report{Node: "p-0123456789ab", Connector: "boinc", Host: "7", Agent: "aisathome-node/0.11.0", Model: "qwen3.8-27b-q3"})
	want := Report{Node: "p-0123456789ab", Connector: "boinc", Host: "7", Agent: "aisathome-node/0.11.0", Model: "qwen3.8-27b-q3",
		OS: "Microsoft Windows", GPU: "NVIDIA GeForce RTX 4060 Ti", VRAMMiB: 16380, PlanClass: "cuda_std", AppVersion: "113"}
	if got != want {
		t.Errorf("filled\n%+v\nwant\n%+v", got, want)
	}
	// A pilot whose host only the file names gets that host's line.
	if got := hf.Fill(Report{Node: "p-00000000000c"}); got.GPU != "NVIDIA GeForce RTX 4060 Ti" || got.Host != "7" {
		t.Errorf("by the file's host: %+v", got)
	}
	// The node's line wins where the class is derived, too: its plan class over its host's backend, its
	// platform over its host's OS, its app version over its host's engine build.
	derived, err := ReadHostFile(strings.NewReader(`{"connector":"boinc","host":"8","backend":"cuda","os":"Linux","engine":"b12000","gpu":"AMD Radeon RX 7800 XT"}
{"node":"p-00000000000d","plan_class":"amd_std","platform":"windows_x86_64","app_version":"113"}
`))
	if err != nil {
		t.Fatal(err)
	}
	c := derived.Fill(Report{Node: "p-00000000000d", Connector: "boinc", Host: "8"}).Class()
	if c.Backend != "vulkan" || c.OS != "windows" || c.Engine != "app 113" || c.GPU != "AMD Radeon RX 7800 XT" {
		t.Errorf("the host's line beat the node's: %+v", c)
	}
	// A pilot without a line of its own takes all of its host's.
	if c := derived.Fill(Report{Node: "p-00000000000e", Connector: "boinc", Host: "8"}).Class(); c.Backend != "cuda" || c.OS != "linux" || c.Engine != "b12000" {
		t.Errorf("the host's line alone: %+v", c)
	}
	// What the pilot's connector reported sits between: the node's line beats it, it beats the host's line,
	// also where the class is derived.
	layered, err := ReadHostFile(strings.NewReader(`{"connector":"boinc","host":"9","os":"Linux","gpu":"NVIDIA GeForce RTX 3060","vram_mib":12288,"engine":"b12000","plan_class":"cuda_std"}
{"node":"p-00000000000f","platform":"windows_x86_64"}
`))
	if err != nil {
		t.Fatal(err)
	}
	reported := Report{Node: "p-00000000000f", Connector: "boinc", Host: "9", Agent: "aisathome-node/0.11.0",
		OS: "Linux", PlanClass: "amd_std", AppVersion: "113", GPU: "AMD Radeon RX 7800 XT", VRAMMiB: 16368}
	got = layered.Fill(reported)
	if got.Platform != "windows_x86_64" || got.OS != "" || got.PlanClass != "amd_std" || got.AppVersion != "113" || got.Engine != "" ||
		got.GPU != "AMD Radeon RX 7800 XT" || got.VRAMMiB != 16368 || got.Agent != "aisathome-node/0.11.0" {
		t.Errorf("layered %+v", got)
	}
	if c := got.Class(); c.OS != "windows" || c.Backend != "vulkan" || c.Engine != "app 113" || c.VRAM != "16-23 GB" {
		t.Errorf("layered class %+v", c)
	}
	// Without a node line, the report beats the host's line field by field and the host fills the rest.
	got = layered.Fill(Report{Node: "p-000000000010", Connector: "boinc", Host: "9", PlanClass: "amd_std"})
	if c := got.Class(); c.Backend != "vulkan" || c.OS != "linux" || c.Engine != "b12000" || c.GPU != "NVIDIA GeForce RTX 3060" {
		t.Errorf("report over host %+v", c)
	}
	if got := (*HostFile)(nil).Fill(Report{Node: "n-1"}); got != (Report{Node: "n-1"}) {
		t.Errorf("nil file: %+v", got)
	}
	for _, bad := range []string{`not json`, `{"os":"Linux"}`, `{"connector":"boinc"}`} {
		if _, err := ReadHostFile(strings.NewReader(bad)); err == nil {
			t.Errorf("%q read", bad)
		}
	}
}

// Aggregation: nodes fall into classes by their reports and the model they answered under; a host counts
// once however many pilots ran on it; a node with answers and no model-check result is unknown; KL is over
// every check in the windows and speeds over every answer.
func TestAggregate(t *testing.T) {
	t.Parallel()
	win := Report{Connector: "boinc", OS: "Microsoft Windows", GPU: "NVIDIA GeForce RTX 4060 Ti", VRAMMiB: 16380, Agent: "aisathome-node/0.11.0"}
	lin := Report{Connector: "boinc", OS: "Linux", GPU: "NVIDIA GeForce RTX 4060 Ti", VRAMMiB: 16380, Agent: "aisathome-node/0.11.0"}
	host := func(r Report, node, h string) Report { r.Node, r.Host = node, h; return r }
	reports := map[string]Report{
		"p-000000000001": host(win, "p-000000000001", "7"),
		"p-000000000002": host(win, "p-000000000002", "7"), // the same host, a later pilot
		"p-000000000003": host(win, "p-000000000003", "8"),
		"p-000000000004": host(lin, "p-000000000004", "9"),
	}
	answers := []Answers{
		{Node: "p-000000000001", Operator: "alice", Model: "qwen3.8-27b-q3", Answers: 3, Failed: 1, ByRule: map[string]int{"speed": 1}, TPS: []float64{10, 20, 30}},
		{Node: "p-000000000002", Operator: "alice", Model: "qwen3.8-27b-q3", Answers: 2, TPS: []float64{40, 0}},
		{Node: "p-000000000003", Operator: "bob", Model: "qwen3.8-27b-q3", Answers: 1, Failed: 1, ByRule: map[string]int{"speed": 1, "max-tokens": 1}, TPS: []float64{5}},
		{Node: "p-000000000004", Operator: "carol", Model: "qwen3.8-27b-q3", Answers: 4, TPS: []float64{25}},
		{Node: "n-00000001", Operator: "dave", Model: "qwen3.8-27b", Answers: 1}, // no report, no check
	}
	checks := []ModelCheck{
		{Node: "p-000000000001", Operator: "alice", Model: "qwen3.8-27b-q3", Verdict: "pass", KL: []float64{0.001, 0.003}},
		{Node: "p-000000000003", Operator: "bob", Model: "qwen3.8-27b-q3", Verdict: "suspect", KL: []float64{0.009}, Unmeasured: 1, Flips: 2},
		{Node: "p-000000000004", Operator: "carol", Model: "qwen3.8-27b-q3", Verdict: "pass", KL: []float64{0.002}},
		{Node: "a-00000001", Model: "qwen3.8-27b", Verdict: "suspect", Unmeasured: 1}, // checked only, no KL measured: no answers yet
	}
	rows := Aggregate(reports, answers, checks, true)
	if len(rows) != 4 {
		t.Fatalf("%d rows: %+v", len(rows), rows)
	}
	w := rows[0] // the busiest: the Windows cell, 6 answers
	if w.OS != "windows" || w.Backend != "cuda" || w.File != "UD-Q3_K_XL" || w.Kind != KindPilot {
		t.Fatalf("first row %+v", w.Class)
	}
	if w.Hosts != 2 || w.Nodes != 3 || w.Accounts != 2 || w.Answers != 6 || w.Failed != 2 ||
		!reflect.DeepEqual(w.ByRule, map[string]int{"speed": 2, "max-tokens": 1}) || w.Rules() != "max-tokens 1, speed 2" {
		t.Errorf("windows counts %+v", w)
	}
	if !reflect.DeepEqual(w.MC, map[string]int{"pass": 1, "suspect": 1, "unknown": 1}) || w.MCText() != "1 pass · 1 suspect · 0 fail · 1 unknown" {
		t.Errorf("windows model check %v", w.MC)
	}
	if w.MCChecks != 4 || w.KLN != 3 || w.WorstKL != 0.009 || w.MedianKL != 0.003 || w.Flips != 2 { // the unmeasured check is no KL of 0
		t.Errorf("windows KL %+v", w)
	}
	if w.TPSN != 5 || w.TPS50 != 20 || w.TPS10 != 5 || w.TPSMin != 5 { // 5 10 20 30 40; the 0 is no measurement
		t.Errorf("windows speeds n %d p50 %v p10 %v min %v", w.TPSN, w.TPS50, w.TPS10, w.TPSMin)
	}
	if !reflect.DeepEqual(w.GPUs, []string{"NVIDIA GeForce RTX 4060 Ti"}) {
		t.Errorf("GPUs %v", w.GPUs)
	}
	l := rows[1]
	if l.OS != "linux" || l.Answers != 4 || l.Hosts != 1 || l.MC["pass"] != 1 || l.TPS50 != 25 {
		t.Errorf("linux row %+v", l)
	}
	n := rows[2]
	if n.Kind != KindNode || n.File != "UD-IQ4_XS" || n.OS != Unknown || n.MC["unknown"] != 1 || n.MCChecks != 0 {
		t.Errorf("unreported node %+v", n)
	}
	if a := rows[3]; a.Kind != KindAnon || a.Answers != 0 || a.MC["suspect"] != 1 || a.Accounts != 0 || a.MCChecks != 1 || a.KLN != 0 || a.WorstKL != 0 {
		t.Errorf("checked-only node %+v", a)
	}

	// By full class the card and engine split a cell; here they are one.
	full := Aggregate(reports, answers, checks, false)
	if len(full) != 4 || full[0].GPU != "NVIDIA GeForce RTX 4060 Ti" || full[0].Engine != "node 0.11.0" || full[0].VRAM != "16-23 GB" {
		t.Errorf("full classes %+v", full[0].Class)
	}
	// The model a node answered under beats a report's guess (a pilot's tier).
	guess := map[string]Report{"p-000000000005": {Node: "p-000000000005", Model: "qwen3.8-27b"}}
	r := Aggregate(guess, []Answers{{Node: "p-000000000005", Model: "qwen3.8-27b-q3", Answers: 1}}, nil, true)
	if len(r) != 1 || r[0].Model != "qwen3.8-27b-q3" {
		t.Errorf("model %+v", r)
	}
	// A node serving two models is in two classes, each with its own answers and its own check; a node
	// seen without an answer that could earn credit counts nowhere.
	two := Aggregate(map[string]Report{"n-2": {Node: "n-2", OS: "Linux"}},
		[]Answers{{Node: "n-2", Model: "qwen3.8-27b", Answers: 2}, {Node: "n-2", Model: "qwen3.8-27b-q3", Answers: 1}, {Node: "n-3", Model: "qwen3.8-27b"}},
		[]ModelCheck{{Node: "n-2", Model: "qwen3.8-27b-q3", Verdict: "fail", KL: []float64{0.05}}}, true)
	if len(two) != 2 || two[0].Model != "qwen3.8-27b" || two[0].Answers != 2 || two[0].MC["unknown"] != 1 || two[0].MCChecks != 0 ||
		two[1].Model != "qwen3.8-27b-q3" || two[1].MC["fail"] != 1 || two[1].WorstKL != 0.05 || two[0].Nodes != 1 {
		t.Errorf("two models %+v", two)
	}
	// Accounts are accounts only: an anonymous node's own pseudonym and a config token's label are none.
	acc := Aggregate(nil, []Answers{{Node: "a-00000002", Operator: "anon-x", Model: "m", Answers: 1},
		{Node: "cfg", Operator: "label", Model: "m", Answers: 1}, {Node: "n-00000003", Operator: "erin", Model: "m", Answers: 1},
		{Node: "p-000000000006", Operator: "erin", Model: "m", Answers: 1}}, []ModelCheck{{Node: "a-00000003", Operator: "anon-y", Model: "m"}}, true)
	want := map[string]int{KindAnon: 0, KindConfig: 0, KindNode: 1, KindPilot: 1}
	if len(acc) != len(want) {
		t.Fatalf("by kind %+v", acc)
	}
	for _, r := range acc {
		if r.Accounts != want[r.Kind] {
			t.Errorf("%s: %d accounts, want %d", r.Kind, r.Accounts, want[r.Kind])
		}
	}
	if got := Aggregate(nil, nil, nil, true); len(got) != 0 {
		t.Errorf("empty: %+v", got)
	}
}
