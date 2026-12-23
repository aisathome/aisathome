// SPDX-License-Identifier: Apache-2.0
package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestGuard: PageForm and AccountForm handlers run only for a same-site form, AccountForm only with
// a session, whose account they and the refusal get; the form check runs before either.
func TestGuard(t *testing.T) {
	for _, tc := range []struct {
		name      string
		p         Policy
		sameSite  bool
		signedIn  bool
		badForm   bool
		ran       bool
		refused   bool
		crossSite bool   // the refusal's argument
		account   string // what the handler, or the refusal, read with Account
	}{
		{name: "account form, same site", p: AccountForm, sameSite: true, signedIn: true, ran: true, account: "a1"},
		{name: "account form, other site", p: AccountForm, signedIn: true, refused: true, crossSite: true, account: "a1"},
		{name: "account form, signed out", p: AccountForm, sameSite: true, refused: true},
		{name: "account form, signed out, other site", p: AccountForm, refused: true},
		{name: "page form, same site", p: PageForm, sameSite: true, ran: true},
		{name: "page form, signed in: no account passed", p: PageForm, sameSite: true, signedIn: true, ran: true},
		{name: "page form, other site", p: PageForm, refused: true, crossSite: true},
		{name: "bad form: neither check runs", p: AccountForm, sameSite: true, signedIn: true, badForm: true},
		{name: "open: no checks", p: Open, ran: true},
		{name: "a key policy: no checks", p: APIKey, ran: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checked, formChecked := false, false
			tb := New(Checks{
				Session:    func(*http.Request) (string, bool) { checked = true; return "a1", tc.signedIn },
				SameOrigin: func(*http.Request) bool { checked = true; return tc.sameSite },
				Form: func(h http.HandlerFunc) http.HandlerFunc {
					return func(w http.ResponseWriter, r *http.Request) {
						formChecked = true
						if tc.badForm {
							w.WriteHeader(http.StatusUnsupportedMediaType)
							return
						}
						h(w, r)
					}
				},
				Refuse: func(http.ResponseWriter, *http.Request, bool) { t.Error("the default refusal ran, not the route's") },
			})
			ran, refused, crossSite, account := false, false, false, ""
			tb.Handle("POST /x", tc.p, func(w http.ResponseWriter, r *http.Request) {
				ran, account = true, Account(r)
			}, func(w http.ResponseWriter, r *http.Request, cross bool) {
				refused, crossSite, account = true, cross, Account(r)
			})
			tb.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/x", strings.NewReader("")))
			if ran != tc.ran || refused != tc.refused {
				t.Fatalf("ran %v refused %v, want %v and %v", ran, refused, tc.ran, tc.refused)
			}
			if refused && crossSite != tc.crossSite {
				t.Errorf("refusal crossSite %v, want %v", crossSite, tc.crossSite)
			}
			if account != tc.account {
				t.Errorf("Account = %q, want %q", account, tc.account)
			}
			if tc.badForm && checked {
				t.Error("a check ran before the form was accepted")
			}
			if !tc.p.SameOrigin() && (checked || formChecked) {
				t.Errorf("policy %s ran the table's checks", tc.p)
			}
			if tc.p.SameOrigin() && !formChecked {
				t.Errorf("policy %s skipped the form check", tc.p)
			}
		})
	}
}

// TestDefaultRefusal: a form route that names no refusal gets Checks.Refuse.
func TestDefaultRefusal(t *testing.T) {
	refused := false
	tb := New(Checks{
		Session:    func(*http.Request) (string, bool) { return "", false },
		SameOrigin: func(*http.Request) bool { return true },
		Form:       func(h http.HandlerFunc) http.HandlerFunc { return h },
		Refuse:     func(http.ResponseWriter, *http.Request, bool) { refused = true },
	})
	tb.Handle("POST /x", AccountForm, func(http.ResponseWriter, *http.Request) { t.Error("handler ran without a session") })
	tb.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/x", nil))
	if !refused {
		t.Fatal("the default refusal did not run")
	}
	if got := tb.Routes(); len(got) != 1 || got[0] != (Entry{"POST /x", AccountForm}) {
		t.Errorf("Routes() = %v", got)
	}
}
