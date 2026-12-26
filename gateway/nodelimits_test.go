// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/hellolimit"
	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/protocol"
	"github.com/coder/websocket"
)

// A node announces at most maxSlots slots per model; the reference node announces one.
func TestHelloSlotsBounded(t *testing.T) {
	t.Parallel()
	hello := func(slots int) protocol.Msg {
		return protocol.Msg{NodeID: "x", Models: []protocol.ModelInfo{{Name: "m", Slots: slots}}}
	}
	for _, c := range []struct {
		slots int
		ok    bool
	}{{0, false}, {1, true}, {2, true}, {8, true}, {9, false}, {64, false}} {
		if got := validHello(hello(c.slots)) == ""; got != c.ok {
			t.Errorf("%d slots: accepted %v, want %v", c.slots, got, c.ok)
		}
	}
}

// Each frame type has its limit, and a queued message keeps only what its relay reads.
func TestFrameLimitsByType(t *testing.T) {
	t.Parallel()
	if frameLimit(protocol.TypeChunk) != maxChunkBytes+4<<10 || frameLimit(protocol.TypeDone) != maxControlFrame ||
		frameLimit(protocol.TypeHeartbeat) != maxControlFrame || frameLimit("other") != maxControlFrame ||
		frameLimit(protocol.TypeError) != maxErrorFrame || maxFrame < maxErrorFrame || maxFrame < maxHelloFrame {
		t.Fatal("frame limits")
	}
	big := strings.Repeat("x", 10<<10)
	m := queuedMsg(protocol.Msg{Type: protocol.TypeChunk, ReqID: "r", Data: json.RawMessage(`{}`), Error: big, Body: json.RawMessage(`"` + big + `"`),
		Models: []protocol.ModelInfo{{Name: big}}, Agent: big})
	if m.ReqID != "r" || string(m.Data) != `{}` || m.Error != "" || m.Body != nil || m.Models != nil || m.Agent != "" {
		t.Fatalf("chunk kept more than its data: %+v", m)
	}
	if m := queuedMsg(protocol.Msg{Type: protocol.TypeError, ReqID: "r", Error: big, Data: json.RawMessage(`"` + big + `"`)}); len(m.Error) != maxErrorText || m.Data != nil {
		t.Fatalf("error: %d bytes of text, data %d", len(m.Error), len(m.Data))
	}
	u := &protocol.Usage{PromptTokens: 3}
	if m := queuedMsg(protocol.Msg{Type: protocol.TypeDone, ReqID: "r", Usage: u, Error: big}); m.Usage != u || m.Error != "" {
		t.Fatalf("done: %+v", m)
	}
}

