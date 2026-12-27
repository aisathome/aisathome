// Self-registered nodes: signed-in accounts create node tokens on the account
// page, and the gateway routes chats to their nodes as untrusted volunteers. Every node is untrusted,
// config tokens' too (since 2026-11-20); only an account's own nodes may get its
// personal data (routing.go).
//
// A node token is "nt-<node id>.<secret>": the gateway assigns the id ("n-<8 hex>"), so a
// node needs only its token, and the id cannot be chosen or squatted. Only a SHA-256 hash of
// the token is stored, in the accounts file. Revoking a token, banning its account or
// pausing its node takes effect within seconds (sweepNodes), without a restart.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/coder/websocket"

	"github.com/aisathome/aisathome/gateway/internal/guard"
	"github.com/aisathome/aisathome/gateway/internal/privacy"
	"github.com/aisathome/aisathome/protocol"
)

// Limits on self-registered nodes.
const (
	// DefaultMaxNodes and DefaultMaxNodesPerAccount apply unless the accounts file says
	// otherwise. Since 2026-10-22: 25, 10 and 10 per address, up from 10, 3 and 3. The share
	// cap (overShareLocked) limits how much of the traffic one operator sees, however many
	// nodes it has; low node limits only kept volunteers with several GPUs out.
	DefaultMaxNodes           = 25 // node tokens over all accounts
	DefaultMaxNodesPerAccount = 10 // node tokens per account
	maxNodesPerIP             = 10 // connected account nodes per client address (IPv6: per /64)
	maxNodeName               = 40
)

// RoutingOwnOnly is the emergency setting: every request goes only to its sender's own nodes, so no
// stranger's node serves anything (science neither: a project has no nodes of its own).
// routingTrustedOnly is its name before trusted nodes were removed (2026-11-20), still read from an
// accounts file: it sent every request to trusted nodes only, which with none means the same now.
const (
	RoutingOwnOnly     = "own-only"
	routingTrustedOnly = "trusted-only"
)

// setOwnOnly records the emergency setting as read now (routeFor, sweepNodes), for requests that wait
// (route.ownOnly); turned off, they look for a node again.
func (g *Gateway) setOwnOnly(on bool) {
	if g.ownOnlyNow.Swap(on) && !on {
		g.signal()
	}
}

// OwnOnly reports whether the emergency setting is on.
func (s AccountSettings) OwnOnly() bool {
	return s.Routing == RoutingOwnOnly || s.Routing == routingTrustedOnly
}

// Node preferences of an account, for its own chat and API requests.
const (
	NodePrefOwn  = ""     // prefer my own nodes, then any (the default)
	NodePrefOnly = "only" // only my own nodes
	NodePrefAny  = "any"  // no preference
)

// AccountNode is a node token of an account; only its hash is stored.
type AccountNode struct {
	ID      string    `json:"id"`             // "n-<8 hex>", assigned by the gateway
	Name    string    `json:"name,omitempty"` // the volunteer's label, shown only to them and the operator
	Hash    string    `json:"sha256"`
	Prefix  string    `json:"prefix"`
	Created time.Time `json:"created"`
	// Via says how the node came: ViaNodeLink (approved on /link, nodelink.go), or "" (the account page's
	// "Add a node").
	Via string `json:"via,omitempty"`
	// Confirmed is when the account confirmed on its account page that a linked node is its own machine
	// ("This is my machine"). Until then a linked node is not the account's own node (unconfirmed).
	Confirmed *time.Time `json:"confirmed,omitempty"`
	// LastSeen is when a node without an account (anon.go) was last connected, for its retention.
	LastSeen *time.Time `json:"last_seen,omitempty"`
	// Connected: the node has connected at least once (funnel.go), so a reconnect is not a first
	// connection. A flag, not a time.
	Connected bool `json:"connected,omitempty"`
	// Test: the operator marked it as one of the project's own test or development nodes (`accounts
	// node-test`): its answers earn no credit (grantCredit), whatever build it runs. Never the node's own
	// word: its reported version says nothing about whose machine it is.
	Test *NodeTest `json:"test,omitempty"`
}

// NodeTest is the operator's mark of a test node: when, and why.
type NodeTest struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason,omitempty"` // the operator's note, e.g. "staging box"
}

// nodeTestReasonMax bounds a test node's reason.
const nodeTestReasonMax = 200

// SetTestNode marks an account's node as a test node (on), with the operator's reason, or clears the
// mark (operator). It reports whether anything changed: marking a marked node again only updates its
// reason. A pilot is not an account's node: its id is its task's, new with every task.
func (s *AccountStore) SetTestNode(nodeID string, on bool, reason string, now time.Time) (changed bool, err error) {
	reason = strings.TrimSpace(reason)
	switch {
	case len(reason) > nodeTestReasonMax:
		return false, fmt.Errorf("the reason is longer than %d bytes", nodeTestReasonMax)
	case strings.IndexFunc(reason, unicode.IsControl) >= 0:
		return false, errors.New("the reason has a control character")
	case validPilotID(nodeID):
		return false, errors.New("a pilot's id changes with every task: only an account's node can be marked")
	}
	err = s.update(func(f *AccountsFile) error {
		for _, a := range f.Accounts {
			for i := range a.Nodes {
				n := &a.Nodes[i]
				if n.ID != nodeID {
					continue
				}
				switch {
				case !on && n.Test == nil:
					return fmt.Errorf("node %s is not a test node", nodeID)
				case !on:
					n.Test = nil
				case n.Test == nil:
					n.Test = &NodeTest{At: now.UTC(), Reason: reason}
				case n.Test.Reason == reason:
					return nil
				default:
					n.Test = &NodeTest{At: n.Test.At, Reason: reason}
				}
				changed = true
				return nil
			}
		}
		return fmt.Errorf("no node %s", nodeID)
	})
	return changed, err
}

