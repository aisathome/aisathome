// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node/modelcheck"
	"github.com/aisathome/aisathome/protocol"
	"github.com/coder/websocket"
)

// slowProbeRig is probeRig with a mean of a day between probe prompts: a node's first prompt would
// come hours after it connected. Its draw of a stay's count is always 0: a pilot's due probe takes its
// first slot at its connection, and stays at once when it finds no slot (TestModelCheckStayDraw draws).
func slowProbeRig(t *testing.T) (*Gateway, *time.Time) {
	t.Helper()
	entry, _ := testMCRef(t, 20)
	now := new(time.Time)
	*now = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	mc := testChecker(t, ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry},
		Interval: 24 * time.Hour, Recheck: 24 * time.Hour, Now: func() time.Time { return *now }}, "")
	mc.drawStay = func() int { return 0 }
	return withRoutingForTest(&Gateway{mc: mc, log: quietLog()}), now
}

// hostPilot is probeNode's pilot, bound to BOINC host host.
func hostPilot(t *testing.T, g *Gateway, id, host string, since time.Time) *nodeConn {
	t.Helper()
	n := probeNode(t, g, id, id, since)
	g.editRoutingForTest(func(*routingView) { n.connector, n.extHost = "boinc", host })
	return n
}

// firstClaim, startFirst and firstProbe run a pilot's probe at its connection as the handshake does.
func firstClaim(g *Gateway, n *nodeConn) *mcClaim {
	return g.mc.firstClaim(n, (&nodeHandshake{g: g}).recordHeld(n))
}

func startFirst(g *Gateway, n *nodeConn, c *mcClaim) { (&nodeHandshake{g: g}).probeFirst(n, c) }

func firstProbe(g *Gateway, n *nodeConn) { startFirst(g, n, firstClaim(g, n)) }

// dropped is the probe prompts that record key's node never answered (probeNode's closed connection:
// each probe started).
func dropped(g *Gateway, key string) int {
	g.mc.mu.Lock()
	defer g.mc.mu.Unlock()
	if s := g.mc.st.Nodes[key]; s != nil {
		return s.Dropped
	}
	return 0
}

// A pilot's first probe prompt does not wait the mean delay: at its connection it takes the pilot's first
// slot, also while a request that could use the pilot waits (the gateway is busy); failing that, the
// scheduler sends it at the first free slot. A node that is no pilot waits as before, and a pilot whose
// record has its probe scheduled later gets none at its connection.
func TestModelCheckPilotFirstPrompt(t *testing.T) {
	t.Parallel()
	g, now := slowProbeRig(t)
	g.editRoutingForTest(func(rs *routingView) { rs.waiting[&route{want: "qwen3.8-27b", class: ClassScience}] = struct{}{} })
	p := probeNode(t, g, "p-1", "p-1", *now)
	n := probeNode(t, g, "n-1", "", *now)
	firstProbe(g, p)
	firstProbe(g, n)
	g.bg.Wait()
	if dropped(g, "p-1") != 1 || dropped(g, "n-1") != 0 {
		t.Fatalf("probes at connection: pilot %d, node %d", dropped(g, "p-1"), dropped(g, "n-1"))
	}
	if p.inflight != 0 {
		t.Errorf("the probe's slot was not given back: %d", p.inflight)
	}
	firstProbe(g, p) // a reconnect: its next prompt is a day away
	g.bg.Wait()
	if dropped(g, "p-1") != 1 {
		t.Error("a pilot whose probe is not due was probed at its connection")
	}

	// No slot at its connection: the scheduler's first sight makes the prompt due at once, not a day
	// later; a node that is no pilot gets its at a random time as before.
	g.editRoutingForTest(func(rs *routingView) { rs.waiting = map[*route]struct{}{} })
	q := probeNode(t, g, "p-2", "p-2", *now)
	g.mcTick()
	g.mc.mu.Lock()
	dueP, dueN := g.mc.next["p-2"], g.mc.next["n-1"]
	g.mc.mu.Unlock()
	if !dueP.Equal(*now) || !dueN.After(*now) {
		t.Fatalf("first sight: pilot due %v, node due %v (now %v)", dueP, dueN, *now)
	}
	g.mcTick()
	g.bg.Wait()
	if dropped(g, "p-2") != 1 || dropped(g, "n-1") != 0 || q.inflight != 0 {
		t.Errorf("after the first tick: pilot %d probes, node %d", dropped(g, "p-2"), dropped(g, "n-1"))
	}
}

