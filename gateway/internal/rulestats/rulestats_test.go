// SPDX-License-Identifier: Apache-2.0
package rulestats

import (
	"math"
	"slices"
	"testing"
	"time"
)

// Needed is the speed check's own boundary: an answer fails at rate r exactly when Needed > r.
func TestNeeded(t *testing.T) {
	for _, c := range []struct {
		out   int
		durMs int64
		want  float64
	}{
		{128, 1000, 0},  // at the burst: inside it
		{100, 0, 0},     // inside the burst, no time: still never fails
		{228, 2000, 50}, // 100 tokens past the burst in 2 s
		{1128, 10000, 100},
		{300, 0, math.Inf(1)}, // past the burst without a time: fails at any rate
	} {
		if got := Needed(c.out, c.durMs, 128); got != c.want {
			t.Errorf("Needed(%d, %d) = %v, want %v", c.out, c.durMs, got, c.want)
		}
	}
	// Against the check's own inequality, out > burst + rate x seconds.
	for _, out := range []int{200, 300, 1000, 5000} {
		for _, ms := range []int64{500, 3000, 20000} {
			for _, rate := range []float64{50, 150, 300} {
				fails := float64(out) > 128+rate*float64(ms)/1000
				if got := Needed(out, ms, 128) > rate; got != fails {
					t.Errorf("out %d in %d ms at %v: what-if %v, check %v", out, ms, rate, got, fails)
				}
			}
		}
	}
}

// The window: answers checked, those inside the burst, the flags as recorded with their distinct
// nodes and accounts, and the what-if per rate (the current one added and marked), the largest and
// 99th percentile needed rate; nothing before since.
func TestWindowReport(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 30, 0, 0, time.UTC)
	w := NewWindow(128, 7*24*time.Hour)
	add := func(ago time.Duration, node, acct string, out int, ms int64, checks ...string) {
		w.Add(Answer{Time: now.Add(-ago), Node: node, Account: acct, Out: out, DurMs: ms, Checks: checks})
	}
	add(time.Hour, "n-a", "acct-1", 100, 1000)                     // inside the burst
	add(time.Hour, "n-a", "acct-1", 128+180*10, 10000, "speed")    // needs 180 tok/s
	add(2*time.Hour, "n-b", "acct-1", 128+220*5, 5000)             // needs 220
	add(3*time.Hour, "n-c", "acct-2", 128+90*20, 20000)            // needs 90
	add(3*time.Hour, "n-c", "acct-2", 50, 400, "max-tokens")       // inside the burst, flagged by another rule
	add(3*time.Hour, "n-d", "", 128+400*2, 2000, "speed")          // needs 400, no account
	add(8*24*time.Hour, "n-old", "acct-9", 128+900, 1000, "speed") // before the window

	rep := w.Report(Since(now, 7), []float64{150, 200, 250}, 300)
	if rep.Checked != 6 || rep.InBurst != 2 || rep.Nodes != 4 || rep.Accounts != 2 || rep.Burst != 128 || rep.Approx {
		t.Fatalf("totals %+v", rep)
	}
	if got := rep.Flagged["speed"]; got != (Count{Answers: 2, Nodes: 2, Accounts: 1}) {
		t.Errorf("speed flags %+v", got)
	}
	if got := rep.Flagged["max-tokens"]; got != (Count{Answers: 1, Nodes: 1, Accounts: 1}) {
		t.Errorf("max-tokens flags %+v", got)
	}
	want := []WhatIf{
		{Rate: 150, Count: Count{Answers: 3, Nodes: 3, Accounts: 1}}, // 180, 220, 400
		{Rate: 200, Count: Count{Answers: 2, Nodes: 2, Accounts: 1}}, // 220, 400
		{Rate: 250, Count: Count{Answers: 1, Nodes: 1, Accounts: 0}}, // 400 (no account)
		{Rate: 300, Current: true, Count: Count{Answers: 1, Nodes: 1}},
	}
	if !slices.Equal(rep.WhatIf, want) {
		t.Errorf("what-if\n got %+v\nwant %+v", rep.WhatIf, want)
	}
	if math.Abs(rep.MaxNeeded-400) > 1e-9 {
		t.Errorf("max needed %v", rep.MaxNeeded)
	}
	// 6 answers: the 99th percentile is the largest (index min(5, 5) ascending).
	if rep.P99Needed != rep.MaxNeeded {
		t.Errorf("p99 needed %v", rep.P99Needed)
	}
	if !rep.Answered("n-c") || rep.Answered("n-old") || !slices.Equal(rep.AnsweredNodes(), []string{"n-a", "n-b", "n-c", "n-d"}) {
		t.Errorf("answered %v", rep.AnsweredNodes())
	}
	// A shorter window from the same sums.
	if r := w.Report(Since(now, 0).Add(-time.Hour), nil, 300); r.Checked != 2 || len(r.WhatIf) != 1 || !r.WhatIf[0].Current {
		t.Errorf("the last hour: %+v", r)
	}
}

