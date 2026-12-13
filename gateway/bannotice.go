// Ban notices (owner decision 2026-12-03): a banned volunteer of a connector (a BOINC user) who has a
// real address gets one email with the rule they broke and the appeal route: contact@aisathome.org
// within 30 days, as the BOINC project's terms of use (§6) say.
//
//   - Only a person bans, so only the operator's ban sends it: `accounts ban <id> "<rule>"`
//     (BanAccount) records the ban, its rule and one pending notice per connector user the account is
//     linked to. Holds (guards, the model check, held hosts) never ban and never mail; a ban without a
//     rule mails nothing.
//   - At most one per ban: a notice leaves "pending" for good in the accounts file, under its lock,
//     before the mail goes out ("sending", then "sent" or "failed"); a failed send, or a restart during
//     the send (it stays "sending": unknown), is not tried again (the rule is one email, not a
//     guaranteed one). Banning a banned account again adds
//     nothing; an account let in again loses its ban, and a later ban is a new one.
//   - The gateway never stores a connector user's address. The connector (the bridge, which reads
//     BOINC's database) lists the pending notices (GET .../ban-notices), looks each user's address up
//     and posts it (POST .../ban-notices/{user}); the gateway sends the mail at once through its
//     sign-in mail's server (accounts.email) and forgets the address. An address at the connector's
//     AddressDomain (the pseudonymous ones) or none gets no mail. Logs name the connector's user id,
//     never the address.
//   - Off unless the connector's ban_notices is on; notices of bans older than banNoticeWindow are no
//     longer listed (a switch turned on later does not mail old bans).
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aisathome/aisathome/protocol"
)

const (
	// banAppealAddress and banAppealDays: where and how long a ban can be appealed (the terms, §6).
	banAppealAddress = "contact@aisathome.org"
	banAppealDays    = 30
	// banNoticeWindow: a ban's notices are listed to its connector this long after it.
	banNoticeWindow = 7 * 24 * time.Hour
	// maxBanRule: the rule, in characters.
	maxBanRule = 200
	// banSendTimeout bounds one notice's SMTP conversation, under the connector's own call timeout.
	banSendTimeout = 20 * time.Second
)

// A ban notice's states.
const (
	BanNoticePending   = "pending"
	BanNoticeSending   = "sending"    // handed to the mail server; stays so if the gateway stopped meanwhile
	BanNoticeSent      = "sent"       // the mail server took it
	BanNoticeFailed    = "failed"     // the mail server refused it or did not answer; not tried again
	BanNoticeNoAddress = "no_address" // pseudonymous, none or not an address: nothing sent
)

// AccountBan is a ban the operator gave with the rule broken.
type AccountBan struct {
	At      time.Time   `json:"at"`
	Rule    string      `json:"rule"`
	Notices []BanNotice `json:"notices,omitempty"`
}

// BanNotice is the one email a connector's user of a banned account may get.
type BanNotice struct {
	Connector string     `json:"connector"`
	User      string     `json:"user"`
	State     string     `json:"state"`
	At        *time.Time `json:"at,omitempty"` // when it left pending
}

var (
	// ErrAlreadyBanned: a ban with a rule exists; a second one would mean a second email.
	ErrAlreadyBanned = errors.New("the account is banned already, with a rule: no second email")
	// ErrBanNeedsRule: the account is linked to a connector's user, whose email names the rule.
	ErrBanNeedsRule = errors.New("the account is linked to a connector's user: give the rule it broke, which its email names")
	errNoBanNotice  = errors.New("no pending ban notice for that user")
)

// checkBanRule: one line of 3 to maxBanRule printable characters.
func checkBanRule(rule string) error {
	n := utf8.RuneCountInString(rule)
	if !utf8.ValidString(rule) || n < 3 || n > maxBanRule || strings.IndexFunc(rule, unicode.IsControl) >= 0 {
		return fmt.Errorf("the rule: one line of 3 to %d characters (it goes into the email)", maxBanRule)
	}
	return nil
}

