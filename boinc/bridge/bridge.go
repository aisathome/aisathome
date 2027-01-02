// Package bridge joins a BOINC project to an AIs@home gateway as one of its connectors
// (docs/gateway/connectors.md, "Connectors and pilots"). It runs beside the project's stock server and holds
// the only connector key. The gateway is the source of truth; the bridge mirrors it into BOINC
// and tells it what BOINC saw:
//
//   - demand: it asks how many pilots are wanted, creates each at the gateway, stages the pilot's
//     credential as a work-unit input file and makes a work unit with the pilot's name
//     (create_work); unsent work units the gateway no longer wants, and those too close to the
//     pilot's deadline, are cancelled (cancel_jobs) and reported; chat pilots (the gateway's chat
//     headroom) are each assigned to the BOINC host of an opted-in user that the gateway picked
//     (--target_host);
//   - binds and ends: once BOINC sends a work unit, it tells the gateway which BOINC user, host
//     and team run it; once BOINC has the result (or gave up on it), it reports the outcome, which
//     ends the pilot; a sent pilot that never connects (its host vanished, say) is cancelled and
//     reported after UnconnectedMinutes, rather than held until BOINC's deadline two days later;
//   - credit: once the gateway's credit for a finished pilot is final (it holds it for hours), it
//     writes it into a file and runs the project's validator on that work unit, which reads it
//     (BOINC grants it as the result's credit); a result its host never reported (it timed out, or
//     the client detached) or reported as failed (the task crashed or was aborted after it served)
//     gets the pilot's final credit through the pilot app's grant program instead, when the gateway
//     counted the pilot's work and the pilot ran for that host and user (creditUnreported);
//   - people's requests: "Run on BOINC" makes a BOINC user with create_account.php and answers
//     its id and weak (attach-only) key from am_get_info.php (an address that has a user already is
//     refused with the reason "email_taken"); a claim looks the user up by the account key the person
//     gave (am_get_info.php), or by the address and password hash they gave (lookup_account.php);
//     "Show my BOINC password" derives again the password it chose for a user made without one,
//     checks it with lookup_account.php and answers it, never logging it;
//   - ban notices: for each BOINC user of an account the gateway's operator banned with a rule, it
//     posts the user's address, which the gateway mails the rule and the appeal route once
//     (bannotice.go).
//
// It reads BOINC's database and never writes it; BOINC's own tools make and cancel work units, and
// the pilot app's validator and grant program grant credit.
// It never logs a credential, an account key, a weak key, an address or a password hash.
//
// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aisathome/aisathome/internal/atomicfile"
	"github.com/aisathome/aisathome/protocol"
)

const (
	// orphanAfter: a created pilot with no work unit this long after its creation was never made
	// in BOINC (the bridge stopped between the two steps, or create_work failed); it is ended.
	orphanAfter = 5 * time.Minute
	// requestRetry: a request whose BOINC call failed (not a BOINC refusal) is tried again then.
	requestRetry = 2 * time.Minute
	// creditPage and creditPages: results awaiting credit are read this many at a time, at most
	// this many pages per pass (100,000 results).
	creditPage  = 500
	creditPages = 200
	// validateRetry: the validator runs on the same work unit at most this often (its result still
	// waits on the next pass only if the run failed).
	validateRetry = 10 * time.Minute
	// unreportedWindow: a result its host never reported, or reported as failed, is looked at for a
	// grant until this long after its deadline (a bridge stopped for days still grants it).
	unreportedWindow = 14 * 24 * time.Hour
	// unreportedRecheck: such a result the gateway gave nothing to grant for (withheld, 0, another
	// host's pilot) is asked about again only this often.
	unreportedRecheck = 6 * time.Hour
	// overCapRecheck: a result whose final credit is above max_granted_credit is asked about again
	// after this long (the cap changes only with the config, at a restart, which asks at once).
	overCapRecheck = time.Hour
	// overCapLastDay: a never-reported or failed result above the cap is granted the cap this long
	// before it leaves unreportedWindow, rather than nothing at all.
	overCapLastDay = 24 * time.Hour
	// cleanupEvery: how often finished credit files are removed.
	cleanupEvery = time.Hour
	// creditFileKeep: a credit file whose work unit the bridge can no longer find is removed after
	// this long (the work unit was purged, or it belongs to another bridge's batch).
	creditFileKeep = 30 * 24 * time.Hour
)

// accountKeyRe: a BOINC account key (authenticator), 32 hex digits.
var accountKeyRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Bridge is one bridge: one gateway connector, one BOINC project, one batch.
type Bridge struct {
	cfg   Config
	gw    *Gateway
	store Store
	tools Tools
	rpc   RPC
	log   *slog.Logger
	// pwKeys derive the passwords of users made without one: the first makes new ones, and each is
	// tried when one is shown (the password secret, then the connector key it replaced).
	pwKeys [][]byte

	// Now is the bridge's clock (tests set it).
	Now func() time.Time

	lastDemand   time.Time
	lastCleanup  time.Time
	creditNext   map[string]time.Time // pilot → when to ask for its credit again
	recheckedOld map[string]bool      // pilot → its existing credit file was checked against the gateway's withheld
	validateNext map[string]time.Time // pilot → when to run the validator on it again
	overCapSeen  map[string]bool      // pilot → its final credit above max_granted_credit was logged (overCap)
	// validateBudget: validator runs in one credit pass start only within this much wall-clock time,
	// so that binds, reports and requests are not held up; the rest wait for the next pass.
	validateBudget time.Duration
	passStart      time.Time
	reqNext        map[string]time.Time // request → when to try it again
	banNext        map[string]time.Time // BOINC user → when to try its ban notice again (bannotice.go)
	lastHosts      time.Time            // the last host report (hosts.go)
	st             counters

	// reportedHost: a read of one failed (logged once; reportedhost.go).
	reportedHost struct{ readFailed bool }
}

// counters since the last status line.
type counters struct {
	created, cancelled, bound, reported, answered, credited, validated, stuck, errors int
	held                                                                              int // pilots the gateway ended at their bind: their BOINC host or user is held
	withheld                                                                          int // credit files that say "withheld" (the validator marks those results invalid)
	unreported                                                                        int // results never reported or failed on their host, granted their pilot's credit
	banNotices                                                                        int // ban notices handed to the gateway
	overCap                                                                           int // results whose final credit is above max_granted_credit: not granted, they wait (overCap)
	wanted                                                                            int
	open                                                                              map[string]int
}