// unconfirmed reports whether n came by a link (a code someone may have sent the account's owner) and
// its owner has not yet confirmed that it is their machine. Such a node is not the account's own: it gets
// none of the account's personal data, and serves the account's requests only as a stranger's node would
// (route.own).
func (n AccountNode) unconfirmed() bool { return n.Via == ViaNodeLink && n.Confirmed == nil }

// NodeHold records a node stopped by a guard (internal/guard). It gets no requests until the
// operator clears it (`accounts node-clear`).
type NodeHold struct {
	Node     string `json:"node"`
	Operator string `json:"operator"` // the account's pseudonym, or the config token's operator
	Rule     string `json:"rule"`     // which guard fired, e.g. "download-and-execute"
	// Reason says which pattern of the rule fired, in the guard's own fixed words (guardRules),
	// e.g. "netcat sending a file to a host and port": nothing of the request or the answer.
	// Empty in holds recorded before it existed.
	Reason string    `json:"reason,omitempty"`
	At     time.Time `json:"at"`
	Req    string    `json:"req,omitempty"` // the request whose answer was stopped (its usage record)
	// Evidence is what matched in the node's answer (guard_evidence.go): a fragment, secrets
	// redacted, never the request. Dropped EvidenceKeep after At; the hold stays.
	Evidence *GuardEvidence `json:"evidence,omitempty"`
	// hosts are the connector host and user holds a pilot's hold makes (hostholds.go), written with it
	// in the same change of the file (and retried with it); not part of the record.
	hosts []HostHold
}

type nodeRef struct {
	acct *Account
	node *AccountNode
}

//lint:file-ignore ST1005 errNodesClosed and errNetworkFull are the sentences a person is shown as they are, not text that is wrapped in another error.

var (
	errNodesClosed = errors.New("New nodes are not being accepted right now. Please try again later.")
	errNetworkFull = errors.New("The network is full for now: no new nodes are being added. Please try again later.")
)

// splitNodeToken returns the node id of a node token with an id the gateway assigns
// (protocol.SplitNodeToken) and a secret of at least protocol.SecretMinLen characters.
func splitNodeToken(token string) (id string, ok bool) {
	id, secret, ok := protocol.SplitNodeToken(token)
	return id, ok && len(secret) >= protocol.SecretMinLen
}

// validNodeID reports whether id has a form the gateway assigns: "n-" (an account's node) or "a-" (a node
// without an account, anon.go), and 8 hex digits (protocol.ValidNodeID).
func validNodeID(id string) bool { return protocol.ValidNodeID(id) }

func newNodeToken(id string) (string, error) { return protocol.NewNodeToken(id) }

// cleanNodeName keeps a label short and printable.
func cleanNodeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > maxNodeName {
		s = string(r[:maxNodeName])
	}
	return s
}

// nodeCount counts node tokens over all accounts; nodes without an account have their own pool
// (anonCount).
func (f *AccountsFile) nodeCount() int {
	n := 0
	for _, a := range f.Accounts {
		if !isAnon(a.ID) {
			n += len(a.Nodes)
		}
	}
	return n
}

// MaxNodesOrDefault is the limit on node tokens over all accounts.
func (s AccountSettings) MaxNodesOrDefault() int {
	if s.MaxNodes > 0 {
		return s.MaxNodes
	}
	return DefaultMaxNodes
}

// MaxNodesPerAccountOrDefault is the limit on node tokens per account.
func (s AccountSettings) MaxNodesPerAccountOrDefault() int {
	if s.MaxNodesPerAccount > 0 {
		return s.MaxNodesPerAccount
	}
	return DefaultMaxNodesPerAccount
}

// nodeIDUsed reports whether id belongs, or belonged, to a node (ids are never reused, so
// a pause record or log line always means one node).
func (f *AccountsFile) nodeIDUsed(id string) bool {
	for _, a := range f.Accounts {
		for _, n := range a.Nodes {
			if n.ID == id {
				return true
			}
		}
	}
	for _, p := range f.NodeHolds {
		if p.Node == id {
			return true
		}
	}
	return false
}

// AddNode creates a node token for an active account and returns it (shown once) and the
// node id. valid checks the form's one-time token against NodeSeq, as AddKey does.
func (s *AccountStore) AddNode(id, name string, now time.Time, valid func(seq int) bool) (token, nodeID string, err error) {
	token, nodeID, _, err = s.addNode(id, name, now, valid, false)
	return token, nodeID, err
}

