// Relaying a chat request to a node and delivering its answer.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/count"
	"github.com/aisathome/aisathome/gateway/internal/guard"
	"github.com/aisathome/aisathome/gateway/internal/privacy"
	"github.com/aisathome/aisathome/protocol"
)

// chatReq is one chat request as handleChat resolved it, the same for every node it tries.
type chatReq struct {
	user         string         // the requester's user id, for the usage log
	who          string         // the requester (account, front-end user or key) whose conversations a node may have cached
	charge       []string       // the budget keys the answer is charged to
	self         string         // the requesting account's operator name, to record answers an account served itself
	want         string         // the model or role the client asked for
	clientStream bool           // the client asked for a stream (nodes always stream)
	logprobs     bool           // the client asked for logprobs: passed on (streamed, or joined in the assembled answer)
	servedBy     bool           // an operator key: the answer names the node that served it (KeyInfo.ServedBy)
	class        string         // workload class: chat, agent or science (project.go)
	project      string         // the science project, or ""
	task         string         // the project's task the request names (nodework.go), or ""
	discarded    []discardRef   // earlier answers its prompt threw away (discard.go): in its first usage record
	body         map[string]any // redacted; privacy.ForNode picks what a node may see
	red          *privacy.Redactor
	conv         *convPrint // body as a node gets it, rendered and hashed (routing and credit)
	rt           *route     // where it may go: a replay check's reference is held to the same rules (replay.go)
	arrived      time.Time  // when its body was read, for the time to its first token (pressure.go); zero = not counted
	firstSeen    bool       // its first generated token came, on any attempt
	unattended   bool       // a project's or an unattended key's (KeyInfo.Unattended): no person approves its tool calls
	// unsent is the budget charge of the last attempt, failed before anything of it reached the client:
	// charged when the request ends with it, waived when another node redoes it (redo.go).
	unsent int64
}

var errTooMuchOutput = errors.New("node sent more output than requested")

// errBufferShare ends an attempt whose answer, within its own budget, did not fit in what its node
// token's answers may hold together (maxBufferedPerToken): not the node's fault, so it is redone
// elsewhere without blame.
var errBufferShare = errors.New("node token's buffer share full")

// relay is one attempt of a request on one node: what reached the client, what the gateway
// metered, and what it buffers.
type relay struct {
	g     *Gateway
	w     http.ResponseWriter
	rc    *http.ResponseController
	ctx   context.Context // the client's request: done when it went away
	req   *chatReq
	n     *nodeConn
	model string
	gd    *guard.Guard      // checks the answer (internal/guard), or nil
	rest  *privacy.Restorer // puts secrets back into a streamed answer, or nil

	reqID     string
	raw       []byte       // the request as the node got it
	mt        *count.Meter // the gateway's own token counts, for credit
	maxTokens int
	maxChunks int
	maxBytes  int // what the node may send in all (chunk data), streaming or not: streamBudget of maxChunks
	t0        time.Time
	firstText time.Time      // the first chunk with generated text (pressure_node.go)
	timings   *engineTimings // the engine's own timings, when its chunks carry them

	started bool // output reached the client: a retry is no longer possible
	// relayed counts chunks carrying generated text, as seen by the gateway itself. It meters
	// requests that end early (the node sends no usage then) and cross-checks node-reported
	// completion tokens (llama.cpp streams about one token per chunk).
	relayed, relayedChars int
	flag                  string // a guard's finding, for the usage log
	sse                   *bufio.Writer
	collected             []json.RawMessage // a non-streaming answer, assembled at the end
	chunks                int
	collectedBytes        int
	writeWithin           time.Duration // a shorter write deadline than writeSSE's own (givenUp), or 0
	free                  func()        // frees the node's slot; once, however often called
	stopping              bool          // the node was told to stop: its slot waits for its confirmation
	sent                  delivered     // what reached the client, as the node sent it (credit)
	sentChars             int           // the generated text in sent, in characters (budget)
	bufHeld               int64         // this request's share of g.buffered and of tokBuf
	tokBuf                *atomic.Int64 // what the node token's requests buffer together
	engineErr             string        // the category of an error event in the engine's stream (failures.go), or ""
	final                 *usageRecord  // the attempt's committed usage record, or nil (failures.go)
	reportedOut           int           // the output tokens the node reported at the end, unclamped (failures.go)

	replay *replayCapture // a science request kept for a replay check (replay.go), or nil
}

