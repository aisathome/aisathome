// "Run on BOINC" with the person's real address, end to end through the real bridge and the BOINC
// stand-in: the form starts with the verified contact address; another address is confirmed with a code
// mailed to it (the fake SMTP server); an address that has a BOINC account already is linked with its
// password; a chosen password and a derived one both open the account; a link made before real addresses
// keeps its made-up login, with the hint that its credit stays apart, and its password can still be shown.
//
// SPDX-License-Identifier: Apache-2.0
package e2e

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/boinc/bridge"
	"github.com/aisathome/aisathome/gateway"
)

var boincCodeRe = regexp.MustCompile(`^site\.test code for your BOINC address: (\d{6})$`)

func md5hex(s string) string { return fmt.Sprintf("%x", md5.Sum([]byte(s))) }

func TestBridgeRealEmailEndToEnd(t *testing.T) {
	t.Parallel()
	fs, clk := newFakeSMTP(t, false), &fakeClock{t: time.Now()}
	a := newAcctRigNodes(t, 100, func(c *gateway.AccountsConfig) {
		c.Email = &gateway.EmailConfig{SMTPHost: "127.0.0.1", SMTPPort: fs.port(), SMTPUser: "smtp-user", SMTPPassword: "smtp-pass",
			From: "AIs@home <noreply@aisathome.org>", Keys: []gateway.EmailKey{emailKey1}, RootCAs: fs.pool, Now: clk.Now}
	}, func(c *gateway.Config) {
		c.Connectors = []gateway.Connector{{ID: "boinc", KeySHA256: []string{sha(connectorKey)}, MaxPilots: 5,
			Accounts: &gateway.ConnectorAccounts{Name: "BOINC", AttachURL: "https://boinc.site.test/proj/",
				AttachCommand: "boinccmd --project_attach {url} {key}", AddressDomain: "nomail.site.test", TermsURL: e2eTermsURL}}}
	})
	ctx := context.Background()
	sim := newBoincSim()
	cfg := bridge.Config{Gateway: a.gw.URL, Connector: "boinc", KeyFile: "unused", Batch: 1, ProjectDir: t.TempDir(),
		Model:     bridge.RemoteFile{URL: "https://models.test/m.gguf", NBytes: 1, MD5: strings.Repeat("0", 32)},
		CreditDir: t.TempDir(), WebURL: "http://boinc.test/proj/"}
	b, err := bridge.New(cfg, connectorKey, sim, sim, sim, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	const secret = "e2e password secret, 32 characters or more"
	if err := b.UsePasswordSecret(secret); err != nil {
		t.Fatal(err)
	}
	requests := func() {
		t.Helper()
		if err := b.Requests(ctx); err != nil {
			t.Fatal(err)
		}
	}
	page := func(s string) string { _, p := a.get(t, "/account", s); return p }
	shown := regexp.MustCompile(`data-password>([^<]+)</code>\s*Your login: <code>([^<]+)</code>`)

	// The verified contact address, no password: the bridge makes the user at that address with a password
	// it derives, which "Show my BOINC password" shows once, for the address the person types.
	ada, _ := a.signIn(t, 20)
	a.verifiedContact(t, "gh:20", ada, "ada@example.org")
	if p := page(ada); !strings.Contains(p, "Our BOINC project will have this email. Use the same email as your other BOINC projects so your credit adds up.") ||
		strings.Contains(p, "made-up address") {
		t.Error("the form lacks the note on the address, or still offers a made-up one")
	}
	a.post(t, "/account/connectors/boinc/run", ada, url.Values{"email": {"ada@example.org"}, "name": {"Ada"}, "terms": {e2eTermsURL}}.Encode())
	requests()
	sim.mu.Lock()
	u := sim.emails["ada@example.org"]
	sim.mu.Unlock()
	if u == nil || fs.count() != 0 {
		t.Fatalf("Run on BOINC with the contact address: user %+v, %d mails (want none)", u, fs.count())
	}
	if p := page(ada); !strings.Contains(p, fmt.Sprintf("BOINC user <strong>%d</strong>", u.id)) || !strings.Contains(p, "data-own-email") ||
		!strings.Contains(p, "password reset works for it too") || strings.Contains(p, "data-private-address") {
		t.Error("the card does not show the new user with its own address")
	}
	a.post(t, "/account/connectors/boinc/password", ada, url.Values{"user": {fmt.Sprint(u.id)}, "email": {"ada@example.org"}}.Encode())
	requests()
	m := shown.FindStringSubmatch(page(ada))
	if m == nil || m[2] != "ada@example.org" || u.hash != md5hex(m[1]+"ada@example.org") {
		t.Fatalf("Show my BOINC password: %q does not open user %d", m, u.id)
	}

	// Another address: a code goes to it, and only the right code makes the account (with the password the
	// person chose).
	bo, _ := a.signIn(t, 21)
	a.verifiedContact(t, "gh:21", bo, "bo@example.org")
	a.post(t, "/account/connectors/boinc/run", bo, url.Values{"email": {"bo.boinc@example.org"}, "name": {"Bo"}, "password": {"bo's own password"},
		"terms": {e2eTermsURL}}.Encode())
	mail := fs.wait(t, 1)
	code := boincCodeRe.FindStringSubmatch(mail.subject)
	if mail.to != "bo.boinc@example.org" || code == nil || !strings.Contains(mail.text, "asked to give this address to our BOINC project") ||
		strings.Contains(mail.text, "/account/email#") {
		t.Fatalf("the code mail: to %q, subject %q:\n%s", mail.to, mail.subject, mail.text)
	}
	requests()
	sim.mu.Lock()
	early := sim.emails["bo.boinc@example.org"]
	sim.mu.Unlock()
	if early != nil || !strings.Contains(page(bo), `We sent a code to <strong data-checking>bo.boinc@example.org</strong>`) {
		t.Fatal("an account before the code, or no code form")
	}
	wrong := "000000"
	if code[1] == wrong {
		wrong = "111111"
	}
	if resp, body := a.post(t, "/account/connectors/boinc/run", bo, url.Values{"code": {wrong}}.Encode()); resp.StatusCode != 400 ||
		!strings.Contains(body, "that code is not right") {
		t.Errorf("a wrong code: HTTP %d", resp.StatusCode)
	}
	if resp, _ := a.post(t, "/account/connectors/boinc/run", bo, url.Values{"code": {code[1]}}.Encode()); resp.StatusCode != 303 {
		t.Fatalf("the right code: HTTP %d", resp.StatusCode)
	}
	requests()
	sim.mu.Lock()
	u = sim.emails["bo.boinc@example.org"]
	sim.mu.Unlock()
	if u == nil || u.hash != md5hex("bo's own password"+"bo.boinc@example.org") || !u.consent {
		t.Fatalf("after the code: user %+v, want one with the chosen password and the consent", u)
	}
	if p := page(bo); !strings.Contains(p, "data-own-email") || strings.Contains(p, "Show my BOINC password") {
		t.Error("a user with the person's own password: not shown, or offered a password to show")
	}

	// An address that has a BOINC account already: the card offers to link it with its password; a wrong
	// password is refused, the right one links that user.
	carolAuth, _ := sim.CreateAccount(ctx, "carol@example.org", md5hex("carol's password"+"carol@example.org"), "Carol", true)
	carol, _ := sim.AccountInfo(ctx, carolAuth)
	cs, _ := a.signIn(t, 22)
	a.verifiedContact(t, "gh:22", cs, "carol@example.org")
	a.post(t, "/account/connectors/boinc/run", cs, url.Values{"email": {"carol@example.org"}, "terms": {e2eTermsURL}}.Encode())
	requests()
	if p := page(cs); !strings.Contains(p, "data-email-taken") || !strings.Contains(p, `id="claim-boinc" open`) ||
		!strings.Contains(p, `id="claim-email-boinc" type="email" name="email" value="carol@example.org"`) {
		t.Fatal("the card does not offer to link the account the address has")
	}
	claim := url.Values{"way": {"password"}, "email": {"carol@example.org"}, "password": {"not carol's password"}}
	a.post(t, "/account/connectors/boinc/claim", cs, claim.Encode())
	requests()
	if p := page(cs); !strings.Contains(p, "that email and password do not open an account of this BOINC project") || strings.Contains(p, "Linked to BOINC user") {
		t.Fatal("a wrong password: no refusal, or a link")
	}
	claim.Set("password", "carol's password")
	a.post(t, "/account/connectors/boinc/claim", cs, claim.Encode())
	requests()
	if p := page(cs); !strings.Contains(p, fmt.Sprintf("BOINC user <strong>%d</strong> (claimed)", carol.ID)) ||
		!strings.Contains(p, "boinccmd --project_attach https://boinc.site.test/proj/ "+carol.WeakAuth) {
		t.Fatal("the right password did not link the account")
	}

	// A link made before real addresses: its made-up login, the hint and the steps, and its derived
	// password still shown (derived from the request that made it, as the bridge always has).
	dn, _ := a.signIn(t, 23)
	mac := hmac.New(sha256.New, []byte(strings.Repeat("s", 32))) // the rig's session secret
	mac.Write([]byte("connector-address|boinc|gh:23"))
	pseudo := "b" + hex.EncodeToString(mac.Sum(nil)[:10]) + "@nomail.site.test"
	const rid = "r-00000000000000d1"
	mac = hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("aisathome-bridge password\x00" + rid))
	derived := hex.EncodeToString(mac.Sum(nil))[:32]
	oldAuth, _ := sim.CreateAccount(ctx, pseudo, md5hex(derived+pseudo), "aisathome-old", true)
	old, _ := sim.AccountInfo(ctx, oldAuth)
	if err := a.store.EditForTest(func(f *gateway.AccountsFile) error {
		acct := f.Find("gh:23")
		acct.Links = append(acct.Links, gateway.AccountLink{Connector: "boinc", User: fmt.Sprint(old.ID), Linked: time.Now(), AttachKey: old.WeakAuth,
			Via: gateway.LinkCreated, CreateRequest: rid})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the old link on the page", func() bool { return strings.Contains(page(dn), "data-private-address") })
	p := page(dn)
	for _, want := range []string{"This BOINC account uses a private address, so credit won't join your other BOINC projects",
		"<code data-login>" + pseudo + "</code>", "Show your BOINC password with the button below.", "Change the email address in your BOINC account settings."} {
		if !strings.Contains(p, want) {
			t.Errorf("the old link's card lacks %q", want)
		}
	}
	a.post(t, "/account/connectors/boinc/password", dn, url.Values{"user": {fmt.Sprint(old.ID)}}.Encode())
	requests()
	if m := shown.FindStringSubmatch(page(dn)); m == nil || m[1] != derived || m[2] != pseudo {
		t.Errorf("the old link's password: %q, want %s for %s", m, derived, pseudo)
	}
	if fs.count() != 1 {
		t.Errorf("%d mails, want only the one code", fs.count())
	}
}
