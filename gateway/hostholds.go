// Host holds: a held pilot's machine stays held. A pilot is one work unit, so holding only the
// pilot (a guard stopped its answer, or the model check failed it while withholding: nodes.go,
// holdNode) would last only until the connector sends the same machine its next work unit. So a
// pilot's hold also holds the connector's host it ran on (BOINC's host id, from the bind) and, with
// the connector's hold_users, its connector user, for the connector's hold_hours (default 72; 0:
// until cleared). The holds are in the accounts file beside the node holds, so they survive a
// restart and the operator's CLI changes them like the rest of the file.
//
// While a host or user is held:
//   - a pilot bound to it is ended at its bind ("host held: <rule>") and its credit withheld. The
//     bind still answers with the record (a connector cannot refuse what BOINC already sent): the
//     credential is refused from then on, the pilot never counts as supply, and the demand makes a
//     pilot for another machine instead. The task on the held host cannot connect and ends idle;
//     with its credit withheld its BOINC result is invalid (boinc/validator).
//   - the hold also ends the host's (or user's) other open pilots, with their credit withheld: they
//     run on the same machine, from the same model file.
//
// The host and user holds are written with the pilot's own hold, in one change of the accounts file
// (NodeHold.hosts), and retried with it while the file cannot be written; so a clear never meets a
// half-written hold. While a host is held its pilots are also refused at their connect (authPilot),
// and the credit endpoint withholds the credit of a pilot a hold covers whatever its record says.
//
// `accounts node-clear <pilot>` (or the ops page's "Clear hold") lifts the pilot's hold and the
// host and user holds it made; `accounts host-clear <connector> host|user <id>` lifts one. A hold
// past its time is ignored and dropped at the next change of the file.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"slices"
	"time"
)

// Kinds of host hold.
const (
	HoldHost = "host"
	HoldUser = "user"
)

// hostHoldKeep: a hold that ran out stays in the file this long (for hostHoldCovers): past the longest
// credit hold, with a margin.
const hostHoldKeep = maxCreditHoldMinutes*time.Minute + 24*time.Hour

// defaultHoldHours: how long a pilot's hold holds its host when the connector does not say.
const (
	defaultHoldHours = 72
	maxHoldHours     = 365 * 24
)

// HostHold is a connector's host or user that the gateway holds after one of its pilots was held.
type HostHold struct {
	Connector string `json:"connector"`
	Kind      string `json:"kind"` // HoldHost or HoldUser
	ID        string `json:"id"`   // the connector's id of the host or user (BOINC's hostid or userid)
	// User is the connector user whose pilot was held (the same as ID for a user hold), so that the
	// account linked to that user sees the hold on its page.
	User  string     `json:"user,omitempty"`
	Rule  string     `json:"rule"`  // the pilot's hold rule: "model-check" or a guard's
	Pilot string     `json:"pilot"` // the pilot whose hold made it
	At    time.Time  `json:"at"`
	Until *time.Time `json:"until,omitempty"` // nil: until the operator clears it
}

// active reports whether h still holds at now.
func (h HostHold) active(now time.Time) bool { return h.Until == nil || now.Before(*h.Until) }

func (h HostHold) same(o HostHold) bool {
	return h.Connector == o.Connector && h.Kind == o.Kind && h.ID == o.ID
}

// holdDuration is how long c's pilot holds hold its host: 0 means until cleared.
func (c *connector) holdDuration() time.Duration {
	if c.HoldHours == nil {
		return defaultHoldHours * time.Hour
	}
	return time.Duration(*c.HoldHours) * time.Hour
}

// HoldHost records h (the first hold of a host stands; a later one may only make it last longer)
// and drops the holds that have run out.
func (s *AccountStore) HoldHost(h HostHold) error {
	return s.update(func(f *AccountsFile) error {
		f.mergeHostHolds([]HostHold{h}, h.At)
		return nil
	})
}

