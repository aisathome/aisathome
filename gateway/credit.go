// Credit: recognition for the GPU time a node gives, in BOINC's
// unit. Since 2026-10-11, credit follows GPU time, anchored to BOINC's
// cobblestone for decode. An output token is 0.125 credit (about 2 × 27e9 FLOPs at 4.32e11
// FLOPs per credit), a new prompt token a tenth of that (prefill is
// that much faster per token) and a cached prompt token a hundredth. Nothing is paid for it.
//
// Tokens are counted by the gateway (internal/count, internal/tokenizer) and cache hits decided by it
// (prefixcache.go). No credit if no value is delivered: a cancelled
// answer earns only for the output that reached the client, and nothing if none did. No credit
// for answers to the node's own account (self_served), for failed or blocked answers. Volunteers' credit is kept per account and per node; nodes from
// config tokens (the maintainer's) earn for their operator name, kept apart from accounts.
// The ledger lives in the state dir (credit.json) like the budgets.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Credit per token.
const (
	CreditPerOutputToken = 0.125
	CreditPerPromptToken = 0.0125
	CreditPerCachedToken = 0.00125
)

// creditHalfLife is BOINC's CREDIT_HALF_LIFE: recent average credit halves in a week.
const creditHalfLife = 7 * 86400.0

// creditTokens is what credit is computed from, as the gateway counted it.
type creditTokens struct {
	Prompt     int `json:"prompt"`     // all prompt tokens, cached included
	Cached     int `json:"cached"`     // of which the same node had just served (gateway's decision)
	Completion int `json:"completion"` // generated
}

func (t creditTokens) credit() float64 {
	cached := min(max(t.Cached, 0), max(t.Prompt, 0))
	return float64(max(t.Prompt, 0)-cached)*CreditPerPromptToken + float64(cached)*CreditPerCachedToken +
		float64(max(t.Completion, 0))*CreditPerOutputToken
}

// updateAverage is BOINC's update_average (lib/util.cpp) with times in Unix seconds. avg is
// credit per day as of avgTime. On the first grant BOINC divides by the time the work took;
// callers pass a start no later than a day before now (see grant).
func updateAverage(now, workStart, work, halfLife float64, avg, avgTime *float64) {
	if *avgTime != 0 {
		diff := max(now-*avgTime, 0)
		diffDays := diff / 86400
		weight := math.Exp(-diff * math.Ln2 / halfLife)
		*avg *= weight
		if 1-weight > 1e-6 {
			*avg += (1 - weight) * (work / diffDays)
		} else {
			*avg += math.Ln2 * work * 86400 / halfLife
		}
	} else if work != 0 {
		dd := (now - workStart) / 86400
		*avg = work / dd
	}
	*avgTime = now
}

// decayAverage is what readers apply to an average from avgTime (BOINC's decay_average).
func decayAverage(avg, avgTime float64, now time.Time) float64 {
	if avgTime == 0 {
		return 0
	}
	diff := max(float64(now.UnixNano())/1e9-avgTime, 0)
	return avg * math.Exp(-diff*math.Ln2/creditHalfLife)
}

// creditEntry is the credit of one account, operator or node.
type creditEntry struct {
	ID      int64     `json:"id"` // BOINC-style numeric id (user or host), assigned on first credit
	Total   float64   `json:"total"`
	Day     string    `json:"day"`    // UTC day of Today
	Today   float64   `json:"today"`  // credit on Day
	Avg     float64   `json:"expavg"` // BOINC's expavg_credit, as of AvgTime
	AvgTime float64   `json:"expavg_time"`
	First   time.Time `json:"first"`
	Last    time.Time `json:"last"`

	// Nodes only: whose node it is.
	Account  string `json:"account,omitempty"`  // a volunteer's account id
	Operator string `json:"operator,omitempty"` // or a config token's operator
}

// TodayAt is the credit earned on now's UTC day.
func (e *creditEntry) TodayAt(now time.Time) float64 {
	if e == nil || e.Day != utcDay(now) {
		return 0
	}
	return e.Today
}

func (e *creditEntry) total() float64 {
	if e == nil {
		return 0
	}
	return e.Total
}

// RAC is the recent average credit per day, decayed to now.
func (e *creditEntry) RAC(now time.Time) float64 {
	if e == nil {
		return 0
	}
	return decayAverage(e.Avg, e.AvgTime, now)
}

