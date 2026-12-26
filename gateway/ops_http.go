// The operations page /account/ops, for admin accounts only (accounts.admins): every
// task and attempt of a science project's runner from its latest status (projstatus.go), with
// the gateway's own view (nodes online, their versions, which node served an attempt's last
// step) and the health warnings (health.go) at the top. Admin-only because it shows operator
// data: node ids, runner details, costs and internal task names. No script: the page reloads
// itself every minute (meta refresh) and follows the site's theme.
//
// Four tabs, rendered by the server (?tab=, as the account page's): Now (the default: what needs
// the operator, a summary, what runs), Nodes and checks, Science and Growth. Only the open tab is
// rendered, and the cards that only another tab shows are not built.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/capprobe"
	"github.com/aisathome/aisathome/gateway/internal/hostclass"
	"github.com/aisathome/aisathome/gateway/internal/routes"
	"github.com/aisathome/aisathome/gateway/internal/taskq"
	"github.com/aisathome/aisathome/node/modelcheck"
)

// recentUse remembers the last science requests (time, node, token counts), so the page can
// name the node that served an attempt's last step: the runner knows the step's token counts,
// the gateway knows the node (as the runner's step timing matches them).
type recentUse struct {
	mu   sync.Mutex
	ring [512]recentRec
	next int
}

type recentRec struct {
	t                  time.Time
	project, node      string
	prompt, completion int
}

func (u *recentUse) add(r usageRecord) {
	if r.Project == "" {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.ring[u.next%len(u.ring)] = recentRec{r.Time, r.Project, r.Node, r.Usage.PromptTokens, r.Usage.CompletionTokens}
	u.next++
}

// node returns the node of project's request with these token counts that ended nearest to
// ended (within 3 minutes), or "".
func (u *recentUse) node(project string, st *statusStep) string {
	if st == nil || st.Prompt <= 0 {
		return ""
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	best, bestDT := "", 3*time.Minute
	for _, r := range u.ring {
		if r.project != project || r.prompt != st.Prompt || abs(r.completion-st.Completion) > 2 {
			continue
		}
		dt := r.t.Sub(st.Ended)
		if dt < 0 {
			dt = -dt
		}
		if dt <= bestDT {
			best, bestDT = r.node, dt
		}
	}
	return best
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// opsAttempt is one row of the attempts table.
type opsAttempt struct {
	statusAttempt
	Node, LastAgo, ETA, PerStep, Hit, Used string
	Warn                                   bool
}

type opsNode struct {
	ID, Version, Operator, Since, Contract, Load string
	Protocol, Science                            int
	Paused, Held                                 bool
	report                                       hostclass.Report // what it reported, for the host classes
}

// opsHold is one row of the held nodes card.
type opsHold struct {
	Node, Rule, Reason, Since, Ago string
	At                             string // the hold's time exactly, for the clear form
	Connected, Recorded            bool   // Recorded: in the accounts file, so it can be cleared
	Req                            string // the request whose answer was stopped
	Evidence                       *GuardEvidence
}

// opsHostHold is one held connector host or user.
type opsHostHold struct {
	Connector, Kind, ID, Rule, Pilot, Since, Until string
}

type opsData struct {
	shell
	Tab         string    // the open tab (opsTabOf)
	Tabs        []opsTab  // the tabs' links, each with what needs attention on it
	Needs       []opsNeed // "Needs you" on the Now tab: holds, failed checks, warnings
	Flags       []opsFlag // nodes that are not held, with a failed model check, replay check or capacity probe
	Observed    []opsFlag // nodes with failed answer checks since the gateway started: shown, never counted
	PQ          string    // the project, when it is not the default one: links and forms carry it
	NowURL      string    // the tabs' addresses, for links between them
	NodesURL    string
	ScienceURL  string
	GrowthURL   string
	Project     string
	Received    string // when the status came, "" = never
	Generated   string
	Warnings    []healthWarning
	Running     []opsAttempt // running and interrupted
	Queue       []opsAttempt
	Finished    []opsAttempt
	Status      *runnerStatus
	CIReasons   string
	CISince     string
	Candidates  []opsCandidate
	Nodes       []opsNode
	Online      int           // of Nodes, not held
	Serve       serveCapacity // of the nodes online, how many may serve each kind of request (servecap.go)
	HelloLimit  string        // the node hello limit (node_hellos_per_minute, node_hello_burst); "" when off
	HelloDenied int64         // node connections refused by it since the start
	Holds       []opsHold     // every hold on record, connected or not
	HostHolds   []opsHostHold // connector hosts and users held after a pilot's hold (hostholds.go)
	Cost        string
	CostNote    string
	Now         string
	Tasks       []opsTask // the gateway's task queue: open, then recent finished
	TaskCounts  string
	TaskExport  int // finished tasks not exported (an optional snapshot; it gates nothing)
	Forbidden   bool
	SignedOut   bool
	Error       string // a clear that failed
	ProjectList []string
	Rules       *RulesCard     // every check and rule, its mode and limits, over the last days (rules_ops.go)
	ModelCheck  *opsModelCheck // nil: the model check is off
	Capacity    *capprobe.Card // nil: the capacity probe is off (modelcheck.go)
	Replay      *opsReplay     // nil: the replay checks are off (replay_ops.go)
	Checks      []opsCheck     // answer checks and signals per node since the start (verify.go)
	CheckMode   string
	HostClasses []opsHostClass // the checks above and the model check by host class (hostclass)
	Rung1       int            // hostclass.Rung1Accounts, for the card's text
	Funnel      *opsFunnel     // from a visit to a node connecting, per day (funnel.go)
	Heartbeats  []opsHeartbeat // the project's scheduled jobs' heartbeats (campaigns_http.go)
}

// opsModelCheck is the model check card (modelcheck.go).
type opsModelCheck struct {
	Mode    string // "observe-only" or "withholding"
	Since   string // observing since
	Limits  string
	Rows    []opsMCRow
	Failing int
}

// opsMCRow is one node's model check result.
type opsMCRow struct {
	Node, Operator, Model, Result, Checks, WorstKL, Flips, Last, Reasons string
	Dropped                                                              int
	Connected, Held                                                      bool
}

// opsCheck is one row of the answer checks card.
type opsCheck struct {
	Node, Rules, Voided, Length, BadCalls, Discarded, Degenerate string
	Answers, Failed                                              int
}

// opsHostClass is one row of the card "By host class": a cell's nodes, answers and checks, and the ladder's
// inputs (hostclass.Rung1Accounts): the largest account's share, never which account it is.
type opsHostClass struct {
	Cell, GPUs, Engines, MC, Rules, KL, TPS string
	Hosts, Nodes, Accounts, Answers, Failed int
	MCChecks, Flips                         int
	Largest, Duty, Long                     string
	Rung1                                   bool
}

// hostClassRows builds the card "By host class" from what the gateway has: the nodes online (what they
// announced), the pilots' records (sci: the whole record for those offline, what their connector reported
// about the machine for all; nil: none), the answer checks since the start and the model check's results
// (nil: off). w is the span the checks were counted over (the gateway's start to now); the duty cycle reads at
// most the activeHoursKept hours a node's answers are kept by. Classes are reported, never checked, and choose
// nothing, and so do the ladder's inputs.
func hostClassRows(nodes []opsNode, checks []NodeCheckStats, mc *ModelCheckState, sci *scienceDB, w hostclass.Window) []opsHostClass {
	if kept := time.Unix((hostclass.HourOf(w.To)-activeHoursKept+1)*3600, 0); w.From.Before(kept) {
		w.From = kept
	}
	reports := map[string]hostclass.Report{}
	for _, n := range nodes {
		reports[n.ID] = n.report
	}
	answers := make([]hostclass.Answers, 0, len(checks))
	for _, c := range checks {
		for model, m := range c.ByModel {
			answers = append(answers, hostclass.Answers{Node: c.Node, Operator: c.Operator, Model: model, Answers: m.Answers,
				Failed: m.Failed, ByRule: m.ByRule, TPS: m.TPS, Long: m.Long, First: m.First, Hours: m.Hours()})
		}
	}
	results := HostModelChecks(mc)
	// The pilots' records: the whole report for those offline, and what the connector reported about the
	// machine for those online (their connection says nothing of it).
	var pilots []string
	seen := map[string]bool{}
	for _, id := range slices.Concat(nodeIDs(answers), resultIDs(results)) {
		if !seen[id] && validPilotID(id) {
			seen[id] = true
			pilots = append(pilots, id)
		}
	}
	if sci != nil && len(pilots) > 0 {
		if ps, err := sci.pilotsByID(pilots); err == nil { // a failure is logged; the rows show unknown
			for id, p := range ps {
				if r, on := reports[id]; on {
					reports[id] = withPilotMachine(r, p)
				} else {
					reports[id] = pilotReport(p)
				}
			}
		}
	}
	// Per cell, with the cards and engines in each listed: the classes within a cell are few nodes each.
	cells := hostclass.Aggregate(reports, answers, results, true, w)
	full := hostclass.Aggregate(reports, answers, results, false, w)
	engines := map[hostclass.Class][]string{}
	for _, r := range full {
		c := r.Class.Cell()
		if !slices.Contains(engines[c], r.Engine) {
			engines[c] = append(engines[c], r.Engine)
		}
	}
	out := make([]opsHostClass, 0, len(cells))
	for _, r := range cells {
		e := engines[r.Class]
		sort.Strings(e)
		row := opsHostClass{Cell: r.Class.String(), GPUs: strings.Join(r.GPUs, ", "), Engines: strings.Join(e, ", "), MC: r.MCText(),
			Rules: r.Rules(), Hosts: r.Hosts, Nodes: r.Nodes, Accounts: r.Accounts, Answers: r.Answers, Failed: r.Failed,
			MCChecks: r.MCChecks, Flips: r.Flips, KL: "–", TPS: "–", Duty: "n/a",
			Long: share(r.Long, r.Answers), Rung1: r.Rung1}
		if r.TopShare > 0 {
			row.Largest = fmt.Sprintf("%.0f%%", 100*r.TopShare)
		}
		if r.DutyKnown {
			row.Duty = fmt.Sprintf("%.1f%%", 100*r.DutyMedian)
		}
		if r.KLN > 0 {
			row.KL = fmt.Sprintf("%.4f / %.4f", r.WorstKL, r.MedianKL)
		}
		if r.TPSN > 0 {
			row.TPS = fmt.Sprintf("%.1f / %.1f (%d)", r.TPS50, r.TPS10, r.TPSN)
		}
		out = append(out, row)
	}
	return out
}

func nodeIDs(as []hostclass.Answers) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.Node
	}
	return out
}

func resultIDs(ms []hostclass.ModelCheck) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Node
	}
	return out
}

