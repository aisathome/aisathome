// Pilot credit in the public ledger: once a pilot's credit is final (pilots.go, creditView: its
// connector's hold after its last disconnect, once it has ended), it is added once to the ledger
// behind the leaderboard and the BOINC-format exports (credit.go, credit_http.go), for the account
// the pilot served (a linked account, or the unclaimed one its connector user's pilots made), as
// credit granted at that moment: it counts in today's credit and the recent average from then, as
// BOINC grants credit when a result is validated.
//
// Never twice:
//   - a pilot's answers go into its record only, never into the ledger (relay.commit), so the same
//     tokens are not also a node's credit;
//   - the record's ledger_at is set before the credit goes in, in one conditional write: a pilot
//     whose write did not change the row (another pass, or a restart that read it first) adds
//     nothing. A crash between the write and the ledger's next save loses that pilot's credit from
//     the site (the ledger is saved at once after a pass), never doubles it.
//
// The credit is what the connector is told (GET .../credit): the record's, after the caps (150,000
// a pilot by default), 0 when withheld (a guard or model-check hold, or a held host): a withheld
// pilot adds nothing. The site counts the gateway's final number; BOINC grants it only for a result
// that came back (a task that failed on the host after it served gets nothing there).
//
// Hosts: each connector host (BOINC's host id) the account's pilots ran on is one host in the ledger,
// keyed "host:<connector>:<host id>", and so one host of the account in host.gz, with a number of
// the ledger's own like a node's (never BOINC's host id). A claim that merges an unclaimed account
// into a person's (connector_requests.go) merges its ledger entry too (creditLedger.mergeAccount).
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"time"
)

const (
	// pilotLedgerEvery: how often final pilot credit is looked for.
	pilotLedgerEvery = time.Minute
	// pilotLedgerBatch bounds one pass; the rest wait for the next.
	pilotLedgerBatch = 500
)

// pilotsToLedger returns ended pilots whose credit has not gone into the ledger, that ended at or
// before endedBy, oldest end first, at most limit.
func (s *scienceDB) pilotsToLedger(endedBy time.Time, limit int) ([]*Pilot, error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT `+pilotCols+` FROM pilots
		WHERE state = 'ended' AND ledger_at IS NULL AND ended_at <= ? ORDER BY ended_at, id LIMIT ?`, ptime(endedBy), limit)
	if err != nil {
		return nil, s.fail("pilot ledger", "", err)
	}
	defer rows.Close()
	var out []*Pilot
	for rows.Next() {
		p, err := scanPilot(rows)
		if err != nil {
			return nil, s.fail("pilot ledger", "", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, s.fail("pilot ledger", "", err)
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

// pilotHold is how long after its last disconnect connector id's pilots' credit becomes final (the
// default for a connector since removed from the config).
func pilotHold(t *connectorTable, id string) time.Duration {
	if t != nil && t.byID[id] != nil {
		return t.byID[id].creditHold()
	}
	return time.Duration(defaultCreditHoldMinutes) * time.Minute
}

// pilotLedgerHost is the ledger key of the connector host p ran on.
func pilotLedgerHost(p *Pilot) string {
	if p.Host == "" {
		return "host:" + p.Connector + ":" + p.ID // not bound: it served nothing, so this is never used
	}
	return "host:" + p.Connector + ":" + p.Host
}

// ledgerFinalPilots adds the credit of pilots that became final to the ledger, once each.
func ledgerFinalPilots(g *Gateway) {
	now := g.pilotNow()
	// Nothing ends sooner than the shortest hold allowed after its end.
	ps, err := g.sci.pilotsToLedger(now.Add(-minCreditHoldMinutes*time.Minute), pilotLedgerBatch)
	if err != nil || len(ps) == 0 {
		return
	}
	// Not while a claim moves an unclaimed account's records and ledger entry into a person's
	// (finishRequest): credit read for the old account would land after its entry merged.
	g.linkMu.Lock()
	defer g.linkMu.Unlock()
	conns := g.connCfgs.Load()
	added, total := 0, 0.0
	for _, p := range ps {
		hold := pilotHold(conns, p.Connector)
		if !p.creditView(now, hold).Final {
			continue
		}
		// The record as it is now: a claim may have moved it to the person's account, or a hold
		// withheld its credit, since the read.
		cur, err := g.sci.pilot("", p.ID)
		if err != nil {
			continue
		}
		cv := pilotCreditNow(g, cur, hold, now)
		if !cv.Final {
			continue
		}
		ok, err := g.sci.markLedgered(p.ID, now)
		if err != nil || !ok {
			continue
		}
		if c := *cv.Credit; c > 0 && cur.account != "" {
			grantPilot(g, cur, c, now)
			added++
			total += c
		}
	}
	if added == 0 {
		return
	}
	if err := g.credit.save(); err != nil {
		g.log.Warn("saving credit failed", "err", err)
	}
	g.log.Info("final pilot credit added to the ledger", "pilots", added, "credit", total)
}

// grantPilot adds pilot p's final credit c to the ledger: its account and its connector host.
func grantPilot(g *Gateway, p *Pilot, c float64, now time.Time) {
	var acctSince time.Time
	if g.accounts != nil {
		if a, _, ok := g.accounts.Get(p.account); ok {
			acctSince = a.Created
		}
	}
	hostSince := p.Created
	if p.First != nil {
		hostSince = *p.First
	}
	g.credit.grant(pilotLedgerHost(p), p.account, "", c, acctSince, hostSince, now)
}
