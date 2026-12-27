// The gateway's model check: does a node or pilot compute like the model it announces?
//
// The gateway sends secret probe prompts to nodes at random times, through the same connection and
// in the same message as any request, and compares the answer's top-20 logprobs with a reference
// recorded on the maintainer's own card, by the method of `aisathome-node modelcheck` (node/modelcheck): KL
// divergence per position over groups of 4 prompts, and confident flips. The prompts and their
// reference are secret: a file pinned by SHA-256 in the gateway's config (model_check.references),
// recorded with `aisathome-node modelcheck record -prompts` on a maintainer's own card and kept with
// the gateway's secrets, never in a repository (the public prompt set is an operator's self-check,
// and a node could cache its answers).
//
// What a probe looks like to the node: a `request` like any other, with a fresh request id, streamed.
// A reference recorded in a request shape (node/modelcheck, Format2) makes it the request the shape
// was taken from (a science request, say: its tools, system prompt, sampling, max_tokens and template
// switches) with the secret prompt as its last user message, and top-20 probabilities asked for with
// llama-server's n_probs; frameWatch (modelcheck_frame.go) warns when the traffic no longer has that
// shape. A format-1 reference makes it one user message with the gateway's default max_tokens, greedy,
// top-20 logprobs and no thinking, as that reference was recorded. The answer runs to its end or to a
// random bound (mcMaxAnswer/2 to mcMaxAnswer tokens), and only its first positions are compared. A
// share of the requests of the probes' kind (cover_share) asks for the same probabilities, removed
// before the answer reaches the client (relay.go), so asking for them does not alone mark a probe
// unless that share is 1. A node agent modified to recognise probes can still route them to the real
// model by what remains (docs/modelcheck.md, "What it catches and what not"): the check catches a
// wrong model file, another model or a proxy without logprobs, not a careful cheater. The replay checks
// (replay.go) are what catch answers to real requests that the model did not write.
//
// A pilot (connector.go) that has had no request but probes for pilot_idle_seconds gets no probe until
// a request comes again: a pilot leaves after 30 minutes without a request (node/pilot), and probes
// must not keep it on a volunteer's GPU. Other nodes are probed whatever their load.
//
// Probes take only a free slot that no request waiting for this node could use, yield to a person's
// request like science does (preempt.go), earn no credit, are in no usage record, budget or statistic,
// and cost nobody anything. A pilot is the exception at its connection: when a probe is due for its
// record (its first, or one that fell due while its host had no pilot), it takes the pilot's first
// slot as the capacity probe does, and waiting requests wait for it (firstClaim). A node's result is a
// rolling window of its last mcWindow checks, shown on /account/ops and by `aisathome-gateway accounts
// model-check`. A pilot bound to a BOINC host has its host's record (mcKey): the host's later pilots
// continue its unfinished check and inherit its window, as a pilot lives one work unit. The check
// observes only, unless model_check.withhold is on and the gateway has observed for mcObserveFirst: then
// a node that fails holds like a guard hit (its pilot's credit withheld), cleared with `accounts
// node-clear`.
//
// The capacity probe (capClaim, capRun; gateway/internal/capprobe) is one request per node and model, or
// per pilot's host, agent and model, whose prompt fills the tier's context with a code to give back. It
// takes a node's first slot at its connection, before a pilot is routable, and waiting requests wait for
// it: a pilot's slot is rarely free for the ordinary probes in its short life. It observes only unless
// model_check.capacity.withhold is on as well as withhold.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/capprobe"
	"github.com/aisathome/aisathome/gateway/internal/count"
	"github.com/aisathome/aisathome/gateway/internal/guard"
	"github.com/aisathome/aisathome/gateway/internal/privacy"
	"github.com/aisathome/aisathome/node/modelcheck"
	"github.com/aisathome/aisathome/protocol"
)

// ModelCheckConfig turns the gateway's model check on (model_check in the config).
type ModelCheckConfig struct {
	Enabled bool `json:"enabled"`
	// References are the secret prompt sets with their recorded answers, per model name nodes
	// announce ("qwen3.8-27b"): files in the aisathome-modelcheck format, pinned by SHA-256. A model has
	// a format-1 reference, and may have one in a request shape (format 2) besides: the nodes its
	// project's requests reach get probes from that one, every other node from the format-1 one, so
	// that no node goes unchecked (a shaped reference without a format-1 one is refused).
	References []ModelCheckReference `json:"references"`
	// AdmitReferences are the admission sets, one per model: other prompts, recorded like References,
	// sent only to nodes without an account that are not admitted yet (anon.go), so that registering
	// never shows anyone a prompt of References. Anyone can collect these by registering, so they are
	// rotated (a new file and pin) rather than kept forever; small (16 prompts at least) and cheap to
	// record. Without one for a node's model, such a node is never admitted.
	AdmitReferences []ModelCheckReference `json:"admit_references,omitempty"`
	// IntervalSec is the mean time between two probe prompts to a node once it has a result
	// (exponential, so a node cannot predict them); 4 prompts make a check. Default 1800 (a check
	// about every 2 hours).
	IntervalSec int `json:"interval_seconds"`
	// RecheckSec is the mean time between probe prompts before a node's first check is complete
	// and while a failed check waits for its re-check. Default 300 (a first result within ~20 min).
	RecheckSec int `json:"recheck_seconds"`
	// AdmitSec is the mean time between probe prompts to a node without an account that is not admitted
	// yet (anon.go): its admission takes anonAdmitChecks checks. Default 20 (admitted within minutes; a
	// node not admitted gets nothing else to do).
	AdmitSec int `json:"admit_seconds"`
	// PilotIdleSec: a pilot (connector.go) that has had no request but probes for this long (since its
	// last one ended, or since it first connected) gets no probe prompt until a request comes again. A
	// pilot leaves after 30 minutes without a request (node/pilot) and cannot tell a probe from a
	// request, so probes alone would keep it on a volunteer's GPU with no work and no credit; with
	// this, it leaves at most this long (plus one probe's answer) later than 30 minutes after its last
	// request. Default 600 (10 min, a third of the pilot's idle exit: the pauses within a project's
	// work stay probed); at least 60. Other nodes are not affected.
	PilotIdleSec int `json:"pilot_idle_seconds"`
	// LegacyIncludeTrusted is the removed "include_trusted" (removed.go): accepted and ignored. The
	// check is for every node.
	LegacyIncludeTrusted bool `json:"include_trusted,omitempty"`
	// Withhold makes a failing node held (no requests; its pilot's credit withheld) instead of
	// only recorded. Off by default, and without effect until the gateway has observed for
	// mcObserveFirst (3 days): the limits must first hold on our own honest nodes.
	Withhold bool `json:"withhold"`
	// CoverShare is the share of people's requests without tools to checked nodes that also ask
	// for the probes' logprobs (removed before the client sees them). Absent: 0.2; 0 turns it off.
	CoverShare *float64 `json:"cover_share,omitempty"`
	// NoAnswerFail: a record with no passed check among its last mcWindow attempts (its checks, and the
	// probe prompts the node left unanswered by its own doing: mcNodeCaused) and at least this many such
	// no-answers among them is fail (ModelCheckNode.Result), held like any other fail. A node that
	// recognises probes and stalls or leaves on each would otherwise stay "unknown" for ever. Default 3;
	// 1 to mcWindow.
	NoAnswerFail int `json:"no_answer_fail"`
	// Replay turns on the replay checks of science answers (replay.go).
	Replay *ReplayConfig `json:"replay,omitempty"`
	// Capacity turns on the capacity probe (gateway/internal/capprobe): once per node, or per pilot's
	// host and agent, and model, a prompt that fills the tier's context with a code to give back.
	Capacity *capprobe.Config `json:"capacity,omitempty"`

	// For tests: the scheduler's tick, the intervals, and the clock.
	Tick      time.Duration    `json:"-"`
	Interval  time.Duration    `json:"-"`
	Recheck   time.Duration    `json:"-"`
	Admit     time.Duration    `json:"-"`
	PilotIdle time.Duration    `json:"-"`
	Now       func() time.Time `json:"-"`
}

// ModelCheckReference is one secret reference: the model name it checks, its file and pin.
type ModelCheckReference struct {
	Model  string `json:"model"`
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	// Project is the science project whose request a reference in a request shape (format 2) was
	// taken from. Required for such a reference: its probes go only to nodes that project's requests
	// may reach (route.allows for the project, with or without tools as the shape has), since a probe
	// carries the project's system prompt and tools.
	Project string `json:"project,omitempty"`
}

const (
	// mcWindow is how many of a node's latest checks its result is judged on: 25 checks of 4
	// prompts are the 100 prompts the published flip limit is for.
	mcWindow = 25
	// mcObserveFirst: withholding starts only after the check has observed this long.
	mcObserveFirst = ModelCheckObserveFirst
	// mcMaxAnswer bounds a probe's answer: each probe draws its bound from mcMaxAnswer/2 to
	// mcMaxAnswer tokens, and an answer that goes on past it is stopped and judged on its first
	// positions (a greedy answer without thinking ends after a few hundred tokens; one that thinks,
	// as science does, goes on for thousands).
	mcMaxAnswer = 4096
	// mcKeepNodes: a node not seen for this long is forgotten (it holds an operator name).
	mcKeepNodes = 30 * 24 * time.Hour
	// mcPilotKeep: a pilot away this long after its last request is forgotten by pilotIdleLocked (back
	// later, its probe window counts from that connection again); a host's schedule and unfinished
	// check wait this long for its next pilot.
	mcPilotKeep = 24 * time.Hour
	// mcHostPilots bounds a host's record's list of its pilots (ModelCheckNode.Pilots).
	mcHostPilots = 64
	// mcStayDeadline bounds a probe that waiting requests wait for (firstClaim), as the capacity
	// probe's default deadline does: stopped then, it is judged on what came if that covers the
	// reference, else it has no answer.
	mcStayDeadline = 240 * time.Second
	// mcStayK and mcStayAfter: a pilot's due probe that finds no slot it may take (its slots busy, or a
	// request waiting that could use it) stays (stayClaim) once the pilot has finished a number of
	// requests drawn from 0 to mcStayK since, or once it has waited mcStayAfter. At its connection the
	// same draw decides, so its first request is a probe one time in mcStayK+1.
	mcStayK     = 4
	mcStayAfter = 30 * time.Minute
	// mcGap: a results file last saved longer ago than this was left by a check that was off.
	mcGap = 24 * time.Hour
	// ModelCheckFile is the result file in state_dir.
	ModelCheckFile = "model-check.json"
	// defaultCoverShare: see ModelCheckConfig.CoverShare.
	defaultCoverShare = 0.2
	// defaultNoAnswerFail: see ModelCheckConfig.NoAnswerFail.
	defaultNoAnswerFail = 3
)

// ModelCheckObserveFirst is how long the check observes before model_check.withhold takes effect.
const ModelCheckObserveFirst = 72 * time.Hour

// ReplaySnapshot is the replay checks' state now (false: they are off), for tests and tools.
func (g *Gateway) ReplaySnapshot() (ReplayState, bool) {
	if g.mc == nil || g.mc.replay == nil {
		return ReplayState{}, false
	}
	return g.mc.replay.snapshot(), true
}

// ModelCheckSnapshot is the check's state now (false: the check is off), for tests and tools.
func (g *Gateway) ModelCheckSnapshot() (ModelCheckState, bool) {
	if g.mc == nil {
		return ModelCheckState{}, false
	}
	return g.mc.snapshot(), true
}

// Node results (ModelCheckNode.Status).
const (
	MCPass    = "pass"    // checked, no check failed in the window
	MCSuspect = "suspect" // one check failed in the window: its re-check is due soon
	MCFail    = "fail"    // two or more failed, too many confident flips over the window, or no answers (Result)
	MCUnknown = "unknown" // no complete check yet
)

// ModelCheckResult is one check: GroupSize probe prompts compared with the reference.
type ModelCheckResult struct {
	At        time.Time `json:"at"`
	Verdict   string    `json:"verdict"` // modelcheck.Pass or modelcheck.Fail
	KL        float64   `json:"kl"`      // the group's KL statistic
	Flips     int       `json:"flips"`
	Positions int       `json:"positions"`
	Diverged  int       `json:"diverged"`
	Prompts   []string  `json:"prompts"` // the secret prompts' ids (never their text)
	Reasons   []string  `json:"reasons,omitempty"`
}

