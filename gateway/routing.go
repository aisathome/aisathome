// Node eligibility, capacity selection, and request queueing.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"sync/atomic"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

// knownFor is how long a model or role counts as "recently served", so that requests for it
// wait for a node instead of failing as unknown.
const knownFor = 24 * time.Hour

// startupGrace: right after a (re)start the gateway knows no models yet while its nodes
// reconnect, so while no node is connected, requests for any model wait instead of
// failing as unknown.
const startupGrace = 2 * time.Minute

// maxKnown caps the model and role names remembered for "temporarily unavailable" answers:
// nodes announce names, and a token reconnecting with fresh ones must not grow memory.
const maxKnown = 512

// rememberLocked records that models (and their roles) were offered at now. Caller holds rs.mu.
func (rs *routingState) rememberLocked(models []protocol.ModelInfo, now time.Time) {
	for _, m := range models {
		for _, name := range append([]string{m.Name}, m.Roles...) {
			if _, ok := rs.known[name]; ok || len(rs.known) < maxKnown {
				rs.known[name] = now
			}
		}
	}
}

// signal wakes requests waiting for capacity.
func (rs *routingState) signal() {
	rs.mu.Lock()
	close(rs.wake)
	rs.wake = make(chan struct{})
	rs.mu.Unlock()
}

// route is the placement policy of one request: the model or role, and which nodes may see
// it. exclude holds the ids of nodes that already failed this request: a node that reconnected
// is the same node, and does not get it again either (redo.go).
type route struct {
	want        string
	model       string // only nodes serving this model name: the session's (session.go); "" = any serving want
	pii         string // the kind of personal data found (privacy.PIIKind): only the requester's own nodes; "" = none
	ownOnlyMode bool   // the operator's emergency switch (RoutingOwnOnly): only the requester's own nodes
	// ownOnlyNow is the switch as the gateway knows it now (Gateway.ownOnlyNow), for a request that
	// waits: turned on meanwhile, it keeps a stranger's node from the request too. nil: ownOnlyMode alone.
	ownOnlyNow *atomic.Bool
	// nodePref is the requesting account's "Where your requests run" (a NodePref* string), read again under
	// the routing lock before every pick (refreshPref) and set there by a save (setNodePref): a request
	// that waits follows a change saved meanwhile. nil: no account (preferSelf and onlySelf alone).
	nodePref   *atomic.Value
	operator   string // only nodes of this operator ("" = any), e.g. a key's or front end's only_operator
	self       string // the requesting account's operator name: its own nodes (own) may see anything it sends
	acct       string // the requesting account ("" = none), to name its own nodes in errors
	onlySelf   bool   // only the requester's own nodes (past its budget; its preference: nodePref), on top of operator
	preferSelf bool   // try the requester's own nodes first (besides an account's nodePref)
	tools      bool   // the request defines tools (an agent)
	consent    bool   // requests with tools may reach other people's nodes: a config key's volunteer_agents, or an account key whose account allows other people's nodes (keyAccount; then consentPref)
	need       int    // context tokens: estimated prompt plus max_tokens
	needMin    int    // prompt plus minOutputRoom: enough when no node fits need
	exclude    map[string]bool
	// avoid holds the ids of nodes that failed the prompt this request repeats or continues, lately
	// (redo.go): tried only when no other node is free, unlike exclude.
	avoid map[string]bool
	// For sticky routing: the requester (as the prefix cache keys it) and the block hashes of
	// the rendered conversation. Empty: no preference.
	who  string
	conv []uint64
	// Priority (project.go): the workload class, and for science the project and its cap on
	// the share of nodes.
	class   string
	project string
	share   float64
	// pilotProbationOK: the project's agents may use pilots of accounts still in probation, and nodes
	// without an account (admitted by the model check, anon.go) in theirs (Project.PilotProbationOK).
	pilotProbationOK bool
	// rules: the chat rules apply to this gateway (chatrules.go).
	rules bool
	// consentPref: consent is an account key's, which follows the account's "Where your requests run"
	// (anything but "Only my nodes"): read from nodePref as it is now (consents), not as at authentication.
	consentPref bool
	// anyServe: ignore what nodes' operators chose to serve (nodeRules.science; a pilot's byChoice). Only for working out why
	// no node may take a request (serveBlocked), never for placing one.
	anyServe bool
	// afterPick, in tests only, runs after each pick of pickWait that found no node: a test makes
	// something happen exactly between that pick and pickWait's decisions after it.
	afterPick func()
	// minCtx: the project's min_node_ctx. A request for a role reaches only models with at least this
	// context (or none announced); one that names the model itself is not held to it. 0 = no floor.
	minCtx int
}

// forProject makes rt a request of project p: science, within p's share of the nodes, and on pilots
// in probation if p lets its agents use them. Placement (api.go) and every count of the nodes that
// may run p's work (scienceRoute) take p's rules from here.
func (rt *route) forProject(p *Project) *route {
	rt.class, rt.project, rt.share, rt.pilotProbationOK = ClassScience, p.ID, p.MaxNodeShare, p.PilotProbationOK
	rt.minCtx = p.MinNodeCtx
	return rt
}

// clearsFloor reports whether model m has the context rt's project asks of a node (min_node_ctx): a
// model that announces none is assumed to, as in fits.
func (rt *route) clearsFloor(m protocol.ModelInfo) bool {
	return rt.minCtx <= 0 || m.Ctx == 0 || m.Ctx >= rt.minCtx
}

