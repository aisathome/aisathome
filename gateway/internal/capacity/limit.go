// Package capacity names what limits science now: GET /v1/stats/pressure "now".limit, the one term of the
// chain from an open task to a busy GPU that binds at this moment, with the counts behind it.
//
// From a queued task to a busy GPU slot the chain is: the runner pool (its workers claim tasks), each
// runner's slot gate (a worker claims only while the project's leased model tasks leave a GPU slot), the
// pilots' demand (it asks a connector for pilots for the sessions the slots online do not cover), the
// connector's caps (max_pilots, the spend cap, mint_per_hour), and the machines that take a pilot. Any of
// them can bind alone, and while one does, every other number can look healthy: the slots online are
// busy, so their utilisation is high. Limit names the one that binds, in this order (the first that
// holds):
//
//	queue_empty           no science task is open
//	none                  no task is queued: every open one is leased
//	                      -- tasks are queued, and no runner worker waits at its slot gate:
//	workers_idle          some workers claimed lately and got no task (their kinds or lanes do not match
//	                      the queued tasks, or they stopped within the last few minutes)
//	runners               every worker holds a task: more runner workers are needed (the pool is at its
//	                      cap or still starting; the autoscaler's log says which)
//	                      -- tasks are queued, and runner workers wait at their slot gate for a GPU slot:
//	unknown               the pilot records could not be read
//	pilots_private        a project whose agents may use pilots keeps its queue private, so the pilots'
//	                      numbers are not public and the limit beyond the slot gate is not named
//	no_connector          no connector can bring pilots
//	connector_not_asking  no connector asked for its demand lately (its bridge is down)
//	no_pilot_fits         the waiting workers' projects may not use pilots (agent_ok), or the slots online
//	                      do not cover the waiting sessions and no pilot may serve them (the project's
//	                      rules, or no tier has the context it asks of a node)
//	spend                 the spend cap cuts the science pilots needed
//	max_pilots            max_pilots cuts them, or leaves no room for the pilots still to offer
//	no_eligible_hosts     pilots waited unsent for the stale time, and the connector reports that none of
//	                      the machines that asked it for work lately and run none of its pilots fits one
//	                      (Hosts: by memory, driver, platform, app versions)
//	unsent_not_taken:<tier>  pilots of that tier ("unsent_not_taken" without tiers) waited unsent for the
//	                      stale time: no machine that can take one asks for work (or, with Hosts, some that
//	                      fit do and get none: the scheduler's other rules)
//	mint_rate             pilots are still to offer and mint_per_hour has none left this hour
//	pilots_coming         pilots are wanted, offered (unsent) or taken and starting: wait for them
//	workers_at_gate_no_pilot_wanted  none of the above: the demand counts the slots online (times
//	                      sessions_per_slot) and its pilots as enough for the workers, who still wait. The
//	                      runners admit fewer sessions per slot than sessions_per_slot says.
//
// Aggregates only: never a node, host, user, project or runner.
//
// SPDX-License-Identifier: Apache-2.0
package capacity

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The limits (the package comment).
const (
	QueueEmpty         = "queue_empty"
	None               = "none"
	WorkersIdle        = "workers_idle"
	Runners            = "runners"
	Unknown            = "unknown"
	PilotsPrivate      = "pilots_private"
	NoConnector        = "no_connector"
	ConnectorNotAsking = "connector_not_asking"
	NoPilotFits        = "no_pilot_fits"
	Spend              = "spend"
	MaxPilots          = "max_pilots"
	UnsentNotTaken     = "unsent_not_taken" // ":<tier>" with tiers
	MintRate           = "mint_rate"
	PilotsComing       = "pilots_coming"
	NoEligibleHosts    = "no_eligible_hosts"
	GateNoPilotWanted  = "workers_at_gate_no_pilot_wanted"
)

// Now is what Limit reads: the open tasks and runner workers of the projects counted, and the pilots.
type Now struct {
	Queued, Leased int
	Workers        int // runner workers active lately
	Waiting        int // of them, waiting at their slot gate and holding no lease
	WaitingNoPilot int // of those, of projects whose agents may not use pilots (agent_ok)
	Idle           int // of them, of projects with tasks queued: claimed lately and got nothing
	Runners        int // runners reporting
	Pilots         *Pilots
	// LiveFor: a connector that has not asked for its demand this long is not asking; Stale: a pilot
	// unsent this long is not taken. Only in the reasons' words.
	LiveFor, Stale time.Duration
}