// A BOINC host's pilots share one record: an unfinished check left by one pilot is continued by the
// host's next, which then has the host's result, as do its earlier pilots. A node that is no pilot keeps
// its own record and drops its unfinished check when it leaves, as before; a node whose id looks like a
// host's key never shares the host's record.
func TestModelCheckHostCarriesOver(t *testing.T) {
	t.Parallel()
	g, now := probeRig(t)
	mc := g.mc
	_, ref := testMCRef(t, 20)
	r := mc.refs["qwen3.8-27b"]
	answer := func(n *nodeConn, prompts ...int) *ModelCheckNode {
		t.Helper()
		mc.mu.Lock()
		defer mc.mu.Unlock()
		s := mc.nodeLocked(n, "qwen3.8-27b", *now)
		for _, i := range prompts {
			res := ref.Results[i]
			g.mcAnswerLocked(n, s, r, mcAnswer{id: res.ID, model: "qwen3.8-27b", set: r, toks: res.Tokens}, true, "", *now)
		}
		return s
	}
	leave := func(n *nodeConn) {
		g.editRoutingForTest(func(rs *routingView) { delete(rs.node, n.id) })
		g.mcTick()
		g.bg.Wait()
	}
	pending := func(key string) int {
		mc.mu.Lock()
		defer mc.mu.Unlock()
		return len(mc.pending[key])
	}

	a := hostPilot(t, g, "p-a", "11", *now)
	sa := answer(a, 0, 1)
	leave(a)
	if pending("host:boinc/11") != 2 {
		t.Fatalf("the host's unfinished check was dropped when its pilot left: %d answers", pending("host:boinc/11"))
	}
	b := hostPilot(t, g, "p-b", "11", now.Add(time.Minute))
	if sb := answer(b, 2, 3); sb != sa || len(sb.Checks) != 1 || sb.Checks[0].Verdict != modelcheck.Pass || sb.Node != "p-b" {
		t.Fatalf("the host's next pilot did not continue its check: same record %v, checks %+v", sb == sa, sb.Checks)
	}
	st, _ := g.ModelCheckSnapshot()
	for _, id := range []string{"p-a", "p-b"} {
		if key, s := st.Record(id); key != "host:boinc/11" || s == nil || len(s.Checks) != 1 {
			t.Errorf("%s: record %q %+v", id, key, s)
		}
	}
	verdicts := map[string]string{}
	for _, m := range HostModelChecks(&st) {
		verdicts[m.Node] = m.Verdict
	}
	if verdicts["p-a"] != MCPass || verdicts["p-b"] != MCPass {
		t.Errorf("host classes: %v", verdicts)
	}
	// The host's third pilot inherits the window: its next prompt comes at the passed node's interval,
	// not at its connection.
	leave(b)
	c := hostPilot(t, g, "p-c", "11", now.Add(2*time.Minute))
	firstProbe(g, c)
	g.bg.Wait()
	if dropped(g, "host:boinc/11") != 0 {
		t.Error("a pilot of a checked host was probed at its connection before its probe was due")
	}

	// A node that is no pilot: its unfinished check goes when it leaves.
	n := probeNode(t, g, "n-1", "", *now)
	answer(n, 0, 1)
	leave(n)
	if pending("n-1") != 0 {
		t.Error("a node's unfinished check was kept after it left")
	}
	// A pilot without a host keeps its own record; a node named like a host's key has its own.
	answer(probeNode(t, g, "p-alone", "p-alone", *now), 4)
	answer(probeNode(t, g, "host:boinc/11", "", *now), 5)
	st, _ = g.ModelCheckSnapshot()
	if s := st.Nodes["p-alone"]; s == nil || len(s.Pilots) != 0 {
		t.Errorf("a pilot without a host: %+v", s)
	}
	if s := st.Nodes["node:host:boinc/11"]; s == nil || s.Node != "host:boinc/11" {
		t.Errorf("a node named like a host: %+v", s)
	}
	if s := st.Nodes["host:boinc/11"]; s == nil || s.Node != "p-c" || len(s.Checks) != 1 || len(s.Pilots) != 3 {
		t.Errorf("the host's record was touched by another node: %+v", s)
	}
}

