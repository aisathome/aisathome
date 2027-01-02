// Connected node sessions: registration, message delivery, and cancellation.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/guard"
	"github.com/aisathome/aisathome/gateway/internal/hellolimit"
	"github.com/aisathome/aisathome/protocol"
	"github.com/coder/websocket"
)

// NodeCount returns the number of connected nodes, held ones included.
func (rs *routingState) NodeCount() int {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return len(rs.node)
}

// nodesOnline counts the connected nodes that a guard does not hold: what the public statistics
// and the health warnings call online. A held node gets no requests.
func (rs *routingState) nodesOnline() int {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	c := 0
	for _, n := range rs.node {
		if !n.routing.held {
			c++
		}
	}
	return c
}

type nodeConn struct {
	id       string
	operator string // the config token's operator, or the account's pseudonym
	token    string // to disconnect the node if its token is revoked
	account  string // the account that registered it; "" for a token from the config
	ip       string // client address it connected from (account nodes: maxNodesPerIP)
	// routing: its routing flags (nodeRouting), part of the routing state; guarded by routingState.mu, not by its own mu.
	routing  nodeRouting
	agent    string    // the node software's version from its hello ("aisathome-node/0.2.0"), "" if none or invalid
	proto    int       // the protocol version it speaks (hello's protocol_version; 1 if none)
	features []string  // of the features its hello lists, those this gateway knows (protocol.Features)
	since    time.Time // when it connected
	models   []protocol.ModelInfo
	conn     *websocket.Conn
	wmu      sync.Mutex // serialises writes
	mu       sync.Mutex
	pending  map[string]*pendingReq
	queued   atomic.Int64        // bytes of its messages queued for its requests (pendingReq.take)
	inflight int                 // slots reserved by pick, freed once the node is finished with the request (relay.free); guarded by mu
	projects map[string]int      // of inflight, the science projects' requests (share cap); guarded by mu
	work     map[string]nodeWork // the requests in flight, by id, for the operator's page (nodework.go); guarded by mu
	active   int
	paused   bool // from the last heartbeat: take no new requests; guarded by mu
	lastSeen time.Time
	closed   chan struct{}
	// realWork and realEnd: of the requests in flight, those that are not model-check probes, and when
	// the last of them ended (relay.go). The model check leaves an idle pilot alone by them
	// (modelcheck.go, pilotIdleLocked). Guarded by mu.
	realWork int
	realEnd  time.Time
	// realDone: how many of those it finished; stayWant: a model-check probe on model stayModel waits for
	// the next slot one of them frees (modelcheck.go, stayClaim), nil when none does. Guarded by mu.
	realDone  uint64
	stayWant  chan struct{}
	stayModel string
	// lastScience: the project and task of its last science request (relay.go), which a model-check
	// probe shaped like science is shown as on its operator's page (modelcheck.go). Guarded by mu.
	lastScience nodeWork
	// Pilots (connector.go): id is the pilot id. Set before the node is registered, never changed.
	pilot     string    // the pilot id; "" for a node
	connector string    // its connector
	extUser   string    // its connector user (no_chat_users)
	extHost   string    // its connector host (host holds: hostholds.go)
	deadline  time.Time // its credential's end
	// capLogged: a pilot's credit cap bound and was logged (pilotServed), once per connection.
	capLogged atomic.Bool
	// anon: a node without an account (anon.go): science only, once admitted. Set at connect, never changed.
	anon bool
}

// pendingReq is one request in flight on a node. The reader delivers messages on ch; the
// request handler closes done when it stops listening, so delivery never blocks forever.
// ended is closed when the node ends the request itself (done or error), also after the
// handler stopped listening: after a cancel that is the node saying its engine has stopped.
//
// What its queue holds is counted against three budgets (take): the request's own, its node's
// and the gateway's (maxQueuedPerReq, maxQueuedPerNode, maxQueuedTotal). A message that would
// exceed one waits while the queues drain (waitRoom); only when nothing drains for deliverGrace
// is the request given up on (slow, with why naming the budget).
type pendingReq struct {
	ch       chan protocol.Msg
	done     chan struct{}
	slow     chan struct{} // closed when the request is given up on (why says why)
	slowOnce sync.Once
	why      string // why it was given up on (giveUp); written once before slow is closed
	ended    chan struct{}
	endOnce  sync.Once

	nodeQ, totalQ *atomic.Int64 // its node's and the gateway's queued bytes; nil: not counted (tests)
	qmu           sync.Mutex
	queued        int64 // bytes of its messages in ch; guarded by qmu
	finished      bool  // its relay is gone: nothing more is counted; guarded by qmu
}

// Why a request was given up on (pendingReq.why).
const (
	whyClientSlow = "client"  // its relay took nothing for deliverGrace: the client is not reading
	whyNodeQueue  = "node"    // its node's queued messages stayed over maxQueuedPerNode
	whyGatewayQ   = "gateway" // all nodes' queued messages stayed over maxQueuedTotal
	whyBadFrame   = "frame"   // the node sent a frame for it that does not decode
)

func newPendingReq() *pendingReq {
	return &pendingReq{ch: make(chan protocol.Msg, 64), done: make(chan struct{}), slow: make(chan struct{}),
		ended: make(chan struct{})}
}

// newPending is newPendingReq for a request on n, its queue counted against n's and the gateway's
// budgets.
func (g *Gateway) newPending(n *nodeConn) *pendingReq {
	p := newPendingReq()
	p.nodeQ, p.totalQ = &n.queued, &g.qbytes
	return p
}

func (p *pendingReq) end() { p.endOnce.Do(func() { close(p.ended) }) }