// addNode is AddNode; with terms (the form showed the line that creating the node accepts the current
// operator terms) it records that acceptance in the same write, as chooseOnNodeCreate does
// (chatrules.go), and reports whether it did.
func (s *AccountStore) addNode(id, name string, now time.Time, valid func(seq int) bool, terms bool) (token, nodeID string, recorded bool, err error) {
	return s.addNodeVia(id, name, now, valid, terms, "")
}

// addNodeVia is addNode for a node that came by via (AccountNode.Via): ViaNodeLink for an approved link,
// whose acceptance of the operator terms, if it records one, says so (ViaNodeLinked).
func (s *AccountStore) addNodeVia(id, name string, now time.Time, valid func(seq int) bool, terms bool, via string) (token, nodeID string, recorded bool, err error) {
	return s.addNodeChoosing(id, name, now, valid, terms, terms, via)
}

// addNodeChoosing is addNodeVia, where line says the form showed the line that creating the node chooses
// chat and API, and accept that the line named the operator terms too (the chat rules on): with line alone
// (chat_rules_off) it chooses chat and records no acceptance (Account.chooseOnNodeCreate).
func (s *AccountStore) addNodeChoosing(id, name string, now time.Time, valid func(seq int) bool, line, accept bool, via string) (token, nodeID string, recorded bool, err error) {
	err = s.update(func(f *AccountsFile) error {
		a := f.find(id)
		switch {
		case a == nil || a.Status != StatusActive:
			return errors.New("only active accounts can add nodes")
		case valid != nil && !valid(a.NodeSeq):
			return errStaleForm
		case f.Settings.NodesClosed:
			return errNodesClosed
		case len(a.Nodes) >= f.Settings.MaxNodesPerAccountOrDefault():
			return fmt.Errorf("at most %d nodes per account; revoke one first", f.Settings.MaxNodesPerAccountOrDefault())
		case f.nodeCount() >= f.Settings.MaxNodesOrDefault():
			return errNetworkFull
		}
		for nodeID == "" || f.nodeIDUsed(nodeID) {
			b := make([]byte, protocol.NodeIDHexLen/2)
			rand.Read(b)
			nodeID = protocol.AccountNodeIDPrefix + hex.EncodeToString(b)
		}
		var terr error
		if token, terr = newNodeToken(nodeID); terr != nil {
			return terr
		}
		a.NodeSeq++
		t := now.UTC()
		if a.FirstNode == nil {
			a.FirstNode = &t
		}
		a.Nodes = append(a.Nodes, AccountNode{ID: nodeID, Name: cleanNodeName(name), Hash: keyHash(token),
			Prefix: token[:len(protocol.NodeTokenPrefix)+len(nodeID)+len(protocol.SecretSep)+4], Created: t, Via: via})
		how := ViaNodeCreated
		if via == ViaNodeLink {
			how = ViaNodeLinked
		}
		recorded = line && a.chooseOnNodeCreate(t, how, accept, s.terms)
		// The funnel's counts (funnel.go). A link that expires during its approval revokes the node
		// again (approveLink): rare, and it stays counted.
		d, own := f.funnelDay(t), s.isOwn(id)
		d.AccountNodes++
		if own {
			d.OwnNodes++
		}
		if via == ViaNodeLink {
			d.Links++
			if own {
				d.OwnLinks++
			}
		}
		return nil
	})
	if err != nil {
		recorded = false
	}
	return token, nodeID, recorded, err
}

// chooseOnLink records chat and API, and with accept the operator terms, for account id, which approved a
// node's link under the line that says so, once the link has the node's token (approveLink), as
// chooseOnNodeCreate does for a node made on the account page; it reports whether anything changed.
// approved is when the approval came in: a withdrawal the account made since then stands, and the
// approval's choice is not recorded over it.
func (s *AccountStore) chooseOnLink(id string, approved time.Time, accept bool) (recorded bool, err error) {
	err = s.update(func(f *AccountsFile) error {
		if a := f.find(id); a != nil && (a.TermsWithdrawn == nil || !a.TermsWithdrawn.After(approved)) {
			recorded = a.chooseOnNodeCreate(approved.UTC(), ViaNodeLinked, accept, s.terms)
		}
		return nil
	})
	return recorded && err == nil, err
}

// RevokeNode deletes a node token. account "" finds the node in any account (operator). A test node is
// not deleted until its mark is cleared: its answers still in flight would find no mark and be credited.
func (s *AccountStore) RevokeNode(account, nodeID string) error {
	return s.update(func(f *AccountsFile) error {
		for _, a := range f.Accounts {
			if account != "" && a.ID != account {
				continue
			}
			for i, n := range a.Nodes {
				if n.ID == nodeID && n.Test != nil {
					return fmt.Errorf("node %s is marked as a test node: the operator clears the mark first (accounts node-test %s off)", nodeID, nodeID)
				}
				if n.ID == nodeID {
					a.Nodes = append(a.Nodes[:i], a.Nodes[i+1:]...)
					return nil
				}
			}
		}
		return fmt.Errorf("no node %s", nodeID)
	})
}

