// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

// reachRig: lab publishes its queue and lets its agents use pilots; the boinc connector brings up to 10
// pilots (20 an hour, 2 sessions a slot, as the deadlock was seen: 29 open tasks, 2 slots online). Reach
// counts the pilots on their way and a headroom of 7 (the default), no longer all 10: the numbers below
// that were 10 pilot slots and a reach of 24 are 7 and 18 for that reason, and pilot_slots_max has the 10.
func reachRig(t *testing.T, mod func(*Connector)) (*pilotRig, func() pressSample) {
	t.Helper()
	r := newPilotRig(t, func(c *Config) {
		c.Projects[0].PublicQueue = true
		c.Connectors[0].MaxPilots, c.Connectors[0].MintPerHour, c.Connectors[0].SessionsPerSlot = 10, 20, 2
		if mod != nil {
			mod(&c.Connectors[0])
		}
		c.NodeTokens = map[string]NodeToken{"home-token": {Operator: "owner"}}
	})
	r.g.addNodeForTest(&nodeConn{id: "home", token: "home-token", operator: "owner", closed: make(chan struct{}),
		models: []protocol.ModelInfo{{Name: "m", Roles: []string{"deep"}, Slots: 2}}})
	return r, func() pressSample {
		return r.g.pressureNow(r.g.connCfgs.Load().reaches(r.g.sci, r.g.spendCap, r.g.press, r.clock()))
	}
}

func (r *pilotRig) openTasks(n int) {
	r.t.Helper()
	tr := &taskRig{t: r.t, g: r.g}
	for i := range n {
		tr.call("POST", "/v1/projects/lab/tasks", testProjectKey, newTask(fmt.Sprintf("T%02d", i), "p2m-v7"))
	}
}

// connectPilot creates, binds and connects a pilot of user's host with one slot.
func (r *pilotRig) connectPilot(user string) {
	r.t.Helper()
	id, cred := r.create()
	r.takePilot(id, cred, user)
}

// takePilot is user's machine taking the created pilot id (bind) and connecting it with one slot.
func (r *pilotRig) takePilot(id, cred, user string) {
	r.t.Helper()
	r.bind(id, user)
	if ok, err := r.g.sci.pilotConnected(id, "aisathome-node/0.7.0", r.clock()); !ok || err != nil {
		r.t.Fatalf("connect: %v %v", ok, err)
	}
	pl, status, why := r.g.authPilot(cred)
	if pl == nil {
		r.t.Fatalf("authPilot: %d %s", status, why)
	}
	// as pilotNode, with a deadline by the wall clock, which pressureNow routes by
	r.g.addNodeForTest(&nodeConn{id: pl.pilot.ID, operator: pl.tok.Operator, token: cred, account: pl.account,
		routing: nodeRouting{probEnd: pl.first.Add(r.g.acfg.probation), scienceOnly: pl.scienceOnly}, pilot: pl.pilot.ID,
		connector: pl.conn.ID, deadline: time.Now().Add(time.Hour), closed: make(chan struct{}),
		models: []protocol.ModelInfo{{Name: "m", Roles: []string{"deep"}, Slots: 1}}})
}

// asks is the connector asking for its demand, as its bridge does every minute.
func (r *pilotRig) asks() { r.want(200, "GET", "/v1/connectors/boinc/demand", testConnectorKey, nil) }

