// The card "Checks and rules" on the operations page, and `aisathome-gateway accounts rules`: every
// answer check (verify.go) and the model check (modelcheck.go) with its mode and its limits as the
// gateway loaded them, what it flagged over a window (7 days on the page), and what it would catch.
// For the speed rule, a what-if at other rates (150, 200 and 250 tok/s unless asked otherwise) and the
// rate the answers needed at the current burst, to judge the headroom before enforcing it. For the
// model check, its coverage: the nodes checked and never checked in the window. It shows and changes
// nothing: no mode, limit or credit.
//
// The numbers come from the usage records (internal/rulestats sums them): the page's window is filled
// from the usage log when the gateway starts and from each answer after (relay.commit), the command
// reads the log. The speed what-if needs an answer's output tokens before the max_tokens cap and its
// time: the record has the time (usage.duration_ms) and the counted tokens (tokens.completion), which
// are capped at max_tokens+1; signals.tps is the uncapped count over the same time, so an answer cut
// at the cap is taken from it. No field was added for it.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/rulestats"
	"github.com/aisathome/aisathome/node/modelcheck"
	"github.com/aisathome/aisathome/protocol"
)

const (
	// RulesDays is the page's window.
	RulesDays = 7
	// maxRulesRates bounds the what-if rates asked for.
	maxRulesRates = 8
)

// DefaultRulesRates are the speed what-if's rates (tok/s) unless asked otherwise.
var DefaultRulesRates = []float64{150, 200, 250}

// ParseRulesRates reads "150,200,250": at most maxRulesRates rates, each above 0 tok/s.
func ParseRulesRates(s string) ([]float64, error) {
	var out []float64
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		v, err := strconv.ParseFloat(f, 64)
		if err != nil || v <= 0 || math.IsInf(v, 0) || math.IsNaN(v) || v > 1e6 {
			return nil, fmt.Errorf("rates: %q is not a rate in tok/s above 0", f)
		}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil, errors.New("rates: none given (e.g. 150,200,250)")
	}
	if len(out) > maxRulesRates {
		return nil, fmt.Errorf("rates: at most %d", maxRulesRates)
	}
	return out, nil
}

// rulesSpan is how long the page's window keeps answers.
const rulesSpan = RulesDays * 24 * time.Hour

// rulesAnswer is rec as the checks saw it, or false if the checks do not run on it (it could not
// earn credit, or nothing was counted).
func rulesAnswer(rec *usageRecord) (rulestats.Answer, bool) {
	if rec.Node == "" || rec.Tokens == nil || !credited(rec.Outcome) || rec.ReplayOf != "" {
		return rulestats.Answer{}, false
	}
	out, dur := rec.Tokens.Completion, rec.Usage.DurationMs
	if rec.facts.out > 0 { // a live answer: the check's own count
		out = rec.facts.out
	} else if sg := rec.Signals; sg != nil && sg.TPS > 0 && dur > 0 {
		// From the usage log: tokens.completion is capped at max_tokens+1, and tps is the check's own
		// count over the time, to a tenth of a token a second. Above the capped count, the least count
		// that rounds to tps, so that the what-if never fails an answer the check passed.
		if low := int(math.Ceil((sg.TPS-0.05)*float64(dur)/1000 - 1e-9)); low > out {
			out = low
		}
	}
	// The reasoning-budget rule runs on an answer with thinking on that the gateway counted: a live
	// answer says so (its reasoning count, 0 or more); the usage log keeps only a count above 0, so an
	// answer from it that thought nothing at all is not counted as checked.
	reasoned := rec.Signals != nil && rec.Signals.Reasoning > 0
	if rec.facts.out > 0 {
		reasoned = rec.facts.reasoning >= 0 && rec.Counted == "gateway"
	}
	return rulestats.Answer{Time: rec.Time, Node: rec.Node, Account: rulesAccount(rec.Node, rec.Operator), Out: out, DurMs: dur,
		Checks: rec.Checks, Reasoned: reasoned, Counted: rec.Counted == "gateway"}, true
}

// rulesAccount is the account behind node's answers, by the kind of node its id says: an account's
// node ("n-") or a pilot ("p-", whose account may be one a connector made for an unlinked user) has
// one, named by its operator pseudonym; a node without an account ("a-") and a node on a config token
// (any other id) have none, whatever their operator label.
func rulesAccount(node, operator string) string {
	if protocol.AnonNodeID(node) || !(validNodeID(node) || validPilotID(node)) {
		return ""
	}
	return operator
}

