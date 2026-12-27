// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/node/modelcheck"
	"github.com/aisathome/aisathome/protocol"
)

// testMCRef writes a synthetic secret reference of n prompts (32 positions each, 20 alternatives,
// a confident top token at every position) and returns its config entry.
func testMCRef(t *testing.T, n int) (ModelCheckReference, *modelcheck.Reference) {
	t.Helper()
	ref := &modelcheck.Reference{Format: modelcheck.Format, Kind: modelcheck.KindReference, Name: "test-secret",
		Created: "2026-11-20", Engine: modelcheck.Engine{Name: "llama.cpp", Build: "b12342"},
		Model: modelcheck.Model{File: "Qwen3.8-27B-UD-IQ4_XS.gguf"}, GPU: modelcheck.GPU{Name: "test"},
		Request: modelcheck.DefaultRequest}
	for i := 0; i < n; i++ {
		ref.Results = append(ref.Results, modelcheck.Result{ID: fmt.Sprintf("s%03d", i), Text: fmt.Sprintf("secret prompt %d", i),
			Tokens: testMCTokens(i, 32)})
	}
	b, err := ref.Encode(true)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "secret.json.gz")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return ModelCheckReference{Model: "qwen3.8-27b", File: path, SHA256: modelcheck.SHA256(b)}, ref
}

// testMCTokens is prompt i's answer: at each position the top token has probability 0.7 and 19
// others share the rest.
func testMCTokens(i, n int) []modelcheck.Token {
	var toks []modelcheck.Token
	for p := 0; p < n; p++ {
		var top []modelcheck.Alt
		for k := 0; k < 20; k++ {
			lp := math.Log(0.3 / 19)
			if k == 0 {
				lp = math.Log(0.7)
			}
			top = append(top, modelcheck.Alt{Key: hex.EncodeToString(fmt.Appendf(nil, "t%d-%d-%d", i, p, k)), LP: lp})
		}
		toks = append(toks, modelcheck.Token{Key: top[0].Key, Top: top})
	}
	return toks
}

// skewed is what a different model file says: the same top token, far less sure of it.
func skewed(toks []modelcheck.Token) []modelcheck.Token {
	out := make([]modelcheck.Token, len(toks))
	for p, t := range toks {
		top := make([]modelcheck.Alt, len(t.Top))
		copy(top, t.Top)
		top[0].LP = math.Log(0.4)
		for k := 1; k < len(top); k++ {
			top[k].LP = math.Log(0.6 / 19)
		}
		out[p] = modelcheck.Token{Key: t.Key, Top: top}
	}
	return out
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func testChecker(t *testing.T, cfg ModelCheckConfig, dir string) *modelChecker {
	t.Helper()
	mc, err := newModelChecker(cfg, dir, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	return mc
}

func TestModelCheckEvaluate(t *testing.T) {
	t.Parallel()
	entry, ref := testMCRef(t, 20)
	mc := testChecker(t, ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}}, "")
	r := mc.refs["qwen3.8-27b"]
	group := func(f func(i int, toks []modelcheck.Token) mcAnswer) []mcAnswer {
		var g []mcAnswer
		for i := 0; i < 4; i++ {
			g = append(g, f(i, ref.Results[i].Tokens))
		}
		return g
	}
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	// The same numbers pass; an answer that goes on past the reference's max_tokens is cut.
	honest := group(func(i int, toks []modelcheck.Token) mcAnswer {
		long := append(append([]modelcheck.Token(nil), toks...), testMCTokens(99, 10)...)
		return mcAnswer{id: ref.Results[i].ID, toks: long}
	})
	if c := mc.evaluate(r, honest, now); c.Verdict != modelcheck.Pass || c.KL > 1e-9 || c.Flips != 0 || c.Positions != 4*32 || c.Diverged != 0 || len(c.Prompts) != 4 {
		t.Errorf("honest: %+v", c)
	}
	// Another model file: the same tokens, other probabilities.
	wrong := group(func(i int, toks []modelcheck.Token) mcAnswer {
		return mcAnswer{id: ref.Results[i].ID, toks: skewed(toks)}
	})
	if c := mc.evaluate(r, wrong, now); c.Verdict != modelcheck.Fail || c.KL < mc.th.MaxCheckKL || len(c.Reasons) == 0 {
		t.Errorf("skewed: %+v", c)
	}
	// Confident flips: the answer takes the second token where the reference was sure.
	flipped := group(func(i int, toks []modelcheck.Token) mcAnswer {
		f := append([]modelcheck.Token(nil), toks...)
		f[3] = modelcheck.Token{Key: f[3].Top[1].Key, Top: f[3].Top}
		return mcAnswer{id: ref.Results[i].ID, toks: f}
	})
	if c := mc.evaluate(r, flipped, now); c.Verdict != modelcheck.Fail || c.Flips != 4 {
		t.Errorf("flips: %+v", c)
	}
	// An answer without logprobs fails the check (honest llama-server always sends them).
	nolp := group(func(i int, toks []modelcheck.Token) mcAnswer {
		if i == 2 {
			return mcAnswer{id: ref.Results[i].ID, bad: "an answer without logprobs"}
		}
		return mcAnswer{id: ref.Results[i].ID, toks: toks}
	})
	if c := mc.evaluate(r, nolp, now); c.Verdict != modelcheck.Fail || len(c.Reasons) != 1 || !strings.Contains(c.Reasons[0], "1 of 4 answers unusable: an answer without logprobs") {
		t.Errorf("no logprobs: %+v", c)
	}
	// Positions that are not log-probabilities cannot pass.
	broken := group(func(i int, toks []modelcheck.Token) mcAnswer {
		f := append([]modelcheck.Token(nil), toks...)
		f[0] = modelcheck.Token{Key: f[0].Key, Top: []modelcheck.Alt{{Key: f[0].Key, LP: 0.5}}}
		return mcAnswer{id: ref.Results[i].ID, toks: f}
	})
	if c := mc.evaluate(r, broken, now); c.Verdict != modelcheck.Fail {
		t.Errorf("broken logprobs: %+v", c)
	}
	// A shorter reference (it ended by itself): an answer that goes on differs there, not confidently.
	short := *r
	short.byID = map[string]*modelcheck.Result{}
	for id, res := range r.byID {
		c := *res
		c.Tokens = c.Tokens[:20]
		short.byID[id] = &c
	}
	sref := *r.ref
	short.ref = &sref
	if c := mc.evaluate(&short, honest, now); c.Verdict != modelcheck.Pass || c.Diverged != 4 || c.Flips != 0 {
		t.Errorf("went on past a short reference: %+v", c)
	}
}