// share is n of all as "n (p%)", or "0".
func share(n, all int) string {
	if n == 0 || all <= 0 {
		return "0"
	}
	return fmt.Sprintf("%d (%.1f%%)", n, 100*float64(n)/float64(all))
}

// opsTask is one row of the gateway's task queue.
type opsTask struct {
	ID, Kind, Role, State, Tries, Worker, Lease, Outcome, ClosedBy, Updated string
	Exported, Held                                                          bool
}

// opsKeptFinished: the queue card shows this many finished tasks, newest first.
const opsKeptFinished = 15

func (g *Gateway) opsTasks(d *opsData, project string, now time.Time) {
	if err := g.tasks.Ready(project); err != nil {
		d.TaskCounts = err.Error()
		return
	}
	ts, counts := g.tasks.List(project, nil, nil, nil, "")
	var parts []string
	for _, st := range taskq.States {
		if counts[st] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[st], st))
		}
	}
	d.TaskCounts = strings.Join(parts, ", ")
	fin := 0
	for _, t := range ts {
		if taskq.Finished(t.State) {
			if t.ExportedAt == nil {
				d.TaskExport++
			}
			if fin++; fin > opsKeptFinished {
				continue
			}
		}
		row := opsTask{ID: t.ID, Kind: t.Kind, Role: t.Role, ClosedBy: t.ClosedBy, State: t.State, Tries: fmt.Sprintf("%d of %d", t.Tries, t.MaxTries),
			Updated: ago(now.Sub(t.UpdatedAt)), Exported: t.ExportedAt != nil, Held: taskq.HeldFor(t, "", now)}
		if t.Lease != nil {
			row.Worker = t.Lease.Worker
			if t.State == taskq.TaskLeased {
				row.Lease = fmt.Sprintf("expires in %d s", int(t.Lease.ExpiresAt.Sub(now).Seconds()))
			}
		}
		if row.Held {
			row.Worker = t.PreferWorker
			row.Lease = "held for its last worker until " + t.PreferUntil.UTC().Format("15:04") + " UTC"
		}
		if t.Result != nil {
			row.Outcome = t.Result.Outcome
		} else if t.Error != "" && t.State != taskq.TaskLeased {
			row.Outcome = t.Error
		}
		d.Tasks = append(d.Tasks, row)
	}
}

type opsCandidate struct {
	Attempt, Since, Waiting, Outcome string
}

// opsProjects are the projects the page can show, in the config's order: ?project=<id>, else the
// first configured one. Not sorted: the operator's order of the config decides the default.
func (g *Gateway) opsProjects() []string {
	t := g.projects.Load()
	if t == nil {
		return nil
	}
	return slices.Clone(t.ids)
}

