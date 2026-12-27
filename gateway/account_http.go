// HTTP side of accounts: GitHub and Google sign-in (email sign-in: email.go), the account page, and the check Caddy's
// forward_auth calls before the chat (Open WebUI) sees a request.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/routes"
	"github.com/aisathome/aisathome/protocol"
)

const (
	oauthCookie = "aisathome_oauth"
	// authEmailHeader carries the signed-in account to Open WebUI (its
	// WEBUI_AUTH_TRUSTED_EMAIL_HEADER). Caddy deletes any copy a client sends.
	authEmailHeader = "X-Auth-Email"
	authRoleHeader  = "X-Auth-Role" // WEBUI_AUTH_TRUSTED_ROLE_HEADER: admin or user
	// accountEmailSuffix: the chat knows accounts only by this made-up address; .invalid
	// can never be a real mailbox.
	accountEmailSuffix = "@users.invalid"
)

// The account page's tabs (/account, /account?tab=use, /account?tab=account), and where the contact forms
// land.
const (
	tabContribute = "contribute" // the default: nodes and credit
	tabUse        = "use"        // usage, the chat, where requests run, API keys
	tabAccount    = "account"    // username, email notices, sign-in and linked accounts, sign out

	accountLivePath = "/account/nodes/live" // what the account's nodes do now (assets/account-live.js asks it)

	accountContact     = "/account?tab=account#contact"
	accountContactNone = "/account?tab=account&contact=none#contact"
)

// accountTab is the tab a request's account page shows: the one a page load names (an unknown name is the
// default), and for a form's answer (an error above the page) the tab the form is on.
func accountTab(r *http.Request) string {
	if r.Method != http.MethodPost {
		switch t := r.URL.Query().Get("tab"); t {
		case tabUse, tabAccount:
			return t
		}
		return tabContribute
	}
	switch p := r.URL.Path; {
	case strings.HasPrefix(p, "/account/keys"), p == "/account/nodes/pref":
		return tabUse
	case p == "/account/username", strings.HasPrefix(p, "/account/contact/"):
		return tabAccount
	}
	return tabContribute
}

func (g *Gateway) accountRoutes(rt *routes.Table) {
	// A dismissal from another site changes nothing and goes back, as one from here does.
	backFromNotice := func(w http.ResponseWriter, r *http.Request, _ bool) {
		http.Redirect(w, r, g.acfg.PublicURL+safeBack(r.FormValue("back")), http.StatusSeeOther)
	}
	// A refused clear is answered as one by a non-admin; only an admin learns that the form came
	// from another site.
	opsRefused := func(w http.ResponseWriter, r *http.Request, crossSite bool) {
		failed := ""
		if crossSite && g.opsAdmin(routes.Account(r)) {
			failed = "That form did not come from this page: nothing was cleared."
		}
		g.opsPage(w, r, http.StatusForbidden, failed)
	}
	rt.Handle("GET /account", routes.Open, g.handleAccount)
	rt.Handle("GET /account/login", routes.Open, g.handleLogin)
	rt.Handle("POST /account/login", routes.PageForm, g.handleLoginForm)
	if g.acfg.githubOn() {
		rt.Handle("GET /account/callback", routes.Open, g.handleCallback)
	}
	if g.acfg.googleOn() {
		rt.Handle("GET /account/callback/google", routes.Open, g.handleGoogleCallback)
	}
	if g.email != nil {
		g.emailRoutes(rt)
	}
	rt.Handle("POST /account/keys", routes.AccountForm, g.handleKeyCreate)
	rt.Handle("POST /account/keys/revoke", routes.AccountForm, g.handleKeyRevoke)
	rt.Handle("POST /account/nodes", routes.AccountForm, g.handleNodeCreate)
	rt.Handle("POST /account/nodes/revoke", routes.AccountForm, g.handleNodeRevoke)
	// What the signed-in account's own nodes do now, for the refresh of the page's table (account-live.js):
	// its rows' status, work and speed as the page itself shows them (liveView), and nothing else. A read
	// with the session cookie, so only from this site's own pages; never cached, and no CORS header, so no
	// other origin can read it. The path is accountLivePath, spelled out.
	rt.Handle("GET /account/nodes/live", routes.Open, func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "application/json")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		// The session, then where the request comes from, and only then the account's data: a request
		// from elsewhere is refused before anything is read for it.
		status, body := http.StatusOK, any(nil)
		id, ok := g.session(r)
		var d pageData
		if ok && g.sameOrigin(r) {
			d = g.accountData(id)
		}
		switch {
		case !ok:
			status, body = http.StatusUnauthorized, map[string]string{"error": "not signed in"}
		case !g.sameOrigin(r):
			status, body = http.StatusForbidden, map[string]string{"error": "not available"}
		case !d.SignedIn: // a session of an account that is gone
			status, body = http.StatusUnauthorized, map[string]string{"error": "not signed in"}
		case d.HostsFailed: // the script keeps what it shows and asks again later
			status, body = http.StatusServiceUnavailable, map[string]string{"error": "try again"}
		case !d.showsNodes():
			status, body = http.StatusForbidden, map[string]string{"error": "not available"}
		default:
			body = d.live()
		}
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(body)
	})
	rt.Handle("POST /account/nodes/pref", routes.AccountForm, g.handleNodePref)
	rt.Handle("POST /account/nodes/confirm", routes.AccountForm, g.handleNodeConfirm, routes.RedirectTo(g.acfg.PublicURL+"/account#nodes"))
	rt.Handle("POST /account/username", routes.AccountForm, g.handleUsername)
	rt.Handle("POST /account/logout", routes.PageForm, g.handleLogout, routes.RedirectTo(g.acfg.PublicURL+"/"))
	rt.Handle("POST /account/theme", routes.PageForm, g.handleTheme, crossSiteForbidden)
	rt.Handle("POST /account/contact/connect", routes.AccountForm, g.handleContactConnect)
	rt.Handle("POST /account/contact/email", routes.AccountForm, g.handleContactEmail, routes.RedirectTo(g.acfg.PublicURL+accountContact))
	rt.Handle("POST /account/contact/off", routes.AccountForm, g.handleContactOff, routes.RedirectTo(g.acfg.PublicURL+accountContact))
	rt.Handle("POST /account/operator", routes.AccountForm, g.handleOperatorTerms)
	rt.Handle("POST /account/connectors/{id}/run", routes.AccountForm, g.handleConnectorRun)
	rt.Handle("POST /account/connectors/{id}/claim", routes.AccountForm, g.handleConnectorClaim)
	rt.Handle("POST /account/connectors/{id}/password", routes.AccountForm, g.handleConnectorPassword)
	rt.Handle("POST /account/notice/dismiss", routes.PageForm, g.handleNoticeDismiss, backFromNotice)
	rt.Handle("GET /account/notice/chat", routes.Open, g.handleNoticeChat)
	rt.Handle("GET /account/auth", routes.Open, g.handleForwardAuth)
	rt.Handle("GET /account/ops", routes.Open, g.handleOps)
	rt.Handle("POST /account/ops/clear", routes.AccountForm, g.handleOpsClear, opsRefused)
	rt.Handle("GET /account/assets/{name}", routes.Open, handleAsset)
	// Linking a node without pasting a token (nodelink.go): the node's two calls, and the approval page.
	rt.Handle("POST "+protocol.LinkPath, routes.Node, g.handleLinkStart)
	rt.Handle("POST "+protocol.LinkPollPath, routes.Node, g.handleLinkPoll)
	// Nodes without an account (anon.go): registering, and what the gateway knows of a node.
	rt.Handle("POST "+protocol.RegisterPath, routes.Node, g.handleNodeRegister)
	rt.Handle("GET "+protocol.SelfPath, routes.Node, g.handleNodeSelf)
	rt.Handle("GET /link", routes.Open, g.handleLinkPage)
	rt.Handle("POST /link", routes.AccountForm, g.handleLinkForm, routes.RedirectTo(g.acfg.PublicURL+"/link"))
}

// smallForm accepts only short URL-encoded forms. The account pages upload nothing, and
// multipart parsing could spill parts to disk before the session is even checked.
func smallForm(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ct := r.Header.Get("Content-Type"); ct != "" {
			if mt, _, err := mime.ParseMediaType(ct); err != nil || mt != "application/x-www-form-urlencoded" {
				http.Error(w, "unsupported form encoding", http.StatusUnsupportedMediaType)
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "form too large or malformed", http.StatusRequestEntityTooLarge)
			return
		}
		h(w, r)
	}
}

// accountEmail is the chat's address for account id ("gh:123" → "gh-123@users.invalid",
// "google:1045" → "google-1045@users.invalid", "em:<hex>" → "em-<hex>@users.invalid").
func accountEmail(id string) string { return strings.ReplaceAll(id, ":", "-") + accountEmailSuffix }

// accountFromEmail reverses accountEmail; ok only for well-formed GitHub, Google and email
// accounts (digits, or exactly 32 lowercase hex digits, so no address can name anything
// else).
func accountFromEmail(email string) (string, bool) {
	local, ok := strings.CutSuffix(strings.ToLower(email), accountEmailSuffix)
	if !ok {
		return "", false
	}
	if digits, gh := strings.CutPrefix(local, "gh-"); gh && digits != "" && strings.Trim(digits, "0123456789") == "" {
		return "gh:" + digits, true
	}
	if sub, google := strings.CutPrefix(local, "google-"); google && validGoogleSub(sub) {
		return "google:" + sub, true
	}
	if h, em := strings.CutPrefix(local, "em-"); em && len(h) == 32 && strings.Trim(h, "0123456789abcdef") == "" {
		return "em:" + h, true
	}
	return "", false
}

// session returns the signed-in account id, if any.
func (g *Gateway) session(r *http.Request) (string, bool) {
	c, err := r.Cookie(g.cookieName(sessionCookie))
	if err != nil {
		return "", false
	}
	return verifySession(g.acfg.SessionSecret, c.Value, time.Now())
}

// cookieName makes cookie names differ per environment: prod's cookies (Domain=aisathome.org)
// also reach staging.aisathome.org, and with one name the browser's first cookie wins.
func (g *Gateway) cookieName(base string) string {
	h := sha256.Sum256([]byte(g.acfg.CookieDomain + "|" + g.acfg.PublicURL))
	return base + "_" + hex.EncodeToString(h[:3])
}

