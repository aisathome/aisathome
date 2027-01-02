// Stand-ins for the gateway's connector API and for BOINC, for the bridge's tests.
//
// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

const testKey = "ck-test-connector-key-0123456789abcdefghijkl"

// fakeGW is the connector API with the state the bridge drives.
type fakeGW struct {
	mu       sync.Mutex
	pilots   map[string]*Pilot
	order    []string // creation order
	creds    map[string]string
	demand   Demand
	credits  map[string]Credit
	requests []Request
	answers  map[string]Answer
	binds    map[string][3]string
	heldHost map[string]string // BOINC host → why the gateway holds it: a bind to it ends the pilot
	reported map[string]string
	createSt int // answer POST .../pilots with this status instead
	// chatHosts: the target hosts of the next chat pilots, in turn; none left answers 409.
	chatHosts []string
	// hostTier: the tier a chat pilot for a host gets instead of the one asked for (its card's, as the
	// gateway's chatTier picks it).
	hostTier map[string]string
	answerSt int                   // answer POST .../requests/{rid} with this status instead
	outageSt int                   // answer GET .../pilots/{pid} and .../credit with this status instead (an outage)
	hosts    []protocol.HostReport // POST .../hosts, in turn
	hostsSt  int                   // answer POST .../hosts with this status instead (a refusal)
	n        int
	now      func() time.Time

	// reportedHosts: POST .../reported-host by pilot (cleaned as the gateway cleans it); reportedHostSt: answer
	// with this status instead (a refusal).
	reportedHosts  map[string]protocol.ReportedHost
	reportedHostSt int
}

