// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

// BenchmarkPick measures the request's hot path through the routing lock: pick placing a request on a
// free node, and pickWait finding one at once. Each placement frees its slot again, as the relay does
// when the node is done (relay.free), so every iteration finds the same network. A stranger's request
// starts no conversation the share cap could count as held, so its runs keep the share window at its
// cap (maxShareEntries): the most work pick does under the lock.
//
// Pass mark for a change to the routing state (moving it behind its own type), against the parent commit
// on the same machine, -count=10 each, compared with benchstat:
//   - allocs/op of every sub-benchmark is not higher (allocations are counted, not timed: no noise);
//   - sec/op shows no significant rise: benchstat reports "~" or a fall. A significant rise is run
//     again once; if it is there again, it is a regression, and the change does not go in as it is;
//   - the lock acquisitions per request stay as they are: pick takes the routing lock once, and a
//     node's own lock once for each of its models it tries; pickWait takes the routing lock three
//     times besides pick's. A change that adds one says so in its pull request.
func BenchmarkPick(b *testing.B) {
	for _, nodes := range []int{32, 256} {
		b.Run(fmt.Sprintf("stranger/nodes=%d", nodes), func(b *testing.B) {
			g := benchRoutingGateway(b, nodes)
			rt := &route{want: "deep", class: ClassChat, exclude: map[string]bool{}}
			benchPlace(b, func() *nodeConn { n, _ := g.pick(rt); return n })
		})
	}
	b.Run("sticky/nodes=32", func(b *testing.B) {
		g := benchRoutingGateway(b, 32)
		prompt := turn("proofs", 4)
		rt := &route{want: "deep", class: ClassChat, who: "alice", conv: g.pcache.blockHashes(prompt), exclude: map[string]bool{}}
		g.pcache.servedHashed("n-07", rt.who, rt.conv, prompt, "", time.Now(), true)
		benchPlace(b, func() *nodeConn {
			n, _ := g.pick(rt)
			if n != nil && n.id != "n-07" {
				b.Fatalf("the conversation went to %s, not to the node that holds it", n.id)
			}
			return n
		})
	})
	b.Run("pickWait/nodes=32", func(b *testing.B) {
		g := benchRoutingGateway(b, 32)
		rt := &route{want: "deep", class: ClassChat, exclude: map[string]bool{}}
		deadline := time.Now().Add(time.Hour)
		benchPlace(b, func() *nodeConn { n, _, _ := g.pickWait(context.Background(), rt, deadline); return n })
	})
}

// benchRoutingGateway is a gateway with nodes free nodes of eight operators, each serving the role
// "deep" with one slot, as nodes from the config's tokens (no account, no probation).
func benchRoutingGateway(b *testing.B, nodes int) *Gateway {
	b.Helper()
	g, err := New(Config{StateDir: b.TempDir()}, quietLog())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { g.Close() })
	for i := range nodes {
		g.addNodeForTest(&nodeConn{id: fmt.Sprintf("n-%02d", i), operator: fmt.Sprintf("op-%d", i%8),
			pending: map[string]*pendingReq{}, closed: make(chan struct{}),
			models: []protocol.ModelInfo{{Name: "m", Roles: []string{"deep"}, Slots: 1, Ctx: 32768}}})
	}
	return g
}

// benchPlace runs place b.N times after a warm-up (the share cap's window fills up to its size), freeing
// the slot of each placement.
func benchPlace(b *testing.B, place func() *nodeConn) {
	b.Helper()
	free := func(n *nodeConn) {
		if n == nil {
			b.Fatal("no node free")
		}
		n.mu.Lock()
		n.inflight--
		n.mu.Unlock()
	}
	for range 2 * maxShareEntries {
		free(place())
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		free(place())
	}
}
