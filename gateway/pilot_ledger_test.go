// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// endPilot connects and ends pilot id ("pilot: idle") an hour later.
func (r *pilotRig) endPilotIdle(id string) {
	r.t.Helper()
	if ok, err := r.g.sci.pilotConnected(id, "", r.clock()); !ok || err != nil {
		r.t.Fatalf("connect %s: %v %v", id, ok, err)
	}
	since := r.clock()
	r.advance(time.Hour)
	if err := r.g.sci.pilotDisconnected(id, "pilot: idle", since, r.clock()); err != nil {
		r.t.Fatal(err)
	}
}

func gunzipBody(t *testing.T, f exportFile) string {
	t.Helper()
	z, err := gzip.NewReader(bytes.NewReader(f.body))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(z)
	return string(b)
}

// A pilot's credit reaches the public ledger once, when it is final: never answer by answer (the same
// tokens are not also a node's credit), capped as its record is, under its account and one host per
// connector host, then on the leaderboard and in the exports for an account with a username.
func TestPilotCreditIntoLedgerOnceFinal(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil) // the boinc connector caps a pilot at 10, an account's day at 15
	r.optIn("gh:5", "5", false)
	if err := r.g.accounts.SetUsername("gh:5", "Cruncher"); err != nil {
		t.Fatal(err)
	}
	id, cred := r.create()
	r.bind(id, "5")
	n := r.pilotNode(cred, 1)
	for _, c := range []float64{4, 9} { // 13 metered, 10 after the pilot's cap
		r.g.pilotServed(n, &usageRecord{Time: r.clock(), Outcome: "ok", Credit: c, Tokens: &creditTokens{Prompt: 10, Completion: 5}})
	}
	r.g.editRoutingForTest(func(rs *routingView) { delete(rs.node, n.id) })
	r.endPilotIdle(id)

	ledgerFinalPilots(r.g)
	if e := r.g.credit.account("gh:5"); e != nil {
		t.Fatalf("in the ledger before the credit is final: %+v", e)
	}
	if e := r.g.credit.node(id); e != nil {
		t.Fatalf("the pilot is a node in the ledger: %+v", e)
	}
	r.advance(24 * time.Hour)
	ledgerFinalPilots(r.g)
	ledgerFinalPilots(r.g) // a second pass adds nothing
	e := r.g.credit.account("gh:5")
	if e == nil || e.Total != 10 || e.TodayAt(r.clock()) != 10 {
		t.Fatalf("account after the hold: %+v, want 10 (the pilot's cap), today", e)
	}
	h := r.g.credit.pilotHost("boinc:h5:gh:5")
	if h == nil || h.Total != 10 || h.Account != "gh:5" {
		t.Fatalf("connector host in the ledger: %+v", h)
	}
	if ok, _ := r.g.sci.markLedgered(id, r.clock()); ok {
		t.Error("a pilot already in the ledger can be marked again")
	}
	// A restored copy of the science database has the pilot unmarked: the ledger still knows it.
	if _, err := r.g.sci.db.Exec(`UPDATE pilots SET ledger_at = NULL WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	ledgerFinalPilots(r.g)
	if e := r.g.credit.account("gh:5"); e.Total != 10 {
		t.Fatalf("after a restore of the science database: %v, want 10 once", e.Total)
	}
	if ok, _ := r.g.sci.markLedgered(id, r.clock()); ok {
		t.Error("the restored pilot was not marked again")
	}

	// A second pilot on the same BOINC host is the same host; one on another host is another.
	id2, cred2 := r.create()
	r.bind(id2, "5")
	n2 := r.pilotNode(cred2, 1)
	r.g.pilotServed(n2, &usageRecord{Time: r.clock(), Outcome: "ok", Credit: 2, Tokens: &creditTokens{}})
	r.g.editRoutingForTest(func(rs *routingView) { delete(rs.node, n2.id) })
	r.endPilotIdle(id2)
	r.advance(24 * time.Hour)
	ledgerFinalPilots(r.g)
	if e := r.g.credit.account("gh:5"); e.Total != 12 {
		t.Fatalf("account after two pilots: %v", e.Total)
	}
	if h := r.g.credit.pilotHost("boinc:h5:gh:5"); h.Total != 12 {
		t.Fatalf("host after two pilots: %v", h.Total)
	}
	id3, cred3 := r.create()
	r.want(200, "POST", pilotsPath+"/"+id3+"/bind", testConnectorKey, map[string]any{"user": "5", "host": "h6", "team": "7"})
	n3 := r.pilotNode(cred3, 1)
	r.g.pilotServed(n3, &usageRecord{Time: r.clock(), Outcome: "ok", Credit: 1, Tokens: &creditTokens{}})
	r.g.editRoutingForTest(func(rs *routingView) { delete(rs.node, n3.id) })
	r.endPilotIdle(id3)
	r.advance(24 * time.Hour)
	ledgerFinalPilots(r.g)
	if h := r.g.credit.pilotHost("boinc:h6:gh:5"); h == nil || h.Total != 1 {
		t.Fatalf("a pilot on another BOINC host: %+v", h)
	}

	b := r.g.leaderboard(r.clock())
	top := b["top"].([]boardRow)
	if len(top) != 1 || top[0].Name != "Cruncher" || top[0].Total != 13 || top[0].Nodes != 2 {
		t.Fatalf("leaderboard: %+v", top)
	}
	files := r.g.exports(r.clock())
	users, hosts := gunzipBody(t, files["user.gz"]), gunzipBody(t, files["host.gz"])
	if !strings.Contains(users, "<name>Cruncher</name>") || !strings.Contains(users, "<total_credit>13.000000</total_credit>") {
		t.Errorf("user.gz:\n%s", users)
	}
	if strings.Count(hosts, "<host>") != 2 || !strings.Contains(hosts, "<total_credit>12.000000</total_credit>") ||
		strings.Contains(hosts, "h5") || strings.Contains(hosts, "boinc") || strings.Contains(hosts, "p-") || strings.Contains(hosts, "gh:") {
		t.Errorf("host.gz (two hosts, by the ledger's number only):\n%s", hosts)
	}
}

// Withheld credit (a guard hold, or a held host) adds nothing, and the pilot is not looked at again;
// nor is credit that stays in the hold.
func TestPilotLedgerWithheldAddsNothing(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil)
	r.optIn("gh:5", "5", false)
	id, cred := r.create()
	r.bind(id, "5")
	n := r.pilotNode(cred, 1)
	r.g.pilotServed(n, &usageRecord{Time: r.clock(), Outcome: "ok", Credit: 3, Tokens: &creditTokens{}})
	r.g.editRoutingForTest(func(rs *routingView) { delete(rs.node, n.id) })
	r.endPilotIdle(id)
	if err := r.g.sci.withholdPilot(id, "guard: download-and-execute"); err != nil {
		t.Fatal(err)
	}
	r.advance(24 * time.Hour)
	ledgerFinalPilots(r.g)
	if e := r.g.credit.account("gh:5"); e != nil {
		t.Fatalf("withheld credit in the ledger: %+v", e)
	}
	if ok, _ := r.g.sci.markLedgered(id, r.clock()); ok {
		t.Error("a withheld pilot is looked at again")
	}
	// A host hold that never reached the record withholds too (as the connector is told).
	id2, cred2 := r.create()
	r.bind(id2, "5")
	n2 := r.pilotNode(cred2, 1)
	r.g.pilotServed(n2, &usageRecord{Time: r.clock(), Outcome: "ok", Credit: 3, Tokens: &creditTokens{}})
	r.g.editRoutingForTest(func(rs *routingView) { delete(rs.node, n2.id) })
	if err := r.g.accounts.HoldHost(HostHold{Connector: "boinc", Kind: HoldHost, ID: "h5", User: "5", At: r.clock(), Rule: "test", Pilot: "p-000000000000"}); err != nil {
		t.Fatal(err)
	}
	r.endPilotIdle(id2)
	r.advance(24 * time.Hour)
	ledgerFinalPilots(r.g)
	if e := r.g.credit.account("gh:5"); e != nil {
		t.Fatalf("credit of a held host in the ledger: %+v", e)
	}
	// The ledger's 0 is written to the record first: lifting the hold later does not make the credit
	// endpoint answer the original amount while the site keeps 0.
	if p, _ := r.g.sci.pilot("boinc", id2); p == nil || p.Withheld == "" || !r.ledgerMarked(id2) {
		t.Fatalf("held pilot after the pass: %+v marked %v, want withheld in its record and marked", p, r.ledgerMarked(id2))
	}
}

// While the unrecorded holds have overflowed (every node held until a restart), no credit is final:
// a 0 written then would withhold every pilot for good. After the restart it goes in as earned.
func TestPilotLedgerWaitsOutOverflowedHolds(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil)
	r.optIn("gh:5", "5", false)
	id := r.endedUnmarkedPilot(3)
	r.g.unrec.mu.Lock()
	r.g.unrec.full = true
	r.g.unrec.mu.Unlock()
	p, _ := r.g.sci.pilot("boinc", id)
	if cv := pilotCreditNow(r.g, p, pilotHold(r.g.connCfgs.Load(), "boinc"), r.clock()); cv.Final {
		t.Fatalf("credit final while every node is held: %+v", cv)
	}
	ledgerFinalPilots(r.g)
	if p, _ := r.g.sci.pilot("boinc", id); r.g.credit.account("gh:5") != nil || r.ledgerMarked(id) || p.Withheld != "" {
		t.Fatalf("pilot taken or withheld during the overflow: %+v marked %v", p, r.ledgerMarked(id))
	}
	r.g.unrec.mu.Lock()
	r.g.unrec.full = false
	r.g.unrec.mu.Unlock()
	ledgerFinalPilots(r.g)
	if e := r.g.credit.account("gh:5"); e == nil || e.Total != 3 {
		t.Fatalf("after the overflow: %+v, want 3", e)
	}
}

// A new hold on a host whose earlier hold ran out is a hold of its own: a pilot that ran between the
// two is not covered, and its credit goes in.
func TestPilotLedgerHoldGapNotCovered(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil)
	r.optIn("gh:5", "5", false)
	until := r.clock().Add(time.Minute)
	if err := r.g.accounts.HoldHost(HostHold{Connector: "boinc", Kind: HoldHost, ID: "h5", User: "5", At: r.clock(), Until: &until, Rule: "test", Pilot: "p-000000000000"}); err != nil {
		t.Fatal(err)
	}
	r.advance(time.Hour) // the hold ran out
	id := r.endedUnmarkedPilot(3)
	if err := r.g.accounts.HoldHost(HostHold{Connector: "boinc", Kind: HoldHost, ID: "h5", User: "5", At: r.clock(), Rule: "test", Pilot: "p-000000000001"}); err != nil {
		t.Fatal(err)
	}
	ledgerFinalPilots(r.g)
	if e := r.g.credit.account("gh:5"); e == nil || e.Total != 3 || !r.ledgerMarked(id) {
		t.Fatalf("a pilot between two holds: %+v, want 3", e)
	}
}

// Credit that becomes final just before UTC midnight counts in that day's credit, even when the pass
// that adds it runs just after.
func TestPilotLedgerCreditOnTheDayItBecameFinal(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil)
	r.optIn("gh:5", "5", false)
	id, cred := r.create()
	r.bind(id, "5")
	n := r.pilotNode(cred, 1)
	r.g.pilotServed(n, &usageRecord{Time: r.clock(), Outcome: "ok", Credit: 4, Tokens: &creditTokens{}})
	r.g.editRoutingForTest(func(rs *routingView) { delete(rs.node, n.id) })
	r.endPilotIdle(id)
	p, _ := r.g.sci.pilot("boinc", id)
	finalAt := *pilotCreditNow(r.g, p, pilotHold(r.g.connCfgs.Load(), "boinc"), r.clock()).FinalAt
	midnight := finalAt.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	r.advance(midnight.Add(time.Minute).Sub(r.clock()))
	ledgerFinalPilots(r.g)
	e := r.g.credit.account("gh:5")
	if e == nil || e.Total != 4 || e.Day != utcDay(finalAt) || e.TodayAt(r.clock()) != 0 || e.TodayAt(finalAt) != 4 {
		t.Fatalf("account %+v, want 4 on %s (when it became final), none on %s", e, utcDay(finalAt), utcDay(r.clock()))
	}
}

// An unclaimed account's final pilot credit counts in the anonymous totals; when its person claims the
// BOINC user, the entry merges into theirs with its host.
func TestPilotLedgerUnclaimedThenMerged(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil)
	id, cred := r.create()
	r.bind(id, "8") // no account linked: the pilot makes an unclaimed one
	n := r.pilotNode(cred, 1)
	r.g.pilotServed(n, &usageRecord{Time: r.clock(), Outcome: "ok", Credit: 6, Tokens: &creditTokens{}})
	r.g.editRoutingForTest(func(rs *routingView) { delete(rs.node, n.id) })
	r.endPilotIdle(id)
	r.advance(24 * time.Hour)
	ledgerFinalPilots(r.g)
	p, _ := r.g.sci.pilot("boinc", id)
	if !strings.HasPrefix(p.account, "cx:") {
		t.Fatalf("pilot account %q, want an unclaimed one", p.account)
	}
	if e := r.g.credit.account(p.account); e == nil || e.Total != 6 {
		t.Fatalf("unclaimed account in the ledger: %+v", e)
	}
	anon := r.g.leaderboard(r.clock())["anonymous"].(map[string]any)
	if anon["credit"] != 6.0 || anon["count"] != 1 {
		t.Fatalf("anonymous totals: %v", anon)
	}
	if err := r.g.accounts.AddAccount("gh:9", r.clock()); err != nil {
		t.Fatal(err)
	}
	r.g.credit.grant("n-own", "gh:9", "", 1, time.Time{}, time.Time{}, r.clock()) // a node of its own
	rac := r.g.credit.account(p.account).RAC(r.clock()) + r.g.credit.account("gh:9").RAC(r.clock())
	if !r.g.credit.mergeAccount(p.account, "gh:9") || r.g.credit.mergeAccount(p.account, "gh:9") {
		t.Fatal("merge: want it to move once")
	}
	if e := r.g.credit.account("gh:9"); e == nil || e.Total != 7 || e.TodayAt(r.clock()) != 7 || !near(e.RAC(r.clock()), rac, 1e-9) {
		t.Fatalf("merged account: %+v", e)
	}
	if r.g.credit.account(p.account) != nil {
		t.Error("the unclaimed account's entry outlives the merge")
	}
	if h := r.g.credit.pilotHost("boinc:h8:gh:9"); h == nil || h.Account != "gh:9" {
		t.Errorf("the host did not follow: %+v", h)
	}
}

// endedUnmarkedPilot makes a pilot of gh:5 on host h5 that served credit c, ended, with its hold
// passed: final, not yet in the ledger.
func (r *pilotRig) endedUnmarkedPilot(c float64) string {
	r.t.Helper()
	id, cred := r.create()
	r.bind(id, "5")
	n := r.pilotNode(cred, 1)
	r.g.pilotServed(n, &usageRecord{Time: r.clock(), Outcome: "ok", Credit: c, Tokens: &creditTokens{}})
	r.g.editRoutingForTest(func(rs *routingView) { delete(rs.node, n.id) })
	r.endPilotIdle(id)
	r.advance(24 * time.Hour)
	return id
}

// ledgerMarked reports whether pilot id's record carries its ledger mark.
func (r *pilotRig) ledgerMarked(id string) bool {
	r.t.Helper()
	var at *string
	if err := r.g.sci.db.QueryRow(`SELECT ledger_at FROM pilots WHERE id = ?`, id).Scan(&at); err != nil {
		r.t.Fatal(err)
	}
	return at != nil
}

// restartLedger reads the ledger back from credit.json, as a restart does: what was not saved is gone.
func (r *pilotRig) restartLedger() {
	r.t.Helper()
	l := newCreditLedger()
	l.path = r.g.credit.path
	l.load(r.g.log)
	r.g.credit.mu.Lock()
	r.g.credit.f, r.g.credit.dirty = l.f, false
	r.g.credit.mu.Unlock()
}

// A crash after the ledger was saved but before the pilot's record was marked: after the restart the
// next pass marks it and adds nothing. A failed save (the crash before it) leaves the record unmarked,
// so after the restart, which loses what the save did not write, the next pass adds the pilot once.
func TestPilotLedgerCrashBetweenWrites(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil)
	r.optIn("gh:5", "5", false)
	id := r.endedUnmarkedPilot(3)
	p, _ := r.g.sci.pilot("boinc", id)
	if !grantPilot(r.g, p, 3, r.clock(), r.clock()) || grantPilot(r.g, p, 3, r.clock(), r.clock()) {
		t.Fatal("grantPilot: want the pilot taken once")
	}
	if err := r.g.credit.save(); err != nil {
		t.Fatal(err)
	}
	r.restartLedger() // the crash: saved, not marked
	ledgerFinalPilots(r.g)
	if e := r.g.credit.account("gh:5"); e == nil || e.Total != 3 {
		t.Fatalf("after the interrupted pass and the next: %+v, want 3 once", e)
	}
	if !r.ledgerMarked(id) {
		t.Error("the next pass did not mark the pilot")
	}

	// The save fails (here: its directory is gone; a failed directory sync counts the same): the pass
	// must not mark the pilot it took, since a restart loses it from the ledger.
	id2 := r.endedUnmarkedPilot(2)
	path := r.g.credit.path
	r.g.credit.path = filepath.Join(t.TempDir(), "gone", "credit.json")
	ledgerFinalPilots(r.g)
	if r.ledgerMarked(id2) {
		t.Fatal("a pilot was marked although the ledger that took it was not saved")
	}
	r.g.credit.path = path
	r.restartLedger()
	if r.g.credit.hasPilot(id2) || r.g.credit.account("gh:5").Total != 3 {
		t.Fatalf("the unsaved grant survived the restart: %+v", r.g.credit.account("gh:5"))
	}
	ledgerFinalPilots(r.g)
	ledgerFinalPilots(r.g)
	if e := r.g.credit.account("gh:5"); e.Total != 5 || !r.ledgerMarked(id2) {
		t.Fatalf("after the restart: %+v marked %v, want 5 (the lost pilot added once) and marked", e, r.ledgerMarked(id2))
	}
	// The rename goes through but the directory sync fails: still a failed save, nothing marked; the
	// next pass saves again and marks it, adding it once.
	id3 := r.endedUnmarkedPilot(1)
	r.g.credit.syncDir = func(string) error { return os.ErrPermission }
	ledgerFinalPilots(r.g)
	if r.ledgerMarked(id3) {
		t.Fatal("a pilot was marked although the ledger's directory sync failed")
	}
	r.g.credit.syncDir = nil
	ledgerFinalPilots(r.g)
	if e := r.g.credit.account("gh:5"); e.Total != 6 || !r.ledgerMarked(id3) {
		t.Fatalf("after the failed sync and the next pass: %+v marked %v, want 6 and marked", e, r.ledgerMarked(id3))
	}
	// The pilots it has survive a restart (credit.json).
	r.restartLedger()
	if !r.g.credit.hasPilot(id) || !r.g.credit.hasPilot(id2) || !r.g.credit.hasPilot(id3) || r.g.credit.pilotHost("boinc:h5:gh:5").Total != 6 {
		t.Fatalf("after a reload: account %+v", r.g.credit.account("gh:5"))
	}
	// A copy of the science database older than pilotLedgerKeep keeps them that far back.
	old := r.clock().Add(-40 * 24 * time.Hour)
	if err := os.WriteFile(filepath.Join(filepath.Dir(r.g.sci.path), backupName(old)), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r.g.credit.prunePilots(pilotLedgerKeepFrom(r.g.sci, r.clock().Add(pilotLedgerKeep+time.Hour)))
	if !r.g.credit.hasPilot(id) {
		t.Error("the ledger forgot a pilot that a science database copy on disk has unmarked")
	}
	os.Remove(filepath.Join(filepath.Dir(r.g.sci.path), backupName(old)))
	// Forgotten after pilotLedgerKeep, by then long marked.
	r.g.credit.prunePilots(pilotLedgerKeepFrom(r.g.sci, r.clock().Add(pilotLedgerKeep+time.Hour)))
	if r.g.credit.hasPilot(id) {
		t.Error("the ledger keeps a pilot past pilotLedgerKeep")
	}
}

// A connector removed from the config: its pilots wait the longest hold allowed, not the default.
func TestPilotHoldOfARemovedConnector(t *testing.T) {
	t.Parallel()
	if h := pilotHold(nil, "gone"); h != maxCreditHoldMinutes*time.Minute {
		t.Fatalf("hold %s", h)
	}
}