// nodeClearsFloor reports whether any of n's models has the context rt's project asks of a node, for
// the counts of the nodes that may run its work (they ask for no model). Caller holds g.mu.
func (rt *route) nodeClearsFloor(n *nodeConn) bool { return rt.floorSlots(n) > 0 }

// floorSlots is how many of rt's project's requests n can run at once: the most slots of a model of n
// with the context the project asks of a node (nodeSlots without a floor). Caller holds g.mu.
func (rt *route) floorSlots(n *nodeConn) int {
	s := 0
	for _, m := range n.models {
		if rt.clearsFloor(m) {
			s = max(s, m.Slots)
		}
	}
	return s
}

// scienceRoute is the route of one of p's agent requests (with tools), as the counts of the nodes
// that may run its work see it (pressureNow, scienceDemand): volunteer nodes only with p's agent_ok,
// and ownOnly the emergency switch. Each caller keeps its own counting rules.
func scienceRoute(p *Project, ownOnly bool) *route {
	return (&route{tools: true, consent: p.AgentOK, ownOnlyMode: ownOnly}).forProject(p)
}

// usable reports whether n could serve rt now if it had a free slot: allowed, not paused,
// offering the model with at least threshold context (needMin: the request's smallest; the
// placement uses thresholdLocked). Caller holds g.mu.
func (rt *route) usable(n *nodeConn, now time.Time, threshold int) bool {
	if !rt.allows(n, now) {
		return false
	}
	n.mu.Lock()
	paused := n.paused
	n.mu.Unlock()
	if paused {
		return false
	}
	for _, m := range n.models {
		if rt.offers(m) && fits(m, threshold) {
			return true
		}
	}
	return false
}

// yieldsLocked returns whether rt must leave n to a request of a higher class that is looking
// for a node now (registered by pickWait) and could use it: a lower class never takes a node
// that a waiting higher class could have. "Could use" is judged at the waiting request's own
// placement threshold (thresholdLocked): a chat that waits for a node with its full context
// does not hold back a smaller node it would not take. Caller holds rs.mu.
func (rs *routingState) yieldsLocked(rt *route, now time.Time) func(*nodeConn) bool {
	rank := classRank(rt.class)
	type waiter struct {
		rt        *route
		threshold int
	}
	var higher []waiter
	for w := range rs.waiting {
		if classRank(w.class) > rank {
			higher = append(higher, waiter{w, rs.thresholdLocked(w, now)})
		}
	}
	if len(higher) == 0 {
		return func(*nodeConn) bool { return false }
	}
	return func(n *nodeConn) bool {
		for _, w := range higher {
			if w.rt.usable(n, now, w.threshold) {
				return true
			}
		}
		return false
	}
}

// shareOKLocked returns whether a science request may take n under its project's cap on the
// share of nodes: a node already serving the project adds nothing; another one only while the
// project occupies fewer than its cap of the nodes that may serve the request. Caller holds rs.mu.
func (rs *routingState) shareOKLocked(rt *route, now time.Time) func(*nodeConn) bool {
	if rt.project == "" || rt.share <= 0 || rt.share >= 1 {
		return func(*nodeConn) bool { return true }
	}
	pool, mine := 0, 0
	for _, n := range rs.node {
		busy := n.projectLoad(rt.project) > 0
		if busy {
			mine++ // counted even if the route no longer allows it (excluded after a failure)
		}
		if busy || rt.usable(n, now, rt.needMin) {
			pool++
		}
	}
	limit := shareCap(rt.share, pool)
	return func(n *nodeConn) bool { return n.projectLoad(rt.project) > 0 || mine < limit }
}

// projectLoad is the number of the project's requests on n.
func (n *nodeConn) projectLoad(project string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.projects[project]
}

// own reports whether n is the requester's own node: a standalone node registered to the requesting
// account. Not a pilot: the connector binds it to the account, and a connector (or its host) could bind
// a stranger's machine. Not a linked node its owner has not confirmed yet: a code someone else sent may
// have linked a stranger's machine (nodelink.go).
// Called with the routing lock held (n.routing); takes no lock itself.
func (rt *route) own(n *nodeConn) bool {
	return rt.self != "" && n.operator == rt.self && n.pilot == "" && !n.routing.unconfirmed
}

// isOwn is rt.own(n) under mu, for a caller that holds no lock: own reads n.routing, which the
// sweep writes (a linked node confirmed or not), so reading it unlocked is a data race.
func (rs *routingState) isOwn(rt *route, n *nodeConn) bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rt.own(n)
}

