// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/capprobe"
	"github.com/aisathome/aisathome/gateway/internal/rulestats"
	"github.com/aisathome/aisathome/node/modelcheck"
	"github.com/aisathome/aisathome/protocol"
)

// A usage record as the speed check saw it: the counted tokens, except for an answer whose count was
// capped at max_tokens+1, whose uncapped count comes from its tps; records the checks do not run on
// are left out.
func TestRulesAnswer(t *testing.T) {
	t.Parallel()
	rec := func(outcome string, completion int, ms int64, tps float64) *usageRecord {
		return &usageRecord{Node: "n-0000000a", Operator: "acct", Outcome: outcome, Tokens: &creditTokens{Completion: completion},
			Usage: protocol.Usage{DurationMs: ms}, Signals: &answerSignals{TPS: tps}, Checks: []string{checkSpeed}}
	}
	// 1,234 tokens in 10 s: tps 123.4, the count exact.
	if a, ok := rulesAnswer(rec("ok", 1234, 10000, 123.4)); !ok || a.Out != 1234 || a.DurMs != 10000 || a.Account != "acct" || len(a.Checks) != 1 {
		t.Errorf("an answer: %+v %v", a, ok)
	}
	// Within tps's rounding (a twentieth of a token a second), the count stays.
	if a, _ := rulesAnswer(rec("cancelled", 1234, 600000, 2.1)); a.Out != 1234 { // 2.1 x 600 = 1260
		t.Errorf("a long answer within the rounding: %d, want the count", a.Out)
	}
	// From the log, cut at max_tokens 1000: completion 1001, but the node wrote 5,000 tokens in 2 s.
	if a, _ := rulesAnswer(rec("ok", 1001, 2000, 2500)); a.Out != 5000 {
		t.Errorf("a capped answer: %d, want 5000", a.Out)
	}
	// The least count that rounds to tps: 15,128 tokens in 100 s (151.3 tok/s) pass a limit of 150
	// tok/s after a burst of 128; 151.3 x 100 would fail it.
	if a, _ := rulesAnswer(rec("ok", 1001, 100000, 151.3)); a.Out > 15128 || rulestats.Needed(a.Out, a.DurMs, 128) > 150 {
		t.Errorf("a capped answer from the log: %d, more than the check counted", a.Out)
	}
	// A live answer: the check's own count, whatever tps says.
	live := rec("ok", 1001, 100000, 151.3)
	live.facts.out = 15128
	if a, _ := rulesAnswer(live); a.Out != 15128 {
		t.Errorf("a live answer: %d, want the check's 15128", a.Out)
	}
	// Accounts by the kind of node: an account's node and a pilot have one; a node without an account
	// (an operator pseudonym) and a node on a config token (a label) have none.
	for node, want := range map[string]string{"n-0000000a": "acct", "p-000000000001": "acct", "a-0000000b": "", "lab-1": ""} {
		r := rec("ok", 10, 1000, 10)
		r.Node = node
		if a, _ := rulesAnswer(r); a.Account != want {
			t.Errorf("account of %s: %q, want %q", node, a.Account, want)
		}
	}
	// Reasoning counted: the answers the reasoning-budget rule runs on.
	r0 := rec("ok", 10, 1000, 10)
	if a, _ := rulesAnswer(r0); a.Reasoned {
		t.Error("an answer without reasoning counted as reasoned")
	}
	r0.Signals.Reasoning = 5
	if a, _ := rulesAnswer(r0); !a.Reasoned {
		t.Error("an answer with reasoning not counted as reasoned")
	}
	// A live answer with thinking on that thought nothing: checked all the same; one with thinking
	// off (reasoning not counted) is not. Only the gateway's own counts are checked for max_tokens.
	lv := rec("ok", 10, 1000, 10)
	lv.facts.out, lv.facts.reasoning, lv.Counted = 10, 0, "gateway"
	if a, _ := rulesAnswer(lv); !a.Reasoned || !a.Counted {
		t.Errorf("a live answer with thinking on: %+v", a)
	}
	lv.facts.reasoning = -1
	if a, _ := rulesAnswer(lv); a.Reasoned {
		t.Error("a live answer with thinking off counted as reasoned")
	}
	if a, _ := rulesAnswer(rec("ok", 10, 1000, 10)); a.Counted {
		t.Error("a record without the gateway's count counted for max_tokens")
	}
	// No signals (an older record): the count.
	r := rec(outcomePreempted, 700, 1000, 0)
	r.Signals = nil
	if a, ok := rulesAnswer(r); !ok || a.Out != 700 {
		t.Errorf("without signals: %+v %v", a, ok)
	}
	for _, r := range []*usageRecord{rec("failed", 10, 1, 1), rec(outcomeBlocked, 10, 1, 1), {Node: "n", Outcome: "ok"}, {Outcome: "ok", Tokens: &creditTokens{}}} {
		if _, ok := rulesAnswer(r); ok {
			t.Errorf("checked: %+v", r)
		}
	}
}

