// SPDX-License-Identifier: Apache-2.0
package capacity

import (
	"strings"
	"testing"
	"time"
)

// pilots is one asking connector without tiers: 7 slots online at sessions_per_slot 2, max_pilots 15.
func pilots(mod func(*Connector)) *Pilots {
	c := Connector{SessionsPerSlot: 2, SlotsOnline: 7, Sessions: 12, MaxPilots: 15, MintLeft: 20, Tiers: []Tier{{}}}
	if mod != nil {
		mod(&c)
	}
	p := &Pilots{Connectors: 1}
	p.Add(c)
	return p
}

// Each limit, and the order they are tried in: the first that holds binds.
func TestLimit(t *testing.T) {
	t.Parallel()
	queued := func(p *Pilots) Now {
		return Now{Queued: 26, Leased: 8, Workers: 12, Waiting: 4, Runners: 3, Pilots: p, LiveFor: 10 * time.Minute, Stale: 30 * time.Minute}
	}
	for _, c := range []struct {
		name, want string
		n          Now
	}{
		{"no task", QueueEmpty, Now{Workers: 5, Waiting: 5}},
		{"all leased, workers waiting", None, Now{Leased: 7, Workers: 12, Waiting: 5}},
		{"queued, no worker", Runners, Now{Queued: 4}},
		{"queued, every worker busy", Runners, Now{Queued: 4, Leased: 10, Workers: 10, Runners: 2}},
		{"queued, a worker idle", WorkersIdle, Now{Queued: 4, Leased: 9, Workers: 10, Idle: 1}},
		{"waiting, records unreadable", Unknown, queued(&Pilots{Connectors: 1, ReadErr: true})},
		{"waiting, a pilot project's queue private", PilotsPrivate, queued(&Pilots{Connectors: 1, Private: true})},
		{"waiting, their project may not use pilots", NoPilotFits, func() Now { n := queued(pilots(nil)); n.WaitingNoPilot = 4; return n }()},
		{"waiting, no connector", NoConnector, queued(nil)},
		{"waiting, the connector not asking", ConnectorNotAsking, queued(&Pilots{Connectors: 1})},
		{"waiting, no pilot may serve", NoPilotFits, queued(pilots(func(c *Connector) { c.Uncovered = 3 }))},
		{"the spend cap", Spend, queued(pilots(func(c *Connector) { c.Uncovered, c.Needed, c.Target, c.CappedBy = 6, 3, 1, Spend }))},
		{"max_pilots cuts", MaxPilots, queued(pilots(func(c *Connector) {
			c.Uncovered, c.Needed, c.Target, c.CappedBy, c.MaxPilots = 10, 5, 0, MaxPilots, 0
		}))},
		{"max_pilots reached by unconnected pilots", MaxPilots, queued(pilots(func(c *Connector) {
			c.Uncovered, c.Needed, c.Target, c.Unmet, c.Open, c.Unconnected, c.MaxPilots = 4, 2, 2, 2, 3, 3, 3
		}))},
		// one standard pilot taken, one big one needed and no room for it: not the gate
		{"max_pilots leaves no room for a big pilot", MaxPilots, queued(pilots(func(c *Connector) {
			c.Uncovered, c.Needed, c.Target, c.Unmet, c.Open, c.MaxPilots = 4, 2, 2, 1, 1, 1
			c.Tiers = []Tier{{Name: "standard", Outstanding: 1}, {Name: "big", Target: 1}}
		}))},
		// the cap cuts the target (16 needed, max_pilots 15) but only 6 pilots are open and a standard one waits
		// unsent: the offers are not taken, not the cap
		{"a cut target with free places and a stale offer", UnsentNotTaken + ":standard", queued(pilots(func(c *Connector) {
			c.Uncovered, c.Needed, c.Target, c.CappedBy, c.Open, c.Unmet = 16, 16, 15, MaxPilots, 6, 13
			c.Tiers = []Tier{{Name: "standard", Target: 15, Unsent: 1, UnsentStale: 1, Outstanding: 4}, {Name: "big", Unsent: 1}}
		}))},
		// a stale big pilot comes before the mint rate and the pilots on their way
		{"a big pilot nobody takes", UnsentNotTaken + ":big", queued(pilots(func(c *Connector) {
			c.Uncovered, c.Needed, c.Target, c.MintLeft = 4, 2, 2, 0
			c.Tiers = []Tier{{Name: "standard", Target: 2, Unsent: 1}, {Name: "big", Unsent: 1, UnsentStale: 1, Outstanding: 1}}
		}))},
		{"no idle machine fits", NoEligibleHosts, queued(pilots(func(c *Connector) {
			c.Uncovered, c.Needed, c.Target = 2, 1, 1
			c.Tiers = []Tier{{Target: 1, Outstanding: 1, Unsent: 1, UnsentStale: 1}}
			c.Hosts = &Hosts{Asked: 6, Busy: 2, Ineligible: map[string]int{"gpu_memory": 3, "platform": 1}}
		}))},
		{"machines that fit get none", UnsentNotTaken, queued(pilots(func(c *Connector) {
			c.Uncovered, c.Needed, c.Target = 2, 1, 1
			c.Tiers = []Tier{{Target: 1, Outstanding: 1, Unsent: 1, UnsentStale: 1}}
			c.Hosts = &Hosts{Asked: 6, Busy: 2, EligibleIdle: 3, Ineligible: map[string]int{"platform": 1}}
		}))},
		{"a pilot nobody takes, no tiers", UnsentNotTaken, queued(pilots(func(c *Connector) {
			c.Uncovered, c.Needed, c.Target = 2, 1, 1
			c.Tiers = []Tier{{Target: 1, Outstanding: 1, Unsent: 1, UnsentStale: 1}}
		}))},
		{"mint_per_hour spent", MintRate, queued(pilots(func(c *Connector) {
			c.Uncovered, c.Needed, c.Target, c.Unmet, c.MintLeft = 4, 2, 2, 1, 0
			c.Tiers = []Tier{{Target: 2, Outstanding: 1, Unsent: 1}}
		}))},
		{"pilots wanted", PilotsComing, queued(pilots(func(c *Connector) {
			c.SessionsPerSlot, c.Uncovered, c.Needed, c.Target, c.Wanted = 1, 5, 5, 5, 2
		}))},
		{"pilots taken and starting", PilotsComing, queued(pilots(func(c *Connector) {
			c.Uncovered, c.Needed, c.Target = 2, 1, 1
			c.Tiers = []Tier{{Target: 1, Outstanding: 1, Bound: 1}}
		}))},
		// The incident: 12 workers, 7 slots online, the runners' gate at 1 session per slot (so 4 wait),
		// the demand at 2: 7 × 2 = 14 sessions cover the 12, and no pilot is wanted.
		{"the demand counts the slots as enough", GateNoPilotWanted, queued(pilots(nil))},
	} {
		l, why := Limit(c.n)
		if l != c.want || why == "" || strings.Contains(why, "\n") {
			t.Errorf("%s: %s (%q), want %s", c.name, l, why, c.want)
		}
	}
}

