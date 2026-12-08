// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"sync"
	"time"
)

// routingState is the routing core and the node registry: the node map, what routing, preemption and
// the share cap keep about the nodes, and the lock mu that guards all of it (the registry's lock). Each
// node's routing flags (nodeConn.routing, a nodeRouting) belong to it too and are guarded by the same mu;
// the node's own mu does not cover them.
//
// It is embedded in Gateway while its callers move to its operations, one group at a time, so code
// still reaches its fields as g.mu, g.node and so on; TestGatewayRatchets counts those uses, except
// inside its own methods. Its methods get what they need from outside (a logger, the prefix cache's
// hits) as arguments: it holds no pointer to Gateway.
//
// Lock order. This is the one place it is written down:
//   - Taken before mu, never while mu is held: Gateway.sweepMu, Gateway.linkMu, the model check's and
//     the replay check's locks (modelChecker.mu, replayChecker.mu), and the pressure and statistics
//     caches' locks (pressure.cacheMu, statsCache.mu).
//   - Taken while mu is held, and never held when mu is taken: the accounts side, that is the accounts
//     store's lock (AccountStore.mu), the guard holds not yet recorded (unrecordedHolds.mu) and the holds
//     kept in memory without an accounts file (Gateway.held, a sync.Map); and each node's own lock
//     (nodeConn.mu).
//   - No other lock of the package is taken while mu is held, and mu is not reentrant.
//   - TestLockOrder (lockorder_test.go) checks the accounts side of this order on the package's call graph:
//     nothing that runs with AccountStore.mu or unrecordedHolds.mu held, and no function passed to a
//     method of routingState, reaches a use of mu.
//
// Code holding mu does not call out: no network or file I/O, no channel send that can block (closing
// wake is how waiters are woken), no hook or callback from outside this state. The exceptions:
//   - The registry reads the accounts side with mu held: register, applySweep and reloadTokens take
//     functions (Gateway.nodeHeld, Gateway.rulesFor, a node token check) that they call under mu, and
//     that take only the accounts side's locks.
//   - Log lines: when science is preempted (preemptFor), and pick's debug line on where a request went
//     (place); the logger takes no lock of this package.
//
// Holds. A node's held flag (nodeRouting.held) is written only with mu held: by register and applySweep
// from the hold records, read through held in the same critical section; by markHeld once holdNode has
// recorded a hold; and by sweepAnon for a node it deleted. So a hold recorded while a sweep runs is read
// by that sweep or set after it, never undone by it (TestSweepKeepsHold).
type routingState struct {
	mu      sync.Mutex
	node    map[string]*nodeConn  // by node id
	rr      int                   // round-robin cursor
	tokens  map[string]NodeToken  // replaced by Reload
	known   map[string]time.Time  // model or role → last time a node offered it
	flaps   map[string]*flapState // node id → connections replaced soon after connecting
	wake    chan struct{}         // closed and replaced whenever capacity may have changed
	waiting map[*route]struct{}   // requests looking for a node, for priority (routing.go)
	science map[*sciRun]struct{}  // science requests holding a slot, for preemption (preempt.go)
	shares  []shareEntry          // recent placements, for the share cap
}

// nodeRouting holds the per-node flags that routing reads and the sweep, the guards, the model check
// and Reload update. It is part of the routing state and guarded by routingState.mu; a nodeConn's own
// mu does not cover it. It is a named field of nodeConn (routing), not embedded, so that each use
// shows it.
type nodeRouting struct {
	// unconfirmed: a linked node its owner has not confirmed as their machine yet (AccountNode.unconfirmed):
	// not its account's own node; updated by sweepNodes.
	unconfirmed bool
	held        bool      // stopped by a guard until the operator clears it
	probEnd     time.Time // account nodes: no agents (requests with tools) before
	// scienceOnly: the pilot serves only science requests (connector.go); updated by sweepNodes when
	// its account's switch or the connector's settings change.
	scienceOnly bool
	// byChoice: a pilot science only by its account's choice alone (pilotByChoice), which
	// route.anyServe looks past; updated with scienceOnly.
	byChoice bool
	// registering: a pilot registered but not yet routable, until its record is checked once more
	// (a report during its handshake ends it).
	registering bool
	// rules: what the chat rules know of it (chatrules.go); updated by sweepNodes and Reload.
	rules nodeRules
	// admitted: a node without an account passed the model check's admission (modelcheck.go).
	admitted bool
}