// giveUp ends delivery to the request: its relay stops it (why says how), and later messages
// are dropped.
func (p *pendingReq) giveUp(why string) {
	p.slowOnce.Do(func() {
		p.why = why
		close(p.slow)
	})
}

// Budgets for node messages waiting in request queues. An honest node's chunk is a few hundred
// bytes (a few KiB with logprobs): a queue of 64 such is far below maxQueuedPerReq. Without them a
// node could make each of its requests hold 64 frames of the largest size.
const (
	maxQueuedPerReq  = 1 << 20
	maxQueuedPerNode = 4 << 20
	maxQueuedTotal   = 64 << 20
)

// queuedSize is what a queued message counts: its variable parts and the envelope.
func queuedSize(m protocol.Msg) int64 {
	return int64(len(m.Data) + len(m.Error) + len(m.Code) + len(m.Body) + 256)
}

// reserve adds n to a if the sum stays within max, atomically: readers of different nodes reserve
// from the gateway's budget at once.
func reserve(a *atomic.Int64, n, max int64) bool {
	if a == nil {
		return true
	}
	for {
		cur := a.Load()
		if cur+n > max {
			return false
		}
		if a.CompareAndSwap(cur, cur+n) {
			return true
		}
	}
}

// take counts size bytes against the budgets before a message is queued. queue is false if the
// message must not be queued: the request ended (over ""), or a budget would be exceeded (over
// names it: whyClientSlow for the request's own).
func (p *pendingReq) take(size int64) (queue bool, over string) {
	p.qmu.Lock()
	defer p.qmu.Unlock()
	switch {
	case p.finished:
		return false, ""
	case p.queued+size > maxQueuedPerReq:
		return false, whyClientSlow
	case !reserve(p.nodeQ, size, maxQueuedPerNode):
		return false, whyNodeQueue
	case !reserve(p.totalQ, size, maxQueuedTotal):
		if p.nodeQ != nil {
			p.nodeQ.Add(-size)
		}
		return false, whyGatewayQ
	}
	p.queued += size
	return true, ""
}

// level is the queued bytes of the budget over names, to see whether it drains.
func (p *pendingReq) level(over string) int64 {
	switch {
	case over == whyNodeQueue && p.nodeQ != nil:
		return p.nodeQ.Load()
	case over == whyGatewayQ && p.totalQ != nil:
		return p.totalQ.Load()
	}
	p.qmu.Lock()
	defer p.qmu.Unlock()
	return p.queued
}

// free frees n bytes from the request's queue and the budgets. Caller holds qmu.
func (p *pendingReq) free(n int64) {
	p.queued -= n
	if p.nodeQ != nil {
		p.nodeQ.Add(-n)
	}
	if p.totalQ != nil {
		p.totalQ.Add(-n)
	}
}

// give frees size bytes: a message was taken off the queue, or could not be queued after all.
func (p *pendingReq) give(size int64) {
	p.qmu.Lock()
	defer p.qmu.Unlock()
	if !p.finished {
		p.free(size)
	}
}

// took frees what m, taken off ch by the request's relay, counted.
func (p *pendingReq) took(m protocol.Msg) { p.give(queuedSize(m)) }

// finish frees what the queue still holds, once the relay stopped listening (after done is
// closed): nothing is counted for the request after this.
func (p *pendingReq) finish() {
	p.qmu.Lock()
	defer p.qmu.Unlock()
	if !p.finished {
		p.finished = true
		p.free(p.queued)
	}
}

// deliver never blocks the node's shared reader for long: if this request's client is not keeping
// up, the request is dropped rather than stalling the node's other requests and heartbeats.
// deliverGrace is how long a full request queue (64 messages, or a byte budget) may go without
// draining before the request is given up on. Without it a burst of small chunks, or a briefly
// busy gateway, was taken for a slow client (seen under the race detector, 2026-10-10); a client
// that really stopped reading still holds the node for at most this long. maxDeliverWait bounds
// the wait for a budget that drains, but too slowly for what the node sends.
const (
	deliverGrace   = 500 * time.Millisecond
	maxDeliverWait = 5 * time.Second
	drainPoll      = 2 * time.Millisecond
)

// waitRoom takes size bytes of the budgets, waiting while a full one drains: it gives up (over
// names the budget) only when that budget's level did not fall for deliverGrace, or after
// maxDeliverWait. A fast engine's burst of large chunks, read by a client that keeps up, is not
// cut short.
func (p *pendingReq) waitRoom(size int64) (queue bool, over string) {
	queue, over = p.take(size)
	if queue || over == "" {
		return queue, over
	}
	start := time.Now()
	moved, low := start, p.level(over)
	t := time.NewTicker(drainPoll)
	defer t.Stop()
	for {
		select {
		case <-p.done:
			return false, ""
		case now := <-t.C:
			if queue, over = p.take(size); queue || over == "" {
				return queue, over
			}
			if l := p.level(over); l < low {
				moved, low = now, l
			}
			if now.Sub(moved) > deliverGrace || now.Sub(start) > maxDeliverWait {
				return false, over
			}
		}
	}
}

// deliver queues m for the request; over names the budget (take) that kept it out and that the
// request was given up on for, "" if none.
func (p *pendingReq) deliver(m protocol.Msg) (over string) {
	select {
	case <-p.done:
		return ""
	case <-p.slow: // already given up on: drop at once, never hold the node again
		return ""
	default:
	}
	size := queuedSize(m)
	queue, over := p.waitRoom(size)
	if !queue {
		if over != "" {
			p.giveUp(over)
		}
		return over
	}
	select {
	case p.ch <- m:
		return ""
	case <-p.done:
		p.give(size)
		return ""
	case <-p.slow:
		p.give(size)
		return ""
	default:
	}
	t := time.NewTimer(deliverGrace)
	defer t.Stop()
	select {
	case p.ch <- m:
	case <-p.done:
		p.give(size)
	case <-t.C:
		p.give(size)
		p.giveUp(whyClientSlow)
	}
	return ""
}