// New returns a bridge. key is the connector key. The config is checked (and its defaults
// filled in) as LoadConfig does.
func New(cfg Config, key string, store Store, tools Tools, rpc RPC, log *slog.Logger) (*Bridge, error) {
	if err := cfg.check(); err != nil {
		return nil, err
	}
	if key == "" {
		return nil, errors.New("no connector key")
	}
	return &Bridge{cfg: cfg, gw: NewGateway(cfg.Gateway, cfg.Connector, key), store: store, tools: tools, rpc: rpc,
		log: log, pwKeys: [][]byte{[]byte(key)}, Now: time.Now, creditNext: map[string]time.Time{}, recheckedOld: map[string]bool{}, validateNext: map[string]time.Time{}, overCapSeen: map[string]bool{}, validateBudget: 2 * time.Minute,
		reqNext: map[string]time.Time{}, banNext: map[string]time.Time{}}, nil
}

// UsePasswordSecret derives the passwords of users made without one from secret from now on, not
// from the connector key, so that rotating the key leaves them as they are. Users made before keep
// theirs: showing one tries the connector key after the secret. Call it before Run.
func (b *Bridge) UsePasswordSecret(secret string) error {
	if len(secret) < 32 {
		return errors.New("password secret: at least 32 characters")
	}
	if secret == string(b.pwKeys[len(b.pwKeys)-1]) {
		return errors.New("password secret: the same as the connector key")
	}
	b.pwKeys = [][]byte{[]byte(secret), b.pwKeys[len(b.pwKeys)-1]}
	return nil
}

// Run steps every poll interval until ctx ends.
func (b *Bridge) Run(ctx context.Context) {
	t := time.NewTicker(b.cfg.poll())
	defer t.Stop()
	for {
		b.Step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Step does one round: requests, binds and ends every time; demand, credit and a status line
// every demand interval; the credit directory's cleanup every hour. A failed part is logged and
// tried again next time.
func (b *Bridge) Step(ctx context.Context) {
	now := b.Now()
	b.part(ctx, "requests", b.Requests)
	b.part(ctx, "sync", b.Sync)
	if now.Sub(b.lastDemand) >= b.cfg.demand() {
		b.lastDemand = now
		b.part(ctx, "demand", b.Demand)
		b.part(ctx, "credit", b.Credit)
		b.part(ctx, "ban notices", b.BanNotices)
		b.part(ctx, "hosts", b.Hosts)
		b.logStatus()
	}
	if now.Sub(b.lastCleanup) >= cleanupEvery {
		b.lastCleanup = now
		b.part(ctx, "cleanup", b.Cleanup)
	}
}

func (b *Bridge) part(ctx context.Context, name string, f func(context.Context) error) {
	if ctx.Err() != nil {
		return
	}
	if err := f(ctx); err != nil {
		b.st.errors++
		b.log.Error("bridge: "+name, "err", err)
	}
}

func (b *Bridge) logStatus() {
	b.log.Info("bridge status", "open", b.st.open, "wanted", b.st.wanted, "created", b.st.created,
		"cancelled", b.st.cancelled, "bound", b.st.bound, "reported", b.st.reported, "answered", b.st.answered,
		"credit_files", b.st.credited, "withheld", b.st.withheld, "held_hosts_binds", b.st.held, "validated", b.st.validated,
		"unreported_granted", b.st.unreported, "over_cap_waiting", b.st.overCap,
		"stuck", b.st.stuck, "ban_notices", b.st.banNotices, "errors", b.st.errors)
	b.st = counters{open: b.st.open}
}

// openPilots lists the connector's pilots that have not ended.
func (b *Bridge) openPilots(ctx context.Context) ([]Pilot, error) {
	var out []Pilot
	for _, st := range openStates {
		ps, err := b.gw.Pilots(ctx, st)
		if err != nil {
			return nil, err
		}
		out = append(out, ps...)
	}
	return out, nil
}

func pilotIDs(ps []Pilot) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		if protocol.ValidPilotID(p.ID) {
			out = append(out, p.ID)
		}
	}
	return out
}

// Sync tells the gateway who runs each sent work unit and which have ended, ends pilots that
// never got a work unit, and cancels sent ones that never connected (unconnected).
func (b *Bridge) Sync(ctx context.Context) error {
	open, err := b.openPilots(ctx)
	if err != nil {
		return err
	}
	jobs, err := b.store.Jobs(ctx, pilotIDs(open))
	if err != nil {
		return err
	}
	now := b.Now()
	counts := map[string]int{}
	var errs []error
	var bound []string
	for _, p := range open {
		counts[p.State]++
		j, ok := jobs[p.ID]
		if !ok {
			if p.State == protocol.PilotCreated && now.Sub(p.Created) < orphanAfter {
				continue // create_work may still be running
			}
			errs = append(errs, b.report(ctx, p.ID, protocol.OutcomeError, "no work unit in BOINC"))
			continue
		}
		if p.State == protocol.PilotCreated && j.sent() {
			team := ""
			if j.Team > 0 {
				team = strconv.FormatInt(j.Team, 10)
			}
			bp, err := b.gw.Bind(ctx, p.ID, strconv.FormatInt(j.User, 10), strconv.FormatInt(j.Host, 10), team)
			if err != nil {
				errs = append(errs, fmt.Errorf("bind %s: %w", p.ID, err))
				continue
			}
			b.st.bound++
			bound = append(bound, p.ID) // what BOINC says about the machine, for display only: after the pass
			if bp.State == protocol.PilotEnded {
				// The gateway holds this BOINC host (or user): it ended the pilot at the bind, so its
				// credential is refused and its credit withheld. The task runs on the host, cannot
				// connect and ends idle; its result is then validated as invalid (Credit). It is not
				// cancelled: a task the project aborts does not lower the host's quota in BOINC, and the
				// host would only ask for the next one sooner.
				b.st.held++
				b.log.Warn("pilot sent to a held host; the gateway ended it", "pilot", p.ID, "boinc_user", j.User,
					"boinc_host", j.Host, "why", bp.EndReason)
				continue
			}
			b.log.Info("pilot bound", "pilot", p.ID, "boinc_user", j.User, "boinc_host", j.Host)
		}
		if outcome, done := j.reported(); done {
			errs = append(errs, b.report(ctx, p.ID, outcome, ""))
			continue
		}
		if p.State == protocol.PilotBound && j.inProgress() && !j.Sent.IsZero() && now.Sub(j.Sent) >= b.cfg.unconnected(j) {
			errs = append(errs, b.cancelUnconnected(ctx, p.ID, j, now))
		}
	}
	b.st.open = counts
	b.reportHosts(ctx, bound)
	return errors.Join(errs...)
}

