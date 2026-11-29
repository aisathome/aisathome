// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/node/modelcheck"
	"github.com/aisathome/aisathome/protocol"
)

// testAgentBody is an agent's request as a node gets it, with made-up content (tools, system
// prompt, sampling, max_tokens), the shape the shaped test references are taken from.
const testAgentBody = `{"model":"qwen3.8-27b","stream":true,"stream_options":{"include_usage":true},"max_tokens":32000,
 "temperature":0.55,"tool_choice":"auto",
 "tools":[{"type":"function","function":{"name":"read","description":"Read a file.","parameters":{"type":"object","properties":{"path":{"type":"string"}}}}}],
 "messages":[{"role":"system","content":"Example system prompt."},{"role":"user","content":"An example task."}]}`

// testShapedRef is testMCRef recorded in the request shape of testAgentBody (format 2).
func testShapedRef(t *testing.T, n int) (ModelCheckReference, *modelcheck.Reference) {
	t.Helper()
	shape, err := modelcheck.ShapeOf([]byte(testAgentBody))
	if err != nil {
		t.Fatal(err)
	}
	entry, ref := testMCRef(t, n)
	ref.Format, ref.Request.Shape, ref.Request.Thinking = modelcheck.Format2, shape, shape.Thinking()
	b, err := ref.Encode(true)
	if err != nil {
		t.Fatal(err)
	}
	entry.File = filepath.Join(t.TempDir(), "shaped.json.gz")
	entry.SHA256 = modelcheck.SHA256(b)
	if err := os.WriteFile(entry.File, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return entry, ref
}

// A shaped reference may think (its shape does); its cover goes on requests of the shape's kind
// (with tools) and asks with n_probs, since llama-server refuses "logprobs" with tools on a stream.
func TestModelCheckShapedReference(t *testing.T) {
	entry, _ := testShapedRef(t, 20)
	one := 1.0
	mc := testChecker(t, ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}, CoverShare: &one}, "")
	if r := mc.refs["qwen3.8-27b"]; !r.ref.Request.Thinking || r.ref.Request.Shape == "" {
		t.Fatalf("loaded %+v", r.ref.Request)
	}
	n := &nodeConn{id: "a", models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Slots: 1}}}
	mc.st.Nodes["a"] = &ModelCheckNode{Node: "a", Pass: 1}
	var agent map[string]any
	json.Unmarshal([]byte(testAgentBody), &agent)
	chat := map[string]any{"messages": []any{}}
	if c := mc.coverFor(n, agent); len(c) != 1 || c["n_probs"] != 20 {
		t.Errorf("cover on an agent's request: %v", c)
	}
	if c := mc.coverFor(n, chat); c != nil {
		t.Errorf("cover on a chat (the probes have tools): %v", c)
	}
	// A format-1 reference: cover only without tools, with "logprobs".
	legacy, _ := testMCRef(t, 20)
	lc := testChecker(t, ModelCheckConfig{Enabled: true, References: []ModelCheckReference{legacy}, CoverShare: &one}, "")
	lc.st.Nodes["a"] = &ModelCheckNode{Node: "a", Pass: 1}
	if c := lc.coverFor(n, chat); c["logprobs"] != true || c["top_logprobs"] != 20 || lc.coverFor(n, agent) != nil {
		t.Errorf("format-1 cover: %v %v", c, lc.coverFor(n, agent))
	}
	if lc.frames != nil {
		t.Error("a frame watch without a shaped reference")
	}
}

// The frame watch warns once a day when no request of the shape's kind had the shape's frame (the
// traffic changed: the reference needs recording again), and not while some did or too few came.
func TestModelCheckFrameWatch(t *testing.T) {
	entry, _ := testShapedRef(t, 20)
	mc := testChecker(t, ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}}, "")
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	var agent, changed map[string]any
	json.Unmarshal([]byte(testAgentBody), &agent)
	json.Unmarshal([]byte(testAgentBody), &changed)
	changed["temperature"] = 0.7 // another sampling: another frame
	t0 := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	w := mc.frames
	for i := 0; i < 30; i++ {
		w.note("qwen3.8-27b", changed, t0)
		w.note("qwen3.8-27b", map[string]any{"messages": []any{}}, t0) // a chat: not of the shape's kind
		w.note("other-model", changed, t0)
	}
	if got := w.check(t0.Add(time.Hour), log); got != nil {
		t.Errorf("warned before a day: %v", got)
	}
	if got := w.check(t0.Add(frameWindow), log); len(got) != 1 || !strings.Contains(logs.String(), "record the reference again") {
		t.Errorf("no warning after a day without the shape: %v %s", got, logs.String())
	}
	if s := w.seen["qwen3.8-27b"]; s != nil {
		t.Errorf("the window was not closed: %+v", s)
	}
	for i := 0; i < 30; i++ {
		w.note("qwen3.8-27b", changed, t0)
	}
	w.note("qwen3.8-27b", agent, t0)
	if got := w.check(t0.Add(frameWindow), log); got != nil {
		t.Errorf("warned although a request had the shape: %v", got)
	}
	for i := 0; i < frameMinRequests-1; i++ {
		w.note("qwen3.8-27b", changed, t0)
	}
	if got := w.check(t0.Add(frameWindow), log); got != nil {
		t.Errorf("warned on too few requests: %v", got)
	}
}

// On its operator's page a probe with tools shows as the node's last science request did, so that a
// probe shaped like science does not stand out there; one without tools as before.
func TestProbeWork(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	n := &nodeConn{id: "p-1"}
	for _, c := range []struct {
		name, class string
		tools       bool
		want        nodeWork
	}{
		{"chat probe", ClassChat, false, nodeWork{class: ClassChat, since: now}},
		{"science-only pilot, no tools", ClassScience, false, nodeWork{class: ClassScience, since: now}},
		{"tools, no science yet", ClassChat, true, nodeWork{class: ClassAgent, since: now}},
		{"tools, science-only pilot, no science yet", ClassScience, true, nodeWork{class: ClassScience, since: now}},
	} {
		if got := probeWorkLocked(n, c.class, c.tools, now); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	n.lastScience = nodeWork{class: ClassScience, project: "prove2me", task: "t5-F01-h03"}
	want := nodeWork{class: ClassScience, project: "prove2me", task: "t5-F01-h03", since: now}
	if got := probeWorkLocked(n, ClassChat, true, now); got != want {
		t.Errorf("after science: %+v", got)
	}
	if got := probeWorkLocked(n, ClassChat, false, now); got.project != "" {
		t.Errorf("a probe without tools named a task: %+v", got)
	}
}