// The reason names the numbers behind the limit.
func TestLimitReason(t *testing.T) {
	t.Parallel()
	_, why := Limit(Now{Queued: 26, Leased: 8, Workers: 12, Waiting: 4, Pilots: pilots(nil)})
	for _, s := range []string{"26 tasks queued", "4 runner workers wait", "7 slots online at 2 sessions per slot", "12 sessions"} {
		if !strings.Contains(why, s) {
			t.Errorf("%q has no %q", why, s)
		}
	}
	_, why = Limit(Now{Queued: 1, Workers: 1, Waiting: 1, Pilots: &Pilots{Connectors: 1}, LiveFor: 10 * time.Minute})
	if !strings.Contains(why, "in the last 10 min") {
		t.Errorf("%q", why)
	}
}

// Two connectors' tiers add up by name; the stale tier found is the first added with one.
func TestPilotsAdd(t *testing.T) {
	t.Parallel()
	p := &Pilots{Connectors: 3}
	p.Add(Connector{SessionsPerSlot: 1, SlotsOnline: 3, Target: 2, MaxPilots: 5, Open: 2, CappedBy: MaxPilots,
		Tiers: []Tier{{Name: "standard", Target: 2, Outstanding: 2, Unsent: 1}, {Name: "big", UnsentStale: 1, Unsent: 1}}})
	p.Add(Connector{SessionsPerSlot: 2, SlotsOnline: 2, Target: 1, MaxPilots: 3, Open: 1, CappedBy: Spend,
		Tiers: []Tier{{Name: "standard", Target: 1, Outstanding: 1, Bound: 1}}})
	if p.Connectors != 3 || p.Asking != 2 || p.SessionsPerSlot != 2 || p.SlotsOnline != 3 || p.Target != 3 || p.MaxPilots != 8 ||
		p.Open != 3 || p.Outstanding != 3 || p.Unsent != 2 || p.UnsentStale != 1 || p.Bound != 1 || p.CappedBy != MaxPilots {
		t.Fatalf("%+v", p)
	}
	if s := p.Tiers["standard"]; s.Target != 3 || s.Outstanding != 3 || s.Bound != 1 || s.Unsent != 1 {
		t.Errorf("standard: %+v", s)
	}
	if name, n := p.staleTier(); name != "big" || n != 1 {
		t.Errorf("stale tier %q %d", name, n)
	}
	// A connector without tiers beside one with tiers: its stale pilots still count.
	p = &Pilots{}
	p.Add(Connector{Tiers: []Tier{{Name: "standard", Unsent: 1}}})
	p.Add(Connector{Tiers: []Tier{{Unsent: 2, UnsentStale: 2}}})
	if name, n := p.staleTier(); name != "" || n != 2 {
		t.Errorf("untiered stale %q %d", name, n)
	}
}

// The reasons in words, largest first.
func TestLimitHostReasons(t *testing.T) {
	t.Parallel()
	p := pilots(func(c *Connector) {
		c.Uncovered, c.Needed, c.Target = 2, 1, 1
		c.Tiers = []Tier{{Target: 1, Outstanding: 1, Unsent: 1, UnsentStale: 1}}
		c.Hosts = &Hosts{Asked: 6, Busy: 2, Ineligible: map[string]int{"platform": 1, "gpu_memory": 3}}
	})
	_, why := Limit(Now{Queued: 3, Workers: 3, Waiting: 3, Pilots: p, Stale: 30 * time.Minute})
	if !strings.HasSuffix(why, "of 6 machines that asked for work lately, 2 run a pilot and none of the others fits one (gpu_memory 3, platform 1)") {
		t.Errorf("%q", why)
	}
	if reasons(nil) != "none" {
		t.Error(reasons(nil))
	}
}
