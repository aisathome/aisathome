// SPDX-License-Identifier: Apache-2.0
package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway"
	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/protocol"
)

// replayEngine imitates llama-server for the replay checks: the model check's probes are answered by
// an mcEngine (right), anything else with a fixed six-token answer, with top-2 probabilities when
// asked (n_probs or logprobs). skew makes those probabilities another model's: a node that passes
// every probe and serves real requests from something else. It records every request that is no probe.
type replayEngine struct {
	probes *mcEngine
	skew   bool
	mu     sync.Mutex
	bodies []map[string]any
}

func (e *replayEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if health(w, r) {
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	json.Unmarshal(raw, &body)
	text := ""
	if msgs, _ := body["messages"].([]any); len(msgs) > 0 {
		m, _ := msgs[len(msgs)-1].(map[string]any)
		text, _ = m["content"].(string)
	}
	for _, res := range e.probes.ref.Results {
		if res.Text == text {
			r.Body = io.NopCloser(bytes.NewReader(raw))
			e.probes.ServeHTTP(w, r)
			return
		}
	}
	e.mu.Lock()
	e.bodies = append(e.bodies, body)
	e.mu.Unlock()
	time.Sleep(20 * time.Millisecond) // long enough that concurrent requests spread over the nodes
	w.Header().Set("Content-Type", "text/event-stream")
	asked := body["n_probs"] != nil || body["logprobs"] == true
	top, alt := 0.9, 0.05
	if e.skew {
		top, alt = 0.5, 0.3
	}
	for _, piece := range []string{"The", " answer", " is", " forty", "-two", "."} {
		lp := ""
		if asked {
			lp = fmt.Sprintf(`,"logprobs":{"content":[{"id":1,"token":%q,"bytes":%s,"logprob":%v,"top_logprobs":[{"id":1,"token":%q,"bytes":%s,"logprob":%v},{"id":2,"token":"x","bytes":[120],"logprob":%v}]}]}`,
				piece, jsonBytes(piece), math.Log(top), piece, jsonBytes(piece), math.Log(top), math.Log(alt))
		}
		fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":null%s}]}\n\n", piece, lp)
		w.(http.Flusher).Flush()
	}
	fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":6}}\n\n")
	fmt.Fprint(w, "data: [DONE]\n\n")
	w.(http.Flusher).Flush()
}

func jsonBytes(s string) string {
	b := make([]int, len(s))
	for i := range s {
		b[i] = int(s[i])
	}
	out, _ := json.Marshal(b)
	return string(out)
}

// requests returns the bodies the engine got that are no probe, split into replays (greedy, 32 tokens,
// n_probs) and the rest.
func (e *replayEngine) requests() (replays, others []map[string]any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, b := range e.bodies {
		if b["max_tokens"] == float64(32) && b["temperature"] == float64(0) && b["n_probs"] == float64(20) {
			replays = append(replays, b)
		} else {
			others = append(others, b)
		}
	}
	return replays, others
}

