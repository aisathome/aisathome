// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/protocol"
	"github.com/go-sql-driver/mysql"
)

// The Store's SQL against a real MariaDB or MySQL: AISATHOME_BRIDGE_TEST_MYSQL is the DSN of an
// empty database the test may create tables in (CI starts one). The tables have the columns of
// BOINC's db/schema.sql that the bridge reads, with BOINC's names and types.
const testSchema = `
CREATE TABLE app (id integer NOT NULL AUTO_INCREMENT, name varchar(254) NOT NULL, PRIMARY KEY (id), UNIQUE KEY (name));
CREATE TABLE workunit (id integer NOT NULL AUTO_INCREMENT, appid integer NOT NULL, name varchar(254) NOT NULL,
  error_mask integer NOT NULL DEFAULT 0, batch integer NOT NULL DEFAULT 0, PRIMARY KEY (id), UNIQUE KEY (name));
CREATE TABLE result (id integer NOT NULL AUTO_INCREMENT, workunitid integer NOT NULL, server_state integer NOT NULL,
  outcome integer NOT NULL, validate_state integer NOT NULL, hostid integer NOT NULL, userid integer NOT NULL,
  teamid integer NOT NULL, appid integer NOT NULL, name varchar(254) NOT NULL, opaque double NOT NULL DEFAULT 0,
  granted_credit double NOT NULL DEFAULT 0,
  sent_time integer NOT NULL DEFAULT 0, report_deadline integer NOT NULL DEFAULT 0, elapsed_time double NOT NULL DEFAULT 0,
  app_version_num integer NOT NULL DEFAULT 0, app_version_id integer NOT NULL DEFAULT 0, PRIMARY KEY (id),
  KEY res_app_state (appid, server_state), KEY res_wuid (workunitid), KEY res_hostid_id (hostid, id DESC));
CREATE TABLE user (id integer NOT NULL AUTO_INCREMENT, email_addr varchar(254) NOT NULL, PRIMARY KEY (id), UNIQUE KEY (email_addr));
CREATE TABLE host (id integer NOT NULL AUTO_INCREMENT, rpc_time integer NOT NULL DEFAULT 0, serialnum varchar(254) NOT NULL DEFAULT '',
  os_name varchar(254) NOT NULL DEFAULT '', os_version varchar(254) NOT NULL DEFAULT '', misc text NOT NULL, PRIMARY KEY (id));
CREATE TABLE platform (id integer NOT NULL AUTO_INCREMENT, name varchar(191) NOT NULL, deprecated tinyint NOT NULL DEFAULT 0, PRIMARY KEY (id));
CREATE TABLE app_version (id integer NOT NULL AUTO_INCREMENT, appid integer NOT NULL, platformid integer NOT NULL,
  deprecated tinyint NOT NULL DEFAULT 0, plan_class varchar(128) NOT NULL DEFAULT '', beta tinyint NOT NULL DEFAULT 0,
  version_num integer NOT NULL DEFAULT 0, PRIMARY KEY (id));
`

