// Chat rules for volunteers' nodes (since 2026-11-19, chat from day one). A node or pilot serves people's requests (chat, agents and
// API calls) only if its operator account has accepted the current operator terms
// (OperatorTermsVersion; the version and the time are recorded). Science (project keys) carries no
// personal data and is not affected; the requester's own nodes are outside the rule. Where a node runs
// makes no difference.
//
// Accepted when the account creates a node on the account page (2026-11-20: the form says that
// creating and running the node accepts the terms, and the creation records it, via "node-created"; an
// account that switched to "science only" stays so), or approves a node's link under that same line
// (nodelink.go, via "node-linked"), with the account page's button (accounts whose
// nodes came before, or that switched back), or, for a connector's user (a BOINC volunteer), by the
// connector when the user accepted there (handleConnectorTerms: the BOINC bridge, once
// BOINC records the user's ENROLL consent to terms_of_use.txt, which holds the operator terms verbatim). A config node token counts as accepted when it names the version its operator accepted
// ("operator_terms"); there are no trusted nodes outside the rule.
//
// A draft of the terms (a version starting with "draft-") is accepted by nobody: while one is current, no
// node serves people's requests but the requester's own.
//
// No eligible node free: the request waits for one as any request does, and is never sent elsewhere.
// The rule is on unless the config says chat_rules_off (a private gateway of one's own nodes, or tests).
// Every node stays untrusted (since 2026-11-20): personal data goes only to
// the requester's own nodes.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/routes"
	"github.com/aisathome/aisathome/protocol"
)

// OperatorTermsVersion is the version of the operator terms a node's account must have accepted. A new
// version needs a new acceptance: change it only together with the text below.
//
// A version starting with "draft-" never counts as accepted (termsFinal): a draft is no contract. Tests
// stand in other versions with Config.OperatorTermsVersion; the gateway reads the one in force with
// Config.termsVersion, the accounts store with AccountStore.terms.
const OperatorTermsVersion = "2026-11-19"

// termsVersion is the operator terms version in force: OperatorTermsVersion, or the config's stand-in
// (tests).
func (c *Config) termsVersion() string { return cmp.Or(c.OperatorTermsVersion, OperatorTermsVersion) }

// The operator terms as the account page shows them above the tick: the section "Requests your node
// answers" of the operator terms of 2026-11-19, word for word.
const (
	operatorTermsIntro = "Users may not put personal data into their chats, and we send your node no account, name, email address or IP address. " +
		"Whatever a request contains, you agree to:"
	operatorTermsClose = "Your node answers other people's chats only after you have accepted these terms; until then it does science work only."
)

var operatorTermsPoints = []string{
	"Use requests only to compute the answer the gateway asks for, with the node software as we provide it.",
	"Not log, keep, copy, read or share prompts or answers, and not try to find out who sent them. Nothing from a request may outlive the request.",
	"Keep your machine and node token secure, and let no one else get at your node's requests.",
	"Not let anyone else run your node's work for you or pass requests on.",
	"Tell us at contact@aisathome.org without delay, within 24 hours if you can, if you think someone has seen or kept requests from your node, or if your token has leaked.",
	"Help us, where you can, when someone asks us about their data or when we deal with an incident.",
	"Delete anything from requests still on your machine when you stop running a node or when we ask. Our software keeps nothing on disk.",
	"Let us check your node (model checks, safety checks on answers, our records of what it served), and answer our questions about an incident.",
}

// OperatorTermsText is the operator terms as plain text, numbered.
var OperatorTermsText = func() string {
	var b strings.Builder
	b.WriteString(operatorTermsIntro + "\n")
	for i, p := range operatorTermsPoints {
		fmt.Fprintf(&b, "%d. %s\n", i+1, p)
	}
	b.WriteString(operatorTermsClose)
	return b.String()
}()

// UserRule is the rule for people who chat, shown under the age line on the sign-in page and on the
// account page.
const UserRule = "Don't put personal data (yours or other people's) into chats: answers are computed on volunteers' machines. " +
	"If you need a GDPR-compliant or EU-hosted service for personal data, use an established provider."

// termsFinal reports whether the operator terms of version are final: a draft is accepted by nobody.
func termsFinal(version string) bool { return !strings.HasPrefix(version, "draft-") }

