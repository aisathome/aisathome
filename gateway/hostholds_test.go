// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/guard"
)

func ptrInt(v int) *int { return &v }

// bindOn binds pilot id to user on host and returns the pilot's record as the bind answered it.
func (r *pilotRig) bindOn(id, user, host string) map[string]any {
	r.t.Helper()
	return r.want(200, "POST", pilotsPath+"/"+id+"/bind", testConnectorKey, map[string]any{"user": user, "host": host})["pilot"].(map[string]any)
}

// A pilot held by the model check holds the BOINC host it ran on for hold_hours (72 by default): the
// host's other open pilots end with their credit withheld, a pilot bound to it later ends at its bind
// with its credential refused and its credit withheld, and once the hold has run out the host gets
// pilots again. The user's other hosts are not held (hold_users off).
func TestHostHoldAfterAPilotsHold(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil)
	a, credA := r.create()
	b, _ := r.create()
	c, _ := r.create()
	r.bindOn(a, "5", "11")
	r.bindOn(b, "5", "11")
	r.bindOn(c, "6", "12")
	nA := r.pilotNode(credA, 1)
	r.g.holdNode(nA, guard.Hit{Rule: ruleModelCheck, Why: "failed the model check"}, "")
	r.g.editRoutingForTest(func(rs *routingView) { delete(rs.node, nA.id) }) // test nodes have no connection to close

	holds := r.g.accounts.HostHolds(r.clock())
	if len(holds) != 1 || holds[0].Kind != HoldHost || holds[0].ID != "11" || holds[0].User != "5" || holds[0].Pilot != a ||
		holds[0].Rule != ruleModelCheck || holds[0].Until == nil || !holds[0].Until.Equal(r.clock().Add(72*time.Hour)) {
		t.Fatalf("host holds: %+v", holds)
	}
	pa, _ := r.g.sci.pilot("boinc", a)
	pb, _ := r.g.sci.pilot("boinc", b)
	pc, _ := r.g.sci.pilot("boinc", c)
	if pa.Withheld != "model check" || pa.State == PilotEnded {
		t.Errorf("the held pilot: withheld %q, state %s (its own hold keeps it, idle, until it leaves)", pa.Withheld, pa.State)
	}
	if pb.State != PilotEnded || pb.EndReason != "host held: model-check" || pb.Withheld != "host held: model-check" {
		t.Errorf("the host's other pilot: %s %q %q", pb.State, pb.EndReason, pb.Withheld)
	}
	if pc.State != PilotBound || pc.Withheld != "" {
		t.Errorf("another host's pilot: %s %q", pc.State, pc.Withheld)
	}

	// The next pilot BOINC sends to host 11, of any user: ended at its bind.
	d, credD := r.create()
	p := r.bindOn(d, "7", "11")
	if p["state"] != PilotEnded || p["end_reason"] != "host held: model-check" || p["withheld"] != "host held: model-check" {
		t.Fatalf("a pilot bound to the held host: %v", p)
	}
	if pl, status, _ := r.g.authPilot(credD); pl != nil || status != 401 {
		t.Errorf("its credential: %v %d", pl, status)
	}
	r.advance(25 * time.Hour)
	if cr := r.want(200, "GET", pilotsPath+"/"+d+"/credit", testConnectorKey, nil); cr["final"] != true || cr["credit"] != 0.0 ||
		cr["withheld"] != "host held: model-check" {
		t.Errorf("its credit: %v", cr)
	}
	// The same user on another host: served (hold_users is off).
	e, _ := r.create()
	if p := r.bindOn(e, "5", "13"); p["state"] != PilotBound {
		t.Errorf("the user's other host: %v", p)
	}
	// After the 72 hours the host gets pilots again.
	r.advance(47*time.Hour + time.Minute)
	f, _ := r.create()
	if p := r.bindOn(f, "7", "11"); p["state"] != PilotBound {
		t.Errorf("after the hold ran out: %v", p)
	}
	if h := r.g.accounts.HostHolds(r.clock()); len(h) != 0 {
		t.Errorf("holds after they ran out: %+v", h)
	}
}