// cancelUnconnected ends a pilot that BOINC sent UnconnectedMinutes ago (FirstUnconnectedMinutes
// for a host that never ran the app, which downloads the model first) and that never connected
// to the gateway (a pilot that connected once is "connected" or "disconnected" there, never "bound"
// again). Its host has vanished, is off, or holds it behind other work: either way it serves
// nothing, and until BOINC's deadline (the work unit's delay bound, two days) it would hold one of
// the connector's pilots. BOINC's cancel_jobs cancels the work unit (if the host comes back, the
// scheduler tells its client to abort the task when the project has send_result_abort) and the
// report ends the pilot, which refuses its credential from then on; the next demand pass makes a
// new pilot for any host. The result stays
// in progress in BOINC until the host reports or the deadline passes; the bridge no longer looks
// at it then, the pilot being ended.
func (b *Bridge) cancelUnconnected(ctx context.Context, pid string, j Job, now time.Time) error {
	if err := b.tools.Cancel(ctx, pid); err != nil {
		return fmt.Errorf("cancel %s: %w", pid, err)
	}
	b.st.cancelled++
	b.log.Info("pilot never connected; cancelled", "pilot", pid, "boinc_host", j.Host,
		"sent", j.Sent.UTC().Format(time.RFC3339), "after", now.Sub(j.Sent).Round(time.Minute), "ran_before", j.RanBefore)
	return b.report(ctx, pid, protocol.OutcomeCancelled, "never connected")
}

func (b *Bridge) report(ctx context.Context, pid, outcome, why string) error {
	if err := b.gw.Reported(ctx, pid, outcome); err != nil {
		return fmt.Errorf("report %s: %w", pid, err)
	}
	b.st.reported++
	b.log.Info("pilot reported", "pilot", pid, "outcome", outcome, "why", why)
	return nil
}

// Demand cancels unsent work units the gateway no longer wants (and those whose pilot is too
// close to its deadline to be run), then creates the pilots it wants, each tier's in its own app.
func (b *Bridge) Demand(ctx context.Context) error {
	d, err := b.gw.Demand(ctx)
	if err != nil {
		return err
	}
	plan, perr := b.tierPlan(d)
	b.st.wanted = d.Wanted + d.Chat.Wanted
	created, err := b.gw.Pilots(ctx, protocol.PilotCreated) // newest first: the newest are cancelled first
	if err != nil {
		return err
	}
	jobs, err := b.store.Jobs(ctx, pilotIDs(created))
	if err != nil {
		return err
	}
	now := b.Now()
	runway := time.Duration(b.cfg.MinRunwayHours) * time.Hour
	errs := []error{perr}
	cancelled := map[string]int{} // by tier
	chatCancel := map[string]bool{}
	for _, id := range d.Chat.Cancel {
		chatCancel[id] = true
	}
	for _, p := range created {
		j, ok := jobs[p.ID]
		if !ok || !j.unsent() {
			continue
		}
		// The work unit's app says its tier, whatever the pilot's record says.
		t, _ := b.cfg.tierOfApp(j.App)
		short := p.Deadline.Sub(now) < runway
		switch {
		case short:
		case p.TargetHost != "": // a chat pilot: the gateway names those to cancel
			if !chatCancel[p.ID] {
				continue
			}
		case cancelled[t.Name] >= plan[t.Name].CancelUnsent:
			continue
		}
		if err := b.tools.Cancel(ctx, p.ID); err != nil {
			errs = append(errs, fmt.Errorf("cancel %s: %w", p.ID, err))
			continue
		}
		if p.TargetHost == "" {
			cancelled[t.Name]++
		}
		b.st.cancelled++
		// BOINC may have sent it between the look and cancel_jobs, which cancels the work unit
		// anyway. A host has it then: the pilot is not ended here; Sync binds it, and reports it when
		// the result is over (the client aborts it at its next scheduler request).
		if after, err := b.store.Jobs(ctx, []string{p.ID}); err != nil {
			errs = append(errs, fmt.Errorf("cancel %s: %w", p.ID, err))
			continue
		} else if j, ok := after[p.ID]; ok && j.sent() {
			b.log.Warn("pilot sent while its work unit was cancelled; not ended", "pilot", p.ID)
			continue
		}
		why := "not wanted"
		switch {
		case short:
			why = "too close to its deadline"
		case p.TargetHost != "":
			why = "chat pilot not wanted"
		}
		errs = append(errs, b.report(ctx, p.ID, protocol.OutcomeCancelled, why))
	}
	full := false
create:
	for _, t := range b.cfg.tiers() {
		for i := 0; i < plan[t.Name].Wanted; i++ {
			if err := b.createPilot(ctx, t, false); err != nil {
				if s := statusOf(err); s == http.StatusConflict || s == http.StatusTooManyRequests {
					b.log.Info("bridge: no more pilots now", "why", err)
					full = true
					break create // the connector is full: no tier gets more
				}
				errs = append(errs, err)
				break // this tier failed (its app, say); the next tier still gets its pilots
			}
		}
	}
	if d.Chat.Wanted > 0 && !full {
		errs = append(errs, b.createChatPilots(ctx, d.Chat))
	}
	return errors.Join(errs...)
}

// createChatPilots creates the chat pilots the demand asks for, in its chat tier's app, each for the
// BOINC host the gateway picked. Their tier must be one of the bridge's (with tiers in its config) or
// "" (without).
func (b *Bridge) createChatPilots(ctx context.Context, cd ChatDemand) error {
	var t Tier
	var ok bool
	if len(b.cfg.Tiers) == 0 {
		t, ok = b.cfg.tiers()[0], cd.Tier == ""
	} else {
		t, ok = b.tierByName(cd.Tier)
	}
	if !ok {
		return fmt.Errorf("demand: the gateway wants chat pilots of tier %q, which this bridge does not have", cd.Tier)
	}
	for i := 0; i < cd.Wanted; i++ {
		if err := b.createPilot(ctx, t, true); err != nil {
			if s := statusOf(err); s == http.StatusConflict || s == http.StatusTooManyRequests {
				b.log.Info("bridge: no more chat pilots now", "why", err)
				return nil
			}
			return err
		}
	}
	return nil
}

