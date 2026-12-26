// The operations page: a fake runner posts its status with the project key; admins
// see it at /account/ops with the gateway's own data and the health warnings; everyone else
// gets 403, on every tab. The page has four tabs (?tab=): Now, with what needs the operator
// first, Nodes and checks, Science and Growth.
//
// SPDX-License-Identifier: Apache-2.0
package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway"
)

func TestOpsPageShowsAFakeRunnersStatus(t *testing.T) {
	t.Parallel()
	a := newAcctRigWith(t, 100, nil, withProjects)
	admin, _ := a.signIn(t, 1) // gh:1 is in accounts.admins
	user, _ := a.signIn(t, 2)

	// One science request, so the gateway can name the node of the attempt's last step.
	resp := a.do(t, "POST", "/v1/chat/completions", projectKey, chatBody)
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	rec := waitUsage(t, a.rig, 1)[0]
	u := rec["usage"].(map[string]any)
	now := time.Now().UTC()
	status := map[string]any{
		"schema": 1, "generated_at": now.Format(time.RFC3339),
		"runner": map[string]any{"paused": false, "service": "active", "free_gb": 18.2, "instance": "m7i.large spot eu-north-1c"},
		"attempts": []any{
			map[string]any{"attempt": "T2-NEW-9.a-A", "task_type": "NEW", "size": "hard", "state": "running", "steps": 12, "step_cap": 80,
				"used_min": 50, "budget_min": 60, "budget_kind": "model", "awake_min": 61, "cache_hit": 0.91, "interruptions": 1,
				"started_at": now.Add(-time.Hour).Format(time.RFC3339), "last_activity": now.Add(-time.Minute).Format(time.RFC3339),
				"last_step": map[string]any{"prompt_tokens": u["prompt_tokens"], "completion_tokens": u["completion_tokens"], "ended_at": rec["time"]}},
			map[string]any{"attempt": "T2-DOC-9.a-A", "state": "queued", "steps": 0, "used_min": 0, "awake_min": 0, "interruptions": 0,
				"added_at": now.Add(-2 * time.Hour).Format(time.RFC3339)},
		},
		"candidates":    []any{map[string]any{"attempt": "T2-NS-9.a-A", "since": now.Add(-30 * time.Hour).Format(time.RFC3339), "outcome": "passes every local CI check"}},
		"interruptions": []any{},
		"ci":            map[string]any{"pause": true, "reasons": []any{"pr-build queue: median wait 95 min"}, "since": now.Add(-4 * time.Hour).Format(time.RFC3339), "checked_at": now.Format(time.RFC3339)},
		"baselines":     map[string]any{"NEW": map[string]any{"min_per_step": 0.344, "attempts": 8}},
		"nodes":         []any{map[string]any{"node": "node-0", "contract_ends": now.Add(30 * time.Hour).Format(time.RFC3339), "usd_per_hour": 0.217}},
		"cost_today":    map[string]any{"usd": 3.21, "note": "estimate from configured rates"},
	}
	body, _ := json.Marshal(status)
	// Another project's key cannot post for sciproj; sciproj's can.
	if resp := a.do(t, "POST", "/v1/projects/sciproj/status", unlimitedKey, string(body)); resp.StatusCode != 403 {
		t.Fatalf("other project's key: HTTP %d", resp.StatusCode)
	}
	if resp := a.do(t, "POST", "/v1/projects/sciproj/status", "user-key", string(body)); resp.StatusCode != 401 {
		t.Fatalf("a user's key: HTTP %d", resp.StatusCode)
	}
	if resp := a.do(t, "POST", "/v1/projects/sciproj/status", projectKey, string(body)); resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("project key: HTTP %d %s", resp.StatusCode, b)
	}

	// Every tab refuses everyone but an admin, with nothing of the status and no tabs.
	for name, s := range map[string]string{"signed out": "", "not an admin": user} {
		for _, path := range opsTabPaths {
			resp, page := a.get(t, path, s)
			if resp.StatusCode != 403 || strings.Contains(page, "T2-NEW-9") || strings.Contains(page, "node-0") ||
				strings.Contains(page, `class="tabs"`) || strings.Contains(page, "data-tab=") || strings.Contains(page, `http-equiv="refresh"`) {
				t.Fatalf("%s, %s: HTTP %d, page shows the status: %v", name, path, resp.StatusCode, strings.Contains(page, "T2-NEW-9"))
			}
		}
	}
	// The account page links to the operations page for admins only
	// (2026-10-24: it was hard to find).
	if _, acc := a.get(t, "/account", admin); !strings.Contains(acc, `href="/account/ops"`) {
		t.Errorf("the admin's account page has no link to /account/ops")
	}
	if _, acc := a.get(t, "/account", user); strings.Contains(acc, "/account/ops") {
		t.Errorf("a normal account's page links to /account/ops")
	}
	resp, page := a.get(t, "/account/ops", admin)
	if resp.StatusCode != 200 {
		t.Fatalf("admin: HTTP %d", resp.StatusCode)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
	warnAt := strings.Index(page, `id="warnings"`)
	for _, want := range []string{
		`<meta http-equiv="refresh" content="60">`,
		`data-rule="budget"`, `data-rule="slow"`, `data-rule="ci-backoff"`, `data-rule="contract"`, `data-rule="candidate-waiting"`,
		`data-attempt="T2-NEW-9.a-A"`, "12 of 80", "50 of 60 (model)", "4.17", "91%", // min/step = 50/12
		"<code>node-0</code></td><td data-label=\"Interruptions\"", // the node of the last step
		"T2-NS-9.a-A", "pr-build queue: median wait 95 min",
		// The Now tab: what needs the operator, a summary that links into the other tabs, what runs.
		"Needs you (5)", `data-tab="now" aria-current="true">Now <span class="count" data-count>5</span>`,
		`data-tab="science">Science <span class="count" data-count>4</span>`, `data-tab="nodes">Nodes and checks <span class="count" data-count>1</span>`,
		`href="/account/ops?tab=growth" data-tab="growth">Growth</a>`,
		`data-rule="budget" data-subject="T2-NEW-9.a-A"`, `href="#attempts">See the attempt</a>`,
		`href="/account/ops?tab=science#candidates">See the candidates</a>`, `href="/account/ops?tab=nodes#nodes">See the nodes</a>`,
		`data-tile="runner"`, "1 running, 1 queued", `data-tile="nodes"`, "1 online", `data-tile="tasks"`, `data-tile="checks"`, `data-tile="growth"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if warnAt < 0 || warnAt > strings.Index(page, `id="attempts"`) || warnAt > strings.Index(page, `id="summary"`) {
		t.Error("what needs the operator is not at the top")
	}
	if nav := strings.Index(page, `<nav class="tabs"`); nav < 0 || nav > warnAt {
		t.Error("the tabs are not above the page's content")
	}
	// Only the open tab is rendered: the other tabs' cards are not on Now, and each is on its own.
	for _, not := range []string{"$3.21", "Nodes online (1)", `data-node="node-0"`, `<div class="card" id="queue"`, `<div class="card" id="rules"`, `id="funnel-summary"`} {
		if strings.Contains(page, not) {
			t.Errorf("the Now tab shows %q", not)
		}
	}
	for path, wants := range map[string][]string{
		"/account/ops?tab=science": {`data-tab="science" aria-current="true"`, `id="runner"`, "$3.21", "m7i.large spot eu-north-1c", "pr-build queue: median wait 95 min",
			`data-attempt="T2-NEW-9.a-A"`, `<div class="card" id="queue"`, "T2-DOC-9.a-A", `id="candidates"`, "T2-NS-9.a-A", `id="tasks"`,
			`<meta http-equiv="refresh" content="60">`},
		"/account/ops?tab=nodes": {`data-tab="nodes" aria-current="true"`, `id="flag-summary"`, "Nodes online (1)", `data-node="node-0"`, `id="rules"`, `id="checks"`,
			`id="host-classes"`, `<meta http-equiv="refresh" content="60">`},
		"/account/ops?tab=growth": {`data-tab="growth" aria-current="true"`, `id="funnel"`, `<meta http-equiv="refresh" content="60">`},
	} {
		resp, tab := a.get(t, path, admin)
		if resp.StatusCode != 200 {
			t.Fatalf("%s: HTTP %d", path, resp.StatusCode)
		}
		for _, want := range append(wants, `data-tab="now"`) {
			if !strings.Contains(tab, want) {
				t.Errorf("%s lacks %q", path, want)
			}
		}
		if strings.Contains(tab, `id="warnings"`) || strings.Contains(tab, "card moved") || strings.Count(tab, "aria-current=\"true\">") != 1 {
			t.Errorf("%s shows the Now tab's content, or not one open tab", path)
		}
	}
	// An unknown tab is the default one.
	if _, other := a.get(t, "/account/ops?tab=nope", admin); !strings.Contains(other, `data-tab="now" aria-current="true"`) || !strings.Contains(other, "Needs you (5)") {
		t.Error("an unknown tab does not show the Now tab")
	}
	// An old link to a card that moved (/account/ops#queue) shows a note with the new place: the note
	// is the fragment's target on the default tab, shown by CSS alone (the page runs no script).
	for id, to := range map[string]string{"holds": "nodes", "host-holds": "nodes", "nodes": "nodes", "rules": "nodes", "model-check": "nodes",
		"capacity-probe": "nodes", "replay-check": "nodes", "checks": "nodes", "host-classes": "nodes", "heartbeats": "science", "queue": "science",
		"tasks": "science", "candidates": "science", "finished": "science", "funnel": "growth"} {
		if !regexp.MustCompile(`<p class="card moved" id="` + id + `" role="status">[^<]*<a href="/account/ops\?tab=` + to + `#` + id + `">`).MatchString(page) {
			t.Errorf("no note on the Now tab for the old link #%s", id)
		}
	}
	if csp := resp.Header.Get("Content-Security-Policy"); strings.Contains(csp, "script-src") || !strings.Contains(csp, "default-src 'none'") ||
		strings.Contains(page, "<script") {
		t.Errorf("the page allows or has a script: %q", csp)
	}
	// ?rates= (the speed what-if of "Checks and rules") opens the tab with that card, as before the tabs.
	if _, rates := a.get(t, "/account/ops?rates=100", admin); !strings.Contains(rates, `data-tab="nodes" aria-current="true"`) || !strings.Contains(rates, `data-whatif="100"`) {
		t.Error("?rates= does not show the what-if on the Nodes and checks tab")
	}
	// The warnings, for the runner's summary.
	resp = a.do(t, "GET", "/v1/projects/sciproj/status", projectKey, "")
	var got struct {
		Warnings []struct{ Rule string } `json:"warnings"`
	}
	json.NewDecoder(resp.Body).Decode(&got)
	resp.Body.Close()
	if len(got.Warnings) < 5 {
		t.Fatalf("GET warnings: %+v", got)
	}
}

// A hold shows on the page with its rule and time, the node connected or gone, and in the
// warnings; the node leaves the count online. Clearing it takes all of that away.
func TestOpsPageShowsHolds(t *testing.T) {
	t.Parallel()
	a := newAcctRigWith(t, 100, nil, withProjects)
	admin, _ := a.signIn(t, 1)
	at := time.Date(2026, 10, 31, 22, 13, 37, 0, time.UTC)
	for _, id := range []string{"node-0", "n-0ff11ce0"} {
		if err := a.store.HoldNode(gateway.NodeHold{Node: id, Operator: "op", Rule: "file-upload", At: at}); err != nil {
			t.Fatal(err)
		}
	}
	var page string
	waitFor(t, func() bool {
		_, page = a.get(t, "/account/ops?tab=nodes", admin)
		// Both holds: a reload of the accounts file between the two writes shows the first alone.
		return strings.Contains(page, "Nodes online (0) · 1 held") && strings.Contains(page, "Held nodes (2)")
	})
	for _, want := range []string{`id="holds"`, "Held nodes (2)", `data-hold="node-0"`, `data-hold="n-0ff11ce0"`,
		`<span class="badge offline">offline</span>`, "file-upload", "10-31 22:13 UTC",
		`id="flag-summary"><strong>2</strong> held by a guard`, `data-tab="nodes" aria-current="true">Nodes and checks <span class="count" data-count>3</span>`} {
		if !strings.Contains(page, want) {
			t.Fatalf("the page lacks %q: %s", want, page)
		}
	}
	if strings.Count(page, `<span class="badge offline">offline</span>`) != 1 {
		t.Fatalf("only the node that left is offline: %s", page)
	}
	// The held nodes come first on the tab, above the nodes online and the checks.
	if at := strings.Index(page, `id="holds"`); at > strings.Index(page, `id="nodes"`) || at > strings.Index(page, `id="rules"`) || at < strings.Index(page, `id="flag-summary"`) {
		t.Fatalf("the held nodes are not first on the tab: %s", page)
	}
	// The Now tab opens with a card per hold, naming the node, the rule and since when, with the link
	// to what matched and the button that clears it; then the warning that no node is left.
	_, now := a.get(t, "/account/ops", admin)
	for _, want := range []string{"Needs you (4)", `data-rule="no-status"`, `data-rule="node-held" data-subject="node-0"`, `data-rule="node-held" data-subject="n-0ff11ce0"`,
		"is held: a guard stopped one of its answers (rule file-upload).", "Held since 10-31 22:13 UTC",
		"It is not connected now.", `href="/account/ops?tab=nodes#holds">See the evidence</a>`, `name="tab" value="now"`,
		`aria-label="Clear the file-upload hold of node-0"`, `data-rule="no-nodes"`} { // the only node is held
		if !strings.Contains(now, want) {
			t.Fatalf("the Now tab lacks %q: %s", want, now)
		}
	}
	if strings.Count(now, `data-rule="node-held"`) != 2 || strings.Count(now, "It is not connected now.") != 1 {
		t.Fatalf("not one card per hold: %s", now)
	}
	if first := strings.Index(now, `<li class="card need`); first < 0 || !strings.HasPrefix(now[first:], `<li class="card need bad" data-rule="node-held"`) ||
		strings.Index(now, `data-rule="no-nodes"`) < strings.LastIndex(now, `data-rule="node-held"`) {
		t.Fatalf("the holds are not the first cards: %s", now)
	}
	var st struct {
		Nodes map[string]int `json:"nodes"`
	}
	resp := a.do(t, "GET", "/v1/stats", "", "")
	json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if st.Nodes["online"] != 0 || st.Nodes["held"] != 1 || st.Nodes["slots"] != 0 {
		t.Fatalf("stats %v", st.Nodes)
	}
	for _, id := range []string{"node-0", "n-0ff11ce0"} {
		if err := a.store.ClearNode(id); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool {
		_, page = a.get(t, "/account/ops?tab=nodes", admin)
		return !strings.Contains(page, `id="holds"`) && strings.Contains(page, "Nodes online (1)") && strings.Contains(page, "No node is held")
	})
	// Only the warning that the runner has sent no status is left; the Nodes and checks tab has no count.
	if _, now = a.get(t, "/account/ops", admin); strings.Contains(now, "node-held") || !strings.Contains(now, "Needs you (1)") ||
		strings.Contains(now, `class="card need bad"`) || !strings.Contains(now, `data-tab="nodes">Nodes and checks</a>`) {
		t.Fatalf("the Now tab after the clears: %s", now)
	}
}

// The page's "Clear hold" button: an admin sees the rule and reason, posts the form from the
// page, and the node serves again, as with `accounts node-clear`. Nobody else can, no other
// site can make the admin's browser do it, and a hold newer than the page stays. The clear is
// logged with node, rule and the admin's pseudonym only.
func TestOpsPageClearsAHold(t *testing.T) {
	t.Parallel()
	logs := captureLogs(t)
	a := newAcctRigWith(t, 100, nil, withProjects)
	admin, _ := a.signIn(t, 1)
	user, _ := a.signIn(t, 2)
	at := time.Date(2026, 11, 10, 9, 41, 7, 123456789, time.UTC)
	if err := a.store.HoldNode(gateway.NodeHold{Node: "node-0", Operator: "op", Rule: "file-upload",
		Reason: "netcat sending a file to a host and port", At: at}); err != nil {
		t.Fatal(err)
	}
	var page string
	waitFor(t, func() bool {
		_, page = a.get(t, "/account/ops?tab=nodes", admin)
		return strings.Contains(page, "Nodes online (0) · 1 held")
	})
	// The form is on two tabs, and says which: the hold's row on Nodes and checks, its card on Now.
	_, now := a.get(t, "/account/ops", admin)
	for tab, p := range map[string]string{"nodes": page, "now": now} {
		for _, want := range []string{`action="/account/ops/clear"`, `name="node" value="node-0"`, `name="tab" value="` + tab + `"`,
			`name="at" value="` + at.Format(time.RFC3339Nano) + `"`, "Clear hold", "file-upload", "netcat sending a file to a host and port"} {
			if !strings.Contains(p, want) {
				t.Fatalf("the %s tab lacks %q: %s", tab, want, p)
			}
		}
		if strings.Count(p, `action="/account/ops/clear"`) != 1 {
			t.Fatalf("the %s tab does not have the hold's form once: %s", tab, p)
		}
	}
	held := func() bool {
		a.store.Refresh()
		return len(a.store.Snapshot().NodeHolds) == 1
	}
	location := "" // of the last answer
	post := func(session, form, site, origin string) (int, string) {
		req, _ := http.NewRequest("POST", a.gw.URL+"/account/ops/clear", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if session != "" {
			req.Header.Set("Cookie", session)
		}
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		req.Header.Set("Origin", origin)
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		location = resp.Header.Get("Location")
		return resp.StatusCode, string(b)
	}
	form := "node=node-0&at=" + url.QueryEscape(at.Format(time.RFC3339Nano))
	for _, c := range []struct {
		name, session, form, site, origin string
		code                              int
	}{
		{"signed out", "", form, "same-origin", "null", 403},
		{"not an admin", user, form, "same-origin", "null", 403},
		{"cross-site, Sec-Fetch-Site", admin, form, "cross-site", "https://evil.test", 403},
		{"cross-site, Origin only", admin, form, "", "https://evil.test", 403},
		{"a newer hold than the page showed", admin, "node=node-0&at=" + url.QueryEscape(at.Add(time.Second).Format(time.RFC3339Nano)), "same-origin", "null", 409},
		{"no time", admin, "node=node-0", "same-origin", "null", 400},
	} {
		if code, body := post(c.session, c.form, c.site, c.origin); code != c.code || !held() {
			t.Fatalf("%s: HTTP %d (want %d), held %v: %s", c.name, code, c.code, held(), body)
		}
	}
	if strings.Contains(logs.String(), "node hold cleared") {
		t.Fatal("a refused clear was logged as done")
	}
	// A form that failed shows its error on the tab the form is on, without the reload.
	for tab, form := range map[string]string{"now": "node=node-0&tab=now", "nodes": "node=node-0&tab=nodes", "now ": "node=node-0&tab=nope"} {
		code, body := post(admin, form, "same-origin", "null")
		if code != 400 || !strings.Contains(body, `id="ops-error"`) || strings.Contains(body, `http-equiv="refresh"`) ||
			!strings.Contains(body, `data-tab="`+strings.TrimSpace(tab)+`" aria-current="true"`) {
			t.Fatalf("a failed form of the %s tab: HTTP %d %s", tab, code, body)
		}
	}
	// The admin's own form (a real browser sends Origin: null with Sec-Fetch-Site), from the hold's row:
	// back to the tab the form is on.
	if code, body := post(admin, form+"&tab=nodes", "same-origin", "null"); code != 303 || held() || !strings.HasSuffix(location, "/account/ops?tab=nodes") {
		t.Fatalf("the admin's clear: HTTP %d to %q, held %v: %s", code, location, held(), body)
	}
	waitFor(t, func() bool {
		_, page = a.get(t, "/account/ops?tab=nodes", admin)
		return !strings.Contains(page, `id="holds"`) && strings.Contains(page, "Nodes online (1)")
	})
	l := logs.String()
	if !strings.Contains(l, "node hold cleared on the ops page") || !strings.Contains(l, "node=node-0") ||
		!strings.Contains(l, "rule=file-upload") || !strings.Contains(l, "by=acct-") || strings.Contains(l, "gh:1") {
		t.Fatalf("the clear's log line: %s", l)
	}
	// Cleared twice: the page says there is nothing to clear.
	if code, body := post(admin, form, "same-origin", "null"); code != 409 || !strings.Contains(body, "not held") {
		t.Fatalf("clearing again: HTTP %d %s", code, body)
	}
	// From the Now tab's card, from a form without a tab (a page loaded before the tabs) and with a tab
	// or project the page does not have: back to the Now tab, never to an address the form made up.
	for _, extra := range []string{"&tab=now", "", "&tab=nope&project=nope", "&project=" + url.QueryEscape("//evil.test")} {
		at = at.Add(time.Minute)
		if err := a.store.HoldNode(gateway.NodeHold{Node: "node-0", Operator: "op", Rule: "file-upload", At: at}); err != nil {
			t.Fatal(err)
		}
		a.store.Refresh()
		form := "node=node-0&at=" + url.QueryEscape(at.Format(time.RFC3339Nano)) + extra
		waitFor(t, func() bool {
			code, _ := post(admin, form, "same-origin", "null")
			return code == 303
		})
		if !strings.HasSuffix(location, "/account/ops") {
			t.Fatalf("a clear with %q went to %q", extra, location)
		}
	}
}

// opsTabPaths are the operations page's tabs, and an unknown one.
var opsTabPaths = []string{"/account/ops", "/account/ops?tab=now", "/account/ops?tab=nodes", "/account/ops?tab=science", "/account/ops?tab=growth", "/account/ops?tab=nope"}
