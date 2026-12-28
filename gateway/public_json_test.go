// Golden files of the public JSON the site reads: testdata/public/<file> is one representative answer of an
// endpoint, built through its real handler with a fixed clock and fixed ids. The site's unit test
// (site/tests/gateway-json.test.ts) runs the same file through the parser its pages use, so a field renamed,
// added or removed here fails there, in the same pull request.
//
// After a change to what an endpoint sends: go test ./gateway -run TestPublicJSON -update-public, read the
// diff, and decide on the site's side about each new field (the site reads it, or its test names it on an
// ignore list with the reason).
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

var updatePublic = flag.Bool("update-public", false, "rewrite testdata/public/ from the handlers' answers")

// publicGolden compares an endpoint's answer with testdata/public/<file> (as decoded JSON: key order aside),
// or with -update-public writes it there, indented.
func publicGolden(t *testing.T, file string, body []byte) {
	t.Helper()
	var out bytes.Buffer
	if err := json.Indent(&out, body, "", "\t"); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	out.WriteByte('\n')
	path := filepath.Join("testdata", "public", file)
	if *updatePublic {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (-update-public writes it)", err)
	}
	var want, got any
	if err := json.Unmarshal(saved, &want); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("the answer: %v", err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Errorf("%s is not what the handler answers now; -update-public rewrites it (then run the site's npm test). The answer:\n%s", path, out.Bytes())
	}
}

// wallClock checks that each path of body ("a.b", "a[].b" for each item of an array a) is there and holds an RFC 3339
// time, and writes at there instead: the handlers read these from the wall clock. The rest stays as sent, byte for byte.
func wallClock(t *testing.T, body []byte, at time.Time, paths ...string) []byte {
	t.Helper()
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("the answer: %v", err)
	}
	fixed, _ := json.Marshal(at.UTC().Format(time.RFC3339))
	for _, p := range paths {
		vals := pick(v, strings.Split(p, "."))
		if len(vals) == 0 {
			t.Errorf("the answer has no %s", p)
		}
		for _, x := range vals {
			s, _ := x.(string)
			if _, err := time.Parse(time.RFC3339, s); err != nil {
				t.Errorf("%s: %v is not an RFC 3339 time", p, x)
				continue
			}
			old, _ := json.Marshal(s)
			body = bytes.ReplaceAll(body, old, fixed)
		}
	}
	return body
}

// pick is every value at path in v; a step "x[]" goes into each item of the array x.
func pick(v any, path []string) []any {
	if len(path) == 0 {
		return []any{v}
	}
	k, each := strings.CutSuffix(path[0], "[]")
	m, _ := v.(map[string]any)
	x, ok := m[k]
	if !ok {
		return nil
	}
	if !each {
		return pick(x, path[1:])
	}
	var out []any
	items, _ := x.([]any)
	for _, it := range items {
		out = append(out, pick(it, path[1:])...)
	}
	return out
}

