// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aisathome/aisathome/internal/testkit"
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
	start := time.Now() // the counts' clock: one day, even across UTC midnight (kinds)
	g := newTestGateway(t, Config{ChatRulesOff: true, QueueTimeoutSec: 2, Now: func() time.Time { return start },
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
func (r *redoRig) node(id, token string, paused bool, models ...protocol.ModelInfo) *redoNode {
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
		var cn *nodeConn
		r.g.editRoutingForTest(func(rs *routingView) { cn = rs.node[id] })
		if cn == nil {
			return false
		}
		cn.mu.Lock()
		defer cn.mu.Unlock()
		return cn.paused == paused
	})
	return n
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
	out := map[string]int{}
	today := r.g.countsNow().UTC().Format(time.DateOnly)
	for _, day := range r.g.fails.Snapshot() {
		for _, row := range day.Rows {
			if day.Day == today && row.Node == id {
				for k, n := range row.Kinds {
					out[k] += n
				}
			}
		}
	}
	return out
}

// budget is what the requester's key was charged today; it waits for a request's charge to settle
// (it is made as the request's handler returns, just after the client has the answer).
func (r *redoRig) budget(min int64) int64 {
	testkit.Within(2*time.Second, 10*time.Millisecond, func() bool {
		return min > 0 && r.g.budget.used1("user-key", time.Now()) >= min
	})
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	failed := strings.Repeat("a long agent session's prompt ", 100)
	a := newAvoids()
	now := time.Now()
	a.add("alice", "n1", failed, now)
	a.add("alice", "n2", failed, now.Add(time.Minute))
	if got := a.nodes("alice", failed, now.Add(time.Second)); !got["n1"] || !got["n2"] || len(got) != 2 {
		t.Fatalf("the same prompt avoids %v", got)
	}
	if got := a.nodes("alice", failed+strings.Repeat(" and its next turn", 50), now); !got["n1"] {
		t.Fatalf("a prompt that continues it avoids %v", got)
	}
	if got := a.nodes("alice", strings.Repeat("another session ", 100), now); got != nil {
		t.Fatalf("another conversation avoids %v", got)
	}
	if got := a.nodes("alice", failed[:len(failed)/2], now); got != nil {
		t.Fatalf("a shorter prompt avoids %v", got)
	}
	if got := a.nodes("bob", failed, now); got != nil {
		t.Fatalf("another requester avoids %v", got)
	}
	// Another session that shares the long system prompt and differs only in its last few words (less
	// than a cache block) is another conversation.
	shared := strings.Repeat("the project's long system prompt ", 100)
	a.add("erin", "n1", shared+"user: fix the parser", now)
	if got := a.nodes("erin", shared+"user: add a test", now); got != nil {
		t.Fatalf("a session sharing only the system prompt avoids %v", got)
	}
	if got := a.nodes("erin", shared+"user: fix the parser\nassistant: done", now); !got["n1"] {
		t.Fatalf("the session's next turn avoids %v", got)
	}
	if got := a.nodes("alice", failed, now.Add(avoidFor+time.Second)); !got["n2"] || got["n1"] {
		t.Fatalf("after n1 expired: %v", got)
	}
	if got := a.nodes("alice", failed, now.Add(avoidFor+2*time.Minute)); got != nil {
		t.Fatalf("after both expired: %v", got)
	}
	a.add("carol", "n", "short", now) // shorter than a cache block: sticks nowhere, not remembered
	if len(a.m["carol"]) != 0 {
		t.Fatalf("a prompt without a whole block is remembered: %v", a.m["carol"])
	}
	for i := range avoidPerWho + 5 {
		a.add("dave", "n", failed+strings.Repeat("x", 256*(i+1)), now)
	}
	if len(a.m["dave"]) != avoidPerWho {
		t.Fatalf("%d prompts remembered for one requester, at most %d", len(a.m["dave"]), avoidPerWho)
	}
	for i := range maxAvoid + 10 {
		a.add(string(rune('a'+i%26))+strings.Repeat("x", i/26), "n", failed, now)
	}
	if len(a.m) > maxAvoid {
		t.Fatalf("%d requesters remembered, at most %d", len(a.m), maxAvoid)
	}
	a.add("late", "n", failed, now.Add(avoidFor+time.Second)) // the old ones expired: room again
	if a.nodes("late", failed, now.Add(avoidFor+2*time.Second)) == nil {
		t.Fatal("a new failure is not remembered once the old ones expired")
	}
	var nilA *avoids
	nilA.add("x", "n", failed, now)
	if nilA.nodes("x", failed, now) != nil {
		t.Fatal("nil avoids")
	}
}

