// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

// grantRig is a bridge with the validator and the grant program for results that were never
// reported or failed on their host.
func grantRig(t *testing.T, edit ...func(*Config)) *rig {
	return newRig(t, append([]func(*Config){func(c *Config) {
		c.Validator, c.GrantUnreported, c.MaxGrantedCredit = "bin/pilot_validator", "bin/pilot_grant_unreported", 150000
	}}, edit...)...)
}

// servedThenGone makes a pilot whose work unit BOINC sent to host 2 of user 1, which the bridge
// bound at the gateway, and whose result then timed out (or the client detached, or the host reported
// it as failed, with outcome): the bridge reports it, which ends the pilot. Its credit is the
// gateway's v, final.
func (r *rig) servedThenGone(t *testing.T, outcome int, v float64) string {
	t.Helper()
	vstate := ValidateStateInit
	if outcome == OutcomeClientError {
		vstate = ValidateStateInvalid // as BOINC's scheduler writes a result reported as failed
	}
	id := r.created(t, 1)[0]
	app := r.boinc.jobs[id].App
	r.boinc.setJob(id, Job{App: app, HasResult: true, ServerState: ServerStateInProgress, User: 1, Host: 2})
	if err := r.b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	r.boinc.setJob(id, Job{App: app, HasResult: true, ServerState: ServerStateOver, Outcome: outcome,
		ValidateState: vstate, User: 1, Host: 2})
	if err := r.b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if r.gw.pilots[id].State != protocol.PilotEnded {
		t.Fatalf("pilot %s not ended", id)
	}
	r.gw.credits[id] = Credit{Final: true, Credit: &v}
	return id
}

func TestUnreportedResultGetsItsPilotsCredit(t *testing.T) {
	r := grantRig(t)
	timedOut := r.servedThenGone(t, OutcomeNoReply, 1234.5)
	detached := r.servedThenGone(t, OutcomeClientDetached, 7)
	if r.gw.reported[timedOut] != protocol.OutcomeExpired {
		t.Errorf("reported %v", r.gw.reported)
	}
	if err := r.b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if r.boinc.granted[timedOut] != 1234.5 || r.boinc.granted[detached] != 7 || len(r.boinc.grantRuns) != 2 {
		t.Fatalf("granted %v in runs %v", r.boinc.granted, r.boinc.grantRuns)
	}
	if j := r.boinc.jobs[timedOut]; j.ValidateState != ValidateStateValid || !j.Claimed {
		t.Errorf("result %+v", j)
	}
	if r.b.st.unreported != 2 || len(r.boinc.validated) != 0 {
		t.Errorf("counted %d, validator runs %v", r.b.st.unreported, r.boinc.validated)
	}
	if !strings.Contains(r.logs.String(), "its pilot's credit granted") {
		t.Errorf("log: %s", r.logs)
	}
	// Never twice: later passes, and a new bridge on the same project (a restart), run nothing more.
	r.clk.add(validateRetry)
	r.b.Credit(ctx)
	b2, err := New(r.cfg, testKey, r.boinc, r.boinc, r.boinc, r.b.log)
	if err != nil {
		t.Fatal(err)
	}
	b2.Now = r.clk.now
	if err := b2.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if len(r.boinc.grantRuns) != 2 || r.boinc.granted[timedOut] != 1234.5 {
		t.Errorf("ran again: %v, granted %v", r.boinc.grantRuns, r.boinc.granted)
	}
}

// Withheld credit, a final 0 and zero_credit grant nothing; the gateway is asked again only after
// unreportedRecheck.
func TestUnreportedWithheldOrZeroGrantsNothing(t *testing.T) {
	r := grantRig(t)
	withheld := r.servedThenGone(t, OutcomeNoReply, 0)
	zero := 0.0
	r.gw.credits[withheld] = Credit{Final: true, Credit: &zero, Withheld: "model check"}
	idle := r.servedThenGone(t, OutcomeNoReply, 0)
	if err := r.b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if len(r.boinc.grantRuns) != 0 || r.boinc.jobs[withheld].Claimed || r.boinc.jobs[idle].Claimed {
		t.Fatalf("runs %v", r.boinc.grantRuns)
	}
	// A credit the gateway changes later (a hold lifted) is seen at the next recheck, not before.
	v := 5.0
	r.gw.credits[withheld] = Credit{Final: true, Credit: &v}
	r.clk.add(time.Hour)
	r.b.Credit(ctx)
	if len(r.boinc.grantRuns) != 0 {
		t.Fatalf("asked again before unreportedRecheck: %v", r.boinc.grantRuns)
	}
	r.clk.add(unreportedRecheck)
	r.b.Credit(ctx)
	if r.boinc.granted[withheld] != 5 || r.boinc.granted[idle] != 0 {
		t.Errorf("granted %v", r.boinc.granted)
	}

	r = grantRig(t, func(c *Config) { c.ZeroCredit = true })
	id := r.servedThenGone(t, OutcomeNoReply, 999)
	r.b.Credit(ctx)
	if len(r.boinc.grantRuns) != 0 || r.boinc.jobs[id].Claimed {
		t.Errorf("zero_credit granted: %v", r.boinc.grantRuns)
	}
}

