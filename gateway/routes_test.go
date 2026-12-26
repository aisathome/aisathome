// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/routes"
	"github.com/aisathome/aisathome/protocol"
)

// allRoutes is the route table of a gateway with every optional part on: accounts, GitHub and Google
// sign-in, email sign-in, connectors and projects.
func allRoutes(t *testing.T) []routes.Entry {
	t.Helper()
	r := newPilotRig(t, func(c *Config) {
		c.Accounts.GoogleClientID, c.Accounts.GoogleClientSecret = "gid", "gsecret"
		c.Accounts.Email = &EmailConfig{SMTPHost: "smtp.invalid", SMTPPort: 587, SMTPUser: "u", SMTPPassword: "p",
			From: "Test <noreply@site.test>", Keys: []EmailKey{{ID: "k1", Secret: strings.Repeat("k", 32)}}}
	})
	return r.g.Handler().(*routes.Table).Routes()
}

// TestRoutesDeclarePolicies: a route that changes state never runs unchecked, and one under the account
// pages (reached with the browser's cookies) requires a form from this site.
func TestRoutesDeclarePolicies(t *testing.T) {
	table := allRoutes(t)
	if len(table) < 90 {
		t.Fatalf("only %d routes: is something off in the test gateway?", len(table))
	}
	for _, e := range table {
		method, path, ok := strings.Cut(e.Pattern, " ")
		if !ok {
			t.Errorf("%q has no method", e.Pattern)
			continue
		}
		if method == http.MethodGet || method == http.MethodHead {
			continue
		}
		if e.Policy == routes.Open {
			t.Errorf("%s changes state with policy Open", e.Pattern)
		}
		if (path == "/link" || path == "/account" || strings.HasPrefix(path, "/account/")) && !e.Policy.SameOrigin() {
			t.Errorf("%s is an account-page form with policy %s: it needs PageForm or AccountForm", e.Pattern, e.Policy)
		}
	}
}

// formRefusals is how each form route answers a request its checks refuse, as it did when every
// handler made the checks itself: a form from another site (with a valid session), and for the
// account forms one without a session. Each case's form is otherwise one the handler would act on.
var formRefusals = []struct {
	pattern    string
	form       url.Values
	signedOut  bool // an account form: also refused without a session
	status     int
	location   string // for a redirect
	adminCross string // with an admin's session, a cross-site refusal's body says this
}{
	{pattern: "POST /account/login", form: url.Values{"provider": {"github"}}, status: 303, location: "/account"},
	{pattern: "POST /account/email", form: url.Values{"email": {"a@b.test"}}, status: 303, location: "/account"},
	{pattern: "POST /account/email/verify", form: url.Values{"code": {"123456"}}, status: 303, location: "/account"},
	{pattern: "POST /account/keys", signedOut: true, status: 303, location: "/account"},
	{pattern: "POST /account/keys/revoke", form: url.Values{"prefix": {"sk-x"}}, signedOut: true, status: 303, location: "/account"},
	{pattern: "POST /account/nodes", form: url.Values{"name": {"n"}}, signedOut: true, status: 303, location: "/account"},
	{pattern: "POST /account/nodes/revoke", form: url.Values{"id": {"n1"}}, signedOut: true, status: 303, location: "/account"},
	{pattern: "POST /account/nodes/pref", form: url.Values{"form": {"where"}, "pref": {"any"}}, signedOut: true, status: 303, location: "/account"},
	{pattern: "POST /account/nodes/confirm", form: url.Values{"id": {"n1"}}, signedOut: true, status: 303, location: "/account#nodes"},
	{pattern: "POST /account/username", form: url.Values{"username": {"someone"}}, signedOut: true, status: 303, location: "/account"},
	{pattern: "POST /account/logout", status: 303, location: "/"},
	{pattern: "POST /account/theme", form: url.Values{"theme": {"dark"}, "back": {"/account"}}, status: 403},
	{pattern: "POST /account/contact/connect", signedOut: true, status: 303, location: "/account"},
	{pattern: "POST /account/contact/email", form: url.Values{"email": {"a@b.test"}}, signedOut: true, status: 303, location: "/account?tab=account#contact"},
	{pattern: "POST /account/contact/off", signedOut: true, status: 303, location: "/account?tab=account#contact"},
	{pattern: "POST /account/operator", form: url.Values{"serve": {"chat"}}, signedOut: true, status: 303, location: "/account"},
	{pattern: "POST /account/connectors/{id}/run", signedOut: true, status: 303, location: "/account"},
	{pattern: "POST /account/connectors/{id}/claim", signedOut: true, status: 303, location: "/account"},
	{pattern: "POST /account/connectors/{id}/password", signedOut: true, status: 303, location: "/account"},
	{pattern: "POST /account/notice/dismiss", form: url.Values{"id": {"x"}, "back": {"/account/ops"}}, status: 303, location: "/account/ops"},
	{pattern: "POST /account/ops/clear", form: url.Values{"node": {"n1"}, "at": {"2026-01-01T00:00:00Z"}}, signedOut: true, status: 403,
		adminCross: "That form did not come from this page: nothing was cleared."},
	{pattern: "POST /link", form: url.Values{"code": {"ABCD-EFGH"}, "action": {"approve"}}, signedOut: true, status: 303, location: "/link"},
}