// ModelCheckNode is what the check knows about one node, or about one connector host's pilots (mcKey).
type ModelCheckNode struct {
	Node     string             `json:"node"` // the node; for a host's record, its latest pilot
	Operator string             `json:"operator,omitempty"`
	Model    string             `json:"model"`
	Pass     int                `json:"pass"`    // checks passed, all time
	Fail     int                `json:"fail"`    // checks failed, all time
	Dropped  int                `json:"dropped"` // probe prompts without an answer (node error, disconnect, stall, preempted)
	Checks   []ModelCheckResult `json:"checks"`  // the latest, oldest first, at most mcWindow
	Used     []string           `json:"used"`    // prompts this node has been sent, until the pool is used up
	LastSeen time.Time          `json:"last_seen"`
	HeldAt   time.Time          `json:"held_at,omitzero"` // when the check held it (withholding on)
	// CapacityKey is the key of its capacity probe's record (ModelCheckState.Capacity), "" without one.
	CapacityKey string `json:"capacity,omitempty"`
	// Pilots are the pilots a host's record was kept for, with when each was last seen, the latest
	// mcHostPilots: each has the record's result. Empty for a node's record.
	Pilots map[string]time.Time `json:"pilots,omitempty"`
	// NoAnswers are its latest probe prompts without an answer by the node's own doing (mcNodeCaused:
	// it stalled, left, or ran past the deadline), oldest first, at most mcWindow; never those the
	// gateway stopped (a request that wanted the slot). Result judges them with the checks.
	NoAnswers []ModelCheckNoAnswer `json:"no_answers,omitempty"`
}

// ModelCheckNoAnswer is one probe prompt the node left unanswered by its own doing (mcNodeCaused).
type ModelCheckNoAnswer struct {
	At  time.Time `json:"at"`
	Why string    `json:"why"` // sendCheck's reason: "stalled", "node left", ...
}

// Record is node id's record and its key in Nodes: of the node's own and the records of hosts it was a
// pilot of, the one seen last; "", nil without one.
func (st *ModelCheckState) Record(node string) (string, *ModelCheckNode) {
	key := ""
	var found *ModelCheckNode
	if s := st.Nodes[nodeKey(node)]; s != nil {
		key, found = nodeKey(node), s // a pilot's own record from before its host's: the later wins
	}
	for k, s := range st.Nodes {
		_, had := s.Pilots[node]
		if isHostKey(k) && (s.Node == node || had) && (found == nil || s.LastSeen.After(found.LastSeen)) {
			key, found = k, s
		}
	}
	return key, found
}

// mcKey is the key of n's record (ModelCheckState.Nodes) and of its check in progress: for a pilot bound
// to a connector host (BOINC's host id, from its bind), "host:<connector>/<host>", so that the host's
// later pilots continue its unfinished check and inherit its window (a pilot lives one work unit, often
// shorter than a check takes); for any other node, its id (nodeKey).
func mcKey(n *nodeConn) string {
	if n.pilot != "" && n.extHost != "" {
		return hostKeyPrefix + n.connector + "/" + n.extHost
	}
	return nodeKey(n.id)
}

// nodeKey is the record key of the node with id: the id, unless it starts as a host's key or an escaped
// id does (a node may choose any id, and must never name a host's record): then escKeyPrefix and the id.
func nodeKey(id string) string {
	if strings.HasPrefix(id, hostKeyPrefix) || strings.HasPrefix(id, escKeyPrefix) {
		return escKeyPrefix + id
	}
	return id
}

const (
	hostKeyPrefix = "host:"
	escKeyPrefix  = "node:"
)

// isHostKey reports whether a record key is a connector host's.
func isHostKey(key string) bool { return strings.HasPrefix(key, hostKeyPrefix) }

// Status is the node's result over its window: the verdict, the largest check KL and the
// confident flips in it.
func (s *ModelCheckNode) Status(th modelcheck.Thresholds) (verdict string, worstKL float64, flips int) {
	if len(s.Checks) == 0 {
		return MCUnknown, 0, 0
	}
	fails := 0
	for _, c := range s.Checks {
		worstKL = max(worstKL, c.KL)
		flips += c.Flips
		if c.Verdict == modelcheck.Fail {
			fails++
		}
	}
	switch {
	case fails >= 2 || flips > th.MaxFlips:
		return MCFail, worstKL, flips
	case fails == 1:
		return MCSuspect, worstKL, flips
	}
	return MCPass, worstKL, flips
}

// Result is the record's result as the model check judges it: Status over its checks, and fail besides
// when none of its last mcWindow attempts (its checks and its NoAnswers, by time) is a passed check and
// at least minNoAnswers of them are no-answers by the node; unanswered says that this rule, not its
// checks, makes it fail. A record with a passed check among them is never failed by it. minNoAnswers 0
// leaves the rule out (a results file from before it).
func (s *ModelCheckNode) Result(th modelcheck.Thresholds, minNoAnswers int) (verdict string, worstKL float64, flips int, unanswered bool) {
	verdict, worstKL, flips = s.Status(th)
	if verdict == MCFail || minNoAnswers <= 0 {
		return verdict, worstKL, flips, false
	}
	if passed, missed := s.attempts(); passed == 0 && missed >= minNoAnswers {
		return MCFail, worstKL, flips, true
	}
	return verdict, worstKL, flips, false
}

// UnansweredInWindow counts the no-answers by the node among its last mcWindow attempts (Result).
func (s *ModelCheckNode) UnansweredInWindow() int {
	_, missed := s.attempts()
	return missed
}

// attempts counts, over the record's last mcWindow attempts (its checks and its NoAnswers, merged by
// time; a check that comes at the same time as a no-answer counts as the later), the passed checks and
// the no-answers.
func (s *ModelCheckNode) attempts() (passed, missed int) {
	i, j := len(s.Checks)-1, len(s.NoAnswers)-1
	for k := 0; k < mcWindow && (i >= 0 || j >= 0); k++ {
		if j < 0 || (i >= 0 && !s.Checks[i].At.Before(s.NoAnswers[j].At)) {
			if s.Checks[i].Verdict == modelcheck.Pass {
				passed++
			}
			i--
		} else {
			missed++
			j--
		}
	}
	return passed, missed
}

// noAnswerWhy is why record s fails by its no-answers (Result's unanswered); it starts with
// mcNoAnswersWhy.
func noAnswerWhy(s *ModelCheckNode) string {
	return fmt.Sprintf(mcNoAnswersWhy+": %d probe prompts left unanswered by the node (stalled, left or past the deadline) and no passed check in its last %d attempts",
		s.UnansweredInWindow(), mcWindow)
}

// mcNoAnswersWhy starts the reason of a record that fails by its no-answers.
const mcNoAnswersWhy = "no answers"

// ModelCheckState is the result file (state_dir/model-check.json).
type ModelCheckState struct {
	ObservingSince time.Time                  `json:"observing_since"`
	LastSaved      time.Time                  `json:"last_saved"` // a gap of more than mcGap means the check was off: observing starts again
	Thresholds     modelcheck.Thresholds      `json:"thresholds"`
	Withhold       bool                       `json:"withhold"` // the switch as configured (not whether it is in effect yet)
	NoAnswerFail   int                        `json:"no_answer_fail,omitempty"`
	Nodes          map[string]*ModelCheckNode `json:"nodes"`
	Uses           map[string]int             `json:"uses"` // prompt id: times sent, over all nodes
	// Capacity is the capacity probe's records, by key (capprobe.Key): per node and model, or per
	// pilot's connector host, agent and model. Absent while the probe is off.
	Capacity map[string]*capprobe.Record `json:"capacity,omitempty"`
}

// Result is record s's result by the thresholds the gateway saved with it (ModelCheckNode.Result):
// NoAnswerFail is model_check.no_answer_fail as configured, 0 in a file from before it.
func (st *ModelCheckState) Result(s *ModelCheckNode) (verdict string, worstKL float64, flips int, unanswered bool) {
	return s.Result(st.Thresholds, st.NoAnswerFail)
}

// ReadModelCheckState reads the result file the running gateway saves in stateDir.
func ReadModelCheckState(stateDir string) (*ModelCheckState, error) {
	b, err := os.ReadFile(filepath.Join(stateDir, ModelCheckFile))
	if err != nil {
		return nil, err
	}
	var s ModelCheckState
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", ModelCheckFile, err)
	}
	return &s, nil
}

// mcRef is a loaded reference: by prompt id, in file order.
type mcRef struct {
	ref     *modelcheck.Reference
	byID    map[string]*modelcheck.Result
	ids     []string
	admit   bool   // an admission set (AdmitReferences)
	project string // a shaped reference's project (ModelCheckReference.Project), "" for format 1
}

// admitPrefix starts the ids of the admission sets' prompts; shapedPrefix those of the sets in a
// request shape.
const (
	admitPrefix  = "admit:"
	shapedPrefix = "shape:"
)

// mcAnswer is one probe prompt's answer, waiting for the rest of its group.
type mcAnswer struct {
	id    string
	model string // the reference it answers: a group never mixes two (a node may come back with another model)
	admit bool   // an admission set's prompt: a group never mixes the admission set and the secret set
	set   *mcRef // the set it is from: a group never mixes two (a shaped and a format-1 one, say)
	toks  []modelcheck.Token
	bad   string // why the answer cannot be compared (no logprobs, an error), "" if it can
}

// modelChecker runs the check. Its state is guarded by mu.
type modelChecker struct {
	cfg    ModelCheckConfig
	th     modelcheck.Thresholds
	refs   map[string]*mcRef // the format-1 ongoing sets, by model name
	shaped map[string]*mcRef // the ongoing sets in a request shape, by model name; prompt ids carry shapedPrefix
	admits map[string]*mcRef // the admission sets, by model name; prompt ids carry admitPrefix
	cover  float64
	path   string // the result file, "" without a state_dir
	log    *slog.Logger
	frames *frameWatch    // does the traffic still have the shaped references' frames; nil without one
	replay *replayChecker // the replay checks (replay.go); nil when off

	mu      sync.Mutex // never taken under g.mu (g.mu may be taken inside it)
	st      ModelCheckState
	next    map[string]time.Time  // record key (mcKey): when its next probe prompt is due
	pending map[string][]mcAnswer // record key: answers of its check in progress
	running map[string]bool       // record key: a probe is in flight
	retry   map[string]bool       // record key: due, but the scheduler found no slot (a pilot's connection takes it)
	// pilotLast: pilot id: its last request that is no probe (or its first connection), also while
	// it is away (pilotIdleLocked); forgotten mcPilotKeep after that.
	pilotLast map[string]time.Time
	// lastSet: node id: the set its last probe came from, whose kind its cover follows (coverFor).
	lastSet map[string]*mcRef
	// capCfg is the capacity probe's config, nil when it is off; capRunning: record key: the node whose
	// capacity probe is in flight; capHolding: model-check record key (mcKey): a capacity probe's hold
	// is being applied.
	capCfg     *capprobe.Config
	capRunning map[string]string
	capHolding map[string]bool
	// stayWait: record key: a due probe of a pilot that found no slot (mcTick), or that its connection
	// did not take (firstClaim), waiting to stay (stayDue). drawStay draws its count, from 0 to mcStayK
	// (mc.rng); tests replace it.
	stayWait map[string]*mcWait
	drawStay func() int
	dirty    bool
	rng      *rand.Rand
}

// mcWait is a due probe waiting to stay on pilot node: once node has finished need requests from its
// count base (nodeConn.realDone), or since plus mcStayAfter has passed.
type mcWait struct {
	node  *nodeConn
	base  uint64
	need  int
	since time.Time
}

func (mc *modelChecker) now() time.Time {
	if mc.cfg.Now != nil {
		return mc.cfg.Now()
	}
	return time.Now()
}

