// Replay checks: does a node's answer to a real science request come from the model it announces?
// (docs/modelcheck.md, "Replay checks")
//
// The model check's probes (modelcheck.go) prove that the right model was reachable when probed, not
// that it wrote the other answers. A replay check takes a science request a node really served, one
// that already asked for the top-20 probabilities as the check's cover, so the gateway has the node's
// own probabilities for the first positions of its answer, and sends the same request again to a
// reference node serving the same model (replay_source.go): greedy, max_tokens replayTokens, n_probs
// 20. The checked node gets nothing extra. Its answer is compared with the reference's up to their
// first difference (modelcheck.ComparePair: the sampled flip rule when its request sampled), and the
// comparisons go through the model check's verdict (groups of 4, a window of 25 groups), with their
// own KL limit and their own observe-only/withhold switch; withholding holds a failing node as the
// model check does (holdNode, rule replay-check).
//
// Only science (a request with a project's key): never a person's chat or API request, whose prompt
// must not go to a second machine. A qualifying request is kept in memory only, as the node got it
// (after the gateway's filters), at most replayPerNode per node and replayMaxBytes in all, for at most
// replayKeep, and never written anywhere: the results file holds request ids and numbers, no text.
//
// How often: each node has its own rate (checks_per_node_hour, default 2), raised for nodes in their
// first replayNewFor and for nodes that failed a check (replay or model check) in their window, and
// lowered for a long clean record. A pilot is a new node every work unit, so its record is its
// connector host's (ReplayHost: BOINC's host id from the bind): a host with a long clean record is not
// checked as new with every pilot, and a host one of whose pilots failed stays checked more often across
// its pilots, for replayKeepNodes; the replay of a node falls due at exponential intervals with that
// mean and takes one of its recent qualifying requests at random. A replay takes only a free slot of
// a reference node that no waiting request could use (reserveCheckSlot), yields to any request that
// then waits for it, and is dropped when no reference node of the model is free within replayKeep.
//
// A replay to a volunteer's node (the quorum source) is paid as an ordinary answer is: replayRun meters it
// with the relay's own path (meterRecord: the gateway's count of the prompt and the output, its cache
// decision, the rates of credit.go), runs the answer checks on it (checkAnswer) and grants it
// (grantCredit: a pilot's record, with its caps, or the ledger), against no one's budget. Its usage
// record names the request it replayed (replay_of). The checked node's credit is unchanged by it.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/count"
	"github.com/aisathome/aisathome/gateway/internal/guard"
	"github.com/aisathome/aisathome/node/modelcheck"
	"github.com/aisathome/aisathome/protocol"
)

// ReplayConfig turns on the replay checks (model_check.replay).
type ReplayConfig struct {
	Enabled bool `json:"enabled"`
	// Source is where the reference answer comes from: "quorum" (the default: other volunteers' nodes,
	// paid credit for each replay as for an answer) or "trusted" (nodes the operator configured).
	Source string `json:"source,omitempty"`
	// Models sets the source per model name nodes announce (a tier's model): {"qwen3.8-27b-q3":
	// {"source": "trusted"}}. A model without an entry uses Source.
	Models map[string]ReplayModel `json:"models,omitempty"`
	// TrustedNodes and TrustedAccounts are the nodes a "trusted" reference may come from: node ids,
	// and accounts all of whose nodes are trusted (never their pilots). The operator's own machines
	// only: never a volunteer's. A trusted node is never replay-checked itself.
	TrustedNodes    []string `json:"trusted_nodes,omitempty"`
	TrustedAccounts []string `json:"trusted_accounts,omitempty"`
	// PerNodeHour is the mean number of replays per node and hour before the risk weights (new nodes
	// and nodes that failed a check more, long clean records less). Default 2.
	PerNodeHour float64 `json:"checks_per_node_hour,omitempty"`
	// CoverShare is the share of science requests to nodes that passed a model check that ask for the
	// top-20 probabilities (so that they can be replayed). Absent: the model check's cover_share. Only
	// science requests: a person's requests keep the model check's cover_share.
	CoverShare *float64 `json:"cover_share,omitempty"`
	// MaxContextTokens: a request with a longer prompt is not kept (the reference would spend its
	// prefill on it). Default 32768.
	MaxContextTokens int `json:"max_context_tokens,omitempty"`
	// MaxCheckKL is the limit of a group's KL statistic. Absent: the model check's (0.0085), until it is
	// recalibrated on real traffic.
	MaxCheckKL *float64 `json:"max_check_kl,omitempty"`
	// QuorumK: the replays a "quorum" source asks for (default 2).
	QuorumK int `json:"quorum_k,omitempty"`
	// Withhold makes a node whose replay result is fail held, as the model check's withhold does. Off
	// by default, and without effect until the replay checks have observed for 3 days.
	Withhold bool `json:"withhold"`

	// For tests: the scheduler's tick, and the mean time between a node's replays (instead of the
	// rate and its weights).
	Tick time.Duration `json:"-"`
	Mean time.Duration `json:"-"`
}

// ReplayModel is one model's replay settings.
type ReplayModel struct {
	Source string `json:"source"`
}

const (
	// replayTokens: the reference answers this many tokens (its max_tokens); the served answer's
	// first replayTokens+1 positions are kept.
	replayTokens = 32
	// replayPerNode: the recent qualifying requests kept per node.
	replayPerNode = 4
	// replayMaxBytes bounds the requests kept, over all nodes.
	replayMaxBytes = 64 << 20
	// replayKeep: a kept request not replayed this long after its answer is dropped.
	replayKeep = 10 * time.Minute
	// replayDeadline bounds one replay on a reference node.
	replayDeadline = 2 * time.Minute
	// replayRecent: the latest single replays kept per node (for the operator).
	replayRecent = 20
	// replayNewFor: a node seen first less than this long ago is replayed more often.
	replayNewFor = 6 * time.Hour
	// replayCleanAfter: a node with this many compared replays and nothing failing in its window is
	// replayed less often.
	replayCleanAfter = 100
	// replayKeepNodes: a node not seen this long is dropped from the results.
	replayKeepNodes      = 30 * 24 * time.Hour
	defaultReplayRate    = 2.0
	maxReplayRate        = 60.0
	defaultReplayMaxCtx  = 32768
	defaultReplayTick    = 2 * time.Second
	replayRuleOfThumbBPT = 3 // bytes per token, to estimate a prompt the gateway did not count
	// ReplayCheckFile is the replay checks' result file in state_dir.
	ReplayCheckFile = "replay-check.json"
	// ruleReplayCheck is the hold rule of a node the replay checks stopped.
	ruleReplayCheck = "replay-check"
)

// replayKLEdges are the upper edges of the per-replay KL histogram (a last bucket above them).
var replayKLEdges = []float64{0.001, 0.002, 0.005, 0.0085, 0.02, 0.05, 0.2}

// ReplayOne is one replay compared: the served answer against a reference.
type ReplayOne struct {
	At        time.Time `json:"at"`
	Req       string    `json:"req"`       // the served request's id (its usage record), never its text
	Reference string    `json:"reference"` // the node whose answer it was compared with
	Positions int       `json:"positions"`
	KLSum     float64   `json:"kl_sum"`
	Diverge   int       `json:"diverge"` // the first position where the answers differ, -1 if none
	Flip      bool      `json:"flip"`
	// Mismatch: the node's probabilities did not spell the text its client got (no replay needed).
	Mismatch bool `json:"mismatch,omitempty"`
	// NoProbs: replayNoProbs of the node's answers came without the probabilities they asked for.
	NoProbs bool `json:"no_probs,omitempty"`
}

