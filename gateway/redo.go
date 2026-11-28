// Redoing a request whose node failed.
//
// A node can drop out in the middle of an answer: a BOINC pilot being stopped (it pauses and
// leaves; the stock wrapper kills it 10 s after the stop), a spot instance taken back, a laptop
// closed, a network drop. What the gateway does depends on whether anything of the answer reached
// the client:
//
//   - Nothing yet (a non-streaming request, or a stream before its first chunk): the gateway redoes
//     the whole request on another node, at most maxRedos times, with the same route (the model or
//     role, the session's model, the project's min_node_ctx, own-nodes-only, personal data: none of
//     the route's rules changes between attempts). Each redo waits for a slot until the request's
//     queue deadline, and at least redoWait after the failure. A paused node takes no request
//     (route.usable, pick), and the connection that failed is excluded (route.exclude). The client
//     gets one answer.
//   - Part of a stream: the gateway cannot take back what the client has, and a second node would
//     not continue the same text, so the stream ends with an error event that OpenAI-compatible
//     clients treat as retryable (nodeGone): type "server_error", "try again" in the message (what
//     opencode 2.x classifies as a provider-side failure and retries with a fresh request). The
//     client's retry is a new request, routed afresh.
//
// Either way the failed node is tried last for a while (avoidFor) for the failed prompt: a redo, or the
// client's retry (the same prompt, or one that continues it), goes to another node while one is free
// (route.avoid). Without that the retry would stick to the node that failed it, since routing prefers
// the node that holds the conversation (stickyOrder) and the failed attempt recorded it there. Only
// that conversation: a project's other sessions, one requester to the gateway, keep their nodes.
//
// Accounting. Every attempt keeps its own usage record, failure count and credit as before: a failed
// attempt is "failed" in the usage log, earns what the credit rules give a failed answer, and its node
// and model count failed:<category> (failures.go); when the request is redone on another node that row
// also counts "redone". The requester's daily budget is charged for what reached the client: an attempt
// of which nothing reached the client is charged only if the request ends with it, so a request that is
// redone is charged for the attempt that answered and nothing for the ones before (req.unsent). A
// stream that broke off was charged for what it sent, and the client's retry is a request of its own.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"errors"
	"sync"
	"time"
)

const (
	// maxRedos bounds how often a request is redone on another node after its node failed before
	// any output reached the client: at most 1+maxRedos attempts (preemption is counted apart).
	maxRedos = 2
	// redoWait is the least time a redo may wait for a slot, from the failure: an attempt can run
	// past the request's queue deadline long before its node fails.
	redoWait = 15 * time.Second
	// avoidFor is how long a node that failed a prompt is tried last for requests that repeat or continue it.
	avoidFor = 5 * time.Minute
	// maxAvoid bounds the requesters whose failed prompts are remembered; more are not.
	maxAvoid = 10000
)

// nodeGone is the error event that ends a stream whose node failed after part of the answer reached
// the client, with what happened (without "try again": added here). type server_error and "try again"
// make OpenAI-compatible clients see a provider-side failure: opencode 2.x retries it with a fresh
// request, the OpenAI SDKs raise an APIError for the application to handle.
func nodeGone(what string) map[string]any {
	return map[string]any{"message": what + "; try again", "type": "server_error", "code": "node_failed"}
}

// nodeAtFault reports whether an attempt that ended with err failed because of its node (a redo or the
// client's retry should avoid it): not a client that left or was slow, not preemption, a guard's stop
// (the node is held anyway), the gateway's own buffers, or a conversation too long for the context.
func nodeAtFault(err error, clientGone bool) bool {
	var flagged *guardError
	switch {
	case err == nil, clientGone, errors.Is(err, errClientSlow), errors.Is(err, errPreempted), errors.As(err, &flagged),
		errors.Is(err, errGatewayBusy), isContextOverflow(err.Error()):
		return false
	}
	return true
}

// avoids remembers, per requester (route.who), the prompts that failed on a node: until when that node
// is tried last for a request that repeats or continues the prompt. A prompt is named by its last whole
// block's chained hash (prefixcache.go) and that block's index, so a request starts with the failed
// prompt exactly when its own hash at that index is the same; the requester's other conversations keep
// their nodes. A prompt shorter than a block sticks to no node and is not remembered. At most maxAvoid
// requesters, and avoidPerWho prompts each, are remembered. Nil-safe.
type avoids struct {
	mu sync.Mutex
	m  map[string][]avoidEntry // who -> its failed prompts
}

type avoidEntry struct {
	node  string
	at    int    // the index of the prompt's last whole block
	hash  uint64 // its chained hash
	until time.Time
}

// avoidPerWho bounds the failed prompts remembered per requester; the oldest go first.
const avoidPerWho = 16

func newAvoids() *avoids { return &avoids{m: map[string][]avoidEntry{}} }

// add avoids node until now+avoidFor for who's requests that start with the prompt of block hashes conv.
func (a *avoids) add(who, node string, conv []uint64, now time.Time) {
	if a == nil || who == "" || len(conv) == 0 {
		return
	}
	e := avoidEntry{node: node, at: len(conv) - 1, hash: conv[len(conv)-1], until: now.Add(avoidFor)}
	a.mu.Lock()
	defer a.mu.Unlock()
	es, known := a.m[who]
	if !known && len(a.m) >= maxAvoid {
		for w, old := range a.m {
			if live := liveAvoids(old, now); len(live) == 0 {
				delete(a.m, w)
			} else {
				a.m[w] = live
			}
		}
		if len(a.m) >= maxAvoid {
			return
		}
	}
	es = liveAvoids(es, now)
	for i, old := range es {
		if old.node == node && old.at == e.at && old.hash == e.hash {
			es = append(es[:i], es[i+1:]...)
			break
		}
	}
	if len(es) >= avoidPerWho {
		es = es[1:]
	}
	a.m[who] = append(es, e)
}

// liveAvoids is es without the entries expired at now (in place).
func liveAvoids(es []avoidEntry, now time.Time) []avoidEntry {
	live := es[:0]
	for _, e := range es {
		if now.Before(e.until) {
			live = append(live, e)
		}
	}
	return live
}

// nodes is the set of node ids that failed a prompt who's request of block hashes conv repeats or
// continues, at now, or nil.
func (a *avoids) nodes(who string, conv []uint64, now time.Time) map[string]bool {
	if a == nil || who == "" || len(conv) == 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	es, ok := a.m[who]
	if !ok {
		return nil
	}
	es = liveAvoids(es, now)
	if len(es) == 0 {
		delete(a.m, who)
		return nil
	}
	a.m[who] = es
	var out map[string]bool
	for _, e := range es {
		if e.at < len(conv) && conv[e.at] == e.hash {
			if out == nil {
				out = map[string]bool{}
			}
			out[e.node] = true
		}
	}
	return out
}

// chargeUnsent charges the requester's budgets for the attempt that ended the request when nothing of
// it reached the client (commit left it in req.unsent): a request is charged for one such attempt at
// most, never for the ones it was redone after.
func (g *Gateway) chargeUnsent(req *chatReq) {
	if req.unsent <= 0 {
		return
	}
	for _, k := range req.charge {
		g.budget.add(k, req.unsent, time.Now())
	}
	req.unsent = 0
}

// countRedone counts, for the node and model of an attempt that failed, that its request was redone
// on another node (failures.go).
func (g *Gateway) countRedone(n *nodeConn, model string) {
	g.fails.add(n.id, model, n.modelCtx(model), time.Now(), kindRedone)
}