// rulesAdd counts a usage record in the page's window w.
func rulesAdd(w *rulestats.Window, rec *usageRecord) {
	if a, ok := rulesAnswer(rec); ok {
		w.Add(a)
	}
}

// RuleRow is one answer check on the card.
type RuleRow struct {
	Name, Description, Catches string
	Mode                       string // off, observe or enforce
	Note                       string // why it does not run, when it does not
	Limits                     string
	// Checked are the answers it runs on under the current config (0 when it does not run): the
	// usage record keeps no mode, so the window's answers count as checked by the config in force.
	// CheckedNote says what Checked counts when the record cannot tell exactly; Unknown, that it
	// cannot tell at all (shown as "–").
	Checked     int
	CheckedNote string
	Unknown     bool
	// Flagged are the answers that fail it at the current limits: for speed, computed again from
	// each answer's tokens and time; for the others, as recorded (their limits are each request's).
	Flagged rulestats.Count
	// Recorded (speed only) are the answers recorded as failing it when checked, at the limits then.
	Recorded *rulestats.Count
}

// RecordedNote says how many answers were recorded as failing when checked, if not as many as fail
// at the current limits (the limits were others then, or the mode was off).
func (r RuleRow) RecordedNote() string {
	if r.Recorded == nil || r.Recorded.Answers == r.Flagged.Answers {
		return ""
	}
	return fmt.Sprintf("recorded when checked: %d", r.Recorded.Answers)
}

// ModelRule is the model check on the card.
type ModelRule struct {
	Name, Description, Catches string
	Mode, Note, Limits         string
	Coverage                   *rulestats.Coverage // nil: the check is off
}

// RulesCard is the card "Checks and rules" (and `accounts rules`).
type RulesCard struct {
	Days       int
	Since      time.Time
	Rules      []RuleRow
	Model      ModelRule
	Report     rulestats.Report // the speed rule's what-if, the needed rates and the window's totals
	SpeedRate  float64
	SpeedBurst int
	Skipped    int // usage log lines that are not a record (`accounts rules` only)
}

// InBurst is the share of the answers inside the burst, as "n of all (p%)".
func (c *RulesCard) InBurst() string {
	r := c.Report
	if r.Checked == 0 {
		return "0 of 0"
	}
	return fmt.Sprintf("%d of %d (%.1f%%)", r.InBurst, r.Checked, 100*float64(r.InBurst)/float64(r.Checked))
}

// MaxNeeded and P99Needed are the rates the answers needed, in tok/s.
func (c *RulesCard) MaxNeeded() string { return rateText(c.Report.MaxNeeded) }
func (c *RulesCard) P99Needed() string { return rateText(c.Report.P99Needed) }

func rateText(v float64) string {
	if math.IsInf(v, 1) {
		return "any (an answer outside the burst without a time)"
	}
	return fmt.Sprintf("%.1f tok/s", v)
}

// SinceText is the window's start.
func (c *RulesCard) SinceText() string { return c.Since.UTC().Format("2006-01-02 15:04") + " UTC" }

// NotChecked is the model check's nodes not checked in the window, the first ten named.
func (c *RulesCard) NotChecked() string {
	cv := c.Model.Coverage
	if cv == nil || len(cv.NotChecked) == 0 {
		return ""
	}
	n := cv.NotChecked
	more := ""
	if len(n) > 10 {
		n, more = n[:10], fmt.Sprintf(" and %d more", len(cv.NotChecked)-10)
	}
	return strings.Join(n, ", ") + more
}

// rulesInput is what the card is built from besides the answers.
type rulesInput struct {
	verify      VerifyConfig     // with its defaults
	tokenizer   bool             // the gateway counts tokens itself
	mc          *ModelCheckState // nil: the model check is off
	withholding bool             // the model check holds failing nodes now
	online      []string
}