func ago(d time.Duration) string {
	switch {
	case d < 0:
		return "just now"
	case d < time.Minute:
		return fmt.Sprintf("%d s ago", int(d.Seconds()))
	case d < 2*time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%.1f h ago", d.Hours())
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

// kTokens writes a token count in thousands: "330k"; below a thousand, the number.
func kTokens(n int) string {
	if n < 1000 {
		return fmt.Sprint(n)
	}
	return fmt.Sprintf("%dk", (n+500)/1000)
}

// etaMaxMin: an end further off than this (30 days) is not estimated.
const etaMaxMin = 30 * 24 * 60

// eta is when a running attempt is expected to end: at its pace, by the step cap, the time budget or
// the token budget, whichever comes first (in wall-clock time from the awake pace).
func eta(a statusAttempt, now time.Time) string {
	if a.State != "running" || a.Steps <= 0 || a.AwakeMin <= 0 {
		return ""
	}
	awakePer := a.AwakeMin / float64(a.Steps)
	left, why := math.Inf(1), ""
	if a.StepCap > 0 {
		left, why = float64(max(a.StepCap-a.Steps, 0))*awakePer, "steps"
	}
	if a.BudgetMin > 0 && a.UsedMin > 0 {
		// budget minutes still left, in awake minutes at the attempt's ratio so far
		b := math.Max(a.BudgetMin-a.UsedMin, 0) * a.AwakeMin / a.UsedMin
		if b < left {
			left, why = b, "time"
		}
	}
	if a.BudgetTokens > 0 && a.UsedTokens > 0 {
		// budget tokens still left, in awake minutes at the attempt's ratio so far
		b := float64(max(a.BudgetTokens-a.UsedTokens, 0)) * a.AwakeMin / float64(a.UsedTokens)
		if b < left {
			left, why = b, "tokens"
		}
	}
	if math.IsInf(left, 1) || left > etaMaxMin {
		return "" // no cap in sight: nothing useful to say (and no time.Duration that holds it)
	}
	return fmt.Sprintf("%s UTC (%s)", now.Add(time.Duration(left*float64(time.Minute))).UTC().Format("15:04"), why)
}

func (g *Gateway) opsNodes(contracts map[string]*time.Time) []opsNode {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []opsNode
	for _, n := range g.node {
		slots := 0
		for _, m := range n.models {
			slots += m.Slots
		}
		n.mu.Lock()
		busy, paused, sci := n.inflight, n.paused, 0
		for _, c := range n.projects {
			sci += c
		}
		n.mu.Unlock()
		row := opsNode{ID: n.id, Version: strings.TrimPrefix(n.agent, "aisathome-node/"), Protocol: n.proto,
			Operator: n.operator, Since: n.since.UTC().Format("01-02 15:04"), Load: fmt.Sprintf("%d of %d", busy, slots),
			Science: sci, Paused: paused, Held: n.routing.held,
			report: hostclass.Report{Node: n.id, Agent: n.agent, Connector: n.connector, Host: n.extHost}}
		if len(n.models) > 0 {
			row.report.Model = n.models[0].Name // until it answers or is checked under one
		}
		if c := contracts[n.id]; c != nil {
			row.Contract = c.UTC().Format("2006-01-02 15:04")
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func pct(x *float64) string {
	if x == nil {
		return ""
	}
	return fmt.Sprintf("%.0f%%", 100**x)
}

func (g *Gateway) opsData(project, tab string, now time.Time) opsData {
	d := opsData{Project: project, Tab: opsTabOf(tab), Now: now.UTC().Format("2006-01-02 15:04"), ProjectList: g.opsProjects()}
	if len(d.ProjectList) > 0 && project != d.ProjectList[0] {
		d.PQ = project
	}
	d.NowURL, d.NodesURL = opsURL(opsTabNow, d.PQ), opsURL(opsTabNodes, d.PQ)
	d.ScienceURL, d.GrowthURL = opsURL(opsTabScience, d.PQ), opsURL(opsTabGrowth, d.PQ)
	s := g.pstatus.get(project)
	d.Warnings = g.healthOf(project, now)
	warned := map[string]bool{}
	for _, w := range d.Warnings {
		if w.Attempt != "" {
			warned[w.Attempt] = true
		}
	}
	contracts := map[string]*time.Time{}
	if s != nil && s.Status != nil {
		st := s.Status
		d.Status = st
		d.Received = s.ReceivedAt.UTC().Format("15:04") + " UTC, " + ago(now.Sub(s.ReceivedAt))
		d.Generated = st.GeneratedAt.UTC().Format("15:04:05")
		for _, a := range st.Attempts {
			row := opsAttempt{statusAttempt: a, Warn: warned[a.Attempt], ETA: eta(a, now), Hit: pct(a.CacheHit),
				Node: g.recent.node(project, a.LastStep)}
			if a.LastActivity != nil {
				row.LastAgo = ago(now.Sub(*a.LastActivity))
			}
			if a.Steps > 0 && a.UsedMin > 0 {
				row.PerStep = fmt.Sprintf("%.2f", a.UsedMin/float64(a.Steps))
			}
			if a.UsedMin > 0 || a.BudgetMin > 0 {
				row.Used = fmt.Sprintf("%.0f", a.UsedMin)
				if a.BudgetMin > 0 {
					row.Used += fmt.Sprintf(" of %.0f", a.BudgetMin)
				}
				if a.BudgetKind == "model" {
					row.Used += " (model)"
				}
			}
			if a.BudgetTokens > 0 {
				row.Used += fmt.Sprintf(" · %s of %s tokens", kTokens(a.UsedTokens), kTokens(a.BudgetTokens))
			}
			switch a.State {
			case "running", "interrupted":
				d.Running = append(d.Running, row)
			case "queued":
				d.Queue = append(d.Queue, row)
			default:
				d.Finished = append(d.Finished, row)
			}
		}
		if st.CI != nil {
			d.CIReasons = strings.Join(st.CI.Reasons, "; ")
			if st.CI.Since != nil {
				d.CISince = st.CI.Since.UTC().Format("01-02 15:04") + " UTC (" + ago(now.Sub(*st.CI.Since)) + ")"
			}
		}
		for _, c := range st.Candidates {
			d.Candidates = append(d.Candidates, opsCandidate{c.Attempt, c.Since.UTC().Format("01-02 15:04"), ago(now.Sub(c.Since)), c.Outcome})
		}
		for _, n := range st.Nodes {
			contracts[n.Node] = n.ContractEnds
		}
		if st.CostToday != nil {
			d.Cost, d.CostNote = fmt.Sprintf("$%.2f", st.CostToday.USD), st.CostToday.Note
		}
	}
	d.Nodes = g.opsNodes(contracts)
	d.Serve, _, _ = g.serveCapacity(now)
	if g.lim.hellos != nil {
		d.HelloLimit = fmt.Sprintf("%d a minute per token, burst %d", g.cfg.NodeHellosPerMinute, g.cfg.NodeHelloBurst)
		d.HelloDenied = g.lim.hellos.Refused()
	}
	connected := map[string]bool{}
	for _, n := range d.Nodes {
		connected[n.ID] = true
		if !n.Held {
			d.Online++
		}
	}
	recorded := map[string]bool{}
	if g.accounts != nil {
		for _, p := range g.accounts.NodeHolds() {
			recorded[p.Node] = true
		}
	}
	for _, p := range g.holds() {
		d.Holds = append(d.Holds, opsHold{Node: p.Node, Rule: p.Rule, Reason: p.Reason, Since: p.At.UTC().Format("01-02 15:04"),
			Ago: ago(now.Sub(p.At)), At: p.At.UTC().Format(time.RFC3339Nano), Connected: connected[p.Node], Recorded: recorded[p.Node],
			Req: p.Req, Evidence: p.CurrentEvidence(now)})
	}
	if g.accounts != nil {
		for _, h := range g.accounts.HostHolds(g.pilotNow()) {
			o := opsHostHold{Connector: h.Connector, Kind: h.Kind, ID: h.ID, Rule: h.Rule, Pilot: h.Pilot,
				Since: h.At.UTC().Format("01-02 15:04"), Until: "cleared"}
			if h.Until != nil {
				o.Until = h.Until.UTC().Format("01-02 15:04") + " UTC"
			}
			d.HostHolds = append(d.HostHolds, o)
		}
	}
	d.CheckMode = g.cfg.Verify.Mode
	checks := g.checks.snapshot()
	var mcState *ModelCheckState
	if g.mc != nil {
		st := g.mc.snapshot()
		mcState = &st
	}
	if d.Tab == opsTabNodes {
		d.HostClasses = hostClassRows(d.Nodes, checks, mcState, g.sci, hostclass.Window{From: g.start, To: now})
		d.Rules = opsRulesCard(g.rules, g.cfg.Verify, g.tok != nil, g.mc, d.Nodes, nil, now)
	}
	d.Rung1 = hostclass.Rung1Accounts
	for _, c := range checks {
		d.Checks = append(d.Checks, opsCheck{Node: c.Node, Answers: c.Answers, Failed: c.Failed, Rules: c.rules(),
			Voided: fmt.Sprintf("%.1f", c.Voided), Length: share(c.Length, c.Answers), BadCalls: share(c.BadCalls, c.ToolCalls),
			Discarded: share(c.Discarded, c.Answers), Degenerate: share(c.Degenerate, c.Answers)})
	}
	if d.Tab == opsTabNow || d.Tab == opsTabScience {
		g.opsTasks(&d, project, now)
	}
	if d.Tab == opsTabScience {
		d.Heartbeats = g.sciAPI.opsHeartbeats(project, now)
	}
	d.ModelCheck = g.opsModelCheck(connected, now)
	if g.mc != nil && g.mc.capCfg != nil {
		d.Capacity = capprobe.NewCard(g.mc.snapshot().Capacity, g.mc.capMode(), func(id string) bool { return connected[id] }, ago, now)
	}
	d.Replay = opsReplayCard(g, connected, now)
	if d.Tab == opsTabGrowth {
		d.Funnel = g.opsFunnel(now)
	}
	d.Flags, d.Observed = opsFlags(&d, connected)
	d.Needs = opsNeeds(&d)
	d.Tabs = opsTabs(&d)
	return d
}

// The page's tabs: /account/ops, /account/ops?tab=nodes, ?tab=science and ?tab=growth.
const (
	opsTabNow     = "now"     // the default: what needs the operator, a summary, what runs now
	opsTabNodes   = "nodes"   // holds, failed checks, the nodes online, every check and rule
	opsTabScience = "science" // the runner, attempts, the queues, candidates, heartbeats
	opsTabGrowth  = "growth"  // the funnel from a visit to a node connecting
)

// opsTabOf is the tab that name asks for; an unknown name is the default.
func opsTabOf(name string) string {
	switch name {
	case opsTabNodes, opsTabScience, opsTabGrowth:
		return name
	}
	return opsTabNow
}

// opsURL is the address of tab, for project when it is not the default one ("").
func opsURL(tab, project string) string {
	q := url.Values{}
	if tab != opsTabNow {
		q.Set("tab", tab)
	}
	if project != "" {
		q.Set("project", project)
	}
	if len(q) == 0 {
		return "/account/ops"
	}
	return "/account/ops?" + q.Encode()
}

// opsTab is one tab's link. Count is what needs attention on it: the label shows it when above 0.
type opsTab struct {
	Name, Label, URL string
	Count            int
	Current          bool
}

// opsTabs are the tabs' links: Now counts every card of "Needs you", the others those about them.
func opsTabs(d *opsData) []opsTab {
	tabs := []opsTab{{Name: opsTabNow, Label: "Now", URL: d.NowURL, Count: len(d.Needs)},
		{Name: opsTabNodes, Label: "Nodes and checks", URL: d.NodesURL},
		{Name: opsTabScience, Label: "Science", URL: d.ScienceURL},
		{Name: opsTabGrowth, Label: "Growth", URL: d.GrowthURL}}
	for i := range tabs {
		tabs[i].Current = tabs[i].Name == d.Tab
		for _, n := range d.Needs {
			if i > 0 && n.Tab == tabs[i].Name {
				tabs[i].Count++
			}
		}
	}
	return tabs
}

// opsFlag is a connected node with a failed check and no hold on record. A node that left with a
// failed check stays in the check's own card only. Only a hold on record (opsData.Holds) makes a node
// held on this page: a check's own mark that it held a node (its row's Held) outlives a cleared hold
// until the check next sees the node, so it raises nothing here.
type opsFlag struct {
	Node    string
	Reasons []opsFlagReason
}

// opsFlagReason is one failed check in plain words, and the card (its id) with the numbers.
type opsFlagReason struct {
	Text, Card, CardName string
}

// opsFlags reads the nodes with a failed check from the cards the page has. It judges nothing itself:
// a result shown here is the one its card shows.
//
// flags need the operator ("Needs you", the tabs' counts): the model check and the replay checks,
// whose result is the node's current state over its last checks and names the latest one's time, and
// the capacity probe, whose final fail is the record's state and names its last attempt's time.
//
// observed do not: failed answer checks are counters since the gateway started, with no time and no
// way to dismiss one, so a single old failure would stay until a restart. They are listed on the
// Nodes and checks tab only, after the flags, and count nowhere.
func opsFlags(d *opsData, connected map[string]bool) (flags, observed []opsFlag) {
	onHold := map[string]bool{} // a hold on record: listed with the held nodes
	for _, h := range d.Holds {
		onHold[h.Node] = true
	}
	byNode := map[string]*opsFlag{}
	add := func(node string, r opsFlagReason) {
		if onHold[node] {
			return
		}
		f := byNode[node]
		if f == nil {
			f = &opsFlag{Node: node}
			byNode[node] = f
		}
		f.Reasons = append(f.Reasons, r)
	}
	mcRows := func(rows []opsMCRow, card, name, fail, suspect string) {
		for _, r := range rows {
			if !r.Connected {
				continue
			}
			text := ""
			switch r.Result {
			case MCFail:
				text = fail
			case MCSuspect:
				text = suspect
			default:
				continue
			}
			if r.Reasons != "" {
				text += " (" + r.Reasons + ")"
			}
			add(r.Node, opsFlagReason{text + ". Last: " + r.Last + ".", card, name})
		}
	}
	if d.ModelCheck != nil {
		mcRows(d.ModelCheck.Rows, "model-check", "Model check", "It fails the model check: its answers do not match the reference model's",
			"One model check failed; a second failed check fails the node")
	}
	if d.Replay != nil {
		mcRows(d.Replay.Rows, "replay-check", "Replay checks", "It fails the replay checks: its science answers do not match the reference's",
			"One group of replays failed; a second failed group fails the node")
	}
	if d.Capacity != nil {
		for _, r := range d.Capacity.Rows {
			if r.Result == capprobe.Fail && r.Final && r.Connected {
				text := "It failed the capacity probe: it did not take a prompt that fills its tier's context"
				if r.Reason != "" {
					text += " (" + r.Reason + ")"
				}
				add(r.Node, opsFlagReason{text + ". Last attempt: " + r.Attempt + ".", "capacity-probe", "Capacity probe"})
			}
		}
	}
	for _, f := range byNode {
		flags = append(flags, *f)
	}
	sort.Slice(flags, func(i, j int) bool { return flags[i].Node < flags[j].Node })
	for _, c := range d.Checks { // by node already
		if c.Failed == 0 || !connected[c.Node] {
			continue
		}
		text := fmt.Sprintf("%d of its %d answers failed an answer check since the gateway started (%s). ", c.Failed, c.Answers, c.Rules)
		if d.CheckMode == VerifyEnforce {
			text += "The checks enforce: those answers earned nothing."
		} else {
			text += "The checks only observe: it keeps serving and keeps its credit."
		}
		observed = append(observed, opsFlag{Node: c.Node, Reasons: []opsFlagReason{{text, "checks", "Answer checks"}}})
	}
	return flags, observed
}

// opsNeed is one card of "Needs you" on the Now tab.
type opsNeed struct {
	Rule     string // node-held, host-held, node-flagged, or a health warning's rule
	Tab      string // the tab its subject is on: that tab's label counts it
	Label    string // the badge: what kind of thing it is
	Bad      bool   // something is held (else: a warning)
	Subject  string // the node, host or attempt it is about, "" when about none
	Name     string // the subject as shown before the text ("": the text names it)
	Text     string // the reason, in plain words
	Detail   string // since when, and what follows from it
	Link     string // where the page has more on it
	LinkText string
	Hold     *opsHold // a held node: for its clear form
	Note     string   // in place of the clear form, why the page has none
}

// opsNeeds lists what needs the operator, most serious first: a card per held node (by what held
// it: a guard, the model check or the replay checks), per held connector host or user, per node with
// a failed model check, replay check or capacity probe (opsFlags), and per health warning (the
// warning of a hold is its card). Nothing is detected here: all of it is on the page's cards already.
func opsNeeds(d *opsData) []opsNeed {
	var out []opsNeed
	for i := range d.Holds {
		h := &d.Holds[i]
		n := opsNeed{Rule: ruleNodeHeld, Tab: opsTabNodes, Label: "Held node", Bad: true, Subject: h.Node, Name: h.Node, Hold: h,
			Text:   "is held: a guard stopped one of its answers",
			Detail: "Held since " + h.Since + " UTC, " + h.Ago + ". It serves nothing until the hold is cleared.",
			Link:   d.NodesURL + "#holds", LinkText: "See the evidence"}
		// The model check and the replay checks hold a node through the same record: no answer was
		// stopped, and what there is to read is the check's own card (when the check is on).
		switch {
		case h.Rule == ruleModelCheck:
			n.Text = "is held: it failed the model check"
			if d.ModelCheck != nil {
				n.Link, n.LinkText = d.NodesURL+"#model-check", "See the model check"
			}
		case h.Rule == ruleReplayCheck:
			n.Text = "is held: it failed the replay checks"
			if d.Replay != nil {
				n.Link, n.LinkText = d.NodesURL+"#replay-check", "See the replay checks"
			}
		}
		if h.Reason != "" {
			n.Text += ", " + h.Reason
		}
		n.Text += " (rule " + h.Rule + ")."
		if !h.Recorded {
			n.Note = "not recorded yet"
			n.Detail += " The hold is not in the accounts file yet, so the page cannot clear it: the gateway retries the write, and the button shows once it is recorded."
		}
		if !h.Connected {
			n.Detail += " It is not connected now."
		}
		out = append(out, n)
	}
	for _, h := range d.HostHolds {
		id := h.Connector + "/" + h.Kind + "/" + h.ID
		n := opsNeed{Rule: "host-held", Tab: opsTabNodes, Label: "Held computer", Bad: true, Subject: id, Name: h.Connector + " " + h.Kind + " " + h.ID,
			Text:   "is held with the pilot that ran on it (rule " + h.Rule + ").",
			Detail: "Held since " + h.Since + " UTC, until " + h.Until + ". A pilot bound to it ends at once, its credit withheld; clearing the pilot's hold lifts this too.",
			Link:   d.NodesURL + "#host-holds", LinkText: "See the held hosts"}
		if h.Kind != "host" {
			n.Label = "Held " + h.Kind
		}
		out = append(out, n)
	}
	for _, f := range d.Flags {
		n := opsNeed{Rule: "node-flagged", Tab: opsTabNodes, Label: "Failed check", Subject: f.Node, Name: f.Node,
			Text: f.Reasons[0].Text, Link: d.NodesURL + "#flagged", LinkText: "See its checks"}
		if more := len(f.Reasons) - 1; more > 0 {
			n.Detail = fmt.Sprintf("And %d more failed: see its checks. ", more)
		}
		n.Detail += "It still serves."
		out = append(out, n)
	}
	for _, w := range d.Warnings {
		n := opsNeed{Rule: w.Rule, Tab: opsTabScience, Label: "Warning", Subject: w.Attempt, Text: w.Text,
			Link: d.ScienceURL + "#runner", LinkText: "See the runner"}
		switch w.Rule {
		case ruleNodeHeld:
			continue // its card is above, with the node
		case ruleStalled, ruleSlow, ruleBudget:
			n.Label = map[string]string{ruleStalled: "Quiet attempt", ruleSlow: "Slow attempt", ruleBudget: "Budget"}[w.Rule]
			n.Link, n.LinkText = "#attempts", "See the attempt"
		case ruleCandidate:
			n.Link, n.LinkText = d.ScienceURL+"#candidates", "See the candidates"
		case ruleHeartbeat:
			n.Link, n.LinkText = d.ScienceURL+"#heartbeats", "See the heartbeats"
		case ruleContract, ruleNoNodes, ruleNoChat:
			n.Tab, n.Link, n.LinkText = opsTabNodes, d.NodesURL+"#nodes", "See the nodes"
		}
		out = append(out, n)
	}
	return out
}

// opsModelCheck builds the model check card: failing nodes first, then by node id.
func (g *Gateway) opsModelCheck(connected map[string]bool, now time.Time) *opsModelCheck {
	if g.mc == nil {
		return nil
	}
	st := g.mc.snapshot()
	th := st.Thresholds
	mc := &opsModelCheck{Mode: "observe-only", Since: st.ObservingSince.UTC().Format("2006-01-02 15:04") + " UTC",
		Limits: fmt.Sprintf("KL %.4f per check of %d prompts, %d confident flips over %d checks", th.MaxCheckKL, th.GroupSize, th.MaxFlips, mcWindow)}
	if g.mc.withholding() {
		mc.Mode = "withholding"
	} else if st.Withhold {
		mc.Mode = "observe-only (withholding from " + st.ObservingSince.Add(mcObserveFirst).UTC().Format("2006-01-02 15:04") + " UTC)"
	}
	rank := map[string]int{MCFail: 0, MCSuspect: 1, MCPass: 2, MCUnknown: 3}
	for _, s := range st.Nodes {
		res, worst, flips := s.Status(th)
		row := opsMCRow{Node: s.Node, Operator: s.Operator, Model: s.Model, Result: res, Dropped: s.Dropped,
			Checks: fmt.Sprintf("%d pass · %d fail", s.Pass, s.Fail), Connected: connected[s.Node],
			Held: !s.HeldAt.IsZero(), Last: "–"}
		for p := range s.Pilots { // a host's record: connected while any of its pilots is
			row.Connected = row.Connected || connected[p]
		}
		if len(s.Checks) > 0 {
			last := s.Checks[len(s.Checks)-1]
			row.WorstKL = fmt.Sprintf("%.4f", worst)
			row.Flips = fmt.Sprintf("%d", flips)
			row.Last = last.Verdict + ", " + ago(now.Sub(last.At))
			for _, c := range slices.Backward(s.Checks) {
				if c.Verdict != modelcheck.Pass {
					row.Reasons = strings.Join(c.Reasons, "; ")
					break
				}
			}
		}
		if res == MCFail {
			mc.Failing++
		}
		mc.Rows = append(mc.Rows, row)
	}
	sort.Slice(mc.Rows, func(i, j int) bool {
		a, b := mc.Rows[i], mc.Rows[j]
		if rank[a.Result] != rank[b.Result] {
			return rank[a.Result] < rank[b.Result]
		}
		return a.Node < b.Node
	})
	return mc
}

// opsAdmin: id may use /account/ops (accounts.admins, and the account active).
func (g *Gateway) opsAdmin(id string) bool {
	return slices.Contains(g.acfg.Admins, id) && g.accounts.active(id)
}

// handleOps serves GET /account/ops: admin accounts only (403 for everyone else).
func (g *Gateway) handleOps(w http.ResponseWriter, r *http.Request) {
	g.opsPage(w, r, http.StatusOK, "")
}

// opsPage renders the page; with failed set, for a form post that failed: that status, the
// error at the top and no reload (it would get the form's address).
func (g *Gateway) opsPage(w http.ResponseWriter, r *http.Request, status int, failed string) {
	id, ok := g.session(r)
	d := opsData{}
	switch {
	case !ok:
		d.SignedOut, status = true, http.StatusForbidden
	case !g.opsAdmin(id):
		d.Forbidden, status = true, http.StatusForbidden
	default:
		// A page load names its tab and project in the address; a form's answer (an error above the
		// page) shows the tab and project the form was on.
		q := r.URL.Query().Get
		if r.Method == http.MethodPost {
			q = r.FormValue
		}
		project := q("project")
		ids := g.opsProjects()
		if !slices.Contains(ids, project) {
			project = ""
			if len(ids) > 0 {
				project = ids[0]
			}
		}
		now := time.Now()
		tab, rates := q("tab"), r.URL.Query().Get("rates")
		if tab == "" && rates != "" {
			tab = opsTabNodes // ?rates= sets the what-if of a card on that tab
		}
		d = g.opsData(project, tab, now)
		if q := rates; q != "" && d.Tab == opsTabNodes {
			if rates, err := ParseRulesRates(q); err == nil {
				d.Rules = opsRulesCard(g.rules, g.cfg.Verify, g.tok != nil, g.mc, d.Nodes, rates, now)
			}
		}
		d.Error = failed
	}
	d.shell = shell{Title: "Operations", ChatURL: g.acfg.ChatURL, Theme: themeOf(r), Back: "/account/ops", Head: opsRefresh + opsHead}
	if d.SignedOut || d.Forbidden {
		d.shell.Head = ""
	} else {
		d.shell.Back = opsURL(d.Tab, d.PQ) // the theme control comes back to the open tab
		if failed != "" {
			d.shell.Head = opsHead
		}
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", pageCSP+"; form-action 'self'; frame-ancestors 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	if err := opsTmpl.Execute(w, d); err != nil {
		g.log.Error("ops page", "err", err)
	}
}

// handleOpsClear serves POST /account/ops/clear: an admin lets a held node serve again, as
// `accounts node-clear` does (the same store change), after seeing its rule on the page. The
// form names the hold the page showed, by node and time; a newer hold of the node stays. The
// clear is logged without content: which node, which rule, by whom (the admin's pseudonym).
func (g *Gateway) handleOpsClear(w http.ResponseWriter, r *http.Request) {
	id := routes.Account(r)
	if !g.opsAdmin(id) {
		g.opsPage(w, r, http.StatusForbidden, "")
		return
	}
	node := r.FormValue("node")
	at, err := time.Parse(time.RFC3339Nano, r.FormValue("at"))
	if node == "" || len(node) > 64 || err != nil {
		g.opsPage(w, r, http.StatusBadRequest, "The form lacks the node or its hold's time: nothing was cleared.")
		return
	}
	p, err := g.accounts.clearHold(node, at)
	if err != nil {
		g.opsPage(w, r, http.StatusConflict, err.Error())
		return
	}
	g.log.Info("node hold cleared on the ops page", "node", p.Node, "rule", p.Rule, "held_at", p.At, "by", g.pseudonym(id))
	g.sweepNodes() // it serves now, not at the next sweep
	// Back to the tab the form is on (Now or Nodes and checks), and its project.
	project := r.FormValue("project")
	if ids := g.opsProjects(); len(ids) == 0 || project == ids[0] || !slices.Contains(ids, project) {
		project = ""
	}
	http.Redirect(w, r, g.acfg.PublicURL+opsURL(opsTabOf(r.FormValue("tab")), project), http.StatusSeeOther)
}

// opsRefresh reloads the page every minute (no script), on the open tab; opsHead adds its styles: a
// tab's count, the cards of "Needs you" (.need: badge, text, actions), the summary's tiles, and on a
// phone each table row becomes a block of label/value lines (data-label).
const opsRefresh template.HTML = `<meta http-equiv="refresh" content="60">
`

const opsHead template.HTML = `<style>
.ops .wrap,main.wrap{max-width:72rem}
.ops table td,.ops table th{font-size:.9rem}
.warn-list{margin:0;padding-left:1.2rem}.warn-list li{margin:.3rem 0}
tr.warn td:first-child{box-shadow:inset 3px 0 var(--warn);padding-left:.6rem}
.kvs{display:flex;flex-wrap:wrap;gap:.25rem 1.5rem;margin:.5rem 0}
.ev{min-width:0;max-width:32rem;text-align:left}
code.frag{display:block;white-space:pre-wrap;overflow-wrap:anywhere;margin-bottom:.2rem}
.ops .page-head p{max-width:none}.ops .tabs{gap:1.5rem}
.tabs .count{display:inline-block;min-width:1.5em;padding:0 .4em;border-radius:999px;background:var(--bad);color:var(--bg);font:700 .8rem/1.5 var(--sans);letter-spacing:0;text-align:center;vertical-align:.2em}
.needs,.tiles,.flags{list-style:none;margin:0;padding:0}
#warnings>h2{margin-top:0}
.need{display:grid;grid-template-columns:8.5rem 1fr auto;gap:.5rem 1rem;align-items:start;margin:.6rem 0;border-left:5px solid var(--warn)}
.need.bad{border-left-color:var(--bad)}.need>.badge{justify-self:start}
.need p{margin:0;overflow-wrap:anywhere}.need-acts{display:flex;flex-wrap:wrap;gap:.5rem;align-items:center}.need-acts .btn{text-decoration:none}
.tiles{display:grid;grid-template-columns:repeat(auto-fit,minmax(12rem,1fr));gap:.75rem}
.tiles a{display:flex;flex-direction:column;gap:.3rem;align-items:flex-start;height:100%;padding:.75rem .9rem;border:1px solid var(--line-hi);border-radius:.4rem;color:var(--fg);text-decoration:none}
.tiles a:hover{border-color:var(--acc)}
.flags>li{padding:.6rem 0;border-top:1px solid var(--line)}.flags p{margin:0}.flags ul{margin:.25rem 0 0;padding-left:1.2rem}
@media (max-width:40rem){
.need{grid-template-columns:1fr}.ops .tabs{gap:.75rem}.ops .tabs a{font-size:.95rem}
.ops table,.ops tbody,.ops tr,.ops td{display:block;width:100%}
.ops tr:first-child:has(th){display:none}
.ops tr{border-bottom:1px solid var(--line-hi);padding:.4rem 0}
.ops td{border:0;padding:.1rem 0;display:flex;gap:.75rem;justify-content:space-between;text-align:right}
.ops td::before{content:attr(data-label);color:var(--mut);text-align:left}
.ops td.num{text-align:right}
}
</style>`

var opsTmpl = newPage("ops", template.FuncMap{
	"mcbadge": func(result string) string {
		switch result {
		case MCPass:
			return "online"
		case MCFail:
			return "held"
		case MCSuspect:
			return "paused"
		}
		return "offline"
	},
	"sub":       func(a, b int) int { return a - b },
	"nodepages": func() string { return strings.Join(funnelNodePages, ", ") },
	"badge": func(state string) string {
		switch state {
		case "running", "leased":
			return "busy"
		case "interrupted":
			return "paused"
		case "failed":
			return "held"
		case "done":
			return "online"
		}
		return "offline"
	},
}, `{{template "head" .}}{{template "top" .}}
{{if .SignedOut}}<h1>Operations</h1>
<div class="card err" role="alert"><p>This page is for the project's admins. <a href="/account">Sign in</a> with an admin account.</p></div>
{{else if .Forbidden}}<h1>Operations</h1>
<div class="card err" role="alert"><p>This page is for the project's admins only.</p></div>
{{else}}<div class="ops">
<div class="page-head"><h1>Operations</h1><p class="mut small">Project <strong>{{.Project}}</strong>{{if .Received}} · runner status received {{.Received}} (made {{.Generated}} UTC){{end}} · page at {{.Now}} UTC, reloads every minute.</p></div>
{{if .Error}}<div class="card err" role="alert" id="ops-error"><p>{{.Error}}</p></div>{{end}}
<nav class="tabs" aria-label="Operations sections">{{range .Tabs}}<a href="{{.URL}}" data-tab="{{.Name}}"{{if .Current}} aria-current="true"{{end}}>{{.Label}}{{if .Count}} <span class="count" data-count>{{.Count}}</span><span class="sr-only"> need attention</span>{{end}}</a>
{{end}}</nav>
{{if eq .Tab "nodes"}}<section aria-labelledby="nodes-title"><h2 id="nodes-title" class="sr-only">Nodes and checks</h2>
<p class="card {{if or .Holds .HostHolds .Flags}}err{{else}}ok{{end}}" id="flag-summary">{{if or .Holds .HostHolds .Flags}}<strong>{{len .Holds}}</strong> nodes held, <strong>{{len .HostHolds}}</strong> connector hosts or users held, <strong>{{len .Flags}}</strong> with a failed check, of {{len .Nodes}} connected. They come first; then the nodes online and every check and rule.{{else}}No node is held and none has a failed check, of {{len .Nodes}} connected.{{end}}{{if .Observed}} <span class="mut" data-observed>Not counted: {{len .Observed}} with failed answer checks since the gateway started, listed below.</span>{{end}}</p>
{{if .Holds}}<div class="card" id="holds"><h2>Held nodes ({{len .Holds}})</h2>
<p class="mut small">A guard (or, when it withholds, the model check) stopped them: they serve nothing until cleared, here after reading the rule and what it matched, or with <code>aisathome-gateway accounts node-clear &lt;node&gt;</code>. What matched is a piece of the node's answer, secrets redacted, kept 14 days (<code>accounts guard-log</code> lists recent stops and flags).</p>
<div class="table-wrap"><table><tr><th>Node</th><th>Rule</th><th>What matched</th><th>Held since</th><th></th></tr>
{{range .Holds}}<tr data-hold="{{.Node}}"><td data-label="Node"><code>{{.Node}}</code>{{if not .Connected}} <span class="badge offline">offline</span>{{end}}</td><td data-label="Rule">{{.Rule}}{{if .Reason}}<br><span class="mut small" data-reason>{{.Reason}}</span>{{end}}</td>
<td data-label="What matched"><div class="ev">{{with .Evidence}}{{with .Fragment}}<code class="frag" data-fragment>{{.}}</code>{{end}}<span class="mut small">{{.Where}}{{with .Host}} · host <code data-host>{{.}}</code>{{end}}</span>{{else}}<span class="mut small">not kept (older than 14 days, or held before evidence was kept)</span>{{end}}{{with .Req}}<br><span class="mut small">request <code data-req>{{.}}</code></span>{{end}}</div></td>
<td data-label="Held since">{{.Since}} UTC, {{.Ago}}</td>
<td data-label="Clear">{{if .Recorded}}<form method="post" action="/account/ops/clear"><input type="hidden" name="node" value="{{.Node}}"><input type="hidden" name="at" value="{{.At}}"><input type="hidden" name="tab" value="nodes">{{with $.PQ}}<input type="hidden" name="project" value="{{.}}">{{end}}<button class="btn ghost" aria-label="Clear the {{.Rule}} hold of {{.Node}}">Clear hold</button></form>{{else}}<span class="mut small">not recorded yet</span>{{end}}</td></tr>{{end}}</table></div></div>{{end}}
{{if .HostHolds}}<div class="card" id="host-holds"><h2>Held connector hosts ({{len .HostHolds}})</h2>
<p class="mut small">A held pilot holds the machine it ran on (and, with the connector's <code>hold_users</code>, its user): a pilot bound to it ends at once, its credit withheld. Clearing the pilot's hold above lifts these too, or <code>aisathome-gateway accounts host-clear &lt;connector&gt; host|user &lt;id&gt;</code>.</p>
<div class="table-wrap"><table><tr><th>Connector</th><th>Host or user</th><th>Rule</th><th>Pilot</th><th>Held since</th><th>Until</th></tr>
{{range .HostHolds}}<tr data-host-hold="{{.Connector}}/{{.Kind}}/{{.ID}}"><td data-label="Connector">{{.Connector}}</td><td data-label="Host or user">{{.Kind}} <code>{{.ID}}</code></td><td data-label="Rule">{{.Rule}}</td><td data-label="Pilot"><code>{{.Pilot}}</code></td><td data-label="Held since">{{.Since}} UTC</td><td data-label="Until">{{.Until}}</td></tr>{{end}}</table></div></div>{{end}}
{{if .Flags}}<div class="card" id="flagged"><h2>Failed checks ({{len .Flags}})</h2>
<p class="mut small">Connected nodes without a hold on record that fail the model check, the replay checks or the capacity probe: the result is the node's current one, and each line names its latest check. A node that left with a failed check stays in its check's card only. Nothing is judged here: each line is a result from the card it links to.</p>
<ul class="flags">{{range .Flags}}<li data-flag="{{.Node}}"><p><code>{{.Node}}</code> <span class="badge paused">still serving</span></p>
<ul>{{range .Reasons}}<li>{{.Text}} <a href="#{{.Card}}">{{.CardName}}</a></li>{{end}}</ul></li>{{end}}</ul></div>{{end}}
{{if .Observed}}<div class="card" id="observed"><h2>Failed answer checks since the gateway started ({{len .Observed}})</h2>
<p class="mut small">Connected nodes with an answer that failed an answer check at any time since the gateway started, in mode <strong>{{.CheckMode}}</strong>. A count, not a current state: it has no time, and only a restart of the gateway clears it. So it raises no card under "Needs you" and counts on no tab.</p>
<ul class="flags">{{range .Observed}}<li data-observed="{{.Node}}"><p><code>{{.Node}}</code> <span class="badge offline">since the start</span></p>
<ul>{{range .Reasons}}<li>{{.Text}} <a href="#{{.Card}}">{{.CardName}}</a></li>{{end}}</ul></li>{{end}}</ul></div>{{end}}
<div class="card" id="nodes"><h2>Nodes online ({{.Online}}){{if gt (len .Nodes) .Online}} · {{sub (len .Nodes) .Online}} held{{end}}</h2>
{{if .Nodes}}<p class="small" id="serve">May serve: <strong data-serve-chat>{{.Serve.Chat}}</strong> people's chats and API requests, <span data-serve-tools>{{.Serve.Tools}}</span> agents (tools), <span data-serve-science>{{.Serve.Science}}</span> science.</p>{{end}}
{{if .Nodes}}<div class="table-wrap"><table><tr><th>Node</th><th>Version</th><th>Protocol</th><th class="num">Busy</th><th class="num">Science</th><th>Connected</th><th>Contract ends</th></tr>
{{range .Nodes}}<tr data-node="{{.ID}}"><td data-label="Node"><code>{{.ID}}</code>{{if .Paused}} <span class="badge paused">paused</span>{{end}}{{if .Held}} <span class="badge held">held</span>{{end}}</td>
<td data-label="Version">{{if .Version}}<code>{{.Version}}</code>{{else}}<span class="mut">unknown</span>{{end}}</td><td data-label="Protocol">{{.Protocol}}</td>
<td data-label="Busy" class="num">{{.Load}}</td><td data-label="Science" class="num">{{.Science}}</td><td data-label="Connected">{{.Since}} UTC</td>
<td data-label="Contract ends">{{if .Contract}}{{.Contract}} UTC{{else}}<span class="mut">–</span>{{end}}</td></tr>{{end}}</table></div>
{{else}}<p class="mut">No node is online.</p>{{end}}
{{with .HelloLimit}}<p class="mut small" id="hello-limit">Connections refused for too many attempts on one token since the gateway started: <strong data-hello-refused>{{$.HelloDenied}}</strong> (limit {{.}}).</p>{{end}}</div>
{{template "rules" .}}
{{with .ModelCheck}}<div class="card" id="model-check"><div class="card-head"><h2>Model check</h2><span class="badge {{if eq .Mode "withholding"}}held{{else}}paused{{end}}" data-mode>{{.Mode}}</span></div>
<p class="mut small">Secret probe prompts compared with the reference's logprobs; observing since {{.Since}}. A node fails with two failed checks, or too many confident flips, among its last checks. Limits: {{.Limits}}. <code>aisathome-gateway accounts model-check [node]</code> lists the checks.</p>
{{if .Rows}}<div class="table-wrap"><table><tr><th>Node</th><th>Result</th><th>Checks</th><th class="num">Largest KL</th><th class="num">Flips</th><th>Last check</th><th class="num">No answer</th></tr>
{{range .Rows}}<tr data-mc-node="{{.Node}}"><td data-label="Node"><code>{{.Node}}</code>{{if not .Connected}} <span class="badge offline">offline</span>{{end}}{{if .Held}} <span class="badge held">held</span>{{end}}<br><span class="mut small">{{.Operator}} · {{.Model}}</span></td>
<td data-label="Result"><span class="badge {{mcbadge .Result}}" data-result>{{.Result}}</span>{{with .Reasons}}<br><span class="mut small">{{.}}</span>{{end}}</td>
<td data-label="Checks">{{.Checks}}</td><td data-label="Largest KL" class="num">{{.WorstKL}}</td><td data-label="Flips" class="num">{{.Flips}}</td>
<td data-label="Last check">{{.Last}}</td><td data-label="No answer" class="num">{{.Dropped}}</td></tr>{{end}}</table></div>
{{else}}<p class="mut">No node checked yet.</p>{{end}}</div>{{end}}
{{template "capacity" .Capacity}}
{{template "replay" .}}
<div class="card" id="checks"><h2>Answer checks</h2>
<p class="mut small">Since the gateway started, mode <strong data-mode>{{.CheckMode}}</strong>: answers that failed a check (too fast, reasoning past its budget, output past max_tokens; in enforce mode they earn nothing) and the signals that are compared with our own nodes, never a verdict alone. Over days: <code>aisathome-gateway accounts node-checks</code>.</p>
{{if .Checks}}<div class="table-wrap"><table><tr><th>Node</th><th class="num">Answers</th><th class="num">Failed</th><th>Rules</th><th class="num">Voided</th><th class="num">At max_tokens</th><th class="num">Bad tool calls</th><th class="num">Discarded</th><th class="num">Degenerate</th></tr>
{{range .Checks}}<tr data-check="{{.Node}}"{{if .Failed}} class="warn"{{end}}><td data-label="Node"><code>{{.Node}}</code></td><td data-label="Answers" class="num">{{.Answers}}</td><td data-label="Failed" class="num" data-failed>{{.Failed}}</td>
<td data-label="Rules" data-rules>{{.Rules}}</td><td data-label="Voided" class="num">{{.Voided}}</td><td data-label="At max_tokens" class="num">{{.Length}}</td><td data-label="Bad tool calls" class="num">{{.BadCalls}}</td><td data-label="Discarded" class="num">{{.Discarded}}</td><td data-label="Degenerate" class="num">{{.Degenerate}}</td></tr>{{end}}</table></div>
{{else}}<p class="mut">No answers since the gateway started.</p>{{end}}</div>
<div class="card" id="host-classes"><h2>By host class</h2>
<p class="mut small">The answer checks and the model check above, per cell: the kind of node, the model name and the file its tier pins, the backend and the OS. Since the gateway started (speeds: each node's latest 128 per model); model check: each node's latest checks. <strong>Reported, never checked</strong>: the model name and node version are what each node announced; the gateway learns no OS, card or backend of a node, so those show unknown, and a pilot's are what its connector reported (BOINC: OS, plan class, app version, card and memory). For reading only: a class chooses no verifier, limit, route or credit. <strong>Ladder</strong>, observe only, the inputs of the per-cell ladder and nothing that enforces it: the largest account's share of the cell's answers; rung 1 is ready at {{.Rung1}} accounts with answers; established accounts are not shown here (a node's counts here can be dropped as pilots come and go): see <code>aisathome-gateway accounts host-classes 31</code>, which reads the usage log; the duty cycle is each account's share of the hours (at most the last 32 days) with an answer, its median over the cell's accounts; long prompts are answers to prompts over 80,000 tokens. Over days, with the operator's host file: <code>aisathome-gateway accounts host-classes</code>.</p>
{{if .HostClasses}}<div class="table-wrap"><table><tr><th>Cell</th><th class="num">Hosts</th><th class="num">Nodes</th><th class="num">Accounts</th><th class="num">Answers</th><th class="num">Failed</th><th>Rules</th><th>Model check (nodes)</th><th class="num">Checks</th><th class="num">KL largest / median</th><th class="num">Flips</th><th class="num">Tok/s median / p10 (answers)</th><th>Ladder</th></tr>
{{range .HostClasses}}<tr data-host-class="{{.Cell}}"{{if .Failed}} class="warn"{{end}}><td data-label="Cell">{{.Cell}}{{if .GPUs}}<br><span class="mut small">{{.GPUs}}</span>{{end}}{{if .Engines}}<br><span class="mut small">{{.Engines}}</span>{{end}}</td>
<td data-label="Hosts" class="num">{{.Hosts}}</td><td data-label="Nodes" class="num">{{.Nodes}}</td><td data-label="Accounts" class="num">{{.Accounts}}{{if .Largest}}<br><span class="mut small" data-largest>largest {{.Largest}}</span>{{end}}</td><td data-label="Answers" class="num">{{.Answers}}</td><td data-label="Failed" class="num" data-failed>{{.Failed}}</td>
<td data-label="Rules" data-rules>{{.Rules}}</td><td data-label="Model check" data-mc>{{.MC}}</td><td data-label="Checks" class="num">{{.MCChecks}}</td><td data-label="KL" class="num" data-kl>{{.KL}}</td><td data-label="Flips" class="num">{{.Flips}}</td><td data-label="Tok/s" class="num" data-tps>{{.TPS}}</td>
<td data-label="Ladder" data-ladder>{{if .Rung1}}rung 1 ready{{else}}rung 1 not yet{{end}}<br><span class="mut small">duty median {{.Duty}} · long prompts {{.Long}}</span></td></tr>{{end}}</table></div>
{{else}}<p class="mut">No answers or model checks yet.</p>{{end}}</div>
</section>
{{else if eq .Tab "science"}}<section aria-labelledby="science-title"><h2 id="science-title" class="sr-only">Science</h2>
{{with .Status}}
<div class="card" id="runner"><div class="card-head"><h2>Runner</h2>{{if .Runner.Paused}}<span class="badge paused">paused</span>{{end}}</div>
<div class="kvs"><span>Queue service: <strong>{{.Runner.Service}}</strong></span><span>Free disk: <strong>{{printf "%.0f" .Runner.FreeGB}} GB</strong></span>
{{if .Runner.Instance}}<span>Instance: {{.Runner.Instance}}</span>{{end}}
{{with $.Cost}}<span>Cost today: <strong>{{.}}</strong>{{with $.CostNote}} <span class="mut small">({{.}})</span>{{end}}</span>{{end}}</div>
<div class="kvs"><span>CI back-off: <strong>{{if and .CI .CI.Pause}}on{{else}}off{{end}}</strong>{{if and .CI .CI.Pause}}{{with $.CISince}}, since {{.}}{{end}}{{end}}</span>
{{with $.CIReasons}}<span class="mut small">{{.}}</span>{{end}}</div></div>
{{else}}<div class="card" id="runner"><h2>Runner</h2><p class="mut">No status from the runner yet: it posts one every minute (research tools/status_report.py).</p></div>{{end}}
{{template "attempts" .}}
<div class="card" id="queue"><h2>Queue</h2>
{{if .Queue}}<ol>{{range .Queue}}<li><code>{{.Attempt}}</code>{{if .TaskType}} <span class="mut small">{{.TaskType}}{{with .Size}} {{.}}{{end}}</span>{{end}}{{with .AddedAt}} <span class="mut small">queued {{.UTC.Format "01-02 15:04"}} UTC</span>{{end}}</li>{{end}}</ol>
{{else}}<p class="mut">The queue is empty.</p>{{end}}</div>
{{if .Finished}}<div class="card" id="finished"><h2>Finished</h2><div class="table-wrap"><table><tr><th>Attempt</th><th>State</th><th class="num">Steps</th><th class="num">Minutes</th><th>Outcome</th></tr>
{{range .Finished}}<tr data-attempt="{{.Attempt}}"><td data-label="Attempt"><code>{{.Attempt}}</code>{{if .TaskType}} <span class="mut small">{{.TaskType}}</span>{{end}}</td><td data-label="State"><span class="badge {{badge .State}}">{{.State}}</span></td>
<td data-label="Steps" class="num">{{.Steps}}{{if .StepCap}} of {{.StepCap}}{{end}}</td><td data-label="Minutes" class="num">{{.Used}}</td><td data-label="Outcome">{{.Outcome}}</td></tr>{{end}}</table></div></div>{{end}}
<div class="card" id="tasks"><h2>Task queue (gateway)</h2>
<p class="mut small">{{if .TaskCounts}}{{.TaskCounts}}{{else}}No tasks.{{end}}{{if .TaskExport}} · {{.TaskExport}} finished not exported (optional){{end}}</p>
{{if .Tasks}}<div class="table-wrap"><table><tr><th>Task</th><th>Kind</th><th>State</th><th>Tries</th><th>Worker</th><th>Outcome</th><th>Closed by</th><th>Updated</th></tr>
{{range .Tasks}}<tr data-task="{{.ID}}"><td data-label="Task"><code>{{.ID}}</code></td><td data-label="Kind">{{.Kind}}{{with .Role}} <span class="mut small">{{.}}</span>{{end}}</td>
<td data-label="State"><span class="badge {{badge .State}}">{{.State}}</span>{{if .Exported}} <span class="mut small">exported</span>{{end}}</td>
<td data-label="Tries">{{.Tries}}</td><td data-label="Worker">{{with .Worker}}<code>{{.}}</code>{{end}}{{with .Lease}} <span class="mut small">{{.}}</span>{{end}}</td>
<td data-label="Outcome">{{.Outcome}}</td><td data-label="Closed by">{{with .ClosedBy}}<code>{{.}}</code>{{end}}</td><td data-label="Updated">{{.Updated}}</td></tr>{{end}}</table></div>
{{end}}</div>
<div class="card" id="candidates"><h2>Candidates waiting</h2>
{{if .Candidates}}<div class="table-wrap"><table><tr><th>Attempt</th><th>Since</th><th>Waiting</th><th>Outcome</th></tr>
{{range .Candidates}}<tr><td data-label="Attempt"><code>{{.Attempt}}</code></td><td data-label="Since">{{.Since}} UTC</td><td data-label="Waiting">{{.Waiting}}</td><td data-label="Outcome">{{.Outcome}}</td></tr>{{end}}</table></div>
{{else}}<p class="mut">No PR candidate is waiting for the owner.</p>{{end}}</div>
{{if .Heartbeats}}<div class="card" id="heartbeats"><h2>Heartbeats</h2>
<p class="mut small">The latest heartbeat of each of the project's scheduled jobs. A watched one (the project's <code>heartbeats</code>) raises a warning, and mails its address, while it is late or reports a low lead with no campaign created since.</p>
<div class="table-wrap"><table><tr><th>Name</th><th>Received</th><th>Decision</th><th>Reason</th><th class="num">Lead</th><th>Watched</th></tr>
{{range .Heartbeats}}<tr{{if .Warn}} class="warn"{{end}} data-heartbeat="{{.Name}}"><td data-label="Name"><code>{{.Name}}</code></td><td data-label="Received">{{.Age}}</td><td data-label="Decision">{{.Decision}}</td>
<td data-label="Reason">{{.Reason}}</td><td data-label="Lead" class="num">{{.LeadH}}</td><td data-label="Watched">{{if .Watch}}{{.Watch}}{{else}}<span class="mut">no</span>{{end}}</td></tr>{{end}}</table></div></div>{{end}}
</section>
{{else if eq .Tab "growth"}}<section aria-labelledby="growth-title"><h2 id="growth-title" class="sr-only">Growth</h2>
{{with .Funnel}}<div class="card" id="funnel"><h2>Funnel</h2>
<p class="small" id="funnel-summary">{{.Summary}}</p>
<div class="table-wrap"><table><tr><th>Day (UTC)</th><th class="num">Visitors</th><th class="num">Node pages</th><th class="num">Install starts</th><th class="num">curl/wget</th><th class="num">No account</th><th class="num">To an account</th><th class="num">By link</th><th class="num">No account linked</th><th class="num">First connect</th></tr>
{{range .Rows}}{{template "funnel-row" .}}{{end}}{{with .Total}}{{template "funnel-row" .}}{{end}}</table></div>
<p class="mut small">Totals only. Visitors, node page views ({{nodepages}}) and install starts (distinct clients fetching <code>/node.sh</code>; curl/wget: their fetches of all fetches) come from the site statistics; a visitor on two days counts twice. {{.SiteNote}}
No account: nodes registered without an account; to an account: nodes added to an account (account page or link), by link: of those, by an approved link; no account linked: nodes without an account linked to one; first connect: distinct nodes connected for the first time{{with .Since}} (gateway counts since {{.}}; – before){{end}}. "own": the admin accounts' nodes, the project's own; nodes without an account cannot be told apart, and nodes on the config's tokens are not counted.
Windows and Linux bundle downloads: on <a href="{{.Releases}}">GitHub's release page</a>.</p></div>{{end}}
<p class="mut small">The funnel is all this page has on growth: sign-ups, usage and credit are not on it.</p></section>
{{else}}<section id="warnings" aria-labelledby="needs-title">
{{if .Needs}}<h2 id="needs-title">Needs you ({{len .Needs}})</h2>
<ul class="needs">{{range .Needs}}<li class="card need{{if .Bad}} bad{{end}}" data-rule="{{.Rule}}"{{with .Subject}} data-subject="{{.}}"{{end}}>
<span class="badge {{if .Bad}}held{{else}}paused{{end}}">{{.Label}}</span>
<div class="need-text"><p>{{with .Name}}<strong><code>{{.}}</code></strong> {{end}}{{.Text}}</p>{{with .Detail}}<p class="mut small">{{.}}</p>{{end}}</div>
<div class="need-acts"><a class="btn ghost sm" href="{{.Link}}">{{.LinkText}}</a>{{with .Hold}}{{if .Recorded}}<form method="post" action="/account/ops/clear"><input type="hidden" name="node" value="{{.Node}}"><input type="hidden" name="at" value="{{.At}}"><input type="hidden" name="tab" value="now">{{with $.PQ}}<input type="hidden" name="project" value="{{.}}">{{end}}<button class="btn sm" aria-label="Clear the {{.Rule}} hold of {{.Node}}">Clear hold</button></form>{{end}}{{end}}{{with .Note}}<span class="mut small" data-note>{{.}}</span>{{end}}</div></li>{{end}}</ul>
{{else}}<h2 id="needs-title" class="sr-only">Needs you</h2><p class="card ok">Nothing needs you: no node is held or has a failed check, and there is no warning.</p>{{end}}</section>
<p class="card moved" id="holds" role="status">Held nodes, with what matched and the button that clears a hold, are on the <a href="{{.NodesURL}}#holds">Nodes and checks tab</a>.</p>
<p class="card moved" id="host-holds" role="status">Held connector hosts are on the <a href="{{.NodesURL}}#host-holds">Nodes and checks tab</a>.</p>
<p class="card moved" id="nodes" role="status">The nodes online are on the <a href="{{.NodesURL}}#nodes">Nodes and checks tab</a>.</p>
<p class="card moved" id="rules" role="status">Checks and rules are on the <a href="{{.NodesURL}}#rules">Nodes and checks tab</a>.</p>
<p class="card moved" id="model-check" role="status">The model check is on the <a href="{{.NodesURL}}#model-check">Nodes and checks tab</a>.</p>
<p class="card moved" id="capacity-probe" role="status">The capacity probe is on the <a href="{{.NodesURL}}#capacity-probe">Nodes and checks tab</a>.</p>
<p class="card moved" id="replay-check" role="status">The replay checks are on the <a href="{{.NodesURL}}#replay-check">Nodes and checks tab</a>.</p>
<p class="card moved" id="checks" role="status">The answer checks are on the <a href="{{.NodesURL}}#checks">Nodes and checks tab</a>.</p>
<p class="card moved" id="host-classes" role="status">The host classes are on the <a href="{{.NodesURL}}#host-classes">Nodes and checks tab</a>.</p>
<p class="card moved" id="heartbeats" role="status">The heartbeats are on the <a href="{{.ScienceURL}}#heartbeats">Science tab</a>.</p>
<p class="card moved" id="queue" role="status">The runner's queue is on the <a href="{{.ScienceURL}}#queue">Science tab</a>.</p>
<p class="card moved" id="tasks" role="status">The gateway's task queue is on the <a href="{{.ScienceURL}}#tasks">Science tab</a>.</p>
<p class="card moved" id="candidates" role="status">The candidates waiting are on the <a href="{{.ScienceURL}}#candidates">Science tab</a>.</p>
<p class="card moved" id="finished" role="status">The finished attempts are on the <a href="{{.ScienceURL}}#finished">Science tab</a>.</p>
<p class="card moved" id="funnel" role="status">The funnel is on the <a href="{{.GrowthURL}}#funnel">Growth tab</a>.</p>
<div class="card" id="summary"><h2>Everything else</h2>
<ul class="tiles">
<li><a href="{{.ScienceURL}}" data-tile="runner">{{with .Status}}<span class="badge {{if .Runner.Paused}}paused{{else}}online{{end}}">Runner {{if .Runner.Paused}}paused{{else}}{{.Runner.Service}}{{end}}</span>{{else}}<span class="badge offline">No runner status</span>{{end}}
<strong>{{len .Running}} running, {{len .Queue}} queued</strong>{{with .Status}}<span class="mut small">Free disk {{printf "%.0f" .Runner.FreeGB}} GB · CI back-off {{if and .CI .CI.Pause}}on{{else}}off{{end}}</span>{{end}}</a></li>
<li><a href="{{.ScienceURL}}#tasks" data-tile="tasks"><span class="badge offline">Task queue</span>
<strong>{{if .TaskCounts}}{{.TaskCounts}}{{else}}No tasks{{end}}</strong><span class="mut small">{{len .Candidates}} candidates waiting for the owner</span></a></li>
<li><a href="{{.NodesURL}}#nodes" data-tile="nodes"><span class="badge {{if .Online}}online{{else}}held{{end}}">Nodes</span>
<strong>{{.Online}} online{{if gt (len .Nodes) .Online}}, {{sub (len .Nodes) .Online}} held{{end}}</strong><span class="mut small">May serve: {{.Serve.Chat}} chats, {{.Serve.Tools}} agents, {{.Serve.Science}} science</span></a></li>
<li><a href="{{.NodesURL}}#rules" data-tile="checks"><span class="badge {{if or .Holds .Flags}}paused{{else}}online{{end}}">Checks</span>
<strong>{{len .Holds}} held, {{len .Flags}} with a failed check</strong><span class="mut small">Answer checks in mode {{.CheckMode}}{{with .ModelCheck}} · model check {{.Mode}}{{end}}</span></a></li>
<li><a href="{{.GrowthURL}}" data-tile="growth"><span class="badge offline">Growth</span>
<strong>The funnel</strong><span class="mut small">From a visit to a node connecting, per day</span></a></li>
</ul></div>
{{template "attempts" .}}
<p class="small"><a href="{{.ScienceURL}}#queue">The queue, finished attempts and the task queue are on the Science tab.</a></p>
{{end}}
{{if gt (len .ProjectList) 1}}<p class="small">Projects: {{range .ProjectList}}<a href="/account/ops?{{if ne $.Tab "now"}}tab={{$.Tab}}&amp;{{end}}project={{.}}">{{.}}</a> {{end}}</p>{{end}}
</div>{{end}}
{{template "bottom" .}}
{{define "funnel-row"}}<tr data-funnel="{{.Day}}"><td data-label="Day">{{if eq .Day "total"}}<strong>total</strong>{{else}}{{.Day}}{{end}}</td><td data-label="Visitors" class="num">{{.Visitors}}</td><td data-label="Node pages" class="num">{{.NodeViews}}</td>
<td data-label="Install starts" class="num" data-installs>{{.Installs}}</td><td data-label="curl/wget" class="num">{{.Fetches}}</td>
{{if .HasGateway}}<td data-label="No account" class="num" data-anon>{{.Anon}}</td><td data-label="To an account" class="num" data-account>{{.AccountNodes}}{{if .OwnNodes}} <span class="mut small">({{.OwnNodes}} own)</span>{{end}}</td>
<td data-label="By link" class="num" data-links>{{.Links}}{{if .OwnLinks}} <span class="mut small">({{.OwnLinks}} own)</span>{{end}}</td><td data-label="No account linked" class="num" data-anon-linked>{{.AnonLinked}}</td>
<td data-label="First connect" class="num" data-first>{{.FirstConnect}}{{if .OwnFirst}} <span class="mut small">({{.OwnFirst}} own)</span>{{end}}</td>
{{else}}<td data-label="No account" class="num mut">–</td><td data-label="To an account" class="num mut">–</td><td data-label="By link" class="num mut">–</td><td data-label="No account linked" class="num mut">–</td><td data-label="First connect" class="num mut">–</td>{{end}}</tr>{{end}}
{{define "attempts"}}<div class="card" id="attempts"><h2>Attempts running</h2>
{{if .Running}}<div class="table-wrap"><table><tr><th>Attempt</th><th>State</th><th class="num">Steps</th><th class="num">Minutes</th><th class="num">Min/step</th><th class="num">Cache hit</th><th>Node</th><th class="num">Interr.</th><th>Last activity</th><th>ETA</th></tr>
{{range .Running}}<tr{{if .Warn}} class="warn"{{end}} data-attempt="{{.Attempt}}"><td data-label="Attempt"><code>{{.Attempt}}</code>{{if .TaskType}} <span class="mut small">{{.TaskType}}{{with .Size}} {{.}}{{end}}</span>{{end}}{{if .Round}} <span class="mut small">follow-up {{.Round}}</span>{{end}}</td>
<td data-label="State"><span class="badge {{badge .State}}">{{.State}}</span></td>
<td data-label="Steps" class="num">{{.Steps}}{{if .StepCap}} of {{.StepCap}}{{end}}</td>
<td data-label="Minutes" class="num">{{.Used}}</td><td data-label="Min/step" class="num">{{.PerStep}}</td><td data-label="Cache hit" class="num">{{.Hit}}</td>
<td data-label="Node">{{if .Node}}<code>{{.Node}}</code>{{else}}<span class="mut">–</span>{{end}}</td><td data-label="Interruptions" class="num">{{.Interruptions}}</td>
<td data-label="Last activity">{{.LastAgo}}</td><td data-label="ETA">{{.ETA}}</td></tr>{{end}}</table></div>
{{else}}<p class="mut">Nothing is running.</p>{{end}}</div>{{end}}
{{define "replay"}}`+opsReplayTmpl+`{{end}}
{{define "capacity"}}`+capprobe.CardTemplate+`{{end}}
{{define "rules"}}`+opsRulesTmpl+`{{end}}`)