// A host's record held for one of its pilots stays held while the host is held (its next pilot is not
// taken for a cleared hold), and starts afresh once the host's hold is over.
func TestModelCheckHostRecordHeld(t *testing.T) {
	t.Parallel()
	entry, _ := testMCRef(t, 20)
	r := newPilotRig(t, func(c *Config) {
		c.ModelCheck = &ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}, Tick: time.Hour}
	})
	g, mc := r.g, r.g.mc
	next := &nodeConn{id: "p-next", pilot: "p-next", connector: "boinc", extHost: "11"}
	key := mcKey(next)
	mc.mu.Lock()
	s := &ModelCheckNode{Node: "p-held", HeldAt: r.clock(), Checks: []ModelCheckResult{{Verdict: modelcheck.Fail}}}
	mc.st.Nodes[key] = s
	mc.mu.Unlock()
	if err := g.accounts.HoldHost(HostHold{Connector: "boinc", Kind: HoldHost, ID: "11", Rule: ruleModelCheck, Pilot: "p-held", At: r.clock()}); err != nil {
		t.Fatal(err)
	}
	mc.mu.Lock()
	held := mc.heldLocked(next, key, s, (&nodeHandshake{g: g}).recordHeld(next))
	mc.mu.Unlock()
	if !held || s.HeldAt.IsZero() || len(s.Checks) != 1 {
		t.Fatalf("a held host's record was taken for cleared: held %v, %+v", held, s)
	}
	if err := g.accounts.ClearHostHold("boinc", HoldHost, "11"); err != nil {
		t.Fatal(err)
	}
	mc.mu.Lock()
	held = mc.heldLocked(next, key, s, (&nodeHandshake{g: g}).recordHeld(next))
	mc.mu.Unlock()
	if held || !s.HeldAt.IsZero() || len(s.Checks) != 0 {
		t.Errorf("after the host's hold: held %v, %+v", held, s)
	}
}

// End to end: a pilot's probe at its connection is its first request, and a request that waits for the
// pilot meanwhile does not stop it (it would stop a probe the scheduler started).
func TestModelCheckPilotProbeStays(t *testing.T) {
	t.Parallel()
	entry, _ := testMCRef(t, 20)
	r := newPilotRig(t, func(c *Config) {
		c.ModelCheck = &ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}, Tick: time.Hour}
	})
	r.mu.Lock()
	r.now = time.Now() // mcReserve reads the wall clock against the pilot's deadline
	r.mu.Unlock()
	r.g.mc.drawStay = func() int { return 0 } // its first slot is the probe's
	srv := httptest.NewServer(r.g.Handler())
	defer srv.Close()
	id, cred := r.create()
	r.bind(id, "5")
	r.g.editRoutingForTest(func(rs *routingView) { rs.waiting[&route{want: "qwen3.8-27b", class: ClassScience}] = struct{}{} })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/node/connect",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + cred}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	write := func(m protocol.Msg) { b, _ := json.Marshal(m); c.Write(ctx, websocket.MessageText, b) }
	write(protocol.Msg{Type: protocol.TypeHello, NodeID: id, Protocol: protocol.LegacyVersion,
		Models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Roles: []string{"deep"}, Slots: 1}}})
	msgs := make(chan protocol.Msg, 16)
	go func() {
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				close(msgs)
				return
			}
			var m protocol.Msg
			json.Unmarshal(b, &m)
			msgs <- m
		}
	}()
	var probe protocol.Msg
	for probe.Type != protocol.TypeRequest {
		select {
		case m, ok := <-msgs:
			if !ok {
				t.Fatal("the pilot's connection ended")
			}
			probe = m
		case <-ctx.Done():
			t.Fatal("no request at the pilot's connection")
		}
	}
	if !strings.Contains(string(probe.Body), "secret prompt") {
		t.Fatalf("the pilot's first request is no probe: %s", probe.Body)
	}
	// Longer than a probe the scheduler started would last with a request waiting (it yields each second).
	for wait := time.After(2500 * time.Millisecond); ; { //nolint:forbidigo // must stay below the connection's fixed 20 s context
		select {
		case m := <-msgs:
			if m.Type == protocol.TypeCancel && m.ReqID == probe.ReqID {
				t.Fatal("a waiting request stopped the pilot's probe at its connection")
			}
			continue
		case <-wait:
		}
		break
	}
	write(protocol.Msg{Type: protocol.TypeDone, ReqID: probe.ReqID})
	key := "host:boinc/h5"
	testkit.Eventually(t, "the probe's answer filed for the host", func() bool {
		r.g.mc.mu.Lock()
		defer r.g.mc.mu.Unlock()
		s := r.g.mc.st.Nodes[key]
		return len(r.g.mc.pending[key]) == 1 && s != nil && s.Dropped == 0
	})
}

