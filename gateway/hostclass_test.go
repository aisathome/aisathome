// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/hostclass"
	"github.com/aisathome/aisathome/node/modelcheck"
)

// The offline readers for `accounts host-classes`: the usage log per node (answers that could earn credit,
// checks, ok answers' speeds, the model), the model check's results per node, and the pilots' records from
// the science database opened read-only, which a running gateway's WAL leaves readable.
func TestHostClassReaders(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339Nano) }
	log := strings.Join([]string{
		fmt.Sprintf(`{"time":%q,"node":"p-000000000001","operator":"op","model":"qwen3.8-27b-q3","outcome":"ok","checks":["speed"],"signals":{"tps":9.5},"tokens":{"prompt":90000}}`, at(time.Hour)),
		fmt.Sprintf(`{"time":%q,"node":"p-000000000001","model":"qwen3.8-27b-q3","outcome":"cancelled","signals":{"tps":3},"usage":{"prompt_tokens":85000}}`, at(3*time.Hour)), // counted, no speed; long by the node's count
		fmt.Sprintf(`{"time":%q,"node":"p-000000000001","model":"qwen3.8-27b-q3","outcome":"failed","tokens":{"prompt":95000}}`, at(5*time.Hour)),                              // not counted, not long
		fmt.Sprintf(`{"time":%q,"node":"p-000000000001","outcome":"failed","signals":{"tps":1}}`, at(time.Hour)),                                                               // not counted
		fmt.Sprintf(`{"time":%q,"node":"n-00000001","outcome":"ok","signals":{"tps":30}}`, at(10*24*time.Hour)),                                                                // too old
		fmt.Sprintf(`{"time":%q,"node":"p-000000000001","model":"qwen3.8-27b","outcome":"ok","signals":{"tps":20}}`, at(time.Hour)),                                            // its other model
		fmt.Sprintf(`{"time":%q,"node":"p-000000000001","model":"qwen3.8-27b-q3","outcome":"ok"}`, now.Add(time.Minute).Format(time.RFC3339Nano)),                              // after the end: appended while reading
		`not json`,
	}, "\n")
	as, err := ReadHostAnswers(strings.NewReader(log), now.Add(-7*24*time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(as) != 2 || as[1].Model != "qwen3.8-27b-q3" || as[0].Model != "qwen3.8-27b" || as[0].Answers != 1 {
		t.Fatalf("answers per model %+v", as)
	}
	as = as[1:]
	if as[0].Node != "p-000000000001" || as[0].Answers != 2 || as[0].Failed != 1 || as[0].ByRule["speed"] != 1 ||
		as[0].Model != "qwen3.8-27b-q3" || as[0].Operator != "op" || len(as[0].TPS) != 1 || as[0].TPS[0] != 9.5 {
		t.Fatalf("answers %+v", as)
	}
	// The ladder's inputs: long prompts (the gateway's count, else the node's), the first answer, the hours.
	hours := []int64{hostclass.HourOf(now.Add(-time.Hour)), hostclass.HourOf(now.Add(-3 * time.Hour))}
	if as[0].Long != 2 || !as[0].First.Equal(now.Add(-3*time.Hour)) || !reflect.DeepEqual(as[0].Hours, hours) {
		t.Errorf("long %d, first %v, hours %v (want %v)", as[0].Long, as[0].First, as[0].Hours, hours)
	}

	st := &ModelCheckState{Thresholds: modelcheck.DefaultThresholds, Nodes: map[string]*ModelCheckNode{
		"p-000000000001": {Node: "p-000000000001", Operator: "op", Model: "qwen3.8-27b-q3",
			Checks: []ModelCheckResult{{Verdict: modelcheck.Pass, KL: 0.002, Positions: 40}, {Verdict: modelcheck.Fail, KL: 0.02, Flips: 1, Positions: 40}}},
		// A check whose answers had no logprobs failed without a KL: it counts, but not as a KL of 0.
		"n-00000002": {Node: "n-00000002", Model: "qwen3.8-27b", Checks: []ModelCheckResult{{Verdict: modelcheck.Fail, Reasons: []string{"unusable"}}}},
	}}
	ms := HostModelChecks(st)
	if len(ms) != 2 || ms[0].Node != "n-00000002" || ms[0].Verdict != MCSuspect || len(ms[0].KL) != 0 || ms[0].Unmeasured != 1 ||
		ms[1].Verdict != MCSuspect || len(ms[1].KL) != 2 || ms[1].KL[1] != 0.02 || ms[1].Flips != 1 || ms[1].Unmeasured != 0 {
		t.Fatalf("model checks %+v", ms)
	}
	if HostModelChecks(nil) != nil {
		t.Error("no state, results")
	}

	dir := t.TempDir()
	sci, err := openScienceDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sci.close() })
	p, _, err := sci.createPilot("boinc", "standard", "", "", now.Add(48*time.Hour), 10, 100, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sci.bindPilot("boinc", p.ID, "5", "11", "", "", now); err != nil {
		t.Fatal(err)
	}
	if ok, err := sci.pilotConnected(p.ID, "aisathome-node/0.11.0", now); !ok || err != nil {
		t.Fatal(ok, err)
	}
	reps, err := ReadPilotReports(filepath.Join(dir, ScienceDBFile), []string{p.ID, "p-ffffffffffff", "n-00000001"})
	if err != nil {
		t.Fatal(err)
	}
	r, ok := reps[p.ID]
	if len(reps) != 1 || !ok || r.Connector != "boinc" || r.Host != "11" || r.Agent != "aisathome-node/0.11.0" || r.Model != "qwen3.8-27b-q3" {
		t.Fatalf("pilot reports %+v", reps)
	}
	if r.OS != "" || r.GPU != "" || r.Backend != "" {
		t.Errorf("the gateway knows a pilot's machine: %+v", r)
	}
	// Read-only: the reader writes nothing, and a missing database is an error, not a new file.
	missing := filepath.Join(dir, "none.db")
	if _, err := ReadPilotReports(missing, []string{p.ID}); err == nil {
		t.Error("a missing database read")
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("the reader created a database")
	}
	ro, err := openScienceDBReadOnly(filepath.Join(dir, ScienceDBFile))
	if err != nil {
		t.Fatal(err)
	}
	defer ro.close()
	if _, err := ro.db.Exec(`DELETE FROM pilots`); err == nil {
		t.Error("the read-only database took a write")
	}
	if reps, _ := ReadPilotReports(missing, []string{"n-00000001"}); len(reps) != 0 {
		t.Error("no pilot asked, yet a report")
	}
}

