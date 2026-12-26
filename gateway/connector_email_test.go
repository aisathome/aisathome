// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"crypto/sha256"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// newMailLinkRig is a link rig whose gateway can mail (email sign-in on). Nothing listens at its SMTP
// port: the codes never arrive, so a test puts its own code on the waiting form (setCode).
func newMailLinkRig(t *testing.T, mod func(*Config)) *pilotRig {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return newLinkRig(t, func(c *Config) {
		c.Accounts.Email = &EmailConfig{SMTPHost: "127.0.0.1", SMTPPort: port, SMTPUser: "u", SMTPPassword: "p",
			From: "AIs@home <noreply@aisathome.org>", Keys: []EmailKey{{ID: "k1", Secret: strings.Repeat("1", 32)}}}
		if mod != nil {
			mod(c)
		}
	})
}

// setCode makes code the code account id's waiting "Run on BOINC" form expects.
func (r *pilotRig) setCode(id, code string) {
	r.t.Helper()
	c := &r.g.email.checks
	c.mu.Lock()
	defer c.mu.Unlock()
	chk := c.m[id+"|boinc"]
	if chk == nil {
		r.t.Fatalf("%s: no form waits for a code", id)
	}
	chk.code = sha256.Sum256([]byte(code))
}

const runNote = "Our BOINC project will have this email. Use the same email as your other BOINC projects so your credit adds up."

