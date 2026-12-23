// SPDX-License-Identifier: Apache-2.0
package testkit

import (
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestEventually(t *testing.T) {
	var n atomic.Int32
	go func() {
		for range 3 {
			time.Sleep(5 * time.Millisecond) // pacing the condition's own goroutine
			n.Add(1)
		}
	}()
	Eventually(t, "three steps", func() bool { return n.Load() == 3 })
	if !poll(time.Second, Poll, func() bool { return true }) || poll(20*time.Millisecond, Poll, func() bool { return false }) {
		t.Fatal("poll")
	}
	// A true that comes back after the budget does not count.
	if poll(10*time.Millisecond, Poll, func() bool { time.Sleep(30 * time.Millisecond); return true }) {
		t.Fatal("a late true counted")
	}
}

func TestNever(t *testing.T) {
	start := time.Now()
	Never(t, 30*time.Millisecond, "the impossible", func() bool { return false })
	if time.Since(start) < 30*time.Millisecond {
		t.Fatal("Never returned before its time")
	}
}

func TestScale(t *testing.T) {
	if s := Scale(); s < 1 {
		t.Fatalf("scale %v", s)
	}
	if D(time.Second) != time.Duration(float64(time.Second)*Scale()) {
		t.Fatal("D does not scale")
	}
}

func TestAfter(t *testing.T) {
	start := time.Now()
	<-After(20 * time.Millisecond)
	if took := time.Since(start); took < D(20*time.Millisecond) {
		t.Fatalf("After fired after %s, before its scaled %s", took, D(20*time.Millisecond))
	}
}

func TestFreePort(t *testing.T) {
	p := FreePort(t)
	if p < portLow || p >= portHigh {
		t.Fatalf("port %d", p)
	}
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}
