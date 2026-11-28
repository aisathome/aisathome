// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aisathome/aisathome/protocol"
)

// redoRig is a gateway with hand-written nodes: the first request any of them gets runs first (a
// failure), every later one runs then (by default a whole answer).
type redoRig struct {
	t      *testing.T
	g      *Gateway
	srv    *httptest.Server
	first  func(w *redoNode, reqID string)
	then   func(w *redoNode, reqID string)
	script func(w *redoNode, reqID, body string) // if set, runs every request instead of first and then
	served atomic.Int32                          // requests the nodes got
	mu     sync.Mutex
	got    map[string]int // requests per node
}

type redoNode struct {
	id    string
	write func(protocol.Msg)
	close func()
}

func newRedoRig(t *testing.T, first func(*redoNode, string)) *redoRig {
	t.Helper()
	g := newTestGateway(t, Config{ChatRulesOff: true, QueueTimeoutSec: 2,
		Keys: map[string]KeyInfo{"user-key": {User: "alice"}},
		NodeTokens: map[string]NodeToken{"node-token": {Operator: "op1"}, "own-token": {Operator: "me"},
			"other-token": {Operator: "op2"}}})
	srv := httptest.NewServer(g.Handler())
	t.Cleanup(func() { srv.Close(); g.Close() })
	return &redoRig{t: t, g: g, srv: srv, first: first, then: answer, got: map[string]int{}}
}

