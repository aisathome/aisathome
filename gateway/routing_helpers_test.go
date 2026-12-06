// SPDX-License-Identifier: Apache-2.0
package gateway

import "time"

// The tests reach the state the routing lock (Gateway.mu) guards only through the helpers in this file,
// so that a change to where that state lives changes these helpers and not every test.

// routingView is that state as editRoutingForTest's callback sees it, under the lock. A callback uses it
// only for the guarded fields (node, rr, tokens, known, flaps, waiting, science, shares, wake) and reaches
// everything else, methods included, through its own Gateway.
type routingView = Gateway

// editRoutingForTest runs fn with the routing lock held: to read or change what the lock guards, or to
// call code that expects it held.
func (g *Gateway) editRoutingForTest(fn func(r *routingView)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	fn(g)
}

// addNodeForTest registers n as a connected node under its id, replacing any node of that id, without
// the checks and the bookkeeping of a real connection (handleNodeConnect).
func (g *Gateway) addNodeForTest(n *nodeConn) {
	g.editRoutingForTest(func(r *routingView) { r.node[n.id] = n })
}

// withRoutingForTest gives g, a Gateway a unit test builds as a literal, the routing state New would
// give it: empty maps and the wake channel.
func withRoutingForTest(g *Gateway) *Gateway {
	g.node, g.tokens, g.known = map[string]*nodeConn{}, map[string]NodeToken{}, map[string]time.Time{}
	g.flaps, g.waiting, g.science = map[string]*flapState{}, map[*route]struct{}{}, map[*sciRun]struct{}{}
	g.wake = make(chan struct{})
	return g
}

// newRoutingStateForTest is a routing state as New gives one, holding nodes, without a Gateway: for the
// tests of its own operations.
func newRoutingStateForTest(nodes ...*nodeConn) *routingState {
	rs := &routingState{node: map[string]*nodeConn{}, tokens: map[string]NodeToken{}, known: map[string]time.Time{},
		flaps: map[string]*flapState{}, waiting: map[*route]struct{}{}, science: map[*sciRun]struct{}{},
		wake: make(chan struct{})}
	for _, n := range nodes {
		rs.node[n.id] = n
	}
	return rs
}