// The deadlock (29 open tasks, 2 slots online, no pilot wanted, one runner): reach counts the pilots the
// connector can still bring, so a runner pool sized by it grows; demand stays what it was.
func TestPressureReachCountsThePilotsThatCanCome(t *testing.T) {
	r, now := reachRig(t, nil)
	if s := now(); s.Reach != 0 || s.PilotSlots != 0 {
		t.Fatalf("no tasks: %+v", s)
	}
	r.openTasks(29)
	// No connector has asked for its demand yet (no bridge runs): the slots online only, 2 × 2 sessions.
	if s := now(); s.Demand != 2 || s.PilotSlots != 0 || s.Reach != 4 {
		t.Fatalf("before the connector asks: %+v", s)
	}
	r.asks()
	// 10 pilots can come; none is on its way, so the headroom of 7 counts, 2 sessions each: min(29, 4 + 14).
	if s := now(); s.Demand != 2 || s.PilotSlots != 7 || s.PilotSlotsMax != 10 || s.Reach != 18 {
		t.Fatalf("the connector asks: %+v", s)
	}
	// Created and bound pilots are on their way. The unsent one is inside the headroom (creating it moves
	// nothing); the bound one was taken by a machine and counts beyond it: 1 + 7.
	id, _ := r.create()
	r.create()
	if s := now(); s.PilotSlots != 7 || s.Reach != 18 {
		t.Fatalf("two unsent: %+v", s)
	}
	r.bind(id, "5")
	if s := now(); s.PilotSlots != 8 || s.PilotSlotsMax != 10 || s.Reach != 4+16 {
		t.Fatalf("one unsent, one bound: %+v", s)
	}
	// A connected pilot is a slot online, no longer one that can come; the headroom stays ahead of it.
	r.connectPilot("6")
	if s := now(); s.PilotSlots != 8 || s.PilotSlotsMax != 9 || s.Reach != 2*3+2*8 {
		t.Fatalf("one pilot connected: %+v", s)
	}
	// The connector stops asking (its bridge is down): no pilot comes.
	r.advance(connectorLiveFor)
	if s := now(); s.PilotSlots != 0 || s.PilotSlotsMax != 0 || s.Reach != 6 {
		t.Fatalf("the connector quiet for %s: %+v", connectorLiveFor, s)
	}
}

// Pilots that never arrive: one left unsent for pilotUnsentStale means no machine takes the connector's
// pilots, and it brings none until one is taken.
func TestPressureReachUnsentPilotsNoOneTakes(t *testing.T) {
	r, now := reachRig(t, nil)
	r.openTasks(29)
	r.asks()
	r.create()
	r.advance(pilotUnsentStale - time.Minute)
	r.asks()
	if s := now(); s.PilotSlots != 7 || s.Reach != 18 {
		t.Fatalf("a pilot unsent for %s: %+v", pilotUnsentStale-time.Minute, s)
	}
	r.advance(time.Minute)
	r.asks()
	if s := now(); s.PilotSlots != 0 || s.Reach != 4 {
		t.Fatalf("a pilot unsent for %s: %+v", pilotUnsentStale, s)
	}
	// A machine takes it: pilots come again.
	ps, _ := r.g.sci.pilots("boinc", PilotCreated, 10)
	r.bind(ps[0].ID, "5")
	if s := now(); s.PilotSlots != 8 || s.Reach != 4+16 { // bound, and the headroom beyond it
		t.Fatalf("the unsent pilot taken: %+v", s)
	}
	// One that is bound and never connects (unconnected) holds its place under max_pilots and is not coming.
	r.advance(pilotConnectWindow)
	r.asks()
	if s := now(); s.PilotSlots != 7 || s.PilotSlotsMax != 9 || s.Reach != 4+14 {
		t.Fatalf("an unconnected pilot: %+v", s)
	}
}

// The hold: pilots left unsent and then cancelled (the waiting workers gone, the connector cancels them)
// still say no machine takes them, for pilotStaleHold or until one is bound, so a runner pool does not
// grow for pilots again and again. One cancelled before pilotUnsentStale says nothing.
func TestPressureReachHoldAfterPilotsLeftUnsent(t *testing.T) {
	r, now := reachRig(t, nil)
	r.openTasks(29)
	cancel := func(id string) {
		r.want(200, "POST", pilotsPath+"/"+id+"/reported", testConnectorKey, map[string]any{"outcome": "cancelled"})
	}
	quick, _ := r.create()
	r.advance(pilotUnsentStale - time.Minute)
	cancel(quick)
	r.asks()
	if s := now(); s.PilotSlots != 7 {
		t.Fatalf("a pilot cancelled after %s unsent: %+v", pilotUnsentStale-time.Minute, s)
	}
	left, _ := r.create()
	r.advance(pilotUnsentStale)
	cancel(left)
	r.asks()
	if s := now(); s.PilotSlots != 0 || s.Reach != 4 {
		t.Fatalf("a pilot cancelled after %s unsent: %+v", pilotUnsentStale, s)
	}
	r.advance(pilotStaleHold - time.Minute)
	r.asks()
	if s := now(); s.PilotSlots != 0 {
		t.Fatalf("%s after it: %+v", pilotStaleHold-time.Minute, s)
	}
	r.advance(time.Minute)
	r.asks()
	if s := now(); s.PilotSlots != 7 || s.Reach != 18 {
		t.Fatalf("%s after it: %+v", pilotStaleHold, s)
	}
	// Again, and then a machine takes a pilot: the hold ends at once.
	again, _ := r.create()
	r.advance(pilotUnsentStale)
	cancel(again)
	r.asks()
	if s := now(); s.PilotSlots != 0 {
		t.Fatalf("left unsent again: %+v", s)
	}
	id, _ := r.create()
	r.advance(time.Minute)
	r.bind(id, "5")
	if s := now(); s.PilotSlots != 8 || s.Reach != 4+16 {
		t.Fatalf("a pilot taken: %+v", s)
	}
}

