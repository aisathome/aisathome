// SPDX-License-Identifier: Apache-2.0
package e2e

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aisathome/aisathome/boinc/bridge"
	"github.com/aisathome/aisathome/gateway"
	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/protocol"
)

// A failed model check has consequences that stick, through BOINC, end to end: a pilot that BOINC
// sent to host 11 serves another model; with withholding on, the gateway's model check holds the
// pilot and withholds its credit, and holds host 11. Once the credit is final the bridge writes
// "withheld" into the credit file and the validator marks the result invalid, granting nothing. The
// next pilot BOINC sends to host 11 is ended at its bind (its credential refused, its credit
// withheld) and serves nothing; the account behind the BOINC user sees the hold on its page, the
// admins on the ops page. node-clear of the first pilot lifts the hold, and host 11 is bound again.
func TestModelCheckHoldsTheBOINCHostEndToEnd(t *testing.T) {
	t.Parallel()
	clk := &e2eClock{}
	var offset atomic.Int64 // the model check's clock runs ahead by this much: past its 3 days of observing
	entry, ref := mcReference(t)
	wrong := httptest.NewServer(&mcEngine{ref: ref, skew: true})
	t.Cleanup(wrong.Close)
	a := newAcctRigNodes(t, 100, nil, func(c *gateway.Config) {
		c.Projects = []gateway.Project{{ID: "lab", KeySHA256: []string{sha(pilotSciKey)}, AgentOK: true, PilotProbationOK: true}}
		c.Connectors = []gateway.Connector{{ID: "boinc", KeySHA256: []string{sha(connectorKey)}, MaxPilots: 5,
			Accounts: &gateway.ConnectorAccounts{Name: "BOINC", AttachURL: "https://boinc.site.test/proj/", AddressDomain: "nomail.site.test"}}}
		c.QueueTimeoutSec = 2
		c.PilotsNow = clk.now
		c.ModelCheck = &gateway.ModelCheckConfig{Enabled: true, References: []gateway.ModelCheckReference{entry},
			Tick: 10 * time.Millisecond, Interval: 20 * time.Millisecond, Recheck: 20 * time.Millisecond, Withhold: true,
			PilotIdle: 100 * time.Hour, // the check's clock runs 72 hours ahead of the pilot's connection
			Now:       func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }}
	})
	offset.Store(int64(gateway.ModelCheckObserveFirst + time.Minute))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sim := newBoincSim()
	creditDir := filepath.Join(t.TempDir(), "credit")
	sim.creditDir = creditDir
	cfg := bridge.Config{Gateway: a.gw.URL, Connector: "boinc", KeyFile: "unused", Batch: 1,
		PilotGateway: "ws" + strings.TrimPrefix(a.gw.URL, "http") + "/v1/node/connect", ProjectDir: t.TempDir(),
		Model:     bridge.RemoteFile{URL: "https://models.test/m.gguf", NBytes: 1, MD5: strings.Repeat("0", 32)},
		CreditDir: creditDir, WebURL: "http://boinc.test/proj/", Validator: "bin/pilot_validator", MaxGrantedCredit: 150000}
	b, err := bridge.New(cfg, connectorKey, sim, sim, sim, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	b.Now = clk.now
	// Science waiting (two sessions, no GPU): the demand wants a pilot whenever none serves.
	for i := 0; i < 2; i++ {
		task := map[string]any{"id": fmt.Sprintf("T-%d", i), "kind": "other", "created_by": "owner", "spec": map[string]any{"task": i}}
		if code, out := taskCall(t, a, "POST", "/v1/projects/lab/tasks", pilotSciKey, task); code != 201 {
			t.Fatalf("task: %d %v", code, out)
		}
		if code, out := taskCall(t, a, "POST", "/v1/projects/lab/tasks/claim", pilotSciKey, map[string]any{"worker": fmt.Sprintf("w%d", i)}); code != 200 {
			t.Fatalf("claim: %d %v", code, out)
		}
	}
	// nextPilot has the bridge make a pilot and BOINC send it to host 11 of user 5; it returns the
	// pilot's id and credential.
	nextPilot := func() (string, string) {
		t.Helper()
		before := map[string]bool{}
		for id := range sim.works {
			before[id] = true
		}
		if err := b.Demand(ctx); err != nil {
			t.Fatal(err)
		}
		var id string
		for w := range sim.works {
			if !before[w] {
				id = w
			}
		}
		if id == "" {
			t.Fatalf("no new work unit: %v", sim.works)
		}
		sim.setJob(id, bridge.Job{HasResult: true, ServerState: bridge.ServerStateInProgress, User: 5, Host: 11, Sent: clk.now()})
		if err := b.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		return id, strings.TrimSpace(string(sim.staged[sim.works[id]]))
	}
	runPilot := func(cred string) *node.Agent {
		ag := node.New(node.Config{Token: cred, GatewayURL: "ws" + strings.TrimPrefix(a.gw.URL, "http") + "/v1/node/connect",
			Upstream: wrong.URL, HealthInterval: 50 * time.Millisecond,
			Models: []protocol.ModelInfo{{Name: mcModel, Roles: []string{"deep"}, Slots: 1, Ctx: 32768}}}, quiet(t))
		go ag.Run(ctx)
		return ag
	}

	// 1. The pilot on host 11 serves another model: the check holds it, withholds its credit and
	// holds host 11.
	first, cred := nextPilot()
	if p := a.pilotRecord(t, first); p["state"] != gateway.PilotBound || p["host"] != "11" {
		t.Fatalf("the first pilot: %v", p)
	}
	ag := runPilot(cred)
	defer func() {
		if t.Failed() {
			st, _ := a.g.ModelCheckSnapshot()
			_, s := st.Record(first)
			t.Logf("model check: %+v nodes %d", s, a.g.NodeCount())
		}
	}()
	waitUntil(t, "the model check to hold the pilot", func() bool {
		st, _ := a.g.ModelCheckSnapshot()
		_, s := st.Record(first)
		return s != nil && !s.HeldAt.IsZero()
	})
	waitUntil(t, "its credit withheld and its host held", func() bool {
		return a.pilotRecord(t, first)["withheld"] == "model check" && a.store.Refresh() == nil && len(a.store.HostHolds(clk.now())) == 1
	})
	if h := a.store.HostHolds(clk.now())[0]; h.Kind != gateway.HoldHost || h.ID != "11" || h.Pilot != first || h.Until == nil {
		t.Fatalf("host hold: %+v", h)
	}

	// 2. BOINC has its result (it ended idle, exit 0); a day later the credit is final and withheld:
	// the bridge writes "withheld", the validator marks the result invalid and grants nothing.
	sim.setJob(first, bridge.Job{HasResult: true, ServerState: bridge.ServerStateOver, Outcome: bridge.OutcomeSuccess, User: 5, Host: 11})
	if err := b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	ag.Leave("pilot: idle", 2*time.Second)
	clk.add(25 * time.Hour)
	if err := b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(creditDir, first)); err != nil || string(raw) != "withheld model check\n" {
		t.Fatalf("credit file %q %v", raw, err)
	}
	if j := sim.jobs[first]; j.ValidateState != bridge.ValidateStateInvalid || len(sim.valid) != 1 {
		t.Fatalf("validated %v, state %d: want invalid, once", sim.valid, j.ValidateState)
	}

	// 3. The next pilot BOINC sends to host 11 (within the 72 hours): ended at its bind, never serves.
	second, cred2 := nextPilot()
	if p := a.pilotRecord(t, second); p["state"] != gateway.PilotEnded || p["end_reason"] != "host held: model-check" ||
		p["withheld"] != "host held: model-check" {
		t.Fatalf("a pilot sent to the held host: %v", p)
	}
	ag2 := runPilot(cred2)
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if n := a.g.NodeCount(); n != 0 {
			t.Fatalf("%d nodes: the held host's pilot connected", n)
		}
	}
	if p := a.pilotRecord(t, second); p["connections"] != 0.0 {
		t.Fatalf("the held host's pilot connected %v times", p["connections"])
	}
	ag2.Leave("pilot: idle", time.Second)

	// 4. The person behind BOINC user 5 claims it and sees the hold in plain words; admins see it on the
	// ops page.
	acctKey := strings.Repeat("5e", 16)
	sim.addUser(5, acctKey, "h")
	s, _ := a.signIn(t, 7)
	a.post(t, "/account/connectors/boinc/claim", s, url.Values{"key": {acctKey}}.Encode())
	if err := b.Requests(ctx); err != nil {
		t.Fatal(err)
	}
	_, page := a.get(t, "/account", s)
	if !strings.Contains(page, "Your BOINC host 11 gets no new tasks") || !strings.Contains(page, "failed a check") ||
		!strings.Contains(page, "data-withheld") || strings.Contains(page, "model-check") {
		t.Errorf("the account page does not say that host 11 is held, in plain words")
	}
	admin, _ := a.signIn(t, 1)
	if _, ops := a.get(t, "/account/ops?tab=nodes", admin); !strings.Contains(ops, `data-host-hold="boinc/host/11"`) {
		t.Errorf("the ops page does not list the held host")
	}

	// 5. node-clear of the first pilot (the operator's CLI, on the accounts file) lifts the host's hold:
	// BOINC's next pilot for host 11 is bound and connects.
	if err := a.store.ClearNode(first); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the gateway to read the cleared hold", func() bool {
		_, ops := a.get(t, "/account/ops?tab=nodes", admin)
		return !strings.Contains(ops, `data-host-hold="boinc/host/11"`)
	})
	third, cred3 := nextPilot()
	if p := a.pilotRecord(t, third); p["state"] != gateway.PilotBound {
		t.Fatalf("after the clear: %v", p)
	}
	runPilot(cred3)
	waitUntil(t, "the third pilot to connect", func() bool { return a.g.NodeCount() == 1 })
}