// HoldNode stops a node until ClearNode (a guard fired on its answer).
func (s *AccountStore) HoldNode(p NodeHold) error {
	return s.update(func(f *AccountsFile) error {
		if len(p.hosts) > 0 {
			f.mergeHostHolds(p.hosts, p.At)
		}
		for _, q := range f.NodeHolds {
			if q.Node == p.Node {
				return nil
			}
		}
		f.NodeHolds = append(f.NodeHolds, p)
		return nil
	})
}

// ClearNode lets a held node serve again (operator).
func (s *AccountStore) ClearNode(nodeID string) error {
	_, err := s.clearHold(nodeID, time.Time{})
	return err
}

// errHoldChanged: the node's hold is not the one the operator saw (cleared and held again since).
var errHoldChanged = errors.New("this node's hold changed since the page was loaded: reload it and look again")

// clearHold is ClearNode returning the hold it lifted; with a non-zero at only the hold made
// then, the one the operator saw (the ops page), so a newer hold is never cleared unseen. A pilot's
// clear also lifts the host and user holds its hold made (hostholds.go); a pilot with only those
// left (its own hold cleared before) is cleared too.
func (s *AccountStore) clearHold(nodeID string, at time.Time) (NodeHold, error) {
	var lifted NodeHold
	err := s.update(func(f *AccountsFile) error {
		for i, p := range f.NodeHolds {
			if p.Node == nodeID {
				if !at.IsZero() && !p.At.Equal(at) {
					return errHoldChanged
				}
				lifted = p
				f.NodeHolds = append(f.NodeHolds[:i], f.NodeHolds[i+1:]...)
				f.HostHolds = slices.DeleteFunc(f.HostHolds, func(h HostHold) bool { return h.Pilot == nodeID })
				return nil
			}
		}
		if n := len(f.HostHolds); at.IsZero() && validPilotID(nodeID) {
			if f.HostHolds = slices.DeleteFunc(f.HostHolds, func(h HostHold) bool { return h.Pilot == nodeID }); len(f.HostHolds) < n {
				return nil
			}
		}
		return fmt.Errorf("node %s is not held in the accounts file (a hold the gateway could not write "+
			"yet is written within seconds once the file is writable: then clear it)", nodeID)
	})
	return lifted, err
}

// SetNodePref sets an account's node preference.
func (s *AccountStore) SetNodePref(id, pref string) error {
	if pref != NodePrefOwn && pref != NodePrefOnly && pref != NodePrefAny {
		return errors.New("unknown node preference")
	}
	return s.update(func(f *AccountsFile) error {
		a := f.find(id)
		if a == nil || a.Status != StatusActive {
			return errors.New("only active accounts can set this")
		}
		a.NodePref, a.PrefFromKeys = pref, false
		return nil
	})
}

// nodeToken returns the account and node id that token belongs to: an active account's, or a node
// without an account's (anon.go).
func (s *AccountStore) nodeToken(token string) (account, nodeID string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, found := s.byNode[keyHash(token)]
	if !found || !r.acct.nodesWork() {
		return "", "", false
	}
	return r.acct.ID, r.node.ID, true
}

// nodeLive reports whether the node token with hash still exists for an active account (or a node without
// an account), when that account's probation started, and whether the node is a linked one its owner has
// not confirmed yet.
func (s *AccountStore) nodeLive(tokenHash string) (first time.Time, unconfirmed, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, found := s.byNode[tokenHash]
	if !found || !r.acct.nodesWork() {
		return time.Time{}, false, false
	}
	if r.acct.FirstNode != nil {
		first = *r.acct.FirstNode
	}
	return first, r.node.unconfirmed(), true
}

// ConfirmNode records that account id confirmed its linked node nodeID as its own machine (once; a second
// confirmation keeps the first time).
func (s *AccountStore) ConfirmNode(id, nodeID string, now time.Time) error {
	return s.update(func(f *AccountsFile) error {
		a := f.find(id)
		if a == nil || a.Status != StatusActive {
			return errors.New("only active accounts can confirm nodes")
		}
		for i := range a.Nodes {
			if n := &a.Nodes[i]; n.ID == nodeID {
				if n.Confirmed == nil {
					t := now.UTC()
					n.Confirmed = &t
				}
				return nil
			}
		}
		return fmt.Errorf("no node %s", nodeID)
	})
}

// confirmedNodes reports whether account id has registered nodes that are its own (not a linked node
// waiting for its owner's confirmation).
func (s *AccountStore) confirmedNodes(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.f.find(id); a != nil {
		for _, n := range a.Nodes {
			if !n.unconfirmed() {
				return true
			}
		}
	}
	return false
}

// isHeld reports whether a guard holds the node.
func (s *AccountStore) isHeld(nodeID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.held[nodeID]
}

// NodeHolds returns a copy of the holds in the accounts file, evidence included.
func (s *AccountStore) NodeHolds() []NodeHold {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := slices.Clone(s.f.NodeHolds)
	for i := range l {
		if e := l[i].Evidence; e != nil {
			c := *e
			l[i].Evidence = &c
		}
	}
	return l
}

// nodeTotal counts node tokens over all accounts.
func (s *AccountStore) nodeTotal() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.f.nodeCount()
}

// Settings returns the operator's switches.
func (s *AccountStore) Settings() AccountSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.f.Settings
}

