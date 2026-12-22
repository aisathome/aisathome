// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"context"
	"encoding/json"
	"errors"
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
		t.Skip("no postponement on this system")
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
// a pilot without a slot, and where the client would not look (no system the node is built for).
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
		"elsewhere":     {func(*rig) { canPostpone = false }, 1},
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

// On Windows the pilot ends the wrapper, its parent, before it exits, so that the wrapper writes no finish
// file: only after the postponement is written, and only while the wrapper is the parent it started under.
// When the wrapper cannot be ended, the refusal stays an error.
func TestPostponeEndsTheWrapper(t *testing.T) {
	was, could := endsWrapper, canPostpone
	defer func() { endsWrapper, canPostpone = was, could }()
	canPostpone = true
	const wrapper = 4242
	for _, c := range []struct {
		name       string
		windows    bool
		parent     int // the parent when the card is refused
		served     bool
		endErr     error
		code       int
		postponed  bool
		endedCalls int
		says       string // the summary's last sentence
	}{
		{"ends the wrapper", true, wrapper, false, nil, 0, true, 1, "The task is postponed; AIs@home tries this GPU again after "},
		{"cannot end it", true, wrapper, false, errors.New("access denied"), 1, false, 1, "The task ends with an error."},
		{"the wrapper is gone", true, 0, false, nil, 1, false, 0, "The task ends with an error."},
		{"another parent", true, 4343, false, nil, 1, false, 0, "The task ends with an error."},
		{"served before", true, wrapper, true, nil, 0, false, 0, "The task ends; what it served before still counts."},
		{"linux", false, wrapper, false, nil, 0, true, 0, "The task is postponed; AIs@home tries this GPU again after "},
	} {
		t.Run(c.name, func(t *testing.T) {
			endsWrapper = c.windows
			slot := t.TempDir()
			o := Options{Checkpoint: filepath.Join(slot, "pilot_checkpoint"), MinTPS: 12, Summary: filepath.Join(slot, "summary.json")}
			if c.served {
				os.WriteFile(o.Checkpoint+".served", nil, 0o644)
			}
			parent, ended := wrapper, 0
			r := newPilotRun(o, Deps{
				Parent: func() int { return parent },
				endWrapper: func(pid int) error {
					ended++
					if pid != wrapper {
						t.Errorf("ended %d, want the wrapper %d", pid, wrapper)
					}
					if _, err := os.Stat(filepath.Join(slot, temporaryExitFile)); err != nil {
						t.Errorf("the wrapper ended before the postponement was written: %v", err)
					}
					if _, err := os.Stat(o.Summary); err != nil {
						t.Errorf("the wrapper ended before the summary was written: %v", err)
					}
					return c.endErr
				},
			})
			r.dev = Device{TotalMiB: 16304}
			parent = c.parent
			code := r.refuse(slowRefusal(r.dev, speedPass{TPS: 5.2, At: time.Now(), OthersMiB: 9830, OthersWhen: othersDuring}, nil, 12),
				Summary{Reason: ReasonSlow})
			_, err := os.Stat(filepath.Join(slot, temporaryExitFile))
			if code != c.code || (err == nil) != c.postponed || ended != c.endedCalls {
				t.Errorf("code %d, postponed %v, wrapper ended %d times; want %d, %v, %d", code, err == nil, ended, c.code, c.postponed, c.endedCalls)
			}
			var s Summary
			b, _ := os.ReadFile(o.Summary)
			if json.Unmarshal(b, &s); !strings.Contains(s.Error, c.says) || s.Reason != ReasonSlow {
				t.Errorf("summary %+v, want %q", s, c.says)
			}
		})
	}
}

func TestWrapperProgram(t *testing.T) {
	for name, want := range map[string]bool{
		"wrapper_0123456789ab.exe": true, "wrapper_26019_windows_x86_x64.exe": true, "WRAPPER_X.EXE": true,
		"cmd.exe": false, "powershell.exe": false, "go.exe": false, "wrapper": false, "aisathome-node.exe": false,
	} {
		if got := wrapperProgram(name); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}

// The postponement names the other programs' memory on the card, when it was counted.
func TestPostponeNamesOthers(t *testing.T) {
	could := canPostpone
	defer func() { canPostpone = could }()
	canPostpone = true
	slot := t.TempDir()
	at := time.Date(2026, 1, 2, 12, 4, 0, 0, time.UTC)
	r := newPilotRun(Options{Checkpoint: filepath.Join(slot, "pilot_checkpoint"), MinTPS: 12},
		Deps{endWrapper: func(int) error { return nil }, Now: func() time.Time { return at }})
	r.dev = Device{TotalMiB: 16304}
	for _, c := range []struct {
		p    speedPass
		want string
	}{
		{speedPass{TPS: 5.2, At: at, OthersMiB: 9830, OthersWhen: othersDuring},
			"this GPU writes 5.2 tokens/s after a long prompt, AIs@home needs 12; other programs use 9.6 of its 15.9 GB; tried again after 2 Jan 18:04 UTC"},
		{speedPass{TPS: 11.8, At: at},
			"this GPU writes 11.8 tokens/s after a long prompt, AIs@home needs 12; tried again after 2 Jan 18:04 UTC"},
	} {
		if code := r.refuse(slowRefusal(r.dev, c.p, nil, 12), Summary{}); code != 0 {
			t.Fatalf("code %d", code)
		}
		b, _ := os.ReadFile(filepath.Join(slot, temporaryExitFile))
		if _, why, _ := strings.Cut(strings.TrimSuffix(string(b), "\n"), "\n"); why != c.want {
			t.Errorf("reason %q, want %q", why, c.want)
		}
	}
}
