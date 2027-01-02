// Pilots as nodes (connector.go): authenticating a pilot's connection, the rules that decide what
// it may serve, its metering into the pilot record, and the sweeps that end it.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/protocol"
)

// tierAlias is the model name the node's tier called name answers under (node/setup tiers.json, whose
// tier names are unique across families), or false for a name that is no node tier.
func tierAlias(name string) (string, bool) {
	for _, t := range setup.AllTiers {
		if t.Name == name {
			return t.Alias, true
		}
	}
	return "", false
}

// nodeTierOf is the node's tier a pilot of connector c's tier runs: the tier's node_tier, else its name.
func nodeTierOf(c *connector, tier string) string {
	if c != nil {
		if pt, ok := c.tier(tier); ok && pt.NodeTier != "" {
			return pt.NodeTier
		}
	}
	return tier
}

// pilotModelRefusal is why a pilot of the node's tier may not announce models, or "". A pilot serves its tier's
// one model under the tier's model name (node/pilot announces exactly that), and its answers are
// priced by the name it announces (credit.go): a pilot of a small tier announcing a larger tier's
// name would earn that tier's rate. A tier the node's tiers do not know (or none, a connector without
// tiers) has no name to hold the pilot to.
func pilotModelRefusal(tier string, models []protocol.ModelInfo) string {
	alias, ok := tierAlias(tier)
	if !ok {
		return ""
	}
	if len(models) != 1 || models[0].Name != alias {
		return fmt.Sprintf("a %s pilot announces its tier's model %s alone", tier, alias)
	}
	return ""
}

// pilotLogin is a pilot's credential resolved for a connection.
type pilotLogin struct {
	tok         NodeToken // operator: its account's pseudonym; node id: the pilot id
	account     string
	pilot       *Pilot
	conn        *connector
	first       time.Time // its account's probation start
	scienceOnly bool
	byChoice    bool // science only by its account's choice alone (pilotByChoice)
}

// pilotScienceOnly reports whether a pilot of connector c's user serves science only (connector.go):
// unless its account opted in (chatOn), c lets its pilots serve chat and the user is not in no_chat_users.
func pilotScienceOnly(c *connector, user string, chatOn bool) bool {
	return c.noChat[user] || !chatOn || !c.PilotsChatEnabled
}

// pilotByChoice reports whether such a pilot serves science only by its account's choice alone: c and
// no_chat_users would let it serve chat (route.anyServe looks past that choice, as for nodes).
func pilotByChoice(c *connector, user string, chatOn bool) bool {
	return !chatOn && !c.noChat[user] && c.PilotsChatEnabled
}

// authPilot resolves a pilot credential. A pilot connects only once bound, before its deadline,
// while its connector exists and its account may run pilots; status and reason say why not.
func (g *Gateway) authPilot(cred string) (*pilotLogin, int, string) {
	if _, ok := splitPilotCredential(cred); !ok || g.sci == nil || g.accounts == nil {
		return nil, http.StatusUnauthorized, "unknown node token"
	}
	p, err := g.sci.pilotByCredential(keyHash(cred))
	if err == errNoPilot {
		return nil, http.StatusUnauthorized, "unknown node token"
	}
	if err != nil {
		return nil, http.StatusServiceUnavailable, "pilot records unavailable, try again"
	}
	c := g.connector(p.Connector)
	now := g.pilotNow()
	switch {
	case c == nil:
		return nil, http.StatusUnauthorized, "unknown node token"
	case p.State == PilotEnded || !now.Before(p.Deadline):
		return nil, http.StatusUnauthorized, "this pilot has ended"
	case p.State == PilotCreated:
		// Held until the connector names who runs it: the node agent retries within seconds.
		return nil, http.StatusConflict, "pilot not bound yet"
	}
	if h, held := heldHost(g, c.ID, p.User, p.Host, now); held { // hostholds.go
		endHeldPilot(g, c, p.ID, heldWhy(h), now)
		return nil, http.StatusUnauthorized, "this pilot has ended"
	}
	first, chatOn, live := g.accounts.pilotAccountState(p.account, p.Connector, p.User)
	if !live {
		return nil, http.StatusForbidden, "this pilot's account is closed"
	}
	// Never its account's own node (route.own): the gateway cannot tell which machine holds a
	// credential, and one copied in transit must not receive personal data.
	tok := NodeToken{Operator: g.pseudonym(p.account), NodeID: p.ID}
	return &pilotLogin{tok: tok, account: p.account, pilot: p, conn: c, first: first,
		scienceOnly: pilotScienceOnly(c, p.User, chatOn), byChoice: pilotByChoice(c, p.User, chatOn)}, 0, ""
}