// With hold_users and hold_hours 0 the hold covers all of the user's hosts until cleared, survives a
// restart (it is in the accounts file), and node-clear of the pilot lifts it.
func TestHostHoldUntilClearedWithUsers(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, func(c *Config) { c.Connectors[0].HoldHours, c.Connectors[0].HoldUsers = ptrInt(0), true })
	a, credA := r.create()
	r.bindOn(a, "5", "11")
	nA := r.pilotNode(credA, 1)
	r.g.holdNode(nA, guard.Hit{Rule: "download-and-execute", Why: "x"}, "req")
	r.g.editRoutingForTest(func(rs *routingView) { delete(rs.node, nA.id) })
	holds := r.g.accounts.HostHolds(r.clock())
	if len(holds) != 2 || holds[0].Until != nil || holds[1].Kind != HoldUser || holds[1].ID != "5" {
		t.Fatalf("holds: %+v", holds)
	}
	r.advance(1000 * time.Hour)
	b, _ := r.create()
	if p := r.bindOn(b, "5", "99"); p["state"] != PilotEnded || p["end_reason"] != "user held: download-and-execute" {
		t.Fatalf("the user's other host, 1000 hours later: %v", p)
	}
	// What the gateway wrote, another process (a restart, the CLI) reads.
	other, err := OpenAccountStore(r.g.acfg.File)
	if err != nil {
		t.Fatal(err)
	}
	if h := other.HostHolds(r.clock()); len(h) != 2 {
		t.Fatalf("after reopening the accounts file: %+v", h)
	}
	if err := other.ClearNode(a); err != nil {
		t.Fatal(err)
	}
	if err := r.g.accounts.Refresh(); err != nil {
		t.Fatal(err)
	}
	if h := r.g.accounts.HostHolds(r.clock()); len(h) != 0 {
		t.Fatalf("node-clear left %+v", h)
	}
	c, _ := r.create()
	if p := r.bindOn(c, "5", "11"); p["state"] != PilotBound {
		t.Errorf("after the clear: %v", p)
	}
	// A pilot with only host holds left (its own was cleared) can be cleared; one with none cannot.
	if err := r.g.accounts.ClearNode(a); err == nil {
		t.Error("clearing a pilot that holds nothing")
	}
}

// host-clear lifts one host or user hold; a later hold of the same host only makes it last longer.
func TestHostHoldStore(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil)
	s, now := r.g.accounts, r.clock()
	in := func(h time.Duration) *time.Time { t := now.Add(h); return &t }
	for _, h := range []HostHold{
		{Connector: "boinc", Kind: HoldHost, ID: "11", Rule: "a", Pilot: "p-000000000001", At: now, Until: in(time.Hour)},
		{Connector: "boinc", Kind: HoldHost, ID: "11", Rule: "b", Pilot: "p-000000000002", At: now, Until: in(3 * time.Hour)},
		{Connector: "boinc", Kind: HoldHost, ID: "11", Rule: "c", Pilot: "p-000000000003", At: now, Until: in(2 * time.Hour)},
		{Connector: "boinc", Kind: HoldUser, ID: "5", Rule: "a", Pilot: "p-000000000001", At: now},
		{Connector: "other", Kind: HoldHost, ID: "11", Rule: "a", Pilot: "p-000000000004", At: now, Until: in(time.Hour)},
	} {
		if err := s.HoldHost(h); err != nil {
			t.Fatal(err)
		}
	}
	hs := s.HostHolds(now)
	if len(hs) != 3 || hs[0].Rule != "a" || !hs[0].Until.Equal(*in(3 * time.Hour)) {
		t.Fatalf("holds: %+v", hs)
	}
	if h, ok := s.hostHeld("boinc", "9", "11", now.Add(150*time.Minute)); !ok || h.Kind != HoldHost {
		t.Errorf("host 11 at 2.5 h: %+v %v", h, ok)
	}
	if h, ok := s.hostHeld("boinc", "5", "12", now.Add(100*time.Hour)); !ok || h.Kind != HoldUser {
		t.Errorf("user 5: %+v %v", h, ok)
	}
	if _, ok := s.hostHeld("boinc", "9", "12", now); ok {
		t.Error("an unheld host and user")
	}
	if err := s.ClearHostHold("boinc", "host", "12"); err == nil || !strings.Contains(err.Error(), "holds no host 12") {
		t.Errorf("clearing what is not held: %v", err)
	}
	if err := s.ClearHostHold("boinc", "machine", "11"); err == nil {
		t.Error("an unknown kind")
	}
	if err := s.ClearHostHold("boinc", "host", "11"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.hostHeld("boinc", "9", "11", now); ok {
		t.Error("host 11 still held after host-clear")
	}
	if _, ok := s.hostHeld("other", "9", "11", now); !ok {
		t.Error("host-clear lifted another connector's hold")
	}
}