// tierPlan is what the demand asks of each of the bridge's tiers: pilots to create and unsent ones
// to cancel. Without tiers in the bridge's config, the totals go to its one tier. With them, the
// gateway's connector must have the same tiers: a demand without tiers creates and cancels nothing
// (but pilots too close to their deadline), and a tier the bridge does not have is an error, since
// its pilots would land in an app whose hosts may not hold its model.
func (b *Bridge) tierPlan(d Demand) (map[string]TierDemand, error) {
	if len(b.cfg.Tiers) == 0 {
		return map[string]TierDemand{"": {Wanted: d.Wanted, CancelUnsent: d.CancelUnsent, Target: d.Target}}, nil
	}
	plan := map[string]TierDemand{}
	if d.Tiers == nil {
		return plan, errors.New("demand: the gateway's connector has no pilot_tiers, but this bridge has tiers; " +
			"give the connector the same tiers")
	}
	var errs []error
	for name, td := range d.Tiers {
		if _, ok := b.tierByName(name); !ok {
			if td.Wanted > 0 || td.CancelUnsent > 0 {
				errs = append(errs, fmt.Errorf("demand: the gateway wants pilots of tier %q, which this bridge does not have", name))
			}
			continue
		}
		plan[name] = TierDemand{Wanted: max(td.Wanted, 0), CancelUnsent: max(td.CancelUnsent, 0), Target: td.Target}
	}
	return plan, errors.Join(errs...)
}

func (b *Bridge) tierByName(name string) (Tier, bool) {
	for _, t := range b.cfg.tiers() {
		if t.Name == name {
			return t, true
		}
	}
	return Tier{}, false
}

// createPilot creates one pilot of tier t (with chat, a chat pilot) and its work unit in the app of the
// tier the gateway gave it: t, or for a chat pilot its target host's larger tier. A pilot whose tier the
// bridge does not have, or whose work unit could not be made, is reported as an error, which ends it
// (the orphan sweep in Sync would, a few minutes later). A chat pilot's work unit is assigned to its target host (BOINC's
// host id), so that only that host gets it; one without a target that is a BOINC host id is ended
// before anything is staged. A chat pilot whose create_work failed after making the work unit is
// cancelled and ended: its assignment may be missing, and BOINC would then never send it.
func (b *Bridge) createPilot(ctx context.Context, t Tier, chat bool) error {
	p, cred, err := b.gw.CreatePilot(ctx, b.Now().Add(time.Duration(b.cfg.DeadlineHours)*time.Hour), t.Name, chat)
	if err != nil {
		return err
	}
	if len(b.cfg.Tiers) > 0 && p.Tier != "" && p.Tier != t.Name {
		// The work unit follows the gateway's record: its app decides which cards may get it.
		var ok bool
		if t, ok = b.tierByName(p.Tier); !ok {
			return errors.Join(fmt.Errorf("pilot %s: the gateway gave it tier %q, which this bridge does not have", p.ID, p.Tier),
				b.report(ctx, p.ID, protocol.OutcomeError, "unknown tier"))
		}
	}
	var target int64
	if chat {
		if target, err = strconv.ParseInt(p.TargetHost, 10, 64); err != nil || target <= 0 {
			return errors.Join(fmt.Errorf("chat pilot %s: target host %q is not a BOINC host id", p.ID, p.TargetHost),
				b.report(ctx, p.ID, protocol.OutcomeError, "no target host"))
		}
	}
	// The credential's file name is unguessable: input files are served by name.
	file := "pc-" + p.ID + "-" + randHex(16)
	if err := b.tools.Stage(ctx, file, []byte(cred+"\n")); err != nil {
		return errors.Join(fmt.Errorf("pilot %s: %w", p.ID, err), b.report(ctx, p.ID, protocol.OutcomeError, "credential not staged"))
	}
	if err := b.tools.CreateWork(ctx, p.ID, file, t, target); err != nil {
		// create_work may have inserted the work unit before it failed (a timeout, say). Only a work
		// unit that is not there lets go of the credential and the pilot; if the look fails, the
		// orphan sweep in Sync decides later.
		jobs, jerr := b.store.Jobs(ctx, []string{p.ID})
		if jerr != nil {
			return fmt.Errorf("pilot %s: %w (and the work unit could not be looked up: %v)", p.ID, err, jerr)
		}
		if _, made := jobs[p.ID]; made && chat {
			if cerr := b.tools.Cancel(ctx, p.ID); cerr != nil {
				return fmt.Errorf("chat pilot %s: %w (and its work unit could not be cancelled: %v)", p.ID, err, cerr)
			}
			b.st.cancelled++
			return errors.Join(fmt.Errorf("chat pilot %s: %w", p.ID, err), b.report(ctx, p.ID, protocol.OutcomeCancelled, "create_work failed"))
		}
		if _, made := jobs[p.ID]; made {
			b.log.Warn("create_work failed but the work unit exists; kept", "pilot", p.ID, "err", err)
			b.st.created++
			return nil
		}
		uerr := b.tools.Unstage(ctx, file)
		return errors.Join(fmt.Errorf("pilot %s: %w", p.ID, err), uerr, b.report(ctx, p.ID, protocol.OutcomeError, "no work unit made"))
	}
	b.st.created++
	if chat {
		b.log.Info("chat pilot created", "pilot", p.ID, "tier", t.Name, "app", t.App, "boinc_host", target, "deadline", p.Deadline)
		return nil
	}
	b.log.Info("pilot created", "pilot", p.ID, "tier", t.Name, "app", t.App, "deadline", p.Deadline)
	return nil
}