// TestFormRefusals sends each form route a cross-site post, and each account form a post without a
// session, through the whole handler.
func TestFormRefusals(t *testing.T) {
	r := newPilotRig(t, func(c *Config) {
		c.Accounts.Admins = []string{"gh:1"}
		c.Accounts.GoogleClientID, c.Accounts.GoogleClientSecret = "gid", "gsecret"
		c.Accounts.Email = &EmailConfig{SMTPHost: "smtp.invalid", SMTPPort: 587, SMTPUser: "u", SMTPPassword: "p",
			From: "Test <noreply@site.test>", Keys: []EmailKey{{ID: "k1", Secret: strings.Repeat("k", 32)}}}
	})
	r.g.accounts.SignIn("gh:1", time.Now())
	r.g.accounts.SetStatus("gh:1", StatusActive)
	h := r.g.Handler()
	post := func(path string, form url.Values, site, account string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", site)
		if account != "" {
			req.AddCookie(&http.Cookie{Name: r.g.cookieName(sessionCookie),
				Value: signSession(r.g.acfg.SessionSecret, account, time.Now().Add(time.Hour))})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	check := func(what string, w *httptest.ResponseRecorder, status int, location string) {
		t.Helper()
		if w.Code != status {
			t.Errorf("%s: status %d, want %d (%s)", what, w.Code, status, strings.TrimSpace(w.Body.String()))
		}
		if location != "" && w.Header().Get("Location") != "https://site.test"+location {
			t.Errorf("%s: Location %q, want %q", what, w.Header().Get("Location"), "https://site.test"+location)
		}
		if c := w.Header().Get("Set-Cookie"); c != "" {
			t.Errorf("%s: refused, but set a cookie: %s", what, c)
		}
	}
	for _, tc := range formRefusals {
		_, path, _ := strings.Cut(tc.pattern, " ")
		path = strings.ReplaceAll(path, "{id}", "boinc")
		check(tc.pattern+" from another site", post(path, tc.form, "cross-site", "gh:7"), tc.status, tc.location)
		if tc.signedOut {
			check(tc.pattern+" signed out", post(path, tc.form, "same-origin", ""), tc.status, tc.location)
		}
		if tc.adminCross != "" {
			w := post(path, tc.form, "cross-site", "gh:1")
			check(tc.pattern+" from another site, as an admin", w, tc.status, tc.location)
			if !strings.Contains(w.Body.String(), tc.adminCross) {
				t.Errorf("%s from another site, as an admin: the page does not say %q", tc.pattern, tc.adminCross)
			}
		}
	}
}

// TestFormRefusalsCoverTheTable: every route the table guards has its refusal checked above.
func TestFormRefusalsCoverTheTable(t *testing.T) {
	listed := map[string]bool{}
	for _, tc := range formRefusals {
		listed[tc.pattern] = true
	}
	for _, e := range allRoutes(t) {
		if e.Policy.SameOrigin() && !listed[e.Pattern] {
			t.Errorf("%s (%s) is not in formRefusals", e.Pattern, e.Policy)
		}
		if listed[e.Pattern] && !e.Policy.SameOrigin() {
			t.Errorf("%s is in formRefusals but its policy is %s", e.Pattern, e.Policy)
		}
	}
}

// keyFree are the routes with a key policy whose handler takes a request with no credential, and why.
var keyFree = map[string]string{
	"POST " + protocol.LinkPath:     "a node starts a link with nothing; the person approves it on the account page",
	"POST " + protocol.LinkPollPath: "the device code the link gave is the credential; an unknown one reads as expired",
	"POST " + protocol.RegisterPath: "registering needs no credential; the request itself is checked",
}

// TestKeyRoutesRefuseWithoutKey: the table declares the key a route needs but leaves the check to its
// handler, so a request with no key, and one with a wrong key, must be refused by every such route
// except those in keyFree. The project has no public queue here, so its reads are refused too.
func TestKeyRoutesRefuseWithoutKey(t *testing.T) {
	h := newPilotRig(t, nil).g.Handler()
	n := 0
	for _, e := range allRoutes(t) {
		if e.Policy != routes.APIKey && e.Policy != routes.ProjectKey && e.Policy != routes.ConnectorKey && e.Policy != routes.Node {
			if keyFree[e.Pattern] != "" {
				t.Errorf("%s is in keyFree but its policy is %s", e.Pattern, e.Policy)
			}
			continue
		}
		if keyFree[e.Pattern] != "" {
			continue
		}
		n++
		method, path, _ := strings.Cut(e.Pattern, " ")
		path = strings.Replace(path, "/v1/connectors/{id}", "/v1/connectors/boinc", 1)
		path = strings.Replace(path, "/v1/projects/{id}", "/v1/projects/lab", 1)
		for strings.Contains(path, "{") { // any other wildcard: a name that exists nowhere
			open, end := strings.Index(path, "{"), strings.Index(path, "}")
			path = path[:open] + "x1" + path[end+1:]
		}
		for _, key := range []string{"", "Bearer sk-wrong0000000000000000"} {
			req := httptest.NewRequest(method, path, strings.NewReader("{}"))
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = "203.0.113.9:4000" // a public address: no connector's allowed one
			if key != "" {
				req.Header.Set("Authorization", key)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
				t.Errorf("%s (%s) with key %q: status %d, want 401 or 403 (%s)", e.Pattern, e.Policy, key, w.Code,
					strings.TrimSpace(w.Body.String()))
			}
		}
	}
	if n < 45 {
		t.Fatalf("only %d key routes checked: is something off in the test gateway?", n)
	}
	for pattern := range keyFree {
		if !slices.ContainsFunc(allRoutes(t), func(e routes.Entry) bool { return e.Pattern == pattern }) {
			t.Errorf("keyFree names %s, which is not a route", pattern)
		}
	}
}
