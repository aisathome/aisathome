// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"context"
	"strings"
	"testing"
	"time"
)

const overCapLog = "pilot credit above max_granted_credit"

// A final credit above max_granted_credit is not granted (the validator would grant only the cap, and
// BOINC never looks at a valid result again): no credit file, no validator run, one error in the log,
// and the count in the status line. At or below the cap grants as before; raising the cap grants it.
func TestCreditAboveTheCapWaits(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Validator, c.MaxGrantedCredit = "bin/pilot_validator", 150000 })
	ids := r.created(t, 3)
	for _, id := range ids {
		r.boinc.setJob(id, Job{HasResult: true, ServerState: ServerStateOver, Outcome: OutcomeSuccess, User: 1, Host: 2})
	}
	over, at, below := 200000.0, 150000.0, 7.5
	r.gw.credits[ids[0]] = Credit{Final: true, Credit: &over}
	r.gw.credits[ids[1]] = Credit{Final: true, Credit: &at}
	r.gw.credits[ids[2]] = Credit{Final: true, Credit: &below}
	for pass := 0; pass < 3; pass++ {
		if err := r.b.Credit(ctx); err != nil {
			t.Fatal(err)
		}
		if _, ok := readCredit(t, r, ids[0]); ok {
			t.Fatalf("pass %d: credit file above the cap", pass)
		}
		if r.b.st.overCap != 1 {
			t.Fatalf("pass %d: over cap counted %d", pass, r.b.st.overCap)
		}
		r.b.logStatus()
		r.clk.add(validateRetry)
	}
	if n := strings.Count(r.logs.String(), overCapLog); n != 1 {
		t.Errorf("logged %d times, want once: %s", n, r.logs)
	}
	if !strings.Contains(r.logs.String(), "over_cap_waiting=1") {
		t.Errorf("status line: %s", r.logs)
	}
	for _, id := range ids[1:] {
		if r.boinc.jobs[id].ValidateState != ValidateStateValid {
			t.Errorf("%s at or below the cap not validated", id)
		}
	}
	if j := r.boinc.jobs[ids[0]]; j.ValidateState != ValidateStateInit || j.Claimed || len(r.boinc.validated) != 2 {
		t.Fatalf("result above the cap touched: %+v, runs %v", j, r.boinc.validated)
	}

	r.b.cfg.MaxGrantedCredit = 250000
	r.clk.add(overCapRecheck)
	if err := r.b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if got, ok := readCredit(t, r, ids[0]); !ok || got != "200000\n" {
		t.Fatalf("credit file %q %v after the cap was raised", got, ok)
	}
	if r.boinc.jobs[ids[0]].ValidateState != ValidateStateValid || r.b.st.overCap != 0 {
		t.Errorf("not validated after the cap was raised (over cap %d)", r.b.st.overCap)
	}
}

// A credit file already written with a number above the cap (by an older bridge, or before the cap was
// lowered) waits too: the validator is not run on it until the cap is raised.
func TestCreditFileAboveTheCapWaits(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Validator, c.MaxGrantedCredit = "bin/pilot_validator", 150000 })
	id := r.created(t, 1)[0]
	r.boinc.setJob(id, Job{HasResult: true, ServerState: ServerStateOver, Outcome: OutcomeSuccess, User: 1, Host: 2})
	v := 200000.0
	r.gw.credits[id] = Credit{Final: true, Credit: &v}
	if err := writeCredit(r.cfg.CreditDir, id, "200000"); err != nil {
		t.Fatal(err)
	}
	for pass := 0; pass < 2; pass++ {
		if err := r.b.Credit(ctx); err != nil {
			t.Fatal(err)
		}
		r.clk.add(validateRetry)
	}
	if len(r.boinc.validated) != 0 || strings.Count(r.logs.String(), overCapLog) != 1 {
		t.Fatalf("validator runs %v; log: %s", r.boinc.validated, r.logs)
	}
	r.b.cfg.MaxGrantedCredit = 200000
	if err := r.b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if r.boinc.jobs[id].ValidateState != ValidateStateValid {
		t.Errorf("not validated after the cap was raised")
	}
}