// The account page says, in plain words, which of the account's hosts are held, why and until when.
func TestHeldHostRows(t *testing.T) {
	t.Parallel()
	until := time.Date(2026, 12, 2, 15, 4, 0, 0, time.UTC)
	tbl := &connectorTable{byID: map[string]*connector{"boinc": {Connector: Connector{ID: "boinc", Accounts: &ConnectorAccounts{Name: "BOINC"}}}}}
	a := Account{Links: []AccountLink{{Connector: "boinc", User: "5"}}}
	rows := heldHostRows([]HostHold{
		{Connector: "boinc", Kind: HoldHost, ID: "11", User: "5", Rule: ruleModelCheck, Until: &until},
		{Connector: "boinc", Kind: HoldUser, ID: "5", User: "5", Rule: "download-and-execute"},
		{Connector: "boinc", Kind: HoldHost, ID: "12", User: "6", Rule: ruleModelCheck}, // another user's
	}, a, tbl)
	if len(rows) != 2 {
		t.Fatalf("rows: %+v", rows)
	}
	if r := rows[0]; r.What != "Your BOINC host 11" || r.Until != "until 2026-12-02 15:04 UTC" || !strings.Contains(r.Why, "failed a check") {
		t.Errorf("host row: %+v", r)
	}
	if r := rows[1]; !strings.Contains(r.What, "user 5") || r.Until != "until we lift the hold" || !strings.Contains(r.Why, "safety check") {
		t.Errorf("user row: %+v", r)
	}
	for _, r := range rows {
		if strings.Contains(r.Why+r.What, "KL") || strings.Contains(r.Why, "model-check") {
			t.Errorf("internals on the account page: %+v", r)
		}
	}
}

// A pilot of a held host never gets a usable credential: the bind binds and ends it in one write, so a
// connect racing the bind is refused whichever comes first. A hold that lands after a normal bind still
// refuses the pilot at its connect and ends it with its credit withheld.
func TestHostHoldBindRacesConnect(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, func(c *Config) { c.Connectors[0].MintPerHour = 1000 })
	now := r.clock().UTC()
	until := now.Add(time.Hour)
	if err := r.g.accounts.HoldHost(HostHold{Connector: "boinc", Kind: HoldHost, ID: "11", Rule: ruleModelCheck, Pilot: "p-000000000001", At: now, Until: &until}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		id, cred := r.create()
		var connected atomic.Bool
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				default:
				}
				if pl, _, _ := r.g.authPilot(cred); pl != nil {
					connected.Store(true)
				}
			}
		}()
		p := r.bindOn(id, "5", "11")
		close(stop)
		<-done
		if pl, _, _ := r.g.authPilot(cred); pl != nil || connected.Load() {
			t.Fatalf("round %d: the credential of a held host's pilot was usable", i)
		}
		if p["state"] != PilotEnded || p["withheld"] != "host held: model-check" {
			t.Fatalf("round %d: %v", i, p)
		}
	}

	// A hold written after a normal bind (by another gateway path): refused at the connect, ended, withheld.
	id, cred := r.create()
	if p := r.bindOn(id, "5", "12"); p["state"] != PilotBound {
		t.Fatalf("an unheld host: %v", p)
	}
	if err := r.g.accounts.HoldHost(HostHold{Connector: "boinc", Kind: HoldHost, ID: "12", Rule: "file-upload", Pilot: "p-000000000002", At: now, Until: &until}); err != nil {
		t.Fatal(err)
	}
	if pl, status, _ := r.g.authPilot(cred); pl != nil || status != 401 {
		t.Fatalf("connect of a pilot whose host was held after its bind: %v %d", pl, status)
	}
	if p, _ := r.g.sci.pilot("boinc", id); p.State != PilotEnded || p.Withheld != "host held: file-upload" {
		t.Errorf("after the refused connect: %s %q", p.State, p.Withheld)
	}
}