// GET /v1/tasks (tasks_public.go): a page of 7 of 8 tasks, so `next` is a cursor. Between them every field is
// set in one task and null in another: a done task with the cache reads and who served it (a named and an
// unnamed row), one closed by a reuse before it ran (counts without the cache reads), a running one with a
// counted call and one in flight, one with a call in flight only (live without updated_at), a queued retry, a
// queued task with needs, and one from before the typed fields (role and labels from its spec).
func TestPublicJSONTasks(t *testing.T) {
	t.Parallel()
	const secret = "public-json-test-secret-0123456789"
	dir := t.TempDir()
	r := &taskRig{t: t, now: time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)}
	r.g = newTestGateway(t, Config{TasksNow: r.clock, StateDir: dir,
		Accounts: &AccountsConfig{File: filepath.Join(dir, "accounts.json"), PublicURL: "https://site.test", SessionSecret: secret, GitHubClientID: "id", GitHubClientSecret: "secret"},
		Projects: []Project{{ID: "prove2me", KeySHA256: []string{keyHash(testProjectKey)}, PublicQueue: true, Kinds: []string{"p2m-v8"}}}})
	t.Cleanup(func() { r.g.Close() })
	r.g.accounts.SetMaxActive(10)
	if _, err := r.g.accounts.SignIn("gh:1", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := r.g.accounts.SetUsername("gh:1", "Alice"); err != nil {
		t.Fatal(err)
	}

	const leaf, s1 = "p2m-a146ce", "t9-p2m-a146ce-s1"
	labels := func(more ...string) map[string]string {
		l := map[string]string{"trial": "t9", "leaf": leaf, "alias": "N03", "group": "open", "scaffold": "v9", "outline": "1"}
		for i := 0; i+1 < len(more); i += 2 {
			l[more[i]] = more[i+1]
		}
		return l
	}
	add := func(body map[string]any) {
		body["created_by"], body["title"] = "owner", "a title"
		if body["kind"] == nil {
			body["kind"] = "p2m-v8"
		}
		if body["spec"] == nil {
			body["spec"] = map[string]any{}
		}
		r.p2m("", body)
		r.advance(time.Minute)
	}
	claim := func(id string) any {
		r.advance(time.Minute)
		return r.p2m("/claim", map[string]any{"worker": "w1", "task": id, "lease_seconds": 3600})["lease"].(map[string]any)["id"]
	}
	complete := func(id string, lease any, body map[string]any) {
		r.advance(time.Minute)
		body["worker"], body["lease"] = "w1", lease
		r.p2m("/"+id+"/complete", body)
	}

	add(map[string]any{"id": "t8-p2m-0b1c2d-s1", "role": "outline", "labels": map[string]string{"trial": "t8", "leaf": "p2m-0b1c2d"}}) // on the next page
	add(map[string]any{"id": "t5-F01-h02", "kind": "other", "spec": p2mSpec("F01", "CodedSorting.proposition_7_1_transpose",
		map[string]any{"role": "hole", "gen": 1, "index": 2})})
	add(map[string]any{"id": s1, "role": "outline", "labels": labels("hole_states", "lemma:proved,inplace:open")})
	add(map[string]any{"id": s1 + "-h01", "role": "hole", "parent": s1, "hole_id": "h-3f9c0a1b2c3d", "labels": labels("hole", "1")})
	add(map[string]any{"id": s1 + "-h02", "role": "hole", "parent": s1, "needs": []string{s1 + "-h01"}, "hole_id": "h-77d2e4f0a9b1", "labels": labels("hole", "2")})
	add(map[string]any{"id": "t9-p2m-a146ce-s2", "role": "outline", "replaces": s1, "labels": labels("outline", "2")})
	add(map[string]any{"id": s1 + "-h01-a2", "role": "hole", "parent": s1, "retry_of": s1 + "-h01", "labels": labels("hole", "1")})
	add(map[string]any{"id": "t9-p2m-a146ce-s3", "role": "outline", "needs": []string{"t9-p2m-a146ce-s2"}, "labels": labels("outline", "3")})

	lease := claim(s1)
	r.g.tasks.NoteNode("prove2me", s1, nodeClassVolunteer)
	r.g.tasks.NoteNode("prove2me", s1, nodeClassPilot)
	served := func(node, operator string) {
		r.g.served.add(&usageRecord{Time: r.now, Node: node, Operator: operator, Outcome: "ok", Class: ClassScience, Project: "prove2me", Task: s1})
	}
	served("n-0a0a0a0a", AccountPseudonym(secret, "gh:1"))
	served("n-0a0a0a0a", AccountPseudonym(secret, "gh:1"))
	served("p-0123456789ab", AccountPseudonym(secret, "gh:2"))
	complete(s1, lease, map[string]any{"result": map[string]any{"outcome": "outline", "steps": 41, "model_min": 38.5,
		"prompt_tokens": 182000, "cached_tokens": 2950000, "completion_tokens": 24100}})
	complete(s1+"-h01", claim(s1+"-h01"), map[string]any{"closed_by": "reuse:formalpedia:CodedSorting.transpose_le",
		"result": map[string]any{"outcome": "closed", "steps": 0, "prompt_tokens": 0, "completion_tokens": 0}})
	claim(s1 + "-h02")
	r.g.tasks.NoteNode("prove2me", s1+"-h02", nodeClassVolunteer)
	call := &chatReq{class: ClassScience, project: "prove2me", task: s1 + "-h02"}
	r.g.sciAPI.countLive(call, &usageRecord{Time: r.now, Outcome: "ok", Usage: protocol.Usage{PromptTokens: 21000, CachedTokens: 19500, CompletionTokens: 640, DurationMs: 41500}})
	defer r.g.sciAPI.liveStart(call)()
	claim("t9-p2m-a146ce-s2")
	defer r.g.sciAPI.liveStart(&chatReq{class: ClassScience, project: "prove2me", task: "t9-p2m-a146ce-s2"})()

	w, _ := r.call("GET", "/v1/tasks?project=prove2me&limit=7", "", nil)
	if w.Code != 200 {
		t.Fatalf("HTTP %d %s", w.Code, w.Body)
	}
	// `updated` is when the list was built, by the wall clock: the file has the rig's time instead
	body := wallClock(t, w.Body.Bytes(), r.now, "updated")

	// the fixture covers the schema: each key of a task set (not null, not empty) in one of them, and live's
	// updated_at, which is left out before the first counted call, there and not there
	var page map[string]any
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	tasks := page["tasks"].([]any)
	set := map[string]bool{}
	liveAt := map[bool]bool{}
	for _, tk := range tasks {
		for k, v := range tk.(map[string]any) {
			if b, _ := json.Marshal(v); v != nil && string(b) != "{}" && string(b) != "[]" {
				set[k] = true
			}
		}
		if l, ok := tk.(map[string]any)["live"].(map[string]any); ok {
			_, has := l["updated_at"]
			liveAt[has] = true
		}
	}
	for k := range tasks[0].(map[string]any) {
		if !set[k] {
			t.Errorf("no task of the fixture has %s set", k)
		}
	}
	if len(tasks) != 7 || page["next"] == nil || !liveAt[true] || !liveAt[false] {
		t.Errorf("want 7 tasks, a cursor, and live with and without updated_at: %s", body)
	}
	publicGolden(t, "tasks.json", body)
}

