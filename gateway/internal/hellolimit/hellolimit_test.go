// SPDX-License-Identifier: Apache-2.0
package hellolimit

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// clock is a settable clock for the limiter.
type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock               { return &clock{t: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)} }
func limiter(c *clock, perMin float64, burst, maxKeys int) *Limiter {
	return New(Options{PerMinute: perMin, Burst: burst, MaxKeys: maxKeys, Now: c.now})
}

func TestBurstThenRefusedThenRefill(t *testing.T) {
	c := newClock()
	l := limiter(c, 60, 3, 0) // one a second
	for i := range 3 {
		if d := l.Allow("k", Who{}); !d.OK {
			t.Fatalf("attempt %d of the burst refused", i+1)
		}
	}
	d := l.Allow("k", Who{})
	if d.OK {
		t.Fatal("the attempt after the burst was allowed")
	}
	if d.RetryAfter != time.Second {
		t.Errorf("retry after %v, want 1s", d.RetryAfter)
	}
	if !d.Log || d.Refused != 1 {
		t.Errorf("first refusal: log %v refused %d, want true 1", d.Log, d.Refused)
	}
	// Another key has its own bucket.
	if !l.Allow("other", Who{}).OK {
		t.Error("another key was refused")
	}
	c.add(500 * time.Millisecond)
	if l.Allow("k", Who{}).OK {
		t.Error("allowed after half a refill")
	}
	c.add(500 * time.Millisecond)
	if !l.Allow("k", Who{}).OK {
		t.Error("refused after a refill")
	}
	if l.Allow("k", Who{}).OK {
		t.Error("one refill allowed two attempts")
	}
	if got := l.Refused(); got != 3 {
		t.Errorf("refused total %d, want 3", got)
	}
}

func TestRefusalsTakeNothing(t *testing.T) {
	c := newClock()
	l := limiter(c, 6, 1, 0) // one per 10 s
	l.Allow("k", Who{})
	for range 100 { // a tight loop does not push its next allowed attempt further out
		c.add(10 * time.Millisecond)
		l.Allow("k", Who{})
	}
	c.add(9*time.Second + 10*time.Millisecond) // just past one refill after the first attempt
	if !l.Allow("k", Who{}).OK {
		t.Error("refused attempts delayed the refill")
	}
}

func TestLogOncePerMinute(t *testing.T) {
	c := newClock()
	l := limiter(c, 1, 1, 0)
	l.Allow("k", Who{})
	logs, refused := 0, 0
	for range 120 { // two minutes, one attempt a second; the bucket allows two of them
		c.add(time.Second)
		d := l.Allow("k", Who{})
		if d.Log {
			logs++
			refused += d.Refused
		}
	}
	if logs != 2 {
		t.Errorf("%d reports over two minutes, want 2", logs)
	}
	if refused != 60 { // 1 at the first report, then 59 (seconds 2 to 61 less the one allowed at 60)
		t.Errorf("reports counted %d refusals, want 60", refused)
	}
}

func TestOff(t *testing.T) {
	c := newClock()
	for _, o := range []Options{{PerMinute: 0, Burst: 5}, {PerMinute: 60, Burst: 0}, {PerMinute: -1, Burst: -1}} {
		o.Now = c.now
		l := New(o)
		if l != nil {
			t.Fatalf("%+v: limiter made, want nil (off)", o)
		}
		for range 1000 {
			if !l.Allow("k", Who{}).OK {
				t.Fatalf("%+v: refused while off", o)
			}
		}
		if l.Refused() != 0 || l.Keys() != 0 {
			t.Errorf("%+v: counts while off", o)
		}
	}
}

func TestStaleBucketsDropped(t *testing.T) {
	c := newClock()
	l := limiter(c, 60, 10, 0) // full again after 10 s; idle after a minute (LogEvery)
	for i := range 50 {
		l.Allow(fmt.Sprint("k", i), Who{})
	}
	if l.Keys() != 50 {
		t.Fatalf("%d buckets, want 50", l.Keys())
	}
	c.add(30 * time.Second)
	l.Allow("fresh", Who{})
	c.add(LogEvery - 30*time.Second)
	l.Allow("fresh", Who{}) // a sweep is due: the 50 are idle, "fresh" is not
	if got := l.Keys(); got != 1 {
		t.Errorf("%d buckets after the sweep, want 1", got)
	}
}