// routeAllows reports whether rt's request could be placed on n now (usable, at its smallest context),
// under the routing lock: a replay check sends a request again only to a node it could have gone to
// (replay.go). False without a route.
func (rs *routingState) routeAllows(rt *route, n *nodeConn) bool {
	if rt == nil {
		return false
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rt.usable(n, time.Now(), rt.needMin)
}

// allows reports whether n may see the request, ignoring context and free slots. Every node is
// untrusted (since 2026-11-20); the one exception is the requester's own node, which
// sees nothing the requester did not send itself, so it may get the requester's personal data too: one's
// own data on one's own machine.
// Called with the routing lock held (n.routing); takes no lock itself.
func (rt *route) allows(n *nodeConn, now time.Time) bool {
	switch {
	case rt.exclude[n.id] || n.routing.held:
		return false
	case n.anon && (rt.class != ClassScience || !n.routing.admitted):
		return false // a node without an account: science only, and only once the model check admitted it (anon.go)
	case n.pilot != "" && (n.routing.registering || !now.Before(n.deadline) || (n.routing.scienceOnly && rt.class != ClassScience && !(rt.anyServe && n.routing.byChoice))):
		return false // a pilot still registering, past its deadline, or without chat (connector.go; anyServe: its account's choice aside)
	case rt.operator != "" && n.operator != rt.operator:
		return false
	case rt.own(n):
		return true
	case rt.selfOnly() || rt.ownOnly() || rt.pii != "":
		return false // personal data, the emergency switch or the requester's choice: its own nodes only
	case rt.gatedBy(n):
		return false // the chat rules (chatrules.go): its operator has not accepted the operator terms
	case rt.tools: // agents on volunteer nodes: consent, and the node's account past probation
		return rt.consents() && (!now.Before(n.routing.probEnd) || ((n.pilot != "" || n.anon) && rt.pilotProbationOK))
	}
	return true
}

// selfOnly reports whether rt goes only to the requester's own nodes: past its budget, or by its
// account's choice as last read (nodePref).
func (rt *route) selfOnly() bool {
	return rt.onlySelf || rt.nodePrefIs(NodePrefOnly)
}

// consents reports whether rt's requests with tools may reach other people's nodes: an account key's
// consent as its account's setting is now (consentPref), else consent.
func (rt *route) consents() bool {
	if rt.consentPref && rt.nodePref != nil {
		return !rt.nodePrefIs(NodePrefOnly)
	}
	return rt.consent
}

// prefersSelf reports whether rt tries the requester's own nodes first.
func (rt *route) prefersSelf() bool {
	return rt.preferSelf || rt.nodePrefIs(NodePrefOwn)
}

// nodePrefIs reports whether rt's account's "Where your requests run", as last read, is pref.
func (rt *route) nodePrefIs(pref string) bool {
	return rt.nodePref != nil && rt.nodePref.Load() == pref
}

// refreshPref reads the requesting account's "Where your requests run" again, for a request about to
// look for a node. It reads and stores under the routing lock, as setNodePref stores: a save either
// comes after this read (and its setNodePref, after its write, overwrites what this stored) or before
// it (and this reads it), so the pick that follows never uses a setting older than a finished save.
// Lock order: routingState.mu, then the store (as rulesFor).
func (rs *routingState) refreshPref(rt *route, accounts *AccountStore) {
	if rt.nodePref == nil || rt.acct == "" || accounts == nil {
		return
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rt.nodePref.Store(accounts.nodePref(rt.acct))
}

// mayUse reports whether rt may still see node n (route.allows, under the routing lock): a preempted
// slot (sciRun) on a node rt may no longer use, since "Only my nodes" was saved, keeps rt no longer.
func (rs *routingState) mayUse(rt *route, n *nodeConn) bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rt.allows(n, time.Now())
}

// setNodePref gives account's waiting requests its "Where your requests run" as the store holds it now,
// read under the routing lock (after the save's write: see refreshPref), and wakes them: "Only my nodes"
// holds at their next pick, and a looser setting may let one go now. Reading the store here, not taking
// the value a handler saved, keeps two saves from publishing out of order: whichever comes last reads
// the newest.
func (rs *routingState) setNodePref(account string, accounts *AccountStore) {
	rs.mu.Lock()
	pref := accounts.nodePref(account)
	for rt := range rs.waiting {
		if rt.acct == account && rt.nodePref != nil {
			rt.nodePref.Store(pref)
		}
	}
	rs.mu.Unlock()
	rs.signal()
}

// ownOnly reports whether the emergency switch keeps rt on its sender's own nodes.
func (rt *route) ownOnly() bool {
	return rt.ownOnlyMode || (rt.ownOnlyNow != nil && rt.ownOnlyNow.Load())
}

// minOutputRoom is the room for the answer that a node's context must leave when no node
// fits the request's full max_tokens: llama-server ends an answer at the end of the context
// (finish_reason "length") rather than failing, so a large max_tokens alone must not make a
// request unservable.
const minOutputRoom = 4096

// countSlots is how many prompts are counted at once. Counting comes before the request has a
// node, so anyone with a key can ask for it: real text costs 30 MB/s, but a run of letters as
// long as a whole body (8 MiB) takes 3 s and about 270 MiB. The others wait, as the budget for
// request bodies bounds how many there are.
const countSlots = 4

// countPrompt counts cp's tokens for routing, and for credit after it.
func (g *Gateway) countPrompt(cp *convPrint) {
	if g.tok == nil {
		return
	}
	g.counting <- struct{}{}
	defer func() { <-g.counting }()
	cp.ids = g.tok.Encode(cp.prompt)
}

// promptEstimate is the context a rendered prompt takes on a node, in tokens.
//
// With a tokenizer it is the gateway's own count of the rendered prompt, which on 713 real
// requests (up to 114,070 tokens) was never under llama-server's count and at most 47 over.
// The margin of 1% and 16 tokens covers what the rendering leaves out (an image counts as its
// markers); a request that still overflows has minOutputRoom left before the node refuses it.
//
// Without one it is bytes/3 of the same text, safe rather than near: real sessions run 3.1-3.7
// bytes per token (non-ASCII Lean), English nearer 4, CJK about 3.
func promptEstimate(cp *convPrint) int {
	if cp.ids != nil {
		return len(cp.ids) + len(cp.ids)/100 + 16
	}
	return len(cp.prompt)/3 + 16
}

// setPrompt sets the context the request needs from its rendered prompt and max_tokens.
func (rt *route) setPrompt(cp *convPrint, maxTokens int) {
	prompt := promptEstimate(cp)
	rt.need, rt.needMin = prompt+maxTokens, prompt+min(maxTokens, minOutputRoom)
}

// fits reports whether model m has context for the request at threshold (0 = no need given).
// A node that announces no context is assumed to fit; it reports an overflow if not.
func fits(m protocol.ModelInfo, threshold int) bool {
	return threshold == 0 || m.Ctx == 0 || m.Ctx >= threshold
}

// serves reports whether m offers the model or role want.
func serves(m protocol.ModelInfo, want string) bool { return m.Name == want || contains(m.Roles, want) }

// offers reports whether m may serve rt: it offers the model or role asked for, it is the
// session's model if the request continues a session, and for a role it has the context the
// request's project asks of a node (min_node_ctx). A request that names m itself chose it.
func (rt *route) offers(m protocol.ModelInfo) bool {
	return serves(m, rt.want) && (rt.model == "" || m.Name == rt.model) && (m.Name == rt.want || rt.clearsFloor(m))
}

// thresholdLocked is the context the request needs on this network now: need if any allowed
// node that is not paused fits it, otherwise needMin. A paused node (held ones are not
// allowed) may stay paused for hours: waiting for its larger context would time out while a
// smaller node could answer. Caller holds rs.mu.
func (rs *routingState) thresholdLocked(rt *route, now time.Time) int {
	if rt.need == 0 {
		return 0
	}
	for _, n := range rs.node {
		n.mu.Lock()
		paused := n.paused
		n.mu.Unlock()
		if paused || !rt.allows(n, now) {
			continue
		}
		for _, m := range n.models {
			if rt.offers(m) && fits(m, rt.need) {
				return rt.need
			}
		}
	}
	return rt.needMin
}

// pick chooses an allowed node serving the requested model or role, with enough context and
// a free slot: the requester's own nodes first if it prefers them, then nodes whose operator
// is under its share (or that hold this very conversation, already counted for it), then
// any. Within each of these steps the node that holds the longest prefix of this conversation
// for this requester comes first (stickyOrder), then the others round-robin. Nodes the route
// avoids (a node that failed this prompt lately, redo.go) come only after all of that found
// none. It returns the node and the local model name.
func (g *Gateway) pick(rt *route) (*nodeConn, string) {
	now := time.Now()
	var hits map[string]prefixHit
	var key uint64
	if g.pcache != nil && rt.who != "" {
		hits = g.pcache.held(rt.who, rt.conv, now) // its own lock, not under the routing lock
		key = g.pcache.convKey(rt.who, rt.conv)
	}
	return g.place(rt, now, hits, key, g.log)
}

// place is pick's choice, made in one hold of the routing lock: hits are the nodes that hold a prefix
// of rt's conversation and key is its convKey (the share cap's), both read by pick at now before the
// lock; log takes the debug line on where it went.
func (rs *routingState) place(rt *route, now time.Time, hits map[string]prefixHit, key uint64, log *slog.Logger) (*nodeConn, string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	ids := make([]string, 0, len(rs.node))
	for id := range rs.node {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	sticky := stickyOrder(hits, rs.node)
	threshold := rs.thresholdLocked(rt, now)
	take := func(n *nodeConn) (string, bool) {
		for _, m := range n.models {
			if !rt.offers(m) || !fits(m, threshold) {
				continue
			}
			// Reserve the slot here, under the lock: checking now and registering the
			// request later lets concurrent requests oversubscribe the node.
			n.mu.Lock()
			free := n.inflight < m.Slots && !n.paused // the volunteer paused it
			if free {
				n.inflight++
				if rt.project != "" { // freed with the slot (relay.free)
					if n.projects == nil {
						n.projects = map[string]int{}
					}
					n.projects[rt.project]++
				}
			}
			n.mu.Unlock()
			if free {
				return m.Name, true
			}
		}
		return "", false
	}
	yields, shareOK := rs.yieldsLocked(rt, now), rs.shareOKLocked(rt, now)
	avoiding := len(rt.avoid) > 0
	try := func(ok func(*nodeConn) bool) (*nodeConn, string) {
		allowed := func(n *nodeConn) bool {
			return rt.allows(n, now) && !yields(n) && shareOK(n) && (ok == nil || ok(n)) && !(avoiding && rt.avoid[n.id])
		}
		for _, n := range sticky {
			if !allowed(n) {
				continue
			}
			if m, free := take(n); free {
				log.Debug("routed", "sticky", true, "node", n.id, "held_kib", hits[n.id].blocks*cacheBlock/1024)
				return n, m
			}
		}
		for i := 0; i < len(ids); i++ {
			n := rs.node[ids[(rs.rr+i)%len(ids)]]
			if !allowed(n) {
				continue
			}
			if m, free := take(n); free {
				rs.rr = (rs.rr + i + 1) % len(ids)
				if len(sticky) > 0 {
					log.Debug("routed", "sticky", false, "node", n.id, "held_elsewhere_kib", hits[sticky[0].id].blocks*cacheBlock/1024)
				}
				return n, m
			}
		}
		return nil, ""
	}
	own := rt.own
	over, seen := rs.overShareLocked(now, key)
	// counted: the request goes on with a conversation this node holds, and that conversation
	// already counts for the node's operator in the window. It adds nothing to the share.
	counted := func(n *nodeConn) bool { return hits[n.id].cont && seen(n.operator) }
	choose := func() (*nodeConn, string) {
		if rt.prefersSelf() && rt.self != "" {
			if n, m := try(own); n != nil {
				return n, m // serving oneself counts for no share
			}
		}
		n, m := try(func(n *nodeConn) bool {
			// Not own(n): an own node is never capped (it serves through try(nil) below, and counts for
			// no share), but without the account's preference it is not preferred either.
			return !over(n.operator) || counted(n)
		})
		if n == nil {
			n, m = try(nil) // every free node is over its share: better served than waiting
		}
		return n, m
	}
	n, m := choose()
	if n == nil && avoiding {
		avoiding = false // only nodes that failed the requester lately are free: better one of them than waiting
		n, m = choose()
	}
	if n != nil && !own(n) && !counted(n) {
		rs.shares = append(rs.shares, shareEntry{now, n.operator, key})
	}
	return n, m
}

// stickyOrder lists the connected nodes that hold a prefix of the conversation, longest
// first, then the most recent. When none of them is free the request goes elsewhere at once
// rather than waiting. A wait pays off only if the holder frees up sooner than another node
// re-reads the conversation (about 90 s for 100k tokens on a 3090), and the gateway cannot
// know when it will: an agent's answer can take minutes, and the holder is often busy with
// the same requester's parallel request. The node that answers instead holds the
// conversation from then on, so the following turns stick to it.
func stickyOrder(hits map[string]prefixHit, nodes map[string]*nodeConn) []*nodeConn {
	if len(hits) == 0 {
		return nil
	}
	out := make([]*nodeConn, 0, len(hits))
	for id := range hits {
		if n := nodes[id]; n != nil {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := hits[out[i].id], hits[out[j].id]
		if a.blocks != b.blocks {
			return a.blocks > b.blocks
		}
		if !a.at.Equal(b.at) {
			return a.at.After(b.at)
		}
		return out[i].id < out[j].id
	})
	return out
}

// Why a request could not be placed on a node.
const (
	unknownModel = "unknown"  // no node offered this model or role recently
	queueFull    = "full"     // too many requests already waiting
	timedOut     = "timeout"  // waited QueueTimeoutSec without a free slot
	clientGone   = "canceled" // the client disconnected while waiting
	tooLong      = "context"  // no allowed node has the context the request needs
	personal     = "personal" // personal data, and none of the requester's own nodes is online to take it
)

// claimGrace is how long past the gateway's own limit on a cancelled request's slot
// (CancelAckTimeoutSec) a request waits for the slot of the science request it preempted: room for
// the release and the signal.
const claimGrace = 5 * time.Second

// pickWait is pick, but waits until deadline for capacity: a free slot, or a node serving a
// recently seen model, or one a connector's pilots serve (pilotsMayServe), (re)connecting.
// Unknown models fail at once.
//
// While it looks for a node, the request is registered for priority: requests of lower
// classes leave it every node it could use (yieldsLocked). Science waits in its own queue, so
// it never fills the queue of people's requests. A chat or agent request that has waited
// PreemptAfterSec stops a science request on a node it could use (preempt.go), one at a time:
// another only once the slot of the first is free and someone else took it. While the slot of the
// one it stopped is not free yet, it waits past deadline: the node frees the slot once its engine
// has let go (a long prompt's prefill goes on for up to a minute), at the latest after
// CancelAckTimeoutSec from when the node was told to stop. Giving up at deadline answered 503 "busy" for a slot about to be its own,
// and handed that slot back to science (the preempted request's retry), for the client's retry to
// preempt again (2026-11-29/30: agent requests failed on a network whose slots all ran science).
func (g *Gateway) pickWait(ctx context.Context, rt *route, deadline time.Time) (*nodeConn, string, string) {
	queue := &g.queued
	if rt.class == ClassScience {
		queue = &g.queuedSc
	}
	g.startWaiting(rt)
	waiting := false
	var preemptAt time.Time // zero: this request does not preempt
	if after, ok := g.preempts(rt.class); ok {
		preemptAt = time.Now().Add(after)
	}
	var claim *sciRun      // the science request this one preempted, until its slot is free
	var claimEnd time.Time // when claim's slot is free at the latest, unless its relay says later (sciRun.freeBy)
	why := ""
	defer func() {
		if waiting {
			queue.Add(-1)
		}
		if g.stopWaiting(rt) { // a lower class may have left a node to this request: let it look again
			g.signal()
		}
	}()
	for {
		// wake is taken before pick, so a signal in between is not lost.
		wake, last, seen := g.wakeAndKnown(rt.want)
		freedBefore := claim == nil || claim.isFreed() // before pick looks: see pending below
		g.refreshPref(rt, g.accounts)                  // "Where your requests run" saved while it waited holds now
		if claim != nil && !claim.isFreed() && !g.mayUse(rt, claim.n) {
			claim, freedBefore = nil, true // its slot is not this request's any more: no wait past the deadline for it
		}
		if n, model := g.pick(rt); n != nil {
			return n, model, ""
		}
		if rt.afterPick != nil {
			rt.afterPick()
		}
		if rt.need > 0 && g.servesFor(rt) == 0 { // allowed nodes are here, but none is large enough
			loose := *rt
			loose.need = 0
			if g.servesFor(&loose) > 0 {
				return nil, "", tooLong
			}
		}
		// Unknown models fail at once, except just after a restart while no node is back yet, and
		// except models a connector's pilots serve: those come only when the demand asks for them.
		restarting := time.Since(g.start) < startupGrace && g.NodeCount() == 0
		if (!seen || time.Since(last) > knownFor) && !restarting && !g.pilotsMayServe(rt) {
			if g.servesNow(rt.want) == 0 {
				return nil, "", unknownModel
			}
		}
		// A retry waits only if another allowed node serves the model (it is just busy).
		// Otherwise there is nothing to wait for.
		if len(rt.exclude) > 0 && g.servesFor(rt) == 0 {
			return nil, "", timedOut
		}
		// Personal data waits only for the requester's own node, and only while one is online (just
		// busy), or while its registered nodes may still reconnect after a gateway start. Otherwise it
		// is refused at once (unavailable): no other node will ever take it.
		if rt.pii != "" && g.servesFor(rt) == 0 && (time.Since(g.start) >= startupGrace || !g.hasOwnNodes(rt.acct)) {
			return nil, "", personal
		}
		if !waiting {
			if int(queue.Add(1)) > g.cfg.MaxQueued {
				queue.Add(-1)
				return nil, "", queueFull
			}
			waiting = true
			g.press.queuePeak(int(g.queued.Load()), int(g.queuedSc.Load()), time.Now())
		}
		// One look at the claim decides both the wait and whether to preempt again. Freed since pick
		// looked: look again first, the slot may be this request's (preempting another science
		// request, or giving up past the deadline, would be wrong).
		pending := claim != nil && !claim.isFreed()
		if claim != nil && !pending && !freedBefore {
			continue
		}
		d := time.Until(deadline)
		if pending {
			d = max(d, time.Until(claim.freeBy(claimEnd))) // the slot it stopped science for is about to be its own
		}
		if d <= 0 {
			return nil, "", timedOut
		}
		var preemptC <-chan time.Time
		pt := (*time.Timer)(nil)
		if !preemptAt.IsZero() && !pending {
			if wait := time.Until(preemptAt); wait > 0 {
				pt = time.NewTimer(wait)
				preemptC = pt.C
			} else if next := g.preemptFor(rt, claim, g.log); next != nil {
				claim = next
				claimEnd = time.Now().Add(time.Duration(g.cfg.CancelAckTimeoutSec)*time.Second + claimGrace)
				continue // its slot frees once the node has stopped it, and the signal wakes us
			}
		}
		t := time.NewTimer(d)
		select {
		case <-wake:
		case <-preemptC:
		case <-ctx.Done():
			why = clientGone
		case <-t.C: // the deadline, or the claim's: looked at again above (the claim's may have moved)
		}
		t.Stop()
		if pt != nil {
			pt.Stop()
		}
		if why != "" {
			return nil, "", why
		}
	}
}

// startWaiting registers rt as looking for a node, for priority: until stopWaiting, requests of lower
// classes leave it the nodes it could use (yieldsLocked).
func (rs *routingState) startWaiting(rt *route) {
	rs.mu.Lock()
	rs.waiting[rt] = struct{}{}
	rs.mu.Unlock()
}

// stopWaiting ends rt's registration (startWaiting) and reports whether a request of a lower class is
// still waiting: it may have left a node to rt, and should look again.
func (rs *routingState) stopWaiting(rt *route) bool {
	rs.mu.Lock()
	delete(rs.waiting, rt)
	lower := false
	for w := range rs.waiting {
		lower = lower || classRank(w.class) < classRank(rt.class)
	}
	rs.mu.Unlock()
	return lower
}

// wakeAndKnown returns, in one hold of the lock, the channel the next signal closes and when a node last
// offered want (seen: one did, as far as known remembers). A waiter takes wake before it looks for a
// node, so that a signal in between is not lost.
func (rs *routingState) wakeAndKnown(want string) (wake <-chan struct{}, last time.Time, seen bool) {
	rs.mu.Lock()
	wake = rs.wake
	last, seen = rs.known[want]
	rs.mu.Unlock()
	return wake, last, seen
}

// pilotsMayServe reports whether a connector of the current config (replaced as a whole on
// reload) may bring a pilot that could serve rt: one that can create pilots (max_pilots > 0), lists
// rt's model or role in its models, has a pilot tier with the context rt's project asks of a node
// (min_node_ctx; without tiers, assumed), and whose pilot, once connected, route.allows lets see rt
// (pilotProbe). allows is the one place that says who may see a request: through it, a pilot is
// allowed rt's class only while c's pilots may chat (pilotsMayChat; or for science), and never
// personal data, the requester's "own nodes only", the emergency switch, tools without consent for
// volunteer nodes or a key held to one operator. Otherwise nothing could ever serve rt, and waiting for it would only
// delay the "unknown" answer while holding a queue slot.
func (g *Gateway) pilotsMayServe(rt *route) bool {
	t := g.connCfgs.Load()
	if t == nil {
		return false
	}
	now := time.Now()
	for _, c := range t.byID {
		if c.MaxPilots > 0 && c.models[rt.want] && c.mayClear(rt.want, rt.minCtx) && rt.allows(c.pilotProbe(now, c.pilotsMayChat(g.accounts, rt.rules)), now) {
			return true
		}
	}
	return false
}

// mayClear reports whether c may bring a pilot for model or role want with at least floor context (a
// project's min_node_ctx): one of the pilot_tiers of the family whose roles list want has it (any tier
// for a model name or a role no family lists), or it has no tiers (the context of its pilots is not
// known ahead).
func (c *connector) mayClear(want string, floor int) bool {
	if len(c.tiers) == 0 {
		return true
	}
	f, ok := c.roleFam[want]
	if !ok {
		// A model name, or a role no family lists: any family's pilot might serve it.
		return c.tiers[len(c.tiers)-1].Ctx >= floor
	}
	for i := len(c.tiers) - 1; i >= 0; i-- {
		if c.fam[i] == f {
			return c.tiers[i].Ctx >= floor
		}
	}
	return false
}

// pilotProbe is a pilot c may bring, as route.allows sees one that has connected and registered:
// before its deadline, serving chat only when chat is true (pilotsMayChat), its account past probation and
// with the operator terms accepted (some account's may be, so a request is not refused for what one
// pilot's account has not done). It is nobody's own node, and its operator is its account's pseudonym,
// which no key's only_operator names ahead: left empty, it matches none. Fresh and unshared, it needs
// no lock, and no request has excluded it.
func (c *connector) pilotProbe(now time.Time, chat bool) *nodeConn {
	return &nodeConn{pilot: "pilot-probe", connector: c.ID, deadline: now.Add(time.Hour),
		routing: nodeRouting{scienceOnly: !chat, rules: nodeRules{terms: true}}}
}

// pilotsMayChat reports whether any pilot of c may serve chat, agents and API calls: c's
// pilots_chat_enabled is on and some account opted in to it for its pilots of c, with the current
// operator terms accepted when terms is set (the chat rules apply; pilotChatOptIns).
func (c *connector) pilotsMayChat(accounts *AccountStore, terms bool) bool {
	return c.PilotsChatEnabled && accounts != nil && accounts.pilotChatOptIns(c.ID, c.noChat, terms) > 0
}

// servesNow counts connected nodes offering the model or role (held ones included: they
// are online, just not for this network's users).
func (rs *routingState) servesNow(want string) int {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	c := 0
	for _, n := range rs.node {
		for _, m := range n.models {
			if serves(m, want) {
				c++
				break
			}
		}
	}
	return c
}

// servesFor counts connected nodes that offer the model or role with enough context and
// that the route allows.
func (rs *routingState) servesFor(rt *route) int {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	now := time.Now()
	threshold := rs.thresholdLocked(rt, now)
	c := 0
	for _, n := range rs.node {
		if !rt.allows(n, now) {
			continue
		}
		for _, m := range n.models {
			if rt.offers(m) && fits(m, threshold) {
				c++
				break
			}
		}
	}
	return c
}

// largestCtx is the largest context among nodes the route allows (0 = unknown).
func (rs *routingState) largestCtx(rt *route) int {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	now, best := time.Now(), 0
	for _, n := range rs.node {
		if rt.allows(n, now) {
			for _, m := range n.models {
				if rt.offers(m) {
					best = max(best, m.Ctx)
				}
			}
		}
	}
	return best
}

// unavailable answers a request that could not be placed, with an honest reason, and logs the
// refusal by reason (never the request's text): before 2026-11-08 refusals left no trace, and two
// sessions refused for 50 minutes each looked like a node outage.
func (g *Gateway) unavailable(w http.ResponseWriter, rt *route, why string) {
	want := rt.want
	reason := ""
	defer func() {
		if reason != "" {
			g.countRefusal(rt, want, reason) // failures.go
		}
		if reason != "" && g.log != nil {
			g.log.Info("request refused", "reason", reason, "model", want, "personal_data", rt.pii,
				"class", rt.class, "project", rt.project, "session_model", rt.model)
			g.noChatDemand(rt.class) // a WARN if no node online may serve people's requests (servecap.go)
		}
	}()
	switch why {
	case clientGone:
		return
	case unknownModel:
		reason = "unknown_model"
		apiError(w, http.StatusNotFound, fmt.Sprintf("model %q is not served on this network", want))
	case tooLong:
		reason = "too_long"
		loose := *rt
		loose.need, loose.exclude = 0, nil
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": fmt.Sprintf("the conversation (about %d tokens, with room for the answer) is longer than the context of any node that may serve it (largest: %d tokens); shorten or compact it",
				rt.needMin, g.largestCtx(&loose)),
			"type": "invalid_request_error", "code": "context_length_exceeded"}})
	case personal:
		reason = "personal_data"
		personalDataError(w, rt.pii)
	case queueFull:
		reason = "queue_full"
		w.Header().Set("Retry-After", "10")
		apiError(w, http.StatusServiceUnavailable, "too many requests are waiting; try again shortly")
	default:
		if rt.model != "" {
			// The request continues a session: no other model may answer it (session.go), and the
			// answers below name the model it is held to.
			want = rt.model
			if g.servesNow(want) == 0 {
				reason = "session_model_offline"
				w.Header().Set("Retry-After", "60")
				apiError(w, http.StatusServiceUnavailable, fmt.Sprintf("this conversation started on %q, and no node serving "+
					"that model is online right now. A conversation stays on the model it started on, so that its answers "+
					"do not change model midway; try again later, or start a new conversation", want))
				return
			}
		}
		loose := *rt
		loose.exclude = nil
		if rt.pii != "" && g.servesFor(&loose) == 0 { // its own node went away while it waited
			reason = "personal_data"
			personalDataError(w, rt.pii)
			return
		}
		if g.servesNow(want) == 0 {
			reason = "no_node"
			w.Header().Set("Retry-After", "60")
			apiError(w, http.StatusServiceUnavailable, fmt.Sprintf(
				"no node serving %q is online right now; AIs@home runs on volunteer machines, try again later", want))
			return
		}
		if g.servesFor(&loose) == 0 {
			w.Header().Set("Retry-After", "60")
			reason = "no_allowed_node"
			which, because := "node", "this request may not go to the nodes that are online"
			switch {
			case rt.selfOnly():
				reason = "own_nodes_only"
				which, because = "node of your own", "your account is set to use only your own nodes: \"Where your requests run\" on your account page"
				if rt.self != "" && g.hasOwnNodes(rt.acct) && g.ownNodesOffline(rt.self) {
					because = "your own node is offline, and " + because
				}
			case rt.operator != "":
				reason = "operator_nodes_only"
				which = "node of your own"
			case rt.ownOnly():
				reason = "own_only_mode"
				which, because = "node of your own", "for now the network serves each request only on its sender's own nodes"
			case g.rulesBlocked(&loose):
				// The chat rules (chatrules.go) left no node.
				reason = "operator_terms"
				which, because = "node", "only nodes whose operators accepted the operator terms serve people's requests"
			case g.serveBlocked(&loose):
				// Science only (nodeRules.science) left no node.
				reason = "science_only"
				which, because = "node", "those online serve science only: their operators have not chosen science, chat and API"
			case rt.tools:
				// Name the actual reason: the account's own node being offline is not a key problem.
				// (Its own node online but busy is counted above and gets the busy answer.)
				if rt.self != "" && g.hasOwnNodes(rt.acct) && g.ownNodesOffline(rt.self) {
					reason = "own_node_offline"
					apiError(w, http.StatusServiceUnavailable, fmt.Sprintf("no node may run agents for this key right now: "+
						"your own node is offline, and no other node serving %q may take them. Start your node, or try again later", want))
					return
				}
				if !rt.consents() {
					reason = "tools_no_consent"
					apiError(w, http.StatusServiceUnavailable, fmt.Sprintf("no node may run agents for this key right now: "+
						"requests with tools from it go only to your own node, and none serving %q is online. "+
						"Use an API key from your account page, where \"Where your requests run\" lets them reach other people's nodes, or try again later", want))
					return
				}
				reason = "tools_probation"
				which, because = "volunteer node past its probation", "requests with tools go only to nodes past their probation"
			}
			apiError(w, http.StatusServiceUnavailable, fmt.Sprintf("no %s serving %q is online right now (%s)", which, want, because))
			return
		}
		reason = "busy"
		w.Header().Set("Retry-After", "10")
		apiError(w, http.StatusServiceUnavailable, fmt.Sprintf("all nodes serving %q are busy; try again shortly", want))
	}
}