// The same for a result never reported: the grant program is not run while the credit is above the
// cap, and grants it in full once the cap is raised.
func TestUnreportedAboveTheCapWaits(t *testing.T) {
	r := grantRig(t)
	over := r.servedThenGone(t, OutcomeNoReply, 200000)
	at := r.servedThenGone(t, OutcomeNoReply, 150000)
	for pass := 0; pass < 3; pass++ {
		if err := r.b.Credit(ctx); err != nil {
			t.Fatal(err)
		}
		if r.b.st.overCap != 1 {
			t.Fatalf("pass %d: over cap counted %d", pass, r.b.st.overCap)
		}
		r.b.logStatus()
		r.clk.add(time.Hour)
	}
	if _, ok := r.boinc.granted[over]; ok || len(r.boinc.grantRuns) != 1 || r.boinc.granted[at] != 150000 {
		t.Fatalf("granted %v in runs %v", r.boinc.granted, r.boinc.grantRuns)
	}
	if n := strings.Count(r.logs.String(), overCapLog); n != 1 {
		t.Errorf("logged %d times, want once: %s", n, r.logs)
	}
	r.b.cfg.MaxGrantedCredit = 200000
	if err := r.b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if r.boinc.granted[over] != 200000 || r.b.st.overCap != 0 {
		t.Errorf("granted %v after the cap was raised (over cap %d)", r.boinc.granted, r.b.st.overCap)
	}
}

// deadlineStore gives the unreported results a report deadline, as the database does.
type deadlineStore struct {
	*fakeBOINC
	deadline time.Time
}

func (d deadlineStore) Unreported(ctx context.Context, since time.Time, after int64, limit int) ([]Unreported, error) {
	rows, err := d.fakeBOINC.Unreported(ctx, since, after, limit)
	for i := range rows {
		rows[i].Deadline = d.deadline
	}
	return rows, err
}

// On its last day in the bridge's window, an unreported result above the cap is granted the cap rather
// than nothing.
func TestUnreportedAboveTheCapOnItsLastDay(t *testing.T) {
	r := grantRig(t)
	id := r.servedThenGone(t, OutcomeNoReply, 200000)
	r.b.store = deadlineStore{r.boinc, r.clk.now().Add(-unreportedWindow + 2*overCapLastDay)}
	if err := r.b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if len(r.boinc.grantRuns) != 0 {
		t.Fatalf("granted before its last day: %v", r.boinc.granted)
	}
	r.b.logStatus()
	r.clk.add(overCapLastDay + time.Minute)
	if err := r.b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	// The grant program caps it (the fake does not).
	if len(r.boinc.grantRuns) != 1 || r.boinc.granted[id] != 200000 || r.b.st.overCap != 0 {
		t.Fatalf("runs %v, granted %v, over cap %d", r.boinc.grantRuns, r.boinc.granted, r.b.st.overCap)
	}
	if !strings.Contains(r.logs.String(), "granted only max_granted_credit") {
		t.Errorf("log: %s", r.logs)
	}
}

// A claimed result with a credit file above the cap is still reported as stuck, not as waiting for the
// cap; and without a validator the bridge writes every credit file, as before.
func TestAboveTheCapKeepsStuckAndFilesWithoutAValidator(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Validator, c.MaxGrantedCredit = "bin/pilot_validator", 150000 })
	id := r.created(t, 1)[0]
	r.boinc.setJob(id, Job{HasResult: true, ServerState: ServerStateOver, Outcome: OutcomeSuccess, User: 1, Host: 2,
		Claimed: true})
	v := 200000.0
	r.gw.credits[id] = Credit{Final: true, Credit: &v}
	if err := writeCredit(r.cfg.CreditDir, id, "200000"); err != nil {
		t.Fatal(err)
	}
	if err := r.b.Credit(ctx); err == nil || r.b.st.stuck != 1 || r.b.st.overCap != 0 {
		t.Fatalf("err %v, stuck %d, over cap %d", err, r.b.st.stuck, r.b.st.overCap)
	}

	r2 := newRig(t, func(c *Config) { c.GrantUnreported, c.MaxGrantedCredit = "bin/pilot_grant_unreported", 150000 })
	id2 := r2.created(t, 1)[0]
	r2.boinc.setJob(id2, Job{HasResult: true, ServerState: ServerStateOver, Outcome: OutcomeSuccess, User: 1, Host: 2})
	r2.gw.credits[id2] = Credit{Final: true, Credit: &v}
	if err := r2.b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if got, ok := readCredit(t, r2, id2); !ok || got != "200000\n" {
		t.Fatalf("credit file %q %v without a validator", got, ok)
	}
}