// What bounds the pilots that can come: max_pilots, mint_per_hour, the spend cap, the project's rules
// and its tasks. A limit below the headroom bounds the pilot slots counted as it did before.
func TestPressureReachLimits(t *testing.T) {
	t.Run("max_pilots 0", func(t *testing.T) {
		r, now := reachRig(t, func(c *Connector) { c.MaxPilots = 0 })
		r.openTasks(29)
		r.asks()
		if s := now(); s.PilotSlots != 0 || s.Reach != 4 {
			t.Fatalf("%+v", s)
		}
	})
	t.Run("max_pilots reached", func(t *testing.T) {
		r, now := reachRig(t, func(c *Connector) { c.MaxPilots = 2 })
		r.openTasks(29)
		r.asks()
		r.connectPilot("5")
		r.connectPilot("6")
		if s := now(); s.PilotSlots != 0 || s.PilotSlotsMax != 0 || s.Reach != 8 { // the two pilots are slots online
			t.Fatalf("%+v", s)
		}
	})
	t.Run("mint_per_hour", func(t *testing.T) {
		r, now := reachRig(t, func(c *Connector) { c.MintPerHour = 3 })
		r.openTasks(29)
		r.asks()
		if s := now(); s.PilotSlots != 3 || s.Reach != 4+6 {
			t.Fatalf("%+v", s)
		}
	})
	t.Run("spend cap", func(t *testing.T) {
		r, now := reachRig(t, nil)
		r.g.spendCap = func(c string) (int, bool) { return 1, c == "boinc" }
		r.openTasks(29)
		r.asks()
		if s := now(); s.PilotSlots != 1 || s.Reach != 4+2 {
			t.Fatalf("%+v", s)
		}
	})
	t.Run("few tasks", func(t *testing.T) {
		r, now := reachRig(t, nil)
		r.openTasks(7)
		r.asks()
		if s := now(); s.PilotSlots != 7 || s.PilotSlotsMax != 10 || s.Reach != 7 {
			t.Fatalf("%+v", s)
		}
	})
	t.Run("own-only", func(t *testing.T) {
		r, now := reachRig(t, nil)
		r.openTasks(29)
		r.asks()
		r.g.accounts.SetRouting(RoutingOwnOnly) // a pilot is nobody's own node
		if s := now(); s.PilotSlots != 0 {
			t.Fatalf("%+v", s)
		}
	})
	t.Run("no tier has the context", func(t *testing.T) {
		r, now := reachRig(t, func(c *Connector) { c.PilotTiers = []PilotTier{{Name: "standard", Ctx: 81920}} })
		cfg := r.g.cfg
		cfg.Projects[0].MinNodeCtx = 131072
		r.g.Reload(cfg)
		r.openTasks(29)
		r.asks()
		if s := now(); s.PilotSlots != 0 {
			t.Fatalf("%+v", s)
		}
	})
	t.Run("a private queue", func(t *testing.T) {
		r, now := reachRig(t, nil)
		cfg := r.g.cfg
		cfg.Projects[0].PublicQueue = false
		r.g.Reload(cfg)
		r.openTasks(29)
		r.asks()
		if s := now(); s.PilotSlots != 0 || s.Reach != 0 || s.OpenTasks != 0 {
			t.Fatalf("%+v", s)
		}
	})
}

