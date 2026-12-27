// Where a replay check's reference answer comes from (replay.go, docs/modelcheck.md "Replay checks").
//
// A replaySource says which nodes may answer a replayed request, how many are needed, and how the
// answers are judged. Two are designed:
//
//   - "quorum" (the default): k untrusted nodes (default 2, three opinions with the served answer), of
//     other accounts, connector users and networks than the checked node and each other. Every answer
//     is compared with every other; the largest set of answers that all agree with each other decides
//     when it is a strict majority: its members pass, and a node whose answer disagrees with every
//     member is flagged (the replaying nodes are checked too). Each replay earns its node credit as an
//     answer does (replayRun).
//   - "trusted": one node the operator configured as trusted (model_check.replay.trusted_nodes or
//     trusted_accounts; never a pilot or a node without an account), serving the same model. Its
//     greedy answer is the reference; only the served node is judged. It earns nothing.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"math/bits"
	"net/netip"

	"github.com/aisathome/aisathome/node/modelcheck"
)

// Replay sources.
const (
	ReplayTrusted = "trusted"
	ReplayQuorum  = "quorum"
)

// defaultQuorumK: replays a quorum asks for (three opinions with the served answer); maxQuorumK the
// most it may ask for (each is one more prefill on a volunteer's card, and judge looks at every subset).
const (
	defaultQuorumK = 2
	maxQuorumK     = 6
)

// replayCand is a node a replay may go to, with what tells its operator apart from others'.
type replayCand struct {
	n       *nodeConn
	trusted bool
	owner   string // its account, or its config token's operator
	user    string // its connector user (a pilot's BOINC user), "" for a node
	net     string // its address's /24 (IPv4) or /48 (IPv6), "" when unknown
}

// candOf describes n for the sources.
func candOf(n *nodeConn, trusted bool) replayCand {
	c := replayCand{n: n, trusted: trusted, owner: n.account, user: n.extUser}
	if c.owner == "" {
		c.owner = "op:" + n.operator
	}
	if a, err := netip.ParseAddr(n.ip); err == nil {
		bits := 48
		if a.Unmap().Is4() {
			a, bits = a.Unmap(), 24
		}
		if p, err := a.Prefix(bits); err == nil {
			c.net = p.String()
		}
	}
	return c
}

// replayOpinion is one answer to a replayed request: the served node's (first; sampled when its
// request sampled) or a replay's (greedy).
type replayOpinion struct {
	node    string
	toks    []modelcheck.Token
	ended   bool // the answer ended by itself within toks (not cut by max_tokens or the capture)
	sampled bool
}

// replayJudged is one participant's comparison: opinion idx against opinion ref.
type replayJudged struct {
	idx, ref int
	pr       modelcheck.PromptResult
}

// replaySource picks the reference nodes of a replay and judges the answers.
type replaySource interface {
	name() string
	// need is how many replays a check takes.
	need() int
	// eligible reports whether cand may answer a replay of checked's request, beside chosen.
	eligible(checked replayCand, chosen []replayCand, cand replayCand) bool
	// judge compares the opinions (the served answer first, then the replays) and returns a
	// comparison for each participant it can judge.
	judge(ops []replayOpinion, margin, maxKL float64) []replayJudged
}

// newReplaySource returns the source called name (k: a quorum's replays).
func newReplaySource(name string, k int) replaySource {
	switch name {
	case ReplayTrusted:
		return trustedSource{}
	case ReplayQuorum:
		if k <= 0 {
			k = defaultQuorumK
		}
		return quorumSource{k: k}
	}
	return nil
}

// trustedSource: one trusted node's greedy answer is the reference.
type trustedSource struct{}

func (trustedSource) name() string { return ReplayTrusted }
func (trustedSource) need() int    { return 1 }

func (trustedSource) eligible(checked replayCand, _ []replayCand, cand replayCand) bool {
	return cand.trusted && cand.n != checked.n
}

func (trustedSource) judge(ops []replayOpinion, margin, _ float64) []replayJudged {
	if len(ops) != 2 {
		return nil
	}
	pr, ok := replayCompare(ops[1], ops[0], margin)
	if !ok {
		return nil
	}
	return []replayJudged{{idx: 0, ref: 1, pr: pr}}
}

// quorumSource: k untrusted nodes of other operators and networks; the majority decides.
type quorumSource struct{ k int }

