// HTTP routes, request authentication, model discovery, and chat admission.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/aisathome/aisathome/gateway/internal/guard"
	"github.com/aisathome/aisathome/gateway/internal/privacy"
	"github.com/aisathome/aisathome/gateway/internal/routes"
	"github.com/aisathome/aisathome/protocol"
)

// Request bodies: at most maxBody each, bodyBudget reserved across all requests at once
// (decoded JSON takes a few times more), and read within bodyReadTimeout.
const (
	maxBody         = 8 << 20
	bodyBudget      = 64 << 20
	bodyReadTimeout = 30 * time.Second
)

// reserveBody admits a request body of size bytes for user: at most maxBody in flight per
// user (so one user cannot fill the shared budget with stalled uploads), and bodyBudget across
// everyone. status is 429 when the user is over their share, 503 when the gateway is full.
func (g *Gateway) reserveBody(user string, size int64) (release func(), status int) {
	g.bodyMu.Lock()
	defer g.bodyMu.Unlock()
	if g.bodyBy[user]+size > maxBody {
		return nil, http.StatusTooManyRequests
	}
	if g.bodies.Load()+size > bodyBudget {
		return nil, http.StatusServiceUnavailable
	}
	g.bodies.Add(size)
	g.bodyBy[user] += size
	return func() {
		g.bodyMu.Lock()
		defer g.bodyMu.Unlock()
		g.bodies.Add(-size)
		if g.bodyBy[user] -= size; g.bodyBy[user] <= 0 {
			delete(g.bodyBy, user)
		}
	}, 0
}

// Handler returns the HTTP routes: the route table (internal/routes), with every route's policy.
func (g *Gateway) Handler() http.Handler {
	rt := routes.New(routes.Checks{Session: g.session, SameOrigin: g.sameOrigin, Form: smallForm,
		Refuse: routes.RedirectTo(g.acfg.PublicURL + "/account")})
	rt.Handle("POST /v1/chat/completions", routes.APIKey, g.handleChat)
	rt.Handle("GET /v1/models", routes.APIKey, g.handleModels)
	rt.Handle("GET /v1/node/connect", routes.Node, g.handleNodeConnect)
	rt.Handle("GET /v1/node/release", routes.Open, g.handleNodeRelease)
	rt.Handle("GET /v1/stats", routes.Open, g.handleStats)
	rt.Handle("GET /v1/stats/credit", routes.Open, g.handleCreditStats)
	rt.Handle("GET /v1/stats/history", routes.Open, g.handleHistory)
	rt.Handle("GET /v1/stats/pressure", routes.Open, g.handlePressure)
	rt.Handle("POST /v1/projects/{id}/status", routes.ProjectKey, g.handleStatusPost)
	rt.Handle("GET /v1/projects/{id}/status", routes.ProjectKey, g.handleStatusGet)
	rt.Handle("POST /v1/projects/{id}/runner-metrics", routes.ProjectKey, g.handleRunnerMetrics)
	rt.Handle("GET /v1/projects/{id}/queue", routes.Open, g.handlePublicQueue)
	g.sciAPI.routes(rt)
	g.connectorRoutes(rt)
	rt.Handle("GET /stats/{$}", routes.Open, handleExportIndex)
	rt.Handle("GET /stats/{file}", routes.Open, g.handleExport)
	if g.accounts != nil {
		g.accountRoutes(rt)
		rt.Handle("GET /v1/account/settings", routes.APIKey, g.handleAccountSettings)
		rt.Handle("PATCH /v1/account/settings", routes.APIKey, g.handleAccountSettings)
	}
	rt.Handle("GET /healthz", routes.Open, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	return rt
}

type frontendCtx struct{}

// FrontendHandler serves the same API on the private listener for the trusted front end
// (Config.FrontendAddr). Only requests that arrive here may use forward_users keys.
func (g *Gateway) FrontendHandler() http.Handler {
	h := g.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), frontendCtx{}, true)))
	})
}

func (g *Gateway) user(r *http.Request) (string, bool) {
	k, _, ok := g.authenticate(r)
	return k.User, ok
}

