// Chat pilots: the connector's pilots kept for people's requests (chat_headroom), each for one machine
// of a connector user whose account chose science, chat and API for its machines.
//
// A pilot serves chat, agents and API calls only on a machine whose account opted in (connector.go), but
// the connector cannot tell which machine takes an ordinary pilot: the BOINC scheduler sends it to any
// host whose card fits. Headroom made of ordinary pilots therefore lands on science-only volunteers too,
// where it serves no chat and only takes their GPU. So the headroom is made of chat pilots instead:
//
//	POST /v1/connectors/{id}/pilots {"deadline", "tier", "chat": true}
//
// picks a target (pickChatHost) and records it on the pilot (target_user, target_host). The connector
// must hand the pilot to that host only (the BOINC bridge: create_work --target_host, BOINC's assigned
// work), and the demand counts these pilots apart from the others (chatPlan, in connector_demand.go):
// they cover the chat headroom and nothing else, and their unsent ones are not in unsent_buffer
// (chat_headroom bounds them).
//
// The targets are hosts, not users: a host one of whose pilots connected in the last chatHostDays (so
// it has passed the pilot's own checks of card, model, speed and memory once; BOINC's assigned work
// skips the scheduler's feasibility checks of RAM, disk and deadline, and two hosts of one user could
// each be sent the same work unit), whose user's account may serve chat now, and which no hold covers.
// A user who opted in but whose machines never ran a pilot gets science pilots first; those serve
// chat on its machines too.
//
// The pick spreads the pilots: a host with fewer open chat pilots first, then the one whose last chat
// pilot is oldest (never: first), then the one that connected a pilot last. A chat pilot nobody took
// within chatUnsentWindow, while another target host has none, is cancelled (its host may be off),
// and the next goes to that other host.
//
// Its tier is the one asked for, or the largest tier one of its target's pilots connected with when that
// is larger (chatTier): a 24 GB card that ran a big pilot gets big chat pilots, with the long context.
// The created pilot's tier says which, and the connector makes it in that tier.
//
// Nothing here is a privacy rule: a pilot bound to a user whose account no longer opts in (or did not:
// a connector that ignored the target) serves science only, as any pilot does (pilotScienceOnly).
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	// chatUnsentWindow: a chat pilot not taken this long after its creation stops counting as headroom
	// while another target host has no chat pilot, and is cancelled. A host that is on asks the
	// scheduler at least hourly (the BOINC project's next_rpc_delay); with half an hour on top, one that
	// did not take it is off or has its GPU busy.
	chatUnsentWindow = 90 * time.Minute
	// chatHostDays: a host is a chat pilot's target only if one of its pilots connected this recently.
	chatHostDays = 30
)

// chatHost is a host a chat pilot may go to, with its chat pilots: how many have not ended, and when
// the last was made.
type chatHost struct {
	user, host string
	connected  time.Time // its last pilot's first connection
	tiers      []string  // the tiers of its pilots that connected
	open       int
	last       time.Time
}

func (h chatHost) key() string { return h.user + "\x00" + h.host }

func chatKey(p *Pilot) string { return p.TargetUser + "\x00" + p.TargetHost }

// openChatPilots lists connector's chat pilots that have not ended, oldest first.
func (s *scienceDB) openChatPilots(connector string) ([]*Pilot, error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT `+pilotCols+` FROM pilots
		WHERE connector = ? AND target_host != '' AND state != 'ended' ORDER BY created_at, id`, connector)
	if err != nil {
		return nil, s.fail("chat pilots", connector, err)
	}
	defer rows.Close()
	var out []*Pilot
	for rows.Next() {
		p, err := scanPilot(rows)
		if err != nil {
			return nil, s.fail("chat pilots", connector, err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, s.fail("chat pilots", connector, err)
	}
	return out, nil
}

// pilotHosts lists connector's hosts of users in users with a pilot that connected since, each with
// the tiers of those pilots and its chat pilots' numbers.
func (s *scienceDB) pilotHosts(connector string, users []string, since time.Time) ([]chatHost, error) {
	if len(users) == 0 {
		return nil, nil
	}
	ctx, cancel := pilotCtx()
	defer cancel()
	args := []any{connector, ptime(since)}
	for _, u := range users {
		args = append(args, u)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT ext_user, ext_host, MAX(first_connected_at), GROUP_CONCAT(DISTINCT tier) FROM pilots
		WHERE connector = ? AND first_connected_at > ? AND ext_host != '' AND ext_user IN (?`+strings.Repeat(",?", len(users)-1)+`)
		GROUP BY ext_user, ext_host`, args...)
	if err != nil {
		return nil, s.fail("chat hosts", connector, err)
	}
	var hosts []chatHost
	for rows.Next() {
		var h chatHost
		var t, tiers string
		if err := rows.Scan(&h.user, &h.host, &t, &tiers); err != nil {
			rows.Close()
			return nil, s.fail("chat hosts", connector, err)
		}
		if p, err := time.Parse(pilotTimeFmt, t); err == nil {
			h.connected = p
		}
		h.tiers = strings.Split(tiers, ",") // tier names have no comma (protocol.ValidTierName)
		hosts = append(hosts, h)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, s.fail("chat hosts", connector, err)
	}
	stats, err := s.db.QueryContext(ctx, `SELECT target_user, target_host, SUM(state != 'ended'), MAX(created_at) FROM pilots
		WHERE connector = ? AND target_host != '' GROUP BY target_user, target_host`, connector)
	if err != nil {
		return nil, s.fail("chat hosts", connector, err)
	}
	defer stats.Close()
	at := map[string]int{}
	for i, h := range hosts {
		at[h.key()] = i
	}
	for stats.Next() {
		var h chatHost
		var last string
		if err := stats.Scan(&h.user, &h.host, &h.open, &last); err != nil {
			return nil, s.fail("chat hosts", connector, err)
		}
		if i, ok := at[h.key()]; ok {
			hosts[i].open = h.open
			if p, err := time.Parse(pilotTimeFmt, last); err == nil {
				hosts[i].last = p
			}
		}
	}
	return hosts, stats.Err()
}