// Credit writes the final credit of every finished pilot whose result waits for validation, and
// with a validator configured runs it on that work unit right away (and again later, while the
// result still waits). Until the gateway's credit is final, nothing happens to the work unit.
func (b *Bridge) Credit(ctx context.Context) error {
	// Every page, not only the first: a backlog of results still in the gateway's hold must not keep
	// later ones, whose credit may be final, out of the pass.
	var rows []Awaiting
	var after int64
	for page := 0; page < creditPages; page++ {
		got, err := b.store.AwaitingCredit(ctx, after, creditPage)
		if err != nil {
			return err
		}
		rows = append(rows, got...)
		if len(got) > 0 {
			after = got[len(got)-1].ResultID
		}
		if len(got) < creditPage {
			break
		}
	}
	now := b.Now()
	b.passStart = time.Time{} // validateBudget counts from the pass's first validator run
	waiting := make(map[string]bool, len(rows))
	var errs []error
	for _, row := range rows {
		name := row.Name
		if !protocol.ValidPilotID(name) {
			continue
		}
		waiting[name] = true
		path := filepath.Join(b.cfg.CreditDir, name)
		if raw, err := os.ReadFile(path); err == nil {
			// Written on an earlier pass, and the result still waits: the validator has not run on it
			// yet (the bridge stopped in between) or failed. A number written by a bridge from before
			// "withheld" may be withheld credit: asked once per run, and rewritten if so.
			// The check waits as asking for credit does (creditNext) and only within the pass's budget, so
			// a gateway outage costs no more than it does for new files; the file is marked checked only
			// once it is known not to be withheld, or rewritten.
			if !strings.HasPrefix(string(raw), "withheld") && !b.recheckedOld[name] {
				if t, ok := b.creditNext[name]; ok && now.Before(t) {
					continue
				}
				if !b.passStart.IsZero() && time.Since(b.passStart) > b.validateBudget {
					continue // the next pass
				}
				c, err := b.gw.Credit(ctx, name)
				if err != nil {
					b.creditNext[name] = now.Add(creditRetry(err))
					errs = append(errs, fmt.Errorf("credit %s: %w", name, err))
					continue // not validated before the gateway says whether it is withheld
				}
				if c.Withheld != "" {
					if err := writeCredit(b.cfg.CreditDir, name, withheldLine(c.Withheld)); err != nil {
						errs = append(errs, err)
						continue
					}
					b.st.withheld++
					b.log.Warn("an earlier credit file of withheld credit rewritten as withheld", "pilot", name, "why", c.Withheld)
				}
				b.recheckedOld[name] = true
				delete(b.creditNext, name)
				if c.Withheld != "" {
					raw = []byte("withheld")
				}
			}
			if !row.Claimed && row.ValidateState != ValidateStateInconclusive && b.cfg.Validator != "" {
				if v, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64); err == nil && b.overCap(name, v) {
					continue
				}
			}
			errs = append(errs, b.validate(ctx, row, now))
			continue
		}
		if t, ok := b.creditNext[name]; ok && now.Before(t) {
			if b.overCapSeen[name] {
				b.st.overCap++ // still waiting
			}
			continue
		}
		c, err := b.gw.Credit(ctx, name)
		if err != nil {
			b.creditNext[name] = now.Add(creditRetry(err))
			errs = append(errs, fmt.Errorf("credit %s: %w", name, err))
			continue
		}
		if !c.Final {
			next := now.Add(time.Minute) // not ended yet: Sync reports it
			if c.FinalAt != nil && c.FinalAt.After(now) {
				next = c.FinalAt.Add(30 * time.Second)
			}
			b.creditNext[name] = next
			continue
		}
		v := 0.0
		if c.Credit != nil {
			v = *c.Credit
		}
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			errs = append(errs, fmt.Errorf("credit %s: the gateway said %v", name, v))
			b.creditNext[name] = now.Add(time.Hour)
			continue
		}
		if b.cfg.ZeroCredit {
			v = 0
		}
		if c.Withheld == "" && b.cfg.Validator != "" && b.overCap(name, v) {
			b.creditNext[name] = now.Add(overCapRecheck) // no file: the validator leaves the result as it is
			continue
		}
		// Withheld credit is written as "withheld" and the reason, also with zero_credit: the
		// validator marks the result invalid, so BOINC counts it against the host.
		content := strconv.FormatFloat(v, 'f', -1, 64)
		if c.Withheld != "" {
			content = withheldLine(c.Withheld)
		}
		if err := writeCredit(b.cfg.CreditDir, name, content); err != nil {
			errs = append(errs, err)
			continue
		}
		delete(b.creditNext, name)
		b.recheckedOld[name] = true // written from the gateway's answer just now
		b.st.credited++
		if c.Withheld != "" {
			b.st.withheld++
			b.log.Warn("pilot credit withheld; written for the validator to mark the result invalid", "pilot", name, "why", c.Withheld)
		} else {
			b.log.Info("pilot credit written", "pilot", name, "credit", v)
		}
		errs = append(errs, b.validate(ctx, row, now))
	}
	if b.cfg.GrantUnreported != "" {
		errs = append(errs, b.creditUnreported(ctx, now, waiting))
	}
	for name := range b.creditNext {
		if !waiting[name] {
			delete(b.creditNext, name)
		}
	}
	for name := range b.validateNext {
		if !waiting[name] {
			delete(b.validateNext, name)
		}
	}
	for name := range b.recheckedOld {
		if !waiting[name] {
			delete(b.recheckedOld, name)
		}
	}
	for name := range b.overCapSeen {
		if !waiting[name] {
			delete(b.overCapSeen, name)
		}
	}
	return errors.Join(errs...)
}

// creditUnreported grants the final credit of pilots whose result did not come back as a success:
// BOINC timed it out (the computer went away before its client reported: it died, or was rebooted
// into another system), saw the client detach, or got it reported as failed (the task crashed, or
// was aborted, after the pilot served). BOINC's validator never looks at such a result, so the
// pilot app's grant program (boinc/validator, pilot_grant_unreported) grants it through BOINC's own
// credit code (the host's, user's and team's totals and averages, which the statistics export
// carries), once, and marks the result valid. Only when the gateway's credit is final, more than 0
// and not withheld, and its pilot was bound to the result's host and user; a withheld, zero or
// unknown credit grants nothing. Results whose deadline passed more than unreportedWindow ago are not
// looked at. Each pilot's names share creditNext and validateNext with Credit's (a pilot has one
// result), and waiting gets them, so Credit keeps their entries.
func (b *Bridge) creditUnreported(ctx context.Context, now time.Time, waiting map[string]bool) error {
	var rows []Unreported
	var after int64
	since := now.Add(-unreportedWindow)
	for page := 0; page < creditPages; page++ {
		got, err := b.store.Unreported(ctx, since, after, creditPage)
		if err != nil {
			return err
		}
		rows = append(rows, got...)
		if len(got) > 0 {
			after = got[len(got)-1].ResultID
		}
		if len(got) < creditPage {
			break
		}
	}
	var errs []error
	for _, row := range rows {
		if !protocol.ValidPilotID(row.Name) {
			continue
		}
		waiting[row.Name] = true
		errs = append(errs, b.grantUnreported(ctx, row, now))
	}
	return errors.Join(errs...)
}

