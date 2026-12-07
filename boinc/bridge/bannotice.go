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
func (g *Gateway) SendBanNotice(ctx context.Context, user, email string) (bool, string, error) {
	var out struct {
		Sent   bool   `json:"sent"`
		Reason string `json:"reason"`
	}
	err := g.call(ctx, "POST", "/ban-notices/"+url.PathEscape(user), map[string]string{"email": email}, &out)
	return out.Sent, out.Reason, err
}

// BanNotices hands the gateway the address of each user it lists, once: a notice the gateway settled
// meanwhile (404) is done. A gateway from before ban notices (404 on the list) has none.
func (b *Bridge) BanNotices(ctx context.Context) error {
	addrs, ok := b.store.(Addresses)
	if !ok {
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
	for _, n := range list {
		id, err := strconv.ParseInt(n.User, 10, 64)
		if err != nil || id <= 0 {
			continue // not a BOINC user id: not this bridge's
		}
		email, err := addrs.UserEmail(ctx, id)
		if err != nil {
			errs = append(errs, fmt.Errorf("ban notice for user %d: the address: %w", id, err))
			continue
		}
		sent, why, err := b.gw.SendBanNotice(ctx, n.User, email)
		switch {
		case statusOf(err) == http.StatusNotFound:
			continue // settled already
		case err != nil:
			errs = append(errs, fmt.Errorf("ban notice for user %d: %w", id, err))
			continue
		}
		b.st.banNotices++
		b.log.Info("ban notice", "boinc_user", id, "sent", sent, "why", why)
	}
	return errors.Join(errs...)
}