// How an acceptance was recorded (Acceptance.Via).
const (
	ViaAccountPage = "account"
	ViaNodeCreated = "node-created" // the account created a node, under the line that says it accepts the terms
	ViaNodeLinked  = "node-linked"  // the account approved a node's link (nodelink.go), under that same line
	viaConnector   = "connector:"   // + the connector's id
)

// OperatorTermsURL is where the site shows the operator terms' section on requests nodes answer.
const OperatorTermsURL = "/about/terms/#6-requests-your-node-answers"

// Acceptance records that an account accepted a text: which version, when, and how.
type Acceptance struct {
	Version string    `json:"version"`
	At      time.Time `json:"at"`
	Via     string    `json:"via,omitempty"`
}

func (a *Acceptance) current(version string) bool { return a != nil && a.Version == version }

// termsCurrent reports whether a counts as an acceptance of the operator terms now: of the current
// version, and that version final.
func termsCurrent(a *Acceptance, version string) bool {
	return termsFinal(version) && a.current(version)
}

// ---------------------------------------------------------------- the accounts file

var errNoOperator = errors.New("no such account")

// AcceptOperatorTerms records that account id accepted the operator terms (version) at at.
func (s *AccountStore) AcceptOperatorTerms(id, version, via string, at time.Time) error {
	return s.update(func(f *AccountsFile) error {
		a := f.find(id)
		if a == nil || (a.Status != StatusActive && a.Status != StatusUnclaimed) {
			return errNoOperator
		}
		a.OperatorTerms = &Acceptance{Version: version, At: at.UTC(), Via: via}
		return nil
	})
}

// WithdrawOperatorTerms removes account id's acceptance and chooses science only, as "Science only" does
// (ChooseServe): its nodes and pilots serve science only from then on (servesChat), and a later node does
// not take the acceptance back (Account.scienceOnly).
func (s *AccountStore) WithdrawOperatorTerms(id string) error {
	return s.update(func(f *AccountsFile) error {
		a := f.find(id)
		if a == nil {
			return errNoOperator
		}
		a.Serve, a.ServeAsk = ServeScience, false
		a.withdrawTerms(time.Now())
		return nil
	})
}

// withdrawTerms removes a's acceptance of the operator terms and records when.
func (a *Account) withdrawTerms(now time.Time) {
	t := now.UTC()
	if a.OperatorTerms != nil && a.OperatorTerms.At.After(t) {
		// An acceptance stamped by a connector clock a little ahead: the withdrawal must still come
		// after it, so a retry of that same record never undoes it.
		t = a.OperatorTerms.At
	}
	if a.TermsWithdrawn != nil && a.TermsWithdrawn.After(t) {
		t = *a.TermsWithdrawn // withdrawals only move forward: a second one never reopens the first's window
	}
	a.OperatorTerms, a.TermsWithdrawn = nil, &t
}

// optedOut reports whether a switched its nodes to science only: a withdrawal, and no acceptance since.
func (a *Account) optedOut() bool { return a.TermsWithdrawn != nil && a.OperatorTerms == nil }

// chooseOnNodeCreate records the choice for a, which is creating a node under the line that says so
// (AccountStore.addNode, in the same write, or chooseOnLink once a link has the node's token; via says
// how: ViaNodeCreated or ViaNodeLinked): ServeChat, the choice that line names, unless a chose science
// only (that choice stands until it changes it), and with accept the operator terms too. Without accept
// (chat_rules_off: the line names no terms) it records no acceptance. An acceptance of version, the one
// in force (AccountStore.terms), stays as it was. It reports whether anything changed.
func (a *Account) chooseOnNodeCreate(now time.Time, via string, accept bool, version string) bool {
	if a.Status != StatusActive || a.scienceOnly() {
		return false
	}
	changed := a.Serve != ServeChat
	a.Serve = ServeChat
	if accept && !a.OperatorTerms.current(version) {
		a.OperatorTerms, changed = &Acceptance{Version: version, At: now.UTC(), Via: via}, true
	}
	return changed
}

// operatorTerms reports whether account id has accepted the current operator terms.
func (s *AccountStore) operatorTerms(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.f.find(id)
	return a != nil && termsCurrent(a.OperatorTerms, s.terms)
}