// grantUnreported asks the gateway for one never-reported or failed result's pilot and, when it has
// credit to grant, runs the grant program on it, at most every validateRetry and within the pass's
// validateBudget. Never on a claimed result: the program claims a result before it grants, so a
// claimed one that is not valid was interrupted, and running again could grant twice. Whether a run
// granted is read from the database, not from its exit status.
func (b *Bridge) grantUnreported(ctx context.Context, row Unreported, now time.Time) error {
	name := row.Name
	if t, ok := b.validateNext[name]; ok && now.Before(t) {
		return nil
	}
	if row.Claimed {
		b.validateNext[name] = now.Add(validateRetry)
		b.st.stuck++
		return fmt.Errorf("grant %s: an earlier grant claimed it and did not finish; not run again (it could grant "+
			"twice): check by hand whether that run reached the user, team and host totals", name)
	}
	if t, ok := b.creditNext[name]; ok && now.Before(t) {
		if b.overCapSeen[name] {
			b.st.overCap++ // still waiting
		}
		return nil
	}
	if !b.passStart.IsZero() && time.Since(b.passStart) > b.validateBudget {
		return nil // the next pass
	}
	c, err := b.gw.Credit(ctx, name)
	if err != nil {
		b.creditNext[name] = now.Add(creditRetry(err))
		return fmt.Errorf("credit %s: %w", name, err)
	}
	if !c.Final {
		next := now.Add(time.Minute) // not ended yet: Sync reports it
		if c.FinalAt != nil && c.FinalAt.After(now) {
			next = c.FinalAt.Add(30 * time.Second)
		}
		b.creditNext[name] = next
		return nil
	}
	v := 0.0
	if c.Credit != nil {
		v = *c.Credit
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		b.creditNext[name] = now.Add(time.Hour)
		return fmt.Errorf("credit %s: the gateway said %v", name, v)
	}
	if b.cfg.ZeroCredit {
		v = 0
	}
	if c.Withheld != "" || v == 0 {
		b.creditNext[name] = now.Add(unreportedRecheck)
		b.log.Info(row.what()+"; nothing to grant", "pilot", name, "credit", v, "withheld", c.Withheld)
		return nil
	}
	p, err := b.gw.Pilot(ctx, name)
	if err != nil {
		b.creditNext[name] = now.Add(creditRetry(err))
		return fmt.Errorf("pilot %s: %w", name, err)
	}
	host, user := strconv.FormatInt(row.Host, 10), strconv.FormatInt(row.User, 10)
	if p.Bound == nil || row.Host <= 0 || row.User <= 0 || p.Host != host || p.User != user {
		b.creditNext[name] = now.Add(unreportedRecheck)
		b.log.Warn(row.what()+", and its pilot was not bound to the result's BOINC host and user; nothing granted",
			"pilot", name, "boinc_host", row.Host, "boinc_user", row.User, "pilot_host", p.Host, "pilot_user", p.User)
		return nil
	}
	if b.overCap(name, v) {
		// The result leaves the bridge's window unreportedWindow after its deadline, and with it any
		// grant: on its last day it is granted the cap rather than nothing.
		if row.Deadline.IsZero() || now.Before(row.Deadline.Add(unreportedWindow-overCapLastDay)) {
			b.creditNext[name] = now.Add(overCapRecheck)
			return nil
		}
		b.st.overCap--
		b.log.Error(row.what()+"; its last day in the bridge's window: granted only max_granted_credit, the rest is lost",
			"pilot", name, "credit", v, "max_granted_credit", b.cfg.MaxGrantedCredit)
	}
	b.validateNext[name] = now.Add(validateRetry)
	if b.passStart.IsZero() {
		b.passStart = time.Now()
	}
	app := row.App
	if app == "" {
		app = b.cfg.tiers()[0].App
	}
	out, err := b.tools.GrantUnreported(ctx, row.ResultID, row.Host, app, v)
	jobs, jerr := b.store.Jobs(ctx, []string{name})
	if jerr != nil {
		return errors.Join(fmt.Errorf("grant %s: %w", name, jerr), err)
	}
	j, ok := jobs[name]
	switch {
	case ok && j.Claimed && j.ValidateState == ValidateStateValid:
		if err != nil {
			b.log.Warn("the grant program ended with an error, but the result is granted", "pilot", name, "err", err)
		}
		delete(b.creditNext, name)
		b.st.unreported++
		b.log.Info(row.what()+"; its pilot's credit granted", "pilot", name, "credit", v,
			"boinc_host", row.Host, "boinc_user", row.User)
		return nil
	case ok && j.Claimed:
		b.st.stuck++
		return fmt.Errorf("grant %s: the grant program claimed it but did not finish; it is not run again (it could "+
			"grant twice): check the totals by hand: %s", name, out)
	}
	why := "the grant program left it as it was"
	if err != nil {
		why += " (" + err.Error() + ")"
	}
	return fmt.Errorf("grant %s: %s: %s", name, why, out)
}

// overCap says whether a pilot's final credit v is above max_granted_credit. The validator and the
// grant program would grant only the cap and mark the result valid, and BOINC never looks at a valid
// result again, so the rest would be lost for good (the gateway's own per-pilot cap can be the
// higher one for a while). Such a result is left as it is, counted in the status line and asked
// about again every overCapRecheck, so it is granted in full once the cap is raised. Logged once per
// result (pilot, credit, cap), not every pass.
func (b *Bridge) overCap(name string, v float64) bool {
	limit := b.cfg.MaxGrantedCredit
	if limit <= 0 || !(v > limit) {
		if b.overCapSeen[name] {
			delete(b.overCapSeen, name)
			b.log.Info("pilot credit now within max_granted_credit; granting it", "pilot", name, "credit", v,
				"max_granted_credit", limit)
		}
		return false
	}
	b.st.overCap++
	if !b.overCapSeen[name] {
		b.overCapSeen[name] = true
		b.log.Error("pilot credit above max_granted_credit: not granted, the result waits until the cap is raised",
			"pilot", name, "credit", v, "max_granted_credit", limit)
	}
	return true
}

// creditRetry is how long to wait before asking the gateway for a pilot's credit again after err: an
// hour when it does not know the pilot (404), which another five minutes will not change; five
// minutes for anything else (an outage, a timeout).
func creditRetry(err error) time.Duration {
	if statusOf(err) == http.StatusNotFound {
		return time.Hour
	}
	return 5 * time.Minute
}

// validate runs the validator on a work unit whose credit file is written, at most every
// validateRetry for the same one and within the pass's validateBudget, and judges the run by the
// database, not by the validator's exit status (it ends with 0 also when it granted nothing).
//
// Never twice for a claimed result: the validator claims a result before it grants (result.opaque,
// boinc/validator), and the framework writes the totals, the result and the work unit in separate
// statements. A claimed result that still waits was interrupted in between; running again could
// grant twice, so it is left to a person, as is a result another validator left inconclusive
// (BOINC does not ask again for those).
func (b *Bridge) validate(ctx context.Context, row Awaiting, now time.Time) error {
	if b.cfg.Validator == "" {
		return nil
	}
	if t, ok := b.validateNext[row.Name]; ok && now.Before(t) {
		return nil
	}
	b.validateNext[row.Name] = now.Add(validateRetry)
	switch {
	case row.Claimed:
		b.st.stuck++
		return fmt.Errorf("validate %s: an earlier validator run claimed it and did not finish; not run again (it could "+
			"grant twice): check by hand whether that run reached the user, team and host totals", row.Name)
	case row.ValidateState == ValidateStateInconclusive:
		b.st.stuck++
		return fmt.Errorf("validate %s: left inconclusive by another validator pass, which BOINC never asks again for; "+
			"set the work unit's need_validate to 1 by hand", row.Name)
	}
	if b.passStart.IsZero() {
		b.passStart = time.Now()
	} else if time.Since(b.passStart) > b.validateBudget {
		delete(b.validateNext, row.Name) // the next pass, first thing
		return nil
	}
	app := row.App
	if app == "" {
		app = b.cfg.tiers()[0].App
	}
	out, err := b.tools.Validate(ctx, row.WorkunitID, app)
	jobs, jerr := b.store.Jobs(ctx, []string{row.Name})
	if jerr != nil {
		return errors.Join(fmt.Errorf("validate %s: %w", row.Name, jerr), err)
	}
	j, ok := jobs[row.Name]
	if ok && j.awaitingValidation() {
		why := "the validator left it waiting"
		if j.Claimed {
			b.st.stuck++
			why = "the validator claimed it but did not finish; it is not run again (it could grant twice): check the totals by hand"
		}
		if err != nil {
			why += " (" + err.Error() + ")"
		}
		return fmt.Errorf("validate %s: %s: %s", row.Name, why, out)
	}
	if err != nil {
		b.log.Warn("the validator ended with an error, but the result is no longer waiting", "pilot", row.Name, "err", err)
	}
	b.st.validated++
	return nil
}

