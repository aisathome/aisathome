// The BOINC bridge end to end against the real gateway: demand makes a
// pilot and its work unit, BOINC sending it makes the bind, a real node agent connects with the
// credential the bridge staged and serves science, the result's end reports it, and the final
// credit file equals the gateway's record. People's "Run on BOINC" and claim requests go through the
// bridge to BOINC's account RPCs and back. BOINC itself is a small in-memory stand-in (database
// rows, tools and RPCs), as the bridge sees it.
//
// SPDX-License-Identifier: Apache-2.0
package e2e

import (
	"context"
	"crypto/md5"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aisathome/aisathome/boinc/bridge"
	"github.com/aisathome/aisathome/gateway"
	"github.com/aisathome/aisathome/node/setup"
)

// boincSim is the BOINC project as the bridge sees it.
type boincSim struct {
	mu     sync.Mutex
	jobs   map[string]bridge.Job
	staged map[string][]byte
	works  map[string]string // work unit → credential file
	models map[string]string // work unit → its model's URL
	// targets: work unit → the BOINC host it is assigned to (create_work --target_host; 0: any host).
	targets map[string]int64
	users   map[string]*simUser // by account key
	ids     map[string]int64    // work unit ids
	valid   []int64             // work units the validator ran on
	granted map[string]float64  // pilots whose never-reported result the grant program granted, and how much
	// creditDir, if set, is where the validator reads the bridge's credit files: one that says
	// "withheld" makes the result invalid, as the pilot validator does (boinc/validator).
	creditDir string
	emails    map[string]*simUser // by address
	// requireConsent: create_account.php with account_creation_rpc_require_consent on.
	requireConsent bool
	nextID         int64
}

type simUser struct {
	id         int64
	auth, hash string
	consent    bool // created with consent_flag and source (create_account.php records it)
}

func newBoincSim() *boincSim {
	return &boincSim{jobs: map[string]bridge.Job{}, staged: map[string][]byte{}, works: map[string]string{},
		users: map[string]*simUser{}, emails: map[string]*simUser{}, nextID: 500, ids: map[string]int64{}}
}

func (s *boincSim) Jobs(_ context.Context, names []string) (map[string]bridge.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]bridge.Job{}
	for _, n := range names {
		if j, ok := s.jobs[n]; ok {
			out[n] = j
		}
	}
	return out, nil
}

func (s *boincSim) AwaitingCredit(_ context.Context, after int64, _ int) ([]bridge.Awaiting, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if after > 0 {
		return nil, nil
	}
	var out []bridge.Awaiting
	for n, j := range s.jobs {
		if j.ServerState == bridge.ServerStateOver && j.Outcome == bridge.OutcomeSuccess &&
			(j.ValidateState == bridge.ValidateStateInit || j.ValidateState == bridge.ValidateStateInconclusive) {
			out = append(out, bridge.Awaiting{ResultID: s.ids[n] + 1000, WorkunitID: s.ids[n], Name: n, App: j.App, ValidateState: j.ValidateState})
		}
	}
	return out, nil
}

// Unreported: results over with no reply (or the client detached), not validated, or over with a
// client error and invalid (as BOINC writes a result its host reported as failed).
func (s *boincSim) Unreported(_ context.Context, _ time.Time, after int64, _ int) ([]bridge.Unreported, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if after > 0 {
		return nil, nil
	}
	var out []bridge.Unreported
	for n, j := range s.jobs {
		gone := (j.Outcome == bridge.OutcomeNoReply || j.Outcome == bridge.OutcomeClientDetached) &&
			j.ValidateState == bridge.ValidateStateInit
		failed := j.Outcome == bridge.OutcomeClientError && j.ValidateState == bridge.ValidateStateInvalid
		if j.ServerState == bridge.ServerStateOver && (gone || failed) {
			out = append(out, bridge.Unreported{ResultID: s.ids[n] + 1000, WorkunitID: s.ids[n], Name: n, App: j.App,
				Host: j.Host, User: j.User, Claimed: j.Claimed, Failed: failed})
		}
	}
	return out, nil
}

// GrantUnreported is the grant program (boinc/validator, pilot_grant_unreported): once per result,
// valid with the credit.
func (s *boincSim) GrantUnreported(_ context.Context, id, host int64, _ string, credit float64) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for n, i := range s.ids {
		if j := s.jobs[n]; i+1000 == id && !j.Claimed && j.Host == host {
			j.ValidateState, j.Claimed = bridge.ValidateStateValid, true
			s.jobs[n] = j
			if s.granted == nil {
				s.granted = map[string]float64{}
			}
			s.granted[n] += credit
		}
	}
	return "", nil
}

func (s *boincSim) Stage(_ context.Context, name string, b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.staged[name] = b
	return nil
}

func (s *boincSim) Unstage(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.staged, name)
	return nil
}

func (s *boincSim) CreateWork(_ context.Context, name, cred string, t bridge.Tier, targetHost int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.works[name] = cred
	if s.targets == nil {
		s.targets = map[string]int64{}
	}
	s.targets[name] = targetHost
	s.ids[name] = int64(len(s.ids) + 1)
	if s.models == nil {
		s.models = map[string]string{}
	}
	s.models[name] = t.Model.URL
	s.jobs[name] = bridge.Job{App: t.App, HasResult: true, ServerState: bridge.ServerStateUnsent}
	return nil
}

// Validate marks the work unit valid (the pilot validator, which the bridge runs once the credit
// file is there), or invalid when the file says "withheld" (with creditDir set).
func (s *boincSim) Validate(_ context.Context, id int64, _ string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.valid = append(s.valid, id)
	for n, i := range s.ids {
		if i == id {
			j := s.jobs[n]
			j.ValidateState, j.Claimed = bridge.ValidateStateValid, true
			if s.creditDir != "" {
				if b, _ := os.ReadFile(filepath.Join(s.creditDir, n)); strings.HasPrefix(string(b), "withheld") {
					j.ValidateState = bridge.ValidateStateInvalid
				}
			}
			s.jobs[n] = j
		}
	}
	return "", nil
}

