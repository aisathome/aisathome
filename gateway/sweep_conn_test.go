// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"testing"
	"time"
)

// The periodic sweeps run during unit tests, whose nodes are registered without a connection: a node the
// sweep drops is not closed then (a nil connection panicked), and the sweep finishes.
func TestSweepDropsNodeWithoutConnection(t *testing.T) {
	t.Parallel()
	t.Run("account closed", func(t *testing.T) {
		r := newPilotRig(t, nil)
		r.addAccount("gh:1", StatusActive)
		n := r.accountNode("gh:1")
		if err := r.g.accounts.SetStatus("gh:1", StatusBanned); err != nil {
			t.Fatal(err)
		}
		r.g.sweepNodes()
		if len(r.g.nodeList()) != 1 || r.g.nodeList()[0] != n {
			t.Fatal("the node list changed: only its connection's end removes a node")
		}
	})
	t.Run("pilot past its deadline", func(t *testing.T) {
		r := newPilotRig(t, nil)
		id, cred := r.create()
		r.bind(id, "5")
		r.pilotNode(cred, 1)
		r.advance(49 * time.Hour)
		r.g.sweepPilots()
		if p, _ := r.g.sci.pilot("boinc", id); p.State != PilotEnded {
			t.Fatalf("past its deadline: %s", p.State)
		}
	})
}
