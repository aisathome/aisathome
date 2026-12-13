// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const banNoticesPath = "/v1/connectors/boinc/ban-notices"

// banMail is one mail the fake outbox took.
type banMail struct {
	to  string
	msg string
}

// banRig is a pilot rig whose boinc connector has ban notices on, with a fake outbox and the log kept.
type banRig struct {
	*pilotRig
	log  *syncBuf
	mu   sync.Mutex
	sent []banMail
	fail error // the outbox's answer
	api  *banNoticeAPI
	mux  *http.ServeMux // the API with the fake outbox
}

// call runs one connector call against the API with the fake outbox.
func (r *banRig) call(method, path, key string, body any) (int, map[string]any) {
	r.t.Helper()
	var rd io.Reader = http.NoBody
	if body != nil {
		rd = bytes.NewReader(statusJSON(body))
	}
	req := httptest.NewRequest(method, path, rd)
	req.RemoteAddr = "198.51.100.7:4000"
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.mux.ServeHTTP(w, req)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func newBanRig(t *testing.T, on bool) *banRig {
	t.Helper()
	dir := t.TempDir()
	r := &banRig{pilotRig: &pilotRig{t: t, now: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}, log: &syncBuf{}}
	cs := testConnectors()
	cs[0].Accounts = &ConnectorAccounts{Name: "BOINC", AttachURL: "https://boinc.test/proj/", AddressDomain: "nomail.test",
		TermsURL: "https://boinc.test/proj/info.php#terms-of-use"}
	cs[0].BanNotices = on
	cfg := Config{StateDir: filepath.Join(dir, "state"),
		Accounts: &AccountsConfig{File: filepath.Join(dir, "accounts.json"), PublicURL: "https://site.test",
			SessionSecret: strings.Repeat("s", 32), GitHubClientID: "id", GitHubClientSecret: "secret",
			// The sign-in mail ban notices need; its server is never dialled (the API's outbox is a fake).
			Email: &EmailConfig{SMTPHost: "smtp.invalid", SMTPPort: 587, SMTPUser: "u", SMTPPassword: "p",
				From: "AIs@home <noreply@aisathome.org>", Keys: []EmailKey{{ID: "k1", Secret: strings.Repeat("k", 32)}}}},
		Connectors: cs, PilotsNow: r.clock, TasksNow: r.clock}
	g, err := New(cfg, slog.New(slog.NewTextHandler(r.log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	r.g = g
	from, err := parseFrom("AIs@home <noreply@aisathome.org>")
	if err != nil {
		t.Fatal(err)
	}
	r.api = &banNoticeAPI{g: g, out: &banOutbox{from: from, send: func(_ context.Context, to string, msg []byte) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.fail != nil {
			return r.fail
		}
		r.sent = append(r.sent, banMail{to, string(msg)})
		return nil
	}}}
	r.mux = http.NewServeMux()
	r.mux.HandleFunc("GET /v1/connectors/{id}/ban-notices", r.api.list)
	r.mux.HandleFunc("POST /v1/connectors/{id}/ban-notices/{user}", r.api.post)
	return r
}

func (r *banRig) mails() []banMail {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]banMail(nil), r.sent...)
}

// linked adds active account id linked to boinc users.
func (r *banRig) linked(id string, users ...string) {
	r.t.Helper()
	if err := r.g.accounts.AddAccount(id, r.clock()); err != nil {
		r.t.Fatal(err)
	}
	for _, u := range users {
		if err := r.g.accounts.Link(id, "boinc", u, r.clock()); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *banRig) pendingUsers() []string {
	r.t.Helper()
	code, out := r.call("GET", banNoticesPath, testConnectorKey, nil)
	if code != 200 {
		r.t.Fatalf("list: HTTP %d %v", code, out)
	}
	var users []string
	for _, n := range out["notices"].([]any) {
		users = append(users, n.(map[string]any)["user"].(string))
	}
	return users
}

func (r *banRig) post(user, email string) (int, map[string]any) {
	r.t.Helper()
	at := r.clock().Format(time.RFC3339Nano) // no pending notice: any time
	if _, out := r.call("GET", banNoticesPath, testConnectorKey, nil); out != nil {
		for _, n := range out["notices"].([]any) {
			if n := n.(map[string]any); n["user"] == user {
				at = n["banned_at"].(string)
			}
		}
	}
	return r.call("POST", banNoticesPath+"/"+user, testConnectorKey, map[string]any{"email": email, "banned_at": at})
}

func TestBanNoticeOnlyForABanWithARule(t *testing.T) {
	t.Parallel()
	r := newBanRig(t, true)
	r.linked("gh:1", "5")
	r.linked("gh:2", "6")
	// Automatic holds of the user and its host: no ban, no notice.
	for _, h := range []HostHold{{Connector: "boinc", Kind: HoldUser, ID: "5", User: "5", Rule: "model-check", Pilot: "p-000000000001", At: r.clock()},
		{Connector: "boinc", Kind: HoldHost, ID: "11", User: "5", Rule: "secret", Pilot: "p-000000000001", At: r.clock()}} {
		if err := r.g.accounts.HoldHost(h); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.g.accounts.HoldNode(NodeHold{Node: "p-000000000001", Rule: "secret", At: r.clock()}); err != nil {
		t.Fatal(err)
	}
	// Waitlisting, and a ban without a rule: none either.
	if err := r.g.accounts.SetStatus("gh:1", StatusWaitlisted); err != nil {
		t.Fatal(err)
	}
	if err := r.g.accounts.SetStatus("gh:2", StatusBanned); err != nil {
		t.Fatal(err)
	}
	if got := r.pendingUsers(); len(got) != 0 {
		t.Fatalf("notices without a ruled ban: %v", got)
	}
	if code, _ := r.post("5", "crunch@example.org"); code != 404 {
		t.Fatalf("a notice nobody banned: HTTP %d", code)
	}
	// A rule given after a ban without one: still one notice.
	if err := r.g.accounts.BanAccount("gh:2", "the terms of use, 4.2: keeping prompts", r.clock()); err != nil {
		t.Fatal(err)
	}
	if got := r.pendingUsers(); len(got) != 1 || got[0] != "6" {
		t.Fatalf("pending: %v, want [6]", got)
	}
	if len(r.mails()) != 0 {
		t.Fatal("mail before the connector posted an address")
	}
	if err := r.g.accounts.BanAccount("gh:1", "", r.clock()); !errors.Is(err, ErrBanNeedsRule) {
		t.Fatalf("a linked account banned without a rule: %v", err)
	}
	if err := r.g.accounts.BanAccount("gh:1", "x", r.clock()); err == nil {
		t.Fatal("a one-letter rule was taken")
	}
	if err := r.g.accounts.BanAccount("gh:1", "two\nlines", r.clock()); err == nil {
		t.Fatal("a rule over two lines was taken")
	}
}

func TestBanNoticeOnce(t *testing.T) {
	t.Parallel()
	r := newBanRig(t, true)
	r.linked("gh:1", "5")
	if err := r.g.accounts.BanAccount("gh:1", "the terms of use, 4.2: keeping prompts", r.clock()); err != nil {
		t.Fatal(err)
	}
	if err := r.g.accounts.BanAccount("gh:1", "the terms of use, 4.4", r.clock()); !errors.Is(err, ErrAlreadyBanned) {
		t.Fatalf("a second ban: %v, want ErrAlreadyBanned", err)
	}
	if code, out := r.post("5", "crunch@example.org"); code != 200 || out["sent"] != true {
		t.Fatalf("first post: %d %v", code, out)
	}
	if code, _ := r.post("5", "crunch@example.org"); code != 404 {
		t.Fatalf("second post: HTTP %d, want 404", code)
	}
	if got := r.pendingUsers(); len(got) != 0 {
		t.Fatalf("pending after the mail: %v", got)
	}
	if m := r.mails(); len(m) != 1 || m[0].to != "crunch@example.org" {
		t.Fatalf("mails: %+v", m)
	}
	a, _, _ := r.g.accounts.Get("gh:1")
	if a.Ban == nil || a.Ban.Notices[0].State != BanNoticeSent || a.Ban.Notices[0].At == nil /* sending, then sent */ {
		t.Fatalf("ban record: %+v", a.Ban)
	}
	if strings.Contains(r.log.String(), "crunch@example.org") || !strings.Contains(r.log.String(), "ban notice sent") {
		t.Fatalf("log: %s", r.log)
	}

	// Let in again, then banned again: a new ban, a new email.
	if err := r.g.accounts.SetStatus("gh:1", StatusActive); err != nil {
		t.Fatal(err)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); a.Ban != nil {
		t.Fatalf("an account let in keeps its ban: %+v", a.Ban)
	}
	r.advance(time.Hour)
	if err := r.g.accounts.BanAccount("gh:1", "the terms of use, 4.4", r.clock()); err != nil {
		t.Fatal(err)
	}
	if code, out := r.post("5", "crunch@example.org"); code != 200 || out["sent"] != true || len(r.mails()) != 2 {
		t.Fatalf("after a new ban: %d %v, %d mails", code, out, len(r.mails()))
	}
}

func TestBanNoticeFailedSendIsNotRetried(t *testing.T) {
	t.Parallel()
	r := newBanRig(t, true)
	r.linked("gh:1", "5")
	if err := r.g.accounts.BanAccount("gh:1", "the terms of use, 5", r.clock()); err != nil {
		t.Fatal(err)
	}
	r.fail = errors.New("554 rejected <crunch@example.org>")
	if code, out := r.post("5", "crunch@example.org"); code != 200 || out["sent"] != false || out["reason"] != "failed" {
		t.Fatalf("failed send: %d %v", code, out)
	}
	r.fail = nil
	if code, _ := r.post("5", "crunch@example.org"); code != 404 {
		t.Fatalf("retry after a failure: HTTP %d, want 404", code)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); a.Ban.Notices[0].State != BanNoticeFailed {
		t.Fatalf("state %q, want failed", a.Ban.Notices[0].State)
	}
	if strings.Contains(r.log.String(), "crunch@example.org") {
		t.Fatalf("the address in the log: %s", r.log)
	}
}

func TestBanNoticeNoMailWithoutARealAddress(t *testing.T) {
	t.Parallel()
	r := newBanRig(t, true)
	r.linked("gh:1", "5", "6", "7", "8")
	if err := r.g.accounts.BanAccount("gh:1", "the terms of use, 4.2", r.clock()); err != nil {
		t.Fatal(err)
	}
	for user, c := range map[string]struct{ email, why string }{
		"5": {"u5.k3j2h@nomail.test", "pseudonymous"},
		"6": {"u6@Mail.NoMail.Test", "pseudonymous"},
		"7": {"", "none"},
		"8": {"a@b.test\r\nBcc: x@y.test", "invalid"},
	} {
		if code, out := r.post(user, c.email); code != 200 || out["sent"] != false || out["reason"] != c.why {
			t.Fatalf("user %s (%q): %d %v, want reason %s", user, c.email, code, out, c.why)
		}
	}
	if len(r.mails()) != 0 {
		t.Fatalf("mail to a pseudonymous or missing address: %+v", r.mails())
	}
	a, _, _ := r.g.accounts.Get("gh:1")
	for _, n := range a.Ban.Notices {
		if n.State != BanNoticeNoAddress {
			t.Fatalf("notice %+v, want no_address", n)
		}
	}
	if strings.Contains(r.log.String(), "nomail.test") {
		t.Fatalf("an address in the log: %s", r.log)
	}
}

func TestBanNoticesNeedTheSignInMail(t *testing.T) {
	t.Parallel()
	cs := testConnectors()
	cs[0].Accounts = &ConnectorAccounts{Name: "BOINC", AttachURL: "https://boinc.test/proj/", AddressDomain: "nomail.test"}
	cs[0].BanNotices = true
	dir := t.TempDir()
	_, err := New(Config{Accounts: &AccountsConfig{File: filepath.Join(dir, "accounts.json"), PublicURL: "https://site.test",
		SessionSecret: strings.Repeat("s", 32), GitHubClientID: "id", GitHubClientSecret: "secret"}, Connectors: cs},
		slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "accounts.email") {
		t.Fatalf("ban_notices without accounts.email: %v", err)
	}
	cs[0].Accounts = nil
	if _, err := newConnectorTable(cs, nil); err == nil {
		t.Fatal("ban_notices without accounts was taken")
	}
}

func TestBanNoticeOffOrOld(t *testing.T) {
	t.Parallel()
	r := newBanRig(t, false)
	r.linked("gh:1", "5")
	if err := r.g.accounts.BanAccount("gh:1", "the terms of use, 4.2", r.clock()); err != nil {
		t.Fatal(err)
	}
	if got := r.pendingUsers(); len(got) != 0 {
		t.Fatalf("notices listed while off: %v", got)
	}
	if code, _ := r.post("5", "crunch@example.org"); code != 404 || len(r.mails()) != 0 {
		t.Fatalf("a post while off: HTTP %d, %d mails", code, len(r.mails()))
	}

	r2 := newBanRig(t, true)
	r2.linked("gh:1", "5")
	if err := r2.g.accounts.BanAccount("gh:1", "the terms of use, 4.2", r2.clock()); err != nil {
		t.Fatal(err)
	}
	r2.advance(banNoticeWindow)
	if got := r2.pendingUsers(); len(got) != 0 {
		t.Fatalf("an old ban's notice listed: %v", got)
	}
	if code, _ := r2.post("5", "crunch@example.org"); code != 404 {
		t.Fatalf("an old ban's notice sent: HTTP %d", code)
	}
	if code, _ := r2.call("GET", banNoticesPath, otherConnectorKey, nil); code != 401 {
		t.Fatalf("another connector's key: HTTP %d", code)
	}
}

func TestBanNoticeText(t *testing.T) {
	t.Parallel()
	r := newBanRig(t, true)
	r.linked("gh:1", "5")
	if err := r.g.accounts.BanAccount("gh:1", "the terms of use, 4.2: keeping prompts", r.clock()); err != nil {
		t.Fatal(err)
	}
	if code, out := r.post("5", "crunch@example.org"); code != 200 || out["sent"] != true {
		t.Fatalf("post: %d %v", code, out)
	}
	m, err := mail.ReadMessage(strings.NewReader(r.mails()[0].msg))
	if err != nil {
		t.Fatal(err)
	}
	if m.Header.Get("To") != "<crunch@example.org>" || m.Header.Get("Subject") != "AIs@home: your account is banned" ||
		m.Header.Get("Auto-Submitted") != "auto-generated" || !strings.HasPrefix(m.Header.Get("Content-Type"), "text/plain") {
		t.Fatalf("headers: %v", m.Header)
	}
	want := "Your AIs@home account (BOINC user 5) was banned on 7 December 2026 for breaking this rule: the terms of " +
		"use, 4.2: keeping prompts. A person decided it. To appeal, write to contact@aisathome.org by 6 January 2027 " +
		"(within 30 days) with your BOINC user id, the computer or task concerned, and why you think the ban is wrong.\n" +
		"\nTerms of use: https://boinc.test/proj/info.php#terms-of-use\n"
	if got := banMailText("BOINC", "5", AccountBan{At: r.clock(), Rule: "the terms of use, 4.2: keeping prompts."},
		"https://boinc.test/proj/info.php#terms-of-use"); got != want {
		t.Fatalf("text:\n%s\nwant:\n%s", got, want)
	}
	var body bytes.Buffer
	body.ReadFrom(m.Body)
	plain := strings.ReplaceAll(strings.ReplaceAll(body.String(), "=\r\n", ""), "\r\n", "\n")
	if plain != want {
		t.Fatalf("body:\n%q\nwant:\n%q", plain, want)
	}
}

func TestBanNoticeStaleOrUnlinked(t *testing.T) {
	t.Parallel()
	r := newBanRig(t, true)
	r.linked("gh:1", "5")
	r.linked("gh:2", "6")
	for _, id := range []string{"gh:1", "gh:2"} {
		if err := r.g.accounts.BanAccount(id, "the terms of use, 4.2", r.clock()); err != nil {
			t.Fatal(err)
		}
	}
	first := r.clock()
	// gh:1 is let in and banned again between the connector's list and its post: the old post is stale.
	if err := r.g.accounts.SetStatus("gh:1", StatusActive); err != nil {
		t.Fatal(err)
	}
	r.advance(time.Minute)
	if err := r.g.accounts.BanAccount("gh:1", "the terms of use, 4.4", r.clock()); err != nil {
		t.Fatal(err)
	}
	if code, _ := r.call("POST", banNoticesPath+"/5", testConnectorKey, map[string]any{"email": "", "banned_at": first}); code != 404 {
		t.Fatalf("a post for the earlier ban: HTTP %d, want 404", code)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); a.Ban.Notices[0].State != BanNoticePending {
		t.Fatalf("the later ban's notice settled by a stale post: %+v", a.Ban.Notices[0])
	}
	// The operator unlinks gh:2's user (a mistaken link): its notice is gone.
	if err := r.g.accounts.Unlink("gh:2", "boinc", "6"); err != nil {
		t.Fatal(err)
	}
	if got := r.pendingUsers(); len(got) != 1 || got[0] != "5" {
		t.Fatalf("pending: %v, want [5]", got)
	}
	if code, _ := r.call("POST", banNoticesPath+"/6", testConnectorKey, map[string]any{"email": "x@example.org", "banned_at": first}); code != 404 {
		t.Fatalf("an unlinked user's notice: HTTP %d, want 404", code)
	}
	// A post without the address (or the ban's time) settles nothing.
	if code, _ := r.call("POST", banNoticesPath+"/5", testConnectorKey, map[string]any{"banned_at": r.clock()}); code != 400 {
		t.Fatalf("a post without email: HTTP %d, want 400", code)
	}
	if code, _ := r.call("POST", banNoticesPath+"/5", testConnectorKey, map[string]any{"email": "x@example.org"}); code != 400 {
		t.Fatalf("a post without banned_at: HTTP %d, want 400", code)
	}
	if len(r.mails()) != 0 {
		t.Fatalf("mails: %+v", r.mails())
	}
}