// Cancel is cancel_jobs: an unsent result is over (didn't need); one a host has stays in progress
// until the host reports or its deadline passes.
func (s *boincSim) Cancel(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[name]
	if j.HasResult && j.ServerState == bridge.ServerStateInProgress {
		j.ErrorMask |= bridge.WUErrorCancelled
		s.jobs[name] = j
		return nil
	}
	s.jobs[name] = bridge.Job{App: j.App, HasResult: true, ServerState: bridge.ServerStateOver, Outcome: bridge.OutcomeDidntNeed,
		ErrorMask: bridge.WUErrorCancelled}
	return nil
}

func (s *boincSim) addUser(id int64, auth, hash string) *simUser {
	u := &simUser{id: id, auth: auth, hash: hash}
	s.users[auth] = u
	return u
}

func (s *boincSim) CreateAccount(_ context.Context, email, hash, _ string, consent bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u, ok := s.emails[email]; ok {
		if u.hash != hash {
			return "", &bridge.RPCError{Num: -137}
		}
		return u.auth, nil
	}
	if s.requireConsent && !consent {
		return "", &bridge.RPCError{Num: -242}
	}
	s.nextID++
	u := s.addUser(s.nextID, fmt.Sprintf("%032x", s.nextID), hash)
	u.consent = consent
	s.emails[email] = u
	return u.auth, nil
}

func (s *boincSim) AccountInfo(_ context.Context, key string) (bridge.Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[key]
	if !ok {
		return bridge.Account{}, &bridge.RPCError{Num: -136}
	}
	return bridge.Account{ID: u.id, WeakAuth: fmt.Sprintf("%d_%032x", u.id, u.id*7)}, nil
}

func (s *boincSim) LookupAccount(_ context.Context, email, hash string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.emails[email]
	switch {
	case !ok:
		return "", &bridge.RPCError{Num: -136}
	case u.hash != hash:
		return "", &bridge.RPCError{Num: -206}
	}
	return u.auth, nil
}

func (s *boincSim) setJob(name string, j bridge.Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs[name] = j
}

type e2eClock struct {
	mu  sync.Mutex
	off time.Duration
}

func (c *e2eClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.off)
}

func (c *e2eClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.off += d
}

// verifiedContact gives account id the contact address addr, as a sign-in that shared GitHub's verified
// address does, and waits until the gateway has read it: the "Run on BOINC" form starts with it.
func (a *acctRig) verifiedContact(t *testing.T, id, session, addr string) {
	t.Helper()
	if err := a.store.SetContact(id, addr, gateway.ContactGitHub, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the form to start with the contact address", func() bool {
		_, page := a.get(t, "/account", session)
		return strings.Contains(page, `name="email" value="`+addr+`" required`)
	})
}

// e2eTermsURL is the BOINC project's terms of use, which "Run on BOINC" asks the person to accept.
const e2eTermsURL = "https://boinc.site.test/proj/info.php#terms-of-use"

