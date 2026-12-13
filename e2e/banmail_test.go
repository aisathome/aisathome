// The ban email end to end: the operator bans two accounts linked to BOINC users with a rule; the
// bridge looks each user's address up in BOINC and posts it; the gateway mails the real one, once,
// through its sign-in mail's SMTP server, and nothing to the pseudonymous one.
//
// SPDX-License-Identifier: Apache-2.0
package e2e

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"mime/quotedprintable"
	"net/mail"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/boinc/bridge"
	"github.com/aisathome/aisathome/gateway"
)

// UserEmail is BOINC's user table's email_addr (bridge.Addresses).
func (s *boincSim) UserEmail(_ context.Context, id int64) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for addr, u := range s.emails {
		if u.id == id {
			return addr, nil
		}
	}
	return "", nil
}

func TestBanEmailEndToEnd(t *testing.T) {
	t.Parallel()
	fs := newFakeSMTP(t, false)
	clk := &fakeClock{t: time.Now()}
	a := newAcctRigWith(t, 100, func(c *gateway.AccountsConfig) {
		c.Email = &gateway.EmailConfig{SMTPHost: "127.0.0.1", SMTPPort: fs.port(), SMTPUser: "smtp-user",
			SMTPPassword: "smtp-pass", From: "AIs@home <noreply@aisathome.org>",
			Keys: []gateway.EmailKey{emailKey1}, RootCAs: fs.pool, Now: clk.Now}
	}, func(c *gateway.Config) {
		c.Connectors = []gateway.Connector{{ID: "boinc", KeySHA256: []string{sha(connectorKey)}, MaxPilots: 5, BanNotices: true,
			Accounts: &gateway.ConnectorAccounts{Name: "BOINC", AttachURL: "https://boinc.site.test/proj/",
				AddressDomain: "nomail.site.test", TermsURL: e2eTermsURL}}}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sim := newBoincSim()
	sim.emails["crunch@example.org"] = sim.addUser(501, strings.Repeat("a", 32), "h1")
	sim.emails["u502.k2j3@nomail.site.test"] = sim.addUser(502, strings.Repeat("b", 32), "h2")
	cfg := bridge.Config{Gateway: a.gw.URL, Connector: "boinc", KeyFile: "unused", Batch: 1, ProjectDir: t.TempDir(),
		Model:     bridge.RemoteFile{URL: "https://models.test/m.gguf", NBytes: 1, MD5: strings.Repeat("0", 32)},
		CreditDir: filepath.Join(t.TempDir(), "credit"), WebURL: "http://boinc.test/proj/"}
	var logs bytes.Buffer
	b, err := bridge.New(cfg, connectorKey, sim, sim, sim, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	for id, user := range map[string]string{"gh:7": "501", "gh:8": "502", "gh:9": "503"} {
		if err := a.store.AddAccount(id, now); err != nil {
			t.Fatal(err)
		}
		if err := a.store.Link(id, "boinc", user, now); err != nil {
			t.Fatal(err)
		}
	}
	// gh:9 is only held, never banned: its user gets nothing.
	if err := a.store.HoldHost(gateway.HostHold{Connector: "boinc", Kind: gateway.HoldUser, ID: "503", User: "503",
		Rule: "model-check", Pilot: "p-000000000009", At: now}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"gh:7", "gh:8"} {
		if err := a.store.BanAccount(id, "the terms of use, 4.2: keeping prompts", now); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, "both notices to settle", func() bool {
		if err := b.BanNotices(ctx); err != nil {
			t.Fatal(err)
		}
		a.store.Refresh()
		f := a.store.Snapshot()
		for _, id := range []string{"gh:7", "gh:8"} {
			if acct := f.Find(id); acct.Ban == nil || acct.Ban.Notices[0].State == gateway.BanNoticePending {
				return false
			}
		}
		return true
	})
	m := fs.wait(t, 1)
	msg, err := mail.ReadMessage(strings.NewReader(m.raw))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(quotedprintable.NewReader(msg.Body))
	text := string(body)
	if m.to != "crunch@example.org" || msg.Header.Get("Subject") != "AIs@home: your account is banned" ||
		!strings.Contains(text, "BOINC user 501") || !strings.Contains(text, "this rule: the terms of use, 4.2: keeping prompts.") ||
		!strings.Contains(text, "contact@aisathome.org by "+now.UTC().AddDate(0, 0, 30).Format("2 January 2006")+" (within 30 days)") ||
		!strings.Contains(text, e2eTermsURL) {
		t.Fatalf("mail to %s:\n%s", m.to, text)
	}
	// Once: more passes send nothing more (a post returns after the SMTP server answered), and the
	// pseudonymous address and the held user got none.
	for i := 0; i < 3; i++ {
		if err := b.BanNotices(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := fs.count(); n != 1 {
		t.Fatalf("%d mails, want 1", n)
	}
	f := a.store.Snapshot()
	if s := f.Find("gh:8").Ban.Notices[0].State; s != gateway.BanNoticeNoAddress {
		t.Fatalf("pseudonymous notice %q, want no_address", s)
	}
	if f.Find("gh:9").Ban != nil {
		t.Fatal("a hold made a ban notice")
	}
	if strings.Contains(logs.String(), "@") {
		t.Fatalf("an address in the bridge's log: %s", logs.String())
	}
}