func TestModelCheckStatus(t *testing.T) {
	t.Parallel()
	th := modelcheck.DefaultThresholds
	pass := ModelCheckResult{Verdict: modelcheck.Pass, KL: 0.002}
	fail := ModelCheckResult{Verdict: modelcheck.Fail, KL: 0.03}
	for _, c := range []struct {
		checks []ModelCheckResult
		want   string
	}{
		{nil, MCUnknown},
		{[]ModelCheckResult{pass, pass}, MCPass},
		{[]ModelCheckResult{pass, fail, pass}, MCSuspect},
		{[]ModelCheckResult{fail, pass, fail}, MCFail},
		{[]ModelCheckResult{pass, {Verdict: modelcheck.Pass, Flips: 2}, {Verdict: modelcheck.Pass, Flips: 1}}, MCFail}, // 3 > 2 over the window
	} {
		n := &ModelCheckNode{Checks: c.checks}
		if got, _, _ := n.Status(th); got != c.want {
			t.Errorf("%+v: %s, want %s", c.checks, got, c.want)
		}
	}
	n := &ModelCheckNode{Checks: []ModelCheckResult{pass, fail}}
	if _, worst, _ := n.Status(th); worst != 0.03 {
		t.Errorf("worst KL %v", worst)
	}
}

func TestModelCheckPromptChoice(t *testing.T) {
	t.Parallel()
	entry, _ := testMCRef(t, 16)
	mc := testChecker(t, ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}}, "")
	r := mc.refs["qwen3.8-27b"]
	a, b := &ModelCheckNode{Node: "a"}, &ModelCheckNode{Node: "b"}
	seen := map[string]bool{}
	for i := 0; i < 16; i++ {
		id := mc.pickPromptLocked(a.Node, a, r)
		if seen[id] {
			t.Fatalf("prompt %s sent twice to one node before the pool was used up", id)
		}
		seen[id] = true
	}
	// Node b gets the least used prompts first: here every prompt has been sent once, so any; after
	// b's first, that one is used twice and b never gets it again in this round.
	first := mc.pickPromptLocked(b.Node, b, r)
	if mc.st.Uses[first] != 2 {
		t.Errorf("uses of %s: %d", first, mc.st.Uses[first])
	}
	// a has had them all: its list starts again.
	id := mc.pickPromptLocked(a.Node, a, r)
	if len(a.Used) != 1 || a.Used[0] != id {
		t.Errorf("after the pool: used %v", a.Used)
	}
	// Least used first: a's new pick is not b's (used twice already), unless all are equal.
	if id == first {
		t.Errorf("picked %s, used %d times, while others were used once", id, mc.st.Uses[id]-1)
	}
}