func TestBridgeEndToEnd(t *testing.T) {
	t.Parallel()
	clk := &e2eClock{}
	a := newAcctRigNodes(t, 100, nil, func(c *gateway.Config) {
		c.Projects = []gateway.Project{{ID: "lab", KeySHA256: []string{sha(pilotSciKey)}, AgentOK: true, PilotProbationOK: true}}
		c.Connectors = []gateway.Connector{{ID: "boinc", KeySHA256: []string{sha(connectorKey)}, MaxPilots: 5,
			Accounts: &gateway.ConnectorAccounts{Name: "BOINC", AttachURL: "https://boinc.site.test/proj/",
				AttachCommand: "boinccmd --project_attach {url} {key}", AddressDomain: "nomail.site.test", TermsURL: e2eTermsURL}}}
		c.QueueTimeoutSec = 2
		c.PilotsNow = clk.now
		c.StatsRefresh = time.Millisecond
		c.PilotLedgerEvery = 20 * time.Millisecond
	})
	engine := mockEngine(t, false)
	t.Cleanup(engine.Close)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sim := newBoincSim()
	creditDir := filepath.Join(t.TempDir(), "credit")
	cfg := bridge.Config{Gateway: a.gw.URL, Connector: "boinc", KeyFile: "unused", Batch: 1, ProjectDir: t.TempDir(),
		Model:     bridge.RemoteFile{URL: "https://models.test/m.gguf", NBytes: 1, MD5: strings.Repeat("0", 32)},
		CreditDir: creditDir, WebURL: "http://boinc.test/proj/", Validator: "bin/pilot_validator", MaxGrantedCredit: 150000}
	b, err := bridge.New(cfg, connectorKey, sim, sim, sim, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	b.Now = clk.now

	// No science waiting: no pilot.
	if err := b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sim.works) != 0 {
		t.Fatalf("work units without demand: %v", sim.works)
	}
	// Two open tasks and two runner workers holding them, no GPU online: one pilot wanted.
	for i := 0; i < 2; i++ {
		task := map[string]any{"id": fmt.Sprintf("T-%d", i), "kind": "other", "created_by": "owner", "spec": map[string]any{"task": i}}
		if code, out := taskCall(t, a, "POST", "/v1/projects/lab/tasks", pilotSciKey, task); code != 201 {
			t.Fatalf("task: %d %v", code, out)
		}
		if code, out := taskCall(t, a, "POST", "/v1/projects/lab/tasks/claim", pilotSciKey, map[string]any{"worker": fmt.Sprintf("w%d", i)}); code != 200 {
			t.Fatalf("claim: %d %v", code, out)
		}
	}
	if err := b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sim.works) != 1 {
		t.Fatalf("work units: %v, want 1", sim.works)
	}
	var id, credFile string
	for id, credFile = range sim.works {
	}
	cred := strings.TrimSpace(string(sim.staged[credFile]))
	if p := a.pilotRecord(t, id); p["state"] != gateway.PilotCreated || !strings.HasPrefix(cred, "pc-"+strings.TrimPrefix(id, "p-")+".") {
		t.Fatalf("pilot %v, credential of another pilot", p)
	}

	// The pilot starts before the bind (BOINC sent it; the bridge has not looked yet): refused
	// until the bind.
	ag := a.runPilot(ctx, cred, engine.URL)
	sim.setJob(id, bridge.Job{HasResult: true, ServerState: bridge.ServerStateInProgress, User: 5, Host: 11, Team: 3})
	if err := b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if p := a.pilotRecord(t, id); p["user"] != "5" || p["host"] != "11" || p["team"] != "3" || p["account"] != "unclaimed" {
		t.Fatalf("after the bind: %v", p)
	}
	waitUntil(t, "the bound pilot to connect", func() bool { return a.g.NodeCount() == 1 })
	if code, body := ask(t, a.rig, pilotSciKey, deepBody); code != 200 || !strings.Contains(body, "Hello") {
		t.Fatalf("science on the pilot: %d %s", code, body)
	}
	if code, _ := ask(t, a.rig, "user-key", deepBody); code != 503 {
		t.Fatalf("chat reached a pilot with chat on pilots off: %d", code)
	}

	// The person behind BOINC user 5 claims it with the account key BOINC shows them; a wrong key
	// fails with the bridge's reason.
	acctKey := strings.Repeat("5e", 16)
	sim.addUser(5, acctKey, "h")
	s, _ := a.signIn(t, 7)
	a.post(t, "/account/connectors/boinc/claim", s, url.Values{"key": {strings.Repeat("0d", 16)}}.Encode())
	if err := b.Requests(ctx); err != nil {
		t.Fatal(err)
	}
	if _, page := a.get(t, "/account", s); !strings.Contains(page, "no BOINC account of this project has that account key") {
		t.Fatal("the failed claim's reason is not on the account page")
	}
	a.post(t, "/account/connectors/boinc/claim", s, url.Values{"key": {acctKey}}.Encode())
	if err := b.Requests(ctx); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the claimed pilot to serve as the person's node", func() bool {
		p := a.pilotRecord(t, id)
		return p["account"] == "linked" && p["state"] == gateway.PilotConnected && a.g.NodeCount() == 1
	})
	if _, page := a.get(t, "/account", s); !strings.Contains(page, "boinccmd --project_attach https://boinc.site.test/proj/ 5_") {
		t.Error("no attach command with the weak key on the account page")
	}
	waitUntil(t, "science after the claim", func() bool { code, _ := ask(t, a.rig, pilotSciKey, deepBody); return code == 200 })

	// "Run on BOINC" with a password and the BOINC terms accepted: the bridge makes the BOINC user
	// with the person's hash and the consent, which a project requiring it records.
	sim.mu.Lock()
	sim.requireConsent = true
	sim.mu.Unlock()
	s2, _ := a.signIn(t, 8)
	a.verifiedContact(t, "gh:8", s2, "ada@example.org")
	a.post(t, "/account/connectors/boinc/run", s2, url.Values{"email": {"ada@example.org"}, "name": {"Ada"}, "password": {"a long password"},
		"terms": {e2eTermsURL}}.Encode())
	if err := b.Requests(ctx); err != nil {
		t.Fatal(err)
	}
	sim.mu.Lock()
	if u := sim.users[fmt.Sprintf("%032x", 501)]; u == nil || !u.consent || sim.emails["ada@example.org"] != u ||
		u.hash != fmt.Sprintf("%x", md5.Sum([]byte("a long password"+"ada@example.org"))) {
		t.Errorf("Run on BOINC: user 501 %+v, want one made at the person's address, with their password and the consent", u)
	}
	sim.mu.Unlock()
	if _, page := a.get(t, "/account", s2); !strings.Contains(page, "BOINC user <strong>501</strong>") ||
		!strings.Contains(page, "boinccmd --project_attach https://boinc.site.test/proj/ 501_") {
		t.Error("Run on BOINC: the account page lacks the new user and its attach command")
	}

	// "Run on BOINC" without a password, then "Show my BOINC password": the bridge derives the password it
	// chose, BOINC takes it for the address the person types, and the page shows it once.
	s3, _ := a.signIn(t, 9)
	a.verifiedContact(t, "gh:9", s3, "bo@example.org")
	a.post(t, "/account/connectors/boinc/run", s3, url.Values{"email": {"bo@example.org"}, "name": {"Bo"}, "terms": {e2eTermsURL}}.Encode())
	if err := b.Requests(ctx); err != nil {
		t.Fatal(err)
	}
	_, page := a.get(t, "/account", s3)
	made := regexp.MustCompile(`name="user" value="(\d+)">\s*<div class="field"><label for="show-email-boinc-\d+">`).FindStringSubmatch(page)
	if made == nil || !strings.Contains(page, `value="bo@example.org" required maxlength="254" autocomplete="email"><button class="btn secondary sm">Show my BOINC password`) {
		t.Fatal("Show my BOINC password: no button with the address for the new user")
	}
	a.post(t, "/account/connectors/boinc/password", s3, url.Values{"user": {made[1]}, "email": {"bo@example.org"}}.Encode())
	if err := b.Requests(ctx); err != nil {
		t.Fatal(err)
	}
	_, page = a.get(t, "/account", s3)
	m := regexp.MustCompile(`data-password>([^<]+)</code>\s*Your login: <code>([^<]+)</code>`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("Show my BOINC password: no password on the account page")
	}
	sim.mu.Lock()
	u := sim.emails[m[2]]
	sim.mu.Unlock()
	if u == nil || u.id != 502 || m[2] != "bo@example.org" || u.hash != fmt.Sprintf("%x", md5.Sum([]byte(m[1]+strings.ToLower(m[2])))) {
		t.Errorf("Show my BOINC password: the password shown does not open user 502 (%+v)", u)
	}
	if _, page := a.get(t, "/account", s3); strings.Contains(page, m[1]) {
		t.Error("Show my BOINC password: shown twice")
	}

	// The pilot's answers are in its record, not in the public ledger: no tokens count twice.
	var b0 board
	getJSON(t, a.gw.URL+"/v1/stats/credit", &b0)
	if b0.Total.Credit != 0 || b0.Volunteers.Count != 0 {
		t.Fatalf("pilot answers in the public ledger before their credit is final: %+v", b0)
	}

	// BOINC has the result while the gateway still sees the pilot connected: the bridge's report
	// ends it and drops its connection. The credit is final a day later: the file the validator
	// reads then holds exactly the record's credit, and the bridge runs the validator on that work
	// unit once.
	sim.setJob(id, bridge.Job{HasResult: true, ServerState: bridge.ServerStateOver, Outcome: bridge.OutcomeSuccess, User: 5, Host: 11, Team: 3})
	if err := b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if p := a.pilotRecord(t, id); p["state"] != gateway.PilotEnded || p["end_reason"] != "reported: success" {
		t.Fatalf("after BOINC's result: %v", p)
	}
	waitUntil(t, "the reported pilot to be dropped", func() bool { return a.g.NodeCount() == 0 })
	ag.Leave("pilot: idle", 2*time.Second)
	if err := b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(creditDir, id)); err == nil {
		t.Fatal("a credit file before the hold is over")
	}
	clk.add(25 * time.Hour)
	if err := b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(creditDir, id))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	p := a.pilotRecord(t, id)
	if want := p["credit"].(float64); got != want || want <= 0 {
		t.Fatalf("credit file %v, record %v", got, want)
	}
	if len(sim.valid) != 1 || sim.valid[0] != sim.ids[id] {
		t.Errorf("validator runs %v, want once on work unit %d", sim.valid, sim.ids[id])
	}

	// The same final credit reaches the site once: the person's total, the leaderboard once they set a
	// username, and the BOINC-format files, with the BOINC host as one host of theirs.
	a.post(t, "/account/username", s, "username=Five")
	want := p["credit"].(float64)
	var bd board
	waitUntil(t, "the final pilot credit on the leaderboard", func() bool {
		getJSON(t, a.gw.URL+"/v1/stats/credit", &bd)
		return len(bd.Top) == 1
	})
	if bd.Top[0].Name != "Five" || math.Abs(bd.Top[0].Total-want) > 0.05 || bd.Top[0].Nodes != 1 {
		t.Fatalf("leaderboard %+v, want Five with %v on one host", bd.Top, want)
	}
	getJSON(t, a.gw.URL+"/v1/stats/credit", &bd) // more ledger passes (every 20 ms) have run: they added nothing
	if math.Abs(bd.Total.Credit-want) > 0.05 || bd.Volunteers.Count != 1 {
		t.Fatalf("total %+v, want the pilot's %v once", bd, want)
	}
	users, _ := gunzipURL(t, a.gw.URL+"/stats/user.gz")
	hosts, _ := gunzipURL(t, a.gw.URL+"/stats/host.gz")
	if !strings.Contains(users, "<name>Five</name>") || !strings.Contains(users, fmt.Sprintf("<total_credit>%f</total_credit>", want)) {
		t.Errorf("user.gz:\n%s", users)
	}
	if strings.Count(hosts, "<host>") != 1 || !strings.Contains(hosts, fmt.Sprintf("<total_credit>%f</total_credit>", want)) {
		t.Errorf("host.gz:\n%s", hosts)
	}
	if want >= 1000 {
		t.Fatalf("credit %v: the check below formats under 1,000 only", want)
	}
	if _, page := a.get(t, "/account", s); !strings.Contains(page, "<dt>Credit in total</dt><dd>"+strconv.FormatFloat(want, 'f', 1, 64)+"</dd>") ||
		!strings.Contains(page, "data-pilot-credit-hint") {
		t.Errorf("the account page lacks the pilot's %v in the account's total", want)
	}
}

