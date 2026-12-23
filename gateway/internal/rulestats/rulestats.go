// Package rulestats sums the answer checks over a window, for the card "Checks and rules" on the
// operations page and `aisathome-gateway accounts rules`: per rule, the answers checked and those
// flagged, with the distinct nodes and accounts; for the speed rule a what-if at other rates, and
// the rate an answer needed to pass at the current burst; for the model check, its coverage.
//
// The answers come from the gateway's usage records (gateway/rules_ops.go turns one into an
// Answer): the page's window is fed from the usage log when the gateway starts and from each
// answer after, the command reads the log. Both bucket by hour and start at the same hour (Since),
// so they show the same numbers. Counts and node and account ids only: no prompt or answer.
//
// SPDX-License-Identifier: Apache-2.0
package rulestats

import (
	"container/heap"
	"math"
	"slices"
	"sort"
	"sync"
	"time"
)

const (
	// keepRates bounds the needed rates kept per hour: the largest are kept, so the what-if and the
	// percentiles above stay exact while an hour has fewer answers outside the burst than this.
	keepRates = 4096
	// maxIDs bounds the nodes and accounts counted per hour and set (pilots are a node each).
	maxIDs = 65536
)

// Answer is one answer the checks ran on (it could earn credit, and its tokens were counted).
type Answer struct {
	Time    time.Time
	Node    string
	Account string   // the node's account ("" for a node without one and a node on a config token)
	Out     int      // output tokens as the speed check counted them, before any max_tokens cap
	DurMs   int64    // the answer's time as the gateway timed it
	Checks  []string // the rules it failed when it was checked, as recorded
	// Reasoned: the reasoning-budget rule could run on it (thinking was on, and the gateway counted).
	Reasoned bool
	// Counted: the gateway counted its tokens itself (the max-tokens rule could run on it).
	Counted bool
}

// Needed is the rate (tokens per second) an answer of out tokens in durMs needed to pass the speed
// check at burst: 0 inside the burst (it can never fail), +Inf for one outside it without a time.
// Whether it fails at a rate is Fails: dividing can round the other way at the exact limit.
func Needed(out int, durMs int64, burst int) float64 {
	if out <= burst {
		return 0
	}
	if durMs <= 0 {
		return math.Inf(1)
	}
	return float64(out-burst) / (float64(durMs) / 1000)
}

// Fails reports whether an answer of out tokens in durMs fails the speed check at rate and burst,
// computed as the check computes it: out > burst + rate x seconds.
func Fails(out int, durMs int64, burst int, rate float64) bool {
	secs := float64(max(durMs, 0)) / 1000
	return float64(out) > float64(burst)+rate*secs
}

// need is an answer's needed rate, with its tokens and time to compare it as the check does, and
// its node and account.
type need struct {
	rate          float64
	out           int
	durMs         int64
	node, account string
}

// MaxDays bounds a window (ten years): longer ones are cut to it, so the span cannot overflow.
const MaxDays = 3650

// Since is where a window of days ending at now starts: the hour now-days was in, so the page and
// the command count the same hours.
func Since(now time.Time, days int) time.Time {
	days = min(max(days, 0), MaxDays)
	return now.Add(-time.Duration(days) * 24 * time.Hour).UTC().Truncate(time.Hour)
}

// ids is a bounded set of node or account ids, with a value per id (its answer of the largest needed
// rate).
type ids struct {
	m    map[string]need
	over bool // ids not counted: the bound was reached
}

func (s *ids) add(id string, v need) {
	if id == "" {
		return
	}
	if s.m == nil {
		s.m = map[string]need{}
	}
	old, ok := s.m[id]
	if !ok && len(s.m) >= maxIDs {
		s.over = true
		return
	}
	if !ok || v.rate > old.rate {
		s.m[id] = v
	}
}

// minHeap keeps the answers of the largest needed rates of an hour (its smallest on top, to be
// replaced).
type minHeap []need