// What request queues hold counts against the request's, the node's and the gateway's budget. A
// message that would exceed one waits while the queues drain; when nothing drains for
// deliverGrace it is not queued and the request is given up on, with the budget as the reason.
// The budgets get back what the relay takes, and all of a request's share once it is finished.
func TestQueueBudgets(t *testing.T) {
	t.Parallel()
	var nodeQ, totalQ atomic.Int64
	newReq := func() *pendingReq {
		p := newPendingReq()
		p.nodeQ, p.totalQ = &nodeQ, &totalQ
		return p
	}
	chunk := protocol.Msg{Type: protocol.TypeChunk, Data: json.RawMessage(`"` + strings.Repeat("x", 60<<10) + `"`)}
	size := queuedSize(chunk)
	slow := func(p *pendingReq) bool {
		select {
		case <-p.slow:
			return true
		default:
			return false
		}
	}

	// One request whose relay takes nothing: its own budget.
	p := newReq()
	over, sent := "", 0
	start := time.Now()
	for ; over == "" && sent < 64; sent++ {
		over = p.deliver(chunk)
	}
	if over != whyClientSlow || p.why != whyClientSlow || !slow(p) || int64(len(p.ch))*size > maxQueuedPerReq ||
		nodeQ.Load() != int64(len(p.ch))*size || totalQ.Load() != nodeQ.Load() {
		t.Fatalf("over %q after %d, slow %v, queued %d (node %d, total %d)", over, sent, slow(p), len(p.ch), nodeQ.Load(), totalQ.Load())
	}
	if d := time.Since(start); d < deliverGrace || d > maxDeliverWait {
		t.Fatalf("given up after %v: not after deliverGrace without draining", d)
	}
	if p.deliver(chunk) != "" || nodeQ.Load() != int64(len(p.ch))*size {
		t.Fatal("a request given up on still queues")
	}
	p.took(<-p.ch)
	if nodeQ.Load() != int64(len(p.ch))*size {
		t.Fatalf("taking a message did not free it: %d", nodeQ.Load())
	}
	close(p.done)
	p.finish()
	if nodeQ.Load() != 0 || totalQ.Load() != 0 {
		t.Fatalf("finished request still counts: node %d, total %d", nodeQ.Load(), totalQ.Load())
	}
	if p.deliver(chunk); nodeQ.Load() != 0 {
		t.Fatal("a finished request counts again")
	}

	// Several requests of one node whose relays take nothing: the node's budget.
	var reqs []*pendingReq
	over = ""
	for i := 0; over == "" && i < 16; i++ {
		r := newReq()
		reqs = append(reqs, r)
		for j := 0; j < 15 && over == ""; j++ { // 15 × 60 KiB: under one request's budget
			over = r.deliver(chunk)
		}
	}
	if last := reqs[len(reqs)-1]; over != whyNodeQueue || last.why != whyNodeQueue || nodeQ.Load() > maxQueuedPerNode || !slow(last) || slow(reqs[0]) {
		t.Fatalf("node budget: over %q with %d requests, node %d", over, len(reqs), nodeQ.Load())
	}
	for _, r := range reqs {
		close(r.done)
		r.finish()
	}
	if nodeQ.Load() != 0 || totalQ.Load() != 0 {
		t.Fatalf("node %d, total %d", nodeQ.Load(), totalQ.Load())
	}

	// The gateway's budget, shared by all nodes.
	totalQ.Store(maxQueuedTotal - size/2)
	if p := newReq(); p.deliver(chunk) != whyGatewayQ || p.why != whyGatewayQ || !slow(p) || nodeQ.Load() != 0 {
		t.Fatal("gateway budget")
	}
	totalQ.Store(0)

	// A message that cannot be queued after all (the request ended meanwhile) gives its share back.
	p = newReq()
	for len(p.ch) < cap(p.ch) {
		p.ch <- protocol.Msg{}
	}
	close(p.done)
	if p.deliver(protocol.Msg{Type: protocol.TypeChunk}) != "" || nodeQ.Load() != 0 {
		t.Fatalf("unqueued message still counts: %d", nodeQ.Load())
	}
}

// A fast engine's burst of large chunks (a long tool-call argument, logprobs) to a client that
// keeps up goes through whole: the request's budget fills, but its relay drains it, so nothing is
// given up on.
func TestQueueBudgetBurstThatDrains(t *testing.T) {
	t.Parallel()
	var nodeQ, totalQ atomic.Int64
	p := newPendingReq()
	p.nodeQ, p.totalQ = &nodeQ, &totalQ
	chunk := protocol.Msg{Type: protocol.TypeChunk, Data: json.RawMessage(`"` + strings.Repeat("x", 60<<10) + `"`)}
	const burst = 200 // 12 MiB, far over the request's budget
	got := make(chan int)
	go func() { // a relay whose client keeps up, but more slowly than the node sends
		n := 0
		for n < burst {
			m := <-p.ch
			p.took(m)
			n++
			time.Sleep(time.Millisecond)
		}
		got <- n
	}()
	for i := 0; i < burst; i++ {
		if over := p.deliver(chunk); over != "" {
			t.Fatalf("chunk %d: given up on (%s) while the relay drains", i, over)
		}
	}
	if n := <-got; n != burst || nodeQ.Load() != 0 {
		t.Fatalf("delivered %d of %d, %d bytes still counted", n, burst, nodeQ.Load())
	}
}

// Readers of different nodes reserve from the gateway's budget at once: together they never
// exceed it.
func TestGatewayBudgetIsAtomic(t *testing.T) {
	t.Parallel()
	var totalQ, peak atomic.Int64
	const size = maxQueuedTotal / 8
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 2000; j++ {
				if !reserve(&totalQ, size, maxQueuedTotal) {
					continue
				}
				for v := totalQ.Load(); v > peak.Load(); v = totalQ.Load() {
					peak.CompareAndSwap(peak.Load(), v)
				}
				totalQ.Add(-size)
			}
		}()
	}
	wg.Wait()
	if peak.Load() > maxQueuedTotal || totalQ.Load() != 0 {
		t.Fatalf("peak %d over the budget %d (left %d)", peak.Load(), int64(maxQueuedTotal), totalQ.Load())
	}
}