func TestModelCheckConfig(t *testing.T) {
	t.Parallel()
	entry, ref := testMCRef(t, 20)
	ok := func(mod func(*ModelCheckConfig)) error {
		c := ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}}
		mod(&c)
		_, err := newModelChecker(c, "", quietLog())
		return err
	}
	if err := ok(func(*ModelCheckConfig) {}); err != nil {
		t.Fatal(err)
	}
	if mc := testChecker(t, ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}}, ""); mc.pilotIdleFor() != 10*time.Minute {
		t.Errorf("default pilot_idle_seconds: %v", mc.pilotIdleFor())
	}
	bad := map[string]func(*ModelCheckConfig){
		"no references": func(c *ModelCheckConfig) { c.References = nil },
		"no pin":        func(c *ModelCheckConfig) { c.References[0].SHA256 = "" },
		"wrong pin": func(c *ModelCheckConfig) {
			c.References[0].SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
		},
		"missing file": func(c *ModelCheckConfig) { c.References[0].File = filepath.Join(t.TempDir(), "none") },
		"twice":        func(c *ModelCheckConfig) { c.References = append(c.References, c.References[0]) },
		"cover share":  func(c *ModelCheckConfig) { v := 1.5; c.CoverShare = &v },
		"interval":     func(c *ModelCheckConfig) { c.IntervalSec = 5 },
		"pilot idle":   func(c *ModelCheckConfig) { c.PilotIdleSec = 30 },
	}
	for name, mod := range bad {
		c := ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}}
		c.References = append([]ModelCheckReference(nil), c.References...)
		mod(&c)
		if _, err := newModelChecker(c, "", quietLog()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A reference recorded with thinking on, or too small a pool, is refused.
	ref.Request.Thinking = true
	b, _ := ref.Encode(true)
	path := filepath.Join(t.TempDir(), "thinking.json.gz")
	os.WriteFile(path, b, 0o600)
	if err := ok(func(c *ModelCheckConfig) {
		c.References = []ModelCheckReference{{Model: "qwen3.8-27b", File: path, SHA256: modelcheck.SHA256(b)}}
	}); err == nil {
		t.Error("a thinking reference was accepted")
	}
	small, _ := testMCRef(t, 8)
	if err := ok(func(c *ModelCheckConfig) { c.References = []ModelCheckReference{small} }); err == nil {
		t.Error("a pool of 8 prompts was accepted")
	}
}

func TestModelCheckWithholdWaits(t *testing.T) {
	t.Parallel()
	entry, _ := testMCRef(t, 20)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	mc := testChecker(t, ModelCheckConfig{Enabled: true, Withhold: true, References: []ModelCheckReference{entry}, Now: clock}, "")
	if mc.withholding() {
		t.Error("withholding from the start")
	}
	now = now.Add(ModelCheckObserveFirst - time.Minute)
	if mc.withholding() {
		t.Error("withholding before 3 days of observing")
	}
	now = now.Add(2 * time.Minute)
	if !mc.withholding() {
		t.Error("not withholding after 3 days")
	}
	off := testChecker(t, ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}, Now: clock}, "")
	if off.withholding() {
		t.Error("withholding with the switch off")
	}
}

// A results file that cannot be read restarts the days of observing, which with withhold on would
// let failing nodes serve unheld for 3 days: the gateway does not start then, and says what to do.
// With withhold off it starts afresh, as before (only the results' history is lost).
func TestModelCheckUnreadableFile(t *testing.T) {
	t.Parallel()
	entry, _ := testMCRef(t, 20)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ModelCheckFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	log := quietLog()
	if _, err := newModelChecker(ModelCheckConfig{Enabled: true, Withhold: true, References: []ModelCheckReference{entry}}, dir, log); err == nil ||
		!strings.Contains(err.Error(), "repair the file") {
		t.Fatalf("withhold on, broken file: %v", err)
	}
	if _, err := newModelChecker(ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}}, dir, log); err != nil {
		t.Fatalf("withhold off, broken file: %v", err)
	}
}

func TestModelCheckSaved(t *testing.T) {
	t.Parallel()
	entry, _ := testMCRef(t, 20)
	dir := t.TempDir()
	start := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	now := start
	cfg := ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}, Now: func() time.Time { return now }}
	mc := testChecker(t, cfg, dir)
	mc.st.Nodes["n-1"] = &ModelCheckNode{Node: "n-1", Operator: "op", Model: "qwen3.8-27b", Pass: 3, Used: []string{"s001"},
		Checks: []ModelCheckResult{{At: start, Verdict: modelcheck.Pass, KL: 0.001, Prompts: []string{"s001"}}}, LastSeen: start}
	mc.st.Nodes["old"] = &ModelCheckNode{Node: "old", LastSeen: start.Add(-mcKeepNodes - time.Hour)}
	mc.dirty = true
	if err := mc.save(); err != nil {
		t.Fatal(err)
	}
	st, err := ReadModelCheckState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Nodes["old"] != nil {
		t.Error("a node not seen for 30 days was kept")
	}
	if n := st.Nodes["n-1"]; n == nil || n.Pass != 3 || len(n.Checks) != 1 || n.Used[0] != "s001" || !st.ObservingSince.Equal(start) {
		t.Errorf("saved %+v", st)
	}
	// A restart keeps the observing start: the 3 days are not counted again.
	now = start.Add(2 * time.Hour)
	again := testChecker(t, cfg, dir)
	if !again.st.ObservingSince.Equal(start) || again.st.Nodes["n-1"] == nil {
		t.Errorf("after a restart: since %v, nodes %v", again.st.ObservingSince, again.st.Nodes)
	}
	// A check that was off for more than a day starts observing again.
	now = start.Add(48 * time.Hour)
	later := testChecker(t, cfg, dir)
	if !later.st.ObservingSince.Equal(now) {
		t.Errorf("after two days off: observing since %v, want %v", later.st.ObservingSince, now)
	}
	// The file holds prompt ids, never their text.
	b, _ := os.ReadFile(filepath.Join(dir, ModelCheckFile))
	if strings.Contains(string(b), "secret prompt") || len(b) == 0 {
		t.Errorf("result file holds prompt text or is empty")
	}
}

