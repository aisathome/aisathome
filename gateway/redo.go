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
//     (route.usable, pick), and a node that failed the request does not get it again, also not once
//     it reconnected (route.exclude, by node id). The client gets one answer. An error event the
//     engine puts in its stream (failures.go: engineErrorKind) is such a failure too: it is never
//     passed on, so it does not start the client's answer.
//   - Not for a client that did not keep up (errClientSlow): before any output reached the client
//     that means the gateway's relay fell behind the node, which another node would not change; the
//     request ends with 503, charged once.
//   - Part of a stream: the gateway cannot take back what the client has, and a second node would
//     not continue the same text, so the stream ends with an error event that OpenAI-compatible
//     clients treat as retryable (nodeGone): type "server_error", "try again" in the message (what
//     opencode 2.x classifies as a provider-side failure and retries with a fresh request). The
//     client's retry is a new request, routed afresh.
//
// Either way the failed node is tried last for a while (avoidFor) for the failed prompt: the client's
// retry (the same prompt, or one that continues it) goes to another node while one is free
// (route.avoid). Without that the retry would stick to the node that failed it, since routing prefers
// the node that holds the conversation (stickyOrder) and the failed attempt recorded it there. Only
// that conversation: a project's other sessions, one requester to the gateway, keep their nodes. The
// failure is remembered (relay.blame) before the client can learn of it from the stream's error event,
// and whether or not the client is still there.
//
// Accounting. Every attempt keeps its own usage record, failure count and credit as before: a failed
// attempt is "failed" in the usage log, earns what the credit rules give a failed answer, and its node
// and model count failed:<category> (failures.go); when the request is redone on another node that row
// also counts "redone". The requester's daily budget is charged for what reached the client: an attempt
// of which nothing reached the client is charged only if the request ends with it, so a request that is
// redone is charged for the attempt that answered and nothing for the ones before (req.unsent). A
// stream that broke off is charged for what reached the client, not what the gateway still held (a
// tool call the guard had not released yet), and the client's retry is a request of its own.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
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

// avoids remembers, per requester (route.who), the prompts that failed on a node: until when that node
// is tried last for a request that repeats or continues the prompt. A prompt is named by its whole
// text, nonce-free (session.go: a secret's placeholder changes with every request, the retry's too),
// as its length and chained hashes (convMark), so a request avoids the node exactly when its own
// prompt starts with all of the failed one: a retry, or the conversation's next turn, but not another
// session that only shares a system prompt with it. A prompt shorter than a cache block sticks to no
// node (routing.go) and is not remembered. At most maxAvoid requesters, and avoidPerWho prompts each,
// are remembered. Nil-safe.
type avoids struct {
	h  *sessionBinds // only its hashing (seeded per gateway)
	mu sync.Mutex
	m  map[string][]avoidEntry // who -> its failed prompts
}

type avoidEntry struct {
	node   string
	prompt convMark // the failed prompt, nonce-free
	until  time.Time
}

// avoidPerWho bounds the failed prompts remembered per requester; the oldest go first.
const avoidPerWho = 16

func newAvoids() *avoids { return &avoids{h: newSessionBinds(), m: map[string][]avoidEntry{}} }

// add avoids node until now+avoidFor for who's requests that repeat or continue prompt (rendered as a
// node got it, redacted).
func (a *avoids) add(who, node, prompt string, now time.Time) {
	if a == nil || who == "" || len(prompt) < cacheBlock {
		return
	}
	e := avoidEntry{node: node, prompt: a.h.mark(prompt), until: now.Add(avoidFor)}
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
		if old.node == node && old.prompt == e.prompt {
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

// nodes is the set of node ids that failed a prompt that who's request prompt repeats or continues,
// at now, or nil.
func (a *avoids) nodes(who, prompt string, now time.Time) map[string]bool {
	if a == nil || who == "" || len(prompt) < cacheBlock {
		return nil
	}
	a.mu.Lock()
	es, ok := a.m[who]
	if ok {
		if es = liveAvoids(es, now); len(es) == 0 {
			delete(a.m, who)
		} else {
			a.m[who] = es
			es = append([]avoidEntry(nil), es...) // hashed outside the lock
		}
	}
	a.mu.Unlock()
	if len(es) == 0 {
		return nil
	}
	t := nonceFree(prompt)
	ch := a.h.chain(t)
	var out map[string]bool
	for _, e := range es {
		if a.h.startsWith(e.prompt, t, ch) {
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

// countRedone counts, for the node and model of an attempt that failed at at, that its request was
// redone on another node (failures.go): on the day of the failure, which a redo may follow after midnight.
func (g *Gateway) countRedone(n *nodeConn, model string, at time.Time) {
	g.fails.add(n.id, model, n.modelCtx(model), at, kindRedone)
}
