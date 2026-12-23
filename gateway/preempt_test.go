// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
)

// runScience marks one of n's slots as held by a science request that started at start, as
// pick and run do.
func (s *stickyRig) runScience(n *nodeConn, start time.Time) *sciRun {
	n.mu.Lock()
	n.inflight++
	n.mu.Unlock()
	sr := s.g.addScience(n)
	sr.start = start
	return sr
}

// endScience frees the slot of a science request that was told to stop, as relay.free does.
func (s *stickyRig) endScience(sr *sciRun) {
	sr.n.mu.Lock()
	sr.n.inflight--
	sr.n.mu.Unlock()
	s.g.dropScience(sr)
	s.g.signal()
}

func stopped(sr *sciRun) bool {
	select {
	case <-sr.stop:
		return true
	default:
		return false
	}
}

// waitStopped waits until one of srs is told to stop, and fails if another one is too.
func (s *stickyRig) waitStopped(srs ...*sciRun) *sciRun {
	s.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		var got []*sciRun
		for _, sr := range srs {
			if stopped(sr) {
				got = append(got, sr)
			}
		}
		if len(got) > 1 {
			s.t.Fatalf("%d science requests preempted for one waiting request", len(got))
		}
		if len(got) == 1 {
			return got[0]
		}
	}
	s.t.Fatal("no science request was preempted")
	return nil
}

// A waiting chat preempts after the threshold, not before; of the science requests on nodes it
// could use it stops the one that started last (least work lost), one at a time; once that
// slot is free the chat gets it. If someone else takes the slot, it preempts the next one.
func TestPreemptLatestScienceOneAtATime(t *testing.T) {
	t.Parallel()
	s := newStickyRig(t)
	s.g.cfg.PreemptAfterSec = 1
	a := s.node("a", "op", 0)
	a.models[0].Slots = 3
	now := time.Now()
	old := s.runScience(a, now.Add(-time.Hour))
	newest := s.runScience(a, now.Add(-time.Minute))
	mid := s.runScience(a, now.Add(-10*time.Minute))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t0 := time.Now()
	got := s.queue(ctx, classRoute(ClassChat, "", 0))
	if sr := s.waitStopped(old, newest, mid); sr != newest {
		t.Fatalf("preempted the request from %v ago, want the newest", now.Sub(sr.start))
	}
	if took := time.Since(t0); took < 900*time.Millisecond {
		t.Fatalf("preempted after %v, before the 1 s threshold", took)
	}
	// Someone else (an agent that looked first) takes the freed slot: the chat preempts the next.
	newest.n.mu.Lock()
	newest.n.inflight-- // the slot is free, and taken at once by another request
	newest.n.inflight++
	newest.n.mu.Unlock()
	s.g.dropScience(newest)
	s.g.signal()
	if sr := s.waitStopped(old, mid); sr != mid {
		t.Fatal("the second preemption took the oldest request")
	}
	s.endScience(mid)
	if p := s.next(got); p.n != a {
		t.Fatalf("the chat got %v", p.n)
	}
	if stopped(old) {
		t.Fatal("the oldest science request was preempted although the chat was served")
	}
}

// A waiting request preempts only on nodes it could use, at its own placement threshold: not
// on another operator's node it may not use, and not on a small node when it waits for a large
// one that fits its whole conversation. Science does not preempt science.
func TestPreemptOnlyUsableNodes(t *testing.T) {
	t.Parallel()
	s := newStickyRig(t)
	s.g.cfg.PreemptAfterSec = 1
	other := s.node("other", "someone", 196608)
	small := s.node("small", "op", 81920)
	big := s.node("big", "op", 196608)
	onOther := s.runScience(other, time.Now())
	onSmall := s.runScience(small, time.Now().Add(-time.Second))
	onBig := s.runScience(big, time.Now().Add(-time.Hour))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent := classRoute(ClassAgent, "", 0)
	agent.operator = "op"
	agent.need, agent.needMin = 90000, 74000
	got := s.queue(ctx, agent)
	if sr := s.waitStopped(onOther, onSmall, onBig); sr != onBig {
		t.Fatalf("preempted on %s, want big: the only node the request may use that fits it", sr.n.id)
	}
	s.endScience(onBig)
	if p := s.next(got); p.n != big {
		t.Fatalf("the agent got %v", p.n)
	}
	// Science waiting on science never preempts.
	sci := classRoute(ClassScience, "lab", 0)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if n, _, why := s.g.pickWait(ctx, sci, time.Now().Add(1500*time.Millisecond)); n != nil || why != timedOut {
			t.Errorf("science: %v %s", n, why)
		}
	}()
	<-done
	if stopped(onOther) || stopped(onSmall) {
		t.Fatal("a science request preempted science")
	}
}