// The replay checks end to end: science requests that asked for probabilities as cover are replayed to
// the trusted node of the same model only (greedy, 32 tokens, n_probs 20), never to a node of another
// model, and the checked nodes get nothing extra; people's chat requests are never replayed. A node that
// passes every probe but serves science from another model fails and, with withholding on (after the 3
// days of observing), is held; an honest node passes.
func TestReplayChecksEndToEnd(t *testing.T) {
	t.Parallel()
	entry, ref := mcReference(t)
	other := entry
	other.Model = "qwen3.8-27b-q3" // another tier's model name, checked with the same synthetic set
	var offset atomic.Int64
	trusted := &replayEngine{probes: &mcEngine{ref: ref}}
	honest := &replayEngine{probes: &mcEngine{ref: ref}}
	cheat := &replayEngine{probes: &mcEngine{ref: ref}, skew: true}
	small := &replayEngine{probes: &mcEngine{ref: ref}} // the other model's node, with no trusted node of its own
	engines := map[string]*replayEngine{"node-0": trusted, "node-1": honest, "node-2": cheat, "node-3": small}
	servers := map[string]*httptest.Server{}
	for id, e := range engines {
		servers[id] = httptest.NewServer(e)
		t.Cleanup(servers[id].Close)
	}
	share := 1.0
	r := newRigCfg(t, func(c *gateway.Config) {
		c.Projects = []gateway.Project{{ID: "lab", KeySHA256: []string{sha(projectKey)}}}
		// The trusted node's id is its token's: a node that only announces node-0 is not trusted.
		c.NodeTokens["trusted-token"] = gateway.NodeToken{Operator: "own", NodeID: "node-0"}
		c.ModelCheck = &gateway.ModelCheckConfig{Enabled: true, References: []gateway.ModelCheckReference{entry, other},
			Tick: 10 * time.Millisecond, Interval: 20 * time.Millisecond, Recheck: 20 * time.Millisecond, CoverShare: &share,
			Now: func() time.Time { return time.Now().Add(time.Duration(offset.Load())) },
			Replay: &gateway.ReplayConfig{Enabled: true, Source: gateway.ReplayTrusted, TrustedNodes: []string{"node-0"}, CoverShare: &share, Withhold: true,
				Tick: 10 * time.Millisecond, Mean: 10 * time.Millisecond}}
	})
	ctx := t.Context()
	r.startNode(ctx, "node-0", "trusted-token", servers["node-0"], 1)
	for _, id := range []string{"node-1", "node-2"} {
		r.startNode(ctx, id, "node-token", servers[id], 1)
	}
	r.startNodeCfg(ctx, node.Config{NodeID: "node-3", Token: "node-token", Upstream: servers["node-3"].URL,
		Models: []protocol.ModelInfo{{Name: other.Model, Roles: []string{"deep"}, Slots: 1, Ctx: 32768}}})
	r.waitNodes(t, 4)
	waitChecks(t, r, 1, "node-0", "node-1", "node-2", "node-3") // every engine passed a model check: cover from now on
	offset.Store(int64(gateway.ModelCheckObserveFirst + time.Minute))

	sent := 0
	batch := func(key, prompt string) {
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			body := fmt.Sprintf(`{"model":"deep","stream":true,"messages":[{"role":"user","content":"%s %d-%d"}]}`, prompt, sent, i)
			go func() {
				defer wg.Done()
				resp := r.do(t, "POST", "/v1/chat/completions", key, body)
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}()
		}
		wg.Wait()
		sent += 4
	}
	for i := 0; i < 4; i++ {
		batch("user-key", "a person's chat")
	}
	var h, c *gateway.ReplayNode
	if !testkit.Within(20*time.Second, 20*time.Millisecond, func() bool {
		batch(projectKey, "science task")
		st, _ := r.g.ReplaySnapshot()
		h, c = st.Nodes["node-1"], st.Nodes["node-2"]
		return h != nil && c != nil && len(h.Checks) > 0 && !c.HeldAt.IsZero()
	}) {
		t.Fatalf("no verdicts in time: honest %+v, cheat %+v", h, c)
	}
	time.Sleep(100 * time.Millisecond) // the hold is applied off the replay's lock

	st, _ := r.g.ReplaySnapshot()
	if res, _, _ := st.Nodes["node-1"].Status(st.Thresholds); res != gateway.MCPass {
		t.Errorf("the honest node: %s %+v", res, st.Nodes["node-1"].Checks)
	}
	if res, _, _ := st.Nodes["node-2"].Status(st.Thresholds); res != gateway.MCFail {
		t.Errorf("the node serving another model: %s %+v", res, st.Nodes["node-2"].Checks)
	}
	if st.Nodes["node-0"] != nil {
		t.Error("the trusted node was replay-checked")
	}
	if (st.Nodes["node-3"] != nil && st.Nodes["node-3"].Replays > 0) || st.Models[other.Model] == nil || st.Models[other.Model].Kept == 0 ||
		st.Models[other.Model].Sent > 0 {
		t.Errorf("the other model's node was replayed with no trusted node of its model: %+v", st.Models[other.Model])
	}
	ms := st.Models[mcModel]
	if ms == nil || ms.Sent == 0 || ms.Compared == 0 || ms.Positions == 0 || ms.ReferenceMs < 0 {
		t.Fatalf("stats: %+v", ms)
	}

	// Replays reached the trusted node only, all of its model, none of them a person's chat.
	replays, _ := trusted.requests()
	later, _ := r.g.ReplaySnapshot() // replays may be in flight: at least those compared, at most those sent since
	if len(replays) < ms.Compared || len(replays) > later.Models[mcModel].Sent {
		t.Errorf("the trusted node got %d replays; %d were compared, %d sent", len(replays), ms.Compared, later.Models[mcModel].Sent)
	}
	for _, b := range replays {
		msgs, _ := b["messages"].([]any)
		m, _ := msgs[len(msgs)-1].(map[string]any)
		if b["model"] != mcModel || !strings.HasPrefix(fmt.Sprint(m["content"]), "science task") {
			t.Fatalf("a replay of %v with %v", b["model"], m["content"])
		}
	}
	// The checked nodes got nothing extra: every request any engine got that is no replay is one the
	// clients sent (none retried), and no replay reached a node other than the trusted one.
	total := 0
	for id, e := range engines {
		rs, os := e.requests()
		if id != "node-0" && len(rs) > 0 {
			t.Errorf("%s got %d replays", id, len(rs))
		}
		total += len(os)
	}
	if total != sent {
		t.Errorf("the engines got %d requests that are no replay; the clients sent %d", total, sent)
	}

	// Held: no more science reaches the node that served another model.
	_, before := cheat.requests()
	for i := 0; i < 3; i++ {
		batch(projectKey, "science after the hold")
	}
	if _, after := cheat.requests(); len(after) != len(before) {
		t.Errorf("the held node got %d more requests", len(after)-len(before))
	}
}