// BanAccount bans account id as SetStatus does, for breaking rule (as the email names it, e.g.
// "the terms of use, 4.2: keeping prompts"), and records one pending notice per connector user it is
// linked to. An account banned without a rule gets its rule now (still one email); one banned with a
// rule is ErrAlreadyBanned.
//
// rule "" bans without one, as SetStatus does, but refuses an account linked to a connector's user
// (ErrBanNeedsRule), decided under the file's lock, so a link that lands meanwhile is seen.
func (s *AccountStore) BanAccount(id, rule string, now time.Time) error {
	rule = strings.TrimSpace(rule)
	if rule != "" {
		if err := checkBanRule(rule); err != nil {
			return err
		}
	}
	return s.update(func(f *AccountsFile) error {
		a := f.find(id)
		if a == nil {
			return fmt.Errorf("no account %s", id)
		}
		if rule == "" {
			if len(a.Links) > 0 && a.Status != StatusBanned {
				return ErrBanNeedsRule
			}
			a.Status, a.Held = StatusBanned, false
			a.closeForBan()
			return nil
		}
		if a.Status == StatusBanned && a.Ban != nil {
			return ErrAlreadyBanned
		}
		a.Status, a.Held = StatusBanned, false
		a.closeForBan()
		b := &AccountBan{At: now.UTC(), Rule: rule}
		for _, l := range a.Links {
			b.Notices = append(b.Notices, BanNotice{Connector: l.Connector, User: l.User, State: BanNoticePending})
		}
		a.Ban = b
		return nil
	})
}

// pendingBanNotices lists connector's pending notices of bans within banNoticeWindow of now, as the
// connector sees them: whom, and when the ban was.
func (s *AccountStore) pendingBanNotices(connector string, now time.Time) []protocol.BanNotice {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []protocol.BanNotice{}
	for _, a := range s.f.Accounts {
		if a.Status != StatusBanned || a.Ban == nil || now.Sub(a.Ban.At) >= banNoticeWindow {
			continue
		}
		for _, n := range a.Ban.Notices {
			if n.Connector == connector && n.State == BanNoticePending && s.f.linkOwner(connector, n.User) == a {
				out = append(out, protocol.BanNotice{User: n.User, BannedAt: a.Ban.At})
			}
		}
	}
	return out
}

// settleBanNotice moves connector's pending notice for user of the ban at bannedAt (as the list gave it)
// to state (sending or no_address), once: it returns the ban, or errNoBanNotice if there is no pending one
// within banNoticeWindow of that ban, or the user is no longer linked to the banned account (an operator
// who unlinks a mistaken link takes its email away too). A post for an earlier ban never settles a later
// one, whose address the connector has not looked up yet.
func (s *AccountStore) settleBanNotice(connector, user string, bannedAt time.Time, state string, now time.Time) (AccountBan, error) {
	var ban AccountBan
	err := s.update(func(f *AccountsFile) error {
		for _, a := range f.Accounts {
			if a.Status != StatusBanned || a.Ban == nil || now.Sub(a.Ban.At) >= banNoticeWindow ||
				!a.Ban.At.Equal(bannedAt) || f.linkOwner(connector, user) != a {
				continue
			}
			for i := range a.Ban.Notices {
				n := &a.Ban.Notices[i]
				if n.Connector == connector && n.User == user && n.State == BanNoticePending {
					t := now.UTC()
					n.State, n.At = state, &t
					ban = *a.Ban
					ban.Notices = nil
					return nil
				}
			}
		}
		return errNoBanNotice
	})
	return ban, err
}

// endBanNotice moves a sending notice to state (sent, or failed: not tried again either way).
func (s *AccountStore) endBanNotice(connector, user string, at time.Time, state string) error {
	return s.update(func(f *AccountsFile) error {
		for _, a := range f.Accounts {
			if a.Ban == nil || !a.Ban.At.Equal(at) {
				continue
			}
			for i := range a.Ban.Notices {
				if n := &a.Ban.Notices[i]; n.Connector == connector && n.User == user && n.State == BanNoticeSending {
					n.State = state
				}
			}
		}
		return nil
	})
}