// The pilot slots reach counts for one connector: the pilots on their way and, of the room its limits
// leave, the headroom the unsent ones do not already fill. runners is what a pool of 7 workers a runner
// and 1 session a slot is sized to with that many slots online.
func TestReachSlots(t *testing.T) {
	t.Parallel()
	const workers = 7
	for _, c := range []struct {
		name                           string
		online, bound, unsent          int
		room, headroom, slots, runners int
	}{
		// 8 slots online, 1 pilot bound, 2 unsent, room for 14 more: all of room made 17 pilot slots, a reach
		// of 25 and 4 runners. Counted now: the 3 on their way and 5 of the headroom, 16 sessions, 3 runners.
		{"the case seen", 8, 1, 2, 14, 7, 8, 3},
		{"a headroom of 4 there", 8, 1, 2, 14, 4, 5, 2},
		{"nothing on its way", 8, 0, 0, 17, 7, 7, 3},
		{"no GPU yet", 0, 0, 0, 25, 7, 7, 1},
		{"the unsent ones fill the headroom", 0, 0, 7, 18, 7, 7, 1},
		{"more unsent than the headroom: they count, no more", 0, 0, 9, 16, 7, 9, 2},
		{"pilots bound count beyond the headroom", 8, 6, 2, 9, 7, 13, 3},
		{"room below the headroom", 8, 1, 2, 3, 7, 6, 2},
		{"max_pilots reached: those on their way only", 8, 1, 2, 0, 7, 3, 2},
		{"max_pilots reached, none on its way", 8, 0, 0, 0, 7, 0, 2},
		{"a limit below the pilots not ended", 8, 1, 0, -2, 7, 1, 2},
	} {
		got := reachSlots(c.bound+c.unsent, c.unsent, c.room, c.headroom)
		if runners := (c.online + got + workers - 1) / workers; got != c.slots || runners != c.runners {
			t.Errorf("%s: %d pilot slots and %d runners, want %d and %d", c.name, got, runners, c.slots, c.runners)
		}
	}
}

// reach_headroom: 7 by default, never negative, and counted as at least unsent_buffer, so that a pool sized
// by reach has a worker for every pilot the bridge may keep unsent.
func TestReachHeadroomConfig(t *testing.T) {
	t.Parallel()
	one := func(mod func(*Connector)) (*connectorTable, error) {
		cs := testConnectors()[:1]
		mod(&cs[0])
		return newConnectorTable(cs, nil)
	}
	if ct, err := one(func(*Connector) {}); err != nil || ct.byID["boinc"].ReachHeadroom != defaultReachHeadroom {
		t.Fatalf("default: %v", err)
	}
	if ct, err := one(func(c *Connector) { c.ReachHeadroom = 3 }); err != nil || ct.byID["boinc"].ReachHeadroom != 3 {
		t.Fatalf("3: %v", err)
	}
	if _, err := one(func(c *Connector) { c.ReachHeadroom = -1 }); err == nil {
		t.Fatal("a negative reach_headroom was accepted")
	}
	r, now := reachRig(t, func(c *Connector) { c.ReachHeadroom, c.UnsentBuffer, c.MaxPilots = 3, 5, 20 })
	r.openTasks(29)
	r.asks()
	if s := now(); s.PilotSlots != 5 || s.PilotSlotsMax != 20 {
		t.Fatalf("reach_headroom 3 under unsent_buffer 5: %+v", s)
	}
}

// loopRig closes the loop reach is part of, at 1 session a slot and 7 workers a runner: a pool sized by
// now.reach, whose workers wait at their slot gates; the bridge, which asks for its demand every minute and
// creates the pilots wanted; and machines that take pilots. No node but the pilots is online.
type loopRig struct {
	*pilotRig
	tr      *taskRig
	workers int         // the pool's workers, all active
	unsent  [][2]string // the pilots created and not taken: id, credential
	created int
	taken   int
}

const loopWorkers = 7

func newLoopRig(t *testing.T, maxPilots int) *loopRig {
	t.Helper()
	r := newPilotRig(t, func(c *Config) {
		c.Projects[0].PublicQueue = true
		c.Connectors[0].MaxPilots, c.Connectors[0].MintPerHour, c.Connectors[0].SessionsPerSlot = maxPilots, 120, 1
	})
	l := &loopRig{pilotRig: r, tr: &taskRig{t: t, g: r.g}}
	r.openTasks(60)
	return l
}

func (l *loopRig) now() pressSample {
	return l.g.pressureNow(l.g.connCfgs.Load().reaches(l.g.sci, l.g.spendCap, l.g.press, l.clock()))
}

