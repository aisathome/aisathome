// The account page's side of connectors (connector_requests.go): "Run on BOINC", "Claim a BOINC
// account", the attach steps of a linked user and the list of the account's pilots (what pilots serve
// is the account's one setting, account_settings.go). Forms like the rest of the page: no script.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aisathome/aisathome/protocol"
)

// accountPilotsShown: the newest pilots the account page lists.
const accountPilotsShown = 20

// connectorCard is one connector's card on the account page.
type connectorCard struct {
	ID, Name, AttachURL, KeyURL string
	TermsURL                    string // the connector's terms of use: "Run on" asks to accept them
	CreditHold                  string // its credit hold in words ("6 hours"): the hint under its pilots
	Links                       []linkRow
	Pending                     *requestRow // a request waiting for the connector
	Failed                      *requestRow // the newest request, if it failed in the last day
	ClaimOpen                   bool        // the claim form shows open: it was just refused, or its request failed
	// Email is the address the forms start with: the account's own that the gateway knows (knownAddress),
	// or "". CanMail: an address it does not know gets a code mailed to it (connector_email.go); else only
	// a known one works. Checking: the address whose code the "Run on" form waits for. Taken: the newest
	// "Run on" failed because the address has a user there already, so the card offers to link it.
	Email       string
	CanMail     bool
	SignInWay   string // how the account signs in, for the form's words: "email", "github" or "google"
	Checking    string
	CheckFailed bool // the mail with Checking's code could not be sent
	Taken       bool
	PilotsChat  bool // the connector lets its pilots serve chat at all yet (pilots_chat_enabled)
}

type linkRow struct {
	User, Key, Command string
	Login              string // the pseudonymous login of a user made here before real addresses (Private)
	Created, Claimed   bool
	OwnEmail           bool
	// Private: made here with a pseudonymous address (before 2026-12), so its credit stays out of the
	// person's other BOINC projects; the card says how to change it.
	Private         bool
	CanShowPassword bool   // made here without a chosen password
	Password        string // its password, answered by the connector: on this page once, never stored
	NoChat          bool   // the connector keeps this user's pilots on science (no_chat_users)
}

type requestRow struct {
	Kind, What, Error, Reason string
	Since                     time.Time
}

// pilotRow is one pilot in the account page's list.
type pilotRow struct {
	ID, Connector, State, Host string
	Started                    time.Time
	Served                     string
	Requests                   int64
	Credit                     string
	Final                      bool
	Withheld                   bool
}

// heldHostRow is a held connector host or user of the account, in plain words.
type heldHostRow struct {
	Kind, ID, What, Why, Until string
}

// heldHostRows says which of account a's connector hosts and users are held, and why.
func heldHostRows(holds []HostHold, a Account, t *connectorTable) []heldHostRow {
	var out []heldHostRow
	for _, h := range holds {
		if !slices.ContainsFunc(a.Links, func(l AccountLink) bool { return l.Connector == h.Connector && l.User == h.User }) {
			continue
		}
		name := h.Connector
		if c := t.byID[h.Connector]; c != nil && c.Accounts != nil {
			name = c.Accounts.Name
		}
		r := heldHostRow{Kind: h.Kind, ID: h.ID, What: "Your " + name + " host " + h.ID, Until: "until we lift the hold"}
		if h.Kind == HoldUser {
			r.What = "Your " + name + " user " + h.ID + ", with all its hosts,"
		}
		if h.Until != nil {
			r.Until = "until " + h.Until.UTC().Format("2006-01-02 15:04") + " UTC"
		}
		if h.Rule == ruleModelCheck {
			r.Why = "one of its pilots failed a check of the model it runs"
		} else {
			r.Why = "a safety check stopped one of its pilots' answers"
		}
		out = append(out, r)
	}
	return out
}

func requestWhat(kind, name string) string {
	switch kind {
	case reqCreateLink:
		return "creating your " + name + " account"
	case reqClaim:
		return "checking your " + name + " account"
	case reqShowPW:
		return "looking up your " + name + " password"
	default:
		return "changing your address at " + name
	}
}