// newModelChecker loads the references and the saved results.
func newModelChecker(cfg ModelCheckConfig, stateDir string, log *slog.Logger) (*modelChecker, error) {
	if len(cfg.References) == 0 {
		return nil, errors.New("model_check: enabled without references")
	}
	if cfg.IntervalSec == 0 {
		cfg.IntervalSec = 1800
	}
	if cfg.RecheckSec == 0 {
		cfg.RecheckSec = 300
	}
	if cfg.AdmitSec == 0 {
		cfg.AdmitSec = 20
	}
	if cfg.PilotIdleSec == 0 {
		cfg.PilotIdleSec = 600
	}
	if cfg.NoAnswerFail == 0 {
		cfg.NoAnswerFail = defaultNoAnswerFail
	}
	if cfg.NoAnswerFail < 1 || cfg.NoAnswerFail > mcWindow {
		return nil, fmt.Errorf("model_check: no_answer_fail %d: want 1 to %d", cfg.NoAnswerFail, mcWindow)
	}
	if cfg.IntervalSec < 60 || cfg.RecheckSec < 30 || cfg.AdmitSec < 5 || cfg.PilotIdleSec < 60 {
		return nil, fmt.Errorf("model_check: interval_seconds %d (at least 60), recheck_seconds %d (at least 30), admit_seconds %d (at least 5) and pilot_idle_seconds %d (at least 60)",
			cfg.IntervalSec, cfg.RecheckSec, cfg.AdmitSec, cfg.PilotIdleSec)
	}
	mc := &modelChecker{cfg: cfg, th: modelcheck.DefaultThresholds, refs: map[string]*mcRef{}, shaped: map[string]*mcRef{}, admits: map[string]*mcRef{},
		lastSet: map[string]*mcRef{}, capRunning: map[string]string{}, capHolding: map[string]bool{},
		cover: defaultCoverShare, log: log,
		next: map[string]time.Time{}, pending: map[string][]mcAnswer{}, running: map[string]bool{}, retry: map[string]bool{}, pilotLast: map[string]time.Time{},
		stayWait: map[string]*mcWait{}, rng: rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))}
	mc.drawStay = func() int { return mc.rng.IntN(mcStayK + 1) }
	if cfg.CoverShare != nil {
		if *cfg.CoverShare < 0 || *cfg.CoverShare > 1 {
			return nil, fmt.Errorf("model_check: cover_share %v: want 0 to 1", *cfg.CoverShare)
		}
		mc.cover = *cfg.CoverShare
	}
	for _, set := range []struct {
		refs   []ModelCheckReference
		into   map[string]*mcRef
		prefix string
	}{{cfg.References, mc.refs, ""}, {cfg.AdmitReferences, mc.admits, admitPrefix}} {
		for _, r := range set.refs {
			if r.Model == "" || r.File == "" || len(r.SHA256) != 64 {
				return nil, fmt.Errorf("model_check: a reference needs model, file and its sha256 (64 hex digits): %+v", r)
			}
			ref, err := modelcheck.LoadFile(r.File, r.SHA256)
			if err != nil {
				return nil, fmt.Errorf("model_check: %w", err)
			}
			into, prefix := set.into, set.prefix
			if ref.Request.Shape != "" && set.prefix == "" {
				into, prefix = mc.shaped, shapedPrefix
			}
			if into[r.Model] != nil {
				return nil, fmt.Errorf("model_check: two references of one kind for model %s (a model has a format-1 one, and may have one in a request shape besides)", r.Model)
			}
			// Thinking only as a request shape has it (a probe is then the shape's request; its first
			// positions are thinking).
			if (ref.Request.Thinking && ref.Request.Shape == "") || ref.Request.TopLogprobs != modelcheck.DefaultRequest.TopLogprobs {
				return nil, fmt.Errorf("model_check: %s was recorded with thinking %v and top_logprobs %d; the check sends top_logprobs %d, and thinks only in a request shape that does",
					r.File, ref.Request.Thinking, ref.Request.TopLogprobs, modelcheck.DefaultRequest.TopLogprobs)
			}
			if ref.Request.Shape != "" {
				// A shaped probe carries a project's system prompt and tools: only to the nodes the
				// project's requests reach, and only what the gateway would let a node see of them.
				switch {
				case set.prefix != "":
					return nil, fmt.Errorf("model_check: %s: an admission set has no request shape (a node not admitted yet gets nothing but probes; record it without -shape)", r.File)
				case r.Project == "":
					return nil, fmt.Errorf("model_check: %s has a request shape: name the project it was taken from (\"project\")", r.File)
				}
				if err := shapeReachesNodes(ref.Request.Shape); err != nil {
					return nil, fmt.Errorf("model_check: %s: %w", r.File, err)
				}
			} else if r.Project != "" {
				return nil, fmt.Errorf("model_check: %s: \"project\" is for a reference in a request shape", r.File)
			}
			if len(ref.Results) < 4*mc.th.GroupSize {
				return nil, fmt.Errorf("model_check: %s has %d prompts; a pool needs at least %d", r.File, len(ref.Results), 4*mc.th.GroupSize)
			}
			m := &mcRef{ref: ref, byID: map[string]*modelcheck.Result{}, admit: set.prefix != "", project: r.Project}
			for i := range ref.Results {
				// The admission and shaped sets' ids carry their prefix everywhere (records, uses,
				// groups): never mistaken for another set's.
				ref.Results[i].ID = prefix + ref.Results[i].ID
				m.byID[ref.Results[i].ID] = &ref.Results[i]
				m.ids = append(m.ids, ref.Results[i].ID)
			}
			into[r.Model] = m
		}
	}
	for model := range mc.shaped {
		if mc.refs[model] == nil {
			// Only the shaped reference's project's nodes would be probed: every other node serving
			// the model (one in probation serving chat, say) would go unchecked.
			return nil, fmt.Errorf("model_check: model %s has a reference in a request shape but no format-1 one: the nodes its project may not use would go unchecked", model)
		}
	}
	for model, a := range mc.admits {
		if r := mc.refs[model]; r != nil {
			shared := 0
			texts := map[string]bool{}
			for _, x := range r.ref.Results {
				texts[x.Text] = true
			}
			for _, x := range a.ref.Results {
				if texts[x.Text] {
					shared++
				}
			}
			if shared > 0 { // a test setup (staging's public references); never prod's secret set
				log.Warn("model check: the admission set shares prompts with the ongoing set: those are shown to nodes not admitted yet",
					"model", model, "shared", shared)
			}
		}
	}
	if c := cfg.Capacity; c != nil && c.Enabled {
		cc := *c
		if err := cc.Normalize(); err != nil {
			return nil, err
		}
		mc.capCfg = &cc
	}
	mc.frames = newFrameWatch(mc.shaped)
	mc.st = ModelCheckState{Nodes: map[string]*ModelCheckNode{}, Uses: map[string]int{}, Capacity: map[string]*capprobe.Record{}}
	if stateDir != "" {
		mc.path = filepath.Join(stateDir, ModelCheckFile)
		if s, err := ReadModelCheckState(stateDir); err == nil {
			mc.st = *s
			if mc.st.Nodes == nil {
				mc.st.Nodes = map[string]*ModelCheckNode{}
			}
			if mc.st.Uses == nil {
				mc.st.Uses = map[string]int{}
			}
			if mc.st.Capacity == nil {
				mc.st.Capacity = map[string]*capprobe.Record{}
			}
			for k, n := range mc.st.Nodes {
				// Saved before host records: a node's record under its raw id, which nodeKey escapes now
				// (one named like a host's key must not become that host's record).
				if n.Pilots == nil && k == n.Node && nodeKey(k) != k {
					delete(mc.st.Nodes, k)
					mc.st.Nodes[nodeKey(k)] = n
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			if cfg.Withhold {
				// Starting afresh would restart the days of observing, and with them no failing node
				// would be held: a broken file must not switch withholding off without a word.
				return nil, fmt.Errorf("model check results not read (%w): with model_check.withhold on, "+
					"repair the file, or delete it to observe for %v again before withholding", err, mcObserveFirst)
			}
			log.Error("model check results not read; starting afresh", "err", err)
		}
	}
	now := mc.now()
	if !mc.st.ObservingSince.IsZero() && now.Sub(mc.st.LastSaved) > mcGap {
		// The check was off (or the gateway down) for a while: the 3 days of observing before
		// withholding count from now, not from a period long past (code review, 2026-11-20).
		log.Info("model check: off since its last save; observing starts again", "last_saved", mc.st.LastSaved)
		mc.st.ObservingSince = time.Time{}
	}
	if mc.st.ObservingSince.IsZero() {
		mc.st.ObservingSince = now.UTC()
	}
	mc.st.Thresholds, mc.st.Withhold, mc.st.NoAnswerFail = mc.th, cfg.Withhold, cfg.NoAnswerFail
	mc.dirty = true
	if r := cfg.Replay; r != nil && r.Enabled && r.legacyTrusted() {
		// The removed trusted source meant replays only to the operator's own machines: never move
		// them to volunteers' nodes without the operator choosing the quorum (removed.go logs the key).
		log.Warn("model check: replay checks off: the removed trusted source is configured; set model_check.replay.source to quorum to run them")
	} else if r != nil && r.Enabled {
		var err error
		if mc.replay, err = newReplayChecker(*r, mc.th, mc.cover, stateDir, log, mc.now); err != nil {
			return nil, err
		}
	}
	return mc, nil
}

// withholding reports whether a failing node is held now: the switch is on and the check has
// observed long enough.
func (mc *modelChecker) withholding() bool {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	return mc.withholdingLocked()
}

func (mc *modelChecker) withholdingLocked() bool {
	return mc.cfg.Withhold && !mc.now().Before(mc.st.ObservingSince.Add(mcObserveFirst))
}

// save writes the result files (the replay checks' too) if anything changed.
func (mc *modelChecker) save() error {
	if mc == nil {
		return nil
	}
	return errors.Join(mc.saveChecks(), mc.replay.save())
}

func (mc *modelChecker) saveChecks() error {
	if mc.path == "" {
		return nil
	}
	mc.mu.Lock()
	now := mc.now()
	for id, s := range mc.st.Nodes { // also when nothing else changed: an old record goes
		if now.Sub(s.LastSeen) > mcKeepNodes && !mc.running[id] {
			delete(mc.st.Nodes, id)
			mc.dirty = true
		}
	}
	for key, r := range mc.st.Capacity { // a key not seen for as long is probed again when it comes back
		if now.Sub(r.LastSeen) > mcKeepNodes && mc.capRunning[key] == "" {
			delete(mc.st.Capacity, key)
			mc.dirty = true
		}
	}
	if !mc.dirty && now.Sub(mc.st.LastSaved) < time.Hour {
		mc.mu.Unlock()
		return nil
	}
	mc.st.LastSaved = now.UTC()
	b, err := json.MarshalIndent(mc.st, "", " ")
	mc.dirty = false
	mc.mu.Unlock()
	if err != nil {
		return err
	}
	if err := writeFileAtomic(mc.path, b); err != nil {
		mc.markDirty()
		return err
	}
	return nil
}

func (mc *modelChecker) markDirty() {
	mc.mu.Lock()
	mc.dirty = true
	mc.mu.Unlock()
}

// snapshot is a deep copy of the state, for the operations page.
func (mc *modelChecker) snapshot() ModelCheckState {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	s := mc.st
	s.Nodes = make(map[string]*ModelCheckNode, len(mc.st.Nodes))
	for id, n := range mc.st.Nodes {
		c := *n
		c.Checks = slices.Clone(n.Checks)
		c.NoAnswers = slices.Clone(n.NoAnswers)
		c.Pilots = maps.Clone(n.Pilots)
		c.Used = nil
		s.Nodes[id] = &c
	}
	s.Uses = nil
	s.Capacity = make(map[string]*capprobe.Record, len(mc.st.Capacity))
	for k, r := range mc.st.Capacity {
		s.Capacity[k] = r.Clone()
	}
	return s
}

// expDelay is a random delay with the given mean (exponential), at least a second (or half the
// mean, when that is shorter: tests).
func (mc *modelChecker) expDelay(mean time.Duration) time.Duration {
	d := time.Duration(mc.rng.ExpFloat64() * float64(mean))
	return max(d, min(time.Second, mean/2))
}

func (mc *modelChecker) interval() time.Duration {
	if mc.cfg.Interval > 0 {
		return mc.cfg.Interval
	}
	return time.Duration(mc.cfg.IntervalSec) * time.Second
}

func (mc *modelChecker) recheck() time.Duration {
	if mc.cfg.Recheck > 0 {
		return mc.cfg.Recheck
	}
	return time.Duration(mc.cfg.RecheckSec) * time.Second
}

func (mc *modelChecker) admit() time.Duration {
	if mc.cfg.Admit > 0 {
		return mc.cfg.Admit
	}
	return time.Duration(mc.cfg.AdmitSec) * time.Second
}

// pilotIdleFor is how long a pilot without requests is still probed (PilotIdleSec).
func (mc *modelChecker) pilotIdleFor() time.Duration {
	if mc.cfg.PilotIdle > 0 {
		return mc.cfg.PilotIdle
	}
	return time.Duration(mc.cfg.PilotIdleSec) * time.Second
}

// lastRealWork is when n last had a request that is no probe, by this connection: now while one is
// in flight, else when the last one ended (zero: none yet). Only the gateway's own record of the
// requests it relayed counts.
func (n *nodeConn) lastRealWork(now time.Time) time.Time {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.realWork > 0 {
		return now
	}
	return n.realEnd
}

// pilotIdleLocked reports whether n is a pilot that has had no request but probes for pilotIdleFor at
// now: none in flight, and the last one ended (or, without one yet, it first connected) that long
// ago or longer. real is its connection's lastRealWork. It is kept per pilot across connections
// (pilotLast), as the pilot's own idle clock runs on through a lost link: a reconnect opens no new
// window. A pilot needs no passed check to get requests (routing.go, allows), so a new pilot that
// gets none is left alone after pilotIdleFor too. Caller holds mc.mu.
func (mc *modelChecker) pilotIdleLocked(n *nodeConn, real, now time.Time) bool {
	if n.pilot == "" {
		return false
	}
	last, ok := mc.pilotLast[n.id]
	if !ok {
		last = n.since
	}
	if real.After(last) {
		last = real
	}
	mc.pilotLast[n.id] = last
	return now.Sub(last) >= mc.pilotIdleFor()
}

// anonAdmitted reports whether the record s admits a node without an account (anon.go): anonAdmitChecks
// passed checks in its window, and its result is not fail. (Before admission one failed check holds it:
// mcFileLocked.)
func anonAdmitted(s *ModelCheckNode, th modelcheck.Thresholds) bool {
	if s == nil || !s.HeldAt.IsZero() {
		return false
	}
	if v, _, _ := s.Status(th); v == MCFail {
		return false
	}
	return passed(s) >= anonAdmitChecks
}

// passed counts the passed checks in s's window.
func passed(s *ModelCheckNode) int {
	c := 0
	for _, x := range s.Checks {
		if x.Verdict == modelcheck.Pass {
			c++
		}
	}
	return c
}

// admitted reports whether the check admits the node without an account n now: for the model it announces
// now (one only, nodeconn.go), and only if that is the model its checks were of. A node that comes back with
// another model, or with one that has no reference, is not admitted.
func (mc *modelChecker) admitted(n *nodeConn) bool {
	model := mc.checkedModel(n)
	mc.mu.Lock()
	defer mc.mu.Unlock()
	s := mc.st.Nodes[mcKey(n)]
	return model != "" && s != nil && s.Model == model && anonAdmitted(s, mc.th)
}

// passedInWindow counts node id's passed checks in its window.
func (mc *modelChecker) passedInWindow(id string) int {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if s := mc.st.Nodes[nodeKey(id)]; s != nil {
		return passed(s)
	}
	return 0
}

// meanLocked is the mean wait before n's next probe prompt: shortest for a node without an account until
// it is admitted, short until a node has a result and while a failed check waits for its re-check, long
// otherwise.
func (mc *modelChecker) meanLocked(n *nodeConn) time.Duration {
	s := mc.st.Nodes[mcKey(n)]
	if n.anon && !anonAdmitted(s, mc.th) {
		return mc.admit()
	}
	if s == nil || len(s.Checks) == 0 || s.Checks[len(s.Checks)-1].Verdict != modelcheck.Pass {
		return mc.recheck()
	}
	return mc.interval()
}

// checkedModel is the model of n the check has a reference for, or "": for a node without an account,
// an admission set (it is admitted by one before any other check).
func (mc *modelChecker) checkedModel(n *nodeConn) string {
	refs := mc.refs
	if n.anon {
		refs = mc.admits
	}
	for _, m := range n.models {
		if refs[m.Name] != nil {
			return m.Name
		}
	}
	return ""
}

// checks reports whether the check is for node n at all: every node announcing a model with a
// reference.
func (mc *modelChecker) checks(n *nodeConn) bool {
	return mc != nil && mc.checkedModel(n) != ""
}

// coverFor is what a request to n adds to ask for the probes' probabilities (nil: nothing): a share of
// the requests of the probes' kind to nodes the check is for and that have passed a check. The kind is
// that of the ongoing set n's last probe came from (a shaped set where its project's requests go, the
// format-1 set elsewhere): a format-1 reference's probes have no tools and ask for "logprobs"; a
// shaped one's are like its shape (with tools or without) and ask with n_probs, as llama-server refuses
// "logprobs" on a streamed request with tools.
func (mc *modelChecker) coverFor(n *nodeConn, body map[string]any) map[string]any {
	if mc == nil || mc.cover <= 0 || !mc.checks(n) {
		return nil
	}
	mc.mu.Lock()
	defer mc.mu.Unlock()
	r := mc.lastSet[n.id] // the kind of probe n gets: a shaped one only where its project's requests go
	if r == nil || r.admit {
		return nil
	}
	rq := r.ref.Request
	if (rq.Shape == "" && hasTools(body)) || (rq.Shape != "" && hasTools(body) != rq.Shape.HasTools()) {
		return nil
	}
	// Only a node that has passed a check, so its engine is known to answer with logprobs: one
	// that refused them would fail a person's request (code review, 2026-11-20).
	if s := mc.st.Nodes[mcKey(n)]; s == nil || s.Pass == 0 {
		return nil
	}
	if mc.rng.Float64() >= mc.cover {
		return nil
	}
	if rq.Shape != "" {
		return map[string]any{"n_probs": rq.TopLogprobs}
	}
	return map[string]any{"logprobs": true, "top_logprobs": rq.TopLogprobs}
}

// scienceCover is what a science request to n that got no probe cover adds so that it can be replayed
// (replay.go), nil when nothing: only with the replay checks on, to a node that has passed a check.
func (mc *modelChecker) scienceCover(n *nodeConn) map[string]any {
	if mc == nil || mc.replay == nil || !mc.checks(n) {
		return nil
	}
	mc.mu.Lock()
	s := mc.st.Nodes[mcKey(n)]
	passed := s != nil && s.Pass > 0
	mc.mu.Unlock()
	return mc.replay.coverFor(n, passed)
}

// replayCapture keeps a request to n for a replay check if it qualifies (replay.go), nil otherwise.
func (mc *modelChecker) replayCapture(n *nodeConn, model string, req *chatReq, reqID string, nb map[string]any, raw []byte) *replayCapture {
	if mc == nil || mc.replay == nil || req.logprobs {
		return nil
	}
	tokens := 0
	if req.conv != nil {
		tokens = len(req.conv.ids)
	}
	return mc.replay.capture(n, model, req.class, req.project, reqID, nb, raw, tokens)
}

// noteFrame counts a request body to a node serving model, as the node gets it, for frameWatch.
func (mc *modelChecker) noteFrame(model string, body map[string]any) {
	if mc != nil {
		mc.frames.note(model, body, mc.now())
	}
}

// pickPromptLocked chooses the next prompt for record s (key): one it has not been sent, among those sent
// least often over all nodes, at random. When it has had them all, its list starts again.
func (mc *modelChecker) pickPromptLocked(key string, s *ModelCheckNode, r *mcRef) string {
	used := map[string]bool{}
	for _, id := range s.Used {
		used[id] = true
	}
	inGroup := map[string]bool{} // the check in progress never has one prompt twice, also when the list starts again
	for _, a := range mc.pending[key] {
		inGroup[a.id] = true
	}
	var free []string
	for _, id := range r.ids {
		if !used[id] {
			free = append(free, id)
		}
	}
	if len(free) == 0 {
		mc.log.Info("model check: a node has had every probe prompt; its list starts again", "node", s.Node, "prompts", len(r.ids))
		s.Used = nil
		for _, id := range r.ids {
			if !inGroup[id] {
				free = append(free, id)
			}
		}
	}
	least := math.MaxInt
	for _, id := range free {
		least = min(least, mc.st.Uses[id])
	}
	var pick []string
	for _, id := range free {
		if mc.st.Uses[id] == least {
			pick = append(pick, id)
		}
	}
	id := pick[mc.rng.IntN(len(pick))]
	s.Used = append(s.Used, id)
	mc.st.Uses[id]++
	return id
}

// nodeLocked is n's record (mcKey), made on first sight, with the model it is checked on.
func (mc *modelChecker) nodeLocked(n *nodeConn, model string, now time.Time) *ModelCheckNode {
	s := mc.touchLocked(n, now)
	if (n.anon || isHostKey(mcKey(n))) && s.Model != "" && s.Model != model {
		// A node without an account back with another model: checks of the old one admit nothing. A host
		// whose pilot serves another model (another tier): the window is that model's from now on.
		s.Checks, s.NoAnswers = nil, nil
		mc.pending[mcKey(n)] = nil
	}
	s.Model = model
	return s
}

// touchLocked is n's record (mcKey), made on first sight, seen now: for a host's record, n is its latest
// pilot. Caller holds mc.mu.
func (mc *modelChecker) touchLocked(n *nodeConn, now time.Time) *ModelCheckNode {
	key := mcKey(n)
	s := mc.st.Nodes[key]
	if s == nil {
		s = &ModelCheckNode{}
		mc.st.Nodes[key] = s
	}
	if isHostKey(key) {
		if s.Pilots == nil {
			s.Pilots = map[string]time.Time{}
		}
		if _, had := s.Pilots[n.id]; !had {
			mc.dirty = true
			if len(s.Pilots) >= mcHostPilots { // the one seen longest ago goes
				old := ""
				for p, at := range s.Pilots {
					if old == "" || at.Before(s.Pilots[old]) {
						old = p
					}
				}
				delete(s.Pilots, old)
			}
		}
		s.Pilots[n.id] = now.UTC()
	}
	s.Node, s.Operator, s.LastSeen = n.id, n.operator, now.UTC()
	return s
}

// probeRefLocked is the reference n's next probe prompt comes from, and the one to use instead where the
// first's project may not send its requests (mcReserve): for a node without an account not admitted yet
// (by its record s), the admission set, never the secret set; otherwise the ongoing (secret) set, as for
// any node: the model's set in a request shape, with its format-1 set as the fallback, or the format-1
// set alone. nil: none for its model (an admitted node without an account whose model has no ongoing
// reference gets no more probes). Caller holds mc.mu.
func (mc *modelChecker) probeRefLocked(n *nodeConn, s *ModelCheckNode, model string) (r, fallback *mcRef) {
	if n.anon && !anonAdmitted(s, mc.th) {
		return mc.admits[model], nil
	}
	if sh := mc.shaped[model]; sh != nil {
		return sh, mc.refs[model]
	}
	return mc.refs[model], nil
}

// tick starts the probes that are due, one per node at most.
func (g *Gateway) mcTick() {
	mc := g.mc
	now := mc.now()
	g.mu.Lock()
	nodes := make([]*nodeConn, 0, len(g.node))
	for _, n := range g.node {
		nodes = append(nodes, n)
	}
	g.mu.Unlock()
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].id < nodes[j].id })
	// Nodes without an account: admitted, or no longer (a hold, a failing result). Admission is read
	// under mc.mu and written under g.mu, not both at once, so a check filed in between can make this
	// write stale. That is safe as it stands: this tick (one goroutine) is the only writer of admitted
	// once the node is registered, so the next tick overwrites a stale value; and the results that
	// must stop a node at once (a failed check before admission, a failing result after it) also hold
	// it (mcFileLocked), which route.allows checks before admitted. A stale value is at most one tick late.
	for _, n := range nodes {
		if n.anon {
			g.setAdmitted(n, mc.admitted(n))
		}
	}
	live, liveKey := map[string]bool{}, map[string]bool{} // node ids, record keys
	missed := map[string]bool{}                           // record keys due that found no slot in this tick
	conns := make(map[*nodeConn]bool, len(nodes))         // the nodes connected now (stayDue)
	for _, n := range nodes {
		conns[n] = true
	}
	for _, n := range nodes {
		live[n.id] = true
		if !mc.checks(n) {
			continue
		}
		key := mcKey(n)
		liveKey[key] = true
		model := mc.checkedModel(n)
		real := n.lastRealWork(now)
		mc.mu.Lock() // never under g.mu: mc.mu is not taken inside g.mu anywhere (g.mu may be inside mc.mu)
		s := mc.nodeLocked(n, model, now)
		idle := mc.pilotIdleLocked(n, real, now) // every tick: it notes the pilot's requests
		next, ok := mc.next[key]
		if !ok {
			// First sight since it connected: its first prompt comes at a random time; a pilot's record
			// without a check yet gets its at the first free slot (firstClaim took the pilot's first
			// slot at its connection if it could): a pilot lives one work unit.
			d := mc.expDelay(mc.meanLocked(n))
			if n.pilot != "" && len(s.Checks) == 0 {
				d = 0
			}
			mc.next[key] = now.Add(d)
			mc.dirty = true
			mc.mu.Unlock()
			continue
		}
		held := func() bool { // n is held, or its host is (a host's record)
			if heldNow(g, n) {
				return true
			}
			_, h := heldHost(g, n.connector, n.extUser, n.extHost, g.pilotNow())
			return isHostKey(key) && h
		}
		if mc.heldLocked(n, key, s, held) {
			mc.mu.Unlock()
			continue
		}
		if mc.running[key] || now.Before(next) {
			mc.mu.Unlock()
			continue
		}
		if idle {
			// A pilot without work: no probe, so that it leaves by its idle rule. Its next prompt
			// comes at a new random time, drawn as if this one had come later: the waits being
			// exponential, a probe never follows the first request after an idle spell at a set delay.
			mc.next[key] = now.Add(mc.expDelay(mc.meanLocked(n)))
			mc.mu.Unlock()
			continue
		}
		first, fallback := mc.probeRefLocked(n, s, model)
		mc.mu.Unlock()
		if first == nil {
			continue
		}
		// The shaped set where its project's requests may go, else the format-1 one.
		r := g.mcReserve(n, model, first, fallback, true, false)
		stay, counting := false, false
		if done, ok := n.stayable(); ok && r == nil && g.mcReserve(n, model, first, fallback, false, true) != nil {
			stay, counting = mc.stayDue(n, key, done, conns, now)
		} else if r == nil {
			// n may not get the probe now (still registering, paused): a wait of its own (its
			// connection's draw) holds, and its first free slot must not be put off past its idle rule.
			counting = mc.waitsOn(key, n)
		}
		if counting { // its wait counts n's requests: looked at again at the next tick, not backed off
			continue
		}
		if stay {
			// A pilot that may get requests, but whose slots are busy or wanted, and whose probe has
			// waited its count: the probe takes the next slot (stayClaim), as at a connection.
			c := &mcClaim{model: model, key: key, s: s, first: first, fallback: fallback}
			g.bg.Add(1)
			go func() {
				defer g.bg.Done()
				(&nodeHandshake{g: g}).probeFirst(n, mc.stayClaim(n, c, g.stop))
			}()
			continue
		}
		if r == nil { // busy, paused, held or wanted by a request waiting for it: soon again (after the loop:
			missed[key] = true // another pilot of its host may have a free slot)
			continue
		}
		mc.mu.Lock()
		if mc.running[key] { // another pilot of its host, or a pilot's connection, started the key's probe meanwhile
			mc.mu.Unlock()
			releaseCheckSlot(g, n)
			continue
		}
		mc.lastSet[n.id] = r
		id := mc.pickPromptLocked(key, s, r)
		mc.running[key] = true
		delete(mc.retry, key)
		delete(mc.stayWait, key)
		mc.dirty = true
		mc.mu.Unlock()
		g.bg.Add(1)
		go func() {
			defer g.bg.Done()
			g.mcProbe(n, model, r, id, false)
		}()
	}
	mc.mu.Lock()
	for key := range missed {
		// A key with a wait to stay (a pilot's connection's draw, or a busy pilot's count) is not put
		// off: the wait may have begun after this tick's look at it, or belong to another pilot of the
		// host, and the probe must go at that pilot's first free slot.
		if !mc.running[key] && mc.stayWait[key] == nil {
			mc.next[key] = now.Add(30*time.Second + time.Duration(mc.rng.Int64N(int64(60*time.Second))))
			mc.retry[key] = true // still due at a pilot's connection meanwhile
		}
	}
	mc.mu.Unlock()
	// A node that left starts afresh when it is back: its next prompt at a new random time, and
	// the answers of an unfinished check dropped (they would mix two sessions' engines). A host's
	// schedule and unfinished check wait for its next pilot (mcPilotKeep at most): its pilots run on
	// one machine, and each lives one work unit.
	mc.mu.Lock()
	for key := range mc.next {
		if liveKey[key] || mc.running[key] {
			continue
		}
		if s := mc.st.Nodes[key]; isHostKey(key) && s != nil && now.Sub(s.LastSeen) <= mcPilotKeep {
			continue
		}
		delete(mc.next, key)
		delete(mc.pending, key)
		delete(mc.retry, key)
		delete(mc.stayWait, key)
	}
	for id := range mc.lastSet {
		if !live[id] {
			delete(mc.lastSet, id)
		}
	}
	for id, last := range mc.pilotLast {
		if !live[id] && now.Sub(last) > mcPilotKeep {
			delete(mc.pilotLast, id)
		}
	}
	mc.mu.Unlock()
	mc.frames.check(now, mc.log)
}