func (n *nodeConn) send(ctx context.Context, m protocol.Msg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	n.wmu.Lock()
	defer n.wmu.Unlock()
	return n.conn.Write(ctx, websocket.MessageText, b)
}

func (n *nodeConn) slots(model string) int {
	for _, m := range n.models {
		if m.Name == model {
			return m.Slots
		}
	}
	return 0
}

// nodeHandshake is one node connection on its way in: who it authenticated as and its socket. The
// steps of handleNodeConnect are its methods, in the order they run; each step that turns the
// connection away closes it itself and reports false. It belongs to the connection's own goroutine:
// its fields need no lock.
type nodeHandshake struct {
	g       *Gateway
	token   string          // the bearer token or pilot credential it sent
	pl      *pilotLogin     // a pilot's login (pilot_nodes.go); nil for a node
	tok     NodeToken       // the token's record as authentication read it
	account string          // the account behind the token; "" for a token from the config
	ip      string          // the client address it connected from
	c       *websocket.Conn // set once the connection is upgraded
}

// handleNodeConnect serves a node's WebSocket connection: the handshake, step by step, then its
// messages until it ends.
func (g *Gateway) handleNodeConnect(w http.ResponseWriter, r *http.Request) {
	h := &nodeHandshake{g: g}
	// A token whose bucket is already empty is refused before authentication, which for a pilot's
	// credential reads the science database: a refused loop costs a hash and a map lookup.
	hash := keyHash(bearer(r))
	if d := g.lim.hellos.Check(hash); !d.OK {
		h.helloRefused(w, hash, d)
		return
	}
	if status, why, ok := h.authenticate(r); !ok {
		http.Error(w, why, status)
		return
	}
	if !h.helloRateOK(w) {
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	c.SetReadLimit(maxFrame)
	h.c = c
	ctx := r.Context()

	hello, ok := h.readHello(ctx)
	if !ok || !h.helloAllowed(hello) {
		return
	}
	n := h.newNode(hello)
	if err := h.welcome(ctx, n); err != nil {
		return
	}
	first := h.earlierState(n)
	if !h.pilotMarkedConnected(n) {
		return
	}
	old, flaps, ok := h.register(n, first)
	if !ok {
		return
	}
	h.capacityProbe(n)
	if h.pl != nil {
		claim := g.mc.firstClaim(n, h.recordHeld(n)) // its first slot (after the capacity probe's), before it is routable
		h.pilotReadAgain(n)
		h.probeFirst(n, claim)
	} else if h.account != "" {
		h.accountNodeReadAgain(n)
	}
	h.connected(n, old, flaps)
	h.serve(ctx, n)
}

// authenticate reads the request's token and finds who it belongs to: a pilot (its credential) or a
// node (a config token, an account's, or one without an account). Not ok: the HTTP status and text
// to answer with; the connection is not upgraded.
func (h *nodeHandshake) authenticate(r *http.Request) (status int, why string, ok bool) {
	g := h.g
	h.token = bearer(r)
	if protocol.KindOf(h.token) == protocol.KindPilotCredential { // a pilot's credential (pilot_nodes.go)
		if h.pl, status, why = g.authPilot(h.token); h.pl == nil {
			return status, why, false
		}
		h.tok, h.account = h.pl.tok, h.pl.account
	} else {
		if h.tok, h.account, ok = g.nodeAuth(h.token); !ok {
			return http.StatusUnauthorized, "unknown node token", false
		}
	}
	h.ip = g.clientIP(r)
	return 0, "", true
}

// helloRateOK takes one of the authenticated token's connection attempts (Config.NodeHellosPerMinute
// and NodeHelloBurst); over the limit it refuses the connection (helloRefused). The bucket is keyed by
// the token's hash and remembers the node id (a pilot's id) and operator, for the log.
func (h *nodeHandshake) helloRateOK(w http.ResponseWriter) bool {
	hash := keyHash(h.token)
	d := h.g.lim.hellos.Allow(hash, hellolimit.Who{Node: h.tok.NodeID, Operator: h.tok.Operator})
	if d.OK {
		return true
	}
	h.helloRefused(w, hash, d)
	return false
}

// helloRefused answers a connection over its token's limit with 429 and Retry-After, before the
// connection is upgraded: the node agent treats a failed dial as any lost connection and tries again
// with its backoff (1 s doubling to 15 s), and only 401 and 403 mark its setup as rejected. It logs at
// most once a minute per token, by its node id and operator and a short prefix of hash: never the token.
func (h *nodeHandshake) helloRefused(w http.ResponseWriter, hash string, d hellolimit.Decision) {
	g := h.g
	if d.Log {
		g.log.Info("node connection refused: too many attempts for its token", "node", d.Who.Node, "operator", d.Who.Operator,
			"token_id", hash[:12], "refused", d.Refused, "per_minute", g.cfg.NodeHellosPerMinute, "burst", g.cfg.NodeHelloBurst,
			"retry_after", d.RetryAfter)
	}
	w.Header().Set("Retry-After", strconv.Itoa(int(d.RetryAfter/time.Second)))
	http.Error(w, "too many connection attempts for this node token; try again later", http.StatusTooManyRequests)
}

// readHello reads the connection's first frame, which must be a well-formed hello.
func (h *nodeHandshake) readHello(ctx context.Context) (hello protocol.Msg, ok bool) {
	hctx, hcancel := context.WithTimeout(ctx, 10*time.Second) // a silent connection must not linger
	err := readMsg(hctx, h.c, &hello, maxHelloFrame)
	hcancel()
	if err != nil || hello.Type != protocol.TypeHello {
		h.c.Close(websocket.StatusPolicyViolation, "expected hello")
		return hello, false
	}
	if reason := validHello(hello); reason != "" {
		h.c.Close(websocket.StatusPolicyViolation, reason)
		return hello, false
	}
	return hello, true
}

// helloAllowed checks the hello against the gateway's protocol range and the token: the node id the
// token is bound to, the one model of a node without an account, and the ids reserved for others.
// These are early answers from a snapshot; register decides again under the routing lock.
func (h *nodeHandshake) helloAllowed(hello protocol.Msg) bool {
	g, c := h.g, h.c
	proto := hello.HelloVersion()
	if proto < g.cfg.NodeProtocolMin || proto > g.cfg.NodeProtocolMax {
		// After authentication: only a node with a valid token learns the range. The reason
		// fits a close frame (at most 123 bytes).
		g.log.Warn("node refused: unsupported protocol version", "node", hello.NodeID, "operator", h.tok.Operator,
			"protocol", proto, "supported", protoRange(g.cfg.NodeProtocolMin, g.cfg.NodeProtocolMax), "version", cmp.Or(cleanAgent(hello.Agent), "unknown"))
		c.Close(protocol.CloseUnsupportedProtocol, unsupportedReason(proto, g.cfg.NodeProtocolMin, g.cfg.NodeProtocolMax))
		return false
	}
	if h.tok.NodeID != "" && h.tok.NodeID != hello.NodeID {
		c.Close(websocket.StatusPolicyViolation, "this node token belongs to another node id")
		return false
	}
	if isAnon(h.account) && len(hello.Models) != 1 {
		// Admission (modelcheck.go) checks one model: a node without an account serves only that one.
		c.Close(websocket.StatusPolicyViolation, "a node without an account announces exactly one model")
		return false
	}
	if h.pl != nil {
		if why := pilotModelRefusal(nodeTierOf(h.pl.conn, h.pl.pilot.Tier), hello.Models); why != "" {
			names := make([]string, len(hello.Models))
			for i, m := range hello.Models {
				names[i] = m.Name
			}
			g.log.Warn("pilot refused: announced model is not its tier's", "pilot", h.pl.pilot.ID, "tier", h.pl.pilot.Tier, "announced", names)
			c.Close(websocket.StatusPolicyViolation, why)
			return false
		}
	}
	if h.account == "" && (validNodeID(hello.NodeID) || validPilotID(hello.NodeID)) { // the gateway assigns these to account nodes and pilots
		c.Close(websocket.StatusPolicyViolation, "node id is reserved")
		return false
	}
	if g.idReserved(h.token, hello.NodeID) {
		c.Close(websocket.StatusPolicyViolation, "node id is reserved")
		return false
	}
	return true
}

// newNode makes the connection's node from its hello. Nothing else has it yet.
func (h *nodeHandshake) newNode(hello protocol.Msg) *nodeConn {
	pl := h.pl
	n := &nodeConn{id: hello.NodeID, operator: h.tok.Operator, token: h.token, account: h.account, ip: h.ip, anon: isAnon(h.account),
		agent: cleanAgent(hello.Agent), proto: hello.HelloVersion(), features: knownFeatures(hello.Features), since: time.Now(), models: hello.Models, conn: h.c, pending: map[string]*pendingReq{}, lastSeen: time.Now(), closed: make(chan struct{})}
	if pl != nil {
		n.pilot, n.connector, n.extUser, n.deadline = pl.pilot.ID, pl.conn.ID, pl.pilot.User, pl.pilot.Deadline
		n.routing = nodeRouting{scienceOnly: pl.scienceOnly, byChoice: pl.byChoice} // n is new: nothing else set yet
		n.extHost = pl.pilot.Host
	}
	return n
}

// welcome answers the hello: the protocol version the connection speaks and the range the gateway
// accepts.
func (h *nodeHandshake) welcome(ctx context.Context, n *nodeConn) error {
	g := h.g
	return n.send(ctx, protocol.Msg{Type: protocol.TypeWelcome, GatewayID: g.cfg.GatewayID, Protocol: protocol.LegacyVersion,
		ProtocolVersion: n.proto, ProtocolMin: g.cfg.NodeProtocolMin, ProtocolMax: g.cfg.NodeProtocolMax, Features: protocol.Features()})
}

// earlierState reads what the gateway knows of the node from before this connection: first, the
// start of its probation (a pilot's account, an account's node), whether its owner has yet to
// confirm it, and whether a node without an account was admitted. n is not registered yet, so its
// routing flags are still its own; what is read here is read again once it is registered
// (pilotReadAgain, accountNodeReadAgain).
func (h *nodeHandshake) earlierState(n *nodeConn) (first time.Time) {
	g := h.g
	switch {
	case h.pl != nil:
		first = h.pl.first
	case h.account != "":
		first, n.routing.unconfirmed, _ = g.accounts.nodeLive(keyHash(h.token))
	}
	if n.anon && g.mc != nil { // admitted before (the model check keeps its record across reconnects)
		n.routing.admitted = g.mc.admitted(n)
	}
	return first
}

// pilotMarkedConnected marks a pilot's record connected, and is true for a node at once.
func (h *nodeHandshake) pilotMarkedConnected(n *nodeConn) bool {
	if h.pl == nil {
		return true
	}
	g, c := h.g, h.c
	// The record decides before the pilot is routable: one reported, ended or past its deadline
	// since authPilot may not connect. With no live connection here, a record still "connected"
	// is one whose disconnect was not written, and the pilot may continue it.
	if g.hasNode(n.id) {
		c.Close(websocket.StatusPolicyViolation, "this pilot is already connected")
		return false
	}
	if ok, err := g.sci.pilotConnected(n.pilot, n.agent, g.pilotNow()); err != nil {
		c.Close(websocket.StatusTryAgainLater, "pilot records unavailable, try again")
		return false
	} else if !ok {
		c.Close(websocket.StatusPolicyViolation, "this pilot has ended")
		return false
	}
	return true
}

// register adds the node to the routing state (routingState.register), which checks it again under
// its lock. old: the connection of the same id it replaced; flaps: quick replacements to warn about.
func (h *nodeHandshake) register(n *nodeConn, first time.Time) (old *nodeConn, flaps int, ok bool) {
	g, pl := h.g, h.pl
	old, flaps, refused, revert := g.register(n, pl != nil, first.Add(g.acfg.probation), g.cfg.MaxNodesPerToken,
		func(token string) bool { _, _, ok := g.accounts.nodeToken(token); return ok }, g.rulesFor, g.nodeHeld)
	if refused != "" {
		// A connection turned away here is closed; a pilot's record, marked connected in
		// pilotMarkedConnected, goes back to disconnected unless another connection of it holds it.
		if pl != nil && revert {
			if err := g.sci.pilotDisconnected(n.pilot, "refused", time.Now(), g.pilotNow()); err != nil {
				g.log.Error("pilot refusal not recorded", "pilot", n.pilot, "err", err)
			}
		}
		h.c.Close(websocket.StatusPolicyViolation, refused)
		return nil, 0, false
	}
	return old, flaps, true
}

// capacityProbe starts the model check's capacity probe on the registered node's first slot when one is
// due (modelcheck.go, capClaim): before a pilot is made routable, so that it is the pilot's first request.
// Waiting requests do not stop it; they wait for it, at most its deadline.
func (h *nodeHandshake) capacityProbe(n *nodeConn) {
	g := h.g
	if g.mc == nil || heldNow(g, n) {
		return
	}
	g.mc.clearHeld(n, h.recordHeld(n)) // a host's record held for an earlier pilot, whose hold is over, must not spare this one
	model, key, hold := g.mc.capClaim(n, g.nodeHeld)
	if hold != "" { // its key failed while the probe observed, and withholding counts it now
		g.holdNode(n, guard.Hit{Rule: ruleModelCheck, Why: hold}, "")
		g.mc.capHeld(n)
		return
	}
	if key == "" {
		return
	}
	g.closeMu.RLock() // Close waits for g.bg only after it set closed: no probe starts after that
	if g.closed {
		g.closeMu.RUnlock()
		releaseCheckSlot(g, n)
		g.mc.capRelease(key)
		return
	}
	g.bg.Add(1)
	g.closeMu.RUnlock()
	go func() {
		defer g.bg.Done()
		hold := g.mc.capRun(n, model, key, g.tok,
			func(raw []byte, o checkOpts) checkRun { return sendCheck(g, n, raw, o) },
			func() { releaseCheckSlot(g, n) })
		if hold != "" {
			g.holdNode(n, guard.Hit{Rule: ruleModelCheck, Why: hold}, "")
			g.mc.capHeld(n)
		}
	}()
}

// pilotReadAgain makes a registered pilot routable, or closes it, by its record, account, link and
// switch as they are now.
func (h *nodeHandshake) pilotReadAgain(n *nodeConn) {
	g := h.g
	// A report or the deadline may have ended it while it registered: dropPilot ran before the
	// socket was here to close. It is registered but not routable (registering) until the record,
	// read now that dropPilot can find the socket, says it is still connected.
	if g.pilotRegistered != nil {
		g.pilotRegistered(n.pilot)
	}
	// Its account, link and switch are read again too: authPilot's answer is from before hello.
	// The read and the write that applies it hold sweepMu, as sweepNodes does: a change saved
	// meanwhile (an opt-out of chat, a ban) is either read here or applied by the sweep that
	// follows it, which waits for this one; never overwritten by an older read.
	p, err := g.sci.pilot("", n.pilot)
	g.sweepMu.Lock()
	first, chatOn, live := g.accounts.pilotAccountState(n.account, n.connector, n.extUser)
	c := g.connector(n.connector)
	if h := g.sweepHook.Load(); h != nil { // tests: something happens between the read and the write
		(*h)()
	}
	code, why := websocket.StatusPolicyViolation, ""
	switch {
	case err != nil:
		code, why = websocket.StatusTryAgainLater, "pilot records unavailable, try again"
	case p.State != PilotConnected:
		why = "this pilot has ended"
	case !live || c == nil:
		why = "this pilot's account is closed"
	default:
		g.pilotRouted(n, first.Add(g.acfg.probation), pilotScienceOnly(c, n.extUser, chatOn), pilotByChoice(c, n.extUser, chatOn))
	}
	g.sweepMu.Unlock()
	if why != "" { // not under sweepMu: a close handshake may take seconds
		n.conn.Close(code, why)
	}
}

// accountNodeReadAgain applies to a registered account's node what its token's record says now.
func (h *nodeHandshake) accountNodeReadAgain(n *nodeConn) {
	g := h.g
	// An account's node: its first connection and whether its owner confirmed it (a linked node)
	// were read before it was in g.node. A confirmation saved since then, whose sweep ran before
	// the node was here, would wait for the next periodic sweep. They are read again now, with
	// the write under sweepMu as sweepNodes does: a later change is applied by the sweep that
	// follows it. A token revoked meanwhile is left to that sweep (it drops the node).
	g.sweepMu.Lock()
	first, unconfirmed, live := g.accounts.nodeLive(keyHash(h.token))
	if h := g.sweepHook.Load(); h != nil { // tests: something happens between the read and the write
		(*h)()
	}
	if live {
		g.setAccountNode(n, first.Add(g.acfg.probation), unconfirmed)
	}
	g.sweepMu.Unlock()
}

// connected finishes a registration: the connection it replaced is closed, waiting requests are
// woken, and the connection is logged and counted.
func (h *nodeHandshake) connected(n, old *nodeConn, flaps int) {
	g := h.g
	if old != nil && old.conn != nil { // reconnect replaces the stale connection; its close handshake may stall
		old.conn.Close(websocket.StatusGoingAway, "replaced by new connection")
	}
	g.signal() // waiting requests may now find a slot
	g.log.Info("node connected", "node", n.id, "operator", n.operator, "models", len(n.models), "version", cmp.Or(n.agent, "unknown"),
		"protocol", n.proto, "features", n.features, "anonymous", n.anon)
	g.noteAnonSeen(n)
	if h.account != "" && h.pl == nil { // an account's node or one without an account (pilots and config tokens are not counted)
		g.noteFirstConnect(n)
	}
	if flaps > 0 {
		g.log.Warn("node connections keep replacing each other: two clients may be running with the same node token and id",
			"node", n.id, "operator", n.operator, "replaced", flaps, "same_address", old.ip == n.ip)
	}
}

// serve reads the registered node's messages until its connection ends, then unregisters it; a
// pilot's record is marked disconnected first.
func (h *nodeHandshake) serve(ctx context.Context, n *nodeConn) {
	g := h.g
	defer func() {
		g.unregister(n)
		close(n.closed)
		g.signal()
		// In-flight requests see n.closed and fail over or report the error themselves.
		g.log.Info("node disconnected", "node", n.id)
		g.noteAnonSeen(n)
	}()
	err := g.readLoop(ctx, n)
	if h.pl != nil {
		reason := pilotClose(err)
		if err := g.sci.pilotDisconnected(n.pilot, reason, n.since, g.pilotNow()); err != nil {
			g.log.Error("pilot disconnect not recorded", "pilot", n.pilot, "err", err)
		}
		g.bufByTok.Delete(h.token) // a pilot's credential never comes back after its end; nothing to keep
		g.speeds.forget(n.pilot)
		g.log.Info("pilot disconnected", "pilot", n.pilot, "reason", reason)
	}
}

// idReserved is idReservedLocked with mu taken.
func (rs *routingState) idReserved(token, id string) bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.idReservedLocked(token, id)
}

