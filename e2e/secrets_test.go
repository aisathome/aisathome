// A new API key or node token is shown once, on its own panel instead of the account page.
//
// SPDX-License-Identifier: Apache-2.0
package e2e

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

var scriptRe = regexp.MustCompile(`(?s)<script>(.*?)</script>`)

// liveScriptRe: a CSP whose only script is the refresh of the account page's table of nodes.
var liveScriptRe = regexp.MustCompile(`; script-src https://site\.test/account/assets/account-live\.[0-9a-f]{10}\.js; connect-src https://site\.test/account/nodes/live$`)

// secretPanel checks the page that shows a new secret: the panel replaces the account page,
// says it is shown once, has a Copy button (its one script allowed by hash) and a Done
// button back to the right section.
func secretPanel(t *testing.T, resp *http.Response, page, secret, title, section string) {
	t.Helper()
	if resp.StatusCode != 200 || secret == "" || !strings.Contains(page, secret) {
		t.Fatalf("%s: status %d, secret not shown", title, resp.StatusCode)
	}
	for _, want := range []string{`<h1 id="secret-title">` + title + `</h1>`, "You will not see this again", `id="copy"`,
		`<form method="get" action="/account#` + section + `">` + map[string]string{"keys": `<input type="hidden" name="tab" value="use">`}[section] + `<button class="btn">Done</button>`} {
		if !strings.Contains(page, want) {
			t.Fatalf("%s: the panel lacks %q: %s", title, want, page)
		}
	}
	// The rest of the account page is not there: the panel replaces it.
	for _, gone := range []string{`id="keys"`, `id="nodes"`, "Sign out", `action="/account/username"`} {
		if strings.Contains(page, gone) {
			t.Fatalf("%s: the account page is still shown around the panel (%q)", title, gone)
		}
	}
	script := scriptRe.FindStringSubmatch(page)
	if script == nil {
		t.Fatalf("%s: no script for the Copy button", title)
	}
	sum := sha256.Sum256([]byte(script[1]))
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.HasSuffix(csp, "; script-src 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'") ||
		strings.Contains(csp, "connect-src") || strings.Count(page, "<script") != 1 {
		t.Fatalf("%s: CSP %q does not allow the Copy script by hash and nothing else", title, csp)
	}
}

func TestNewSecretsOnTheirOwnPanel(t *testing.T) {
	t.Parallel()
	a := nodeRig(t, nil)
	s, _ := a.signIn(t, 1)
	resp, page := a.createKey(t, s)
	key := keyRe.FindString(page)
	secretPanel(t, resp, page, key, "Your new API key", "keys")

	_, before := a.get(t, "/account", s)
	once := nodeOnceRe.FindStringSubmatch(before)[1]
	resp, page = a.post(t, "/account/nodes", s, "once="+once+"&name=rig")
	token := nodeTokenRe.FindString(page)
	secretPanel(t, resp, page, token, "Your new node token", "nodes")

	// Done shows the account page again: no secret on any of its tabs, the API keys' tab (where Done of a
	// new key lands) included, and the sections are there. No tab has a script in the page; the tab with
	// the new node in its table loads the table's refresh, one file of the gateway, and the others nothing.
	pages := map[string]string{}
	for _, path := range []string{"/account", useTab, accountTab} {
		resp, page = a.get(t, path, s)
		if strings.Contains(page, key) || strings.Contains(page, token) || keyRe.MatchString(page) || nodeTokenRe.MatchString(page) ||
			scriptRe.MatchString(page) || strings.Contains(page, "You will not see this again") {
			t.Fatalf("%s shows a secret again, or has a script in the page", path)
		}
		csp := resp.Header.Get("Content-Security-Policy")
		if live := liveScriptRe.MatchString(csp); live != (path == "/account") || strings.Contains(csp, "script-src") != live ||
			strings.Count(page, "<script") != map[bool]int{true: 1}[live] {
			t.Fatalf("%s: CSP %q", path, csp)
		}
		pages[path] = page
	}
	if page := pages["/account"]; !strings.Contains(page, `<div class="card" id="nodes">`) || !strings.Contains(page, "rig") {
		t.Fatalf("the account page after Done lacks the node: %s", page)
	}
	if page := pages[useTab]; !strings.Contains(page, `<div class="card" id="keys">`) || !strings.Contains(page, `action="/account/keys/revoke"`) {
		t.Fatalf("the Use tab after Done lacks the key's row: %s", page)
	}
}