// run sends one request to a node and relays the result. started reports whether any
// output reached the client (then a retry is no longer possible). gd, if set, checks the
// answer (internal/guard); a stopped tool call returns a *guard.Error.
func (g *Gateway) run(w http.ResponseWriter, r *http.Request, req *chatReq, n *nodeConn, model string, gd *guard.Guard) (started bool, err error) {
	reqID := newID()
	nb := privacy.ForNode(req.body) // only the fields a node may see
	nb["model"] = model
	nb["stream"] = true
	nb["stream_options"] = map[string]any{"include_usage": true}
	g.mc.noteFrame(model, nb) // does the model check's probe shape still match the traffic (modelcheck_frame.go)
	// Cover for the model check's probes (modelcheck.go): some requests of the probes' kind ask for
	// the same probabilities, which never reach the client (onChunk drops them). Streaming clients
	// only: a non-streaming answer is collected whole, and logprobs would swell it.
	// Science gets it also for the replay checks (replay.go), which replay some such requests to a
	// reference node and compare the answers.
	if !req.logprobs && req.clientStream {
		cover := g.mc.coverFor(n, nb)
		if cover == nil && req.class == ClassScience {
			cover = g.mc.scienceCover(n)
		}
		for k, v := range cover {
			nb[k] = v
		}
	}
	raw, _ := json.Marshal(nb)
	rl := &relay{g: g, w: w, ctx: r.Context(), req: req, n: n, model: model, gd: gd, reqID: reqID, raw: raw}
	rl.replay = g.mc.replayCapture(n, model, req, reqID, nb, raw)
	rl.replay.from(req) // who asked: its replays are credited as answers to them (replay.go)
	rl.mt = newMeter(nb, req.conv, g.tok)
	rl.maxTokens = requestMaxTokens(nb, g.cfg.DefaultMaxTokens)
	// A node may not send more than it was asked for: bounds memory (non-streaming answers are
	// collected) and work. About one token per chunk, with room for role and usage chunks.
	rl.maxChunks = 2*rl.maxTokens + 256
	rl.maxBytes = streamBudget(rl.maxChunks, nb["logprobs"] == true || nb["n_probs"] != nil)
	if req.red.Restoring() {
		rl.rest = privacy.NewRestorer(req.red)
	}

	p := g.newPending(n)
	n.mu.Lock()
	n.pending[reqID] = p
	if n.work == nil {
		n.work = map[string]nodeWork{}
	}
	n.work[reqID] = nodeWork{class: req.class, project: req.project, task: req.task, since: time.Now()} // for its operator (nodework.go)
	if req.class == ClassScience && req.project != "" {
		n.lastScience = nodeWork{class: req.class, project: req.project, task: req.task}
	}
	n.realWork++
	n.mu.Unlock()
	if req.task != "" && g.tasks != nil { // the task's public node_classes (internal/taskq)
		cls := nodeClassVolunteer
		if n.pilot != "" {
			cls = nodeClassPilot
		}
		g.tasks.NoteNode(req.project, req.task, cls)
	}
	var preempt <-chan struct{} // nil, never ready: only science is preempted
	var sr *sciRun
	if req.class == ClassScience {
		sr = g.addScience(n)
		preempt = sr.stop
	}
	// The slot reserved by pick is freed once: as soon as the node is finished with the request
	// (Done, its error, or it left), before the end goes out to the client, so that the client's
	// next turn finds the node holding its conversation free. A request the node was told to
	// stop keeps its slot until the node confirms (awaitStopped); any other when run returns.
	rl.free = sync.OnceFunc(func() {
		n.mu.Lock()
		delete(n.work, reqID)
		n.endRequestLocked(sr != nil && sr.preempted()) // the slot, or to a probe that waits to stay
		n.realWork--
		n.realEnd = time.Now()
		if req.project != "" {
			n.projects[req.project]--
		}
		n.mu.Unlock()
		if sr != nil {
			g.dropScience(sr) // before the signal: a request that preempted it looks again
		}
		g.signal() // a slot is free again
	})
	defer func() {
		// One line per attempt, also failed ones: which node a request went to, for the
		// operator (the usage log has only metered attempts). No user, no request content.
		g.log.Info("chat request", "req", reqID, "node", n.id, "ok", err == nil)
		g.countAttempt(rl, err) // how it ended, per node and model (failures.go)
		close(p.done)
		p.finish() // what its queue still holds no longer counts
		if rl.stopping {
			if sr != nil { // the slot is free by then at the latest (awaitStopped); its waiter waits as long
				sr.ackBy.Store(time.Now().Add(time.Duration(g.cfg.CancelAckTimeoutSec) * time.Second).UnixNano())
			}
			g.awaitStopped(n, reqID, p, rl.free)
			return
		}
		n.mu.Lock()
		delete(n.pending, reqID)
		n.mu.Unlock()
		rl.free()
	}()

	rl.t0 = time.Now()
	// Not bounded by the client: the websocket library closes the node's connection when the
	// context of a write ends before the write has returned, so a client leaving just as its
	// request went out dropped the node and every other request on it. A client gone by now is
	// noticed below, and the node told to stop.
	sctx, scancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
	err = n.send(sctx, protocol.Msg{Type: protocol.TypeRequest, ReqID: reqID, Body: raw})
	scancel()
	if err != nil {
		if r.Context().Err() == nil { // the node's connection failed, not the client
			rl.blame()
		}
		return false, err
	}

	rl.rc = http.NewResponseController(w)
	tb, _ := g.bufByTok.LoadOrStore(n.token, new(atomic.Int64))
	rl.tokBuf = tb.(*atomic.Int64)
	defer func() { g.buffered.Add(-rl.bufHeld); rl.tokBuf.Add(-rl.bufHeld) }()
	stall := time.NewTimer(time.Duration(g.cfg.FirstChunkTimeoutSec) * time.Second)
	defer stall.Stop()
	for {
		select {
		case <-stall.C: // the node went silent (e.g. a hung engine): give up on it
			g.log.Warn("node stalled", "node", n.id, "req", reqID, "started", rl.started)
			err = rl.failNode(nodeGone("the node stopped responding"), errors.New("node stalled"))
		case <-p.slow: // delivery gave up on the request (pendingReq.giveUp)
			err = rl.givenUp(p.why)
		case <-r.Context().Done(): // client went away: tell the node to stop
			err = rl.fail("cancelled", nil, r.Context().Err())
		case <-preempt: // a person's request waits for this slot (preempt.go)
			err = rl.preempted()
		case <-n.closed: // nothing left to cancel
			// The node may have sent the rest of the answer, even its end, just before it left:
			// the reader delivered all of it before closing n.closed, so finish with that first.
			for err == nil {
				select {
				case m := <-p.ch:
					p.took(m)
					var done bool
					if done, err = rl.onMsg(m); done {
						return true, nil
					}
					continue
				default:
				}
				rl.free() // the node is gone: nothing runs in its slot
				rl.partial("failed")
				rl.blame()
				rl.sseError(nodeGone("the node serving this answer went away before it finished"))
				err = errors.New("node disconnected")
			}
		case m := <-p.ch:
			p.took(m)
			stall.Reset(time.Duration(g.cfg.IdleTimeoutSec) * time.Second)
			var done bool
			if done, err = rl.onMsg(m); done {
				return true, nil
			}
		}
		if err != nil {
			return rl.started, err
		}
	}
}