func newFakeGW(t *testing.T, now func() time.Time) (*fakeGW, string) {
	f := &fakeGW{pilots: map[string]*Pilot{}, creds: map[string]string{}, credits: map[string]Credit{},
		answers: map[string]Answer{}, binds: map[string][3]string{}, reported: map[string]string{}, now: now,
		reportedHosts: map[string]protocol.ReportedHost{}}
	mux := http.NewServeMux()
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+testKey || r.PathValue("id") != "boinc" {
				jsonErr(w, 401, "no")
				return
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			h(w, r)
		}
	}
	mux.HandleFunc("GET /v1/connectors/{id}/demand", auth(func(w http.ResponseWriter, r *http.Request) {
		writeJ(w, 200, f.demand)
	}))
	mux.HandleFunc("POST /v1/connectors/{id}/pilots", auth(func(w http.ResponseWriter, r *http.Request) {
		if f.createSt != 0 {
			jsonErr(w, f.createSt, "refused")
			return
		}
		var body struct {
			Deadline time.Time `json:"deadline"`
			Tier     string    `json:"tier"`
			Chat     bool      `json:"chat"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Deadline.IsZero() {
			jsonErr(w, 400, "deadline")
			return
		}
		if f.demand.Tiers == nil && body.Tier != "" {
			jsonErr(w, 400, "this connector has no pilot tiers")
			return
		}
		if _, ok := f.demand.Tiers[body.Tier]; f.demand.Tiers != nil && body.Tier != "" && !ok {
			jsonErr(w, 400, "no such tier")
			return
		}
		f.n++
		id := fmt.Sprintf("p-%012x", f.n)
		p := &Pilot{ID: id, State: protocol.PilotCreated, Deadline: body.Deadline, Created: f.now(), Tier: body.Tier}
		if body.Chat {
			if len(f.chatHosts) == 0 {
				jsonErr(w, 409, "no host of an account opted in to chat")
				return
			}
			p.TargetUser, p.TargetHost, f.chatHosts = "u"+f.chatHosts[0], f.chatHosts[0], f.chatHosts[1:]
			if t, ok := f.hostTier[p.TargetHost]; ok {
				p.Tier = t
			}
		}
		f.pilots[id] = p
		f.order = append(f.order, id)
		cred := fmt.Sprintf("pc-%012x.secret-%040d", f.n, f.n)
		f.creds[id] = cred
		writeJ(w, 201, map[string]any{"pilot": p, "credential": cred})
	}))
	mux.HandleFunc("GET /v1/connectors/{id}/pilots", auth(func(w http.ResponseWriter, r *http.Request) {
		st := r.URL.Query().Get("state")
		out := []*Pilot{}
		for i := len(f.order) - 1; i >= 0; i-- { // newest first
			p := f.pilots[f.order[i]]
			if st == "" || p.State == st {
				out = append(out, p)
			}
		}
		writeJ(w, 200, map[string]any{"pilots": out})
	}))
	mux.HandleFunc("POST /v1/connectors/{id}/pilots/{pid}/bind", auth(func(w http.ResponseWriter, r *http.Request) {
		p := f.pilots[r.PathValue("pid")]
		var b struct{ User, Host, Team string }
		json.NewDecoder(r.Body).Decode(&b)
		if p == nil || p.State == "ended" {
			jsonErr(w, 409, "ended")
			return
		}
		f.binds[p.ID] = [3]string{b.User, b.Host, b.Team}
		bound := f.now()
		p.State, p.User, p.Host, p.Team, p.Bound = protocol.PilotBound, b.User, b.Host, b.Team, &bound
		if why, ok := f.heldHost[b.Host]; ok {
			p.State, p.EndReason = protocol.PilotEnded, "host held: "+why
		}
		writeJ(w, 200, map[string]any{"pilot": p})
	}))
	mux.HandleFunc("POST /v1/connectors/{id}/pilots/{pid}/reported", auth(func(w http.ResponseWriter, r *http.Request) {
		p := f.pilots[r.PathValue("pid")]
		var b struct{ Outcome string }
		json.NewDecoder(r.Body).Decode(&b)
		if p == nil {
			jsonErr(w, 404, "no pilot")
			return
		}
		f.reported[p.ID] = b.Outcome
		p.State = "ended"
		writeJ(w, 200, map[string]any{"pilot": p})
	}))
	mux.HandleFunc("GET /v1/connectors/{id}/pilots/{pid}", auth(func(w http.ResponseWriter, r *http.Request) {
		if f.outageSt != 0 {
			jsonErr(w, f.outageSt, "down")
			return
		}
		p := f.pilots[r.PathValue("pid")]
		if p == nil {
			jsonErr(w, 404, "no pilot")
			return
		}
		writeJ(w, 200, map[string]any{"pilot": p})
	}))
	mux.HandleFunc("GET /v1/connectors/{id}/pilots/{pid}/credit", auth(func(w http.ResponseWriter, r *http.Request) {
		if f.outageSt != 0 {
			jsonErr(w, f.outageSt, "down")
			return
		}
		c, ok := f.credits[r.PathValue("pid")]
		if !ok {
			jsonErr(w, 404, "no pilot")
			return
		}
		writeJ(w, 200, c)
	}))
	mux.HandleFunc("GET /v1/connectors/{id}/requests", auth(func(w http.ResponseWriter, r *http.Request) {
		out := []Request{}
		for _, q := range f.requests {
			if _, done := f.answers[q.ID]; !done {
				out = append(out, q)
			}
		}
		writeJ(w, 200, map[string]any{"requests": out})
	}))
	mux.HandleFunc("POST /v1/connectors/{id}/requests/{rid}", auth(func(w http.ResponseWriter, r *http.Request) {
		if f.answerSt != 0 {
			jsonErr(w, f.answerSt, "not now")
			return
		}
		var a Answer
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&a); err != nil {
			jsonErr(w, 400, err.Error())
			return
		}
		f.answers[r.PathValue("rid")] = a
		writeJ(w, 200, map[string]any{"result": "ok"})
	}))
	mux.HandleFunc("POST /v1/connectors/{id}/pilots/{pid}/reported-host", auth(func(w http.ResponseWriter, r *http.Request) {
		if f.reportedHostSt != 0 {
			jsonErr(w, f.reportedHostSt, "no")
			return
		}
		var h protocol.ReportedHost
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&h); err != nil {
			jsonErr(w, 400, err.Error())
			return
		}
		if p := f.pilots[r.PathValue("pid")]; p == nil || p.Bound == nil {
			jsonErr(w, 409, "never bound")
			return
		}
		f.reportedHosts[r.PathValue("pid")] = h.Clean()
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("POST /v1/connectors/{id}/hosts", auth(func(w http.ResponseWriter, r *http.Request) {
		if f.hostsSt != 0 {
			jsonErr(w, f.hostsSt, "no")
			return
		}
		var h protocol.HostReport
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&h); err != nil {
			jsonErr(w, 400, err.Error())
			return
		}
		f.hosts = append(f.hosts, h)
		w.WriteHeader(http.StatusNoContent)
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func writeJ(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, code int, msg string) {
	writeJ(w, code, map[string]any{"error": map[string]any{"message": msg}})
}

func (f *fakeGW) ids() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.order)
}

// fakeBOINC is the project: its database (Store), its tools and its web RPCs.
type fakeBOINC struct {
	mu            sync.Mutex
	jobs          map[string]Job
	staged        map[string][]byte
	works         map[string]string // work unit → credential file
	models        map[string]string // work unit → its model's URL
	drafts        map[string]string // work unit → its drafter's URL (a tier with a drafter)
	targets       map[string]int64  // work unit → the BOINC host it is assigned to (0: any)
	validatedApps []string          // Validate's apps
	validatedFor  map[int64]string  // Validate's app by work unit id
	cancelled     []string
	stageErr      error
	createErr     error
	failApp       string // create_work fails for this app only
	cancelErr     error
	storeErr      error
	// sendOnCancel: BOINC sends the work unit to this host while cancel_jobs runs.
	sendOnCancel int64
	// createWorkThenFail: create_work inserts the work unit, then fails (a timeout).
	createWorkThenFail bool
	creditCalls        int
	wuIDs              map[string]int64 // work unit ids, in the order they appeared
	validated          []int64          // Validate's work unit ids
	validateErr        error            // the run fails before it does anything
	dieAfterClaim      bool             // the run claims the result, then is killed before granting
	noGrant            bool             // the run ends with 0 having granted nothing (BOINC's check_set error)
	validateDelay      time.Duration
	creditDir          string // where Validate looks for the file, as the validator does
	// GrantUnreported's runs (result ids) and what it granted, by pilot; grantDieAfterClaim: the run
	// claims the result, then is killed before it grants.
	grantRuns          []int64
	granted            map[string]float64
	grantDieAfterClaim bool
	grantRefuse        bool  // the run refuses the result (its state changed in between, say), unchanged
	grantHostMoved     int64 // not 0: BOINC moves the result to this host just before the program reads it

	accounts map[string]*fakeAccount // by account key
	byEmail  map[string]*fakeAccount
	rpcErr   error // every RPC fails with it
	creates  []string
	nextID   int64
	// requireConsent: create_account.php with account_creation_rpc_require_consent on.
	requireConsent bool
}

type fakeAccount struct {
	id         int64
	email      string
	passwdHash string
	name       string
	auth       string
	consent    bool // a consent row was recorded (create_account.php with consent_flag and source)
}

func newFakeBOINC() *fakeBOINC {
	return &fakeBOINC{jobs: map[string]Job{}, staged: map[string][]byte{}, works: map[string]string{}, models: map[string]string{},
		accounts: map[string]*fakeAccount{}, byEmail: map[string]*fakeAccount{}, nextID: 100, wuIDs: map[string]int64{}}
}

func (f *fakeBOINC) setJob(name string, j Job) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.putJob(name, j)
}

func (f *fakeBOINC) putJob(name string, j Job) {
	if _, ok := f.wuIDs[name]; !ok {
		f.wuIDs[name] = int64(len(f.wuIDs) + 1)
	}
	f.jobs[name] = j
}

// Validate does what the pilot validator does to a work unit (by its work unit id): claimed and
// valid once its credit file is there, nothing for a claimed result.
func (f *fakeBOINC) Validate(_ context.Context, id int64, app string) (string, error) {
	time.Sleep(f.validateDelay)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.validated = append(f.validated, id)
	f.validatedApps = append(f.validatedApps, app)
	if f.validatedFor == nil {
		f.validatedFor = map[int64]string{}
	}
	f.validatedFor[id] = app
	if f.validateErr != nil {
		return "", f.validateErr
	}
	if f.noGrant {
		return "[CRITICAL] check_set() error", nil
	}
	for n, wid := range f.wuIDs {
		if wid != id {
			continue
		}
		j := f.jobs[n]
		if _, err := os.Stat(filepath.Join(f.creditDir, n)); err != nil || j.Claimed {
			return "", nil // left as it was
		}
		j.Claimed = true
		if f.dieAfterClaim {
			f.jobs[n] = j
			return "", errors.New("signal: killed")
		}
		j.ValidateState = ValidateStateValid
		if b, _ := os.ReadFile(filepath.Join(f.creditDir, n)); strings.HasPrefix(string(b), "withheld") {
			j.ValidateState = ValidateStateInvalid
		}
		f.jobs[n] = j
	}
	return "", nil
}

func (f *fakeBOINC) Jobs(_ context.Context, names []string) (map[string]Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.storeErr != nil {
		return nil, f.storeErr
	}
	out := map[string]Job{}
	for _, n := range names {
		if j, ok := f.jobs[n]; ok {
			out[n] = j
		}
	}
	return out, nil
}

// AwaitingCredit pages by result id.
func (f *fakeBOINC) AwaitingCredit(_ context.Context, after int64, limit int) ([]Awaiting, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creditCalls++
	var names []string
	for n := range f.jobs {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { return f.wuIDs[names[i]] < f.wuIDs[names[j]] })
	var out []Awaiting
	for _, n := range names {
		// A result's id differs from its work unit's, as in BOINC: the validator takes the work unit's.
		if j := f.jobs[n]; f.wuIDs[n]+1000 > after && j.awaitingValidation() && len(out) < limit {
			out = append(out, Awaiting{ResultID: f.wuIDs[n] + 1000, WorkunitID: f.wuIDs[n], Name: n, App: j.App,
				ValidateState: j.ValidateState, Claimed: j.Claimed})
		}
	}
	return out, nil
}

// resultID is a pilot's result id: its work unit's plus 1000, as in BOINC they differ.
func (f *fakeBOINC) resultID(name string) int64 { return f.wuIDs[name] + 1000 }

// unreported: what pilot_grant_unreported takes: over with no reply (or the client detached) and not
// validated, or over with a client error and invalid, as BOINC's scheduler writes a failed result.
func unreported(j Job) bool {
	if !j.HasResult || j.ServerState != ServerStateOver {
		return false
	}
	switch j.Outcome {
	case OutcomeNoReply, OutcomeClientDetached:
		return j.ValidateState == ValidateStateInit
	case OutcomeClientError:
		return j.ValidateState == ValidateStateInvalid
	}
	return false
}

// Unreported pages by result id (the deadline window is the SQL's, mysql_test.go).
func (f *fakeBOINC) Unreported(_ context.Context, _ time.Time, after int64, limit int) ([]Unreported, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.storeErr != nil {
		return nil, f.storeErr
	}
	var names []string
	for n := range f.jobs {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { return f.wuIDs[names[i]] < f.wuIDs[names[j]] })
	var out []Unreported
	for _, n := range names {
		if j := f.jobs[n]; f.resultID(n) > after && unreported(j) && len(out) < limit {
			out = append(out, Unreported{ResultID: f.resultID(n), WorkunitID: f.wuIDs[n], Name: n, App: j.App,
				Host: j.Host, User: j.User, Claimed: j.Claimed, Failed: j.Outcome == OutcomeClientError})
		}
	}
	return out, nil
}

// GrantUnreported does what pilot_grant_unreported does to a result (by its id): claimed, granted
// and valid, once; anything else refused, unchanged.
func (f *fakeBOINC) GrantUnreported(_ context.Context, id, host int64, app string, credit float64) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grantRuns = append(f.grantRuns, id)
	for n := range f.jobs {
		if f.resultID(n) != id {
			continue
		}
		j := f.jobs[n]
		if f.grantHostMoved != 0 { // a late report from another host of the user, just before the run
			j.Host = f.grantHostMoved
			f.jobs[n] = j
		}
		if !unreported(j) || j.Claimed || j.App != app || j.Host != host || credit <= 0 || f.grantRefuse {
			return "[CRITICAL] refused: nothing granted", errors.New("exit status 1")
		}
		j.Claimed = true
		if f.grantDieAfterClaim {
			f.jobs[n] = j
			return "", errors.New("signal: killed")
		}
		j.ValidateState = ValidateStateValid
		f.jobs[n] = j
		if f.granted == nil {
			f.granted = map[string]float64{}
		}
		f.granted[n] += credit
		return "", nil
	}
	return "[CRITICAL] lookup failed", errors.New("exit status 1")
}

func (f *fakeBOINC) Stage(_ context.Context, name string, content []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stageErr != nil {
		return f.stageErr
	}
	f.staged[name] = content
	return nil
}

func (f *fakeBOINC) Unstage(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.staged, name)
	return nil
}

func (f *fakeBOINC) CreateWork(_ context.Context, name, cred string, t Tier, targetHost int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.targets == nil {
		f.targets = map[string]int64{}
	}
	f.targets[name] = targetHost
	if f.createWorkThenFail {
		f.works[name] = cred
		f.putJob(name, Job{App: t.App})
		return errors.New("create_work: signal: killed")
	}
	if f.createErr != nil {
		return f.createErr
	}
	if f.failApp != "" && t.App == f.failApp {
		return errors.New("create_work: no such app")
	}
	if _, ok := f.staged[cred]; !ok {
		return errors.New("create_work: input file not staged")
	}
	f.works[name] = cred
	f.models[name] = t.Model.URL
	if t.Draft != nil {
		if f.drafts == nil {
			f.drafts = map[string]string{}
		}
		f.drafts[name] = t.Draft.URL
	}
	f.putJob(name, Job{App: t.App}) // the transitioner has not made the result yet
	return nil
}

func (f *fakeBOINC) Cancel(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cancelErr != nil {
		return f.cancelErr
	}
	f.cancelled = append(f.cancelled, name)
	j := f.jobs[name]
	if f.sendOnCancel != 0 {
		j = Job{HasResult: true, ServerState: ServerStateInProgress, User: 1, Host: f.sendOnCancel}
	}
	j.ErrorMask |= WUErrorCancelled
	if j.HasResult && j.ServerState == ServerStateUnsent {
		j.ServerState, j.Outcome = ServerStateOver, OutcomeDidntNeed
	}
	f.jobs[name] = j
	return nil
}

func (f *fakeBOINC) CreateAccount(_ context.Context, email, passwdHash, userName string, consent bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rpcErr != nil {
		return "", f.rpcErr
	}
	f.creates = append(f.creates, passwdHash)
	if a, ok := f.byEmail[strings.ToLower(email)]; ok { // create_account.php's rule
		if a.passwdHash != passwdHash {
			return "", &RPCError{Num: errDBNotUnique, Msg: "Name or email address is not unique"}
		}
		return a.auth, nil
	}
	if f.requireConsent && !consent {
		return "", &RPCError{Num: errRequireConsent, Msg: "This project requires you to consent to its terms of use."}
	}
	f.nextID++
	a := &fakeAccount{id: f.nextID, email: email, passwdHash: passwdHash, name: userName, auth: md5Hex(fmt.Sprint("auth", f.nextID)),
		consent: consent}
	f.accounts[a.auth] = a
	f.byEmail[strings.ToLower(email)] = a
	return a.auth, nil
}

func (f *fakeBOINC) AccountInfo(_ context.Context, key string) (Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rpcErr != nil {
		return Account{}, f.rpcErr
	}
	a, ok := f.accounts[key]
	if !ok {
		return Account{}, &RPCError{Num: errDBNotFound, Msg: "Not found"}
	}
	return Account{ID: a.id, WeakAuth: fmt.Sprintf("%d_%s", a.id, md5Hex(a.auth+a.passwdHash))}, nil
}

func (f *fakeBOINC) LookupAccount(_ context.Context, email, passwdHash string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rpcErr != nil {
		return "", f.rpcErr
	}
	a, ok := f.byEmail[strings.ToLower(email)]
	if !ok {
		return "", &RPCError{Num: errDBNotFound, Msg: "Not found"}
	}
	if a.passwdHash != passwdHash {
		return "", &RPCError{Num: errBadPasswd, Msg: "Bad password"}
	}
	return a.auth, nil
}

// clock is a settable time.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// rig is a bridge on the fakes, with its log captured.
type rig struct {
	b     *Bridge
	gw    *fakeGW
	boinc *fakeBOINC
	clk   *clock
	logs  *bytes.Buffer
	cfg   Config
}

func testConfig(t *testing.T, gw string) Config {
	dir := t.TempDir()
	c := Config{Gateway: gw, Connector: "boinc", KeyFile: "/dev/null",
		ProjectDir: dir, Batch: 1, Model: RemoteFile{URL: "https://example.org/model.gguf", NBytes: 1000, MD5: strings.Repeat("a", 32)},
		WebURL: "http://apache/project/"}
	if err := c.check(); err != nil {
		t.Fatal(err)
	}
	return c
}

func newRig(t *testing.T, edit ...func(*Config)) *rig {
	clk := &clock{t: time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)}
	gw, url := newFakeGW(t, clk.now)
	cfg := testConfig(t, url)
	for _, e := range edit {
		e(&cfg)
	}
	fb := newFakeBOINC()
	fb.creditDir = cfg.CreditDir
	logs := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(&lockedWriter{w: logs}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	b, err := New(cfg, testKey, fb, fb, fb, log)
	if err != nil {
		t.Fatal(err)
	}
	b.Now = clk.now
	return &rig{b: b, gw: gw, boinc: fb, clk: clk, logs: logs, cfg: cfg}
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
