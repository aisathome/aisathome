// Chat pilots: the connector's pilots kept for people's requests (chat_headroom), each for one connector
// user whose account chose science, chat and API for its machines.
//
// A pilot serves chat, agents and API calls only on a machine whose account opted in (connector.go), but
// the connector cannot tell which machine takes an ordinary pilot: the BOINC scheduler sends it to any
// host whose card fits. Headroom made of ordinary pilots therefore lands on science-only volunteers too,
// where it serves no chat and only takes their GPU. So the headroom is made of chat pilots instead:
//
//	POST /v1/connectors/{id}/pilots {"deadline", "tier", "chat": true}
//
// picks a target user (pickChatUser) among the opted-in accounts' users of the connector and records it
// on the pilot (target_user). The connector must hand the pilot to that user's machines only (the BOINC
// bridge: create_work --target_user, BOINC's assigned work), and the demand counts these pilots apart
// from the others (chatPlan, in connector_demand.go): they cover the chat headroom and nothing else, and
// their unsent ones are not in unsent_buffer (chat_headroom bounds them).
//
// The pick spreads the pilots: a user with fewer open chat pilots first, then the one whose last chat
// pilot is oldest (never: first), then by id. A chat pilot nobody took within chatUnsentWindow, while
// another opted-in user has none, is cancelled (its user's machines may be off), and the next goes to
// that other user.
//
// Nothing here is a privacy rule: a pilot bound to a user whose account no longer opts in (or did not:
// a connector that ignored the target) serves science only, as any pilot does (pilotScienceOnly).
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"net/http"
	"slices"
	"time"
)

// chatUnsentWindow: a chat pilot not taken this long after its creation stops counting as headroom
// while another opted-in user has no chat pilot, and is cancelled. Its user's machines ask the
// scheduler at least hourly (the BOINC project's next_rpc_delay) when they are on; with half an hour on
// top, one that did not take it is off or has its GPU busy.
const chatUnsentWindow = 90 * time.Minute

// chatTargetStat is one target user's chat pilots: how many have not ended, and when the last was made.
type chatTargetStat struct {
	open int
	last time.Time
}

// openChatPilots lists connector's chat pilots that have not ended, oldest first.
func (s *scienceDB) openChatPilots(connector string) ([]*Pilot, error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT `+pilotCols+` FROM pilots
		WHERE connector = ? AND target_user != '' AND state != 'ended' ORDER BY created_at, id LIMIT ?`, connector, pilotListMax)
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

// chatTargets returns, per target user of connector's chat pilots, how many have not ended and when the
// last was created.
func (s *scienceDB) chatTargets(connector string) (map[string]chatTargetStat, error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT target_user, SUM(state != 'ended'), MAX(created_at) FROM pilots
		WHERE connector = ? AND target_user != '' GROUP BY target_user`, connector)
	if err != nil {
		return nil, s.fail("chat targets", connector, err)
	}
	defer rows.Close()
	out := map[string]chatTargetStat{}
	for rows.Next() {
		var user, last string
		var open int
		if err := rows.Scan(&user, &open, &last); err != nil {
			return nil, s.fail("chat targets", connector, err)
		}
		st := chatTargetStat{open: open}
		if t, err := time.Parse(pilotTimeFmt, last); err == nil {
			st.last = t
		}
		out[user] = st
	}
	if err := rows.Err(); err != nil {
		return nil, s.fail("chat targets", connector, err)
	}
	return out, nil
}

// chatUsers is c's connector users that a chat pilot may go to now: those of accounts whose pilots may
// serve chat (pilotChatUsers), none while c's pilots serve science only.
func chatUsers(g *Gateway, c *connector) (int, []string) {
	if !c.PilotsChatEnabled || g.accounts == nil {
		return 0, nil
	}
	return g.accounts.pilotChatUsers(c.ID, c.noChat, g.chatRulesOn())
}

// pickChatUser picks the target user of a new chat pilot of c (see the file's comment), or fails with
// 409 when no user may have one.
func pickChatUser(g *Gateway, c *connector) (string, error) {
	_, users := chatUsers(g, c)
	if len(users) == 0 {
		return "", terr(http.StatusConflict, "no chat pilot now: no account with a user of this connector chose science, chat and API")
	}
	stats, err := g.sci.chatTargets(c.ID)
	if err != nil {
		return "", err
	}
	return slices.MinFunc(users, func(a, b string) int {
		sa, sb := stats[a], stats[b]
		switch {
		case sa.open != sb.open:
			return sa.open - sb.open
		case !sa.last.Equal(sb.last):
			return sa.last.Compare(sb.last)
		}
		return 0 // users is sorted and MinFunc keeps the first of equals
	}), nil
}

// pilotUnconnectedAt reports whether p is bound and has not connected pilotConnectWindow after its bind
// (pilotCounts' pilotUnconnected).
func pilotUnconnectedAt(p *Pilot, now time.Time) bool {
	return p.State == PilotBound && p.Bound != nil && !p.Bound.After(now.Add(-pilotConnectWindow))
}

// chatPlan decides, for c's open chat pilots (oldest first) and the users a chat pilot may go to now,
// which pilots count toward a chat target of target and which unsent ones to cancel:
//   - one whose target user may no longer have one (opted out, terms, no_chat_users, chat off) counts
//     for nothing, and is cancelled while unsent;
//   - one unsent for chatUnsentWindow is cancelled while some such user has no chat pilot;
//   - one bound that never connected (pilotUnconnectedAt) counts for nothing;
//   - the rest count, and the oldest unsent ones beyond the target are cancelled: a chat pilot waits for
//     one user's machines, so the one that waited longest is the least likely to be taken.
func chatPlan(open []*Pilot, users []string, target int, now time.Time) (supply int, cancel []string) {
	cancel = []string{} // the answer lists none as [], not null
	busy := map[string]bool{}
	for _, p := range open {
		busy[p.TargetUser] = true
	}
	free := slices.ContainsFunc(users, func(u string) bool { return !busy[u] })
	var unsent []string // counted, oldest first
	for _, p := range open {
		switch {
		case !slices.Contains(users, p.TargetUser):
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
