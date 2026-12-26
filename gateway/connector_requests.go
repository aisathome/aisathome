// Connector requests: what a signed-in person asks a
// connector to do for their account. The connector (the BOINC bridge, with BOINC's stock web RPCs)
// carries it out and answers; the gateway finishes it. Kinds:
//
//	create_link  "Run on BOINC": the connector creates a user (BOINC: create_account.php) with the
//	             person's display name, their own address (one the gateway knows is theirs, or one they
//	             confirmed with a mailed code: connector_email.go) and, if they chose one, their
//	             password's hash, and answers with the user id and its attach-only key; the account is
//	             linked to that user. With a terms_url (ConnectorAccounts) the form asks the person to
//	             accept the connector's terms of use, and the request carries that consent. If the
//	             address has a user already, the connector says no with the reason "email_taken", and
//	             the page offers to link that user with its password (a claim).
//	claim        "Claim a BOINC account": the person pastes their full account key (BOINC's
//	             authenticator: it logs in to the account, unlike the weak key, which BOINC means to be
//	             shared), or gives the user's address and password, sent as BOINC's password hash; the
//	             connector looks the user up by the key (BOINC: am_get_info.php) or the address and hash
//	             (lookup_account.php) and answers the user id and its attach-only key, and the user is
//	             linked to the account, merging the unclaimed account that user's pilots made (claimLink).
//	show_password "Show my BOINC password", for a user the connector made without a chosen password: the
//	             request names the user, its address (the pseudonymous one, or the one the person types:
//	             the gateway does not keep their own) and the create_link request that made it; the
//	             connector derives the password it chose again, checks it with BOINC
//	             (lookup_account.php) and answers it. The password is never written to the database or
//	             a log: it waits in memory (passwordShelf) until the account page shows it once, for
//	             passwordShown at most. showPasswordPerDay a day.
//	set_email    no longer made (stock BOINC's am_set_info.php is disabled); a request left from before
//	             is still carried out if the connector can.
//
// States: pending (the connector has not answered), verified (it said yes; the gateway is linking),
// done, and failed (it said no, the link was refused, or it did not answer within
// connectorRequestTTL). The address and password hash leave the record when it stops being pending,
// the attach key when it is done or failed (a link keeps it in the accounts file). The connector sees
// pending requests only, and never which account asked. Finished requests are deleted after
// connectorRequestKeep. The gateway never stores a connector user's address: the person's own one
// passes through a pending request only, and the pseudonymous one of a user made before real addresses
// is derived (pseudonymousAddress).
//
// A link spans two stores, the accounts file and the science database. The steps run under
// g.linkMu (with pilot binds, so no bind slips between them) in an order that a crash anywhere
// finishes on the next sweep: the verdict and the unclaimed account to merge (verified), then the
// accounts file (claimLink), then the pilot records, their daily credit and the request's end in one
// transaction (completeRequest). While the link moves, that user's connected pilots are dropped and
// reconnect as the new account's.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/aisathome/aisathome/protocol"
)

// Request kinds and states (protocol/connector.go).
const (
	reqCreateLink = protocol.RequestCreateLink
	reqClaim      = protocol.RequestClaim
	reqSetEmail   = protocol.RequestSetEmail
	reqShowPW     = protocol.RequestShowPassword

	reqPending  = protocol.RequestPending
	reqVerified = protocol.RequestVerified
	reqDone     = protocol.RequestDone
	reqFailed   = protocol.RequestFailed
)

const (
	// connectorRequestTTL: a request the connector has not answered by then fails.
	connectorRequestTTL = 24 * time.Hour
	// connectorRequestKeep: finished requests are deleted this long after their end.
	connectorRequestKeep = 30 * 24 * time.Hour
	// connectorRequestsPerDay: requests an account may make in 24 hours.
	connectorRequestsPerDay = 10
	// connectorRequestsOpen: pending requests a connector may have; more wait (people try later).
	connectorRequestsOpen = 200
	// connectorRequestSweep: how often expiry and unfinished links are looked at.
	connectorRequestSweep = time.Minute
	// showPasswordPerDay: "Show my BOINC password" requests an account may make in 24 hours.
	showPasswordPerDay = 3
	// passwordShown: how long a connector's password waits in memory for the page to show it.
	passwordShown = 15 * time.Minute
)

var (
	errRequestOpen  = errors.New("a request is already waiting for an answer: reload this page in a few seconds")
	errRequestLimit = errors.New("too many requests today: try again tomorrow")
	errRequestBusy  = errors.New("too many requests are waiting right now: try again in a few minutes")
	errPasswordDay  = errors.New("you asked for your password 3 times today: try again tomorrow")
)