// nodePref returns an account's node preference.
func (s *AccountStore) nodePref(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.f.find(id); a != nil {
		return a.NodePref
	}
	return NodePrefOwn
}

// ---------------------------------------------------------------- the gateway's side

// nodeAuth resolves a node token: one from the config, or an account's ("nt-...").
func (g *Gateway) nodeAuth(token string) (tok NodeToken, account string, ok bool) {
	if tok, ok = g.configToken(token); ok {
		return tok, "", true
	}
	if _, form := splitNodeToken(token); !form || g.accounts == nil {
		return NodeToken{}, "", false
	}
	account, id, ok := g.accounts.nodeToken(token) // a node without an account's too (anon.go)
	if !ok {
		return NodeToken{}, "", false
	}
	return NodeToken{Operator: g.pseudonym(account), NodeID: id}, account, true
}

// configToken looks token up among the config's node tokens.
func (rs *routingState) configToken(token string) (NodeToken, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	tok, ok := rs.tokens[token]
	return tok, ok
}

// nodesFromLocked counts connected nodes from address ip, except node id: account nodes, or with anon nodes
// without an account (they have their own limit, maxAnonPerIP). Caller holds rs.mu.
func (rs *routingState) nodesFromLocked(ip, id string, anon bool) int {
	c := 0
	for _, n := range rs.node {
		if n.account != "" && n.anon == anon && n.ip == ip && n.id != id {
			c++
		}
	}
	return c
}

// holds lists every hold on record, oldest first, the node connected or not: a hold nobody
// looked at must not vanish because the node left. A hold the accounts file has not recorded
// yet counts too.
func (g *Gateway) holds() []NodeHold {
	byNode := map[string]NodeHold{}
	if g.accounts != nil {
		for _, p := range g.unrec.list() {
			byNode[p.Node] = p
		}
		for _, p := range g.accounts.NodeHolds() {
			byNode[p.Node] = p
		}
	} else {
		g.held.Range(func(_, v any) bool {
			p := v.(NodeHold)
			byNode[p.Node] = p
			return true
		})
	}
	out := make([]NodeHold, 0, len(byNode))
	for _, p := range byNode {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.Before(out[j].At)
		}
		return out[i].Node < out[j].Node
	})
	return out
}

// nodeHeld reports whether a guard holds node id (accounts file, or memory without one). A
// hold the accounts file has not recorded yet counts too: the file alone would lift it. The
// unrecorded holds are read first: recordHolds writes a hold to the file before it drops it from
// them, so a hold moving to the file meanwhile is seen in one or the other (read the other way round,
// it could be missed in both, and a sweep would clear it). The node registry calls it with the
// routing lock held (applySweep, register): it takes only the accounts side's locks (the lock order
// at routingState).
func (g *Gateway) nodeHeld(id string) bool {
	if g.accounts != nil {
		return g.unrec.has(id) || g.accounts.isHeld(id)
	}
	_, p := g.held.Load(id)
	return p
}

// holdNode stops n after a guard fired on its answer. The log line holds no content; the record
// and the guard log keep the evidence (guard_evidence.go).
func (g *Gateway) holdNode(n *nodeConn, hit guard.Hit, reqID string) {
	msg := "guard stopped a node's answer; node held"
	switch hit.Rule {
	case ruleModelCheck:
		msg = "model check failed; node held"
	case ruleReplayCheck:
		msg = "replay check failed; node held"
	}
	g.log.Warn(msg, "node", n.id, "operator", n.operator, "rule", hit.Rule,
		"reason", hit.Why, "req", reqID)
	ev := guardEvent(n, hit, reqID, GuardHeld, time.Now().UTC())
	g.glog.add(ev)
	evidence := ev.GuardEvidence
	p := NodeHold{Node: n.id, Operator: n.operator, Rule: hit.Rule, Reason: hit.Why, At: ev.At, Req: reqID, Evidence: &evidence}
	var hc *connector
	if n.pilot != "" { // and the machine it ran on, in the same write (hostholds.go)
		p.hosts, hc = pilotHostHolds(g, n, hit.Rule, g.pilotNow())
	}
	if g.accounts != nil {
		if err := g.accounts.HoldNode(p); err != nil {
			g.log.Error("HOLD NOT RECORDED: writing the node's hold to the accounts file failed; it is held, and the "+
				"write is retried until recorded (without a state_dir a restart before then lets it serve again)", "node", n.id, "err", err)
			if !g.unrec.add(p) {
				g.log.Error("HOLD NOT RECORDED: too many unrecorded holds; every node is held until the gateway restarts",
					"max", maxUnrecorded)
			}
			g.unrec.saveLogged(g.log)
		}
	} else {
		g.held.LoadOrStore(n.id, p) // the first hold stands, as in the accounts file
	}
	if !g.markHeld(n) {
		g.press.hold(time.Now())
	}
	if n.pilot != "" {
		why := "guard: " + hit.Rule
		switch hit.Rule {
		case ruleModelCheck:
			why = "model check"
		case ruleReplayCheck:
			why = "replay check"
		}
		g.withholdPilotCredit(n.pilot, why)
		if hc != nil {
			for _, h := range p.hosts {
				g.log.Warn("connector "+h.Kind+" held", "connector", h.Connector, "id", h.ID, "rule", h.Rule, "pilot", h.Pilot, "until", h.Until)
			}
			endHostPilots(g, hc, n, hit.Rule, g.pilotNow())
		}
	}
}

