// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"testing"
	"time"
)

// offerRig: the tiers' rig with the bridge's default unsent_buffer (2), and what the BOINC bridge and
// its hosts do with a demand.
type offerRig struct {
	*pilotRig
}

func newOfferRig(t *testing.T) offerRig {
	return offerRig{pilotTierRig(t, func(c *Config) { c.Connectors[0].UnsentBuffer = 2 })}
}

// unsentOf lists the unsent pilots of tier, newest first.
func (r offerRig) unsentOf(tier string) []*Pilot {
	r.t.Helper()
	ps, err := r.g.sci.pilots("boinc", PilotCreated, 100)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []*Pilot
	for _, p := range ps {
		if p.Tier == tier {
			out = append(out, p)
		}
	}
	return out
}

// apply does what the bridge does with the demand: each tier's cancel_unsent (newest first), then its
// pilots_wanted. It checks that the pilots not ended never outnumber the target.
func (r offerRig) apply() map[string]any {
	r.t.Helper()
	d := r.demandNow()
	checkSums(r.t, d)
	for _, tier := range []string{"standard", "big"} {
		for _, p := range r.unsentOf(tier)[:tierNum(r.t, d, tier, "cancel_unsent")] {
			r.want(200, "POST", pilotsPath+"/"+p.ID+"/reported", testConnectorKey, map[string]any{"outcome": "cancelled"})
		}
		for range tierNum(r.t, d, tier, "pilots_wanted") {
			r.createTier(tier)
		}
	}
	open := 0
	for _, st := range pilotStates[:len(pilotStates)-1] {
		ps, err := r.g.sci.pilots("boinc", st, 100)
		if err != nil {
			r.t.Fatal(err)
		}
		open += len(ps)
	}
	if open > dnum(d, "target") {
		r.t.Fatalf("%d pilots for a target of %d: %v", open, dnum(d, "target"), d)
	}
	return d
}

// take is a host asking for work: it gets the newest unsent pilot of the first of tiers (the BOINC apps
// its card may run) that has one, and binds it; "" when none has.
func (r offerRig) take(user string, tiers ...string) string {
	r.t.Helper()
	for _, tier := range tiers {
		if ps := r.unsentOf(tier); len(ps) > 0 {
			r.bind(ps[0].ID, user)
			return tier
		}
	}
	return ""
}

// later moves the clock on by d, with project's n workers still active.
func (r offerRig) later(d time.Duration, project string, n int) {
	r.advance(d)
	for i := range n {
		r.g.tasks.SawWorker(project, fmt.Sprintf("%s-w%d", project, i), r.clock())
	}
}

func (r offerRig) unsentCounts() (std, big int) {
	return len(r.unsentOf("standard")), len(r.unsentOf("big"))
}

// Work with no floor (prove2me's min_node_ctx 0) needs only the standard tier, and is offered in both: a
// 24 GB card takes a big pilot for it, a 16 GB card a standard one, and as they take them the offers
// stay one of each. The pilots offered and taken never outnumber the need (apply), so no unit of it
// brings a standard and a big pilot that could both be taken.
func TestPilotDemandStandardNeedOfferedInBothTiers(t *testing.T) {
	t.Parallel()
	r := newOfferRig(t)
	r.sessions("short", shortProjectKey, "other", 8) // four standard pilots' worth
	r.apply()
	if s, b := r.unsentCounts(); s != 1 || b != 1 {
		t.Fatalf("offers: %d standard, %d big", s, b)
	}
	if got := r.take("24", "big", "standard"); got != "big" {
		t.Fatalf("a 24 GB card got %q", got)
	}
	r.apply()
	if s, b := r.unsentCounts(); s != 1 || b != 1 {
		t.Fatalf("after the big one was taken: %d standard, %d big", s, b)
	}
	if got := r.take("16", "standard"); got != "standard" {
		t.Fatalf("a 16 GB card got %q", got)
	}
	r.apply()
	if s, b := r.unsentCounts(); s != 1 || b != 1 {
		t.Fatalf("after the standard one was taken: %d standard, %d big", s, b)
	}
	// Two taken and two offered: the need of four is met; nothing more is made, nothing cancelled.
	if d := r.apply(); dnum(d, "pilots_wanted") != 0 || dnum(d, "cancel_unsent") != 0 {
		t.Fatalf("%v", d)
	}
	// Both offers taken by 24 GB cards: the big pilots taken serve the standard need too.
	r.take("25", "big", "standard")
	r.take("26", "big", "standard")
	if d := r.apply(); dnum(d, "pilots_wanted") != 0 || dnum(d, "cancel_unsent") != 0 {
		t.Fatalf("all four taken: %v", d)
	}
}