// The form starts with the account's verified contact address and says why the address matters. Without
// mail, only an address the gateway knows is the account's is taken.
func TestRunAddressPrefilledAndKnown(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:1", StatusActive)
	page := r.page("gh:1")
	if !strings.Contains(page, `id="run-email-boinc" type="email" name="email" value="" required`) || !strings.Contains(page, runNote) ||
		!strings.Contains(page, `turn on email notices on the <a href="/account?tab=account#contact">Account tab</a> first`) || strings.Contains(page, `value="pseudonymous"`) {
		t.Error("without a known address: the form is not empty, lacks the note, or still offers a made-up address")
	}
	if w := r.form("gh:1", "/account/connectors/boinc/run", url.Values{"email": {"ada@example.org"}}); w.Code != 400 ||
		!strings.Contains(w.Body.String(), "we can only give BOINC an address we know is yours: turn on email notices on the Account tab") {
		t.Errorf("an unknown address without mail: HTTP %d", w.Code)
	}
	if l := r.pending(); len(l) != 0 {
		t.Fatalf("a request for an address nobody checked: %v", l)
	}

	r.addAccount("google:2", StatusActive)
	if err := r.g.accounts.SetContact("google:2", "ada@example.org", ContactGoogle, r.clock()); err != nil {
		t.Fatal(err)
	}
	page = r.page("google:2")
	if !strings.Contains(page, `id="run-email-boinc" type="email" name="email" value="ada@example.org" required`) ||
		!strings.Contains(page, "We can only use an address we know is yours, such as this one.") {
		t.Error("the form does not start with the verified contact address")
	}
	if w := r.form("google:2", "/account/connectors/boinc/run", url.Values{"email": {"ada@example.org"}, "password": {"a long password"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("the known address: HTTP %d %s", w.Code, w.Body)
	}
	if q := r.onlyPending(); q["email"] != "ada@example.org" || q["passwd_hash"] != boincPasswdHash("a long password", "ada@example.org") || q["own_email"] != true {
		t.Errorf("create_link: %v", q)
	}
}

// With mail: the address an email account signs in with goes at once; any other address waits for the
// code mailed to it, and only the right code makes the request.
func TestRunAddressCheckedByCode(t *testing.T) {
	t.Parallel()
	r := newMailLinkRig(t, func(c *Config) { c.Connectors[0].Accounts.TermsURL = "https://boinc.test/terms" })
	// An email account, typing its sign-in address (another spelling of the same Gmail box).
	r.addAccount("em:1", StatusActive)
	norm, _ := normaliseEmail("sam.smith@gmail.com")
	if err := r.g.accounts.EditForTest(func(f *AccountsFile) error { f.find("em:1").EmailMACs = r.g.email.macs(norm)[:1]; return nil }); err != nil {
		t.Fatal(err)
	}
	if page := r.page("em:1"); !strings.Contains(page, "The address you sign in with works at once; for another, we email a code first") {
		t.Error("the note does not say the sign-in address works at once")
	}
	if w := r.form("em:1", "/account/connectors/boinc/run", url.Values{"email": {"SamSmith@gmail.com"}, "terms": {"https://boinc.test/terms"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("the sign-in address: HTTP %d %s", w.Code, w.Body)
	}
	if q := r.onlyPending(); q["email"] != "samsmith@gmail.com" || q["consent"] != true { // in lower case, as BOINC keeps it
		t.Fatalf("create_link: %v", q)
	}

	// Another address: a code first.
	r.addAccount("gh:3", StatusActive)
	r.g.accounts.SetContact("gh:3", "ada@example.org", ContactGitHub, r.clock())
	if page := r.page("gh:3"); !strings.Contains(page, "For another address, we email a code first, to check it is yours.") {
		t.Error("the note does not say another address gets a code")
	}
	run := url.Values{"email": {"other@example.org"}, "name": {"Ada"}, "password": {"a long password"}, "terms": {"https://boinc.test/terms"}}
	if w := r.form("gh:3", "/account/connectors/boinc/run", run); w.Code != http.StatusSeeOther {
		t.Fatalf("another address: HTTP %d %s", w.Code, w.Body)
	}
	if l := r.pending(); len(l) != 1 { // em:1's only
		t.Fatalf("a request before the code: %v", l)
	}
	page := r.page("gh:3")
	if !strings.Contains(page, `<strong data-checking>other@example.org</strong>`) || !strings.Contains(page, "data-address-check") || strings.Contains(page, "data-run-form") {
		t.Fatal("the card does not ask for the code")
	}
	// Nothing listens at the rig's SMTP port: the card says the code could not be sent.
	waitFor(t, func() bool { return strings.Contains(r.page("gh:3"), "data-check-failed") })
	if page := r.page("gh:3"); !strings.Contains(page, "We could not send a code to <strong data-checking>other@example.org</strong>") {
		t.Error("a failed send is not on the card")
	}
	r.setCode("gh:3", "424242")
	if w := r.form("gh:3", "/account/connectors/boinc/run", url.Values{"code": {"000000"}}); w.Code != 400 || !strings.Contains(w.Body.String(), "that code is not right") ||
		!strings.Contains(w.Body.String(), "data-address-check") {
		t.Errorf("a wrong code: HTTP %d, or the code form is gone", w.Code)
	}
	if w := r.form("gh:3", "/account/connectors/boinc/run", url.Values{"code": {" 424242 "}}); w.Code != http.StatusSeeOther {
		t.Fatalf("the right code: HTTP %d %s", w.Code, w.Body)
	}
	var q map[string]any
	for _, p := range r.pending() {
		if p["email"] == "other@example.org" {
			q = p
		}
	}
	if q == nil || q["user_name"] != "Ada" || q["passwd_hash"] != boincPasswdHash("a long password", "other@example.org") || q["consent"] != true {
		t.Fatalf("the request after the code: %v", q)
	}
	if page := r.page("gh:3"); strings.Contains(page, "data-address-check") {
		t.Error("the code form stays after the request")
	}

	// Too many wrong codes, a code that is over, terms that changed, cancel.
	r.addAccount("gh:4", StatusActive)
	r.g.accounts.SetContact("gh:4", "bo@example.org", ContactGitHub, r.clock())
	start := func(addr string) {
		t.Helper()
		v := url.Values{"email": {addr}, "terms": {"https://boinc.test/terms"}}
		if w := r.form("gh:4", "/account/connectors/boinc/run", v); w.Code != http.StatusSeeOther {
			t.Fatalf("start a check for %s: HTTP %d %s", addr, w.Code, w.Body)
		}
	}
	start("bo-1@example.org")
	r.setCode("gh:4", "999999")
	for i := 1; i <= emailCodeTries; i++ {
		w := r.form("gh:4", "/account/connectors/boinc/run", url.Values{"code": {"111111"}})
		if last := i == emailCodeTries; w.Code != 400 || last != strings.Contains(w.Body.String(), "that was the last try") {
			t.Errorf("wrong code %d: HTTP %d", i, w.Code)
		}
	}
	if addr, _ := r.g.email.checks.waiting("gh:4", "boinc", time.Now()); addr != "" {
		t.Error("the form waits on after the last try")
	}
	start("bo-2@example.org")
	r.setCode("gh:4", "222222")
	r.g.email.checks.m["gh:4|boinc"].expires = time.Now().Add(-time.Second)
	if w := r.form("gh:4", "/account/connectors/boinc/run", url.Values{"code": {"222222"}}); w.Code != 400 || !strings.Contains(w.Body.String(), "no code is waiting") {
		t.Errorf("a code that is over: HTTP %d", w.Code)
	}
	start("bo-3@example.org")
	r.setCode("gh:4", "333333")
	r.g.email.checks.m["gh:4|boinc"].terms = "https://boinc.test/old-terms"
	if w := r.form("gh:4", "/account/connectors/boinc/run", url.Values{"code": {"333333"}}); w.Code != 400 || !strings.Contains(w.Body.String(), "terms of use changed") {
		t.Errorf("terms that changed: HTTP %d", w.Code)
	}
	start("bo-4@example.org")
	if w := r.form("gh:4", "/account/connectors/boinc/run", url.Values{"cancel": {"1"}}); w.Code != http.StatusSeeOther {
		t.Errorf("cancel: HTTP %d", w.Code)
	}
	if page := r.page("gh:4"); strings.Contains(page, "data-address-check") || !strings.Contains(page, "data-run-form") {
		t.Error("cancel left the code form")
	}
	// The per-address limit (shared with sign-in): a second code to the same address within the minute.
	start("bo-5@example.org")
	r.g.email.checks.drop("gh:4", "boinc")
	if w := r.form("gh:4", "/account/connectors/boinc/run", url.Values{"email": {"bo-5@example.org"}, "terms": {"https://boinc.test/terms"}}); w.Code != 400 ||
		!strings.Contains(w.Body.String(), "we cannot send a code to that address just now") {
		t.Errorf("a second code within the minute: HTTP %d", w.Code)
	}
	for _, p := range r.pending() {
		if strings.HasPrefix(p["email"].(string), "bo-") {
			t.Errorf("a request without the right code: %v", p)
		}
	}
}

// The connector says the address has a user already ("email_taken"): the card says so and opens the
// claim, which links that user with its address and password. The password goes to the connector as
// BOINC's hash only, and nothing of it stays.
func TestEmailTakenOffersPasswordLink(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:42", StatusActive)
	r.run("gh:42", nil)
	rid := r.onlyPending()["id"].(string)
	r.answer(rid, map[string]any{"ok": false, "reason": reasonEmailTaken,
		"error": "our BOINC project already has an account with this email; if it is yours, link it with its password"})
	if q, _ := r.g.sci.request("boinc", rid); q.Reason != reasonEmailTaken {
		t.Errorf("reason %q", q.Reason)
	}
	page := r.page("gh:42")
	for _, want := range []string{"data-email-taken", `id="claim-boinc" open`, `name="way" value="password"`,
		`id="claim-email-boinc" type="email" name="email" value="gh-42@example.org"`, "our BOINC project already has an account with this email"} {
		if !strings.Contains(page, want) {
			t.Errorf("the card lacks %q", want)
		}
	}
	// An unknown reason is not kept.
	r.advance(time.Second)
	r.run("gh:42", nil)
	rid2 := r.onlyPending()["id"].(string)
	r.answer(rid2, map[string]any{"ok": false, "reason": "something", "error": "no"})
	if q, _ := r.g.sci.request("boinc", rid2); q.Reason != "" || strings.Contains(r.page("gh:42"), "data-email-taken") {
		t.Errorf("an unknown reason kept: %q", q.Reason)
	}

	// The link by password: bad forms, a wrong password (the connector's no), then the right one.
	for _, v := range []url.Values{{"way": {"password"}, "email": {"nope"}, "password": {"pw"}}, {"way": {"password"}, "email": {"gh-42@example.org"}}} {
		if w := r.form("gh:42", "/account/connectors/boinc/claim", v); w.Code != 400 || !strings.Contains(w.Body.String(), `id="claim-boinc" open`) {
			t.Errorf("claim %v: HTTP %d", v, w.Code)
		}
	}
	r.advance(time.Second)
	claim := url.Values{"way": {"password"}, "email": {"GH-42@example.org"}, "password": {"wrong one"}}
	if w := r.form("gh:42", "/account/connectors/boinc/claim", claim); w.Code != http.StatusSeeOther {
		t.Fatalf("claim by password: HTTP %d %s", w.Code, w.Body)
	}
	q := r.onlyPending()
	if q["kind"] != reqClaim || q["email"] != "gh-42@example.org" || q["passwd_hash"] != boincPasswdHash("wrong one", "gh-42@example.org") || q["account_key"] != nil {
		t.Fatalf("claim as the connector sees it: %v", q)
	}
	r.answer(q["id"].(string), map[string]any{"ok": false, "error": "that email and password do not open an account of this BOINC project"})
	if page := r.page("gh:42"); !strings.Contains(page, "checking your BOINC account: that email and password do not open") || !strings.Contains(page, `id="claim-boinc" open`) {
		t.Error("the refusal is not on the card, or the claim is closed")
	}
	r.advance(time.Second)
	claim.Set("password", "the right one")
	r.form("gh:42", "/account/connectors/boinc/claim", claim)
	q = r.onlyPending()
	r.answer(q["id"].(string), map[string]any{"ok": true, "user": "900", "key": weakKey("900")})
	a, _, _ := r.g.accounts.Get("gh:42")
	if len(a.Links) != 1 || a.Links[0].User != "900" || a.Links[0].Via != LinkClaimed || !a.Links[0].OwnEmail || a.Links[0].AttachKey != weakKey("900") {
		t.Fatalf("link: %+v", a.Links)
	}
	if page := r.page("gh:42"); !strings.Contains(page, "(claimed)") || strings.Contains(page, "data-private-address") || strings.Contains(page, "data-run-form") {
		t.Error("the card does not show the claimed link")
	}
	var n int
	r.g.sci.db.QueryRow(`SELECT COUNT(*) FROM connector_requests WHERE email != '' OR passwd_hash != '' OR attach_key != ''`).Scan(&n)
	if n != 0 {
		t.Errorf("%d requests keep an address, password hash or key", n)
	}
}

// A link made before real addresses (a made-up one) is still shown, with its login, a hint that its
// credit stays apart and the steps to change it; "Show my BOINC password" still names the made-up address.
func TestLegacyPrivateAddressHint(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:42", StatusActive)
	r.legacyLink("gh:42", "900", false)
	addr := r.g.pseudonymousAddress(r.g.connector("boinc"), "gh:42")
	page := r.page("gh:42")
	for _, want := range []string{"This BOINC account uses a private address, so credit won't join your other BOINC projects",
		`<code data-login>` + addr + `</code>`, "Show your BOINC password with the button below.", `Sign in at <a href="https://boinc.test/proj/">`,
		"Change the email address in your BOINC account settings.", "update the key below with your new email and the password",
		`<input type="hidden" name="user" value="900"><button class="btn secondary sm">Show my BOINC password</button>`} {
		if !strings.Contains(page, want) {
			t.Errorf("the card lacks %q", want)
		}
	}
	if w := r.form("gh:42", "/account/connectors/boinc/password", url.Values{"user": {"900"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("show password: HTTP %d %s", w.Code, w.Body)
	}
	if q := r.onlyPending(); q["kind"] != reqShowPW || q["email"] != addr || q["own_email"] != nil {
		t.Errorf("show_password for a made-up address: %v", q)
	}
	r.addAccount("gh:43", StatusActive)
	r.legacyLink("gh:43", "901", true)
	page = r.page("gh:43")
	if !strings.Contains(page, "data-private-address") || !strings.Contains(page, "Have the password you chose when you made the account at hand.") ||
		strings.Contains(page, "Show my BOINC password") {
		t.Error("a made-up address with the person's own password: no hint, or a password to show")
	}
}

// Migration 8: a pending request with the person's own address from before the address check fails (no
// unchecked address reaches the connector), one with a made-up address stays; failed requests get a reason.
func TestConnectorRequestsMigration8(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, err := openScienceDBWith(dir, scienceMigrations[:7])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO connector_requests (id, connector, kind, account, state, email, user_name, own_email, created_at, updated_at)
		VALUES ('r-00000000000000aa', 'boinc', 'create_link', 'gh:1', 'pending', 'someone@example.org', 'Ada', 1, '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z');
		INSERT INTO connector_requests (id, connector, kind, account, state, email, user_name, created_at, updated_at)
		VALUES ('r-00000000000000bb', 'boinc', 'create_link', 'gh:2', 'pending', 'b1@nomail.test', 'Bo', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	s.close()
	if s, err = openScienceDB(dir); err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if q, err := s.request("boinc", "r-00000000000000aa"); err != nil || q.State != reqFailed || q.Email != "" || q.UserName != "" ||
		!strings.Contains(q.Error, "please ask again") {
		t.Errorf("an own address from before the check: %+v %v", q, err)
	}
	if q, err := s.request("boinc", "r-00000000000000bb"); err != nil || q.State != reqPending || q.Email != "b1@nomail.test" {
		t.Errorf("a made-up address: %+v %v", q, err)
	}
	if ok, err := s.failRequestWhy("r-00000000000000bb", "taken", reasonEmailTaken, time.Now(), reqPending); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if q, _ := s.request("boinc", "r-00000000000000bb"); q.Reason != reasonEmailTaken || q.UserName != "" {
		t.Errorf("failed: %+v", q)
	}
}