// heldLocked reports whether record s (key) of n is held: held says whether n is, or its host is (a host's
// record: the hold of one of its pilots holds the host, hostholds.go), or a hold is being applied. A
// record whose hold was cleared (`accounts node-clear`, or its host's hold ran out) starts afresh, its
// capacity probe too. Caller holds mc.mu.
func (mc *modelChecker) heldLocked(n *nodeConn, key string, s *ModelCheckNode, held func() bool) bool {
	if s.HeldAt.IsZero() {
		return false
	}
	// Whether it is held is read only now, under mc.mu: mcProbe clears running once holdNode has held
	// the node (and its host), so a hold read before mc.mu may predate it, and the hold being applied
	// looked cleared (its record reset, the node held all the same).
	if held() || mc.running[key] || mc.capHolding[key] { // held, or its hold is being applied
		return true
	}
	mc.log.Info("model check: a held node was cleared; its checks start afresh", "node", n.id, "record", key)
	s.HeldAt, s.Checks, s.NoAnswers = time.Time{}, nil, nil
	mc.pending[key] = nil
	if s.CapacityKey != "" && mc.capRunning[s.CapacityKey] == "" {
		delete(mc.st.Capacity, s.CapacityKey)
	}
	mc.dirty = true
	return false
}

// recordHeld is heldLocked's held for pilot or node n at its connection: n is held, or its host is.
func (h *nodeHandshake) recordHeld(n *nodeConn) func() bool {
	g := h.g
	return func() bool {
		if heldNow(g, n) {
			return true
		}
		_, held := heldHost(g, n.connector, n.extUser, n.extHost, g.pilotNow())
		return isHostKey(mcKey(n)) && held
	}
}