// One unit of need is one offer, in one tier: the standard one (a card that may take a big pilot may take
// a standard one too). Of two unsent pilots for it, the one in the need's own tier is kept and the other
// cancelled; an unsent big pilot alone covers it and is kept, with no standard one made beside it.
func TestPilotDemandOneUnitOneOffer(t *testing.T) {
	t.Parallel()
	r := newOfferRig(t)
	r.sessions("short", shortProjectKey, "other", 2) // one standard pilot's worth
	if d := r.apply(); tierNum(t, d, "standard", "pilots_wanted") != 1 || tierNum(t, d, "big", "pilots_wanted") != 0 {
		t.Fatalf("%v", d)
	}
	if d := r.apply(); dnum(d, "pilots_wanted") != 0 || dnum(d, "cancel_unsent") != 0 {
		t.Fatalf("again: %v", d)
	}
	// An unsent big pilot beside it (a big need that went away, say): one of the two is surplus.
	r.createTier("big")
	d := r.apply()
	if dnum(d, "pilots_wanted") != 0 || tierNum(t, d, "standard", "cancel_unsent") != 0 || tierNum(t, d, "big", "cancel_unsent") != 1 {
		t.Fatalf("an unsent big pilot beside the standard one: %v", d)
	}
	// The standard one taken by a 16 GB card: the need is served; an unsent big pilot made now (a big
	// need again, gone again) is surplus too.
	r.take("16", "standard")
	r.createTier("big")
	if d := r.apply(); dnum(d, "pilots_wanted") != 0 || tierNum(t, d, "big", "cancel_unsent") != 1 {
		t.Fatalf("taken: %v", d)
	}
	// The need grows by one while only a big pilot is unsent: it covers the unit, and nothing is made.
	r.sessions("short", shortProjectKey, "other", 4) // two standard pilots' worth in all
	r.createTier("big")
	if d := r.apply(); dnum(d, "target") != 2 || dnum(d, "pilots_wanted") != 0 || dnum(d, "cancel_unsent") != 0 {
		t.Fatalf("a big pilot covers the second unit: %v", d)
	}
}

// The last unit of a standard need offered only as a big pilot: while no 24 GB card takes it for
// pilotUnsentStale, it stops covering the unit, is cancelled, and the unit is offered as a standard
// pilot, which a 16 GB card takes. The big tier's own need keeps its waiting pilots.
func TestPilotDemandWaitingBigPilotGivesWay(t *testing.T) {
	t.Parallel()
	r := newOfferRig(t)
	r.sessions("short", shortProjectKey, "other", 4) // two standard pilots' worth
	r.apply()
	if got := r.take("16", "standard"); got != "standard" {
		t.Fatalf("a 16 GB card got %q", got)
	}
	r.later(pilotUnsentStale-time.Minute, "short", 4)
	if d := r.apply(); dnum(d, "pilots_wanted") != 0 || dnum(d, "cancel_unsent") != 0 {
		t.Fatalf("the big pilot has not waited long: %v", d)
	}
	r.later(time.Minute, "short", 4)
	d := r.apply()
	if tierNum(t, d, "big", "cancel_unsent") != 1 || tierNum(t, d, "standard", "pilots_wanted") != 1 || dnum(d, "pilots_wanted") != 1 {
		t.Fatalf("the big pilot waited %s: %v", pilotUnsentStale, d)
	}
	if got := r.take("17", "standard"); got != "standard" {
		t.Fatalf("a 16 GB card got %q", got)
	}
	// A big need's own waiting pilots stay: only a big card can serve it.
	r2 := newOfferRig(t)
	r2.sessions("lab", testProjectKey, "p2m-v7", 2)
	r2.apply()
	r2.later(pilotUnsentStale, "lab", 2)
	if d := r2.apply(); dnum(d, "cancel_unsent") != 0 || dnum(d, "pilots_wanted") != 0 {
		t.Fatalf("a big need's waiting pilot: %v", d)
	}
}

// A need only the big tier can serve is never offered as standard pilots, and gets the caps first; a
// standard need shares what is left.
func TestPilotDemandBigNeedOnlyBig(t *testing.T) {
	t.Parallel()
	r := newOfferRig(t)
	r.sessions("lab", testProjectKey, "p2m-v7", 4) // floor: two big pilots
	r.apply()
	if s, b := r.unsentCounts(); s != 0 || b != 2 {
		t.Fatalf("a big need: %d standard, %d big", s, b)
	}
	if got := r.take("16", "standard"); got != "" {
		t.Fatalf("a 16 GB card got %q", got)
	}
	// A standard need on top: the big need keeps unsent_buffer's places; once a 24 GB card takes one,
	// the place goes to the standard need, as a standard pilot (the tie goes to the smallest).
	r.sessions("short", shortProjectKey, "other", 2)
	r.apply()
	if s, b := r.unsentCounts(); s != 0 || b != 2 {
		t.Fatalf("buffer full: %d standard, %d big", s, b)
	}
	r.take("24", "big", "standard")
	r.apply()
	if s, b := r.unsentCounts(); s != 1 || b != 1 {
		t.Fatalf("after one was taken: %d standard, %d big", s, b)
	}
}

// Reach with tiers: big pilots left unsent while no 24 GB card asks for work say nothing about the
// standard pilots machines take; the connector brings no pilot only while no tier's are taken.
func TestPressureReachOneTierLeftUnsent(t *testing.T) {
	r, now := reachRig(t, func(c *Connector) {
		c.PilotTiers = []PilotTier{{Name: "standard", Ctx: 81920}, {Name: "big", Ctx: 196608}}
	})
	r.openTasks(29)
	r.asks()
	r.createTier("big")
	r.advance(pilotUnsentStale)
	r.asks()
	if s := now(); s.PilotSlots != 0 {
		t.Fatalf("only a big pilot, unsent for %s: %+v", pilotUnsentStale, s)
	}
	std := r.createTier("standard")
	r.advance(time.Minute)
	r.bind(std, "5")
	r.asks()
	// the big pilot unsent and the standard one bound are on their way; the headroom of 7 less the unsent one
	if s := now(); s.PilotSlots != 2+6 || s.PilotSlotsMax != 10 {
		t.Fatalf("a standard pilot taken while the big one waits: %+v", s)
	}
	// The standard tier's pilots go unsent too, with none taken since: none comes.
	r.createTier("standard")
	r.advance(pilotUnsentStale)
	r.asks()
	if s := now(); s.PilotSlots != 0 {
		t.Fatalf("both tiers left unsent: %+v", s)
	}
}