// fmtServed is a serve time as "2 h 05 min" or "4 min".
func fmtServed(sec int64) string {
	if sec < 3600 {
		return fmt.Sprintf("%d min", sec/60)
	}
	return fmt.Sprintf("%d h %02d min", sec/3600, sec%3600/60)
}

// connectorData fills the account page's connector cards and pilots for account a.
func (g *Gateway) connectorData(d *pageData, a Account) {
	t := g.connCfgs.Load()
	if t == nil || g.sci == nil {
		return
	}
	now := g.pilotNow()
	var reqs []*connRequest
	ids := make([]string, 0, len(t.byID))
	for id, c := range t.byID {
		if c.Accounts != nil {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	if len(ids) > 0 {
		var err error
		if reqs, err = g.sci.requests("", "", a.ID, 20); err != nil {
			d.Error = "Your connector requests could not be read just now; reload in a moment."
		}
	}
	for _, id := range ids {
		c := t.byID[id]
		card := connectorCard{ID: id, Name: c.Accounts.Name, AttachURL: c.Accounts.AttachURL, KeyURL: c.Accounts.KeyURL,
			TermsURL: c.Accounts.TermsURL, Email: knownAddress(a), CanMail: g.email != nil, SignInWay: signInWay(a.ID),
			PilotsChat: c.PilotsChatEnabled, CreditHold: holdWords(c.creditHold())}
		if g.email != nil {
			card.Checking, card.CheckFailed = g.email.checks.waiting(a.ID, id, g.email.cfg.Now())
		}
		for _, l := range a.Links {
			if l.Connector != id {
				continue
			}
			row := linkRow{User: l.User, Key: l.AttachKey, Created: l.Via == LinkCreated, Claimed: l.Via == LinkClaimed, OwnEmail: l.OwnEmail,
				NoChat: c.noChat[l.User]}
			if l.AttachKey != "" && c.Accounts.AttachCommand != "" {
				row.Command = strings.NewReplacer("{url}", c.Accounts.AttachURL, "{key}", l.AttachKey).Replace(c.Accounts.AttachCommand)
			}
			if row.Created {
				row.CanShowPassword = !l.OwnPassword && l.CreateRequest != ""
				if !l.OwnEmail {
					row.Login, row.Private = g.pseudonymousAddress(c, a.ID), true
				}
			}
			card.Links = append(card.Links, row)
		}
		newest := true
		for _, q := range reqs { // newest first
			if q.Connector != id {
				continue
			}
			row := &requestRow{Kind: q.Kind, What: requestWhat(q.Kind, card.Name), Error: q.Error, Reason: q.Reason, Since: q.Created}
			switch {
			case q.State == reqPending || q.State == reqVerified:
				card.Pending = row
			case newest && q.State == reqFailed && now.Sub(q.Updated) < 24*time.Hour:
				card.Taken = q.Kind == reqCreateLink && q.Reason == reasonEmailTaken
				card.Failed, card.ClaimOpen = row, q.Kind == reqClaim || card.Taken
			}
			newest = false
		}
		d.Connectors = append(d.Connectors, card)
	}
	if g.accounts != nil {
		d.HeldHosts = heldHostRows(g.accounts.HostHolds(now), a, t)
	}
	ps, err := g.sci.accountPilots(a.ID, accountPilotsShown)
	if err != nil {
		return
	}
	for _, p := range ps {
		row := pilotRow{ID: p.ID, Connector: p.Connector, State: p.State, Host: p.Host, Started: p.Created,
			Served: fmtServed(p.ServedSec), Requests: p.Requests}
		if p.First != nil {
			row.Started = *p.First
		}
		hold := time.Duration(defaultCreditHoldMinutes) * time.Minute // a connector since removed from the config
		if c := t.byID[p.Connector]; c != nil {
			hold = c.creditHold()
		}
		cv := p.creditView(now, hold)
		row.Final = cv.Final
		credit := p.Credit
		if p.Withheld != "" {
			credit = 0
		}
		row.Credit, row.Withheld = fmtCredit(credit), p.Withheld != ""
		if c := t.byID[p.Connector]; c != nil && c.Accounts != nil {
			d.Pilots = append(d.Pilots, row) // in its connector's card
		} else {
			// A connector without self-service (an operator linked the user) or since removed: no card,
			// but the pilot's history, credit and withholding still show.
			d.OtherPilots = append(d.OtherPilots, row)
		}
	}
}

// holdWords is a credit hold as the account page says it: whole hours when it is some ("6 hours",
// "24 hours" for the default day), minutes otherwise ("30 minutes").
func holdWords(d time.Duration) string {
	n, unit := int(d/time.Minute), "minute"
	if n >= 60 && n%60 == 0 {
		n, unit = n/60, "hour"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// connectorForm is the start of every connector form: the signed-in account (active or waitlisted) and the
// connector (with accounts on) the form is for. Anything else is answered here.
func (g *Gateway) connectorForm(w http.ResponseWriter, r *http.Request) (string, *connector, bool) {
	id, ok := g.session(r)
	if !ok || !g.sameOrigin(r) {
		http.Redirect(w, r, g.acfg.PublicURL+"/account", http.StatusSeeOther)
		return "", nil, false
	}
	c := g.connector(r.PathValue("id"))
	if c == nil || c.Accounts == nil {
		http.NotFound(w, r)
		return "", nil, false
	}
	if a, _, ok := g.accounts.Get(id); !ok || !canLink(a.Status) {
		g.formError(w, r, id, errClaimInactive)
		return "", nil, false
	}
	return id, c, true
}

func (g *Gateway) formError(w http.ResponseWriter, r *http.Request, id string, err error) {
	d := g.accountData(id)
	d.Error = err.Error()
	if strings.HasSuffix(r.URL.Path, "/claim") { // the claim form shows open again, to fix the key
		for i := range d.Connectors {
			d.Connectors[i].ClaimOpen = true
		}
	}
	g.accountPage(w, r, http.StatusBadRequest, d)
}

func (g *Gateway) connectorDone(w http.ResponseWriter, r *http.Request, c *connector) {
	http.Redirect(w, r, g.acfg.PublicURL+"/account#connector-"+c.ID, http.StatusSeeOther)
}

// ownAddress checks an address a person typed for a connector user: one plain address, not at the
// connector's pseudonymous address domain. It returns it in lower case, as BOINC keeps it
// (create_account.php lowercases the whole address), so a code goes to the very address BOINC gets.
func ownAddress(s string, c *connector) (string, error) {
	s = strings.TrimSpace(s)
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || a.Name != "" || !validEmail(s) || strings.ContainsAny(s, " <>\"") {
		return "", errors.New("type one email address, such as name@example.org")
	}
	if strings.HasSuffix(strings.ToLower(s), "@"+c.Accounts.AddressDomain) {
		return "", errors.New("that is one of our made-up addresses, which receive no mail: type your own")
	}
	return strings.ToLower(s), nil
}

// signInWay names how account id signs in, for the "Run on" form's words.
func signInWay(id string) string {
	switch {
	case strings.HasPrefix(id, "em:"):
		return "email"
	case strings.HasPrefix(id, "google:"):
		return "google"
	}
	return "github"
}

// displayName checks a display name for a connector user (BOINC publishes it): 1-40 printable
// characters, no address.
func displayName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		b := make([]byte, 3)
		rand.Read(b)
		return "aisathome-" + hex.EncodeToString(b), nil
	}
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > 40 || strings.ContainsAny(s, "@<>&\"") ||
		strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return "", errors.New("display name: up to 40 characters, no email address and none of < > & \"")
	}
	return s, nil
}

// handleConnectorRun is "Run on BOINC": a create_link request with the person's own address, a display
// name and, if chosen, the password's hash. An address the gateway does not know is the account's waits
// for a mailed code first (connector_email.go): the form with the code (or cancel) comes back here and
// makes the request the first form asked for. Without mail, only a known address is taken.
func (g *Gateway) handleConnectorRun(w http.ResponseWriter, r *http.Request) {
	id, c, ok := g.connectorForm(w, r)
	if !ok {
		return
	}
	a, _, _ := g.accounts.Get(id)
	if slices.ContainsFunc(a.Links, func(l AccountLink) bool { return l.Connector == c.ID }) {
		g.formError(w, r, id, fmt.Errorf("this account is linked to a %s account already", c.Accounts.Name))
		return
	}
	add := func(q *connRequest) bool {
		if err := g.sci.addRequest(q, g.pilotNow()); err != nil {
			g.formError(w, r, id, err)
			return false
		}
		g.log.Info("connector request", "connector", c.ID, "request", q.ID, "kind", q.Kind)
		g.connectorDone(w, r, c)
		return true
	}
	q := &connRequest{Connector: c.ID, Kind: reqCreateLink, Account: id, OwnEmail: true}
	var err error
	switch {
	case r.FormValue("cancel") != "" && g.email != nil:
		g.email.checks.drop(id, c.ID)
		g.connectorDone(w, r, c)
		return
	case r.FormValue("code") != "" && g.email != nil:
		chk, err := g.email.finishCheck(id, c, r.FormValue("code"))
		if err != nil {
			g.formError(w, r, id, err)
			return
		}
		if q := chk.q; !add(&q) {
			g.email.checks.put(id, c.ID, chk) // the address stays confirmed: the person tries again with the same code
		}
		return
	}
	if q.Email, err = ownAddress(r.FormValue("email"), c); err != nil {
		g.formError(w, r, id, err)
		return
	}
	if q.UserName, err = displayName(r.FormValue("name")); err != nil {
		g.formError(w, r, id, err)
		return
	}
	if c.Accounts.TermsURL != "" {
		// The consent the connector passes on is only the one this form asked for: the box's value is
		// the terms it linked to, so a form from before terms_url changed does not count.
		if r.FormValue("terms") != c.Accounts.TermsURL {
			g.formError(w, r, id, fmt.Errorf("accept the %s project's terms of use (reload the page if you did) to run on %s",
				c.Accounts.Name, c.Accounts.Name))
			return
		}
		q.Consent = true
	}
	if pw := r.FormValue("password"); pw != "" {
		if n := utf8.RuneCountInString(pw); n < 8 || n > 128 {
			g.formError(w, r, id, errors.New("password: 8 to 128 characters, or none"))
			return
		}
		q.PasswdHash, q.OwnPassword = boincPasswdHash(pw, q.Email), true
	}
	if !verifiedAddress(g.email, a, q.Email) {
		if g.email == nil {
			err = fmt.Errorf("we can only give %s an address we know is yours: %s", c.Accounts.Name, knownWays(a))
		} else if err = g.email.startCheck(id, c, q); err == nil {
			g.connectorDone(w, r, c) // the card asks for the code
			return
		}
		g.formError(w, r, id, err)
		return
	}
	add(q)
}

// boincPasswdHash is BOINC's passwd_hash: MD5 hex of the password followed by the lower-case address.
// The password itself is never kept.
func boincPasswdHash(pw, email string) string {
	sum := md5.Sum([]byte(pw + strings.ToLower(email)))
	return hex.EncodeToString(sum[:])
}

// knownWays says which addresses account a can give a connector when the gateway cannot mail a code.
func knownWays(a Account) string {
	if k := knownAddress(a); k != "" {
		return "use " + k + ", your contact address"
	}
	if strings.HasPrefix(a.ID, "em:") {
		return "use the address you sign in with"
	}
	return "turn on your email address under You (it comes verified from your sign-in), then use it"
}

// takePasswords puts a password the connector answered (show_password) on the account page's card, and
// forgets it: shown once. Only the account page's own GET calls it, so a HEAD, a form's answer or a page
// with a new key does not use it up.
func takePasswords(d *pageData, shelf *passwordShelf, account string, now time.Time) {
	for i := range d.Connectors {
		for j := range d.Connectors[i].Links {
			if l := &d.Connectors[i].Links[j]; l.CanShowPassword {
				pw, login := shelf.take(account, d.Connectors[i].ID, l.User, now)
				if l.Password = pw; pw != "" && login != "" {
					l.Login = login
				}
			}
		}
	}
}

// handleConnectorPassword is "Show my BOINC password": a show_password request for a user the connector
// made without a chosen password. BOINC checks the password against the user's address, which the request
// names: the pseudonymous one, derived, or the person's own, which they type (it is not kept here). The
// account page shows the answer once.
func (g *Gateway) handleConnectorPassword(w http.ResponseWriter, r *http.Request) {
	id, c, ok := g.connectorForm(w, r)
	if !ok {
		return
	}
	a, _, _ := g.accounts.Get(id)
	user := r.FormValue("user") // the link whose button it was
	i := slices.IndexFunc(a.Links, func(l AccountLink) bool { return l.Connector == c.ID && l.User == user })
	if user == "" || i < 0 || a.Links[i].Via != LinkCreated || a.Links[i].OwnPassword || a.Links[i].CreateRequest == "" {
		g.formError(w, r, id, fmt.Errorf("only a %s account made here without a password has one to show; use your own password or the attach command", c.Accounts.Name))
		return
	}
	l := a.Links[i]
	email := g.pseudonymousAddress(c, id)
	if l.OwnEmail {
		var err error
		if email, err = ownAddress(r.FormValue("email"), c); err != nil {
			g.formError(w, r, id, fmt.Errorf("type the email address of your %s account: %w", c.Accounts.Name, err))
			return
		}
	}
	q := &connRequest{Connector: c.ID, Kind: reqShowPW, Account: id, User: l.User, Email: email, OwnEmail: l.OwnEmail,
		CreateRequest: l.CreateRequest}
	if err := g.sci.addRequest(q, g.pilotNow()); err != nil {
		g.formError(w, r, id, err)
		return
	}
	g.log.Info("connector request", "connector", c.ID, "request", q.ID, "kind", q.Kind)
	g.connectorDone(w, r, c)
}

// accountKeyRe: a full account key (BOINC's authenticator: 16 random bytes in hex).
var accountKeyRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// handleConnectorClaim is "Claim a BOINC account": a claim request with the pasted account key, or with
// the account's address and password (sent as BOINC's password hash, which the connector checks; nothing
// kept once it answers). Not the weak key: BOINC means that one to be shared with whoever computes for
// the owner. The password proves the account is the person's, so the address needs no code.
func (g *Gateway) handleConnectorClaim(w http.ResponseWriter, r *http.Request) {
	id, c, ok := g.connectorForm(w, r)
	if !ok {
		return
	}
	if r.FormValue("way") == "password" {
		email, err := ownAddress(r.FormValue("email"), c)
		if err != nil {
			g.formError(w, r, id, err)
			return
		}
		pw := r.FormValue("password")
		if pw == "" || utf8.RuneCountInString(pw) > 128 {
			g.formError(w, r, id, fmt.Errorf("type the password of your %s account", c.Accounts.Name))
			return
		}
		q := &connRequest{Connector: c.ID, Kind: reqClaim, Account: id, Email: email, PasswdHash: boincPasswdHash(pw, email), OwnEmail: true}
		if err := g.sci.addRequest(q, g.pilotNow()); err != nil {
			g.formError(w, r, id, err)
			return
		}
		g.log.Info("connector request", "connector", c.ID, "request", q.ID, "kind", q.Kind, "by", "password")
		g.connectorDone(w, r, c)
		return
	}
	key := strings.ToLower(strings.TrimSpace(r.FormValue("key")))
	if !accountKeyRe.MatchString(key) {
		msg := "that is not a %s account key: it is 32 letters and digits, at the top of %s's Account keys page"
		if _, weak := protocol.AttachKeyUser(key); weak {
			msg = "that is the weak account key, which can be shared: paste the account key at the top of %s's Account keys page instead (it proves the account is yours; %s checks it, we do not keep it)"
			g.formError(w, r, id, fmt.Errorf(msg, c.Accounts.Name, c.Accounts.Name))
			return
		}
		g.formError(w, r, id, fmt.Errorf(msg, c.Accounts.Name, c.Accounts.Name))
		return
	}
	// The user is the account key's, which only the connector knows: it answers with it. Linked to this
	// account already, the claim refreshes the attach key (a password or address change at BOINC
	// changes it).
	q := &connRequest{Connector: c.ID, Kind: reqClaim, Account: id, AttachKey: key}
	if err := g.sci.addRequest(q, g.pilotNow()); err != nil {
		g.formError(w, r, id, err)
		return
	}
	g.log.Info("connector request", "connector", c.ID, "request", q.ID, "kind", q.Kind)
	g.connectorDone(w, r, c)
}