// onMsg handles one message from the node. done means the client got the whole answer; a
// non-nil error ends the attempt.
func (rl *relay) onMsg(m protocol.Msg) (done bool, err error) {
	switch m.Type {
	case protocol.TypeChunk:
		err = rl.onChunk(m)
	case protocol.TypeError:
		err = rl.onError(m)
	case protocol.TypeDone:
		err = rl.onDone(m)
		done = err == nil
	}
	return done, err
}

// fail ends an attempt the gateway gives up on: the node is told to stop, the work it did is
// billed as an estimate, and a client whose answer already started gets evt as an error event
// (nil = none). It returns err for run to return.
func (rl *relay) fail(outcome string, evt map[string]any, err error) error {
	rl.stop()
	rl.partial(outcome)
	if evt != nil {
		rl.sseError(evt)
	}
	return err
}

// failNode is fail for an attempt its node failed: the node is tried last for the prompt for a while
// (blame) before the client can see evt and retry.
func (rl *relay) failNode(evt map[string]any, err error) error {
	rl.blame()
	return rl.fail("failed", evt, err)
}

// blame remembers that the attempt's node failed the request's prompt, so that the client's retry, or
// the conversation's next turn, goes to another node while one is free (redo.go). It runs before the
// client can learn of the failure, and whether or not the client is still there.
func (rl *relay) blame() {
	rl.g.avoid.add(keyHash(rl.req.who), rl.n.id, rl.req.conv.prompt, time.Now())
}

// givenUp ends an attempt whose delivery was given up on (pendingReq.giveUp), for why. The client
// gets an error event in each case. One that is not reading may not see it: the write is given
// errWriteWithin, not writeSSE's 30 s, so the relay does not wait on it for long.
func (rl *relay) givenUp(why string) error {
	switch why {
	case whyGatewayQ: // the gateway is short of queue space, not this client or node
		rl.g.log.Warn("gateway request queues full", "node", rl.n.id, "req", rl.reqID)
		return rl.fail("failed", map[string]any{"message": "the gateway is busy; try again", "type": "server_error"}, errGatewayBusy)
	case whyNodeQueue:
		return rl.failNode(nodeGone("the node sent more than the gateway can hold for it"), errNodeQueue)
	case whyBadFrame:
		return rl.failNode(nodeGone("the node sent a malformed message"), errBadFrame)
	}
	rl.writeWithin = errWriteWithin
	return rl.fail("cancelled", map[string]any{"message": "the client did not keep up with the answer"}, errClientSlow)
}

