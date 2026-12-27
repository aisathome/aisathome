// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/capprobe"
	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node/modelcheck"
	"github.com/aisathome/aisathome/protocol"
	"github.com/coder/websocket"
)

// capChecker is a model checker with the capacity probe on, at a context of 4096 for the test model, on a
// fake clock.
func capChecker(t *testing.T, mod func(*ModelCheckConfig)) (*modelChecker, *time.Time) {
	t.Helper()
	entry, _ := testMCRef(t, 20)
	now := new(time.Time)
	*now = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	cfg := ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}, Now: func() time.Time { return *now },
		Capacity: &capprobe.Config{Enabled: true, Models: map[string]int{"qwen3.8-27b": 4096}}}
	if mod != nil {
		mod(&cfg)
	}
	return testChecker(t, cfg, ""), now
}

// capPilot is a pilot of BOINC host 11 with one slot.
func capPilot(id, agent string) *nodeConn {
	return &nodeConn{id: id, pilot: id, connector: "boinc", extHost: "11", agent: agent, operator: "op",
		deadline: time.Now().Add(time.Hour), models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Slots: 1, Ctx: 2048}}}
}

var needleRe = capprobe.Solver{} // reads the code from a probe by its label, as a model would

// fakeSend answers a capacity probe as a node would: "honest" gives the prompt's code back, "forgetful"
// answers without it, "refuse" is an engine whose context is too small, "late" never answers, "left" is a
// node that went away. It checks the request as it goes.
func fakeSend(t *testing.T, how string, sent *atomic.Int32) func(raw []byte, o checkOpts) checkRun {
	return func(raw []byte, o checkOpts) checkRun {
		sent.Add(1)
		var body struct {
			Messages []struct {
				Role, Content string
			}
			MaxTokens int            `json:"max_tokens"`
			Stream    bool           `json:"stream"`
			Kwargs    map[string]any `json:"chat_template_kwargs"`
			Logprobs  any            `json:"logprobs"`
			Tools     any            `json:"tools"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Error(err)
			return checkRun{}
		}
		if len(body.Messages) != 1 || body.MaxTokens != 32 || !body.Stream || body.Kwargs["enable_thinking"] != false ||
			body.Logprobs != nil || body.Tools != nil || !o.stay || o.deadline != 240*time.Second || o.bound < 32 {
			t.Errorf("probe request: %d messages, max_tokens %d, stream %v, %v, options %+v", len(body.Messages), body.MaxTokens, body.Stream, body.Kwargs, o)
		}
		m := needleRe.FindStringSubmatch(body.Messages[0].Content)
		if m == nil {
			t.Error("no needle in the prompt")
			return checkRun{}
		}
		chunk := func(s string) {
			o.chunk([]byte(`{"choices":[{"index":0,"delta":{"content":` + mustJSONString(s) + `}}]}`))
		}
		switch how {
		case "honest":
			chunk("")
			chunk("The code is ")
			chunk(m[1])
		case "forgetful":
			chunk("I do not see one.")
		case "refuse":
			return checkRun{why: mcNodeError + "context_length_exceeded"}
		case "late":
			return checkRun{why: whyLate}
		case "left":
			return checkRun{why: "node left"}
		}
		return checkRun{ok: true, usage: &protocol.Usage{PromptTokens: 3500}}
	}
}

func capRecord(mc *modelChecker, n *nodeConn) *capprobe.Record {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	s := mc.st.Nodes[mcKey(n)]
	if s == nil || mc.st.Capacity[s.CapacityKey] == nil {
		return nil
	}
	return mc.st.Capacity[s.CapacityKey].Clone()
}

// runCap claims and runs one capacity probe for n, answered as how says; claimed false when none was due.
func runCap(t *testing.T, mc *modelChecker, n *nodeConn, how string, tok *Tokenizer) (claimed bool, hold string) {
	t.Helper()
	model, key, hold := mc.capClaim(n, nil)
	if key == "" {
		return false, hold
	}
	var sent atomic.Int32
	return true, mc.capRun(n, model, key, tok, fakeSend(t, how, &sent), func() { t.Error("released a slot that was used") })
}

// The probe passes when the answer gives the needle back, and fails when it does not, or when the
// engine refuses the prompt for its length; a late answer is slow, and one that never came is tried
// again. The prompt is sized by the tier's context, never by what the node announces.
func TestCapacityProbeVerdicts(t *testing.T) {
	t.Parallel()
	tok, err := LoadTokenizer("testdata/qwen38-mini-tokenizer.json", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		how, result, reason string
		dropped             int
	}{
		{"honest", capprobe.Pass, "", 0},
		{"forgetful", capprobe.Fail, "did not give back the code", 0},
		{"refuse", capprobe.Fail, "refused the prompt for its length", 0},
		{"late", capprobe.Slow, "no answer within", 0},
		{"left", capprobe.Pending, "", 1},
	} {
		mc, _ := capChecker(t, nil)
		n := capPilot("p-"+c.how, "aisathome-node/0.11.0")
		if ok, hold := runCap(t, mc, n, c.how, tok); !ok || hold != "" {
			t.Fatalf("%s: claimed %v, hold %q", c.how, ok, hold)
		}
		r := capRecord(mc, n)
		if r == nil || r.Result() != c.result || r.Dropped != c.dropped || r.Ctx != 4096 || r.NodeCtx != 2048 || r.Host != "boinc/11" {
			t.Fatalf("%s: %+v", c.how, r)
		}
		if len(r.Attempts) == 0 {
			continue
		}
		a := r.Attempts[0]
		if !strings.Contains(a.Reason, c.reason) || !a.Counted || a.PromptTokens < 3500 || a.PromptTokens > 4096-96 {
			t.Errorf("%s: %+v", c.how, a)
		}
		if c.how == "honest" && (a.NodePromptTokens != 3500 || a.PrefillMs < 0) {
			t.Errorf("honest: %+v", a)
		}
	}
	// Without a tokenizer the size is estimated, and said to be.
	mc, _ := capChecker(t, nil)
	n := capPilot("p-1", "a")
	runCap(t, mc, n, "honest", nil)
	if r := capRecord(mc, n); r.Result() != capprobe.Pass || r.Attempts[0].Counted || r.Attempts[0].PromptTokens > 4096-96 {
		t.Errorf("estimated: %+v", r)
	}
}

// The probe takes a node's first slot whatever waits (it is claimed before a pilot is routable), but
// never one a request already holds, and never while another node of its key is probed.
func TestCapacityProbeSlot(t *testing.T) {
	t.Parallel()
	mc, _ := capChecker(t, nil)
	a := capPilot("p-a", "v1")
	if _, key, _ := mc.capClaim(a, nil); key == "" || a.inflight != 1 {
		t.Fatalf("first slot not taken: key %q, inflight %d", key, a.inflight)
	}
	b := capPilot("p-b", "v1") // the same host and agent, while a's probe runs
	if _, key, _ := mc.capClaim(b, nil); key != "" || b.inflight != 0 {
		t.Errorf("two probes of one key at once: %q", key)
	}
	busy := capPilot("p-busy", "v2")
	busy.inflight = 1
	if _, key, _ := mc.capClaim(busy, nil); key != "" || busy.inflight != 1 {
		t.Errorf("a busy slot was taken: %q", key)
	}
	mc.mu.Lock()
	running := len(mc.capRunning)
	mc.mu.Unlock()
	if running != 1 {
		t.Errorf("%d probes running, want only a's", running)
	}
	late := capPilot("p-late", "v3")
	late.deadline = time.Now().Add(-time.Minute)
	if _, key, _ := mc.capClaim(late, nil); key != "" {
		t.Error("a pilot past its deadline was probed")
	}
	other := &nodeConn{id: "n-1", models: []protocol.ModelInfo{{Name: "unprobed-model", Slots: 1}}}
	if _, key, _ := mc.capClaim(other, nil); key != "" {
		t.Error("a model without a context was probed")
	}
	off, _ := capChecker(t, func(c *ModelCheckConfig) { c.Capacity = nil })
	if _, key, _ := off.capClaim(capPilot("p-x", "v1"), nil); key != "" {
		t.Error("probed with the probe off")
	}
}

// A request waiting for the node stops an ordinary probe but not the capacity probe; a person's
// request (preemption) stops both, by sendCheck's other paths.
func TestCapacityProbeStays(t *testing.T) {
	t.Parallel()
	for _, stay := range []bool{true, false} {
		srv, cli := wsBoth(t)
		n := &nodeConn{id: "n-1", conn: srv, pending: map[string]*pendingReq{}, closed: make(chan struct{}),
			models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Roles: []string{"deep"}, Slots: 1, Ctx: 8192}}, inflight: 1}
		g := withRoutingForTest(&Gateway{cfg: Config{FirstChunkTimeoutSec: 30, IdleTimeoutSec: 30}, log: quietLog()})
		g.addNodeForTest(n)
		got := make(chan checkRun, 1)
		go func() { got <- sendCheck(g, n, []byte(`{}`), checkOpts{bound: 64, stay: stay}) }()
		_, b, err := cli.Read(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		var req protocol.Msg
		json.Unmarshal(b, &req)
		g.editRoutingForTest(func(rs *routingView) { rs.waiting[&route{want: "deep", class: ClassScience}] = struct{}{} })
		select {
		case r := <-got:
			if stay {
				t.Fatalf("the capacity probe yielded to a waiting request: %+v", r)
			}
			if r.ok || r.why != "a waiting request wants the slot" {
				t.Errorf("ordinary probe: %+v", r)
			}
			continue
		case <-testkit.After(1500 * time.Millisecond): // the yield check runs every second
			if !stay {
				t.Fatal("an ordinary probe did not yield to a waiting request")
			}
		}
		n.mu.Lock()
		p := n.pending[req.ReqID]
		n.mu.Unlock()
		p.deliver(protocol.Msg{Type: protocol.TypeChunk, ReqID: req.ReqID, Data: []byte(`{"choices":[{"delta":{"content":"x"}}]}`)})
		p.deliver(protocol.Msg{Type: protocol.TypeDone, ReqID: req.ReqID, Usage: &protocol.Usage{PromptTokens: 7}})
		if r := <-got; !r.ok || r.usage == nil || r.usage.PromptTokens != 7 {
			t.Errorf("capacity probe: %+v", r)
		}
		if n.inflight != 0 {
			t.Errorf("slot not freed: %d", n.inflight)
		}
	}
}

// wsBoth is a websocket connection's two ends: the gateway's (server) and the node's (client).
func wsBoth(t *testing.T) (srv, cli *websocket.Conn) {
	t.Helper()
	got := make(chan *websocket.Conn, 1)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		got <- c
		<-r.Context().Done()
	}))
	t.Cleanup(s.Close)
	cli, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(s.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.CloseNow() })
	return <-got, cli
}

// A pilot's host is probed once per agent version and model: its later pilots are not, until it gets a
// new agent; a probe without an answer is tried with the next pilot, and a failed one once more.
func TestCapacityProbeOncePerHost(t *testing.T) {
	t.Parallel()
	mc, _ := capChecker(t, nil)
	claimed := func(id, agent, how string) bool {
		ok, _ := runCap(t, mc, capPilot(id, agent), how, nil)
		return ok
	}
	if !claimed("p-1", "v1", "left") || !claimed("p-2", "v1", "honest") {
		t.Fatal("the host's first pilots were not probed")
	}
	if claimed("p-3", "v1", "honest") {
		t.Error("a host that passed was probed again")
	}
	if !claimed("p-4", "v2", "forgetful") || !claimed("p-5", "v2", "forgetful") {
		t.Fatal("a new agent version, or a re-check after a fail, was not probed")
	}
	if claimed("p-6", "v2", "honest") {
		t.Error("probed after two judged fails")
	}
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if len(mc.st.Capacity) != 2 {
		t.Errorf("%d records for one host and two agents", len(mc.st.Capacity))
	}
	for _, id := range []string{"p-3", "p-6"} { // not probed, still linked to their host's record
		if _, s := mc.st.Record(id); s == nil || s.CapacityKey == "" {
			t.Errorf("%s is not linked to its host's record", id)
		}
	}
}

// Observe-only: a final fail holds nothing and touches no credit, also with the model check's own
// withholding in effect; only capacity.withhold lets it count, and then only once withholding is in
// effect.
func TestCapacityProbeObserveOnly(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name               string
		mcWithhold, capW   bool
		observedLong, hold bool
	}{
		{"defaults", false, false, true, false},
		{"model check withholding, capacity not", true, false, true, false},
		{"capacity withhold, model check off", false, true, true, false},
		{"both, not observed long enough", true, true, false, false},
		{"both", true, true, true, true},
	} {
		mc, now := capChecker(t, func(cfg *ModelCheckConfig) {
			cfg.Withhold = c.mcWithhold
			cfg.Capacity.Withhold = c.capW
		})
		if c.observedLong {
			*now = now.Add(mcObserveFirst + time.Hour)
		}
		runCap(t, mc, capPilot("p-1", "v1"), "forgetful", nil)
		p2 := capPilot("p-2", "v1")
		_, hold := runCap(t, mc, p2, "forgetful", nil)
		mc.mu.Lock()
		s := mc.st.Nodes[mcKey(p2)]
		r := mc.st.Capacity[s.CapacityKey]
		held, holding := !s.HeldAt.IsZero(), mc.capHolding[mcKey(p2)]
		mc.mu.Unlock()
		if !r.FinalFail() {
			t.Fatalf("%s: not a final fail: %+v", c.name, r)
		}
		if (hold != "") != c.hold || held != c.hold || holding != c.hold {
			t.Errorf("%s: hold %q, record held %v, holding %v", c.name, hold, held, holding)
		}
		if c.hold && !strings.Contains(hold, "capacity probe") {
			t.Errorf("%s: hold reason %q", c.name, hold)
		}
		mc.capHeld(p2)
	}
	// A slow host never counts.
	mc, now := capChecker(t, func(cfg *ModelCheckConfig) { cfg.Withhold, cfg.Capacity.Withhold = true, true })
	*now = now.Add(mcObserveFirst + time.Hour)
	runCap(t, mc, capPilot("p-1", "v1"), "late", nil)
	if _, hold := runCap(t, mc, capPilot("p-2", "v1"), "late", nil); hold != "" {
		t.Errorf("a slow host was held: %q", hold)
	}
}

// End to end: a node connecting to the gateway gets the capacity probe as its first request, the
// result is saved with the model check's, and the probe held nothing.
func TestCapacityProbeAtConnect(t *testing.T) {
	t.Parallel()
	entry, _ := testMCRef(t, 20)
	dir := t.TempDir()
	g := newTestGateway(t, Config{StateDir: dir, NodeTokens: map[string]NodeToken{"node-token": {Operator: "op1", OperatorTerms: OperatorTermsVersion}},
		ModelCheck: &ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}, Tick: time.Hour,
			Capacity: &capprobe.Config{Enabled: true, Models: map[string]int{"qwen3.8-27b": 4096}}}})
	defer g.Close()
	srv := httptest.NewServer(g.Handler())
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := http.Header{}
	h.Set("Authorization", "Bearer node-token")
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/node/connect", &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	c.SetReadLimit(16 << 20)
	write := func(m protocol.Msg) { b, _ := json.Marshal(m); c.Write(ctx, websocket.MessageText, b) }
	write(protocol.Msg{Type: protocol.TypeHello, NodeID: "home", Protocol: protocol.LegacyVersion, Agent: "aisathome-node/0.11.0",
		Models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Roles: []string{"deep"}, Slots: 1, Ctx: 196608}}})
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var m protocol.Msg
		json.Unmarshal(b, &m)
		if m.Type != protocol.TypeRequest {
			continue
		}
		var body struct{ Messages []struct{ Content string } }
		json.Unmarshal(m.Body, &body)
		code := needleRe.FindStringSubmatch(body.Messages[0].Content)
		if code == nil {
			t.Fatal("the first request is not the capacity probe")
		}
		write(protocol.Msg{Type: protocol.TypeChunk, ReqID: m.ReqID, Data: []byte(`{"choices":[{"index":0,"delta":{"content":"` + code[1] + `"}}]}`)})
		write(protocol.Msg{Type: protocol.TypeDone, ReqID: m.ReqID, Usage: &protocol.Usage{PromptTokens: 3600}})
		break
	}
	var r *capprobe.Record
	var st ModelCheckState
	testkit.Eventually(t, "the capacity probe's result", func() bool {
		st, _ = g.ModelCheckSnapshot()
		r = nil
		if s := st.Nodes["home"]; s != nil {
			r = st.Capacity[s.CapacityKey]
		}
		return r != nil && r.Result() == capprobe.Pass
	})
	if r.Key != "node:home|qwen3.8-27b" || r.Ctx != 4096 || r.NodeCtx != 196608 || r.Attempts[0].NodePromptTokens != 3600 || !st.Nodes["home"].HeldAt.IsZero() {
		t.Errorf("record %+v", r)
	}
	// Saved with the model check's results.
	if err := g.mc.save(); err != nil {
		t.Fatal(err)
	}
	if saved, err := ReadModelCheckState(dir); err != nil || saved.Capacity[r.Key] == nil || saved.Capacity[r.Key].Result() != capprobe.Pass ||
		saved.Nodes["home"].CapacityKey != r.Key {
		t.Errorf("results file: %v, %+v", err, saved)
	}
	// The slot is free again for work.
	var inflight int
	g.editRoutingForTest(func(rs *routingView) {
		n := rs.node["home"]
		n.mu.Lock()
		inflight = n.inflight
		n.mu.Unlock()
	})
	if inflight != 0 {
		t.Errorf("inflight %d after the probe", inflight)
	}
	// The operations page shows the card.
	var page strings.Builder
	d := g.opsData("", opsTabNodes, time.Now())
	d.shell = shell{Title: "Operations"}
	if err := opsTmpl.Execute(&page, d); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page.String(), `id="capacity-probe"`) || !strings.Contains(page.String(), `data-cap-key="node:home|qwen3.8-27b"`) ||
		!strings.Contains(page.String(), `>pass</span>`) {
		t.Errorf("the ops page has no capacity card with the node:\n%s", page.String())
	}
}

// A key that failed while the probe only observed holds the next of its nodes once withholding counts it,
// and is probed afresh once the operator cleared that hold; a slow probe and a fail are no final fail.
func TestCapacityProbeFailLater(t *testing.T) {
	t.Parallel()
	mc, now := capChecker(t, func(cfg *ModelCheckConfig) { cfg.Withhold, cfg.Capacity.Withhold = true, true })
	runCap(t, mc, capPilot("p-1", "v1"), "forgetful", nil) // observing: withholding not in effect yet
	if _, hold := runCap(t, mc, capPilot("p-2", "v1"), "forgetful", nil); hold != "" {
		t.Fatalf("held while observing: %q", hold)
	}
	*now = now.Add(mcObserveFirst + time.Hour)
	held := map[string]bool{}
	p3 := capPilot("p-3", "v1")
	if _, key, hold := mc.capClaim(p3, func(id string) bool { return held[id] }); key != "" || !strings.Contains(hold, "capacity probe") || p3.inflight != 0 {
		t.Fatalf("the host's next pilot: key %q, hold %q", key, hold)
	}
	held["p-3"] = true
	mc.capHeld(p3)
	p4 := capPilot("p-4", "v1")
	if _, key, hold := mc.capClaim(p4, func(id string) bool { return held[id] }); key != "" || hold == "" {
		t.Errorf("a pilot while the host's hold stands: key %q, hold %q", key, hold)
	}
	mc.capHeld(p4)
	held["p-4"] = true
	delete(held, "p-4") // the operator cleared the pilot the record names
	p5 := capPilot("p-5", "v1")
	if _, key, hold := mc.capClaim(p5, func(id string) bool { return held[id] }); key == "" || hold != "" {
		t.Errorf("after the clear, not probed afresh: key %q, hold %q", key, hold)
	}

	// Slow, then a fail: one fail only.
	mc2, now2 := capChecker(t, func(cfg *ModelCheckConfig) { cfg.Withhold, cfg.Capacity.Withhold = true, true })
	*now2 = now2.Add(mcObserveFirst + time.Hour)
	runCap(t, mc2, capPilot("p-1", "v1"), "late", nil)
	if _, hold := runCap(t, mc2, capPilot("p-2", "v1"), "forgetful", nil); hold != "" {
		t.Errorf("a slow probe and one fail held the host: %q", hold)
	}
}

// A node that gives text and then stalls is judged on its text, with its prefill as measured.
func TestCapacityProbeStallAfterText(t *testing.T) {
	t.Parallel()
	mc, _ := capChecker(t, nil)
	n := capPilot("p-1", "v1")
	model, key, _ := mc.capClaim(n, nil)
	mc.capRun(n, model, key, nil, func(raw []byte, o checkOpts) checkRun {
		m := needleRe.FindStringSubmatch(string(raw))
		o.chunk([]byte(`{"choices":[{"delta":{"content":"` + m[1] + `"}}]}`))
		return checkRun{why: whyLate}
	}, func() {})
	if r := capRecord(mc, n); r.Result() != capprobe.Pass || r.Attempts[0].PrefillMs >= 240000 {
		t.Errorf("%+v", r)
	}
}

// A probe on a free slot that a waiting request stops is judged on what came when that covers the
// positions a check compares (the reference's 32, at its max_tokens), and has no answer otherwise:
// on a busy node the next request mostly waits for the slot after the probe's first positions came,
// and the probe must not go unanswered then. What the node sent before it left still counts, an
// error included.
func TestModelCheckYieldAfterTheAnswer(t *testing.T) {
	t.Parallel()
	_, ref := testMCRef(t, 1)
	res := &ref.Results[0]
	pos := `{"token":"a","logprob":-0.3,"top_logprobs":[{"token":"a","logprob":-0.3},{"token":"b","logprob":-1.4}]}`
	chunk := func(n int) []byte {
		return []byte(`{"choices":[{"delta":{"content":"a"},"logprobs":{"content":[` + strings.Repeat(pos+",", n-1) + pos + `]}}]}`)
	}
	for _, c := range []struct {
		name string
		n    int // positions the node sends before a request waits
		ok   bool
	}{{"answered", len(res.Tokens), true}, {"cut short", len(res.Tokens) - 1, false}} {
		g, _, p, got := yieldRig(t, ref.Request, res)
		p.deliver(protocol.Msg{Type: protocol.TypeChunk, ReqID: p.id, Data: chunk(c.n)})
		g.editRoutingForTest(func(rs *routingView) { rs.waiting[&route{want: "deep", class: ClassScience}] = struct{}{} })
		var r yieldOut
		select {
		case r = <-got:
		case <-testkit.After(5 * time.Second): // the yield check runs every second
			t.Fatalf("%s: the probe did not yield to a waiting request", c.name)
		}
		if c.ok && (!r.ok || r.toks != c.n) {
			t.Errorf("%s: %+v, want judged on its %d positions", c.name, r, c.n)
		}
		if !c.ok && (r.ok || r.why != "a waiting request wants the slot") {
			t.Errorf("%s: %+v, want no answer", c.name, r)
		}
	}
	// The node answers, then fails, then leaves, all queued before the probe reads them: the error is
	// its answer, however the probe's wait picks among what is ready (repeated for that).
	for i := 0; i < 10; i++ {
		_, n, p, got := yieldRig(t, ref.Request, res)
		p.deliver(protocol.Msg{Type: protocol.TypeChunk, ReqID: p.id, Data: chunk(len(res.Tokens))})
		p.deliver(protocol.Msg{Type: protocol.TypeError, ReqID: p.id, Error: "engine returned 500"})
		close(n.closed)
		if r := <-got; r.ok || !strings.HasPrefix(r.why, mcNodeError) {
			t.Fatalf("an error queued before the node left: %+v, want the node's error", r)
		}
	}
}

type yieldOut struct {
	toks int
	ok   bool
	why  string
}

// yieldRig starts a probe of res on a free slot of a one-slot node and returns the probe's pending
// request (its id set) once the node has read it, and the probe's result to come.
func yieldRig(t *testing.T, rq modelcheck.Request, res *modelcheck.Result) (*Gateway, *nodeConn, *yieldPending, <-chan yieldOut) {
	t.Helper()
	srv, cli := wsBoth(t)
	n := &nodeConn{id: "n-1", conn: srv, pending: map[string]*pendingReq{}, closed: make(chan struct{}),
		models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Roles: []string{"deep"}, Slots: 1, Ctx: 8192}}, inflight: 1}
	g := withRoutingForTest(&Gateway{cfg: Config{FirstChunkTimeoutSec: 30, IdleTimeoutSec: 30}, log: quietLog()})
	g.addNodeForTest(n)
	got := make(chan yieldOut, 1)
	go func() {
		toks, ok, why := g.mcSend(n, "qwen3.8-27b", rq, res, 4096, false)
		got <- yieldOut{len(toks), ok, why}
	}()
	_, b, err := cli.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var req protocol.Msg
	json.Unmarshal(b, &req)
	n.mu.Lock()
	p := n.pending[req.ReqID]
	n.mu.Unlock()
	return g, n, &yieldPending{pendingReq: p, id: req.ReqID}, got
}

// yieldPending is a probe's pending request with its id.
type yieldPending struct {
	*pendingReq
	id string
}