// markHeld sets n's held flag, once holdNode has recorded the hold, and reports whether it was set
// already. No sweep clears the flag after this: a sweep reads the hold records with mu held, where it
// writes the flag (applySweep), and the record was written before this.
func (rs *routingState) markHeld(n *nodeConn) (was bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	was = n.routing.held
	n.routing.held = true
	return was
}

// maxUnrecorded bounds the holds kept in memory while the accounts file cannot be written.
const maxUnrecorded = 1024

// unrecordedHolds are guard holds whose write to the accounts file failed. They hold their
// node like recorded ones (sweepNodes ORs them with the file), and recordHolds retries the
// write; each is dropped only once the file has it. So a write failure never lifts a hold:
// only the operator does, with `accounts node-clear`, once the hold is in the file. With a
// state dir they are also kept in UnrecordedHoldsFile there, so a restart holds them still (the
// accounts file may refuse writes for as long as an older release runs on a newer file); without
// one a restart forgets them, which is logged loudly until they are recorded.
type unrecordedHolds struct {
	mu      sync.Mutex
	m       map[string]NodeHold
	full    bool      // more than maxUnrecorded: every node held, until restart (fail closed)
	lastLog time.Time // of the last failed retry, to log each minute rather than each try

	saveMu sync.Mutex // one save at a time, taken before mu, so the file is never an older list
	path   string     // UnrecordedHoldsFile in the state dir; "" = memory only
}

// UnrecordedHoldsFile is the file in state_dir with the guard holds the accounts file has not
// taken yet. It is there only while there are such holds.
const UnrecordedHoldsFile = "unrecorded-holds.json"

// savedHold is an unrecorded hold as the file keeps it: the hold with the host and user holds that
// are written with it.
type savedHold struct {
	NodeHold
	Hosts []HostHold `json:"hosts,omitempty"`
}

// load reads the holds a stopped gateway had not recorded. A file that cannot be read stops the
// start: its holds would otherwise be lifted unseen.
func (u *unrecordedHolds) load(path string, now time.Time) (int, error) {
	u.path = path
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var l []savedHold
	if err := json.Unmarshal(raw, &l); err != nil {
		return 0, fmt.Errorf("%s holds guard holds the accounts file never took and cannot be read (%w): "+
			"repair it, or delete it to let those nodes serve again", path, err)
	}
	for _, h := range l {
		p := h.NodeHold
		p.hosts, p.Evidence = h.Hosts, p.CurrentEvidence(now)
		u.add(p)
	}
	return len(l), nil
}

// save writes the unrecorded holds, or removes the file when there are none. Evidence older than
// EvidenceKeep is left out, as it is dropped from the accounts file.
func (u *unrecordedHolds) save(now time.Time) error {
	if u.path == "" {
		return nil
	}
	u.saveMu.Lock()
	defer u.saveMu.Unlock()
	l := u.list()
	if len(l) == 0 {
		if err := os.Remove(u.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	sort.Slice(l, func(i, j int) bool { return l[i].Node < l[j].Node })
	out := make([]savedHold, len(l))
	for i, p := range l {
		p.Evidence = p.CurrentEvidence(now)
		out[i] = savedHold{NodeHold: p, Hosts: p.hosts}
	}
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(u.path, append(raw, '\n'))
}

// add keeps p unless its node already has an unrecorded hold; false if the set is full.
func (u *unrecordedHolds) add(p NodeHold) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, ok := u.m[p.Node]; ok {
		return true
	}
	if len(u.m) >= maxUnrecorded {
		u.full = true
		return false
	}
	if u.m == nil {
		u.m = map[string]NodeHold{}
	}
	u.m[p.Node] = p
	return true
}

func (u *unrecordedHolds) has(id string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	_, ok := u.m[id]
	return ok || u.full
}

// hasExact is has without the overflow: whether node id itself has an unrecorded hold.
func (u *unrecordedHolds) hasExact(id string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	_, ok := u.m[id]
	return ok
}

// overflowed reports whether the set overflowed, so every node is held until restart.
func (u *unrecordedHolds) overflowed() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.full
}

func (u *unrecordedHolds) list() []NodeHold {
	u.mu.Lock()
	defer u.mu.Unlock()
	l := make([]NodeHold, 0, len(u.m))
	for _, p := range u.m {
		l = append(l, p)
	}
	return l
}

// recorded drops p once the file has it (not a newer hold of the same node).
func (u *unrecordedHolds) recorded(p NodeHold) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if q, ok := u.m[p.Node]; ok && q.At.Equal(p.At) && q.Rule == p.Rule {
		delete(u.m, p.Node)
	}
}

// failed reports whether a failed retry should be logged now (once a minute).
func (u *unrecordedHolds) failed(now time.Time) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if now.Sub(u.lastLog) < time.Minute {
		return false
	}
	u.lastLog = now
	return true
}