func (h minHeap) Len() int           { return len(h) }
func (h minHeap) Less(i, j int) bool { return h[i].rate < h[j].rate }
func (h minHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *minHeap) Push(x any)        { *h = append(*h, x.(need)) }
func (h *minHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

// flags are the answers that failed a rule, with their nodes and accounts.
type flags struct {
	answers         int
	nodes, accounts ids
}

// hour is one hour's sums.
type hour struct {
	checked, inBurst int
	reasoned         int     // answers the reasoning-budget rule could run on
	counted          int     // answers whose tokens the gateway counted
	outside          int     // answers outside the burst (needed > 0)
	rates            minHeap // the largest needed rates, at most keepRates
	nodes, accounts  ids     // every node and account with an answer, with its largest needed rate
	flagged          map[string]*flags
}

// Window sums answers per hour for a span back from the latest one. The zero value and a nil
// *Window are empty; NewWindow makes one that counts.
type Window struct {
	mu     sync.Mutex
	burst  int
	span   time.Duration
	hours  map[int64]*hour // by the hour's Unix time
	latest int64
}

// NewWindow sums answers at the speed check's burst for span back from the latest answer.
func NewWindow(burst int, span time.Duration) *Window {
	return &Window{burst: burst, span: span, hours: map[int64]*hour{}}
}

// Burst is the burst the window computes needed rates at.
func (w *Window) Burst() int {
	if w == nil {
		return 0
	}
	return w.burst
}

// Add counts one answer.
func (w *Window) Add(a Answer) {
	if w == nil || w.hours == nil {
		return
	}
	key := a.Time.UTC().Truncate(time.Hour).Unix()
	w.mu.Lock()
	defer w.mu.Unlock()
	if key > w.latest {
		w.latest = key
		for k := range w.hours {
			if k < key-int64(w.span/time.Second)-3600 {
				delete(w.hours, k)
			}
		}
	}
	if key < w.latest-int64(w.span/time.Second)-3600 {
		return
	}
	h := w.hours[key]
	if h == nil {
		h = &hour{flagged: map[string]*flags{}}
		w.hours[key] = h
	}
	h.checked++
	if a.Reasoned {
		h.reasoned++
	}
	if a.Counted {
		h.counted++
	}
	nd := need{rate: Needed(a.Out, a.DurMs, w.burst), out: a.Out, durMs: a.DurMs, node: a.Node, account: a.Account}
	if nd.rate == 0 {
		h.inBurst++
	} else {
		h.outside++
		if len(h.rates) < keepRates {
			heap.Push(&h.rates, nd)
		} else if nd.rate > h.rates[0].rate {
			h.rates[0] = nd
			heap.Fix(&h.rates, 0)
		}
	}
	h.nodes.add(a.Node, nd)
	h.accounts.add(a.Account, nd)
	for _, r := range a.Checks {
		f := h.flagged[r]
		if f == nil {
			f = &flags{}
			h.flagged[r] = f
		}
		f.answers++
		f.nodes.add(a.Node, need{})
		f.accounts.add(a.Account, need{})
	}
}

// flagSum is a rule's flags over several hours.
type flagSum struct {
	answers         int
	nodes, accounts map[string]bool
}

// Count is answers with their distinct nodes and accounts.
type Count struct {
	Answers, Nodes, Accounts int
}

// WhatIf is the speed rule at one rate and the current burst: the answers, nodes and accounts that
// would fail it.
type WhatIf struct {
	Rate    float64
	Current bool // the rate in force
	Count
}

// Report is a window's sums.
type Report struct {
	Since   time.Time
	Burst   int
	Checked int // answers the checks ran on
	InBurst int // of them, inside the burst: they can never fail the speed rule
	// Reasoned are those with reasoning tokens counted: the answers the reasoning-budget rule runs on
	// when every answer has a budget in force (the record keeps neither the budget nor thinking off).
	Reasoned int
	// Counted are those whose tokens the gateway counted: the answers the max-tokens rule runs on.
	Counted int
	// NoTime are answers outside the burst without a time (they fail at any rate).
	NoTime int
	// MaxNeeded and P99Needed are the largest and the 99th percentile (over all answers checked,
	// those inside the burst at 0) of the rate the answers needed at the burst.
	MaxNeeded, P99Needed float64
	Nodes, Accounts      int              // distinct, with an answer in the window
	Flagged              map[string]Count // by rule, as recorded when the answers were checked
	WhatIf               []WhatIf         // the rates asked for, the current one marked, ascending
	// Approx: an hour had more answers outside the burst than are kept, or more nodes than are
	// counted, so the answer counts of the what-if and the percentile are lower bounds.
	Approx bool

	answered map[string]bool
}

// Answered reports whether node had an answer in the window.
func (r *Report) Answered(node string) bool { return r.answered[node] }

// AnsweredNodes lists the nodes with an answer in the window, sorted.
func (r *Report) AnsweredNodes() []string {
	out := make([]string, 0, len(r.answered))
	for n := range r.answered {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Report sums the hours from since on, with the speed rule's what-if at rates and at current
// (marked Current; added if rates lacks it).
func (w *Window) Report(since time.Time, rates []float64, current float64) Report {
	rep := Report{Since: since, Flagged: map[string]Count{}, answered: map[string]bool{}}
	if !slices.Contains(rates, current) {
		rates = append(slices.Clone(rates), current)
	}
	rates = slices.Clone(rates)
	sort.Float64s(rates)
	rates = slices.Compact(rates)
	if w == nil {
		for _, r := range rates {
			rep.WhatIf = append(rep.WhatIf, WhatIf{Rate: r, Current: r == current})
		}
		return rep
	}
	rep.Burst = w.burst
	nodes, accounts := map[string]need{}, map[string]need{}
	fl := map[string]*flagSum{}
	var kept []need
	w.mu.Lock()
	start := since.UTC().Truncate(time.Hour).Unix()
	for k, h := range w.hours {
		if k < start {
			continue
		}
		rep.Checked += h.checked
		rep.InBurst += h.inBurst
		rep.Reasoned += h.reasoned
		rep.Counted += h.counted
		if h.outside > len(h.rates) || h.nodes.over || h.accounts.over {
			rep.Approx = true
		}
		kept = append(kept, h.rates...)
		for id, v := range h.nodes.m {
			if old, ok := nodes[id]; !ok || v.rate > old.rate {
				nodes[id] = v
			}
		}
		for id, v := range h.accounts.m {
			if old, ok := accounts[id]; !ok || v.rate > old.rate {
				accounts[id] = v
			}
		}
		for rule, f := range h.flagged {
			s := fl[rule]
			if s == nil {
				s = &flagSum{nodes: map[string]bool{}, accounts: map[string]bool{}}
				fl[rule] = s
			}
			s.answers += f.answers
			for id := range f.nodes.m {
				s.nodes[id] = true
			}
			for id := range f.accounts.m {
				s.accounts[id] = true
			}
		}
	}
	w.mu.Unlock()
	for id := range nodes {
		rep.answered[id] = true
	}
	rep.Nodes, rep.Accounts = len(nodes), len(accounts)
	for rule, s := range fl {
		rep.Flagged[rule] = Count{Answers: s.answers, Nodes: len(s.nodes), Accounts: len(s.accounts)}
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].rate > kept[j].rate }) // largest first
	for _, v := range kept {
		if math.IsInf(v.rate, 1) {
			rep.NoTime++
		}
	}
	if len(kept) > 0 {
		rep.MaxNeeded = kept[0].rate
	}
	if n := rep.Checked; n > 0 {
		// The 99th percentile as in node-checks: the value at index min(n-1, n*99/100) ascending.
		if j := n - 1 - min(n-1, n*99/100); j < len(kept) {
			rep.P99Needed = kept[j].rate
		}
	}
	fails := func(v need, r float64) bool { return v.rate > 0 && Fails(v.out, v.durMs, w.burst, r) }
	for _, r := range rates {
		wi := WhatIf{Rate: r, Current: r == current}
		// A node or account fails with any of its kept answers that fails; one whose failing answers
		// were not kept (an hour beyond the bound) still fails with its answer of the largest needed
		// rate. That answer alone is not enough: at the limit, dividing and multiplying can order two
		// answers differently.
		failN, failA := map[string]bool{}, map[string]bool{}
		for _, v := range kept {
			if fails(v, r) {
				wi.Answers++
				failN[v.node] = true
				if v.account != "" {
					failA[v.account] = true
				}
			}
		}
		for id, v := range nodes {
			if fails(v, r) {
				failN[id] = true
			}
		}
		for id, v := range accounts {
			if fails(v, r) {
				failA[id] = true
			}
		}
		delete(failN, "")
		wi.Nodes, wi.Accounts = len(failN), len(failA)
		rep.WhatIf = append(rep.WhatIf, wi)
	}
	return rep
}

// ---------------------------------------------------------------- the model check

// ModelCheck is one check of a node: when, and its verdict ("pass", "fail" or "error").
type ModelCheck struct {
	At      time.Time
	Verdict string
}

// ModelNode is what the model check knows about a node.
type ModelNode struct {
	Node     string
	LastSeen time.Time
	Checks   []ModelCheck // the latest the check keeps
	Dropped  int          // probe prompts it never answered, all time
	// Shared: Checks are another node's record's (a BOINC host's, whose pilot this is): they make it
	// checked, but count in Passed, Failed and Errors only with that node. A node's own record wins.
	Shared bool
}

// Coverage is the model check over the window.
type Coverage struct {
	// Nodes are those that answered in the window, were seen by the model check in it, or are
	// online now; Checked those of them with a check in it, and NotChecked the others (sorted).
	Nodes, Checked int
	NotChecked     []string
	// Checks in the window, of the latest each node keeps, by verdict.
	Passed, Failed, Errors int
	// Unanswered are the probe prompts the nodes above never answered, all time (the check keeps
	// no times for them).
	Unanswered int
}

// ModelCoverage is the model check's coverage from since on, of the nodes that answered in rep,
// those it knows (mc) and those online.
func ModelCoverage(rep *Report, mc []ModelNode, online []string, since time.Time) Coverage {
	nodes := map[string]bool{}
	for n := range rep.answered {
		nodes[n] = true
	}
	for _, n := range online {
		nodes[n] = true
	}
	by := map[string]ModelNode{}
	for _, m := range mc {
		if prev, ok := by[m.Node]; !ok || !m.Shared || prev.Shared {
			by[m.Node] = m
		}
		if !m.LastSeen.Before(since) {
			nodes[m.Node] = true
		}
	}
	var c Coverage
	for n := range nodes {
		c.Nodes++
		m := by[n]
		c.Unanswered += m.Dropped
		checked := false
		for _, k := range m.Checks {
			if k.At.Before(since) {
				continue
			}
			checked = true
			if m.Shared {
				continue
			}
			switch k.Verdict {
			case "pass":
				c.Passed++
			case "fail":
				c.Failed++
			default:
				c.Errors++
			}
		}
		if checked {
			c.Checked++
		} else {
			c.NotChecked = append(c.NotChecked, n)
		}
	}
	sort.Strings(c.NotChecked)
	return c
}