// Pilots is the demand of the connectors that ask for it lately, summed (Add): one that does not ask
// brings no pilot. Each connector is asked for the whole need, so with two the sums are what they would
// create together.
type Pilots struct {
	Connectors      int `json:"connectors"`        // configured
	Asking          int `json:"connectors_asking"` // asked for their demand lately: those added
	SessionsPerSlot int `json:"sessions_per_slot"` // the largest of the connectors' (configured)
	// The sessions per slot measured (Measured) and used (by each connector's mode; the largest), the
	// mode ("measured" if any connector's is), and the science pilots each mode would need.
	Mode                    string  `json:"sessions_per_slot_mode,omitempty"`
	SessionsPerSlotMeasured float64 `json:"sessions_per_slot_measured"`
	SessionsPerSlotUsed     float64 `json:"sessions_per_slot_used"`
	NeededConfigured        int     `json:"needed_configured"`
	NeededMeasured          int     `json:"needed_measured"`
	SlotsOnline             int     `json:"slots_online"` // science slots online, the connector's own pilots left out (the largest)
	Sessions                int     `json:"sessions"`     // min(open tasks, runner workers) per project (the largest)
	Uncovered               int     `json:"sessions_uncovered"`
	Needed                  int     `json:"needed"` // science pilots the uncovered sessions need, before the caps
	Target                  int     `json:"target"`
	Outstanding             int     `json:"outstanding"` // science pilots not ended, unconnected ones left out
	Unsent                  int     `json:"unsent"`
	UnsentStale             int     `json:"unsent_stale"` // of those, unsent for the stale time or longer
	Bound                   int     `json:"bound"`        // taken by a machine, not connected yet
	Unconnected             int     `json:"unconnected"`
	Open                    int     `json:"open"` // every pilot not ended, chat pilots and unconnected ones too: what max_pilots counts
	Wanted                  int     `json:"pilots_wanted"`
	Unmet                   int     `json:"unmet"` // needed beyond what is offered, wanted or taken: left by max_pilots, the mint or unsent_buffer
	MaxPilots               int     `json:"max_pilots"`
	MintLeft                int     `json:"mint_left"`
	CappedBy                string  `json:"capped_by,omitempty"`
	// Hosts: the machines that asked the connectors for work lately, as they report them; nil without a
	// fresh report.
	Hosts *Hosts `json:"hosts,omitempty"`
	// Tiers: per pilot tier, of connectors with tiers; order lists them as first added (smallest first).
	Tiers         map[string]*Tier `json:"tiers,omitempty"`
	order         []string
	untieredStale int  // UnsentStale of the connectors without tiers
	ReadErr       bool `json:"-"` // a connector's records could not be read
	Private       bool `json:"-"` // not counted: a project that may use pilots keeps its queue private
}

// Tier is one pilot tier's part (Name "" for a connector without tiers).
type Tier struct {
	Name        string `json:"-"`
	Target      int    `json:"target"`
	Wanted      int    `json:"pilots_wanted"`
	Outstanding int    `json:"outstanding"`
	Unsent      int    `json:"unsent"`
	UnsentStale int    `json:"unsent_stale"`
	Bound       int    `json:"bound"`
	Unconnected int    `json:"unconnected"`
}

// Hosts are the machines that asked a connector for work lately (protocol.HostReport): those running one
// of its pilots, those idle that could run one, and the others by reason.
type Hosts struct {
	Asked        int            `json:"asked"`
	Busy         int            `json:"busy"`
	EligibleIdle int            `json:"eligible_idle"`
	Ineligible   map[string]int `json:"ineligible"`
}

// Connector is one connector's demand, as Add takes it.
type Connector struct {
	Mode                                                          string
	SessionsPerSlotMeasured, SessionsPerSlotUsed                  float64
	NeededConfigured, NeededMeasured                              int
	SessionsPerSlot, SlotsOnline, Sessions, Uncovered, Needed     int
	Target, Wanted, Unmet, MaxPilots, MintLeft, Open, Unconnected int
	CappedBy                                                      string
	Tiers                                                         []Tier // smallest first; one, Name "", without tiers
	Hosts                                                         *Hosts // its last report, if fresh
}

