// Package testkit is what the module's tests share for waiting and for ports, so that a test waits
// for a condition, never for a fixed time, and its time budgets grow on a loaded machine.
//
//   - Eventually waits until a condition holds, up to a budget; Never checks that one stays false for a
//     while (the "nothing happens" checks). Both poll.
//   - After is time.After for a deadline in a select that waits for an event (a message, a channel
//     closing): it fires after d, scaled.
//   - Every budget goes through D, which multiplies it by AISATHOME_TEST_TIMEOUT_SCALE (default 1): a
//     stress run on a busy machine sets it (to 4, say) instead of every test growing its own margins.
//   - FreePort picks a port that a listener on port 0 elsewhere cannot be given meanwhile.
//
// A time.Sleep in a test is for pacing what the test itself does (a client that sends slowly), not
// for waiting on the code under test; TestSleepRatchet counts them.
//
// SPDX-License-Identifier: Apache-2.0
package testkit

import (
	"math"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"
)

// ScaleEnv names the environment variable that scales every budget (a float, at least 1).
const ScaleEnv = "AISATHOME_TEST_TIMEOUT_SCALE"

// DefaultBudget is Eventually's budget before scaling: long enough for a loaded CI runner under
// -race, short enough that a hang fails rather than times the whole package out.
const DefaultBudget = 10 * time.Second

// Poll is how often Eventually and Never look.
const Poll = 10 * time.Millisecond

var scale = sync.OnceValue(func() float64 {
	f, err := strconv.ParseFloat(os.Getenv(ScaleEnv), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 1 {
		return 1
	}
	return f
})

// Scale is AISATHOME_TEST_TIMEOUT_SCALE: 1 unless it is set to a number above 1.
func Scale() float64 { return scale() }

// D is a test's time budget d, scaled.
func D(d time.Duration) time.Duration { return time.Duration(float64(d) * Scale()) }

// Eventually waits until cond holds, for at most DefaultBudget (scaled), and fails the test with
// what (what it waited for) if it never does.
func Eventually(t testing.TB, what string, cond func() bool) {
	t.Helper()
	EventuallyWithin(t, DefaultBudget, what, cond)
}

// EventuallyWithin is Eventually with a budget of its own (scaled).
func EventuallyWithin(t testing.TB, budget time.Duration, what string, cond func() bool) {
	t.Helper()
	EventuallyEvery(t, budget, Poll, what, cond)
}

// EventuallyEvery is EventuallyWithin, looking every every: for a cond that costs something (a request
// to a server that counts them).
func EventuallyEvery(t testing.TB, budget, every time.Duration, what string, cond func() bool) {
	t.Helper()
	if !poll(D(budget), every, cond) {
		t.Fatalf("waited %s for %s", D(budget), what)
	}
}

// After is time.After(D(d)): the deadline of a select that waits for an event, failing the test (or,
// in a "nothing happens" check, going on) when it fires. Scaling it is safe either way: a deadline
// only gets looser, a "nothing happens" look only longer. What paces the test itself (a fake engine
// streaming every 20 ms) keeps time.After, unscaled.
func After(d time.Duration) <-chan time.Time { return time.After(D(d)) }

// Within reports whether cond holds within budget (scaled), looking every every: for a caller that
// says more than Eventually's message when it does not.
func Within(budget, every time.Duration, cond func() bool) bool { return poll(D(budget), every, cond) }

// Never checks that cond stays false for d (not scaled: a longer look is only slower, never
// flakier), and fails the test with what (what must not happen) if it holds once.
func Never(t testing.TB, d time.Duration, what string, cond func() bool) {
	t.Helper()
	if poll(d, Poll, cond) {
		t.Fatalf("%s happened", what)
	}
}

// poll reports whether cond held within d, looking every every. A true that comes back after the
// deadline does not count (a slow cond must not stretch the budget); it looks at least once.
func poll(d, every time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(d)
	for {
		ok := cond()
		late := time.Now().After(deadline)
		if ok && !late {
			return true
		}
		if late {
			return false
		}
		time.Sleep(max(min(every, time.Until(deadline)), 0))
	}
}