// HostHolds returns the holds in force at now.
func (s *AccountStore) HostHolds(now time.Time) []HostHold {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []HostHold
	for _, h := range s.f.HostHolds {
		if h.active(now) {
			out = append(out, h)
		}
	}
	return out
}

// hostHeld returns the hold in force at now on connector's host or user, if any (a host hold
// first).
func (s *AccountStore) hostHeld(connector, user, host string, now time.Time) (HostHold, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found *HostHold
	for i, h := range s.f.HostHolds {
		if h.Connector != connector || !h.active(now) {
			continue
		}
		if h.Kind == HoldHost && h.ID == host && host != "" {
			return h, true
		}
		if h.Kind == HoldUser && h.ID == user && user != "" && found == nil {
			found = &s.f.HostHolds[i]
		}
	}
	if found != nil {
		return *found, true
	}
	return HostHold{}, false
}

// ClearHostHold lifts connector's hold on a host or user (kind HoldHost or HoldUser).
func (s *AccountStore) ClearHostHold(connector, kind, id string) error {
	if kind != HoldHost && kind != HoldUser {
		return fmt.Errorf("kind %q: host or user", kind)
	}
	return s.update(func(f *AccountsFile) error {
		n := len(f.HostHolds)
		f.HostHolds = slices.DeleteFunc(f.HostHolds, func(h HostHold) bool {
			return h.Connector == connector && h.Kind == kind && h.ID == id
		})
		if len(f.HostHolds) == n {
			return fmt.Errorf("connector %s holds no %s %s", connector, kind, id)
		}
		return nil
	})
}

// mergeHostHolds adds holds to the file's (the first hold of a host stands while in force; a later one may only make
// it last longer) and drops the holds that have run out by at.
func (f *AccountsFile) mergeHostHolds(holds []HostHold, at time.Time) {
	// A hold that ran out is kept a while longer: the credit endpoint still reads it for pilots that ran
	// during it, until their credit is final (at most the longest credit hold after they end).
	f.HostHolds = slices.DeleteFunc(f.HostHolds, func(q HostHold) bool { return !q.active(at.Add(-hostHoldKeep)) })
	for _, h := range holds {
		found := false
		for i := range f.HostHolds {
			q := &f.HostHolds[i]
			// One that ran out before h is kept as it is (hostHoldCovers reads it for the pilots that
			// ran during it): extending it would cover the time between the two as well.
			if !q.same(h) || !q.active(h.At) {
				continue
			}
			found = true
			if q.Until != nil && (h.Until == nil || h.Until.After(*q.Until)) {
				q.Until = h.Until
			}
		}
		if !found {
			f.HostHolds = append(f.HostHolds, h)
		}
	}
}

// pilotHostHolds are the holds a hold of pilot n for rule makes: its connector host and, with the
// connector's hold_users, its user, from what n connected with (no read that could fail). None for a
// connector no longer configured (c nil then).
func pilotHostHolds(g *Gateway, n *nodeConn, rule string, now time.Time) ([]HostHold, *connector) {
	if g.accounts == nil || n.pilot == "" {
		return nil, nil
	}
	c := g.connector(n.connector)
	if c == nil || n.extHost == "" {
		return nil, nil
	}
	h := HostHold{Connector: c.ID, Kind: HoldHost, ID: n.extHost, User: n.extUser, Rule: rule, Pilot: n.pilot, At: now.UTC()}
	if d := c.holdDuration(); d > 0 {
		t := now.UTC().Add(d)
		h.Until = &t
	}
	holds := []HostHold{h}
	if c.HoldUsers && n.extUser != "" {
		u := h
		u.Kind, u.ID = HoldUser, n.extUser
		holds = append(holds, u)
	}
	return holds, c
}

