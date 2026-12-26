// Package hostclass groups the gateway's existing node checks by host class: the model file, backend, OS,
// card memory, card and engine build of the machines that answered. It is the operator's view of whether a
// kind of machine drifts from the model check's reference (recorded on one CUDA card) or trips the per-answer
// checks, as the operations page (/account/ops, card "By host class") and `aisathome-gateway accounts
// host-classes` show it.
//
// Everything that describes a machine here is **reported, never checked**: the model name and software
// version a node announces, what a connector or the operator's host file says about the host. A node can
// announce anything. So a class is for reading only: nothing here, and nothing that reads it, may choose a
// node's verifiers, limits, routing or credit. Only the counts are the gateway's own: answers, failed checks,
// model-check results, the gateway-timed speed of each answer, and for the ladder's inputs (Rung1Accounts) each
// answer's time and prompt length in tokens. No prompt or answer text is read.
//
// SPDX-License-Identifier: Apache-2.0
package hostclass

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/protocol"
)

// Kinds of node, from the gateway's own id (never reported): only an id in the full form the gateway issues
// (protocol.ValidNodeID, protocol.ValidPilotID) is a node, pilot or anonymous node; any other id, such as a
// config token's "n-worker", is a config token's.
const (
	KindNode   = "node"   // a volunteer's node with an account (n- and 8 hex digits)
	KindPilot  = "pilot"  // a connector's pilot (p- and 12 hex digits), e.g. a BOINC task
	KindAnon   = "anon"   // a node without an account (a- and 8 hex digits)
	KindConfig = "config" // a token from the gateway's config, or any id the gateway does not issue
)

// Unknown is what a class shows for a field nobody reported.
const Unknown = "unknown"

// KindOf is the kind of node id.
func KindOf(node string) string {
	switch {
	case protocol.ValidPilotID(node):
		return KindPilot
	case protocol.AnonNodeID(node):
		return KindAnon
	case protocol.ValidNodeID(node): // valid and not anonymous: an account's
		return KindNode
	}
	return KindConfig
}

// hasAccount reports whether node's operator label is an account's pseudonym: an account's node's, or a
// pilot's (the account it is bound to). A node without an account carries a pseudonym of its own, and a
// config token the label the config gives it: neither is an account.
func hasAccount(node string) bool {
	k := KindOf(node)
	return k == KindNode || k == KindPilot
}

// Report is what is known about one node's machine. Node and Kind are the gateway's; Model is the name the
// node announced and served under; every other field was reported by the node, its connector or the operator's
// host file, and none is checked.
type Report struct {
	Node       string `json:"node,omitempty"`
	Model      string `json:"model,omitempty"`     // the model name it announced ("qwen3.8-27b-q3")
	Agent      string `json:"agent,omitempty"`     // its node software ("aisathome-node/0.11.0")
	Connector  string `json:"connector,omitempty"` // a pilot's connector ("boinc")
	Host       string `json:"host,omitempty"`      // a pilot's connector host (BOINC's host id)
	OS         string `json:"os,omitempty"`        // "Microsoft Windows", "Ubuntu 24.04.1 LTS", "Linux"
	Platform   string `json:"platform,omitempty"`  // a BOINC platform ("windows_x86_64"), read when OS is empty
	GPU        string `json:"gpu,omitempty"`       // "NVIDIA GeForce RTX 4060 Ti"
	VRAMMiB    int    `json:"vram_mib,omitempty"`
	Backend    string `json:"backend,omitempty"`     // "cuda" or "vulkan"
	PlanClass  string `json:"plan_class,omitempty"`  // a BOINC plan class ("cuda_std", "amd_std")
	AppVersion string `json:"app_version,omitempty"` // a BOINC app version ("113")
	Engine     string `json:"engine,omitempty"`      // the engine build ("b12342")
}

// merge fills r's empty fields from o.
func (r Report) merge(o Report) Report {
	fill := func(a *string, b string) {
		if *a == "" {
			*a = b
		}
	}
	fill(&r.Node, o.Node)
	fill(&r.Model, o.Model)
	fill(&r.Agent, o.Agent)
	fill(&r.Connector, o.Connector)
	fill(&r.Host, o.Host)
	fill(&r.OS, o.OS)
	fill(&r.Platform, o.Platform)
	fill(&r.GPU, o.GPU)
	fill(&r.Backend, o.Backend)
	fill(&r.PlanClass, o.PlanClass)
	fill(&r.AppVersion, o.AppVersion)
	fill(&r.Engine, o.Engine)
	if r.VRAMMiB == 0 {
		r.VRAMMiB = o.VRAMMiB
	}
	return r
}

