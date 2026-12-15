// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

// engineChunk is a chunk of one token the size an engine's streamed chunk has (about 300 bytes: id,
// model, fingerprint and timings around the delta).
func engineChunk(id, text string) protocol.Msg {
	data := fmt.Sprintf(`{"choices":[{"finish_reason":null,"index":0,"delta":{"content":%q}}],"created":1700000000,`+
		`"id":"chatcmpl-0123456789abcdef0123456789abcdef","model":"qwen3.8-27b-q4","system_fingerprint":"b12774-1715275",`+
		`"object":"chat.completion.chunk","timings":{"prompt_n":12,"prompt_ms":10.5,"predicted_n":1,"predicted_ms":17.2}}`, text)
	return protocol.Msg{Type: protocol.TypeChunk, ReqID: id, Data: []byte(data)}
}

// longAnswer sends an honest answer of tokens engine-sized chunks, its end and usage.
func longAnswer(tokens int) func(n *redoNode, id string) {
	return func(n *redoNode, id string) {
		for i := 0; i < tokens; i++ {
			n.write(engineChunk(id, "x "))
		}
		n.write(protocol.Msg{Type: protocol.TypeChunk, ReqID: id, Data: []byte(`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)})
		n.write(protocol.Msg{Type: protocol.TypeDone, ReqID: id, Usage: &protocol.Usage{PromptTokens: 12, CompletionTokens: tokens}})
	}
}

// flood sends more chunks than max_tokens 50 allows (2*50+256), and then nothing.
func flood(n *redoNode, id string) {
	for i := 0; i < 400; i++ {
		n.write(textChunk(id, "x"))
	}
}

// A non-streaming answer of about 9,000 tokens is several MiB as the engine streams it. Within its
// max_tokens it is no misbehaviour of its node: the client gets it whole from the first node, which is
// neither failed nor blamed.
func TestLongNonStreamingAnswerPasses(t *testing.T) {
	t.Parallel()
	const tokens = 9000
	r := newRedoRig(t, longAnswer(tokens))
	r.then = longAnswer(tokens)
	r.node("a", "node-token", false)
	r.node("b", "other-token", false)
	code, body := r.post(`{"model":"deep","max_tokens":16384,"messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Fatalf("HTTP %d: %.300s", code, body)
	}
	if n := strings.Count(body, "x "); n != tokens {
		t.Fatalf("the answer holds %d of the %d tokens", n, tokens)
	}
	if n := r.served.Load(); n != 1 {
		t.Fatalf("%d attempts, want 1: the honest answer was redone", n)
	}
	for _, id := range []string{"a", "b"} {
		for k := range r.kinds(id) {
			if k != kindOK {
				t.Fatalf("node %s counted %q: %v", id, k, r.kinds(id))
			}
		}
	}
}

// A node that sends more than the max_tokens it was given is still caught before anything reaches
// the client, blamed, and the request redone on another node, streaming or not.
func TestNonStreamingOverMaxTokensRedone(t *testing.T) {
	t.Parallel()
	r := newRedoRig(t, flood)
	r.node("a", "node-token", false)
	r.node("b", "other-token", false)
	caller := &chatCaller{acct: KeyInfo{User: "alice"}, userKey: "alice", class: ClassAgent, charge: []string{"alice"}}
	job := prepared(t, r.g, caller, strings.Repeat("Prove that the sum of two even numbers is even. ", 40),
		map[string]any{"max_tokens": 50})
	w := httptest.NewRecorder()
	r.g.chatExecute(w, httptest.NewRequest("POST", "/v1/chat/completions", nil), job)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"content":"Hello, world"`) || strings.Contains(w.Body.String(), "xxx") {
		t.Fatalf("HTTP %d: %.300s", w.Code, w.Body)
	}
	if n := r.served.Load(); n != 2 {
		t.Fatalf("%d attempts, want 2: the flood and its redo", n)
	}
	failed := "a"
	if r.kinds("a")[kindOK] == 1 {
		failed = "b"
	}
	if k := r.kinds(failed); k["failed:node sent more output than requested"] != 1 || k[kindRedone] != 1 {
		t.Fatalf("the flooding node's counts: %v", k)
	}
	if !r.g.avoid.nodes(keyHash("alice"), job.req.conv.prompt, time.Now())[failed] {
		t.Fatal("the flooding node is not blamed for the prompt")
	}
}

// When the answers of one node token fill that token's share of the gateway's buffers, an answer that
// is within its own budget is not the node's fault: it is redone on another node, and its node is not
// blamed.
func TestNodeTokenBufferShareNotBlamed(t *testing.T) {
	t.Parallel()
	r := newRedoRig(t, nil)
	b := r.node("b", "other-token", true) // paused until a has the request: a gets it first
	r.script = func(n *redoNode, id, _ string) {
		if n.id == "a" {
			b.write(protocol.Msg{Type: protocol.TypeHeartbeat})
			n.write(textChunk(id, "Hel"))
			return
		}
		answer(n, id)
	}
	full, _ := r.g.bufByTok.LoadOrStore("node-token", new(atomic.Int64))
	full.(*atomic.Int64).Store(maxBufferedPerToken)
	r.node("a", "node-token", false)
	caller := &chatCaller{acct: KeyInfo{User: "alice"}, userKey: "alice", class: ClassAgent, charge: []string{"alice"}}
	job := prepared(t, r.g, caller, strings.Repeat("Prove that the sum of two even numbers is even. ", 40), nil)
	w := httptest.NewRecorder()
	r.g.chatExecute(w, httptest.NewRequest("POST", "/v1/chat/completions", nil), job)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"content":"Hello, world"`) {
		t.Fatalf("HTTP %d: %.300s", w.Code, w.Body)
	}
	if r.requests("a") != 1 || r.requests("b") != 1 {
		t.Fatalf("requests: a %d, b %d", r.requests("a"), r.requests("b"))
	}
	if k := r.kinds("a"); k["failed:node sent more output than requested"] != 0 || k[kindRedone] != 1 {
		t.Fatalf("node a's counts: %v", k)
	}
	if r.g.avoid.nodes(keyHash("alice"), job.req.conv.prompt, time.Now())["a"] {
		t.Fatal("node a is blamed for the gateway's buffers")
	}
}