// endHostPilots ends the other pilots of the host (and, with hold_users, the user) that pilot n ran on,
// after n's hold held them for rule. The connected ones first, from memory (no read that could fail):
// they stop serving at once. Then the open ones the records list; should that read fail, they are
// refused at their next connect (authPilot) and their credit at the credit endpoint (hostHoldCovers).
func endHostPilots(g *Gateway, c *connector, n *nodeConn, rule string, now time.Time) {
	user := ""
	if c.HoldUsers {
		user = n.extUser
	}
	why := "host held: " + rule
	done := map[string]bool{n.pilot: true}
	for _, id := range connectedPilotsOn(g, c.ID, n.extHost, user) {
		if !done[id] {
			done[id] = true
			endHeldPilot(g, c, id, why, now)
		}
	}
	if g.sci == nil {
		return
	}
	others, err := g.sci.openPilotsOn(c.ID, n.extHost, user)
	if err != nil {
		g.log.Error("host hold: the host's other pilots not read; those not connected are refused when they connect",
			"connector", c.ID, "pilot", n.pilot, "err", err)
		return
	}
	for _, o := range others {
		if !done[o.ID] {
			endHeldPilot(g, c, o.ID, why, now)
		}
	}
}

// endHeldPilot ends a pilot of a held host or user, in one write that also withholds its credit, and
// drops its connection. Should the write fail, the pilot is still refused at its next connect and its
// credit at the credit endpoint (hostHoldCovers).
func endHeldPilot(g *Gateway, c *connector, pilot, why string, now time.Time) {
	if err := g.sci.endWithheld(c.ID, pilot, why, now); err != nil {
		g.log.Error("PILOT OF A HELD HOST NOT ENDED in its record; refused at its connect and its credit withheld when read",
			"pilot", pilot, "err", err)
	}
	g.dropPilot(c.ID, pilot, why)
	g.log.Warn("pilot of a held host ended", "connector", c.ID, "pilot", pilot, "why", why)
}

// heldHost returns the hold in force at now on connector's host or user: in the accounts file, or with
// a pilot's hold the file has not recorded yet (nodes.go, unrecordedHolds).
func heldHost(g *Gateway, connector, user, host string, now time.Time) (HostHold, bool) {
	if g.accounts == nil {
		return HostHold{}, false
	}
	if h, ok := g.accounts.hostHeld(connector, user, host, now); ok {
		return h, true
	}
	for _, p := range g.unrec.list() {
		for _, h := range p.hosts {
			if h.Connector == connector && h.active(now) &&
				((h.Kind == HoldHost && h.ID == host && host != "") || (h.Kind == HoldUser && h.ID == user && user != "")) {
				return h, true
			}
		}
	}
	return HostHold{}, false
}

// heldWhy is the end reason and withheld reason of a pilot of host hold h.
func heldWhy(h HostHold) string { return h.Kind + " held: " + h.Rule }

// hostHoldCovers reports whether a hold of p's host or user covers p, for the credit endpoint: one
// that held while p ran (it began before p ended, or p has not, and it had not run out when p was
// bound). Never a hold that began after p ended: an earlier pilot's result is not its business.
// The reason, or "".
func hostHoldCovers(g *Gateway, p *Pilot, now time.Time) string {
	if g.accounts == nil || p.Host == "" || p.Bound == nil {
		return ""
	}
	end := now
	if p.Ended != nil {
		end = *p.Ended
	}
	covers := func(h HostHold) bool {
		return h.Connector == p.Connector && ((h.Kind == HoldHost && h.ID == p.Host) || (h.Kind == HoldUser && h.ID == p.User && p.User != "")) &&
			!h.At.After(end) && (h.Until == nil || h.Until.After(*p.Bound))
	}
	for _, u := range g.unrec.list() {
		for _, h := range u.hosts {
			if covers(h) {
				return heldWhy(h)
			}
		}
	}
	g.accounts.mu.Lock()
	defer g.accounts.mu.Unlock()
	for _, h := range g.accounts.f.HostHolds {
		if covers(h) {
			return heldWhy(h)
		}
	}
	return ""
}

