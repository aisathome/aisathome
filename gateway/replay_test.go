// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"encoding/json"
	"math"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/node/modelcheck"
	"github.com/aisathome/aisathome/protocol"
)

func testReplay(t *testing.T, cfg ReplayConfig, dir string, now *time.Time) *replayChecker {
	t.Helper()
	if cfg.TrustedNodes == nil && cfg.TrustedAccounts == nil {
		cfg.TrustedNodes = []string{"n-trusted"}
	}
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
		"no trusted node":          {},
		"a pilot trusted":          {TrustedNodes: []string{"p-0123456789ab"}},
		"an anonymous node":        {TrustedNodes: []string{"a-1a2b3c4d"}},
		"an unclaimed account":     {TrustedAccounts: []string{"cx:0123"}},
		"quorum (not yet)":         {Source: ReplayQuorum, TrustedNodes: []string{"n-1"}},
		"quorum for one model":     {TrustedNodes: []string{"n-1"}, Models: map[string]ReplayModel{"m": {Source: ReplayQuorum}}},
		"an unknown source":        {Source: "vote", TrustedNodes: []string{"n-1"}},
		"a negative rate":          {TrustedNodes: []string{"n-1"}, PerNodeHour: -1},
		"a rate above the maximum": {TrustedNodes: []string{"n-1"}, PerNodeHour: maxReplayRate + 1},
		"a negative cover share":   {TrustedNodes: []string{"n-1"}, CoverShare: &neg},
		"a negative KL limit":      {TrustedNodes: []string{"n-1"}, MaxCheckKL: &neg},
	} {
		if err := ok(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	kl := 0.02
	if err := ok(ReplayConfig{TrustedAccounts: []string{"gh:1"}, MaxCheckKL: &kl, PerNodeHour: 4,
		Models: map[string]ReplayModel{"qwen3.8-27b-q3": {Source: ReplayTrusted}}}); err != nil {
		t.Error(err)
	}
}

// Only a science request that asked for probabilities as cover, to a node that is not trusted, is kept;
// a trusted node (configured, never a pilot or an anonymous node) is never checked and gets no cover.
func TestReplayCaptureQualifies(t *testing.T) {
	t.Parallel()
	now := time.Now()
	rp := testReplay(t, ReplayConfig{TrustedNodes: []string{"n-trusted"}, TrustedAccounts: []string{"gh:1"}, MaxContextTokens: 100}, "", &now)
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
		trust   nodeTrust
	}{
		{"science with cover", vol, ClassScience, "lab", nb, 10, true, nodeTrust{}},
		{"a person's chat", vol, ClassChat, "", nb, 10, false, nodeTrust{}},
		{"an agent", vol, ClassAgent, "", nb, 10, false, nodeTrust{}},
		{"science without a project", vol, ClassScience, "", nb, 10, false, nodeTrust{}},
		{"science without cover", vol, ClassScience, "lab", map[string]any{"temperature": 0.6}, 10, false, nodeTrust{}},
		{"over max_context_tokens", vol, ClassScience, "lab", nb, 101, false, nodeTrust{}},
		{"a trusted node", &nodeConn{id: "n-trusted"}, ClassScience, "lab", nb, 10, false, nodeTrust{bound: true}},
		{"a trusted account's node", &nodeConn{id: "n-x", account: "gh:1"}, ClassScience, "lab", nb, 10, false, nodeTrust{bound: true}},
		// An id a node only announces (a config token without node_id) is no trusted node: it is checked.
		{"a trusted id, not its token's", &nodeConn{id: "n-trusted"}, ClassScience, "lab", nb, 10, true, nodeTrust{}},
		// A linked node its account has not confirmed as its own is no trusted node either.
		{"a trusted account's unconfirmed node", &nodeConn{id: "n-y", account: "gh:1"}, ClassScience, "lab", nb, 10, true, nodeTrust{bound: true, unconfirmed: true}},
		{"an assistant message continued", vol, ClassScience, "lab", map[string]any{"n_probs": 20.0,
			"messages": []any{map[string]any{"role": "user", "content": "u"}, map[string]any{"role": "assistant", "content": "a"}}}, 10, false, nodeTrust{}},
		{"a trusted account's pilot", &nodeConn{id: "p-0123456789ab", account: "gh:1", pilot: "p-0123456789ab"}, ClassScience, "lab", nb, 10, true, nodeTrust{}},
	}
	for _, c := range cases {
		got := rp.capture(c.n, c.trust, "m", c.class, c.project, "req", c.nb, raw, c.tokens)
		if (got != nil) != c.want {
			t.Errorf("%s: kept %v, want %v", c.name, got != nil, c.want)
		}
		if got != nil && (!got.sampled || got.maxTokens != 16384) { // no max_tokens: the gateway's ceiling
			t.Errorf("%s: sampled %v, max_tokens %d", c.name, got.sampled, got.maxTokens)
		}
	}
	if rp.coverFor(&nodeConn{id: "n-trusted"}, true, nodeTrust{bound: true}) != nil {
		t.Error("cover for a trusted node")
	}
	if rp.coverFor(vol, false, nodeTrust{}) != nil {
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
	n := &nodeConn{id: "n-trusted", closed: make(chan struct{}), models: []protocol.ModelInfo{{Name: "m", Slots: 1}}}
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

// The sources: a trusted reference is a trusted node, never the checked one; a quorum takes nodes of
// other owners, connector users and networks, and its majority judges every participant.
func TestReplaySources(t *testing.T) {
	t.Parallel()
	a := candOf(&nodeConn{id: "n-a", account: "gh:1", ip: "203.0.113.5"}, false)
	tr := candOf(&nodeConn{id: "n-t", account: "gh:9", ip: "198.51.100.1"}, true)
	if a.net != "203.0.113.0/24" || candOf(&nodeConn{id: "x", ip: "2001:db8:1:2::5"}, false).net != "2001:db8:1::/48" {
		t.Errorf("nets: %q", a.net)
	}
	ts := trustedSource{}
	if !ts.eligible(a, nil, tr) || ts.eligible(a, nil, a) || ts.eligible(tr, nil, tr) ||
		ts.eligible(a, nil, candOf(&nodeConn{id: "n-b"}, false)) {
		t.Error("trusted eligibility")
	}
	q := newReplaySource(ReplayQuorum, 0).(quorumSource)
	if q.need() != 2 {
		t.Errorf("k %d", q.need())
	}
	b := candOf(&nodeConn{id: "n-b", account: "gh:2", ip: "192.0.2.1"}, false)
	sameNet := candOf(&nodeConn{id: "n-c", account: "gh:3", ip: "203.0.113.200"}, false)
	sameOwner := candOf(&nodeConn{id: "n-d", account: "gh:1", ip: "192.0.2.200"}, false)
	sameUser := candOf(&nodeConn{id: "p-0000000000aa", account: "cx:1", extUser: "5", ip: "100.64.0.1"}, false)
	user5 := candOf(&nodeConn{id: "p-0000000000bb", account: "cx:2", extUser: "5", ip: "100.65.0.1"}, false)
	if !q.eligible(a, nil, b) || q.eligible(a, nil, sameNet) || q.eligible(a, nil, sameOwner) || q.eligible(a, nil, tr) ||
		q.eligible(a, []replayCand{b}, candOf(&nodeConn{id: "n-e", account: "gh:2", ip: "100.66.0.1"}, false)) ||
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
	other := replayToks(10, 0.2)
	if v := verdict(q.judge(ops(good, bad, other), th.Margin, th.MaxCheckKL)); len(v) != 0 {
		t.Errorf("no two agree: no verdict, got %v", v)
	}
	if js := ts.judge([]replayOpinion{{toks: bad, sampled: true}, {toks: good}}, th.Margin, th.MaxCheckKL); len(js) != 1 ||
		js[0].idx != 0 || replayAgrees(js[0].pr, th.MaxCheckKL) {
		t.Errorf("trusted judge: %+v", js)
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
		return rp.fileLocked(n, "m", ReplayOne{At: now, Req: "req", Reference: "n-trusted", Positions: 10, KLSum: 10 * kl, Diverge: -1}, now)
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
		rp.fileLocked(n, "qwen3.8-27b", ReplayOne{At: now, Req: "req", Reference: "n-trusted", Positions: 10, KLSum: 5, Diverge: -1}, now)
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
	for _, want := range []string{`id="replay-check"`, `data-source>trusted`, `data-replay-model="qwen3.8-27b"`, `data-reference-time>1m5s`,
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
	rp := testReplay(t, ReplayConfig{TrustedNodes: []string{"n-trusted"}}, "", &now)
	store, err := OpenAccountStore(filepath.Join(t.TempDir(), "accounts.json"))
	if err != nil {
		t.Fatal(err)
	}
	g := withRoutingForTest(&Gateway{log: quietLog(), accounts: store, mc: &modelChecker{replay: rp, st: ModelCheckState{Nodes: map[string]*ModelCheckNode{}}}})
	ref := &nodeConn{id: "n-trusted", account: "gh:1", closed: make(chan struct{}), models: []protocol.ModelInfo{{Name: "m", Slots: 1}}}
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

// Trust is read at the time it is used: a config token's node is trusted only while its token has that
// node_id in the current config, and an account node not while it is unconfirmed.
func TestReplayTrustFollowsTheConfig(t *testing.T) {
	t.Parallel()
	now := time.Now()
	rp := testReplay(t, ReplayConfig{TrustedNodes: []string{"node-0"}, TrustedAccounts: []string{"gh:1"}}, "", &now)
	g := withRoutingForTest(&Gateway{log: quietLog()})
	n := &nodeConn{id: "node-0", token: "tok"}
	g.tokens["tok"] = NodeToken{Operator: "own", NodeID: "node-0"}
	if !rp.trusted(n, nodeTrustNow(g, n)) {
		t.Fatal("a config token's bound node not trusted")
	}
	g.mu.Lock()
	g.tokens["tok"] = NodeToken{Operator: "own"} // a reload removed node_id
	g.mu.Unlock()
	if rp.trusted(n, nodeTrustNow(g, n)) {
		t.Error("still trusted after node_id was removed")
	}
	a := &nodeConn{id: "n-1a2b3c4d", account: "gh:1"}
	if !rp.trusted(a, nodeTrustNow(g, a)) {
		t.Error("a confirmed node of a trusted account")
	}
	g.mu.Lock()
	a.routing.unconfirmed = true
	g.mu.Unlock()
	if rp.trusted(a, nodeTrustNow(g, a)) {
		t.Error("an unconfirmed node of a trusted account")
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
