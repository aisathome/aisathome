// SPDX-License-Identifier: Apache-2.0
package capacity

import (
	"math"
	"testing"
	"time"
)

// The average follows the observations with time constant MeterTau; samples without a leased task or a
// slot in use observe nothing; a long gap starts afresh.
func TestMeter(t *testing.T) {
	t.Parallel()
	var m Meter
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if r := m.Read(); r.OK || Measured(r, 2) != 1 {
		t.Fatalf("before any observation: %+v", r)
	}
	m.Observe(8, 4, 4, 0, t0) // 2 sessions a slot
	if r := m.Read(); !r.OK || r.Average != 2 || r.Now != 2 {
		t.Fatalf("the first observation: %+v", r)
	}
	m.Observe(4, 4, 4, 0, t0.Add(MeterTau)) // 1 a slot, one time constant later
	want := 2 + (1-math.Exp(-1))*(1-2)
	if r := m.Read(); math.Abs(r.Average-want) > 1e-9 || r.Now != 1 {
		t.Fatalf("after %s: %+v, want average %.4f", MeterTau, r, want)
	}
	m.Observe(0, 3, 3, 5, t0.Add(2*MeterTau)) // nothing leased: the average holds, the waiting count is new
	if r := m.Read(); math.Abs(r.Average-want) > 1e-9 || r.Waiting != 5 {
		t.Fatalf("an empty sample: %+v", r)
	}
	m.Observe(6, 2, 2, 0, t0.Add(7*MeterTau)) // after a long gap
	if r := m.Read(); r.Average != 3 {
		t.Fatalf("after a gap: %+v", r)
	}
}

// Measured clamps to [1, ceiling], and while workers wait at their gate, the observation now bounds a
// lagging average from above. SessionsPerSlot applies the mode and the target.
func TestSessionsPerSlot(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		r       Reading
		ceiling int
		want    float64
	}{
		{"no data", Reading{}, 2, 1},
		{"within", Reading{Average: 1.4, Now: 1.6, OK: true}, 2, 1.4},
		{"above the ceiling", Reading{Average: 2.6, Now: 2.6, OK: true}, 2, 2},
		{"below 1", Reading{Average: 0.7, Now: 0.7, OK: true}, 2, 1},
		{"workers waiting, the average lags", Reading{Average: 2, Now: 8.0 / 7, OK: true, Waiting: 4}, 2, 8.0 / 7},
		{"workers waiting, the average lower", Reading{Average: 1.1, Now: 1.5, OK: true, Waiting: 4}, 2, 1.1},
		{"a ceiling of 0", Reading{Average: 1.5, OK: true}, 0, 1},
	} {
		if got := Measured(c.r, c.ceiling); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	r := Reading{Average: 8.0 / 7, Now: 8.0 / 7, OK: true, Waiting: 4}
	for _, c := range []struct {
		mode   string
		target float64
		want   float64
	}{
		{ModeConfigured, 0.85, 2}, {"", 0.85, 2}, {ModeMeasured, 0.85, 0.971}, {ModeMeasured, 0, 0.971}, {ModeMeasured, 1, 1.143},
	} {
		if got := SessionsPerSlot(c.mode, 2, c.target, r); got != c.want {
			t.Errorf("%q at %v: %v, want %v", c.mode, c.target, got, c.want)
		}
	}
}

// The review's case: one lease per slot at the gates (7 slots online, 7 leases), only 4 of them calling the
// model now (7/4 = 1.75 a busy slot), and workers waiting: the measured value is the gates' 1, not 1.75, so
// the demand does not count sessions the gates never admit.
func TestMeasuredGateBound(t *testing.T) {
	t.Parallel()
	var m Meter
	t0 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	m.Observe(7, 4, 7, 3, t0)
	if v := Measured(m.Read(), 2); v != 1 {
		t.Fatalf("measured %v with workers waiting at a one-per-slot gate, want 1", v)
	}
	if v := SessionsPerSlot(ModeMeasured, 2, 0.85, m.Read()); v != 0.85 {
		t.Fatalf("sessions per slot %v, want 0.85", v)
	}
	// the gates admit 2 a slot (14 leases on 7 slots): they no longer bound the average
	m.Observe(14, 7, 7, 2, t0.Add(time.Minute))
	if r := m.Read(); Measured(r, 2) != min(max(r.Average, 1), 2) {
		t.Fatalf("measured %v with gates admitting 2 a slot, average %v", Measured(r, 2), r.Average)
	}
}