// A probe takes only a free slot of a node that may get requests, and never one a waiting request
// could have; a request waiting for what this node does not serve does not hold it back.
func TestModelCheckReserve(t *testing.T) {
	t.Parallel()
	g := withRoutingForTest(&Gateway{})
	n := &nodeConn{id: "n-1", models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Slots: 1}}}
	g.addNodeForTest(n)
	if g.mcReserve(n, "qwen3.8-27b", &mcRef{}, nil, true, false) == nil || n.inflight != 1 {
		t.Fatalf("a free node: inflight %d", n.inflight)
	}
	if g.mcReserve(n, "qwen3.8-27b", &mcRef{}, nil, true, false) != nil {
		t.Error("a full node gave a slot")
	}
	n.inflight = 0
	for name, mod := range map[string]func(){
		"paused":      func() { n.paused = true },
		"held":        func() { n.routing.held = true },
		"registering": func() { n.routing.registering = true },
		"waiting": func() {
			g.editRoutingForTest(func(rs *routingView) { rs.waiting[&route{want: "qwen3.8-27b"}] = struct{}{} })
		},
		"replaced": func() { g.addNodeForTest(&nodeConn{id: n.id}) },
		"past its deadline": func() {
			n.pilot, n.deadline = "p-1", time.Now().Add(-time.Minute)
		},
	} {
		mod()
		if g.mcReserve(n, "qwen3.8-27b", &mcRef{}, nil, true, false) != nil {
			t.Errorf("%s: a slot was taken", name)
		}
		n.paused, n.routing.held, n.routing.registering, n.pilot, n.deadline, n.inflight = false, false, false, "", time.Time{}, 0
		g.editRoutingForTest(func(rs *routingView) { rs.waiting = map[*route]struct{}{} })
		g.addNodeForTest(n)
	}

	// A busy gateway: requests wait for another model, for another operator's nodes, and one that n
	// already failed. None could use n, so its probe goes.
	g.editRoutingForTest(func(rs *routingView) {
		rs.waiting[&route{want: "other-model"}] = struct{}{}
		rs.waiting[&route{want: "qwen3.8-27b", operator: "someone-else"}] = struct{}{}
		rs.waiting[&route{want: "qwen3.8-27b", exclude: map[string]bool{n.id: true}}] = struct{}{}
	})
	if g.mcReserve(n, "qwen3.8-27b", &mcRef{}, nil, true, false) == nil {
		t.Error("requests this node cannot serve held its probe back")
	}
	n.inflight = 0
	// One that could use it holds the probe back, except a pilot's at its connection (yield false).
	g.editRoutingForTest(func(rs *routingView) { rs.waiting[&route{want: "qwen3.8-27b"}] = struct{}{} })
	if g.mcReserve(n, "qwen3.8-27b", &mcRef{}, nil, true, false) != nil {
		t.Error("a probe took a slot a waiting request could use")
	}
	if g.mcReserve(n, "qwen3.8-27b", &mcRef{}, nil, false, false) == nil || n.inflight != 1 {
		t.Error("without yield, a waiting request held the probe back")
	}
}

// Cover logprobs go only on requests without tools (llama-server refuses logprobs with tools
// when streaming) to nodes the check is for.
func TestModelCheckCover(t *testing.T) {
	t.Parallel()
	entry, _ := testMCRef(t, 20)
	one := 1.0
	mc := testChecker(t, ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}, CoverShare: &one}, "")
	checked := &nodeConn{id: "a", models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Slots: 1}}}
	other := &nodeConn{id: "c", models: []protocol.ModelInfo{{Name: "qwen3.8-27b-q3", Slots: 1}}}
	chat := map[string]any{"messages": []any{}}
	tools := map[string]any{"messages": []any{}, "tools": []any{map[string]any{"type": "function"}}}
	if mc.coverFor(checked, chat) != nil {
		t.Error("cover on a node that has not passed a check (its engine may refuse logprobs)")
	}
	mc.st.Nodes["a"] = &ModelCheckNode{Node: "a", Pass: 1}
	if mc.coverFor(checked, chat) != nil {
		t.Error("cover on a node that has had no probe yet (its kind is not known)")
	}
	mc.lastSet["a"] = mc.refs["qwen3.8-27b"]
	if mc.coverFor(checked, chat) == nil {
		t.Error("no cover on a chat to a checked node at share 1")
	}
	for name, c := range map[string]struct {
		n    *nodeConn
		body map[string]any
	}{"tools": {checked, tools}, "model without a reference": {other, chat}} {
		if mc.coverFor(c.n, c.body) != nil {
			t.Errorf("%s: cover", name)
		}
	}
	// Every node is checked, a config token's (the maintainer's, once "trusted") as any other.
	if !mc.checks(&nodeConn{id: "home", operator: "owner", models: checked.models}) {
		t.Error("a config token's node is not checked")
	}
	zero := 0.0
	off := testChecker(t, ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}, CoverShare: &zero}, "")
	if off.coverFor(checked, chat) != nil {
		t.Error("cover at share 0")
	}
	var none *modelChecker
	if none.coverFor(checked, chat) != nil || none.checks(checked) {
		t.Error("cover or checks with the check off")
	}
	// The default share is a fraction: about defaultCoverShare of 2000 requests.
	def := testChecker(t, ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}}, "")
	def.st.Nodes["a"] = &ModelCheckNode{Node: "a", Pass: 1}
	def.lastSet["a"] = def.refs["qwen3.8-27b"]
	n := 0
	for i := 0; i < 2000; i++ {
		if def.coverFor(checked, chat) != nil {
			n++
		}
	}
	if n < 300 || n > 500 {
		t.Errorf("default cover on %d of 2000", n)
	}
}