// withheldLine is a credit file's content for withheld credit: "withheld" and the gateway's reason,
// kept to printable ASCII and withheldReasonMax bytes, the validator's format (boinc/validator).
func withheldLine(reason string) string {
	var sb strings.Builder
	for _, r := range reason {
		if sb.Len() >= withheldReasonMax {
			break
		}
		if r >= 0x20 && r <= 0x7e {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('?')
		}
	}
	if s := strings.TrimSpace(sb.String()); s != "" {
		return "withheld " + s
	}
	return "withheld"
}

// withheldReasonMax bounds the reason in a credit file (the validator reads at most 255 bytes).
const withheldReasonMax = 120

// writeCredit writes a credit file whole (internal/atomicfile: a temporary file ".<name>.*.tmp",
// flushed and renamed), so the validator never reads half of one: content and a newline.
func writeCredit(dir, name, content string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := atomicfile.Write(filepath.Join(dir, name), []byte(content+"\n"), 0o644); err != nil {
		return fmt.Errorf("credit file %s: %w", name, err)
	}
	return nil
}

// Cleanup removes credit files the validator is done with: their result is validated (or will
// never be). A file whose work unit the bridge cannot find is kept for creditFileKeep: it may be
// another bridge's, in the same directory.
func (b *Bridge) Cleanup(ctx context.Context) error {
	ents, err := os.ReadDir(b.cfg.CreditDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	now := b.Now()
	var names []string
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, ".") && strings.HasSuffix(n, ".tmp") {
			if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > time.Hour {
				os.Remove(filepath.Join(b.cfg.CreditDir, n))
			}
			continue
		}
		if protocol.ValidPilotID(n) {
			names = append(names, n)
		}
	}
	jobs, err := b.store.Jobs(ctx, names)
	if err != nil {
		return err
	}
	for _, n := range names {
		path := filepath.Join(b.cfg.CreditDir, n)
		j, ok := jobs[n]
		// Done: validated (valid, invalid, too late), or over without success. Not while it waits
		// (also inconclusive): the validator reads the file then.
		done := ok && j.HasResult && j.ServerState == ServerStateOver && !j.awaitingValidation()
		if !ok {
			if info, err := os.Stat(path); err == nil && now.Sub(info.ModTime()) > creditFileKeep {
				done = true
			}
		}
		if done {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// Requests carries out people's pending requests with the project's stock RPCs and answers them.
func (b *Bridge) Requests(ctx context.Context) error {
	qs, err := b.gw.Requests(ctx)
	if err != nil {
		return err
	}
	now := b.Now()
	listed := make(map[string]bool, len(qs))
	var errs []error
	for _, q := range qs {
		listed[q.ID] = true
		if t, ok := b.reqNext[q.ID]; ok && now.Before(t) {
			continue
		}
		ans, err := b.carryOut(ctx, q)
		if err != nil { // the call failed, BOINC did not refuse: try again later
			b.reqNext[q.ID] = now.Add(requestRetry)
			errs = append(errs, fmt.Errorf("request %s (%s): %w", q.ID, q.Kind, err))
			continue
		}
		if err := b.gw.Answer(ctx, q.ID, ans); err != nil {
			b.reqNext[q.ID] = now.Add(requestRetry)
			errs = append(errs, fmt.Errorf("answer %s: %w", q.ID, err))
			continue
		}
		delete(b.reqNext, q.ID)
		b.st.answered++
		b.log.Info("request answered", "request", q.ID, "kind", q.Kind, "ok", ans.OK, "boinc_user", ans.User, "error", ans.Error)
	}
	for id := range b.reqNext {
		if !listed[id] {
			delete(b.reqNext, id)
		}
	}
	return errors.Join(errs...)
}

func refuse(msg string) (Answer, error) { return Answer{OK: false, Error: msg}, nil }

// carryOut does one request. An error means try again later; a refusal is an Answer.
func (b *Bridge) carryOut(ctx context.Context, q Request) (Answer, error) {
	switch q.Kind {
	case protocol.RequestCreateLink:
		if q.Email == "" || q.UserName == "" {
			return refuse("the request has no address or name")
		}
		ph := q.PasswdHash
		if ph == "" {
			// No password chosen: one the person never sees, derived from the request, so that
			// carrying the request out again (after a crash before the answer) finds the same user.
			ph = md5Hex(b.password(q.ID) + strings.ToLower(q.Email))
		}
		if !md5Re.MatchString(ph) {
			return refuse("the password hash is not in BOINC's form")
		}
		auth, err := b.rpc.CreateAccount(ctx, q.Email, ph, q.UserName, q.Consent)
		if err != nil {
			return createRefusal(err)
		}
		a, err := b.rpc.AccountInfo(ctx, auth)
		if err != nil {
			return Answer{}, err // the user exists now; the next try finds it again
		}
		return Answer{OK: true, User: strconv.FormatInt(a.ID, 10), Key: a.WeakAuth}, nil
	case protocol.RequestClaim:
		if q.AccountKey == "" && q.Email != "" {
			return b.claimByPassword(ctx, q)
		}
		if !accountKeyRe.MatchString(q.AccountKey) {
			return refuse("that is not a BOINC account key (32 hex digits from the Account keys page)")
		}
		a, err := b.rpc.AccountInfo(ctx, q.AccountKey)
		var re *RPCError
		if errors.As(err, &re) && re.Num == errDBNotFound {
			return refuse("no BOINC account of this project has that account key")
		}
		if err != nil {
			return Answer{}, err
		}
		return Answer{OK: true, User: strconv.FormatInt(a.ID, 10), Key: a.WeakAuth}, nil
	case protocol.RequestShowPassword:
		return b.showPassword(ctx, q)
	case protocol.RequestSetEmail:
		return refuse("this project cannot change a BOINC address from here; change it on the BOINC site")
	default:
		return refuse("the bridge does not know this kind of request")
	}
}

// claimByPassword finds the user a claim names by its address and password hash (lookup_account.php) and
// answers its id and weak key. Which of the two was wrong is not said.
func (b *Bridge) claimByPassword(ctx context.Context, q Request) (Answer, error) {
	if !md5Re.MatchString(q.PasswdHash) {
		return refuse("the password hash is not in BOINC's form")
	}
	auth, err := b.rpc.LookupAccount(ctx, q.Email, q.PasswdHash)
	var re *RPCError
	if errors.As(err, &re) && (re.Num == errBadPasswd || re.Num == errDBNotFound) {
		return refuse("that email and password do not open an account of this BOINC project")
	}
	if err != nil {
		return Answer{}, err
	}
	a, err := b.rpc.AccountInfo(ctx, auth)
	if err != nil {
		return Answer{}, err
	}
	return Answer{OK: true, User: strconv.FormatInt(a.ID, 10), Key: a.WeakAuth}, nil
}

// passwordGone is the answer when the derived password no longer opens the user: the person changed it.
const passwordGone = "not available: the password was changed on the BOINC site"

// showPassword answers the password the bridge chose for a user made without one (create_link): derived
// again from the request that made it, and given out only if BOINC still takes it for that address and
// that user. The password is in the answer only, never in a log or an error.
func (b *Bridge) showPassword(ctx context.Context, q Request) (Answer, error) {
	if q.Email == "" || q.User == "" || !protocol.ValidRequestID(q.CreateRequest) {
		return refuse("the request has no address, user or creation request")
	}
	// The password a user was made with is the first of these, unless the password secret came
	// after it: BOINC tells which is still the user's.
	for _, key := range b.pwKeys {
		pw := derivePassword(key, q.CreateRequest)
		auth, err := b.rpc.LookupAccount(ctx, q.Email, md5Hex(pw+strings.ToLower(q.Email)))
		var re *RPCError
		if errors.As(err, &re) && (re.Num == errBadPasswd || re.Num == errDBNotFound) {
			continue
		}
		if err != nil {
			return Answer{}, err
		}
		a, err := b.rpc.AccountInfo(ctx, auth)
		if err != nil {
			return Answer{}, err
		}
		if strconv.FormatInt(a.ID, 10) != q.User {
			return refuse(passwordGone) // the address has another user now
		}
		return Answer{OK: true, Password: pw}, nil
	}
	return refuse(passwordGone)
}

// createRefusal turns create_account.php's error into the person's answer, or into an error to try
// again for what is not the person's (the database, the project's settings).
func createRefusal(err error) (Answer, error) {
	var re *RPCError
	if !errors.As(err, &re) {
		return Answer{}, err
	}
	switch re.Num {
	case errDBNotUnique, errNonuniqueEmail:
		return Answer{OK: false, Reason: protocol.ReasonEmailTaken,
			// BOINC also says so for an address a deleted user had until recently; the claim then finds none.
			Error: "our BOINC project already has (or recently had) an account with this email; if it is yours, link it with its password"}, nil
	case errBadEmailAddr:
		return refuse("BOINC refused the address")
	case errBadUserName:
		return refuse("BOINC refused the display name")
	case errRequireConsent:
		return refuse("the BOINC project asks new accounts to accept its terms of use, and this request did not carry that consent: ask again, accepting the terms on the form")
	case errDBCantConnect, errProjectDown, -1:
		// -1: the project closed account creation or refused the invitation code: a setting to fix,
		// so the request waits (it fails by itself after a day).
		return Answer{}, err
	default:
		return refuse(fmt.Sprintf("BOINC refused to make the account (error %d)", re.Num))
	}
}

// password is the password of a user made without one: never stored, shown only on the person's
// request, and the same for the same request.
func (b *Bridge) password(rid string) string { return derivePassword(b.pwKeys[0], rid) }

func derivePassword(key []byte, rid string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("aisathome-bridge password\x00" + rid))
	return hex.EncodeToString(m.Sum(nil))[:32]
}

func md5Hex(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return hex.EncodeToString(b)
}

// Check checks what the bridge needs before it runs: the connector key opens the gateway's demand,
// BOINC's tools are there, and the credit directory is writable.
func (b *Bridge) Check(ctx context.Context) error {
	d, err := b.gw.Demand(ctx)
	if err != nil {
		return fmt.Errorf("gateway: %w", err)
	}
	// With tiers, the gateway's connector must have exactly the bridge's.
	if len(b.cfg.Tiers) > 0 {
		if d.Tiers == nil {
			return errors.New("gateway: the connector has no pilot_tiers, but this bridge has tiers")
		}
		for _, t := range b.cfg.Tiers {
			if _, ok := d.Tiers[t.Name]; !ok {
				return fmt.Errorf("gateway: the connector has no tier %q", t.Name)
			}
		}
		for name := range d.Tiers {
			if _, ok := b.tierByName(name); !ok {
				return fmt.Errorf("gateway: the connector's tier %q is not in this bridge's tiers", name)
			}
		}
	}
	// Assigned work (target_host, and the chat pilots while the connector lets pilots serve chat) is
	// never sent without enable_assignment: the work units would wait unsent until their runway.
	if b.cfg.TargetHost > 0 || d.Chat.Enabled {
		if on, err := assignmentEnabled(b.cfg.ProjectDir); err != nil {
			return fmt.Errorf("project_dir: %w", err)
		} else if !on {
			return errors.New("config.xml: enable_assignment is off; the chat pilots and target_host need it")
		}
	}
	progs := []string{"bin/create_work", "bin/cancel_jobs", "bin/dir_hier_path"}
	if b.cfg.Validator != "" {
		progs = append(progs, b.cfg.Validator)
	}
	if b.cfg.GrantUnreported != "" {
		progs = append(progs, b.cfg.GrantUnreported)
	}
	for _, p := range progs {
		if info, err := os.Stat(filepath.Join(b.cfg.ProjectDir, p)); err != nil || info.Mode()&0o111 == 0 {
			return fmt.Errorf("project_dir: no program %s", p)
		}
	}
	if err := os.MkdirAll(b.cfg.CreditDir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(b.cfg.CreditDir, ".check-*.tmp")
	if err != nil {
		return fmt.Errorf("credit_dir: %w", err)
	}
	f.Close()
	return os.Remove(f.Name())
}