var (
	errClientSlow = errors.New("client too slow")
	errNodeQueue  = errors.New("node queue budget exceeded")
	errBadFrame   = errors.New("node sent a malformed frame")
)

// errWriteWithin bounds the write of the error event to a client that stopped reading.
const errWriteWithin = time.Second

// stop tells the node to stop the request. Its engine may go on for a while (llama-server
// notices a closed connection within a second and stops at the end of its current batch), so
// the slot stays reserved until the node ends the request (awaitStopped).
func (rl *relay) stop() {
	cancelOnNode(rl.n, rl.reqID)
	rl.stopping = true
}

// awaitStopped frees the slot of a request the node was told to stop once the node ended it
// (done or error: its engine has let go of it), the node left, or CancelAckTimeoutSec passed,
// for a node that never answers a cancel. Until then no other request is sent to that slot:
// it would wait behind the cancelled one in the engine (the 300 s first-chunk timeouts of the
// TauCeti review test, 2026-10-15).
func (g *Gateway) awaitStopped(n *nodeConn, reqID string, p *pendingReq, free func()) {
	release := func() {
		n.mu.Lock()
		delete(n.pending, reqID)
		n.mu.Unlock()
		free()
	}
	select {
	case <-p.ended: // already ended (it finished as it was cancelled)
		release()
		return
	case <-n.closed:
		release()
		return
	default:
	}
	go func() {
		t := time.NewTimer(time.Duration(g.cfg.CancelAckTimeoutSec) * time.Second)
		defer t.Stop()
		select {
		case <-p.ended:
		case <-n.closed:
		case <-g.stop:
		case <-t.C:
			g.log.Warn("node did not end a cancelled request; freeing its slot anyway", "node", n.id, "req", reqID,
				"after_s", g.cfg.CancelAckTimeoutSec)
		}
		release()
	}()
}

// sseError ends a stream that already started with an error event. Before any output the
// client gets an HTTP error from handleChat instead (or the answer of a retry).
func (rl *relay) sseError(e map[string]any) {
	if rl.started {
		rl.writeSSE(mustJSON(map[string]any{"error": e}))
	}
}

func (rl *relay) record(outcome string, u protocol.Usage, estimated bool) {
	rl.commit(rl.meter(outcome, u, estimated))
}

// meter builds the usage record of the attempt: tokens and credit as the gateway counts them.
// It also remembers the prompt (and for an ok answer the answer) as served by the node, for
// cache credit and routing, so onDone runs it before the end of the answer goes out.
func (rl *relay) meter(outcome string, u protocol.Usage, estimated bool) *usageRecord {
	n, req := rl.n, rl.req
	u, clamped := clampUsage(u, len(rl.raw), rl.maxTokens, rl.relayed)
	u.DurationMs = time.Since(rl.t0).Milliseconds()
	rec := &usageRecord{Time: time.Now().UTC(), User: req.user, Node: n.id, Operator: n.operator,
		Model: rl.model, Requested: req.want, Usage: u, ReqID: rl.reqID, Outcome: outcome, Relayed: rl.relayed,
		Estimated: estimated, Clamped: clamped, SelfServed: req.self != "" && n.operator == req.self, Guard: rl.flag,
		Tools: hasTools(req.body), Class: req.class, Project: req.project, Task: req.task}
	rl.g.meterRecord(rec, rl.mt, &rl.sent, n, req.who, u, rl.maxTokens, rec.Time)
	if outcome == "ok" { // before the end goes out: the next prompt shows whether the client kept it (discard.go)
		rl.g.discards.answered(keyHash(req.who), rl.mt.Prompt, rl.mt.Forms, n.id, n.operator, rec.ReqID, rec.Time)
	}
	return rec
}

// undelivered turns the record of an ok answer whose end never reached the client into that
// of a cancelled one, credited for what did reach it.
func (rl *relay) undelivered(rec *usageRecord) {
	rl.g.discards.forget(keyHash(rl.req.who), rec.ReqID)
	rec.Outcome = "cancelled"
	rl.g.countOutput(rec, rl.mt, &rl.sent, rec.Usage, rl.maxTokens)
}