// clearHeld starts n's record afresh when its hold was cleared (heldLocked), before its capacity probe
// decides at its connection: a host's record held for an earlier pilot must not keep this one from being
// held.
func (mc *modelChecker) clearHeld(n *nodeConn, held func() bool) {
	key := mcKey(n)
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if s := mc.st.Nodes[key]; s != nil {
		mc.heldLocked(n, key, s, held)
	}
}

// firstClaim takes a pilot's first slot at its connection for a probe prompt, when one is due for its
// record: its first, or one that fell due while its host had no pilot (or that the scheduler could not
// start). It runs once the pilot is registered and before it is routable, so no request can take the
// slot first; probeFirst sends the probe once the pilot is routable (the set it comes from follows its
// routing). Waiting requests wait for it, as for the capacity probe (a person's still stops it): a
// pilot's slot is rarely free for the ordinary probes in its short life, and on a busy gateway never.
// held is heldLocked's. nil: nothing claimed.
func (mc *modelChecker) firstClaim(n *nodeConn, held func() bool) *mcClaim {
	if mc == nil || n.pilot == "" || !mc.checks(n) || held() {
		return nil
	}
	model := mc.checkedModel(n)
	key := mcKey(n)
	now := mc.now()
	real := n.lastRealWork(now)
	mc.mu.Lock()
	s := mc.nodeLocked(n, model, now)
	// Due: its scheduled time has come, or the scheduler found no slot for it; unscheduled, a host's
	// record (its first pilot since the host was last seen, or since a restart) or a record with no check
	// yet. A pilot that only reconnected keeps to its random schedule (the scheduler draws it at first
	// sight), and an idle one gets none (pilotIdleLocked).
	next, ok := mc.next[key]
	due := !now.Before(next) || mc.retry[key]
	if !ok {
		due = isHostKey(key) || len(s.Checks) == 0
	}
	if !due || mc.pilotIdleLocked(n, real, now) || mc.running[key] || mc.heldLocked(n, key, s, held) {
		mc.mu.Unlock()
		return nil
	}
	first, fallback := mc.probeRefLocked(n, s, model)
	if first == nil {
		mc.mu.Unlock()
		return nil
	}
	// Its first slot one time in mcStayK+1, so that its first request is not predictably a probe; else
	// the probe waits as a busy pilot's does (stayDue), due from now.
	if need := mc.drawStay(); need > 0 {
		mc.stayWait[key] = &mcWait{node: n, need: need, since: now} // not routable yet: it has finished none
		// Due now, also when a tick put it off while the pilot registered: it goes at its first free
		// slot once routable, the draw counting only while its slots are busy or wanted.
		if next.After(now) || !ok {
			mc.next[key] = now
			mc.dirty = true
		}
		mc.mu.Unlock()
		return nil
	}
	mc.running[key] = true // the scheduler starts no other probe of the key meanwhile
	mc.mu.Unlock()
	n.mu.Lock() // not under mc.mu
	free := !n.paused && n.inflight < n.slots(model)
	if free {
		n.inflight++ // sendCheck frees it, or probeFirst when it sends nothing
	}
	n.mu.Unlock()
	if !free { // the capacity probe has it
		mc.mu.Lock()
		mc.running[key] = false
		mc.mu.Unlock()
		return nil
	}
	return &mcClaim{model: model, key: key, s: s, first: first, fallback: fallback}
}

// stayDue reports whether the due probe of record key, which found no slot of pilot n it may take, stays
// now: n has finished the requests its wait drew (from 0 to mcStayK) since the wait began, with done its
// count now (nodeConn.realDone), or the wait began mcStayAfter ago. The wait begins here, or at n's
// connection (firstClaim). One that another pilot of the host began passes to n once that pilot is gone
// (conns: the nodes connected now), drawn afresh, or once it has waited mcStayAfter (that pilot may be
// paused), and stays then. stay: running is set for the key, which has one probe at a time (a host never
// more than one stay), and the caller claims n's next slot (stayClaim). counting: the wait counts n's
// requests and its count is not reached yet. A node that is no pilot never stays.
func (mc *modelChecker) stayDue(n *nodeConn, key string, done uint64, conns map[*nodeConn]bool, now time.Time) (stay, counting bool) {
	if n.pilot == "" {
		return false, false
	}
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if mc.running[key] {
		return false, false
	}
	w := mc.stayWait[key]
	switch {
	case w == nil || !conns[w.node]:
		w = &mcWait{node: n, base: done, need: mc.drawStay(), since: now}
		mc.stayWait[key] = w
	case w.node != n && now.Sub(w.since) < mcStayAfter: // another pilot of its host counts
		return false, false
	case w.node != n:
		w.node, w.base = n, done
	}
	if done-w.base < uint64(w.need) && now.Sub(w.since) < mcStayAfter {
		return false, true
	}
	mc.running[key] = true
	return true, false
}

// waitsOn reports whether the wait to stay of record key is pilot n's own.
func (mc *modelChecker) waitsOn(key string, n *nodeConn) bool {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	w := mc.stayWait[key]
	return w != nil && w.node == n
}

// stayClaim takes a slot of n for the probe c (stayDue) with waitSlot, waiting mcStayDeadline at most,
// or until n leaves or stop is closed. It returns c, or nil when no slot came: the key's running is
// cleared, and its probe is tried again soon (as one that found no slot in mcTick).
func (mc *modelChecker) stayClaim(n *nodeConn, c *mcClaim, stop <-chan struct{}) *mcClaim {
	if waitSlot(n, c.model, mcStayDeadline, stop) {
		return c
	}
	mc.mu.Lock()
	defer mc.mu.Unlock()
	mc.running[c.key] = false
	mc.next[c.key] = mc.now().Add(30*time.Second + time.Duration(mc.rng.Int64N(int64(60*time.Second))))
	mc.retry[c.key] = true
	return nil
}

// waitSlot takes a slot of n for a check request on model (a probe that stays, a replay that waits): a
// free one at once, also when a request waits that could use it, else the next one a request of n frees
// (endRequestLocked), waiting d at most, or until n leaves or stop is closed. One check waits on a node at
// a time: false at once when another does. The caller frees the slot (sendCheck, releaseCheckSlot).
func waitSlot(n *nodeConn, model string, d time.Duration, stop <-chan struct{}) bool {
	n.mu.Lock() // not under mc.mu or rp.mu
	got := !n.paused && n.inflight < n.slots(model)
	var want chan struct{}
	if got {
		n.inflight++
	} else if n.stayWant == nil {
		want = make(chan struct{})
		n.stayWant, n.stayModel = want, model
	}
	n.mu.Unlock()
	if want == nil {
		return got
	}
	t := time.NewTimer(d)
	select {
	case <-want:
		got = true
	case <-t.C:
	case <-n.closed:
	case <-stop:
	}
	t.Stop()
	if !got {
		n.mu.Lock()
		if n.stayWant == want {
			n.stayWant = nil
		} else { // handed over meanwhile: the slot is the caller's
			got = true
		}
		n.mu.Unlock()
	}
	return got
}

// mayCheck reports whether n may get a check request now, for a slot waitSlot takes: it is the node
// registered under its id, not held, not registering, and not a pilot past its deadline (as
// reserveCheckSlot asks, but a waiting request does not count: the slot is taken over it).
func (rs *routingState) mayCheck(n *nodeConn, now time.Time) bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.node[n.id] == n && !n.routing.held && !n.routing.registering && (n.pilot == "" || now.Before(n.deadline))
}

// slotWaitable reports whether a check may wait for n's next slot (waitSlot): n is not paused and no
// other check waits on it.
func (n *nodeConn) slotWaitable() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return !n.paused && n.stayWant == nil
}

// stayable is how many requests that are no probes n has finished (stayDue), and whether a probe may
// wait to stay on it: not while it is paused.
func (n *nodeConn) stayable() (done uint64, ok bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.realDone, !n.paused
}

// endRequestLocked counts a request of n that is no probe as finished, and frees its slot (relay.go): to
// a probe that waits to stay (stayClaim) when one does and the slot is one its model may have (as pick
// would take it: fewer in flight than the model's slots), so that no request waiting for a node takes it
// first, else for any. taken: a person's request preempted it, and the slot is that request's. Caller
// holds n.mu.
func (n *nodeConn) endRequestLocked(taken bool) {
	n.realDone++
	if taken {
		n.inflight--
		return
	}
	n.freeSlotLocked()
}