// A person waits at most a second before a science request gives up its node (2026-10-25: the
// default was 8 s, longer than a person should wait for the first token).
func TestPreemptAfterDefaultsToOneSecond(t *testing.T) {
	t.Parallel()
	g := newTestGateway(t, Config{})
	if g.cfg.PreemptAfterSec != 1 {
		t.Fatalf("default preempt_after_seconds = %d, want 1", g.cfg.PreemptAfterSec)
	}
	g = newTestGateway(t, Config{PreemptAfterSec: -1})
	if g.cfg.PreemptAfterSec != -1 {
		t.Fatalf("-1 (off) became %d", g.cfg.PreemptAfterSec)
	}
}

// A request that preempted a science request waits for that slot past its own deadline, until the
// node has let go of it; once the slot is free and someone else took it, a request past its
// deadline gives up (it does not wait on).
func TestPreemptingRequestWaitsForItsClaimPastItsDeadline(t *testing.T) {
	t.Parallel()
	for _, takenByOther := range []bool{false, true} {
		t.Run(map[bool]string{false: "gets the slot", true: "slot taken: gives up"}[takenByOther], func(t *testing.T) {
			s := newStickyRig(t)
			s.g.cfg.PreemptAfterSec = 1
			a := s.node("a", "op", 0)
			sr := s.runScience(a, time.Now())
			got := make(chan picked, 1)
			deadline := time.Now().Add(1500 * time.Millisecond)
			go func() {
				n, _, why := s.g.pickWait(t.Context(), classRoute(ClassAgent, "", 0), deadline)
				got <- picked{n, why}
			}()
			if s.waitStopped(sr) != sr {
				t.Fatal("not preempted")
			}
			testkit.Never(t, time.Until(deadline)+500*time.Millisecond, "giving up while the slot it preempted was being freed",
				func() bool { return len(got) > 0 })
			if takenByOther {
				a.mu.Lock()
				a.inflight++ // another request takes the slot as it frees
				a.mu.Unlock()
			}
			s.endScience(sr)
			select {
			case r := <-got:
				if takenByOther && (r.n != nil || r.why != timedOut) {
					t.Fatalf("slot taken by another: got %v %s, want a timeout", r.n, r.why)
				}
				if !takenByOther && r.n != a {
					t.Fatalf("got %v %s, want the freed slot", r.n, r.why)
				}
			case <-testkit.After(5 * time.Second):
				t.Fatal("still waiting after the slot was freed")
			}
		})
	}
}