// add grants c at now, counted in the credit of at's UTC day (at: now, or for a pilot the moment its
// credit became final, which may be just before midnight while the grant is just after). If the
// entry's day has already moved past it (another grant after midnight), it counts in now's day: the
// entry keeps one day only, and credit is never left out of every day.
func (e *creditEntry) add(c float64, since, at, now time.Time) {
	if at.IsZero() || at.After(now) {
		at = now
	}
	day := utcDay(at)
	if e.Day > day {
		day = utcDay(now)
	}
	switch {
	case e.Day < day:
		e.Day, e.Today = day, 0
		e.Today += c
	case e.Day == day:
		e.Today += c
	} // a grant stamped before the entry's day (two writers across midnight) counts in the total only
	e.Total += c
	if e.First.IsZero() {
		e.First = now.UTC()
	}
	e.Last = now.UTC()
	// The first grant sets the average to credit per day since the account or node was
	// created, and never over less than a day: BOINC divides by the job's duration, which
	// for a ten-second answer would show a busy node's rate for a week.
	start := now.Add(-24 * time.Hour)
	if !since.IsZero() && since.Before(start) {
		start = since
	}
	updateAverage(float64(now.UnixNano())/1e9, float64(start.UnixNano())/1e9, c, creditHalfLife, &e.Avg, &e.AvgTime)
}

type creditFile struct {
	Accounts  map[string]*creditEntry `json:"accounts"`  // by account id
	Operators map[string]*creditEntry `json:"operators"` // by config operator name
	Nodes     map[string]*creditEntry `json:"nodes"`     // by node id
	// PilotHosts: the connector hosts pilots ran on, by pilotLedgerHost (pilot_ledger.go); hosts like
	// Nodes, in a map of their own so that no node id can meet one.
	PilotHosts map[string]*creditEntry `json:"pilot_hosts,omitempty"`
	NextUserID int64                   `json:"next_user_id"`
	NextHostID int64                   `json:"next_host_id"`
	// Corrections of credit granted or withheld by mistake, in the order applied (credit_correct.go).
	Corrections []CreditCorrection `json:"corrections,omitempty"`
	// Pilots whose final credit is in here (pilot_ledger.go), with when it went in, kept
	// pilotLedgerKeep: saved with the credit it added, so neither a crash nor a restored science
	// database adds a pilot twice.
	Pilots map[string]time.Time `json:"pilots,omitempty"`
}

// creditLedger is the credit of everyone, saved like the budgets.
type creditLedger struct {
	mu     sync.Mutex
	f      creditFile
	path   string
	dirty  bool
	saveMu sync.Mutex
	// syncDir syncs the ledger's directory after the rename; nil: syncDir (tests make it fail).
	syncDir func(dir string) error
	// maxDay caps what grant adds for one account's (or one operator's) nodes on a UTC day (0: no cap):
	// Config.MaxNodeCreditPerAccountDay, set in New.
	maxDay float64
	// capDay and capSeen: the owners whose cap has bound on capDay, so that each is logged once a day.
	capDay  string
	capSeen map[string]bool
}

func newCreditLedger() *creditLedger {
	return &creditLedger{f: creditFile{Accounts: map[string]*creditEntry{}, Operators: map[string]*creditEntry{},
		Nodes: map[string]*creditEntry{}, PilotHosts: map[string]*creditEntry{}, NextUserID: 1, NextHostID: 1, Pilots: map[string]time.Time{}},
		maxDay: defaultMaxCreditPerDay}
}

