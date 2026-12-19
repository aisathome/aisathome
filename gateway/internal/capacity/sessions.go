// Sessions per slot, measured: how many science sessions (leased tasks) one GPU slot keeps busy.
//
// A session alternates model calls with its own tool time (builds, checks), so one slot serves more than one
// session, by about 1 / the share of a session's time spent in model calls. That share moves with the
// workload (the scaffold, the tasks' difficulty, the tools' speed), so a constant set by hand goes stale
// without a word: set too high, the slots online look as if they covered the runner workers, and no pilot
// is asked for while workers wait at their slot gate. The Meter measures it instead, from the gateway's own
// counts, as Little's law gives it:
//
//	observed = leased model tasks / (busy science slots + science requests waiting for a slot)
//
// (a request waiting for a slot is a session that holds one as soon as one is free, so a full network
// does not read as more sessions per slot), smoothed by an exponential moving average with time constant
// MeterTau. A connector in measured mode then uses
//
//	measured = clamp(average, 1, its sessions_per_slot)          (1 before the first observation)
//	           and, while runner workers wait at their slot gate, at most clamp(observed now, 1, …): the
//	           average lags, and a worker that waits says the slots are full now
//	used     = measured × target_utilisation                     (default 0.85)
//
// for the slots online and for the pilots it asks for, and reach (runner autoscaling) uses the same value,
// so the two sides size each other by one number. The target keeps a slot busy about 85% of the time on
// average, so a session's model call seldom waits for one: pilots are sized for it, not for 100%.
//
// SPDX-License-Identifier: Apache-2.0
package capacity

import (
	"math"
	"sync"
	"time"
)

// Modes of a connector's sessions_per_slot_mode.
const (
	ModeConfigured = "configured" // sessions_per_slot as set (the default; "" too)
	ModeMeasured   = "measured"   // measured by the Meter, sessions_per_slot its ceiling
)

// MeterTau is the Meter's time constant: an observation's weight falls to 1/e after this long.
const MeterTau = 30 * time.Minute

// DefaultTarget is the default target utilisation of a slot in measured mode.
const DefaultTarget = 0.85

// Meter is the moving average of the observed sessions per slot. The zero value is ready.
type Meter struct {
	mu      sync.Mutex
	avg     float64 // guarded by mu
	now     float64 // the last observation; guarded by mu
	at      time.Time
	ok      bool
	waiting int     // runner workers waiting at their slot gate at the last sample; guarded by mu
	gate    float64 // leased model tasks per slot online at the last sample: what the slot gates admit; guarded by mu
}

// Reading is a Meter's state at one moment.
type Reading struct {
	Average float64 // the moving average; 0 before an observation
	Now     float64 // the last observation; 0 before one
	OK      bool    // some observation was made
	Waiting int     // runner workers waiting at their slot gate at the last sample
	Gate    float64 // leased model tasks per slot online at the last sample (0 without a slot online)
}

// Observe records a sample at now: leased model tasks, the slots they hold or wait for (busy science slots
// plus science requests waiting for a slot), the science slots online, and the runner workers waiting at
// their slot gate. A sample without a leased task or a slot in use observes nothing (the average holds),
// but its waiting workers and the gate's admission (leased per slot online) count.
func (m *Meter) Observe(leased, slots, online, waiting int, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.waiting = max(waiting, 0)
	m.gate = 0
	if online > 0 {
		m.gate = float64(max(leased, 0)) / float64(online)
	}
	if leased <= 0 || slots <= 0 {
		return
	}
	v := float64(leased) / float64(slots)
	m.now = v
	switch dt := now.Sub(m.at); {
	case !m.ok || dt > 4*MeterTau: // the first, or after a long gap: the past says nothing
		m.avg = v
	case dt > 0:
		a := 1 - math.Exp(-float64(dt)/float64(MeterTau))
		m.avg += a * (v - m.avg)
	}
	m.at, m.ok = now, true
}

// Read is the Meter's state now.
func (m *Meter) Read() Reading {
	m.mu.Lock()
	defer m.mu.Unlock()
	return Reading{Average: m.avg, Now: m.now, OK: m.ok, Waiting: m.waiting, Gate: m.gate}
}

// Measured is the sessions per slot measured (the file's comment), within [1, ceiling]: 1 before an
// observation, and with the waiting workers' correction. ceiling below 1 counts as 1.
func Measured(r Reading, ceiling int) float64 {
	hi := float64(max(ceiling, 1))
	if !r.OK {
		return 1
	}
	v := min(max(r.Average, 1), hi)
	if r.Waiting > 0 {
		// Workers wait at their gates: the gates admit only the leases per slot online they hold now, however
		// few of those leases call the model at the moment (leased / busy can be well above it). Counting more
		// would cover the waiting workers with sessions the gates never let in, and ask for no pilot.
		if r.Gate > 0 { // 0: no slot online or nothing leased at the last sample, so the gates said nothing
			v = min(v, max(r.Gate, 1))
		}
		if r.Now > 0 {
			v = min(v, max(r.Now, 1))
		}
	}
	return v
}

// SessionsPerSlot is what a connector uses: its sessions_per_slot (configured) in configured mode;
// Measured × target in measured mode (target outside (0, 1]: DefaultTarget). Rounded to a thousandth, the
// precision the demand counts in.
func SessionsPerSlot(mode string, configured int, target float64, r Reading) float64 {
	if mode != ModeMeasured {
		return float64(configured)
	}
	if !(target > 0 && target <= 1) {
		target = DefaultTarget
	}
	return math.Round(Measured(r, configured)*target*1000) / 1000
}