// pilotReasons are the close reasons a pilot sends (protocol.PilotClosePrefix and the reason) that
// its record keeps; any other text from the node is never stored or logged.
var pilotReasons = map[string]bool{
	protocol.PilotClosePrefix + protocol.PilotReasonTime:    true,
	protocol.PilotClosePrefix + protocol.PilotReasonIdle:    true,
	protocol.PilotClosePrefix + protocol.PilotReasonEngine:  true,
	protocol.PilotClosePrefix + protocol.PilotReasonSigterm: true,
}

// pilotClose is the reason in a pilot's close frame (err from its read loop): one of pilotReasons,
// "closed" for another close frame, "connection lost" without one.
func pilotClose(err error) string {
	var ce websocket.CloseError
	switch {
	case !errors.As(err, &ce):
		return "connection lost"
	case pilotReasons[ce.Reason]:
		return ce.Reason
	}
	return "closed"
}

// connectedPilotsOn lists the connected pilots of connector bound to host or (user not "") to user.
func connectedPilotsOn(g *Gateway, connector, host, user string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for _, n := range g.node {
		if n.pilot != "" && n.connector == connector && ((host != "" && n.extHost == host) || (user != "" && n.extUser == user)) {
			out = append(out, n.pilot)
		}
	}
	return out
}

// dropPilot closes connector's pilot id's connection, if it has one.
func (g *Gateway) dropPilot(connector, id, why string) {
	g.mu.Lock()
	n := g.node[id]
	g.mu.Unlock()
	if n != nil && n.pilot == id && n.connector == connector && n.conn != nil { // as in sweepNodes
		n.conn.Close(websocket.StatusPolicyViolation, why)
	}
}

// pilotServed meters one answer (or attempt) of pilot n into its record (relay.commit). Credit
// follows the ledger's rules: none for self-served, failed, blocked or undelivered answers.
func (g *Gateway) pilotServed(n *nodeConn, rec *usageRecord) {
	ok := rec.Outcome == "ok" || rec.Outcome == "cancelled" || rec.Outcome == outcomePreempted
	u := pilotUse{ok: ok, selfServed: rec.SelfServed}
	if rec.Tokens != nil {
		u.tokens = *rec.Tokens
	}
	if ok && !rec.SelfServed {
		u.credit = rec.Credit
	}
	perPilot, perDay := 0.0, 0.0
	if c := g.connector(n.connector); c != nil {
		perPilot, perDay = c.maxCredit()
	}
	capped, err := g.sci.meterPilot(n.pilot, n.account, u, perPilot, perDay, rec.Time)
	if err != nil {
		g.log.Error("pilot answer not metered", "pilot", n.pilot, "err", err)
	}
	// Once per connection (a pilot has one at a time, and rarely more than one): the later answers
	// of a capped pilot are capped too, and its record has the total (metered against credit).
	if capped.which != "" && capped.dropped > 0 && n.capLogged.CompareAndSwap(false, true) {
		g.log.Info("pilot credit capped", "pilot", n.pilot, "cap", capped.which, "limit", capped.limit, "dropped", capped.dropped)
	}
}

// withholdPilotCredit withholds a pilot's credit (final 0) for reason: a guard held it, or the model
// check (to come) found it serving another model; that check calls this when it is built.
func (g *Gateway) withholdPilotCredit(id, reason string) {
	if g.sci == nil || !validPilotID(id) {
		return
	}
	if err := g.sci.withholdPilot(id, reason); err != nil {
		// The hold itself still withholds it: the credit endpoint reads the node's hold too.
		g.log.Error("PILOT CREDIT NOT WITHHELD in its record; its hold withholds it", "pilot", id, "reason", reason, "err", err)
		return
	}
	g.log.Warn("pilot credit withheld", "pilot", id, "reason", reason)
}

// sweepPilots ends pilots past their deadline (dropping their connections) and marks the
// connected ones as seen, so that a restart counts their serve time.
func (g *Gateway) sweepPilots() {
	now := g.pilotNow()
	if err := g.sci.expirePilots(now); err != nil {
		return
	}
	var ids []string
	var late []*nodeConn
	g.mu.Lock()
	for _, n := range g.node {
		if n.pilot == "" {
			continue
		}
		if !now.Before(n.deadline) {
			late = append(late, n)
		} else {
			ids = append(ids, n.pilot)
		}
	}
	g.mu.Unlock()
	for _, n := range late {
		if n.conn != nil { // as in sweepNodes
			n.conn.Close(websocket.StatusPolicyViolation, "pilot deadline passed")
		}
	}
	g.sci.pilotsSeen(ids, now)
}