// rawNode connects a hand-written node to srv and waits until the gateway registered it.
func rawNode(t *testing.T, g *Gateway, srv *httptest.Server, id string) (c *websocket.Conn, write func(protocol.Msg), n *nodeConn) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := http.Header{}
	h.Set("Authorization", "Bearer node-token")
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/node/connect", &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadLimit(1 << 20)
	write = func(m protocol.Msg) { b, _ := json.Marshal(m); c.Write(ctx, websocket.MessageText, b) }
	write(protocol.Msg{Type: protocol.TypeHello, NodeID: id, Protocol: protocol.LegacyVersion,
		Models: []protocol.ModelInfo{{Name: "qwen3.8-27b-q4", Roles: []string{"deep"}, Slots: 2}}})
	go func() { // read what the gateway sends, so that its writes and close handshakes complete
		for {
			if _, _, err := c.Read(ctx); err != nil {
				return
			}
		}
	}()
	for deadline := time.Now().Add(5 * time.Second); n == nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("node did not connect")
		}
		g.editRoutingForTest(func(rs *routingView) { n = rs.node[id] })
	}
	return c, write, n
}

func limitsGateway(t *testing.T) (*Gateway, *httptest.Server) {
	g := newTestGateway(t, Config{NodeTokens: map[string]NodeToken{"node-token": {Operator: "op1"}}})
	srv := httptest.NewServer(g.Handler())
	t.Cleanup(func() { srv.Close(); g.Close() })
	return g, srv
}

// waitGone waits until node n's connection ended.
func waitGone(t *testing.T, n *nodeConn, what string) {
	t.Helper()
	select {
	case <-n.closed:
	case <-time.After(5 * time.Second): //nolint:forbidigo // must stay below the gateway's 45 s heartbeat timeout
		t.Fatalf("%s: the node is still connected", what)
	}
}

// A node that floods a request whose client does not read (its relay takes nothing) fills that
// request's budget and no more: the request is given up on, and the node's other messages are
// still read (its reader never waits on the stalled request).
func TestNodeFloodingAStalledRequest(t *testing.T) {
	t.Parallel()
	g, srv := limitsGateway(t)
	_, write, n := rawNode(t, g, srv, "flood")
	p := g.newPending(n) // a request whose relay never takes anything: its client stalled
	n.mu.Lock()
	n.pending["r1"] = p
	n.mu.Unlock()
	data := json.RawMessage(`{"choices":[{"index":0,"delta":{"content":"` + strings.Repeat("x", 60<<10) + `"}}]}`)
	for i := 0; i < 200; i++ {
		write(protocol.Msg{Type: protocol.TypeChunk, ReqID: "r1", Data: data})
	}
	write(protocol.Msg{Type: protocol.TypeHeartbeat, Active: 7})
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		n.mu.Lock()
		active := n.active
		n.mu.Unlock()
		if active == 7 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the node's heartbeat after the flood was not read")
		}
	}
	select {
	case <-p.slow:
	default:
		t.Fatal("the stalled request was not given up on")
	}
	if q := n.queued.Load(); q > maxQueuedPerReq || q != int64(len(p.ch))*queuedSize(protocol.Msg{Data: data}) || g.qbytes.Load() != q {
		t.Fatalf("queued: node %d, gateway %d, %d messages", q, g.qbytes.Load(), len(p.ch))
	}
	close(p.done)
	p.finish()
	if n.queued.Load() != 0 || g.qbytes.Load() != 0 {
		t.Fatalf("after the request: node %d, gateway %d", n.queued.Load(), g.qbytes.Load())
	}
}