// connRequest is one request's record.
type connRequest struct {
	ID, Connector, Kind, Account, State string
	User                                string // the connector's user (claim, set_email; create_link once done)
	UserName                            string // create_link: the display name
	Email                               string // create_link, set_email: the address, while pending
	PasswdHash                          string // create_link: the password's hash, while pending ("" = none chosen)
	AttachKey                           string // claim: the account key to check, then the answer's attach key; create_link: the answer's; until done
	OwnEmail                            bool
	OwnPassword                         bool   // create_link: the person chose the password (PasswdHash, while pending)
	CreateRequest                       string // show_password: the create_link request that made the user
	Consent                             bool   // create_link: the person accepted the connector's terms of use
	From                                string // the unclaimed account merged (verified, done)
	Error                               string
	Reason                              string // failed: the connector's reason word, if it gave a known one (reasonEmailTaken)
	Created, Updated                    time.Time
}

const reqCols = `id, connector, kind, account, state, ext_user, user_name, email, passwd_hash, attach_key, own_email,
	consent, from_account, error, created_at, updated_at, own_password, create_request, reason`

func scanRequest(r rowScanner) (*connRequest, error) {
	var q connRequest
	var created, updated string
	if err := r.Scan(&q.ID, &q.Connector, &q.Kind, &q.Account, &q.State, &q.User, &q.UserName, &q.Email, &q.PasswdHash,
		&q.AttachKey, &q.OwnEmail, &q.Consent, &q.From, &q.Error, &created, &updated, &q.OwnPassword, &q.CreateRequest, &q.Reason); err != nil {
		return nil, err
	}
	if t := parsePTime(sql.NullString{String: created, Valid: true}); t != nil {
		q.Created = *t
	}
	if t := parsePTime(sql.NullString{String: updated, Valid: true}); t != nil {
		q.Updated = *t
	}
	return &q, nil
}

var errNoRequest = &taskErr{code: http.StatusNotFound, msg: "no such request"}

func newRequestID() string {
	b := make([]byte, protocol.RequestIDHexLen/2)
	rand.Read(b)
	return protocol.RequestIDPrefix + hex.EncodeToString(b)
}