// hasNode reports whether a node of that id is connected.
func (rs *routingState) hasNode(id string) bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.node[id] != nil
}

// register adds n to the node map, replacing old, the connection of the same id and token, unless a
// check made at registration turns n away: why says why, and revert whether a pilot's record goes back
// to disconnected. Reload, a revocation or a ban may have changed the token while the node said hello: it
// decides with the token as it is now, under the same lock hold that registers the node. pilot: n is a
// pilot, whose record was checked when it was marked connected; probEnd: when the probation of a pilot
// or an account's node ends; maxPerToken: Config.MaxNodesPerToken. flaps: quick replacements to warn
// about (noteReplaceLocked).
//
// It reads the accounts side with mu held (the lock order at routingState): tokenLive, whether an
// account's node token is still valid; rules, the node's chat rules (Gateway.rulesFor); held, whether a
// guard holds the node (Gateway.nodeHeld).
func (rs *routingState) register(n *nodeConn, pilot bool, probEnd time.Time, maxPerToken int,
	tokenLive func(token string) bool, rules func(account string, tok NodeToken) nodeRules,
	held func(id string) bool) (old *nodeConn, flaps int, why string, revert bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	token, account := n.token, n.account
	var still bool
	switch {
	case pilot: // its record was checked when it was marked connected
		still = true
		n.routing.probEnd = probEnd
	case account == "":
		var cur NodeToken
		cur, still = rs.tokens[token]
		still = still && (cur.NodeID == "" || cur.NodeID == n.id)
		n.operator = cur.Operator
	default:
		still = tokenLive(token)
		n.routing.probEnd = probEnd
	}
	if !still || rs.idReservedLocked(token, n.id) {
		return nil, 0, "node token revoked or changed", true
	}
	n.routing.rules = rules(account, rs.tokens[token])
	old = rs.node[n.id]
	if old != nil && old.token != token { // only the node's own token may replace it
		return nil, 0, "node id is in use", false
	}
	if old != nil && pilot { // a pilot's credential serves one connection at a time
		return nil, 0, "this pilot is already connected", false // the live one holds the record
	}
	if old == nil && rs.connectionsLocked(token) >= maxPerToken {
		return nil, 0, "too many nodes for this token", true
	}
	if account != "" && !n.anon && rs.nodesFromLocked(n.ip, n.id, false) >= maxNodesPerIP {
		return nil, 0, fmt.Sprintf("at most %d nodes per address", maxNodesPerIP), true
	}
	if n.anon && rs.nodesFromLocked(n.ip, n.id, true) >= maxAnonPerIP {
		return nil, 0, fmt.Sprintf("at most %d nodes without an account per address; sign in to add more", maxAnonPerIP), true
	}
	n.routing.held = held(n.id)
	n.routing.registering = pilot
	rs.node[n.id] = n
	now := time.Now()
	if old != nil {
		flaps = rs.noteReplaceLocked(n.id, old.since, now)
	}
	for name, last := range rs.known { // forget models nobody has offered for a long time
		if now.Sub(last) > knownFor {
			delete(rs.known, name)
		}
	}
	rs.rememberLocked(n.models, now)
	return old, flaps, "", false
}