// publicAt is the time the golden files have where an answer has the wall clock's (wallClock).
var publicAt = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

// get is the gateway's answer to a GET, with no key, or a failed test.
func get(t *testing.T, g *Gateway, path string) []byte {
	t.Helper()
	w := httptest.NewRecorder()
	g.Handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: HTTP %d %s", path, w.Code, w.Body)
	}
	return w.Body.Bytes()
}

// both checks that each key is set (not null) in one of the objects at path and missing or null in another: the
// golden file then shows the site each optional field both ways.
func both(t *testing.T, body []byte, path string, keys ...string) {
	t.Helper()
	var v any
	json.Unmarshal(body, &v)
	for _, k := range keys {
		set := map[bool]bool{}
		for _, o := range pick(v, strings.Split(path, ".")) {
			x, _ := o.(map[string]any)
			set[x[k] != nil] = true
		}
		if !set[true] || !set[false] {
			t.Errorf("%s.%s: want it set in one and not in another (set: %v)", path, k, set)
		}
	}
}

// GET /v1/stats (stats.go): nodes busy, paused and held; a request from an earlier day (total.since) and today's
// from people and from a project, one of them preempted, with cache reads. `updated` and today's date are the wall
// clock's.
func TestPublicJSONStats(t *testing.T) {
	t.Parallel()
	now := time.Now() // also the gateway's clock for today: a run across UTC midnight keeps one date
	s := newStickyRigCfg(t, Config{Now: func() time.Time { return now }})
	s.node("n-a", "op", 0).inflight = 1
	s.node("n-b", "op", 0).paused = true
	s.node("n-c", "op", 0).routing.held = true
	for _, r := range []usageRecord{
		{Time: time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC), Outcome: "ok", Class: ClassChat, Usage: protocol.Usage{PromptTokens: 100, CompletionTokens: 10}},
		{Time: now, Outcome: "ok", Class: ClassChat, Usage: protocol.Usage{PromptTokens: 200, CachedTokens: 50, CompletionTokens: 20}},
		{Time: now, Outcome: "ok", Class: ClassScience, Project: "prove2me", Usage: protocol.Usage{PromptTokens: 21000, CachedTokens: 19500, CompletionTokens: 640, DurationMs: 41500}},
		{Time: now, Outcome: outcomePreempted, Class: ClassScience, Project: "prove2me", Usage: protocol.Usage{PromptTokens: 3000, CompletionTokens: 5, DurationMs: 2000}},
	} {
		s.g.stats.add(r)
	}
	body := wallClock(t, get(t, s.g, "/v1/stats"), publicAt, "updated")
	today, _ := json.Marshal(now.UTC().Format(time.DateOnly))
	if !bytes.Contains(body, append([]byte(`"date":`), today...)) {
		t.Errorf("today is not %s: %s", today, body)
	}
	fixed, _ := json.Marshal(publicAt.Format(time.DateOnly))
	publicGolden(t, "stats.json", bytes.ReplaceAll(body, today, fixed))
}