// size is the pool following reach: ceil(reach / workers per runner) runners, never fewer than it has.
func (l *loopRig) size() {
	l.workers = max(l.workers, (l.now().Reach+loopWorkers-1)/loopWorkers*loopWorkers)
}

// minute is one minute of the loop: every worker says it waits at its gate (none of these tasks is leased:
// only the count of active workers matters to the demand), then the bridge asks and creates the pilots
// wanted. It returns the demand answer.
func (l *loopRig) minute() map[string]any {
	l.t.Helper()
	l.advance(time.Minute)
	for i := range l.workers {
		if w, _ := l.tr.call("POST", "/v1/projects/lab/tasks/claim", testProjectKey,
			map[string]any{"worker": fmt.Sprintf("run%d", i), "waiting": true}); w.Code != http.StatusNoContent {
			l.t.Fatalf("waiting claim: HTTP %d %s", w.Code, w.Body)
		}
	}
	d := l.want(200, "GET", "/v1/connectors/boinc/demand", testConnectorKey, nil)
	if n := int(d["cancel_unsent"].(float64)); n != 0 {
		l.t.Fatalf("the demand cancels %d unsent pilots: %v", n, d)
	}
	for range int(d["pilots_wanted"].(float64)) {
		id, cred := l.create()
		l.unsent = append(l.unsent, [2]string{id, cred})
		l.created++
	}
	return d
}

// take is up to n machines each taking an unsent pilot and connecting it; it returns how many found one.
func (l *loopRig) take(n int) int {
	l.t.Helper()
	n = min(n, len(l.unsent))
	for _, p := range l.unsent[:n] {
		l.taken++
		l.takePilot(p[0], p[1], fmt.Sprint(100+l.taken))
	}
	l.unsent = l.unsent[n:]
	return n
}

// Nobody takes pilots. The bridge fills its unsent_buffer and no more, and creating those pilots moves
// neither reach nor the pool: nothing ratchets up to max_pilots. Once a pilot was unsent for
// pilotUnsentStale the connector brings none, as before.
func TestReachLoopNobodyTakesPilots(t *testing.T) {
	t.Parallel()
	l := newLoopRig(t, 25)
	l.asks()
	for m := range int(pilotUnsentStale/time.Minute) - 2 {
		l.size()
		l.minute()
		s := l.now()
		if s.PilotSlots != 7 || s.PilotSlotsMax != 25 || s.Reach != 7 || l.workers != 7 || l.created != defaultUnsentBuffer {
			t.Fatalf("minute %d: %d workers, %d pilots created, %+v", m, l.workers, l.created, s)
		}
	}
	l.advance(3 * time.Minute) // the first pilots were created in minute 1
	l.asks()
	if s := l.now(); s.PilotSlots != 0 || s.PilotSlotsMax != 0 || s.Reach != 0 {
		t.Fatalf("pilots unsent for %s: %+v", pilotUnsentStale, s)
	}
}

// Pilots taken steadily, one every ten minutes, the pool sized every minute. reach stays the headroom
// ahead of the pilots taken, so the pool grows one slot per pilot (a runner every 7), a worker waits for
// every pilot that connects, and the bridge keeps its unsent_buffer full: a machine that asks finds a pilot.
func TestReachLoopPilotsTakenSteadily(t *testing.T) {
	t.Parallel()
	l := newLoopRig(t, 25)
	l.asks()
	l.size()
	l.minute()
	for k := 1; k <= 12; k++ {
		if l.take(1) != 1 {
			t.Fatalf("machine %d found no pilot", k)
		}
		if l.workers < k {
			t.Fatalf("pilot %d connected with no worker for it: %d workers", k, l.workers)
		}
		for range 10 {
			l.size()
			l.minute()
		}
		s := l.now()
		if s.Slots != k || s.PilotSlots != 7 || s.Reach != k+7 || l.workers != (k+7+6)/7*7 || len(l.unsent) != defaultUnsentBuffer {
			t.Fatalf("after pilot %d: %d workers, %d unsent, %+v", k, l.workers, len(l.unsent), s)
		}
	}
	// 12 pilots online: 3 runners, where all of room (25 − 12 − 2 unsent, and the 2) would have made 4.
	if l.workers != 21 || l.created != 12+defaultUnsentBuffer {
		t.Fatalf("%d workers, %d pilots created", l.workers, l.created)
	}
}