// authenticate resolves the request's API key: configured keys first, then keys that accounts
// created themselves. accountID is set for the latter. Every endpoint uses this, so a key works
// the same everywhere.
func (g *Gateway) authenticate(r *http.Request) (info KeyInfo, accountID string, ok bool) {
	key := bearer(r)
	if p := g.project(key); p != nil { // a science project's key (project.go)
		info = p.info()
		info.Project = p.ID
		return info, "", true
	}
	if info, ok = g.keys.Load().Lookup(r.Context(), key); ok {
		if info.ForwardUsers && r.Context().Value(frontendCtx{}) == nil {
			return KeyInfo{}, "", false // front-end keys work only on the private listener
		}
		return info, "", true
	}
	if g.accounts != nil {
		var agents bool
		if accountID, agents, ok = g.accounts.keyAccount(key); ok {
			info = g.accountInfo(accountID)
			info.VolunteerAgents = agents
			return info, accountID, true
		}
	}
	return KeyInfo{}, "", false
}

func bearer(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

// minAdvertisedCtx: smaller announced contexts do not lower what /v1/models advertises.
const minAdvertisedCtx = 8192

func (g *Gateway) handleModels(w http.ResponseWriter, r *http.Request) {
	if _, ok := g.user(r); !ok {
		apiError(w, http.StatusUnauthorized, "invalid API key")
		return
	}
	// One entry per model or role, with the context that is reliably available for it: the
	// smallest among the connected nodes serving it, so that a client sizing its compaction
	// from context_length (opencode) fits on every node. Announcements below
	// minAdvertisedCtx count only if no node offers more: one node announcing a tiny context
	// must not shrink it for everyone (it still gets the requests that fit it).
	var ids []string
	small, all := map[string]int{}, map[string]int{} // smallest ≥ minAdvertisedCtx; smallest of any
	g.mu.Lock()
	for _, n := range g.node {
		if n.routing.held {
			continue
		}
		for _, m := range n.models {
			for _, id := range append([]string{m.Name}, m.Roles...) {
				if _, ok := all[id]; !ok {
					ids = append(ids, id)
					all[id] = m.Ctx
				}
				if m.Ctx > 0 && (all[id] == 0 || m.Ctx < all[id]) {
					all[id] = m.Ctx
				}
				if m.Ctx >= minAdvertisedCtx && (small[id] == 0 || m.Ctx < small[id]) {
					small[id] = m.Ctx
				}
			}
		}
	}
	g.mu.Unlock()
	data := []map[string]any{}
	for _, id := range ids {
		e := map[string]any{"id": id, "object": "model", "owned_by": "AIs@home"}
		if c := cmp.Or(small[id], all[id]); c > 0 {
			e["context_length"] = c
		}
		data = append(data, e)
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

// keyLimit is a key whose budget and request limits a chat request is held to.
type keyLimit struct {
	k    string
	info KeyInfo
}

// chatCaller is the first stage's result: who a chat request is from and what it is held to.
type chatCaller struct {
	info      KeyInfo // the request's API key's
	accountID string  // the account an account's own API key belongs to
	acct      KeyInfo // the limits and routing the request runs under
	userKey   string  // the budget and the fair share it counts against
	reqAcct   string  // the account behind the request, API key or chat
	class     string  // the workload class (project.go)
	proj      *Project
	task      string     // a project's request: the task it names (nodework.go), if any
	charge    []string   // the budgets it is charged to
	limits    []keyLimit // the keys whose request limits apply
	overWait  int        // over its budget: seconds until it resets; only its own nodes may serve it
}

// chatJob is the second stage's result: a request ready for a node, and where it may go.
type chatJob struct {
	req       *chatReq
	rt        *route
	reqText   string // what the user wrote, before redaction, for the guards
	queueWait int    // seconds it may wait for a node
}

// handleChat serves a chat request in three stages, in this order, since each refusal must cost as
// little as it can and nothing may reach a node unprepared: identity and limits (who asks, within
// which budget; the body is read before a concurrency slot is taken, and the slots are held until
// the answer ends), request preparation (checks, routing, redaction), and execution (node choice,
// retries, preemption). Charging happens where the answer is relayed (relay.go), to chatCaller's
// charge.
func (g *Gateway) handleChat(w http.ResponseWriter, r *http.Request) {
	c, ok := g.chatIdentity(w, r)
	if !ok {
		return
	}
	// The body is read before taking a concurrency slot (a slow upload must not hold one),
	// within a deadline and a memory budget shared by all requests.
	size := int64(maxBody)
	if r.ContentLength >= 0 && r.ContentLength < size {
		size = r.ContentLength
	}
	release, status := g.reserveBody(c.userKey, size)
	if release == nil {
		w.Header().Set("Retry-After", "5")
		if status == http.StatusTooManyRequests {
			apiError(w, status, "too many uploads in progress for this user")
		} else {
			apiError(w, status, "the gateway is busy; try again shortly")
		}
		return
	}
	defer release()
	body, ok := readChatBody(w, r, size)
	if !ok {
		return
	}
	arrived := time.Now() // the time to the first token counts from here, not the upload (pressure.go)
	for _, l := range c.limits {
		release, reason := g.lim.acquire(l.k, l.info, time.Now())
		if release == nil {
			apiError(w, http.StatusTooManyRequests, reason)
			return
		}
		defer release()
	}
	job, ok := g.chatPrepare(w, c, body)
	if !ok {
		return
	}
	job.req.arrived = arrived
	g.chatExecute(w, r, job)
}

// chatIdentity works out who a request is from, what it is charged to and which limits apply, and
// refuses a wrong key, a blocked account or a used-up budget. It writes the error and returns false.
func (g *Gateway) chatIdentity(w http.ResponseWriter, r *http.Request) (*chatCaller, bool) {
	key := bearer(r)
	info, accountID, ok := g.authenticate(r)
	if !ok {
		apiError(w, http.StatusUnauthorized, "invalid API key")
		return nil, false
	}
	// End users behind a trusted front end (Open WebUI) are identified by its pseudonymous
	// user id and get their own limits, on top of the front end's key limits. Signed-in
	// accounts arrive as gh-<id>@users.invalid, google-<sub>@users.invalid or
	// em-<hex>@users.invalid and share one budget with their API keys.
	acct, userKey, reqAcct := info, key, accountID // reqAcct: the account behind the request, API key or chat
	// The workload class (project.go): the chat front end's users, people's own API keys, or
	// a science project.
	class, proj, task := ClassAgent, (*Project)(nil), ""
	if info.Project != "" {
		if proj = g.projects.Load().byID[info.Project]; proj == nil { // removed by a reload just now
			apiError(w, http.StatusUnauthorized, "invalid API key")
			return nil, false
		}
		class, userKey = ClassScience, projectUser(proj.ID) // one budget for all its keys
		task = requestTask(r)
	} else if info.ForwardUsers {
		class = ClassChat
	}
	if accountID != "" {
		userKey = accountBudgetKey(accountID)
	} else if info.ForwardUsers {
		if id, isAcct := accountFromEmail(r.Header.Get("X-OpenWebUI-User-Email")); isAcct {
			if g.accounts == nil || !g.accounts.active(id) { // banned or waiting: not through the chat either
				apiError(w, http.StatusForbidden, "this account is not active")
				return nil, false
			}
			acct, userKey, reqAcct = g.accountInfo(id).within(info), accountBudgetKey(id), id
		} else if uid := r.Header.Get("X-OpenWebUI-User-Id"); uid != "" {
			acct, userKey = info.forUser(uid), key+"|"+uid
		}
	}
	now := time.Now()
	charge := []string{key}
	limits := []keyLimit{{key, info}}
	if accountID != "" || proj != nil { // an account's or a project's key: limits and budget belong to it
		charge, limits[0].k = []string{userKey}, userKey
	} else if userKey != key {
		// Only the end user is charged: a node inflating usage must not drain the shared
		// front-end key for everyone. The front end keeps its request-rate limits.
		charge = []string{userKey}
		limits = append(limits, keyLimit{userKey, acct})
	}
	// An account over its budget may still use its own nodes, which it is not charged for
	// (relay.go); the route is narrowed to them once it is built.
	overWait := 0
	for _, l := range limits {
		if wait, over := g.budget.over(l.k, l.info.TokensPerDay, now); over {
			if reqAcct != "" && l.k == userKey {
				overWait = max(wait, 1)
				continue
			}
			budgetError(w, wait)
			return nil, false
		}
	}
	return &chatCaller{info: info, accountID: accountID, acct: acct, userKey: userKey, reqAcct: reqAcct,
		class: class, proj: proj, task: task, charge: charge, limits: limits, overWait: overWait}, true
}

// readChatBody reads the request's JSON, of at most size bytes, within bodyReadTimeout. It writes
// the error and returns false.
func readChatBody(w http.ResponseWriter, r *http.Request, size int64) (map[string]any, bool) {
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(bodyReadTimeout))
	var body map[string]any
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, size)).Decode(&body)
	rc.SetReadDeadline(time.Time{})
	if err != nil {
		apiError(w, http.StatusBadRequest, "invalid JSON body")
		return nil, false
	}
	return body, true
}

