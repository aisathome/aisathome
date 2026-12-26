// SPDX-License-Identifier: Apache-2.0
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway"
	"github.com/aisathome/aisathome/node/modelcheck"
)

// `accounts host-classes`: the usage log and the model check's results by host class, joined with the
// operator's host file; by cell with -cells. Without a science database the pilots' hosts are unknown and
// it says so; it writes nothing into the state.
func TestAccountsHostClasses(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	os.Mkdir(state, 0o700)
	log := filepath.Join(dir, "usage.jsonl")
	now := time.Now().UTC()
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339Nano) }
	lines := []string{
		fmt.Sprintf(`{"time":%q,"node":"p-000000000001","operator":"op-a","model":"qwen3.8-27b-q3","outcome":"ok","checks":["speed"],"signals":{"tps":6.5}}`, at(time.Hour)),
		fmt.Sprintf(`{"time":%q,"node":"p-000000000001","operator":"op-a","model":"qwen3.8-27b-q3","outcome":"ok","signals":{"tps":11}}`, at(time.Hour)),
		fmt.Sprintf(`{"time":%q,"node":"p-000000000002","operator":"op-b","model":"qwen3.8-27b-q3","outcome":"ok","signals":{"tps":20}}`, at(time.Hour)),
		fmt.Sprintf(`{"time":%q,"node":"p-000000000003","operator":"op-c","model":"qwen3.8-27b-q3","outcome":"ok","signals":{"tps":30}}`, at(20*24*time.Hour)),
		// op-a's earlier pilot, 35 days back, with a long prompt: only a span over 35 days reads it
		fmt.Sprintf(`{"time":%q,"node":"p-000000000004","operator":"op-a","model":"qwen3.8-27b-q3","outcome":"ok","tokens":{"prompt":90000}}`, at(35*24*time.Hour)),
	}
	os.WriteFile(log, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	st := gateway.ModelCheckState{Thresholds: modelcheck.DefaultThresholds, Nodes: map[string]*gateway.ModelCheckNode{
		"p-000000000001": {Node: "p-000000000001", Operator: "op-a", Model: "qwen3.8-27b-q3",
			Checks: []gateway.ModelCheckResult{{Verdict: modelcheck.Pass, KL: 0.004, Positions: 40}, {Verdict: modelcheck.Fail, KL: 0.012, Flips: 3, Positions: 40}}},
		// one check, with unusable answers: no KL to show
		"p-000000000002": {Node: "p-000000000002", Operator: "op-b", Model: "qwen3.8-27b-q3", Checks: []gateway.ModelCheckResult{{Verdict: modelcheck.Fail}}},
	}}
	raw, _ := json.Marshal(st)
	os.WriteFile(filepath.Join(state, gateway.ModelCheckFile), raw, 0o600)
	hosts := filepath.Join(dir, "hosts.jsonl")
	os.WriteFile(hosts, []byte(`{"node":"p-000000000001","os":"Microsoft Windows","gpu":"AMD Radeon RX 7800 XT","vram_mib":16368,"plan_class":"amd_std","app_version":"113"}
{"node":"p-000000000002","os":"Linux","gpu":"NVIDIA GeForce RTX 4060 Ti","vram_mib":16380,"plan_class":"cuda_std","app_version":"113"}
`), 0o600)
	cfgFile := filepath.Join(dir, "gateway.json")
	raw, _ = json.Marshal(gateway.Config{UsageLog: log, StateDir: state})
	os.WriteFile(cfgFile, raw, 0o600)
	run := func(args ...string) (string, error) {
		var out, msg bytes.Buffer
		err := runAccounts(append([]string{"-config", cfgFile, "host-classes"}, args...), &out, &msg)
		return out.String(), err
	}
	before, _ := os.ReadDir(state)

	out, err := run("-hosts", hosts)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"never checked", "last 7 days", "pilots' hosts and versions unknown", "(2 nodes and hosts)", "TOK/S p50/p10/min (n)",
		"Ladder inputs, observe only", "LARGEST", "ESTABLISHED", "DUTY p50", "RUNG 1"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	var amd, nv string
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.Contains(l, "AMD Radeon"):
			amd = l
		case strings.Contains(l, "RTX 4060 Ti"):
			nv = l
		}
	}
	for _, want := range []string{"pilot", "UD-Q3_K_XL", "vulkan", "windows", "16-23 GB", "app 113", "1 (50.0%)", "speed 1",
		"0/0/1/0", "0.0120/0.0080", "3", "8.8/6.5/6.5 (2)"} {
		if !strings.Contains(amd, want) {
			t.Errorf("AMD row lacks %q: %s", want, amd)
		}
	}
	// One account each, every answer its own: 100%, established unknown over 7 days, one hour of 169.
	if f := strings.Fields(amd); len(f) < 5 || strings.Join(f[len(f)-6:], " ") != "100% n/a 0.6% 0 (0.0%) no" {
		t.Errorf("AMD row's ladder: %s", amd)
	}
	for _, want := range []string{"cuda", "linux", "0/1/0/0", "20.0/20.0/20.0 (1)"} {
		if !strings.Contains(nv, want) {
			t.Errorf("NVIDIA row lacks %q: %s", want, nv)
		}
	}
	if strings.Contains(nv, "0.0000") {
		t.Errorf("an unmeasured check shown as a KL: %s", nv)
	}
	if strings.Contains(out, "p-000000000003") || strings.Count(out, "\npilot") != 2 {
		t.Errorf("rows:\n%s", out)
	}

	out, err = run("30", "-cells")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "by cell") || strings.Contains(out, "ENGINE") || !strings.Contains(out, "none given: OS, card and backend unknown") {
		t.Errorf("by cell:\n%s", out)
	}
	cell := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "pilot ") {
			cell = l
		}
	}
	// kind, model, file, backend, OS, then hosts, nodes, accounts and answers
	if f := strings.Fields(cell); strings.Count(out, "\npilot") != 1 || len(f) < 9 ||
		strings.Join(f[:9], " ") != "pilot qwen3.8-27b-q3 UD-Q3_K_XL unknown unknown 3 3 3 4" {
		t.Errorf("one cell of three pilots over 30 days:\n%s", out)
	}
	// Over 40 days: op-a's two pilots are one account with 3 of the 5 answers, the only one established
	// (35 days back), and one long prompt; three accounts make rung 1.
	out, err = run("40", "-cells")
	if err != nil {
		t.Fatal(err)
	}
	cell = ""
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "pilot ") {
			cell = l
		}
	}
	if f := strings.Fields(cell); len(f) < 9 || strings.Join(f[5:9], " ") != "4 4 3 5" ||
		strings.Join(f[len(f)-6:], " ") != "60% 1 0.1% 1 (20.0%) ready" {
		t.Errorf("40 days by cell:\n%s", out)
	}
	if strings.Contains(out, "op-a") {
		t.Errorf("the output names an account:\n%s", out)
	}
	after, _ := os.ReadDir(state)
	if len(after) != len(before) {
		t.Errorf("the command wrote into the state: %v -> %v", before, after)
	}

	for _, bad := range [][]string{{"0"}, {"-hosts"}, {"x"}, {"-hosts", filepath.Join(dir, "none")}} {
		if _, err := run(bad...); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	noState, _ := json.Marshal(gateway.Config{UsageLog: log})
	os.WriteFile(cfgFile, noState, 0o600)
	if _, err := run(); err == nil || !strings.Contains(err.Error(), "state_dir") {
		t.Errorf("without a state_dir: %v", err)
	}
}