// A result whose pilot the gateway never bound to it, or bound to another host or user, grants
// nothing.
func TestUnreportedPilotNotBoundToTheHostGrantsNothing(t *testing.T) {
	r := grantRig(t)
	other := r.servedThenGone(t, OutcomeNoReply, 50)
	r.gw.pilots[other].Host = "9" // the gateway's pilot ran for another BOINC host
	otherUser := r.servedThenGone(t, OutcomeNoReply, 50)
	r.gw.pilots[otherUser].User = "4"
	// Never bound: BOINC sent it, but the bind never reached the gateway, which ended the pilot.
	unbound := r.created(t, 1)[0]
	r.boinc.setJob(unbound, Job{App: r.boinc.jobs[unbound].App, HasResult: true, ServerState: ServerStateOver,
		Outcome: OutcomeNoReply, User: 1, Host: 2})
	r.gw.pilots[unbound].State = protocol.PilotEnded
	v := 50.0
	r.gw.credits[unbound] = Credit{Final: true, Credit: &v}
	if err := r.b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if len(r.boinc.grantRuns) != 0 {
		t.Fatalf("granted: %v", r.boinc.granted)
	}
	if n := strings.Count(r.logs.String(), "not bound to the result's BOINC host and user"); n != 3 {
		t.Errorf("%d warnings: %s", n, r.logs)
	}
}

// A grant interrupted after its claim: reported for a person and never run again, also after a
// restart.
func TestUnreportedGrantInterruptedAfterItsClaim(t *testing.T) {
	r := grantRig(t)
	id := r.servedThenGone(t, OutcomeNoReply, 3)
	r.boinc.grantDieAfterClaim = true
	err := r.b.Credit(ctx)
	if err == nil || !strings.Contains(err.Error(), "claimed it but did not finish") {
		t.Fatalf("error %v", err)
	}
	r.boinc.grantDieAfterClaim = false
	for i := 0; i < 3; i++ {
		r.clk.add(validateRetry)
		err = r.b.Credit(ctx)
	}
	b2, nerr := New(r.cfg, testKey, r.boinc, r.boinc, r.boinc, r.b.log)
	if nerr != nil {
		t.Fatal(nerr)
	}
	b2.Now = r.clk.now
	err2 := b2.Credit(ctx)
	if len(r.boinc.grantRuns) != 1 || r.boinc.granted[id] != 0 {
		t.Fatalf("the grant ran %d times on an interrupted result", len(r.boinc.grantRuns))
	}
	if err == nil || !strings.Contains(err.Error(), "check by hand") || err2 == nil || !strings.Contains(err2.Error(), "check by hand") {
		t.Errorf("later passes: %v; after a restart: %v", err, err2)
	}
}

// A gateway outage: an error, nothing run; the next try after five minutes grants.
func TestUnreportedGatewayOutage(t *testing.T) {
	r := grantRig(t)
	id := r.servedThenGone(t, OutcomeNoReply, 12)
	r.gw.outageSt = 503
	if err := r.b.Credit(ctx); err == nil {
		t.Fatal("no error in an outage")
	}
	r.gw.outageSt = 0
	r.clk.add(time.Minute)
	r.b.Credit(ctx)
	if len(r.boinc.grantRuns) != 0 {
		t.Fatalf("asked again at once: %v", r.boinc.grantRuns)
	}
	r.clk.add(5 * time.Minute)
	if err := r.b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if r.boinc.granted[id] != 12 {
		t.Errorf("granted %v", r.boinc.granted)
	}
}