// A daily copy from a gateway before the chat pilots' targets (migration 10) still gives the pilots' hosts:
// the reader asks only for the columns it uses.
func TestPilotReportsOlderDatabase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	old, err := openScienceDBWith(dir, scienceMigrations[:9])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`INSERT INTO pilots (id, connector, cred_sha256, state, deadline, ext_user, ext_host, created_at, agent, tier)
		VALUES ('p-0000000000a1', 'boinc', 'h', 'ended', '2026-01-02T00:00:00.000Z', '5', '11', '2026-01-01T00:00:00.000Z', 'aisathome-node/0.10.0', 'standard')`); err != nil {
		t.Fatal(err)
	}
	old.close()
	reps, err := ReadPilotReports(filepath.Join(dir, ScienceDBFile), []string{"p-0000000000a1"})
	if err != nil {
		t.Fatal(err)
	}
	if r := reps["p-0000000000a1"]; r.Connector != "boinc" || r.Host != "11" || r.Agent != "aisathome-node/0.10.0" || r.Model != "qwen3.8-27b-q3" {
		t.Errorf("an older database's pilot %+v", reps)
	}
}

// The card "By host class" on /account/ops: the gateway's answer checks per node by cell, with the pilots'
// records for those offline, the model check's results joined, labelled reported and never checked, and no
// text of any prompt or answer.
func TestOpsHostClassCard(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	g := newTestGateway(t, Config{StateDir: dir})
	t.Cleanup(func() { g.Close() })
	now := time.Now().UTC()
	p, _, err := g.sci.createPilot("boinc", "standard", "", "", now.Add(48*time.Hour), 10, 100, now)
	if err != nil {
		t.Fatal(err)
	}
	g.sci.bindPilot("boinc", p.ID, "5", "11", "", "", now)
	g.sci.pilotConnected(p.ID, "aisathome-node/0.11.0", now)
	for i, tps := range []float64{8, 12, 30} {
		rec := &usageRecord{Time: now, Node: p.ID, Operator: "op-a", Model: "qwen3.8-27b-q3", Outcome: "ok", Signals: &answerSignals{TPS: tps}}
		if i == 0 {
			rec.Checks = []string{"speed"}
		}
		if i == 2 {
			rec.Tokens = &creditTokens{Prompt: hostclass.LongPromptTokens + 1}
		}
		g.checks.add(rec)
	}
	g.checks.add(&usageRecord{Time: now, Node: "n-00000001", Operator: "op-b", Model: "qwen3.8-27b", Outcome: "ok", Signals: &answerSignals{TPS: 40}})
	g.checks.add(&usageRecord{Time: now, Node: "n-00000001", Model: "qwen3.8-27b", Outcome: "failed"}) // not an answer that could earn credit

	st := &ModelCheckState{Thresholds: modelcheck.DefaultThresholds, Nodes: map[string]*ModelCheckNode{
		p.ID: {Node: p.ID, Operator: "op-a", Model: "qwen3.8-27b-q3", Checks: []ModelCheckResult{{Verdict: modelcheck.Pass, KL: 0.003, Positions: 40}}},
		// Its only check had unusable answers: a check, but no KL to show.
		"n-00000001": {Node: "n-00000001", Operator: "op-b", Model: "qwen3.8-27b", Checks: []ModelCheckResult{{Verdict: modelcheck.Fail}}},
	}}
	rows := hostClassRows(nil, g.checks.snapshot(), st, g.sci, hostclass.Window{From: now.Add(-2 * time.Hour), To: now})
	if len(rows) != 2 {
		t.Fatalf("rows %+v", rows)
	}
	r := rows[0]
	if r.Cell != "pilot · qwen3.8-27b-q3 · UD-Q3_K_XL · unknown · unknown" || r.Engines != "node 0.11.0" || r.Hosts != 1 || r.Nodes != 1 ||
		r.Accounts != 1 || r.Answers != 3 || r.Failed != 1 || r.Rules != "speed 1" || r.MC != "1 pass · 0 suspect · 0 fail · 0 unknown" ||
		r.MCChecks != 1 || r.KL != "0.0030 / 0.0030" || r.TPS != "12.0 / 8.0 (3)" {
		t.Errorf("pilot row %+v", r)
	}
	// The ladder's inputs: one account with every answer, in one of the three hours the window touches.
	if r.Largest != "100%" || r.Rung1 || r.Long != "1 (33.3%)" || r.Duty != "33.3%" {
		t.Errorf("pilot ladder %+v", r)
	}
	if n := rows[1]; n.Cell != "node · qwen3.8-27b · UD-IQ4_XS · unknown · unknown" || n.Answers != 1 || n.KL != "–" || n.MCChecks != 1 ||
		n.MC != "0 pass · 1 suspect · 0 fail · 0 unknown" || n.TPS != "40.0 / 40.0 (1)" {
		t.Errorf("node row %+v", n)
	}

	var b strings.Builder
	d := g.opsData("", opsTabNodes, now)
	d.shell = shell{Title: "Operations"}
	if err := opsTmpl.Execute(&b, d); err != nil {
		t.Fatal(err)
	}
	page := b.String()
	i := strings.Index(page, `id="host-classes"`)
	if i < 0 {
		t.Fatal("no host class card")
	}
	card := page[i:]
	card = card[:strings.Index(card, "</div>\n")]
	for _, want := range []string{"Reported, never checked", "chooses no verifier, limit, route or credit",
		`data-host-class="pilot · qwen3.8-27b-q3 · UD-Q3_K_XL · unknown · unknown"`, "node 0.11.0", "12.0 / 8.0 (3)", "accounts host-classes",
		"observe only", "rung 1 is ready at 2 accounts with answers", "largest 100%", "rung 1 not yet", "long prompts 1 (33.3%)",
		"accounts host-classes 31"} {
		if !strings.Contains(card, want) {
			t.Errorf("card lacks %q", want)
		}
	}
	if strings.Contains(card, "established n/a") || strings.Contains(card, "established 0") { // the CLI's only
		t.Error("the card shows established accounts")
	}
	for _, never := range []string{"op-a", "op-b"} { // the share, never whose it is
		if strings.Contains(card, never) {
			t.Errorf("card names the account %q", never)
		}
	}
}