// Class is a host class: the cell (model, file, backend, OS) and, within it, the card's memory band, the card
// and the engine. Each field is Unknown when nobody reported it.
type Class struct {
	Kind    string // KindNode, KindPilot, ...: the gateway's own
	Model   string // the announced model name
	File    string // the file the tier of that name pins ("UD-Q3_K_XL"); Unknown for a name no tier has
	Backend string // "cuda" or "vulkan"
	OS      string // "windows", "linux", "macos" or "other"
	VRAM    string // "16-23 GB", ...
	GPU     string
	Engine  string // "b12342", else "boinc app 113", else "node 0.11.0"
}

// Cell is the class's cell: kind, model, file, backend and OS, the rest left out.
func (c Class) Cell() Class {
	return Class{Kind: c.Kind, Model: c.Model, File: c.File, Backend: c.Backend, OS: c.OS}
}

// String is the class in one line, for the CLI.
func (c Class) String() string {
	parts := []string{c.Kind, c.Model, c.File, c.Backend, c.OS}
	for _, s := range []string{c.VRAM, c.GPU, c.Engine} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " · ")
}

// Class derives r's host class.
func (r Report) Class() Class {
	c := Class{Kind: KindOf(r.Node), Model: orUnknown(r.Model), File: fileOf(r.Model), Backend: backendOf(r),
		OS: osFamily(r.OS, r.Platform), VRAM: vramBand(r.VRAMMiB), GPU: orUnknown(r.GPU)}
	switch {
	case r.Engine != "":
		c.Engine = orUnknown(r.Engine)
	case r.AppVersion != "":
		c.Engine = "app " + orUnknown(r.AppVersion)
	case strings.HasPrefix(r.Agent, "aisathome-node/"):
		c.Engine = "node " + orUnknown(strings.TrimPrefix(r.Agent, "aisathome-node/"))
	default:
		c.Engine = orUnknown(r.Agent)
	}
	return c
}

// orUnknown is s cleaned for display, or Unknown.
func orUnknown(s string) string {
	if s = clean(s); s == "" {
		return Unknown
	}
	return s
}

// clean makes a reported string safe to show in a table or a terminal: control and format characters
// (tabs, line breaks, escape sequences) become spaces, runs of space one, at most maxReported runes.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == utf8.RuneError {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxReported {
		s = string(r[:maxReported])
	}
	return s
}

// maxReported bounds a reported string as a class shows it.
const maxReported = 80

// fileOf is the quant of the tier whose nodes answer under model (node/setup/tiers.json): one file per tier.
func fileOf(model string) string {
	for _, t := range setup.Tiers {
		if t.Alias == model {
			return t.Quant
		}
	}
	return Unknown
}

// backendOf is the backend r reports, else its plan class's (BOINC's amd_* classes take the Vulkan bundle,
// every other one the CUDA bundle), else the one bundle its card's vendor gets (AMD: Vulkan; NVIDIA: CUDA).
func backendOf(r Report) string {
	switch b := strings.ToLower(strings.TrimSpace(r.Backend)); b {
	case string(setup.CUDA), string(setup.Vulkan):
		return b
	}
	if p := strings.ToLower(r.PlanClass); p != "" {
		if strings.HasPrefix(p, "amd") || strings.Contains(p, "vulkan") {
			return string(setup.Vulkan)
		}
		return string(setup.CUDA)
	}
	g := strings.ToLower(r.GPU)
	switch {
	case strings.Contains(g, "amd") || strings.Contains(g, "radeon"):
		return string(setup.Vulkan)
	case strings.Contains(g, "nvidia") || strings.Contains(g, "geforce") || strings.Contains(g, "rtx"):
		return string(setup.CUDA)
	}
	return Unknown
}

