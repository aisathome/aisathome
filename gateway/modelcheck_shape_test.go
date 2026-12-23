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
	entry.SHA256, entry.Project = modelcheck.SHA256(b), "sciproj"
	if err := os.WriteFile(entry.File, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return entry, ref
}

// withFallback is a shaped reference with the format-1 reference of the same model it needs.
func withFallback(t *testing.T, shaped ModelCheckReference) []ModelCheckReference {
	t.Helper()
	legacy, _ := testMCRef(t, 20)
	return []ModelCheckReference{shaped, legacy}
}

// A shaped reference may think (its shape does) and needs a format-1 reference of the same model
// beside it. A node's cover follows the kind of probe it gets: on requests of the shape's kind (with
// tools), asking with n_probs (llama-server refuses "logprobs" with tools on a stream), where its
// probes are shaped; without tools, with "logprobs", where they are format 1.
func TestModelCheckShapedReference(t *testing.T) {
	t.Parallel()
	entry, _ := testShapedRef(t, 20)
	one := 1.0
	if _, err := newModelChecker(ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}}, "", quietLog()); err == nil ||
		!strings.Contains(err.Error(), "no format-1 one") {
		t.Errorf("a shaped reference alone: %v (the nodes its project may not use would go unchecked)", err)
	}
	mc := testChecker(t, ModelCheckConfig{Enabled: true, References: withFallback(t, entry), CoverShare: &one}, "")
	sh, legacy := mc.shaped["qwen3.8-27b"], mc.refs["qwen3.8-27b"]
	if sh == nil || !sh.ref.Request.Thinking || sh.ref.Request.Shape == "" || legacy == nil || legacy.ref.Request.Shape != "" {
		t.Fatalf("loaded %+v %+v", sh, legacy)
	}
	if !strings.HasPrefix(sh.ids[0], shapedPrefix) || strings.HasPrefix(legacy.ids[0], shapedPrefix) {
		t.Errorf("prompt ids %s %s: the shaped set's carry its prefix", sh.ids[0], legacy.ids[0])
	}
	if _, err := newModelChecker(ModelCheckConfig{Enabled: true, References: append(withFallback(t, entry), entry)}, "", quietLog()); err == nil {
		t.Error("two shaped references for one model")
	}
	n := &nodeConn{id: "a", models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Slots: 1}}}
	mc.st.Nodes["a"] = &ModelCheckNode{Node: "a", Pass: 1}
	var agent map[string]any
	json.Unmarshal([]byte(testAgentBody), &agent)
	chat := map[string]any{"messages": []any{}}
	mc.lastSet["a"] = sh
	if c := mc.coverFor(n, agent); len(c) != 1 || c["n_probs"] != 20 {
		t.Errorf("cover on an agent's request: %v", c)
	}
	if c := mc.coverFor(n, chat); c != nil {
		t.Errorf("cover on a chat (the probes have tools): %v", c)
	}
	mc.lastSet["a"] = legacy // a node the project may not use: format-1 probes, format-1 cover
	if c := mc.coverFor(n, chat); c["logprobs"] != true || c["top_logprobs"] != 20 || mc.coverFor(n, agent) != nil {
		t.Errorf("format-1 cover: %v %v", c, mc.coverFor(n, agent))
	}
	only, _ := testMCRef(t, 20)
	lc := testChecker(t, ModelCheckConfig{Enabled: true, References: []ModelCheckReference{only}}, "")
	if lc.frames != nil {
		t.Error("a frame watch without a shaped reference")
	}
}

// Every node is probed: one its project's requests reach gets the shaped set, any other (a chat-only
// node in probation, a project that does not allow agents on volunteers) the format-1 set, so no node
// goes unchecked while the ongoing set is shaped.
func TestModelCheckShapedFallback(t *testing.T) {
	t.Parallel()
	entry, _ := testShapedRef(t, 20)
	mc := testChecker(t, ModelCheckConfig{Enabled: true, References: withFallback(t, entry)}, "")
	g := withRoutingForTest(&Gateway{mc: mc, log: quietLog()})
	pt := &projectTable{byID: map[string]*Project{"sciproj": {ID: "sciproj", AgentOK: true}}}
	g.projects.Store(pt)
	now := time.Now()
	past, inProbation := &nodeConn{id: "n-1", routing: nodeRouting{probEnd: now.Add(-time.Hour)}, models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Slots: 1}}},
		&nodeConn{id: "n-2", routing: nodeRouting{probEnd: now.Add(time.Hour)}, models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Slots: 1}}}
	g.addNodeForTest(past)
	g.addNodeForTest(inProbation)
	mc.mu.Lock()
	first, fallback := mc.probeRefLocked(past, &ModelCheckNode{}, "qwen3.8-27b")
	mc.mu.Unlock()
	if first != mc.shaped["qwen3.8-27b"] || fallback != mc.refs["qwen3.8-27b"] {
		t.Fatalf("probe sets %p %p", first, fallback)
	}
	if r := g.mcReserve(past, "qwen3.8-27b", first, fallback, true, false); r != first {
		t.Errorf("a node the project may use: %+v, want the shaped set", r)
	}
	if r := g.mcReserve(inProbation, "qwen3.8-27b", first, fallback, true, false); r != fallback {
		t.Errorf("a chat-only node in probation: %+v, want the format-1 set (probed, not left unchecked)", r)
	}
	pt.byID["sciproj"].AgentOK = false
	past.inflight = 0
	if r := g.mcReserve(past, "qwen3.8-27b", first, fallback, true, false); r != fallback {
		t.Errorf("a project without agents on volunteers: %+v, want the format-1 set", r)
	}
	// A group never mixes the two sets: the answers of one set are dropped when the other's come.
	n := &nodeConn{id: "n-3"}
	s := &ModelCheckNode{Node: "n-3"}
	mc.mu.Lock()
	defer mc.mu.Unlock()
	g.mcAnswerLocked(n, s, first, mcAnswer{id: first.ids[0], model: "qwen3.8-27b", set: first, toks: first.byID[first.ids[0]].Tokens}, true, "", now)
	g.mcAnswerLocked(n, s, fallback, mcAnswer{id: fallback.ids[0], model: "qwen3.8-27b", set: fallback, toks: fallback.byID[fallback.ids[0]].Tokens}, true, "", now)
	if p := mc.pending["n-3"]; len(p) != 1 || p[0].set != fallback {
		t.Errorf("a mixed group: %+v", p)
	}
}