// A new pilot whose connection's draw is above 0 still gets its first probe at the first tick it is
// routable with a free slot: a tick that saw it while it still registered, before its connection's draw
// or after it, does not put its probe off.
func TestModelCheckPilotRegisteringNotPutOff(t *testing.T) {
	t.Parallel()
	g, now := slowProbeRig(t)
	g.mc.drawStay = func() int { return 2 }
	for _, tc := range []struct {
		id         string
		tickBefore bool // the ticks see it before its connection's draw, else after
	}{{"p-1", true}, {"p-2", false}} {
		p := probeNode(t, g, tc.id, tc.id, *now)
		g.editRoutingForTest(func(*routingView) { p.routing.registering = true })
		if tc.tickBefore {
			g.mcTick() // first sight
			g.mcTick()
		}
		if c := firstClaim(g, p); c != nil {
			t.Fatalf("%s: the connection claimed a slot at a draw of 2", tc.id)
		}
		g.mcTick()
		g.bg.Wait()
		if n := dropped(g, tc.id); n != 0 {
			t.Fatalf("%s: %d probes while it still registered", tc.id, n)
		}
		g.editRoutingForTest(func(*routingView) { p.routing.registering = false })
		g.mcTick()
		g.bg.Wait()
		if dropped(g, tc.id) != 1 || p.inflight != 0 {
			g.mc.mu.Lock()
			next := g.mc.next[tc.id]
			g.mc.mu.Unlock()
			t.Errorf("%s: %d probes once routable, next %v (now %v)", tc.id, dropped(g, tc.id), next, *now)
		}
	}
}

// A tick's miss does not put off a host's due probe while a pilot of the host waits to stay: a sibling
// pilot that may not take the probe (paused) leaves it due for the pilot whose wait it is.
func TestModelCheckMissKeepsAWaitDue(t *testing.T) {
	t.Parallel()
	g, now := slowProbeRig(t)
	g.mc.drawStay = func() int { return 2 }
	a := hostPilot(t, g, "p-a", "11", *now)
	b := hostPilot(t, g, "p-b", "11", *now)
	g.editRoutingForTest(func(*routingView) { a.routing.registering = true })
	b.mu.Lock()
	b.paused = true
	b.mu.Unlock()
	g.mcTick() // first sight
	if c := firstClaim(g, a); c != nil {
		t.Fatal("the connection claimed a slot at a draw of 2")
	}
	g.mcTick() // p-a still registers (its wait holds), p-b paused: a miss
	key := mcKey(a)
	g.mc.mu.Lock()
	next := g.mc.next[key]
	g.mc.mu.Unlock()
	if next.After(*now) {
		t.Fatalf("the sibling's miss put the waiting probe off: next %v (now %v)", next, *now)
	}
}

// The connection's claim takes the pilot's slot while it still registers, so no request picked once it is
// routable can take it first; the probe goes once it is routable. A pilot whose registration ended it
// gets the slot back. An idle pilot gets no probe at its connection.
func TestModelCheckPilotClaimBeforeRoutable(t *testing.T) {
	t.Parallel()
	g, now := slowProbeRig(t)
	p := probeNode(t, g, "p-1", "p-1", *now)
	p.models[0].Slots = 1
	g.editRoutingForTest(func(*routingView) { p.routing.registering = true })
	c := firstClaim(g, p)
	if c == nil || p.inflight != 1 {
		t.Fatalf("no slot claimed while registering: %v, inflight %d", c, p.inflight)
	}
	if p.inflight < p.slots("qwen3.8-27b") {
		t.Fatal("the claimed slot is free for a request")
	}
	g.editRoutingForTest(func(*routingView) { p.routing.registering = false })
	startFirst(g, p, c)
	g.bg.Wait()
	if dropped(g, "p-1") != 1 || p.inflight != 0 {
		t.Errorf("after the start: %d probes, inflight %d", dropped(g, "p-1"), p.inflight)
	}

	closed := probeNode(t, g, "p-2", "p-2", *now) // its registration closed it: still registering
	g.editRoutingForTest(func(*routingView) { closed.routing.registering = true })
	firstProbe(g, closed)
	g.bg.Wait()
	g.mc.mu.Lock()
	running := g.mc.running["p-2"]
	g.mc.mu.Unlock()
	if dropped(g, "p-2") != 0 || closed.inflight != 0 || running {
		t.Errorf("a pilot that never became routable: %d probes, inflight %d, running %v", dropped(g, "p-2"), closed.inflight, running)
	}

	idle := probeNode(t, g, "p-3", "p-3", now.Add(-time.Hour)) // connected an hour ago, never a request
	if c := firstClaim(g, idle); c != nil || idle.inflight != 0 {
		t.Error("an idle pilot was claimed for a probe")
	}
}

