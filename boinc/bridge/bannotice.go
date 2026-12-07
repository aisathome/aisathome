// Ban notices: when the gateway's operator bans an account with the rule it broke, each of its BOINC
// users with a real address gets one email (the gateway's bannotice.go). The gateway keeps no
// addresses, so the bridge looks each listed user's up in BOINC's user table and posts it; the gateway
// decides (a pseudonymous address gets nothing), sends the mail and settles the notice once. The bridge
// never logs the address.
//
// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"time"
)

// Addresses reads BOINC users' email addresses (the user table's email_addr). The MySQL store has it;
// a store without it leaves ban notices to the gateway's list until their window ends.
type Addresses interface {
	// UserEmail returns user id's address, or "" if there is no such user.
	UserEmail(ctx context.Context, id int64) (string, error)
}

// UserEmail reads one user's address (SELECT on user.email_addr).
func (m *MySQL) UserEmail(ctx context.Context, id int64) (string, error) {
	var email string
	err := m.db.QueryRowContext(ctx, "SELECT email_addr FROM user WHERE id = ?", id).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return email, err
}

// BanNotice is one pending notice (GET .../ban-notices).
type BanNotice struct {
	User     string    `json:"user"`
	BannedAt time.Time `json:"banned_at"`
}

// BanNotices lists the users to tell about their ban (none while the connector's ban_notices is off).
func (g *Gateway) BanNotices(ctx context.Context) ([]BanNotice, error) {
	var out struct {
		Notices []BanNotice `json:"notices"`
	}
	return out.Notices, g.call(ctx, "GET", "/ban-notices", nil, &out)
}

// SendBanNotice posts user's address ("" for none); the gateway mails it once. It returns whether
// the mail went out, and why not.
func (g *Gateway) SendBanNotice(ctx context.Context, user, email string, bannedAt time.Time) (bool, string, error) {
	var out struct {
		Sent   bool   `json:"sent"`
		Reason string `json:"reason"`
	}
	err := g.call(ctx, "POST", "/ban-notices/"+url.PathEscape(user), map[string]any{"email": email, "banned_at": bannedAt}, &out)
	return out.Sent, out.Reason, err
}

// banNoticesPerPass bounds one pass: each post may wait on the gateway's mail server (up to 20 s), and
// binds and reports wait behind the pass. banNoticeRetry: a notice whose lookup or post failed waits this
// long, so the ones behind it get their turn.
const (
	banNoticesPerPass = 2
	banNoticeRetry    = 10 * time.Minute
)

// BanNotices hands the gateway the address of each user it lists, once, at most banNoticesPerPass a
// pass: a notice the gateway settled meanwhile (404) is done. A gateway from before ban notices (404 on
// the list) has none. Addresses go only over https, or plain http to the same machine.
func (b *Bridge) BanNotices(ctx context.Context) error {
	addrs, ok := b.store.(Addresses)
	if !ok {
		return nil
	}
	if !privateChannel(b.cfg.Gateway) {
		b.log.Warn("ban notices: not over plain http to another machine; set gateway to https")
		return nil
	}
	list, err := b.gw.BanNotices(ctx)
	if statusOf(err) == http.StatusNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	now, tried := b.Now(), 0
	for _, n := range list {
		id, err := strconv.ParseInt(n.User, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != n.User {
			continue // not a BOINC user id as BOINC writes it ("005" is not user 5): not this bridge's
		}
		if t, ok := b.banNext[n.User]; ok && now.Before(t) {
			continue
		}
		if tried == banNoticesPerPass {
			break // the rest on the next passes
		}
		tried++
		email, err := addrs.UserEmail(ctx, id)
		if err != nil {
			b.banNext[n.User] = now.Add(banNoticeRetry)
			errs = append(errs, fmt.Errorf("ban notice for user %d: the address: %w", id, err))
			continue
		}
		sent, why, err := b.gw.SendBanNotice(ctx, n.User, email, n.BannedAt)
		switch {
		case statusOf(err) == http.StatusNotFound:
			delete(b.banNext, n.User)
			continue // settled already
		case err != nil:
			b.banNext[n.User] = now.Add(banNoticeRetry)
			errs = append(errs, fmt.Errorf("ban notice for user %d: %w", id, err))
			continue
		}
		delete(b.banNext, n.User)
		b.st.banNotices++
		b.log.Info("ban notice", "boinc_user", id, "sent", sent, "why", why)
	}
	return errors.Join(errs...)
}

// privateChannel: the gateway's URL is https, or plain http to a loopback address (a gateway on the same
// machine, or a test).
func privateChannel(gateway string) bool {
	u, err := url.Parse(gateway)
	if err != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	h := u.Hostname()
	if h == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(h)
	return err == nil && ip.IsLoopback()
}