// commit checks the answer (verify.go), logs the record, grants its credit and charges the budgets.
func (rl *relay) commit(rec *usageRecord) {
	g, n, req := rl.g, rl.n, rl.req
	rec.Discarded, req.discarded = req.discarded, nil
	rl.final = rec
	rec.Signals = signalsOf(&rl.mt.Output, rec.facts.out, rec.facts.reasoning, rec.Usage.DurationMs, rec.facts.copy)
	g.checkAnswer(rec, req.body, rl.maxTokens) // in enforce mode a failed answer's credit is voided here
	if n.anon {
		rec.Credit = 0 // a node without an account earns no credit (anon.go)
	}
	g.checks.add(rec)
	rulesAdd(g.rules, rec)
	g.grantCredit(n, rec) // a pilot's into its record; the ledger gets it once, when final (pilot_ledger.go)
	g.use.record(*rec)
	g.stats.add(*rec) // clamped numbers: a node cannot inflate the public statistics either
	g.hist.add(*rec)
	if rec.Outcome == "ok" {
		g.speeds.add(n.id, rec.Usage.CompletionTokens, rec.Usage.DurationMs)
	}
	g.sciAPI.countLive(req, rec) // the named task's live count (tasks_live.go)
	g.served.add(rec)            // and who served it (tasks_served.go)
	if rec.Outcome == outcomeBlocked || rec.SelfServed || (rec.Outcome == outcomePreempted && rl.sent.Empty()) {
		return // the user never got the answer (a preempted one is sent again), or it came from the account's own node
	}
	// Budgets are charged from what the gateway itself saw, so a node cannot drain them.
	bu := rec.Usage
	bu.PromptTokens = min(bu.PromptTokens, len(rl.raw)/3+256)
	bu.CachedTokens = min(bu.CachedTokens, bu.PromptTokens)
	bu.CompletionTokens = min(bu.CompletionTokens, rl.relayedChars/2+16) // by characters, not chunks
	if rec.Outcome == "failed" && rl.sent.Empty() {
		// Nothing of it reached the client: charged only if the request ends with this attempt, not
		// if it is redone on another node (redo.go; chatExecute settles it).
		req.unsent = weighted(bu)
		return
	}
	if rec.Outcome == "failed" || rec.Outcome == outcomePreempted {
		// Ended by its node or the gateway, after part of it reached the client: charged for that part,
		// not for what the gateway received but still held (a tool call the guard had not released).
		bu.CompletionTokens = min(bu.CompletionTokens, rl.sent.chunks, rl.sentChars/2+16)
	}
	for _, k := range req.charge {
		g.budget.add(k, weighted(bu), time.Now())
	}
}

// partial records an attempt that ended early.
func (rl *relay) partial(outcome string) {
	if rl.relayed > 0 { // the node did visible work; bill an estimate rather than nothing
		rl.record(outcome, protocol.Usage{CompletionTokens: rl.relayed}, true)
	}
}

// writeSSE sends one event; a client that does not take it within 30 s is treated as gone.
func (rl *relay) writeSSE(data []byte) error {
	if rl.sse == nil {
		rl.servedByHeaders()
		rl.w.Header().Set("Content-Type", "text/event-stream")
		rl.w.Header().Set("Cache-Control", "no-cache")
		rl.w.WriteHeader(http.StatusOK)
		rl.sse = bufio.NewWriter(rl.w)
	}
	within := 30 * time.Second
	if rl.writeWithin > 0 {
		within = rl.writeWithin
	}
	_ = rl.rc.SetWriteDeadline(time.Now().Add(within))
	fmt.Fprintf(rl.sse, "data: %s\n\n", data)
	if err := rl.sse.Flush(); err != nil {
		return err
	}
	return rl.rc.Flush()
}

// Headers that name the node and the gateway's request id, for operator keys only (KeyInfo.ServedBy).
const (
	servedByHeader  = "X-AIsAtHome-Served-By"
	requestIDHeader = "X-AIsAtHome-Request-Id"
)

// servedByHeaders names the node that answers, set just before the answer's headers go out:
// after a retry it is the node that actually answered, not the one that failed.
func (rl *relay) servedByHeaders() {
	if rl.req.servedBy {
		rl.w.Header().Set(servedByHeader, rl.n.id)
		rl.w.Header().Set(requestIDHeader, rl.reqID)
	}
}

// send passes a piece of the answer to a streaming client, and notes it as delivered once
// it was written.
func (rl *relay) send(data []byte) error {
	rl.started = true
	out, orig := data, data
	if rl.rest != nil {
		out, orig = rl.rest.Chunk(data) // orig: only the text the restorer released
	}
	if err := rl.writeSSE(out); err != nil {
		return err
	}
	rl.delivered(orig)
	return nil
}

