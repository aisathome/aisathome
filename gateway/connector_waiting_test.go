// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/taskq"
	"github.com/aisathome/aisathome/protocol"
)

// A worker waiting at its runner's slot gate (a claim with waiting) counts as a session that could
// run, so the demand asks for pilots while the GPUs online are full; the claim leases nothing.
// The case seen on 2026-11-29: 46 open tasks, 2 slots busy with 4 leased tasks (sessions_per_slot
// 2), the other workers held back by their gate, and no pilot wanted.
func TestPilotDemandGateWaiting(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, func(c *Config) {
		c.Connectors[0].MaxPilots, c.Connectors[0].MintPerHour, c.Connectors[0].UnsentBuffer = 4, 20, 8
		c.NodeTokens = map[string]NodeToken{"home-token": {Operator: "owner"}}
	})
	demand := func() map[string]any { return r.want(200, "GET", "/v1/connectors/boinc/demand", testConnectorKey, nil) }
	num := func(m map[string]any, k string) int { return int(m[k].(float64)) }
	tr := &taskRig{t: t, g: r.g}
	for i := range 46 {
		tr.call("POST", "/v1/projects/lab/tasks", testProjectKey, newTask(fmt.Sprintf("T%02d", i), "p2m-v7"))
	}
	for i := range 2 {
		r.g.addNodeForTest(&nodeConn{id: fmt.Sprintf("home%d", i), token: "home-token", operator: "owner",
			models: []protocol.ModelInfo{{Name: "m", Slots: 1}}})
	}
	for i := range 4 { // the gate's per_slot 2 × 2 slots
		if w, _ := tr.call("POST", "/v1/projects/lab/tasks/claim", testProjectKey,
			map[string]any{"worker": fmt.Sprintf("run%d", i), "lease_seconds": 3600}); w.Code != http.StatusOK {
			t.Fatalf("claim: HTTP %d %s", w.Code, w.Body)
		}
	}
	d := demand()
	sci := d["science"].(map[string]any)
	if num(sci, "sessions") != 4 || num(sci, "pilots") != 0 || num(d, "pilots_wanted") != 0 {
		t.Fatalf("only the leasing workers seen: %v", d)
	}
	wait := func(worker string) {
		t.Helper()
		w, _ := tr.call("POST", "/v1/projects/lab/tasks/claim", testProjectKey, map[string]any{"worker": worker, "waiting": true})
		if w.Code != http.StatusNoContent {
			t.Fatalf("waiting claim: HTTP %d %s", w.Code, w.Body)
		}
	}
	for i := 4; i < 10; i++ {
		wait(fmt.Sprintf("run%d", i))
	}
	_, list := tr.call("GET", "/v1/projects/lab/tasks?state=leased", testProjectKey, nil)
	if n := len(list["tasks"].([]any)); n != 4 {
		t.Fatalf("a waiting claim leased a task: %d leased", n)
	}
	// 10 workers: 10 sessions, 4 served by the 2 slots online, 6 left → 3 pilots.
	d = demand()
	sci = d["science"].(map[string]any)
	if num(sci, "open_tasks") != 46 || num(sci, "runner_workers") != 10 || num(sci, "runner_workers_waiting") != 6 ||
		num(sci, "sessions") != 10 || num(sci, "slots_online") != 2 || num(sci, "pilots") != 3 ||
		num(d, "target") != 3 || num(d, "pilots_wanted") != 3 {
		t.Fatalf("6 workers waiting at the gate: %v", d)
	}
	// 10 waiting: 14 sessions, 5 pilots, capped at max_pilots 4.
	for i := 10; i < 14; i++ {
		wait(fmt.Sprintf("run%d", i))
	}
	d = demand()
	if num(d["science"].(map[string]any), "pilots") != 5 || num(d, "target") != 4 || d["capped_by"] != "max_pilots" ||
		num(d, "pilots_wanted") != 4 {
		t.Fatalf("10 workers waiting at the gate, max_pilots 4: %v", d)
	}
	// A waiting worker that then claims is a leasing worker, no longer waiting.
	if w, _ := tr.call("POST", "/v1/projects/lab/tasks/claim", testProjectKey,
		map[string]any{"worker": "run4", "lease_seconds": 3600}); w.Code != http.StatusOK {
		t.Fatalf("claim: HTTP %d %s", w.Code, w.Body)
	}
	if sci := demand()["science"].(map[string]any); num(sci, "runner_workers") != 14 || num(sci, "runner_workers_waiting") != 9 {
		t.Fatalf("after run4 claimed: %v", sci)
	}
	// Gone for more than taskq.WorkerFresh: the waiting workers no longer count; the leasing ones do.
	r.advance(taskq.WorkerFresh - time.Second)
	if sci := demand()["science"].(map[string]any); num(sci, "runner_workers_waiting") != 9 {
		t.Fatalf("waiting workers %s after their last word: %v", taskq.WorkerFresh-time.Second, sci)
	}
	wait("run5") // still there
	r.advance(2 * time.Second)
	d = demand()
	sci = d["science"].(map[string]any)
	if num(sci, "runner_workers") != 6 || num(sci, "runner_workers_waiting") != 1 || num(sci, "sessions") != 6 ||
		num(sci, "pilots") != 1 {
		t.Fatalf("the waiting workers gone for over %s, but run5: %v", taskq.WorkerFresh, d)
	}
}

// A claim with waiting takes the worker only; the flag belongs to a claim.
func TestTaskClaimWaitingRequest(t *testing.T) {
	t.Parallel()
	r := newTaskRig(t, t.TempDir())
	r.create("Ta", "p2m-v7")
	for _, body := range []map[string]any{
		{"waiting": true},
		{"worker": "w", "waiting": true, "task": "Ta"},
		{"worker": "w", "waiting": true, "kinds": []string{"p2m-v7"}},
		{"worker": "w", "waiting": true, "lease_seconds": 600},
		{"worker": "w", "waiting": true, "hold_seconds": 0},
	} {
		if w, _ := r.call("POST", tasksPath+"/claim", testProjectKey, body); w.Code != http.StatusBadRequest {
			t.Errorf("%v: HTTP %d %s", body, w.Code, w.Body)
		}
	}
	if w, _ := r.call("POST", tasksPath+"/claim", otherProjectKey, map[string]any{"worker": "w", "waiting": true}); w.Code != http.StatusForbidden {
		t.Errorf("another project's key: HTTP %d %s", w.Code, w.Body)
	}
	w, body := r.call("POST", tasksPath+"/claim", testProjectKey, map[string]any{"worker": "w", "waiting": false})
	if w.Code != http.StatusOK {
		t.Fatalf("waiting false is a claim: HTTP %d %s", w.Code, w.Body)
	}
	lease := body["lease"].(map[string]any)["id"].(string)
	if w, _ := r.call("POST", tasksPath+"/Ta/heartbeat", testProjectKey, map[string]any{"worker": "w", "lease": lease, "waiting": true}); w.Code != http.StatusBadRequest {
		t.Errorf("heartbeat with waiting: HTTP %d %s", w.Code, w.Body)
	}
	if w, _ := r.call("POST", tasksPath+"/Ta/cancel", testProjectKey, map[string]any{"reason": "x", "waiting": true}); w.Code != http.StatusBadRequest {
		t.Errorf("cancel with waiting: HTTP %d %s", w.Code, w.Body)
	}
}