// chatPrepare checks a request, bounds it, decides where it may go from what the user wrote, and only
// then redacts it and renders what a node will see. It writes the error and returns false.
func (g *Gateway) chatPrepare(w http.ResponseWriter, c *chatCaller, body map[string]any) (*chatJob, bool) {
	if msgs, ok := body["messages"].([]any); body == nil || !ok || len(msgs) == 0 {
		apiError(w, http.StatusBadRequest, "the body must be a JSON object with a non-empty messages array")
		return nil, false
	}
	if n, ok := body["n"].(float64); ok && n != 1 { // answers are assembled as one choice
		apiError(w, http.StatusBadRequest, "n must be 1")
		return nil, false
	}
	if msg := checkReasoningBudget(body, g.cfg.MaxMaxTokens); msg != "" {
		apiError(w, http.StatusBadRequest, msg)
		return nil, false
	}
	want, _ := body["model"].(string)
	clientStream, _ := body["stream"].(bool)
	if body["max_tokens"] == nil && body["max_completion_tokens"] == nil && g.cfg.DefaultMaxTokens > 0 {
		body["max_tokens"] = g.cfg.DefaultMaxTokens
	}
	for _, k := range []string{"max_tokens", "max_completion_tokens"} { // bounds node output and memory
		if v, ok := body[k].(float64); ok && v > float64(g.cfg.MaxMaxTokens) {
			body[k] = g.cfg.MaxMaxTokens
		}
	}
	// Privacy: personal data goes only to the requester's own nodes, or is refused; secrets
	// never reach a node at all (replaced by placeholders, restored in the answer).
	rt := g.routeFor(want, body, c.acct, c.reqAcct, c.acct.VolunteerAgents && !c.info.ForwardUsers)
	rt.consentPref = c.accountID != "" && c.accountID == c.reqAcct // an account key: its consent follows the setting
	rt.class = c.class
	queueWait := g.cfg.QueueTimeoutSec
	if c.proj != nil {
		rt.forProject(c.proj)
		if c.proj.QueueTimeoutSec > 0 {
			queueWait = c.proj.QueueTimeoutSec
		}
	}
	reqText := privacy.RequestText(body) // before redaction: addresses the user wrote, for the guards
	red := privacy.NewRedactor()
	// Nothing to hide only when the key itself belongs to the operator whose nodes serve it
	// (not for end users behind a shared front-end key).
	ownNodes := !c.info.ForwardUsers && c.info.OnlyOperator != "" && c.info.OnlyOperator == c.info.User
	if !ownNodes {
		red.RedactBody(body)
	}
	red.SetRestore(c.acct.RestoreSecrets)
	if red.Overflow() {
		apiError(w, http.StatusBadRequest, "too many secrets in one request; remove credentials and try again")
		return nil, false
	}

	// Rendered and hashed once, as a node will get it: routing looks for the node that holds
	// this conversation (routing.go), credit for what that node had cached (credit_http.go).
	conv := g.pcache.print(privacy.ForNode(body))
	g.countPrompt(conv)
	rt.setPrompt(conv, requestMaxTokens(body, g.cfg.DefaultMaxTokens))
	rt.who, rt.conv = keyHash(c.userKey), conv.hashes
	rt.avoid = g.avoid.nodes(rt.who, conv.prompt, time.Now())    // nodes that failed this prompt lately go last (redo.go)
	discarded := g.noteDiscards(rt.who, conv.prompt, time.Now()) // answers this prompt throws away (discard.go)
	// A request that continues a session stays on the model that answered it (session.go).
	rt.model = g.binds.model(rt.who, conv.prompt, want, time.Now())
	if c.overWait > 0 { // past the budget, it may only use the requester's own node
		rt.onlySelf = true
		if g.servesFor(rt) == 0 {
			budgetError(w, c.overWait)
			return nil, false
		}
	}
	req := &chatReq{user: c.acct.User, who: c.userKey, charge: c.charge, self: rt.self, want: want,
		clientStream: clientStream, logprobs: wantsLogprobs(body), body: body, red: red, conv: conv,
		servedBy: g.servedBy(c.info, c.accountID), class: c.class, project: rt.project, task: c.task, discarded: discarded,
		unattended: c.class == ClassScience || c.info.Unattended}
	return &chatJob{req: req, rt: rt, reqText: reqText, queueWait: queueWait}, true
}