// rulesBlocked reports whether the chat rules alone keep rt from every connected node: only nodes
// whose operators have not accepted the operator terms, and chose science, chat and API, serve it. A node
// whose operator chose science only does not count: the terms are not what keeps it (serveBlocked).
func (g *Gateway) rulesBlocked(rt *route) bool {
	if !rt.rules || rt.class == ClassScience {
		return false
	}
	off := *rt
	off.rules = false
	return g.servesFor(&off) > 0
}

// serveBlocked reports whether the chat rules and what operators chose to serve keep rt from every
// connected node, and some node of an operator that chose science only would take it otherwise.
func (rs *routingState) serveBlocked(rt *route) bool {
	if rt.class == ClassScience {
		return false
	}
	off := *rt
	off.rules, off.anyServe = false, true
	return rs.servesFor(&off) > 0
}

// hasOwnNodes reports whether account id has registered nodes of its own (they may be offline): not a
// linked node waiting for its owner's confirmation.
func (g *Gateway) hasOwnNodes(id string) bool {
	return g.accounts != nil && id != "" && g.accounts.confirmedNodes(id)
}

// personalDataError refuses a request that looks like it carries personal data (privacy.PIIKind)
// when none of the requester's own nodes can take it: every other node is a stranger's. The user
// rule of the terms, and what was found, so a false positive can be told apart (never the value).
// 400: sending it again changes nothing, so clients do not retry.
func personalDataError(w http.ResponseWriter, kind string) {
	writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
		"message": fmt.Sprintf("This looks like personal data (%s). Personal data isn't allowed in chats on AIs@home: "+
			"answers are computed on volunteers' machines. Remove it and try again. If it isn't personal data, "+
			"rewrite that part (for example, split a long number).", kind),
		"type": "invalid_request_error", "code": "personal_data"}})
}

// ownNodesOffline reports whether none of the requesting account's own nodes is connected: self is its
// operator name, and a linked node its owner has not confirmed yet does not count. The caller checks
// first that the account has registered nodes (hasOwnNodes).
func (rs *routingState) ownNodesOffline(self string) bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	for _, n := range rs.node {
		if n.operator == self && !n.routing.unconfirmed {
			return false
		}
	}
	return true
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
