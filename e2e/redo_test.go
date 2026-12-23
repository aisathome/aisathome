// A node that stops in the middle of an answer, as a BOINC pilot does when BOINC stops its task (it
// pauses, then leaves; the wrapper kills it 10 s later): the gateway redoes the request on another
// node while nothing reached the client, and otherwise ends the stream with a retryable error.
//
// SPDX-License-Identifier: Apache-2.0
package e2e

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/protocol"
)

// pacedEngine streams n text chunks ("t0 ", "t1 ", ...), the first after first and then one every
// delay, and tells hit when a request arrives.
func pacedEngine(t *testing.T, first, delay time.Duration, n int, hit chan<- struct{}) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if health(w, r) {
			return
		}
		select {
		case hit <- struct{}{}:
		default:
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		wait := first
		for i := 0; i < n; i++ {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(wait): //nolint:forbidigo // paces the fake engine's stream
			}
			wait = delay
			fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"t%d \"},\"finish_reason\":null}]}\n\n", i)
			w.(http.Flusher).Flush()
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprintf(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":%d}}\n\n", n)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRedoWhenANodeStopsMidAnswer(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, body string
		first      time.Duration // the stopping node's engine: time to its first token
		redone     bool          // the client gets the other node's whole answer
		records    int           // usage records once redone: the failed attempt's only if it generated text
	}{
		{"non-streaming, mid-answer", `{"model":"deep","messages":[{"role":"user","content":"hi"}]}`, 50 * time.Millisecond, true, 2},
		{"stream, before the first token", `{"model":"deep","stream":true,"messages":[{"role":"user","content":"hi"}]}`, 10 * time.Second, true, 1},
		{"stream, mid-answer", `{"model":"deep","stream":true,"messages":[{"role":"user","content":"hi"}]}`, 50 * time.Millisecond, false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRigCfg(t, nil)
			hit := make(chan struct{}, 1)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cfg := node.Config{NodeID: "pilot-a", Token: "node-token", Upstream: pacedEngine(t, c.first, 50*time.Millisecond, 200, hit).URL,
				Models:     []protocol.ModelInfo{{Name: "qwen3.8-27b-q4", Roles: []string{"deep"}, Slots: 2, Ctx: 32768}},
				GatewayURL: "ws" + strings.TrimPrefix(r.gw.URL, "http") + "/v1/node/connect", HealthInterval: 50 * time.Millisecond}
			pilot := node.New(cfg, quiet(t))
			go pilot.Run(ctx)
			r.waitNodes(t, 1)

			type result struct {
				code int
				body string
			}
			got := make(chan result, 1)
			go func() {
				resp := r.do(t, "POST", "/v1/chat/completions", "user-key", c.body)
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				got <- result{resp.StatusCode, string(b)}
			}()
			select {
			case <-hit:
			case <-testkit.After(5 * time.Second):
				t.Fatal("the request did not reach the first node")
			}
			time.Sleep(300 * time.Millisecond) // mid-answer, or still before the first token
			r.startNode(ctx, "node-b", "node-token", mockEngine(t, false), 2)
			r.waitNodes(t, 2)
			// BOINC stops the task: the pilot pauses (no new requests), then leaves with the answer half done.
			pilot.Pause()
			time.Sleep(100 * time.Millisecond)
			pilot.Leave("pilot: sigterm", 2*time.Second)

			var res result
			select {
			case res = <-got:
			case <-testkit.After(10 * time.Second):
				t.Fatal("the request did not end")
			}
			if c.redone {
				if res.code != 200 || !strings.Contains(res.body, "Hello") || !strings.Contains(res.body, "world") ||
					strings.Contains(res.body, `"error"`) || strings.Contains(res.body, "t0 ") {
					t.Fatalf("not the other node's whole answer: HTTP %d %s", res.code, res.body)
				}
				if strings.Contains(c.body, `"stream":true`) && !strings.Contains(res.body, "data: [DONE]") {
					t.Fatalf("the stream did not end: %s", res.body)
				}
				waitUsage(t, r, c.records)
				time.Sleep(100 * time.Millisecond) // and no more after them
				u := r.usage(t)
				if len(u) != c.records {
					t.Fatalf("%d usage records, want %d: %v", len(u), c.records, u)
				}
				outcomes := map[string]any{}
				for _, rec := range u {
					outcomes[fmt.Sprint(rec["node"])] = rec["outcome"]
				}
				if outcomes["node-b"] != "ok" || (c.records == 2 && outcomes["pilot-a"] != "failed") {
					t.Fatalf("usage records: %v", u)
				}
				return
			}
			// Part of the stream reached the client: it ends with the retryable error, and the client's
			// retry is answered by the other node.
			want := `data: {"error":{"code":"node_failed","message":"the node serving this answer went away before it finished; try again","type":"server_error"}}`
			if res.code != 200 || !strings.Contains(res.body, "t0 ") || !strings.Contains(res.body, want) || strings.Contains(res.body, "[DONE]") {
				t.Fatalf("the stream does not end with the retryable error: HTTP %d %s", res.code, res.body)
			}
			resp := r.do(t, "POST", "/v1/chat/completions", "user-key", c.body)
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 || !strings.Contains(string(b), "world") || !strings.Contains(string(b), "data: [DONE]") {
				t.Fatalf("retry: HTTP %d %s", resp.StatusCode, b)
			}
		})
	}
}
