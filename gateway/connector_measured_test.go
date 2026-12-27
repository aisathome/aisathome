// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/capacity"
	"github.com/aisathome/aisathome/protocol"
)

// measuredRig is the incident at production values: lab publishes its queue and has 34 open tasks; 7 nodes
// of one slot are online and busy with lab's requests; 12 runner workers, 8 holding a task and 4 waiting
// at their slot gate (the runners admit 1 session per slot); the boinc connector has max_pilots 15 and
// mint_per_hour 20, as in production, with mod's changes. The sampler has measured the sessions per slot
// once unless fresh.
func measuredRig(t *testing.T, mod func(*Connector), fresh bool) *pilotRig {
	t.Helper()
	r := newPilotRig(t, func(c *Config) {
		c.Projects[0].PublicQueue = true
		c.Connectors[0].MaxPilots, c.Connectors[0].MintPerHour = 15, 20
		mod(&c.Connectors[0])
		c.NodeTokens = map[string]NodeToken{"home-token": {Operator: "owner"}}
	})
	for i := range 7 {
		r.g.addNodeForTest(&nodeConn{id: fmt.Sprintf("home%d", i), token: "home-token", operator: "owner", closed: make(chan struct{}),
			models: []protocol.ModelInfo{{Name: "m", Roles: []string{"deep"}, Slots: 1}}, inflight: 1, projects: map[string]int{"lab": 1}})
	}
	r.openTasks(34)
	tr := &taskRig{t: t, g: r.g}
	for i := range 12 {
		body, code := map[string]any{"worker": fmt.Sprintf("run%d", i), "lease_seconds": 3600}, http.StatusOK
		if i >= 8 {
			body, code = map[string]any{"worker": fmt.Sprintf("run%d", i), "waiting": true}, http.StatusNoContent
		}
		if w, _ := tr.call("POST", "/v1/projects/lab/tasks/claim", testProjectKey, body); w.Code != code {
			t.Fatalf("claim %v: HTTP %d %s", body, w.Code, w.Body)
		}
	}
	if !fresh {
		r.g.press.sample(r.g.pressureNow(nil), r.clock()) // as the sampler does every 10 s
	}
	return r
}

// The incident as a table: 12 workers at a gate of 1 session per slot, 7 slots online. sessions_per_slot 2
// set by hand counts 7 × 2 = 14 sessions online for the 12 workers and wants no pilot; measured mode reads
// 8 leased tasks on 7 busy slots (1.14, times the target 0.85: 0.97) and wants 6. pilots_wanted is that
// within unsent_buffer: production's 2 offers 2 now and the rest as machines take them.
func TestPilotDemandMeasuredIncident(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name                 string
		mod                  func(*Connector)
		fresh                bool
		used                 float64
		pilots, wanted       int
		configured, measured int // the pilots each mode would want, in the answer either way
	}{
		{"configured 2 (by hand)", func(c *Connector) { c.SessionsPerSlot = 2 }, false, 2, 0, 0, 0, 6},
		{"configured 1 (measured: 1 at most, × 0.85)", func(c *Connector) { c.SessionsPerSlot = 1 }, false, 1, 5, 2, 5, 8},
		{"measured, ceiling 2", func(c *Connector) { c.SessionsPerSlot, c.SessionsPerSlotMode = 2, "measured" }, false, 0.971, 6, 2, 0, 6},
		{"measured, unsent_buffer 8", func(c *Connector) {
			c.SessionsPerSlot, c.SessionsPerSlotMode, c.UnsentBuffer = 2, "measured", 8
		}, false, 0.971, 6, 6, 0, 6},
		{"measured, target 1", func(c *Connector) {
			c.SessionsPerSlot, c.SessionsPerSlotMode, c.TargetUtilisation, c.UnsentBuffer = 2, "measured", 1, 8
		}, false, 1.143, 4, 4, 0, 4},
		{"measured, before a sample: 1 × 0.85", func(c *Connector) {
			c.SessionsPerSlot, c.SessionsPerSlotMode, c.UnsentBuffer = 2, "measured", 8
		}, true, 0.85, 8, 8, 0, 8},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := measuredRig(t, c.mod, c.fresh)
			d := r.want(200, "GET", "/v1/connectors/boinc/demand", testConnectorKey, nil)
			sci := d["science"].(map[string]any)
			n := func(k string) int { return int(sci[k].(float64)) }
			if sci["sessions_per_slot_used"].(float64) != c.used || n("sessions") != 12 || n("slots_online") != 7 ||
				n("pilots") != c.pilots || int(d["pilots_wanted"].(float64)) != c.wanted ||
				n("pilots_configured") != c.configured || n("pilots_measured") != c.measured {
				t.Fatalf("demand: %v", d)
			}
			// reach counts by the same sessions per slot: the 7 slots online and, of the 15 pilots that can
			// come, the headroom (7, or the unsent_buffer of 8 where that is set: none is on its way yet)
			s := r.g.connCfgs.Load().publicNow(r.g)
			head := max(defaultReachHeadroom, r.g.connCfgs.Load().byID["boinc"].UnsentBuffer)
			if want := int(math.Round(c.used * float64(7+head))); s.Reach != min(want, 34) || s.PilotSlots != head ||
				s.PilotSlotsMax != 15 || s.Pilots.SessionsPerSlotUsed != c.used {
				t.Fatalf("reach %d, want %d; pilots %+v", s.Reach, want, s.Pilots)
			}
		})
	}
}