// GET /v1/stats/credit (credit_http.go): two named volunteers (one with two nodes), an anonymous one, the
// maintainer's node, and a correction. Credit given now, so today's and the recent averages are stable;
// `updated` and the correction's time are the wall clock's.
func TestPublicJSONCredit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	g := newTestGateway(t, Config{StateDir: dir, Accounts: &AccountsConfig{File: filepath.Join(dir, "accounts.json"),
		PublicURL: "https://site.test", SessionSecret: "public-json-test-secret-0123456789", GitHubClientID: "id", GitHubClientSecret: "secret"}})
	t.Cleanup(func() { g.Close() })
	g.accounts.SetMaxActive(10)
	for i, name := range []string{"Alice", "bob_42", ""} {
		id := "gh:" + strconv.Itoa(i+1)
		if _, err := g.accounts.SignIn(id, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := g.accounts.SetUsername(id, name); name != "" && err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	since := now.Add(-10 * 24 * time.Hour)
	for _, c := range []struct {
		node, account, operator string
		credit                  float64
	}{{"n-a1", "gh:1", "", 1000}, {"n-a2", "gh:1", "", 500}, {"n-b", "gh:2", "", 200}, {"n-c", "gh:3", "", 50}, {"n-home", "", "op-home", 300}} {
		g.credit.grant(c.node, c.account, c.operator, c.credit, since, since, now)
	}
	if err := g.credit.save(); err != nil {
		t.Fatal(err)
	}
	if _, err := AddCreditCorrection(dir, "n-b", -20.5, "counted twice, fixed in the gateway", now); err != nil {
		t.Fatal(err)
	}
	g.applyCreditCorrections()
	publicGolden(t, "credit.json", wallClock(t, get(t, g, "/v1/stats/credit"), publicAt, "updated", "corrections[].time"))
}

// GET /v1/stats/history (history.go): a day from before the classes were counted, days with classes, with and
// without node samples; the hours of the same requests.
func TestPublicJSONHistory(t *testing.T) {
	t.Parallel()
	g := newTestGateway(t, Config{StateDir: t.TempDir(), HistorySample: time.Hour})
	t.Cleanup(func() { g.Close() })
	for _, r := range []usageRecord{rec("2026-11-25", "", "ok", 900, 90), rec("2026-11-26", ClassChat, "ok", 100, 10),
		rec("2026-11-26", ClassScience, "ok", 1000, 50), rec("2026-11-27", ClassAgent, "failed", 7, 0), rec("2026-11-27", ClassChat, "ok", 40, 4)} {
		g.hist.add(r)
	}
	for i, n := range []int{2, 3, 3} {
		g.hist.sample(n, time.Date(2026, 11, 26+i/2, 10+i, 0, 0, 0, time.UTC))
	}
	body := wallClock(t, get(t, g, "/v1/stats/history"), publicAt, "updated")
	both(t, body, "days[]", "classes", "nodes_peak", "nodes_avg")
	both(t, body, "hours[]", "classes")
	publicGolden(t, "history.json", body)
}

// GET /v1/stats/pressure?range=7d (pressure.go): two hours, the first with every part (waits, first tokens,
// outcomes, a hold, a runner's report, a node's timed answer), the second with a sample of no slots only. The
// buckets are the wall clock's last hours; the file has the two hours before publicAt instead.
func TestPublicJSONPressure(t *testing.T) {
	t.Parallel()
	s := newStickyRig(t)
	s.node("n-a", "op", 0).inflight = 1
	p := s.g.press
	h1 := time.Now().UTC().Truncate(time.Hour).Add(-2*time.Hour + 10*time.Minute)
	h2 := h1.Add(time.Hour)
	p.sample(pressSample{Slots: 4, Busy: 3, QueuePeople: 1, QueueScience: 2, Held: 1, ScienceSlots: 3, OpenTasks: 5, Demand: 3, Runners: 1}, h1)
	p.sample(pressSample{Slots: 4, Busy: 1, ScienceSlots: 3, OpenTasks: 2, Demand: 2, Runners: 1}, h1.Add(time.Minute))
	p.queuePeak(2, 4, h1)
	p.wait(ClassChat, 2*time.Second, h1)
	p.wait(ClassScience, 30*time.Second, h1)
	p.firstToken(ClassChat, 3*time.Second, h1)
	p.outcome(pressOK, h1)
	p.outcome(pressRefused, h1)
	p.hold(h1)
	p.node(2*time.Second, 500*time.Millisecond, &engineTimings{PromptMs: 300, PredictedMs: 1200},
		protocol.Usage{PromptTokens: 1000, CachedTokens: 900, CompletionTokens: 30}, h1)
	raw, _ := json.Marshal(report(runnerA, h1, nil))
	if r, err := decodeRunnerReport(raw, h1); err != nil || !p.runner("prove2me", r, h1) {
		t.Fatalf("the runner's report: %v", err)
	}
	p.sample(pressSample{}, h2)

	body := wallClock(t, get(t, s.g, "/v1/stats/pressure?range=7d"), publicAt, "updated")
	for i, h := range []time.Time{h1, h2} {
		old, _ := json.Marshal(h.Format(hourFormat))
		fixed, _ := json.Marshal(publicAt.Add(time.Duration(i-2) * time.Hour).Format(hourFormat))
		if !bytes.Contains(body, old) {
			t.Errorf("no bucket starts at %s: %s", old, body)
		}
		body = bytes.ReplaceAll(body, old, fixed)
	}
	both(t, body, "buckets[]", "utilisation", "runner", "node")
	publicGolden(t, "pressure.json", body)
}

// GET /v1/node/release (noderelease.go): the release as GitHub gave it; fetched_at is the wall clock's.
func TestPublicJSONNodeRelease(t *testing.T) {
	t.Parallel()
	gh := newFakeGitHub(t)
	gh.release(ghRelease("v0.8.0", nil), `"e1"`)
	g := newTestGateway(t, Config{NodeReleaseURL: gh.URL})
	t.Cleanup(func() { g.Close() })
	waitFor(t, func() bool { _, ok := g.nrel.current(); return ok })
	publicGolden(t, "node-release.json", wallClock(t, get(t, g, "/v1/node/release"), publicAt, "fetched_at"))
}

// GET /v1/projects/prove2me/campaigns?limit=3 and .../results?limit=4 (campaigns_http.go): the first page of each,
// so `next` is a cursor. Campaigns preparing, running and finished, items with and without a link and labels;
// results pending, accepted (one a reuse, with every field of it), rejected (a reuse by name only), one with no
// campaign, item, task or link. created_at and updated_at are the wall clock's.
func TestPublicJSONCampaignsAndResults(t *testing.T) {
	t.Parallel()
	const theorems = "https://prove2.me/theorems/"
	g := newTestGateway(t, Config{StateDir: t.TempDir(), Projects: []Project{{ID: "prove2me", KeySHA256: []string{keyHash(testProjectKey)},
		PublicQueue: true, Kinds: []string{"p2m-v8"}, PublicLinks: []string{theorems}}}})
	t.Cleanup(func() { g.Close() })
	r := &taskRig{t: t, g: g, now: publicAt}
	at := func(s string) string { return "2026-11-" + s + ":00Z" }
	item := func(id, uuid string, labels map[string]string) map[string]any {
		it := map[string]any{"id": id, "title": "CodedSorting.proposition_7_1", "role": "open", "labels": labels}
		if uuid != "" {
			it["url"] = theorems + uuid
		}
		return it
	}
	a146 := item("p2m-a146ce", "a146ce0b-1111-4a2b-9c3d-000000000001", map[string]string{"alias": "N03"})
	for id, c := range map[string]map[string]any{
		"t7":  {"status": "finished", "started_at": at("10T08:00"), "ended_at": at("12T20:00"), "items": []any{a146}},
		"t8":  {"status": "finished", "started_at": at("20T08:00"), "ended_at": at("27T20:00"), "text": "Eight leaves.", "items": []any{a146}},
		"t9":  {"status": "running", "started_at": at("28T10:00"), "items": []any{a146, item("p2m-0b1c2d", "", nil)}},
		"t10": {"status": "preparing"},
	} {
		c["title"], c["labels"] = "Trial "+id[1:], map[string]string{"kind": "trial", "scaffold": "v9"}
		r.want(http.StatusCreated, "PUT", "/v1/projects/prove2me/campaigns/"+id, testProjectKey, c)
	}
	for i, res := range []map[string]any{
		{"campaign": "t9", "item": "p2m-a146ce", "task": "t9-p2m-a146ce-s1", "url": theorems + "a146ce0b-1111-4a2b-9c3d-000000000001",
			"state": "accepted", "verdict": "accepted", "submitted_at": at("28T12:00"), "verdict_at": at("28T12:30"), "labels": map[string]string{"kind": "proof"}},
		{"campaign": "t9", "item": "p2m-0b1c2d", "state": "accepted", "verdict": "accepted", "submitted_at": at("28T11:00"), "verdict_at": at("28T11:05"),
			"labels": map[string]string{"kind": "reuse"}, "reuse": map[string]any{"name": "CodedSorting.transpose_le",
				"url": theorems + "0b1c2d3e-2222-4a2b-9c3d-000000000002", "author": "ada", "relation": "same"}},
		{"state": "pending", "submitted_at": at("28T13:00"), "labels": map[string]string{"kind": "proof"}},
		{"campaign": "t8", "item": "p2m-a146ce", "state": "rejected", "verdict": "the proof does not compile", "submitted_at": at("27T09:00"),
			"verdict_at": at("27T09:01"), "labels": map[string]string{"kind": "proof"}, "reuse": map[string]any{"name": "CodedSorting.le_refl"}},
		{"campaign": "t7", "item": "p2m-a146ce", "state": "error", "verdict": "timeout", "submitted_at": at("12T09:00"), "labels": map[string]string{"kind": "proof"}},
	} {
		res["source"], res["external_id"] = "prove2me", "0f6c1d2e-1111-4a2b-9c3d-00000000a00"+strconv.Itoa(i)
		r.want(http.StatusCreated, "POST", "/v1/projects/prove2me/results", testProjectKey, res)
	}
	body := wallClock(t, get(t, g, "/v1/projects/prove2me/campaigns?limit=3"), publicAt, "campaigns[].created_at", "campaigns[].updated_at")
	both(t, body, "campaigns[]", "started_at", "ended_at")
	publicGolden(t, "campaigns.json", body)
	body = wallClock(t, get(t, g, "/v1/projects/prove2me/results?limit=4"), publicAt, "results[].created_at", "results[].updated_at")
	both(t, body, "results[]", "campaign", "item", "task", "url", "reuse", "verdict_at")
	both(t, body, "results[].reuse", "url", "author", "relation")
	publicGolden(t, "results.json", body)
}