// ReplayNode is what the replay checks know about one node.
type ReplayNode struct {
	Node      string             `json:"node"`
	Operator  string             `json:"operator,omitempty"`
	Model     string             `json:"model"`
	FirstSeen time.Time          `json:"first_seen"`
	LastSeen  time.Time          `json:"last_seen"`
	Replays   int                `json:"replays"` // compared, all time
	Pass      int                `json:"pass"`    // groups passed, all time
	Fail      int                `json:"fail"`    // groups failed, all time
	Group     []ReplayOne        `json:"group,omitempty"`
	Recent    []ReplayOne        `json:"recent,omitempty"` // the latest, oldest first
	Checks    []ModelCheckResult `json:"checks"`           // judged groups, oldest first, at most mcWindow
	HeldAt    time.Time          `json:"held_at,omitzero"`
	NoProbs   int                `json:"no_probs,omitempty"` // answers without the probabilities asked for, since the last filed
}

// Status is the node's result over its window, as the model check judges its checks.
func (s *ReplayNode) Status(th modelcheck.Thresholds) (verdict string, worstKL float64, flips int) {
	return (&ModelCheckNode{Checks: s.Checks}).Status(th)
}

// ReplayHost is what the replay checks know about one connector host (a BOINC host), over all its
// pilots: a pilot's rate is weighted by its host's record, not by its own (one work unit).
type ReplayHost struct {
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	Replays   int       `json:"replays"`            // its pilots' compared replays
	LastFail  time.Time `json:"last_fail,omitzero"` // when one of its pilots' results (replay or model check) was last suspect or fail
}

// ReplayStats counts one model's replays, for the operator (what they cost, what they find).
type ReplayStats struct {
	Kept        int     `json:"kept"`         // qualifying answers kept for a replay
	Skipped     int     `json:"skipped"`      // qualifying answers not kept: prompt over max_context_tokens, or memory full
	NoProbs     int     `json:"no_probs"`     // qualifying answers without usable probabilities, or beginning with a tool call (not judged)
	Mismatched  int     `json:"mismatched"`   // answers whose probabilities do not spell the text the client got (failed replays)
	Sent        int     `json:"sent"`         // replays sent to reference nodes
	Compared    int     `json:"compared"`     // replays judged
	NoReference int     `json:"no_reference"` // kept answers dropped: no reference node of the model free in time
	Unanswered  int     `json:"unanswered"`   // replays the reference did not answer (busy, left, stalled)
	Positions   int     `json:"positions"`    // compared, over all replays
	Flips       int     `json:"flips"`
	FailedGroup int     `json:"failed_groups"`
	KL          []int   `json:"kl_histogram"` // replays by their mean KL, buckets ReplayKLEdges and above
	KLMax       float64 `json:"kl_max"`
	ReferenceMs int64   `json:"reference_ms"`     // time reference nodes spent on replays
	Credit      float64 `json:"credit,omitempty"` // credit replays earned volunteers' nodes (before a pilot's caps)
}

// ReplayKLEdges are the histogram's bucket edges (for tools).
func ReplayKLEdges() []float64 { return slices.Clone(replayKLEdges) }

// ReplayState is the result file (state_dir/replay-check.json).
type ReplayState struct {
	ObservingSince time.Time               `json:"observing_since"`
	LastSaved      time.Time               `json:"last_saved"`
	Thresholds     modelcheck.Thresholds   `json:"thresholds"`
	Withhold       bool                    `json:"withhold"`
	Source         string                  `json:"source"`
	Nodes          map[string]*ReplayNode  `json:"nodes"`
	Hosts          map[string]*ReplayHost  `json:"hosts,omitempty"` // by "<connector>/<host>"
	Models         map[string]*ReplayStats `json:"models"`
}

// ReadReplayState reads the result file the running gateway saves in stateDir.
func ReadReplayState(stateDir string) (*ReplayState, error) {
	b, err := os.ReadFile(filepath.Join(stateDir, ReplayCheckFile))
	if err != nil {
		return nil, err
	}
	var s ReplayState
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", ReplayCheckFile, err)
	}
	return &s, nil
}

// replayCapture is one qualifying request: kept from its send, with the served answer's first
// positions, until it is replayed or dropped.
type replayCapture struct {
	n         *nodeConn
	model     string
	reqID     string
	raw       []byte // the request as the node got it
	sampled   bool   // its sampling was not greedy
	maxTokens int    // its own max_tokens (0: none)
	toks      []modelcheck.Token
	broken    bool // a logprob entry that is not one
	at        time.Time
	// What the client got, to bind the positions to (bind): the answer's text and reasoning as streamed
	// (whitespace and the thinking tags left out), up to replayTextMax bytes; how many positions came
	// before its first tool call (-1: none); whether it ended at a length limit.
	text   []byte
	toolAt int
	cut    bool
	// Who asked, for a replay's usage record and credit (from): the project; the requester whose
	// conversations a node may have cached (chatReq.who); the requesting account's operator name, whose
	// own node earns nothing for serving it (chatReq.self).
	project, who, self string
	// rt is the request's route: a volunteer's node is a reference only if the request could have gone
	// to it (routeAllows: a node without an account before its admission, probation, the project's rules,
	// the emergency switch). Without one, only a trusted node is.
	rt *route
}

// from takes who asked for c's request, and where it may go, from req.
func (c *replayCapture) from(req *chatReq) {
	if c != nil && req != nil {
		c.who, c.self, c.rt = req.who, req.self, req.rt
	}
}

// replayTextMax bounds the answer text a capture keeps to bind its positions to: well past what 33
// tokens make.
const replayTextMax = 4096