// osFamily is the family of a reported OS name, or of a BOINC platform name.
func osFamily(name, platform string) string {
	s := strings.ToLower(name)
	if s == "" {
		s = strings.ToLower(platform)
	}
	switch {
	case s == "":
		return Unknown
	case strings.Contains(s, "windows"):
		return "windows"
	case strings.Contains(s, "darwin") || strings.Contains(s, "mac"):
		return "macos"
	case strings.Contains(s, "linux") || strings.Contains(s, "ubuntu") || strings.Contains(s, "debian") ||
		strings.Contains(s, "fedora") || strings.Contains(s, "arch") || strings.Contains(s, "mint"):
		return "linux"
	}
	return "other"
}

// vramBand is the card's memory in the bands the tiers draw (node/setup/tiers.json: 16 GB standard, 24 GB big).
func vramBand(mib int) string {
	switch gib := float64(mib) / 1024; {
	case mib <= 0:
		return Unknown
	case gib < 15:
		return "under 16 GB"
	case gib < 22.5:
		return "16-23 GB"
	case gib < 31.5:
		return "24-31 GB"
	case gib < 47.5:
		return "32-47 GB"
	}
	return "48 GB+"
}

// ---------------------------------------------------------------- the counts

// Answers are one node's answers under one model that could earn credit, summed: from the usage log
// (offline) or the gateway's counts since it started (the operations page).
type Answers struct {
	Node, Operator, Model string
	Answers               int            // answers that could earn credit
	Failed                int            // of those, answers that failed a per-answer check (verify.go)
	ByRule                map[string]int // failed checks by rule
	TPS                   []float64      // output tok/s of its ok answers (gateway-timed); the page keeps the latest 128
	Long                  int            // of Answers, those whose prompt was over LongPromptTokens
	First                 time.Time      // its first answer in the span read (zero: not known)
	Hours                 []int64        // the hours (HourOf) in which it answered, each once, in any order
}

// HourOf is t's hour as a number: Unix seconds over 3,600. An answer's hour is what a duty cycle counts.
func HourOf(t time.Time) int64 { return t.Unix() / 3600 }

// The ladder's inputs per cell. A check that compares a cell's (model file, backend, OS) accounts with each
// other can lean on the cell only as far as it has independent accounts, so it would climb a ladder per cell:
// each rung asks more of the cell's accounts, from a second account (rung 1) to established accounts, no
// account with too large a share of the cell's work, and an audit budget. These constants only label the
// numbers the report shows; nothing here, and nothing that reads them, enforces a rung.
const (
	// Rung1Accounts is the accounts a cell needs for the ladder's first rung.
	Rung1Accounts = 2
	// EstablishedAge is how long before the end of the span an account's first answer in it must lie for the
	// account to count as established. A span shorter than EstablishedAge plus a day cannot tell (an account
	// would need its first answer in the span's first moments), so Row.EstablishedKnown is false there.
	EstablishedAge = 30 * 24 * time.Hour
	// LongPromptTokens: an answer whose prompt held more tokens than this is a long one (Row.Long).
	LongPromptTokens = 80_000
)

// Window is the span the answers were read over: [From, To]. A zero window leaves the ladder's time-based
// inputs (established accounts, duty cycle) unknown.
type Window struct{ From, To time.Time }

// hours is the number of hours (HourOf) the window touches, its first and last in part: a duty cycle's
// denominator, so that an account answering in every one of them has a duty cycle of 1. 0: no window.
func (w Window) hours() int64 {
	if w.From.IsZero() || w.To.IsZero() || w.To.Before(w.From) {
		return 0
	}
	return HourOf(w.To) - HourOf(w.From) + 1
}

// ModelCheck is one node's model-check result (modelcheck.go): its verdict over its window and its checks.
type ModelCheck struct {
	Node, Operator, Model string
	Verdict               string    // pass, suspect, fail or unknown
	KL                    []float64 // the KL statistic of each check in the window that measured one
	Unmeasured            int       // checks in the window without a KL (unusable answers: they failed)
	Flips                 int       // confident flips over the window
}