// answer sends a whole answer: "Hello, world", its end and usage.
func answer(n *redoNode, id string) {
	for _, p := range []string{"Hello", ", ", "world"} {
		n.write(textChunk(id, p))
	}
	n.write(protocol.Msg{Type: protocol.TypeChunk, ReqID: id, Data: json.RawMessage(`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)})
	n.write(protocol.Msg{Type: protocol.TypeDone, ReqID: id, Usage: &protocol.Usage{PromptTokens: 12, CompletionTokens: 3}})
}

func textChunk(id, text string) protocol.Msg {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": text}}}})
	return protocol.Msg{Type: protocol.TypeChunk, ReqID: id, Data: b}
}

// dropMid sends part of an answer and goes away, as a pilot BOINC stopped.
func dropMid(n *redoNode, id string) {
	n.write(textChunk(id, "Hel"))
	time.Sleep(50 * time.Millisecond)
	n.close()
}

// dropEarly goes away before any output, as a node stopped while it read the prompt.
func dropEarly(n *redoNode, _ string) { n.close() }

// engineDies sends part of an answer, then its engine fails; the node stays connected.
func engineDies(n *redoNode, id string) {
	n.write(textChunk(id, "Hel"))
	time.Sleep(50 * time.Millisecond)
	n.write(protocol.Msg{Type: protocol.TypeError, ReqID: id, Error: "engine stream ended early"})
}

// node connects a node with token and models; paused sends the paused heartbeat right after hello.
func (r *redoRig) node(id, token string, paused bool, models ...protocol.ModelInfo) {
	r.t.Helper()
	if len(models) == 0 {
		models = []protocol.ModelInfo{{Name: "qwen3.8-27b-q4", Roles: []string{"deep"}, Slots: 2, Ctx: 32768}}
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.t.Cleanup(cancel)
	h := http.Header{}
	h.Set("Authorization", "Bearer "+token)
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(r.srv.URL, "http")+"/v1/node/connect", &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		r.t.Fatal(err)
	}
	var wmu sync.Mutex
	n := &redoNode{id: id, write: func(m protocol.Msg) {
		b, _ := json.Marshal(m)
		wmu.Lock()
		defer wmu.Unlock()
		c.Write(ctx, websocket.MessageText, b)
	}, close: func() { c.Close(websocket.StatusGoingAway, "pilot: sigterm") }}
	n.write(protocol.Msg{Type: protocol.TypeHello, NodeID: id, Protocol: protocol.LegacyVersion, Models: models})
	if paused {
		n.write(protocol.Msg{Type: protocol.TypeHeartbeat, Paused: true})
	}
	go func() {
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			var m protocol.Msg
			json.Unmarshal(b, &m)
			if m.Type != protocol.TypeRequest {
				continue
			}
			r.mu.Lock()
			r.got[id]++
			r.mu.Unlock()
			if r.script != nil {
				r.served.Add(1)
				go r.script(n, m.ReqID, string(m.Body))
			} else if r.served.Add(1) == 1 {
				go r.first(n, m.ReqID)
			} else {
				go r.then(n, m.ReqID)
			}
		}
	}()
	waitFor(r.t, func() bool {
		r.g.mu.Lock()
		cn := r.g.node[id]
		r.g.mu.Unlock()
		if cn == nil {
			return false
		}
		cn.mu.Lock()
		defer cn.mu.Unlock()
		return cn.paused == paused
	})
}

func (r *redoRig) requests(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.got[id]
}

// post sends a chat request and returns the status and the whole body.
func (r *redoRig) post(body string) (int, string) {
	r.t.Helper()
	req, _ := http.NewRequest("POST", r.srv.URL+"/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer user-key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	var b strings.Builder
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		b.WriteString(sc.Text() + "\n")
	}
	return resp.StatusCode, b.String()
}

// kinds sums today's failure counts of node id (failures.go).
func (r *redoRig) kinds(id string) map[string]int {
	f := r.g.fails
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]int{}
	for _, row := range f.days[time.Now().UTC().Format(time.DateOnly)] {
		if row.Node == id {
			for k, n := range row.Kinds {
				out[k] += n
			}
		}
	}
	return out
}

// budget is what the requester's key was charged today; it waits for a request's charge to settle
// (it is made as the request's handler returns, just after the client has the answer).
func (r *redoRig) budget(min int64) int64 {
	var used int64
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if used = r.g.budget.used1("user-key", time.Now()); used >= min && min > 0 {
			break
		}
	}
	time.Sleep(50 * time.Millisecond) // and nothing more after it
	return r.g.budget.used1("user-key", time.Now())
}

const (
	redoBody       = `{"model":"deep","messages":[{"role":"user","content":"hi"}]}`
	redoStreamBody = `{"model":"deep","stream":true,"messages":[{"role":"user","content":"hi"}]}`
)

// redoLongStream is a streamed request long enough for the routing to remember which node holds it
// (whole cache blocks): its retry would stick to that node.
var redoLongStream = `{"model":"deep","stream":true,"messages":[{"role":"user","content":"` +
	strings.Repeat("Prove that the sum of two even numbers is even. ", 400) + `"}]}`

// wholeStream reports whether a stream holds the whole answer and its end, and no error event.
func wholeStream(body string) bool {
	return strings.Contains(body, `"Hello"`) && strings.Contains(body, `"world"`) && strings.Contains(body, "data: [DONE]") &&
		!strings.Contains(body, `"error"`) && !strings.Contains(body, `"Hel"`)
}

// A node that goes away in the middle of a non-streaming answer, or before a stream's first chunk:
// the gateway redoes the request on another node and the client gets one whole answer, charged to
// its budget once (as the same answer without the failure is). The failed node's row counts the
// failure and the redo; a paused node is never chosen for the redo.
func TestRedoBeforeOutput(t *testing.T) {
	clean := newRedoRig(t, answer)
	clean.node("a", "node-token", false)
	if code, body := clean.post(redoBody); code != 200 || !strings.Contains(body, "Hello, world") {
		t.Fatalf("clean answer: %d %s", code, body)
	}
	want := clean.budget(1)
	if want <= 0 {
		t.Fatal("the clean answer charged nothing")
	}
	for _, c := range []struct {
		name, body string
		first      func(*redoNode, string)
	}{
		{"non-streaming, dropped mid-answer", redoBody, dropMid},
		{"non-streaming, engine failed mid-answer", redoBody, engineDies},
		{"stream, dropped before output", redoStreamBody, dropEarly},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRedoRig(t, c.first)
			r.node("a", "node-token", false)
			r.node("b", "node-token", false)
			r.node("paused", "node-token", true)
			code, body := r.post(c.body)
			if code != 200 {
				t.Fatalf("HTTP %d: %s", code, body)
			}
			if c.body == redoBody && (!strings.Contains(body, `"content":"Hello, world"`) || strings.Contains(body, "Hel\"")) {
				t.Fatalf("not one whole answer: %s", body)
			}
			if c.body == redoStreamBody && !wholeStream(body) {
				t.Fatalf("not one whole stream: %s", body)
			}
			if r.requests("paused") != 0 || r.requests("a")+r.requests("b") != 2 {
				t.Fatalf("requests: a %d, b %d, paused %d", r.requests("a"), r.requests("b"), r.requests("paused"))
			}
			failed, other := "a", "b"
			if r.kinds("b")["ok"] == 0 {
				failed, other = "b", "a"
			}
			fk, ok := r.kinds(failed), r.kinds(other)
			if fk[kindRedone] != 1 || fk[kindOK] != 0 || ok[kindOK] != 1 || ok[kindRedone] != 0 {
				t.Fatalf("failure counts: failed %v, answered %v", fk, ok)
			}
			if n := fk["failed:node disconnected"] + fk["failed:engine stream ended early"]; n != 1 {
				t.Fatalf("the failure is not counted as such: %v", fk)
			}
			if got := r.budget(want); got != want {
				t.Fatalf("budget charged %d, the answer alone costs %d", got, want)
			}
		})
	}
}

// A request is redone at most maxRedos times; it then fails with 502 and is charged once, for the
// attempt it ended with (as a request on a single failing node is).
func TestRedoBounded(t *testing.T) {
	one := newRedoRig(t, dropMid)
	one.node("a", "node-token", false)
	if code, _ := one.post(redoBody); code != http.StatusBadGateway {
		t.Fatalf("one failing node: HTTP %d", code)
	}
	want := one.budget(1)
	if want <= 0 {
		t.Fatal("a failed attempt with output charged nothing")
	}

	r := newRedoRig(t, dropMid)
	r.then = dropMid
	for _, id := range []string{"a", "b", "c", "d"} {
		r.node(id, "node-token", false)
	}
	code, body := r.post(redoBody)
	if code != http.StatusBadGateway || !strings.Contains(body, "request failed on all available nodes") {
		t.Fatalf("HTTP %d %s", code, body)
	}
	if n := r.served.Load(); n != 3 {
		t.Fatalf("%d attempts, want 3: the first and 2 redos", n)
	}
	redone := 0
	for _, id := range []string{"a", "b", "c", "d"} {
		redone += r.kinds(id)[kindRedone]
	}
	if redone != 2 {
		t.Fatalf("%d attempts counted as redone, want 2", redone)
	}
	if got := r.budget(want); got != want {
		t.Fatalf("budget charged %d, want one attempt's %d", got, want)
	}
}

// A stream that already carried text is not redone: it ends with a retryable error event, and the
// client's retry, the same conversation, goes to another node, although the routing would otherwise
// prefer the node that failed (it holds the conversation).
func TestRedoStreamWithOutputEndsRetryable(t *testing.T) {
	for _, c := range []struct {
		name    string
		first   func(*redoNode, string)
		message string
	}{
		{"node gone", dropMid, "the node serving this answer went away before it finished; try again"},
		// The failed node stays connected and free: only the avoidance keeps the retry off it.
		{"engine failed", engineDies, "engine stream ended early; try again"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRedoRig(t, c.first)
			r.node("a", "node-token", false)
			r.node("b", "node-token", false)
			code, body := r.post(redoLongStream)
			want := `data: {"error":{"code":"node_failed","message":"` + c.message + `","type":"server_error"}}`
			if code != 200 || !strings.Contains(body, `"Hel"`) || !strings.Contains(body, want) || strings.Contains(body, "[DONE]") ||
				strings.Contains(body, `"world"`) {
				t.Fatalf("HTTP %d, stream does not end with the retryable error: %s", code, body)
			}
			if r.served.Load() != 1 {
				t.Fatalf("a stream with output was redone: %d attempts", r.served.Load())
			}
			failed, other := "a", "b"
			if r.requests("b") == 1 {
				failed, other = "b", "a"
			}
			if r.kinds(failed)[kindRedone] != 0 {
				t.Fatalf("counted as redone: %v", r.kinds(failed))
			}
			// The client retries the same request.
			code, body = r.post(redoLongStream)
			if code != 200 || !wholeStream(body) {
				t.Fatalf("retry: HTTP %d %s", code, body)
			}
			if r.requests(other) != 1 || r.requests(failed) != 1 {
				t.Fatalf("the retry went back to the node that failed it: %s %d, %s %d", failed, r.requests(failed), other, r.requests(other))
			}
		})
	}
}

// The avoidance is an order, not a ban: with only the failed node free, the retry goes there.
func TestRedoAvoidedNodeStillServes(t *testing.T) {
	r := newRedoRig(t, engineDies)
	r.node("a", "node-token", false)
	if code, body := r.post(redoLongStream); code != 200 || !strings.Contains(body, `"error"`) {
		t.Fatalf("first: HTTP %d %s", code, body)
	}
	if code, body := r.post(redoLongStream); code != 200 || !wholeStream(body) || r.requests("a") != 2 {
		t.Fatalf("retry: HTTP %d, %d requests: %s", code, r.requests("a"), body)
	}
}

// A redo keeps the request's route: the session's model, the project's min_node_ctx and the
// requester's own nodes only. With nothing else allowed it ends with 502; the same nodes without the
// restriction answer (the redo went to the other node).
func TestRedoKeepsTheRoute(t *testing.T) {
	big := protocol.ModelInfo{Name: "qwen3.8-27b", Roles: []string{"deep"}, Slots: 2, Ctx: 196608}
	small := protocol.ModelInfo{Name: "qwen3.8-27b-q3", Roles: []string{"deep"}, Slots: 2, Ctx: 81920}
	for _, c := range []struct {
		name     string
		restrict func(*chatJob)
		session  string // the 502 names the session's model
	}{
		{"session model", func(j *chatJob) { j.rt.model = "qwen3.8-27b" }, "qwen3.8-27b"},
		{"min_node_ctx", func(j *chatJob) { j.rt.minCtx = 131072 }, ""},
		{"own nodes only", func(j *chatJob) { j.rt.self, j.rt.onlySelf = "me", true }, ""},
	} {
		for _, restricted := range []bool{true, false} {
			r := newRedoRig(t, dropMid)
			r.node("own-big", "own-token", false, big)
			r.node("other-small", "other-token", false, small)
			caller := &chatCaller{acct: KeyInfo{User: "alice"}, userKey: "alice", class: ClassAgent, charge: []string{"alice"}}
			job := prepared(t, r.g, caller, "hi", nil)
			if restricted {
				c.restrict(job)
			}
			w := httptest.NewRecorder()
			r.g.chatExecute(w, httptest.NewRequest("POST", "/v1/chat/completions", nil), job)
			switch {
			case restricted && (w.Code != http.StatusBadGateway || r.requests("other-small") != 0 || r.requests("own-big") != 1):
				t.Fatalf("%s: HTTP %d %s; own-big %d, other-small %d", c.name, w.Code, w.Body, r.requests("own-big"), r.requests("other-small"))
			case restricted && c.session != "" && !strings.Contains(w.Body.String(), c.session):
				t.Fatalf("%s: the 502 does not name the session's model: %s", c.name, w.Body)
			case !restricted && (w.Code != 200 || r.served.Load() != 2):
				t.Fatalf("%s, unrestricted: HTTP %d after %d attempts: %s", c.name, w.Code, r.served.Load(), w.Body)
			}
		}
	}
}

// The remembered failures are per requester and prompt (a request that repeats or continues the failed
// prompt, not another conversation), expire, and are bounded.
func TestAvoids(t *testing.T) {
	g := newTestGateway(t, Config{})
	defer g.Close()
	conv := func(s string) []uint64 { return g.pcache.blockHashes(s) }
	failed := strings.Repeat("a long agent session's prompt ", 100)
	a := newAvoids()
	now := time.Now()
	a.add("alice", "n1", conv(failed), now)
	a.add("alice", "n2", conv(failed), now.Add(time.Minute))
	if got := a.nodes("alice", conv(failed), now.Add(time.Second)); !got["n1"] || !got["n2"] || len(got) != 2 {
		t.Fatalf("the same prompt avoids %v", got)
	}
	if got := a.nodes("alice", conv(failed+strings.Repeat(" and its next turn", 50)), now); !got["n1"] {
		t.Fatalf("a prompt that continues it avoids %v", got)
	}
	if got := a.nodes("alice", conv(strings.Repeat("another session ", 100)), now); got != nil {
		t.Fatalf("another conversation avoids %v", got)
	}
	if got := a.nodes("alice", conv(failed[:len(failed)/2]), now); got != nil {
		t.Fatalf("a shorter prompt avoids %v", got)
	}
	if got := a.nodes("bob", conv(failed), now); got != nil {
		t.Fatalf("another requester avoids %v", got)
	}
	if got := a.nodes("alice", conv(failed), now.Add(avoidFor+time.Second)); !got["n2"] || got["n1"] {
		t.Fatalf("after n1 expired: %v", got)
	}
	if got := a.nodes("alice", conv(failed), now.Add(avoidFor+2*time.Minute)); got != nil {
		t.Fatalf("after both expired: %v", got)
	}
	a.add("carol", "n", conv("short"), now) // no whole block: sticks nowhere, not remembered
	if len(a.m["carol"]) != 0 {
		t.Fatalf("a prompt without a whole block is remembered: %v", a.m["carol"])
	}
	for i := range avoidPerWho + 5 {
		a.add("dave", "n", conv(failed+strings.Repeat("x", 256*(i+1))), now)
	}
	if len(a.m["dave"]) != avoidPerWho {
		t.Fatalf("%d prompts remembered for one requester, at most %d", len(a.m["dave"]), avoidPerWho)
	}
	for i := range maxAvoid + 10 {
		a.add(string(rune('a'+i%26))+strings.Repeat("x", i/26), "n", conv(failed), now)
	}
	if len(a.m) > maxAvoid {
		t.Fatalf("%d requesters remembered, at most %d", len(a.m), maxAvoid)
	}
	a.add("late", "n", conv(failed), now.Add(avoidFor+time.Second)) // the old ones expired: room again
	if a.nodes("late", conv(failed), now.Add(avoidFor+2*time.Second)) == nil {
		t.Fatal("a new failure is not remembered once the old ones expired")
	}
	var nilA *avoids
	nilA.add("x", "n", conv(failed), now)
	if nilA.nodes("x", conv(failed), now) != nil {
		t.Fatal("nil avoids")
	}
}

// Which failures make a node avoided: its own, not the client's, the gateway's, a guard's or a
// preemption, nor a conversation too long for its context.
func TestNodeAtFault(t *testing.T) {
	for _, c := range []struct {
		err        error
		clientGone bool
		want       bool
	}{
		{errors.New("node disconnected"), false, true},
		{errors.New("node stalled"), false, true},
		{errors.New("engine stream ended early"), false, true},
		{errTooMuchOutput, false, true},
		{nil, false, false},
		{context.Canceled, true, false},
		{errors.New("node disconnected"), true, false},
		{errClientSlow, false, false},
		{errPreempted, false, false},
		{&guardError{"rule"}, false, false},
		{errGatewayBusy, false, false},
		{errors.New("context_length_exceeded"), false, false},
	} {
		if got := nodeAtFault(c.err, c.clientGone); got != c.want {
			t.Errorf("nodeAtFault(%v, %v) = %v", c.err, c.clientGone, got)
		}
	}
}

// An attempt that fails after the request's queue deadline (here 2 s) still gets a redo that waits
// for a busy node (redoWait), rather than failing at once because the deadline has passed.
func TestRedoWaitsPastTheQueueDeadline(t *testing.T) {
	r := newRedoRig(t, nil)
	var dropped atomic.Bool
	r.script = func(n *redoNode, id, body string) {
		switch {
		case strings.Contains(body, "blocker"):
			time.Sleep(3500 * time.Millisecond)
			answer(n, id)
		case dropped.CompareAndSwap(false, true): // the target's first attempt: runs past the deadline, then fails
			n.write(textChunk(id, "Hel"))
			time.Sleep(2500 * time.Millisecond)
			n.close()
		default:
			answer(n, id)
		}
	}
	one := protocol.ModelInfo{Name: "qwen3.8-27b-q4", Roles: []string{"deep"}, Slots: 1, Ctx: 32768}
	r.node("a", "node-token", false, one)
	r.node("b", "node-token", false, one)
	blocked := make(chan int, 1)
	go func() {
		code, _ := r.post(`{"model":"deep","messages":[{"role":"user","content":"blocker"}]}`)
		blocked <- code
	}()
	waitFor(t, func() bool { return r.served.Load() == 1 })
	if code, body := r.post(redoBody); code != 200 || !strings.Contains(body, "Hello, world") {
		t.Fatalf("HTTP %d: %s", code, body)
	}
	if code := <-blocked; code != 200 {
		t.Fatalf("blocker: HTTP %d", code)
	}
	if r.served.Load() != 3 {
		t.Fatalf("%d attempts, want 3", r.served.Load())
	}
}