// A frame larger than its type allows ends the node's connection before anything is queued; an
// error frame within its limit is kept with its text cut to maxErrorText.
func TestNodeOversizedFrames(t *testing.T) {
	t.Parallel()
	pad := func(n int) string { return strings.Repeat("x", n) }
	small := json.RawMessage(`{"choices":[]}`)
	for _, c := range []struct {
		name string
		m    protocol.Msg
	}{
		{"chunk data", protocol.Msg{Type: protocol.TypeChunk, ReqID: "r1", Data: json.RawMessage(`"` + pad(maxChunkBytes) + `"`)}},
		{"chunk beyond the read limit", protocol.Msg{Type: protocol.TypeChunk, ReqID: "r1", Data: small, Error: pad(maxFrame)}},
		{"chunk frame", protocol.Msg{Type: protocol.TypeChunk, ReqID: "r1", Data: json.RawMessage(`"` + pad(60<<10) + `"`), Error: pad(10 << 10)}},
		{"done", protocol.Msg{Type: protocol.TypeDone, ReqID: "r1", Error: pad(maxControlFrame)}},
		{"heartbeat", protocol.Msg{Type: protocol.TypeHeartbeat, Body: json.RawMessage(`"` + pad(maxControlFrame) + `"`)}},
		{"unknown type", protocol.Msg{Type: "status", Error: pad(maxControlFrame)}},
		{"error", protocol.Msg{Type: protocol.TypeError, ReqID: "r1", Error: pad(maxErrorFrame)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, srv := limitsGateway(t)
			_, write, n := rawNode(t, g, srv, "big")
			p := g.newPending(n)
			n.mu.Lock()
			n.pending["r1"] = p
			n.mu.Unlock()
			write(c.m)
			waitGone(t, n, c.name)
			if len(p.ch) != 0 || n.queued.Load() != 0 {
				t.Fatalf("%d messages queued", len(p.ch))
			}
		})
	}

	g, srv := limitsGateway(t)
	_, write, n := rawNode(t, g, srv, "err")
	p := g.newPending(n)
	n.mu.Lock()
	n.pending["r1"] = p
	n.mu.Unlock()
	write(protocol.Msg{Type: protocol.TypeError, ReqID: "r1", Error: "engine returned 500: " + pad(10<<10)})
	select {
	case m := <-p.ch:
		if len(m.Error) != maxErrorText || !strings.HasPrefix(m.Error, "engine returned 500") {
			t.Fatalf("error text: %d bytes", len(m.Error))
		}
	case <-testkit.After(5 * time.Second):
		t.Fatal("the error was not delivered")
	}

	// A hello beyond its limit is refused.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := http.Header{}
	h.Set("Authorization", "Bearer node-token")
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/node/connect", &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(protocol.Msg{Type: protocol.TypeHello, NodeID: "huge", Protocol: protocol.LegacyVersion, Agent: pad(maxHelloFrame),
		Models: []protocol.ModelInfo{{Name: "qwen3.8-27b-q4", Slots: 1}}})
	c.Write(ctx, websocket.MessageText, b)
	if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("hello beyond its limit: %v", err)
	}
}

// An answer may hold at most its byte budget: by its chunks, more with logprobs, never more than
// maxStreamed, also for a max_tokens so large that the multiplication would overflow.
func TestStreamBudget(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		chunks   int
		logprobs bool
		want     int
	}{
		{258, false, streamBase + 258<<10},
		{258, true, streamBase + 258<<13},
		{2*16384 + 256, false, streamBase + (2*16384+256)<<10},
		{1 << 40, false, maxStreamed},
		{-5, false, maxStreamed},
	} {
		if got := streamBudget(c.chunks, c.logprobs); got != c.want {
			t.Errorf("%d chunks, logprobs %v: %d, want %d", c.chunks, c.logprobs, got, c.want)
		}
	}
}

