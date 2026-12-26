// The operator's view of a node on the account page: its average speed and
// what it serves right now, with a science task named and linked, and never a person's request
// content.
//
// SPDX-License-Identifier: Apache-2.0
package e2e

import (
	"context"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway"
)

const p2mKey = "ak-prove2me-test-key-0123456789abcdefghijklmnop"

func withPublicP2M(c *gateway.Config) {
	c.Projects = []gateway.Project{{ID: "prove2me", KeySHA256: []string{sha(p2mKey)}, AgentOK: true, PublicQueue: true,
		Page: "/science/prove2me/", PageAnchor: "leaf"}}
}

// p2mCall calls the prove2me queue with the project key.
func p2mCall(t *testing.T, r *rig, path string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	resp := r.do(t, "POST", "/v1/projects/prove2me/tasks"+path, p2mKey, string(b))
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func p2mTask(id, leaf, theorem string) map[string]any {
	return map[string]any{"id": id, "kind": "other", "title": "prove2me t5 " + leaf + " (open)", "created_by": "owner",
		"spec": map[string]any{"trial": "t5", "leaf": leaf, "group": "open", "theorem": theorem, "selection": "2026-11-13",
			"v5": map[string]any{"role": "skeleton", "gen": 1, "task": id}}}
}

// askAs sends a chat request with key and extra headers, and returns when it has ended.
func askAs(t *testing.T, r *rig, key, content string, headers map[string]string) int {
	b, _ := json.Marshal(map[string]any{"model": "deep", "stream": true, "messages": []any{map[string]any{"role": "user", "content": content}}})
	req, _ := http.NewRequest("POST", r.gw.URL+"/v1/chat/completions", strings.NewReader(string(b)))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return 0
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

// workLine is the node's "Working on now" line on the account page (unescaped), or "".
func workLine(t *testing.T, a *acctRig, session, node string) string {
	t.Helper()
	_, page := a.get(t, "/account", session)
	i := strings.Index(page, `data-node-now="`+node+`"`)
	if i < 0 {
		return ""
	}
	row := page[i:]
	row = row[:strings.Index(row, "</tr>")]
	return html.UnescapeString(row)
}

func TestOperatorSeesNodeWorkAndSpeed(t *testing.T) {
	t.Parallel()
	a := newAcctRigNodes(t, 100, nil, func(c *gateway.Config) {
		withPublicP2M(c)
		c.QueueTimeoutSec = 3
	})
	s, _ := a.signIn(t, 1)
	token, id, _ := a.addNode(t, s, "my 4090")
	if line := workLine(t, a, s, id); strings.Contains(line, "average speed") || strings.Contains(line, "Working on now") || !strings.Contains(line, "Id <code>"+id+"</code>") {
		t.Fatalf("an offline node with no answers: %q", line)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.startTokenNode(ctx, token, slowEngine(t, 30, 50*time.Millisecond), 2, 32768) // 1.5 s per answer
	a.waitNodes(t, 1)
	if line := workLine(t, a, s, id); !strings.Contains(line, "Working on now:</span> nothing") {
		t.Fatalf("an idle connected node: %q", line)
	}

	// Two prove2me tasks, one of them running.
	for _, tk := range []map[string]any{p2mTask("t5-F01", "F01", "CodedSorting.proposition_7_1_transpose"), p2mTask("t5-C12", "C12", "InsiderDonations.price_recast")} {
		if code, out := p2mCall(t, a.rig, "", tk); code != http.StatusCreated {
			t.Fatalf("create: %d %v", code, out)
		}
	}
	if code, _ := p2mCall(t, a.rig, "/claim", map[string]any{"worker": "runner-host-7", "task": "t5-F01", "lease_seconds": 600}); code != 200 {
		t.Fatalf("claim: %d", code)
	}

	// A science request in flight, naming its task: the task, its theorem and a link to the leaf on
	// the prove2me page; never the worker.
	inFlight := func(key, content string, headers map[string]string, want ...string) {
		t.Helper()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() { defer wg.Done(); askAs(t, a.rig, key, content, headers) }()
		var line string
		waitFor(t, func() bool {
			line = workLine(t, a, s, id)
			for _, w := range want {
				if !strings.Contains(line, w) {
					return false
				}
			}
			return true
		})
		for _, bad := range []string{"runner-host-7", "marker-7f3a", "Working on now:</span> nothing"} {
			if strings.Contains(line, bad) {
				t.Fatalf("the work line shows %q: %s", bad, line)
			}
		}
		wg.Wait()
	}
	inFlight(p2mKey, "prove it", map[string]string{"X-Aisathome-Task": "t5-F01"},
		`<a href="/science/prove2me/#leaf-F01">prove2me · t5-F01</a>`, "(CodedSorting.proposition_7_1_transpose)")
	// A header that names a task that is not running is ignored: the one running task it is.
	inFlight(p2mKey, "prove it", map[string]string{"X-Aisathome-Task": "t5-C12"}, "prove2me · t5-F01")
	// With two running tasks and no header the page says it is one of them; the header picks one.
	if code, _ := p2mCall(t, a.rig, "/claim", map[string]any{"worker": "runner-host-7", "task": "t5-C12", "lease_seconds": 600}); code != 200 {
		t.Fatalf("claim: %d", code)
	}
	inFlight(p2mKey, "prove it", nil, `<a href="/science/prove2me/">prove2me</a>`, "(one of 2 running tasks)")
	inFlight(p2mKey, "prove it", map[string]string{"X-Aisathome-Task": "t5-C12"}, "prove2me · t5-C12", "(InsiderDonations.price_recast)")

	// A person's request (the account's own API key) is an "API request", without its content.
	_, page := a.createKey(t, s)
	acctKey := keyRe.FindString(page)
	inFlight(acctKey, "marker-7f3a what is my secret", nil, "Working on now:</span> API request")

	// Once the answers ended: the average speed over them (30 tokens in about 1.5 s each), and nothing in flight.
	line := workLine(t, a, s, id)
	if !strings.Contains(line, "tokens/s (output, last 5 answers)") || !strings.Contains(line, "Working on now:</span> nothing") {
		t.Fatalf("after the answers: %q", line)
	}
	var tps float64
	if i := strings.Index(line, "average speed "); i >= 0 {
		json.Unmarshal([]byte(strings.Fields(line[i+len("average speed "):])[0]), &tps)
	}
	if tps < 5 || tps > 30 {
		t.Fatalf("speed %.1f tokens/s, want about 20 (30 tokens in 1.5 s): %q", tps, line)
	}

	// Another account never sees this node or its work.
	s2, _ := a.signIn(t, 2)
	if _, page := a.get(t, "/account", s2); strings.Contains(page, id) || strings.Contains(page, "t5-F01") {
		t.Fatal("another account's page shows the node or its work")
	}
}

// liveAnswer is GET /account/nodes/live as a browser's same-origin fetch sends it (headers: name, value,
// ... on top), with the answer's body.
func liveAnswer(t *testing.T, a *acctRig, path, session string, headers ...string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", a.gw.URL+path, nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if session != "" {
		req.Header.Set("Cookie", session)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	// Whatever the answer: never cached, and no other origin may read it.
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("%s: Cache-Control %q", path, cc)
	}
	for h := range resp.Header {
		if strings.HasPrefix(h, "Access-Control-") {
			t.Errorf("%s: the answer has the CORS header %s", path, h)
		}
	}
	return resp, string(b)
}

// liveRows decodes an answer and checks that it has only the fields the columns and the status need.
func liveRows(t *testing.T, body string) (top map[string]any, rows map[string]map[string]any) {
	t.Helper()
	if err := json.Unmarshal([]byte(body), &top); err != nil {
		t.Fatalf("not JSON: %v: %s", err, body)
	}
	allowed := func(m map[string]any, keys ...string) {
		for k := range m {
			if !slices.Contains(keys, k) {
				t.Errorf("the answer has the field %q: %s", k, body)
			}
		}
	}
	allowed(top, "summary", "working", "total", "speed", "nodes")
	rows = map[string]map[string]any{}
	for _, n := range top["nodes"].([]any) {
		row := n.(map[string]any)
		allowed(row, "key", "status", "badge", "note", "connected", "science", "people", "speed")
		if row["science"] == nil {
			row["science"] = []any{}
		}
		for _, w := range row["science"].([]any) {
			allowed(w.(map[string]any), "text", "detail", "href")
		}
		rows[row["key"].(string)] = row
	}
	return top, rows
}

// liveCells are a row's cells Working on now and Speed on the account page, as text.
func liveCells(t *testing.T, a *acctRig, session, key string) (work, speed string) {
	t.Helper()
	_, page := a.get(t, "/account", session)
	i := strings.Index(page, `data-live-row="`+key+`"`)
	if i < 0 {
		return "", ""
	}
	row := page[i:]
	row = row[:strings.Index(row, "</tr>")]
	cell := func(attr string) string {
		m := regexp.MustCompile(`(?s)<td[^>]* ` + attr + `[^>]*>(.*?)</td>`).FindStringSubmatch(row)
		if m == nil {
			t.Fatalf("no %s cell in %s", attr, row)
		}
		return html.UnescapeString(regexp.MustCompile(`<[^>]+>`).ReplaceAllString(m[1], ""))
	}
	return cell("data-live-work"), cell("data-live-speed")
}

// The two live columns of "Your nodes" and the endpoint the page refreshes them from: an installer node
// and a BOINC computer alike show the science task they work on and their speed; people's requests are a
// count; an account gets its own nodes and nobody else's; nothing of it is cached or readable elsewhere.
func TestAccountNodesLive(t *testing.T) {
	t.Parallel()
	a := newAcctRigNodes(t, 100, nil, func(c *gateway.Config) {
		withPublicP2M(c)
		c.Connectors = []gateway.Connector{{ID: "boinc", KeySHA256: []string{sha(connectorKey)}, MaxPilots: 5,
			Accounts: &gateway.ConnectorAccounts{Name: "BOINC", AttachURL: "https://boinc.site.test/proj/",
				AttachCommand: "boinccmd --project_attach {url} {key}", AddressDomain: "nomail.site.test"}}}
		c.QueueTimeoutSec = 5
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const path = "/account/nodes/live"

	// Signed out: 401, and nothing about any node.
	if resp, body := liveAnswer(t, a, path, ""); resp.StatusCode != http.StatusUnauthorized || strings.Contains(body, "nodes") {
		t.Fatalf("signed out: %d %s", resp.StatusCode, body)
	}

	// Account 1 has an installer node; account 2 only a BOINC computer; account 3 nothing.
	s1, _ := a.signIn(t, 1)
	token, node, _ := a.addNode(t, s1, "my 4090")
	_, rows := liveRows(t, second(liveAnswer(t, a, path, s1)))
	if r := rows[node]; len(rows) != 1 || r["status"] != "offline" || r["connected"] != false || r["speed"] != nil || len(r["science"].([]any)) != 0 {
		t.Fatalf("an offline node: %v", rows)
	}
	if work, speed := liveCells(t, a, s1, node); work != "—" || speed != "—" {
		t.Fatalf("an offline node's cells: %q %q", work, speed)
	}
	s2, _ := a.signIn(t, 2)
	pilot, cred := a.newPilot(t)
	a.connector(t, "POST", "/pilots/"+pilot+"/bind", map[string]any{"user": "6", "host": "13"})
	if resp, body := a.post(t, "/account/connectors/boinc/claim", s2, url.Values{"key": {strings.Repeat("1e", 16)}}.Encode()); resp.StatusCode != 303 {
		t.Fatalf("claim: %d %s", resp.StatusCode, body)
	}
	a.connector(t, "POST", "/requests/"+a.pendingRequest(t)["id"].(string), map[string]any{"ok": true, "user": "6", "key": "6_" + strings.Repeat("cd", 16)})
	engine := slowEngine(t, 30, 100*time.Millisecond) // 3 s per answer
	task := a.runPilot(ctx, cred, engine.URL)
	waitUntil(t, "the BOINC task to connect", func() bool { return a.g.NodeCount() == 1 })
	const host = "boinc:13"
	_, rows = liveRows(t, second(liveAnswer(t, a, path, s2)))
	if r := rows[host]; len(rows) != 1 || r["status"] != "working" || r["connected"] != true || len(r["science"].([]any)) != 0 || r["people"] != nil {
		t.Fatalf("an idle BOINC computer: %v", rows)
	}
	if work, speed := liveCells(t, a, s2, host); work != "Nothing" || speed != "—" {
		t.Fatalf("an idle BOINC computer's cells: %q %q", work, speed)
	}
	s3, _ := a.signIn(t, 3)
	if top, rows := liveRows(t, second(liveAnswer(t, a, path, s3))); len(rows) != 0 || top["total"] != 0.0 {
		t.Fatalf("an account without nodes: %v", top)
	}

	// The script and what the page may load: only the Contribute tab with a table of nodes names the one
	// file and the one request, in full; no other tab, and no account without a node, runs a script.
	resp, page := a.get(t, "/account", s1)
	src := regexp.MustCompile(`<script src="(/account/assets/account-live\.[0-9a-f]{10}\.js)" defer></script>`).FindStringSubmatch(page)
	if src == nil || strings.Count(page, "<script") != 1 {
		t.Fatalf("the Contribute tab does not load the one script: %v", src)
	}
	directive := func(csp, name string) []string {
		var found [][]string
		for _, d := range strings.Split(csp, ";") {
			if f := strings.Fields(d); len(f) > 0 && f[0] == name {
				found = append(found, f[1:])
			}
		}
		if len(found) != 1 {
			t.Errorf("CSP %q has %d %s directives, want 1", csp, len(found), name)
			return nil
		}
		return found[0]
	}
	csp := resp.Header.Get("Content-Security-Policy")
	if got := directive(csp, "script-src"); !slices.Equal(got, []string{"https://site.test" + src[1]}) {
		t.Errorf("the Contribute tab's script-src is %q, want the one file", got)
	}
	if got := directive(csp, "connect-src"); !slices.Equal(got, []string{"https://site.test" + path}) {
		t.Errorf("the Contribute tab's connect-src is %q, want the one request", got)
	}
	if got := directive(csp, "default-src"); !slices.Equal(got, []string{"'none'"}) {
		t.Errorf("the Contribute tab's default-src is %q", got)
	}
	for _, p := range []struct{ path, session string }{{useTab, s1}, {accountTab, s1}, {"/account", s3}, {"/account", ""}} {
		resp, page := a.get(t, p.path, p.session)
		if csp := resp.Header.Get("Content-Security-Policy"); strings.Contains(csp, "script-src") || strings.Contains(csp, "connect-src") || strings.Contains(page, "<script") {
			t.Errorf("%s runs a script: CSP %q", p.path, csp)
		}
	}
	// A BOINC account's Contribute tab has the attach command's Copy script too: one directive names both.
	resp, page = a.get(t, "/account", s2)
	if got := directive(resp.Header.Get("Content-Security-Policy"), "script-src"); len(got) != 2 || !strings.HasPrefix(got[0], "'sha256-") || got[1] != "https://site.test"+src[1] {
		t.Errorf("a BOINC account's script-src is %q, want the Copy script's hash and the one file", got)
	}
	if strings.Count(page, "<script") != 2 {
		t.Errorf("a BOINC account's Contribute tab has %d scripts, want the Copy button's and the refresh", strings.Count(page, "<script"))
	}
	resp, js := a.get(t, src[1], "")
	if ct := resp.Header.Get("Content-Type"); resp.StatusCode != 200 || !strings.HasPrefix(ct, "text/javascript") || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("the script: %d %q", resp.StatusCode, ct)
	}
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "Function(", "http://", "https://", "localStorage", "cookie"} {
		if strings.Contains(js, bad) {
			t.Errorf("the script uses %q", bad)
		}
	}
	if !strings.Contains(js, "EVERY = 15000") || !strings.Contains(js, "document.hidden") {
		t.Error("the script does not wait 15 seconds between refreshes, or does not stop when hidden")
	}

	// Work in flight. Three science requests fill the installer node's two slots and the computer's one.
	a.startTokenNode(ctx, token, engine, 2, 32768)
	a.waitNodes(t, 2)
	if code, out := p2mCall(t, a.rig, "", p2mTask("t5-F01", "F01", "CodedSorting.proposition_7_1_transpose")); code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, out)
	}
	if code, _ := p2mCall(t, a.rig, "/claim", map[string]any{"worker": "runner-host-7", "task": "t5-F01", "lease_seconds": 600}); code != 200 {
		t.Fatalf("claim: %d", code)
	}
	_, keyPage := a.createKey(t, s1)
	acctKey := keyRe.FindString(keyPage)
	science := map[string]any{"text": "prove2me · t5-F01", "detail": "CodedSorting.proposition_7_1_transpose", "href": "/science/prove2me/#leaf-F01"}
	// leaks are what no answer and no cell may carry: content, the runner, a key, an account, a task of BOINC.
	leaks := []string{"marker-9c1d", "runner-host-7", acctKey, "gh:1", "gh:2", pilot, "ak-", "127.0.0.1"}
	clean := func(what, text string, also ...string) {
		t.Helper()
		for _, bad := range append(also, leaks...) {
			if bad != "" && strings.Contains(text, bad) {
				t.Errorf("%s carries %q: %s", what, bad, text)
			}
		}
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			askAs(t, a.rig, p2mKey, "prove it marker-9c1d", map[string]string{"X-Aisathome-Task": "t5-F01"})
		}()
	}
	var body1, body2 string
	waitFor(t, func() bool {
		_, body1 = liveAnswer(t, a, path, s1)
		_, body2 = liveAnswer(t, a, path, s2)
		_, r1 := liveRows(t, body1)
		_, r2 := liveRows(t, body2)
		return len(r1[node]["science"].([]any)) == 2 && len(r2[host]["science"].([]any)) == 1
	})
	top, rows := liveRows(t, body1)
	if r := rows[node]; len(rows) != 1 || !slices.ContainsFunc(r["science"].([]any), func(w any) bool { return mapsEqual(w.(map[string]any), science) }) || r["people"] != nil || top["working"] != 1.0 || top["total"] != 1.0 {
		t.Fatalf("the installer node at work: %s", body1)
	}
	_, rows = liveRows(t, body2)
	if r := rows[host]; len(rows) != 1 || !mapsEqual(r["science"].([]any)[0].(map[string]any), science) || r["status"] != "working" {
		t.Fatalf("the BOINC computer at work: %s", body2)
	}
	clean("account 1's answer", body1, host)
	clean("account 2's answer", body2, node)
	if work, _ := liveCells(t, a, s2, host); work != "prove2me · t5-F01 (CodedSorting.proposition_7_1_transpose)" {
		t.Errorf("the BOINC computer's cell at work: %q", work)
	}
	if _, page := a.get(t, "/account", s2); !strings.Contains(page, `<a href="/science/prove2me/#leaf-F01">prove2me · t5-F01</a>`) || strings.Contains(page, node) {
		t.Error("the BOINC computer's cell does not link the leaf, or the page shows another account's node")
	}
	// Another account's node in the query or the path gets nothing of it.
	for _, p := range []string{path + "?node=" + node, path + "?key=" + node + "&account=gh:1"} {
		if resp, body := liveAnswer(t, a, p, s2); resp.StatusCode != 200 || strings.Contains(body, node) || !strings.Contains(body, `"key":"`+host+`"`) {
			t.Errorf("%s as account 2: %d %s", p, resp.StatusCode, body)
		}
	}
	if resp, body := a.get(t, path+"/"+node, s2); resp.StatusCode != http.StatusNotFound || strings.Contains(body, "prove2me") {
		t.Errorf("another account's node in the path: %d %s", resp.StatusCode, body)
	}
	wg.Wait()

	// A person's request on the installer node (the account's own key, so its own node): a count, never the
	// request, its kind or who asked. The computer serves science only and stays idle.
	wg.Add(1)
	go func() { defer wg.Done(); askAs(t, a.rig, acctKey, "marker-9c1d what is my secret", nil) }()
	waitFor(t, func() bool {
		_, body1 = liveAnswer(t, a, path, s1)
		_, r1 := liveRows(t, body1)
		return r1[node]["people"] == "1 chat or API request"
	})
	clean("a person's request in the answer", body1)
	if work, _ := liveCells(t, a, s1, node); work != "1 chat or API request" {
		t.Errorf("a person's request in the cell: %q", work)
	}
	wg.Wait()

	// Afterwards: nothing in flight, and the speeds, an average over the answers (30 tokens in about 3 s).
	top, rows = liveRows(t, second(liveAnswer(t, a, path, s1)))
	speedRe := regexp.MustCompile(`^(\d+\.\d) tokens/s$`)
	if r := rows[node]; len(r["science"].([]any)) != 0 || r["people"] != nil || !speedRe.MatchString(r["speed"].(string)) || top["speed"] != r["speed"] {
		t.Fatalf("after the answers: %v %v", top, rows)
	}
	if work, speed := liveCells(t, a, s1, node); work != "Nothing" || speed != rows[node]["speed"] {
		t.Errorf("the cells after the answers: %q %q", work, speed)
	}
	if _, page := a.get(t, "/account", s1); !strings.Contains(page, `<strong data-speed-sum>`+rows[node]["speed"].(string)+`</strong>`) || !strings.Contains(page, "an average, not a live meter") {
		t.Error("the summary lacks the speed, or the page does not say what the speed is")
	}
	_, rows = liveRows(t, second(liveAnswer(t, a, path, s2)))
	if r := rows[host]; !speedRe.MatchString(r["speed"].(string)) {
		t.Errorf("the BOINC computer's speed: %v", r)
	}
	// Paused on the computer, its task stays connected: the row is paused, not working, and its old speed is
	// neither in the row nor in the summary. Taking requests again, it is as before.
	task.Pause()
	var paused string
	waitFor(t, func() bool {
		_, paused = liveAnswer(t, a, path, s2)
		_, rows = liveRows(t, paused)
		return rows[host]["status"] == "paused"
	})
	top, rows = liveRows(t, paused)
	if r := rows[host]; r["connected"] != true || r["badge"] != "paused" || r["note"] != "Paused on the computer" || r["speed"] != nil || top["speed"] != nil || top["working"] != 0.0 || top["total"] != 1.0 {
		t.Errorf("a paused BOINC task: %s", paused)
	}
	if work, speed := liveCells(t, a, s2, host); work != "Nothing" || speed != "—" {
		t.Errorf("a paused BOINC task's cells: %q %q", work, speed)
	}
	if _, page := a.get(t, "/account", s2); !strings.Contains(page, `data-nodes-speed hidden>`) || strings.Contains(page, "Your node is working") {
		t.Error("the page counts a paused BOINC task as working, or shows its speed")
	}
	task.Resume()
	waitFor(t, func() bool {
		top, rows = liveRows(t, second(liveAnswer(t, a, path, s2)))
		return rows[host]["status"] == "working"
	})
	if r := rows[host]; !speedRe.MatchString(r["speed"].(string)) || top["speed"] != r["speed"] || top["working"] != 1.0 {
		t.Errorf("the BOINC computer after its pause: %v %v", top, rows)
	}

	// Only this site's own pages: a request from another site, or typed into the address bar, is refused
	// even with the session; other methods do not exist.
	for _, h := range [][]string{{"Sec-Fetch-Site", "cross-site"}, {"Sec-Fetch-Site", "same-site"}, {"Sec-Fetch-Site", "none"},
		{"Sec-Fetch-Site", "", "Origin", "https://evil.test"}} {
		if resp, body := liveAnswer(t, a, path, s1, h...); resp.StatusCode != http.StatusForbidden || strings.Contains(body, node) {
			t.Errorf("%v: %d %s", h, resp.StatusCode, body)
		}
	}
	for _, method := range []string{"POST", "OPTIONS", "PUT"} {
		req, _ := http.NewRequest(method, a.gw.URL+path, nil)
		req.Header.Set("Cookie", s1)
		req.Header.Set("Origin", "https://evil.test")
		req.Header.Set("Access-Control-Request-Method", "GET")
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: %d %v", method, resp.StatusCode, resp.Header)
		}
	}

	// The Use tab says what "my nodes" are: a BOINC computer is none, and an account without an installer
	// node of its own is warned before it picks "Only my nodes" and told so after.
	_, use1 := a.get(t, useTab, s1)
	_, use2 := a.get(t, useTab, s2)
	_, use3 := a.get(t, useTab, s3)
	if strings.Contains(use1, "data-only-warning") || !strings.Contains(use1, "(you have 1)") || !strings.Contains(use1, "BOINC computers do not count:") {
		t.Error("an account with an installer node is warned, or not told what its nodes are")
	}
	if !strings.Contains(use2, "With Only my nodes, your requests would not be answered: none of your nodes counts as yours here.") ||
		!strings.Contains(use2, "BOINC computers do not count, yours neither:") || strings.Contains(use2, "You have no nodes") {
		t.Errorf("a BOINC-only account's Use tab: %s", use2[strings.Index(use2, `id="routing"`):strings.Index(use2, `id="keys"`)])
	}
	if !strings.Contains(use3, "With Only my nodes, your requests would not be answered: you have no nodes.") {
		t.Error("an account without nodes is not warned")
	}
	for s, want := range map[string]string{s2: "<strong>None of your nodes counts as yours here, so your requests cannot be answered.</strong>",
		s3: "<strong>You have no nodes, so your requests cannot be answered.</strong>"} {
		if resp, _ := a.post(t, "/account/nodes/pref", s, "form=where&pref=only"); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("pref: %d", resp.StatusCode)
		}
		if _, use := a.get(t, useTab, s); !strings.Contains(use, want) || !strings.Contains(use, `value="only" checked`) {
			t.Errorf("after picking Only my nodes: the Use tab lacks %q", want)
		}
	}

	// A waitlisted account gets what its page shows (its BOINC computers, or nothing); a closed one nothing.
	for id, st := range map[string]string{"gh:2": gateway.StatusWaitlisted, "gh:3": gateway.StatusWaitlisted, "gh:1": gateway.StatusBanned} {
		if err := a.store.SetStatus(id, st); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, "the gateway to see the new statuses", func() bool {
		r1, _ := liveAnswer(t, a, path, s1)
		r3, _ := liveAnswer(t, a, path, s3)
		_, page := a.get(t, "/account", s2)
		return r1.StatusCode == http.StatusForbidden && r3.StatusCode == http.StatusForbidden && strings.Contains(page, "You are on the waitlist")
	})
	waitUntil(t, "the waitlisted account's BOINC task to be back", func() bool {
		resp, body := liveAnswer(t, a, path, s2)
		return resp.StatusCode == 200 && strings.Contains(body, `"key":"`+host+`"`) && strings.Contains(body, `"connected":true`)
	})
	if _, body := liveAnswer(t, a, path, s1); strings.Contains(body, node) {
		t.Errorf("a closed account's answer: %s", body)
	}
	if resp, page := a.get(t, "/account", s2); !strings.Contains(page, `data-live-row="`+host+`"`) || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "account-live.") {
		t.Error("the waitlisted account's page lacks its computer's row or the refresh")
	}
}

func second[A, B any](_ A, b B) B { return b }

func mapsEqual(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
