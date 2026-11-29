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
		f.HostHolds = slices.DeleteFunc(f.HostHolds, func(q HostHold) bool { return !q.active(h.At) })
		for i := range f.HostHolds {
			q := &f.HostHolds[i]
			if !q.same(h) {
				continue
			}
			if q.Until != nil && (h.Until == nil || h.Until.After(*q.Until)) {
				q.Until = h.Until
			}
			return nil
		}
		f.HostHolds = append(f.HostHolds, h)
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

// holdPilotHost holds the host (and, with the connector's hold_users, the user) that pilot ran on,
// after the pilot itself was held for rule, and ends their other open pilots with their credit
// withheld. A pilot not bound yet, or of a connector no longer configured, holds nothing more.
func holdPilotHost(g *Gateway, pilot, rule string) {
	if g.sci == nil || g.accounts == nil {
		return
	}
	p, err := g.sci.pilot("", pilot)
	if err != nil {
		g.log.Error("host hold: pilot not read; its host is not held", "pilot", pilot, "err", err)
		return
	}
	c := g.connector(p.Connector)
	if c == nil || p.Host == "" {
		return
	}
	now := g.pilotNow().UTC()
	h := HostHold{Connector: c.ID, Kind: HoldHost, ID: p.Host, User: p.User, Rule: rule, Pilot: pilot, At: now}
	if d := c.holdDuration(); d > 0 {
		t := now.Add(d)
		h.Until = &t
	}
	holds := []HostHold{h}
	if c.HoldUsers && p.User != "" {
		u := h
		u.Kind, u.ID = HoldUser, p.User
		holds = append(holds, u)
	}
	for _, h := range holds {
		if err := g.accounts.HoldHost(h); err != nil {
			// The pilot's own hold stands (and withholds its credit); only later pilots of this machine
			// are not stopped at their bind.
			g.log.Error("HOST HOLD NOT RECORDED: writing it to the accounts file failed", "connector", c.ID,
				"kind", h.Kind, "id", h.ID, "pilot", pilot, "err", err)
			continue
		}
		g.log.Warn("connector "+h.Kind+" held", "connector", c.ID, "kind", h.Kind, "id", h.ID, "rule", rule,
			"pilot", pilot, "until", h.Until)
	}
	user := ""
	if c.HoldUsers {
		user = p.User
	}
	others, err := g.sci.openPilotsOn(c.ID, p.Host, user)
	if err != nil {
		g.log.Error("host hold: the host's other pilots not read; they serve on", "connector", c.ID, "pilot", pilot, "err", err)
		return
	}
	for _, o := range others {
		if o.ID == pilot {
			continue
		}
		endHeldPilot(g, c, o.ID, "host held: "+rule, now)
	}
}

// endHeldPilot ends a pilot of a held host or user: its credit withheld, its record ended, its
// connection dropped.
func endHeldPilot(g *Gateway, c *connector, pilot, why string, now time.Time) {
	g.withholdPilotCredit(pilot, why)
	if _, err := g.sci.endPilot(c.ID, pilot, why, now); err != nil {
		g.log.Error("pilot of a held host not ended in its record", "pilot", pilot, "err", err)
	}
	g.dropPilot(c.ID, pilot, why)
	g.log.Warn("pilot of a held host ended", "connector", c.ID, "pilot", pilot, "why", why)
}

// bindHeld ends a pilot just bound to a held host or user (its credential refused from now on, its
// credit withheld) and returns its record; p itself when nothing holds them.
func bindHeld(g *Gateway, c *connector, p *Pilot, now time.Time) *Pilot {
	h, held := g.accounts.hostHeld(c.ID, p.User, p.Host, now)
	if !held {
		return p
	}
	endHeldPilot(g, c, p.ID, h.Kind+" held: "+h.Rule, now)
	if q, err := g.sci.pilot(c.ID, p.ID); err == nil {
		return q
	}
	return p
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
