// SPDX-License-Identifier: Apache-2.0
package updater

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
)

type fakeAgent struct {
	mu        sync.Mutex
	hold      bool
	holds     int
	inFlight  int
	connected bool
	healthy   bool
}

func (a *fakeAgent) SetUpdateHold(on bool) { a.mu.Lock(); a.hold = on; a.holds++; a.mu.Unlock() }
func (a *fakeAgent) InFlight() int         { return a.inFlight }
func (a *fakeAgent) Connected() bool       { return a.connected }
func (a *fakeAgent) EngineHealthy() bool   { return a.healthy }

func readReport(t *testing.T, dir string) AgentReport {
	t.Helper()
	var r AgentReport
	if err := readJSON(filepath.Join(dir, AgentFile), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAgentSideHoldsAndReports(t *testing.T) {
	dir := t.TempDir()
	a := &fakeAgent{inFlight: 2, connected: true}
	now := t0
	s := &AgentSide{Dir: dir, Version: from, Agent: a, MinTPS: 12, Now: func() time.Time { return now }}
	ctx := context.Background()
	s.tick(ctx)
	if a.holds != 0 || exists(dir, AgentFile) {
		t.Fatal("answered without a request")
	}
	writeJSON(filepath.Join(dir, HoldFile), Hold{To: to, Until: t0.Add(time.Hour)}, 0o644)
	s.tick(ctx)
	if r := readReport(t, dir); !a.hold || !r.Holding || r.InFlight != 2 || r.Version != from || !r.Connected {
		t.Fatalf("hold %v report %+v", a.hold, r)
	}
	// An expired hold (an updater that died) is let go.
	now = t0.Add(2 * time.Hour)
	s.tick(ctx)
	if a.hold {
		t.Fatal("still holding after Until")
	}
	// The hold's end lets go too.
	now = t0
	s.tick(ctx)
	remove(filepath.Join(dir, HoldFile))
	s.tick(ctx)
	if a.hold {
		t.Fatal("still holding without a request")
	}
}

func TestAgentSideSpeedTestOnceForItsVersion(t *testing.T) {
	dir := t.TempDir()
	a := &fakeAgent{connected: true}
	runs := 0
	done := make(chan struct{}, 4)
	s := &AgentSide{Dir: dir, Version: to, Agent: a, MinTPS: 12, Now: func() time.Time { return t0 },
		Speed: func(context.Context) (float64, error) { runs++; done <- struct{}{}; return 25, nil }}
	ctx := context.Background()
	writeJSON(filepath.Join(dir, VerifyFile), Verify{Version: from}, 0o644)
	a.healthy = true
	s.tick(ctx)
	if runs != 0 {
		t.Fatal("ran the speed test for another version")
	}
	writeJSON(filepath.Join(dir, VerifyFile), Verify{Version: to}, 0o644)
	a.healthy = false
	s.tick(ctx)
	if runs != 0 {
		t.Fatal("ran the speed test before the engine was healthy")
	}
	a.healthy = true
	s.tick(ctx)
	<-done
	testkit.Eventually(t, "the speed test's result", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.speed != nil
	})
	s.tick(ctx)
	s.tick(ctx)
	r := readReport(t, dir)
	if runs != 1 || r.Speed == nil || !r.Speed.OK || r.Speed.TPS != 25 || r.Speed.Version != to {
		t.Fatalf("runs %d report %+v", runs, r.Speed)
	}
}

func TestAgentSideSpeedVerdicts(t *testing.T) {
	for _, c := range []struct {
		tps  float64
		err  error
		ok   bool
		want string
	}{
		{8, nil, false, "8.0 tokens/s after a long prompt; the network needs at least 12"},
		{0, errors.New("engine gone"), false, "engine gone"},
		{12, nil, true, ""},
		{30, nil, false, "30.0 tokens/s after a long prompt; the network needs at least 1000"}, // raised by the updater
	} {
		dir := t.TempDir()
		s := &AgentSide{Dir: dir, Version: to, Agent: &fakeAgent{healthy: true}, MinTPS: 12, Now: func() time.Time { return t0 },
			Speed: func(context.Context) (float64, error) { return c.tps, c.err }}
		v := Verify{Version: to}
		if c.tps == 30 {
			v.MinTPS = 1000
		}
		writeJSON(filepath.Join(dir, VerifyFile), v, 0o644)
		s.tick(context.Background())
		var res *SpeedResult
		testkit.Eventually(t, "the speed test's result", func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			res = s.speed
			return res != nil
		})
		if res == nil || res.OK != c.ok || res.Error != c.want {
			t.Errorf("tps %v err %v: %+v", c.tps, c.err, res)
		}
	}
}
