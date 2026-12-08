// Pilot credit in the public ledger: once a pilot's credit is final (pilots.go, creditView: its
// connector's hold after its last disconnect, once it has ended), it is added once to the ledger
// behind the leaderboard and the BOINC-format exports (credit.go, credit_http.go), for the account
// the pilot served (a linked account, or the unclaimed one its connector user's pilots made), as
// credit granted when it became final: it counts in that UTC day's credit (even when the pass that
// adds it runs just after midnight) and in the recent average from the pass, as BOINC grants credit
// when a result is validated.
//
// Never twice, never lost:
//   - a pilot's answers go into its record only, never into the ledger (relay.commit), so the same
//     tokens are not also a node's credit;
//   - the ledger records the pilot (creditFile.Pilots) in the same step as the credit it adds, and is
//     saved; only then is the pilot's record marked (ledger_at), which takes it out of later passes. A
//     crash before the save loses both, and the next pass adds the pilot; one after it finds the pilot
//     in the ledger and only marks it. The ledger keeps the pilot for pilotLedgerKeep, so a restored
//     copy of the science database, whose marks are older, adds nothing either.
//
// The credit is what the connector is told (GET .../credit): the record's, after the caps (150,000
// a pilot by default), 0 when withheld (a guard or model-check hold, or a held host): a withheld
// pilot adds nothing. A hold whose withholding write failed (pilotCreditNow) is written to the record
// before the ledger takes the 0, so the two never disagree once the hold is lifted. The site counts the gateway's final number; BOINC grants it only for a result
// that came back (a task that failed on the host after it served gets nothing there).
//
// Hosts: each connector host (BOINC's host id) the account's pilots ran on is one host in the ledger,
// keyed "<connector>:<host id>:<account>" in a map of its own (creditFile.PilotHosts), and so one
// host of the account in host.gz, with a number of the ledger's own like a node's (never BOINC's
// host id). A claim that merges an unclaimed account
// into a person's (connector_requests.go) merges its ledger entry too (creditLedger.mergeAccount).
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"strings"
	"time"
)

const (
	// pilotLedgerEvery: how often final pilot credit is looked for.
	pilotLedgerEvery = time.Minute
	// pilotLedgerBatch bounds one connector's pilots in one pass; the rest wait for the next.
	pilotLedgerBatch = 500
	// pilotLedgerKeep: how long the ledger remembers which pilots it has (creditFile.Pilots), and
	// at least back to the day of the oldest copy of the science database (pilotLedgerKeepFrom), so a
	// restored copy, whose ledger_at marks are older, adds none of them again.
	pilotLedgerKeep = 30 * 24 * time.Hour
)