// Ten machines ask at once, and go on asking every minute; the pool takes sizeEvery minutes to grow (a
// raise and a runner's boot). The first 7, the headroom, take pilots as fast as the bridge creates them
// (unsent_buffer a minute). Then every worker is spoken for and no pilot is wanted until the pool has grown;
// reach has followed the pilots taken, so one cycle later the rest are served.
func TestReachLoopBurst(t *testing.T) {
	t.Parallel()
	const machines, sizeEvery = 10, 8
	l := newLoopRig(t, 25)
	l.asks()
	l.size()
	l.minute() // the pool at rest: 7 workers, 2 pilots unsent
	served, at7, done := 0, 0, 0
	for m := 1; m <= 3*sizeEvery && done == 0; m++ {
		served += l.take(machines - served)
		if m%sizeEvery == 0 {
			l.size()
		}
		d := l.minute()
		if served == 7 && at7 == 0 {
			at7 = m
			if s := l.now(); s.Reach != 14 || int(d["pilots_wanted"].(float64)) != 0 || l.workers != 7 {
				t.Fatalf("minute %d, 7 served: %d workers, wanted %v, %+v", m, l.workers, d["pilots_wanted"], s)
			}
		}
		if served == machines {
			done = m
		}
	}
	if at7 == 0 || at7 > 4 {
		t.Fatalf("the first 7 machines were served by minute %d, want 4 at most", at7)
	}
	if done == 0 || done > sizeEvery+2 {
		t.Fatalf("all %d machines were served by minute %d, want within one cycle (%d min) and 2 minutes", machines, done, sizeEvery)
	}
	if l.workers != 14 {
		t.Fatalf("%d workers for %d pilots online", l.workers, machines)
	}
}

// The case seen, on a gateway: 8 pilots online, 1 bound and not connected, 2 unsent, max_pilots 25, more
// open tasks than any of it. 17 pilots can still come; reach counts 8 of them.
func TestReachTheCaseSeen(t *testing.T) {
	t.Parallel()
	l := newLoopRig(t, 25)
	l.asks()
	for i := range 8 {
		l.connectPilot(fmt.Sprint(200 + i))
	}
	id, _ := l.create()
	l.bind(id, "300")
	l.create()
	l.create()
	s := l.now()
	if s.Slots != 8 || s.PilotSlots != 8 || s.PilotSlotsMax != 17 || s.Reach != 16 {
		t.Fatalf("%+v", s)
	}
	if runners := (s.Reach + loopWorkers - 1) / loopWorkers; runners != 3 {
		t.Fatalf("%d runners for a reach of %d", runners, s.Reach)
	}
}

// Pilots that disconnect and have not ended are no slots online, but the pilots' demand counts them as its
// supply. reach counts them too: with a headroom's worth of them disconnected and none online, a pool sized
// by the headroom alone would have 7 workers for 7 pilots, and no pilot would be wanted while tasks wait.
func TestReachLoopPilotsDisconnected(t *testing.T) {
	t.Parallel()
	l := newLoopRig(t, 25)
	l.asks()
	for l.taken < 8 {
		l.size()
		l.minute()
		l.take(2)
	}
	ps, err := l.g.sci.pilots("boinc", PilotConnected, 50)
	if err != nil || len(ps) != 8 {
		t.Fatalf("%d pilots connected: %v", len(ps), err)
	}
	for _, p := range ps {
		if err := l.g.sci.pilotDisconnected(p.ID, "pilot: sigterm", l.clock().Add(-time.Minute), l.clock()); err != nil {
			t.Fatal(err)
		}
		l.g.editRoutingForTest(func(r *routingView) { delete(r.node, p.ID) })
	}
	l.workers = 0 // the pool as reach sizes it now
	l.size()
	d := l.minute() // fails if the demand cancels unsent pilots
	if s := l.now(); s.Slots != 0 || s.PilotSlots != 8+7 || s.Reach != 15 || l.workers != 21 {
		t.Fatalf("8 pilots disconnected: %d workers, %+v", l.workers, s)
	}
	target, out := int(d["target"].(float64)), int(d["pilots"].(map[string]any)["outstanding"].(float64))
	if wanted := int(d["pilots_wanted"].(float64)); out != 8 || target != 21 || wanted != defaultUnsentBuffer {
		t.Fatalf("8 pilots disconnected: target %d, outstanding %d, wanted %d", target, out, wanted)
	}
}