// TestBridgeUnreportedPilotEndToEnd: a pilot serves science, then its computer goes away before the
// BOINC client reports the task (rebooted into another system, say). BOINC times the result out; the
// bridge reports it expired, which ends the pilot, and grants the gateway's final credit for it
// through the grant program, once; a pilot that served nothing gets nothing.
func TestBridgeUnreportedPilotEndToEnd(t *testing.T) {
	t.Parallel()
	// BOINC's deadline, two days on: the transitioner times the result out.
	bridgePilotGoneEndToEnd(t, 48*time.Hour, bridge.Job{App: "pilot", HasResult: true, ServerState: bridge.ServerStateOver,
		Outcome: bridge.OutcomeNoReply, User: 5, Host: 11, ErrorMask: 8}, "reported: expired")
}

// TestBridgeFailedPilotEndToEnd: a pilot serves science, then its task ends on the computer without
// a success (it crashed, or the volunteer aborted it), and the client reports that. BOINC writes the
// result as a client error, invalid, and its validator never looks at it; the bridge reports the
// error, which ends the pilot, and grants the gateway's final credit for what it served through the
// grant program, once, when the gateway's hold has passed.
func TestBridgeFailedPilotEndToEnd(t *testing.T) {
	t.Parallel()
	bridgePilotGoneEndToEnd(t, time.Minute, bridge.Job{App: "pilot", HasResult: true, ServerState: bridge.ServerStateOver,
		Outcome: bridge.OutcomeClientError, ValidateState: bridge.ValidateStateInvalid, User: 5, Host: 11, ErrorMask: 8},
		"reported: error")
}