func (q quorumSource) name() string { return ReplayQuorum }
func (q quorumSource) need() int    { return q.k }

func (q quorumSource) eligible(checked replayCand, chosen []replayCand, cand replayCand) bool {
	if cand.trusted || cand.n == checked.n {
		return false
	}
	for _, o := range append([]replayCand{checked}, chosen...) {
		if o.owner == cand.owner || (o.user != "" && o.user == cand.user) || (o.net != "" && o.net == cand.net) {
			return false
		}
	}
	return true
}

func (q quorumSource) judge(ops []replayOpinion, margin, maxKL float64) []replayJudged {
	n := len(ops)
	if n < 3 {
		return nil
	}
	type pair struct {
		pr        modelcheck.PromptResult
		agree, ok bool
	}
	cmp := make([][]pair, n)
	for i := range cmp {
		cmp[i] = make([]pair, n)
	}
	// Each pair once, with the later as the run: the served answer (index 0, maybe sampled) is
	// always the run against a replay. Two replays are both greedy, and the KL and the margin are
	// directional: such a pair agrees only both ways, so the verdict does not depend on the order the
	// references were drawn in.
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			ref, run := ops[j], ops[i]
			pr, ok := replayCompare(ref, run, margin)
			p := pair{pr: pr, ok: ok, agree: ok && replayAgrees(pr, maxKL)}
			if i > 0 && p.agree {
				back, ok2 := replayCompare(run, ref, margin)
				p.ok, p.agree = ok2, ok2 && replayAgrees(back, maxKL)
			}
			cmp[i][j], cmp[j][i] = p, p
		}
	}
	// The largest set of opinions that all agree with each other decides, if it is a strict majority:
	// its members pass, and an opinion that disagrees with every member is flagged. Otherwise (no
	// majority, or one that agrees with some members only) there is no verdict. n is small (k+1).
	best := 0
	for set := 1; set < 1<<n; set++ {
		if bits.OnesCount(uint(set)) <= bits.OnesCount(uint(best)) {
			continue
		}
		clique := true
		for i := 0; i < n && clique; i++ {
			for j := i + 1; j < n && clique; j++ {
				if set&(1<<i) != 0 && set&(1<<j) != 0 && !(cmp[i][j].ok && cmp[i][j].agree) {
					clique = false
				}
			}
		}
		if clique {
			best = set
		}
	}
	if 2*bits.OnesCount(uint(best)) <= n {
		return nil
	}
	var out []replayJudged
	for x := 0; x < n; x++ {
		in := best&(1<<x) != 0
		first, against := -1, 0
		for o := 0; o < n; o++ {
			if o == x || best&(1<<o) == 0 {
				continue
			}
			if first < 0 {
				first = o
			}
			if c := cmp[x][o]; c.ok && !c.agree {
				against++
			}
		}
		if first < 0 || (!in && against < bits.OnesCount(uint(best))) {
			continue
		}
		out = append(out, replayJudged{idx: x, ref: first, pr: cmp[x][first].pr})
	}
	return out
}

// replayAgrees: a comparison within the limits for one replay (no confident flip, mean KL at most maxKL).
func replayAgrees(pr modelcheck.PromptResult, maxKL float64) bool {
	return !pr.Flip && (pr.Aligned == 0 || pr.KLSum/float64(pr.Aligned) <= maxKL)
}

// replayCompare compares run with ref (modelcheck.ComparePair) over the positions both can speak
// for: a reference cut at replayTokens is compared over those; one that ended by itself, over its
// length plus one (going on past its end is a difference); an answer cut before the reference's end
// (its own max_tokens, or the capture's bound) only as far as it goes. ok is false when either has
// no usable positions.
func replayCompare(ref, run replayOpinion, margin float64) (modelcheck.PromptResult, bool) {
	r, a := ref.toks, run.toks
	if len(r) == 0 || len(a) == 0 || modelcheck.ValidTokens(r) != nil || modelcheck.ValidTokens(a) != nil {
		return modelcheck.PromptResult{}, false
	}
	if !ref.ended && len(a) > len(r) {
		a = a[:len(r)] // the reference was cut: nothing past it to compare
	} else if ref.ended && len(a) > len(r)+1 {
		a = a[:len(r)+1]
	}
	if !run.ended && len(r) > len(a) {
		r = r[:len(a)] // the answer was cut: nothing past it to compare
	}
	return modelcheck.ComparePair(r, a, margin, run.sampled), true
}