// chatExecute finds a node and runs the request on it: redone on another node, up to maxRedos times,
// while no output went out (redo.go), and for preempted science a place behind the people.
func (g *Gateway) chatExecute(w http.ResponseWriter, r *http.Request, job *chatJob) {
	rt, req := job.rt, job.req
	defer g.sciAPI.liveStart(req)() // the named task's call in flight until here, however it ends (tasks_live.go)
	defer g.chargeUnsent(req)       // the attempt the request ended with, if nothing of it reached the client (redo.go)
	start := time.Now()
	deadline := start.Add(time.Duration(job.queueWait) * time.Second)
	preempted := 0
	// The pressure statistics count the request once, by how it ended, and its first wait for a slot.
	outcome, waited := pressFailed, false
	defer func() {
		if outcome != pressOK && r.Context().Err() != nil {
			outcome = pressCancelled
		}
		g.press.outcome(outcome, time.Now())
	}()
	var failed *nodeConn // the node of the attempt that failed, when this one redoes it
	var failedModel string
	var failedAt time.Time
	for attempt := 0; attempt <= maxRedos; attempt++ {
		n, model, why := g.pickWait(r.Context(), rt, deadline)
		if !waited {
			waited = true
			g.press.wait(rt.class, time.Since(start), time.Now())
		}
		if n == nil {
			switch {
			case why == clientGone:
			case preempted > 0: // it had a node, and gave it to a person
				outcome = pressPreempted
				preemptedError(w)
			case attempt == 0:
				outcome = pressRefused
				g.unavailable(w, rt, why)
			case rt.model != "":
				apiError(w, http.StatusBadGateway, fmt.Sprintf("request failed on all available nodes serving %q, the model this conversation started on", rt.model))
			default:
				apiError(w, http.StatusBadGateway, "request failed on all available nodes")
			}
			return
		}
		if failed != nil { // another node redoes it: the failed attempt is not charged
			req.unsent = 0
			g.countRedone(failed, failedModel, failedAt)
			failed = nil
		}
		rt.exclude[n.id] = true // by id: not again once it reconnected either
		// Answers from every node but the requester's own are checked (internal/guard); a pilot's even for
		// its own account. An account's node is only flagged (guard.Guard.FlagOnly), unless no person
		// approves the requester's tool calls (a project's or an unattended key).
		var gd *guard.Guard
		if !g.isOwn(rt, n) {
			gd = guard.New(job.reqText, g.knownSrc)
			gd.Installers = g.installs
			gd.FlagOnly = flagOnlyNode(n) && !req.unattended
		}
		// A node that failed it is remembered for the client's retry by run itself (relay.blame), before
		// the client can learn of the failure.
		started, err := g.run(w, r, req, n, model, gd)
		if errors.Is(err, errPreempted) && !started {
			// Nothing reached the client: send it again, behind the people, on any node (the
			// one it gave up included). This is no redo, and it gets some time to wait even near
			// its deadline.
			if preempted++; preempted > maxPreemptRetries {
				outcome = pressPreempted
				preemptedError(w)
				return
			}
			delete(rt.exclude, n.id)
			attempt--
			deadline = later(deadline, time.Now().Add(30*time.Second))
			continue
		}
		var flagged *guard.Error
		if errors.As(err, &flagged) && !started {
			// Not one byte of the stopped answer went out. No other node is sent it instead: there is
			// no node it may go to unchecked (there were trusted nodes for that until 2026-11-20).
			outcome = pressBlocked
			apiError(w, http.StatusBadGateway, "the volunteer node's answer was stopped by a safety check (a tool call that "+
				"downloads and runs code, reads credentials, encodes a command or sends files); try again later")
			return
		}
		if err == nil || started {
			outcome = runOutcome(err)
			return // success, or failure after output began: the client sees the error
		}
		if isContextOverflow(err.Error()) { // the request itself is too large: no retry
			contextError(w, err.Error())
			return
		}
		// errClientSlow before any output: the relay fell behind the node (it had written nothing to the
		// client yet). Another node would not change that, and the attempt was charged as cancelled.
		if errors.Is(err, errGatewayBusy) || errors.Is(err, errClientSlow) {
			w.Header().Set("Retry-After", "10")
			apiError(w, http.StatusServiceUnavailable, "the gateway is busy; try again shortly")
			return
		}
		if r.Context().Err() != nil {
			return // the client left: nothing to redo it for
		}
		if attempt < maxRedos {
			g.log.Warn("node failed before output, redoing the request on another node", "node", n.id,
				"err", errCategory(err.Error()), "redo", attempt+1)
			failed, failedModel, failedAt = n, model, time.Now()
			// The attempt may have run long past the queue deadline: the redo still gets a fair wait.
			deadline = later(deadline, time.Now().Add(redoWait))
		}
	}
	apiError(w, http.StatusBadGateway, "request failed on all available nodes")
}

