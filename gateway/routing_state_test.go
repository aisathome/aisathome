// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"sync"
	"testing"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

// The routing state's operations, on a routingState built without a Gateway: what they need from
// outside comes in as arguments.

// rsNode is a free node serving the role "deep" with slots slots.
func rsNode(id string, slots int) *nodeConn {
	return &nodeConn{id: id, operator: "op-" + id, pending: map[string]*pendingReq{}, closed: make(chan struct{}),
		models: []protocol.ModelInfo{{Name: "m", Roles: []string{"deep"}, Slots: slots, Ctx: 32768}}}
}

// preemptFor chooses the science run that started last on a node the request could use, never one
// already taken, and while the run a request preempted earlier still holds its slot, that request
// preempts no other: the check and the choice are one operation (#199).
func TestRoutingStatePreemptFor(t *testing.T) {
	t.Parallel()
	a, b, c := rsNode("a", 1), rsNode("b", 1), rsNode("c", 1)
	c.models[0].Roles = []string{"other"} // a node the request cannot use
	rs := newRoutingStateForTest(a, b, c)
	start := time.Now().Add(-time.Minute)
	older, newer, elsewhere := rs.addScience(a), rs.addScience(b), rs.addScience(c)
	older.start, newer.start, elsewhere.start = start, start.Add(time.Second), start.Add(2*time.Second)
	chat := classRoute(ClassChat, "", 0)

	if got := rs.preemptFor(chat, nil, quietLog()); got != newer || !stopped(newer) || stopped(older) {
		t.Fatalf("preempted %v, want the run that started last alone", got)
	}
	if got := rs.preemptFor(chat, newer, quietLog()); got != nil || stopped(older) {
		t.Fatalf("preempted %v while the slot of the earlier one is not free", got)
	}
	rs.dropScience(newer)
	if got := rs.preemptFor(chat, newer, quietLog()); got != older || !stopped(older) {
		t.Fatalf("preempted %v once the earlier slot was free, want the other run", got)
	}
	if got := rs.preemptFor(classRoute(ClassAgent, "", 0), nil, quietLog()); got != nil {
		t.Fatalf("preempted %v, a run already taken or on a node the request cannot use", got)
	}
	if stopped(elsewhere) {
		t.Fatal("preempted the run on a node the request cannot use")
	}
}

// Requests that look at once preempt one run between them: choosing a run and marking it taken are one
// hold of the lock, so no two close its stop channel.
func TestRoutingStatePreemptForConcurrent(t *testing.T) {
	t.Parallel()
	a := rsNode("a", 1)
	rs := newRoutingStateForTest(a)
	sr := rs.addScience(a)
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rs.preemptFor(classRoute(ClassChat, "", 0), nil, quietLog()) != nil {
				mu.Lock()
				got++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if got != 1 || !stopped(sr) {
		t.Fatalf("%d requests preempted the one run, want 1", got)
	}
}

// While a request is registered as waiting, a lower class leaves it the nodes it could use, and the
// waiter that stops reports whether a lower class still waits, to be woken.
func TestRoutingStateWaiting(t *testing.T) {
	t.Parallel()
	a := rsNode("a", 1)
	rs := newRoutingStateForTest(a)
	chat, sci := classRoute(ClassChat, "", 0), classRoute(ClassScience, "lab", 0)

	rs.startWaiting(chat)
	if n, _ := rs.place(sci, time.Now(), nil, 0, quietLog()); n != nil {
		t.Fatalf("science took %s while a chat waits for it", n.id)
	}
	rs.startWaiting(sci)
	if !rs.stopWaiting(chat) {
		t.Fatal("the chat stopped waiting and did not report the science request waiting below it")
	}
	if n, _ := rs.place(sci, time.Now(), nil, 0, quietLog()); n != a {
		t.Fatalf("science got %v once the chat was gone, want a", n)
	}
	if rs.stopWaiting(sci) {
		t.Fatal("the science request reported a lower class waiting, with none left")
	}
}

// wakeAndKnown hands out the channel the next signal closes, and when a node last offered a model or role.
func TestRoutingStateWakeAndKnown(t *testing.T) {
	t.Parallel()
	rs := newRoutingStateForTest()
	at := time.Now()
	rs.mu.Lock()
	rs.rememberLocked([]protocol.ModelInfo{{Name: "m", Roles: []string{"deep"}}}, at)
	rs.mu.Unlock()

	wake, last, seen := rs.wakeAndKnown("deep")
	if !seen || !last.Equal(at) {
		t.Fatalf("deep: seen %v at %v, want seen at %v", seen, last, at)
	}
	if _, _, seen := rs.wakeAndKnown("other"); seen {
		t.Fatal("a role no node offered counts as seen")
	}
	rs.signal()
	select {
	case <-wake:
	default:
		t.Fatal("signal did not close the wake channel handed out before it")
	}
	if next, _, _ := rs.wakeAndKnown("deep"); next == wake {
		t.Fatal("the wake channel was not replaced")
	}
}

// The registry reads the accounts side with mu held, in the critical section that applies what it reads:
// register and applySweep call held (and register its other reads) under mu, so a hold set after the read
// waits for the write and is not overwritten by it (TestSweepKeepsHold covers a hold set before the read).
func TestRoutingStateReadsHoldsUnderLock(t *testing.T) {
	t.Parallel()
	rs := newRoutingStateForTest()
	underLock := func(what string) {
		t.Helper()
		if rs.mu.TryLock() {
			rs.mu.Unlock()
			t.Errorf("%s called without the routing lock held", what)
		}
	}
	held := func(id string) bool { underLock("held"); return true }
	rules := func(string, NodeToken) nodeRules { underLock("rules"); return nodeRules{} }
	tokenLive := func(string) bool { underLock("tokenLive"); return true }

	n := rsNode("n-00000001", 1)
	n.token, n.account = "nt-x", "gh:1"
	if _, _, why, _ := rs.register(n, false, time.Now(), 1, tokenLive, rules, held); why != "" {
		t.Fatalf("refused: %s", why)
	}
	if !n.routing.held {
		t.Fatal("register did not apply the hold")
	}
	n.routing.held = false
	drop, cleared := rs.applySweep([]*nodeConn{n}, []sweepState{{live: true}}, time.Hour, held)
	if len(drop) != 0 || cleared || !n.routing.held {
		t.Fatalf("drop %v, cleared %v, held %v", drop, cleared, n.routing.held)
	}
	cfg := rsNode("cfg-node", 1)
	cfg.token = "config-token"
	rs.node[cfg.id] = cfg
	if revoked := rs.reloadTokens(map[string]NodeToken{"config-token": {}}, rules); len(revoked) != 0 {
		t.Fatalf("revoked %v", revoked)
	}
}