// chatHosts is what a chat pilot of c may go to now: the number of accounts whose pilots may serve
// chat (pilotChatUsers), and their users' hosts that ran a pilot lately and are not held. None while
// c's pilots serve science only.
func chatHosts(g *Gateway, c *connector, now time.Time) (int, []chatHost, error) {
	if !c.PilotsChatEnabled || g.accounts == nil {
		return 0, nil, nil
	}
	n, users := g.accounts.pilotChatUsers(c.ID, c.noChat, g.chatRulesOn())
	hosts, err := g.sci.pilotHosts(c.ID, users, now.Add(-chatHostDays*24*time.Hour))
	if err != nil {
		return 0, nil, err
	}
	hosts = slices.DeleteFunc(hosts, func(h chatHost) bool {
		_, held := heldHost(g, c.ID, h.user, h.host, now)
		return held || !c.ranFirstFamily(h)
	})
	return n, hosts, nil
}

// ranFirstFamily reports whether host h may run a chat pilot, which is of c's first family: some pilot of
// it was of a first-family tier, of no tier or of one c no longer has. A host that ran only another
// family's tiers (a smaller card, test applications) is left out.
func (c *connector) ranFirstFamily(h chatHost) bool {
	if c.nfam <= 1 {
		return true
	}
	for _, name := range h.tiers {
		if i := slices.IndexFunc(c.tiers, func(t PilotTier) bool { return t.Name == name }); i < 0 || c.fam[i] == 0 {
			return true
		}
	}
	return false
}

// pickChatHost picks the target of a new chat pilot of c (see the file's comment), or fails with 409
// when there is none.
func pickChatHost(g *Gateway, c *connector, now time.Time) (chatHost, error) {
	_, hosts, err := chatHosts(g, c, now)
	if err != nil {
		return chatHost{}, err
	}
	if len(hosts) == 0 {
		return chatHost{}, terr(http.StatusConflict,
			"no chat pilot now: no host of an account that chose science, chat and API ran a pilot in the last %d days", chatHostDays)
	}
	return slices.MinFunc(hosts, func(a, b chatHost) int {
		switch {
		case a.open != b.open:
			return a.open - b.open
		case !a.last.Equal(b.last):
			return a.last.Compare(b.last)
		case !a.connected.Equal(b.connected):
			return b.connected.Compare(a.connected) // the one seen last first
		}
		return strings.Compare(a.key(), b.key())
	}), nil
}

// chatTier is the tier of a new chat pilot of c for host h when the connector asked for tier: the largest
// of c's first family's tiers that one of h's pilots connected with (its card ran that tier's model: a
// pilot connects only after its own check of the card), if larger than the one asked for. A tier c no
// longer has, or "" (a pilot from before tiers), says nothing about the card.
func (c *connector) chatTier(h chatHost, tier string) string {
	best := slices.IndexFunc(c.tiers, func(t PilotTier) bool { return t.Name == tier })
	for _, name := range h.tiers {
		// Only the first family's tiers: a chat pilot serves the network's ordinary roles.
		if i := slices.IndexFunc(c.tiers, func(t PilotTier) bool { return t.Name == name }); i > best && c.fam[i] == 0 {
			best = i
		}
	}
	if best < 0 {
		return tier
	}
	return c.tiers[best].Name
}

// pilotUnconnectedAt reports whether p is bound and has not connected pilotConnectWindow after its bind
// (pilotCounts' pilotUnconnected).
func pilotUnconnectedAt(p *Pilot, now time.Time) bool {
	return p.State == PilotBound && p.Bound != nil && !p.Bound.After(now.Add(-pilotConnectWindow))
}

// chatPlan decides, for c's open chat pilots (oldest first) and the hosts a chat pilot may go to now,
// which pilots count toward a chat target of target and which unsent ones to cancel:
//   - one whose target may no longer have one (its user opted out, the terms, no_chat_users, chat off,
//     a hold) counts for nothing, and is cancelled while unsent;
//   - one unsent for chatUnsentWindow is cancelled while some such host has no chat pilot;
//   - one bound that never connected (pilotUnconnectedAt) counts for nothing;
//   - the rest count, and the oldest unsent ones beyond the target are cancelled: a chat pilot waits for
//     one host, so the one that waited longest is the least likely to be taken.
func chatPlan(open []*Pilot, hosts []chatHost, target int, now time.Time) (supply int, cancel []string) {
	cancel = []string{} // the answer lists none as [], not null
	ok, busy := map[string]bool{}, map[string]bool{}
	for _, h := range hosts {
		ok[h.key()] = true
	}
	for _, p := range open {
		busy[chatKey(p)] = true
	}
	free := slices.ContainsFunc(hosts, func(h chatHost) bool { return !busy[h.key()] })
	var unsent []string // counted, oldest first
	for _, p := range open {
		switch {
		case !ok[chatKey(p)]:
			if p.State == PilotCreated {
				cancel = append(cancel, p.ID)
			}
		case p.State == PilotCreated && free && now.Sub(p.Created) >= chatUnsentWindow:
			cancel = append(cancel, p.ID)
		case pilotUnconnectedAt(p, now):
		default:
			supply++
			if p.State == PilotCreated {
				unsent = append(unsent, p.ID)
			}
		}
	}
	for i := 0; supply > target && i < len(unsent); i++ {
		cancel = append(cancel, unsent[i])
		supply--
	}
	return supply, cancel
}