// A request given up on because the gateway's or its node's queue budget stayed full ends its
// stream with an error event that says so, not as a slow client and not cut off silently.
func TestQueueBudgetEndsStreamWithError(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		fill func(g *Gateway, n *nodeConn)
		want string
	}{
		{"gateway", func(g *Gateway, _ *nodeConn) { g.qbytes.Store(maxQueuedTotal) },
			`"error":{"message":"the gateway is busy; try again","type":"server_error"}`},
		{"node", func(_ *Gateway, n *nodeConn) { n.queued.Store(maxQueuedPerNode) },
			`"error":{"code":"node_failed","message":"the node sent more than the gateway can hold for it; try again","type":"server_error"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newTestGateway(t, Config{Keys: map[string]KeyInfo{"user-key": {User: "alice"}},
				NodeTokens: map[string]NodeToken{"node-token": {Operator: "op1", OperatorTerms: OperatorTermsVersion}}})
			srv := httptest.NewServer(g.Handler())
			t.Cleanup(func() { srv.Close(); g.Close() })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h := http.Header{}
			h.Set("Authorization", "Bearer node-token")
			ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/node/connect", &websocket.DialOptions{HTTPHeader: h})
			if err != nil {
				t.Fatal(err)
			}
			write := func(m protocol.Msg) { b, _ := json.Marshal(m); ws.Write(ctx, websocket.MessageText, b) }
			write(protocol.Msg{Type: protocol.TypeHello, NodeID: "q", Protocol: protocol.LegacyVersion,
				Models: []protocol.ModelInfo{{Name: "qwen3.8-27b-q4", Roles: []string{"deep"}, Slots: 2}}})
			reqID := make(chan string, 1)
			go func() {
				for {
					_, b, err := ws.Read(ctx)
					if err != nil {
						return
					}
					var m protocol.Msg
					json.Unmarshal(b, &m)
					if m.Type == protocol.TypeRequest {
						reqID <- m.ReqID
					}
				}
			}()
			var n *nodeConn
			testkit.Eventually(t, "the node to connect", func() bool {
				g.editRoutingForTest(func(rs *routingView) { n = rs.node["q"] })
				return n != nil
			})
			req, _ := http.NewRequest("POST", srv.URL+"/v1/chat/completions", strings.NewReader(`{"model":"deep","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
			req.Header.Set("Authorization", "Bearer user-key")
			done := make(chan string, 1)
			gotFirst := make(chan struct{}) // closed once the client has the first chunk
			go func() {
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					done <- err.Error()
					return
				}
				defer resp.Body.Close()
				var out []byte
				buf := make([]byte, 4096)
				for first := false; ; {
					k, err := resp.Body.Read(buf)
					out = append(out, buf[:k]...)
					if !first && bytes.Contains(out, []byte("first")) {
						first = true
						close(gotFirst)
					}
					if err != nil {
						break
					}
				}
				done <- string(out)
			}()
			id := <-reqID
			write(protocol.Msg{Type: protocol.TypeChunk, ReqID: id, Data: json.RawMessage(`{"choices":[{"index":0,"delta":{"content":"first"}}]}`)})
			testkit.Eventually(t, "the first chunk to be taken off the queue", func() bool {
				n.mu.Lock()
				p := n.pending[id]
				n.mu.Unlock()
				return p != nil && len(p.ch) == 0 && n.queued.Load() == 0
			})
			// The answer started: the client has the first chunk, so the gateway can no longer answer
			// with an error status (before that, a full queue is a plain 503).
			select {
			case <-gotFirst:
			case out := <-done:
				t.Fatalf("the stream ended before the second chunk: %s", out)
			case <-testkit.After(10 * time.Second):
				t.Fatal("the client did not get the first chunk")
			}
			c.fill(g, n)
			write(protocol.Msg{Type: protocol.TypeChunk, ReqID: id, Data: json.RawMessage(`{"choices":[{"index":0,"delta":{"content":"second"}}]}`)})
			select {
			case out := <-done:
				if !strings.Contains(out, "first") || strings.Contains(out, "second") || !strings.Contains(out, c.want) {
					t.Fatalf("stream: %s", out)
				}
			case <-testkit.After(10 * time.Second):
				t.Fatal("the stream did not end")
			}
		})
	}
}

// A node token that connects more often than node_hellos_per_minute and node_hello_burst allow is
// refused with 429 and Retry-After before the upgrade, which the node agent retries with its backoff;
// a refill lets it in again. The refusal is logged once per token and minute without the token, and
// counted on the operations page.
func TestNodeHelloRateLimit(t *testing.T) {
	t.Parallel()
	const token = "node-token-hello-secret-7f3a"
	var logs lockedBuffer
	g, err := New(Config{NodeTokens: map[string]NodeToken{token: {Operator: "op1", NodeID: "n-hello"}}, NodeHellosPerMinute: 60, NodeHelloBurst: 2},
		slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	var clockMu sync.Mutex
	g.lim.hellos = hellolimit.New(hellolimit.Options{PerMinute: 60, Burst: 2, Now: func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return now }})
	srv := httptest.NewServer(g.Handler())
	t.Cleanup(func() { srv.Close(); g.Close() })
	dial := func() (*http.Response, error) { return helloDial(t, srv, token) }
	for i := range 2 {
		if _, err := dial(); err != nil {
			t.Fatalf("attempt %d of the burst: %v", i+1, err)
		}
	}
	for range 3 {
		resp, err := dial()
		if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "1" {
			t.Fatalf("over the burst: err %v, response %+v", err, resp)
		}
	}
	clockMu.Lock()
	now = now.Add(time.Second)
	clockMu.Unlock()
	if _, err := dial(); err != nil {
		t.Fatalf("after a refill: %v", err)
	}
	// The bucket is empty again. With the token gone from the config, an attempt that reached
	// authentication would get 401: the 429 shows it was refused before.
	g.editRoutingForTest(func(r *routingView) { delete(r.tokens, token) })
	if resp, err := dial(); err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("an empty bucket before authentication: err %v, response %+v", err, resp)
	}
	clockMu.Lock()
	now = now.Add(time.Second)
	clockMu.Unlock()
	if resp, err := dial(); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("after a refill, the revoked token: err %v, response %+v", err, resp)
	}
	out := logs.String()
	if strings.Count(out, "too many attempts") != 1 || !strings.Contains(out, "node=n-hello") || !strings.Contains(out, "token_id="+keyHash(token)[:12]) {
		t.Errorf("want one refusal line naming the node and the token id:\n%s", out)
	}
	if strings.Contains(out, token) || strings.Contains(out, "secret") {
		t.Errorf("the log shows the token:\n%s", out)
	}
	d := g.opsData("", opsTabNodes, time.Now())
	if d.HelloDenied != 4 || d.HelloLimit == "" {
		t.Errorf("ops page: %d refused (%q), want 4", d.HelloDenied, d.HelloLimit)
	}
	var page bytes.Buffer
	if err := opsTmpl.Execute(&page, d); err != nil || !strings.Contains(page.String(), "<strong data-hello-refused>4</strong>") {
		t.Errorf("ops page: %v", err)
	}
}