// An attempt that fails after the request's queue deadline (here 2 s) still gets a redo that waits
// for a busy node (redoWait), rather than failing at once because the deadline has passed.
func TestRedoWaitsPastTheQueueDeadline(t *testing.T) {
	t.Parallel()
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

// engineError is the error event llama-server ends its stream with, as the node passes it on, and then
// the node's own error for the stream that ended without its end (node.go).
func engineError(n *redoNode, id, message string) {
	b, _ := json.Marshal(map[string]any{"error": map[string]any{"code": 500, "message": message, "type": "server_error"}})
	n.write(protocol.Msg{Type: protocol.TypeChunk, ReqID: id, Data: b})
	time.Sleep(20 * time.Millisecond)
	n.write(protocol.Msg{Type: protocol.TypeError, ReqID: id, Error: "engine stream ended before the answer was complete"})
}

// An error event in the engine's stream is never passed on. Before any output the request is redone
// (the event would have started a 200 stream and ruled the redo out); after some text the stream ends
// with the gateway's retryable error only, not the engine's first, which a client would stop at. A
// conversation too long for the context ends with the context error, and is not redone.
func TestRedoEngineErrorEvent(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, body string
		first      func(*redoNode, string)
		check      func(t *testing.T, r *redoRig, code int, body string)
	}{
		{"stream, first event", redoStreamBody, func(n *redoNode, id string) { engineError(n, id, "the engine broke") },
			func(t *testing.T, r *redoRig, code int, body string) {
				if code != 200 || !wholeStream(body) || r.served.Load() != 2 {
					t.Fatalf("not redone: HTTP %d after %d attempts: %s", code, r.served.Load(), body)
				}
			}},
		{"non-streaming", redoBody, func(n *redoNode, id string) { engineError(n, id, "the engine broke") },
			func(t *testing.T, r *redoRig, code int, body string) {
				if code != 200 || !strings.Contains(body, `"content":"Hello, world"`) || r.served.Load() != 2 {
					t.Fatalf("not redone: HTTP %d after %d attempts: %s", code, r.served.Load(), body)
				}
			}},
		{"stream, after text", redoStreamBody, func(n *redoNode, id string) {
			n.write(textChunk(id, "Hel"))
			time.Sleep(50 * time.Millisecond)
			engineError(n, id, "the engine broke")
		}, func(t *testing.T, r *redoRig, code int, body string) {
			want := `data: {"error":{"code":"node_failed","message":"the node's engine failed; try again","type":"server_error"}}`
			if code != 200 || !strings.Contains(body, `"Hel"`) || !strings.HasSuffix(strings.TrimSpace(body), want) ||
				strings.Count(body, `"error"`) != 1 || r.served.Load() != 1 {
				t.Fatalf("HTTP %d after %d attempts, not the gateway's error alone: %s", code, r.served.Load(), body)
			}
		}},
		{"stream, context exceeded", redoStreamBody, func(n *redoNode, id string) {
			engineError(n, id, "Context size has been exceeded.")
		}, func(t *testing.T, r *redoRig, code int, body string) {
			if code != http.StatusBadRequest || !strings.Contains(body, "context_length_exceeded") || r.served.Load() != 1 {
				t.Fatalf("HTTP %d after %d attempts: %s", code, r.served.Load(), body)
			}
			if len(r.g.avoid.m) != 0 {
				t.Fatalf("a conversation too long for the context made its node avoided: %v", r.g.avoid.m)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRedoRig(t, c.first)
			r.node("a", "node-token", false)
			r.node("b", "node-token", false)
			code, body := r.post(c.body)
			if strings.Contains(body, "the engine broke") || strings.Contains(body, `"code":500`) {
				t.Fatalf("the engine's error reached the client: %s", body)
			}
			c.check(t, r, code, body)
		})
	}
}

// eventWriter is a client that reads a stream: at the event that ends it with the failed node's error
// it runs at, as the client could act on it at once.
type eventWriter struct {
	*httptest.ResponseRecorder
	at func()
}

func (w *eventWriter) Write(b []byte) (int, error) {
	if strings.Contains(string(b), `"node_failed"`) {
		w.at()
	}
	return w.ResponseRecorder.Write(b)
}

// The failed node is remembered for the prompt before the client can read the stream's error event
// (it may retry at once), and also when the client leaves right after it.
func TestRedoBlameBeforeTheErrorEvent(t *testing.T) {
	t.Parallel()
	for _, leave := range []bool{false, true} {
		r := newRedoRig(t, engineDies)
		r.node("a", "node-token", false)
		caller := &chatCaller{acct: KeyInfo{User: "alice"}, userKey: "alice", class: ClassAgent, charge: []string{"alice"}}
		job := prepared(t, r.g, caller, strings.Repeat("Prove that the sum of two even numbers is even. ", 40),
			map[string]any{"stream": true})
		avoided := func() bool { return r.g.avoid.nodes(keyHash("alice"), job.req.conv.prompt, time.Now())["a"] }
		ctx, cancel := context.WithCancel(context.Background())
		var atEvent bool
		w := &eventWriter{ResponseRecorder: httptest.NewRecorder(), at: func() {
			atEvent = avoided()
			if leave {
				cancel()
			}
		}}
		r.g.chatExecute(w, httptest.NewRequest("POST", "/v1/chat/completions", nil).WithContext(ctx), job)
		cancel()
		if !strings.Contains(w.Body.String(), `"node_failed"`) {
			t.Fatalf("no error event: %s", w.Body)
		}
		if !atEvent || !avoided() {
			t.Fatalf("client leaves %v: the node is avoided at the error event %v, after it %v", leave, atEvent, avoided())
		}
	}
}

// A node that failed a request does not redo it, also not once it reconnected: the redo waits for
// another node.
func TestRedoExcludesTheNodeOnReconnect(t *testing.T) {
	t.Parallel()
	r := newRedoRig(t, nil)
	var hung atomic.Bool
	r.script = func(n *redoNode, id, body string) {
		switch {
		case strings.Contains(body, "blocker"):
			time.Sleep(1500 * time.Millisecond)
			answer(n, id)
		case n.id == "a" && hung.CompareAndSwap(false, true): // the first attempt: ended by the reconnect
		default:
			answer(n, id)
		}
	}
	one := protocol.ModelInfo{Name: "qwen3.8-27b-q4", Roles: []string{"deep"}, Slots: 1, Ctx: 32768}
	r.node("b", "node-token", false, one)
	blocked := make(chan int, 1)
	go func() {
		code, _ := r.post(`{"model":"deep","messages":[{"role":"user","content":"blocker"}]}`)
		blocked <- code
	}()
	waitFor(t, func() bool { return r.served.Load() == 1 })
	r.node("a", "node-token", false, one)
	got := make(chan string, 1)
	go func() {
		code, body := r.post(redoBody)
		got <- fmt.Sprint(code, " ", body)
	}()
	waitFor(t, func() bool { return hung.Load() })
	r.node("a", "node-token", false, one) // the same node connects again: its old connection is closed
	if res := <-got; !strings.HasPrefix(res, "200 ") || !strings.Contains(res, "Hello, world") {
		t.Fatalf("redo: %s", res)
	}
	if code := <-blocked; code != 200 {
		t.Fatalf("blocker: HTTP %d", code)
	}
	if r.requests("a") != 1 || r.requests("b") != 2 {
		t.Fatalf("requests: a %d, b %d; the redo went back to the node that failed it", r.requests("a"), r.requests("b"))
	}
}

// A retry of a request with a secret in it avoids the node that failed it, although each request's
// placeholder carries its own nonce (internal/privacy).
func TestRedoAvoidsAcrossSecretPlaceholders(t *testing.T) {
	t.Parallel()
	g := newTestGateway(t, Config{})
	defer g.Close()
	c := &chatCaller{acct: KeyInfo{User: "alice"}, userKey: "alice", class: ClassAgent, charge: []string{"alice"}}
	content := "deploy with " + fakeKey + strings.Repeat(" and check the logs", 100)
	first := prepared(t, g, c, content, nil)
	g.avoid.add(keyHash("alice"), "n1", first.req.conv.prompt, time.Now())
	retry := prepared(t, g, c, content, nil)
	if retry.req.conv.prompt == first.req.conv.prompt {
		t.Fatal("the placeholders have no nonce: the test tests nothing")
	}
	if !retry.rt.avoid["n1"] {
		t.Fatalf("the retry does not avoid the node that failed it: %v", retry.rt.avoid)
	}
}

// toolCallChunk is a piece of a streamed tool call's arguments.
func toolCallChunk(id, args string) protocol.Msg {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{
		"tool_calls": []any{map[string]any{"index": 0, "id": "call_1", "type": "function",
			"function": map[string]any{"name": "write_file", "arguments": args}}}}}}})
	return protocol.Msg{Type: protocol.TypeChunk, ReqID: id, Data: b}
}