// bridgePilotGoneEndToEnd: a pilot serves and leaves; after the time until, BOINC holds its result
// as over (no reply, or failed on the host); the bridge reports it, which ends the pilot with
// endReason, and grants the gateway's final credit once, and not before it is final.
func bridgePilotGoneEndToEnd(t *testing.T, until time.Duration, over bridge.Job, endReason string) {
	clk := &e2eClock{}
	a := newAcctRigNodes(t, 100, nil, func(c *gateway.Config) {
		c.Projects = []gateway.Project{{ID: "lab", KeySHA256: []string{sha(pilotSciKey)}, AgentOK: true, PilotProbationOK: true}}
		c.Connectors = []gateway.Connector{{ID: "boinc", KeySHA256: []string{sha(connectorKey)}, MaxPilots: 5}}
		c.QueueTimeoutSec = 2
		c.PilotsNow = clk.now
	})
	engine := mockEngine(t, false)
	t.Cleanup(engine.Close)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sim := newBoincSim()
	cfg := bridge.Config{Gateway: a.gw.URL, Connector: "boinc", KeyFile: "unused", Batch: 1, ProjectDir: t.TempDir(),
		Model:     bridge.RemoteFile{URL: "https://models.test/m.gguf", NBytes: 1, MD5: strings.Repeat("0", 32)},
		CreditDir: filepath.Join(t.TempDir(), "credit"), WebURL: "http://boinc.test/proj/",
		Validator: "bin/pilot_validator", GrantUnreported: "bin/pilot_grant_unreported", MaxGrantedCredit: 150000}
	b, err := bridge.New(cfg, connectorKey, sim, sim, sim, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	b.Now = clk.now
	for i := 0; i < 2; i++ {
		task := map[string]any{"id": fmt.Sprintf("T-%d", i), "kind": "other", "created_by": "owner", "spec": map[string]any{"task": i}}
		if code, out := taskCall(t, a, "POST", "/v1/projects/lab/tasks", pilotSciKey, task); code != 201 {
			t.Fatalf("task: %d %v", code, out)
		}
		if code, out := taskCall(t, a, "POST", "/v1/projects/lab/tasks/claim", pilotSciKey, map[string]any{"worker": fmt.Sprintf("w%d", i)}); code != 200 {
			t.Fatalf("claim: %d %v", code, out)
		}
	}
	if err := b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sim.works) != 1 {
		t.Fatalf("work units: %v, want 1", sim.works)
	}
	var id string
	for id = range sim.works {
	}
	cred := strings.TrimSpace(string(sim.staged[sim.works[id]]))
	sim.setJob(id, bridge.Job{App: "pilot", HasResult: true, ServerState: bridge.ServerStateInProgress, User: 5, Host: 11, Sent: clk.now()})
	if err := b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	ag := a.runPilot(ctx, cred, engine.URL)
	waitUntil(t, "the bound pilot to connect", func() bool { return a.g.NodeCount() == 1 })
	if code, body := ask(t, a.rig, pilotSciKey, deepBody); code != 200 || !strings.Contains(body, "Hello") {
		t.Fatalf("science on the pilot: %d %s", code, body)
	}
	// The computer goes away: the connection drops, and the client never reports the task.
	ag.Leave("pilot: sigterm", 2*time.Second)
	waitUntil(t, "the pilot to disconnect", func() bool { return a.g.NodeCount() == 0 })
	if err := b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sim.granted) != 0 {
		t.Fatalf("granted while the result is in progress: %v", sim.granted)
	}
	clk.add(until)
	sim.setJob(id, over)
	if err := b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if p := a.pilotRecord(t, id); p["state"] != gateway.PilotEnded || p["end_reason"] != endReason {
		t.Fatalf("after the result was over: %v", p)
	}
	if err := b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if until < 24*time.Hour {
		// The gateway holds a pilot's credit for a day after its end: nothing before that.
		if len(sim.granted) != 0 {
			t.Fatalf("granted before the credit was final: %v", sim.granted)
		}
		clk.add(25 * time.Hour)
		if err := b.Credit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	want := a.pilotRecord(t, id)["credit"].(float64)
	if want <= 0 || len(sim.granted) != 1 || sim.granted[id] != want || len(sim.valid) != 0 {
		t.Fatalf("granted %v, want %v for %s; validator runs %v", sim.granted, want, id, sim.valid)
	}
	clk.add(time.Hour)
	if err := b.Credit(ctx); err != nil {
		t.Fatal(err)
	}
	if sim.granted[id] != want {
		t.Errorf("granted twice: %v", sim.granted)
	}
}