// Add adds the demand of connector c, which asks for it, to p.
func (p *Pilots) Add(c Connector) {
	p.Asking++
	p.SessionsPerSlot = max(p.SessionsPerSlot, c.SessionsPerSlot)
	p.SessionsPerSlotMeasured = max(p.SessionsPerSlotMeasured, c.SessionsPerSlotMeasured)
	p.SessionsPerSlotUsed = max(p.SessionsPerSlotUsed, c.SessionsPerSlotUsed)
	if p.Mode == "" || c.Mode == ModeMeasured {
		p.Mode = c.Mode
	}
	p.NeededConfigured += c.NeededConfigured
	p.NeededMeasured += c.NeededMeasured
	p.SlotsOnline = max(p.SlotsOnline, c.SlotsOnline)
	p.Sessions = max(p.Sessions, c.Sessions) // the same sessions, whichever connector counts them
	p.Uncovered += c.Uncovered
	p.Needed += c.Needed
	p.Target += c.Target
	p.Wanted += c.Wanted
	p.Unmet += c.Unmet
	p.MaxPilots += c.MaxPilots
	p.MintLeft += c.MintLeft
	p.Open += c.Open
	p.Unconnected += c.Unconnected
	if p.CappedBy == "" {
		p.CappedBy = c.CappedBy
	}
	if h := c.Hosts; h != nil {
		if p.Hosts == nil {
			p.Hosts = &Hosts{Ineligible: map[string]int{}}
		}
		p.Hosts.Asked += h.Asked
		p.Hosts.Busy += h.Busy
		p.Hosts.EligibleIdle += h.EligibleIdle
		for k, n := range h.Ineligible {
			p.Hosts.Ineligible[k] += n
		}
	}
	for _, t := range c.Tiers {
		p.Outstanding += t.Outstanding
		p.Unsent += t.Unsent
		p.UnsentStale += t.UnsentStale
		p.Bound += t.Bound
		if t.Name == "" {
			p.untieredStale += t.UnsentStale
			continue
		}
		if p.Tiers == nil {
			p.Tiers = map[string]*Tier{}
		}
		pt := p.Tiers[t.Name]
		if pt == nil {
			pt = &Tier{Name: t.Name}
			p.Tiers[t.Name] = pt
			p.order = append(p.order, t.Name)
		}
		pt.Target += t.Target
		pt.Wanted += t.Wanted
		pt.Outstanding += t.Outstanding
		pt.Unsent += t.Unsent
		pt.UnsentStale += t.UnsentStale
		pt.Bound += t.Bound
		pt.Unconnected += t.Unconnected
	}
}

// staleTier is the first tier (as added, smallest first) with pilots unsent for the stale time or longer,
// and how many; "" for those of connectors without tiers.
func (p *Pilots) staleTier() (string, int) {
	for _, name := range p.order {
		if n := p.Tiers[name].UnsentStale; n > 0 {
			return name, n
		}
	}
	return "", p.untieredStale
}