// Credit not final yet: nothing until it is; a run the program refused: an error with its output,
// tried again after validateRetry.
func TestUnreportedWaitsForFinalAndRetriesARefusedRun(t *testing.T) {
	r := grantRig(t)
	id := r.servedThenGone(t, OutcomeNoReply, 0)
	finalAt := r.clk.now().Add(time.Hour)
	r.gw.credits[id] = Credit{FinalAt: &finalAt}
	r.b.Credit(ctx)
	if len(r.boinc.grantRuns) != 0 {
		t.Fatal("ran before the credit was final")
	}
	v := 8.0
	r.gw.credits[id] = Credit{Final: true, FinalAt: &finalAt, Credit: &v}
	r.boinc.grantRefuse = true
	r.clk.add(time.Hour + time.Minute)
	err := r.b.Credit(ctx)
	if err == nil || !strings.Contains(err.Error(), "left it as it was") || !strings.Contains(err.Error(), "nothing granted") {
		t.Fatalf("error %v", err)
	}
	r.boinc.grantRefuse = false
	r.clk.add(time.Minute)
	r.b.Credit(ctx)
	if len(r.boinc.grantRuns) != 1 {
		t.Fatalf("%d runs: retried before validateRetry", len(r.boinc.grantRuns))
	}
	r.clk.add(validateRetry)
	if err := r.b.Credit(ctx); err != nil || r.boinc.granted[id] != 8 {
		t.Errorf("the retry: %v, granted %v", err, r.boinc.granted)
	}
}

// Without grant_unreported, a never-reported result earns nothing, as before.
func TestUnreportedNeedsTheGrantProgram(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Validator, c.MaxGrantedCredit = "bin/pilot_validator", 150000 })
	r.servedThenGone(t, OutcomeNoReply, 10)
	if err := r.b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if len(r.boinc.grantRuns) != 0 {
		t.Errorf("runs %v", r.boinc.grantRuns)
	}
}

// A result its host reported as failed (the task crashed, or was aborted, after the pilot served)
// gets the pilot's final credit once, like one never reported: BOINC's validator never looks at it.
func TestFailedResultGetsItsPilotsCredit(t *testing.T) {
	r := grantRig(t)
	failed := r.servedThenGone(t, OutcomeClientError, 321.5)
	if r.gw.reported[failed] != protocol.OutcomeError {
		t.Errorf("reported %v", r.gw.reported)
	}
	if err := r.b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if r.boinc.granted[failed] != 321.5 || len(r.boinc.grantRuns) != 1 {
		t.Fatalf("granted %v in runs %v", r.boinc.granted, r.boinc.grantRuns)
	}
	if j := r.boinc.jobs[failed]; j.ValidateState != ValidateStateValid || !j.Claimed || j.Outcome != OutcomeClientError {
		t.Errorf("result %+v", j)
	}
	// The validator's path never saw it: no credit file, no validator run.
	if r.b.st.unreported != 1 || r.b.st.credited != 0 || len(r.boinc.validated) != 0 {
		t.Errorf("counted %d, credit files %d, validator runs %v", r.b.st.unreported, r.b.st.credited, r.boinc.validated)
	}
	if !strings.Contains(r.logs.String(), "result failed on its host; its pilot's credit granted") {
		t.Errorf("log: %s", r.logs)
	}
	// Never twice: later passes, and a new bridge on the same project (a restart), run nothing more.
	r.clk.add(validateRetry)
	r.b.Credit(ctx)
	r.clk.add(unreportedRecheck)
	r.b.Credit(ctx)
	b2, err := New(r.cfg, testKey, r.boinc, r.boinc, r.boinc, r.b.log)
	if err != nil {
		t.Fatal(err)
	}
	b2.Now = r.clk.now
	if err := b2.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if len(r.boinc.grantRuns) != 1 || r.boinc.granted[failed] != 321.5 {
		t.Errorf("ran again: %v, granted %v", r.boinc.grantRuns, r.boinc.granted)
	}
}

