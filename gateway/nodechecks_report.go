// The answer checks and signals per node over days, from the usage log (`aisathome-gateway accounts
// node-checks`): what the operations page shows since the start (verify.go), for as long as the log
// goes back. Numbers only: the log holds no prompt or answer.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bufio"
	"encoding/json"
	"io"
	"sort"
	"time"
)

// NodeCheckRow is one node's answers, checks and signals in a span of the usage log.
type NodeCheckRow struct {
	NodeCheckStats
	Credit        float64 // credit granted (after any voiding)
	TPS50, TPS99  float64 // output tok/s of its answers (gateway-timed), median and 99th percentile
	TPSMax        float64
	DistinctTasks int
	// Output length against other accounts on the same traffic (outLen): Out50 is the median output
	// tokens of its ok answers, OutVsOthers the median over them of each answer's output over the
	// median of the other accounts' ok answers on the same traffic, OutCompared how many had such a
	// median (0: OutVsOthers is not known).
	Out50       int
	OutVsOthers float64
	OutCompared int
}

// outLen is one ok answer's output tokens (the gateway's count, capped at max_tokens) and the
// traffic it answered: model, workload class and science project.
type outLen struct {
	traffic string
	tokens  int
}

func trafficOf(r *usageRecord) string { return r.Model + "\x00" + r.Class + "\x00" + r.Project }

// account is the account a node's answers are compared as: its operator (the last one the span
// names), and a node without one is an account of its own.
func (r *NodeCheckRow) account() string {
	if r.Operator != "" {
		return r.Operator
	}
	return "\x00" + r.Node // no operator name holds a NUL: a node of its own never shares an operator's key
}

// outPools holds, per traffic and account, the output lengths of the answers in the span.
type outPools struct {
	by     map[string]map[string][]int // traffic -> account -> output tokens
	all    map[string][]int            // traffic -> every account's, sorted (sortAll)
	median map[[2]string]float64       // traffic, account -> median of the other accounts' (-1: none)
}

func newOutPools() *outPools {
	return &outPools{by: map[string]map[string][]int{}, all: map[string][]int{}, median: map[[2]string]float64{}}
}

// sortAll sorts each account's lengths and merges each traffic's into one sorted list, once.
func (p *outPools) sortAll() {
	for traffic, m := range p.by {
		var all []int
		for _, v := range m {
			sort.Ints(v)
			all = append(all, v...)
		}
		sort.Ints(all)
		p.all[traffic] = all
	}
}

func (p *outPools) add(o outLen, account string) {
	m := p.by[o.traffic]
	if m == nil {
		m = map[string][]int{}
		p.by[o.traffic] = m
	}
	m[account] = append(m[account], o.tokens)
}

// othersMedian is the median output of the answers on traffic served by accounts other than
// account, or -1 if there are none.
func (p *outPools) othersMedian(traffic, account string) float64 {
	k := [2]string{traffic, account}
	if v, ok := p.median[k]; ok {
		return v
	}
	all, own := p.all[traffic], p.by[traffic][account]
	v := -1.0
	if n := len(all) - len(own); n > 0 {
		// The middle of all without own, both sorted: one walk, no copy.
		lo, hi := (n-1)/2, n/2
		var a, b int
		i, j := 0, 0
		for _, x := range all {
			if j < len(own) && own[j] == x {
				j++
				continue
			}
			if i == lo {
				a = x
			}
			if i == hi {
				b = x
				break
			}
			i++
		}
		v = (float64(a) + float64(b)) / 2
	}
	p.median[k] = v
	return v
}

// compare is a node's median output and the median ratio of its answers' outputs to the other
// accounts' medians on the same traffic, with the number of answers compared.
func (p *outPools) compare(outs []outLen, account string) (out50 int, ratio float64, n int) {
	if len(outs) == 0 {
		return 0, 0, 0
	}
	toks := make([]int, len(outs))
	var ratios []float64
	for i, o := range outs {
		toks[i] = o.tokens
		if m := p.othersMedian(o.traffic, account); m > 0 {
			ratios = append(ratios, float64(o.tokens)/m)
		}
	}
	sort.Ints(toks)
	out50 = toks[(len(toks)-1)/2]
	if len(ratios) > 0 {
		sort.Float64s(ratios)
		ratio = round3(medianFloats(ratios))
	}
	return out50, ratio, len(ratios)
}