// Limit is the limit that binds in n and a one-line reason (the package comment).
func Limit(n Now) (limit, reason string) {
	q, w, p := n.Queued, n.Waiting, n.Pilots
	switch {
	case n.Queued+n.Leased == 0:
		return QueueEmpty, "no science task is open"
	case q == 0:
		return None, fmt.Sprintf("no task waits: all %d open tasks are leased to runner workers", n.Leased)
	case w == 0 && n.Idle > 0:
		return WorkersIdle, fmt.Sprintf("%d tasks queued while %d of %d runner workers claimed lately and got none "+
			"(their kinds or lanes do not match the queued tasks, or they stopped)", q, n.Idle, n.Workers)
	case w == 0:
		return Runners, fmt.Sprintf("%d tasks queued and all %d runner workers hold a task (%d runners reporting): "+
			"more runner workers are needed", q, n.Workers, n.Runners)
	}
	waits := fmt.Sprintf("%d tasks queued, %d runner workers wait at their slot gate for a GPU slot", q, w)
	switch {
	case w == n.WaitingNoPilot:
		return NoPilotFits, waits + "; their projects' agents may not use pilots"
	case p != nil && p.Private:
		return PilotsPrivate, waits + "; the pilots' numbers are not public while a project that may use them keeps its queue private"
	case p != nil && p.ReadErr:
		return Unknown, waits + "; the pilot records could not be read"
	case p == nil || p.Connectors == 0:
		return NoConnector, waits + "; no connector can bring pilots"
	case p.Asking == 0:
		return ConnectorNotAsking, waits + fmt.Sprintf("; no connector asked for its demand in the last %s", words(n.LiveFor))
	}
	switch {
	case p.Needed == 0 && p.Uncovered > 0:
		return NoPilotFits, waits + fmt.Sprintf("; the slots online leave %d sessions uncovered, and no pilot may serve them "+
			"(the project's rules, or no tier has the context it asks)", p.Uncovered)
	case p.Target < p.Needed && p.CappedBy == Spend:
		return Spend, waits + fmt.Sprintf("; the spend cap cuts the %d science pilots needed to %d", p.Needed, p.Target)
	case p.Open+p.Wanted < p.MaxPilots && staleOffer(p):
		// the cap may cut the target, but places under it are free and an offer waits untaken: the machines bind,
		// not max_pilots (the stale tier below names it)
		break
	case p.Target < p.Needed || (p.Unmet > 0 && p.Open+p.Wanted >= p.MaxPilots):
		return MaxPilots, waits + fmt.Sprintf("; max_pilots %d: %d science pilots needed, %d pilots open (%d unconnected)",
			p.MaxPilots, p.Needed, p.Open, p.Unconnected)
	}
	if tier, k := p.staleTier(); k > 0 {
		l, what := UnsentNotTaken, "pilots"
		if tier != "" {
			l, what = l+":"+tier, tier+" pilots"
		}
		unsent := fmt.Sprintf("; %d %s unsent for %s or more", k, what, words(n.Stale))
		switch h := p.Hosts; {
		case h != nil && h.EligibleIdle == 0:
			return NoEligibleHosts, waits + unsent + fmt.Sprintf(": of %d machines that asked for work lately, %d run a pilot and "+
				"none of the others fits one (%s)", h.Asked, h.Busy, reasons(h.Ineligible))
		case h != nil:
			return l, waits + unsent + fmt.Sprintf(" while %d idle machines that fit asked for work lately and got none", h.EligibleIdle)
		}
		return l, waits + unsent + ": no machine that can take one asks for work"
	}
	switch {
	case p.Unmet > 0 && p.MintLeft <= p.Wanted:
		return MintRate, waits + fmt.Sprintf("; %d pilots still to offer and mint_per_hour has none left this hour", p.Unmet)
	case p.Wanted > 0 || p.Unsent > 0 || p.Bound > 0:
		return PilotsComing, waits + fmt.Sprintf("; pilots on their way: %d wanted, %d offered and not taken yet, %d taken and starting",
			p.Wanted, p.Unsent, p.Bound)
	}
	return GateNoPilotWanted, waits + fmt.Sprintf("; the demand counts %d slots online at %s sessions per slot and %d pilots as "+
		"enough for %d sessions, so it asks for none: the runners admit fewer sessions per slot than that",
		p.SlotsOnline, num(p.used()), p.Outstanding, p.Sessions)
}

// staleOffer reports whether some tier has a pilot unsent for the stale time or longer.
func staleOffer(p *Pilots) bool {
	_, k := p.staleTier()
	return k > 0
}

// words is d in minutes ("10 min"), or as Go writes it below a minute.
func words(d time.Duration) string {
	if d >= time.Minute {
		return fmt.Sprintf("%d min", int(d/time.Minute))
	}
	return d.String()
}

// used is the sessions per slot the demand counted by: SessionsPerSlotUsed, or (from a Connector without
// it) SessionsPerSlot.
func (p *Pilots) used() float64 {
	if p.SessionsPerSlotUsed > 0 {
		return p.SessionsPerSlotUsed
	}
	return float64(p.SessionsPerSlot)
}

// num is v with at most two decimals ("2", "1.14").
func num(v float64) string { return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64) }

// reasons is m in words, largest first: "gpu_memory 3, platform 2"; "none" when empty.
func reasons(m map[string]int) string {
	keys := slices.Collect(maps.Keys(m))
	slices.SortFunc(keys, func(a, b string) int {
		if m[a] != m[b] {
			return m[b] - m[a]
		}
		return strings.Compare(a, b)
	})
	var out []string
	for _, k := range keys {
		if m[k] > 0 {
			out = append(out, fmt.Sprintf("%s %d", k, m[k]))
		}
	}
	if len(out) == 0 {
		return "none"
	}
	return strings.Join(out, ", ")
}