// freeSlotLocked frees a slot of n: to a check that waits for one (waitSlot) when the slot is one its
// model may have (fewer in flight than the model's slots, as pick would take it), else for any. A
// request's end (endRequestLocked) and a check's (sendCheck, releaseCheckSlot) both pass it on. Caller
// holds n.mu.
func (n *nodeConn) freeSlotLocked() {
	if n.stayWant != nil && !n.paused && n.inflight <= n.slots(n.stayModel) {
		close(n.stayWant)
		n.stayWant = nil
		return
	}
	n.inflight--
}

// mcClaim is a slot firstClaim took for a pilot's probe.
type mcClaim struct {
	model, key      string
	s               *ModelCheckNode
	first, fallback *mcRef
}

// probeFirst sends the probe c claimed, once the pilot is routable; when it may not get requests (its
// registration closed it, a hold, its deadline) or no set may go to it, it gives the slot back.
func (h *nodeHandshake) probeFirst(n *nodeConn, c *mcClaim) {
	if c == nil {
		return
	}
	g := h.g
	mc := g.mc
	r := g.mcReserve(n, c.model, c.first, c.fallback, false, true)
	g.closeMu.RLock() // Close waits for g.bg only after it set closed: no probe starts after that
	if r == nil || g.closed {
		g.closeMu.RUnlock()
		releaseCheckSlot(g, n)
		mc.mu.Lock()
		mc.running[c.key] = false
		mc.mu.Unlock()
		return
	}
	mc.mu.Lock()
	mc.lastSet[n.id] = r
	id := mc.pickPromptLocked(c.key, c.s, r)
	delete(mc.retry, c.key)
	delete(mc.stayWait, c.key)
	mc.dirty = true
	mc.mu.Unlock()
	g.bg.Add(1)
	g.closeMu.RUnlock()
	go func() {
		defer g.bg.Done()
		g.mcProbe(n, c.model, r, id, true)
	}()
}

// mcReserve takes a free slot of n for a probe, as pick does for a request, unless n may not get requests
// now or (with yield) a request waiting for a node could use n: probes never make a person (or science)
// wait, except a pilot's at its connection (firstClaim). A request n could not serve does not hold its
// probe back (a node without an account not admitted yet serves none). It returns the set the probe
// comes from: r, or fallback when r is a shaped set whose project's requests may not go to n
// (probeRouteLocked); nil when no slot was taken. claimed: the slot is taken already (firstClaim), and
// only whether n may get the probe now, and from which set, is decided.
func (g *Gateway) mcReserve(n *nodeConn, model string, r, fallback *mcRef, yield, claimed bool) *mcRef {
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.node[n.id] != n || n.routing.held || n.routing.registering || (yield && g.wantedLocked(n, now)) ||
		(n.pilot != "" && !now.Before(n.deadline)) {
		return nil
	}
	if r.project != "" {
		var own *atomic.Bool
		if g.accounts != nil {
			own = &g.ownOnlyNow
		}
		if !probeRouteLocked(n, model, r, g.projects.Load(), g.chatRulesOn(), own, now) {
			r = fallback
		}
	}
	if r == nil || claimed {
		return r
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.paused || n.inflight >= n.slots(model) {
		return nil
	}
	n.inflight++
	return r
}

// probeRouteLocked reports whether a probe of the shaped reference r may go to n: whether a request of
// r's project, with tools if the shape has them, could (route.allows, and the project's min_node_ctx for
// model). Not when the project is gone from the config. Caller holds g.mu.
func probeRouteLocked(n *nodeConn, model string, r *mcRef, projects *projectTable, rules bool, ownOnly *atomic.Bool, now time.Time) bool {
	if projects == nil || projects.byID[r.project] == nil {
		return false
	}
	p := projects.byID[r.project]
	rt := (&route{want: model, tools: r.ref.Request.Shape.HasTools(), consent: p.AgentOK, rules: rules,
		ownOnlyNow: ownOnly, exclude: map[string]bool{}}).forProject(p)
	if !rt.allows(n, now) {
		return false
	}
	for _, m := range n.models {
		if m.Name == model {
			return rt.clearsFloor(m)
		}
	}
	return false
}

// shapeReachesNodes checks that a request shape holds nothing the gateway keeps from a node: only
// fields (and message fields, and template switches) a node may see (privacy.ForNode), no
// credential the gateway would replace (privacy.Redactor), and no personal data (privacy.PIIKind),
// which reaches only the requester's own nodes. A shape taken from a client's request (`modelcheck
// shape -listen`) has not been through those; the probe is not changed to fit, as its reference was
// recorded with the shape.
func shapeReachesNodes(s modelcheck.Shape) error {
	fields, err := s.Fields()
	if err != nil {
		return err
	}
	a, _ := json.Marshal(fields)
	b, _ := json.Marshal(privacy.ForNode(fields))
	if string(a) != string(b) {
		return errors.New("the request shape has fields a node never sees (take it from a request as a node got it, or drop them)")
	}
	red := privacy.NewRedactor()
	red.RedactBody(privacy.ForNode(fields))
	if red.Active() {
		return errors.New("the request shape holds a credential, which the gateway keeps from nodes")
	}
	if kind := privacy.PIIKind(fields); kind != "" {
		return fmt.Errorf("the request shape holds personal data (%s), which reaches only its sender's own nodes", kind)
	}
	return nil
}

// mcWanted reports whether a request waiting for a node could use n.
func (g *Gateway) mcWanted(n *nodeConn) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.wantedLocked(n, time.Now())
}

// wantedLocked reports whether a request waiting for a node could use n. Caller holds rs.mu.
func (rs *routingState) wantedLocked(n *nodeConn, now time.Time) bool {
	for w := range rs.waiting {
		if w.usable(n, now, rs.thresholdLocked(w, now)) {
			return true
		}
	}
	return false
}

// mcProbe sends one probe prompt to n on the slot mcReserve took, and files the answer. stay: a request
// waiting for n does not stop it (firstClaim).
func (g *Gateway) mcProbe(n *nodeConn, model string, r *mcRef, id string, stay bool) {
	mc := g.mc
	key := mcKey(n)
	res := r.byID[id]
	mc.mu.Lock()
	bound := mcMaxAnswer/2 + mc.rng.IntN(mcMaxAnswer/2+1)
	mc.mu.Unlock()
	toks, ok, why := g.mcSend(n, model, r.ref.Request, res, bound, stay)
	now := mc.now()
	hold := ""
	mc.mu.Lock()
	if s := mc.st.Nodes[key]; s != nil { // nil: forgotten meanwhile (not seen for mcKeepNodes)
		hold = g.mcAnswerLocked(n, s, r, mcAnswer{id: id, model: model, admit: r.admit, set: r, toks: toks}, ok, why, now)
	}
	if hold == "" {
		mc.running[key] = false
	}
	mc.mu.Unlock()
	if hold != "" {
		// Outside mc.mu (holding takes other locks); the node counts as running until it is held,
		// so the scheduler does not take the hold as cleared meanwhile.
		g.holdNode(n, guard.Hit{Rule: ruleModelCheck, Why: hold}, "")
		mc.mu.Lock()
		mc.running[key] = false
		mc.mu.Unlock()
	}
}

// mcAnswerLocked files one probe answer (ok false: none came) and, once a group is complete, its
// check. It returns the reason to hold the node, or "". Caller holds mc.mu.
func (g *Gateway) mcAnswerLocked(n *nodeConn, s *ModelCheckNode, r *mcRef, a mcAnswer, ok bool, why string, now time.Time) string {
	mc := g.mc
	key := mcKey(n)
	mc.dirty = true
	mc.next[key] = now.Add(mc.expDelay(mc.meanLocked(n)))
	delete(mc.retry, key)
	switch {
	case !ok && strings.HasPrefix(why, mcNodeError):
		// The node answered with an error. An engine that refuses logprobs, or one that fails only
		// on probes, must not stay "unknown" or keep an old pass: it counts as a bad answer.
		a.toks, a.bad = nil, "answered with an error"
	case !ok: // no answer to judge: it left, stalled, or a person took the slot
		s.Dropped++
		mc.log.Info("model check: probe prompt got no answer", "node", n.id, "record", key, "why", why, "by_node", mcNodeCaused(why))
		if !mcNodeCaused(why) || a.model != s.Model { // another model's: its host's record moved on to another tier
			return ""
		}
		return mc.noAnswerLocked(n, s, why, now)
	case len(a.toks) == 0: // an honest llama-server answers a probe with text and its logprobs
		a.bad = "an answer without logprobs"
	}
	// A group is one model's: answers to another reference's prompts (the node came back with
	// another model) are dropped.
	kept := mc.pending[key][:0]
	for _, p := range mc.pending[key] {
		if p.model == a.model && p.admit == a.admit && p.set == a.set {
			kept = append(kept, p)
		}
	}
	mc.pending[key] = append(kept, a)
	if len(mc.pending[key]) < mc.th.GroupSize {
		return ""
	}
	group := mc.pending[key]
	delete(mc.pending, key)
	hold := g.mcFileLocked(n, s, mc.evaluate(r, group, now))
	mc.next[key] = now.Add(mc.expDelay(mc.meanLocked(n))) // after a failed check, the re-check comes soon
	return hold
}

// mcFileLocked adds a check to the node's record and logs it. When withholding is in effect and
// the node's result is fail (also a node that was failing before withholding began), it marks the
// node held and returns why, for the caller to hold it; otherwise "". A node without an account
// (anon.go) is held whatever the switch: on any failed check before its admission, and on a fail
// result after it. Caller holds mc.mu.
func (g *Gateway) mcFileLocked(n *nodeConn, s *ModelCheckNode, c ModelCheckResult) string {
	mc := g.mc
	before, _, _, _ := mc.result(s)
	wasAdmitted := anonAdmitted(s, mc.th)
	s.Checks = append(s.Checks, c)
	if len(s.Checks) > mcWindow {
		s.Checks = slices.Clone(s.Checks[len(s.Checks)-mcWindow:])
	}
	if c.Verdict == modelcheck.Pass {
		s.Pass++
	} else {
		s.Fail++
	}
	after, worst, flips, unanswered := mc.result(s)
	mc.log.Info("model check", "node", n.id, "operator", n.operator, "check", c.Verdict, "kl", fmt.Sprintf("%.4f", c.KL),
		"flips", c.Flips, "result", after, "worst_kl", fmt.Sprintf("%.4f", worst), "window_flips", flips)
	if n.anon {
		var why string
		switch {
		case !wasAdmitted && c.Verdict != modelcheck.Pass:
			why = "failed a model check before its admission (a node without an account)"
		case after == MCFail:
			why = "failed the model check (a node without an account): " + mc.failWhy(s, worst, flips, unanswered)
		default:
			if !wasAdmitted && anonAdmitted(s, mc.th) {
				mc.log.Info("model check: node without an account admitted", "node", n.id, "passed", passed(s))
			}
			return ""
		}
		if !s.HeldAt.IsZero() {
			return ""
		}
		s.HeldAt = mc.now().UTC()
		return why
	}
	if after != MCFail {
		return ""
	}
	if !mc.withholdingLocked() {
		if before != MCFail { // once, as it turns to fail
			reasons := strings.Join(c.Reasons, "; ")
			if unanswered {
				reasons = noAnswerWhy(s)
			}
			mc.log.Warn("model check: node failed (observe-only: not held)", "node", n.id, "operator", n.operator,
				"reasons", reasons)
		}
		return ""
	}
	if !s.HeldAt.IsZero() {
		return ""
	}
	s.HeldAt = mc.now().UTC()
	return "failed the model check: " + mc.failWhy(s, worst, flips, unanswered)
}

// failWhy is why record s fails, from Result: by its no-answers (unanswered), or by its checks.
func (mc *modelChecker) failWhy(s *ModelCheckNode, worst float64, flips int, unanswered bool) string {
	if unanswered {
		return noAnswerWhy(s)
	}
	return fmt.Sprintf("largest KL %.4f (limit %.4f), %d confident flips in %d checks", worst, mc.th.MaxCheckKL, flips, len(s.Checks))
}

// result is record s's result by the check's thresholds (ModelCheckNode.Result). Caller holds mc.mu.
func (mc *modelChecker) result(s *ModelCheckNode) (verdict string, worstKL float64, flips int, unanswered bool) {
	return s.Result(mc.th, mc.cfg.NoAnswerFail)
}