func (g *Gateway) setCookie(w http.ResponseWriter, name, value, path string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: g.cookieName(name), Value: value, Path: path, Domain: g.acfg.CookieDomain,
		MaxAge: int(maxAge.Seconds()), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

// sameOrigin rejects cross-site form posts (on top of SameSite=Lax cookies).
// Browsers send Sec-Fetch-Site on every request; it says "same-origin" for our own forms even
// though Referrer-Policy: no-referrer makes them send "Origin: null". Without it (older
// browsers, scripts) the Origin header decides.
func (g *Gateway) sameOrigin(r *http.Request) bool {
	if s := r.Header.Get("Sec-Fetch-Site"); s != "" {
		return s == "same-origin"
	}
	o := r.Header.Get("Origin")
	return o == "" || o == g.acfg.PublicURL
}

// randomToken returns 32 random bytes in base64url: 43 characters, also a valid PKCE
// verifier.
func randomToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// oauthFlow is what the browser keeps between the redirect to a provider and the callback,
// in a short-lived cookie that the callback clears: the provider, the state, where to go next,
// for Google the OpenID Connect nonce and the PKCE verifier, and whether the user ticked "Email
// me about important changes and outages" for this sign-in (contact "1") and whether it was
// started from the account page to add the address to the signed-in account (connect "1").
type oauthFlow struct{ provider, state, next, nonce, verifier, contact, connect string }

func (f oauthFlow) String() string {
	return strings.Join([]string{f.provider, f.state, f.next, f.nonce, f.verifier, f.contact, f.connect}, "|")
}

// takeFlow reads and clears the flow cookie; ok only if it was started for provider and the
// callback carries its state.
func (g *Gateway) takeFlow(w http.ResponseWriter, r *http.Request, provider string) (oauthFlow, bool) {
	var f oauthFlow
	if c, err := r.Cookie(g.cookieName(oauthCookie)); err == nil {
		switch p := strings.Split(c.Value, "|"); len(p) {
		case 7:
			f = oauthFlow{p[0], p[1], p[2], p[3], p[4], p[5], p[6]}
		case 5: // a flow started before the contact fields existed
			f = oauthFlow{provider: p[0], state: p[1], next: p[2], nonce: p[3], verifier: p[4]}
		}
	}
	g.setCookie(w, oauthCookie, "", "/account", -time.Second)
	got := r.URL.Query().Get("state")
	return f, f.provider == provider && f.state != "" && subtle.ConstantTimeCompare([]byte(got), []byte(f.state)) == 1
}

// handleLogin starts sign-in with ?provider=github (the default, if enabled) or google, as a
// link can: never with the contact address, whose consent only the sign-in form (a same-origin
// POST) carries, so a link from elsewhere cannot tick the box for someone.
func (g *Gateway) handleLogin(w http.ResponseWriter, r *http.Request) {
	f := oauthFlow{provider: r.URL.Query().Get("provider"), next: cleanNext(r.URL.Query().Get("next"))}
	g.startLogin(w, r, f)
}

// handleLoginForm starts sign-in from the sign-in page's form: provider, next and the box
// "Email me about important changes and outages" (contact=1). The form also carries the email
// field of email sign-in, which is not read here.
func (g *Gateway) handleLoginForm(w http.ResponseWriter, r *http.Request) {
	f := oauthFlow{provider: r.PostFormValue("provider"), next: cleanNext(r.PostFormValue("next"))}
	if r.PostFormValue("contact") == "1" {
		f.contact = "1"
	}
	g.startLogin(w, r, f)
}

// startLogin sends the browser to the provider of f (github, the default if enabled, or
// google). Without contact, GitHub gets no scopes: /user without a scope gives the public
// profile, of which only the numeric id is kept; Google gets scope "openid" only (google.go).
// With contact, GitHub also gets "user:email" and Google "email" (contact.go).
func (g *Gateway) startLogin(w http.ResponseWriter, r *http.Request, f oauthFlow) {
	if f.provider == "" {
		f.provider = "github"
		if !g.acfg.githubOn() {
			f.provider = "google"
		}
	}
	f.state = randomToken()
	var target string
	switch {
	case f.provider == "github" && g.acfg.githubOn():
		q := url.Values{"client_id": {g.acfg.GitHubClientID}, "state": {f.state},
			"redirect_uri": {g.acfg.PublicURL + "/account/callback"}, "allow_signup": {"true"}}
		if f.contact == "1" {
			q.Set("scope", "user:email")
		}
		target = g.acfg.GitHubAuthURL + "?" + q.Encode()
	case f.provider == "google" && g.acfg.googleOn():
		f.nonce, f.verifier = randomToken(), randomToken()
		target = g.googleAuthURL(f)
	default:
		g.accountPage(w, r, http.StatusNotFound, pageData{Error: "There is no such way to sign in."})
		return
	}
	g.setCookie(w, oauthCookie, f.String(), "/account", 10*time.Minute)
	status := http.StatusFound
	if r.Method == http.MethodPost {
		status = http.StatusSeeOther
	}
	http.Redirect(w, r, target, status)
}

// handleCallback finishes GitHub sign-in: code → token → numeric id. The token is used once
// and dropped.
func (g *Gateway) handleCallback(w http.ResponseWriter, r *http.Request) {
	f, ok := g.takeFlow(w, r, "github")
	if !ok {
		g.accountPage(w, r, http.StatusBadRequest, pageData{Error: "The sign-in expired or came from elsewhere. Please try again."})
		return
	}
	id, addr, err := g.githubID(r, r.URL.Query().Get("code"), f.contact == "1")
	if err != nil {
		g.log.Warn("github sign-in failed", "err", err)
		g.accountPage(w, r, http.StatusBadGateway, pageData{Error: "GitHub sign-in failed. Please try again."})
		return
	}
	g.finishSignIn(w, r, f, id, addr, ContactGitHub)
}

// finishSignIn creates or finds the account for a verified provider id and starts a session.
// addr is the provider's verified address when the flow asked for one (else ""). A flow from
// the account page's "Connect email" only adds the address, and only to the signed-in account.
func (g *Gateway) finishSignIn(w http.ResponseWriter, r *http.Request, f oauthFlow, id, addr, source string) {
	if f.connect == "1" {
		if sid, ok := g.session(r); !ok || sid != id {
			d := pageData{}
			if ok {
				d = g.accountData(sid)
			}
			d.Error = "You chose a different " + sourceName(source) + " account than the one you are signed in with. Nothing was stored."
			d.Tab = tabAccount
			g.accountPage(w, r, http.StatusBadRequest, d)
			return
		}
		back := accountContact
		if !g.storeContact(id, addr, source) {
			back = accountContactNone
		}
		http.Redirect(w, r, g.acfg.PublicURL+back, http.StatusFound)
		return
	}
	a, err := g.accounts.SignIn(id, time.Now())
	next := f.next
	if err == nil && f.contact == "1" && a.Status != StatusBanned && !g.storeContact(id, addr, source) {
		next = contactNone
	}
	g.signedIn(w, r, a, err, next)
}

// signedIn starts a session for a found or created account (err from SignIn or SignInEmail).
func (g *Gateway) signedIn(w http.ResponseWriter, r *http.Request, a Account, err error, next string) {
	if errors.Is(err, errSignupClosed) {
		g.accountPage(w, r, http.StatusForbidden, pageData{Error: "Sign-up is closed for now. Please try again later."})
		return
	} else if err != nil {
		g.log.Error("account sign-in", "err", err)
		g.accountPage(w, r, http.StatusInternalServerError, pageData{Error: "Something went wrong. Please try again."})
		return
	}
	g.setCookie(w, sessionCookie, signSession(g.acfg.SessionSecret, a.ID, time.Now().Add(sessionTTL)), "/", sessionTTL)
	if next == "chat" && a.Status == StatusActive && g.acfg.ChatURL != "" {
		http.Redirect(w, r, g.acfg.ChatURL, http.StatusFound)
		return
	}
	if next == contactNone { // the account page says that no address was available
		http.Redirect(w, r, g.acfg.PublicURL+accountContactNone, http.StatusFound)
		return
	}
	if p, ok := nextPath(next); ok && a.Status != StatusBanned { // back to the node's link (nodelink_http.go)
		http.Redirect(w, r, g.acfg.PublicURL+p, http.StatusFound)
		return
	}
	http.Redirect(w, r, g.acfg.PublicURL+"/account", http.StatusFound)
}

// githubID exchanges an OAuth code for the user's numeric GitHub id ("gh:<id>") and, with
// wantEmail (the user asked for notices, so the flow had scope user:email), their primary
// verified address, or "" if there is none.
func (g *Gateway) githubID(r *http.Request, code string, wantEmail bool) (string, string, error) {
	if code == "" {
		return "", "", errors.New("no code")
	}
	form := url.Values{"client_id": {g.acfg.GitHubClientID}, "client_secret": {g.acfg.GitHubClientSecret},
		"code": {code}, "redirect_uri": {g.acfg.PublicURL + "/account/callback"}}
	req, _ := http.NewRequestWithContext(r.Context(), "POST", g.acfg.GitHubTokenURL, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := g.getJSON(req, &tok); err != nil {
		return "", "", err
	}
	if tok.AccessToken == "" {
		return "", "", fmt.Errorf("token exchange: %s", tok.Error)
	}
	req, _ = http.NewRequestWithContext(r.Context(), "GET", g.acfg.GitHubUserURL, nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("Accept", "application/vnd.github+json")
	var user struct {
		ID int64 `json:"id"`
	}
	if err := g.getJSON(req, &user); err != nil {
		return "", "", err
	}
	if user.ID <= 0 {
		return "", "", errors.New("no user id")
	}
	addr := ""
	if wantEmail {
		addr = g.githubEmail(r, tok.AccessToken)
	}
	return fmt.Sprintf("gh:%d", user.ID), addr, nil
}

// githubEmail is the user's primary address if GitHub has verified it, else "". Without it
// sign-in still works; the account page then says that no address was available.
func (g *Gateway) githubEmail(r *http.Request, token string) string {
	req, _ := http.NewRequestWithContext(r.Context(), "GET", g.acfg.GitHubEmailsURL, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	var list []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := g.getJSON(req, &list); err != nil {
		g.log.Warn("github sign-in: no address list", "err", err) // host and status only
		return ""
	}
	for _, e := range list {
		if e.Primary && e.Verified && validEmail(e.Email) {
			return e.Email
		}
	}
	return ""
}

func (g *Gateway) getJSON(req *http.Request, v any) error {
	req.Header.Set("User-Agent", "aisathome-gateway")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", req.URL.Host, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(v)
}

// handleForwardAuth answers Caddy's forward_auth for the chat: 200 with the account's chat
// address for active accounts, otherwise a redirect to sign-in.
func (g *Gateway) handleForwardAuth(w http.ResponseWriter, r *http.Request) {
	id, ok := g.session(r)
	if !ok || !g.accounts.active(id) {
		// Only page loads are sent to sign in. The chat app's own calls (fetch, websocket) get
		// 401: a redirect to another origin fails there, and the app reloaded itself in a loop
		// after a sign-out (seen on staging, 2026-10-10). Caddy passes the original headers.
		if navigation(r) {
			http.Redirect(w, r, g.acfg.PublicURL+"/account?next=chat", http.StatusFound)
		} else {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprintf(w, `{"detail":"Not signed in. Sign in at %s/account"}`, g.acfg.PublicURL)
		}
		return
	}
	role := "user"
	if slices.Contains(g.acfg.Admins, id) {
		role = "admin"
	}
	w.Header().Set(authEmailHeader, accountEmail(id))
	w.Header().Set(authRoleHeader, role)
	w.WriteHeader(http.StatusOK)
}

func (g *Gateway) handleAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := g.session(r)
	if !ok {
		g.accountPage(w, r, http.StatusOK, nextData(r.URL.Query().Get("next")))
		return
	}
	d := g.accountData(id)
	if r.URL.Query().Get("contact") == "none" && d.ContactAddress == "" {
		d.ContactNone = "No verified email address was available"
		if name := sourceName(d.ContactWay); d.ContactWay != ContactEmail && name != "" {
			d.ContactNone = name + " gave no verified email address"
		}
		d.ContactNone += ", so none is stored and you get no notices. Check that your address there is verified, then try again."
	}
	// Only a page with a body shows a waiting password, once, and only the one that shows the connector's card.
	if r.Method == http.MethodGet && g.sci != nil && (accountTab(r) == tabContribute || d.Account.Status != StatusActive) {
		takePasswords(&d, &g.sci.shown, id, g.pilotNow())
	}
	g.accountPage(w, r, http.StatusOK, d)
}

// nextData is the sign-in page's data for a "next" (cleanNext): back to the chat or to a node's link.
func nextData(v string) pageData {
	switch n := cleanNext(v); {
	case n == "chat":
		return pageData{Next: true}
	case n != "":
		return pageData{LinkNext: n, LinkCode: strings.TrimPrefix(strings.TrimPrefix(n, "link"), ":")}
	}
	return pageData{}
}

func (g *Gateway) accountData(id string) pageData {
	a, pos, ok := g.accounts.Get(id)
	if !ok || a.Status == StatusUnclaimed { // no sign-in makes such a session; treat one as none
		return pageData{}
	}
	used := g.budget.used1(accountBudgetKey(id), time.Now())
	d := pageData{SignedIn: true, Account: a, Position: pos, API: g.acfg.PublicURL, SignInBy: signInName(id),
		Used: used, Budget: g.acfg.Limits.TokensPerDay, MaxKeys: g.acfg.MaxKeys, Once: g.createToken(id, a.KeySeq),
		NodeOnce: g.nodeFormToken(id, a.NodeSeq), Admin: slices.Contains(g.acfg.Admins, id) && g.accounts.active(id)}
	if d.Budget > 0 {
		d.UsedPct = int(min(100, max(0, used)*100/int64(d.Budget)))
	}
	now := time.Now()
	d.work = g.nodeWorkView(id)
	for _, n := range a.Nodes {
		c := g.credit.node(n.ID)
		version, proto := g.nodeVersion(id, n.ID)
		work := d.work.node(n.ID)
		row := nodeRow{ID: n.ID, Name: n.Name, Created: n.Created, Status: g.nodeStatus(id, n.ID),
			Version: version, Protocol: proto, CreditToday: fmtCredit(c.TodayAt(now)), CreditTotal: fmtCredit(c.total()),
			Work: work.Work, Speed: work.speedText(), Chat: g.chatView(id, n.ID), Unconfirmed: n.unconfirmed(), Confirmed: n.Confirmed, Test: n.Test != nil}
		working := row.Status == nodeOnline || row.Status == nodeBusy || row.Status == nodeProbation
		row.Live = liveRow{Key: n.ID, Status: row.Status, Badge: row.Status, Test: row.Test, working: working}
		row.Live.add(work)
		d.Nodes = append(d.Nodes, row)
		if n.unconfirmed() {
			d.Unconfirmed++
		} else {
			d.OwnNodes++
		}
		if working {
			d.NodeWorking++
		}
	}
	if c := g.credit.account(id); c != nil {
		d.CreditToday, d.CreditTotal, d.CreditRAC = fmtCredit(c.TodayAt(now)), fmtCredit(c.Total), fmtCredit(c.RAC(now))
	}
	if g.acfg.probation > 0 { // off by default
		if a.FirstNode != nil {
			d.ProbationEnd = a.FirstNode.Add(g.acfg.probation)
		}
		d.Probation = probationText(g.acfg.probation)
	}
	if a.ContactEmail != "" && a.ContactConsentAt != nil {
		d.ContactAddress, d.ContactSince, d.ContactFrom = a.ContactEmail, *a.ContactConsentAt, sourceName(a.ContactSource)
	}
	d.ContactWay = g.contactWay(id)
	g.chatRulesData(&d)
	d.Account.ContactEmail = "" // the page shows it once, as ContactAddress
	st := g.accounts.Settings()
	d.MaxNodes = st.MaxNodesPerAccountOrDefault()
	d.NodesClosed = st.NodesClosed
	d.NetworkFull = g.accounts.nodeTotal() >= st.MaxNodesOrDefault()
	if canLink(a.Status) { // waitlisted accounts may link and see their pilots too
		g.connectorData(&d, a)
	}
	for _, h := range d.Hosts {
		if h.Status == hostWorking {
			d.NodeWorking++
		}
	}
	d.NodeTotal = len(d.Nodes) + len(d.Hosts)
	d.sumSpeed()
	return d
}

func (g *Gateway) handleKeyCreate(w http.ResponseWriter, r *http.Request) {
	id := routes.Account(r)
	d := g.accountData(id)
	once := r.FormValue("once")
	key, err := g.accounts.AddKey(id, g.acfg.MaxKeys, time.Now(), func(seq int) bool {
		return hmac.Equal([]byte(once), []byte(g.createToken(id, seq)))
	})
	if errors.Is(err, errStaleForm) { // a reloaded, replayed or concurrent post of one form
		http.Redirect(w, r, g.acfg.PublicURL+"/account?tab=use#keys", http.StatusSeeOther)
		return
	}
	if err != nil {
		d.Error = err.Error()
		g.accountPage(w, r, http.StatusBadRequest, d)
		return
	}
	d = g.accountData(id)
	d.NewKey = key
	g.accountPage(w, r, http.StatusOK, d) // shown once: rendered here, never stored
}

func (g *Gateway) handleKeyRevoke(w http.ResponseWriter, r *http.Request) {
	id := routes.Account(r)
	if err := g.accounts.RevokeKey(id, r.FormValue("prefix")); err != nil {
		d := g.accountData(id)
		d.Error = err.Error()
		g.accountPage(w, r, http.StatusBadRequest, d)
		return
	}
	http.Redirect(w, r, g.acfg.PublicURL+"/account?tab=use#keys", http.StatusSeeOther)
}

func (g *Gateway) handleNodeCreate(w http.ResponseWriter, r *http.Request) {
	id := routes.Account(r)
	once := r.FormValue("once")
	// Creating the node chooses chat and API, and accepts the operator terms (chatrules.go), only from a
	// form that showed the line saying so, for the current version: a form opened before (another version,
	// or none) changes nothing. With chat_rules_off the line names no terms, and none are recorded.
	line, accept := nodeFormLine(r, g.chatRulesOn(), g.cfg.termsVersion())
	token, nodeID, recorded, err := g.accounts.addNodeChoosing(id, r.FormValue("name"), time.Now(), func(seq int) bool {
		return hmac.Equal([]byte(once), []byte(g.nodeFormToken(id, seq)))
	}, line, accept, "")
	if errors.Is(err, errStaleForm) {
		http.Redirect(w, r, g.acfg.PublicURL+"/account#nodes", http.StatusSeeOther)
		return
	}
	d := g.accountData(id)
	if err != nil {
		d.Error = err.Error()
		g.accountPage(w, r, http.StatusBadRequest, d)
		return
	}
	g.log.Info("node token created", "node", nodeID, "operator", g.pseudonym(id))
	if recorded {
		g.sweepNodes() // the account's other nodes may answer chats now
		d = g.accountData(id)
	}
	d.NewNode, d.NewNodeID = token, nodeID
	g.accountPage(w, r, http.StatusOK, d) // shown once: rendered here, never stored
}

func (g *Gateway) handleNodeRevoke(w http.ResponseWriter, r *http.Request) {
	id := routes.Account(r)
	if err := g.accounts.RevokeNode(id, r.FormValue("id")); err != nil {
		d := g.accountData(id)
		d.Error = err.Error()
		g.accountPage(w, r, http.StatusBadRequest, d)
		return
	}
	g.sweepNodes() // the node goes now, not at the next sweep
	http.Redirect(w, r, g.acfg.PublicURL+"/account#nodes", http.StatusSeeOther)
}

// handleNodeConfirm takes "This is my machine" for a linked node (AccountNode.Confirmed): from then on it
// is the account's own node, which may get its personal data.
func (g *Gateway) handleNodeConfirm(w http.ResponseWriter, r *http.Request) {
	id, nodeID := routes.Account(r), r.FormValue("id")
	if err := g.accounts.ConfirmNode(id, nodeID, time.Now()); err != nil {
		d := g.accountData(id)
		d.Error = err.Error()
		g.accountPage(w, r, http.StatusBadRequest, d)
		return
	}
	g.log.Info("linked node confirmed by its owner", "node", nodeID, "operator", g.pseudonym(id))
	g.sweepNodes() // it is the account's own node now, not at the next sweep
	http.Redirect(w, r, g.acfg.PublicURL+"/account#nodes", http.StatusSeeOther)
}

func (g *Gateway) handleNodePref(w http.ResponseWriter, r *http.Request) {
	id := routes.Account(r)
	// A form without the marker is the old one, where "any" left tools on the account's own nodes for
	// a key without consent: it changes nothing now that keys follow the setting; the page shows it anew.
	if r.FormValue("form") == "where" {
		if err := g.accounts.SetNodePref(id, r.FormValue("pref")); err != nil {
			d := g.accountData(id)
			d.Error = err.Error()
			g.accountPage(w, r, http.StatusBadRequest, d)
			return
		}
		g.setNodePref(id, g.accounts) // its waiting requests follow at their next pick
	}
	http.Redirect(w, r, g.acfg.PublicURL+"/account?tab=use#routing", http.StatusSeeOther)
}

func (g *Gateway) handleUsername(w http.ResponseWriter, r *http.Request) {
	id := routes.Account(r)
	if err := g.accounts.SetUsername(id, r.FormValue("username")); err != nil {
		d := g.accountData(id)
		d.Error, d.TriedName = err.Error(), r.FormValue("username")
		g.accountPage(w, r, http.StatusBadRequest, d)
		return
	}
	http.Redirect(w, r, g.acfg.PublicURL+"/account?tab=account#username-card", http.StatusSeeOther)
}

func (g *Gateway) handleLogout(w http.ResponseWriter, r *http.Request) {
	g.setCookie(w, sessionCookie, "", "/", -time.Second)
	http.Redirect(w, r, g.acfg.PublicURL+"/", http.StatusSeeOther)
}

// ---------------------------------------------------------------- page

type pageData struct {
	shell
	GitHub   bool // sign-in providers on offer
	Google   bool
	Email    bool
	Separate string // "GitHub, Google and email" when more than one way is on offer
	SignedIn bool
	Tab      string // the tab shown (accountTab); a handler sets it only to overrule the request's
	Admin    bool   // the account is one of accounts.admins: the page links to /account/ops
	Next     bool   // sign-in returns to the chat
	LinkNext string // sign-in returns to the link page: "link" or "link:<code>" (cleanNext)
	LinkCode string // the code of LinkNext, to name on the sign-in page
	Account  Account
	Position int
	NewKey   string
	Error    string
	API      string
	Used     int64
	Budget   int
	UsedPct  int    // Used of Budget in percent, at most 100 (the bar under today's usage)
	SignInBy string // how the account signs in: "GitHub", "Google" or "Email"
	MaxKeys  int
	Once     string // one-time token for the "create a key" form

	Nodes []nodeRow
	// Hosts: the connector hosts (BOINC computers) the account's tasks ran on, rows of the same table as
	// Nodes; NodeTotal counts both, NodeWorking those that serve now.
	Hosts                  []hostRow
	NodeTotal, NodeWorking int
	NodeSpeed              string      // the connected nodes' speeds added up (sumSpeed), "" when none has one
	work                   accountWork // what the account's connected nodes do now, read once
	OwnNodes               int         // installer nodes that are the account's own for routing (route.own)
	Live                   bool        // the page loads the script that refreshes the table (accountLive)
	HostsFailed            bool        // the account's connector hosts could not be read: Hosts is not the whole list
	Unconfirmed            int         // linked nodes waiting for "This is my machine"
	NewNode                string      // a new node token, shown once
	NewNodeID              string
	NodeOnce               string // one-time token for the "add a node" form
	MaxNodes               int    // node tokens per account
	NodesClosed            bool
	NetworkFull            bool
	ProbationEnd           time.Time
	Probation              string // its length, e.g. "7 days"

	CreditToday, CreditTotal, CreditRAC string // the account's credit; "" before any
	TriedName                           string // a username that was refused, to show it again

	// The contact address (contact.go), in full: the page is the signed-in owner's own, and they need to know
	// which address we may write to.
	ContactAddress string    // "" when there is none
	ContactSince   time.Time // when the user agreed
	ContactFrom    string    // "GitHub", "Google" or "email sign-in"
	ContactWay     string    // how to turn it on from this page: "github", "google", "email" or ""
	ContactNone    string    // after a sign-in that asked for an address and got none: says so

	chatRulesPage // operator terms and the rule for people who chat (chatrules.go)

	// Connectors with accounts (account_connectors.go): a card each. The account's pilots (a connector's
	// tasks) show under their host in the table of nodes (Hosts), those of connectors without a card
	// (OtherPilots) too.
	Connectors  []connectorCard
	Pilots      []pilotRow
	OtherPilots []pilotRow
	HeldHosts   []heldHostRow // the account's connector hosts and users that are held (hostholds.go)
	Copy        bool          // a linked connector user's attach command is on the page: its Copy button's script
}

type nodeRow struct {
	ID, Name, Status         string
	Version                  string // the node software's version while it is connected, "" otherwise
	Protocol                 int    // the protocol version it speaks while connected, 0 otherwise
	Created                  time.Time
	CreditToday, CreditTotal string
	// Work: what it serves right now, while connected (nodework.go: no content, nobody's identity);
	// Speed: its average over its last answers, "" before any.
	Work  []workItem
	Speed string
	Chat  string // while connected: whether it serves people's requests under the chat rules (chatrules.go)
	// Unconfirmed: a linked node its owner has not confirmed as their machine (AccountNode.unconfirmed);
	// Confirmed: when they did.
	Unconfirmed bool
	Confirmed   *time.Time
	// Test: the operator marked it as one of the project's test nodes (AccountNode.Test): it earns no credit.
	Test bool
	Live liveRow // its status, work and speed as the table's columns and the refresh show them
}

// showsNodes reports whether the account's page has the table of nodes at all: an active account's
// Contribute tab, and a waitlisted account's page once it has a BOINC computer.
func (d *pageData) showsNodes() bool {
	return d.SignedIn && (d.Account.Status == StatusActive || (d.Account.Status == StatusWaitlisted && len(d.Hosts) > 0))
}

// accountLive reports whether this answer loads the refresh script: only a plain load of the page with
// the table of nodes on it, and never one that shows a secret once (a new key or node token, which
// replace the page, or a BOINC password on its card).
func accountLive(r *http.Request, status int, d *pageData) bool {
	if r.Method != http.MethodGet || status != http.StatusOK || d.NewKey != "" || d.NewNode != "" || d.Error != "" ||
		d.NodeTotal == 0 || !d.showsNodes() || (d.Account.Status == StatusActive && d.Tab != tabContribute) {
		return false
	}
	for _, c := range d.Connectors {
		if slices.ContainsFunc(c.Links, func(l linkRow) bool { return l.Password != "" }) {
			return false
		}
	}
	return true
}

// createToken ties a "create a key" form to the account's KeySeq (see AccountStore.AddKey).
func (g *Gateway) createToken(id string, seq int) string {
	m := hmac.New(sha256.New, []byte(g.acfg.SessionSecret))
	fmt.Fprintf(m, "create2|%s|%d", id, seq) // 2: keys follow the account (a form with the per-key box is stale)
	return hex.EncodeToString(m.Sum(nil)[:12])
}

// probationText says how long probation lasts, in days when it is whole days.
func probationText(p time.Duration) string {
	if p >= 24*time.Hour && p%(24*time.Hour) == 0 {
		if d := int(p / (24 * time.Hour)); d != 1 {
			return fmt.Sprintf("%d days", d)
		}
		return "1 day"
	}
	return p.String()
}

// nodeFormToken ties an "add a node" form to the account's NodeSeq (see AccountStore.AddNode).
func (g *Gateway) nodeFormToken(id string, seq int) string {
	m := hmac.New(sha256.New, []byte(g.acfg.SessionSecret))
	fmt.Fprintf(m, "node|%s|%d", id, seq)
	return hex.EncodeToString(m.Sum(nil)[:12])
}

func (g *Gateway) accountPage(w http.ResponseWriter, r *http.Request, status int, d pageData) {
	d.GitHub, d.Google, d.Email = g.acfg.githubOn(), g.acfg.googleOn(), g.email != nil
	var ways []string
	for _, w := range []struct {
		on   bool
		name string
	}{{d.GitHub, "GitHub"}, {d.Google, "Google"}, {d.Email, "email"}} {
		if w.on {
			ways = append(ways, w.name)
		}
	}
	if n := len(ways); n > 1 {
		d.Separate = strings.Join(ways[:n-1], ", ") + " and " + ways[n-1]
	}
	d.shell = shell{Title: "Your account", ChatURL: g.acfg.ChatURL, Theme: themeOf(r), Back: "/account"}
	if d.Tab == "" {
		d.Tab = accountTab(r)
	}
	tabbed := d.SignedIn && d.Account.Status == StatusActive
	if tabbed && d.Tab != tabContribute {
		d.Back = "/account?tab=" + d.Tab // the theme control and a dismissed notice come back to the tab
	}
	d.UserRule = UserRule
	if d.NewKey == "" && d.NewNode == "" { // no button that leaves a secret's only showing
		d.Notice = g.noticeFor(r)
	}
	if d.Next {
		d.Back = "/account?next=chat"
	} else if d.LinkNext != "" {
		d.Back = "/account?next=" + url.QueryEscape(d.LinkNext)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store") // a new key must not end up in a cache
	csp := pageCSP + "; form-action 'self'" + g.formTargets() + "; frame-ancestors 'none'"
	for _, c := range d.Connectors {
		for _, l := range c.Links {
			// Only the tab with the connector's card has the attach command (a waitlisted account's page has no tabs).
			d.Copy = d.Copy || (l.Key != "" && (!tabbed || d.Tab == tabContribute))
		}
	}
	d.Head = accountStyle
	switch {
	case d.NewKey != "" || d.NewNode != "":
		csp += "; script-src " + secretScriptSrc // the Copy button
	case d.Copy && d.SignedIn:
		csp += "; script-src " + copyScriptSrc // the attach command's Copy button
	}
	// The table's refresh: one file of this gateway, named in full (its content hash is in its name), so
	// the page can load that file and no other script from this or any origin. Every other account page
	// runs no script but the two Copy buttons' above.
	if d.Live = accountLive(r, status, &d); d.Live {
		src := g.acfg.PublicURL + assetURL("account-live.js")
		if d.Head += accountLiveTag; d.Copy {
			csp += " " + src
		} else {
			csp += "; script-src " + src
		}
		csp += "; connect-src " + g.acfg.PublicURL + accountLivePath // its one request
	}
	w.Header().Set("Content-Security-Policy", csp)
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	if err := accountTmpl.Execute(w, d); err != nil {
		g.log.Error("account page", "err", err)
	}
}

// formTargets are the other origins a sign-in form's post may end at: the providers, and the
// chat that a finished sign-in with next=chat lands on (browsers apply CSP form-action to the
// whole redirect chain after a post, and a provider that remembers the user redirects straight
// back).
func (g *Gateway) formTargets() string {
	var out string
	for _, on := range []struct {
		on  bool
		url string
	}{{g.acfg.githubOn(), g.acfg.GitHubAuthURL}, {g.acfg.googleOn(), g.acfg.GoogleAuthURL}, {g.acfg.ChatURL != "", g.acfg.ChatURL}} {
		if u, err := url.Parse(on.url); on.on && err == nil && u.Host != "" {
			out += " " + u.Scheme + "://" + u.Host
		}
	}
	return out
}

var accountTmpl = newPage("account", template.FuncMap{
	"day":     func(t time.Time) string { return t.Format("2006-01-02") },
	"num":     fmtCount,
	"summary": liveSummary,
	"secretView": func(title, secret string) map[string]string {
		return map[string]string{"Title": title, "Secret": secret}
	},
	// willServe: what a connector's tasks will serve (pilots-will-serve): chat as the account chose,
	// only while the connector lets its pilots chat.
	"willServe": func(name string, chat, pilotsChat bool) map[string]any {
		return map[string]any{"Name": name, "Chat": chat, "PilotsChat": pilotsChat}
	},
	// connectorView: a connector's card with what the account's nodes serve, for the card's parts;
	// linkView: the card with one of its linked users.
	"connectorView": func(c connectorCard, servesChat bool) map[string]any {
		return map[string]any{"C": c, "ServesChat": servesChat}
	},
	"linkView": func(c connectorCard, l linkRow) map[string]any {
		return map[string]any{"C": c, "L": l}
	},
}, `{{template "head" .}}{{template "top" .}}
{{if .Error}}<div class="card err" role="alert">{{.Error}}</div>{{end}}
{{if not .SignedIn}}
<h1>Sign in</h1>
<div class="card">{{if or .GitHub .Google}}<p>AIs@home uses your {{if .GitHub}}GitHub{{end}}{{if and .GitHub .Google}} or {{end}}{{if .Google}}Google{{end}}
account only to tell accounts apart. We keep only its user id ({{if .GitHub}}GitHub's numeric
id{{end}}{{if and .GitHub .Google}}, {{end}}{{if .Google}}Google's account identifier{{end}}): no name, no password, and
no email unless you tick the box below.</p>{{end}}
{{if .LinkNext}}<p id="signin-link"><strong>Sign in to link your node{{with .LinkCode}} (code <code>{{.}}</code>){{end}}.</strong> You come back to the link afterwards.</p>{{end}}
<form class="form" id="signin" method="post" action="{{if .Email}}/account/email{{else}}/account/login{{end}}">{{if .Next}}<input type="hidden" name="next" value="chat">{{else if .LinkNext}}<input type="hidden" name="next" value="{{.LinkNext}}">{{end}}
{{if .Email}}<button class="default-submit" tabindex="-1" aria-hidden="true">Email me a code</button>{{end}}
{{if or .GitHub .Google}}<div class="signin">{{if .GitHub}}<button class="btn-gh" formaction="/account/login" formnovalidate name="provider" value="github">`+githubMark+`<span>Sign in with GitHub</span></button>{{end}}
{{if .Google}}<button class="btn-google" formaction="/account/login" formnovalidate name="provider" value="google">{{if .Theme}}<img src="{{asset (printf "google-signin-%s.svg" .Theme)}}" alt="Sign in with Google" width="180" height="40">{{else}}<picture>
<source media="(prefers-color-scheme: dark)" srcset="{{asset "google-signin-dark.svg"}}">
<img src="{{asset "google-signin-light.svg"}}" alt="Sign in with Google" width="180" height="40"></picture>{{end}}</button>{{end}}</div>{{end}}
<label class="check"><input type="checkbox" name="contact" value="1" id="contact"><span>Email me about important changes and outages</span></label>
<p class="hint">Optional. If you tick it, we keep your email address{{if or .GitHub .Google}} ({{if .Email}}the one you type below, or {{end}}a verified one from {{if .GitHub}}GitHub{{end}}{{if and .GitHub .Google}} or {{end}}{{if .Google}}Google{{end}}){{end}}
for these notices only, until you turn them off on your account page.</p>
{{if .Email}}<div class="field"><label for="email">{{if or .GitHub .Google}}Or sign in with email: we{{else}}Sign in with email: we{{end}}
send you a one-time code.</label>
<div class="row"><input id="email" type="email" name="email" required autocomplete="email" maxlength="254">
<button class="btn secondary">Email me a code</button></div></div>
<p class="mut small">For email we keep a keyed hash of the address (still personal data), and the address itself only if you tick the box.</p>{{end}}</form>
{{if .Separate}}<p class="mut small">{{.Separate}} are separate accounts; use the same one each time.</p>{{end}}
<p class="mut small">New accounts are let in in order while there is room; otherwise you get a place in the
waitlist.</p>
<p class="small" id="age">You must be 18 or older to use AIs@home. By signing in you accept the <a href="/about/terms/">terms of use</a>;
see also the <a href="/about/privacy/">privacy notice</a>.</p>
<p class="small" id="user-rule">{{.UserRule}}</p></div>
{{else if eq .Account.Status "waitlisted"}}
<h1>You are on the waitlist</h1>
{{if .Position}}<div class="card"><p>Place <strong>{{.Position}}</strong>. Accounts are let in in order as room
appears; come back to this page to check.</p></div>
{{else}}<div class="card"><p>Your account is on hold: the maintainer lets it in by hand. You can write to
<a href="mailto:contact@aisathome.org">contact@aisathome.org</a>.</p></div>{{end}}
{{template "contact" .}}
{{if or .Connectors .Hosts}}<p class="mut" data-waitlist-pilots>While you wait you can already run on BOINC: link or claim your BOINC account
below and see your BOINC computers. The chat, the API and keys open when your account is let in.</p>
{{template "serve" .}}{{if .Hosts}}{{template "nodes" .}}{{end}}{{template "connectors" .}}{{end}}
{{else if eq .Account.Status "banned"}}
<h1>Account closed</h1>
<div class="card"><p>This account can no longer use AIs@home.</p></div>
{{else if .NewKey}}<section aria-labelledby="secret-title">
{{template "secret" (secretView "Your new API key" .NewKey)}}
<p>Use it with any OpenAI-compatible client at <code>{{.API}}/v1</code> (Authorization: Bearer).</p>
<form method="get" action="/account#keys"><input type="hidden" name="tab" value="use"><button class="btn">Done</button></form></section>
{{else if .NewNode}}<section aria-labelledby="secret-title">
{{template "secret" (secretView "Your new node token" .NewNode)}}
<p>Paste it when the node installer asks for it. The node takes its id (<code>{{.NewNodeID}}</code>) from the token.</p>
<form method="get" action="/account#nodes"><button class="btn">Done</button></form>
{{template "terms-created" .}}</section>
{{else}}
<div class="page-head"><h1>Your account</h1>{{if .Admin}}<p class="small" id="ops"><a href="/account/ops">Operations page</a> (admins only)</p>{{end}}</div>
<nav class="tabs" aria-label="Account sections"><a href="/account"{{if eq .Tab "contribute"}} aria-current="true"{{end}}>Contribute</a>
<a href="/account?tab=use"{{if eq .Tab "use"}} aria-current="true"{{end}}>Use</a>
<a href="/account?tab=account"{{if eq .Tab "account"}} aria-current="true"{{end}}>Account</a></nav>
{{if eq .Tab "use"}}<section aria-labelledby="use-title"><h2 id="use-title" class="sr-only">Use AIs@home</h2>
<div class="card" id="use"><p>Today: <strong>{{num .Used}}</strong>{{if .Budget}} of {{num .Budget}}{{end}} tokens. The chat and the API share them; they reset at 00:00 UTC.</p>
{{if .Budget}}<div class="bar" role="img" aria-label="{{.UsedPct}} percent of today's tokens used"><i style="width:{{.UsedPct}}%"></i></div>{{end}}
<p><a class="btn" href="{{.ChatURL}}">Open the chat</a></p>
<p class="small" id="user-rule">{{.UserRule}}</p></div>
<div class="card" id="routing"><h3>Where your requests run</h3>
{{if .Account.PrefFromKeys}}<p role="status" data-pref-from-keys>Set to Only my nodes because one of your API keys didn't allow other people's nodes. Change it here.</p>{{end}}
<form class="form" method="post" action="/account/nodes/pref"><input type="hidden" name="form" value="where"><fieldset class="field"><legend class="sr-only">Where your chats and API requests run</legend>
<label class="check"><input type="radio" name="pref" value="any"{{if eq .Account.NodePref "any"}} checked{{end}}><span>Any node</span></label>
<label class="check"><input type="radio" name="pref" value=""{{if eq .Account.NodePref ""}} checked{{end}}><span>My nodes first, then any</span></label>
<label class="check"><input type="radio" name="pref" value="only"{{if eq .Account.NodePref "only"}} checked{{end}}{{if not .OwnNodes}} aria-describedby="only-warning"{{end}}><span>Only my nodes</span></label>
{{if not .OwnNodes}}<p class="hint" id="only-warning" data-only-warning>{{if eq .Account.NodePref "only"}}<strong>{{if .NodeTotal}}None of your nodes counts as yours here, so your requests cannot be answered.{{else}}You have no nodes, so your requests cannot be answered.{{end}}</strong>
{{else}}With Only my nodes, your requests would not be answered: {{if .NodeTotal}}none of your nodes counts as yours here{{else}}you have no nodes{{end}}.{{end}}</p>{{end}}</fieldset>
<div class="actions"><button class="btn ghost">Save</button></div></form>
<p class="hint">For your chats and all your API keys, with or without tools. Anything that looks like personal data goes only to your own nodes.</p>
<p class="hint" data-my-nodes>“My nodes” are the installer nodes on the <a href="/account#nodes">Contribute tab</a> that you added with a token, or linked with a code and confirmed as your machine{{if .OwnNodes}} (you have {{.OwnNodes}}){{end}}; a request waits for one that is online.
BOINC computers do not count{{if .Hosts}}, yours neither{{end}}: BOINC says whose computer a task runs on, and the gateway cannot check that, so they get your requests only as any other volunteer's node would.</p></div>
<div class="card" id="keys"><h3>API keys</h3>
{{if .Account.Keys}}<div class="table-wrap"><table>{{range .Account.Keys}}<tr><td><code>{{.Prefix}}…</code></td><td class="mut">{{day .Created}}</td>
<td class="end"><form method="post" action="/account/keys/revoke"><input type="hidden" name="prefix" value="{{.Prefix}}">
<button class="btn ghost">Revoke</button></form></td></tr>{{end}}</table></div>{{else}}<p class="mut">No keys yet.</p>{{end}}
{{if lt (len .Account.Keys) .MaxKeys}}<form class="form" method="post" action="/account/keys"><input type="hidden" name="once" value="{{.Once}}">
<div class="actions"><button class="btn secondary">Create a key</button></div></form>
{{else}}<p>You have {{len .Account.Keys}} of {{.MaxKeys}} keys. Revoke one to create another.</p>{{end}}
<p class="mut small">For any OpenAI-compatible client, such as opencode: <a href="/use/api/">API and opencode</a>. Answers from volunteers' machines
are not checked, so approve every command an agent runs.</p></div></section>
{{else if eq .Tab "account"}}<section aria-labelledby="you-title"><h2 id="you-title" class="sr-only">Your account's settings</h2>
<div class="card" id="username-card"><h3>Username</h3>
<form class="form" method="post" action="/account/username"><div class="field"><label for="username" class="sr-only">Username</label>
<div class="row"><input id="username" name="username" maxlength="32" autocomplete="nickname" value="{{if .TriedName}}{{.TriedName}}{{else}}{{.Account.Username}}{{end}}">
<button class="btn ghost">Save</button></div>
<p class="hint">{{if .Account.Username}}You appear as <strong>{{.Account.Username}}</strong> on the <a href="/network/">leaderboard</a>, in the BOINC-format statistics and on the proof pages' tasks your machines served.
{{else}}You are anonymous: your credit counts in the totals only. A username is public: on the <a href="/network/">leaderboard</a>, in the statistics and on the proof pages.{{end}}</p></div></form></div>
{{template "contact" .}}
<div class="card" id="sign-in"><h3>Sign-in and linked accounts</h3>
<div class="table-wrap"><table><tr><th>Account</th><th>What it is for</th><th></th></tr>
<tr data-sign-in><td><strong>{{.SignInBy}}</strong></td><td>Signing in to AIs@home and the chat</td><td></td></tr>
{{range $c := .Connectors}}{{range .Links}}<tr data-linked-user="{{.User}}"><td><strong>{{$c.Name}} user {{.User}}</strong></td>
<td>Your {{$c.Name}} computers and their credit at {{$c.Name}}. It has its own login; the attach command is on the <a href="/account#connector-{{$c.ID}}">Contribute tab</a>.</td>
<td class="end"><a href="{{$c.AttachURL}}">Open the {{$c.Name}} site</a></td></tr>{{end}}{{end}}</table></div></div>
<form method="post" action="/account/logout"><button class="btn ghost">Sign out</button></form></section>
{{else}}<section aria-labelledby="contribute-title"><h2 id="contribute-title" class="sr-only">Contribute</h2>
<p class="card moved" id="use" role="status">Today's usage and the chat are on the <a href="/account?tab=use#use">Use tab</a>.</p>
<p class="card moved" id="keys" role="status">Your API keys are on the <a href="/account?tab=use#keys">Use tab</a>.</p>
<p class="card moved" id="routing" role="status">Where your requests run is on the <a href="/account?tab=use#routing">Use tab</a>.</p>
<p class="card moved" id="username-card" role="status">Your username is on the <a href="/account?tab=account#username-card">Account tab</a>.</p>
<p class="card moved" id="contact" role="status">Email notices are on the <a href="/account?tab=account#contact">Account tab</a>.</p>
{{template "terms-banner" .}}{{if .ServeAsk}}{{template "serve" .}}{{end}}
{{if or .NodeTotal .CreditTotal}}<div class="card sum" id="summary">{{if .NodeTotal}}<div><p class="sum-nodes" data-nodes-working="{{.NodeWorking}}/{{.NodeTotal}}">{{summary .NodeWorking .NodeTotal}}</p>
<p class="sum-speed" data-nodes-speed{{if not .NodeSpeed}} hidden{{end}}>Together about <strong data-speed-sum>{{.NodeSpeed}}</strong>: the working nodes' average speeds, added up.</p></div>{{end}}
{{if .CreditTotal}}<dl class="stats"><div><dt>Credit today</dt><dd>{{.CreditToday}}</dd></div><div><dt>Credit in total</dt><dd>{{.CreditTotal}}</dd></div>
<div><dt>Recent average a day</dt><dd>{{.CreditRAC}}</dd></div></dl>{{end}}</div>{{end}}
{{template "nodes" .}}
{{if not .ServeAsk}}{{template "serve" .}}{{end}}
{{template "connectors" .}}</section>
{{end}}
{{end}}
{{if or .NewKey .NewNode}}<script>`+secretScript+`</script>
{{else if .SignedIn}}{{if .Copy}}<script>`+copyScript+`</script>{{end}}{{if ne .Account.Status "active"}}<form method="post" action="/account/logout"><button class="btn ghost">Sign out</button></form>{{end}}{{end}}
{{template "bottom" .}}
{{define "contact"}}<div class="card" id="contact"><div class="card-head"><h3>Email notices</h3>{{if .ContactAddress}}<span class="badge on">On</span>{{else}}<span class="badge off">Off</span>{{end}}</div>
{{if .ContactAddress}}<p>We may email <strong class="addr">{{.ContactAddress}}</strong> about important changes and outages, and about nothing else.
You agreed on {{day .ContactSince}}{{with .ContactFrom}} (the address is from {{.}}){{end}}.</p>
<form method="post" action="/account/contact/off"><button class="btn ghost">Turn off and delete the address</button></form>
{{else}}<p>Off: we keep no email address for this account.</p>
{{with .ContactNone}}<p class="mut" role="status">{{.}}</p>{{end}}
{{if eq .ContactWay "email"}}<form class="form" method="post" action="/account/contact/email"><div class="field"><label for="contact-email">To turn it on, type the address you sign in with</label>
<div class="row"><input id="contact-email" type="email" name="email" required autocomplete="email" maxlength="254"><button class="btn secondary">Turn on</button></div>
<p class="hint">We check it against the keyed hash we keep for signing in, then keep the address itself for these notices.</p></div></form>
{{else if .ContactWay}}<form method="post" action="/account/contact/connect"><button class="btn secondary">Connect email</button></form>
<p class="hint">Takes you to {{if eq .ContactWay "github"}}GitHub{{else}}Google{{end}} to share your email address; we keep it only if it is verified there.</p>
{{else}}<p class="mut">Not available for this account.</p>{{end}}{{end}}
<p class="mut small">Never shown publicly and never sent to nodes. Turning it off deletes the address at once.
See <a href="/about/privacy/">Privacy</a>.</p></div>{{end}}
{{define "nodes"}}<div class="card" id="nodes"><h3>Your nodes</h3>
<p class="mut">A node is a computer whose GPU serves the network under your account, through our installer or through BOINC. <a href="/node/">Run a node</a>.{{if .CreditTotal}} <a href="/node/credit/">How credit works</a>.{{end}}</p>
{{if .Unconfirmed}}<p class="card confirm" id="nodes-unconfirmed" role="status"><strong>{{if eq .Unconfirmed 1}}A node you linked with a code waits{{else}}{{.Unconfirmed}} nodes you linked with a code wait{{end}} for you to confirm that {{if eq .Unconfirmed 1}}it is your machine{{else}}they are your machines{{end}}</strong>
(below). Until then {{if eq .Unconfirmed 1}}it gets{{else}}they get{{end}} none of your personal data.</p>{{end}}
{{template "held-hosts" .}}
{{if .NodeTotal}}<div class="table-wrap"><table class="nodes"><tr class="node-head"><th>Node</th><th>Status</th><th>Working on now</th><th>Speed</th><th class="num">Credit today</th><th class="num">Credit total</th></tr>
{{range .Nodes}}<tr class="node-main" data-node-id="{{.ID}}" data-live-row="{{.ID}}"><td>{{if .Name}}{{.Name}}{{else}}Node{{end}}<span class="sub">Installer{{if .Version}}, version <code>{{.Version}}</code>{{else if .Protocol}}, version unknown{{end}}</span>{{if .Test}}<span class="sub" data-node-test>Test node: earns no credit</span>{{end}}</td>
{{template "live" .Live}}<td class="num" data-label="Today">{{.CreditToday}}</td><td class="num" data-label="Total">{{.CreditTotal}}</td></tr>
<tr class="node-now" data-node-now="{{.ID}}"><td colspan="6">{{if .Unconfirmed}}<span class="confirm" data-node-confirm><strong>Linked with a code: is this your machine?</strong> Until you confirm it,
it is not one of your own nodes: it gets none of your personal data, and your own requests reach it only as they would a stranger's node.
<form method="post" action="/account/nodes/confirm"><input type="hidden" name="id" value="{{.ID}}"><button class="btn secondary sm">This is my machine</button></form>
If you did not set it up yourself, delete it.</span>{{end}}
<details class="node-details"><summary>Details<span class="sr-only"> of {{if .Name}}{{.Name}}{{else}}this node{{end}}</span></summary>
<span class="mut small" data-node-details>Id <code>{{.ID}}</code>, added {{day .Created}}{{with .Speed}}; average speed {{.}}{{end}}{{with .Chat}}; serves {{.}}{{end}}</span>
{{if .Confirmed}}<span class="mut small" data-node-confirmed>Linked with a code; you confirmed it as your machine on {{day .Confirmed}}.</span>{{end}}
{{if .Protocol}}<span data-node-work><span class="mut">Working on now:</span> {{if .Work}}{{range $i, $w := .Work}}{{if $i}}; {{end}}{{if .Href}}<a href="{{.Href}}">{{.Text}}</a>{{else}}{{.Text}}{{end}}{{with .Detail}} <span class="mut">({{.}})</span>{{end}}{{end}}{{else}}nothing{{end}}</span>{{end}}
<details class="confirm-delete"><summary class="btn danger sm">Delete</summary><form method="post" action="/account/nodes/revoke"><input type="hidden" name="id" value="{{.ID}}">
<span class="small">Its token stops working at once.</span> <button class="btn danger sm">Delete this node</button></form></details></details></td></tr>{{end}}
{{range .Hosts}}<tr class="node-main" data-host="{{.Connector}}:{{.Host}}" data-live-row="{{.Connector}}:{{.Host}}"><td>{{.Name}}<span class="sub">{{.Attached}}</span></td>
{{template "live" .Live}}<td class="num" data-label="Today">{{.CreditToday}}</td><td class="num" data-label="Total">{{.CreditTotal}}</td></tr>
<tr class="node-now" data-host-now="{{.Connector}}:{{.Host}}"><td colspan="6"><details class="node-details"><summary>Details<span class="sr-only"> of {{.Name}}</span></summary>
{{if .Tasks}}<div class="table-wrap" data-tasks><table><tr><th>{{.Via}} task</th><th>State</th><th>Started (UTC)</th><th class="num">Served</th><th class="num">Answers</th><th class="num">Credit</th></tr>
{{range .Tasks}}{{template "pilot-row" .}}{{end}}</table></div>{{else}}<span class="mut small">None of your latest {{.Via}} tasks ran on it.</span>{{end}}
<span class="mut small" data-pilot-credit-hint>A {{.Via}} task runs your GPU as a node until it ends. Its credit is final {{.CreditHold}} after that: {{.Via}} grants it then, and it counts in your credit here and, if you set a username, on the leaderboard.</span></details></td></tr>{{end}}</table></div>
<p class="hint"><span data-live-state role="status">As of this page load.</span>{{if .Live}} <span data-live-how>Status, work and speed refresh every 15 seconds while this tab is in view; credit and Details at a reload.</span>{{end}}
Speed is a node's average output tokens per second over its last answers (at most 50; for a BOINC computer, those of its running task), as the gateway timed them: an average, not a live meter.
Requests from people show only as a count of chat or API requests: never what was asked or answered, nor who asked. The credit of a BOINC computer counts its tasks once their credit is final.</p>
{{if not .ProbationEnd.IsZero}}<p class="hint">Probation (chats only, no agents) until {{day .ProbationEnd}}.</p>{{end}}
{{else}}<p class="mut">No nodes yet.</p>{{end}}
{{if eq .Account.Status "active"}}{{if .NodesClosed}}<p class="mut">New nodes are not being accepted right now.</p>
{{else if ge (len .Nodes) .MaxNodes}}<p>You have {{len .Nodes}} of {{.MaxNodes}} nodes. Delete one to add another.</p>
{{else if .NetworkFull}}<p class="mut">The network is full for now: no new nodes are being added.</p>
{{else}}<form class="form" method="post" action="/account/nodes"><input type="hidden" name="once" value="{{.NodeOnce}}">
<div class="field"><label for="nodename">Name for a new installer node (optional, only you see it)</label>
<div class="row"><input id="nodename" name="name" maxlength="40"><button class="btn secondary">Add a node</button></div></div>
{{template "terms-on-create" .}}</form>{{end}}{{end}}</div>{{end}}
{{define "live"}}<td data-live-status><span class="badge {{.Badge}}">{{.Status}}</span>{{with .Note}}<span class="sub">{{.}}</span>{{end}}</td>
<td class="live-work" data-live-work data-label="Working on now">{{if not .Connected}}—{{else if or .Science .People}}{{range $i, $w := .Science}}{{if $i}}; {{end}}{{if .Href}}<a href="{{.Href}}">{{.Text}}</a>{{else}}{{.Text}}{{end}}{{with .Detail}} <span class="mut">({{.}})</span>{{end}}{{end}}{{if and .Science .People}}; {{end}}{{.People}}{{else}}Nothing{{end}}</td>
<td class="live-speed" data-live-speed data-label="Speed">{{if and .Connected .Speed}}{{.Speed}}{{else}}—{{end}}</td>{{end}}
{{define "pilots-will-serve"}}<p class="hint" data-pilots-will-serve>Your {{.Name}} tasks will serve {{if not .PilotsChat}}science only for now, whatever you choose
under What your nodes serve.{{else if .Chat}}science, chat and API, as you chose for your nodes; you can change it at any time.{{else}}science
only, as your nodes do; you can change it at any time.{{end}}</p>{{end}}
{{define "link-line"}}Linked to {{.C.Name}} user <strong>{{.L.User}}</strong>{{if .L.Claimed}} (claimed){{end}}.{{if and .L.NoChat .C.PilotsChat}} <span data-link-science-only>Its tasks serve science only for now, whatever you choose.</span>{{end}}{{end}}
{{define "connector-links"}}{{$c := .C}}{{$setUp := .C.SetUp}}{{range $c.Links}}<div class="link" data-link-user="{{.User}}">{{if not $setUp}}<p>{{template "link-line" (linkView $c .)}}</p>{{end}}
{{if .Key}}{{if .Command}}<p>To attach a computer with {{$c.Name}} installed, run:</p>
<code class="key" id="attach-{{$c.ID}}:{{.User}}" data-attach-command>{{.Command}}</code>{{else}}<p>To attach a computer, add the project <code>{{$c.AttachURL}}</code> with this key:</p>
<code class="key" id="attach-{{$c.ID}}:{{.User}}" data-attach-key>{{.Key}}</code>{{end}}
<div class="actions"><button type="button" class="btn secondary sm" data-copy="attach-{{$c.ID}}:{{.User}}" hidden>Copy</button><span class="mut small" role="status" aria-live="polite"></span></div>
<p class="hint">The key in it can only attach computers to this {{$c.Name}} account. Keep it to yourself anyway.</p>
<p class="hint" data-first-download>The first task on a computer downloads the app and the model, about 15 GB, once (a 24 GB card can get both
tiers' models). While it downloads, it can look stuck for 5 to 30 minutes, depending on your connection. Later tasks start in about a minute. <a href="/node/credit/#what-runs-on-my-machine">What runs on my machine</a>.</p>{{end}}
{{if .Password}}<div class="card accent" role="status" data-boinc-password><p>Your {{$c.Name}} password: <code class="key" data-password>{{.Password}}</code>
Your login: <code>{{.Login}}</code>. This page shows it once; we do not keep it.</p>
<p>Sign in at <a href="{{$c.AttachURL}}">{{$c.AttachURL}}</a>, then change your password or email in your {{$c.Name}} account settings.</p></div>
{{else if .Private}}<div class="card" role="note" data-private-address><p><strong>This {{$c.Name}} account uses a private address, so credit won't join your other {{$c.Name}} projects.</strong>
Its login is <code data-login>{{.Login}}</code>, which receives no mail. To give it the email of your other {{$c.Name}} projects:</p>
<ol><li>{{if .CanShowPassword}}Show your {{$c.Name}} password with the button below.{{else}}Have the password you chose when you made the account at hand.{{end}}</li>
<li>Sign in at <a href="{{$c.AttachURL}}">{{$c.AttachURL}}</a> with that login and password.</li>
<li>Change the email address in your {{$c.Name}} account settings.</li>
<li>Back here, update the key below with your new email and the password, so the attach command stays right.</li></ol>
{{if and .CanShowPassword (not $c.Pending)}}<form method="post" action="/account/connectors/{{$c.ID}}/password" data-show-password><input type="hidden" name="user" value="{{.User}}"><button class="btn secondary sm">Show my {{$c.Name}} password</button></form>{{end}}</div>
{{else if .Created}}<p class="mut small" data-own-email>This {{$c.Name}} account uses your own email address{{if .CanShowPassword}}, with a password we made for you (below);
{{$c.Name}}'s own password reset works for it too{{end}}.</p>
{{if and .CanShowPassword (not $c.Pending)}}<form class="form" method="post" action="/account/connectors/{{$c.ID}}/password" data-show-password><input type="hidden" name="user" value="{{.User}}">
<div class="field"><label for="show-email-{{$c.ID}}-{{.User}}">Its email address ({{$c.Name}} checks the password against it; we do not keep it)</label>
<div class="row"><input id="show-email-{{$c.ID}}-{{.User}}" type="email" name="email" value="{{$c.Email}}" required maxlength="254" autocomplete="email"><button class="btn secondary sm">Show my {{$c.Name}} password</button></div></div></form>{{end}}{{end}}
{{if .Claimed}}<p class="mut small" data-account-key-login>You can log in to the {{$c.Name}} site with your account key in place of a password.</p>{{end}}</div>{{end}}{{end}}
{{define "connector-claim"}}{{$c := .C}}{{if not $c.Pending}}<details class="more" id="claim-{{$c.ID}}"{{if $c.ClaimOpen}} open{{end}}><summary>{{if $c.Links}}Changed your {{$c.Name}} password or email? Update the key{{else}}Already have a {{$c.Name}} account? Claim it{{end}}</summary>
<form class="form" method="post" action="/account/connectors/{{$c.ID}}/claim" data-claim-password><input type="hidden" name="way" value="password">
<p>{{if $c.Taken}}<strong data-email-taken>Our {{$c.Name}} project already has an account with that email.</strong> If it is yours, link it with its password.
{{else if $c.Links}}Changed your email or password at {{$c.Name}}? Type the new ones.{{else}}Link it with its email and password.{{end}} {{$c.Name}} checks them; we keep neither.</p>
<div class="field"><label for="claim-email-{{$c.ID}}">Email at {{$c.Name}}</label>
<input id="claim-email-{{$c.ID}}" type="email" name="email" value="{{$c.Email}}" required maxlength="254" autocomplete="email"></div>
<div class="field"><label for="claim-pw-{{$c.ID}}">{{$c.Name}} password</label>
<div class="row"><input id="claim-pw-{{$c.ID}}" type="password" name="password" required maxlength="128" autocomplete="current-password"><button class="btn secondary">{{if $c.Links}}Update{{else}}Link{{end}}</button></div></div></form>
<p class="mut small">Or with your {{$c.Name}} account key:</p>
<form class="form" method="post" action="/account/connectors/{{$c.ID}}/claim">
<p>{{if $c.Links}}A new password or email at {{$c.Name}} changes the key in the command above. Paste your{{else}}Machines that already crunch for AIs@home on {{$c.Name}} keep their work under an unclaimed account until you claim it. Paste your{{end}}
{{$c.Name}} account key{{if $c.KeyURL}} from <a href="{{$c.KeyURL}}">this page</a> (signed in to {{$c.Name}}){{end}}: the
key at the top, 32 letters and digits, <strong>not</strong> the weak key below it. {{$c.Name}} checks it, and we keep it only until then.</p>
<div class="field"><label for="claim-key-{{$c.ID}}">{{$c.Name}} account key</label>
<div class="row"><input id="claim-key-{{$c.ID}}" type="password" name="key" required maxlength="64" autocomplete="off" spellcheck="false"><button class="btn secondary">{{if $c.Links}}Update{{else}}Claim{{end}}</button></div></div>{{if not $c.Links}}{{template "pilots-will-serve" (willServe $c.Name .ServesChat $c.PilotsChat)}}{{end}}</form></details>{{end}}{{end}}
{{define "connector-intro"}}<p class="mut{{if .C.SetUp}} small{{end}}">Your GPU can serve through the {{.C.Name}} client too: a {{.C.Name}} task runs your GPU as a node. The tasks serve what you
chose under What your nodes serve (now: <span data-pilots-serve>{{if and .ServesChat .C.PilotsChat}}science, chat and API{{else}}science only{{end}}</span>) and earn {{.C.Name}} credit.{{if not .C.PilotsChat}} <span data-pilots-science-only>For now they serve science only, whatever you choose.</span>{{end}}</p>{{end}}
{{define "connectors"}}{{range $c := .Connectors}}{{$v := connectorView $c $.ServesChat}}<div class="card" id="connector-{{$c.ID}}">
{{if $c.SetUp}}<div class="card-head"><h3>{{$c.Name}}</h3><span class="badge on">Set up</span></div>
<p data-connector-set-up>{{$c.Name}} is set up. {{range $c.Links}}{{template "link-line" (linkView $c .)}} {{end}}</p>
{{else}}<h3>{{$c.Name}}</h3>{{template "connector-intro" $v}}{{template "connector-links" $v}}{{end}}
{{with $c.Pending}}<p role="status" data-request-pending="{{.Kind}}"><span class="badge busy">Waiting</span> {{$c.Name}} is {{.What}} (asked {{.Since.Format "15:04 UTC"}}).
Reload this page in a few seconds.</p>{{end}}
{{with $c.Failed}}<p role="alert" data-request-failed="{{.Kind}}"><span class="badge off">Did not work</span> {{.What}}: {{.Error}}.</p>{{end}}
{{if and (not $c.Pending) (not $c.Links)}}{{if $c.Checking}}<form class="form" method="post" action="/account/connectors/{{$c.ID}}/run" data-address-check><h4>Run on {{$c.Name}}: confirm your email</h4>
{{if $c.CheckFailed}}<p role="alert" data-check-failed><span class="badge off">Did not work</span> We could not send a code to <strong data-checking>{{$c.Checking}}</strong>.
Check the address and use another one, or try again in a few minutes.</p>{{else}}<p>We sent a code to <strong data-checking>{{$c.Checking}}</strong>. Type it here to make your {{$c.Name}} account with that address; it works for 10 minutes.</p>{{end}}
<div class="field"><label for="check-code-{{$c.ID}}">Code from the email</label>
<div class="row"><input id="check-code-{{$c.ID}}" name="code" required inputmode="numeric" autocomplete="one-time-code" maxlength="6"><button class="btn">Confirm</button></div></div>
<div class="actions"><button class="btn ghost sm" name="cancel" value="1" formnovalidate>Use another address</button></div></form>
{{else}}<form class="form" method="post" action="/account/connectors/{{$c.ID}}/run" data-run-form><h4>Run on {{$c.Name}}</h4>
<p>We make a {{$c.Name}} account for you and show you how to attach your machine.</p>
<div class="field"><label for="run-email-{{$c.ID}}">Email address</label>
<input id="run-email-{{$c.ID}}" type="email" name="email" value="{{$c.Email}}" required maxlength="254" autocomplete="email">
<p class="hint" data-email-note>Our {{$c.Name}} project will have this email. Use the same email as your other {{$c.Name}} projects so your credit adds up.
{{if $c.CanMail}}{{if $c.Email}}For another address, we{{else if eq $c.SignInWay "email"}}The address you sign in with works at once; for another, we{{else}}We{{end}} email a code first, to check it is yours.
{{else if $c.Email}}We can only use an address we know is yours, such as this one.{{else if eq $c.SignInWay "email"}}We can only use an address we know is yours: the one you sign in with.
{{else}}We can only use an address we know is yours: turn on email notices on the <a href="/account?tab=account#contact">Account tab</a> first (the address comes verified from your sign-in).{{end}}</p></div>
<div class="field"><label for="run-name-{{$c.ID}}">Display name (public in {{$c.Name}}'s statistics; empty: a made-up one)</label>
<input id="run-name-{{$c.ID}}" name="name" maxlength="40"></div>
<div class="field"><label for="run-pw-{{$c.ID}}">Password for the {{$c.Name}} site and BOINC Manager (optional, 8 or more characters)</label>
<input id="run-pw-{{$c.ID}}" type="password" name="password" maxlength="128" autocomplete="new-password">
<p class="hint" data-password-note>Only {{$c.Name}} keeps it, as a hash; we keep nothing. Without one, we make one for you: this page can show it,
and {{$c.Name}}'s own password reset works too, since the account has your email.</p></div>
{{with $c.TermsURL}}<label class="check" data-connector-terms><input type="checkbox" name="terms" value="{{.}}" required><span>I accept the
<a href="{{.}}">{{$c.Name}} project's terms of use</a>.</span></label>{{end}}
{{template "pilots-will-serve" (willServe $c.Name $.ServesChat $c.PilotsChat)}}<div class="actions"><button class="btn">Run on {{$c.Name}}</button></div></form>{{end}}{{end}}
{{if $c.SetUp}}<details class="manage" data-connector-manage{{if $c.ManageOpen}} open{{end}}><summary>Add a computer: attach command, password and key</summary>
{{template "connector-intro" $v}}{{template "connector-links" $v}}{{template "connector-claim" $v}}</details>
{{else}}{{template "connector-claim" $v}}{{if $c.Links}}<p class="mut" data-no-tasks>No {{$c.Name}} task has run yet. When the first one has, your computer shows under Your nodes.</p>{{end}}{{end}}
{{if $c.SetUp}}<details class="credit-note" data-credit-note><summary>Why does the {{$c.Name}} site show a different total?</summary>
<p class="small">This page counts every node under your account, installer nodes too. The {{$c.Name}} site counts only your {{$c.Name}} computers{{with $c.HostsCredit}}: <strong>{{.}}</strong> credit here{{end}}.
A task's credit is the same number in both places once it is final. The totals can still differ: a task that failed on your computer after it served
counts here and not there, and {{$c.Name}} adds a task's credit when it comes back. <a href="/node/credit/">How credit works</a></p></details>{{end}}
</div>{{end}}{{end}}
{{define "held-hosts"}}{{range .HeldHosts}}<p role="alert" data-held-host="{{.Kind}}-{{.ID}}"><span class="badge off">Held</span> {{.What}} gets no new tasks
{{.Until}}: {{.Why}}. A task that starts on it meanwhile stops at once and earns no credit, and the task that was stopped earns none
either. If you think this is a mistake, write to contact@aisathome.org.</p>{{end}}{{end}}
{{define "pilot-row"}}<tr data-pilot-id="{{.ID}}"><td><code>{{.ID}}</code></td><td><span class="badge">{{.State}}</span></td>
<td class="mut">{{.Started.Format "2006-01-02 15:04"}}</td><td class="num">{{.Served}}</td><td class="num">{{num .Requests}}</td>
<td class="num">{{if .Withheld}}<span class="mut" data-withheld>withheld</span>{{else}}{{.Credit}}{{if not .Final}} <span class="mut small">pending</span>{{end}}{{end}}</td></tr>{{end}}
{{define "secret"}}<h1 id="secret-title">{{.Title}}</h1>
<div class="card accent"><p><strong>You will not see this again.</strong> Copy it now and keep it somewhere safe: only a hash
of it is stored, so nobody can show it to you later.</p>
<code class="key" id="secret">{{.Secret}}</code>
<div class="actions"><button type="button" class="btn secondary" id="copy" hidden>Copy</button>
<span id="copied" class="mut small" role="status" aria-live="polite"></span></div>
<noscript><p class="mut small">Select the text above and copy it.</p></noscript></div>{{end}}`+accountChatRulesTmpl)

// secretScript runs the Copy button of a new key or node token. Only the page that shows one
// has it, and its CSP allows it by hash. Without a script the button stays hidden and the token is selectable
// text; without the clipboard API (or permission) it selects the token and tries the older
// copy command, else asks the user to press Ctrl+C.
const secretScript = `(function(){var b=document.getElementById("copy"),k=document.getElementById("secret"),s=document.getElementById("copied");` +
	`if(!b||!k)return;b.hidden=false;b.focus();` +
	`function sel(){var r=document.createRange();r.selectNodeContents(k);var w=getSelection();w.removeAllRanges();w.addRange(r)}` +
	`function manual(){sel();var ok=false;try{ok=document.execCommand("copy")}catch(e){}s.textContent=ok?"Copied.":"Selected: press Ctrl+C to copy."}` +
	`b.addEventListener("click",function(){s.textContent="";if(navigator.clipboard&&window.isSecureContext){` +
	`navigator.clipboard.writeText(k.textContent.trim()).then(function(){s.textContent="Copied."},manual)}else{manual()}})})()`

// secretScriptSrc allows secretScript, and no other script, on the page that shows a secret.
var secretScriptSrc = func() string {
	sum := sha256.Sum256([]byte(secretScript))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}()

// copyScript runs the Copy buttons of the attach commands ([data-copy] names the element to copy). Only a
// page that shows one has it, allowed by hash. Without a script the buttons stay hidden and the command is
// selectable text.
const copyScript = `(function(){document.querySelectorAll("[data-copy]").forEach(function(b){var k=document.getElementById(b.getAttribute("data-copy")),` +
	`s=b.nextElementSibling;if(!k||!s)return;b.hidden=false;` +
	`function manual(){var r=document.createRange();r.selectNodeContents(k);var w=getSelection();w.removeAllRanges();w.addRange(r);` +
	`var ok=false;try{ok=document.execCommand("copy")}catch(e){}s.textContent=ok?"Copied.":"Selected: press Ctrl+C to copy."}` +
	`b.addEventListener("click",function(){s.textContent="";if(navigator.clipboard&&window.isSecureContext){` +
	`navigator.clipboard.writeText(k.textContent.trim()).then(function(){s.textContent="Copied."},manual)}else{manual()}})})})()`

var copyScriptSrc = func() string {
	sum := sha256.Sum256([]byte(copyScript))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}()

// accountStyle is the account page's own addition to the shared style (page.go): the two live columns of
// table.nodes (td.live-work, td.live-speed) and the summary's speed line. On a narrow screen the two are
// lines of their own under the node's figures, with their labels.
const accountStyle = template.HTML(`<style>table.nodes th:first-child{width:24%}table.nodes th:nth-child(3){width:29%}table.nodes td.live-work{overflow-wrap:anywhere}table.nodes td.live-speed{white-space:nowrap}
.sum-speed{margin:.3rem 0 0;font-size:.9rem;color:var(--mut)}
@media (max-width:36rem){table.nodes tr.node-main>td.live-work,table.nodes tr.node-main>td.live-speed{grid-column:1/-1;order:2;font-size:.9rem}
table.nodes tr.node-main>td.live-work::before,table.nodes tr.node-main>td.live-speed::before{content:attr(data-label) ": ";color:var(--mut)}}
</style>
`)

// accountLiveTag loads the refresh of the table of nodes (assets/account-live.js). The file is served
// by this gateway under a name with its content hash; the page's CSP names exactly that URL.
var accountLiveTag = template.HTML(`<script src="` + assetURL("account-live.js") + `" defer></script>
`)

// fmtCount writes a count for people, with thousands separators: 5,000,000.
func fmtCount(n any) string {
	var v int64
	switch x := n.(type) {
	case int:
		v = int64(x)
	case int64:
		v = x
	}
	neg := v < 0
	if neg {
		v = -v
	}
	s := strconv.FormatInt(v, 10)
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// navigation reports whether a request is a page load in a browser (rather than a script's
// fetch or a websocket). Browsers send Sec-Fetch-Mode; without it, Accept decides.
func navigation(r *http.Request) bool {
	if m := r.Header.Get("Sec-Fetch-Mode"); m != "" {
		return m == "navigate"
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}