// A failed result earns only what the gateway holds as final for its pilot: one that served nothing
// (a final 0), one whose credit the gateway withheld, one whose credit is not final yet and one
// whose pilot ran for another host get nothing, and withheld credit stays withheld on later passes.
func TestFailedResultEarnsOnlyWhatTheGatewayHolds(t *testing.T) {
	r := grantRig(t)
	idle := r.servedThenGone(t, OutcomeClientError, 0)
	withheld := r.servedThenGone(t, OutcomeClientError, 0)
	v := 40.0
	r.gw.credits[withheld] = Credit{Final: true, Credit: &v, Withheld: "model check"}
	held := r.servedThenGone(t, OutcomeClientError, 0)
	finalAt := r.clk.now().Add(time.Hour)
	r.gw.credits[held] = Credit{FinalAt: &finalAt}
	other := r.servedThenGone(t, OutcomeClientError, 50)
	r.gw.pilots[other].Host = "9"
	for i := 0; i < 3; i++ {
		if err := r.b.Credit(ctx); err != nil {
			t.Fatal(err)
		}
		r.clk.add(unreportedRecheck + time.Minute)
	}
	if len(r.boinc.grantRuns) != 0 {
		t.Fatalf("granted: %v in runs %v", r.boinc.granted, r.boinc.grantRuns)
	}
	for _, id := range []string{idle, withheld, held, other} {
		if j := r.boinc.jobs[id]; j.Claimed || j.ValidateState != ValidateStateInvalid {
			t.Errorf("result of %s changed: %+v", id, j)
		}
	}
	if !strings.Contains(r.logs.String(), "result failed on its host; nothing to grant") {
		t.Errorf("log: %s", r.logs)
	}
}

// What the grant path must leave alone: a result that came back and whose credit the validator
// path withheld (success, marked invalid) is never granted, and a failed result is never given to
// the validator's path.
func TestFailedAndWithheldResultsKeepToTheirOwnPath(t *testing.T) {
	r := grantRig(t)
	// Came back, the gateway withheld its credit, the validator marked it invalid.
	back := r.created(t, 1)[0]
	app := r.boinc.jobs[back].App
	r.boinc.setJob(back, Job{App: app, HasResult: true, ServerState: ServerStateInProgress, User: 1, Host: 2})
	if err := r.b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	r.boinc.setJob(back, Job{App: app, HasResult: true, ServerState: ServerStateOver, Outcome: OutcomeSuccess,
		ValidateState: ValidateStateInvalid, Claimed: true, User: 1, Host: 2})
	if err := r.b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	v := 60.0
	r.gw.credits[back] = Credit{Final: true, Credit: &v} // even if the gateway lifted it later
	failed := r.servedThenGone(t, OutcomeClientError, 9)
	if err := r.b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if r.boinc.granted[back] != 0 || r.boinc.granted[failed] != 9 || len(r.boinc.grantRuns) != 1 {
		t.Errorf("granted %v in runs %v", r.boinc.granted, r.boinc.grantRuns)
	}
	if len(r.boinc.validated) != 0 || r.b.st.credited != 0 {
		t.Errorf("the validator's path ran: %v, credit files %d", r.boinc.validated, r.b.st.credited)
	}
}

// A grant on a failed result that was interrupted after its claim is reported and never run again.
func TestFailedResultGrantInterruptedAfterItsClaim(t *testing.T) {
	r := grantRig(t)
	id := r.servedThenGone(t, OutcomeClientError, 3)
	r.boinc.grantDieAfterClaim = true
	err := r.b.Credit(ctx)
	if err == nil || !strings.Contains(err.Error(), "claimed it but did not finish") {
		t.Fatalf("error %v", err)
	}
	r.boinc.grantDieAfterClaim = false
	for i := 0; i < 3; i++ {
		r.clk.add(validateRetry)
		err = r.b.Credit(ctx)
	}
	if len(r.boinc.grantRuns) != 1 || r.boinc.granted[id] != 0 {
		t.Fatalf("the grant ran %d times on an interrupted result", len(r.boinc.grantRuns))
	}
	if err == nil || !strings.Contains(err.Error(), "check by hand") {
		t.Errorf("later passes: %v", err)
	}
}

// BOINC moves a result to another host of the same user that reports it late. The grant program is
// given the host the bridge checked the pilot against, and refuses a result that is another's by then.
func TestGrantIsBoundToTheHostTheBridgeChecked(t *testing.T) {
	r := grantRig(t)
	id := r.servedThenGone(t, OutcomeClientError, 6)
	r.boinc.grantHostMoved = 5 // the result is host 5's when the program reads it
	err := r.b.Credit(ctx)
	if err == nil || !strings.Contains(err.Error(), "left it as it was") {
		t.Fatalf("error %v", err)
	}
	if r.boinc.granted[id] != 0 || r.boinc.jobs[id].Claimed {
		t.Errorf("granted %v, result %+v", r.boinc.granted, r.boinc.jobs[id])
	}
	// From then on the bridge reads the result as host 5's, which the pilot was not bound to.
	r.clk.add(validateRetry)
	if err := r.b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if len(r.boinc.grantRuns) != 1 || r.boinc.granted[id] != 0 {
		t.Errorf("runs %v, granted %v", r.boinc.grantRuns, r.boinc.granted)
	}
}
