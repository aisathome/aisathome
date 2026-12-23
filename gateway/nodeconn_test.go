// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/protocol"
)

// The node protocol range defaults to the gateway's version and the one before it (the
// current and the previous node release); a range the gateway cannot serve is a config error.
func TestNodeProtocolRange(t *testing.T) {
	t.Parallel()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	g, err := New(Config{}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if g.cfg.NodeProtocolMin != protocol.Version-1 || g.cfg.NodeProtocolMax != protocol.Version {
		t.Fatalf("default range %d-%d", g.cfg.NodeProtocolMin, g.cfg.NodeProtocolMax)
	}
	g.Close()
	for _, c := range [][2]int{{-1, 0}, {0, protocol.Version + 1}, {2, 1}, {1, -3}} {
		if g, err := New(Config{NodeProtocolMin: c[0], NodeProtocolMax: c[1]}, quiet); err == nil {
			g.Close()
			t.Errorf("range %v accepted", c)
		}
	}
	if g, err := New(Config{NodeProtocolMin: 1, NodeProtocolMax: 1}, quiet); err != nil {
		t.Errorf("only version 1: %v", err)
	} else {
		g.Close()
	}
}

// Only connections replaced soon after connecting count towards the warning, in a row.
func TestNoteReplace(t *testing.T) {
	t.Parallel()
	g := withRoutingForTest(&Gateway{})
	now := time.Now()
	quick, lasted := now.Add(-time.Second), now.Add(-flapWindow)
	for i, c := range []struct {
		since time.Time
		at    time.Time
		want  int
	}{
		{quick, now, 0}, {quick, now, 0}, {lasted, now, 0}, // a connection that lasted resets the count
		{quick, now, 0}, {quick, now, 0}, {quick, now, 3}, // three quick in a row: warn
		{quick, now, 0}, {quick, now, 0}, {quick, now, 0}, {now.Add(flapQuiet - time.Second), now.Add(flapQuiet), 4}, // then at most once per flapQuiet
	} {
		if got := g.noteReplaceLocked("n1", c.since, c.at); got != c.want {
			t.Fatalf("replacement %d: got %d, want %d", i+1, got, c.want)
		}
	}
	g.editRoutingForTest(func(rs *routingView) {
		if _, ok := rs.flaps["n2"]; ok || len(rs.flaps) != 1 {
			t.Fatal("state for other ids")
		}
	})
}

func TestCleanAgent(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"aisathome-node/0.2.0": "aisathome-node/0.2.0", "aisathome-node/dev": "aisathome-node/dev",
		"aisathome-node/0.3.0-rc1+g1234": "aisathome-node/0.3.0-rc1+g1234",
		"":                               "", "<b>x</b>": "", "a b": "", "x\ny": "", "/x": "", string(make([]byte, 65)): "",
	} {
		if got := cleanAgent(in); got != want {
			t.Errorf("cleanAgent(%q) = %q, want %q", in, got, want)
		}
	}
}

// A linked node its owner confirms while it registers is the owner's own node at once, not only at the
// next periodic sweep: its registration reads whether it is confirmed again once it is in g.node, under
// sweepMu, and the confirmation's sweep either finds it registered or waits for that read.
func TestConfirmWhileRegistering(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil)
	srv := httptest.NewServer(r.g.Handler())
	defer srv.Close()
	now := time.Now()
	r.g.accounts.SignIn("gh:7", now)
	r.g.accounts.SetStatus("gh:7", StatusActive)
	tok, id, _, err := r.g.accounts.addNodeVia("gh:7", "", now, nil, false, ViaNodeLink)
	if err != nil {
		t.Fatal(err)
	}
	var armed atomic.Bool
	swept := make(chan struct{})
	hook := func() {
		buf := make([]byte, 1<<16)
		if !strings.Contains(string(buf[:runtime.Stack(buf, false)]), "handleNodeConnect") || !armed.CompareAndSwap(true, false) {
			return // only during the node's registration (the periodic sweep runs this hook too)
		}
		// The owner confirms the node (the account page saves it, then sweeps).
		if err := r.g.accounts.ConfirmNode("gh:7", id, time.Now()); err != nil {
			t.Error(err)
		}
		go func() { r.g.sweepNodes(); close(swept) }()
		select { // the sweep may finish now only if it does not wait for the registration
		case <-swept:
		case <-testkit.After(300 * time.Millisecond):
		}
	}
	r.g.sweepHook.Store(&hook)
	defer r.g.sweepHook.Store(nil)
	armed.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := dialPilot(t, ctx, srv, id, tok)
	go readClose(ctx, c)
	select {
	case <-swept:
	case <-ctx.Done():
		t.Fatal("the node registered without reading its confirmation again")
	}
	var unconfirmed, there bool
	r.g.editRoutingForTest(func(rs *routingView) {
		n := rs.node[id]
		there, unconfirmed = n != nil, n != nil && n.routing.unconfirmed
	})
	if !there || unconfirmed {
		t.Fatalf("connected %v, still unconfirmed %v after its owner confirmed it", there, unconfirmed)
	}
}
