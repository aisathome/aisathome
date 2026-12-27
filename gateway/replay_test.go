// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node/modelcheck"
	"github.com/aisathome/aisathome/protocol"
)

func testReplay(t *testing.T, cfg ReplayConfig, dir string, now *time.Time) *replayChecker {
	t.Helper()
	cfg.Enabled = true
	rp, err := newReplayChecker(cfg, modelcheck.DefaultThresholds, 0.2, dir, quietLog(), func() time.Time { return *now })
	if err != nil {
		t.Fatal(err)
	}
	return rp
}

func replayToks(n int, top float64) []modelcheck.Token {
	out := make([]modelcheck.Token, n)
	for i := range out {
		out[i] = modelcheck.Token{Key: "61", Top: []modelcheck.Alt{{Key: "61", LP: math.Log(top)}, {Key: "62", LP: math.Log((1 - top) / 2)}}}
	}
	return out
}

func TestReplayConfig(t *testing.T) {
	t.Parallel()
	now := time.Now()
	ok := func(c ReplayConfig) error {
		c.Enabled = true
		_, err := newReplayChecker(c, modelcheck.DefaultThresholds, 0.2, "", quietLog(), func() time.Time { return now })
		return err
	}
	neg := -0.1
	for name, c := range map[string]ReplayConfig{
		"an unknown source":        {Source: "vote"},
		"an unknown model source":  {Models: map[string]ReplayModel{"m": {Source: "vote"}}},
		"a negative quorum_k":      {QuorumK: -1},
		"a quorum_k too large":     {QuorumK: maxQuorumK + 1},
		"a quorum of one replay":   {QuorumK: 1},
		"a negative rate":          {PerNodeHour: -1},
		"a rate above the maximum": {PerNodeHour: maxReplayRate + 1},
		"a negative cover share":   {CoverShare: &neg},
		"a negative KL limit":      {MaxCheckKL: &neg},
	} {
		if err := ok(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	kl := 0.02
	if err := ok(ReplayConfig{MaxCheckKL: &kl, PerNodeHour: 4, Models: map[string]ReplayModel{"qwen3.8-27b-q3": {Source: ReplayQuorum}}}); err != nil {
		t.Error(err)
	}
	// The quorum source loads (volunteers' nodes earn credit for replays) and is the default. The
	// removed trusted nodes and accounts (removed.go) are accepted and ignored; the removed trusted
	// source turns the checks off (TestReplayLegacyTrustedTurnsTheChecksOff) and is refused here.
	for name, c := range map[string]ReplayConfig{
		"quorum":                    {Source: ReplayQuorum, QuorumK: 3},
		"the default":               {},
		"quorum for one model":      {Models: map[string]ReplayModel{"m": {Source: ReplayQuorum}}},
		"the removed trusted nodes": {LegacyTrustedNodes: []string{"n-1"}, LegacyTrustedAccounts: []string{"gh:1"}},
	} {
		c.Enabled = true
		rp, err := newReplayChecker(c, modelcheck.DefaultThresholds, 0.2, "", quietLog(), func() time.Time { return now })
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if s := rp.sourceFor("m"); s.name() != ReplayQuorum {
			t.Errorf("%s: source %s", name, s.name())
		}
	}
}

// Only a science request of a project that asked for probabilities as cover is kept; cover only for a
// node that passed a model check.
func TestReplayCaptureQualifies(t *testing.T) {
	t.Parallel()
	now := time.Now()
	rp := testReplay(t, ReplayConfig{MaxContextTokens: 100}, "", &now)
	vol := &nodeConn{id: "n-vol", account: "gh:2"}
	nb := map[string]any{"n_probs": 20.0, "temperature": 0.6}
	raw, _ := json.Marshal(nb)
	cases := []struct {
		name    string
		n       *nodeConn
		class   string
		project string
		nb      map[string]any
		tokens  int
		want    bool
	}{
		{"science with cover", vol, ClassScience, "lab", nb, 10, true},
		{"a person's chat", vol, ClassChat, "", nb, 10, false},
		{"an agent", vol, ClassAgent, "", nb, 10, false},
		{"science without a project", vol, ClassScience, "", nb, 10, false},
		{"science without cover", vol, ClassScience, "lab", map[string]any{"temperature": 0.6}, 10, false},
		{"over max_context_tokens", vol, ClassScience, "lab", nb, 101, false},
		{"an assistant message continued", vol, ClassScience, "lab", map[string]any{"n_probs": 20.0,
			"messages": []any{map[string]any{"role": "user", "content": "u"}, map[string]any{"role": "assistant", "content": "a"}}}, 10, false},
		{"a pilot", &nodeConn{id: "p-0123456789ab", account: "gh:1", pilot: "p-0123456789ab"}, ClassScience, "lab", nb, 10, true},
	}
	for _, c := range cases {
		got := rp.capture(c.n, "m", c.class, c.project, "req", c.nb, raw, c.tokens)
		if (got != nil) != c.want {
			t.Errorf("%s: kept %v, want %v", c.name, got != nil, c.want)
		}
		if got != nil && (!got.sampled || got.maxTokens != 16384 || got.project != c.project) { // no max_tokens: the gateway's ceiling
			t.Errorf("%s: sampled %v, max_tokens %d, project %q", c.name, got.sampled, got.maxTokens, got.project)
		}
	}
	if rp.coverFor(vol, false) != nil {
		t.Error("cover for a node that has not passed a model check")
	}
}

// keptCap is a capture whose positions spell its text ("a" each), as offer wants it.
func keptCap(n *nodeConn, raw []byte, toks int) *replayCapture {
	return &replayCapture{n: n, model: "m", reqID: "r", raw: raw, toks: replayToks(toks, 0.9), text: []byte(strings.Repeat("a", toks)), toolAt: -1}
}

// The requests kept are bounded: replayPerNode per node (the newest), replayMaxBytes in all, counting
// their positions too; an answer without usable probabilities is counted, not kept; a request past
// replayKeep is dropped.
func TestReplayKeptIsBounded(t *testing.T) {
	t.Parallel()
	now := time.Now()
	rp := testReplay(t, ReplayConfig{}, "", &now)
	n := &nodeConn{id: "n-1"}
	one := keptCap(n, []byte(strings.Repeat("x", 100)), 5).size()
	if one <= 100+5*48 {
		t.Fatalf("a capture's size %d leaves out its positions", one)
	}
	for i := 0; i < 3*replayPerNode; i++ {
		rp.offer(keptCap(n, []byte(strings.Repeat("x", 100)), 5))
	}
	if k, b := rp.keptNow(); k != replayPerNode || b != replayPerNode*one {
		t.Fatalf("kept %d (%d bytes), want %d (%d)", k, b, replayPerNode, replayPerNode*one)
	}
	rp.offer(&replayCapture{n: n, model: "m", raw: []byte("y"), toolAt: -1})               // no probabilities
	rp.offer(&replayCapture{n: n, model: "m", raw: []byte("y"), broken: true, toolAt: -1}) // a broken entry
	big := make([]byte, replayMaxBytes/2+1)
	rp.offer(keptCap(&nodeConn{id: "n-2"}, big, 5))
	rp.offer(keptCap(&nodeConn{id: "n-3"}, big, 5))
	st := rp.snapshot().Models["m"]
	if st.NoProbs != 2 || st.Skipped != 1 || st.Kept != replayPerNode*3+1 {
		t.Errorf("stats: %+v", st)
	}
	if k, b := rp.keptNow(); k != replayPerNode+1 || b > replayMaxBytes {
		t.Errorf("kept %d, %d bytes", k, b)
	}
	// Past replayKeep without a free reference: dropped, and counted.
	g := withRoutingForTest(&Gateway{log: quietLog(), mc: &modelChecker{replay: rp, st: ModelCheckState{Nodes: map[string]*ModelCheckNode{}}}})
	now = now.Add(replayKeep + time.Second)
	replayTick(g)
	if k, b := rp.keptNow(); k != 0 || b != 0 {
		t.Errorf("after replayKeep: kept %d, %d bytes", k, b)
	}
	if st := rp.snapshot().Models["m"]; st.NoReference != replayPerNode+1 {
		t.Errorf("no reference: %d", st.NoReference)
	}
}

// chunkJSON is a streamed chunk: content or reasoning text, a tool call, the positions' tokens, a
// finish reason.
func chunkJSON(content, reasoning string, tool bool, finish string, toks ...string) []byte {
	delta := map[string]any{}
	if content != "" {
		delta["content"] = content
	}
	if reasoning != "" {
		delta["reasoning_content"] = reasoning
	}
	if tool {
		delta["tool_calls"] = []any{map[string]any{"index": 0, "function": map[string]any{"name": "bash", "arguments": "{}"}}}
	}
	ch := map[string]any{"index": 0, "delta": delta}
	if finish != "" {
		ch["finish_reason"] = finish
	}
	if len(toks) > 0 {
		var lps []any
		for _, tk := range toks {
			bs := make([]int, len(tk))
			for i := range tk {
				bs[i] = int(tk[i])
			}
			lps = append(lps, map[string]any{"token": tk, "bytes": bs, "logprob": -0.1,
				"top_logprobs": []any{map[string]any{"token": tk, "bytes": bs, "logprob": -0.1}}})
		}
		ch["logprobs"] = map[string]any{"content": lps}
	}
	b, _ := json.Marshal(map[string]any{"choices": []any{ch}})
	return b
}

// A capture's positions must spell the answer the client got: the same text (white space and the
// thinking tags aside) is kept; other text with valid probabilities is a failed replay at once, without
// a reference; an answer that starts with a tool call is not judged; the few positions an engine holds
// back before a tool call are left out; an answer cut at its length limit did not end by itself.
func TestReplayBindsPositionsToTheAnswer(t *testing.T) {
	t.Parallel()
	run := func(chunks ...[]byte) *replayCapture {
		c := &replayCapture{n: &nodeConn{id: "n-1"}, model: "m", toolAt: -1}
		for _, ch := range chunks {
			c.chunk(ch)
		}
		return c
	}
	honest := run(chunkJSON("", "<think>Let", false, "", "<think>", "Let"), chunkJSON("", " me think", false, "", " me", " think"),
		chunkJSON("\n\nThe answer", "", false, "", "</think>", "\n\n", "The", " answer"), chunkJSON("", "", false, "stop"))
	if r := honest.bind(); r != bindOK || len(honest.toks) != 8 || honest.cut {
		t.Errorf("an honest answer: %d, %d positions, cut %v", r, len(honest.toks), honest.cut)
	}
	liar := run(chunkJSON("Something", "", false, "", "The"), chunkJSON(" else", "", false, "", " answer"))
	if r := liar.bind(); r != bindMismatch {
		t.Errorf("probabilities of another answer: %d", r)
	}
	extra := run(chunkJSON("The", "", false, "", "The", " answer")) // positions with no text the client got
	if r := extra.bind(); r != bindMismatch {
		t.Errorf("positions past the text: %d", r)
	}
	toolFirst := run(chunkJSON("", "", true, "", "<tool_call>"))
	if r := toolFirst.bind(); r != bindNone {
		t.Errorf("an answer that starts with a tool call: %d", r)
	}
	heldBack := run(chunkJSON("Run", "", false, "", "Run"), chunkJSON("", "", false, "", "<tool"), chunkJSON("", "", true, "", "_call>"))
	if r := heldBack.bind(); r != bindOK || len(heldBack.toks) != 1 || heldBack.toolAt != 2 {
		t.Errorf("held back before a tool call: %d, %d positions, tool at %d", r, len(heldBack.toks), heldBack.toolAt)
	}
	cut := run(chunkJSON("The", "", false, "", "The"), chunkJSON("", "", false, "length"))
	if cut.bind() != bindOK || !cut.cut {
		t.Error("an answer cut at its limit counts as ended")
	}

	// offer files a mismatch as a failed replay, and the group fails.
	now := time.Now()
	rp := testReplay(t, ReplayConfig{}, "", &now)
	n := &nodeConn{id: "n-liar"}
	for i := 0; i < 4; i++ {
		c := run(chunkJSON("Something", "", false, "", "The"))
		c.n, c.reqID = n, "req"
		rp.offer(c)
	}
	st := rp.snapshot()
	s := st.Nodes["n-liar"]
	if st.Models["m"].Mismatched != 4 || s == nil || s.Fail != 1 || !strings.Contains(strings.Join(s.Checks[0].Reasons, ";"), "do not spell") {
		t.Fatalf("mismatches filed: %+v %+v", st.Models["m"], s)
	}
	if k, _ := rp.keptNow(); k != 0 {
		t.Error("a mismatched answer was kept for a replay")
	}
}

// A replay takes only a free slot that no waiting request could use, as a probe does.
func TestReplaySlot(t *testing.T) {
	t.Parallel()
	g := withRoutingForTest(&Gateway{log: quietLog()})
	n := &nodeConn{id: "n-ref", closed: make(chan struct{}), models: []protocol.ModelInfo{{Name: "m", Slots: 1}}}
	g.addNodeForTest(n)
	g.waiting[&route{}] = struct{}{}
	if reserveCheckSlot(g, n, "m") {
		t.Fatal("a slot taken while a request waits")
	}
	clear(g.waiting)
	if reserveCheckSlot(g, n, "other") {
		t.Fatal("a slot for a model the node does not serve")
	}
	if !reserveCheckSlot(g, n, "m") || n.inflight != 1 {
		t.Fatalf("a free slot not taken: inflight %d", n.inflight)
	}
	if reserveCheckSlot(g, n, "m") {
		t.Fatal("a second slot of a one-slot node")
	}
	releaseCheckSlot(g, n)
	g.editRoutingForTest(func(rs *routingView) {})
	n.mu.Lock()
	n.paused = true
	n.mu.Unlock()
	if n.inflight != 0 || reserveCheckSlot(g, n, "m") {
		t.Fatal("a paused node's slot")
	}
}

// The replay body is the request as the node got it, greedy, 32 tokens, n_probs 20.
func TestReplayBody(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"model":"qwen3.8-27b","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"tools":[{"type":"function"}],` +
		`"temperature":0.6,"top_p":0.95,"top_k":20,"min_p":0,"seed":7,"presence_penalty":1.5,"max_tokens":16384,"n_probs":20,"stream":true,` +
		`"chat_template_kwargs":{"enable_thinking":true},"logit_bias":{"1":-5}}`)
	b, err := replayBody(raw, "qwen3.8-27b")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	json.Unmarshal(b, &m)
	for _, k := range []string{"top_p", "top_k", "min_p", "seed"} {
		if _, ok := m[k]; ok {
			t.Errorf("%s kept", k)
		}
	}
	if m["presence_penalty"] != 1.5 { // greedy, with the penalties the request had
		t.Errorf("penalty dropped: %s", b)
	}
	if m["temperature"] != 0.0 || m["max_tokens"] != 32.0 || m["n_probs"] != 20.0 || m["stream"] != true || m["tools"] == nil ||
		m["logit_bias"] == nil || len(m["messages"].([]any)) != 2 || m["chat_template_kwargs"] == nil {
		t.Errorf("replay body: %s", b)
	}
}

// replayCompare compares over the positions both answers speak for.
func TestReplayCompare(t *testing.T) {
	t.Parallel()
	ref := replayOpinion{toks: replayToks(32, 0.9)} // cut at max_tokens
	long := replayOpinion{toks: replayToks(33, 0.9), sampled: true}
	if pr, ok := replayCompare(ref, long, 0.5); !ok || pr.Aligned != 32 || pr.Diverge != -1 {
		t.Errorf("an answer going on past a reference cut at 32: %+v", pr)
	}
	ended := replayOpinion{toks: replayToks(5, 0.9), ended: true}
	if pr, _ := replayCompare(ended, long, 0.5); pr.Aligned != 5 || pr.Diverge != 5 {
		t.Errorf("an answer going on past a reference that ended: %+v", pr)
	}
	short := replayOpinion{toks: replayToks(5, 0.9)} // cut by its own max_tokens
	if pr, _ := replayCompare(ref, short, 0.5); pr.Aligned != 5 || pr.Diverge != -1 {
		t.Errorf("an answer cut before the reference's end: %+v", pr)
	}
	stopped := replayOpinion{toks: replayToks(5, 0.9), ended: true}
	if pr, _ := replayCompare(ref, stopped, 0.5); pr.Diverge != 5 || !pr.Flip {
		t.Errorf("an answer that stopped where a confident reference went on: %+v", pr)
	}
	if _, ok := replayCompare(replayOpinion{}, long, 0.5); ok {
		t.Error("compared with no reference")
	}
}

// The source: a quorum takes nodes of other owners, connector users and networks, never the checked
// one, and its majority judges every participant.
func TestReplaySources(t *testing.T) {
	t.Parallel()
	a := candOf(&nodeConn{id: "n-a", account: "gh:1", ip: "203.0.113.5"})
	if a.net != "203.0.113.0/24" || candOf(&nodeConn{id: "x", ip: "2001:db8:1:2::5"}).net != "2001:db8:1::/48" {
		t.Errorf("nets: %q", a.net)
	}
	q := newReplaySource(ReplayQuorum, 0).(quorumSource)
	if q.need() != 2 {
		t.Errorf("k %d", q.need())
	}
	b := candOf(&nodeConn{id: "n-b", account: "gh:2", ip: "192.0.2.1"})
	sameNet := candOf(&nodeConn{id: "n-c", account: "gh:3", ip: "203.0.113.200"})
	sameOwner := candOf(&nodeConn{id: "n-d", account: "gh:1", ip: "192.0.2.200"})
	sameUser := candOf(&nodeConn{id: "p-0000000000aa", account: "cx:1", extUser: "5", ip: "100.64.0.1"})
	user5 := candOf(&nodeConn{id: "p-0000000000bb", account: "cx:2", extUser: "5", ip: "100.65.0.1"})
	if !q.eligible(a, nil, b) || q.eligible(a, nil, sameNet) || q.eligible(a, nil, sameOwner) || q.eligible(a, nil, a) ||
		q.eligible(a, []replayCand{b}, candOf(&nodeConn{id: "n-e", account: "gh:2", ip: "100.66.0.1"})) ||
		q.eligible(user5, nil, sameUser) {
		t.Error("quorum eligibility")
	}
	good, bad := replayToks(10, 0.9), replayToks(10, 0.5)
	ops := func(t0, t1, t2 []modelcheck.Token) []replayOpinion {
		return []replayOpinion{{node: "s", toks: t0, sampled: true}, {node: "r1", toks: t1}, {node: "r2", toks: t2}}
	}
	th := modelcheck.DefaultThresholds
	verdict := func(js []replayJudged) map[int]bool {
		out := map[int]bool{}
		for _, j := range js {
			out[j.idx] = replayAgrees(j.pr, th.MaxCheckKL)
		}
		return out
	}
	if v := verdict(q.judge(ops(bad, good, good), th.Margin, th.MaxCheckKL)); len(v) != 3 || v[0] || !v[1] || !v[2] {
		t.Errorf("the served answer against two that agree: %v", v)
	}
	if v := verdict(q.judge(ops(good, good, bad), th.Margin, th.MaxCheckKL)); len(v) != 3 || !v[0] || !v[1] || v[2] {
		t.Errorf("a replay against the other two: %v", v)
	}
	if v := verdict(q.judge(ops(good, good, good), th.Margin, th.MaxCheckKL)); len(v) != 3 || !v[0] || !v[1] || !v[2] {
		t.Errorf("all agree: %v", v)
	}
	// Two replays agree only both ways: the KL and the margin are directional, and swapping the
	// references (drawn in random order) never changes who passes. These two agree one way only.
	toks := func(win string, p float64, alt string, q float64) []modelcheck.Token {
		out := make([]modelcheck.Token, 10)
		for i := range out {
			out[i] = modelcheck.Token{Key: win, Top: []modelcheck.Alt{{Key: win, LP: math.Log(p)}, {Key: alt, LP: math.Log(q)}}}
		}
		return out
	}
	x, y := toks("61", 0.3, "62", 0.45), toks("62", 0.5, "61", 0.3)
	served := replayToks(10, 0.9)
	v1, v2 := verdict(q.judge(ops(served, x, y), th.Margin, th.MaxCheckKL)), verdict(q.judge(ops(served, y, x), th.Margin, th.MaxCheckKL))
	if len(v1) != len(v2) || v1[0] != v2[0] || v1[1] != v2[2] || v1[2] != v2[1] {
		t.Errorf("the verdict depends on the references' order: %v, %v", v1, v2)
	}
	other := replayToks(10, 0.2)
	if v := verdict(q.judge(ops(good, bad, other), th.Margin, th.MaxCheckKL)); len(v) != 0 {
		t.Errorf("no two agree: no verdict, got %v", v)
	}
}

// Replays are filed in groups of 4 and judged by the model check's rules; the results and the stats
// survive a restart (state_dir/replay-check.json); withholding holds only after 3 days of observing.
func TestReplayFilingAndRestart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	rp := testReplay(t, ReplayConfig{Withhold: true}, dir, &now)
	n := &nodeConn{id: "n-bad", operator: "acct-x"}
	file := func(kl float64) string {
		rp.mu.Lock()
		defer rp.mu.Unlock()
		return rp.fileLocked(n, "m", ReplayOne{At: now, Req: "req", Reference: "n-ref", Positions: 10, KLSum: 10 * kl, Diverge: -1}, now)
	}
	for i := 0; i < 8; i++ {
		if why := file(0.5); why != "" {
			t.Fatalf("held before 3 days of observing: %s", why)
		}
	}
	st := rp.snapshot()
	s := st.Nodes["n-bad"]
	if res, _, _ := s.Status(st.Thresholds); res != MCFail || s.Fail != 2 || s.Replays != 8 || len(s.Checks) != 2 {
		t.Fatalf("after 8 bad replays: %s %+v", res, s)
	}
	if ms := st.Models["m"]; ms.Compared != 8 || ms.Positions != 80 || ms.FailedGroup != 2 || ms.KL[len(ms.KL)-1] != 8 {
		t.Errorf("stats: %+v", ms)
	}
	if err := rp.save(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(ModelCheckObserveFirst + time.Minute)
	rp2 := testReplay(t, ReplayConfig{Withhold: true}, dir, &now) // a restart, after a gap: observing starts again
	if s := rp2.snapshot().Nodes["n-bad"]; s == nil || s.Fail != 2 || len(s.Checks) != 2 {
		t.Fatalf("after a restart: %+v", s)
	}
	if rp2.withholding() {
		t.Error("withholding right after a gap in the results")
	}
	// Saved within the hour, a restart keeps observing; after 3 days a failing node is held.
	rp2.save()
	rp3 := testReplay(t, ReplayConfig{Withhold: true}, dir, &now)
	now = now.Add(ModelCheckObserveFirst + time.Minute)
	rp3.mu.Lock()
	rp3.st.LastSaved = now
	rp3.mu.Unlock()
	rp = rp3
	var why string
	for i := 0; i < 4 && why == ""; i++ {
		why = file(0.5)
	}
	if !strings.Contains(why, "failed the replay check") {
		t.Fatalf("not held after 3 days: %q", why)
	}
}

// The ops page's card shows the mode, the numbers per model (what the replays cost) and each node's
// result.
func TestReplayOpsCard(t *testing.T) {
	t.Parallel()
	now := time.Now()
	rp := testReplay(t, ReplayConfig{}, "", &now)
	n := &nodeConn{id: "n-bad", operator: "acct-x"}
	rp.mu.Lock()
	for i := 0; i < 4; i++ {
		rp.fileLocked(n, "qwen3.8-27b", ReplayOne{At: now, Req: "req", Reference: "n-ref", Positions: 10, KLSum: 5, Diverge: -1}, now)
	}
	rp.statsLocked("qwen3.8-27b").ReferenceMs = 65000
	rp.mu.Unlock()
	g := withRoutingForTest(&Gateway{log: quietLog(), mc: &modelChecker{replay: rp}})
	d := opsData{Tab: opsTabNodes, Replay: opsReplayCard(g, map[string]bool{"n-bad": true}, now)}
	d.shell = shell{Title: "Operations"}
	var b strings.Builder
	if err := opsTmpl.Execute(&b, d); err != nil {
		t.Fatal(err)
	}
	page := b.String()
	for _, want := range []string{`id="replay-check"`, `data-source>quorum`, `data-replay-model="qwen3.8-27b"`, `data-reference-time>1m5s`,
		`data-replay-node="n-bad"`, "0 pass · 1 fail · 4 replays", "&gt; 0.2"} {
		if !strings.Contains(page, want) {
			t.Errorf("the card lacks %q", want)
		}
	}
}

// A pilot is a new node every work unit: its replay rate is weighted by its BOINC host's record, not by
// its own. A host with a long clean record is not replayed as new with every pilot; a host one of whose
// pilots failed stays replayed more often across its pilots; a standing node keeps its own record.
func TestReplayRateKeysPilotsOnTheirHost(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	rp := testReplay(t, ReplayConfig{}, "", &now) // 2 an hour before the weights
	sci, err := openScienceDB("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sci.close() })
	pilot := func(host string) string {
		p, _, err := sci.createPilot("boinc", "", "", "", now.Add(48*time.Hour), 10, 100, now)
		if err != nil {
			t.Fatal(err)
		}
		if host != "" {
			if _, err := sci.bindPilot("boinc", p.ID, "5", host, "", "", now); err != nil {
				t.Fatal(err)
			}
		}
		return p.ID
	}
	g := withRoutingForTest(&Gateway{log: quietLog(), sci: sci, mc: &modelChecker{replay: rp, st: ModelCheckState{Nodes: map[string]*ModelCheckNode{}}}})
	// The scheduler learns each pilot's host from its record (once), for pilots with kept requests.
	a, unbound := pilot("11"), pilot("")
	if h, ok := pilotHost(g, unbound); h != "" || ok {
		t.Errorf("a pilot not bound yet: %q %v (looked up again later)", h, ok)
	}
	na := &nodeConn{id: a, pilot: a, closed: make(chan struct{})}
	g.addNodeForTest(na)
	rp.offer(&replayCapture{n: na, model: "m", raw: []byte("{}"), toks: replayToks(5, 0.9)})
	replayTick(g)
	rp.mu.Lock()
	host, rec := rp.hostOf[a], rp.st.Hosts["boinc/11"]
	rp.mu.Unlock()
	if host != "boinc/11" || rec == nil {
		t.Fatalf("host of the pilot: %q, record %+v", host, rec)
	}

	mean := func(id string) time.Duration {
		rp.mu.Lock()
		defer rp.mu.Unlock()
		return rp.meanLocked(rp.st.Nodes[id], false, rp.hostOf[id], now)
	}
	if m := mean(a); m != 10*time.Minute {
		t.Errorf("a pilot of a new host: every %v, want 10m (new: x3)", m)
	}
	// Ten days and 150 clean replays later, a fresh pilot of the same host is not new: half the rate.
	rp.mu.Lock()
	rec.FirstSeen, rec.Replays = now.Add(-10*24*time.Hour), 150
	b := pilot("11")
	rp.hostOf[b] = "boinc/11"
	rp.mu.Unlock()
	if m := mean(b); m != time.Hour {
		t.Errorf("a fresh pilot of a host with a long clean record: every %v, want 1h", m)
	}
	// A standing node keeps its own record: new at first.
	if m := mean("n-standing"); m != 10*time.Minute {
		t.Errorf("a new standing node: every %v, want 10m", m)
	}
	// One of the host's pilots fails its replays: the host's next pilots stay at x3.
	nb := &nodeConn{id: b, pilot: b}
	rp.mu.Lock()
	for i := 0; i < 2*rp.th.GroupSize; i++ {
		rp.fileLocked(nb, "m", ReplayOne{At: now, Req: "r", Positions: 10, KLSum: 5, Diverge: -1}, now)
	}
	if rec.LastFail.IsZero() || rec.Replays != 150+2*rp.th.GroupSize {
		t.Errorf("host after a failing pilot: %+v", rec)
	}
	c := pilot("11")
	rp.hostOf[c] = "boinc/11"
	rp.mu.Unlock()
	if m := mean(c); m != 10*time.Minute { // x3, where the clean record gave x0.5
		t.Errorf("the next pilot of a host whose pilot failed: every %v, want 10m (x3)", m)
	}
	// A pilot of another host is new.
	d := pilot("12")
	rp.mu.Lock()
	rp.hostOf[d] = "boinc/12"
	rp.mu.Unlock()
	if m := mean(d); m != 10*time.Minute {
		t.Errorf("a pilot of another, new host: every %v", m)
	}
}

// The emergency own-only switch stops replays too: no science prompt goes to a reference while it is
// on, and the kept request waits (until replayKeep).
func TestReplayRespectsOwnOnly(t *testing.T) {
	t.Parallel()
	now := time.Now()
	rp := testReplay(t, ReplayConfig{}, "", &now)
	store, err := OpenAccountStore(filepath.Join(t.TempDir(), "accounts.json"))
	if err != nil {
		t.Fatal(err)
	}
	g := withRoutingForTest(&Gateway{log: quietLog(), accounts: store, mc: &modelChecker{replay: rp, st: ModelCheckState{Nodes: map[string]*ModelCheckNode{}}}})
	ref := &nodeConn{id: "n-ref", account: "gh:1", closed: make(chan struct{}), models: []protocol.ModelInfo{{Name: "m", Slots: 1}}}
	g.addNodeForTest(ref)
	n := &nodeConn{id: "n-1"}
	rp.offer(keptCap(n, []byte("{}"), 5))
	rp.mu.Lock()
	rp.due[n.id] = now.Add(-time.Second)
	rp.mu.Unlock()
	g.ownOnlyNow.Store(true)
	replayTick(g)
	if st := rp.snapshot().Models["m"]; st.Sent != 0 || ref.inflight != 0 {
		t.Fatalf("a replay sent under own-only: %+v, inflight %d", st, ref.inflight)
	}
	if k, _ := rp.keptNow(); k != 1 {
		t.Errorf("the kept request was dropped: %d", k)
	}
}

// When max_check_kl changes, the window's groups are judged again by the new limit at start: a failure
// under the old one holds no one now. A mismatch stays a failure.
func TestReplayRejudgesOnANewLimit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Now()
	rp := testReplay(t, ReplayConfig{}, dir, &now)
	rp.mu.Lock()
	n := &nodeConn{id: "n-1"}
	for i := 0; i < 8; i++ { // two groups at KL 0.01: failed under 0.0085
		rp.fileLocked(n, "m", ReplayOne{At: now, Req: "r", Positions: 10, KLSum: 0.1, Diverge: -1}, now)
	}
	m := &nodeConn{id: "n-liar"}
	for i := 0; i < 4; i++ {
		rp.fileLocked(m, "m", ReplayOne{At: now, Req: "r", Diverge: -1, Flip: true, Mismatch: true}, now)
	}
	rp.mu.Unlock()
	st := rp.snapshot()
	if v, _, _ := st.Nodes["n-1"].Status(st.Thresholds); v != MCFail {
		t.Fatalf("under 0.0085: %s", v)
	}
	if err := rp.save(); err != nil {
		t.Fatal(err)
	}
	kl := 0.02
	rp2 := testReplay(t, ReplayConfig{MaxCheckKL: &kl}, dir, &now)
	st = rp2.snapshot()
	if v, _, _ := st.Nodes["n-1"].Status(st.Thresholds); v != MCPass {
		t.Errorf("under 0.02: %s %+v", v, st.Nodes["n-1"].Checks)
	}
	if st.Nodes["n-liar"].Checks[0].Verdict != modelcheck.Fail {
		t.Errorf("a mismatch rejudged as a pass: %+v", st.Nodes["n-liar"].Checks)
	}
}

// A pilot's failures count for its host from the start: the model check failing a connected pilot
// before any replay marks its host, so the host's next pilots are replayed at x3.
func TestReplayHostFromTheStart(t *testing.T) {
	t.Parallel()
	now := time.Now()
	rp := testReplay(t, ReplayConfig{}, "", &now)
	sci, err := openScienceDB("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sci.close() })
	p, _, _ := sci.createPilot("boinc", "", "", "", now.Add(48*time.Hour), 10, 100, now)
	sci.bindPilot("boinc", p.ID, "5", "11", "", "", now)
	mc := &modelChecker{replay: rp, th: modelcheck.DefaultThresholds, st: ModelCheckState{Nodes: map[string]*ModelCheckNode{
		p.ID: {Node: p.ID, Checks: []ModelCheckResult{{Verdict: modelcheck.Fail}, {Verdict: modelcheck.Fail}}}}}}
	g := withRoutingForTest(&Gateway{log: quietLog(), sci: sci, mc: mc})
	g.addNodeForTest(&nodeConn{id: p.ID, pilot: p.ID, closed: make(chan struct{})})
	replayTick(g)
	h := rp.snapshot().Hosts["boinc/11"]
	if h == nil || h.LastFail.IsZero() {
		t.Fatalf("the host of a pilot the model check failed, before any replay: %+v", h)
	}
}

// The positions must account for all the text up to where the comparison stops: a few true positions
// followed by other text fail; a character split over two tokens is joined before it is compared; once
// the window is full, the text past it is not compared.
func TestReplayBindCoversTheText(t *testing.T) {
	t.Parallel()
	run := func(chunks ...[]byte) *replayCapture {
		c := &replayCapture{n: &nodeConn{id: "n-1"}, model: "m", toolAt: -1}
		for _, ch := range chunks {
			c.chunk(ch)
		}
		return c
	}
	prefixOnly := run(chunkJSON("The", "", false, "", "The"), chunkJSON(" cheap model's own words", "", false, "stop"))
	if r := prefixOnly.bind(); r != bindMismatch {
		t.Errorf("true positions for the first token, other text after: %d", r)
	}
	euro := "€" // three bytes, split over two tokens
	split := run(chunkJSON("", "", false, "", euro[:1]), chunkJSON(euro+" ok", "", false, "", euro[1:], " ok"), chunkJSON("", "", false, "stop"))
	if r := split.bind(); r != bindOK || len(split.toks) != 3 {
		t.Errorf("a character over two tokens: %d, %d positions", r, len(split.toks))
	}
	var chunks [][]byte
	for i := 0; i <= replayTokens; i++ {
		chunks = append(chunks, chunkJSON("a", "", false, "", "a"))
	}
	chunks = append(chunks, chunkJSON("whatever comes after the window", "", false, "stop"))
	full := run(chunks...)
	if r := full.bind(); r != bindOK || len(full.toks) != replayTokens+1 {
		t.Errorf("a full window: %d, %d positions", r, len(full.toks))
	}
	// The usual agent turn: reasoning that fills the window and goes on, then a tool call. The text
	// past the window is not compared here either.
	chunks = chunks[:len(chunks)-1]
	chunks = append(chunks, chunkJSON("", "more reasoning past the window", false, ""), chunkJSON("", "", true, ""))
	reasonThenTool := run(chunks...)
	if r := reasonThenTool.bind(); r != bindOK || len(reasonThenTool.toks) != replayTokens+1 {
		t.Errorf("a full window, then a tool call: %d, %d positions", r, len(reasonThenTool.toks))
	}
	// One chunk that crosses the window's end and carries the start of a tool call's markup, which the
	// engine never streams as text: only the window's positions are compared.
	var cross [][]byte
	for i := 0; i < replayTokens; i++ {
		cross = append(cross, chunkJSON("a", "", false, "", "a"))
	}
	cross = append(cross, chunkJSON("a", "", false, "", "a", "<", "tool", "_", "call", ">"), chunkJSON("", "", true, ""))
	crossing := run(cross...)
	if r := crossing.bind(); r != bindOK || len(crossing.toks) != replayTokens+1 {
		t.Errorf("a chunk across the window's end: %d, %d positions", r, len(crossing.toks))
	}
}

// Answers that keep coming without the probabilities they asked for fail the node: every replayNoProbs
// of them are filed as a failed replay. One that begins with a tool call is not judged.
func TestReplayNoProbsPerNode(t *testing.T) {
	t.Parallel()
	now := time.Now()
	rp := testReplay(t, ReplayConfig{}, "", &now)
	n := &nodeConn{id: "n-quiet"}
	rp.offer(&replayCapture{n: n, model: "m", raw: []byte("{}"), toolAt: 0}) // a tool call first
	for i := 0; i < 4*replayNoProbs; i++ {
		rp.offer(&replayCapture{n: n, model: "m", raw: []byte("{}"), toolAt: -1})
	}
	st := rp.snapshot()
	s := st.Nodes["n-quiet"]
	if s == nil || s.Fail != 1 || s.Replays != 4 || !strings.Contains(strings.Join(s.Checks[0].Reasons, ";"), "without the probabilities") {
		t.Fatalf("a node without probabilities: %+v", s)
	}
	if st.Models["m"].NoProbs != 4*replayNoProbs+1 {
		t.Errorf("counted %d", st.Models["m"].NoProbs)
	}
}

// A hold that offer starts is marked running until it is applied, so the scheduler does not take its
// HeldAt for an operator's clear in between.
func TestReplayPendingHold(t *testing.T) {
	t.Parallel()
	now := time.Now()
	rp := testReplay(t, ReplayConfig{Withhold: true}, "", &now)
	rp.mu.Lock()
	rp.st.ObservingSince = now.Add(-ModelCheckObserveFirst - time.Hour)
	rp.mu.Unlock()
	n := &nodeConn{id: "n-liar"}
	var why string
	for i := 0; i < 8 && why == ""; i++ {
		c := &replayCapture{n: n, model: "m", raw: []byte("{}"), toolAt: -1, toks: replayToks(1, 0.9), text: []byte("b")}
		why = rp.offer(c)
	}
	rp.mu.Lock()
	running := rp.busy("n-liar")
	rp.mu.Unlock()
	if why == "" || !running {
		t.Fatalf("hold %q, running %v", why, running)
	}
}

// A replay hold being applied is never taken for one the operator cleared. replayRun (or offer) files
// the hold (HeldAt) under rp.mu, holds the node (holdNode) off it, and only then is the node no longer
// busy; a tick whose snapshot of the nodes predates the hold, and that reached rp.mu after it, saw a
// held record, no hold and nothing running, and reset the record of a node that stays held. Here the
// tick waits on rp.mu while the hold is applied.
func TestReplayTickDuringAHold(t *testing.T) {
	// Not parallel: it looks for a replayTick goroutine in the whole process's stacks; other tests' gateways run theirs.
	now := time.Now()
	rp := testReplay(t, ReplayConfig{}, "", &now)
	g := withRoutingForTest(&Gateway{log: quietLog(), mc: &modelChecker{replay: rp, st: ModelCheckState{Nodes: map[string]*ModelCheckNode{}}}})
	n := &nodeConn{id: "n-1", closed: make(chan struct{})}
	g.addNodeForTest(n)
	rp.mu.Lock()
	s := rp.nodeLocked(n, "m", now)
	s.Checks = []ModelCheckResult{{At: now, Verdict: modelcheck.Fail}}
	s.HeldAt = now       // fileLocked marked it held
	rp.busyLocked("n-1") // and the hold has yet to be applied
	done := make(chan struct{})
	go func() { replayTick(g); close(done) }()
	waitBlockedOnLock(t, "replayTick(") // its snapshot taken: the node is not held yet
	g.mu.Lock()
	n.routing.held = true // holdNode
	g.mu.Unlock()
	rp.doneLocked("n-1") // then the hold's mark ends
	rp.mu.Unlock()
	<-done
	rp.mu.Lock()
	defer rp.mu.Unlock()
	if s.HeldAt.IsZero() || len(s.Checks) != 1 {
		t.Fatalf("the hold being applied was taken as cleared: held at %v, %d checks", s.HeldAt, len(s.Checks))
	}
}

// A replay that ends while a hold of the same node is being applied leaves the node busy: each mark
// ends only its own, so the end of the replay does not let the scheduler take the hold as cleared.
func TestReplayRunEndKeepsAHoldBusy(t *testing.T) {
	t.Parallel()
	now := time.Now()
	rp := testReplay(t, ReplayConfig{}, "", &now)
	g := withRoutingForTest(&Gateway{log: quietLog(), mc: &modelChecker{replay: rp, st: ModelCheckState{Nodes: map[string]*ModelCheckNode{}}}})
	n := &nodeConn{id: "n-1", closed: make(chan struct{})}
	g.addNodeForTest(n)
	rp.mu.Lock()
	s := rp.nodeLocked(n, "m", now)
	rp.busyLocked("n-1") // a replay of it in flight (replayTick)
	s.HeldAt = now
	rp.holdingLocked(n, "failed") // offer files a hold of it meanwhile
	rp.doneLocked("n-1")          // the replay ends (replayRun) before the hold is applied
	rp.mu.Unlock()
	replayTick(g)
	rp.mu.Lock()
	defer rp.mu.Unlock()
	if s.HeldAt.IsZero() || !rp.busy("n-1") {
		t.Fatalf("the end of a replay ended the hold's mark: held at %v, busy %v", s.HeldAt, rp.busy("n-1"))
	}
}

// waitBlockedOnLock waits until a goroutine running fn (a frame such as "replayTick(") is blocked on a
// mutex the test holds.
func waitBlockedOnLock(t *testing.T, fn string) {
	t.Helper()
	buf := make([]byte, 1<<20)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); runtime.Gosched() {
		for _, gr := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
			if strings.Contains(gr, "[sync.Mutex.Lock") && strings.Contains(gr, "."+fn) {
				return
			}
		}
	}
	t.Fatalf("no goroutine in %s reached the lock", fn)
}