// medianFloats is the median of sorted xs (the mean of the middle two for an even count), as
// Python's statistics.median.
func medianFloats(xs []float64) float64 {
	n := len(xs)
	if n%2 == 1 {
		return xs[n/2]
	}
	return (xs[n/2-1] + xs[n/2]) / 2
}

// ReadNodeChecks sums the usage log r per node from since on.
func ReadNodeChecks(r io.Reader, since time.Time) ([]NodeCheckRow, error) {
	type acc struct {
		row   NodeCheckRow
		tps   []float64
		outs  []outLen
		tasks map[string]bool
	}
	by := map[string]*acc{}
	names := map[string]string{} // one copy of each traffic, however many answers
	intern := func(s string) string {
		if v, ok := names[s]; ok {
			return v
		}
		names[s] = s
		return s
	}
	get := func(node string) *acc {
		a := by[node]
		if a == nil {
			a = &acc{row: NodeCheckRow{NodeCheckStats: NodeCheckStats{Node: node, ByRule: map[string]int{}}}, tasks: map[string]bool{}}
			by[node] = a
		}
		return a
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var rec usageRecord
		if json.Unmarshal(sc.Bytes(), &rec) != nil || rec.Node == "" || rec.Time.Before(since) {
			continue
		}
		for _, d := range rec.Discarded { // counted on the node that served the discarded answer
			get(d.Node).row.Discarded++
		}
		a := get(rec.Node)
		if rec.Operator != "" {
			a.row.Operator = rec.Operator
		}
		if rec.Time.After(a.row.Last) {
			a.row.Last = rec.Time
		}
		if !credited(rec.Outcome) {
			continue
		}
		a.row.Answers++
		a.row.Credit += rec.Credit
		a.row.Voided += rec.Voided
		if len(rec.Checks) > 0 {
			a.row.Failed++
			for _, c := range rec.Checks {
				a.row.ByRule[c]++
			}
		}
		if rec.Task != "" {
			a.row.Tasks++
			a.tasks[rec.Task] = true
		}
		a.row.addSignals(rec.Signals)
		if sg := rec.Signals; sg != nil && sg.TPS > 0 && rec.Outcome == "ok" {
			a.tps = append(a.tps, sg.TPS)
		}
		if rec.Outcome == "ok" && rec.Tokens != nil && rec.Counted == "gateway" { // never a node's own count
			a.outs = append(a.outs, outLen{traffic: intern(trafficOf(&rec)), tokens: rec.Tokens.Completion})
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	others := newOutPools()
	for _, a := range by {
		for _, o := range a.outs {
			others.add(o, a.row.account())
		}
	}
	others.sortAll()
	out := make([]NodeCheckRow, 0, len(by))
	for _, a := range by {
		a.row.Out50, a.row.OutVsOthers, a.row.OutCompared = others.compare(a.outs, a.row.account())
		sort.Float64s(a.tps)
		if n := len(a.tps); n > 0 {
			a.row.TPS50, a.row.TPS99, a.row.TPSMax = a.tps[(n-1)/2], a.tps[min(n-1, n*99/100)], a.tps[n-1]
		}
		a.row.DistinctTasks = len(a.tasks)
		out = append(out, a.row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Failed != out[j].Failed {
			return out[i].Failed > out[j].Failed
		}
		if out[i].Answers != out[j].Answers {
			return out[i].Answers > out[j].Answers
		}
		return out[i].Node < out[j].Node
	})
	return out, nil
}

// Rules is the row's failed rules as "max-tokens 1, speed 2".
func (r NodeCheckRow) Rules() string { return r.rules() }
