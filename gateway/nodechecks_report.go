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
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/hostclass"
	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/protocol"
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
		if json.Unmarshal(sc.Bytes(), &rec) != nil || rec.Node == "" || rec.Time.Before(since) || rec.ReplayOf != "" {
			continue // a replay check's answer is check work, not traffic (replay.go)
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

// ---------------------------------------------------------------- by host class (hostclass)

// ReadHostAnswers sums the usage log r per node and model from since to until (both included; records the
// gateway appends while it reads, after until, do not count), for the host classes: answers
// that could earn credit, failed checks by rule, every ok answer's speed, and for the ladder's inputs the
// answers with a long prompt (recordTokens), the first answer's time and the hours answered in.
func ReadHostAnswers(r io.Reader, since, until time.Time) ([]hostclass.Answers, error) {
	type key struct{ node, model string }
	by := map[key]*hostclass.Answers{}
	hours := map[key]map[int64]bool{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var rec usageRecord
		if json.Unmarshal(sc.Bytes(), &rec) != nil || rec.Node == "" || rec.Time.Before(since) || rec.Time.After(until) ||
			!credited(rec.Outcome) || rec.ReplayOf != "" {
			continue
		}
		k := key{rec.Node, rec.Model}
		a := by[k]
		if a == nil {
			a = &hostclass.Answers{Node: rec.Node, Model: rec.Model, ByRule: map[string]int{}}
			by[k] = a
			hours[k] = map[int64]bool{}
		}
		if rec.Operator != "" {
			a.Operator = rec.Operator
		}
		a.Answers++
		if p, _ := recordTokens(rec); p > hostclass.LongPromptTokens {
			a.Long++
		}
		if a.First.IsZero() || rec.Time.Before(a.First) {
			a.First = rec.Time
		}
		if h := hostclass.HourOf(rec.Time); !hours[k][h] {
			hours[k][h] = true
			a.Hours = append(a.Hours, h)
		}
		if len(rec.Checks) > 0 {
			a.Failed++
			for _, c := range rec.Checks {
				a.ByRule[c]++
			}
		}
		if sg := rec.Signals; sg != nil && sg.TPS > 0 && rec.Outcome == "ok" {
			a.TPS = append(a.TPS, sg.TPS)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	out := make([]hostclass.Answers, 0, len(by))
	for _, a := range by {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Node != out[j].Node {
			return out[i].Node < out[j].Node
		}
		return out[i].Model < out[j].Model
	})
	return out, nil
}

// HostModelChecks is the model check's result per node (modelcheck.go) for the host classes: its verdict
// over its window, the KL of each check that measured one and the confident flips. A check whose answers
// were unusable (no logprobs, an error) failed without a KL: it counts, but its zero is no measurement. A
// host's record is its latest pilot's; its other pilots have its verdict, with its checks counted once.
func HostModelChecks(st *ModelCheckState) []hostclass.ModelCheck {
	if st == nil {
		return nil
	}
	out := make([]hostclass.ModelCheck, 0, len(st.Nodes))
	for _, s := range st.Nodes {
		v, _, flips := s.Status(st.Thresholds)
		for p := range s.Pilots {
			if p != s.Node {
				out = append(out, hostclass.ModelCheck{Node: p, Operator: s.Operator, Model: s.Model, Verdict: v})
			}
		}
		m := hostclass.ModelCheck{Node: s.Node, Operator: s.Operator, Model: s.Model, Verdict: v, Flips: flips}
		for _, c := range s.Checks {
			if c.Positions > 0 { // modelcheck.Compare measured it (no positions: no KL)
				m.KL = append(m.KL, c.KL)
			} else {
				m.Unmeasured++
			}
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Node < out[j].Node })
	return out
}

// pilotReport is what the gateway knows of a pilot's machine: its connector and host, the node software of
// its latest connection and its tier's model name, with what its connector reported about the machine
// (withPilotMachine).
func pilotReport(p *Pilot) hostclass.Report {
	r := hostclass.Report{Node: p.ID, Connector: p.Connector, Host: p.Host, Agent: p.Agent}
	if p.Tier != "" {
		if t, ok := setup.TierByName(p.Tier); ok {
			r.Model = t.Alias
		}
	}
	return withPilotMachine(r, p)
}

// withPilotMachine fills r's empty machine fields from what pilot p's connector reported about the machine
// (p.ReportedHost; nil: nothing): its OS, platform, plan class and app version, and the card the plan class runs on
// with its memory (reportedCard). Reported by the connector, not checked: for the host classes, which are
// for reading only, as everything else that reads it (pilots.go).
func withPilotMachine(r hostclass.Report, p *Pilot) hostclass.Report {
	h := p.ReportedHost
	if h == nil {
		return r
	}
	fill := func(a *string, b string) {
		if *a == "" {
			*a = b
		}
	}
	fill(&r.OS, h.OS)
	fill(&r.Platform, h.Platform)
	fill(&r.PlanClass, h.PlanClass)
	fill(&r.AppVersion, h.AppVersion)
	if g, ok := reportedCard(h); ok && r.GPU == "" && r.VRAMMiB == 0 { // one card's model and memory, never two cards'
		r.GPU, r.VRAMMiB = g.Model, g.VRAMMiB
	}
	return r
}

// reportedCard is the card of h that its plan class runs on: of the plan class's vendor (amd_*: AMD; cuda_*
// and nvidia_*: NVIDIA; another or none: any), the one with the most memory, the first of those on a tie.
// None when h names no such card.
func reportedCard(h *protocol.ReportedHost) (protocol.ReportedGPU, bool) {
	var vendor []string
	switch p := strings.ToLower(h.PlanClass); {
	case strings.HasPrefix(p, "amd"):
		vendor = []string{"amd", "ati"}
	case strings.HasPrefix(p, "cuda"), strings.HasPrefix(p, "nvidia"):
		vendor = []string{"nvidia", "cuda"}
	}
	var best protocol.ReportedGPU
	found := false
	for _, g := range h.GPUs {
		if g.Model == "" && g.VRAMMiB == 0 {
			continue
		}
		if vendor != nil && !slices.Contains(vendor, strings.ToLower(g.Type)) {
			continue
		}
		if !found || g.VRAMMiB > best.VRAMMiB {
			best, found = g, true
		}
	}
	return best, found
}

// ReadPilotReports reads, from the science database at path (state_dir/science.db or a daily copy) opened
// read-only, what the gateway knows of the machines of the pilots among nodes.
func ReadPilotReports(path string, nodes []string) (map[string]hostclass.Report, error) {
	var ids []string
	for _, n := range nodes {
		if validPilotID(n) {
			ids = append(ids, n)
		}
	}
	out := map[string]hostclass.Report{}
	if len(ids) == 0 {
		return out, nil
	}
	db, err := openScienceDBReadOnly(path)
	if err != nil {
		return nil, err
	}
	defer db.close()
	ps, err := db.pilotsByID(ids)
	if err != nil {
		return nil, err
	}
	for id, p := range ps {
		out[id] = pilotReport(p)
	}
	return out, nil
}