// A quorum replay pays each volunteer's node for its answer as the relay pays an answer: the gateway's
// own count of the prompt and the output (never the node's), the same rates, into the ledger for an
// account's node and into the pilot's record, with its caps, for a pilot; a usage record names the
// request it replayed. Nothing for a node of the requester's own account, and nothing changes for the
// checked node. The replay is no turn of the conversation: it leaves no cache entry.
func TestReplayQuorumCredit(t *testing.T) {
	t.Parallel()
	usage := filepath.Join(t.TempDir(), "usage.jsonl")
	r := newPilotRig(t, func(c *Config) {
		c.TokenizerFile, c.UsageLog = "testdata/qwen38-mini-tokenizer.json", usage
	})
	g := r.g
	now := time.Now()
	r.advance(now.Sub(r.clock())) // a replay is timed, and a slot reserved, by the real clock
	rp := testReplay(t, ReplayConfig{}, "", &now)
	src := rp.sourceFor("m")
	if src.name() != ReplayQuorum {
		t.Fatalf("source %s", src.name())
	}

	// The reference nodes: an account's node and two pilots of one BOINC user.
	node := func(n *nodeConn) (*nodeConn, func(...[]byte)) {
		srv, cli := wsBoth(t)
		n.mu.Lock()
		n.conn, n.pending = srv, map[string]*pendingReq{}
		if n.closed == nil {
			n.closed = make(chan struct{})
		}
		if n.models == nil {
			n.models = []protocol.ModelInfo{{Name: "m", Slots: 1}}
		}
		n.mu.Unlock()
		if n.pilot == "" {
			g.addNodeForTest(n)
		}
		// answer makes the node answer the next request with chunks, and report inflated counts.
		answer := func(chunks ...[]byte) {
			go func() {
				_, b, err := cli.Read(context.Background())
				if err != nil {
					return
				}
				var req protocol.Msg
				json.Unmarshal(b, &req)
				n.mu.Lock()
				p := n.pending[req.ReqID]
				n.mu.Unlock()
				for _, c := range chunks {
					p.deliver(protocol.Msg{Type: protocol.TypeChunk, ReqID: req.ReqID, Data: c})
				}
				p.deliver(protocol.Msg{Type: protocol.TypeDone, ReqID: req.ReqID, Usage: &protocol.Usage{PromptTokens: 90000, CompletionTokens: 30}})
			}()
		}
		return n, answer
	}
	acct, answerAcct := node(&nodeConn{id: "n-b", account: "gh:2", operator: "op-b", ip: "192.0.2.1"})
	id1, cred1 := r.create()
	r.bind(id1, "5")
	p1, answerP1 := node(r.pilotNode(cred1, 1))
	id2, cred2 := r.create()
	r.bind(id2, "5")
	p2, answerP2 := node(r.pilotNode(cred2, 1))

	checked := &nodeConn{id: "n-a", account: "gh:1", operator: "op-a", ip: "203.0.113.5"}
	// A prompt of a few cache blocks (256 bytes each), so that a replay remembered as served would match.
	raw := []byte(`{"model":"m","messages":[{"role":"user","content":"Prove that two plus two is four. ` + strings.Repeat("Use Lean 4 and Mathlib. ", 40) + `"}],` +
		`"chat_template_kwargs":{"enable_thinking":false},"temperature":0.6,"n_probs":20,"stream":true}`)
	// The request's route: science of the project, for the model m.
	rt := &route{want: "m", class: ClassScience, project: "lab", exclude: map[string]bool{}}
	capture := func(reqID, self string) *replayCapture {
		return &replayCapture{n: checked, model: "m", reqID: reqID, raw: raw, toks: replayToks(3, 0.9), sampled: true, toolAt: -1,
			project: "lab", who: "lab-key", self: self, rt: rt}
	}
	switchOn := false
	answer := [][]byte{chunkJSON("Two", "", false, "", "Two"), chunkJSON(" plus two is four.", "", false, "stop", " plus", " two", " is", " four.")}
	run := func(c *replayCapture, chosen ...replayCand) {
		t.Helper()
		for _, ch := range chosen {
			if !reserveCheckSlot(g, ch.n, "m") {
				t.Fatalf("no free slot on %s", ch.n.id)
			}
		}
		replayRun(g, rp, c, src, chosen, func() bool { return switchOn })
	}
	records := func(replayOf string) map[string]usageRecord {
		t.Helper()
		g.use.mu.Lock()
		g.use.f.Sync()
		g.use.mu.Unlock()
		b, err := os.ReadFile(usage)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]usageRecord{}
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			var rec usageRecord
			if json.Unmarshal([]byte(l), &rec) == nil && rec.ReplayOf == replayOf {
				out[rec.Node] = rec
			}
		}
		return out
	}

	// What the gateway counts for this replay: its body as the node gets it, rendered and tokenized.
	body, _ := replayBody(raw, "m")
	var nb map[string]any
	json.Unmarshal(body, &nb)
	mt := newMeter(nb, nil, g.tok)
	mt.Wait()
	wantTok := creditTokens{Prompt: len(mt.PromptIDs), Completion: g.tok.Count("Two plus two is four.") + 1}
	want := math.Round(wantTok.credit()*1e6) / 1e6

	// The pilot has nearly reached its cap (10): the replay tops it up to the cap, no more.
	g.pilotServed(p1, &usageRecord{Time: time.Now().UTC(), Outcome: "ok", Credit: 9.9, Tokens: &creditTokens{}})
	answerAcct(answer...)
	answerP1(answer...)
	run(capture("req-1", ""), candOf(acct), candOf(p1))
	recs := records("req-1")
	if len(recs) != 2 {
		t.Fatalf("usage records of the replay: %+v", recs)
	}
	for _, id := range []string{"n-b", id1} {
		rec := recs[id]
		if rec.Counted != "gateway" || rec.Tokens == nil || *rec.Tokens != wantTok || rec.Credit != want || rec.Outcome != "ok" ||
			rec.Class != ClassScience || rec.Project != "lab" || rec.User != "" || rec.SelfServed {
			t.Errorf("%s: %+v tokens %+v, want %+v credit %v", id, rec, rec.Tokens, wantTok, want)
		}
	}
	if want <= 0.1 {
		t.Fatalf("a replay worth %v credit tests no cap", want)
	}
	if e := g.credit.account("gh:2"); e == nil || math.Abs(e.total()-want) > 1e-9 {
		t.Errorf("the account node's ledger: %+v, want %v", e, want)
	}
	if e := g.credit.node("n-b"); e == nil || math.Abs(e.total()-want) > 1e-9 {
		t.Errorf("the node's ledger: %+v", e)
	}
	pr, _ := g.sci.pilot("boinc", id1)
	if pr.Credit != 10 || math.Abs(pr.Metered-(9.9+want)) > 1e-9 || pr.Requests != 2 || pr.Tokens.Prompt != wantTok.Prompt {
		t.Errorf("the pilot's record: credit %v (cap 10), metered %v, requests %d, tokens %+v", pr.Credit, pr.Metered, pr.Requests, pr.Tokens)
	}
	if g.credit.node(id1) != nil {
		t.Error("a pilot's replay credit went into the public ledger before it was final")
	}
	// The checked node's credit is unchanged (it earned its answer's credit when it served it).
	if g.credit.account("gh:1") != nil || g.credit.node("n-a") != nil {
		t.Error("the checked node was credited for a replay")
	}
	if st := rp.snapshot().Models["m"]; math.Abs(st.Credit-2*want) > 1e-6 || st.Compared != 3 {
		t.Errorf("stats: credit %v, want %v; %d compared (the three answers judged)", st.Credit, 2*want, st.Compared)
	}
	// No cache entry: the replay steers neither the cache credit nor the routing of later requests.
	if m := g.pcache.servedHashed("n-b", keyHash("lab-key"), nil, mt.Prompt, "", time.Now(), false); m != 0 {
		t.Errorf("the replay was remembered as served: %d bytes", m)
	}
	if g.pcache.servedHashed("n-b", keyHash("lab-key"), nil, mt.Prompt, "", time.Now(), true); g.pcache.servedHashed("n-b",
		keyHash("lab-key"), nil, mt.Prompt, "", time.Now(), false) < cacheBlock {
		t.Error("the prompt is too short for the cache to remember: the check above proves nothing")
	}

	// The account's day cap (15) spans its pilots: the second pilot gets only what is left of it.
	g.pilotServed(p2, &usageRecord{Time: time.Now().UTC(), Outcome: "ok", Credit: 4.95, Tokens: &creditTokens{}})
	answerP2(answer...)
	run(capture("req-2", ""), candOf(p2))
	if pr, _ := g.sci.pilot("boinc", id2); math.Abs(pr.Credit-5) > 1e-9 {
		t.Errorf("the second pilot past the account's day cap: %v, want 5", pr.Credit)
	}

	// The requester's own node earns nothing for serving it.
	answerAcct(answer...)
	run(capture("req-3", "op-b"), candOf(acct))
	recs = records("req-3")
	if rec, ok := recs["n-b"]; !ok || !rec.SelfServed || rec.Credit != 0 {
		t.Errorf("self-served replay: %+v", rec)
	}
	if e := g.credit.account("gh:2"); e == nil || math.Abs(e.total()-want) > 1e-9 {
		t.Errorf("credited for serving its own account: %+v", e)
	}
	// A volunteer's node the request could not have gone to gets no replay: a node without an account
	// before its admission, and any node while the emergency switch is on. Its slot is freed.
	anon, _ := node(&nodeConn{id: "a-1a2b3c4d", anon: true, operator: "anon", ip: "198.51.100.9"})
	if g.routeAllows(rt, anon) || !g.routeAllows(rt, acct) || g.routeAllows(nil, acct) {
		t.Fatal("route rules for a replay's references")
	}
	run(capture("req-4", ""), candOf(anon))
	switchOn = true
	run(capture("req-5", ""), candOf(acct))
	switchOn = false
	if len(records("req-4"))+len(records("req-5")) != 0 || anon.inflight != 0 || acct.inflight != 0 {
		t.Errorf("a replay to a node the request could not reach: %v %v, inflight %d %d", records("req-4"), records("req-5"), anon.inflight, acct.inflight)
	}
	// The quorum never takes a reference of the checked node's own account.
	same := candOf(&nodeConn{id: "n-a2", account: "gh:1", ip: "100.64.0.9"})
	if src.eligible(candOf(checked), nil, same) {
		t.Error("a node of the checked node's account in its quorum")
	}
	// A replay record is check work: it counts in none of the answer checks' statistics.
	if rec := recs["n-b"]; func() bool { _, ok := rulesAnswer(&rec); return ok }() {
		t.Error("a replay counted as an answer by the rules")
	}
}

