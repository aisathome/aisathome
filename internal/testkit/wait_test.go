// SPDX-License-Identifier: Apache-2.0
package testkit

import (
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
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
	t.Logf("scale %v", Scale())
	// The wait it must last comes from Scale, not from D, so that a D that stopped scaling fails too.
	want := time.Duration(float64(10*time.Millisecond) * Scale())
	start := time.Now()
	<-After(10 * time.Millisecond)
	if took := time.Since(start); took < want {
		t.Fatalf("After fired after %s, before its scaled %s", took, want)
	}
}

// TestAfterScaled runs TestAfter in a child process with the scale at 20, so that an After that does
// not scale fails even where the tests run at scale 1: it would fire after 10 ms, not 200 ms, and
// only a goroutine stalled for 190 ms after its timer would hide that.
func TestAfterScaled(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestAfter$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), ScaleEnv+"=20")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("TestAfter at scale 20: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "scale 20") || !strings.Contains(string(out), "--- PASS: TestAfter") {
		t.Fatalf("TestAfter did not run at scale 20:\n%s", out)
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