// helloDial opens a node connection to srv with token and closes it at once: the HTTP response, and
// the error when it was not upgraded.
func helloDial(t *testing.T, srv *httptest.Server, token string) (*http.Response, error) {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+token)
	c, resp, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/node/connect", &websocket.DialOptions{HTTPHeader: h})
	if err == nil {
		c.CloseNow()
	}
	return resp, err
}

// The hello limit's defaults follow max_nodes_per_token (the default 8 when it is below 0); -1 turns
// it off, and below that is an error; set values are the limiter's.
func TestNodeHelloRateConfig(t *testing.T) {
	t.Parallel()
	g := newTestGateway(t, Config{NodeTokens: map[string]NodeToken{"tok-a": {Operator: "op1"}}, NodeHellosPerMinute: 1, NodeHelloBurst: 3})
	srv := httptest.NewServer(g.Handler())
	for i := range 3 {
		if _, err := helloDial(t, srv, "tok-a"); err != nil {
			t.Fatalf("attempt %d of a burst of 3: %v", i+1, err)
		}
	}
	if resp, err := helloDial(t, srv, "tok-a"); err == nil || resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "60" {
		t.Fatalf("the 4th attempt at 1 a minute, burst 3: err %v, response %+v", err, resp)
	}
	srv.Close()
	g.Close()
	g = newTestGateway(t, Config{MaxNodesPerToken: -1})
	if g.cfg.NodeHellosPerMinute != 64 || g.cfg.NodeHelloBurst != 64 || g.lim.hellos == nil {
		t.Errorf("with max_nodes_per_token -1: %d a minute, burst %d", g.cfg.NodeHellosPerMinute, g.cfg.NodeHelloBurst)
	}
	g.Close()
	g = newTestGateway(t, Config{})
	if g.cfg.NodeHellosPerMinute != 64 || g.cfg.NodeHelloBurst != 64 || g.lim.hellos == nil {
		t.Errorf("defaults %d a minute, burst %d", g.cfg.NodeHellosPerMinute, g.cfg.NodeHelloBurst)
	}
	g.Close()
	g = newTestGateway(t, Config{MaxNodesPerToken: 20})
	if g.cfg.NodeHellosPerMinute != 160 || g.cfg.NodeHelloBurst != 160 {
		t.Errorf("with 20 nodes per token: %d a minute, burst %d", g.cfg.NodeHellosPerMinute, g.cfg.NodeHelloBurst)
	}
	g.Close()
	for _, c := range []Config{{NodeHellosPerMinute: -1}, {NodeHelloBurst: -1}} {
		g = newTestGateway(t, c)
		if g.lim.hellos != nil || !g.lim.hellos.Allow("k", hellolimit.Who{}).OK {
			t.Errorf("%+v: the limit is on", c)
		}
		if d := g.opsData("", opsTabNodes, time.Now()); d.HelloLimit != "" {
			t.Errorf("%+v: the ops page shows a limit", c)
		}
		g.Close()
	}
	if _, err := New(Config{NodeHelloBurst: -2}, slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
		t.Error("node_hello_burst -2 accepted")
	}
}
