// Package routes is the gateway's route table: every HTTP route is registered through Table.Handle
// with the policy that says what a request needs before its handler runs. The gateway registers
// nothing on a mux directly (lint refuses it, .golangci.yml), and its tests check this table: every
// route that changes state and is reached with the browser's cookies requires a form from the
// site's own pages.
//
// SPDX-License-Identifier: Apache-2.0
package routes

import (
	"context"
	"net/http"
)

// Policy is what a route needs. The table enforces the two that rest on the browser's cookies (a
// form from the site's own pages, a signed-in account); a route whose caller sends a key declares
// which, and its handler checks the key, since what the check finds (a connector, a project, an
// account's settings) is what the handler works on.
type Policy uint8

const (
	// Open: nothing is checked here. Public pages and data, and pages that show a sign-in themselves
	// when there is no session.
	Open Policy = iota
	// APIKey: an API key; the handler checks it.
	APIKey
	// ProjectKey: a science project's key; the handler checks it. Some reads also take an admin's
	// session, and some are open to anyone for a project whose queue is public (public_queue).
	ProjectKey
	// ConnectorKey: a connector's key from its allowed addresses; the handler checks it.
	ConnectorKey
	// Node: a node's own calls (its token, or a link or registration in progress); the handler
	// checks them.
	Node
	// PageForm: a POST from the site's own pages that needs no session (sign-in, logout, theme).
	// The table parses the short form (Checks.Form) and checks it came from this site.
	PageForm
	// AccountForm: a POST from the account pages by a signed-in account: PageForm's checks and a
	// valid session, whose account the handler reads with Account.
	AccountForm
)

func (p Policy) String() string {
	return [...]string{"Open", "APIKey", "ProjectKey", "ConnectorKey", "Node", "PageForm", "AccountForm"}[p]
}

// SameOrigin reports whether the table refuses a request of this policy from another site.
func (p Policy) SameOrigin() bool { return p == PageForm || p == AccountForm }

// Refusal answers a request the table turned away: crossSite when the form came from another site,
// else (AccountForm) when there is no valid session. For a cross-site AccountForm request with a
// valid session, Account already names the account.
type Refusal func(w http.ResponseWriter, r *http.Request, crossSite bool)

// Checks are the gateway's own checks, which the table applies for the form policies.
type Checks struct {
	Session    func(*http.Request) (string, bool) // the signed-in account
	SameOrigin func(*http.Request) bool           // the request came from the site's own pages
	Form       func(http.HandlerFunc) http.HandlerFunc
	Refuse     Refusal // the refusal of a route that names none
}

// Entry is one registered route.
type Entry struct {
	Pattern string
	Policy  Policy
}

// Table registers routes with their policies, remembers them and serves them.
type Table struct {
	mux     *http.ServeMux
	checks  Checks
	entries []Entry
}

// New is an empty table.
func New(c Checks) *Table { return &Table{mux: http.NewServeMux(), checks: c} }

// Handle registers h for pattern under policy p. PageForm and AccountForm routes refuse with
// Checks.Refuse unless refuse names another (at most one).
func (t *Table) Handle(pattern string, p Policy, h http.HandlerFunc, refuse ...Refusal) {
	t.entries = append(t.entries, Entry{pattern, p})
	if p.SameOrigin() {
		no := t.checks.Refuse
		if len(refuse) > 0 {
			no = refuse[0]
		}
		h = t.guard(p, h, no)
	}
	t.mux.HandleFunc(pattern, h)
}

func (t *Table) ServeHTTP(w http.ResponseWriter, r *http.Request) { t.mux.ServeHTTP(w, r) }

// Routes are the registered routes, in the order they were registered.
func (t *Table) Routes() []Entry { return append([]Entry(nil), t.entries...) }

type accountKey struct{}

// guard wraps a PageForm or AccountForm handler: the short form first (as before any check), then
// for AccountForm the session, whose account it passes on (to the refusal too), then same origin.
func (t *Table) guard(p Policy, h http.HandlerFunc, refuse Refusal) http.HandlerFunc {
	return t.checks.Form(func(w http.ResponseWriter, r *http.Request) {
		if p == AccountForm {
			id, ok := t.checks.Session(r)
			if !ok {
				refuse(w, r, false)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), accountKey{}, id))
		}
		if !t.checks.SameOrigin(r) {
			refuse(w, r, true)
			return
		}
		h(w, r)
	})
}

// Account is the signed-in account of an AccountForm request (empty for any other route).
func Account(r *http.Request) string {
	id, _ := r.Context().Value(accountKey{}).(string)
	return id
}

// RedirectTo refuses with a 303 to url.
func RedirectTo(url string) Refusal {
	return func(w http.ResponseWriter, r *http.Request, _ bool) { http.Redirect(w, r, url, http.StatusSeeOther) }
}