// runOutcome is how an attempt that ended (or whose output began) ended, for the pressure
// statistics; a client that left is told apart where the request ends (chatExecute).
func runOutcome(err error) string {
	var flagged *guard.Error
	switch {
	case err == nil:
		return pressOK
	case errors.As(err, &flagged):
		return pressBlocked
	case errors.Is(err, errPreempted):
		return pressPreempted
	}
	return pressFailed
}

// servedBy reports whether a request's answer may name the node that served it: only for the
// operator's own keys, config keys marked served_by or keys of admin accounts (the runner and
// dogfooding), never for other accounts or the users behind a front end (KeyInfo.ServedBy).
func (g *Gateway) servedBy(info KeyInfo, accountID string) bool {
	if accountID != "" { // an account's own API key
		return slices.Contains(g.acfg.Admins, accountID)
	}
	return info.ServedBy && !info.ForwardUsers
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// contextError answers as OpenAI does, so clients can compact and retry.
func contextError(w http.ResponseWriter, detail string) {
	writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
		"message": "the conversation is longer than this node's context; shorten or compact it",
		"type":    "invalid_request_error", "code": "context_length_exceeded"}})
}

func apiError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, protocol.ErrorBody{Error: protocol.ErrorDetail{Message: msg, Type: http.StatusText(code)}})
}