// addRequest stores a new pending request unless its account has one open (pending or verified)
// for the same connector, made connectorRequestsPerDay in the last day, or the connector has
// connectorRequestsOpen pending.
func (s *scienceDB) addRequest(q *connRequest, now time.Time) error {
	ctx, cancel := pilotCtx()
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return s.fail("request add", q.Connector, err)
	}
	defer tx.Rollback()
	var open, today, passwords, waiting int
	day := ptime(now.Add(-24 * time.Hour))
	if err := tx.QueryRowContext(ctx, `SELECT
		COUNT(CASE WHEN connector = ? AND state IN ('pending', 'verified') THEN 1 END),
		COUNT(CASE WHEN created_at > ? THEN 1 END),
		COUNT(CASE WHEN kind = 'show_password' AND created_at > ? THEN 1 END) FROM connector_requests WHERE account = ?`,
		q.Connector, day, day, q.Account).Scan(&open, &today, &passwords); err != nil {
		return s.fail("request add", q.Connector, err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM connector_requests WHERE connector = ? AND state = 'pending'`,
		q.Connector).Scan(&waiting); err != nil {
		return s.fail("request add", q.Connector, err)
	}
	switch {
	case open > 0:
		return errRequestOpen
	case today >= connectorRequestsPerDay:
		return errRequestLimit
	case q.Kind == reqShowPW && passwords >= showPasswordPerDay:
		return errPasswordDay
	case waiting >= connectorRequestsOpen:
		return errRequestBusy
	}
	q.ID, q.State, q.Created, q.Updated = newRequestID(), reqPending, now, now
	if _, err := tx.ExecContext(ctx, `INSERT INTO connector_requests (id, connector, kind, account, state, ext_user, user_name,
		email, passwd_hash, attach_key, own_email, consent, created_at, updated_at, own_password, create_request)
		VALUES (?, ?, ?, ?, 'pending', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		q.ID, q.Connector, q.Kind, q.Account, q.User, q.UserName, q.Email, q.PasswdHash, q.AttachKey, q.OwnEmail, q.Consent,
		ptime(now), ptime(now), q.OwnPassword, q.CreateRequest); err != nil {
		return s.fail("request add", q.Connector, err)
	}
	if err := tx.Commit(); err != nil {
		return s.fail("request add", q.Connector, err)
	}
	s.shown.drop(q.Account, q.Connector) // a password still unread belongs to an older request
	return nil
}

// request returns connector's request id (connector "" matches any).
func (s *scienceDB) request(connector, id string) (*connRequest, error) {
	if !protocol.ValidRequestID(id) {
		return nil, errNoRequest
	}
	ctx, cancel := pilotCtx()
	defer cancel()
	q, err := scanRequest(s.db.QueryRowContext(ctx, `SELECT `+reqCols+` FROM connector_requests WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && connector != "" && q.Connector != connector) {
		return nil, errNoRequest
	}
	if err != nil {
		return nil, s.fail("request read", connector, err)
	}
	return q, nil
}

// requests lists requests: connector's in state (oldest first), or account's (newest first; connector
// and state ""), at most limit.
func (s *scienceDB) requests(connector, state, account string, limit int) ([]*connRequest, error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	q, args := `SELECT `+reqCols+` FROM connector_requests WHERE connector = ? AND state = ? ORDER BY created_at, id LIMIT ?`,
		[]any{connector, state, limit}
	if account != "" {
		q, args = `SELECT `+reqCols+` FROM connector_requests WHERE account = ? ORDER BY created_at DESC, id LIMIT ?`,
			[]any{account, limit}
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, s.fail("request list", connector, err)
	}
	defer rows.Close()
	var out []*connRequest
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, s.fail("request list", connector, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, s.fail("request list", connector, err)
	}
	return out, nil
}

// verifyRequest records the connector's yes on a pending request: its user, the key it answered
// (create_link; "" keeps the stored one), and the unclaimed account to merge. The address, password
// hash and display name go. False if the request is not pending.
func (s *scienceDB) verifyRequest(id, user, key, from string, now time.Time) (bool, error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	res, err := s.db.ExecContext(ctx, `UPDATE connector_requests SET state = 'verified', ext_user = ?,
		attach_key = CASE WHEN ? != '' THEN ? ELSE attach_key END, from_account = ?, email = '', passwd_hash = '', user_name = '', updated_at = ?
		WHERE id = ? AND state = 'pending'`, user, key, key, from, ptime(now), id)
	if err != nil {
		return false, s.fail("request verify", "", err)
	}
	n, _ := res.RowsAffected()
	if n == 1 {
		s.dropWAL()
	}
	return n == 1, nil
}

// failRequest fails a request in one of states with msg (shown to the person), blanking the address,
// password hash, display name and key. False if it was in none of them.
func (s *scienceDB) failRequest(id, msg string, now time.Time, states ...string) (bool, error) {
	return s.failRequestWhy(id, msg, "", now, states...)
}

// failRequestWhy is failRequest with the connector's reason word (reasonEmailTaken, or "").
func (s *scienceDB) failRequestWhy(id, msg, reason string, now time.Time, states ...string) (bool, error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	in := "'" + strings.Join(states, "', '") + "'" // the constants above, never input
	res, err := s.db.ExecContext(ctx, `UPDATE connector_requests SET state = 'failed', error = ?, reason = ?, email = '', passwd_hash = '', user_name = '',
		attach_key = '', updated_at = ? WHERE id = ? AND state IN (`+in+`)`, msg, reason, ptime(now), id)
	if err != nil {
		return false, s.fail("request fail", "", err)
	}
	n, _ := res.RowsAffected()
	if n == 1 {
		s.dropWAL()
	}
	return n == 1, nil
}

// setRequestFrom records the unclaimed account a verified request merged.
func (s *scienceDB) setRequestFrom(id, from string) error {
	ctx, cancel := pilotCtx()
	defer cancel()
	if _, err := s.db.ExecContext(ctx, `UPDATE connector_requests SET from_account = ? WHERE id = ? AND state = 'verified'`, from, id); err != nil {
		return s.fail("request from", "", err)
	}
	return nil
}

// dropWAL checkpoints the WAL and truncates it after a write that blanked a request's address, hash
// or key: secure_delete overwrites the database file's pages, but older copies of them stay in the WAL
// until it is truncated.
func (s *scienceDB) dropWAL() {
	if s.path == "" {
		return
	}
	ctx, cancel := pilotCtx()
	defer cancel()
	var busy, logFrames, done int
	err := s.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &done)
	if err == nil && busy == 0 {
		s.walDirty.Store(false)
		return
	}
	s.walDirty.Store(true) // the request sweep tries again
	if s.log != nil {
		s.log.Warn("science database: WAL not truncated after blanking a request; retrying at the next sweep", "busy", busy, "err", err)
	}
}

// legacyClaimError is what a person sees for a claim made with a weak key before the account-key change.
const legacyClaimError = "claims now need your full account key (not the weak key); please claim again"

// failOldClaims fails the pending claims made before a claim needed the full account key (they hold a
// weak key and a user id): no connector can check them as an account key.
func (s *scienceDB) failOldClaims(now time.Time) error {
	ctx, cancel := pilotCtx()
	defer cancel()
	res, err := s.db.ExecContext(ctx, `UPDATE connector_requests SET state = 'failed', error = ?, attach_key = '', updated_at = ?
		WHERE kind = 'claim' AND state = 'pending' AND ext_user != ''`,
		legacyClaimError, ptime(now))
	if err != nil {
		return s.fail("request old claims", "", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.dropWAL()
	}
	return nil
}

// completeRequest ends a verified request: the pilot records and daily credit of the merged account
// from (if any) move to to, and the request is done (its key blanked), in one transaction.
func (s *scienceDB) completeRequest(id, from, to string, now time.Time) error {
	ctx, cancel := pilotCtx()
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return s.fail("request complete", "", err)
	}
	defer tx.Rollback()
	if from != "" && to != "" && from != to {
		for _, q := range []string{
			`UPDATE pilots SET account = ? WHERE account = ?`,
			`INSERT INTO pilot_credit_days (account, day, credit) SELECT ?, day, credit FROM pilot_credit_days WHERE account = ?
				ON CONFLICT (account, day) DO UPDATE SET credit = credit + excluded.credit`,
		} {
			if _, err := tx.ExecContext(ctx, q, to, from); err != nil {
				return s.fail("request complete", "", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM pilot_credit_days WHERE account = ?`, from); err != nil {
			return s.fail("request complete", "", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE connector_requests SET state = 'done', attach_key = '', from_account = ?, updated_at = ?
		WHERE id = ? AND state = 'verified'`, from, ptime(now), id); err != nil {
		return s.fail("request complete", "", err)
	}
	if err := tx.Commit(); err != nil {
		return s.fail("request complete", "", err)
	}
	s.dropWAL()
	return nil
}

// expireRequests fails the pending requests older than connectorRequestTTL and deletes the finished
// ones older than connectorRequestKeep.
func (s *scienceDB) expireRequests(now time.Time) error {
	ctx, cancel := pilotCtx()
	defer cancel()
	res, err := s.db.ExecContext(ctx, `UPDATE connector_requests SET state = 'failed', error = ?, email = '', passwd_hash = '',
		user_name = '', attach_key = '', updated_at = ? WHERE state = 'pending' AND created_at <= ?`,
		"no answer in time; please try again", ptime(now), ptime(now.Add(-connectorRequestTTL)))
	if err != nil {
		return s.fail("request expire", "", err)
	}
	expired, _ := res.RowsAffected()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM connector_requests WHERE state IN ('done', 'failed') AND updated_at <= ?`,
		ptime(now.Add(-connectorRequestKeep))); err != nil {
		return s.fail("request expire", "", err)
	}
	if expired > 0 {
		s.dropWAL()
	}
	return nil
}

// verifiedRequests lists the requests whose link has not finished (a crash or a write error).
func (s *scienceDB) verifiedRequests() ([]*connRequest, error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT `+reqCols+` FROM connector_requests WHERE state = 'verified' ORDER BY updated_at LIMIT 100`)
	if err != nil {
		return nil, s.fail("request list", "", err)
	}
	defer rows.Close()
	var out []*connRequest
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, s.fail("request list", "", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// accountPilots lists account's pilots, newest first, at most limit.
func (s *scienceDB) accountPilots(account string, limit int) ([]*Pilot, error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT `+pilotCols+` FROM pilots WHERE account = ? ORDER BY created_at DESC, id LIMIT ?`, account, limit)
	if err != nil {
		return nil, s.fail("pilot list", "", err)
	}
	defer rows.Close()
	var out []*Pilot
	for rows.Next() {
		p, err := scanPilot(rows)
		if err != nil {
			return nil, s.fail("pilot list", "", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// accountHosts is what the account page's table of computers needs of all of account's pilots, however many
// there are: the newest pilot of each connector host (newest), the pilots that have not ended (live), and
// the connectors one of its pilots has connected through (ran).
func (s *scienceDB) accountHosts(account string) (newest, live []*Pilot, ran map[string]bool, err error) {
	ctx, cancel := pilotCtx()
	defer cancel()
	list := func(query string) ([]*Pilot, error) {
		rows, err := s.db.QueryContext(ctx, query, account)
		if err != nil {
			return nil, s.fail("pilot hosts", "", err)
		}
		defer rows.Close()
		var out []*Pilot
		for rows.Next() {
			p, err := scanPilot(rows)
			if err != nil {
				return nil, s.fail("pilot hosts", "", err)
			}
			out = append(out, p)
		}
		return out, rows.Err()
	}
	// SQLite takes a group's other columns from the row with its MAX.
	if newest, err = list(`SELECT ` + pilotCols + ` FROM (SELECT ` + pilotCols + `, MAX(created_at) FROM pilots
		WHERE account = ? AND ext_host != '' GROUP BY connector, ext_host) ORDER BY created_at DESC, id`); err != nil {
		return nil, nil, nil, err
	}
	if live, err = list(`SELECT ` + pilotCols + ` FROM pilots WHERE account = ? AND ext_host != '' AND state != 'ended'
		ORDER BY created_at DESC, id`); err != nil {
		return nil, nil, nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT connector FROM pilots WHERE account = ? AND first_connected_at IS NOT NULL`, account)
	if err != nil {
		return nil, nil, nil, s.fail("pilot hosts", "", err)
	}
	defer rows.Close()
	ran = map[string]bool{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, nil, nil, s.fail("pilot hosts", "", err)
		}
		ran[c] = true
	}
	return newest, live, ran, rows.Err()
}

// ---------------------------------------------------------------- the connector's side

// view is a pending request as its connector sees it: what it needs to carry it out, never the account
// that asked.
func (q *connRequest) view() protocol.ConnectorRequest {
	v := protocol.ConnectorRequest{ID: q.ID, Kind: q.Kind, Created: q.Created, Email: q.Email, OwnEmail: q.OwnEmail}
	switch q.Kind {
	case reqCreateLink:
		v.UserName, v.PasswdHash, v.Consent = q.UserName, q.PasswdHash, q.Consent
	case reqClaim:
		v.AccountKey, v.PasswdHash = q.AttachKey, q.PasswdHash
	case reqSetEmail:
		v.User = q.User
	case reqShowPW:
		v.User, v.CreateRequest = q.User, q.CreateRequest
	}
	return v
}

func (g *Gateway) handleRequestList(w http.ResponseWriter, r *http.Request) {
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	g.linkMu.Lock()
	err := g.sci.failOldClaims(g.pilotNow()) // never listed as an account key
	g.linkMu.Unlock()
	if err != nil {
		taskError(w, err)
		return
	}
	qs, err := g.sci.requests(c.ID, reqPending, "", protocol.RequestListMax)
	if err != nil {
		taskError(w, err)
		return
	}
	out := protocol.RequestList{Requests: make([]protocol.ConnectorRequest, len(qs))}
	for i, q := range qs {
		out.Requests[i] = q.view()
	}
	writeJSON(w, http.StatusOK, out)
}

var (
	emailLikeRe = regexp.MustCompile(`[^\s@]+@[^\s@]+`)
	hexRunRe    = regexp.MustCompile(`[0-9A-Fa-f]{24,}`)
)

// redactRequestError takes out of a connector's error text what the person sent it (address, password
// hash, keys) and anything that looks like an address or a key, so that the failed record keeps none.
func redactRequestError(s string, q *connRequest) string {
	for _, v := range []string{q.Email, q.PasswdHash, q.AttachKey} {
		if len(v) >= 4 {
			s = strings.ReplaceAll(s, v, "[redacted]")
		}
	}
	s = emailLikeRe.ReplaceAllString(s, "[redacted]")
	return hexRunRe.ReplaceAllString(s, "[redacted]")
}

// cleanRequestError keeps a connector's error text short, printable and on one line: the person sees it.
func cleanRequestError(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200])
	}
	return s
}

// handleRequestResult takes a connector's answer to a pending request:
//
//	{"ok": true, "user": "<id>", "key": "<user>_<secret>"}   create_link: the user it made; claim: the user
//	                                                         the account key belongs to; and its attach key
//	{"ok": true}                                             set_email (done)
//	{"ok": false, "error": "<short text>"}                   it could not: the person sees the text
//	{"ok": false, "error": "...", "reason": "email_taken"}  create_link: the address has a user already;
//	                                                         the page offers to link it with its password
//
// The same answer again is accepted (the request as it is now); a different one after the first is a
// conflict.
func (g *Gateway) handleRequestResult(w http.ResponseWriter, r *http.Request) {
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	// Password: show_password only, never stored or logged. Reason, with ok false: a known word
	// (reasonEmailTaken) is kept; others are ignored.
	var body struct {
		protocol.RequestAnswer
		OK *bool `json:"ok"` // in place of RequestAnswer.OK: an answer without "ok" is refused
	}
	if !decodeTaskBody(w, r, maxConnectorBody, &body) {
		return
	}
	if body.OK == nil {
		apiError(w, http.StatusBadRequest, "ok: true or false")
		return
	}
	g.linkMu.Lock() // the request is read and changed in one step: concurrent retries see each other
	defer g.linkMu.Unlock()
	q, err := g.sci.request(c.ID, r.PathValue("rid"))
	if err != nil {
		taskError(w, err)
		return
	}
	now := g.pilotNow()
	if !*body.OK {
		msg := redactRequestError(cleanRequestError(body.Error), q)
		if msg == "" {
			apiError(w, http.StatusBadRequest, "error: say why, in a few words (the person sees it)")
			return
		}
		reason := ""
		if body.Reason == reasonEmailTaken && q.Kind == reqCreateLink {
			reason = body.Reason
		}
		failed, err := g.sci.failRequestWhy(q.ID, msg, reason, now, reqPending) // a yes already taken stands
		if failed && q.Kind == reqShowPW {
			g.sci.shown.drop(q.Account, q.Connector) // no older password beside the refusal
		}
		g.answerRequest(w, c, q.ID, err, failed || q.State == reqFailed, "failed")
		return
	}
	if q.Kind == reqClaim && q.User != "" && q.State == reqPending {
		// A claim from before the account-key change (a weak key and a user id): no reply may verify it,
		// also one already in flight when the listing or the sweep would have failed it.
		_, err := g.sci.failRequest(q.ID, legacyClaimError, now, reqPending)
		if err == nil {
			err = &taskErr{code: http.StatusConflict, msg: "this claim was made with a weak key; it is failed, the person claims again"}
		}
		taskError(w, err)
		return
	}
	if q.Kind == reqShowPW {
		// The password goes to memory, for the page to show once; the record keeps only that it was answered.
		if !connectorPasswordRe.MatchString(body.Password) || body.User != "" || body.Key != "" {
			apiError(w, http.StatusBadRequest, "password: the user's password, 8 to 128 printable characters, and no user or key")
			return
		}
		verified := false
		if q.State == reqPending {
			if verified, err = g.sci.verifyRequest(q.ID, q.User, "", "", now); err == nil && verified {
				g.sci.shown.put(q.ID, q.Account, q.Connector, q.User, body.Password, q.Email, now)
				err = g.sci.completeRequest(q.ID, "", "", now)
			}
		}
		// Again after the first: the same password is a retry; another one, or one the gateway no longer
		// remembers (a restart, or after passwordShown), is a conflict.
		same := (q.State == reqVerified || q.State == reqDone) && g.sci.shown.sameAnswer(q.ID, body.Password, now)
		g.answerRequest(w, c, q.ID, err, verified || same, "ok")
		return
	}
	if body.Password != "" {
		apiError(w, http.StatusBadRequest, "password: only for show_password")
		return
	}
	user, key := q.User, ""
	switch q.Kind {
	case reqCreateLink, reqClaim:
		if keyUser, ok := protocol.AttachKeyUser(body.Key); !protocol.ValidExtID(body.User) || !ok || keyUser != body.User {
			apiError(w, http.StatusBadRequest, "user (the id it made, or the account key's) and key (its attach key, \"<user>_<secret>\") are needed")
			return
		}
		user, key = body.User, body.Key
	default:
		if (body.User != "" && body.User != q.User) || body.Key != "" {
			apiError(w, http.StatusBadRequest, "this request names its user and key already")
			return
		}
	}
	from := ""
	if q.Kind != reqSetEmail {
		if id, st := g.accounts.linkHolder(c.ID, user); st == StatusUnclaimed {
			from = id
		}
	}
	verified, err := g.sci.verifyRequest(q.ID, user, key, from, now)
	if err == nil && verified {
		var v *connRequest
		if v, err = g.sci.request(c.ID, q.ID); err == nil {
			g.finishRequest(v)
		}
	}
	// The same answer again: a verified request against the answer it stored, a done one against the link
	// that answer made.
	same := (q.State == reqVerified && (q.Kind == reqSetEmail || (q.User == user && q.AttachKey == key))) ||
		(q.State == reqDone && (q.Kind == reqSetEmail || g.accounts.linkedWithKey(q.Account, c.ID, user, key)))
	g.answerRequest(w, c, q.ID, err, verified || same, "ok")
}

// answerRequest answers a result call with the request as it is now, or a conflict if the request
// had already ended otherwise.
func (g *Gateway) answerRequest(w http.ResponseWriter, c *connector, id string, err error, ok bool, what string) {
	if err != nil {
		taskError(w, err)
		return
	}
	q, err := g.sci.request(c.ID, id)
	if err != nil {
		taskError(w, err)
		return
	}
	if !ok {
		apiError(w, http.StatusConflict, "this request is "+q.State+" already; an answer "+what+" does not change it")
		return
	}
	writeJSON(w, http.StatusOK, protocol.RequestResult{Request: protocol.RequestStatus{ID: q.ID, Kind: q.Kind, State: q.State, Error: q.Error}})
}

// finishRequest links a verified request (caller holds g.linkMu). A refused link fails it; a write
// error leaves it verified for the sweep to finish.
func (g *Gateway) finishRequest(q *connRequest) {
	now := g.pilotNow()
	name := q.Connector
	if c := g.connector(q.Connector); c != nil && c.Accounts != nil {
		name = c.Accounts.Name
	}
	switch q.Kind {
	case reqCreateLink, reqClaim:
		link := AccountLink{AttachKey: q.AttachKey, Via: LinkClaimed, OwnEmail: q.OwnEmail}
		if q.Kind == reqCreateLink {
			link.Via, link.OwnEmail = LinkCreated, q.OwnEmail
			link.CreateRequest, link.OwnPassword = q.ID, q.OwnPassword
		}
		// The unclaimed account the merge deletes is saved on the request first, inside the accounts
		// file's lock (the file as it is then, operator changes included), so a crash after the merge
		// still leaves the sweep its id.
		keep := func(id string) error {
			if id == q.From {
				return nil
			}
			if err := g.sci.setRequestFrom(q.ID, id); err != nil {
				return err
			}
			q.From = id
			return nil
		}
		from, err := g.accounts.claimLink(q.Account, q.Connector, q.User, link, now, keep)
		var refused string
		switch {
		case errors.Is(err, errLinkTaken):
			refused = "this " + name + " account is linked to another AIs@home account"
		case errors.Is(err, errClaimInactive):
			refused = "a closed account cannot link a " + name + " account"
		case err != nil:
			g.log.Error("connector request: accounts file not written; the sweep retries", "request", q.ID, "err", err)
			return
		}
		if refused != "" {
			if _, err := g.sci.failRequest(q.ID, refused, now, reqVerified); err != nil {
				g.log.Error("connector request not failed", "request", q.ID, "err", err)
			}
			g.log.Info("connector request refused", "connector", q.Connector, "request", q.ID, "kind", q.Kind)
			return
		}
		if from == "" {
			from = q.From // merged before a crash: the records still follow
		}
		// Its ledger entry first (its pilots' final credit, pilot_ledger.go), saved, then the records: a
		// crash between leaves the request verified, and the sweep's retry finds nothing more to move.
		if from != "" {
			g.credit.mergeAccount(from, q.Account)
			// Saved even if this retry merged nothing: an earlier try's merge may not be on disk yet.
			if err := g.credit.save(); err != nil {
				g.log.Error("connector request: credit ledger not saved; the sweep retries", "request", q.ID, "err", err)
				return
			}
		}
		if err := g.sci.completeRequest(q.ID, from, q.Account, now); err != nil {
			g.log.Error("connector request: pilot records not moved; the sweep retries", "request", q.ID, "err", err)
			return
		}
		g.log.Info("connector user linked", "connector", q.Connector, "request", q.ID, "kind", q.Kind, "merged", from != "")
		if from != "" {
			g.sweepNodes() // the merged account's pilots go now and reconnect as the account's
		}
	case reqShowPW: // answered, with the password shown or lost (a crash between): the person can ask again
		if err := g.sci.completeRequest(q.ID, "", "", now); err != nil {
			g.log.Error("connector request not completed; the sweep retries", "request", q.ID, "err", err)
		}
	case reqSetEmail:
		if err := g.accounts.setLinkOwnEmail(q.Account, q.Connector, q.User); err != nil {
			g.log.Error("connector request: accounts file not written; the sweep retries", "request", q.ID, "err", err)
			return
		}
		if err := g.sci.completeRequest(q.ID, "", "", now); err != nil {
			g.log.Error("connector request not completed; the sweep retries", "request", q.ID, "err", err)
		}
	}
}

// sweepRequests fails requests nobody answered, deletes old ones and finishes interrupted links.
func (g *Gateway) sweepRequests() {
	if g.sci == nil || g.accounts == nil {
		return
	}
	g.sci.shown.expire(g.pilotNow()) // a password nobody came for is gone after passwordShown
	if g.email != nil {
		g.email.checks.expire(g.email.cfg.Now()) // a form whose code is over
	}
	g.linkMu.Lock()
	defer g.linkMu.Unlock()
	if err := g.sci.expireRequests(g.pilotNow()); err != nil {
		return
	}
	g.sci.failOldClaims(g.pilotNow())
	if g.sci.walDirty.Load() {
		g.sci.dropWAL()
	}
	qs, err := g.sci.verifiedRequests()
	if err != nil {
		return
	}
	for _, q := range qs {
		g.finishRequest(q)
	}
}

// pseudonymousAddress is the address a connector user made for account got before "Run on BOINC" asked
// for the person's own (2026-12): "b" and 20 hex digits of a keyed hash of the connector and account, at
// the connector's address domain. New users never get one; it is still derived, never stored, so the
// account page can show such a user's login and "Show my BOINC password" can name it. Changing
// session_secret changes it on the page, not at the connector.
func (g *Gateway) pseudonymousAddress(c *connector, account string) string {
	m := hmac.New(sha256.New, []byte(g.acfg.SessionSecret))
	m.Write([]byte("connector-address|" + c.ID + "|" + account))
	return "b" + hex.EncodeToString(m.Sum(nil)[:10]) + "@" + c.Accounts.AddressDomain
}

// connectorPasswordRe: a password a connector answers (show_password): printable ASCII, as BOINC wants.
var connectorPasswordRe = regexp.MustCompile(`^[\x21-\x7e]{8,128}$`)

// passwordShelf keeps a connector's answered password for a linked user in memory, until the account
// page takes it (once), a new request or a refusal for the same connector replaces it, or passwordShown
// passes. A restart loses it: the person asks again. It also keeps each answer's digest for as long, so
// that a retried answer is told from a different one.
type passwordShelf struct {
	mu      sync.Mutex
	m       map[string]shelvedPassword  // account "|" connector "|" user
	answers map[string]answeredPassword // request id
}

type shelvedPassword struct {
	pw, login string // login: the address the request named (the person typed their own), shown beside it
	until     time.Time
}

type answeredPassword struct {
	sum   [32]byte
	until time.Time
}

func shelfKey(account, connector, user string) string { return account + "|" + connector + "|" + user }

// put shelves request rid's answer pw for account's user of connector, with the login it opens.
func (p *passwordShelf) put(rid, account, connector, user, pw, login string, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m, p.answers = map[string]shelvedPassword{}, map[string]answeredPassword{}
	}
	p.m[shelfKey(account, connector, user)] = shelvedPassword{pw: pw, login: login, until: now.Add(passwordShown)}
	p.answers[rid] = answeredPassword{sum: sha256.Sum256([]byte(pw)), until: now.Add(passwordShown)}
}

// sameAnswer: request rid was answered with pw, within passwordShown (a retry, not a conflict).
func (p *passwordShelf) sameAnswer(rid, pw string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	a, ok := p.answers[rid]
	return ok && now.Before(a.until) && a.sum == sha256.Sum256([]byte(pw))
}

// drop forgets the passwords waiting for account's users of connector.
func (p *passwordShelf) drop(account, connector string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	prefix := account + "|" + connector + "|"
	for k := range p.m {
		if strings.HasPrefix(k, prefix) {
			delete(p.m, k)
		}
	}
}

// expire forgets the passwords and digests whose time is over.
func (p *passwordShelf) expire(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, v := range p.m {
		if !now.Before(v.until) {
			delete(p.m, k)
		}
	}
	for k, v := range p.answers {
		if !now.Before(v.until) {
			delete(p.answers, k)
		}
	}
}

// take returns the password waiting for account's user of connector and its login, and forgets them
// ("" if none).
func (p *passwordShelf) take(account, connector, user string, now time.Time) (pw, login string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	k := shelfKey(account, connector, user)
	v, ok := p.m[k]
	delete(p.m, k)
	if !ok || !now.Before(v.until) {
		return "", ""
	}
	return v.pw, v.login
}