// The frame watch warns once a day when no request of the shape's kind had the shape's frame (the
// traffic changed: the reference needs recording again), and not while some did or too few came.
func TestModelCheckFrameWatch(t *testing.T) {
	t.Parallel()
	entry, _ := testShapedRef(t, 20)
	mc := testChecker(t, ModelCheckConfig{Enabled: true, References: withFallback(t, entry)}, "")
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
	t.Parallel()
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

// A shaped reference names its project, is no admission set, and holds nothing the gateway keeps
// from nodes: fields a node never sees, a credential, personal data. A shape taken from a client's
// request (`modelcheck shape -listen`) has not been through those filters.
func TestModelCheckShapePrivacy(t *testing.T) {
	t.Parallel()
	entry, ref := testShapedRef(t, 20)
	load := func(refs, admits []ModelCheckReference) error {
		_, err := newModelChecker(ModelCheckConfig{Enabled: true, References: refs, AdmitReferences: admits}, "", quietLog())
		return err
	}
	if err := load(withFallback(t, entry), nil); err != nil {
		t.Fatal(err)
	}
	noProject := entry
	noProject.Project = ""
	if err := load(withFallback(t, noProject), nil); err == nil || !strings.Contains(err.Error(), "project") {
		t.Errorf("a shaped reference without a project: %v", err)
	}
	legacy, _ := testMCRef(t, 20)
	if err := load(withFallback(t, entry), []ModelCheckReference{entry}); err == nil || !strings.Contains(err.Error(), "admission") {
		t.Errorf("a shaped admission set: %v", err)
	}
	legacy.Project = "sciproj"
	if err := load([]ModelCheckReference{legacy}, nil); err == nil {
		t.Error("a format-1 reference with a project")
	}
	for name, c := range map[string]struct{ shape, why string }{
		"a field no node sees":      {`{"tools":[],"messages":[{"role":"system","content":"x","name":"Ann"}]}`, "never sees"},
		"a template switch":         {`{"chat_template_kwargs":{"enable_thinking":true,"custom":"x"}}`, "never sees"},
		"a credential":              {`{"messages":[{"role":"system","content":"use key ghp_` + strings.Repeat("a", 36) + `"}]}`, "credential"},
		"personal data":             {`{"messages":[{"role":"system","content":"Mail ann.example@example.org for help."}]}`, "personal data"},
		"a credential in the tools": {`{"tools":[{"type":"function","function":{"name":"x","description":"token sk-` + strings.Repeat("b", 30) + `"}}]}`, "credential"},
	} {
		shape := c.shape
		r := *ref
		r.Request.Shape = modelcheck.Shape(shape)
		r.Request.Thinking = r.Request.Shape.Thinking()
		b, err := r.Encode(true)
		if err != nil {
			t.Fatal(err)
		}
		e := entry
		e.File = filepath.Join(t.TempDir(), "bad.json.gz")
		e.SHA256 = modelcheck.SHA256(b)
		os.WriteFile(e.File, b, 0o600)
		if err := load(withFallback(t, e), nil); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A shaped probe goes only to nodes its project's request could reach: the project configured, its
// agents allowed on volunteer nodes past their account's probation (or on pilots in probation if it
// says so), its min_node_ctx.
func TestModelCheckShapedProbeRoute(t *testing.T) {
	t.Parallel()
	entry, _ := testShapedRef(t, 20)
	mc := testChecker(t, ModelCheckConfig{Enabled: true, References: withFallback(t, entry)}, "")
	r := mc.shaped["qwen3.8-27b"]
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	table := func(ps ...Project) *projectTable {
		pt := &projectTable{byID: map[string]*Project{}}
		for i := range ps {
			pt.byID[ps[i].ID] = &ps[i]
		}
		return pt
	}
	node := func(probEnd time.Time, pilot string, ctx int) *nodeConn {
		return &nodeConn{id: "n", pilot: pilot, deadline: now.Add(time.Hour), routing: nodeRouting{probEnd: probEnd},
			models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Slots: 1, Ctx: ctx}}}
	}
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	for _, c := range []struct {
		name string
		pt   *projectTable
		n    *nodeConn
		want bool
	}{
		{"past probation, agents allowed", table(Project{ID: "sciproj", AgentOK: true}), node(past, "", 0), true},
		{"project not configured", table(Project{ID: "other", AgentOK: true}), node(past, "", 0), false},
		{"no config", nil, node(past, "", 0), false},
		{"agents not allowed on volunteers", table(Project{ID: "sciproj"}), node(past, "", 0), false},
		{"in probation", table(Project{ID: "sciproj", AgentOK: true}), node(future, "", 0), false},
		{"a pilot in probation, allowed", table(Project{ID: "sciproj", AgentOK: true, PilotProbationOK: true}), node(future, "p-1", 0), true},
		{"under min_node_ctx", table(Project{ID: "sciproj", AgentOK: true, MinNodeCtx: 65536}), node(past, "", 32768), false},
	} {
		if got := probeRouteLocked(c.n, "qwen3.8-27b", r, c.pt, false, nil, now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