// grant adds credit c for an answer by node nodeID, to its account (a volunteer) or, for a
// config token, its operator. accountSince and nodeSince are when they were created (zero
// if unknown).
//
// At most maxDay on now's UTC day over all the nodes of the account (or, without one, of the operator):
// the part of c above it is not granted. The cap has the value and the day of a pilot account's
// (defaultMaxCreditPerDay, utcDay) and a count of its own: pilot credit is capped in the pilots'
// records when it is metered and reaches the ledger days later, so it does not count here, nor this
// there. The day's count is the sum of the nodes' credit today, which the ledger already keeps and
// saves: it survives a restart, follows an account merge, and counts what was granted earlier that day.
//
// granted is what was added; bound says the cap cut it, and first that it is the first time on that day
// for this account or operator (for one log line a day).
func (l *creditLedger) grant(nodeID, account, operator string, c float64, accountSince, nodeSince, now time.Time) (granted float64, bound, first bool) {
	if c <= 0 || math.IsNaN(c) || math.IsInf(c, 0) {
		return 0, false, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.maxDay > 0 {
		// An answer that fits to within the record's precision is granted whole; else what is left,
		// rounded down to that precision: never above it.
		if left := max(0, l.maxDay-l.nodesTodayLocked(account, operator, now)); c > left+1e-6 {
			c, bound = math.Floor(left*1e6)/1e6, true
			day, key := utcDay(now), "account:"+account
			if account == "" {
				key = "operator:" + operator
			}
			if l.capDay != day {
				l.capDay, l.capSeen = day, map[string]bool{}
			}
			first = !l.capSeen[key]
			l.capSeen[key] = true
		}
	}
	if c > 0 {
		l.grantLocked(l.f.Nodes, nodeID, account, operator, c, accountSince, nodeSince, now, now)
	}
	return c, bound, first
}

// nodesTodayLocked is the credit granted on now's UTC day to the nodes of account, or with no account
// to those of operator: installed nodes only (pilot hosts are kept apart). If one of them is already
// on a later day (an answer metered before midnight and granted after the day turned), that day's
// credit counts: a late answer never finds a fresh allowance. One pass over the nodes the ledger
// knows, a few thousand at most.
func (l *creditLedger) nodesTodayLocked(account, operator string, now time.Time) float64 {
	day, sum := utcDay(now), 0.0
	for _, n := range l.f.Nodes {
		if n.Account != account || (account == "" && n.Operator != operator) {
			continue
		}
		switch {
		case n.Day > day:
			day, sum = n.Day, n.Today
		case n.Day == day:
			sum += n.Today
		}
	}
	return sum
}

// grantPilot adds pilot id's final credit c as grant does, unless the ledger has it already; false then.
// It counts in the credit of finalAt's UTC day: when the credit became final, not when a pass saw it.
func (l *creditLedger) grantPilot(id, hostKey, account string, c float64, accountSince, hostSince, finalAt, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, done := l.f.Pilots[id]; done {
		return false
	}
	l.f.Pilots[id] = now.UTC()
	if c > 0 && !math.IsNaN(c) && !math.IsInf(c, 0) {
		l.grantLocked(l.f.PilotHosts, hostKey, account, "", c, accountSince, hostSince, finalAt, now)
	}
	l.dirty = true
	return true
}

// hasPilot reports whether pilot id's final credit is in the ledger.
func (l *creditLedger) hasPilot(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.f.Pilots[id]
	return ok
}

// prunePilots forgets the pilots that went in before from.
func (l *creditLedger) prunePilots(from time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, at := range l.f.Pilots {
		if at.Before(from) {
			delete(l.f.Pilots, id)
			l.dirty = true
		}
	}
}

func (l *creditLedger) grantLocked(nodes map[string]*creditEntry, nodeID, account, operator string, c float64, accountSince, nodeSince, at, now time.Time) {
	owner := l.f.Operators
	key := operator
	if account != "" {
		owner, key = l.f.Accounts, account
	}
	e := owner[key]
	if e == nil {
		e = &creditEntry{}
		if account != "" {
			e.ID = l.f.NextUserID
			l.f.NextUserID++
		}
		owner[key] = e
	}
	e.add(c, accountSince, at, now)
	n := nodes[nodeID]
	if n == nil {
		n = &creditEntry{ID: l.f.NextHostID}
		l.f.NextHostID++
		nodes[nodeID] = n
	}
	n.Account, n.Operator = account, ""
	if account == "" {
		n.Operator = operator
	}
	n.add(c, nodeSince, at, now)
	l.dirty = true
}

// mergeAccount moves account from's credit into account to (a claim merged the unclaimed account
// from into to: account_links.go, claimLink) and its hosts with it: a pilot host keyed by from
// (pilotLedgerHost) is keyed by to, joining to's entry for that host if it has one. Nothing happens if
// from has no entry, so a merge retried after a crash does not move credit twice.
func (l *creditLedger) mergeAccount(from, to string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.f.Accounts[from]
	if e == nil || from == to || to == "" {
		return false
	}
	delete(l.f.Accounts, from)
	if t := l.f.Accounts[to]; t == nil {
		l.f.Accounts[to] = e // with from's numeric id: nobody else has it
	} else {
		t.merge(e)
	}
	for _, n := range l.f.Nodes {
		if n.Account == from {
			n.Account = to
		}
	}
	for key, n := range l.f.PilotHosts {
		rest, ok := strings.CutSuffix(key, ":"+from)
		if n.Account != from || !ok {
			continue
		}
		n.Account = to
		delete(l.f.PilotHosts, key)
		if t := l.f.PilotHosts[rest+":"+to]; t != nil {
			t.merge(n)
		} else {
			l.f.PilotHosts[rest+":"+to] = n
		}
	}
	l.dirty = true
	return true
}

// merge adds e's credit to t: totals add up, today's credit on the same UTC day, and the recent
// averages, decayed to the later of their times.
func (t *creditEntry) merge(e *creditEntry) {
	t.Total += e.Total
	switch {
	case e.Day == t.Day:
		t.Today += e.Today
	case e.Day > t.Day:
		t.Day, t.Today = e.Day, e.Today
	}
	at := max(t.AvgTime, e.AvgTime)
	decayTo := func(avg, avgTime float64) float64 {
		if avgTime == 0 {
			return 0
		}
		return avg * math.Exp(-(at-avgTime)*math.Ln2/creditHalfLife)
	}
	t.Avg, t.AvgTime = decayTo(t.Avg, t.AvgTime)+decayTo(e.Avg, e.AvgTime), at
	if !e.First.IsZero() && (t.First.IsZero() || e.First.Before(t.First)) {
		t.First = e.First
	}
	if e.Last.After(t.Last) {
		t.Last = e.Last
	}
}

// snapshot returns a deep copy of the ledger.
func (l *creditLedger) snapshot() creditFile {
	l.mu.Lock()
	defer l.mu.Unlock()
	cp := func(m map[string]*creditEntry) map[string]*creditEntry {
		out := make(map[string]*creditEntry, len(m))
		for k, v := range m {
			e := *v
			out[k] = &e
		}
		return out
	}
	return creditFile{Accounts: cp(l.f.Accounts), Operators: cp(l.f.Operators), Nodes: cp(l.f.Nodes), PilotHosts: cp(l.f.PilotHosts),
		NextUserID: l.f.NextUserID, NextHostID: l.f.NextHostID, Corrections: append([]CreditCorrection(nil), l.f.Corrections...)}
}

// account and node return copies of one entry (nil if none).
func (l *creditLedger) account(id string) *creditEntry {
	return l.get(func() *creditEntry { return l.f.Accounts[id] })
}
func (l *creditLedger) node(id string) *creditEntry {
	return l.get(func() *creditEntry { return l.f.Nodes[id] })
}
func (l *creditLedger) pilotHost(key string) *creditEntry {
	return l.get(func() *creditEntry { return l.f.PilotHosts[key] })
}

// pilotHostsOf returns copies of account's connector hosts, by "<connector>:<host id>" (pilotLedgerHost
// without the account).
func (l *creditLedger) pilotHostsOf(account string) map[string]*creditEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]*creditEntry{}
	for key, e := range l.f.PilotHosts {
		if rest, ok := strings.CutSuffix(key, ":"+account); ok && e.Account == account {
			c := *e
			out[rest] = &c
		}
	}
	return out
}