// rulesCard builds the card from w over days back from now, with the speed what-if at rates.
func rulesCard(in rulesInput, w *rulestats.Window, days int, rates []float64, now time.Time) *RulesCard {
	v := in.verify
	since := rulestats.Since(now, days)
	rep := w.Report(since, rates, v.SpeedRate)
	c := &RulesCard{Days: days, Since: since, Report: rep, SpeedRate: v.SpeedRate, SpeedBurst: v.SpeedBurst}
	speed := RuleRow{Name: checkSpeed, Mode: v.Mode, Checked: rep.Checked,
		Description: "More output tokens than the burst plus the rate times the answer's time, as the gateway timed it (from sending the request to the node to the answer's end).",
		Catches:     "A node that pads its answers without running the model, or relays them from something faster than any GPU writes.",
		Limits:      fmt.Sprintf("%g tok/s after a burst of %d tokens", v.SpeedRate, v.SpeedBurst)}
	for _, wi := range rep.WhatIf {
		if wi.Current {
			speed.Flagged = wi.Count
		}
	}
	rec := rep.Flagged[checkSpeed]
	speed.Recorded = &rec
	nodeBudget := fmt.Sprintf("%d tokens", v.NodeReasoningBudget)
	if v.NodeReasoningBudget < 0 {
		nodeBudget = "none (only budgets a request sets)"
	}
	reasoning := RuleRow{Name: checkReasoning, Mode: v.Mode, Checked: rep.Reasoned, Flagged: rep.Flagged[checkReasoning],
		CheckedNote: "answers with reasoning counted (thinking on); the record keeps no budget",
		Description: "More reasoning than the budget in force: the request's thinking budget, else the nodes' default; llama-server stops thinking there itself.",
		Catches:     "A modified node that thinks past its budget to earn more tokens.",
		Limits:      "budget + forced message + 32 tokens + 2%; nodes' default budget " + nodeBudget}
	maxTok := RuleRow{Name: checkMaxTokens, Mode: v.Mode, Checked: rep.Counted, Flagged: rep.Flagged[checkMaxTokens],
		CheckedNote: "answers the gateway counted itself (a node's count is clamped to max_tokens)",
		Description: "More output than the request's max_tokens; llama-server never goes past it, and output past it earns nothing.",
		Catches:     "A modified engine that writes past max_tokens.",
		Limits:      "max_tokens + 32 tokens + 2%"}
	if !in.tokenizer {
		for _, r := range []*RuleRow{&reasoning, &maxTok} {
			r.Note = "does not run: it needs the gateway's own token counts (tokenizer_file)"
		}
	}
	if v.Mode == VerifyOff {
		for _, r := range []*RuleRow{&speed, &reasoning, &maxTok} {
			r.Note = "verify.mode is off: no answer is checked"
		}
	}
	if v.NodeReasoningBudget < 0 { // only requests that set a budget are checked, and the record does not say which
		reasoning.Checked, reasoning.Unknown = 0, true
		reasoning.CheckedNote = "not known: the record does not say which requests set a budget"
	}
	for _, r := range []*RuleRow{&speed, &reasoning, &maxTok} {
		if r.Note != "" {
			r.Checked, r.Unknown, r.CheckedNote = 0, true, ""
		}
	}
	c.Rules = []RuleRow{speed, reasoning, maxTok}

	c.Model = ModelRule{Name: "model check", Mode: "off",
		Description: "Secret probe prompts at random times; each answer's top-20 logprobs are compared with a reference recorded on our own card (KL divergence and confident flips).",
		Catches:     "A wrong model file, another model, or a proxy without logprobs; not a node modified to route recognised probes to the real model."}
	if st := in.mc; st != nil {
		th := st.Thresholds
		c.Model.Limits = fmt.Sprintf("KL %.4f per check of %d prompts; a node fails at 2 failed checks or > %d confident flips (%g nats) of its last %d",
			th.MaxCheckKL, th.GroupSize, th.MaxFlips, th.Margin, mcWindow)
		switch {
		case in.withholding:
			c.Model.Mode = "enforce (withhold on: a failing node is held)"
		case st.Withhold && st.ObservingSince.IsZero():
			c.Model.Mode = fmt.Sprintf("observe (withhold on, in effect after %d days of observing; no recent results saved)", int(mcObserveFirst.Hours()/24))
		case st.Withhold:
			c.Model.Mode = "observe (withhold on, in effect from " + st.ObservingSince.Add(mcObserveFirst).UTC().Format("2006-01-02 15:04") + " UTC)"
		default:
			c.Model.Mode = "observe (withhold off)"
		}
		c.Model.Note = "nodes without an account are held on a failed check whatever the switch (their admission)"
		var nodes []rulestats.ModelNode
		for _, s := range st.Nodes {
			m := rulestats.ModelNode{Node: s.Node, LastSeen: s.LastSeen, Dropped: s.Dropped}
			for _, k := range s.Checks {
				m.Checks = append(m.Checks, rulestats.ModelCheck{At: k.At, Verdict: k.Verdict})
			}
			nodes = append(nodes, m)
			for p, at := range s.Pilots { // a host's record: each of its pilots is checked as the host is
				if p != s.Node {
					nodes = append(nodes, rulestats.ModelNode{Node: p, LastSeen: at, Checks: m.Checks, Shared: true})
				}
			}
		}
		cv := rulestats.ModelCoverage(&rep, nodes, in.online, since)
		c.Model.Coverage = &cv
	}
	return c
}