// A check waits for a busy node's next slot (waitSlot): a request that ends hands its slot to the check,
// not to the requests waiting for a node; one check waits on a node at a time; a wait that runs out takes
// nothing and leaves the node free for the next.
func TestReplayWaitSlot(t *testing.T) {
	t.Parallel()
	g := withRoutingForTest(&Gateway{log: quietLog()})
	n := &nodeConn{id: "n-ref", closed: make(chan struct{}), models: []protocol.ModelInfo{{Name: "m", Slots: 1}}}
	g.addNodeForTest(n)
	g.waiting[&route{}] = struct{}{} // a request waits for a node
	n.mu.Lock()
	n.inflight = 1 // its one slot busy
	n.mu.Unlock()
	if !g.mayCheck(n, time.Now()) || !n.slotWaitable() {
		t.Fatal("a busy node may not be waited for")
	}
	got := make(chan bool)
	go func() { got <- waitSlot(n, "m", time.Minute, nil) }()
	testkit.Eventually(t, "the check to wait", func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return n.stayWant != nil
	})
	if n.slotWaitable() || waitSlot(n, "m", time.Minute, nil) {
		t.Fatal("a second check waits on the same node")
	}
	n.mu.Lock()
	n.endRequestLocked(false) // the request ends
	n.mu.Unlock()
	if !<-got {
		t.Fatal("the freed slot did not go to the waiting check")
	}
	n.mu.Lock()
	inflight := n.inflight
	n.mu.Unlock()
	if inflight != 1 {
		t.Fatalf("inflight %d: the slot is the check's", inflight)
	}
	// A check that ends (here one that sent nothing) passes its slot on to a check that waits, too.
	go func() { got <- waitSlot(n, "m", time.Minute, nil) }()
	testkit.Eventually(t, "a second check to wait", func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return n.stayWant != nil
	})
	releaseCheckSlot(g, n)
	if !<-got {
		t.Fatal("a check's freed slot did not go to the waiting check")
	}
	if waitSlot(n, "m", 10*time.Millisecond, nil) {
		t.Fatal("a wait that ran out took a slot")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stayWant != nil || n.inflight != 1 {
		t.Fatalf("a wait that ran out left its mark: want %v, inflight %d", n.stayWant != nil, n.inflight)
	}
}

