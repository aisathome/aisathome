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
// model-check results and the gateway-timed speed of each answer. No prompt or answer text is read.
//
// SPDX-License-Identifier: Apache-2.0
package hostclass

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aisathome/aisathome/node/setup"
)

// Kinds of node, from the gateway's own id (never reported).
const (
	KindNode   = "node"   // a volunteer's node with an account (n-…)
	KindPilot  = "pilot"  // a connector's pilot (p-…), e.g. a BOINC task
	KindAnon   = "anon"   // a node without an account (a-…)
	KindConfig = "config" // a token from the gateway's config
)

// Unknown is what a class shows for a field nobody reported.
const Unknown = "unknown"

// KindOf is the kind of node id.
func KindOf(node string) string {
	switch {
	case strings.HasPrefix(node, "p-"):
		return KindPilot
	case strings.HasPrefix(node, "n-"):
		return KindNode
	case strings.HasPrefix(node, "a-"):
		return KindAnon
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
// holds what is known per node. Answers and checks count under the model they name (a node serving two
// models is in two classes), else under its report's; a field nobody reported is unknown. A node's answers
// under a model with no model-check result for that model count as unknown. A host, node or account counts
// once in each class it has answers or checks in.
func Aggregate(reports map[string]Report, answers []Answers, checks []ModelCheck, cells bool) []Row {
	type acc struct {
		row                         Row
		hosts, nodes, accounts, gpu map[string]bool
		kl, tps                     []float64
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
				hosts: map[string]bool{}, nodes: map[string]bool{}, accounts: map[string]bool{}, gpu: map[string]bool{}}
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

// median of sorted xs (not empty): the middle one, or the mean of the two middle ones.
func median(xs []float64) float64 {
	n := len(xs)
	if n%2 == 1 {
		return xs[n/2]
	}
	return (xs[n/2-1] + xs[n/2]) / 2
}