// connectorTerms records that connector's user accepted the operator terms (version) at at, on the
// account that user maps to: the linked one, or a new unclaimed one (as its first pilot would make). A
// record older than the account's own acceptance or withdrawal (a connector resending an old consent)
// changes nothing: applied says whether it was recorded, terms whether the account has accepted the
// current terms afterwards.
func (s *AccountStore) connectorTerms(connector, user, version string, at, now time.Time) (unclaimed, applied, terms bool, err error) {
	err = s.update(func(f *AccountsFile) error {
		a := f.linkOwner(connector, user)
		if a == nil {
			id := newUnclaimedID()
			for f.find(id) != nil {
				id = newUnclaimedID()
			}
			t := now.UTC()
			a = &Account{ID: id, Status: StatusUnclaimed, Created: t, Links: []AccountLink{{Connector: connector, User: user, Linked: t}}}
			f.Accounts = append(f.Accounts, a)
		}
		if !runsPilots(a.Status) {
			return errNoOperator
		}
		unclaimed = a.Status == StatusUnclaimed
		if (a.OperatorTerms == nil || !at.Before(a.OperatorTerms.At)) && (a.TermsWithdrawn == nil || at.After(*a.TermsWithdrawn)) {
			a.OperatorTerms, applied = &Acceptance{Version: version, At: at.UTC(), Via: viaConnector + connector}, true
		}
		terms = termsCurrent(a.OperatorTerms, s.terms)
		return nil
	})
	return unclaimed, applied, terms, err
}

// ---------------------------------------------------------------- nodes

// nodeRules is what the chat rules know of a node, computed when it connects and on every sweep (its
// account may accept or withdraw meanwhile). Kept on nodeConn (routing), guarded by routingState.mu.
type nodeRules struct {
	terms bool // its operator's machines serve people's requests (Account.servesChat; a config token: its terms)
	// science: its operator has not chosen science, chat and API (AccountStore.serveRules). It holds
	// whether or not the chat rules apply: Science only means science only, also with chat_rules_off. A
	// config token has no account and no such choice; a node without an account serves science only
	// anyway (anon.go).
	science bool
}

// rulesFor works out a node's nodeRules: from its account (account nodes and pilots), or from its config
// token. It reads the accounts file under the store's own lock. The node registry calls it with the routing
// lock held (register, reloadTokens): routingState.mu, then the store, as the lock order at routingState says.
func (g *Gateway) rulesFor(account string, tok NodeToken) nodeRules {
	var r nodeRules
	switch {
	case isAnon(account): // a node without an account never accepts them (anon.go)
	case account != "" && g.accounts != nil:
		r.terms, r.science = g.accounts.serveRules(account)
	case account == "":
		v := g.cfg.termsVersion()
		r.terms = termsFinal(v) && tok.OperatorTerms == v
	}
	return r
}

// chatRulesOn reports whether the rules apply (they do unless the config turns them off).
func (g *Gateway) chatRulesOn() bool { return !g.cfg.ChatRulesOff }

// gatedBy reports whether what n's operator chose to serve, or the chat rules, keep rt from n. Only for
// people's requests on nodes that are not the requester's own (route.allows checks those first). Science
// only holds with the rules off too (nodeRules.science); the operator terms only with them on.
// Called with the routing lock held (n.routing); takes no lock itself.
func (rt *route) gatedBy(n *nodeConn) bool {
	if rt.class == ClassScience {
		return false
	}
	return rt.scienceGated(n) || (rt.rules && !n.routing.rules.terms)
}

// scienceGated reports whether n's operator's choice of science only keeps rt, a person's request, from n.
// Called with the routing lock held (n.routing); takes no lock itself.
func (rt *route) scienceGated(n *nodeConn) bool {
	return rt.class != ClassScience && n.routing.rules.science && !rt.anyServe
}