// A stream that broke off is charged for what reached the client, not for a tool call the guard was
// still holding when its node went away.
func TestRedoBrokenStreamChargedForWhatWasDelivered(t *testing.T) {
	t.Parallel()
	plain := newRedoRig(t, dropMid)
	plain.node("a", "node-token", false)
	if code, body := plain.post(redoLongStream); code != 200 || !strings.Contains(body, "node_failed") {
		t.Fatalf("HTTP %d %s", code, body)
	}
	want := plain.budget(1)

	r := newRedoRig(t, func(n *redoNode, id string) {
		n.write(textChunk(id, "Hel"))
		for range 40 {
			n.write(toolCallChunk(id, strings.Repeat("held back ", 20)))
		}
		time.Sleep(50 * time.Millisecond)
		n.close()
	})
	r.node("a", "node-token", false)
	code, body := r.post(redoLongStream)
	if code != 200 || !strings.Contains(body, "node_failed") || strings.Contains(body, "held back") {
		t.Fatalf("HTTP %d %s", code, body)
	}
	if got := r.budget(want); got != want {
		t.Fatalf("charged %d, what reached the client costs %d", got, want)
	}
}

// A request given up on because it did not take the node's output in time, before any output reached
// the client, is not redone (the relay fell behind; another node would not change that) and is charged
// once.
func TestRedoNotForASlowClient(t *testing.T) {
	t.Parallel()
	r := newRedoRig(t, func(n *redoNode, id string) { n.write(textChunk(id, "Hel")) }) // then nothing more
	r.node("a", "node-token", false)
	r.node("b", "node-token", false)
	got := make(chan string, 1)
	go func() {
		code, body := r.post(redoBody)
		got <- fmt.Sprint(code, " ", body)
	}()
	var p *pendingReq
	waitFor(t, func() bool {
		var nodes []*nodeConn
		r.g.editRoutingForTest(func(rs *routingView) {
			for _, n := range rs.node {
				nodes = append(nodes, n)
			}
		})
		for _, n := range nodes {
			n.mu.Lock()
			for _, q := range n.pending {
				p = q
			}
			n.mu.Unlock()
		}
		return p != nil
	})
	// "Hel" taken: the relay counts a chunk's text before it buffers it (onChunk), and only an attempt
	// with text is charged.
	waitFor(t, func() bool { return r.g.buffered.Load() > 0 })
	p.giveUp(whyClientSlow)
	if res := <-got; !strings.HasPrefix(res, "503 ") {
		t.Fatalf("got %s, want 503", res)
	}
	if r.served.Load() != 1 {
		t.Fatalf("%d attempts: a request whose client was too slow was redone", r.served.Load())
	}
	if used := r.budget(1); used <= 0 {
		t.Fatal("the attempt was not charged")
	}
}