// Row is one class's counts. New columns (more per-answer statistics, more model-check results) are fields
// here, filled in Aggregate.
type Row struct {
	Class
	GPUs     []string // the cards seen in the row, for a cell's row
	Hosts    int      // distinct machines: a pilot's connector host, else the node
	Nodes    int      // distinct node ids (each pilot is one)
	Accounts int      // distinct accounts: the operators of account nodes and pilots (hasAccount)

	Answers int            // answers that could earn credit
	Failed  int            // of those, answers that failed a per-answer check
	ByRule  map[string]int // failed checks by rule

	MC       map[string]int // nodes by model-check verdict (pass, suspect, fail, unknown)
	MCChecks int            // checks in the nodes' windows
	KLN      int            // of those, checks with a KL measured: WorstKL and MedianKL are over these (0: none)
	WorstKL  float64        // the largest check KL
	MedianKL float64        // the median check KL
	Flips    int            // confident flips, summed over the nodes' windows

	TPSN                 int     // answers with a measured speed
	TPS50, TPS10, TPSMin float64 // output tok/s: median, 10th percentile, slowest

	// The ladder's inputs (see Rung1Accounts), for reading only. Per account: the accounts counted in
	// Accounts that have answers in the row; an account seen only in a model-check result has none.
	TopShare         float64 // the largest single account's share of the row's answers (0-1; 0: no account)
	Established      int     // accounts whose first answer in the window lies EstablishedAge or more before its end
	EstablishedKnown bool    // false: no window, or one too short to tell (shorter than EstablishedAge plus a day)
	DutyMedian       float64 // per account, the share of the window's hours with an answer; the median over the accounts
	DutyKnown        bool    // false: no window, or no account with answers
	Long             int     // answers whose prompt was over LongPromptTokens
	Rung1            bool    // Rung1Accounts or more accounts with answers in the row (not Accounts, which also counts
	// accounts seen only in a model-check result): the ladder's first rung, shown, not used
}

// Rules is the row's failed rules as "max-tokens 1, speed 2".
func (r Row) Rules() string {
	keys := make([]string, 0, len(r.ByRule))
	for k := range r.ByRule {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s %d", k, r.ByRule[k])
	}
	return strings.Join(parts, ", ")
}

// MCText is the row's model-check counts as "3 pass · 1 suspect · 0 fail · 2 unknown".
func (r Row) MCText() string {
	return fmt.Sprintf("%d pass · %d suspect · %d fail · %d unknown", r.MC["pass"], r.MC["suspect"], r.MC["fail"], r.MC["unknown"])
}

// Aggregate groups the nodes' answers and model-check results by host class (by cell with cells). reports
// holds what is known per node, and w is the span the answers were read over (for the ladder's inputs). Answers
// and checks count under the model they name (a node serving two models is in two classes), else under its
// report's; a field nobody reported is unknown. A node's answers under a model with no model-check result for
// that model count as unknown. A host, node or account counts once in each class it has answers or checks in;
// an account's answers, first answer and hours are summed over its nodes in the class.
func Aggregate(reports map[string]Report, answers []Answers, checks []ModelCheck, cells bool, w Window) []Row {
	type acc struct {
		row                         Row
		hosts, nodes, accounts, gpu map[string]bool
		kl, tps                     []float64
		work                        map[string]*accountWork // the accounts with answers, by operator
	}
	by := map[Class]*acc{}
	get := func(node, model, operator string) *acc {
		r := reports[node]
		r.Node = node
		if model != "" { // what it answered or was checked under, before a report's guess
			r.Model = model
		}
		c := r.Class()
		if cells {
			c = c.Cell()
		}
		a := by[c]
		if a == nil {
			a = &acc{row: Row{Class: c, ByRule: map[string]int{}, MC: map[string]int{}},
				hosts: map[string]bool{}, nodes: map[string]bool{}, accounts: map[string]bool{}, gpu: map[string]bool{},
				work: map[string]*accountWork{}}
			by[c] = a
		}
		host := node
		if r.Host != "" {
			host = r.Connector + ":" + r.Host
		}
		a.hosts[host], a.nodes[node] = true, true
		if g := r.Class().GPU; g != Unknown {
			a.gpu[g] = true
		}
		if operator != "" && hasAccount(node) {
			a.accounts[operator] = true
		}
		return a
	}
	type nodeModel struct{ node, model string }
	checked := map[nodeModel]bool{}
	for _, m := range checks {
		a := get(m.Node, m.Model, m.Operator)
		checked[nodeModel{m.Node, m.Model}] = true
		v := m.Verdict
		if v == "" {
			v = "unknown"
		}
		a.row.MC[v]++
		a.row.MCChecks += len(m.KL) + m.Unmeasured
		a.row.Flips += m.Flips
		a.kl = append(a.kl, m.KL...)
	}
	for _, an := range answers {
		if an.Answers == 0 {
			continue // seen, but no answer that could earn credit
		}
		a := get(an.Node, an.Model, an.Operator)
		if k := (nodeModel{an.Node, an.Model}); !checked[k] {
			checked[k] = true
			a.row.MC["unknown"]++
		}
		a.row.Answers += an.Answers
		a.row.Failed += an.Failed
		a.row.Long += an.Long
		if an.Operator != "" && hasAccount(an.Node) { // as Accounts counts them
			u := a.work[an.Operator]
			if u == nil {
				u = &accountWork{hours: map[int64]bool{}}
				a.work[an.Operator] = u
			}
			u.answers += an.Answers
			if !an.First.IsZero() && (u.first.IsZero() || an.First.Before(u.first)) {
				u.first = an.First
			}
			for _, h := range an.Hours {
				u.hours[h] = true
			}
		}
		for c, n := range an.ByRule {
			a.row.ByRule[c] += n
		}
		for _, t := range an.TPS {
			if t > 0 {
				a.tps = append(a.tps, t)
			}
		}
	}
	out := make([]Row, 0, len(by))
	for _, a := range by {
		r := a.row
		r.Hosts, r.Nodes, r.Accounts = len(a.hosts), len(a.nodes), len(a.accounts)
		for g := range a.gpu {
			r.GPUs = append(r.GPUs, g)
		}
		sort.Strings(r.GPUs)
		if n := len(a.kl); n > 0 {
			slices.Sort(a.kl)
			r.KLN, r.WorstKL, r.MedianKL = n, a.kl[n-1], median(a.kl)
		}
		if n := len(a.tps); n > 0 {
			slices.Sort(a.tps)
			r.TPSN, r.TPS50, r.TPS10, r.TPSMin = n, median(a.tps), a.tps[(n+9)/10-1], a.tps[0] // p10: nearest rank
		}
		ladder(&r, a.work, w)
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { // the busiest first
		a, b := out[i], out[j]
		if a.Answers != b.Answers {
			return a.Answers > b.Answers
		}
		if a.Nodes != b.Nodes {
			return a.Nodes > b.Nodes
		}
		return a.String() < b.String()
	})
	return out
}