// bindPilotHeld binds pilot pid as bindPilot does, but when its host or user is held it is bound and
// ended in one write, its credit withheld, so its credential is never usable: no connect can come
// between the bind and the hold. A hold made while the bind ran is caught after it (the pilot ended
// then, and refused at its connect by authPilot).
func bindPilotHeld(g *Gateway, c *connector, pid, user, host, team, account string, now time.Time) (*Pilot, error) {
	if h, held := heldHost(g, c.ID, user, host, now); held {
		p, ok, err := g.sci.bindEnded(c.ID, pid, user, host, team, account, heldWhy(h), now)
		if err != nil {
			return nil, err
		}
		if ok {
			g.log.Warn("pilot bound to a held host; ended", "connector", c.ID, "pilot", pid, "why", heldWhy(h))
			return p, nil
		}
		// Not created any more (bound before, ended, past its deadline): as bindPilot answers.
	}
	p, err := g.sci.bindPilot(c.ID, pid, user, host, team, account, now)
	if err != nil {
		return nil, err
	}
	if p.State != PilotEnded {
		if h, held := heldHost(g, c.ID, p.User, p.Host, now); held {
			endHeldPilot(g, c, p.ID, heldWhy(h), now)
			if q, err := g.sci.pilot(c.ID, p.ID); err == nil {
				p = q
			}
		}
	}
	return p, nil
}

// endWithheld ends connector's pilot id (if it has not ended) and withholds its credit (the first
// reason stands), in one write.
func (s *scienceDB) endWithheld(connector, id, why string, now time.Time) error {
	ctx, cancel := pilotCtx()
	defer cancel()
	t := ptime(now)
	if _, err := s.db.ExecContext(ctx, `UPDATE pilots SET withheld = CASE WHEN withheld = '' THEN ? ELSE withheld END,
		ended_at = CASE WHEN state != 'ended' THEN ? ELSE ended_at END,
		end_reason = CASE WHEN state != 'ended' THEN ? ELSE end_reason END,
		disconnected_at = CASE WHEN state = 'connected' THEN ? ELSE disconnected_at END,
		state = 'ended' WHERE id = ? AND connector = ?`, why, t, why, t, id, connector); err != nil {
		return s.fail("pilot end", connector, err)
	}
	return nil
}

// bindEnded records which machine runs a created pilot, ends it and withholds its credit, in one
// write (a pilot of a held host). ok is false when the pilot was not created (or is past its deadline):
// nothing was written.
func (s *scienceDB) bindEnded(connector, id, user, host, team, account, why string, now time.Time) (*Pilot, bool, error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	t := ptime(now)
	res, err := s.db.ExecContext(ctx, `UPDATE pilots SET state = 'ended', ext_user = ?, ext_host = ?, ext_team = ?, account = ?,
		bound_at = ?, ended_at = ?, end_reason = ?, withheld = CASE WHEN withheld = '' THEN ? ELSE withheld END
		WHERE id = ? AND connector = ? AND state = 'created' AND deadline > ?`,
		user, host, team, account, t, t, why, why, id, connector, t)
	if err != nil {
		return nil, false, s.fail("pilot bind", connector, err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, false, nil
	}
	p, err := s.pilot(connector, id)
	return p, err == nil, err
}

// openPilotsOn lists connector's pilots that have not ended and are bound to host, or (user not "")
// to user.
func (s *scienceDB) openPilotsOn(connector, host, user string) ([]*Pilot, error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT `+pilotCols+` FROM pilots WHERE connector = ? AND state != 'ended'
		AND ((ext_host = ? AND ext_host != '') OR (ext_user = ? AND ext_user != ''))`, connector, host, user)
	if err != nil {
		return nil, s.fail("pilots on a host", connector, err)
	}
	defer rows.Close()
	var out []*Pilot
	for rows.Next() {
		p, err := scanPilot(rows)
		if err != nil {
			return nil, s.fail("pilots on a host", connector, err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, s.fail("pilots on a host", connector, err)
	}
	return out, nil
}