// A probe the node answers with an error counts as a bad answer; one it never answered (it left,
// stalled, a person took the slot) does not count. A group never mixes two models' prompts: a node
// that came back with another model starts its group again (code review, 2026-11-20: mixing them
// crashed the comparison).
func TestModelCheckAnswers(t *testing.T) {
	t.Parallel()
	big, ref := testMCRef(t, 20)
	small, _ := testMCRef(t, 20)
	small.Model = "qwen3.8-27b-q3"
	mc := testChecker(t, ModelCheckConfig{Enabled: true, References: []ModelCheckReference{big, small}}, "")
	g := &Gateway{mc: mc, log: quietLog()}
	n := &nodeConn{id: "n-1", operator: "op"}
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	s := &ModelCheckNode{Node: "n-1"}
	rb, rs := mc.refs["qwen3.8-27b"], mc.refs["qwen3.8-27b-q3"]
	ans := func(i int, model string) mcAnswer {
		return mcAnswer{id: ref.Results[i].ID, model: model, toks: ref.Results[i].Tokens}
	}
	mc.mu.Lock()
	defer mc.mu.Unlock()
	g.mcAnswerLocked(n, s, rb, ans(0, "qwen3.8-27b"), true, "", now)
	g.mcAnswerLocked(n, s, rb, ans(1, "qwen3.8-27b"), false, "node left", now)
	if len(mc.pending["n-1"]) != 1 || s.Dropped != 1 {
		t.Fatalf("pending %d, dropped %d", len(mc.pending["n-1"]), s.Dropped)
	}
	// Back with the standard tier's model: the big tier's answer is dropped from the group.
	g.mcAnswerLocked(n, s, rs, ans(2, "qwen3.8-27b-q3"), true, "", now)
	if p := mc.pending["n-1"]; len(p) != 1 || p[0].model != "qwen3.8-27b-q3" {
		t.Fatalf("mixed group: %+v", p)
	}
	g.mcAnswerLocked(n, s, rs, ans(3, "qwen3.8-27b-q3"), false, mcNodeError+"engine returned 400", now)
	g.mcAnswerLocked(n, s, rs, ans(4, "qwen3.8-27b-q3"), true, "", now)
	g.mcAnswerLocked(n, s, rs, ans(5, "qwen3.8-27b-q3"), true, "", now)
	if len(s.Checks) != 1 || s.Checks[0].Verdict != modelcheck.Fail || !strings.Contains(s.Checks[0].Reasons[0], "answered with an error") {
		t.Fatalf("a group with an error answer: %+v", s.Checks)
	}
	// An answer whose prompt the reference lacks is never compared (no crash).
	c := mc.evaluate(rb, []mcAnswer{{id: "not-in-the-pool", model: "qwen3.8-27b"}, ans(0, "qwen3.8-27b"), ans(1, "qwen3.8-27b"), ans(2, "qwen3.8-27b")}, now)
	if c.Verdict != modelcheck.Fail || len(c.Reasons) == 0 {
		t.Errorf("a group of 3 comparable answers: %+v", c)
	}
}

// When a node's list starts again, the check in progress still gets no prompt twice.
func TestModelCheckNoRepeatInAGroup(t *testing.T) {
	t.Parallel()
	entry, _ := testMCRef(t, 16)
	mc := testChecker(t, ModelCheckConfig{Enabled: true, References: []ModelCheckReference{entry}}, "")
	r := mc.refs["qwen3.8-27b"]
	s := &ModelCheckNode{Node: "n-1"}
	for i := 0; i < 15; i++ {
		mc.pickPromptLocked(s.Node, s, r)
	}
	last := mc.pickPromptLocked(s.Node, s, r) // the 16th: the pool is used up
	mc.pending["n-1"] = []mcAnswer{{id: last}}
	for i := 0; i < 40; i++ {
		s.Used = append([]string(nil), r.ids...) // used up again
		if id := mc.pickPromptLocked(s.Node, s, r); id == last {
			t.Fatalf("prompt %s twice in one group after the list started again", id)
		}
	}
}