// banOutbox sends ban notices: from the sign-in mail's sender, through its server (emailSignIn.deliver).
type banOutbox struct {
	from *mail.Address
	send func(ctx context.Context, to string, msg []byte) error
}

// realAddress returns email if it is one bare address outside the pseudonymous domain, else "" and why.
func realAddress(email, domain string) (addr, why string) {
	email = strings.TrimSpace(email)
	if email == "" {
		return "", "none"
	}
	a, err := mail.ParseAddress(email)
	if err != nil || a.Address != email || len(email) > 254 || strings.ContainsAny(email, "\r\n") {
		return "", "invalid"
	}
	d, dom := strings.ToLower(email[strings.LastIndexByte(email, '@')+1:]), strings.ToLower(domain)
	if dom != "" && (d == dom || strings.HasSuffix(d, "."+dom)) {
		return "", "pseudonymous"
	}
	return email, ""
}

// banMailDate writes a day as the terms do: "7 December 2026".
func banMailDate(t time.Time) string { return t.UTC().Format("2 January 2006") }

// banMailText is the notice: one line with the rule and the appeal route, and the terms if known.
func banMailText(name, user string, ban AccountBan, termsURL string) string {
	if name == "" {
		name = "connector"
	}
	s := fmt.Sprintf("Your AIs@home account (%s user %s) was banned on %s for breaking this rule: %s. "+
		"A person decided it. To appeal, write to %s by %s (within %d days) with your %s user id, "+
		"the computer or task concerned, and why you think the ban is wrong.\n",
		name, user, banMailDate(ban.At), strings.TrimRight(ban.Rule, "."), banAppealAddress,
		banMailDate(ban.At.AddDate(0, 0, banAppealDays)), banAppealDays, name)
	if termsURL != "" {
		s += "\nTerms of use: " + termsURL + "\n"
	}
	return s
}

// banMessage builds the notice's mail: plain text, no tracking.
func banMessage(from *mail.Address, to, text string, now time.Time) []byte {
	id := make([]byte, 16)
	rand.Read(id)
	domain := from.Address[strings.LastIndexByte(from.Address, '@')+1:]
	hdr := []string{
		"From: " + from.String(),
		"To: <" + to + ">",
		"Subject: AIs@home: your account is banned",
		"Date: " + now.UTC().Format(time.RFC1123Z),
		"Message-ID: <" + hex.EncodeToString(id) + "@" + domain + ">",
		"MIME-Version: 1.0",
		"Auto-Submitted: auto-generated",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: quoted-printable",
	}
	var b bytes.Buffer
	b.WriteString(strings.Join(hdr, "\r\n") + "\r\n\r\n")
	qw := quotedprintable.NewWriter(&b)
	qw.Write([]byte(strings.ReplaceAll(text, "\n", "\r\n")))
	qw.Close()
	return b.Bytes()
}

// banNoticeAPI serves the connector's ban-notice calls. out is the mail's outbox: nil for the sign-in
// mail's (emailSignIn), tests set their own.
type banNoticeAPI struct {
	g   *Gateway
	out *banOutbox
}

// outbox returns where ban notices go: out, else the sign-in mail's sender and server, else nil.
func (b *banNoticeAPI) outbox() *banOutbox {
	if b.out != nil {
		return b.out
	}
	if b.g.email != nil {
		return &banOutbox{from: b.g.email.from, send: b.g.email.deliver}
	}
	return nil
}

// on reports whether c's ban notices are on and can be sent.
func (b *banNoticeAPI) on(c *connector) bool {
	return c.BanNotices && c.Accounts != nil && b.outbox() != nil
}