// chunk takes the positions one streamed chunk of the served answer carries, up to replayTokens+1,
// and the text it streamed with them.
func (c *replayCapture) chunk(data []byte) {
	if c == nil {
		return
	}
	if bytes.Contains(data, []byte(`"finish_reason":"length"`)) {
		c.cut = true
	}
	if c.broken || (len(c.toks) > replayTokens && (len(c.text) >= replayTextMax || c.toolAt >= 0)) {
		return
	}
	var ch struct {
		Choices []struct {
			Delta struct {
				Content   string            `json:"content"`
				Reasoning string            `json:"reasoning_content"`
				ToolCalls []json.RawMessage `json:"tool_calls"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if json.Unmarshal(data, &ch) != nil {
		c.broken = true
		return
	}
	if len(ch.Choices) > 0 {
		d := ch.Choices[0].Delta
		if len(d.ToolCalls) > 0 && c.toolAt < 0 {
			c.toolAt = len(c.toks)
		}
		if c.toolAt < 0 && len(c.text) < replayTextMax {
			c.text = append(c.text, replayNorm([]byte(d.Reasoning+d.Content))...)
		}
	}
	if len(c.toks) > replayTokens || c.toolAt >= 0 {
		return
	}
	t, err := modelcheck.ChunkTokens(data, len(c.toks))
	if err != nil {
		c.broken = true
		return
	}
	c.toks = append(c.toks, t...)
}

// replayNorm is text as a capture compares it: without ASCII white space and the thinking tags, which
// an engine may stream differently from its tokens (a reasoning parser trims and drops them).
func replayNorm(b []byte) []byte {
	b = bytes.ReplaceAll(bytes.ReplaceAll(b, []byte("</think>"), nil), []byte("<think>"), nil)
	out := make([]byte, 0, len(b))
	for _, x := range b { // bytes, not runes: a token may hold part of a character
		if x != ' ' && x != '\t' && x != '\n' && x != '\r' {
			out = append(out, x)
		}
	}
	return out
}

// Outcomes of bind.
const (
	bindOK       = iota // the positions spell what the client got: toks kept (trimmed to those)
	bindMismatch        // they do not: the probabilities are not those of the answer the client got
	bindNone            // nothing to compare (the answer begins with a tool call)
)

// bind checks that the captured positions are the answer the client got: their tokens' bytes, joined in
// order (a character may span tokens), spell its streamed text, and account for all of it up to where
// the comparison stops. A node that sent the probabilities of one answer and the text of another, or of
// the first few tokens and then other text, fails here, without a replay.
//   - Once replayTokens+1 positions came, the text past them is not compared (it is not in the window).
//   - Otherwise (the answer ended, or turned to a tool call) every byte of its text must be covered.
//   - Positions after the first tool call are not compared (the engine streams a tool call as parsed
//     arguments, not as its tokens), nor up to replayHeldBack just before it that the engine's parser
//     held back.
func (c *replayCapture) bind() int {
	toks := c.toks
	window := c.toolAt < 0 && len(toks) > replayTokens // the positions filled the window
	if c.toolAt >= 0 && c.toolAt < len(toks) {
		toks = toks[:c.toolAt]
	}
	var raw, spelled []byte
	good := 0
	for i, t := range toks {
		b, err := hex.DecodeString(t.Key)
		if err != nil {
			return bindMismatch
		}
		raw = append(raw, b...)
		n := replayNorm(raw)
		if bytes.HasPrefix(c.text, n) {
			good, spelled = i+1, n
			continue
		}
		if bytes.HasPrefix(n, c.text) && ((c.toolAt >= 0 && len(toks)-i <= replayHeldBack) || len(c.text) >= replayTextMax) {
			break // held back before a tool call, or past the kept text
		}
		return bindMismatch
	}
	if !window && len(c.text) < replayTextMax && !bytes.Equal(spelled, c.text) {
		return bindMismatch // text the positions do not account for
	}
	if good == 0 {
		return bindNone
	}
	c.toks = toks[:good]
	return bindOK
}

// replayHeldBack: positions just before a tool call whose text the engine may never stream (the start
// of its markup).
const replayHeldBack = 4

// size is what a kept capture holds in memory, roughly: its request and its positions.
func (c *replayCapture) size() int {
	n := len(c.raw) + len(c.text) + len(c.project) + len(c.who) + len(c.self) + 64
	if c.rt != nil {
		n += 512 + 8*len(c.rt.conv) // the route, with its prompt's block hashes
	}
	for _, t := range c.toks {
		n += len(t.Key) + 48
		for _, a := range t.Top {
			n += len(a.Key) + 24
		}
	}
	return n
}

// replayChecker runs the replay checks. Its own lock; never taken with mc.mu or g.mu held, and never
// held while taking them.
type replayChecker struct {
	cfg      ReplayConfig
	th       modelcheck.Thresholds
	def      replaySource
	byModel  map[string]replaySource
	trustedN map[string]bool
	trustedA map[string]bool
	cover    float64
	rate     float64
	maxCtx   int
	path     string
	log      *slog.Logger
	now      func() time.Time

	mu      sync.Mutex // never taken under g.mu (g.mu may be taken inside it)
	st      ReplayState
	kept    map[string][]*replayCapture // node id: its recent qualifying requests, oldest first
	bytes   int                         // of kept
	due     map[string]time.Time        // node id: when its next replay falls due
	hostOf  map[string]string           // pilot id: its connector host, "<connector>/<host>" ("": not bound)
	running map[string]int              // node id: its replays in flight and holds being applied (busyLocked)
	dirty   bool
	rng     *rand.Rand
}

// newReplayChecker checks the replay settings and loads the saved results. mcCover and th are the
// model check's cover share and limits, the defaults.
func newReplayChecker(cfg ReplayConfig, th modelcheck.Thresholds, mcCover float64, stateDir string, log *slog.Logger, now func() time.Time) (*replayChecker, error) {
	rp := &replayChecker{cfg: cfg, th: th, byModel: map[string]replaySource{}, trustedN: map[string]bool{}, trustedA: map[string]bool{},
		cover: mcCover, rate: defaultReplayRate, maxCtx: defaultReplayMaxCtx, log: log, now: now,
		kept: map[string][]*replayCapture{}, due: map[string]time.Time{}, running: map[string]int{}, hostOf: map[string]string{},
		rng: rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))}
	source := func(name string) (replaySource, error) {
		if name == "" {
			name = ReplayQuorum
		}
		s := newReplaySource(name, cfg.QuorumK)
		if s == nil {
			return nil, fmt.Errorf("model_check.replay: source %q: quorum or trusted", name)
		}
		return s, nil
	}
	var err error
	if rp.def, err = source(cfg.Source); err != nil {
		return nil, err
	}
	for model, m := range cfg.Models {
		if model == "" {
			return nil, errors.New("model_check.replay.models: a model name is empty")
		}
		if rp.byModel[model], err = source(m.Source); err != nil {
			return nil, fmt.Errorf("%w (model %s)", err, model)
		}
	}
	for _, id := range cfg.TrustedNodes {
		if validPilotID(id) || strings.HasPrefix(id, "a-") || id == "" {
			return nil, fmt.Errorf("model_check.replay.trusted_nodes: %q: a pilot or a node without an account is never trusted", id)
		}
		rp.trustedN[id] = true
	}
	for _, a := range cfg.TrustedAccounts {
		if a == "" || strings.HasPrefix(a, "cx:") || strings.HasPrefix(a, "ax:") {
			return nil, fmt.Errorf("model_check.replay.trusted_accounts: %q: an operator's own account (never an unclaimed or anonymous one)", a)
		}
		rp.trustedA[a] = true
	}
	if rp.def.name() == ReplayTrusted && len(rp.trustedN)+len(rp.trustedA) == 0 {
		return nil, errors.New("model_check.replay: the trusted source needs trusted_nodes or trusted_accounts")
	}
	for model, s := range rp.byModel {
		if s.name() == ReplayTrusted && len(rp.trustedN)+len(rp.trustedA) == 0 {
			return nil, fmt.Errorf("model_check.replay.models: %s: the trusted source needs trusted_nodes or trusted_accounts", model)
		}
	}
	if cfg.QuorumK < 0 || cfg.QuorumK == 1 || cfg.QuorumK > maxQuorumK {
		// One replay and the served answer make no majority (quorumSource.judge needs three opinions).
		return nil, fmt.Errorf("model_check.replay.quorum_k %d: 2 to %d (0: %d)", cfg.QuorumK, maxQuorumK, defaultQuorumK)
	}
	if cfg.PerNodeHour != 0 {
		if cfg.PerNodeHour < 0 || cfg.PerNodeHour > maxReplayRate || math.IsNaN(cfg.PerNodeHour) {
			return nil, fmt.Errorf("model_check.replay.checks_per_node_hour %v: above 0, at most %v", cfg.PerNodeHour, maxReplayRate)
		}
		rp.rate = cfg.PerNodeHour
	}
	if cfg.CoverShare != nil {
		if *cfg.CoverShare < 0 || *cfg.CoverShare > 1 || math.IsNaN(*cfg.CoverShare) {
			return nil, fmt.Errorf("model_check.replay.cover_share %v: want 0 to 1", *cfg.CoverShare)
		}
		rp.cover = *cfg.CoverShare
	}
	if cfg.MaxContextTokens != 0 {
		if cfg.MaxContextTokens < 0 {
			return nil, errors.New("model_check.replay.max_context_tokens: positive")
		}
		rp.maxCtx = cfg.MaxContextTokens
	}
	if cfg.MaxCheckKL != nil {
		if *cfg.MaxCheckKL <= 0 || math.IsNaN(*cfg.MaxCheckKL) || math.IsInf(*cfg.MaxCheckKL, 0) {
			return nil, fmt.Errorf("model_check.replay.max_check_kl %v: above 0", *cfg.MaxCheckKL)
		}
		rp.th.MaxCheckKL = *cfg.MaxCheckKL
	}
	rp.st = ReplayState{Nodes: map[string]*ReplayNode{}, Hosts: map[string]*ReplayHost{}, Models: map[string]*ReplayStats{}}
	if stateDir != "" {
		rp.path = filepath.Join(stateDir, ReplayCheckFile)
		if s, err := ReadReplayState(stateDir); err == nil {
			rp.st = *s
			if rp.st.Nodes == nil {
				rp.st.Nodes = map[string]*ReplayNode{}
			}
			if rp.st.Models == nil {
				rp.st.Models = map[string]*ReplayStats{}
			}
			if rp.st.Hosts == nil {
				rp.st.Hosts = map[string]*ReplayHost{}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			log.Error("replay check results not read; starting afresh", "err", err)
		}
	}
	t := rp.now()
	if !rp.st.ObservingSince.IsZero() && t.Sub(rp.st.LastSaved) > mcGap {
		log.Info("replay checks: off since their last save; observing starts again", "last_saved", rp.st.LastSaved)
		rp.st.ObservingSince = time.Time{}
	}
	if rp.st.ObservingSince.IsZero() {
		rp.st.ObservingSince = t.UTC()
	}
	if rp.st.Thresholds != rp.th {
		// The limits changed (max_check_kl recalibrated): the window's groups are judged again by them,
		// so that a failure under the old limit does not hold a node now.
		for _, s := range rp.st.Nodes {
			for i := range s.Checks {
				s.Checks[i] = rejudge(s.Checks[i], rp.th)
			}
		}
	}
	rp.st.Thresholds, rp.st.Withhold, rp.st.Source = rp.th, cfg.Withhold, rp.def.name()
	rp.dirty = true
	return rp, nil
}

// sourceFor is the source of model's replays.
func (rp *replayChecker) sourceFor(model string) replaySource {
	if s := rp.byModel[model]; s != nil {
		return s
	}
	return rp.def
}

// nodeTrust is what decides whether a node may be trusted, as of now (nodeTrustNow).
type nodeTrust struct {
	bound       bool // its id is its token's: never an id a node only claims
	unconfirmed bool // a linked node its account has not confirmed as its own
}

// trusted reports whether n may give a trusted reference (and is never checked): configured, its id
// bound to its token (an account node's, or a config token's node_id in the current config), a node its
// account has confirmed as its own, and never a pilot or a node without an account.
func (rp *replayChecker) trusted(n *nodeConn, t nodeTrust) bool {
	if rp == nil || n.pilot != "" || n.anon || !t.bound || t.unconfirmed {
		return false
	}
	return rp.trustedN[n.id] || (n.account != "" && rp.trustedA[n.account])
}

// withholdingLocked reports whether a failing node is held now. Caller holds rp.mu.
func (rp *replayChecker) withholdingLocked() bool {
	return rp.cfg.Withhold && !rp.now().Before(rp.st.ObservingSince.Add(mcObserveFirst))
}

func (rp *replayChecker) withholding() bool {
	rp.mu.Lock()
	defer rp.mu.Unlock()
	return rp.withholdingLocked()
}

func (rp *replayChecker) statsLocked(model string) *ReplayStats {
	s := rp.st.Models[model]
	if s == nil {
		s = &ReplayStats{}
		rp.st.Models[model] = s
	}
	if len(s.KL) != len(replayKLEdges)+1 {
		s.KL = make([]int, len(replayKLEdges)+1)
	}
	return s
}

func (rp *replayChecker) nodeLocked(n *nodeConn, model string, now time.Time) *ReplayNode {
	s := rp.st.Nodes[n.id]
	if s == nil {
		s = &ReplayNode{Node: n.id, FirstSeen: now.UTC()}
		rp.st.Nodes[n.id] = s
	}
	s.Operator, s.Model, s.LastSeen = n.operator, model, now.UTC()
	return s
}

// coverFor is what a science request to n adds to ask for the top-20 probabilities so that it can be
// replayed (nil: nothing): a share (CoverShare) of the science requests to nodes that have passed a
// model check (passed), so their engine is known to answer with probabilities. Never to a trusted node,
// which is never checked.
func (rp *replayChecker) coverFor(n *nodeConn, passed bool, t nodeTrust) map[string]any {
	if rp == nil || rp.cover <= 0 || !passed || rp.trusted(n, t) {
		return nil
	}
	rp.mu.Lock()
	defer rp.mu.Unlock()
	if rp.rng.Float64() >= rp.cover {
		return nil
	}
	return map[string]any{"n_probs": modelcheck.DefaultRequest.TopLogprobs}
}

// capture starts keeping a request to n if it qualifies for a replay: science of a project, asking for
// probabilities (as cover: the client did not ask for them), to a node that is not trusted, for a model
// with a source, with a prompt of at most max_context_tokens (promptTokens; 0: estimated from its size).
// nil when it does not.
func (rp *replayChecker) capture(n *nodeConn, trust nodeTrust, model, class, project, reqID string, nb map[string]any, raw []byte, promptTokens int) *replayCapture {
	if rp == nil || class != ClassScience || project == "" || rp.trusted(n, trust) || rp.sourceFor(model) == nil {
		return nil
	}
	if (nb["n_probs"] == nil && nb["logprobs"] != true) || count.HasPrefill(nb) {
		return nil // no probabilities; or an assistant message the engine continues, streamed back first
	}
	if promptTokens <= 0 {
		promptTokens = len(raw) / replayRuleOfThumbBPT
	}
	rp.mu.Lock()
	defer rp.mu.Unlock()
	if promptTokens > rp.maxCtx || rp.bytes+len(raw) > replayMaxBytes {
		rp.statsLocked(model).Skipped++
		rp.dirty = true
		return nil
	}
	t, ok := nb["temperature"].(float64)
	c := &replayCapture{n: n, model: model, reqID: reqID, raw: raw, sampled: !ok || t > 0, maxTokens: requestMaxTokens(nb, 0), toolAt: -1, project: project}
	return c
}

// offer keeps a captured request whose answer reached its client, for a replay: at most
// replayPerNode per node (the oldest goes), within replayMaxBytes (requests and positions). Its
// positions must spell the answer the client got (bind): if they do not, that is filed as a failed
// replay at once, and offer returns the reason to hold the node, if any.
func (rp *replayChecker) offer(c *replayCapture) string {
	if rp == nil || c == nil {
		return ""
	}
	now := rp.now()
	rp.mu.Lock()
	defer rp.mu.Unlock()
	st := rp.statsLocked(c.model)
	rp.dirty = true
	if c.toolAt == 0 {
		st.NoProbs++ // the answer begins with a tool call: nothing to compare
		return ""
	}
	if c.broken || len(c.toks) == 0 || modelcheck.ValidTokens(c.toks) != nil {
		// Asked for probabilities, none usable came. An honest engine gives them whenever asked; one
		// such answer is counted, and every replayNoProbs of a node's are filed as a failed replay.
		st.NoProbs++
		s := rp.nodeLocked(c.n, c.model, now)
		if s.NoProbs++; s.NoProbs < replayNoProbs {
			return ""
		}
		s.NoProbs = 0
		return rp.holdingLocked(c.n, rp.fileLocked(c.n, c.model, ReplayOne{At: now.UTC(), Req: c.reqID, Diverge: -1, Flip: true, NoProbs: true}, now))
	}
	switch c.bind() {
	case bindNone:
		st.NoProbs++
		return ""
	case bindMismatch:
		st.Mismatched++
		return rp.holdingLocked(c.n, rp.fileLocked(c.n, c.model, ReplayOne{At: now.UTC(), Req: c.reqID, Diverge: -1, Flip: true, Mismatch: true}, now))
	}
	size := c.size()
	if rp.bytes+size > replayMaxBytes {
		st.Skipped++
		return ""
	}
	c.at = now
	l := append(slices.Clone(rp.kept[c.n.id]), c)
	rp.bytes += size
	if len(l) > replayPerNode {
		for _, old := range l[:len(l)-replayPerNode] {
			rp.bytes -= old.size()
		}
		l = slices.Clone(l[len(l)-replayPerNode:]) // nothing evicted stays reachable
	}
	rp.kept[c.n.id] = l
	st.Kept++
	rp.nodeLocked(c.n, c.model, now)
	return ""
}

// holdingLocked marks n running while a hold for why ("": none) is being applied, so that the scheduler
// does not take the record's HeldAt for a hold the operator cleared meanwhile. Caller holds rp.mu.
func (rp *replayChecker) holdingLocked(n *nodeConn, why string) string {
	if why != "" {
		rp.busyLocked(n.id)
	}
	return why
}

// busyLocked marks node id running: a replay of it in flight, or a hold of it being applied. Each
// mark ends with its own doneLocked; the two can overlap (a hold filed on an answer while a replay of
// an earlier one runs), and the end of one must not end the other. Caller holds rp.mu.
func (rp *replayChecker) busyLocked(id string) { rp.running[id]++ }

// doneLocked ends one busyLocked mark of node id. Caller holds rp.mu.
func (rp *replayChecker) doneLocked(id string) {
	if rp.running[id]--; rp.running[id] <= 0 {
		delete(rp.running, id)
	}
}

// busy reports whether node id has a replay in flight or a hold being applied. Caller holds rp.mu.
func (rp *replayChecker) busy(id string) bool { return rp.running[id] > 0 }

// replayOffer keeps a captured request whose answer reached its client (offer) and holds its node if
// that failed it.
func replayOffer(g *Gateway, c *replayCapture) {
	if g.mc == nil || g.mc.replay == nil || c == nil {
		return
	}
	rp := g.mc.replay
	if why := rp.offer(c); why != "" {
		g.holdNode(c.n, guard.Hit{Rule: ruleReplayCheck, Why: why}, c.reqID)
		rp.mu.Lock()
		rp.doneLocked(c.n.id)
		rp.mu.Unlock()
	}
}

// replayNoProbs: this many of a node's answers without the probabilities they asked for are filed as
// one failed replay.
const replayNoProbs = 3

// meanLocked is the mean time between two replays of node s: an hour over the rate, weighted by risk
// (mcBad: the model check's result for it is suspect or fail). A pilot bound to a connector host (host,
// "" for any other node) is weighted by the host's record: new while the host is, failed while one of
// its pilots failed in the last replayKeepNodes, clean after replayCleanAfter of its pilots' replays.
// Caller holds rp.mu.
func (rp *replayChecker) meanLocked(s *ReplayNode, mcBad bool, host string, now time.Time) time.Duration {
	if rp.cfg.Mean > 0 {
		return rp.cfg.Mean
	}
	nodeBad := mcBad
	if s != nil {
		if v, _, _ := s.Status(rp.th); v == MCFail || v == MCSuspect {
			nodeBad = true
		}
	}
	isNew, bad, clean := s == nil || now.Sub(s.FirstSeen) < replayNewFor, nodeBad, s != nil && s.Replays >= replayCleanAfter
	if host != "" {
		h := rp.st.Hosts[host]
		isNew = h == nil || now.Sub(h.FirstSeen) < replayNewFor
		bad = nodeBad || (h != nil && !h.LastFail.IsZero() && now.Sub(h.LastFail) < replayKeepNodes)
		clean = h != nil && h.Replays >= replayCleanAfter
	}
	w := 1.0
	if isNew {
		w *= 3
	}
	if bad {
		w *= 3
	} else if clean {
		w /= 2
	}
	r := min(rp.rate*w, maxReplayRate)
	return time.Duration(float64(time.Hour) / r)
}

func (rp *replayChecker) expDelayLocked(mean time.Duration) time.Duration {
	d := time.Duration(rp.rng.ExpFloat64() * float64(mean))
	return max(d, min(time.Second, mean/2))
}

// replayBody is a kept request as a replay sends it: greedy (temperature 0, no other sampler settings but
// its penalties),
// replayTokens tokens, top-20 probabilities with n_probs, streamed; everything else, the conversation,
// tools and template switches, as the node got it.
func replayBody(raw []byte, model string) ([]byte, error) {
	var b map[string]any
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, err
	}
	// The penalties stay as the request had them: they change which token wins even when greedy.
	for _, k := range []string{"temperature", "top_p", "top_k", "min_p", "typical_p", "seed", "logprobs", "top_logprobs",
		"n_probs", "max_tokens", "max_completion_tokens", "n"} {
		delete(b, k)
	}
	b["model"], b["stream"], b["stream_options"] = model, true, map[string]any{"include_usage": true}
	b["temperature"], b["max_tokens"], b["n_probs"] = 0, replayTokens, modelcheck.DefaultRequest.TopLogprobs
	return json.Marshal(b)
}

// replayTick does one round of the replay scheduler: lifts the records of holds the operator cleared,
// drops kept requests past replayKeep, and starts the replays that are due on reference nodes with a
// free slot.
func replayTick(g *Gateway) {
	rp := g.mc.replay
	now := rp.now()
	nodes := checkNodes(g)
	byID := make(map[string]checkNode, len(nodes))
	for _, c := range nodes {
		byID[c.n.id] = c
	}
	mcBad := map[string]bool{}
	g.mc.mu.Lock()
	for _, s := range g.mc.st.Nodes {
		if v, _, _ := s.Status(g.mc.th); v == MCFail || v == MCSuspect {
			mcBad[s.Node] = true
			for p := range s.Pilots { // a host's record: each of its pilots has its result
				mcBad[p] = true
			}
		}
	}
	g.mc.mu.Unlock()

	// The connector host of each connected pilot, once per pilot (its bind does not change), so that
	// its failures (the model check's too, before any replay) count for its host from the start.
	var look []*nodeConn
	rp.mu.Lock()
	for _, c := range nodes {
		if _, ok := rp.hostOf[c.n.id]; !ok && c.n.pilot != "" {
			look = append(look, c.n)
		}
	}
	rp.mu.Unlock()
	found := map[string]string{}
	for _, n := range look {
		if h, ok := pilotHost(g, n.pilot); ok {
			found[n.id] = h
		}
	}

	type job struct {
		c    *replayCapture
		src  replaySource
		cand replayCand
	}
	var jobs []job
	rp.mu.Lock()
	for id, h := range found {
		rp.hostOf[id] = h
	}
	for id, h := range rp.hostOf {
		if h == "" {
			continue
		}
		if _, live := byID[id]; !live {
			if _, kept := rp.kept[id]; !kept && !rp.busy(id) {
				delete(rp.hostOf, id) // the pilot has left: nothing more to file for it
			}
			continue
		}
		rp.noteHostLocked(h, now)
		if mcBad[id] {
			rp.st.Hosts[h].LastFail = now.UTC()
		}
	}
	for id, s := range rp.st.Nodes {
		// Whether it is held is read only now, under rp.mu: a hold is filed (HeldAt) under rp.mu, applied
		// (holdNode) off it, and only then is the node no longer busy; the snapshot above may predate
		// the hold, and a hold being applied looked cleared (its record reset, the node held all the same).
		if c, ok := byID[id]; ok && !s.HeldAt.IsZero() && !rp.busy(id) && !heldNow(g, c.n) {
			rp.log.Info("replay checks: a held node was cleared; its checks start afresh", "node", id)
			s.HeldAt, s.Checks, s.Group = time.Time{}, nil, nil
			rp.dirty = true
		}
	}
	for id, l := range rp.kept {
		var fresh []*replayCapture // a new slice: nothing dropped stays reachable
		for _, c := range l {
			if now.Sub(c.at) > replayKeep {
				rp.bytes -= c.size()
				rp.statsLocked(c.model).NoReference++
				rp.dirty = true
				continue
			}
			fresh = append(fresh, c)
		}
		if len(fresh) == 0 {
			delete(rp.kept, id)
			continue
		}
		rp.kept[id] = fresh
		s := rp.st.Nodes[id]
		next, ok := rp.due[id]
		if !ok {
			rp.due[id] = now.Add(rp.expDelayLocked(rp.meanLocked(s, mcBad[id], rp.hostOf[id], now)))
			continue
		}
		if rp.busy(id) || now.Before(next) || (s != nil && !s.HeldAt.IsZero()) {
			continue
		}
		c := fresh[rp.rng.IntN(len(fresh))]
		jobs = append(jobs, job{c: c, src: rp.sourceFor(c.model), cand: candOf(c.n, false)})
	}
	for id := range rp.due {
		if _, ok := rp.kept[id]; !ok && byID[id].n == nil {
			delete(rp.due, id) // left, nothing kept: due afresh when it is back
		}
	}
	rp.mu.Unlock()

	ownOnly := func() bool { return g.accounts != nil && g.ownOnlyNow.Load() }
	for _, j := range jobs {
		if ownOnly() {
			return // the emergency switch: no stranger's node serves science, no replay goes anywhere either
		}
		var cands []replayCand
		for _, c := range nodes {
			if c.held || c.n == j.c.n || c.n.slots(j.c.model) == 0 {
				continue // a reference serves the same model name (its tier), never across
			}
			tr := rp.trusted(c.n, c.trust)
			if !tr && (j.src.name() == ReplayTrusted || !g.routeAllows(j.c.rt, c.n)) {
				continue // a volunteer's node only if the request could have gone to it
			}
			cands = append(cands, candOf(c.n, tr))
		}
		rp.mu.Lock()
		rp.rng.Shuffle(len(cands), func(a, b int) { cands[a], cands[b] = cands[b], cands[a] })
		rp.mu.Unlock()
		var chosen []replayCand
		for _, c := range cands {
			if len(chosen) == j.src.need() {
				break
			}
			if j.src.eligible(j.cand, chosen, c) && reserveCheckSlot(g, c.n, j.c.model) {
				chosen = append(chosen, c)
			}
		}
		if len(chosen) < j.src.need() || ownOnly() { // the switch, checked again with the slots taken
			for _, c := range chosen {
				releaseCheckSlot(g, c.n)
			}
			continue // none free now: tried again next tick, until replayKeep
		}
		id := j.c.n.id
		rp.mu.Lock()
		l := rp.kept[id]
		if i := slices.Index(l, j.c); i >= 0 {
			rp.kept[id] = slices.Delete(slices.Clone(l), i, i+1)
			rp.bytes -= j.c.size()
			if len(rp.kept[id]) == 0 {
				delete(rp.kept, id)
			}
		}
		rp.busyLocked(id)
		rp.due[id] = now.Add(rp.expDelayLocked(rp.meanLocked(rp.st.Nodes[id], mcBad[id], rp.hostOf[id], now)))
		rp.statsLocked(j.c.model).Sent += len(chosen)
		rp.dirty = true
		rp.mu.Unlock()
		g.bg.Add(1)
		go func() {
			defer g.bg.Done()
			replayRun(g, rp, j.c, j.src, chosen, ownOnly)
		}()
	}
}

// noteHostLocked returns connector host h's record, made at its first sight, seen at now. Caller holds rp.mu.
func (rp *replayChecker) noteHostLocked(h string, now time.Time) *ReplayHost {
	x := rp.st.Hosts[h]
	if x == nil {
		x = &ReplayHost{FirstSeen: now.UTC()}
		rp.st.Hosts[h] = x
		rp.dirty = true
	}
	x.LastSeen = now.UTC()
	return x
}

// pilotHost is pilot's connector host as "<connector>/<host>" from its record ("" when it is not bound);
// false when the record cannot be read now (tried again later).
func pilotHost(g *Gateway, pilot string) (string, bool) {
	if g.sci == nil {
		return "", true
	}
	p, err := g.sci.pilot("", pilot)
	if errors.Is(err, errNoPilot) {
		return "", true
	}
	if err != nil {
		return "", false
	}
	if p.Host == "" {
		return "", p.State != PilotCreated
	}
	return p.Connector + "/" + p.Host, true
}

// releaseCheckSlot frees a slot reserveCheckSlot took and that no request used.
func releaseCheckSlot(g *Gateway, n *nodeConn) {
	n.mu.Lock()
	n.inflight--
	n.mu.Unlock()
	g.signal()
}

// replayRun sends c's request to the chosen reference nodes (their slots reserved), pays each
// volunteer's node for its answer as for any answer it serves, judges the answers and files them in rp
// (the gateway's replay checker); a node whose result turns to fail while withholding is held.
func replayRun(g *Gateway, rp *replayChecker, c *replayCapture, src replaySource, chosen []replayCand, ownOnly func() bool) {
	body, err := replayBody(c.raw, c.model)
	var nb map[string]any
	if err == nil {
		err = json.Unmarshal(body, &nb)
	}
	// The replay's prompt as the gateway counts any request's, rendered and counted once for the
	// volunteers' nodes it pays (the trusted source's earn nothing).
	var cp *convPrint
	if err == nil && slices.ContainsFunc(chosen, func(ch replayCand) bool { return !ch.trusted }) {
		cp = g.pcache.print(nb)
		g.countPrompt(cp)
	}
	ops := []replayOpinion{{node: c.n.id, toks: c.toks, sampled: c.sampled,
		ended: !c.cut && c.toolAt < 0 && len(c.toks) <= replayTokens && (c.maxTokens == 0 || len(c.toks) < c.maxTokens)}}
	// The references answer at once, each on the slot reserved for it: none waits idle behind another
	// while a request might want it, and the emergency switch and the request's own rules are read again
	// as each replay goes out.
	type answer struct {
		toks []modelcheck.Token
		ok   bool
		took time.Duration
		paid float64
	}
	tools := hasTools(nb)
	// ask sends the replay to ch and, for a volunteer's node, meters, checks and grants its answer as the
	// relay does an answer's (relay.meter, relay.commit), as the gateway counted it, against no budget.
	ask := func(ch replayCand) answer {
		t0 := time.Now()
		sink := &tokenSink{limit: replayTokens + 1}
		var mt *count.Meter // the replay as the node gets it, metered as any request is (volunteers' nodes)
		if !ch.trusted {
			mt = newMeter(nb, cp, g.tok)
		}
		var sent delivered // what reached the gateway, the replay's client
		relayed := 0
		run := sendCheck(g, ch.n, body, checkOpts{tools: tools, bound: 2*replayTokens + 64,
			deadline: replayDeadline, chunk: func(data []byte) {
				sink.chunk(data)
				if mt == nil {
					return
				}
				mt.Chunk(data)
				sent.Chunk(data)
				if hasText(data) {
					relayed++
					sent.chunks++
				}
			}})
		a := answer{took: time.Since(t0)}
		if mt != nil {
			u := protocol.Usage{}
			if run.usage != nil {
				u = *run.usage
			}
			u, clamped := clampUsage(u, len(body), replayTokens, relayed)
			u.DurationMs = a.took.Milliseconds()
			rec := &usageRecord{Time: time.Now().UTC(), ReqID: newID(), Node: ch.n.id, Operator: ch.n.operator, Model: c.model,
				Requested: c.model, Outcome: replayOutcome(run), Relayed: relayed, Clamped: clamped, Usage: u,
				SelfServed: c.self != "" && ch.n.operator == c.self, Tools: tools, Class: ClassScience,
				Project: c.project, ReplayOf: c.reqID}
			g.meterRecord(rec, mt, &sent, ch.n, c.who, u, replayTokens, rec.Time)
			g.checkAnswer(rec, nb, replayTokens) // in enforce mode a failed answer's credit is voided here
			g.grantCredit(ch.n, rec)
			g.use.record(*rec)
			a.paid = rec.Credit
		}
		a.toks, a.ok, _ = sink.answer(run)
		return a
	}
	answers := make([]answer, len(chosen))
	var wg sync.WaitGroup
	for i, ch := range chosen {
		if err != nil || ownOnly() || (!ch.trusted && !g.routeAllows(c.rt, ch.n)) {
			releaseCheckSlot(g, ch.n) // the body is always valid JSON (the node got it); the switch, or the node may no longer get the request
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i] = ask(ch)
		}()
	}
	wg.Wait()
	var spent time.Duration
	var paid float64
	answered := 0
	for i, a := range answers {
		spent += a.took
		paid += a.paid
		if !a.ok {
			continue
		}
		answered++
		ops = append(ops, replayOpinion{node: chosen[i].n.id, toks: a.toks, ended: len(a.toks) < replayTokens})
	}
	now := rp.now()
	var holds []holdOrder
	rp.mu.Lock()
	st := rp.statsLocked(c.model)
	st.ReferenceMs += spent.Milliseconds()
	st.Credit = math.Round((st.Credit+paid)*1e6) / 1e6
	st.Unanswered += len(chosen) - answered
	rp.doneLocked(c.n.id)
	rp.dirty = true
	if answered == len(chosen) {
		nodes := map[string]*nodeConn{c.n.id: c.n}
		trusted := map[string]bool{}
		for _, ch := range chosen {
			nodes[ch.n.id] = ch.n
			trusted[ch.n.id] = ch.trusted
		}
		for _, j := range src.judge(ops, rp.th.Margin, rp.th.MaxCheckKL) {
			n := nodes[ops[j.idx].node]
			if n == nil || trusted[n.id] {
				continue // a trusted node is never checked
			}
			if why := rp.fileLocked(n, c.model, ReplayOne{At: now.UTC(), Req: c.reqID, Reference: ops[j.ref].node,
				Positions: j.pr.Aligned, KLSum: j.pr.KLSum, Diverge: j.pr.Diverge, Flip: j.pr.Flip}, now); why != "" {
				holds = append(holds, holdOrder{n: n, why: why})
				rp.busyLocked(n.id) // until held, so the scheduler does not take the hold as cleared
			}
		}
	}
	rp.mu.Unlock()
	for _, h := range holds {
		g.holdNode(h.n, guard.Hit{Rule: ruleReplayCheck, Why: h.why}, c.reqID)
		rp.mu.Lock()
		rp.doneLocked(h.n.id)
		rp.mu.Unlock()
	}
}

// replayOutcome is a replay's outcome as a usage record has it: ok when it ended (or was cut at its
// bound, judged on what came); failed when the node ended it with an error, stalled or left; cancelled
// when the gateway stopped it (its deadline, a request that wanted the slot, a stop), which earns, as
// for a client that left, the prompt and the output that came if any did.
func replayOutcome(r checkRun) string {
	switch {
	case r.ok:
		return "ok"
	case strings.HasPrefix(r.why, mcNodeError), strings.HasPrefix(r.why, "send: "), r.why == "stalled", r.why == "node left":
		return "failed"
	}
	return "cancelled"
}

type holdOrder struct {
	n   *nodeConn
	why string
}

// fileLocked files one judged replay of n and, once its group is complete, the group's check. It
// returns the reason to hold n (withholding on and its result turned to fail), or "". Caller holds rp.mu.
func (rp *replayChecker) fileLocked(n *nodeConn, model string, one ReplayOne, now time.Time) string {
	s := rp.nodeLocked(n, model, now)
	st := rp.statsLocked(model)
	st.Compared++
	st.Positions += one.Positions
	if one.Flip {
		st.Flips++
	}
	kl := 0.0
	if one.Positions > 0 {
		kl = one.KLSum / float64(one.Positions)
	}
	b, _ := slices.BinarySearch(replayKLEdges, kl)
	st.KL[b]++
	st.KLMax = max(st.KLMax, kl)
	s.Replays++
	host := rp.hostOf[n.id]
	if host != "" {
		rp.noteHostLocked(host, now).Replays++
	}
	s.Recent = append(s.Recent, one)
	if len(s.Recent) > replayRecent {
		s.Recent = slices.Clone(s.Recent[len(s.Recent)-replayRecent:])
	}
	s.Group = append(s.Group, one)
	if len(s.Group) < rp.th.GroupSize {
		return ""
	}
	before, _, _ := s.Status(rp.th)
	c := replayGroup(s.Group, rp.th, now)
	s.Group = nil
	s.Checks = append(s.Checks, c)
	if len(s.Checks) > mcWindow {
		s.Checks = slices.Clone(s.Checks[len(s.Checks)-mcWindow:])
	}
	if c.Verdict == modelcheck.Pass {
		s.Pass++
	} else {
		s.Fail++
		st.FailedGroup++
	}
	after, worst, flips := s.Status(rp.th)
	if host != "" && (after == MCFail || after == MCSuspect) {
		rp.st.Hosts[host].LastFail = now.UTC() // the host's next pilots are checked more often too
	}
	rp.log.Info("replay check", "node", n.id, "operator", n.operator, "model", model, "check", c.Verdict,
		"kl", fmt.Sprintf("%.4f", c.KL), "flips", c.Flips, "result", after)
	if after != MCFail {
		return ""
	}
	if !rp.withholdingLocked() {
		if before != MCFail {
			rp.log.Warn("replay check: node failed (observe-only: not held)", "node", n.id, "operator", n.operator,
				"reasons", strings.Join(c.Reasons, "; "))
		}
		return ""
	}
	if !s.HeldAt.IsZero() {
		return ""
	}
	s.HeldAt = now.UTC()
	return fmt.Sprintf("failed the replay check: largest KL %.4f (limit %.4f), %d confident flips in %d checks", worst,
		rp.th.MaxCheckKL, flips, len(s.Checks))
}

// replayGroup judges a group of replays as the model check judges a group of probes: KL summed over
// the aligned positions divided by their number, against MaxCheckKL; confident flips against MaxFlips.
func replayGroup(group []ReplayOne, th modelcheck.Thresholds, now time.Time) ModelCheckResult {
	c := ModelCheckResult{At: now.UTC(), Verdict: modelcheck.Pass}
	var sum float64
	mismatched, noProbs := 0, 0
	for _, o := range group {
		c.Prompts = append(c.Prompts, o.Req)
		c.Positions += o.Positions
		sum += o.KLSum
		if o.Diverge >= 0 {
			c.Diverged++
		}
		if o.Flip {
			c.Flips++
		}
		if o.Mismatch {
			mismatched++
		}
		if o.NoProbs {
			noProbs++
		}
	}
	if c.Positions > 0 {
		c.KL = sum / float64(c.Positions)
	}
	if mismatched > 0 {
		c.Verdict = modelcheck.Fail
		c.Reasons = append(c.Reasons, fmt.Sprintf("%d of %d answers' probabilities do not spell the text the client got", mismatched, len(group)))
	}
	if noProbs > 0 {
		c.Verdict = modelcheck.Fail
		c.Reasons = append(c.Reasons, fmt.Sprintf("%d of %d replays: answers without the probabilities they asked for", noProbs, len(group)))
	}
	if c.KL > th.MaxCheckKL {
		c.Verdict = modelcheck.Fail
		c.Reasons = append(c.Reasons, fmt.Sprintf("KL divergence %.4f in a group of %d replays is above the limit %.4f", c.KL, len(group), th.MaxCheckKL))
	}
	if c.Flips > th.MaxFlips {
		c.Verdict = modelcheck.Fail
		c.Reasons = append(c.Reasons, fmt.Sprintf("%d confident flips are more than the limit %d", c.Flips, th.MaxFlips))
	}
	return c
}

// rejudge is a judged group's verdict by the limits th: its KL against MaxCheckKL, its confident flips
// against MaxFlips; a group that failed for answers whose probabilities did not spell their text stays
// failed.
func rejudge(c ModelCheckResult, th modelcheck.Thresholds) ModelCheckResult {
	var keep []string
	for _, r := range c.Reasons {
		if strings.Contains(r, "do not spell") || strings.Contains(r, "without the probabilities") {
			keep = append(keep, r)
		}
	}
	c.Verdict, c.Reasons = modelcheck.Pass, keep
	if len(keep) > 0 {
		c.Verdict = modelcheck.Fail
	}
	if c.KL > th.MaxCheckKL {
		c.Verdict = modelcheck.Fail
		c.Reasons = append(c.Reasons, fmt.Sprintf("KL divergence %.4f in a group of replays is above the limit %.4f", c.KL, th.MaxCheckKL))
	}
	if c.Flips > th.MaxFlips {
		c.Verdict = modelcheck.Fail
		c.Reasons = append(c.Reasons, fmt.Sprintf("%d confident flips are more than the limit %d", c.Flips, th.MaxFlips))
	}
	return c
}

// save writes the result file if anything changed (with the model check's, every few seconds).
func (rp *replayChecker) save() error {
	if rp == nil || rp.path == "" {
		return nil
	}
	rp.mu.Lock()
	now := rp.now()
	for id, s := range rp.st.Nodes {
		if now.Sub(s.LastSeen) > replayKeepNodes && !rp.busy(id) {
			delete(rp.st.Nodes, id)
			rp.dirty = true
		}
	}
	for h, s := range rp.st.Hosts {
		if now.Sub(s.LastSeen) > replayKeepNodes {
			delete(rp.st.Hosts, h)
			rp.dirty = true
		}
	}
	if !rp.dirty && now.Sub(rp.st.LastSaved) < time.Hour {
		rp.mu.Unlock()
		return nil
	}
	rp.st.LastSaved = now.UTC()
	b, err := json.MarshalIndent(rp.st, "", " ")
	rp.dirty = false
	rp.mu.Unlock()
	if err == nil {
		err = writeFileAtomic(rp.path, b)
	}
	if err != nil {
		rp.mu.Lock()
		rp.dirty = true
		rp.mu.Unlock()
	}
	return err
}

// snapshot is a deep copy of the results, for the operations page and tests.
func (rp *replayChecker) snapshot() ReplayState {
	rp.mu.Lock()
	defer rp.mu.Unlock()
	s := rp.st
	s.Nodes = make(map[string]*ReplayNode, len(rp.st.Nodes))
	for id, n := range rp.st.Nodes {
		c := *n
		c.Checks, c.Recent, c.Group = slices.Clone(n.Checks), slices.Clone(n.Recent), slices.Clone(n.Group)
		s.Nodes[id] = &c
	}
	s.Hosts = make(map[string]*ReplayHost, len(rp.st.Hosts))
	for h, x := range rp.st.Hosts {
		c := *x
		s.Hosts[h] = &c
	}
	s.Models = make(map[string]*ReplayStats, len(rp.st.Models))
	for m, st := range rp.st.Models {
		c := *st
		c.KL = slices.Clone(st.KL)
		s.Models[m] = &c
	}
	return s
}

// keptNow is how many requests are kept, and their bytes (tests: bounded memory).
func (rp *replayChecker) keptNow() (n, bytes int) {
	rp.mu.Lock()
	defer rp.mu.Unlock()
	for _, l := range rp.kept {
		n += len(l)
	}
	return n, rp.bytes
}