// A request waiting for a node that could use this one stops a probe on it.
func TestModelCheckYields(t *testing.T) {
	t.Parallel()
	n := &nodeConn{id: "n-1", models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Roles: []string{"deep"}, Slots: 1, Ctx: 8192}}}
	g := withRoutingForTest(&Gateway{})
	g.addNodeForTest(n)
	if g.mcWanted(n) {
		t.Error("wanted with nothing waiting")
	}
	g.editRoutingForTest(func(rs *routingView) { rs.waiting[&route{want: "deep", class: ClassScience}] = struct{}{} })
	if !g.mcWanted(n) {
		t.Error("a waiting science request that could use the node does not stop the probe")
	}
	g.editRoutingForTest(func(rs *routingView) { rs.waiting = map[*route]struct{}{{want: "other-model", class: ClassChat}: {}} })
	if g.mcWanted(n) {
		t.Error("a request for another model stops the probe")
	}
}

// A hold being applied is never taken for one the operator cleared. mcProbe marks the node held in
// its record, holds it (holdNode) and only then clears running; a tick that read whether the node was
// held before that, and took mc.mu after it, saw a held record, no hold and nothing running, and reset
// the record of a node that stays held. Here the tick waits on mc.mu while the hold is applied.
func TestModelCheckTickDuringAHold(t *testing.T) {
	// Not parallel: it looks for an mcTick goroutine in the whole process's stacks; other tests' gateways run theirs.
	g, now := probeRig(t)
	n := probeNode(t, g, "n-1", "", now.Add(-time.Hour))
	mc := g.mc
	mc.mu.Lock()
	s := mc.nodeLocked(n, "qwen3.8-27b", *now)
	s.Checks = []ModelCheckResult{{At: *now, Verdict: modelcheck.Fail}}
	s.HeldAt = *now          // mcFileLocked marked it held
	mc.running["n-1"] = true // and mcProbe has yet to hold it
	mc.next["n-1"] = *now
	done := make(chan struct{})
	go func() { g.mcTick(); close(done) }()
	waitTickOnLock(t)
	g.mu.Lock()
	n.routing.held = true // holdNode
	g.mu.Unlock()
	mc.running["n-1"] = false // then mcProbe clears running
	mc.mu.Unlock()
	<-done
	g.bg.Wait()
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if s.HeldAt.IsZero() || len(s.Checks) != 1 {
		t.Fatalf("the hold being applied was taken as cleared: held at %v, %d checks", s.HeldAt, len(s.Checks))
	}
}

// waitTickOnLock waits until a goroutine in mcTick is blocked on a mutex (the test holds mc.mu).
func waitTickOnLock(t *testing.T) {
	t.Helper()
	buf := make([]byte, 1<<20)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); runtime.Gosched() {
		for _, gr := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
			if strings.Contains(gr, "[sync.Mutex.Lock") && strings.Contains(gr, ").mcTick(") {
				return
			}
		}
	}
	t.Fatal("the tick did not reach the model check's lock")
}

// Which no-answers are the node's doing: it stalled, left, could not be sent to, or ran past the
// deadline. The gateway's own choices, and any reason it does not know, are not.
func TestModelCheckNodeCaused(t *testing.T) {
	t.Parallel()
	for why, want := range map[string]bool{
		whyStalled: true, whyLeft: true, whyLate: true, whySend + "failed to write msg": true,
		whyWanted: false, whyPerson: false, whyStopping: false, "probe body: bad shape": false, "": false,
		mcNodeError + "engine returned 400": false, // a bad answer, filed as one, not a no-answer
	} {
		if got := mcNodeCaused(why); got != want {
			t.Errorf("%q: node's doing %v, want %v", why, got, want)
		}
	}
}