// The speed what-if decides as the check does, at the exact limit too: 185 tokens in 285 ms after a
// burst of 128 need 200 tok/s by division (200.00000000000003), and pass the check at 200.
func TestRulesWhatIfAgreesWithTheCheck(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		out   int
		ms    int64
		rate  float64
		burst int
	}{{185, 285, 200, 128}, {186, 285, 200, 128}, {128 + 57, 285, 199.99, 128}, {1000, 3000, 290.6, 128}, {300, 0, 50, 128}} {
		v := VerifyConfig{SpeedRate: c.rate, SpeedBurst: c.burst}
		want := len(v.failedChecks(answerFacts{out: c.out, durMs: c.ms, reasoning: -1})) > 0
		w := rulestats.NewWindow(c.burst, time.Hour)
		now := time.Now()
		w.Add(rulestats.Answer{Time: now, Node: "n-0000000a", Account: "acct", Out: c.out, DurMs: c.ms})
		rep := w.Report(rulestats.Since(now, 1), nil, c.rate)
		if wi := rep.WhatIf[0]; (wi.Answers == 1) != want || (wi.Nodes == 1) != want || (wi.Accounts == 1) != want {
			t.Errorf("%d tokens in %d ms at %v: what-if %+v, the check fails it: %v", c.out, c.ms, c.rate, wi, want)
		}
	}
}

// usageLine is one usage log line.
func usageLine(at time.Time, node, operator, outcome string, completion int, ms int64, checks ...string) string {
	c := ""
	if len(checks) > 0 {
		c = fmt.Sprintf(`,"checks":["%s"]`, strings.Join(checks, `","`))
	}
	tps := 0.0
	if ms > 0 {
		tps = float64(completion) / (float64(ms) / 1000)
	}
	return fmt.Sprintf(`{"time":%q,"node":%q,"operator":%q,"model":"m","outcome":%q,"usage":{"completion_tokens":%d,"duration_ms":%d},"tokens":{"prompt":10,"cached":0,"completion":%d},"signals":{"tps":%.1f}%s}`,
		at.UTC().Format(time.RFC3339Nano), node, operator, outcome, completion, ms, completion, tps, c)
}

