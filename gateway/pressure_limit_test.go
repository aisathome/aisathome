// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/aisathome/aisathome/gateway/internal/capacity"
	"github.com/aisathome/aisathome/protocol"
)

// limitRig: lab publishes its queue (unless private) and has 34 open tasks; 7 nodes of one slot are online,
// 8 runner workers hold a task and 4 wait at their slot gate (the runners admit 1 session per slot, and
// up to 2 per slot when one idles); the boinc connector asks for its demand, with sessions_per_slot sps.
func limitRig(t *testing.T, sps int, private bool) *pilotRig {
	t.Helper()
	r := newPilotRig(t, func(c *Config) {
		c.Projects[0].PublicQueue = !private
		c.Connectors[0].MaxPilots, c.Connectors[0].MintPerHour, c.Connectors[0].SessionsPerSlot = 15, 20, sps
		c.NodeTokens = map[string]NodeToken{"home-token": {Operator: "owner"}}
	})
	for i := range 7 {
		r.g.addNodeForTest(&nodeConn{id: fmt.Sprintf("home%d", i), token: "home-token", operator: "owner", closed: make(chan struct{}),
			models: []protocol.ModelInfo{{Name: "m", Roles: []string{"deep"}, Slots: 1}}})
	}
	r.openTasks(34)
	tr := &taskRig{t: t, g: r.g}
	for i := range 12 {
		body := map[string]any{"worker": fmt.Sprintf("run%d", i), "lease_seconds": 3600}
		code := http.StatusOK
		if i >= 8 {
			body, code = map[string]any{"worker": fmt.Sprintf("run%d", i), "waiting": true}, http.StatusNoContent
		}
		if w, _ := tr.call("POST", "/v1/projects/lab/tasks/claim", testProjectKey, body); w.Code != code {
			t.Fatalf("claim %v: HTTP %d %s", body, w.Code, w.Body)
		}
	}
	r.asks()
	return r
}

// The incident: 12 runner workers, 7 slots online, the runners' gate at 1 session per slot, the
// demand at 2. Its 7 × 2 = 14 sessions cover the 12 workers, so no pilot is wanted while 4 workers wait and
// 26 tasks are queued: "now" names it. At 1 session per slot the same load wants pilots.
func TestPressureLimitGateNoPilotWanted(t *testing.T) {
	t.Parallel()
	r := limitRig(t, 2, false)
	s := r.g.connCfgs.Load().publicNow(r.g)
	p := s.Pilots
	if s.QueuedTasks != 26 || s.LeasedTasks != 8 || s.Workers != 12 || s.WorkersWaiting != 4 || s.WorkersIdle != 0 ||
		p == nil || p.Connectors != 2 || p.Asking != 1 || p.SessionsPerSlot != 2 || p.SlotsOnline != 7 || p.Sessions != 12 ||
		p.Needed != 0 || p.Wanted != 0 {
		t.Fatalf("now: %+v pilots %+v", s, p)
	}
	if s.Limit != capacity.GateNoPilotWanted {
		t.Fatalf("limit %s: %s", s.Limit, s.LimitReason)
	}
	r = limitRig(t, 1, false)
	s = r.g.connCfgs.Load().publicNow(r.g)
	if p := s.Pilots; p.Needed != 5 || p.Target != 5 || p.Wanted != 2 || s.Limit != capacity.PilotsComing { // unsent_buffer 2
		t.Fatalf("sessions_per_slot 1: %s (%s), pilots %+v", s.Limit, s.LimitReason, p)
	}
	// The pilots created and left unsent for pilotUnsentStale: no machine takes them.
	r.create()
	r.create()
	r.advance(pilotUnsentStale)
	tr := &taskRig{t: t, g: r.g}
	stillWaiting := func() { // the waiting workers say so again, as they do every minute
		for i := 8; i < 12; i++ {
			tr.call("POST", "/v1/projects/lab/tasks/claim", testProjectKey, map[string]any{"worker": fmt.Sprintf("run%d", i), "waiting": true})
		}
	}
	stillWaiting()
	r.asks()
	s = r.g.connCfgs.Load().publicNow(r.g)
	if s.Limit != capacity.UnsentNotTaken || s.Pilots.UnsentStale != 2 {
		t.Fatalf("pilots left unsent: %s (%s), pilots %+v", s.Limit, s.LimitReason, s.Pilots)
	}
	// The connector stops asking (its bridge is down).
	r.advance(connectorLiveFor)
	stillWaiting()
	if s = r.g.connCfgs.Load().publicNow(r.g); s.Limit != capacity.ConnectorNotAsking || s.Pilots.Asking != 0 {
		t.Fatalf("the connector quiet: %s, pilots %+v", s.Limit, s.Pilots)
	}
}

// max_pilots below what the waiting workers need binds before anything else of the pilots.
func TestPressureLimitMaxPilots(t *testing.T) {
	t.Parallel()
	r := limitRig(t, 1, false)
	r.g.connCfgs.Load().byID["boinc"].MaxPilots = 3
	s := r.g.connCfgs.Load().publicNow(r.g)
	if s.Limit != capacity.MaxPilots || s.Pilots.Needed != 5 || s.Pilots.Target != 3 || s.Pilots.CappedBy != "max_pilots" {
		t.Fatalf("%s (%s), pilots %+v", s.Limit, s.LimitReason, s.Pilots)
	}
}

// A project that keeps its queue private is in no count of "now", and while its agents may use pilots the
// pilots' numbers, which move with its work, are not published either; its connector is still answered its
// demand.
func TestPressureLimitPrivateQueue(t *testing.T) {
	t.Parallel()
	r := limitRig(t, 1, true)
	r.create()
	s := r.g.connCfgs.Load().publicNow(r.g)
	if s.QueuedTasks != 0 || s.Workers != 0 || s.Pilots != nil || s.Limit != capacity.QueueEmpty {
		t.Fatalf("now: %+v pilots %+v", s, s.Pilots)
	}
	d := r.want(200, "GET", "/v1/connectors/boinc/demand", testConnectorKey, nil)
	if sci := d["science"].(map[string]any); sci["pilots"].(float64) != 5 {
		t.Fatalf("the connector's demand: %v", d)
	}
}

// Tasks queued while every worker holds one: the runners; a worker that claims and gets none: idle.
func TestPressureLimitRunners(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, func(c *Config) { c.Projects[0].PublicQueue, c.Projects[1].PublicQueue = true, true })
	r.openTasks(3)
	tr := &taskRig{t: t, g: r.g}
	tr.call("POST", "/v1/projects/lab/tasks/claim", testProjectKey, map[string]any{"worker": "a", "lease_seconds": 3600})
	if s := r.g.connCfgs.Load().publicNow(r.g); s.Limit != capacity.Runners || s.QueuedTasks != 2 || s.Workers != 1 {
		t.Fatalf("%+v", s)
	}
	// A worker of another project with nothing queued idles: lab's workers cannot take its place.
	tr.call("POST", "/v1/projects/other/tasks/claim", otherProjectKey, map[string]any{"worker": "o"})
	if s := r.g.connCfgs.Load().publicNow(r.g); s.Limit != capacity.Runners || s.Workers != 2 || s.WorkersIdle != 0 {
		t.Fatalf("an idle worker of another project: %+v", s)
	}
	tr.call("POST", "/v1/projects/lab/tasks/claim", testProjectKey, map[string]any{"worker": "b", "kinds": []string{"other"}})
	if s := r.g.connCfgs.Load().publicNow(r.g); s.Limit != capacity.WorkersIdle || s.WorkersIdle != 1 {
		t.Fatalf("%+v", s)
	}
}
