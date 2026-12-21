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

// `accounts rules`: every rule with its mode and the config's limits, the flags over the days, the
// speed what-if at the rates asked for and the current one, and the model check's coverage from its
// saved results; bad arguments are refused.
func TestAccountsRules(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	os.Mkdir(state, 0o700)
	log := filepath.Join(dir, "usage.jsonl")
	now := time.Now().UTC()
	line := func(ago time.Duration, node, op string, completion int, ms int64, checks string) string {
		return fmt.Sprintf(`{"time":%q,"node":%q,"operator":%q,"outcome":"ok","usage":{"duration_ms":%d},"tokens":{"prompt":1,"cached":0,"completion":%d}%s}`,
			now.Add(-ago).Format(time.RFC3339Nano), node, op, ms, completion, checks)
	}
	// An account's node, a node without an account (its operator a pseudonym, no account) and a node
	// on a config token (a label, no account); a line that is not a record.
	lines := []string{
		line(time.Hour, "n-0000000a", "op-a", 100, 1000, `,"counted":"gateway"`),                                    // inside the burst
		line(time.Hour, "n-0000000a", "op-a", 128+180*10, 10000, `,"counted":"gateway","signals":{"reasoning":40}`), // needs 180 tok/s
		`{"time": not a record`,
		// A line over 4 MiB, in the window: longer than any record (and than the old scanner's limit,
		// which stopped there), so it is skipped and the records after it are read.
		strings.TrimSuffix(line(time.Hour, "n-0000000c", "op-c", 9000, 1000, `,"checks":["speed"]`), "}") +
			`,"pad":"` + strings.Repeat("x", 5<<20) + `"}`,
		line(2*time.Hour, "a-0000000b", "op-b", 128+400, 1000, `,"counted":"gateway","checks":["speed"]`), // needs 400
		line(2*time.Hour, "lab-1", "lab", 128+160*10, 10000, `,"counted":"node"`),                         // needs 160; counted by the node
		line(10*24*time.Hour, "n-000000ff", "op-c", 9000, 1000, `,"checks":["speed"]`),                    // before the window
	}
	os.WriteFile(log, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	st := gateway.ModelCheckState{ObservingSince: now.Add(-10 * 24 * time.Hour), Thresholds: modelcheck.DefaultThresholds,
		Nodes: map[string]*gateway.ModelCheckNode{
			"n-0000000a": {Node: "n-0000000a", Model: "m", LastSeen: now, Dropped: 2, Checks: []gateway.ModelCheckResult{{At: now, Verdict: modelcheck.Pass}}},
		}}
	raw, _ := json.Marshal(st)
	os.WriteFile(filepath.Join(state, gateway.ModelCheckFile), raw, 0o600)
	cfgFile := filepath.Join(dir, "gateway.json")
	raw, _ = json.Marshal(gateway.Config{UsageLog: log, StateDir: state, TokenizerFile: "tokenizer.json",
		Verify:     gateway.VerifyConfig{SpeedRate: 300, SpeedBurst: 128},
		ModelCheck: &gateway.ModelCheckConfig{Enabled: true}})
	os.WriteFile(cfgFile, raw, 0o600)
	run := func(args ...string) (string, error) {
		var out, msg bytes.Buffer
		err := runAccounts(append([]string{"-config", cfgFile, "rules"}, args...), &out, &msg)
		return out.String(), err
	}

	out, err := run("-rates", "150,200")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"last 7 days", "300 tok/s after a burst of 128 tokens", "reasoning-budget", "max-tokens",
		"observe (withhold off)", "1 of 3 nodes checked", "1 of 4 (25.0%) answers fit inside it", "The highest rate an answer needed: 400.0 tok/s",
		"never checked: a-0000000b, lab-1", "1 passed, 0 failed", "2 usage log lines are not a record and were skipped",
		"Answers: answers with reasoning counted (thinking on); the record keeps no budget", "never answered (all time, of these nodes): 2", "Catches:"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	rows := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[1] == "tok/s" {
			rows[f[0]] = strings.Join(f, " ")
		}
	}
	// Accounts: only the account's node's (n-0000000a, at 180 tok/s).
	if rows["150"] != "150 tok/s 3 3 1" || rows["200"] != "200 tok/s 1 1 0" || rows["300"] != "300 tok/s (current) 1 1 0" {
		t.Errorf("what-if rows %q:\n%s", rows, out)
	}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		switch {
		case len(f) > 0 && f[0] == "reasoning-budget" && !strings.Contains(l, " 1  "):
			t.Errorf("reasoning-budget answers: only the one with reasoning: %s", l)
		case len(f) > 0 && f[0] == "max-tokens" && !strings.Contains(l, " 3  "):
			t.Errorf("max-tokens answers: only the three the gateway counted: %s", l)
		case len(f) > 0 && f[0] == "speed" && !strings.HasSuffix(strings.Join(f, " "), "4 1 1 0"):
			t.Errorf("speed row: the anonymous node's flag has no account: %s", l)
		}
	}
	if strings.Contains(out, "n-000000ff") {
		t.Errorf("an answer before the window:\n%s", out)
	}

	// Withholding on, with results last saved long ago: the gateway observes anew, so not in effect.
	st.LastSaved = now.Add(-48 * time.Hour)
	raw, _ = json.Marshal(st)
	os.WriteFile(filepath.Join(state, gateway.ModelCheckFile), raw, 0o600)
	raw, _ = json.Marshal(gateway.Config{UsageLog: log, StateDir: state, ModelCheck: &gateway.ModelCheckConfig{Enabled: true, Withhold: true}})
	os.WriteFile(cfgFile, raw, 0o600)
	if out, err = run(); err != nil || !strings.Contains(out, "observe (withhold on, in effect after 3 days of observing; no recent results saved)") ||
		strings.Contains(out, "0001") || !strings.Contains(out, "it needs the gateway's own token counts") {
		t.Errorf("stale results, no tokenizer: %v\n%s", err, out)
	}
	// The model check off: its state is not read (a broken file left behind does not matter).
	os.WriteFile(filepath.Join(state, gateway.ModelCheckFile), []byte("{broken"), 0o600)
	raw, _ = json.Marshal(gateway.Config{UsageLog: log, StateDir: state})
	os.WriteFile(cfgFile, raw, 0o600)
	if out, err = run(); err != nil || !strings.Contains(strings.Join(strings.Fields(out), " "), "model check off - - - - -") {
		t.Errorf("model check off: %v\n%s", err, out)
	}

	if out, err = run("30"); err != nil || !strings.Contains(out, "last 30 days") || !strings.Contains(out, "250 tok/s") {
		t.Errorf("30 days, default rates: %v\n%s", err, out)
	}
	for _, bad := range [][]string{{"0"}, {"3651"}, {"-rates"}, {"-rates", "0"}, {"-rates=fast"}, {"x"}} {
		if _, err := run(bad...); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}