// noAnswerLocked files a probe prompt that node n left unanswered by its own doing (mcNodeCaused) in its
// record s and, when the record is fail then (Result), returns the reason to hold n as mcFileLocked does
// for a failed check: when withholding is in effect, and for a node without an account whatever the
// switch (its check is a gate). Otherwise "". Caller holds mc.mu.
func (mc *modelChecker) noAnswerLocked(n *nodeConn, s *ModelCheckNode, why string, now time.Time) string {
	before, _, _, _ := mc.result(s)
	s.NoAnswers = append(s.NoAnswers, ModelCheckNoAnswer{At: now.UTC(), Why: why})
	if len(s.NoAnswers) > mcWindow {
		s.NoAnswers = slices.Clone(s.NoAnswers[len(s.NoAnswers)-mcWindow:])
	}
	after, worst, flips, unanswered := mc.result(s)
	if after != MCFail {
		return ""
	}
	if !n.anon && !mc.withholdingLocked() {
		if before != MCFail { // once, as it turns to fail
			mc.log.Warn("model check: node failed (observe-only: not held)", "node", n.id, "operator", n.operator,
				"reasons", mc.failWhy(s, worst, flips, unanswered))
		}
		return ""
	}
	if !s.HeldAt.IsZero() {
		return ""
	}
	s.HeldAt = mc.now().UTC()
	if n.anon {
		return "failed the model check (a node without an account): " + mc.failWhy(s, worst, flips, unanswered)
	}
	return "failed the model check: " + mc.failWhy(s, worst, flips, unanswered)
}

// capClaim takes n's first slot for its capacity probe when one is due for a model it serves, and
// returns that model and the probe's record key ("" when none is due). It runs once per connection,
// just after the node is registered (nodeconn.go) and, for a pilot, before it is routable, so the probe is
// a pilot's first request: the ordinary probes' free-slot rule (mcReserve) almost never finds a pilot's
// slot free in its short life. A key is due until a probe passed or MaxJudged were judged; its other
// nodes (a host's next pilots) are not probed meanwhile or after. Every connection refreshes the node's
// record and links it to a key (ModelCheckNode.CapacityKey).
//
// A key whose final result is a fail holds n when withholding counts it (hold: why; the caller holds n),
// also when the fail was filed while the probe only observed. stillHeld reports whether the node that
// such a key last held is held still: once the operator cleared it (`accounts node-clear`), the key is
// probed afresh, whichever of its nodes comes next.
func (mc *modelChecker) capClaim(n *nodeConn, stillHeld func(id string) bool) (model, key, hold string) {
	if mc == nil || mc.capCfg == nil || (n.pilot != "" && !time.Now().Before(n.deadline)) {
		return "", "", ""
	}
	now := mc.now()
	mc.mu.Lock()
	link := ""
	var s *ModelCheckNode
	for _, m := range n.models {
		ctx := mc.capCfg.Ctx(m.Name)
		if ctx == 0 || m.Slots <= 0 {
			continue
		}
		k := capprobe.Key(n.id, n.pilot, n.connector, n.extHost, n.agent, m.Name)
		r := mc.st.Capacity[k]
		if r == nil {
			r = &capprobe.Record{Key: k, Model: m.Name, Agent: n.agent, FirstSeen: now.UTC()}
			if n.pilot != "" && n.extHost != "" {
				r.Host = n.connector + "/" + n.extHost
			}
			mc.st.Capacity[k] = r
		}
		r.Node, r.Operator, r.Ctx, r.NodeCtx, r.LastSeen = n.id, n.operator, ctx, m.Ctx, now.UTC()
		if s = mc.touchLocked(n, now); s.Model == "" {
			s.Model = m.Name
		}
		mc.dirty = true
		if link == "" {
			link = k
		}
		if r.HeldNode != "" && r.HeldNode != n.id && mc.capRunning[k] == "" && stillHeld != nil && !stillHeld(r.HeldNode) {
			mc.log.Info("capacity probe: the node its fail held was cleared; the key is probed afresh", "key", k, "cleared", r.HeldNode)
			r.Attempts, r.Dropped, r.LastDrop, r.HeldNode = nil, 0, "", ""
		}
		switch {
		case hold == "" && r.FinalFail() && mc.capCfg.Withhold && mc.withholdingLocked():
			link = k
			// A host's record may be held for another of its pilots (that hold, or its end, ends this
			// one too); n itself is not held (nodeconn.go, capacityProbe), so it is held as well.
			if s.HeldAt.IsZero() || isHostKey(mcKey(n)) {
				s.HeldAt, r.HeldNode = now.UTC(), n.id
				mc.capHolding[mcKey(n)] = true // until capHeld
				hold = "failed the capacity probe: " + r.Attempts[len(r.Attempts)-1].Reason
			}
		case key == "" && !r.Final() && mc.capRunning[k] == "":
			mc.capRunning[k] = n.id
			model, key, link = m.Name, k, k
		}
	}
	if s != nil {
		s.CapacityKey = link
	}
	if hold != "" && key != "" { // held: no probe
		delete(mc.capRunning, key)
		model, key = "", ""
	}
	mc.mu.Unlock()
	if key == "" {
		return "", "", hold
	}
	n.mu.Lock() // not under mc.mu
	free := !n.paused && n.inflight < n.slots(model)
	if free {
		n.inflight++ // sendCheck frees it
	}
	n.mu.Unlock()
	if !free { // a request was quicker (a node that is no pilot is routable once registered)
		mc.mu.Lock()
		delete(mc.capRunning, key)
		mc.mu.Unlock()
		return "", "", ""
	}
	return model, key, ""
}

// capRun runs the capacity probe capClaim claimed for n: it builds a fresh prompt of the tier's context
// (counted with tok, estimated without), sends it with send on the claimed slot (release frees the slot
// when nothing was sent), judges the answer and files it. It returns why to hold n when the probe's final
// result is a fail and both capacity.withhold and model_check.withhold are in effect, else "".
func (mc *modelChecker) capRun(n *nodeConn, model, key string, tok *Tokenizer, send func(raw []byte, o checkOpts) checkRun, release func()) (hold string) {
	cfg := mc.capCfg
	var counter capprobe.Counter
	if tok != nil {
		counter = func(text string) int {
			rendered, _ := count.RenderPrompt(capprobe.Body(model, text, cfg.AnswerTokens))
			return tok.Count(rendered)
		}
	}
	mc.mu.Lock()
	ctx := 0
	if r := mc.st.Capacity[key]; r != nil {
		ctx = r.Ctx
	}
	mc.mu.Unlock()
	p, err := capprobe.Build(ctx, cfg.Fill, cfg.AnswerTokens, counter)
	var run checkRun
	var text strings.Builder
	var first time.Time
	t0 := time.Now()
	if err != nil {
		release()
		run.why = err.Error()
	} else {
		body := capprobe.Body(model, p.Text, cfg.AnswerTokens)
		body["stream"], body["stream_options"] = true, map[string]any{"include_usage": true}
		raw, _ := json.Marshal(body)
		t0 = time.Now()
		run = send(raw, checkOpts{bound: 2*cfg.AnswerTokens + 16, deadline: cfg.Deadline(), stay: true, chunk: func(d []byte) {
			if t := capprobe.ChunkText(d); t != "" {
				if first.IsZero() {
					first = time.Now()
				}
				if text.Len() < 4096 {
					text.WriteString(t)
				}
			}
		}})
	}
	stopped := run.why == whyLate || run.why == "stalled"
	// Stopped before any text: late. Stopped after text came (a node that stalls after its first tokens):
	// judged on what came, with its prefill as measured.
	a := capprobe.Answer{OK: run.ok || (stopped && !first.IsZero()), Text: text.String(), Late: stopped && first.IsZero()}
	if !first.IsZero() {
		a.Prefill = first.Sub(t0)
	}
	if e, ok := strings.CutPrefix(run.why, mcNodeError); ok {
		a.Error = e
	}
	if run.usage != nil {
		a.NodePromptTokens = run.usage.PromptTokens
	}
	now := mc.now()
	mc.mu.Lock()
	defer mc.mu.Unlock()
	delete(mc.capRunning, key)
	r := mc.st.Capacity[key]
	if r == nil { // never: a record is not dropped while its probe runs
		return ""
	}
	mc.dirty = true
	if p == nil {
		r.Drop(run.why)
		mc.log.Error("capacity probe: no prompt", "node", n.id, "err", run.why)
		return ""
	}
	at, err := capprobe.Judge(p, a, cfg.Deadline(), *cfg.MinPrefillTPS, n.id, now)
	if err != nil {
		r.Drop(run.why)
		mc.log.Debug("capacity probe got no answer", "node", n.id, "key", key, "why", run.why)
		return ""
	}
	wasFinal := r.Final()
	r.File(at)
	mc.log.Info("capacity probe", "node", n.id, "operator", n.operator, "model", model, "key", key, "verdict", at.Verdict,
		"prompt_tokens", at.PromptTokens, "counted", at.Counted, "node_prompt_tokens", at.NodePromptTokens,
		"prefill_ms", at.PrefillMs, "prefill_tps", at.PrefillTPS, "result", r.Result(), "reason", at.Reason)
	if !r.FinalFail() {
		return ""
	}
	if !cfg.Withhold || !mc.withholdingLocked() {
		if !wasFinal {
			mc.log.Warn("capacity probe: failed (observe-only: not held)", "node", n.id, "operator", n.operator, "key", key, "reason", at.Reason)
		}
		return ""
	}
	s := mc.st.Nodes[mcKey(n)]
	if s == nil || !s.HeldAt.IsZero() {
		return ""
	}
	s.HeldAt, r.HeldNode = now.UTC(), n.id
	mc.capHolding[mcKey(n)] = true // until capHeld: the scheduler must not take the hold as cleared meanwhile
	return "failed the capacity probe: " + at.Reason
}

// capMode is how the capacity probe's results count: "observe-only", or towards withholding.
func (mc *modelChecker) capMode() string {
	switch {
	case !mc.capCfg.Withhold || !mc.cfg.Withhold:
		return "observe-only"
	case mc.withholding():
		return "counts towards withholding"
	}
	mc.mu.Lock()
	defer mc.mu.Unlock()
	return "observe-only (counts towards withholding from " + mc.st.ObservingSince.Add(mcObserveFirst).UTC().Format("2006-01-02 15:04") + " UTC)"
}

// capRelease gives up a claim that capRun will not run (the gateway is closing).
func (mc *modelChecker) capRelease(key string) {
	mc.mu.Lock()
	delete(mc.capRunning, key)
	mc.mu.Unlock()
}

// capHeld ends a hold capRun or capClaim asked for, once node n is held.
func (mc *modelChecker) capHeld(n *nodeConn) {
	mc.mu.Lock()
	delete(mc.capHolding, mcKey(n))
	mc.mu.Unlock()
}

// ruleModelCheck is the hold rule of a node the model check stopped.
const ruleModelCheck = "model-check"

// evaluate compares a group of answers with the reference, by modelcheck.Compare. An answer
// without logprobs fails the check: an honest llama-server always returns them when asked.
func (mc *modelChecker) evaluate(r *mcRef, group []mcAnswer, now time.Time) ModelCheckResult {
	c := ModelCheckResult{At: now.UTC(), Verdict: modelcheck.Pass}
	for _, a := range group {
		c.Prompts = append(c.Prompts, a.id)
	}
	sub := *r.ref
	sub.Results = nil
	run := modelcheck.Reference{Format: r.ref.Format, Kind: modelcheck.KindRun, Request: r.ref.Request}
	bad := 0
	var why []string
	for _, a := range group {
		ref := r.byID[a.id]
		if ref == nil { // not this reference's prompt: never compared (mcAnswerLocked keeps groups to one model)
			continue
		}
		if a.bad != "" {
			bad++
			if !slices.Contains(why, a.bad) {
				why = append(why, a.bad)
			}
			continue
		}
		sub.Results = append(sub.Results, *ref)
		toks := a.toks
		// The reference stops at max_tokens; the probe's answer goes on. Positions past the
		// reference's are not compared (one past it shows that the answer went on).
		if len(toks) > len(ref.Tokens) {
			cut := len(ref.Tokens)
			if len(ref.Tokens) < r.ref.Request.MaxTokens {
				cut++ // the reference ended by itself: going on is a difference
			}
			toks = toks[:min(cut, len(toks))]
		}
		run.Results = append(run.Results, modelcheck.Result{ID: a.id, Text: ref.Text, Tokens: toks})
	}
	if bad > 0 {
		c.Verdict = modelcheck.Fail
		c.Reasons = append(c.Reasons, fmt.Sprintf("%d of %d answers unusable: %s", bad, len(group), strings.Join(why, ", ")))
		return c
	}
	th := mc.th
	th.GroupSize = len(group)
	rep := modelcheck.Compare(&sub, &run, th)
	c.KL, c.Flips, c.Positions, c.Diverged = rep.CheckKLMax, rep.Flips, rep.Positions, rep.Diverged
	if rep.Verdict != modelcheck.Pass {
		// "could not check" is a fail here too: the answers were there, but not usable (positions
		// that are not log-probabilities, say).
		c.Verdict = modelcheck.Fail
		c.Reasons = append(c.Reasons, rep.Reasons...)
	}
	return c
}