// chatView says, for an account's node row, whether the node serves people's requests and why not.
func (g *Gateway) chatView(account, id string) string {
	if !g.chatRulesOn() {
		return ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	n := g.node[id]
	switch {
	case n == nil || n.account != account:
		return ""
	case n.routing.rules.terms:
		return "science, chat and API"
	}
	return "science only"
}

// ---------------------------------------------------------------- HTTP: the connector

// handleConnectorTerms serves POST /v1/connectors/{id}/users/{user}/operator-terms: the connector says
// its user accepted the operator terms, {"version", "accepted_at"}. version is the operator terms version
// the user accepted (OperatorTermsVersion for the current one; another is recorded but lets no pilot
// serve chat), accepted_at when (RFC 3339; a time ahead of the gateway's clock counts as now). The user's
// account is the linked one or a new unclaimed one. A record older than the account's own acceptance or
// withdrawal changes nothing ("recorded": false). "current" says whether the account's acceptance is
// current afterwards: its pilots serve chat only if it also opted in to chat and API on its pilots
// (connector.go). Repeating a call changes nothing.
func (g *Gateway) handleConnectorTerms(w http.ResponseWriter, r *http.Request) {
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	user := r.PathValue("user")
	var body struct {
		Version    string    `json:"version"`
		AcceptedAt time.Time `json:"accepted_at"`
		Country    string    `json:"country"` // accepted and ignored: connectors built for the country rule send it
	}
	if !decodeTaskBody(w, r, maxConnectorBody, &body) {
		return
	}
	now := g.pilotNow()
	switch {
	case !protocol.ValidExtID(user):
		apiError(w, http.StatusBadRequest, "user: the connector's own id, 1-64 letters, digits, '.', '_', ':' or '-'")
		return
	case !validVersion(body.Version):
		apiError(w, http.StatusBadRequest, "version: 1-40 letters, digits, '.', '_' or '-'")
		return
	case body.AcceptedAt.IsZero() || body.AcceptedAt.After(now.Add(connectorClockSkew)):
		apiError(w, http.StatusBadRequest, "accepted_at: an RFC 3339 time, not in the future (a minute of clock skew is allowed)")
		return
	}
	// Stored as sent, never moved to now: a retry of the same record then compares the same time with a
	// withdrawal (which comes after any acceptance it withdraws, WithdrawOperatorTerms), so it cannot undo it.
	at := body.AcceptedAt
	g.linkMu.Lock() // like a bind, it may make the user's unclaimed account: not while a claim moves it
	unclaimed, applied, terms, err := g.accounts.connectorTerms(c.ID, user, body.Version, at, now)
	g.linkMu.Unlock()
	if errors.Is(err, errNoOperator) {
		apiError(w, http.StatusConflict, "that user's account is closed")
		return
	} else if err != nil {
		g.log.Error("operator terms: accounts file not written", "connector", c.ID, "err", err)
		apiError(w, http.StatusServiceUnavailable, "accounts unavailable, try again")
		return
	}
	g.sweepNodes() // its connected pilots may serve chat now
	kind := "linked"
	if unclaimed {
		kind = "unclaimed"
	}
	writeJSON(w, http.StatusOK, map[string]any{"recorded": applied, "current": terms,
		"current_version": g.cfg.termsVersion(), "account_kind": kind})
}

// connectorClockSkew: how far ahead of the gateway's clock a connector's accepted_at may be.
const connectorClockSkew = time.Minute

func validVersion(v string) bool {
	if v == "" || len(v) > 40 {
		return false
	}
	return strings.Trim(v, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-") == ""
}

// ---------------------------------------------------------------- HTTP: the account page

// handleOperatorTerms takes the account page's "What your nodes serve" (account_settings.go): serve=chat
// (under the line that says it accepts the operator terms, with the version the form showed) or
// serve=science. The forms of pages from before the merged setting post action=accept or action=withdraw,
// which mean the same.
func (g *Gateway) handleOperatorTerms(w http.ResponseWriter, r *http.Request) {
	id := routes.Account(r)
	serve := r.FormValue("serve")
	msg := "" // why the form was refused, for the page
	// The old cards' forms, from a page opened before the one setting:
	switch r.FormValue("action") {
	case "accept": // it covered the nodes only, the pilots now too: not without the new page's choice
		msg = "This page changed since you opened it. Choose under \"What your nodes serve\"."
	case "withdraw":
		serve = ServeScience
	}
	var err error
	a, _, _ := g.accounts.Get(id)
	switch {
	case msg != "":
	case !canLink(a.Status):
		msg = "A closed account cannot change this."
	case serve != ServeChat && serve != ServeScience:
		msg = "Choose science only, or science, chat and API."
	case serve == ServeChat && g.chatRulesOn() && r.FormValue("version") != g.cfg.termsVersion():
		msg = "The operator terms changed while the page was open. Read them again, then choose."
	case serve == ServeChat && a.Status != StatusActive:
		msg = "Your account can serve chat and API once it is let in."
	default:
		// The terms count as accepted only from a form that showed them (the rules on).
		err = g.accounts.ChooseServe(id, serve, ViaAccountPage, g.chatRulesOn(), time.Now())
	}
	if err != nil {
		g.log.Error("serve setting not recorded", "err", err)
		msg = "Something went wrong. Please try again."
	}
	if msg != "" {
		d := g.accountData(id)
		d.Error = msg
		g.accountPage(w, r, http.StatusBadRequest, d)
		return
	}
	g.sweepNodes() // its nodes and pilots serve (or stop serving) chat now
	http.Redirect(w, r, g.acfg.PublicURL+"/account#serve", http.StatusSeeOther)
}

// nodeFormLine reads a node form's (creating a node, approving a link) line that it chooses chat and API:
// line says the form showed it, accept that it named the current operator terms too. With the rules on
// the line is the terms version; with them off it is serve=chat and names no terms. A form from the
// other mode counts for nothing, so a page opened while the rules were off never stands for consent to
// terms it did not show. version is the operator terms version in force.
func nodeFormLine(r *http.Request, rulesOn bool, version string) (line, accept bool) {
	if rulesOn {
		line = r.FormValue("terms") == version
		return line, line
	}
	return r.FormValue("serve") == ServeChat, false
}

// chatRulesData fills the account page's parts for the serve setting and the chat rules.
func (g *Gateway) chatRulesData(d *pageData) {
	a := d.Account
	d.RulesOn = g.chatRulesOn()
	d.TermsIntro, d.TermsPoints, d.TermsClose = operatorTermsIntro, operatorTermsPoints, operatorTermsClose
	v := g.cfg.termsVersion()
	d.TermsVersion, d.TermsDraft = v, !termsFinal(v)
	d.TermsAccepted = a.OperatorTerms.current(v)
	d.TermsOutdated = a.OperatorTerms != nil && !d.TermsAccepted
	d.TermsURL = OperatorTermsURL
	d.ScienceOnly = a.scienceOnly()
	d.ChoseChat = a.Serve == ServeChat && !d.ScienceOnly
	d.ServeAsk = a.ServeAsk
	d.ServesChat = a.servesChat(v)
	if !d.RulesOn { // no operator terms: the choice alone
		d.ServesChat = d.ChoseChat
	}
	if d.TermsAccepted {
		d.TermsSince = a.OperatorTerms.At
	}
	// Machines, chat and API chosen (or never chosen, with nodes), but the current terms not accepted
	// (nodes from before acceptance came with creating one, or a changed version): a banner until the
	// account accepts or chooses science only. Never accepted on the account's behalf.
	d.TermsBanner = d.RulesOn && !d.ScienceOnly && !d.TermsAccepted && (len(a.Nodes) > 0 || (d.ChoseChat && len(a.Links) > 0))
}

// chatRulesPage is the account page's data for the serve setting and the chat rules (part of pageData).
type chatRulesPage struct {
	RulesOn                      bool
	UserRule                     string // the rule for people who chat (UserRule), on the sign-in and account pages
	TermsIntro, TermsClose       string
	TermsPoints                  []string
	TermsVersion                 string
	TermsDraft                   bool // the terms are a draft: no acceptance counts yet
	TermsAccepted, TermsOutdated bool
	ScienceOnly                  bool      // the account chose science only
	ChoseChat                    bool      // the account chose science, chat and API
	ServeAsk                     bool      // science only since the merged settings, until the account chooses
	ServesChat                   bool      // its machines serve people's requests now (Account.servesChat)
	TermsSince                   time.Time // when it accepted the current terms
	TermsBanner                  bool      // machines, but the current terms not accepted and no choice of science only
	TermsURL                     string    // the operator terms on the site
}

// accountChatRulesTmpl holds the account page's parts for the serve setting (part of accountTmpl and of the
// link page): the setting's card, the banner for machines without an acceptance, and the line by the node
// forms.
const accountChatRulesTmpl = `
{{define "terms-link"}}<a href="{{.TermsURL}}">operator terms (§6)</a>{{end}}
{{define "terms-banner"}}{{if .TermsBanner}}<div class="card accent" id="terms-banner" role="status"><p><strong>{{if .TermsOutdated}}The operator terms changed.{{else}}Your nodes do science only for now.{{end}}</strong>
To let them serve chat and API too, accept the operator terms under <a href="#serve">What your nodes serve</a>.</p></div>{{end}}{{end}}
{{define "terms-on-create"}}{{if .ScienceOnly}}<p class="hint" id="terms-on-create">Your machines serve science only{{if .ServeAsk}} until you choose under <a href="/account#serve">What your nodes serve</a>{{else}}, as you chose{{end}}; a new node does too.</p>
{{else if .RulesOn}}<input type="hidden" name="terms" value="{{.TermsVersion}}"><p class="hint" id="terms-on-create">By creating this node and running it you accept the {{template "terms-link" .}}, and your machines serve science, chat and API.</p>
{{else}}<input type="hidden" name="serve" value="chat"><p class="hint" id="terms-on-create">By creating this node your machines serve science, chat and API.</p>{{end}}{{end}}
{{define "terms-created"}}{{if .RulesOn}}{{if .ServesChat}}<p class="small" id="terms-created">It serves science, chat and API, under the {{template "terms-link" .}} you accepted on {{day .TermsSince}}. You can choose science only on your account page.</p>
{{else if .ScienceOnly}}<p class="small" id="terms-created">Your machines serve science only{{if .ServeAsk}} until you choose on your account page{{else}}, as you chose{{end}}; this node too.</p>{{end}}{{end}}{{end}}
{{define "serve"}}<div class="card{{if .ServeAsk}} accent{{end}}" id="serve">{{if .ServeAsk}}<p role="status" data-serve-ask><strong>We simplified this. Choose what your nodes serve.</strong>
One setting now covers your installer nodes and your BOINC computers{{if .RulesOn}}; until you choose, they serve science only{{end}}.</p>{{end}}<div class="card-head"><h3>What your nodes serve</h3>{{if .ServesChat}}<span class="badge on">Science, chat and API</span>{{else}}<span class="badge off">Science only</span>{{end}}</div>
<p>One setting for all your nodes, through our installer or through BOINC. Science is work for research projects and carries no personal data.</p>
{{if .TermsDraft}}<p role="status"><strong>The operator terms are a draft.</strong> Your machines serve science only until the final terms are published.</p>{{end}}
{{$needsTerms := and .ChoseChat (not .ServesChat) .RulesOn (not .TermsDraft) (not .TermsBanner)}}
<details class="serve-change" data-serve-change{{if or .ServeAsk .TermsBanner $needsTerms}} open{{end}}><summary>Change what they serve</summary>
<form class="form" method="post" action="/account/operator">{{if .RulesOn}}<input type="hidden" name="version" value="{{.TermsVersion}}">{{end}}
<fieldset class="field"><legend class="sr-only">What your nodes serve</legend>
<label class="check"><input type="radio" name="serve" value="science"{{if not .ChoseChat}} checked{{end}}><span>Science only</span></label>
<label class="check"><input type="radio" name="serve" value="chat"{{if .ChoseChat}} checked{{end}}><span>Science, chat and API: people's prompts are processed on your GPU too</span></label></fieldset>
{{if .RulesOn}}<p class="small">Choosing chat and API accepts the {{template "terms-link" .}} for all your machines and confirms that you are 18 or older{{if .TermsAccepted}} (you accepted them on {{day .TermsSince}}){{end}}.</p>{{end}}
<div class="actions"><button class="btn secondary">Save</button></div></form>
{{if $needsTerms}}<p role="status" data-serve-needs-terms>Your machines serve science only until you accept the current operator terms: press Save.</p>{{end}}
{{if .RulesOn}}<details><summary>Read the operator terms</summary><div class="terms" id="operator-terms"><p>{{.TermsIntro}}</p>
<ol>{{range .TermsPoints}}<li>{{.}}</li>{{end}}</ol>
<p>{{.TermsClose}}</p><p class="small">Version <code>{{.TermsVersion}}</code>. All of the terms: <a href="/about/terms/">Terms of use</a>.</p></div></details>{{end}}</details>
<p class="mut small" data-serve-warning>Whoever runs a machine can read what it serves. The network strips who asked and sends no personal data to
volunteers' machines, but that is hardened, not confidential: don't log or look at what passes through.</p></div>{{end}}`