// A node that never answers a probe by its own doing (it stalls, leaves) fails once it has no_answer_fail
// such no-answers and no passed check in its window: shown only in observe, held with withhold on. A
// passed check among its last 25 attempts keeps it from failing this way, and no-answers the gateway
// caused (a request took the slot) never count.
func TestModelCheckNoAnswersFail(t *testing.T) {
	t.Parallel()
	entry, ref := testMCRef(t, 20)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	rig := func(withhold bool) (*Gateway, *modelChecker, *mcRef) {
		mc := testChecker(t, ModelCheckConfig{Enabled: true, Withhold: withhold, References: []ModelCheckReference{entry}, Now: clock}, "")
		mc.st.ObservingSince = now.Add(-ModelCheckObserveFirst - time.Hour)
		return &Gateway{mc: mc, log: quietLog()}, mc, mc.refs["qwen3.8-27b"]
	}
	ans := func(i int) mcAnswer {
		return mcAnswer{id: ref.Results[i].ID, model: "qwen3.8-27b", toks: ref.Results[i].Tokens}
	}
	result := func(mc *modelChecker, s *ModelCheckNode) (string, bool) {
		v, _, _, unanswered := mc.result(s)
		return v, unanswered
	}

	// Observe-only: a stalling node turns to fail at the third no-answer, and is not held.
	g, mc, r := rig(false)
	n := &nodeConn{id: "n-stall", operator: "op"}
	s := &ModelCheckNode{Node: n.id, Model: "qwen3.8-27b"}
	mc.mu.Lock()
	for i, why := range []string{whyStalled, whyLeft, whyLate} {
		if v, _ := result(mc, s); v != MCUnknown {
			t.Fatalf("after %d no-answers: %s", i, v)
		}
		now = now.Add(time.Minute)
		if hold := g.mcAnswerLocked(n, s, r, ans(i), false, why, now); hold != "" {
			t.Fatalf("held in observe: %s", hold)
		}
	}
	if v, unanswered := result(mc, s); v != MCFail || !unanswered || s.Dropped != 3 || len(s.NoAnswers) != 3 || !s.HeldAt.IsZero() {
		t.Fatalf("a stalling node: %s (unanswered %v), %+v", v, unanswered, s)
	}
	if !strings.Contains(noAnswerWhy(s), "3 probe prompts left unanswered") {
		t.Errorf("reason: %s", noAnswerWhy(s))
	}
	// Its no-answers are kept over the window only.
	for i := 0; i < 2*mcWindow; i++ {
		now = now.Add(time.Minute)
		g.mcAnswerLocked(n, s, r, ans(i%20), false, whyStalled, now)
	}
	if len(s.NoAnswers) != mcWindow || s.UnansweredInWindow() != mcWindow {
		t.Errorf("no-answers kept: %d, in window %d", len(s.NoAnswers), s.UnansweredInWindow())
	}
	mc.mu.Unlock()

	// The gateway's no-answers never count, however many.
	g, mc, r = rig(true)
	n = &nodeConn{id: "n-busy", operator: "op"}
	s = &ModelCheckNode{Node: n.id, Model: "qwen3.8-27b"}
	mc.mu.Lock()
	for i := 0; i < 3*mcWindow; i++ {
		now = now.Add(time.Minute)
		if hold := g.mcAnswerLocked(n, s, r, ans(i%20), false, []string{whyWanted, whyPerson, whyStopping}[i%3], now); hold != "" {
			t.Fatalf("held for the gateway's no-answers: %s", hold)
		}
	}
	if v, _ := result(mc, s); v != MCUnknown || len(s.NoAnswers) != 0 || s.Dropped != 3*mcWindow {
		t.Fatalf("the gateway's no-answers: %s, %+v", v, s)
	}
	mc.mu.Unlock()

	// One passed check, then no-answers: never failed while the pass is among its last 25 attempts.
	g, mc, r = rig(true)
	n = &nodeConn{id: "n-honest", operator: "op"}
	s = &ModelCheckNode{Node: n.id, Model: "qwen3.8-27b"}
	mc.mu.Lock()
	for i := 0; i < 4; i++ {
		now = now.Add(time.Minute)
		g.mcAnswerLocked(n, s, r, ans(i), true, "", now)
	}
	if v, _ := result(mc, s); v != MCPass {
		t.Fatalf("after a passed check: %s %+v", v, s.Checks)
	}
	for i := 0; i < mcWindow-1; i++ {
		now = now.Add(time.Minute)
		if hold := g.mcAnswerLocked(n, s, r, ans(i%20), false, whyStalled, now); hold != "" {
			t.Fatalf("a node with a pass in its window held after %d no-answers: %s", i+1, hold)
		}
	}
	if v, _ := result(mc, s); v != MCPass || s.UnansweredInWindow() != mcWindow-1 {
		t.Fatalf("one pass and %d no-answers: %s, in window %d", mcWindow-1, v, s.UnansweredInWindow())
	}
	// The 25th attempt without a pass pushes the pass out of the window: with withhold on, held.
	now = now.Add(time.Minute)
	hold := g.mcAnswerLocked(n, s, r, ans(0), false, whyLeft, now)
	if v, _ := result(mc, s); v != MCFail || !strings.Contains(hold, "no answers") || s.HeldAt.IsZero() {
		t.Fatalf("no pass in the last %d attempts: %s, hold %q", mcWindow, v, hold)
	}
	// Held once; a cleared hold starts its window afresh, no-answers too.
	now = now.Add(time.Minute)
	if again := g.mcAnswerLocked(n, s, r, ans(1), false, whyLeft, now); again != "" {
		t.Errorf("held twice: %s", again)
	}
	if mc.heldLocked(n, mcKey(n), s, func() bool { return false }) || len(s.NoAnswers) != 0 || len(s.Checks) != 0 {
		t.Errorf("after the hold was cleared: %+v", s)
	}
	mc.mu.Unlock()

	// A failed check without a pass, then no-answers: fail by the no-answers (one failed check alone is
	// suspect), held with the reason that says so.
	g, mc, r = rig(true)
	n = &nodeConn{id: "n-bad", operator: "op"}
	s = &ModelCheckNode{Node: n.id, Model: "qwen3.8-27b", Checks: []ModelCheckResult{{At: now, Verdict: modelcheck.Fail}}}
	mc.mu.Lock()
	for i := 0; i < 2; i++ {
		now = now.Add(time.Minute)
		g.mcAnswerLocked(n, s, r, ans(i), false, whyStalled, now)
	}
	if v, _ := result(mc, s); v != MCSuspect {
		t.Fatalf("one failed check, two no-answers: %s", v)
	}
	now = now.Add(time.Minute)
	if hold := g.mcAnswerLocked(n, s, r, ans(2), false, whyStalled, now); !strings.Contains(hold, "no answers") {
		t.Fatalf("one failed check, three no-answers: hold %q", hold)
	}
	mc.mu.Unlock()

	// A node without an account is held whatever the switch, also before its admission; a no-answer to
	// a probe of another model than its record's (a host's record moved to another tier) is not filed.
	g, mc, r = rig(false)
	n = &nodeConn{id: "n-anon", anon: true}
	s = &ModelCheckNode{Node: n.id, Model: "qwen3.8-27b"}
	mc.mu.Lock()
	now = now.Add(time.Minute)
	g.mcAnswerLocked(n, s, r, mcAnswer{id: ref.Results[0].ID, model: "qwen3.8-27b-q3"}, false, whyStalled, now)
	if len(s.NoAnswers) != 0 || s.Dropped != 1 {
		t.Fatalf("another model's no-answer filed: %+v", s)
	}
	hold = ""
	for i := 0; i < 3; i++ {
		now = now.Add(time.Minute)
		hold = g.mcAnswerLocked(n, s, r, ans(i), false, whyStalled, now)
	}
	if !strings.Contains(hold, "a node without an account") || !strings.Contains(hold, "no answers") {
		t.Fatalf("a node without an account: hold %q", hold)
	}
	mc.mu.Unlock()

	// The model-check card shows the no-answers by the node beside all of them, and why it fails.
	g, mc, r = rig(false)
	n = &nodeConn{id: "n-card", operator: "op"}
	mc.mu.Lock()
	s = mc.nodeLocked(n, "qwen3.8-27b", now)
	for i, why := range []string{whyStalled, whyWanted, whyLeft, whySend + "closed", whyPerson} {
		now = now.Add(time.Minute)
		g.mcAnswerLocked(n, s, r, ans(i), false, why, now)
	}
	mc.mu.Unlock()
	card := g.opsModelCheck(map[string]bool{}, now)
	if len(card.Rows) != 1 || card.Rows[0].Result != MCFail || card.Rows[0].Dropped != 5 || card.Rows[0].ByNode != 3 ||
		!strings.Contains(card.Rows[0].Reasons, "no answers") || card.Failing != 1 || !strings.Contains(card.Limits, "3 probe prompts left unanswered") {
		t.Fatalf("card: %+v rows %+v", card, card.Rows)
	}
}