// A host's probe that found no free slot stays due for its next pilot's connection, and the scheduler
// tries the host's other pilots before it backs off (from a pilot it may not wait to stay on). A host's pilot serving another model starts the
// window afresh.
func TestModelCheckHostRetryAndModel(t *testing.T) {
	t.Parallel()
	g, now := probeRig(t)
	mc := g.mc
	mc.drawStay = func() int { return mcStayK } // the busy pilot's probe does not stay yet (TestModelCheckStay)
	busy := hostPilot(t, g, "p-busy", "11", *now)
	free := hostPilot(t, g, "p-free", "11", *now)
	busy.inflight, busy.realWork = 2, 1
	mc.mu.Lock()
	mc.next["host:boinc/11"] = *now
	mc.mu.Unlock()
	g.mcTick()
	g.bg.Wait()
	if dropped(g, "host:boinc/11") != 1 || free.inflight != 0 {
		t.Fatalf("the host's free pilot was not probed: %d", dropped(g, "host:boinc/11"))
	}
	g.editRoutingForTest(func(rs *routingView) { delete(rs.node, free.id) })
	mc.mu.Lock()
	mc.next["host:boinc/11"] = *now
	mc.mu.Unlock()
	busy.mu.Lock()
	busy.paused = true // it may not wait to stay either (a busy pilot's wait: TestModelCheckStayNoBackOff)
	busy.mu.Unlock()
	g.mcTick() // only the busy pilot: no slot, backed off
	mc.mu.Lock()
	retry, next := mc.retry["host:boinc/11"], mc.next["host:boinc/11"]
	mc.mu.Unlock()
	if !retry || !next.After(*now) {
		t.Fatalf("no back-off: retry %v, next %v", retry, next)
	}
	arrived := hostPilot(t, g, "p-new", "11", *now)
	mc.mu.Lock()
	mc.drawStay = func() int { return 0 } // its connection's draw takes its first slot
	mc.mu.Unlock()
	firstProbe(g, arrived)
	g.bg.Wait()
	if dropped(g, "host:boinc/11") != 2 {
		t.Error("a probe the scheduler backed off from was not sent at the host's next pilot's connection")
	}

	// Another tier on the host: the old model's checks are not the new one's.
	mc.mu.Lock()
	s := mc.st.Nodes["host:boinc/11"]
	s.Checks = []ModelCheckResult{{Verdict: modelcheck.Pass}}
	other := hostPilot(t, g, "p-q3", "11", *now)
	mc.nodeLocked(other, "qwen3.8-27b-q3", *now)
	n := len(s.Checks)
	mc.mu.Unlock()
	if n != 0 {
		t.Errorf("a host's checks of one model kept for another: %d", n)
	}
}

// Results saved under a node's raw id that is now escaped (a node named like a host's key) are found
// under the escaped key after a restart, and never become the host's.
func TestModelCheckSavedKeysMigrated(t *testing.T) {
	t.Parallel()
	entry, _ := testMCRef(t, 20)
	dir := t.TempDir()
	cfg := ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}}
	mc := testChecker(t, cfg, dir)
	mc.st.Nodes["host:boinc/11"] = &ModelCheckNode{Node: "host:boinc/11", Pass: 3, LastSeen: time.Now()}
	if err := mc.save(); err != nil {
		t.Fatal(err)
	}
	again := testChecker(t, cfg, dir)
	if again.st.Nodes["host:boinc/11"] != nil || again.st.Nodes["node:host:boinc/11"] == nil || again.st.Nodes["node:host:boinc/11"].Pass != 3 {
		t.Errorf("saved keys: %v", again.st.Nodes)
	}
}

// Probes that stay on a busy pilot (mcStayK, mcStayAfter).
const stayModel = "qwen3.8-27b"

// saturate fills n's free slots with requests that are no probes (a request waiting for a node takes each
// slot that comes free).
func saturate(n *nodeConn) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for n.inflight < n.slots(stayModel) {
		n.inflight++
		n.realWork++
	}
}

// finishOne ends one of n's requests as the relay does, and reports whether a probe that waits to stay
// took its slot.
func finishOne(n *nodeConn) (handed bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	before := n.inflight
	n.endRequestLocked(false)
	n.realWork--
	return n.inflight == before
}