// On a busy network no reference has a free slot: the replay goes out all the same, each reference
// waiting for its node's next slot; when none comes (here the nodes leave), they count as unanswered.
func TestReplayWaitsForBusyReferences(t *testing.T) {
	t.Parallel()
	now := time.Now()
	rp := testReplay(t, ReplayConfig{}, "", &now)
	g := withRoutingForTest(&Gateway{log: quietLog(), pcache: newPrefixCache(), stop: make(chan struct{}), mc: &modelChecker{replay: rp, st: ModelCheckState{Nodes: map[string]*ModelCheckNode{}}}})
	var refs []*nodeConn
	for i, ip := range []string{"192.0.2.1", "198.51.100.1"} {
		ref := &nodeConn{id: fmt.Sprintf("n-ref%d", i), account: fmt.Sprintf("gh:%d", i+2), ip: ip, closed: make(chan struct{}),
			models: []protocol.ModelInfo{{Name: "m", Slots: 1}}, inflight: 1}
		g.addNodeForTest(ref)
		refs = append(refs, ref)
	}
	g.waiting[&route{}] = struct{}{} // and requests wait for them
	n := &nodeConn{id: "n-1", account: "gh:1", ip: "203.0.113.5"}
	c := keptCap(n, []byte("{}"), 5)
	c.rt = &route{want: "m", class: ClassScience, exclude: map[string]bool{}}
	rp.offer(c)
	rp.mu.Lock()
	rp.due[n.id] = now.Add(-time.Second)
	rp.mu.Unlock()
	replayTick(g)
	if k, _ := rp.keptNow(); k != 0 {
		t.Fatalf("the replay did not go out to busy references: %d kept", k)
	}
	testkit.Eventually(t, "both references to wait for a slot", func() bool {
		for _, ref := range refs {
			ref.mu.Lock()
			w := ref.stayWant != nil
			ref.mu.Unlock()
			if !w {
				return false
			}
		}
		return true
	})
	for _, ref := range refs {
		close(ref.closed) // they leave before a slot comes
	}
	g.bg.Wait()
	if st := rp.snapshot().Models["m"]; st.Unanswered != 2 || st.Sent != 0 {
		t.Fatalf("references that never got a slot: unanswered and not sent: %+v", st)
	}
	for _, ref := range refs {
		if ref.inflight != 1 {
			t.Errorf("%s: inflight %d, a slot taken or freed that was not the replay's", ref.id, ref.inflight)
		}
	}
}