// recordHolds retries writing the unrecorded holds to the accounts file.
func (g *Gateway) recordHolds() {
	l := g.unrec.list()
	for i, p := range l {
		if err := g.accounts.HoldNode(p); err != nil {
			if g.unrec.failed(time.Now()) {
				g.log.Error("HOLD NOT RECORDED: guard holds are still not in the accounts file; their nodes stay held "+
					"(without a state_dir only until a restart)", "holds", len(l)-i, "err", err)
				g.unrec.saveLogged(g.log) // also drops evidence past its 14 days from the saved copy
			}
			return
		}
		g.unrec.recorded(p)
		g.unrec.saveLogged(g.log)
		g.log.Warn("guard hold recorded in the accounts file", "node", p.Node, "rule", p.Rule)
	}
}

// saveLogged keeps the unrecorded holds in the state dir, so that a restart holds them still, and
// logs when it cannot.
func (u *unrecordedHolds) saveLogged(log *slog.Logger) {
	if err := u.save(time.Now()); err != nil {
		log.Error("HOLD NOT RECORDED: the unrecorded guard holds could not be saved in the state dir either; "+
			"a restart now lets those nodes serve again", "file", u.path, "err", err)
	}
}

// sweepNodes applies the accounts file to connected nodes: nodes whose token was revoked or
// whose account is no longer active are dropped (their requests in flight fail over), and
// pauses set or cleared by the operator take effect. Sweeps run one at a time: one that read the
// accounts file earlier must not publish its older state over a newer sweep's (a withdrawal of the
// operator terms sweeps at once, while the periodic sweep may be running).
func (g *Gateway) sweepNodes() {
	g.sweepMu.Lock()
	defer g.sweepMu.Unlock()
	if g.accounts != nil {
		g.setOwnOnly(g.accounts.Settings().OwnOnly()) // the emergency switch reaches waiting requests too
	}
	conns := g.nodeList()
	st := make([]sweepState, len(conns))
	for i, n := range conns {
		st[i].live = true
		switch {
		case n.pilot != "": // its account and connector as they are now (connector.go)
			var chatOn bool
			st[i].first, chatOn, st[i].live = g.accounts.pilotAccountState(n.account, n.connector, n.extUser)
			c := g.connector(n.connector)
			st[i].live = st[i].live && c != nil
			st[i].scienceOnly = c == nil || pilotScienceOnly(c, n.extUser, chatOn)
			st[i].byChoice = c != nil && pilotByChoice(c, n.extUser, chatOn)
		case n.account != "":
			st[i].first, st[i].unconfirmed, st[i].live = g.accounts.nodeLive(keyHash(n.token))
		}
		if n.account != "" { // the chat rules: the account may have accepted or withdrawn (chatrules.go)
			st[i].rules = g.rulesFor(n.account, NodeToken{})
		}
	}
	if h := g.sweepHook.Load(); h != nil { // tests: something happens between reading the tokens and the holds
		(*h)()
	}
	drop, cleared := g.applySweep(conns, st, g.acfg.probation, g.nodeHeld)
	for _, n := range drop {
		g.log.Info("node token revoked or account closed, disconnecting", "node", n.id)
		if n.conn != nil { // a node registered without a connection, as tests do, has nothing to close
			n.conn.Close(websocket.StatusPolicyViolation, "node token revoked")
		}
	}
	if cleared {
		g.signal()
	}
}

// nodeList lists the connected nodes.
func (rs *routingState) nodeList() []*nodeConn {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	conns := make([]*nodeConn, 0, len(rs.node))
	for _, n := range rs.node {
		conns = append(conns, n)
	}
	return conns
}

// sweepState is what sweepNodes reads of one node's account and connector, before taking the routing
// lock to apply it (applySweep).
type sweepState struct {
	live        bool
	first       time.Time
	unconfirmed bool
	scienceOnly bool
	byChoice    bool
	rules       nodeRules
}

// applySweep applies what sweepNodes read, st[i] for conns[i], to the nodes' routing flags (probation
// from its first connection), and returns the nodes to drop and whether a flag was cleared that may let a
// waiting request through. held (Gateway.nodeHeld) is called here, with mu held, in the critical section
// that writes the held flag, and takes only the accounts side's locks (the lock order at routingState):
// a hold recorded while the sweep read the accounts is read here, or set after this by markHeld, so a
// sweep never undoes it.
func (rs *routingState) applySweep(conns []*nodeConn, st []sweepState, probation time.Duration,
	held func(id string) bool) (drop []*nodeConn, cleared bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	for i, n := range conns {
		if !st[i].live {
			drop = append(drop, n)
			continue
		}
		p := held(n.id) // read under mu: a pause set meanwhile is not undone
		cleared = cleared || (n.routing.held && !p)
		n.routing.held = p
		if n.account != "" {
			n.routing.probEnd = st[i].first.Add(probation)
		}
		if n.account != "" && n.pilot == "" {
			cleared = cleared || (n.routing.unconfirmed && !st[i].unconfirmed) // confirmed: its owner's waiting requests may go to it
			n.routing.unconfirmed = st[i].unconfirmed
		}
		if n.pilot != "" {
			cleared = cleared || (n.routing.scienceOnly && !st[i].scienceOnly)
			n.routing.scienceOnly, n.routing.byChoice = st[i].scienceOnly, st[i].byChoice
		}
		if n.account != "" {
			r := st[i].rules
			cleared = cleared || (r.terms && !n.routing.rules.terms) || (!r.science && n.routing.rules.science)
			n.routing.rules = r
		}
	}
	return drop, cleared
}