// ledgerConnectors lists the connectors that have ended pilots not yet in the ledger.
func (s *scienceDB) ledgerConnectors() ([]string, error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT connector FROM pilots WHERE state = 'ended' AND ledger_at IS NULL`)
	if err != nil {
		return nil, s.fail("pilot ledger", "", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, s.fail("pilot ledger", "", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// pilotsToLedger returns connector's ended pilots not yet in the ledger whose credit is final at the
// latest by cutoff (now less the connector's hold): their last disconnect, or their end if they never
// connected (creditView), at or before it. Oldest end first, at most limit.
func (s *scienceDB) pilotsToLedger(connector string, cutoff time.Time, limit int) ([]*Pilot, error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT `+pilotCols+` FROM pilots
		WHERE connector = ? AND state = 'ended' AND ledger_at IS NULL
		AND (CASE WHEN disconnected_at IS NULL OR first_connected_at IS NULL THEN COALESCE(ended_at, created_at)
			ELSE disconnected_at END) <= ?
		ORDER BY ended_at, id LIMIT ?`, connector, ptime(cutoff), limit)
	if err != nil {
		return nil, s.fail("pilot ledger", connector, err)
	}
	defer rows.Close()
	var out []*Pilot
	for rows.Next() {
		p, err := scanPilot(rows)
		if err != nil {
			return nil, s.fail("pilot ledger", connector, err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, s.fail("pilot ledger", connector, err)
	}
	return out, nil
}

// markLedgered records that pilot id's final credit goes into the ledger now; false if it already
// had (or the pilot has not ended).
func (s *scienceDB) markLedgered(id string, now time.Time) (bool, error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	res, err := s.db.ExecContext(ctx, `UPDATE pilots SET ledger_at = ? WHERE id = ? AND state = 'ended' AND ledger_at IS NULL`,
		ptime(now), id)
	if err != nil {
		return false, s.fail("pilot ledger", "", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// pilotCreditNow is p's credit as its connector is told it at now (hold: its connector's): withheld
// also when the pilot's node hold, or a host hold that covers it, has not reached its record (a
// failed write).
func pilotCreditNow(g *Gateway, p *Pilot, hold time.Duration, now time.Time) pilotCredit {
	if p.Withheld == "" && g.nodeHeld(p.ID) { // a hold whose withholding write failed
		p.Withheld = "guard hold"
	}
	if p.Withheld == "" { // a host hold whose withholding write failed (hostholds.go)
		p.Withheld = hostHoldCovers(g, p, now)
	}
	return p.creditView(now, hold)
}

// pilotHold is how long after its last disconnect connector id's pilots' credit becomes final. For a
// connector since removed from the config, the longest hold allowed: its own is not known, and credit
// added early cannot be taken back.
func pilotHold(t *connectorTable, id string) time.Duration {
	if t != nil && t.byID[id] != nil {
		return t.byID[id].creditHold()
	}
	return maxCreditHoldMinutes * time.Minute
}

// pilotLedgerHost is the ledger key of the connector host p ran on, for p's account: a host that moves
// to another account (its connector user linked elsewhere) starts a new entry there.
func pilotLedgerHost(p *Pilot) string {
	host := p.Host
	if host == "" {
		host = p.ID // not bound: it served nothing, so this is never used
	}
	return p.Connector + ":" + host + ":" + p.account
}

// ledgerFinalPilots adds the credit of pilots that became final to the ledger, once each: the ledger
// records each pilot with the credit it adds, is saved, and only then is the pilot's record marked
// (ledger_at), which takes it out of later passes.
func ledgerFinalPilots(g *Gateway) {
	conns, err := g.sci.ledgerConnectors()
	if err != nil || len(conns) == 0 {
		return
	}
	// Not while a claim moves an unclaimed account's records and ledger entry into a person's
	// (finishRequest): credit read for the old account would land after its entry merged.
	g.linkMu.Lock()
	defer g.linkMu.Unlock()
	var done []string
	added, total := 0, 0.0
	for _, cid := range conns {
		hold := pilotHold(g.connCfgs.Load(), cid)
		ps, err := g.sci.pilotsToLedger(cid, g.pilotNow().Add(-hold), pilotLedgerBatch)
		if err != nil {
			continue
		}
		for _, p := range ps {
			if g.credit.hasPilot(p.ID) { // in the ledger, its mark not yet written
				done = append(done, p.ID)
				continue
			}
			now := g.pilotNow()
			recorded := p.Withheld
			// The hold as the credit endpoint has it now: a reload may have changed it since the query.
			cv := pilotCreditNow(g, p, pilotHold(g.connCfgs.Load(), cid), now)
			if !cv.Final {
				continue
			}
			// Withheld only by a hold whose withholding write failed: write it now, so the record (and
			// the credit endpoint) keep the 0 the ledger records, even once the hold is cleared. If
			// that fails too, the pilot waits for a later pass.
			if recorded == "" && cv.Withheld != "" {
				if err := g.sci.withholdPilot(p.ID, cv.Withheld); err != nil {
					continue
				}
			}
			c := *cv.Credit
			if p.account == "" {
				c = 0
			}
			if grantPilot(g, p, c, *cv.FinalAt, now) && c > 0 {
				added++
				total += c
			}
			done = append(done, p.ID)
		}
	}
	if len(done) == 0 {
		return
	}
	if err := g.credit.save(); err != nil {
		// Not marked: the ledger in memory has them, and the next pass saves and marks them.
		g.log.Warn("saving credit failed; pilot credit marked on a later pass", "err", err)
		return
	}
	for _, id := range done {
		if _, err := g.sci.markLedgered(id, g.pilotNow()); err != nil {
			break // the ledger remembers them (pilotLedgerKeep); the next pass marks them
		}
	}
	g.credit.prunePilots(pilotLedgerKeepFrom(g.sci, g.pilotNow()))
	if added > 0 {
		g.log.Info("final pilot credit added to the ledger", "pilots", added, "credit", total)
	}
}

// grantPilot records pilot p in the ledger with its final credit c, for its account and its connector
// host, counted on finalAt's day; false if the ledger had it.
func grantPilot(g *Gateway, p *Pilot, c float64, finalAt, now time.Time) bool {
	var acctSince time.Time
	if g.accounts != nil && p.account != "" {
		if a, _, ok := g.accounts.Get(p.account); ok {
			acctSince = a.Created
		}
	}
	hostSince := p.Created
	if p.First != nil {
		hostSince = *p.First
	}
	return g.credit.grantPilot(p.ID, pilotLedgerHost(p), p.account, c, acctSince, hostSince, finalAt, now)
}

// pilotLedgerKeepFrom is the earliest time the ledger must still remember its pilots from: now less
// pilotLedgerKeep, or the day before the oldest copy of the science database on disk if that is
// earlier (its marks are as of that day; copies kept anywhere else are the operator's to match).
func pilotLedgerKeepFrom(s *scienceDB, now time.Time) time.Time {
	from := now.Add(-pilotLedgerKeep)
	if s == nil || s.path == "" {
		return from
	}
	names, err := s.backups()
	if err != nil {
		return time.Time{} // unknown: forget nothing
	}
	if len(names) == 0 {
		return from
	}
	day := strings.TrimSuffix(strings.TrimPrefix(names[0], scienceBackupPrefix), scienceBackupSuffix)
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return time.Time{}
	}
	if t = t.Add(-24 * time.Hour); t.Before(from) {
		return t
	}
	return from
}