// The 99th percentile counts the answers inside the burst at 0; the largest rates of an hour are
// kept, so the what-if stays exact for them, and an hour with more says its counts are lower bounds.
func TestWindowPercentileAndBound(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 30, 0, 0, time.UTC)
	w := NewWindow(0, 24*time.Hour)
	for i := 1; i <= 200; i++ { // needed rates 1..200 tok/s (1 s each, no burst)
		w.Add(Answer{Time: now, Node: "n", Out: i, DurMs: 1000})
	}
	rep := w.Report(Since(now, 1), []float64{100}, 500)
	// ascending index min(199, 198) = 198: the value 199.
	if rep.P99Needed != 199 || rep.MaxNeeded != 200 || rep.WhatIf[0].Answers != 100 || rep.Approx {
		t.Fatalf("p99 %v max %v what-if %+v approx %v", rep.P99Needed, rep.MaxNeeded, rep.WhatIf, rep.Approx)
	}

	w = NewWindow(0, 24*time.Hour)
	for i := 0; i < keepRates+10; i++ {
		w.Add(Answer{Time: now, Node: "n", Out: 1 + i%50, DurMs: 1000})
	}
	w.Add(Answer{Time: now, Node: "m", Out: 1000, DurMs: 1000})
	rep = w.Report(Since(now, 1), []float64{500}, 2000)
	if !rep.Approx || rep.MaxNeeded != 1000 || rep.WhatIf[0].Answers != 1 || rep.WhatIf[0].Nodes != 1 {
		t.Fatalf("beyond the kept rates: %+v", rep)
	}
}

// A window longer than MaxDays is cut to it rather than overflowing into the future; answers with
// reasoning are counted apart.
func TestSinceBoundAndReasoned(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 30, 0, 0, time.UTC)
	if s := Since(now, 106752); !s.Equal(Since(now, MaxDays)) || !s.Before(now) {
		t.Errorf("Since of a huge window: %v", s)
	}
	w := NewWindow(128, 24*time.Hour)
	w.Add(Answer{Time: now, Node: "n", Out: 1, Reasoned: true})
	w.Add(Answer{Time: now, Node: "n", Out: 1})
	if r := w.Report(Since(now, 1), nil, 300); r.Checked != 2 || r.Reasoned != 1 {
		t.Errorf("reasoned %d of %d", r.Reasoned, r.Checked)
	}
}

// Old hours go as newer answers come; an empty or nil window reports zeros with the what-if rows.
func TestWindowPrunesAndEmpty(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 30, 0, 0, time.UTC)
	w := NewWindow(128, 24*time.Hour)
	w.Add(Answer{Time: now.Add(-72 * time.Hour), Node: "n-old", Out: 1})
	w.Add(Answer{Time: now, Node: "n", Out: 1})
	if len(w.hours) != 1 {
		t.Errorf("hours kept: %d", len(w.hours))
	}
	w.Add(Answer{Time: now.Add(-72 * time.Hour), Node: "n-late", Out: 1}) // too old when it comes
	if r := w.Report(time.Time{}, nil, 300); r.Checked != 1 {
		t.Errorf("checked %d", r.Checked)
	}
	var nilW *Window
	nilW.Add(Answer{Time: now})
	r := nilW.Report(now, []float64{200, 150}, 300)
	if r.Checked != 0 || len(r.WhatIf) != 3 || r.WhatIf[0].Rate != 150 || !r.WhatIf[2].Current || r.MaxNeeded != 0 {
		t.Errorf("nil window %+v", r)
	}
}