// The share cap: no operator gets more than 1/maxShare of the conversations placed
// in the last shareWindow while other nodes are free (a soft cap: when only its nodes are
// free, they serve rather than let the request wait). It limits how many people's
// conversations one bad volunteer sees. A conversation counts once per window, not once per
// request: an agent session's many requests stick to the node holding its prompt cache,
// and counting each would push that operator over its share and move the session away.
const (
	shareWindow     = 10 * time.Minute
	maxShare        = 3
	maxShareEntries = 4096
)

// shareEntry is one conversation placed on an operator's node: when, and its convKey
// (0 = too short to recognise later; such requests each count).
type shareEntry struct {
	at   time.Time
	op   string
	conv uint64
}

// overShareLocked prunes the window and reports, per operator, whether one more conversation
// would put it over its share (over), and whether conversation conv was already counted
// for it in the window (seen). Caller holds rs.mu.
func (rs *routingState) overShareLocked(now time.Time, conv uint64) (over, seen func(op string) bool) {
	i := 0
	for i < len(rs.shares) && (now.Sub(rs.shares[i].at) > shareWindow || len(rs.shares)-i > maxShareEntries) {
		i++
	}
	rs.shares = append(rs.shares[:0], rs.shares[i:]...)
	count := map[string]int{}
	var had map[string]bool
	for _, e := range rs.shares {
		count[e.op]++
		if conv != 0 && e.conv == conv {
			if had == nil {
				had = map[string]bool{}
			}
			had[e.op] = true
		}
	}
	total := len(rs.shares)
	return func(op string) bool { return (count[op]+1)*maxShare > total+1 },
		func(op string) bool { return had[op] }
}

// routeFor builds the placement policy of a chat request.
func (g *Gateway) routeFor(want string, body map[string]any, acct KeyInfo, reqAcct string, consent bool) *route {
	rt := &route{want: want, operator: acct.OnlyOperator, consent: consent, exclude: map[string]bool{}}
	if hasTools(body) {
		rt.tools = true
	}
	rt.pii = privacy.PIIKind(body) // personal data: only the requester's own nodes, or refused (routing.go)
	rt.rules = g.chatRulesOn()
	if g.accounts != nil {
		g.setOwnOnly(g.accounts.Settings().OwnOnly())
		rt.ownOnlyNow = &g.ownOnlyNow
		if reqAcct != "" {
			// Only my nodes applies on top of a front end's operator: if they differ, no node fits. Read
			// again before every pick (refreshPref).
			rt.self, rt.acct, rt.nodePref = g.pseudonym(reqAcct), reqAcct, new(atomic.Value)
			rt.nodePref.Store(g.accounts.nodePref(reqAcct))
		}
	}
	return rt
}

// requestMaxTokens is the request's max_tokens (or max_completion_tokens), else def, else 16384.
func requestMaxTokens(body map[string]any, def int) int {
	maxTokens := def
	for _, k := range []string{"max_tokens", "max_completion_tokens"} {
		if v, ok := body[k].(float64); ok && v > 0 {
			maxTokens = int(v)
		} else if v, ok := body[k].(int); ok && v > 0 {
			maxTokens = v
		}
	}
	if maxTokens <= 0 {
		maxTokens = 16384
	}
	return maxTokens
}

// Node states shown to the volunteer.
const (
	nodeOnline    = "online"
	nodeBusy      = "busy"
	nodeOffline   = "offline"
	nodeProbation = "probation"
	nodeOnHold    = "held"   // stopped by a guard until the operator clears it
	nodePaused    = "paused" // paused by the volunteer (local node UI)
)

// nodeVersion is the software version that account's node id reported when it connected,
// without the "aisathome-node/" prefix ("" if it reported none), and the protocol version
// it speaks; "" and 0 while it is offline.
func (rs *routingState) nodeVersion(account, id string) (string, int) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	n := rs.node[id]
	if n == nil || n.account != account {
		return "", 0
	}
	return strings.TrimPrefix(n.agent, "aisathome-node/"), n.proto
}

// nodeStatus is the state of an account's node, with a generic reason only.
func (g *Gateway) nodeStatus(account, id string) string {
	if g.nodeHeld(id) {
		return nodeOnHold
	}
	return g.connStatus(account, id)
}

// connStatus is nodeStatus for a node no guard holds: offline, paused, on probation, busy or online.
func (rs *routingState) connStatus(account, id string) string {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	n := rs.node[id]
	if n == nil || n.account != account {
		return nodeOffline
	}
	slots := nodeSlots(n) // shared by its models
	n.mu.Lock()
	busy, paused := n.inflight >= slots, n.paused
	n.mu.Unlock()
	if paused {
		return nodePaused
	}
	if time.Now().Before(n.routing.probEnd) {
		return nodeProbation
	}
	if busy {
		return nodeBusy
	}
	return nodeOnline
}