func testDB(t *testing.T) *sql.DB {
	dsn := os.Getenv("AISATHOME_BRIDGE_TEST_MYSQL")
	if dsn == "" {
		t.Skip("AISATHOME_BRIDGE_TEST_MYSQL not set")
	}
	mc, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	mc.MultiStatements = true
	db, err := sql.Open("mysql", mc.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for i := 0; ; i++ { // a database that has just started
		if err = db.Ping(); err == nil || i == 60 {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DROP TABLE IF EXISTS result, workunit, app, user, host, platform, app_version;" + testSchema); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestMySQLStore(t *testing.T) {
	db := testDB(t)
	exec := func(q string, a ...any) {
		t.Helper()
		if _, err := db.Exec(q, a...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO app (id, name) VALUES (1, 'other'), (2, 'pilot'), (3, 'pilot_std')")
	app := 2
	wu := func(id int, name string, batch, mask int) {
		exec("INSERT INTO workunit (id, appid, name, error_mask, batch) VALUES (?, ?, ?, ?, ?)", id, app, name, mask, batch)
	}
	res := func(wuid, state, outcome, vstate, host, user, team int) {
		exec(`INSERT INTO result (workunitid, server_state, outcome, validate_state, hostid, userid, teamid, appid, name)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, CONCAT('r', ?))`, wuid, state, outcome, vstate, host, user, team, app, wuid)
	}
	wu(1, "p-000000000001", 1, 0) // no result yet
	wu(2, "p-000000000002", 1, 0)
	res(2, ServerStateUnsent, 0, 0, 0, 0, 0)
	wu(3, "p-000000000003", 1, 0)
	res(3, ServerStateInProgress, 0, 0, 9, 7, 3)
	wu(4, "p-000000000004", 1, 0)
	res(4, ServerStateOver, OutcomeSuccess, ValidateStateInit, 9, 7, 0)
	wu(5, "p-000000000005", 1, WUErrorCancelled)
	res(5, ServerStateOver, OutcomeDidntNeed, 0, 0, 0, 0)
	wu(6, "p-000000000006", 2, 0) // another bridge's batch
	res(6, ServerStateOver, OutcomeSuccess, ValidateStateInit, 1, 1, 0)
	wu(7, "p-test-20261118", 0, 0) // a test work unit made by hand
	res(7, ServerStateOver, OutcomeSuccess, ValidateStateInit, 1, 1, 0)
	wu(8, "p-000000000008", 1, 0)
	res(8, ServerStateOver, OutcomeSuccess, ValidateStateValid, 9, 7, 0)
	wu(9, "p-000000000009", 1, 0) // another validator pass left it inconclusive
	res(9, ServerStateOver, OutcomeSuccess, ValidateStateInconclusive, 9, 7, 0)
	exec("UPDATE result SET opaque = 1 WHERE workunitid = 4")             // claimed by the pilot validator
	exec("UPDATE result SET sent_time = 1795874400 WHERE workunitid = 3") // sent 2026-11-28 14:00 UTC
	exec("UPDATE result SET elapsed_time = 14400 WHERE workunitid = 4")   // host 9 ran a pilot of this app
	exec("UPDATE result SET elapsed_time = 0 WHERE workunitid = 8")       // (and one that never started)
	wu(12, "p-000000000012", 1, 0)                                        // so its next one is not its first
	res(12, ServerStateInProgress, 0, 0, 9, 7, 0)
	wu(13, "p-000000000013", 1, 0) // a host whose earlier task never ran: still its first
	res(13, ServerStateOver, OutcomeClientError, 0, 12, 7, 0)
	wu(14, "p-000000000014", 1, 0)
	res(14, ServerStateInProgress, 0, 0, 12, 7, 0)
	app = 3 // the 16 GB tier's app
	wu(10, "p-000000000010", 1, 0)
	res(10, ServerStateOver, OutcomeSuccess, ValidateStateInit, 9, 7, 0)
	wu(15, "p-000000000015", 1, 0)
	res(15, ServerStateInProgress, 0, 0, 9, 7, 0)
	app = 1 // another app's work unit in the bridge's batch: not the bridge's
	wu(11, "p-000000000011", 1, 0)
	res(11, ServerStateOver, OutcomeSuccess, ValidateStateInit, 9, 7, 0)

	s := NewMySQL(db, 1, "pilot", "pilot_std")
	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	names := []string{"p-000000000001", "p-000000000002", "p-000000000003", "p-000000000004", "p-000000000005",
		"p-000000000006", "p-test-20261118", "p-000000000099", "p-000000000010", "p-000000000011",
		"p-000000000012", "p-000000000013", "p-000000000014", "p-000000000015"}
	// Many names at once (more than one chunk of 200).
	for i := 100; i < 450; i++ {
		names = append(names, fmt.Sprintf("p-%012d", i))
	}
	jobs, err := s.Jobs(ctx, names)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Job{
		"p-000000000001": {App: "pilot"},
		"p-000000000002": {App: "pilot", HasResult: true, ServerState: ServerStateUnsent},
		"p-000000000003": {App: "pilot", HasResult: true, ServerState: ServerStateInProgress, Host: 9, User: 7, Team: 3,
			Sent: time.Unix(1795874400, 0)},
		"p-000000000004": {App: "pilot", HasResult: true, ServerState: ServerStateOver, Outcome: OutcomeSuccess, Host: 9, User: 7, Claimed: true},
		"p-000000000005": {App: "pilot", ErrorMask: WUErrorCancelled, HasResult: true, ServerState: ServerStateOver, Outcome: OutcomeDidntNeed},
		"p-000000000010": {App: "pilot_std", HasResult: true, ServerState: ServerStateOver, Outcome: OutcomeSuccess, Host: 9, User: 7},
		"p-000000000012": {App: "pilot", HasResult: true, ServerState: ServerStateInProgress, Host: 9, User: 7, RanBefore: true},
		"p-000000000013": {App: "pilot", HasResult: true, ServerState: ServerStateOver, Outcome: OutcomeClientError, Host: 12, User: 7},
		"p-000000000014": {App: "pilot", HasResult: true, ServerState: ServerStateInProgress, Host: 12, User: 7},
		// Host 9 ran the pilot app, not this one: its first task of the 16 GB tier's app.
		"p-000000000015": {App: "pilot_std", HasResult: true, ServerState: ServerStateInProgress, Host: 9, User: 7},
	}
	if len(jobs) != len(want) {
		t.Errorf("jobs: %v", jobs)
	}
	for n, j := range want {
		if jobs[n] != j {
			t.Errorf("%s: %+v, want %+v", n, jobs[n], j)
		}
	}
	got, err := s.AwaitingCredit(ctx, 0, 10)
	if err != nil || len(got) != 3 || got[0].Name != "p-000000000004" || got[1].Name != "p-000000000009" ||
		got[0].ResultID >= got[1].ResultID || got[0].WorkunitID != 4 || got[1].WorkunitID != 9 ||
		!got[0].Claimed || got[1].Claimed || got[1].ValidateState != ValidateStateInconclusive ||
		got[0].App != "pilot" || got[2].Name != "p-000000000010" || got[2].App != "pilot_std" {
		t.Fatalf("awaiting credit: %v %v", got, err)
	}
	// Paging: after the first one's result id, only the second; one per page.
	page, err := s.AwaitingCredit(ctx, got[0].ResultID, 1)
	if err != nil || len(page) != 1 || page[0] != got[1] {
		t.Errorf("second page: %v %v", page, err)
	}
	if first, _ := s.AwaitingCredit(ctx, 0, 1); !slices.Equal(first, got[:1]) {
		t.Errorf("first page of one: %v", first)
	}
	if err := NewMySQL(db, 1, "nope").Ping(ctx); err == nil {
		t.Error("no error for a missing app")
	}
	if err := NewMySQL(db, 1, "pilot", "nope").Ping(ctx); err == nil {
		t.Error("no error for a missing second app")
	}
}

// Unreported: the bridge's results their host never reported (no reply, or the client detached; not
// validated yet) or reported as failed (a client error, invalid as BOINC's scheduler writes it),
// with a deadline in the window; claimed ones too. Never one that came back as a success, whatever
// its validate state, nor one a grant already paid.
func TestMySQLUnreported(t *testing.T) {
	db := testDB(t)
	exec := func(q string, a ...any) {
		t.Helper()
		if _, err := db.Exec(q, a...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO app (id, name) VALUES (1, 'other'), (2, 'pilot'), (3, 'pilot_std')")
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	in, old := since.Unix()+3600, since.Unix()-1
	n := 0
	add := func(app, batch, state, outcome, vstate int, deadline int64, opaque float64) {
		n++
		exec("INSERT INTO workunit (id, appid, name, batch) VALUES (?, ?, ?, ?)", n, app, fmt.Sprintf("p-%012d", n), batch)
		exec(`INSERT INTO result (id, workunitid, server_state, outcome, validate_state, hostid, userid, teamid, appid, name,
			opaque, report_deadline) VALUES (?, ?, ?, ?, ?, 9, 7, 0, ?, CONCAT('r', ?), ?, ?)`,
			n+100, n, state, outcome, vstate, app, n, opaque, deadline)
	}
	add(2, 1, ServerStateOver, OutcomeNoReply, ValidateStateInit, in, 0)           // 1: timed out
	add(3, 1, ServerStateOver, OutcomeClientDetached, ValidateStateInit, in, 0)    // 2: detached, the other tier
	add(2, 1, ServerStateOver, OutcomeNoReply, ValidateStateInit, in, 1)           // 3: claimed by a grant
	add(2, 1, ServerStateOver, OutcomeNoReply, ValidateStateValid, in, 1)          // 4: granted
	add(2, 1, ServerStateOver, OutcomeSuccess, ValidateStateInit, in, 0)           // 5: came back
	add(2, 1, ServerStateOver, OutcomeClientError, ValidateStateInvalid, in, 0)    // 6: failed on its host
	add(2, 1, ServerStateInProgress, 0, ValidateStateInit, in, 0)                  // 7: still out
	add(2, 1, ServerStateOver, OutcomeNoReply, ValidateStateInit, old, 0)          // 8: before the window
	add(2, 2, ServerStateOver, OutcomeNoReply, ValidateStateInit, in, 0)           // 9: another bridge's batch
	add(1, 1, ServerStateOver, OutcomeNoReply, ValidateStateInit, in, 0)           // 10: another app's
	add(2, 1, ServerStateOver, OutcomeNoReply, ValidateStateInit, since.Unix(), 0) // 11: at the window's start
	add(2, 1, ServerStateOver, OutcomeClientError, ValidateStateInvalid, in, 1)    // 12: failed, claimed by a grant
	add(2, 1, ServerStateOver, OutcomeClientError, ValidateStateValid, in, 1)      // 13: failed, granted
	add(2, 1, ServerStateOver, OutcomeSuccess, ValidateStateInvalid, in, 1)        // 14: came back, credit withheld
	add(2, 1, ServerStateOver, OutcomeSuccess, ValidateStateInvalid, in, 0)        // 15: came back, invalid
	add(2, 1, ServerStateOver, OutcomeClientError, ValidateStateInit, in, 0)       // 16: an error BOINC never writes so
	add(2, 1, ServerStateOver, OutcomeClientError, ValidateStateInvalid, old, 0)   // 17: failed, before the window
	add(2, 1, ServerStateOver, OutcomeDidntNeed, ValidateStateInvalid, in, 0)      // 18: cancelled before it was sent
	add(2, 1, ServerStateOver, OutcomeNoReply, ValidateStateInvalid, in, 0)        // 19: no reply, invalid
	// 20: timed out and paid by a grant, then reported late as failed: BOINC made it invalid again and
	// kept its credit and claim. Paid, so not listed.
	add(2, 1, ServerStateOver, OutcomeClientError, ValidateStateInvalid, in, 1)
	exec("UPDATE result SET granted_credit = 12.5 WHERE id = 120")
	s := NewMySQL(db, 1, "pilot", "pilot_std")
	got, err := s.Unreported(ctx, since, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	dl := time.Unix(in, 0)
	want := []Unreported{
		{ResultID: 101, WorkunitID: 1, Name: "p-000000000001", App: "pilot", Host: 9, User: 7, Deadline: dl},
		{ResultID: 102, WorkunitID: 2, Name: "p-000000000002", App: "pilot_std", Host: 9, User: 7, Deadline: dl},
		{ResultID: 103, WorkunitID: 3, Name: "p-000000000003", App: "pilot", Host: 9, User: 7, Deadline: dl, Claimed: true},
		{ResultID: 106, WorkunitID: 6, Name: "p-000000000006", App: "pilot", Host: 9, User: 7, Deadline: dl, Failed: true},
		{ResultID: 111, WorkunitID: 11, Name: "p-000000000011", App: "pilot", Host: 9, User: 7, Deadline: time.Unix(since.Unix(), 0)},
		{ResultID: 112, WorkunitID: 12, Name: "p-000000000012", App: "pilot", Host: 9, User: 7, Deadline: dl, Claimed: true, Failed: true},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("unreported:\n%+v\nwant\n%+v", got, want)
	}
	if page, err := s.Unreported(ctx, since, 101, 1); err != nil || !slices.Equal(page, want[1:2]) {
		t.Errorf("second page of one: %+v %v", page, err)
	}
}

func TestMySQLUserEmail(t *testing.T) {
	db := testDB(t)
	if _, err := db.Exec("INSERT INTO user (id, email_addr) VALUES (5, 'crunch@example.org')"); err != nil {
		t.Fatal(err)
	}
	m := NewMySQL(db, 1, "pilot")
	if got, err := m.UserEmail(t.Context(), 5); err != nil || got != "crunch@example.org" {
		t.Fatalf("user 5: %q %v", got, err)
	}
	if got, err := m.UserEmail(t.Context(), 6); err != nil || got != "" {
		t.Fatalf("no user 6: %q %v", got, err)
	}
}

// The host report's reads: hosts by their last contact, the hosts of the bridge's results in progress, and its
// apps' app versions.
func TestMySQLHostCensus(t *testing.T) {
	db := testDB(t)
	exec := func(q string, a ...any) {
		t.Helper()
		if _, err := db.Exec(q, a...); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	exec("INSERT INTO app (id, name) VALUES (1, 'other'), (2, 'pilot')")
	exec("INSERT INTO host (id, rpc_time, os_name, serialnum, misc) VALUES (1, ?, 'Linux', '', '{}'), (2, ?, 'Linux', '[CUDA|x|1|8191MB|57260|300]', ''), (3, ?, 'Linux', '', '{}')",
		now.Unix(), now.Add(-10*time.Minute).Unix(), now.Add(-time.Hour).Unix())
	exec("INSERT INTO platform (id, name) VALUES (1, 'x86_64-pc-linux-gnu'), (2, 'windows_x86_64')")
	exec("INSERT INTO app_version (appid, platformid, plan_class, beta, deprecated) VALUES (2, 1, 'cuda_big', 0, 0), (2, 2, 'cuda_big', 1, 0), (2, 1, 'old', 0, 1), (1, 1, 'cpu', 0, 0)")
	exec("INSERT INTO workunit (id, appid, name, batch) VALUES (1, 2, 'p-000000000001', 1), (2, 2, 'p-000000000002', 2), (3, 1, 'other', 1)")
	exec(`INSERT INTO result (workunitid, server_state, outcome, validate_state, hostid, userid, teamid, appid, name) VALUES
		(1, ?, 0, 0, 2, 1, 0, 2, 'r1'), (2, ?, 0, 0, 3, 1, 0, 2, 'r2'), (3, ?, 0, 0, 1, 1, 0, 1, 'r3')`,
		ServerStateInProgress, ServerStateInProgress, ServerStateInProgress)
	m := NewMySQL(db, 1, "pilot")
	ctx := t.Context()
	hosts, err := m.ContactedHosts(ctx, now.Add(-15*time.Minute))
	if err != nil || len(hosts) != 2 || hosts[1].Serial == "" {
		t.Fatalf("contacted %+v %v", hosts, err)
	}
	busy, err := m.BusyHosts(ctx)
	if err != nil || len(busy) != 1 || !busy[2] {
		t.Fatalf("busy %v %v", busy, err) // host 3's is another batch's, host 1's another app's
	}
	vs, err := m.AppVersions(ctx)
	slices.SortFunc(vs, func(a, b AppVersion) int { return strings.Compare(a.Platform, b.Platform) })
	if err != nil || len(vs) != 2 || vs[0] != (AppVersion{"cuda_big", "windows_x86_64", true}) || vs[1] != (AppVersion{"cuda_big", "x86_64-pc-linux-gnu", false}) {
		t.Fatalf("app versions %+v %v", vs, err)
	}
}

// The reported host's read: the host of the pilot's result and the app version it was sent with; an anonymous
// platform's result (no app version row) has its version number only; no result, or another batch's: none.
func TestMySQLReportedHost(t *testing.T) {
	db := testDB(t)
	exec := func(q string, a ...any) {
		t.Helper()
		if _, err := db.Exec(q, a...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO app (id, name) VALUES (2, 'pilot')")
	exec(`INSERT INTO host (id, os_name, os_version, serialnum, misc) VALUES (9, 'Microsoft Windows', 'Professional x64 Edition', '', ?),
		(10, 'Linux', 'Ubuntu 24.04.1 LTS', '[BOINC|7.24.1][CUDA|NVIDIA GeForce RTX 3090|1|24576MB|57260|300]', '')`,
		misc("NVIDIA GeForce RTX 4060 Ti", 16380, "57260"))
	exec("INSERT INTO platform (id, name) VALUES (1, 'x86_64-pc-linux-gnu'), (2, 'windows_x86_64')")
	exec("INSERT INTO app_version (id, appid, platformid, plan_class, version_num) VALUES (5, 2, 2, 'cuda_std', 113)")
	exec(`INSERT INTO workunit (id, appid, name, batch) VALUES (1, 2, 'p-000000000001', 1), (2, 2, 'p-000000000002', 1),
		(3, 2, 'p-000000000003', 1), (4, 2, 'p-000000000004', 2)`)
	exec(`INSERT INTO result (workunitid, server_state, outcome, validate_state, hostid, userid, teamid, appid, name, app_version_id, app_version_num) VALUES
		(1, ?, 0, 0, 9, 1, 0, 2, 'r1', 5, 113), (2, ?, 0, 0, 10, 1, 0, 2, 'r2', -1, 112), (4, ?, 0, 0, 9, 1, 0, 2, 'r4', 5, 113)`,
		ServerStateInProgress, ServerStateInProgress, ServerStateInProgress)
	m := NewMySQL(db, 1, "pilot")
	ctx := t.Context()
	h, ok, err := m.ReportedHost(ctx, "p-000000000001")
	want := protocol.ReportedHost{PlanClass: "cuda_std", AppVersion: "113", Platform: "windows_x86_64", OS: "Microsoft Windows",
		OSVersion: "Professional x64 Edition", Client: "8.2.4",
		GPUs: []protocol.ReportedGPU{{Type: "nvidia", Model: "NVIDIA GeForce RTX 4060 Ti", Count: 1, VRAMMiB: 16380, Driver: "57260"}}}
	if err != nil || !ok || !reflect.DeepEqual(h, want) {
		t.Fatalf("host 9: %+v %v %v", h, ok, err)
	}
	h, ok, err = m.ReportedHost(ctx, "p-000000000002")
	if err != nil || !ok || h.PlanClass != "" || h.AppVersion != "112" || h.Platform != "" || h.Client != "7.24.1" ||
		len(h.GPUs) != 1 || h.GPUs[0].Model != "NVIDIA GeForce RTX 3090" {
		t.Fatalf("anonymous platform, older client: %+v %v %v", h, ok, err)
	}
	for _, name := range []string{"p-000000000003", "p-000000000004", "p-000000000099"} {
		if h, ok, err := m.ReportedHost(ctx, name); err != nil || ok {
			t.Errorf("%s: %+v %v %v", name, h, ok, err)
		}
	}
}