// delivered notes a piece of the answer, as the node sent it, as having reached the client.
func (rl *relay) delivered(data []byte) {
	rl.sent.Chunk(data)
	if hasText(data) {
		rl.sent.chunks++
		rl.sentChars += textLen(data)
	}
}

// block stops an answer a guard flagged: nothing more of it reaches the client, and the node
// is dealt with by guardStopped. Unlike fail it records the attempt even without output, as blocked
// and with the rule.
func (rl *relay) block(hit guard.Hit) error {
	rl.stop()
	rl.flag = hit.Rule
	rl.record(outcomeBlocked, protocol.Usage{CompletionTokens: rl.relayed}, true)
	guardStopped(rl.g, rl.n, hit, rl.reqID)
	rl.sseError(map[string]any{"message": "the answer was stopped by a safety check"})
	return &guard.Error{Rule: hit.Rule}
}

// guardStopped deals with the node whose answer a guard stopped (relay.block). With guard_hold
// "hold" the node gets no requests until the operator clears it (holdNode: and its pilot's credit is
// withheld and its connector host held), unless the hit is an official installer
// (internal/guard/official.go), which stops the answer only. With guard_hold "observe" (the default)
// no node is held: a requester's own task can ask for the very file search or download a rule
// matches, and the hold then falls on an honest node. The guard log records that it would have been
// held (GuardObserved), with the evidence, for the ops page.
func guardStopped(g *Gateway, n *nodeConn, hit guard.Hit, reqID string) {
	switch {
	case hit.Official:
		g.log.Warn("guard stopped a node's answer running an official installer; node not held", "node", n.id,
			"operator", n.operator, "rule", hit.Rule, "reason", hit.Why, "req", reqID)
		g.glog.add(guardEvent(n, hit, reqID, GuardStopped, time.Now().UTC()))
	case g.cfg.GuardHold != GuardHoldHold: // "" in a gateway made without New: observe too
		g.log.Warn("guard stopped a node's answer; node not held (guard_hold observe)", "node", n.id,
			"operator", n.operator, "rule", hit.Rule, "reason", hit.Why, "req", reqID)
		g.glog.add(guardEvent(n, hit, reqID, GuardObserved, time.Now().UTC()))
	default:
		g.holdNode(n, hit, reqID)
	}
}

// noteFlag keeps a flag-only rule (an unknown address, in tool calls or text: logged, not
// stopped) for the usage record, logs it and keeps its evidence in the guard log, once per
// attempt; the first one noted stays.
func (rl *relay) noteFlag(hit guard.Hit) {
	if hit.Rule == "" || rl.flag != "" {
		return
	}
	rl.flag = hit.Rule
	rl.g.log.Warn("guard flagged a node's answer", "node", rl.n.id, "operator", rl.n.operator, "rule", hit.Rule, "req", rl.reqID)
	rl.g.glog.add(guardEvent(rl.n, hit, rl.reqID, GuardFlagged, time.Now().UTC()))
}