// accountWork is one account's answers in a row: how many, its first and the hours they fell in.
type accountWork struct {
	answers int
	first   time.Time
	hours   map[int64]bool
}

// ladder fills r's ladder inputs from the answers of its accounts (work) over the window w.
//
// Established is deliberately simple: an account whose first answer in the window lies EstablishedAge or more
// before the window's end has answered over that whole stretch, as far as the window can see; nothing asks
// how much it answered in between (the duty cycle shows that). A window shorter than EstablishedAge plus a day
// cannot tell, so it is not known there. The duty cycle is per account: of the hours the window touches, those
// with at least one answer by any of its nodes in the row.
func ladder(r *Row, work map[string]*accountWork, w Window) {
	r.Rung1 = len(work) >= Rung1Accounts // accounts with answers, as every other input here
	slots := w.hours()
	// Known from the window alone: a row without an account's answers has none established (0, known).
	r.EstablishedKnown = slots > 0 && w.To.Sub(w.From) >= EstablishedAge+24*time.Hour
	if len(work) == 0 {
		return
	}
	top := 0
	for _, u := range work {
		top = max(top, u.answers)
	}
	if r.Answers > 0 {
		r.TopShare = float64(top) / float64(r.Answers)
	}
	if slots == 0 {
		return
	}
	if r.EstablishedKnown {
		for _, u := range work {
			if !u.first.IsZero() && !u.first.After(w.To.Add(-EstablishedAge)) {
				r.Established++
			}
		}
	}
	lo, hi := HourOf(w.From), HourOf(w.To)
	duty := make([]float64, 0, len(work))
	for _, u := range work {
		n := 0
		for h := range u.hours {
			if h >= lo && h <= hi {
				n++
			}
		}
		duty = append(duty, float64(n)/float64(slots))
	}
	slices.Sort(duty)
	r.DutyMedian, r.DutyKnown = median(duty), true
}

// median of sorted xs (not empty): the middle one, or the mean of the two middle ones.
func median(xs []float64) float64 {
	n := len(xs)
	if n%2 == 1 {
		return xs[n/2]
	}
	return (xs[n/2-1] + xs[n/2]) / 2
}