// A lagging average (2 sessions a slot, from an hour when sessions spent most of their time in their
// tools) is bounded by what is observed now while workers wait at their gate.
func TestPilotDemandMeasuredWaitingCorrection(t *testing.T) {
	t.Parallel()
	r := measuredRig(t, func(c *Connector) { c.SessionsPerSlot, c.SessionsPerSlotMode, c.UnsentBuffer = 3, "measured", 8 }, true)
	t0 := r.clock().Add(-time.Minute)
	r.g.press.meter.Observe(14, 7, 7, 0, t0) // the average: 2
	r.g.press.sample(r.g.pressureNow(nil), r.clock())
	if rd := r.g.press.reading(); rd.Average < 1.9 || rd.Waiting != 4 {
		t.Fatalf("reading %+v", rd)
	}
	d := r.want(200, "GET", "/v1/connectors/boinc/demand", testConnectorKey, nil)
	if sci := d["science"].(map[string]any); sci["sessions_per_slot_measured"].(float64) != 1.143 || sci["pilots"].(float64) != 6 {
		t.Fatalf("demand: %v", d)
	}
	if got := capacity.Measured(r.g.press.reading(), 3); math.Abs(got-8.0/7) > 1e-9 {
		t.Fatalf("measured %v", got)
	}
}

// POST /hosts: the connector's report of the machines that asked it for work, counts only, checked; "now"
// shows it, and names no_eligible_hosts when pilots wait unsent and no idle machine fits.
func TestConnectorHosts(t *testing.T) {
	t.Parallel()
	r := measuredRig(t, func(c *Connector) { c.SessionsPerSlot = 1 }, false)
	post := func(code int, body any) {
		t.Helper()
		if w, _ := r.call("POST", "/v1/connectors/boinc/hosts", testConnectorKey, body, ""); w.Code != code {
			t.Fatalf("%v: HTTP %d %s, want %d", body, w.Code, w.Body, code)
		}
	}
	for _, bad := range []map[string]any{
		{"window_minutes": 0, "asked": 0, "busy": 0, "eligible_idle": 0, "ineligible": map[string]int{}},
		{"window_minutes": 15, "asked": 3, "busy": 1, "eligible_idle": 1, "ineligible": map[string]int{}}, // does not add up
		{"window_minutes": 15, "asked": 1, "busy": 0, "eligible_idle": 0, "ineligible": map[string]int{"GPU": 1}},
		{"window_minutes": 15, "asked": 0, "busy": 0, "eligible_idle": 0, "ineligible": map[string]int{}, "hosts": []string{"h1"}},
	} {
		post(http.StatusBadRequest, bad)
	}
	if w, _ := r.call("POST", "/v1/connectors/boinc/hosts", "wrong-key", map[string]any{}, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("another key: HTTP %d", w.Code)
	}
	r.create()
	r.create()
	r.advance(pilotUnsentStale)
	tr := &taskRig{t: t, g: r.g}
	for i := 8; i < 12; i++ {
		tr.call("POST", "/v1/projects/lab/tasks/claim", testProjectKey, map[string]any{"worker": fmt.Sprintf("run%d", i), "waiting": true})
	}
	r.asks()
	if s := r.g.connCfgs.Load().publicNow(r.g); s.Limit != capacity.UnsentNotTaken || s.Pilots.Hosts != nil {
		t.Fatalf("no report: %s (%s)", s.Limit, s.LimitReason)
	}
	post(http.StatusNoContent, map[string]any{"window_minutes": 15, "asked": 5, "busy": 2, "eligible_idle": 0,
		"ineligible": map[string]int{"gpu_memory": 2, "platform": 1}})
	s := r.g.connCfgs.Load().publicNow(r.g)
	if s.Limit != capacity.NoEligibleHosts || s.Pilots.Hosts == nil || s.Pilots.Hosts.Asked != 5 || s.Pilots.Hosts.Ineligible["platform"] != 1 {
		t.Fatalf("a report: %s (%s), hosts %+v", s.Limit, s.LimitReason, s.Pilots.Hosts)
	}
	r.advance(hostReportFresh)
	if s := r.g.connCfgs.Load().publicNow(r.g); s.Pilots.Hosts != nil {
		t.Fatalf("a report %s old: %+v", hostReportFresh, s.Pilots.Hosts)
	}
}