// A request that preempted science on a stranger's node, whose account then chose "Only my nodes", no
// longer waits for that slot past its deadline (review of #221): it may not use the slot any more.
func TestPreemptClaimDroppedWhenItsNodeIsNoLongerAllowed(t *testing.T) {
	t.Parallel()
	s := newStickyRig(t)
	s.g.cfg.PreemptAfterSec = 1
	a := s.node("a", "op", 0)
	sr := s.runScience(a, time.Now())
	defer s.endScience(sr)
	rt := classRoute(ClassAgent, "", 0)
	rt.self, rt.nodePref = "me", &atomic.Value{}
	rt.nodePref.Store(NodePrefAny)
	got := make(chan picked, 1)
	deadline := time.Now().Add(1500 * time.Millisecond)
	go func() {
		n, _, why := s.g.pickWait(t.Context(), rt, deadline)
		got <- picked{n, why}
	}()
	if s.waitStopped(sr) != sr {
		t.Fatal("not preempted")
	}
	s.g.editRoutingForTest(func(*routingView) { rt.nodePref.Store(NodePrefOnly) }) // as setNodePref stores it
	s.g.signal()
	select {
	case r := <-got:
		if r.n != nil || r.why != timedOut {
			t.Fatalf("got %v %s, want a timeout", r.n, r.why)
		}
	case <-time.After(time.Until(deadline) + testkit.D(time.Second)): //nolint:forbidigo // a production deadline plus a scaled grace
		t.Fatal("still waiting past its deadline for a slot on a node it may no longer use")
	}
}

type picked struct {
	n   *nodeConn
	why string
}

// The claimed slot frees just after pick saw it busy, before pickWait decides what to do next: the
// request looks again and takes it. It neither preempts a second science request (the freed slot is
// its own) nor gives up because its deadline has passed. afterPick runs exactly in that window.
func TestPreemptClaimFreedRightAfterPickIsTaken(t *testing.T) {
	t.Parallel()
	for _, pastDeadline := range []bool{false, true} {
		t.Run(map[bool]string{false: "no second preemption", true: "past the deadline: no 503"}[pastDeadline], func(t *testing.T) {
			s := newStickyRig(t)
			s.g.cfg.PreemptAfterSec = 1
			a, b := s.node("a", "op", 0), s.node("b", "op", 0)
			older := s.runScience(a, time.Now().Add(-time.Hour))
			newer := s.runScience(b, time.Now()) // preempted first: it started last
			deadline := time.Now().Add(10 * time.Second)
			if pastDeadline {
				deadline = time.Now().Add(1500 * time.Millisecond)
			}
			var once sync.Once
			rt := classRoute(ClassAgent, "", 0)
			rt.afterPick = func() {
				if stopped(newer) && (!pastDeadline || time.Now().After(deadline)) {
					once.Do(func() { s.endScience(newer) }) // between this pick and the decisions after it
				}
			}
			got := make(chan picked, 1)
			go func() {
				n, _, why := s.g.pickWait(t.Context(), rt, deadline)
				got <- picked{n, why}
			}()
			if s.waitStopped(older, newer) != newer {
				t.Fatal("preempted the older science request first")
			}
			if pastDeadline { // a wake past the deadline, so that a pick runs then
				testkit.Eventually(t, "the deadline to pass", func() bool { return time.Now().After(deadline) })
				s.g.signal()
			}
			select {
			case r := <-got:
				if r.n != b {
					t.Fatalf("got %v %s, want b, the slot it freed", r.n, r.why)
				}
			case <-testkit.After(5 * time.Second):
				t.Fatal("no node")
			}
			if stopped(older) {
				t.Fatal("a second science request was preempted although the first one's slot was free")
			}
		})
	}
}

// The waiting request waits for the claimed slot as long as the relay says the gateway may keep it:
// the time the relay set when its wait for the node's confirmation started, not the preemption's.
func TestPreemptClaimFreeByFollowsTheRelay(t *testing.T) {
	t.Parallel()
	sr := &sciRun{}
	fallback := time.Now().Add(time.Minute)
	if got := sr.freeBy(fallback); !got.Equal(fallback) {
		t.Fatalf("before the relay set it: %v, want the fallback", got)
	}
	later := time.Now().Add(3 * time.Minute)
	sr.ackBy.Store(later.UnixNano())
	if got := sr.freeBy(fallback); !got.Equal(time.Unix(0, later.UnixNano()).Add(claimGrace)) {
		t.Fatalf("after: %v, want the relay's time and the grace", got)
	}
	sr.ackBy.Store(time.Now().UnixNano())
	if got := sr.freeBy(fallback); !got.Equal(fallback) {
		t.Fatalf("an earlier relay time: %v, want the fallback", got)
	}
}