// pilotRouted makes a registered pilot routable (registering ends), with its record read again: when
// its probation ends and whether it serves only science (byChoice: by its account's choice alone).
func (rs *routingState) pilotRouted(n *nodeConn, probEnd time.Time, scienceOnly, byChoice bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	n.routing.probEnd, n.routing.scienceOnly, n.routing.byChoice = probEnd, scienceOnly, byChoice
	n.routing.registering = false
}

// setAccountNode applies what was read again of a registered account's node: when its probation ends
// and whether its owner has yet to confirm it.
func (rs *routingState) setAccountNode(n *nodeConn, probEnd time.Time, unconfirmed bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	n.routing.probEnd, n.routing.unconfirmed = probEnd, unconfirmed
}

// unregister removes n from the node map, unless a newer connection of its id replaced it there, and
// keeps its models "known" for a while after its last node leaves.
func (rs *routingState) unregister(n *nodeConn) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.node[n.id] == n {
		delete(rs.node, n.id)
		delete(rs.flaps, n.id)
	}
	rs.rememberLocked(n.models, time.Now())
}

// Two clients with one node token and id replace each other's connection in turn, each
// reconnecting after it is replaced (staging, 2026-10-20). A connection replaced within
// flapWindow of connecting counts as quick; flapCount quick replacements in a row log a
// warning, at most once per flapQuiet per node id.
const (
	flapWindow = 2 * time.Minute
	flapCount  = 3
	flapQuiet  = 10 * time.Minute
)