// stayRig is probeRig with a request waiting that could use any of its nodes, the stay's draws from
// seed, and the slow-start timer of a probe in flight long enough not to end it.
func stayRig(t *testing.T, seed uint64) (*Gateway, *time.Time) {
	t.Helper()
	g, now := probeRig(t)
	g.mc.rng = rand.New(rand.NewPCG(seed, seed^0x5eed))
	g.cfg.FirstChunkTimeoutSec = 60
	g.editRoutingForTest(func(rs *routingView) { rs.waiting[&route{want: stayModel, class: ClassScience}] = struct{}{} })
	return g, now
}

// settle waits until the key's probe is no longer being started: none runs, or one waits for a slot.
func settle(t *testing.T, g *Gateway, n *nodeConn, key string) {
	t.Helper()
	testkit.Eventually(t, "the probe settles", func() bool {
		g.mc.mu.Lock()
		running := g.mc.running[key]
		g.mc.mu.Unlock()
		n.mu.Lock()
		waits := n.stayWant != nil
		n.mu.Unlock()
		return !running || waits
	})
}

// runBusy connects pilot n as the handshake does, then keeps its slots busy with requests while one waits
// for it, a probe due at each tick, and ends one request at a time, until prompts probe prompts have
// started or limit requests have ended. It returns how many requests had ended when the first probe got
// its slot (0: at the connection) and in all.
func runBusy(t *testing.T, g *Gateway, now *time.Time, n *nodeConn, prompts, limit int) (first, ended int) {
	t.Helper()
	key := mcKey(n)
	firstProbe(g, n)
	g.bg.Wait()
	first = -1
	if dropped(g, key) > 0 {
		first = 0
	}
	saturate(n)
	for dropped(g, key) < prompts && ended < limit {
		g.mc.mu.Lock()
		if !g.mc.running[key] {
			g.mc.next[key] = *now // due again (the mean delay between prompts is not under test)
		}
		g.mc.mu.Unlock()
		if g.mcReserve(n, stayModel, g.mc.refs[stayModel], nil, true, false) != nil {
			t.Fatal("a slot was free for a probe that yields")
		}
		g.mcTick()
		settle(t, g, n, key)
		ended++
		if finishOne(n) {
			g.bg.Wait() // the probe that took the slot
		}
		if first < 0 && dropped(g, key) > 0 {
			first = ended
		}
		saturate(n)
	}
	return first, ended
}

// A pilot whose slots are always busy, with requests waiting that could use it, still gets its probe
// prompts: each takes the slot a request frees once the pilot has finished from 0 to mcStayK requests
// since the prompt fell due, so a check's four prompts start within 4*(mcStayK+1) of its requests.
func TestModelCheckStaySaturated(t *testing.T) {
	t.Parallel()
	for seed := uint64(1); seed <= 8; seed++ {
		g, now := stayRig(t, seed)
		p := probeNode(t, g, "p-1", "p-1", *now)
		limit := 4 * (mcStayK + 1)
		_, ended := runBusy(t, g, now, p, 4, limit)
		if got := dropped(g, "p-1"); got < 4 {
			t.Fatalf("seed %d: %d probe prompts after %d requests", seed, got, ended)
		}
		p.mu.Lock()
		inflight, want := p.inflight, p.stayWant
		p.mu.Unlock()
		if inflight != p.slots(stayModel) || want != nil {
			t.Errorf("seed %d: slots after the probes: %d in flight, a probe still waiting %v", seed, inflight, want != nil)
		}
	}
}

// At its connection a pilot's due probe takes its first slot only one time in mcStayK+1; otherwise it
// takes a slot after a drawn number of the pilot's requests, so the request it comes at varies.
func TestModelCheckStayDraw(t *testing.T) {
	t.Parallel()
	at := map[int]int{}
	for seed := uint64(1); seed <= 30; seed++ {
		g, now := stayRig(t, seed)
		p := probeNode(t, g, "p-1", "p-1", *now)
		first, _ := runBusy(t, g, now, p, 1, mcStayK+2)
		if first < 0 || first > mcStayK+1 {
			t.Fatalf("seed %d: the first probe came after %d requests", seed, first)
		}
		at[first]++
	}
	if len(at) < 3 || at[0] == 0 || at[0] > 15 {
		t.Errorf("the first probe's place over 30 seeds: %v", at)
	}
}