// A client that goes away while its request is being sent to the node leaves the node connected:
// the websocket library closes a connection whose write context ends mid-write, so the send must
// not end with the client. Here the client has gone before the request is even sent (pick does
// not look at the client), the widest form of that window.
func TestClientGoneLeavesTheNodeConnected(t *testing.T) {
	t.Parallel()
	r := newRedoRig(t, answer)
	r.node("a", "node-token", false)
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(redoBody)).WithContext(gone)
	req.Header.Set("Authorization", "Bearer user-key")
	r.g.Handler().ServeHTTP(httptest.NewRecorder(), req)
	waitFor(t, func() bool { return r.requests("a") == 1 }) // it was sent: the client's leaving did not stop that
	if code, body := r.post(redoBody); code != http.StatusOK || r.requests("a") != 2 {
		t.Fatalf("the next request: HTTP %d, %d sent to the node: %s", code, r.requests("a"), body)
	}
	if n := r.g.NodeCount(); n != 1 {
		t.Fatalf("%d nodes connected, want 1", n)
	}
}

// A redo is counted on the day its attempt failed, not the day the next node took it.
func TestCountRedoneOnTheDayOfTheFailure(t *testing.T) {
	t.Parallel()
	g := newTestGateway(t, Config{})
	defer g.Close()
	n := &nodeConn{id: "a", models: []protocol.ModelInfo{{Name: "m", Ctx: 8192}}}
	yesterday := time.Now().Add(-24 * time.Hour)
	g.countRedone(n, "m", yesterday)
	days := g.fails.Snapshot()
	found := false
	for _, day := range days {
		for _, row := range day.Rows {
			found = found || (day.Day == yesterday.UTC().Format(time.DateOnly) && row.Node == "a" && row.Kinds[kindRedone] == 1)
		}
	}
	if !found {
		raw, _ := json.Marshal(days)
		t.Fatalf("the redo is not counted on the day of the failure: %s", raw)
	}
}