// onChunk meters and relays (or collects) one piece of the answer. A non-nil error ends
// the attempt.
func (rl *relay) onChunk(m protocol.Msg) error {
	g := rl.g
	if et := chunkTimings(m.Data); et != nil {
		rl.timings = et
	}
	if k := engineErrorKind(m.Data); k != "" {
		return rl.engineFailed(k)
	}
	if hasText(m.Data) {
		rl.relayed++
		if rl.firstText.IsZero() {
			rl.firstText = time.Now()
		}
		if req := rl.req; !req.firstSeen && !req.arrived.IsZero() {
			req.firstSeen = true
			g.press.firstToken(req.class, time.Since(req.arrived), time.Now())
		}
	}
	rl.mt.Chunk(m.Data)
	rl.replay.chunk(m.Data) // its first positions' probabilities, as the node sent them
	rl.chunks++
	rl.collectedBytes += len(m.Data)
	rl.relayedChars += textLen(m.Data)
	overToken, overGlobal := false, false
	if !rl.req.clientStream {
		rl.bufHeld += int64(len(m.Data))
		overToken = rl.tokBuf.Add(int64(len(m.Data))) > maxBufferedPerToken
		overGlobal = g.buffered.Add(int64(len(m.Data))) > maxBufferedTotal
	}
	// Only an answer over the budget its request gave the node (its chunks, and the bytes they may take,
	// both from max_tokens) is the node's misbehaviour. A non-streaming answer has the same budget as a
	// stream: an honest one of many thousand tokens is several MiB as the engine streams it. What the
	// gateway holds of all of them is bounded by the shared buffers below, which are not its node's fault.
	if rl.chunks > rl.maxChunks || rl.collectedBytes > rl.maxBytes {
		g.log.Warn("node sent more output than requested", "node", rl.n.id, "chunks", rl.chunks)
		return rl.failNode(nodeGone("the node sent more output than requested"), errTooMuchOutput)
	}
	if overToken { // the node token's answers together: redone on another node, not reported
		g.log.Warn("node token's answers fill its share of the gateway's buffers", "node", rl.n.id)
		return rl.fail("failed", nil, errBufferShare)
	}
	if overGlobal {
		g.log.Warn("gateway answer buffers full", "node", rl.n.id)
		return rl.fail("failed", nil, errGatewayBusy) // not the node's fault: retried, not reported
	}
	// The guard reads the chunk as the node wrote it: what the gateway changes afterwards
	// (clean re-encodes a chunk) must not hide from it what a client would read, such as a key
	// given twice.
	raw := []byte(m.Data)
	outs := [][]byte{raw}
	if gd := rl.gd; gd != nil {
		var big bool
		outs, big = gd.Filter(raw)
		if gd.Violation != "" {
			return rl.block(gd.ViolationHit())
		}
		if big {
			return rl.failNode(nodeGone("the node sent more output than requested"), errTooMuchOutput)
		}
		if gd.Finish != nil { // a finish_reason after tool calls: they are complete
			if hit := gd.Check(); hit.Rule != "" {
				return rl.block(hit)
			}
			rl.noteFlag(gd.Flag) // flagged calls go out now: noted even if the answer then fails
			outs = append(outs, gd.Release()...)
		}
	}
	if !rl.req.clientStream {
		rl.collected = append(rl.collected, rl.clean(raw))
		return nil
	}
	for _, data := range outs {
		if err := rl.send(rl.clean(data)); err != nil {
			return rl.fail("cancelled", nil, err)
		}
	}
	return nil
}

// clean is a chunk as the client gets it: without logprobs it did not ask for (a node that sends
// them anyway does not reach the client with them), and naming the model that answered, not only
// the role the client asked for.
func (rl *relay) clean(data []byte) []byte {
	if !rl.req.logprobs {
		data = dropLogprobs(data)
	}
	return withModel(data, rl.model)
}

// onError passes on a node's error. The node ended the request itself: nothing to cancel.
func (rl *relay) onError(m protocol.Msg) error {
	rl.free()
	msg := nodeErrCategory(m) // never pass on (or log) free text from a node
	// The engine failed (it crashed, or its node is stopping): another node may answer.
	e := nodeGone(msg)
	if isContextOverflow(msg) {
		e = contextEvent(msg)
	} else {
		rl.blame()
	}
	rl.sseError(e)
	rl.partial("failed")
	return errors.New(msg)
}

// engineFailed ends an attempt whose engine put an error event of category kind (engineErrorKind) in
// its stream: llama-server ends the stream with it. The event is not passed on: a client would read the
// engine's error as the answer's end (or before its first chunk, as a successful stream), and a
// failure before any output is redone on another node. A stream that already started ends with the
// gateway's own error event, as for any failed node; a conversation too long for the context is no
// failure of the node.
func (rl *relay) engineFailed(kind string) error {
	if rl.engineErr == "" {
		rl.engineErr = kind
	}
	if isContextOverflow(kind) {
		return rl.fail("failed", contextEvent(kind), errors.New(kind))
	}
	return rl.failNode(nodeGone("the node's engine failed"), errors.New("engine error: "+kind))
}

// contextEvent is the error event that ends a stream too long for the node's context, as OpenAI words
// it, so that clients compact and retry.
func contextEvent(msg string) map[string]any {
	return map[string]any{"message": msg, "type": "invalid_request_error", "code": "context_length_exceeded"}
}