// A BOINC host's pilots share its record for no-answers as for checks: each pilot stalling once or
// leaving fails the host, and with withhold on the pilot whose no-answer did it is held (and with it
// its host). A node that is no pilot keeps its own.
func TestModelCheckNoAnswersHostRecord(t *testing.T) {
	t.Parallel()
	entry, ref := testMCRef(t, 20)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	mc := testChecker(t, ModelCheckConfig{Enabled: true, Withhold: true, References: []ModelCheckReference{entry},
		Now: func() time.Time { return now }}, "")
	mc.st.ObservingSince = now.Add(-ModelCheckObserveFirst - time.Hour)
	g := &Gateway{mc: mc, log: quietLog()}
	r := mc.refs["qwen3.8-27b"]
	pilot := func(id string) *nodeConn {
		return &nodeConn{id: id, pilot: id, operator: "op", connector: "boinc", extHost: "11"}
	}
	mc.mu.Lock()
	defer mc.mu.Unlock()
	var hold string
	for i, p := range []*nodeConn{pilot("p-1"), pilot("p-2"), pilot("p-3")} {
		if hold != "" {
			t.Fatalf("held before the third no-answer: %s", hold)
		}
		now = now.Add(time.Minute)
		s := mc.nodeLocked(p, "qwen3.8-27b", now)
		hold = g.mcAnswerLocked(p, s, r, mcAnswer{id: ref.Results[i].ID, model: "qwen3.8-27b"}, false, []string{whyStalled, whyLeft, whyLeft}[i], now)
	}
	key, s := mc.st.Record("p-1")
	if key != "host:boinc/11" || len(mc.st.Nodes) != 1 || len(s.NoAnswers) != 3 || !strings.Contains(hold, "no answers") {
		t.Fatalf("the host's record %s: %+v, hold %q", key, s, hold)
	}
	if v, _, _, _ := mc.st.Result(s); v != MCFail {
		t.Errorf("the host's result: %s", v)
	}
	solo := &nodeConn{id: "n-1", operator: "op"}
	now = now.Add(time.Minute)
	ns := mc.nodeLocked(solo, "qwen3.8-27b", now)
	if h := g.mcAnswerLocked(solo, ns, r, mcAnswer{id: ref.Results[5].ID, model: "qwen3.8-27b"}, false, whyStalled, now); h != "" || len(ns.NoAnswers) != 1 {
		t.Errorf("a node that is no pilot: hold %q, %+v", h, ns)
	}
}