// opsRulesCard builds the page's card from the window w, with the checks' config v, whether the
// gateway counts tokens itself, the model check (nil: off) and the nodes online, and the speed
// what-if at rates (nil: the default ones).
func opsRulesCard(w *rulestats.Window, v VerifyConfig, tokenizer bool, mc *modelChecker, nodes []opsNode, rates []float64, now time.Time) *RulesCard {
	if rates == nil {
		rates = DefaultRulesRates
	}
	in := rulesInput{verify: v, tokenizer: tokenizer}
	if in.verify.SpeedRate == 0 { // a gateway made without New (tests)
		in.verify, _ = in.verify.withDefaults()
	}
	for _, n := range nodes {
		in.online = append(in.online, n.ID)
	}
	if mc != nil {
		st := mc.snapshot()
		in.mc, in.withholding = &st, mc.withholding()
	}
	return rulesCard(in, w, RulesDays, rates, now)
}

// ReadRules builds the card from the usage log r over days back from now, with the limits of cfg
// and the model check's results mc (nil: none saved; with the check on in cfg, its coverage is then
// empty), for `accounts rules`.
func ReadRules(cfg *Config, r io.Reader, mc *ModelCheckState, days int, rates []float64, now time.Time) (*RulesCard, error) {
	v, err := cfg.Verify.withDefaults()
	if err != nil {
		return nil, err
	}
	since := rulestats.Since(now, days)
	w := rulestats.NewWindow(v.SpeedBurst, now.Sub(since)+time.Hour)
	// Line by line as the gateway's replay reads the log (stats.go): a line longer than maxUsageLine,
	// or one that is not a record, is skipped and counted, and the rest is read.
	rd := bufio.NewReaderSize(r, 64<<10)
	var line []byte
	skipped, long := 0, false
	for {
		part, err := rd.ReadSlice('\n')
		if !long && len(line)+len(part) <= maxUsageLine {
			line = append(line, part...)
		} else {
			long, line = true, line[:0]
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue // the line goes on
		}
		var rec usageRecord
		switch {
		case long:
			skipped++
		case len(bytes.TrimSpace(line)) == 0:
		case json.Unmarshal(line, &rec) != nil:
			skipped++
		case !rec.Time.Before(since):
			if a, ok := rulesAnswer(&rec); ok {
				w.Add(a)
			}
		}
		line, long = line[:0], false
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	in := rulesInput{verify: v, tokenizer: cfg.TokenizerFile != ""}
	if m := cfg.ModelCheck; m != nil && m.Enabled {
		st := ModelCheckState{Thresholds: modelcheck.DefaultThresholds}
		if mc != nil {
			st = *mc
		}
		// A gateway that finds its results older than mcGap starts observing again.
		fresh := mc != nil && !mc.ObservingSince.IsZero() && now.Sub(mc.LastSaved) <= mcGap
		if !fresh {
			st.ObservingSince = time.Time{}
		}
		st.Withhold = m.Withhold
		in.mc = &st
		in.withholding = m.Withhold && fresh && !now.Before(st.ObservingSince.Add(mcObserveFirst))
	}
	c := rulesCard(in, w, days, rates, now)
	c.Skipped = skipped
	return c, nil
}

// opsRulesTmpl is the card.
const opsRulesTmpl = `{{with .Rules}}<div class="card" id="rules"><h2>Checks and rules</h2>
<p class="mut small">Every answer check and the model check: its mode and limits as this gateway loaded them, and what it flagged over the last {{.Days}} days (since {{.SinceText}}), of the answers that could earn credit. Observe records, logs and counts a failed answer and changes no credit; enforce also voids its credit (the model check: holds the node). This card changes nothing. <code>aisathome-gateway accounts rules [days] [-rates 150,200,250]</code> prints the same; <code>?rates=</code> on this page sets the what-if's rates.</p>
<div class="table-wrap"><table><tr><th>Rule</th><th>Mode</th><th>Limits</th><th class="num">Answers</th><th class="num">Flagged</th><th class="num">Nodes</th><th class="num">Accounts</th></tr>
{{range .Rules}}<tr data-rule="{{.Name}}"{{if .Flagged.Answers}} class="warn"{{end}}><td data-label="Rule"><strong>{{.Name}}</strong><br><span class="small">{{.Description}}</span><br><span class="mut small">Catches: {{.Catches}}</span></td>
<td data-label="Mode"><span data-mode>{{.Mode}}</span>{{with .Note}}<br><span class="mut small" data-note>{{.}}</span>{{end}}</td><td data-label="Limits" data-limits>{{.Limits}}</td>
<td data-label="Answers" class="num" data-checked>{{if .Unknown}}–{{else}}{{.Checked}}{{end}}{{with .CheckedNote}}<br><span class="mut small">{{.}}</span>{{end}}</td><td data-label="Flagged" class="num" data-flagged>{{.Flagged.Answers}}{{with .RecordedNote}}<br><span class="mut small" data-recorded>{{.}}</span>{{end}}</td>
<td data-label="Nodes" class="num">{{.Flagged.Nodes}}</td><td data-label="Accounts" class="num">{{.Flagged.Accounts}}</td></tr>{{end}}
{{with .Model}}<tr data-rule="model-check"><td data-label="Rule"><strong>{{.Name}}</strong><br><span class="small">{{.Description}}</span><br><span class="mut small">Catches: {{.Catches}}</span></td>
<td data-label="Mode"><span data-mode>{{.Mode}}</span>{{with .Note}}<br><span class="mut small" data-note>{{.}}</span>{{end}}</td><td data-label="Limits" data-limits>{{if .Limits}}{{.Limits}}{{else}}<span class="mut">–</span>{{end}}</td>
{{with .Coverage}}<td data-label="Nodes checked" class="num">{{.Checked}} of {{.Nodes}} nodes</td><td data-label="Failed checks" class="num" data-flagged>{{.Failed}}</td><td colspan="2" class="mut small">see coverage below</td>{{else}}<td colspan="4" class="mut">off</td>{{end}}</tr>{{end}}</table></div>
<h3>Speed: what if</h3>
{{if .Report.Checked}}<p class="small" id="rules-speed">At the burst of <strong>{{.SpeedBurst}}</strong> tokens, <span data-in-burst>{{.InBurst}}</span> answers fit inside it and can never fail. The highest rate an answer needed: <strong data-max-needed>{{.MaxNeeded}}</strong>, 99th percentile <span data-p99-needed>{{.P99Needed}}</span>.{{if .Report.Approx}} <span class="mut">(lower bounds: an hour had more answers than are kept)</span>{{end}}</p>
<div class="table-wrap"><table><tr><th class="num">Rate</th><th class="num">Answers that would fail</th><th class="num">Nodes</th><th class="num">Accounts</th></tr>
{{range .Report.WhatIf}}<tr data-whatif="{{.Rate}}"{{if .Answers}} class="warn"{{end}}><td data-label="Rate" class="num">{{.Rate}} tok/s{{if .Current}} <span class="badge paused">current</span>{{end}}</td><td data-label="Answers" class="num" data-fail>{{.Answers}}</td><td data-label="Nodes" class="num">{{.Nodes}}</td><td data-label="Accounts" class="num">{{.Accounts}}</td></tr>{{end}}</table></div>
{{else}}<p class="mut" id="rules-speed">No answers in the window.</p>{{end}}
{{with .Model.Coverage}}<h3>Model check coverage</h3>
<p class="small" id="rules-coverage">Nodes checked in the window: <strong data-checked>{{.Checked}} of {{.Nodes}}</strong> (those that answered, were seen by the check, or are online){{with $.Rules.NotChecked}}; never checked: <span data-not-checked>{{.}}</span>{{end}}. Checks in the window: <span data-checks>{{.Passed}} passed, {{.Failed}} failed{{if .Errors}}, {{.Errors}} could not be judged{{end}}</span>. Probe prompts never answered (all time, of these nodes): <strong data-unanswered>{{.Unanswered}}</strong>; a pilot that leaves or is preempted leaves its probes unanswered.</p>{{end}}
</div>{{end}}`