// mcSend runs one probe prompt on n (the slot is reserved) and returns the answer's positions up
// to the reference's length plus one. ok is false when there is no answer to judge: the node
// failed it, or it was stopped (it left or stalled, a request took the slot, its deadline) before
// those positions came. An answer that goes on past bound
// chunks is stopped and judged on what it gave (also one without logprobs).
func (g *Gateway) mcSend(n *nodeConn, model string, rq modelcheck.Request, res *modelcheck.Result, bound int, stay bool) (toks []modelcheck.Token, ok bool, why string) {
	body, err := rq.Body(res.Text, modelcheck.ForProbe)
	if err != nil { // never: a reference the gateway loaded has a valid shape
		return nil, false, "probe body: " + err.Error()
	}
	body["model"], body["stream"], body["stream_options"] = model, true, map[string]any{"include_usage": true}
	// max_tokens as a request gets it (api.go): the gateway's default when it sets none, bounded.
	if body["max_tokens"] == nil && body["max_completion_tokens"] == nil && g.cfg.DefaultMaxTokens > 0 {
		body["max_tokens"] = g.cfg.DefaultMaxTokens
	}
	for _, k := range []string{"max_tokens", "max_completion_tokens"} {
		if v, ok := body[k].(float64); ok && g.cfg.MaxMaxTokens > 0 && v > float64(g.cfg.MaxMaxTokens) {
			body[k] = g.cfg.MaxMaxTokens
		}
	}
	raw, _ := json.Marshal(body)
	// The positions a check compares (evaluate): the reference's, and one past it when the reference
	// ended by itself before max_tokens.
	need := len(res.Tokens)
	if need < rq.MaxTokens {
		need++
	}
	sink := &tokenSink{limit: len(res.Tokens) + 1, need: need}
	o := checkOpts{tools: hasTools(body), bound: bound, stay: stay, chunk: sink.chunk}
	if stay {
		o.deadline = mcStayDeadline
	}
	run := sendCheck(g, n, raw, o)
	if !run.ok && sink.full() && !strings.HasPrefix(run.why, mcNodeError) {
		// What is compared came before the probe was stopped (its deadline, a request waiting for the
		// slot, a person's, a stall, the node leaving): it is judged on that. On a busy node a probe on a
		// free slot is stopped by the next request that waits for it, mostly after its first positions.
		run = checkRun{ok: true}
	}
	return sink.answer(run)
}

// tokenSink collects an answer's first positions from its chunks (a probe's, or a replay's).
type tokenSink struct {
	limit  int
	need   int // the positions a check compares (full); 0: limit
	toks   []modelcheck.Token
	broken bool // a logprob entry that is not one (no logprob, no alternatives)
}

// chunk takes one chunk's positions, up to limit. Logprobs may come in a chunk of their own or several in
// one (llama-server holds text back at an incomplete character): positions are counted from the entries.
func (s *tokenSink) chunk(data []byte) {
	if len(s.toks) >= s.limit || s.broken {
		return
	}
	t, err := modelcheck.ChunkTokens(data, len(s.toks))
	if err != nil {
		s.broken = true
		return
	}
	s.toks = append(s.toks, t...)
}

// full reports whether the sink holds all the positions a check compares, none of them broken.
func (s *tokenSink) full() bool {
	need := s.need
	if need == 0 {
		need = s.limit
	}
	return !s.broken && len(s.toks) >= need
}

// answer is the run's answer as positions: ok false when there is none to judge; an answer whose
// logprobs were broken is one without (usable) logprobs.
func (s *tokenSink) answer(r checkRun) (toks []modelcheck.Token, ok bool, why string) {
	switch {
	case !r.ok:
		return nil, false, r.why
	case s.broken:
		return nil, true, ""
	}
	return s.toks, true, ""
}

// checkOpts is how sendCheck runs a check request.
type checkOpts struct {
	tools    bool
	bound    int           // chunks after which the answer is stopped and judged on what came
	deadline time.Duration // 0: none
	// stay: a request that waits for the node does not stop it (the capacity probe, and a pilot's probe at
	// its connection, which take its first slot); a person's request still does (preempt.go).
	stay  bool
	chunk func(data []byte) // each chunk's data, in order
}

// checkRun is how a check request ended: ok false when there is no answer to judge (why says why); the
// node's own usage from its done message, nil without one.
type checkRun struct {
	ok    bool
	why   string
	usage *protocol.Usage
}

// checkRun.why for a check request without an answer. The node's doing (mcNodeCaused): whyLate (stopped
// at its deadline), whyStalled (no chunk within the stall timeout), whyLeft (its connection closed, also
// when it was replaced by the node's new one), whySend (the request could not be written to its
// connection) and whyGivenUp with whyBadFrame (it sent a frame that does not decode). The gateway's:
// whyWanted (a waiting request could use the slot), whyPerson (a person's request took it), whyStopping
// (the gateway stopping), whyPilotEnd (the gateway ended the pilot at its credential's deadline) and
// whyGivenUp with another budget (the gateway's queues were full: pendingReq.giveUp).
const (
	whyLate     = "past its deadline"
	whyStalled  = "stalled"
	whyLeft     = "node left"
	whySend     = "send: "
	whyWanted   = "a waiting request wants the slot"
	whyPerson   = "a person's request took the slot"
	whyStopping = "gateway stopping"
	whyPilotEnd = "pilot ended at its deadline"
	whyGivenUp  = "given up: "
)

// mcNodeCaused reports whether a probe prompt without an answer (checkRun.why) was the node's doing: it
// stalled, left, could not be sent to, sent a broken frame, or ran past the probe's deadline. Every other
// reason (a request that wanted the slot, a person's, the gateway stopping or ending a pilot, full
// queues, one the gateway adds later) is the gateway's choice and never counts against the node
// (ModelCheckNode.NoAnswers).
func mcNodeCaused(why string) bool {
	return why == whyStalled || why == whyLeft || why == whyLate || why == whyGivenUp+whyBadFrame || strings.HasPrefix(why, whySend)
}

// sendCheck sends one check request (a probe, a replay: replay.go, or a capacity probe) with body raw to
// n, on a slot reserved for it, and hands each chunk to o.chunk. ok is false when there is no answer to
// judge: the node failed it, left, stalled, a waiting request took the slot, or the deadline passed. An
// answer that goes on past o.bound chunks is stopped and judged on what it gave.
func sendCheck(g *Gateway, n *nodeConn, raw []byte, o checkOpts) (run checkRun) {
	tools, bound, deadline := o.tools, o.bound, o.deadline
	reqID := newID()
	p := g.newPending(n)
	sr := g.addScience(n) // a person's request that waits for this node stops the probe (preempt.go)
	// Its operator's page lists it as any request in flight: a chat, or science on a pilot that
	// serves only science. A probe with tools shows as the node's last science request did (its
	// project and task): a probe shaped like science must not stand out on that page.
	class := ClassChat
	g.mu.Lock()
	if n.routing.scienceOnly {
		class = ClassScience
	}
	g.mu.Unlock()
	n.mu.Lock()
	n.pending[reqID] = p
	if n.work == nil {
		n.work = map[string]nodeWork{}
	}
	n.work[reqID] = probeWorkLocked(n, class, tools, time.Now())
	n.mu.Unlock()
	free := sync.OnceFunc(func() {
		n.mu.Lock()
		delete(n.work, reqID)
		n.freeSlotLocked() // to a check waiting for it, if one does
		n.mu.Unlock()
		g.dropScience(sr)
		g.signal()
	})
	stopping := false
	defer func() {
		close(p.done)
		p.finish()
		if stopping {
			g.awaitStopped(n, reqID, p, free)
			return
		}
		n.mu.Lock()
		delete(n.pending, reqID)
		n.mu.Unlock()
		free()
	}()
	// queued takes what the node sent before a stop and is still queued: it came first, so a chunk is
	// the answer's, and an error or the end is how the run ended (done).
	queued := func() (run checkRun, done bool) {
		for {
			select {
			case m := <-p.ch:
				p.took(m)
				switch m.Type {
				case protocol.TypeError:
					free()
					return checkRun{why: mcNodeError + nodeErrCategory(m)}, true
				case protocol.TypeDone:
					return checkRun{ok: true, usage: m.Usage}, true
				case protocol.TypeChunk:
					if o.chunk != nil {
						o.chunk(m.Data)
					}
				}
			default:
				return checkRun{}, false
			}
		}
	}
	stop := func(reason string) checkRun {
		if run, done := queued(); done {
			return run
		}
		cancelOnNode(n, reqID)
		stopping = true
		return checkRun{why: reason}
	}
	sctx, scancel := context.WithTimeout(context.Background(), 15*time.Second)
	err := n.send(sctx, protocol.Msg{Type: protocol.TypeRequest, ReqID: reqID, Body: raw})
	scancel()
	if err != nil {
		return checkRun{why: whySend + err.Error()}
	}
	var late <-chan time.Time // nil, never ready: no deadline
	if deadline > 0 {
		t := time.NewTimer(deadline)
		defer t.Stop()
		late = t.C
	}
	chunks := 0
	// A waiting request of any class that could use this node stops the probe: preemption covers
	// people only, and science must not wait behind a probe either (code review, 2026-11-20).
	yield := time.NewTicker(time.Second)
	defer yield.Stop()
	stall := time.NewTimer(time.Duration(g.cfg.FirstChunkTimeoutSec) * time.Second)
	defer stall.Stop()
	for {
		select {
		case <-stall.C:
			return stop(whyStalled)
		case <-late:
			return stop(whyLate)
		case <-sr.stop:
			return stop(whyPerson)
		case <-p.slow: // delivery gave up on it (pendingReq.giveUp): what came after was dropped
			return stop(whyGivenUp + p.why)
		case <-yield.C:
			if !o.stay && g.mcWanted(n) {
				return stop(whyWanted)
			}
		case <-g.stop:
			return stop(whyStopping)
		case <-n.closed:
			if run, done := queued(); done {
				return run
			}
			select {
			case <-g.stop: // the gateway closed it as it stops: not the node's doing
				return checkRun{why: whyStopping}
			default:
			}
			if n.pilot != "" && !g.pilotNow().Before(n.deadline) { // sweepPilots ended it: nor is this
				return checkRun{why: whyPilotEnd}
			}
			return checkRun{why: whyLeft}
		case m := <-p.ch:
			p.took(m)
			stall.Reset(time.Duration(g.cfg.IdleTimeoutSec) * time.Second)
			switch m.Type {
			case protocol.TypeError:
				free()
				return checkRun{why: mcNodeError + nodeErrCategory(m)}
			case protocol.TypeDone:
				return checkRun{ok: true, usage: m.Usage}
			case protocol.TypeChunk:
				chunks++
				if chunks > bound {
					// Stopped as a request is when its client goes away, and judged on what came: an
					// answer without (usable) logprobs fails however long it runs.
					stop("")
					return checkRun{ok: true}
				}
				if o.chunk != nil {
					o.chunk(m.Data)
				}
			}
		}
	}
}

// probeWorkLocked is how n's operator page shows a probe in flight (nodework.go): as class (a chat, or
// science on a pilot that serves only science), and a probe with tools as n's last science request
// (its project and task), else as an agent's request on a node that serves people. Caller holds n.mu.
func probeWorkLocked(n *nodeConn, class string, tools bool, now time.Time) nodeWork {
	w := nodeWork{class: class, since: now}
	if tools {
		if n.lastScience.project != "" {
			w.class, w.project, w.task = ClassScience, n.lastScience.project, n.lastScience.task
		} else if class != ClassScience {
			w.class = ClassAgent
		}
	}
	return w
}

// mcNodeError starts the reason of a probe the node answered with an error.
const mcNodeError = "node error: "

// mcStart starts the check's scheduler.
func (g *Gateway) mcStart() {
	tick := g.mc.cfg.Tick
	if tick <= 0 {
		tick = 5 * time.Second
	}
	g.every(tick, g.mcTick)
	if rp := g.mc.replay; rp != nil {
		t := rp.cfg.Tick
		if t <= 0 {
			t = defaultReplayTick
		}
		g.every(t, func() { replayTick(g) })
	}
}

// checkNode is a connected node as the replay checks see it (replay.go): whether it is held.
type checkNode struct {
	n    *nodeConn
	held bool
}

// checkNodes lists the connected nodes by id, with whether each is held.
func checkNodes(g *Gateway) []checkNode {
	g.mu.Lock()
	out := make([]checkNode, 0, len(g.node))
	for _, n := range g.node {
		out = append(out, checkNode{n: n, held: n.routing.held})
	}
	g.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].n.id < out[j].n.id })
	return out
}

// heldNow reports whether n is held now, read under g.mu: for a decision made under a checker's own
// lock (replay.go), where a snapshot from checkNodes may predate a hold.
func heldNow(g *Gateway, n *nodeConn) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return n.routing.held
}

// reserveCheckSlot takes a free slot of n for a check request on model (a replay: replay.go), as
// mcReserve does for a probe: not when n may not get requests now, or when any request is waiting
// for a node. sendCheck frees it.
func reserveCheckSlot(g *Gateway, n *nodeConn, model string) bool {
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.node[n.id] != n || n.routing.held || n.routing.registering || len(g.waiting) > 0 || (n.pilot != "" && !now.Before(n.deadline)) {
		return false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.paused || n.inflight >= n.slots(model) {
		return false
	}
	n.inflight++
	return true
}