// list serves GET /v1/connectors/{id}/ban-notices: the connector's users of accounts
// banned with a rule who have not been told yet, {"notices": [{"user", "banned_at"}]}; none while the
// connector's ban_notices is off.
func (b *banNoticeAPI) list(w http.ResponseWriter, r *http.Request) {
	g := b.g
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	notices := []protocol.BanNotice{}
	if b.on(c) {
		notices = g.accounts.pendingBanNotices(c.ID, g.pilotNow())
	}
	writeJSON(w, http.StatusOK, protocol.BanNoticeList{Notices: notices})
}

// post serves POST /v1/connectors/{id}/ban-notices/{user}, {"email", "banned_at"}: the user's address
// at the connector ("" if it has none) for the ban the list gave. The notice settles once: a real address gets the mail now
// ({"sent": true}); a pseudonymous, missing or broken one, or a send that fails, settles it unsent
// ({"sent": false, "reason"}). No pending notice: 404, as for one settled before.
func (b *banNoticeAPI) post(w http.ResponseWriter, r *http.Request) {
	g := b.g
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	user := r.PathValue("user")
	var body struct {
		protocol.BanNoticeRequest
		Email *string `json:"email"` // in place of BanNoticeRequest.Email: a body without "email" is refused
	}
	if !decodeTaskBody(w, r, maxConnectorBody, &body) {
		return
	}
	switch {
	case !protocol.ValidExtID(user):
		apiError(w, http.StatusBadRequest, "user: the connector's own id, 1-64 letters, digits, '.', '_', ':' or '-'")
		return
	case body.Email == nil:
		apiError(w, http.StatusBadRequest, `email: the user's address, or "" if it has none`)
		return
	case body.BannedAt.IsZero():
		apiError(w, http.StatusBadRequest, "banned_at: the ban's time, as the list gave it")
		return
	}
	out := b.outbox()
	if !b.on(c) {
		apiError(w, http.StatusNotFound, "ban notices are off for this connector")
		return
	}
	now := g.pilotNow()
	addr, why := realAddress(*body.Email, c.Accounts.AddressDomain)
	state := BanNoticeSending
	if addr == "" {
		state = BanNoticeNoAddress
	}
	ban, err := g.accounts.settleBanNotice(c.ID, user, body.BannedAt, state, now)
	if errors.Is(err, errNoBanNotice) {
		apiError(w, http.StatusNotFound, err.Error())
		return
	} else if err != nil {
		g.log.Error("ban notice: accounts file not written; the connector asks again", "connector", c.ID, "user", user, "err", err)
		apiError(w, http.StatusServiceUnavailable, "accounts unavailable, try again")
		return
	}
	if addr == "" {
		g.log.Info("ban notice: no real address, nothing sent", "connector", c.ID, "user", user, "address", why)
		writeJSON(w, http.StatusOK, protocol.BanNoticeResult{Sent: false, Reason: why})
		return
	}
	msg := banMessage(out.from, addr, banMailText(c.Accounts.Name, user, ban, c.Accounts.TermsURL), now)
	ctx, cancel := context.WithTimeout(r.Context(), banSendTimeout)
	defer cancel()
	if err := out.send(ctx, addr, msg); err != nil {
		g.log.Warn("ban notice not sent; not tried again", "connector", c.ID, "user", user, "err", redactSMTP(err, addr))
		if ferr := g.accounts.endBanNotice(c.ID, user, ban.At, BanNoticeFailed); ferr != nil {
			g.log.Error("ban notice: failure not recorded (stays sending)", "connector", c.ID, "user", user, "err", ferr)
		}
		writeJSON(w, http.StatusOK, protocol.BanNoticeResult{Sent: false, Reason: "failed"})
		return
	}
	if err := g.accounts.endBanNotice(c.ID, user, ban.At, BanNoticeSent); err != nil {
		g.log.Error("ban notice sent, not recorded (stays sending)", "connector", c.ID, "user", user, "err", err)
	}
	g.log.Info("ban notice sent", "connector", c.ID, "user", user)
	writeJSON(w, http.StatusOK, protocol.BanNoticeResult{Sent: true})
}