// TestBridgeUnconnectedPilotEndToEnd: BOINC sends a pilot to a host that then vanishes (staging,
// 2026-11-28). Half an hour after the bind the gateway stops counting it as supply and the bridge
// makes a replacement; two hours after BOINC sent it the bridge cancels its work unit and reports
// it, which ends it at the gateway; if the host comes back, its credential is refused.
func TestBridgeUnconnectedPilotEndToEnd(t *testing.T) {
	t.Parallel()
	clk := &e2eClock{}
	a := newAcctRigNodes(t, 100, nil, func(c *gateway.Config) {
		c.Projects = []gateway.Project{{ID: "lab", KeySHA256: []string{sha(pilotSciKey)}, AgentOK: true, PilotProbationOK: true}}
		c.Connectors = []gateway.Connector{{ID: "boinc", KeySHA256: []string{sha(connectorKey)}, MaxPilots: 2}}
		c.PilotsNow = clk.now
	})
	engine := mockEngine(t, false)
	t.Cleanup(engine.Close)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sim := newBoincSim()
	cfg := bridge.Config{Gateway: a.gw.URL, Connector: "boinc", KeyFile: "unused", Batch: 1, ProjectDir: t.TempDir(),
		Model:  bridge.RemoteFile{URL: "https://models.test/m.gguf", NBytes: 1, MD5: strings.Repeat("0", 32)},
		WebURL: "http://boinc.test/proj/"}
	b, err := bridge.New(cfg, connectorKey, sim, sim, sim, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	b.Now = clk.now
	task := map[string]any{"id": "T-0", "kind": "other", "created_by": "owner", "spec": map[string]any{"task": 0}}
	if code, out := taskCall(t, a, "POST", "/v1/projects/lab/tasks", pilotSciKey, task); code != 201 {
		t.Fatalf("task: %d %v", code, out)
	}
	if code, out := taskCall(t, a, "POST", "/v1/projects/lab/tasks/claim", pilotSciKey, map[string]any{"worker": "w0"}); code != 200 {
		t.Fatalf("claim: %d %v", code, out)
	}
	if err := b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sim.works) != 1 {
		t.Fatalf("work units: %v, want 1", sim.works)
	}
	var id string
	for id = range sim.works {
	}
	cred := strings.TrimSpace(string(sim.staged[sim.works[id]]))
	// A host that ran the app before (a first task's host gets first_unconnected_minutes instead).
	sim.setJob(id, bridge.Job{App: "pilot", HasResult: true, ServerState: bridge.ServerStateInProgress, User: 5, Host: 4, Sent: clk.now(),
		RanBefore: true})
	if err := b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if p := a.pilotRecord(t, id); p["state"] != gateway.PilotBound {
		t.Fatalf("after BOINC sent it: %v", p)
	}
	// The host vanished. 20 minutes on it may still be downloading the model: still supply.
	clk.add(20 * time.Minute)
	if err := b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sim.works) != 1 {
		t.Fatalf("a replacement after 20 minutes: %v", sim.works)
	}
	// Half an hour after the bind: not supply any more; the bridge makes a replacement.
	clk.add(10 * time.Minute)
	if err := b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sim.works) != 2 {
		t.Fatalf("work units %v: want a replacement for the pilot that never connected", sim.works)
	}
	// Two hours after BOINC sent it: cancelled and reported, so it ends at the gateway.
	if err := b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if p := a.pilotRecord(t, id); p["state"] != gateway.PilotBound {
		t.Fatalf("ended before the bridge's window: %v", p)
	}
	clk.add(90 * time.Minute)
	if err := b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if p := a.pilotRecord(t, id); p["state"] != gateway.PilotEnded || p["end_reason"] != "reported: cancelled" {
		t.Fatalf("after the bridge's window: %v", p)
	}
	if j := sim.jobs[id]; j.ErrorMask&bridge.WUErrorCancelled == 0 {
		t.Errorf("work unit not cancelled in BOINC: %+v", j)
	}
	// The host comes back and runs the pilot after all: its credential no longer works.
	a.runPilot(ctx, cred, engine.URL)
	time.Sleep(1200 * time.Millisecond)
	if n := a.g.NodeCount(); n != 0 {
		t.Fatalf("the cancelled pilot connected (%d nodes)", n)
	}
	// The demand is met by the replacement: nothing more.
	if err := b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sim.works) != 2 {
		t.Errorf("work units %v, want 2", sim.works)
	}
}