// The card on /account/ops: the window is filled from the usage log at start and from each answer
// after; it lists every rule with its mode and limits, flags at the current limits, the speed what-if
// at the rates asked for (?rates=) and the current one, the share inside the burst and the highest
// rate needed; the model check is off here.
func TestOpsRulesCard(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Now().UTC()
	usage := filepath.Join(dir, "usage.jsonl")
	lines := []string{
		usageLine(now.Add(-2*time.Hour), "n-a", "gh:2", "ok", 100, 1000),                  // inside the burst
		usageLine(now.Add(-3*time.Hour), "n-a", "gh:2", "ok", 128+200*10, 10000, "speed"), // needs 200 tok/s
		usageLine(now.Add(-4*time.Hour), "n-b", "gh:3", "ok", 128+50*4, 4000, "speed"),    // needs 50, flagged at a lower limit then
		usageLine(now.Add(-4*time.Hour), "n-b", "gh:3", "failed", 9000, 1000),             // not checked
		usageLine(now.Add(-9*24*time.Hour), "n-old", "gh:4", "ok", 9000, 1000, "speed"),   // before the window
	}
	if err := os.WriteFile(usage, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := New(Config{StateDir: dir, UsageLog: usage, Verify: VerifyConfig{SpeedRate: 300, SpeedBurst: 128},
		Accounts: &AccountsConfig{File: dir + "/accounts.json", PublicURL: "https://site.test", Admins: []string{"gh:1"},
			SessionSecret: strings.Repeat("s", 32), GitHubClientID: "id", GitHubClientSecret: "secret"}}, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	g.accounts.SignIn("gh:1", now)
	g.accounts.SetStatus("gh:1", StatusActive)
	// A live answer, as relay.commit counts it: needs 400 tok/s, over the current limit.
	rulesAdd(g.rules, &usageRecord{Time: now, Node: "n-c", Operator: "gh:5", Outcome: "ok", Tokens: &creditTokens{Completion: 128 + 400*2},
		Usage: protocol.Usage{DurationMs: 2000}})

	req := httptest.NewRequest(http.MethodGet, "/account/ops?rates=100,250", nil)
	req.AddCookie(&http.Cookie{Name: g.cookieName(sessionCookie), Value: signSession(g.acfg.SessionSecret, "gh:1", now.Add(time.Hour))})
	w := httptest.NewRecorder()
	g.handleOps(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	page := w.Body.String()
	i := strings.Index(page, `id="rules"`)
	if i < 0 {
		t.Fatal("no rules card")
	}
	card := page[i:]
	if j := strings.Index(card, `id="checks"`); j > 0 {
		card = card[:j]
	}
	for _, want := range []string{
		`data-rule="speed"`, `data-rule="reasoning-budget"`, `data-rule="max-tokens"`, `data-rule="model-check"`,
		"300 tok/s after a burst of 128 tokens", "last 7 days",
		`data-in-burst>1 of 4 (25.0%)`, `data-max-needed>400.0 tok/s`,
		`data-whatif="100"`, `data-whatif="250"`, `data-whatif="300"`, `current</span>`,
		"does not run: it needs the gateway&#39;s own token counts", `data-checked>–`, `data-checked>4`,
		"Catches:",
	} {
		if !strings.Contains(card, want) {
			t.Errorf("the card lacks %q", want)
		}
	}
	// At 100 tok/s: the answers needing 200 and 400 (nodes n-a and n-c); at 300, the current one: n-c's.
	row := func(rate string) string {
		k := strings.Index(card, `data-whatif="`+rate+`"`)
		if k < 0 {
			return ""
		}
		r := card[k:]
		return r[:strings.Index(r, "</tr>")]
	}
	if r := row("100"); !strings.Contains(r, "data-fail>2<") || !strings.Contains(r, `data-label="Nodes" class="num">2<`) {
		t.Errorf("what-if at 100: %s", r)
	}
	if r := row("300"); !strings.Contains(r, "data-fail>1<") {
		t.Errorf("what-if at 300: %s", r)
	}
	// The speed rule's flags at the current limits (n-c's), and the count recorded then (n-a's and n-b's).
	k := strings.Index(card, `data-rule="speed"`)
	speed := card[k : k+strings.Index(card[k:], "</tr>")]
	if !strings.Contains(speed, "data-flagged>1") || !strings.Contains(speed, "recorded when checked: 2") || strings.Contains(card, "n-old") {
		t.Errorf("speed row: %s", speed)
	}
	if !strings.Contains(card, `<td colspan="4" class="mut">off</td>`) {
		t.Error("the model check is not shown as off")
	}
}

// With no answers, the check off and no model check, the card still renders and says so; with one
// model checked, it shows the coverage and the withhold setting.
func TestOpsRulesCardEmptyAndModelCheck(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 10, 12, 30, 0, 0, time.UTC)
	render := func(g *Gateway, nodes []opsNode) string {
		d := opsData{Tab: opsTabNodes, Rules: opsRulesCard(g.rules, g.cfg.Verify, g.tok != nil, g.mc, nodes, nil, now)}
		d.shell = shell{Title: "Operations"}
		var b strings.Builder
		if err := opsTmpl.Execute(&b, d); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	g := withRoutingForTest(&Gateway{log: quietLog(), cfg: Config{Verify: VerifyConfig{Mode: VerifyOff}}})
	page := render(g, nil)
	for _, want := range []string{`id="rules"`, "No answers in the window.", "verify.mode is off: no answer is checked"} {
		if !strings.Contains(page, want) {
			t.Errorf("the empty card lacks %q", want)
		}
	}
	if strings.Contains(page, "data-whatif") || strings.Contains(page, `id="rules-coverage"`) {
		t.Error("a what-if without answers, or coverage with the model check off")
	}

	st := ModelCheckState{ObservingSince: now.Add(-24 * time.Hour), Thresholds: modelcheck.DefaultThresholds, Withhold: true,
		Nodes: map[string]*ModelCheckNode{
			"n-a": {Node: "n-a", Model: "m", LastSeen: now, Dropped: 3, Checks: []ModelCheckResult{{At: now.Add(-time.Hour), Verdict: modelcheck.Pass}}},
		}}
	w := rulestats.NewWindow(DefaultSpeedBurst, rulesSpan)
	w.Add(rulestats.Answer{Time: now, Node: "n-b", Out: 10, DurMs: 100})
	g = withRoutingForTest(&Gateway{log: quietLog(), rules: w, tok: &Tokenizer{},
		mc: &modelChecker{cfg: ModelCheckConfig{Withhold: true, Now: func() time.Time { return now }}, st: st}})
	page = render(g, []opsNode{{ID: "n-a"}})
	for _, want := range []string{`data-checked>1 of 2`, `data-not-checked>n-b`, "1 passed, 0 failed</span>",
		"held on a failed check whatever the switch",
		`data-unanswered>3`, "observe (withhold on, in effect from 2026-03-12 12:30 UTC)", "KL 0.0085 per check of 4 prompts",
		`data-in-burst>1 of 1 (100.0%)`, "observe"} {
		if !strings.Contains(page, want) {
			t.Errorf("the card lacks %q", want)
		}
	}
	if strings.Contains(page, "does not run") {
		t.Error("with a tokenizer every rule runs")
	}
}

// "Needs you" on the operations page's Now tab, and the failed checks on Nodes and checks, are read from
// what the cards already hold: a hold (a guard's, the model check's or the replay checks', each with its
// own cause and link), a held connector host, a connected node with a failed
// model check, replay group or capacity probe, and the health warnings. A node that left with a failed
// check, a passing one and an open probe are not listed; a hold's own warning is its card. Failed answer
// checks are counters since the gateway started: they are listed on Nodes and checks, after the rest,
// and raise no card and no count. The tabs' labels count what is theirs. Only a hold on record makes a
// node held: after a check's hold is cleared, the check's own mark (its row's Held) stays until it next
// sees the node, and must raise no held card and no count, the node offline (n-cleared) or back (n-back).
func TestOpsNeedsAndFlags(t *testing.T) {
	t.Parallel()
	at := time.Now()
	d := opsData{Tab: opsTabNow, CheckMode: VerifyObserve, NodesURL: opsURL(opsTabNodes, ""), ScienceURL: opsURL(opsTabScience, ""),
		GrowthURL: opsURL(opsTabGrowth, ""), NowURL: opsURL(opsTabNow, ""),
		Holds: []opsHold{{Node: "n-held", Rule: "file-upload", Reason: "netcat sending a file to a host and port", Since: "03-10 09:14", Ago: "2.0 h ago",
			At: "2026-03-10T09:14:00Z", Recorded: true},
			{Node: "n-mc", Rule: ruleModelCheck, Reason: "2 failed checks", Since: "03-10 10:00", Ago: "74 min ago", At: "2026-03-10T10:00:00Z", Recorded: true, Connected: true},
			{Node: "n-rp", Rule: ruleReplayCheck, Since: "03-10 11:00", Ago: "14 min ago", At: "2026-03-10T11:00:00Z", Connected: true}},
		HostHolds: []opsHostHold{{Connector: "boinc", Kind: "host", ID: "377", Rule: "file-upload", Pilot: "p-1", Since: "03-10 09:14", Until: "03-11 09:14 UTC"}},
		ModelCheck: &opsModelCheck{Rows: []opsMCRow{
			{Node: "n-fail", Result: MCFail, Reasons: "KL 0.3100", Last: "fail, 5 min ago", Connected: true},
			{Node: "n-cleared", Result: MCFail, Last: "fail, 1.0 h ago", Held: true},
			{Node: "n-back", Result: MCFail, Last: "fail, 1.0 h ago", Held: true, Connected: true},
			{Node: "n-suspect", Result: MCSuspect, Last: "fail, 2 min ago", Connected: true},
			{Node: "n-gone", Result: MCFail, Last: "fail, 3 days ago"},
			{Node: "n-held", Result: MCFail, Last: "fail, 3 h ago", Connected: true},
			{Node: "n-ok", Result: MCPass, Last: "pass, 1 min ago", Connected: true}}},
		Replay: &opsReplay{Rows: []opsMCRow{{Node: "n-fail", Result: MCFail, Last: "fail, 9 min ago", Connected: true},
			{Node: "n-cleared", Result: MCFail, Last: "fail, 2.0 h ago", Held: true}}},
		Capacity: &capprobe.Card{Rows: []capprobe.CardRow{
			{Key: "a", Node: "n-cap", Result: capprobe.Fail, Final: true, Connected: true, Reason: "needle missing", Attempt: "fail, 4 min ago (3 of 3)"},
			{Key: "b", Node: "n-open", Result: capprobe.Fail, Connected: true},
			{Key: "c", Node: "n-capgone", Result: capprobe.Fail, Final: true}}},
		Checks: []opsCheck{{Node: "n-fast", Answers: 410, Failed: 2, Rules: "speed 2"}, {Node: "n-ok", Answers: 9}, {Node: "n-left", Answers: 5, Failed: 5, Rules: "speed 5"}},
		Warnings: []healthWarning{{Rule: ruleNodeHeld, Text: "A guard holds a node since 03-10 09:14 UTC (rule file-upload)."},
			{Rule: ruleNoChat, Text: "3 node(s) online, 3 may serve science, none may serve people's chats or API requests."},
			{Rule: ruleHeartbeat, Text: "Heartbeat planner is late."}},
	}
	connected := map[string]bool{"n-fail": true, "n-suspect": true, "n-held": true, "n-ok": true, "n-cap": true, "n-open": true, "n-fast": true}
	d.Flags, d.Observed = opsFlags(&d, connected)
	d.Needs = opsNeeds(&d, at)
	d.Tabs = opsTabs(&d)
	if len(d.Observed) != 1 || d.Observed[0].Node != "n-fast" {
		t.Fatalf("observed %+v, want n-fast alone (n-left is gone, n-ok failed nothing)", d.Observed)
	}
	var flagged []string
	for _, f := range d.Flags {
		flagged = append(flagged, fmt.Sprintf("%s:%d", f.Node, len(f.Reasons)))
	}
	if got, want := strings.Join(flagged, " "), "n-back:1 n-cap:1 n-fail:2 n-suspect:1"; got != want {
		t.Fatalf("flags %q, want %q", got, want)
	}
	var needs []string
	for _, n := range d.Needs {
		needs = append(needs, n.Rule+"/"+n.Subject+"/"+n.Tab)
	}
	if got, want := strings.Join(needs, " "), "node-held/n-held/nodes node-held/n-mc/nodes node-held/n-rp/nodes host-held/boinc/host/377/nodes node-flagged/n-back/nodes node-flagged/n-cap/nodes "+
		"node-flagged/n-fail/nodes node-flagged/n-suspect/nodes no-chat-nodes//nodes heartbeat//science"; got != want {
		t.Fatalf("needs %q, want %q", got, want)
	}
	if c := fmt.Sprint(d.Tabs[0].Count, d.Tabs[1].Count, d.Tabs[2].Count, d.Tabs[3].Count); c != "10 9 1 0" {
		t.Fatalf("the tabs count %s", c)
	}
	render := func(d opsData) string {
		d.shell = shell{Title: "Operations"}
		var b strings.Builder
		if err := opsTmpl.Execute(&b, d); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	now := render(d)
	for _, want := range []string{"Needs you (10)", `<strong><code>n-held</code></strong> is held: a guard stopped one of its answers, netcat sending a file to a host and port (rule file-upload).`,
		"Held since 03-10 09:14 UTC, 2.0 h ago. It serves nothing until the hold is cleared. It is not connected now.",
		`<span class="badge held">Held computer</span>`, `<strong><code>boinc host 377</code></strong> is held with the pilot that ran on it (rule file-upload).`,
		`href="/account/ops?tab=nodes#host-holds">See the held hosts</a>`,
		"It fails the model check: its answers do not match the reference model&#39;s (KL 0.3100). Last: fail, 5 min ago.", "And 1 more failed: see its checks. It still serves.",
		`data-rule="node-flagged" data-subject="n-back">` + "\n" + `<span class="badge paused">Failed check</span>`, "One model check failed; a second failed check fails the node. Last: fail, 2 min ago.",
		"It failed the capacity probe: it did not take a prompt that fills its tier&#39;s context (needle missing). Last attempt: fail, 4 min ago (3 of 3).",
		// A hold by a check says so and links to the check's card; one not yet recorded says why it has no button.
		`<strong><code>n-mc</code></strong> is held: it failed the model check, 2 failed checks (rule model-check).`, `href="/account/ops?tab=nodes#model-check">See the model check</a>`,
		`<strong><code>n-rp</code></strong> is held: it failed the replay checks (rule replay-check).`, `href="/account/ops?tab=nodes#replay-check">See the replay checks</a>`,
		"Held since 03-10 11:00 UTC, 14 min ago. It serves nothing until the hold is cleared. The hold is not in the accounts file yet, so the page cannot clear it: " +
			"the gateway retries the write, and the button shows once it is recorded.", `<span class="mut small" data-note>not recorded yet</span>`,
		`data-rule="no-chat-nodes">` + "\n" + `<span class="badge paused">Warning</span>`, `href="/account/ops?tab=nodes#nodes">See the nodes</a>`,
		`href="/account/ops?tab=science#heartbeats">See the heartbeats</a>`, `href="/account/ops?tab=nodes#flagged">See its checks</a>`,
		`data-tab="science">Science <span class="count" data-count>1</span><span class="sr-only"> need attention</span>`, `data-tab="growth">Growth</a>`} {
		if !strings.Contains(now, want) {
			t.Errorf("the Now tab lacks %q", want)
		}
	}
	if strings.Count(now, `<li class="card need`) != 10 || strings.Count(now, `action="/account/ops/clear"`) != 2 || strings.Contains(now, "n-fast") || strings.Contains(now, "n-cleared") ||
		strings.Count(now, `<span class="badge held">Held node</span>`) != 3 || strings.Contains(now, "holds it") ||
		strings.Count(now, "a guard stopped one of its answers") != 1 || strings.Count(now, "See the evidence") != 1 || strings.Count(now, "data-note") != 1 || strings.Contains(now, "n-gone") ||
		strings.Contains(now, "n-left") || strings.Contains(now, "n-open") || strings.Contains(now, "A guard holds a node") {
		t.Errorf("the Now tab's cards: %s", now[strings.Index(now, `id="warnings"`):strings.Index(now, `id="summary"`)])
	}
	// What needs the operator is the first thing below the tabs: the held node, then the rest.
	if at := strings.Index(now, `<li class="card need`); !strings.HasPrefix(now[at:], `<li class="card need bad" data-rule="node-held" data-subject="n-held">`) ||
		at > strings.Index(now, `id="summary"`) {
		t.Error("the Now tab's order is not: needs you, everything else")
	}
	// The page has no runner, attempts, queue or candidates card, and nothing links to one.
	for _, tab := range []string{opsTabNow, opsTabNodes, opsTabScience, opsTabGrowth} {
		d.Tab = tab
		page := render(d)
		for _, gone := range []string{`id="runner"`, `id="attempts"`, `id="queue"`, `id="candidates"`, `id="finished"`, "#runner", "#attempts", "#queue",
			"#candidates", "#finished", "Contract ends", "runner status"} {
			if strings.Contains(page, gone) {
				t.Errorf("the %s tab still has %q", tab, gone)
			}
		}
	}
	if sci := render(d2(d, opsTabScience)); !strings.Contains(sci, `<div class="card" id="tasks"><h2>Task queue</h2>`) {
		t.Error("the Science tab lacks the task queue")
	}
	d.Tab = opsTabNodes
	d.Tabs = opsTabs(&d)
	nodes := render(d)
	for _, want := range []string{`id="flag-summary"><strong>3</strong> nodes held, <strong>1</strong> connector hosts or users held, <strong>4</strong> with a failed check`,
		`data-observed>Not counted: 1 with failed answer checks since the gateway started, listed below.</span>`,
		"Failed answer checks since the gateway started (1)", `data-observed="n-fast"`, `<span class="badge offline">since the start</span>`,
		"2 of its 410 answers failed an answer check since the gateway started (speed 2). The checks only observe: it keeps serving and keeps its credit.",
		"Failed checks (4)", `data-flag="n-fail"`, `<a href="#model-check">Model check</a>`, `<a href="#replay-check">Replay checks</a>`, `<a href="#capacity-probe">Capacity probe</a>`,
		`<a href="#checks">Answer checks</a>`, `<span class="badge paused">still serving</span>`, `name="tab" value="nodes"`} {
		if !strings.Contains(nodes, want) {
			t.Errorf("the Nodes and checks tab lacks %q", want)
		}
	}
	// Held and flagged nodes first, each group with its count, then the nodes online and the checks.
	order := []string{`id="flag-summary"`, `id="holds"`, `id="host-holds"`, `id="flagged"`, `id="observed"`, `id="nodes"`, `id="model-check"`, `id="capacity-probe"`, `id="replay-check"`, `id="checks"`, `id="host-classes"`}
	for i := 1; i < len(order); i++ {
		if a, b := strings.Index(nodes, order[i-1]), strings.Index(nodes, order[i]); a < 0 || b < a {
			t.Errorf("on Nodes and checks, %s does not come before %s", order[i-1], order[i])
		}
	}
	if strings.Contains(nodes, `data-flag="n-cleared"`) || strings.Count(nodes, `<span class="badge paused">still serving</span>`) != 4 ||
		strings.Contains(nodes, `data-flag="n-held"`) || strings.Contains(nodes, `data-flag="n-fast"`) || strings.Contains(nodes, `id="warnings"`) {
		t.Error("a node a guard holds is listed with the failed checks too, or the tab shows the Now tab's cards")
	}

	// Enforce mode says what the failed answers cost; nothing to report is one line, and no tab has a count.
	e := opsData{CheckMode: VerifyEnforce, Checks: d.Checks}
	if f, o := opsFlags(&e, connected); len(f) != 0 || len(o) != 1 || !strings.Contains(o[0].Reasons[0].Text, "The checks enforce: those answers earned nothing.") {
		t.Errorf("enforce mode: %+v %+v", f, o)
	}
	// Failed answer checks alone: nothing needs the operator and no tab counts them, but the tab lists them.
	only := opsData{Tab: opsTabNow, CheckMode: VerifyObserve, Checks: d.Checks}
	only.Flags, only.Observed = opsFlags(&only, connected)
	only.Needs = opsNeeds(&only, at)
	only.Tabs = opsTabs(&only)
	if page := render(only); len(only.Observed) != 1 || !strings.Contains(page, "Nothing needs you") || strings.Contains(page, "data-count") {
		t.Errorf("failed answer checks alone raise a card or a count: %s", page)
	}
	only.Tab = opsTabNodes
	if page := render(only); !strings.Contains(page, `<p class="card ok" id="flag-summary">No node is held and none has a failed check, of 0 connected. <span class="mut" data-observed>`) ||
		!strings.Contains(page, `id="observed"`) || strings.Contains(page, `id="flagged"`) {
		t.Errorf("failed answer checks alone on Nodes and checks: %s", page)
	}
	quiet := opsData{Tab: opsTabNow, Checks: []opsCheck{{Node: "n-ok", Answers: 9}}, ModelCheck: &opsModelCheck{Rows: d.ModelCheck.Rows[6:]}}
	quiet.Flags, quiet.Observed = opsFlags(&quiet, connected)
	quiet.Needs = opsNeeds(&quiet, at)
	quiet.Tabs = opsTabs(&quiet)
	if page := render(quiet); !strings.Contains(page, `<p class="card ok">Nothing needs you: no node is held or has a failed check, and there is no warning.</p>`) ||
		strings.Contains(page, "data-count") || strings.Contains(page, `<li class="card need`) || strings.Contains(page, "Needs you (") {
		t.Errorf("a page with nothing to report: %s", page)
	}
	quiet.Tab = opsTabNodes
	if page := render(quiet); !strings.Contains(page, `<p class="card ok" id="flag-summary">No node is held and none has a failed check, of 0 connected.</p>`) ||
		strings.Contains(page, `id="flagged"`) || strings.Contains(page, `id="holds"`) || strings.Contains(page, `id="observed"`) {
		t.Errorf("Nodes and checks with nothing flagged: %s", page)
	}

	// The tabs' addresses: the default tab and the default project are left out.
	for want, got := range map[string]string{"/account/ops": opsURL(opsTabNow, ""), "/account/ops?tab=nodes": opsURL(opsTabNodes, ""),
		"/account/ops?project=lab+2": opsURL(opsTabNow, "lab 2"), "/account/ops?project=b&tab=growth": opsURL(opsTabGrowth, "b")} {
		if got != want {
			t.Errorf("opsURL %q, want %q", got, want)
		}
	}
	for name, want := range map[string]string{"": opsTabNow, "now": opsTabNow, "Nodes": opsTabNow, "nodes": opsTabNodes, "science": opsTabScience, "growth": opsTabGrowth, "x": opsTabNow} {
		if got := opsTabOf(name); got != want {
			t.Errorf("opsTabOf(%q) = %q, want %q", name, got, want)
		}
	}
}

// d2 is d on another tab.
func d2(d opsData, tab string) opsData {
	d.Tab = tab
	return d
}