func (l *creditLedger) get(f func() *creditEntry) *creditEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := f()
	if e == nil {
		return nil
	}
	c := *e
	return &c
}

// load reads the ledger; a missing file is an empty ledger, a broken one is logged and kept
// aside (credit.json.bad) rather than overwritten.
func (l *creditLedger) load(log *slog.Logger) {
	raw, err := os.ReadFile(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var f creditFile
	if err == nil {
		err = json.Unmarshal(raw, &f)
	}
	if err != nil {
		log.Error("credit ledger unreadable; starting empty and keeping the old file as .bad", "err", err)
		os.Rename(l.path, l.path+".bad")
		return
	}
	n := newCreditLedger().f
	for _, m := range []*map[string]*creditEntry{&f.Accounts, &f.Operators, &f.Nodes, &f.PilotHosts} {
		if *m == nil {
			*m = map[string]*creditEntry{}
		}
	}
	if f.Pilots == nil {
		f.Pilots = map[string]time.Time{}
	}
	f.NextUserID, f.NextHostID = max(f.NextUserID, n.NextUserID), max(f.NextHostID, n.NextHostID)
	l.mu.Lock()
	l.f = f
	l.mu.Unlock()
}

// save writes the ledger if it changed (atomically: temp file, then rename).
func (l *creditLedger) save() error {
	if l.path == "" {
		return nil
	}
	l.saveMu.Lock()
	defer l.saveMu.Unlock()
	l.mu.Lock()
	if !l.dirty {
		l.mu.Unlock()
		return nil
	}
	raw, err := json.Marshal(l.f)
	l.dirty = false
	l.mu.Unlock()
	if err != nil {
		return err
	}
	// Synced, file and directory: the pilot marks written after a save (pilot_ledger.go) must not
	// outlive the credit they stand for in a power loss.
	// A failed directory sync is a failed save: the rename may not survive a power loss, so the
	// ledger stays dirty and the pilots it took stay unmarked until a later save syncs.
	if err := writeFileAtomic(l.path, raw); err != nil {
		l.markDirty()
		return err
	}
	sync := syncDir
	if l.syncDir != nil {
		sync = l.syncDir
	}
	if err := sync(filepath.Dir(l.path)); err != nil {
		l.markDirty()
		return err
	}
	return nil
}

func (l *creditLedger) markDirty() { l.mu.Lock(); l.dirty = true; l.mu.Unlock() }

// fmtCredit writes credit for people: "0" for none, one decimal below 1,000, then whole numbers with
// thousands separators.
func fmtCredit(c float64) string {
	switch {
	case c == 0:
		return "0"
	case c < 1000:
		return strconv.FormatFloat(c, 'f', 1, 64)
	}
	s := strconv.FormatFloat(math.Round(c), 'f', 0, 64)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return b.String()
}