// TestBridgeTiersEndToEnd: a connector with pilot tiers and a bridge with the same tiers. A project
// whose sessions need a large context gets pilots of the big tier, in the big tier's BOINC app with
// its model; a project without a floor gets the standard tier's; when the demand goes, the unsent
// work units of each tier are cancelled.
func TestBridgeTiersEndToEnd(t *testing.T) {
	t.Parallel()
	clk := &e2eClock{}
	const longKey, shortKey = "ak-long-project-key-0123456789", "ak-short-project-key-012345678"
	a := newAcctRigNodes(t, 100, nil, func(c *gateway.Config) {
		c.Projects = []gateway.Project{
			{ID: "long", KeySHA256: []string{sha(longKey)}, AgentOK: true, PilotProbationOK: true, MinNodeCtx: 131072},
			{ID: "short", KeySHA256: []string{sha(shortKey)}, AgentOK: true, PilotProbationOK: true}}
		c.Connectors = []gateway.Connector{{ID: "boinc", KeySHA256: []string{sha(connectorKey)}, MaxPilots: 5, UnsentBuffer: 4,
			PilotTiers: []gateway.PilotTier{{Name: "standard", Ctx: 81920}, {Name: "big", Ctx: 196608}}}}
		c.PilotsNow = clk.now
	})
	ctx := context.Background()
	sim := newBoincSim()
	big := bridge.RemoteFile{URL: "https://models.test/iq4.gguf", NBytes: 14252845984, MD5: strings.Repeat("a", 32)}
	std := bridge.RemoteFile{URL: "https://models.test/q3.gguf", NBytes: 13146393504, MD5: strings.Repeat("b", 32)}
	cfg := bridge.Config{Gateway: a.gw.URL, Connector: "boinc", KeyFile: "unused", Batch: 1, ProjectDir: t.TempDir(),
		Tiers:  []bridge.Tier{{Name: "big", App: "pilot", Model: big}, {Name: "standard", App: "pilot_std", Model: std}},
		WebURL: "http://boinc.test/proj/"}
	b, err := bridge.New(cfg, connectorKey, sim, sim, sim, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	b.Now = clk.now
	if err := b.Check(ctx); err == nil || !strings.Contains(err.Error(), "program") {
		t.Fatalf("check: %v (the tiers agree; only BOINC's programs are missing here)", err)
	}
	claim := func(project, key string, n int) {
		for i := 0; i < n; i++ {
			task := map[string]any{"id": fmt.Sprintf("%s-%d", project, i), "kind": "other", "created_by": "owner", "spec": map[string]any{"task": i}}
			if code, out := taskCall(t, a, "POST", "/v1/projects/"+project+"/tasks", key, task); code != 201 {
				t.Fatalf("task: %d %v", code, out)
			}
			if code, out := taskCall(t, a, "POST", "/v1/projects/"+project+"/tasks/claim", key, map[string]any{"worker": fmt.Sprintf("%s-w%d", project, i)}); code != 200 {
				t.Fatalf("claim: %d %v", code, out)
			}
		}
	}
	// Two sessions of the long project: one big pilot, in the app whose plan classes need 22 GB, with the
	// 24 GB model. Two of the short project: one standard pilot, in pilot_std with the 16 GB model.
	claim("long", longKey, 2)
	claim("short", shortKey, 2)
	if err := b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	byTier := map[string]string{}
	for id := range sim.works {
		p := a.pilotRecord(t, id)
		tier, _ := p["tier"].(string)
		byTier[tier] = sim.jobs[id].App + " " + sim.models[id]
	}
	if len(sim.works) != 2 || byTier["big"] != "pilot "+big.URL || byTier["standard"] != "pilot_std "+std.URL {
		t.Fatalf("work units %v, apps by tier %v", sim.works, byTier)
	}
	// Both projects' work is done: neither tier wants its unsent pilot.
	for _, p := range []struct{ project, key string }{{"long", longKey}, {"short", shortKey}} {
		for i := 0; i < 2; i++ {
			path := fmt.Sprintf("/v1/projects/%s/tasks/%s-%d/cancel", p.project, p.project, i)
			if code, out := taskCall(t, a, "POST", path, p.key, map[string]any{"reason": "test over"}); code != 200 {
				t.Fatalf("cancel %s: %d %v", path, code, out)
			}
		}
	}
	clk.add(time.Minute)
	if err := b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	for id := range sim.works {
		if p := a.pilotRecord(t, id); p["state"] != gateway.PilotEnded {
			t.Errorf("pilot %s (%v) not cancelled: %v", id, p["tier"], p["state"])
		}
	}
}

// TestBridgeStandardNeedInBothTiersEndToEnd: work with no floor needs only the standard tier, and the
// gateway offers it in both apps. A 24 GB host (it may run both apps) takes the big work unit, a 16 GB
// host the standard one, and as hosts take them the bridge makes the next in the tier that was taken; the
// work units never outnumber the pilots wanted.
func TestBridgeStandardNeedInBothTiersEndToEnd(t *testing.T) {
	t.Parallel()
	clk := &e2eClock{}
	const shortKey = "ak-short-project-key-012345678"
	a := newAcctRigNodes(t, 100, nil, func(c *gateway.Config) {
		c.Projects = []gateway.Project{{ID: "short", KeySHA256: []string{sha(shortKey)}, AgentOK: true, PilotProbationOK: true}}
		c.Connectors = []gateway.Connector{{ID: "boinc", KeySHA256: []string{sha(connectorKey)}, MaxPilots: 5, UnsentBuffer: 2,
			PilotTiers: []gateway.PilotTier{{Name: "standard", Ctx: 81920}, {Name: "big", Ctx: 196608}}}}
		c.PilotsNow = clk.now
	})
	ctx := context.Background()
	sim := newBoincSim()
	big := bridge.RemoteFile{URL: "https://models.test/iq4.gguf", NBytes: 14252845984, MD5: strings.Repeat("a", 32)}
	std := bridge.RemoteFile{URL: "https://models.test/q3.gguf", NBytes: 13146393504, MD5: strings.Repeat("b", 32)}
	cfg := bridge.Config{Gateway: a.gw.URL, Connector: "boinc", KeyFile: "unused", Batch: 1, ProjectDir: t.TempDir(),
		Tiers:  []bridge.Tier{{Name: "big", App: "pilot", Model: big}, {Name: "standard", App: "pilot_std", Model: std}},
		WebURL: "http://boinc.test/proj/"}
	b, err := bridge.New(cfg, connectorKey, sim, sim, sim, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	b.Now = clk.now
	for i := range 8 { // four standard pilots' worth
		task := map[string]any{"id": fmt.Sprintf("short-%d", i), "kind": "other", "created_by": "owner", "spec": map[string]any{"task": i}}
		if code, out := taskCall(t, a, "POST", "/v1/projects/short/tasks", shortKey, task); code != 201 {
			t.Fatalf("task: %d %v", code, out)
		}
		if code, out := taskCall(t, a, "POST", "/v1/projects/short/tasks/claim", shortKey, map[string]any{"worker": fmt.Sprintf("w%d", i)}); code != 200 {
			t.Fatalf("claim: %d %v", code, out)
		}
	}
	// unsent: the unsent work units by app; send gives a host the first unsent one of apps.
	unsent := func() map[string][]string {
		out := map[string][]string{}
		for id, j := range sim.jobs {
			if j.ServerState == bridge.ServerStateUnsent {
				out[j.App] = append(out[j.App], id)
			}
		}
		return out
	}
	send := func(host int64, apps ...string) string {
		t.Helper()
		for _, app := range apps {
			if ids := unsent()[app]; len(ids) > 0 {
				sim.setJob(ids[0], bridge.Job{App: app, HasResult: true, ServerState: bridge.ServerStateInProgress, User: host, Host: host, Sent: clk.now()})
				if err := b.Sync(ctx); err != nil {
					t.Fatal(err)
				}
				if p := a.pilotRecord(t, ids[0]); p["state"] != gateway.PilotBound || p["tier"] != map[string]string{"pilot": "big", "pilot_std": "standard"}[app] {
					t.Fatalf("after BOINC sent it: %v", p)
				}
				return app
			}
		}
		return ""
	}
	pass := func(wantStd, wantBig int) {
		t.Helper()
		clk.add(time.Minute)
		if err := b.Demand(ctx); err != nil {
			t.Fatal(err)
		}
		u := unsent()
		if len(u["pilot_std"]) != wantStd || len(u["pilot"]) != wantBig {
			t.Fatalf("unsent work units %v, want %d standard and %d big", u, wantStd, wantBig)
		}
		open := 0
		for id := range sim.works {
			if a.pilotRecord(t, id)["state"] != gateway.PilotEnded {
				open++
			}
		}
		if open > 4 {
			t.Fatalf("%d pilots for four pilots' worth of work", open)
		}
	}
	pass(1, 1)
	if got := send(24, "pilot", "pilot_std"); got != "pilot" {
		t.Fatalf("a 24 GB host got %q", got)
	}
	pass(1, 1)
	if got := send(16, "pilot_std"); got != "pilot_std" {
		t.Fatalf("a 16 GB host got %q", got)
	}
	pass(1, 1)
	send(25, "pilot", "pilot_std")
	send(26, "pilot", "pilot_std")
	pass(0, 0) // four taken, four wanted
}

// TestBridgeChatPilotsEndToEnd: the chat headroom becomes work units assigned to the BOINC host of an
// opted-in user that ran a pilot (create_work --target_host), never work units any host may take; none
// while nobody opted in, and the unsent one is cancelled when its user opts out.
func TestBridgeChatPilotsEndToEnd(t *testing.T) {
	t.Parallel()
	a := newAcctRigNodes(t, 100, nil, func(c *gateway.Config) {
		c.Connectors = []gateway.Connector{{ID: "boinc", KeySHA256: []string{sha(connectorKey)}, MaxPilots: 3,
			PilotsChatEnabled: true, ChatHeadroom: 1,
			PilotTiers: []gateway.PilotTier{{Name: "standard", Ctx: 81920}, {Name: "big", Ctx: 196608}}}}
	})
	ctx := context.Background()
	sim := newBoincSim()
	big := bridge.RemoteFile{URL: "https://models.test/iq4.gguf", NBytes: 14252845984, MD5: strings.Repeat("a", 32)}
	std := bridge.RemoteFile{URL: "https://models.test/q3.gguf", NBytes: 13146393504, MD5: strings.Repeat("b", 32)}
	cfg := bridge.Config{Gateway: a.gw.URL, Connector: "boinc", KeyFile: "unused", Batch: 1, ProjectDir: t.TempDir(),
		Tiers:  []bridge.Tier{{Name: "big", App: "pilot", Model: big}, {Name: "standard", App: "pilot_std", Model: std}},
		WebURL: "http://boinc.test/proj/"}
	b, err := bridge.New(cfg, connectorKey, sim, sim, sim, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	chatHosts := func() float64 {
		return a.connector(t, "GET", "/demand", nil)["chat"].(map[string]any)["hosts"].(float64)
	}
	// ranPilot: BOINC user 42's host 7 runs a pilot of tier (it connects, serves nothing, and is reported).
	engine := mockEngine(t, false)
	t.Cleanup(engine.Close)
	ranPilot := func(tier string) {
		t.Helper()
		actx, cancel := context.WithCancel(ctx)
		defer cancel()
		out := a.connector(t, "POST", "/pilots", map[string]any{"deadline": time.Now().Add(48 * time.Hour), "tier": tier})
		pid, cred := out["pilot"].(map[string]any)["id"].(string), out["credential"].(string)
		a.connector(t, "POST", "/pilots/"+pid+"/bind", map[string]any{"user": "42", "host": "7"})
		nt, ok := setup.TierByName(tier)
		if !ok {
			t.Fatalf("no node tier %q", tier)
		}
		a.runPilotAs(actx, cred, engine.URL, nt.Alias) // as the real pilot of that tier
		waitUntil(t, "the pilot to connect", func() bool { return a.g.NodeCount() == 1 })
		a.connector(t, "POST", "/pilots/"+pid+"/reported", map[string]any{"outcome": "success"})
		cancel()
		waitUntil(t, "the pilot to go", func() bool { return a.g.NodeCount() == 0 })
	}
	ranPilot("standard")
	// Chat on pilots, but nobody opted in: no pilot at all (there is no science either).
	if err := b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sim.works) != 0 {
		t.Fatalf("work units with nobody opted in: %v", sim.works)
	}
	// BOINC user 42's account (the unclaimed one its bind made) chooses science, chat and API, with the
	// operator terms.
	acct := a.unclaimed(t)
	for _, err := range []error{a.store.SetServe(acct, gateway.ServeChat),
		a.store.AcceptOperatorTerms(acct, gateway.OperatorTermsVersion, gateway.ViaAccountPage, time.Now())} {
		if err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, "the gateway to read the opt-in", func() bool { return chatHosts() == 1 })
	if err := b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sim.works) != 1 {
		t.Fatalf("work units: %v, want the one chat pilot", sim.works)
	}
	var id string
	for id = range sim.works {
	}
	if sim.targets[id] != 7 || sim.jobs[id].App != "pilot_std" || sim.models[id] != std.URL {
		t.Fatalf("chat pilot's work unit: target %d, app %q, model %q", sim.targets[id], sim.jobs[id].App, sim.models[id])
	}
	if p := a.pilotRecord(t, id); p["target_user"] != "42" || p["target_host"] != "7" || p["tier"] != "standard" {
		t.Fatalf("chat pilot's record: %v", p)
	}
	// The headroom is met: nothing more.
	if err := b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sim.works) != 1 {
		t.Fatalf("work units %v, want 1", sim.works)
	}
	// 42 goes back to science only: its unsent chat pilot is cancelled, and none is made.
	if err := a.store.SetServe(acct, gateway.ServeScience); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the gateway to read the opt-out", func() bool { return chatHosts() == 0 })
	if err := b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	if p := a.pilotRecord(t, id); p["state"] != gateway.PilotEnded || sim.jobs[id].ErrorMask&bridge.WUErrorCancelled == 0 {
		t.Fatalf("after the opt-out: %v, work unit %+v", p, sim.jobs[id])
	}
	if len(sim.works) != 1 {
		t.Fatalf("work units %v after the opt-out", sim.works)
	}
	// Host 7 runs a big pilot (its card has 24 GB), and 42 opts in again: the next chat pilot is of the
	// big tier, in its app with its model.
	ranPilot("big")
	if err := a.store.SetServe(acct, gateway.ServeChat); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the gateway to read the opt-in", func() bool { return chatHosts() == 1 })
	if err := b.Demand(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sim.works) != 2 {
		t.Fatalf("work units %v, want a second chat pilot", sim.works)
	}
	for w := range sim.works {
		if w == id {
			continue
		}
		if sim.targets[w] != 7 || sim.jobs[w].App != "pilot" || sim.models[w] != big.URL || a.pilotRecord(t, w)["tier"] != "big" {
			t.Fatalf("chat pilot of a host that ran a big pilot: target %d, app %q, model %q, record %v",
				sim.targets[w], sim.jobs[w].App, sim.models[w], a.pilotRecord(t, w))
		}
	}
}