// Coverage: the nodes that answered, those the check saw in the window and those online; checked
// are those with a check in the window; the unanswered probes are all time.
func TestModelCoverage(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 30, 0, 0, time.UTC)
	since := Since(now, 7)
	w := NewWindow(128, 7*24*time.Hour)
	w.Add(Answer{Time: now, Node: "n-answered", Out: 1})
	w.Add(Answer{Time: now, Node: "n-checked", Out: 1})
	rep := w.Report(since, nil, 300)
	mc := []ModelNode{
		{Node: "n-checked", LastSeen: now, Dropped: 2, Checks: []ModelCheck{{At: now.Add(-10 * 24 * time.Hour), Verdict: "fail"},
			{At: now.Add(-time.Hour), Verdict: "pass"}, {At: now, Verdict: "error"}}},
		{Node: "n-seen", LastSeen: now.Add(-time.Hour), Dropped: 4},
		{Node: "n-gone", LastSeen: now.Add(-20 * 24 * time.Hour), Checks: []ModelCheck{{At: now.Add(-20 * 24 * time.Hour), Verdict: "pass"}}},
	}
	c := ModelCoverage(&rep, mc, []string{"n-online"}, since)
	if c.Nodes != 4 || c.Checked != 1 || c.Passed != 1 || c.Failed != 0 || c.Errors != 1 || c.Unanswered != 6 ||
		!slices.Equal(c.NotChecked, []string{"n-answered", "n-online", "n-seen"}) {
		t.Fatalf("coverage %+v", c)
	}
	if c := ModelCoverage(&Report{}, nil, nil, since); c.Nodes != 0 || c.NotChecked != nil {
		t.Errorf("empty %+v", c)
	}

	// A host's record: its latest pilot has the checks, an earlier one shares them. Both count as
	// checked nodes, the checks once; a pilot's own record wins over a shared one, in either order.
	checks := []ModelCheck{{At: now, Verdict: "pass"}}
	for _, mc := range [][]ModelNode{
		{{Node: "p-own", LastSeen: now}, {Node: "p-latest", LastSeen: now, Checks: checks, Dropped: 1},
			{Node: "p-earlier", LastSeen: now.Add(-time.Hour), Checks: checks, Shared: true},
			{Node: "p-own", LastSeen: now, Checks: checks, Shared: true}},
		{{Node: "p-own", LastSeen: now, Checks: checks, Shared: true}, {Node: "p-latest", LastSeen: now, Checks: checks, Dropped: 1},
			{Node: "p-earlier", LastSeen: now.Add(-time.Hour), Checks: checks, Shared: true}, {Node: "p-own", LastSeen: now}},
	} {
		c := ModelCoverage(&Report{}, mc, nil, since)
		if c.Nodes != 3 || c.Checked != 2 || c.Passed != 1 || c.Unanswered != 1 || !slices.Equal(c.NotChecked, []string{"p-own"}) {
			t.Errorf("shared records: %+v", c)
		}
	}
}

// At the exact limit the what-if decides by multiplication, as the check: 185 tokens in 285 ms after
// a burst of 128 pass at 200 tok/s (their needed rate divides to 200.00000000000003); one more fails.
func TestWhatIfAtTheExactLimit(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 30, 0, 0, time.UTC)
	if Fails(185, 285, 128, 200) || !Fails(186, 285, 128, 200) || Needed(185, 285, 128) <= 200 {
		t.Fatal("Fails or Needed at the limit")
	}
	w := NewWindow(128, 24*time.Hour)
	w.Add(Answer{Time: now, Node: "n-a", Account: "x", Out: 185, DurMs: 285})
	if wi := w.Report(Since(now, 1), nil, 200).WhatIf[0]; wi.Answers != 0 || wi.Nodes != 0 || wi.Accounts != 0 {
		t.Errorf("at the limit: %+v", wi)
	}
	w.Add(Answer{Time: now, Node: "n-b", Out: 186, DurMs: 285})
	if wi := w.Report(Since(now, 1), nil, 200).WhatIf[0]; wi.Answers != 1 || wi.Nodes != 1 || wi.Accounts != 0 {
		t.Errorf("one past it: %+v", wi)
	}
}

// A node fails with any answer that fails, not only with its answer of the largest needed rate: 185
// tokens in 285 ms after a burst of 128 rank above 1,934 in 9,030 ms by division, yet only the second
// fails at 200 tok/s.
func TestWhatIfNodeFailsWithAnyAnswer(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 30, 0, 0, time.UTC)
	if Fails(185, 285, 128, 200) || !Fails(1934, 9030, 128, 200) || Needed(185, 285, 128) <= Needed(1934, 9030, 128) {
		t.Fatal("the case's premises")
	}
	w := NewWindow(128, 24*time.Hour)
	w.Add(Answer{Time: now, Node: "n-a", Account: "x", Out: 185, DurMs: 285})
	w.Add(Answer{Time: now, Node: "n-a", Account: "x", Out: 1934, DurMs: 9030})
	if wi := w.Report(Since(now, 1), nil, 200).WhatIf[0]; wi.Answers != 1 || wi.Nodes != 1 || wi.Accounts != 1 {
		t.Errorf("what-if %+v, want 1 answer, 1 node, 1 account", wi)
	}
}
