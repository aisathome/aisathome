// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/node/setup"
)

// slowRig is a rig whose card writes tps after the long prompt, with the speed cache in its slot.
func slowRig(t *testing.T, tps float64) *rig {
	r := newRig(t)
	r.o.EngineDir = filepath.Join(r.slot, "engine")
	if err := os.MkdirAll(r.o.EngineDir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.speedHook = func(context.Context, string) (setup.Speed, error) {
		return setup.Speed{TPS: tps, PromptTokens: 32000}, nil
	}
	return r
}

// postponement is what a slot's file tells the client: the delay and the reason; zero without a file.
func postponement(t *testing.T, r *rig) (time.Duration, string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.slot, temporaryExitFile))
	if os.IsNotExist(err) {
		return 0, ""
	}
	secs, reason, ok := strings.Cut(string(b), "\n")
	var n int
	if _, err := fmt.Sscanf(secs, "%d", &n); err != nil || !ok || strings.Count(reason, "\n") != 1 || !strings.HasSuffix(reason, "\n") {
		t.Fatalf("the client cannot read %q (%v)", b, err)
	}
	return time.Duration(n) * time.Second, strings.TrimSuffix(reason, "\n")
}

// A card below the floor postpones the task until it is tested again: after the test, and, for the
// time that is left, when the refusal is remembered.
func TestSlowPostpones(t *testing.T) {
	if !canPostpone {
		t.Skip("the client here takes the wrapper's finish file first")
	}
	r := slowRig(t, 11.8)
	refused(t, r, ReasonSlow, "writes 11.8 tokens/s")
	d, why := postponement(t, r)
	if d < slowCacheFor || d > slowCacheFor+2*time.Minute || !strings.Contains(why, "writes 11.8 tokens/s") || !strings.Contains(why, "needs 12;") {
		t.Errorf("after the test: %s, %q", d, why)
	}
	// The next task, in a clean slot.
	os.Remove(filepath.Join(r.slot, temporaryExitFile))
	r.jump(slowCacheFor - time.Hour)
	r.gw = newGateway(t)
	r.o.Gateway = r.gw.url()
	refused(t, r, ReasonSlow, "wrote 11.8 tokens/s at its speed test")
	if d, _ := postponement(t, r); d < 59*time.Minute || d > 62*time.Minute {
		t.Errorf("an hour before the next test: %s", d)
	}
	if n := r.speedRuns.Load(); n != 1 {
		t.Errorf("%d speed tests, want 1", n)
	}
}

// Not postponed: a card at the floor, a task that served before (it ends for its credit), other refusals,
// a pilot without a slot, and where the client would not look.
func TestNotPostponed(t *testing.T) {
	t.Run("at the floor", func(t *testing.T) {
		r := slowRig(t, setup.MinDecodeTPS)
		r.o.IdleExit = 200 * time.Millisecond
		if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonIdle || res.Code != 0 {
			t.Errorf("%+v", res)
		}
		if d, why := postponement(t, r); why != "" {
			t.Errorf("postponed for %s: %s", d, why)
		}
	})
	for name, c := range map[string]struct {
		set  func(*rig)
		code int
	}{
		"served before": {func(r *rig) { os.WriteFile(r.o.Checkpoint+".served", nil, 0o644) }, 0},
		"by hand":       {func(r *rig) { r.o.Checkpoint = "" }, 1},
		"windows":       {func(*rig) { canPostpone = false }, 1},
		"cannot write":  {func(r *rig) { os.Mkdir(filepath.Join(r.slot, temporaryExitFile), 0o755) }, 1},
	} {
		t.Run(name, func(t *testing.T) {
			was := canPostpone
			defer func() { canPostpone = was }()
			r := slowRig(t, 11.8)
			c.set(r)
			if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonSlow || res.Code != c.code {
				t.Errorf("%+v, want slow, %d", res, c.code)
			}
			if st, err := os.Stat(filepath.Join(r.slot, temporaryExitFile)); err == nil && st.Mode().IsRegular() {
				t.Error("postponed")
			}
		})
	}
	t.Run("no tier fits", func(t *testing.T) {
		r := newRig(t)
		r.dev = card4080
		pinnedModel(t, r, "big")
		refused(t, r, ReasonEngine, "needs a card with at least")
		if _, why := postponement(t, r); why != "" {
			t.Errorf("postponed: %s", why)
		}
	})
}

func TestPostponeReason(t *testing.T) {
	if got := postponeReason("a <b> & c\n\x00é d"); got != "a b  c d" {
		t.Errorf("%q", got)
	}
	if n := len(postponeReason(strings.Repeat("x", 999))); n != postponeReasonMax {
		t.Errorf("%d bytes", n)
	}
}