// lockedBuffer is a log the gateway's goroutines write while the test reads it.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// End to end, for each case and an old and a new node: the request fails with the same HTTP status
// and failure kind, and the node's text reaches neither the client nor the log. The new node's text says
// nothing the gateway can read, so its code must reach the relay.
func TestNodeErrorCodesEndToEnd(t *testing.T) {
	const secret = "SECRET-PROMPT-TEXT"
	for _, c := range errCases {
		for _, coded := range []bool{false, true} {
			t.Run(c.code+map[bool]string{false: "/old", true: "/new"}[coded], func(t *testing.T) {
				t.Parallel()
				var logs lockedBuffer
				g, err := New(Config{ChatRulesOff: true, QueueTimeoutSec: 2,
					Keys:       map[string]KeyInfo{"user-key": {User: "alice"}},
					NodeTokens: map[string]NodeToken{"node-token": {Operator: "op1"}}}, slog.New(slog.NewTextHandler(&logs, nil)))
				if err != nil {
					t.Fatal(err)
				}
				srv := httptest.NewServer(g.Handler())
				t.Cleanup(func() { srv.Close(); g.Close() })
				m := protocol.Msg{Type: protocol.TypeError, Error: c.text + ": " + secret}
				if !coded && c.code == protocol.CodePaused { // read as "node paused" only as that exact text
					m.Error = c.text
				}
				if coded { // text the gateway cannot place: only the code can decide
					m.Code, m.Status, m.Error = c.code, c.status, secret
				}
				r := &redoRig{t: t, g: g, srv: srv, then: answer, got: map[string]int{},
					first: func(n *redoNode, id string) { m.ReqID = id; n.write(m) }}
				r.node("a", "node-token", false)
				code, body := r.post(redoBody)
				// The same answer for both: a context error is the client's (400, OpenAI's code, no
				// retry), any other failure the gateway's, once no node is left to redo it on.
				wantCode := http.StatusBadGateway
				if c.want == "context_length_exceeded" {
					wantCode = http.StatusBadRequest
					if !strings.Contains(body, `"code":"context_length_exceeded"`) {
						t.Errorf("no context error code in the answer: %s", body)
					}
				}
				if code != wantCode {
					t.Errorf("HTTP %d, want %d: %s", code, wantCode, body)
				}
				if strings.Contains(body, secret) {
					t.Fatalf("the client got the node's text: %s", body)
				}
				waitFor(t, func() bool { return r.kinds("a")[kindFailedPrefix+c.want] > 0 })
				if strings.Contains(logs.String(), secret) {
					t.Fatalf("the node's text was logged:\n%s", logs.String())
				}
			})
		}
	}
}

// A node's hello lists its features; the gateway keeps those it knows, and its welcome lists its
// own. A hello without features (an old node) gets the same welcome and is kept with none.
func TestHelloWelcomeFeatures(t *testing.T) {
	g := newTestGateway(t, Config{NodeTokens: map[string]NodeToken{"node-token": {Operator: "op1"}}})
	srv := httptest.NewServer(g.Handler())
	t.Cleanup(func() { srv.Close(); g.Close() })
	models := []protocol.ModelInfo{{Name: "qwen3.8-27b-q4", Roles: []string{"deep"}, Slots: 1, Ctx: 32768}}
	for _, c := range []struct {
		id         string
		sent, kept []string
	}{
		{"old", nil, nil},
		{"new", []string{"some_future_feature", protocol.FeatureErrorCodes, protocol.FeatureErrorCodes}, []string{protocol.FeatureErrorCodes}},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		h := http.Header{}
		h.Set("Authorization", "Bearer node-token")
		conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/node/connect", &websocket.DialOptions{HTTPHeader: h})
		if err != nil {
			t.Fatal(err)
		}
		hello, _ := json.Marshal(protocol.Msg{Type: protocol.TypeHello, NodeID: c.id, Protocol: protocol.LegacyVersion,
			ProtocolVersion: protocol.Version, Models: models, Features: c.sent})
		if err := conn.Write(ctx, websocket.MessageText, hello); err != nil {
			t.Fatal(err)
		}
		_, b, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var welcome protocol.Msg
		if err := json.Unmarshal(b, &welcome); err != nil || welcome.Type != protocol.TypeWelcome {
			t.Fatalf("%s: no welcome: %s", c.id, b)
		}
		if !slices.Equal(welcome.Features, protocol.Features()) {
			t.Errorf("%s: welcome features %v, want %v", c.id, welcome.Features, protocol.Features())
		}
		var n *nodeConn
		waitFor(t, func() bool {
			g.editRoutingForTest(func(rs *routingView) { n = rs.node[c.id] })
			return n != nil
		})
		if !slices.Equal(n.features, c.kept) {
			t.Errorf("%s: kept features %v, want %v", c.id, n.features, c.kept)
		}
	}
}
