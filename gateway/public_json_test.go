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
	"os"
	"path/filepath"
	"reflect"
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
	r.g.tasks.noteNode("prove2me", s1, nodeClassVolunteer)
	r.g.tasks.noteNode("prove2me", s1, nodeClassPilot)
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
	r.g.tasks.noteNode("prove2me", s1+"-h02", nodeClassVolunteer)
	call := &chatReq{class: ClassScience, project: "prove2me", task: s1 + "-h02"}
	r.g.countLive(call, &usageRecord{Time: r.now, Outcome: "ok", Usage: protocol.Usage{PromptTokens: 21000, CachedTokens: 19500, CompletionTokens: 640, DurationMs: 41500}})
	defer r.g.liveStart(call)()
	claim("t9-p2m-a146ce-s2")
	defer r.g.liveStart(&chatReq{class: ClassScience, project: "prove2me", task: "t9-p2m-a146ce-s2"})()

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
