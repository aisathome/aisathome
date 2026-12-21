// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestReadNodeChecks(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339Nano) }
	log := strings.Join([]string{
		`{"time":"` + at(time.Hour) + `","node":"n-bad","operator":"op","outcome":"ok","voided":250,"checks":["speed","max-tokens"],"task":"t1","signals":{"tps":3000,"finish":"length","tool_calls":2,"bad_calls":1,"degenerate":true}}`,
		`{"time":"` + at(time.Hour) + `","node":"n-bad","outcome":"cancelled","credit":10,"task":"t1","signals":{"tps":40}}`,
		`{"time":"` + at(time.Hour) + `","node":"n-bad","outcome":"failed","checks":["speed"]}`,
		`{"time":"` + at(time.Hour) + `","node":"n-good","outcome":"ok","credit":20,"task":"t2","signals":{"tps":42},"discarded":[{"req_id":"r1","node":"n-bad"},{"req_id":"r2","node":"n-gone"}]}`,
		`{"time":"` + at(48*time.Hour) + `","node":"n-old","outcome":"ok","credit":5}`,
		`garbage`,
	}, "\n")
	rows, err := ReadNodeChecks(strings.NewReader(log), now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]NodeCheckRow{}
	for _, r := range rows {
		by[r.Node] = r
	}
	b := by["n-bad"]
	if len(rows) != 3 || rows[0].Node != "n-bad" || b.Answers != 2 || b.Failed != 1 || b.ByRule["speed"] != 1 || b.ByRule["max-tokens"] != 1 ||
		b.Voided != 250 || b.Credit != 10 || b.Length != 1 || b.ToolCalls != 2 || b.BadCalls != 1 || b.Degenerate != 1 ||
		b.Discarded != 1 || b.Tasks != 2 || b.DistinctTasks != 1 || b.TPSMax != 3000 || b.Operator != "op" || b.Rules() != "max-tokens 1, speed 1" {
		t.Fatalf("n-bad %+v (rows %+v)", b, rows)
	}
	if g := by["n-good"]; g.Answers != 1 || g.Discarded != 0 || g.TPS50 != 42 || g.Credit != 20 {
		t.Fatalf("n-good %+v", g)
	}
	if g := by["n-gone"]; g.Discarded != 1 || g.Answers != 0 {
		t.Fatalf("a node with only a discarded answer in the span: %+v", g)
	}
	if _, ok := by["n-old"]; ok {
		t.Fatal("a record before since counted")
	}
}

// The overlap with the prompt sums per node; output length is compared with the other accounts'
// ok answers on the same traffic (model, class, project), never with the node's own account.
func TestReadNodeChecksOverlapAndLength(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	ts := now.Add(-time.Hour).Format(time.RFC3339Nano)
	class := "science"
	counted := "gateway"
	line := func(node, op, outcome, model, project string, out int, copied string) string {
		sig := ""
		if copied != "" {
			sig = `,"signals":{"copy":` + copied + `}`
		}
		return `{"time":"` + ts + `","node":"` + node + `","operator":"` + op + `","outcome":"` + outcome + `","model":"` + model +
			`","class":"` + class + `","project":"` + project + `","counted":"` + counted + `","tokens":{"completion":` + strconv.Itoa(out) + `}` + sig + `}`
	}
	var lines []string
	for i := 0; i < 3; i++ {
		lines = append(lines,
			line("n-honest", "op1", "ok", "m", "p", 100, `{"words":80,"copied":0,"run":0}`),
			line("n-pad", "op2", "ok", "m", "p", 400, `{"words":320,"copied":240,"run":240}`),
			line("n-honest2", "op1", "ok", "m", "p", 120, ""), // the same account: compared with op2 only
			line("n-other", "op3", "ok", "other-model", "p", 5000, ""),
		)
	}
	lines = append(lines,
		line("n-pad", "op2", "cancelled", "m", "p", 1, `{"words":10,"copied":10,"run":10}`), // counted for overlap, not length
		line("n-pad", "op2", "failed", "m", "p", 1, `{"words":1000,"copied":1000,"run":1000}`),
		line("n-anon", "", "ok", "m", "q", 50, ""),
		line("n-anon2", "", "ok", "m", "q", 200, ""),            // two nodes without an operator are two accounts
		line("n-named", "node:n-anon", "ok", "m", "q", 800, ""), // an operator name never matches a node of its own
	)
	class = "agent" // another class is other traffic, even for the same model and project
	lines = append(lines, line("n-agent", "op4", "ok", "m", "p", 9000, ""))
	class, counted = "science", "node" // a node's own count is never compared
	lines = append(lines, line("n-pad", "op2", "ok", "m", "p", 1e6, ""), line("n-claims", "op5", "ok", "m", "p", 1e6, ""))
	rows, err := ReadNodeChecks(strings.NewReader(strings.Join(lines, "\n")), now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]NodeCheckRow{}
	for _, r := range rows {
		by[r.Node] = r
	}
	if p := by["n-pad"]; p.CopyWords != 970 || p.CopiedWords != 730 || p.CopyRunMax != 240 || p.Out50 != 400 ||
		p.OutVsOthers != 3.636 || p.OutCompared != 3 { // 400 over the median of op1's 100, 100, 100, 120, 120, 120
		t.Fatalf("n-pad %+v", p)
	}
	if h := by["n-honest"]; h.CopiedShare() != 0 || h.CopyWords != 240 || h.Out50 != 100 || h.OutVsOthers != 0.25 || h.OutCompared != 3 {
		t.Fatalf("n-honest %+v", h)
	}
	if h := by["n-honest2"]; h.CopyWords != 0 || h.OutVsOthers != 0.3 || h.OutCompared != 3 {
		t.Fatalf("n-honest2 %+v", h)
	}
	if o := by["n-other"]; o.Out50 != 5000 || o.OutCompared != 0 || o.OutVsOthers != 0 {
		t.Fatalf("n-other, alone on its traffic: %+v", o)
	}
	if a := by["n-anon"]; a.OutVsOthers != 0.1 || a.OutCompared != 1 { // 50 over the median of 200 and 800
		t.Fatalf("n-anon %+v", a)
	}
	if a := by["n-agent"]; a.OutCompared != 0 {
		t.Fatalf("agent traffic compared with science: %+v", a)
	}
	if c := by["n-claims"]; c.Out50 != 0 || c.OutCompared != 0 {
		t.Fatalf("a node-counted answer compared: %+v", c)
	}
}