// Failures an older bind check filed are dropped at load: the mismatches and the groups that failed for
// them, with their count; the rest of the record stays.
func TestReplayDropsOldBindFailures(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	at := time.Now().UTC().Add(-time.Hour)
	spell := "3 of 4 answers' probabilities " + replaySpellReason
	st := ReplayState{ObservingSince: at, LastSaved: time.Now().UTC(), Nodes: map[string]*ReplayNode{"n-1": {
		Node: "n-1", Model: "m", Pass: 1, Fail: 2,
		Group:  []ReplayOne{{At: at, Req: "a", Mismatch: true, Flip: true, Diverge: -1}, {At: at, Req: "b", Reference: "n-2", Positions: 32, Diverge: -1}},
		Recent: []ReplayOne{{At: at, Req: "c", Mismatch: true, Flip: true, Diverge: -1}},
		Checks: []ModelCheckResult{
			{At: at, Verdict: modelcheck.Pass},
			{At: at, Verdict: modelcheck.Fail, Flips: 3, Reasons: []string{spell, "3 confident flips are more than the limit 2"}},
			{At: at, Verdict: modelcheck.Fail, Reasons: []string{"4 answers came without the probabilities they asked for"}},
			{At: at, Verdict: modelcheck.Fail, KL: 0.02, Reasons: []string{spell, "KL divergence 0.0200 in a group of 4 replays is above the limit 0.0085"}},
		}}}, Models: map[string]*ReplayStats{"m": {FailedGroup: 3}}, Hosts: map[string]*ReplayHost{"boinc/9": {FirstSeen: at, LastSeen: at, LastFail: at}}}
	b, _ := json.Marshal(st)
	if err := os.WriteFile(filepath.Join(dir, ReplayCheckFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	rp := testReplay(t, ReplayConfig{}, dir, &now)
	got := rp.snapshot()
	x := got.Nodes["n-1"]
	if got.Bind != replayBind || x.Fail != 1 || x.Pass != 1 || len(x.Checks) != 3 || len(x.Group) != 1 || x.Group[0].Req != "b" || len(x.Recent) != 0 {
		t.Fatalf("after load: bind %d, %+v", got.Bind, x)
	}
	if got.Models["m"].FailedGroup != 2 || !got.Hosts["boinc/9"].LastFail.IsZero() {
		t.Errorf("model's failed groups %d, host's last failure %v", got.Models["m"].FailedGroup, got.Hosts["boinc/9"].LastFail)
	}
	if x.Checks[2].KL != 0.02 {
		t.Errorf("a group that also failed its KL was dropped: %+v", x.Checks)
	}
	if x.Checks[1].Reasons[0] != "4 answers came without the probabilities they asked for" {
		t.Errorf("a failure for another reason was dropped: %+v", x.Checks)
	}
}

// A replay goes out by its project's rules as the config has them when it is sent: a project removed,
// or one that no longer lets agents reach volunteers' nodes, stops a replay of a request with tools.
func TestReplayRouteNow(t *testing.T) {
	t.Parallel()
	rt := (&route{want: "m", tools: true, consent: true, exclude: map[string]bool{}}).forProject(&Project{ID: "lab", AgentOK: true})
	on := &projectTable{byID: map[string]*Project{"lab": {ID: "lab", AgentOK: true, MaxNodeShare: 0.5}}}
	if x := replayRouteNow(on, rt); x == nil || !x.consent || x.share != 0.5 || x == rt {
		t.Fatalf("a project that still allows agents: %+v", x)
	}
	if replayRouteNow(&projectTable{byID: map[string]*Project{"lab": {ID: "lab"}}}, rt) != nil {
		t.Error("a replay with tools after agent_ok was turned off")
	}
	if replayRouteNow(&projectTable{byID: map[string]*Project{}}, rt) != nil {
		t.Error("a replay of a project that is gone")
	}
	plain := &route{want: "m", exclude: map[string]bool{}}
	if replayRouteNow(nil, plain) != plain {
		t.Error("a route without a project changed")
	}
}