// The hours kept per node and model for the duty cycle: a bit each over the latest activeHoursKept, an
// answer that arrives late still marked, one older than the hours kept dropped, and the ring cleared as it
// moves on; the snapshot holds its own copy.
func TestNodeChecksHours(t *testing.T) {
	t.Parallel()
	var c nodeChecks
	base := time.Date(2026, 3, 1, 0, 30, 0, 0, time.UTC)
	add := func(d time.Duration) { c.add(&usageRecord{Time: base.Add(d), Node: "n-1", Model: "m", Outcome: "ok"}) }
	h0 := hostclass.HourOf(base)
	add(0)
	add(10 * time.Minute) // the same hour
	add(5 * time.Hour)
	add(2 * time.Hour) // late, still within the hours kept
	m := c.snapshot()[0].ByModel["m"]
	if got := m.Hours(); !reflect.DeepEqual(got, []int64{h0 + 5, h0 + 2, h0}) || !m.First.Equal(base) {
		t.Fatalf("hours %v, first %v", got, m.First)
	}
	// Moving the ring past h0 by the hours kept drops it; h0+2 and h0+5 are still within them.
	add(time.Duration(activeHoursKept) * time.Hour)
	add(-time.Hour) // older than every hour kept: dropped
	if got := c.snapshot()[0].ByModel["m"].Hours(); !reflect.DeepEqual(got, []int64{h0 + activeHoursKept, h0 + 5, h0 + 2}) {
		t.Errorf("after a move: %v", got)
	}
	// A gap longer than the hours kept clears them all.
	add(3 * time.Duration(activeHoursKept) * time.Hour)
	if got := c.snapshot()[0].ByModel["m"].Hours(); !reflect.DeepEqual(got, []int64{h0 + 3*activeHoursKept}) {
		t.Errorf("after a gap: %v", got)
	}
	snap := c.snapshot()[0].ByModel["m"]
	add(3*time.Duration(activeHoursKept)*time.Hour + time.Hour)
	if got := snap.Hours(); len(got) != 1 {
		t.Errorf("the snapshot shares the hours: %v", got)
	}
}

