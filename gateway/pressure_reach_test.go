// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"testing"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

// reachRig: lab publishes its queue and lets its agents use pilots; the boinc connector brings up to 10
// pilots (20 an hour, 2 sessions a slot, as the deadlock was seen: 29 open tasks, 2 slots online).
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
	// 10 pilots can come, 2 sessions each: min(29, 4 + 20).
	if s := now(); s.Demand != 2 || s.PilotSlots != 10 || s.Reach != 24 {
		t.Fatalf("the connector asks: %+v", s)
	}
	// Created and bound pilots are on their way: they still count, within max_pilots.
	id, _ := r.create()
	r.create()
	r.bind(id, "5")
	if s := now(); s.PilotSlots != 10 || s.Reach != 24 {
		t.Fatalf("one unsent, one bound: %+v", s)
	}
	// A connected pilot is a slot online, no longer one that can come.
	r.connectPilot("6")
	if s := now(); s.PilotSlots != 9 || s.Reach != 2*3+2*9 {
		t.Fatalf("one pilot connected: %+v", s)
	}
	// The connector stops asking (its bridge is down): no pilot comes.
	r.advance(connectorLiveFor)
	if s := now(); s.PilotSlots != 0 || s.Reach != 6 {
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
	if s := now(); s.PilotSlots != 10 || s.Reach != 24 {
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
	if s := now(); s.PilotSlots != 10 || s.Reach != 24 {
		t.Fatalf("the unsent pilot taken: %+v", s)
	}
	// One that is bound and never connects (unconnected) holds its place under max_pilots and is not coming.
	r.advance(pilotConnectWindow)
	r.asks()
	if s := now(); s.PilotSlots != 9 || s.Reach != 4+18 {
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
	if s := now(); s.PilotSlots != 10 {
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
	if s := now(); s.PilotSlots != 10 || s.Reach != 24 {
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
	if s := now(); s.PilotSlots != 10 || s.Reach != 24 {
		t.Fatalf("a pilot taken: %+v", s)
	}
}

// What bounds the pilots that can come: max_pilots, mint_per_hour, the spend cap, the project's rules
// and its tasks.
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
		if s := now(); s.PilotSlots != 0 || s.Reach != 8 { // the two pilots are slots online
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
		if s := now(); s.PilotSlots != 10 || s.Reach != 7 {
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
