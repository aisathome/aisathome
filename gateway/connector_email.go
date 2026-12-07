// The address "Run on BOINC" gives the connector's new user: the person's real one (owner, 2026-12-07).
// BOINC joins a volunteer's projects by address (the cross-project id), so stats sites add up their
// credit and Gridcoin pays it; a made-up address leaves our project out of that.
//
// The guard against registering someone else's address on our project: the gateway passes on only an
// address it knows is the account's, or one the person confirmed with a code mailed to it.
//
//   - Known: the account's contact address (contact.go), which came from a verified source: Google's
//     verified address, GitHub's primary verified address, or the address an email account signs in
//     with (matched against its keyed hash); and, for an email account, the address it signs in with
//     (its keyed hash matches what was typed). The form starts with the contact address.
//   - Any other address, when the gateway can send mail (email sign-in is configured): the form's
//     values wait in memory (addressChecks) while a six-digit code goes to the address; the request is
//     made only once the person enters it, within emailCodeTTL and emailCodeTries guesses. The mail is
//     sent under the sign-in's limits (emailSignIn.queueCheck). Without mail, only a known address works.
//
// The gateway still keeps no connector user's address (connector_requests.go): the address is in the
// pending request, or in memory while its code is out, and nowhere else.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// reasonEmailTaken: a connector's reason for refusing create_link because the address has a user
// already; the page offers to link that user with its password.
const reasonEmailTaken = "email_taken"

// knownAddress is the account's address the gateway knows is its own, for the "Run on BOINC" form to
// start with: the contact address, which only ever comes from a verified source (contact.go). "" if none.
func knownAddress(a Account) string {
	switch a.ContactSource {
	case ContactGoogle, ContactGitHub, ContactEmail:
		if a.ContactConsentAt != nil {
			return a.ContactEmail
		}
	}
	return ""
}

// verifiedAddress: addr is account a's own as far as the gateway knows without a code: its contact
// address, or the address an email account signs in with (e, the email sign-in, nil if off).
func verifiedAddress(e *emailSignIn, a Account, addr string) bool {
	if k := knownAddress(a); k != "" && strings.EqualFold(k, addr) {
		return true
	}
	if e == nil || len(a.EmailMACs) == 0 {
		return false
	}
	norm, ok := normaliseEmail(addr)
	return ok && emailMatch(a.EmailMACs, e.macs(norm))
}

// addressCheck is a "Run on BOINC" form waiting for the code mailed to its address.
type addressCheck struct {
	q       connRequest // the request to make once the code is right
	terms   string      // the terms_url the form's box accepted ("" without one)
	code    [32]byte    // the code's SHA-256
	expires time.Time
	fails   int
}

// addressChecks holds the waiting forms by account and connector, one each; a restart drops them.
type addressChecks struct {
	mu sync.Mutex
	m  map[string]*addressCheck // account "|" connector
}

func (c *addressChecks) put(account, connector string, chk *addressCheck) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]*addressCheck{}
	}
	c.m[account+"|"+connector] = chk
}

// waiting returns the address whose code account's form for connector waits for ("" if none).
func (c *addressChecks) waiting(account, connector string, now time.Time) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if chk := c.m[account+"|"+connector]; chk != nil && now.Before(chk.expires) {
		return chk.q.Email
	}
	return ""
}

func (c *addressChecks) drop(account, connector string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, account+"|"+connector)
}

var (
	errCheckNone  = errors.New("no code is waiting (or it is over 10 minutes old): fill in Run on BOINC again for a new one")
	errCheckWrong = errors.New("that code is not right: check the mail and type its six digits")
	errCheckOut   = errors.New("that code is not right, and that was the last try: fill in Run on BOINC again for a new one")
)

// take returns account's waiting form for connector if code is its code, and forgets it. A wrong code
// counts; the emailCodeTries-th forgets it.
func (c *addressChecks) take(account, connector, code string, now time.Time) (*addressCheck, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := account + "|" + connector
	chk := c.m[k]
	if chk == nil || !now.Before(chk.expires) {
		delete(c.m, k)
		return nil, errCheckNone
	}
	got := sha256.Sum256([]byte(strings.TrimSpace(code)))
	if subtle.ConstantTimeCompare(got[:], chk.code[:]) == 1 {
		delete(c.m, k)
		return chk, nil
	}
	if chk.fails++; chk.fails >= emailCodeTries {
		delete(c.m, k)
		return nil, errCheckOut
	}
	return nil, errCheckWrong
}

// expire forgets the forms whose code is over.
func (c *addressChecks) expire(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, chk := range c.m {
		if !now.Before(chk.expires) {
			delete(c.m, k)
		}
	}
}

// startCheck mails a code for q's address (account's "Run on" form for connector c) and keeps the form
// until the code comes back (finishCheck).
func (e *emailSignIn) startCheck(account string, c *connector, q *connRequest) error {
	norm, ok := normaliseEmail(q.Email)
	if !ok {
		return errors.New("type one plain email address, such as name@example.org")
	}
	code := e.queueCheck(q.Email, norm, account, c.Accounts.Name)
	if code == "" {
		return errors.New("we cannot send a code to that address just now: try again in a few minutes")
	}
	e.checks.put(account, c.ID, &addressCheck{q: *q, terms: c.Accounts.TermsURL, code: sha256.Sum256([]byte(code)),
		expires: e.cfg.Now().Add(emailCodeTTL)})
	e.log.Info("connector address check mailed", "connector", c.ID) // never the address
	return nil
}

// finishCheck takes the code mailed for account's "Run on" form for connector c and returns the request
// the form asked for, to make now.
func (e *emailSignIn) finishCheck(account string, c *connector, code string) (*connRequest, error) {
	chk, err := e.checks.take(account, c.ID, code, e.cfg.Now())
	if err != nil {
		return nil, err
	}
	if chk.terms != c.Accounts.TermsURL {
		return nil, fmt.Errorf("the %s project's terms of use changed meanwhile: fill in Run on %s again", c.Accounts.Name, c.Accounts.Name)
	}
	return &chk.q, nil
}