type flapState struct {
	quick  int       // quick replacements since the last warning
	warned time.Time // last warning
}

// noteReplaceLocked records that node id's connection from oldSince was replaced now, and
// returns how many quick replacements to warn about (0: no warning). Caller holds rs.mu.
func (rs *routingState) noteReplaceLocked(id string, oldSince, now time.Time) int {
	f := rs.flaps[id]
	if now.Sub(oldSince) >= flapWindow { // it had lasted: an ordinary reconnect
		if f != nil {
			f.quick = 0
		}
		return 0
	}
	if f == nil {
		f = &flapState{}
		rs.flaps[id] = f
	}
	f.quick++
	if f.quick < flapCount || (!f.warned.IsZero() && now.Sub(f.warned) < flapQuiet) {
		return 0
	}
	n := f.quick
	f.quick, f.warned = 0, now
	return n
}

// agentRe is what a node's software version may look like ("aisathome-node/0.2.0",
// "aisathome-node/dev"); anything else is not recorded.
var agentRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+/-]{0,63}$`)

func cleanAgent(s string) string {
	if agentRe.MatchString(s) {
		return s
	}
	return ""
}

// idReservedLocked reports whether node id is bound to a token other than token: such an id
// cannot be squatted. Caller holds rs.mu.
func (rs *routingState) idReservedLocked(token, id string) bool {
	for t, other := range rs.tokens {
		if t != token && other.NodeID == id {
			return true
		}
	}
	return false
}

// readLoop reads a node's messages until the connection ends: heartbeats update its state,
// answers go to the requests waiting for them.
func (g *Gateway) readLoop(ctx context.Context, n *nodeConn) error {
	c := n.conn
	badFrames := 0
	for {
		rctx, cancel := context.WithTimeout(ctx, g.cfg.HeartbeatTimeout)
		_, b, err := c.Read(rctx)
		cancel()
		if err != nil {
			return err
		}
		var m protocol.Msg
		if json.Unmarshal(b, &m) != nil {
			// A frame that does not decode may have been a piece of an answer: the request it was
			// for fails, so that a later done cannot end that answer as complete with a gap. It
			// names its request if the envelope decoded that far; otherwise every request in flight
			// on the node fails. The node stays, unless such frames keep coming.
			if badFrames++; badFrames > 10 {
				c.Close(websocket.StatusPolicyViolation, "malformed frames")
				return nil
			}
			var hit []*pendingReq
			n.mu.Lock()
			for id, p := range n.pending {
				if m.ReqID == "" || id == m.ReqID {
					hit = append(hit, p)
				}
			}
			n.mu.Unlock()
			for _, p := range hit {
				p.giveUp(whyBadFrame)
			}
			if len(hit) > 0 {
				g.log.Warn("node sent a frame that does not decode; failing its request", "node", n.id, "requests", len(hit))
			}
			continue
		}
		badFrames = 0
		if m.Type == protocol.TypeChunk && len(m.Data) > maxChunkBytes {
			c.Close(websocket.StatusPolicyViolation, "chunk too large")
			return nil
		}
		if len(b) > frameLimit(m.Type) {
			g.log.Warn("node sent a frame too large for its type", "node", n.id, "type", cleanType(m.Type), "bytes", len(b))
			c.Close(websocket.StatusPolicyViolation, "frame too large")
			return nil
		}
		m = queuedMsg(m)
		n.mu.Lock()
		n.lastSeen = time.Now()
		resumed := false
		if m.Type == protocol.TypeHeartbeat {
			n.active = m.Active
			resumed = n.paused && !m.Paused
			n.paused = m.Paused
		}
		p := n.pending[m.ReqID]
		n.mu.Unlock()
		if resumed {
			g.signal() // waiting requests may use it again
		}
		if p != nil && (m.Type == protocol.TypeDone || m.Type == protocol.TypeError) {
			p.end()
		}
		if p != nil && (m.Type == protocol.TypeChunk || m.Type == protocol.TypeDone || m.Type == protocol.TypeError) {
			// outside the lock: a slow client must not block other requests
			if over := p.deliver(m); over != "" {
				g.log.Warn("request queue budget exceeded; giving up on the request", "node", n.id, "req", m.ReqID, "budget", over)
			}
		}
	}
}

// maxCtx bounds the context a node may announce.
const maxCtx = 4 << 20

// maxChunkBytes bounds one streamed chunk (a token or a few, plus JSON framing). Larger
// frames are a malicious or broken node; they would let one request pin gigabytes.
const maxChunkBytes = 64 << 10

// Frame limits, by type, checked before anything is queued: a frame is a chunk's data and a small
// envelope, or a few fields. maxFrame is the connection's read limit (no frame of any type is
// larger: the connection is closed); a frame larger than its type's limit closes it too. An error
// frame may be larger than the other control frames (older nodes passed an engine's error text
// on), but only its first maxErrorText bytes are kept.
const (
	maxChunkFrame   = maxChunkBytes + 4<<10
	maxFrame        = maxChunkFrame
	maxHelloFrame   = 32 << 10 // 16 models of 8 roles fit in well under 10 KiB
	maxErrorFrame   = 16 << 10
	maxControlFrame = 4 << 10 // heartbeat, done (about 100 bytes) and any other type
	maxErrorText    = 2 << 10
	maxErrorCode    = 64 // bytes of an error's code kept (protocol.Code...)
)

// frameLimit is the largest frame of type typ a node may send.
func frameLimit(typ string) int {
	switch typ {
	case protocol.TypeChunk:
		return maxChunkFrame
	case protocol.TypeError:
		return maxErrorFrame
	}
	return maxControlFrame
}

// queuedMsg is m with only what a request's relay reads of its type: a queued message holds no
// more than its frame's useful part.
func queuedMsg(m protocol.Msg) protocol.Msg {
	q := protocol.Msg{Type: m.Type, ReqID: m.ReqID, Active: m.Active, Paused: m.Paused}
	switch m.Type {
	case protocol.TypeChunk:
		q.Data = m.Data
	case protocol.TypeDone:
		q.Usage = m.Usage
	case protocol.TypeError:
		q.Error = m.Error
		if len(q.Error) > maxErrorText {
			q.Error = strings.Clone(q.Error[:maxErrorText]) // a copy: the slice would keep the whole text
		}
		q.Code, q.Status = m.Code, m.Status
		if len(q.Code) > maxErrorCode { // no known code is that long: still unknown, and small
			q.Code = strings.Clone(q.Code[:maxErrorCode])
		}
	}
	return q
}

// cleanType is a frame's type for the log: one of the protocol's, or "other".
func cleanType(t string) string {
	switch t {
	case protocol.TypeHello, protocol.TypeHeartbeat, protocol.TypeChunk, protocol.TypeDone, protocol.TypeError:
		return t
	}
	return "other"
}

// maxSlots bounds the slots a node may announce for a model. The reference node runs its engine
// with one (node/setup EngineSlots), and an engine serves one or two requests per GPU at speed;
// each slot is a request whose answer the gateway relays and buffers.
const maxSlots = 8

// connectionsLocked counts connected nodes using token. Caller holds rs.mu.
func (rs *routingState) connectionsLocked(token string) int {
	c := 0
	for _, n := range rs.node {
		if n.token == token {
			c++
		}
	}
	return c
}

// validHello bounds what a node may announce, so one node cannot bloat routing state.
func validHello(h protocol.Msg) string {
	if h.NodeID == "" || len(h.NodeID) > 64 {
		return "node id must be 1-64 characters"
	}
	if len(h.Models) == 0 || len(h.Models) > 16 {
		return "a node announces 1-16 models"
	}
	for _, m := range h.Models {
		if m.Name == "" || len(m.Name) > 128 || len(m.Roles) > 8 || m.Slots < 1 || m.Slots > maxSlots || m.Ctx < 0 || m.Ctx > maxCtx {
			return "invalid model announcement"
		}
		for _, r := range m.Roles {
			if r == "" || len(r) > 32 {
				return "invalid role"
			}
		}
	}
	return ""
}

// cancelOnNode tells a node to stop a request, without waiting long on a stuck connection.
func cancelOnNode(n *nodeConn, reqID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = n.send(ctx, protocol.Msg{Type: protocol.TypeCancel, ReqID: reqID})
}

// readMsg reads one frame of at most max bytes.
func readMsg(ctx context.Context, c *websocket.Conn, m *protocol.Msg, max int) error {
	_, b, err := c.Read(ctx)
	if err != nil {
		return err
	}
	if len(b) > max {
		return errFrameTooLarge
	}
	return json.Unmarshal(b, m)
}

var errFrameTooLarge = errors.New("frame too large")

// unsupportedReason is the close reason for a node whose protocol version the gateway does
// not accept: what the volunteer should do, in at most 123 bytes.
func unsupportedReason(proto, lo, hi int) string {
	what := "update the node agent"
	if proto > hi {
		what = "this gateway does not speak it yet"
	}
	return fmt.Sprintf("node protocol version %d not supported (gateway supports %s): %s", proto, protoRange(lo, hi), what)
}

func protoRange(lo, hi int) string {
	if lo == hi {
		return fmt.Sprint(lo)
	}
	return fmt.Sprintf("%d-%d", lo, hi)
}

// NodeProtocol returns the protocol version a connected node speaks (false: not connected).
func (rs *routingState) NodeProtocol(id string) (int, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	n := rs.node[id]
	if n == nil {
		return 0, false
	}
	return n.proto, true
}