// onDone finishes the answer: final guard checks, the usage record, and the end of the stream
// or the assembled answer. nil means the client got the answer.
func (rl *relay) onDone(m protocol.Msg) error {
	u := protocol.Usage{}
	if m.Usage != nil {
		u = *m.Usage
	}
	rl.reportedOut = -1 // no usage: unknown (failures.go)
	if m.Usage != nil {
		rl.reportedOut = u.CompletionTokens // as the node reported it, before clamping
	}
	// Every check runs before the slot is freed: a node a check stops is held first (block),
	// so no waiting request (another user's prompt) can be sent to it in between. Its slot is
	// freed when run returns.
	var released [][]byte // tool calls the guard held back until they were complete
	if gd := rl.gd; gd != nil {
		if hit := gd.Check(); hit.Rule != "" {
			return rl.block(hit)
		}
		released = gd.Release()
	}
	var ans map[string]any
	if !rl.req.clientStream {
		ans = assemble(rl.reqID, rl.model, rl.collected, u, rl.req.logprobs)
		if rl.gd != nil { // what the client gets, not the pieces the guard saw
			hit, flag := guard.CheckAssembled(ans, rl.gd.Req, rl.gd.Known, rl.gd.Installers)
			if hit.Rule != "" && rl.gd.Stops(hit) {
				return rl.block(hit)
			}
			if rl.gd.Flag.Rule == "" {
				rl.gd.Flag = flag
			}
		}
	}
	if rl.gd != nil {
		rl.noteFlag(rl.gd.Flagged())
	}
	rl.free() // the node is finished with it, and it passed: free before the client sees the end
	// The end must reach the client: one that left before it (or whose connection fails on it)
	// did not get the answer, so it is recorded as cancelled, not ok.
	rl.started = true // output is going out: no retry from here on
	if err := rl.ctx.Err(); err != nil {
		rl.record("cancelled", u, false)
		return fmt.Errorf("client gone before the end of the answer: %w", err)
	}
	// Metered (and the conversation remembered for its node) before the client can see the
	// end and send its next turn; logged and credited once the outcome is known.
	rec := rl.meter("ok", u, false)
	if !rl.firstText.IsZero() && rl.g.projectPublic(rl.req.project) { // a private project's timings stay private
		rl.g.press.node(time.Duration(rec.Usage.DurationMs)*time.Millisecond, rl.firstText.Sub(rl.t0), rl.timings, rec.Usage, time.Now())
	}
	err := rl.deliverEnd(released, ans)
	if err == nil {
		// Writes into a closed connection can still succeed for a while: a client whose request
		// ended during metering or delivery is gone all the same.
		if cerr := rl.ctx.Err(); cerr != nil {
			err = cerr
		}
	}
	if err != nil {
		rl.undelivered(rec)
	}
	rl.commit(rec)
	if err != nil {
		return fmt.Errorf("client gone at the end of the answer: %w", err)
	}
	replayOffer(rl.g, rl.replay) // the answer reached its client: it may be replayed
	return nil
}

// deliverEnd writes the end of the answer: the tool calls the guard released and [DONE], or
// the assembled answer.
func (rl *relay) deliverEnd(released [][]byte, ans map[string]any) error {
	if !rl.req.clientStream {
		rl.servedByHeaders()
		rl.w.Header().Set("Content-Type", "application/json")
		rl.w.WriteHeader(http.StatusOK)
		if _, err := rl.w.Write(append(mustJSON(restoreAnswer(ans, rl.req.red)), '\n')); err != nil {
			return err
		}
		if err := rl.rc.Flush(); err != nil {
			return err
		}
		for _, data := range rl.collected { // written whole: all of it reached the client
			rl.delivered(data)
		}
		return nil
	}
	for _, data := range released {
		if err := rl.send(rl.clean(data)); err != nil {
			return err
		}
	}
	if rl.rest != nil {
		if f, orig := rl.rest.Flush(); f != nil {
			if err := rl.writeSSE(f); err != nil {
				return err
			}
			rl.delivered(orig)
		}
	}
	return rl.writeSSE([]byte("[DONE]")) // also answers an empty stream properly
}

// A node's answer may hold at most streamPerChunk bytes per chunk it may send (maxChunks), 8 times
// that with logprobs, plus streamBase, and never more than maxStreamed: a streamed answer is not
// held whole, but without a bound a node could keep a client's connection and the gateway's relay
// busy with as much as max_tokens allows at the largest chunk size. An honest chunk is a few hundred
// bytes, a few KiB with 20 top logprobs.
const (
	streamPerChunk = 1 << 10
	streamBase     = 1 << 20
	maxStreamed    = 128 << 20
)

// streamBudget is the byte budget of an answer of at most maxChunks chunks.
func streamBudget(maxChunks int, logprobs bool) int {
	per := streamPerChunk
	if logprobs {
		per *= 8
	}
	if maxChunks <= 0 || maxChunks >= (maxStreamed-streamBase)/per {
		return maxStreamed
	}
	return streamBase + maxChunks*per
}

// maxBufferedTotal bounds all non-streaming answers held at once, and maxBufferedPerToken
// the share one node token can take, so one operator cannot fill it for everyone.
const (
	maxBufferedTotal    = 64 << 20
	maxBufferedPerToken = 12 << 20
)

// errGatewayBusy means the gateway itself is out of buffer space: not the node's fault.
var errGatewayBusy = errors.New("gateway busy")

func newID() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}
