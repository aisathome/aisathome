// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// showUser is the password form of user 900's link, made with gh:42's address.
var showUser = url.Values{"user": {"900"}, "email": {"gh-42@example.org"}}

// "Show my BOINC password", for a user made here without a chosen password: the connector gets the user,
// the address the person types (theirs: the gateway keeps none) and the request that made the user; its
// answer is shown on the page once, with that address as the login, and written nowhere: not in the
// request's record, not on the next load.
func TestShowBOINCPassword(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:42", StatusActive)
	r.run("gh:42", url.Values{"name": {"Ada"}})
	create := r.onlyPending()["id"].(string)
	r.answer(create, map[string]any{"ok": true, "user": "900", "key": weakKey("900")})
	if a, _, _ := r.g.accounts.Get("gh:42"); a.Links[0].CreateRequest != create || a.Links[0].OwnPassword {
		t.Fatalf("link: %+v", a.Links[0])
	}
	if page := r.page("gh:42"); !strings.Contains(page, `name="email" value="gh-42@example.org" required maxlength="254" autocomplete="email"><button class="btn secondary sm">Show my BOINC password</button>`) ||
		!strings.Contains(page, "password reset works for it too") || strings.Contains(page, "data-private-address") {
		t.Fatal("no button with the address for the link, or a private-address hint")
	}
	if w := r.form("gh:42", "/account/connectors/boinc/password", url.Values{"user": {"900"}}); w.Code != 400 || !strings.Contains(w.Body.String(), "type the email address of your BOINC account") {
		t.Errorf("without the address: HTTP %d", w.Code)
	}
	if w := r.form("gh:42", "/account/connectors/boinc/password", nil); w.Code != 400 {
		t.Errorf("without the link's user: HTTP %d", w.Code)
	}
	if w := r.form("gh:42", "/account/connectors/boinc/password", url.Values{"user": {"901"}}); w.Code != 400 {
		t.Errorf("another user: HTTP %d", w.Code)
	}
	if w := r.form("gh:42", "/account/connectors/boinc/password", showUser); w.Code != http.StatusSeeOther {
		t.Fatalf("password form: HTTP %d: %s", w.Code, w.Body)
	}
	q := r.onlyPending()
	addr := testAddress("gh:42")
	if q["kind"] != reqShowPW || q["user"] != "900" || q["email"] != addr || q["create_request"] != create || q["passwd_hash"] != nil {
		t.Fatalf("show_password as the connector sees it: %v", q)
	}
	page := r.page("gh:42")
	if !strings.Contains(page, "looking up your BOINC password") || strings.Contains(page, "Show my BOINC password</button>") {
		t.Error("the page does not say it waits, or offers a second request")
	}
	rid := q["id"].(string)
	for _, body := range []map[string]any{{"ok": true}, {"ok": true, "password": "short"}, {"ok": true, "password": "has a space in it"},
		{"ok": true, "password": "fake-password-1234", "user": "900"}, {"ok": true, "password": "fake-password-1234", "key": weakKey("900")}} {
		if w, _ := r.call("POST", requestsPath+"/"+rid, testConnectorKey, body, ""); w.Code != 400 {
			t.Errorf("answer %v: HTTP %d", body, w.Code)
		}
	}
	const pw = "fake-password-1234"
	if out := r.answer(rid, map[string]any{"ok": true, "password": pw}); out["state"] != reqDone {
		t.Fatalf("answer: %v", out)
	}
	if out := r.answer(rid, map[string]any{"ok": true, "password": pw}); out["state"] != reqDone { // the same answer again
		t.Fatalf("again: %v", out)
	}
	for _, body := range []map[string]any{{"ok": true, "password": "another-password-1"}, {"ok": false, "error": "not available"}} {
		if w, _ := r.call("POST", requestsPath+"/"+rid, testConnectorKey, body, ""); w.Code != http.StatusConflict {
			t.Errorf("a different answer after the first (%v): HTTP %d", body, w.Code)
		}
	}
	stored, err := r.g.sci.request("boinc", rid)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{stored.Email, stored.PasswdHash, stored.AttachKey, stored.UserName, stored.Error, stored.From} {
		if strings.Contains(f, pw) || strings.Contains(f, "@") {
			t.Errorf("the record keeps %q", f)
		}
	}
	// Neither a HEAD of the page nor another page (an error, a new key) uses it up.
	head := httptest.NewRequest("HEAD", "/account", nil)
	head.AddCookie(&http.Cookie{Name: r.g.cookieName(sessionCookie), Value: signSession(r.g.acfg.SessionSecret, "gh:42", time.Now().Add(time.Hour))})
	r.g.Handler().ServeHTTP(httptest.NewRecorder(), head)
	if w := r.form("gh:42", "/account/username", url.Values{"username": {"see https://evil.example"}}); strings.Contains(w.Body.String(), pw) {
		t.Error("a form's answer showed the password")
	}
	if p := r.tab("gh:42", "use") + r.tab("gh:42", "account"); strings.Contains(p, pw) { // nor a tab without the BOINC card
		t.Error("a tab without the card showed the password")
	}
	page = r.page("gh:42")
	for _, want := range []string{`data-password>` + pw + `</code>`, addr, `Sign in at <a href="https://boinc.test/proj/">`,
		"change your password or email in your BOINC account settings"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if page := r.page("gh:42"); strings.Contains(page, pw) || !strings.Contains(page, "Show my BOINC password</button>") {
		t.Error("shown twice, or no button afterwards")
	}
	// A retried answer after the page showed it does not bring it back.
	r.answer(rid, map[string]any{"ok": true, "password": pw})
	if strings.Contains(r.page("gh:42"), pw) {
		t.Error("a retried answer showed it again")
	}
}

// The connector's no (the password was changed at BOINC) is on the card; at most showPasswordPerDay a day.
func TestShowBOINCPasswordRefusedAndLimited(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:42", StatusActive)
	r.run("gh:42", url.Values{"name": {"Ada"}})
	r.answer(r.onlyPending()["id"].(string), map[string]any{"ok": true, "user": "900", "key": weakKey("900")})
	for i := 0; i < showPasswordPerDay; i++ {
		r.advance(time.Minute) // the newest request is the one the card shows: no two at the same time
		if w := r.form("gh:42", "/account/connectors/boinc/password", showUser); w.Code != http.StatusSeeOther {
			t.Fatalf("request %d: HTTP %d", i, w.Code)
		}
		r.answer(r.onlyPending()["id"].(string), map[string]any{"ok": false, "error": "not available: the password was changed on the BOINC site"})
	}
	if !strings.Contains(r.page("gh:42"), "not available: the password was changed on the BOINC site") {
		t.Error("the refusal is not on the card")
	}
	if w := r.form("gh:42", "/account/connectors/boinc/password", showUser); w.Code != 400 || !strings.Contains(w.Body.String(), "3 times today") {
		t.Errorf("request %d: HTTP %d", showPasswordPerDay+1, w.Code)
	}
}

// Only a user made here without a chosen password has one to show: not one with the person's own
// password, or a claimed one.
func TestShowBOINCPasswordOnlyForMadeHere(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:1", StatusActive)
	r.run("gh:1", url.Values{"name": {"Ada"}, "password": {"correct horse"}})
	r.answer(r.onlyPending()["id"].(string), map[string]any{"ok": true, "user": "901", "key": weakKey("901")})
	pid, _ := r.create()
	r.bind(pid, "5")
	r.addAccount("gh:3", StatusActive)
	r.claim("gh:3", "5")
	r.yes(r.onlyPending()["id"].(string))
	for id, user := range map[string]string{"gh:1": "901", "gh:3": "5"} {
		if strings.Contains(r.page(id), "Show my BOINC password") {
			t.Errorf("%s is offered a password", id)
		}
		if w := r.form(id, "/account/connectors/boinc/password", url.Values{"user": {user}}); w.Code != 400 {
			t.Errorf("%s: HTTP %d", id, w.Code)
		}
		if l := r.pending(); len(l) != 0 {
			t.Errorf("%s made a request: %v", id, l)
		}
	}
}

// A password waits passwordShown at most, for its own user, and is taken once.
func TestPasswordShelf(t *testing.T) {
	t.Parallel()
	var p passwordShelf
	now := time.Now()
	p.put("r-1", "gh:1", "boinc", "900", "pw-one-123", "ada@example.org", now)
	if pw(p.take("gh:1", "other", "900", now)) != "" || pw(p.take("gh:1", "boinc", "901", now)) != "" ||
		pw(p.take("gh:1", "boinc", "900", now)) != "pw-one-123" || pw(p.take("gh:1", "boinc", "900", now)) != "" {
		t.Error("not taken once, by its own user")
	}
	p.put("r-1", "gh:1", "boinc", "900", "pw-one-123", "ada@example.org", now)
	if _, login := p.take("gh:1", "boinc", "900", now); login != "ada@example.org" {
		t.Errorf("the login beside it: %q", login)
	}
	if !p.sameAnswer("r-1", "pw-one-123", now) || p.sameAnswer("r-1", "pw-other-1", now) || p.sameAnswer("r-2", "pw-one-123", now) {
		t.Error("the answer's digest is not kept")
	}
	p.put("r-2", "gh:1", "boinc", "900", "pw-two-123", "", now)
	if pw(p.take("gh:1", "boinc", "900", now.Add(passwordShown))) != "" || p.sameAnswer("r-2", "pw-two-123", now.Add(passwordShown)) {
		t.Error("kept past passwordShown")
	}
	p.put("r-3", "gh:1", "boinc", "900", "pw-three-123", "", now)
	p.put("r-4", "gh:2", "boinc", "905", "pw-four-1234", "", now)
	p.drop("gh:1", "boinc")
	if pw(p.take("gh:1", "boinc", "900", now)) != "" || pw(p.take("gh:2", "boinc", "905", now)) != "pw-four-1234" {
		t.Error("drop: not that account's only")
	}
	p.put("r-5", "gh:1", "boinc", "900", "pw-five-1234", "", now)
	p.expire(now.Add(passwordShown))
	if len(p.m) != 0 || len(p.answers) != 0 {
		t.Error("the sweep left an expired password or digest in memory")
	}
}

// An unread password goes when a refusal or a new request for the same connector comes: the card never
// shows an older password beside a newer answer.
func TestShowBOINCPasswordDroppedByNewerRequests(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:42", StatusActive)
	r.run("gh:42", url.Values{"name": {"Ada"}})
	r.answer(r.onlyPending()["id"].(string), map[string]any{"ok": true, "user": "900", "key": weakKey("900")})
	const pw = "fake-password-1234"
	ask := func() string {
		t.Helper()
		r.advance(time.Minute)
		if w := r.form("gh:42", "/account/connectors/boinc/password", showUser); w.Code != http.StatusSeeOther {
			t.Fatalf("password form: HTTP %d: %s", w.Code, w.Body)
		}
		return r.onlyPending()["id"].(string)
	}
	r.answer(ask(), map[string]any{"ok": true, "password": pw}) // answered, unread
	rid := ask()                                                // a new request, not yet answered
	if strings.Contains(r.page("gh:42"), pw) {
		t.Error("a new request left the older password to show")
	}
	r.g.sci.shown.put("r-older", "gh:42", "boinc", "900", pw, "", r.g.pilotNow()) // as if it raced the request
	r.answer(rid, map[string]any{"ok": false, "error": "not available: the password was changed on the BOINC site"})
	if page := r.page("gh:42"); strings.Contains(page, pw) || !strings.Contains(page, "not available") {
		t.Error("a refusal left an older password beside it")
	}
}

// Migration 7 makes the requests table again (the new kind): the rows and their consent stay, the new
// columns start empty, and a show_password request can be stored.
func TestConnectorRequestsMigration7(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, err := openScienceDBWith(dir, scienceMigrations[:6])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO connector_requests (id, connector, kind, account, state, ext_user, consent, created_at, updated_at)
		VALUES ('r-00000000000000aa', 'boinc', 'create_link', 'gh:1', 'done', '900', 1, '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z');
		INSERT INTO connector_requests (id, connector, kind, account, state, email, passwd_hash, created_at, updated_at)
		VALUES ('r-00000000000000bb', 'boinc', 'create_link', 'gh:2', 'pending', 'b1@nomail.test', '0123456789abcdef0123456789abcdef', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	s.close()
	if s, err = openScienceDB(dir); err != nil {
		t.Fatal(err)
	}
	defer s.close()
	q, err := s.request("boinc", "r-00000000000000aa")
	if err != nil || q.User != "900" || !q.Consent || q.OwnPassword || q.CreateRequest != "" || q.State != reqDone {
		t.Fatalf("after the migration: %+v %v", q, err)
	}
	if p, err := s.request("boinc", "r-00000000000000bb"); err != nil || !p.OwnPassword {
		t.Errorf("a pending creation with the person's password: %+v %v", p, err)
	}
	n := &connRequest{Connector: "boinc", Kind: reqShowPW, Account: "gh:1", User: "900", CreateRequest: q.ID}
	if err := s.addRequest(n, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, err := s.request("boinc", n.ID); err != nil || got.CreateRequest != q.ID {
		t.Fatalf("show_password stored: %+v %v", got, err)
	}
}

// pw is a shelf's password, without its login.
func pw(pw, _ string) string { return pw }

// The refresh script of the table of nodes loads only with a plain load of the page that has the table, and
// never with a page that shows a secret once: a new key or node token, or a BOINC password on its card.
func TestAccountLiveNeverWithASecret(t *testing.T) {
	t.Parallel()
	get, post := httptest.NewRequest("GET", "/account", nil), httptest.NewRequest("POST", "/account/nodes", nil)
	base := func() pageData {
		return pageData{SignedIn: true, Account: Account{Status: StatusActive}, Tab: tabContribute, NodeTotal: 1,
			Connectors: []connectorCard{{ID: "boinc", Links: []linkRow{{User: "900", Key: "900_k", CanShowPassword: true}}}}}
	}
	for name, tc := range map[string]struct {
		r      *http.Request
		status int
		mod    func(*pageData)
		want   bool
	}{
		"the Contribute tab with a node":        {get, 200, func(*pageData) {}, true},
		"a waitlisted account's BOINC computer": {get, 200, func(d *pageData) { d.Account.Status, d.Hosts, d.Tab = StatusWaitlisted, []hostRow{{}}, tabUse }, true},
		"a BOINC password on the card":          {get, 200, func(d *pageData) { d.Connectors[0].Links[0].Password = "fake-password-1234" }, false},
		"a new API key":                         {get, 200, func(d *pageData) { d.NewKey = "ak-fake" }, false},
		"a new node token":                      {post, 200, func(d *pageData) { d.NewNode = "nt-fake" }, false},
		"a new node token, as a GET":            {get, 200, func(d *pageData) { d.NewNode = "nt-fake" }, false},
		"a form's answer":                       {post, 200, func(*pageData) {}, false},
		"an error above the page":               {get, 400, func(d *pageData) { d.Error = "no" }, false},
		"the Use tab":                           {get, 200, func(d *pageData) { d.Tab = tabUse }, false},
		"the Account tab":                       {get, 200, func(d *pageData) { d.Tab = tabAccount }, false},
		"no node":                               {get, 200, func(d *pageData) { d.NodeTotal = 0 }, false},
		"a waitlisted account without one":      {get, 200, func(d *pageData) { d.Account.Status = StatusWaitlisted }, false},
		"a closed account":                      {get, 200, func(d *pageData) { d.Account.Status = StatusBanned }, false},
		"signed out":                            {get, 200, func(d *pageData) { d.SignedIn = false }, false},
	} {
		d := base()
		tc.mod(&d)
		if got := accountLive(tc.r, tc.status, &d); got != tc.want {
			t.Errorf("%s: the script loads: %v, want %v", name, got, tc.want)
		}
	}
}