func TestCapHolds(t *testing.T) {
	c := newClock()
	l := limiter(c, 60, 1, 4)
	for i := range 4 {
		l.Allow(fmt.Sprint("k", i), Who{})
	}
	for i := range 100 {
		if !l.Allow(fmt.Sprint("new", i), Who{}).OK {
			t.Fatal("a new key was refused while the map is full: it must fail open")
		}
	}
	if got := l.Keys(); got != 4 {
		t.Fatalf("%d buckets, want the cap 4", got)
	}
	if l.Allow("k0", Who{}).OK {
		t.Error("a tracked key lost its bucket while the map was full")
	}
	c.add(LogEvery) // all idle: a new key sweeps them and gets a bucket
	l.Allow("late", Who{})
	if got := l.Keys(); got != 1 {
		t.Errorf("%d buckets after the sweep, want 1", got)
	}
}

// An attempt timed before the last one (a clock read before another attempt took the lock, or a
// clock that steps back) moves no bucket's time backward, so the time after it is not credited twice.
func TestClockBackNotCreditedTwice(t *testing.T) {
	c := newClock()
	l := limiter(c, 60, 1, 0) // one a second
	start := c.t
	c.add(10 * time.Second)
	l.Allow("k", Who{}) // takes the one token at start+10s
	c.t = start.Add(5 * time.Second)
	if l.Allow("k", Who{}).OK {
		t.Fatal("an attempt timed earlier was allowed")
	}
	c.t = start.Add(10 * time.Second)
	if l.Allow("k", Who{}).OK {
		t.Fatal("the bucket's time moved back: the same seconds refilled it again")
	}
	c.add(time.Second)
	if !l.Allow("k", Who{}).OK {
		t.Error("refused after a real refill")
	}
}

// The clock is read under the lock: every attempt reads it after the one before it finished, so
// with a clock that counts up on each read the times the buckets see only move forward.
func TestClockReadUnderLock(t *testing.T) {
	var mu sync.Mutex
	base, reads := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), 0
	var l *Limiter
	l = New(Options{PerMinute: 60, Burst: 1, Now: func() time.Time {
		if l.mu.TryLock() {
			l.mu.Unlock()
			t.Error("the clock was read without the lock")
		}
		mu.Lock()
		defer mu.Unlock()
		reads++
		return base.Add(time.Duration(reads) * time.Millisecond)
	}})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			l.Allow("k", Who{})
			l.Check("k")
		})
	}
	wg.Wait()
}

// Check refuses only a key whose bucket exists and is empty; it takes nothing and makes no bucket.
func TestCheckBeforeAuthentication(t *testing.T) {
	c := newClock()
	l := limiter(c, 60, 2, 0)
	for range 10 {
		if !l.Check("unknown").OK {
			t.Fatal("Check refused a key without a bucket")
		}
	}
	if l.Keys() != 0 {
		t.Fatalf("Check made %d buckets", l.Keys())
	}
	l.Allow("k", Who{Node: "n-1", Operator: "op"})
	if first, second := l.Check("k"), l.Check("k"); !first.OK || !second.OK {
		t.Fatal("Check refused a bucket with a token left")
	}
	if !l.Allow("k", Who{Node: "n-1", Operator: "op"}).OK {
		t.Fatal("Check took a token")
	}
	d := l.Check("k")
	if d.OK || d.RetryAfter != time.Second || !d.Log || d.Refused != 1 || d.Who != (Who{Node: "n-1", Operator: "op"}) {
		t.Fatalf("Check on an empty bucket: %+v", d)
	}
	if d := l.Check("k"); d.OK || d.Log {
		t.Fatalf("second refusal within a minute: %+v", d)
	}
	if l.Refused() != 2 {
		t.Errorf("refused total %d, want 2", l.Refused())
	}
	c.add(time.Second)
	if !l.Check("k").OK || !l.Allow("k", Who{}).OK {
		t.Error("refused after a refill")
	}
}