// budgetError: the daily budget is used up; wait is the number of seconds until it resets.
func budgetError(w http.ResponseWriter, wait int) {
	w.Header().Set("Retry-After", strconv.Itoa(wait))
	apiError(w, http.StatusTooManyRequests, "daily token budget used up; it resets at 00:00 UTC")
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// hasTools reports whether a request carries tool definitions (an agent request).
func hasTools(body map[string]any) bool {
	tools, _ := body["tools"].([]any)
	return len(tools) > 0
}

// maxBudgetMessage bounds reasoning_budget_message, in bytes. The node forces the message
// into the answer token by token when the budget runs out, so it costs decode time and
// context; the longest message in use is about 140 bytes.
const maxBudgetMessage = 512

// checkReasoningBudget validates the thinking limits a request may set (llama.cpp v0.5.0,
// tools/server/server-common.cpp): thinking_budget_tokens or reasoning_budget_tokens (one
// setting under two names; llama.cpp prefers the second) replaces the node's
// --reasoning-budget for this request, and -1 keeps it; reasoning_budget_message is the text
// forced before </think> when the budget runs out. It returns why the request is refused, or
// "". A budget is bounded by the largest max_tokens (more means nothing). The message is
// tokenized with special tokens recognised, so "<|im_end|>" in it would end the answer:
// it must be plain text without '<'.
func checkReasoningBudget(body map[string]any, maxTokens int) string {
	var set []float64
	for _, k := range []string{"thinking_budget_tokens", "reasoning_budget_tokens"} {
		v, ok := body[k]
		if !ok || v == nil {
			continue
		}
		f, isNum := v.(float64)
		if !isNum || f != math.Trunc(f) || f < -1 || f > float64(maxTokens) {
			return fmt.Sprintf("%s must be an integer from 0 to %d, or -1 for the node's default", k, maxTokens)
		}
		set = append(set, f)
	}
	if len(set) == 2 && set[0] != set[1] {
		return "thinking_budget_tokens and reasoning_budget_tokens are one setting; set only one"
	}
	if v, ok := body["reasoning_budget_message"]; ok && v != nil {
		s, isStr := v.(string)
		plain := isStr && len(s) <= maxBudgetMessage && !strings.ContainsRune(s, '<')
		for _, r := range s {
			if plain && unicode.IsControl(r) && r != '\n' && r != '\t' {
				plain = false
			}
		}
		if !plain {
			return fmt.Sprintf("reasoning_budget_message must be plain text of at most %d bytes, "+
				"without '<' or control characters other than newline and tab", maxBudgetMessage)
		}
	}
	return ""
}