// The credit endpoint withholds a pilot's credit when a host hold covers it, even if writing the
// withholding into its record failed (fail closed): a hold made while the pilot was bound counts after
// it has run out.
func TestHostHoldCreditFailsClosed(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil)
	id, _ := r.create()
	r.bindOn(id, "5", "11")
	r.advance(time.Hour)
	now := r.clock().UTC()
	until := now.Add(time.Minute)
	// Written directly, as if ending and withholding the host's pilots had failed.
	r.g.accounts.HoldHost(HostHold{Connector: "boinc", Kind: HoldHost, ID: "11", Rule: ruleModelCheck, Pilot: "p-000000000001", At: now, Until: &until})
	r.advance(2 * time.Minute)
	r.want(200, "POST", pilotsPath+"/"+id+"/reported", testConnectorKey, map[string]any{"outcome": "success"})
	r.advance(25 * time.Hour)
	if c := r.want(200, "GET", pilotsPath+"/"+id+"/credit", testConnectorKey, nil); c["final"] != true || c["credit"] != 0.0 ||
		c["withheld"] != "host held: model-check" {
		t.Errorf("credit of a pilot a host hold covered: %v", c)
	}
	// A pilot bound after the hold ran out is not covered.
	b, _ := r.create()
	r.bindOn(b, "5", "11")
	r.want(200, "POST", pilotsPath+"/"+b+"/reported", testConnectorKey, map[string]any{"outcome": "success"})
	r.advance(25 * time.Hour)
	if c := r.want(200, "GET", pilotsPath+"/"+b+"/credit", testConnectorKey, nil); c["withheld"] != nil {
		t.Errorf("a later pilot's credit withheld: %v", c)
	}
}

// The host holds are written with the pilot's own hold, in one change: when the accounts file cannot be
// written, both are retried together, and a pilot bound meanwhile is held by the unrecorded hold.
func TestHostHoldRetriedWithThePilotsHold(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root writes a read-only directory")
	}
	r := newPilotRig(t, nil)
	a, credA := r.create()
	r.bindOn(a, "5", "11")
	nA := r.pilotNode(credA, 1)
	file := r.g.acfg.File
	os.Chmod(filepath.Dir(file), 0o500) // the accounts file cannot be written
	t.Cleanup(func() { os.Chmod(filepath.Dir(file), 0o700) })
	r.g.holdNode(nA, guard.Hit{Rule: ruleModelCheck, Why: "failed"}, "")
	r.g.editRoutingForTest(func(rs *routingView) { delete(rs.node, nA.id) })
	if len(r.g.accounts.HostHolds(r.clock())) != 0 {
		t.Fatal("written although the file is read-only")
	}
	b, _ := r.create()
	if p := r.bindOn(b, "5", "11"); p["state"] != PilotEnded { // user 5 has its account already: no write
		t.Fatalf("a pilot bound while the hold is unrecorded: %v", p)
	}
	os.Chmod(filepath.Dir(file), 0o700)
	r.g.recordHolds()
	hs := r.g.accounts.HostHolds(r.clock())
	if len(hs) != 1 || hs[0].ID != "11" || hs[0].Pilot != a || !r.g.accounts.isHeld(a) {
		t.Fatalf("after the retry: %+v, pilot held %v", hs, r.g.accounts.isHeld(a))
	}
}

// A hold never withholds the credit of a pilot of that host that ended before the hold began.
func TestHostHoldSparesEarlierPilots(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil)
	id, _ := r.create()
	r.bindOn(id, "5", "11")
	r.want(200, "POST", pilotsPath+"/"+id+"/reported", testConnectorKey, map[string]any{"outcome": "success"})
	r.advance(time.Hour)
	now := r.clock().UTC()
	r.g.accounts.HoldHost(HostHold{Connector: "boinc", Kind: HoldHost, ID: "11", Rule: ruleModelCheck, Pilot: "p-000000000001", At: now})
	r.advance(25 * time.Hour)
	if c := r.want(200, "GET", pilotsPath+"/"+id+"/credit", testConnectorKey, nil); c["final"] != true || c["withheld"] != nil {
		t.Errorf("a pilot that ended before the hold: %v", c)
	}
}

// When the records cannot be read, the held host's connected pilots are still dropped at once, from
// what the gateway holds in memory, and the others are refused at their connect.
func TestHostHoldDropsConnectedPilotsWithoutTheRecords(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil)
	a, credA := r.create()
	b, credB := r.create()
	r.bindOn(a, "5", "11")
	r.bindOn(b, "6", "11")
	nA, nB := r.pilotNode(credA, 1), r.pilotNode(credB, 1)
	nB.conn = wsPair(t)
	r.g.sci.db.Close() // every read and write of the records fails from here
	r.g.holdNode(nA, guard.Hit{Rule: ruleModelCheck, Why: "failed"}, "")
	r.g.editRoutingForTest(func(rs *routingView) { delete(rs.node, nA.id) })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := nB.conn.Ping(ctx); err == nil {
		t.Error("the held host's connected pilot was not dropped")
	}
	if hs := r.g.accounts.HostHolds(r.clock()); len(hs) != 1 || hs[0].ID != "11" {
		t.Errorf("host holds: %+v", hs)
	}
}