// A drawn count also lapses: a probe that has waited mcStayAfter stays whatever the pilot finished.
func TestModelCheckStayAfter(t *testing.T) {
	t.Parallel()
	g, now := stayRig(t, 1)
	g.mc.drawStay = func() int { return mcStayK }
	p := probeNode(t, g, "p-1", "p-1", *now)
	saturate(p)
	g.mc.mu.Lock()
	g.mc.next["p-1"] = *now
	g.mc.mu.Unlock()
	g.mcTick() // the wait begins: no slot, its count not reached
	settle(t, g, p, "p-1")
	p.mu.Lock()
	waits := p.stayWant != nil
	p.mu.Unlock()
	if waits || dropped(g, "p-1") != 0 {
		t.Fatal("the probe stayed before its count")
	}
	*now = now.Add(mcStayAfter)
	g.mc.mu.Lock()
	g.mc.next["p-1"] = *now
	g.mc.mu.Unlock()
	g.mcTick()
	settle(t, g, p, "p-1")
	if !finishOne(p) {
		t.Fatal("the probe did not take the slot after waiting mcStayAfter")
	}
	g.bg.Wait()
	if dropped(g, "p-1") != 1 {
		t.Errorf("probes: %d", dropped(g, "p-1"))
	}
}

// An idle pilot, with a free slot and no request waiting, gets its probe at once, as before, and no wait
// to stay begins; a node that is no pilot never stays, however busy; a slot a request frees with no
// probe waiting is free for any.
func TestModelCheckStayIdleAndNodes(t *testing.T) {
	t.Parallel()
	g, now := probeRig(t)
	g.mc.drawStay = func() int { return 0 }
	idle := probeNode(t, g, "p-idle", "p-idle", *now)
	g.mc.mu.Lock()
	g.mc.next["p-idle"] = *now
	g.mc.mu.Unlock()
	g.mcTick()
	g.bg.Wait()
	g.mc.mu.Lock()
	_, waits := g.mc.stayWait["p-idle"]
	g.mc.mu.Unlock()
	if dropped(g, "p-idle") != 1 || waits || idle.inflight != 0 {
		t.Fatalf("an idle pilot: %d probes, a stay wait %v, inflight %d", dropped(g, "p-idle"), waits, idle.inflight)
	}

	g.editRoutingForTest(func(rs *routingView) { rs.waiting[&route{want: stayModel, class: ClassScience}] = struct{}{} })
	n := probeNode(t, g, "n-1", "", *now)
	saturate(n)
	for i := 0; i < 3*(mcStayK+1); i++ {
		g.mc.mu.Lock()
		g.mc.next["n-1"] = *now
		g.mc.mu.Unlock()
		g.mcTick()
		g.bg.Wait()
		if finishOne(n) {
			t.Fatal("a node that is no pilot took a request's slot for a probe")
		}
		saturate(n)
		*now = now.Add(15 * time.Minute)
	}
	g.mc.mu.Lock()
	_, waits = g.mc.stayWait["n-1"]
	g.mc.mu.Unlock()
	if dropped(g, "n-1") != 0 || waits || n.stayWant != nil {
		t.Errorf("a busy node that is no pilot: %d probes, a stay wait %v", dropped(g, "n-1"), waits)
	}
}

// A person's request still stops a probe that stays: the probe runs as science does, which a person's
// request waiting for its node preempts, and the slot of a request preempted for a person is that
// person's, never a waiting probe's.
func TestModelCheckStayPersonStops(t *testing.T) {
	t.Parallel()
	g, now := stayRig(t, 1)
	g.mc.drawStay = func() int { return 0 }
	p := probeNode(t, g, "p-1", "p-1", *now)
	p.conn = wsPair(t) // open: the probe is in flight until it is stopped
	saturate(p)
	g.mc.mu.Lock()
	g.mc.next["p-1"] = *now
	g.mc.mu.Unlock()
	g.mcTick()
	settle(t, g, p, "p-1")
	// A request preempted for a person ends: its slot is not the probe's.
	p.mu.Lock()
	p.endRequestLocked(true)
	p.realWork--
	handed := p.inflight == p.slots(stayModel)
	p.inflight++ // the person's request takes it
	p.realWork++
	p.mu.Unlock()
	if handed {
		t.Fatal("a slot preempted for a person went to the probe")
	}
	if !finishOne(p) {
		t.Fatal("the next slot a request freed did not go to the probe")
	}
	person := &route{want: stayModel, class: ClassChat}
	var sr *sciRun
	testkit.Eventually(t, "the probe in flight, as science", func() bool {
		sr = g.preemptFor(person, nil, g.log)
		return sr != nil
	})
	if sr.n != p {
		t.Fatal("preempted another node's request")
	}
	g.bg.Wait()
	g.mc.mu.Lock()
	running, s := g.mc.running["p-1"], g.mc.st.Nodes["p-1"]
	g.mc.mu.Unlock()
	if running || s == nil || s.Dropped != 1 || len(g.mc.pending["p-1"]) != 0 {
		t.Errorf("after the person's request: running %v, record %+v", running, s)
	}
}

