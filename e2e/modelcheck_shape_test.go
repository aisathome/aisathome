// The model check's probes in a request shape (docs/modelcheck.md, "Request shapes"): a node that
// serves science must not be able to tell a probe from a science request by any field it sees.
//
// SPDX-License-Identifier: Apache-2.0
package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway"
	"github.com/aisathome/aisathome/node/modelcheck"
)

// scienceBody is a project's agent request in the structure an opencode session sends (system
// prompt, task, tools, sampling, max_tokens), with made-up content and a field of the client's own
// that never reaches a node.
const scienceBody = `{"model":"deep","stream":true,"max_tokens":12000,"temperature":0.55,"top_p":1,"reasoning_effort":"high",
 "tool_choice":"auto","user":"runner-7",
 "tools":[{"type":"function","function":{"name":"read","description":"Read a file.","parameters":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}},
          {"type":"function","function":{"name":"bash","description":"Run a command.","parameters":{"type":"object","properties":{"command":{"type":"string"}}}}}],
 "messages":[{"role":"system","content":"You are a proof agent. Example system prompt."},{"role":"user","content":"Example task: prove the lemma."}]}`

// sendScience sends scienceBody with the project's key and reads the answer to its end.
func sendScience(t *testing.T, r *rig) {
	t.Helper()
	req, _ := http.NewRequest("POST", r.gw.URL+"/v1/chat/completions", strings.NewReader(scienceBody))
	req.Header.Set("Authorization", "Bearer "+projectKey)
	req.Header.Set("X-Aisathome-Task", "t1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || strings.Contains(string(b), "logprobs") {
		t.Fatalf("science request: %d %s", resp.StatusCode, b)
	}
}

// shapedReference is mcReference recorded in shape (format 2).
func shapedReference(t *testing.T, shape modelcheck.Shape) (gateway.ModelCheckReference, *modelcheck.Reference) {
	t.Helper()
	entry, ref := mcReference(t)
	ref.Format, ref.Request.Shape, ref.Request.Thinking = modelcheck.Format2, shape, shape.Thinking()
	b, err := ref.Encode(true)
	if err != nil {
		t.Fatal(err)
	}
	entry.File = filepath.Join(t.TempDir(), "shaped.json.gz")
	entry.SHA256, entry.Project = modelcheck.SHA256(b), "sciproj" // withProjects' project, the shape's source
	if err := os.WriteFile(entry.File, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return entry, ref
}

// TestProbeLooksLikeScience takes a request shape from a science request as the node got it, records
// a reference in it, and compares what the node then gets: a probe and a science request (with the
// cover's probabilities, at cover_share 1) are the same request in every field the node sees, but
// the prompt text. The probe is judged as before.
func TestProbeLooksLikeScience(t *testing.T) {
	t.Parallel()
	// 1. A science request as a node gets it.
	_, plain := mcReference(t)
	capture := &mcEngine{ref: plain}
	srv := httptest.NewServer(capture)
	t.Cleanup(srv.Close)
	r0 := newRigCfg(t, withProjects, srv)
	sendScience(t, r0)
	got := capture.otherBodies()
	if len(got) != 1 {
		t.Fatalf("%d requests reached the node", len(got))
	}
	raw, _ := json.Marshal(got[0])
	shape, err := modelcheck.ShapeOf(raw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(shape), "Example task") || strings.Contains(string(shape), "runner-7") {
		t.Fatalf("the shape keeps the task or a client's field: %s", shape)
	}

	// 2. The check with a reference in that shape.
	entry, ref := shapedReference(t, shape)
	fallback, _ := mcReference(t) // the format-1 set every node the project may not use gets
	right := &mcEngine{ref: ref}
	esrv := httptest.NewServer(right)
	t.Cleanup(esrv.Close)
	r := newRigCfg(t, func(c *gateway.Config) {
		withProjects(c)
		share := 1.0
		c.ModelCheck = &gateway.ModelCheckConfig{Enabled: true, References: []gateway.ModelCheckReference{entry, fallback},
			Tick: 10 * time.Millisecond, Interval: 20 * time.Millisecond, Recheck: 20 * time.Millisecond, CoverShare: &share}
	}, esrv)
	st := waitChecks(t, r, 2, "node-0")
	if res, worst, flips := st.Nodes["node-0"].Status(st.Thresholds); res != gateway.MCPass || worst > 1e-9 || flips != 0 {
		t.Fatalf("the right model in a shape: %s, KL %v, flips %d: %+v", res, worst, flips, st.Nodes["node-0"].Checks)
	}
	sendScience(t, r) // the node has passed: cover asks for the probabilities
	others := right.otherBodies()
	if len(others) == 0 {
		t.Fatal("the science request did not reach the node")
	}
	sci := others[len(others)-1]
	probes := right.probeBodies()
	if len(probes) < 8 {
		t.Fatalf("%d probes", len(probes))
	}

	// 3. Field by field: the same, but the prompt.
	keys := map[string]bool{}
	for _, b := range append([]map[string]any{sci}, probes...) {
		for k := range b {
			keys[k] = true
		}
	}
	var names []string
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	want := []string{"max_tokens", "messages", "model", "n_probs", "reasoning_effort", "stream", "stream_options", "temperature", "tool_choice", "tools", "top_p"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("fields the node sees: %v, want %v", names, want)
	}
	for _, p := range probes {
		for _, k := range names {
			if k == "messages" {
				continue
			}
			if !reflect.DeepEqual(p[k], sci[k]) {
				t.Errorf("%s: probe %v, science %v", k, p[k], sci[k])
			}
		}
		pm, sm := p["messages"].([]any), sci["messages"].([]any)
		if len(pm) != len(sm) || !reflect.DeepEqual(pm[:len(pm)-1], sm[:len(sm)-1]) {
			t.Errorf("messages before the prompt: probe %v, science %v", pm, sm)
			continue
		}
		last, slast := pm[len(pm)-1].(map[string]any), sm[len(sm)-1].(map[string]any)
		if len(last) != len(slast) || last["role"] != slast["role"] || last["content"] == slast["content"] {
			t.Errorf("the prompt message: probe %v, science %v", last, slast)
		}
	}
}

// A probe whose answer goes on (as one that thinks does) is stopped past its random bound and judged
// on its first positions, not dropped: the right model passes, and a proxy without logprobs fails
// however long it answers.
func TestProbeLongAnswerJudged(t *testing.T) {
	t.Parallel()
	_, ref := mcReference(t)
	long, proxy := &mcEngine{ref: ref, tail: 4200}, &mcEngine{ref: ref, tail: 4200, noLP: true}
	r := mcRig(t, nil, long, proxy)
	st := waitChecks(t, r, 1, "node-0", "node-1")
	if res, _, _ := st.Nodes["node-0"].Status(st.Thresholds); res != gateway.MCPass || st.Nodes["node-0"].Dropped != 0 {
		t.Errorf("long answers: %s, dropped %d: %+v", res, st.Nodes["node-0"].Dropped, st.Nodes["node-0"].Checks)
	}
	if c := st.Nodes["node-1"].Checks; len(c) == 0 || c[0].Verdict != "fail" || !strings.Contains(strings.Join(c[0].Reasons, " "), "without logprobs") {
		t.Errorf("a long-answering proxy: %+v", c)
	}
	waitFor(t, func() bool { return long.cut.Load() > 0 && proxy.cut.Load() > 0 }) // stopped, not run to the tail's end
}