// The speeds kept per node for the page are its latest ones, at most checkTPSWindow, and only ok answers'.
func TestNodeChecksSpeedWindow(t *testing.T) {
	t.Parallel()
	var c nodeChecks
	now := time.Now()
	for i := range checkTPSWindow + 10 {
		c.add(&usageRecord{Time: now, Node: "n-1", Model: "m", Outcome: "ok", Signals: &answerSignals{TPS: float64(i + 1)}})
	}
	c.add(&usageRecord{Time: now, Node: "n-1", Model: "m", Outcome: "cancelled", Signals: &answerSignals{TPS: 99999}})
	c.add(&usageRecord{Time: now, Node: "n-1", Model: "other", Outcome: "ok", Checks: []string{"speed"}, Signals: &answerSignals{TPS: 5000}})
	s := c.snapshot()
	m := s[0].ByModel["m"]
	if len(s) != 1 || len(s[0].ByModel) != 2 || m == nil || len(m.TPS) != checkTPSWindow || m.Answers != checkTPSWindow+11 ||
		s[0].Answers != checkTPSWindow+12 || s[0].Failed != 1 {
		t.Fatalf("%+v", s)
	}
	if o := s[0].ByModel["other"]; o.Answers != 1 || o.Failed != 1 || o.ByRule["speed"] != 1 || len(o.TPS) != 1 {
		t.Errorf("the other model %+v", o)
	}
	low := m.TPS[0]
	for _, v := range m.TPS {
		low = min(low, v)
		if v == 99999 {
			t.Error("a cancelled answer's speed kept")
		}
	}
	if low != 11 { // the first ten were overwritten
		t.Errorf("slowest kept %v", low)
	}
	m.TPS[0], m.ByRule["x"] = -1, 1
	if again := c.snapshot()[0].ByModel["m"]; again.TPS[0] == -1 || again.ByRule["x"] != 0 {
		t.Error("the snapshot shares the speeds")
	}
}

// A node keeps at most maxCheckModels models in ByModel: a new one evicts the one it answered under least
// recently, and one it answers under again stays.
func TestNodeChecksModelBound(t *testing.T) {
	t.Parallel()
	var c nodeChecks
	at := time.Now()
	answer := func(model string) {
		at = at.Add(time.Second)
		c.add(&usageRecord{Time: at, Node: "n-1", Model: model, Outcome: "ok"})
	}
	for i := range maxCheckModels {
		answer(fmt.Sprintf("m%d", i))
	}
	answer("m0") // m0 answered again: m1 is now the least recent
	for i := range 3 {
		answer(fmt.Sprintf("new%d", i))
	}
	s := c.snapshot()[0]
	if len(s.ByModel) != maxCheckModels || s.Answers != maxCheckModels+4 {
		t.Fatalf("%d models, %d answers: %v", len(s.ByModel), s.Answers, s.ByModel)
	}
	for _, want := range []string{"m0", "new0", "new1", "new2"} {
		if s.ByModel[want] == nil {
			t.Errorf("%s evicted: %v", want, s.ByModel)
		}
	}
}