// A probe whose wait still counts the pilot's requests is looked at again at the next tick, not backed
// off: a busy pilot that reaches its count between ticks gets the probe at its next freed slot.
func TestModelCheckStayNoBackOff(t *testing.T) {
	t.Parallel()
	g, now := stayRig(t, 1)
	g.mc.drawStay = func() int { return 2 }
	p := probeNode(t, g, "p-1", "p-1", *now)
	saturate(p)
	g.mc.mu.Lock()
	g.mc.next["p-1"] = *now
	g.mc.mu.Unlock()
	g.mcTick()
	settle(t, g, p, "p-1")
	g.mc.mu.Lock()
	next, retry := g.mc.next["p-1"], g.mc.retry["p-1"]
	g.mc.mu.Unlock()
	if next.After(*now) || retry {
		t.Fatalf("a counting wait was backed off: next %v, retry %v", next, retry)
	}
	for range 2 {
		if finishOne(p) {
			t.Fatal("the probe took a slot before its count")
		}
		saturate(p)
	}
	*now = now.Add(5 * time.Second)
	g.mcTick() // the due time as the first tick left it
	settle(t, g, p, "p-1")
	if !finishOne(p) {
		t.Fatal("the probe did not take the slot after its count")
	}
	g.bg.Wait()
	if dropped(g, "p-1") != 1 {
		t.Errorf("probes: %d", dropped(g, "p-1"))
	}
}

// A host's wait that a paused pilot began passes to its busy sibling once it has waited mcStayAfter, and
// the probe stays there; a paused pilot never waits to stay.
func TestModelCheckStaySibling(t *testing.T) {
	t.Parallel()
	g, now := stayRig(t, 1)
	g.mc.drawStay = func() int { return mcStayK }
	a := hostPilot(t, g, "p-a", "21", *now)
	b := hostPilot(t, g, "p-b", "21", *now)
	saturate(a)
	saturate(b)
	key := "host:boinc/21"
	g.mc.mu.Lock()
	g.mc.next[key] = *now
	g.mc.stayWait[key] = &mcWait{node: a, need: mcStayK, since: *now}
	g.mc.mu.Unlock()
	a.mu.Lock()
	a.paused = true
	a.mu.Unlock()
	g.mcTick()
	settle(t, g, b, key)
	if finishOne(b) {
		t.Fatal("the sibling took the probe before the wait ran out")
	}
	saturate(b)
	*now = now.Add(mcStayAfter)
	g.mc.mu.Lock()
	g.mc.next[key] = *now
	g.mc.mu.Unlock()
	g.mcTick()
	settle(t, g, b, key)
	a.mu.Lock()
	aWaits := a.stayWant != nil
	a.mu.Unlock()
	if aWaits || !finishOne(b) {
		t.Fatalf("after mcStayAfter: the paused pilot waits %v, the sibling did not take the slot", aWaits)
	}
	g.bg.Wait()
	if dropped(g, key) != 1 {
		t.Errorf("probes: %d", dropped(g, key))
	}
}

// A freed slot goes to a waiting probe only when the probe's model may have it: fewer in flight than its
// model's slots, as pick takes one.
func TestModelCheckStaySlotsOfItsModel(t *testing.T) {
	t.Parallel()
	n := &nodeConn{models: []protocol.ModelInfo{{Name: "big", Slots: 3}, {Name: stayModel, Slots: 1}}}
	n.inflight, n.stayWant, n.stayModel = 3, make(chan struct{}), stayModel
	n.endRequestLocked(false)
	n.endRequestLocked(false)
	if n.stayWant == nil || n.inflight != 1 {
		t.Fatalf("handed a slot its model may not have: inflight %d", n.inflight)
	}
	n.endRequestLocked(false)
	if n.stayWant != nil || n.inflight != 1 {
		t.Errorf("the slot its model may have was not handed: inflight %d, waiting %v", n.inflight, n.stayWant != nil)
	}
}
