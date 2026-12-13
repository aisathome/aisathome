// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// prioRig: prove2me with campaign_labels trial and campaign (a public queue), and lab with no campaign
// labels, in dir, logging to log (nil: nowhere).
func prioRig(t *testing.T, dir string, log *bytes.Buffer) *taskRig {
	t.Helper()
	r := &taskRig{t: t, now: time.Date(2026, 12, 6, 20, 0, 0, 0, time.UTC)}
	cfg := Config{TasksNow: r.clock, StateDir: dir, Projects: []Project{
		{ID: "prove2me", KeySHA256: []string{keyHash(testProjectKey)}, PublicQueue: true, Kinds: []string{"p2m-v7"},
			CampaignLabels: []string{"trial", "campaign"}},
		{ID: "lab", KeySHA256: []string{keyHash(otherProjectKey)}},
	}}
	var g *Gateway
	if log != nil {
		var err error
		if g, err = New(cfg, slog.New(slog.NewTextHandler(log, nil))); err != nil {
			t.Fatal(err)
		}
	} else {
		g = newTestGateway(t, cfg)
	}
	r.g = g
	t.Cleanup(func() { g.Close() })
	return r
}

const prioPath = "/v1/projects/prove2me/campaigns/"

// post creates a prove2me task through the API with an order and labels.
func (r *taskRig) post(id string, order int, labels map[string]string) {
	r.t.Helper()
	r.want(http.StatusCreated, "POST", p2mTasks, testProjectKey, map[string]any{"id": id, "kind": "other", "title": id,
		"created_by": "owner", "order": order, "spec": map[string]any{"leaf": id}, "labels": labels})
}

// queued is the prove2me queue's queued task ids in claim order, as the list shows them.
func (r *taskRig) queued() []string {
	r.t.Helper()
	out := r.want(http.StatusOK, "GET", p2mTasks+"?state=queued", testProjectKey, nil)
	var ids []string
	for _, t := range out["tasks"].([]any) {
		ids = append(ids, t.(map[string]any)["id"].(string))
	}
	return ids
}

func (r *taskRig) wantQueue(want ...string) {
	r.t.Helper()
	if got := r.queued(); !slices.Equal(got, want) {
		r.t.Fatalf("claim order %v, want %v", got, want)
	}
}

// claimNext claims the next prove2me task as the gateway picks it and returns its id.
func (r *taskRig) claimNext() string {
	r.t.Helper()
	out := r.want(http.StatusOK, "POST", p2mTasks+"/claim", testProjectKey, map[string]any{"worker": "w1"})
	return out["task"].(map[string]any)["id"].(string)
}

func (r *taskRig) setPrio(campaign string, body map[string]any) map[string]any {
	r.t.Helper()
	if _, ok := body["by"]; !ok {
		body["by"] = "agent-1"
	}
	return r.want(http.StatusOK, "PUT", prioPath+campaign+"/priority", testProjectKey, body)
}

// t27 and bench-v20 as on 2026-12-06: the bench's orders (23903...) are below the trial's band
// (27001...), and a task of no campaign has order 0.
func (r *taskRig) postTonight() {
	r.t.Helper()
	r.post("t27-a", 27001, map[string]string{"trial": "t27"})
	r.post("bench-v20-a", 23903, map[string]string{"trial": "bench-v20"})
	r.post("t27-b", 27002, map[string]string{"trial": "t27"})
	r.post("bench-v20-b", 23904, map[string]string{"trial": "bench-v20"})
	r.post("t27-sub", 27500, map[string]string{"campaign": "t27"}) // a submission: the campaign label
	r.post("loose", 0, nil)
}

// Without a priority record the claim order is the old one (order, then creation), whatever the
// campaigns' classes; the list carries no priority.
func TestCampaignPriorityNoneIsTheOldOrder(t *testing.T) {
	t.Parallel()
	r := prioRig(t, t.TempDir(), nil)
	r.postTonight()
	r.wantQueue("loose", "bench-v20-a", "bench-v20-b", "t27-a", "t27-b", "t27-sub")
	out := r.want(http.StatusOK, "GET", p2mTasks, testProjectKey, nil)
	if strings.Contains(w2s(out), `"priority"`) {
		t.Fatalf("a task list without records shows a priority: %v", out)
	}
	if id := r.claimNext(); id != "loose" {
		t.Fatalf("first claim %s, want loose", id)
	}
	// the bench's class is known from its id, but without a record it ranks as before
	p := r.want(http.StatusOK, "GET", prioPath+"bench-v20/priority", testProjectKey, nil)["priority"].(map[string]any)
	if p["class"] != "bench" || p["priority"] != 0.0 || p["source"] != "none" || p["queued"] != 2.0 {
		t.Fatalf("bench-v20 without a record: %v", p)
	}
}

// The default policy: a record without a number takes its class's default, so a bench goes after the
// trials and after tasks of no campaign; a number puts it anywhere, changed mid-queue, and takes
// effect at the next claim. null goes back to the class default, DELETE to no record (the old order).
func TestCampaignPriorityReorders(t *testing.T) {
	t.Parallel()
	r := prioRig(t, t.TempDir(), nil)
	r.postTonight()
	out := r.setPrio("bench-v20", map[string]any{"reason": "D1: trials first"})
	p := out["priority"].(map[string]any)
	if out["changed"] != true || p["class"] != "bench" || p["priority"] != -100.0 || p["source"] != "class" || p["set_by"] != "agent-1" {
		t.Fatalf("bench default: %v", out)
	}
	r.wantQueue("loose", "t27-a", "t27-b", "t27-sub", "bench-v20-a", "bench-v20-b")
	if id := r.claimNext(); id != "loose" {
		t.Fatalf("claim %s, want loose", id)
	}
	// the trial above everything: its order still ranks within it
	r.setPrio("t27", map[string]any{"priority": 50})
	r.wantQueue("t27-a", "t27-b", "t27-sub", "bench-v20-a", "bench-v20-b")
	// the bench first after all, by an explicit number
	r.setPrio("bench-v20", map[string]any{"priority": 100, "reason": "the owner wants the bench tonight"})
	r.wantQueue("bench-v20-a", "bench-v20-b", "t27-a", "t27-b", "t27-sub")
	if id := r.claimNext(); id != "bench-v20-a" {
		t.Fatalf("claim %s, want bench-v20-a", id)
	}
	// list and get show each task's priority
	out = r.want(http.StatusOK, "GET", p2mTasks+"/t27-a", testProjectKey, nil)
	if out["task"].(map[string]any)["priority"] != 50.0 {
		t.Fatalf("t27-a's priority: %v", out["task"])
	}
	// null: the class default again (bench -100)
	r.setPrio("bench-v20", map[string]any{"priority": nil})
	r.wantQueue("t27-a", "t27-b", "t27-sub", "bench-v20-b")
	// a class changes the default
	r.setPrio("t27", map[string]any{"priority": nil, "class": "probe"})
	r.wantQueue("bench-v20-b", "t27-a", "t27-b", "t27-sub")
	// DELETE: no record, the old order
	r.want(http.StatusOK, "DELETE", prioPath+"t27/priority", testProjectKey, map[string]any{"by": "agent-1"})
	r.want(http.StatusOK, "DELETE", prioPath+"bench-v20/priority", testProjectKey, map[string]any{"by": "agent-1", "reason": "done"})
	r.wantQueue("bench-v20-b", "t27-a", "t27-b", "t27-sub")
	r.want(http.StatusNotFound, "DELETE", prioPath+"t27/priority", testProjectKey, map[string]any{"by": "agent-1"})
	ps := r.want(http.StatusOK, "GET", "/v1/projects/prove2me/priorities", testProjectKey, nil)
	if len(ps["priorities"].([]any)) != 0 || ps["class_priority"].(map[string]any)["bench"] != -100.0 {
		t.Fatalf("priorities after the deletes: %v", ps)
	}
}

// A task that came back from a lease still goes first, whatever its campaign's priority; a task that
// names two campaigns with records takes the higher; a project without campaign labels ignores records.
func TestCampaignPriorityRequeuedFirstAndLabels(t *testing.T) {
	t.Parallel()
	r := prioRig(t, t.TempDir(), nil)
	r.postTonight()
	r.post("both", 99, map[string]string{"trial": "bench-v20", "campaign": "t28"})
	r.setPrio("bench-v20", map[string]any{})
	r.setPrio("t28", map[string]any{"priority": 10})
	r.wantQueue("both", "loose", "t27-a", "t27-b", "t27-sub", "bench-v20-a", "bench-v20-b")
	r.want(http.StatusOK, "DELETE", prioPath+"t28/priority", testProjectKey, map[string]any{"by": "agent-1"})
	r.wantQueue("loose", "t27-a", "t27-b", "t27-sub", "both", "bench-v20-a", "bench-v20-b")
	// bench-v20-a leased and given back: requeued, so first
	lease := r.claimFor("prove2me", "bench-v20-a")
	r.want(http.StatusOK, "POST", p2mTasks+"/bench-v20-a/fail", testProjectKey, map[string]any{"worker": "w1", "lease": lease, "requeue": true})
	r.wantQueue("bench-v20-a", "loose", "t27-a", "t27-b", "t27-sub", "both", "bench-v20-b")

	// lab has no campaign labels: a record changes nothing there
	for i, id := range []string{"b-1", "t-1"} {
		r.want(http.StatusCreated, "POST", tasksPath, otherProjectKey, map[string]any{"id": id, "kind": "other", "created_by": "o",
			"order": []int{1, 2}[i], "spec": map[string]any{}, "labels": map[string]string{"trial": map[string]string{"b-1": "bench-x", "t-1": "t9"}[id]}})
	}
	r.want(http.StatusOK, "PUT", "/v1/projects/lab/campaigns/t9/priority", otherProjectKey, map[string]any{"priority": 500, "by": "x"})
	out := r.want(http.StatusOK, "GET", tasksPath+"?state=queued", otherProjectKey, nil)
	if ts := out["tasks"].([]any); ts[0].(map[string]any)["id"] != "b-1" {
		t.Fatalf("lab without campaign labels reordered: %v", ts)
	}
}

// The public queue lists the queued tasks in the claim order with priorities.
func TestCampaignPriorityPublicQueue(t *testing.T) {
	t.Parallel()
	r := prioRig(t, t.TempDir(), nil)
	r.postTonight()
	r.setPrio("bench-v20", map[string]any{})
	_, _, out := r.publicQueue()
	var ids []string
	for _, t := range out["tasks"].([]any) {
		ids = append(ids, t.(map[string]any)["id"].(string))
	}
	if want := []string{"loose", "t27-a", "t27-b", "t27-sub", "bench-v20-a", "bench-v20-b"}; !slices.Equal(ids, want) {
		t.Fatalf("public queue %v, want %v", ids, want)
	}
}

// Writes take the project's own key; reads its key (or an admin's session); bodies are checked.
func TestCampaignPriorityAuthAndChecks(t *testing.T) {
	t.Parallel()
	r := prioRig(t, t.TempDir(), nil)
	r.post("t27-a", 27001, map[string]string{"trial": "t27"})
	body := map[string]any{"priority": 5, "by": "agent-1"}
	for _, c := range []struct {
		key  string
		want int
	}{{"", 401}, {"ak-not-a-project-key-at-all-000", 401}, {otherProjectKey, 403}} {
		r.want(c.want, "PUT", prioPath+"t27/priority", c.key, body)
		r.want(c.want, "DELETE", prioPath+"t27/priority", c.key, map[string]any{"by": "agent-1"})
		r.want(c.want, "GET", prioPath+"t27/priority", c.key, nil)
		r.want(c.want, "GET", "/v1/projects/prove2me/priorities", c.key, nil)
		r.want(c.want, "POST", p2mTasks+"/t27-a/order", c.key, map[string]any{"order": 1, "by": "agent-1"})
	}
	for _, b := range []map[string]any{
		{"priority": 5},                                // no by
		{"priority": 5, "by": "has space"},             // not an id
		{"priority": 5, "by": testProjectKey},          // a key
		{"priority": 1001, "by": "a"},                  // out of range
		{"priority": -1001, "by": "a"},                 // out of range
		{"priority": 1.5, "by": "a"},                   // not an integer
		{"priority": "high", "by": "a"},                // not a number
		{"class": "nightly", "by": "a"},                // not a class
		{"priority": 5, "by": "a", "reason": "x\x01y"}, // control character
		{"priority": 5, "by": "a", "reason": strings.Repeat("x", 201)},
		{"priority": 5, "by": "a", "unknown": true}, // unknown field
	} {
		r.want(400, "PUT", prioPath+"t27/priority", testProjectKey, b)
	}
	r.want(404, "PUT", prioPath+"has%20space/priority", testProjectKey, body)
	r.want(400, "DELETE", prioPath+"t27/priority", testProjectKey, map[string]any{})
	if ps := r.want(200, "GET", "/v1/projects/prove2me/priorities", testProjectKey, nil); len(ps["priorities"].([]any)) != 0 {
		t.Fatalf("a refused write left a record: %v", ps)
	}
	r.wantQueue("t27-a")
}

// The same write again changes nothing (no new change, set_at kept); the record keeps its last
// changes; every write is logged with who and why.
func TestCampaignPriorityIdempotentAndAudited(t *testing.T) {
	t.Parallel()
	var log bytes.Buffer
	r := prioRig(t, t.TempDir(), &log)
	first := r.setPrio("bench-v20", map[string]any{"priority": -5, "reason": "D1"})
	r.advance(time.Minute)
	again := r.setPrio("bench-v20", map[string]any{"priority": -5, "reason": "D1 again"})
	if again["changed"] != false || again["priority"].(map[string]any)["set_at"] != first["priority"].(map[string]any)["set_at"] {
		t.Fatalf("the same write again: %v (first %v)", again, first)
	}
	for i := range maxPriorityChanges + 3 {
		r.setPrio("bench-v20", map[string]any{"priority": i})
	}
	p := r.want(200, "GET", prioPath+"bench-v20/priority", testProjectKey, nil)["priority"].(map[string]any)
	ch := p["changes"].([]any)
	if len(ch) != maxPriorityChanges || ch[len(ch)-1].(map[string]any)["priority"] != float64(maxPriorityChanges+2) {
		t.Fatalf("changes: %v", ch)
	}
	r.want(200, "DELETE", prioPath+"bench-v20/priority", testProjectKey, map[string]any{"by": "owner", "reason": "back to normal"})
	l := log.String()
	for _, want := range []string{`msg="campaign priority set" project=prove2me campaign=bench-v20 class=bench priority=-5 explicit=true was=none by=agent-1 reason=D1`,
		`msg="campaign priority cleared" project=prove2me campaign=bench-v20`, `by=owner reason="back to normal"`} {
		if !strings.Contains(l, want) {
			t.Errorf("log lacks %q:\n%s", want, l)
		}
	}
	if strings.Count(l, `msg="campaign priority set"`) != 1+maxPriorityChanges+3 {
		t.Errorf("an unchanged write was logged:\n%s", l)
	}
}

// Records live in state_dir and are read again after a restart; a file that does not parse is left
// out (the old order), as a damaged task file is.
func TestCampaignPriorityPersists(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r := prioRig(t, dir, nil)
	r.postTonight()
	r.setPrio("bench-v20", map[string]any{})
	r.g.Close()
	r = prioRig(t, dir, nil)
	r.wantQueue("loose", "t27-a", "t27-b", "t27-sub", "bench-v20-a", "bench-v20-b")
	r.g.Close()
	if err := os.WriteFile(filepath.Join(dir, "priorities-prove2me.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	r = prioRig(t, dir, nil)
	r.wantQueue("loose", "bench-v20-a", "bench-v20-b", "t27-a", "t27-b", "t27-sub")
	if b, err := os.ReadFile(filepath.Join(dir, "priorities-prove2me.json.unreadable")); err != nil || string(b) != "{not json" {
		t.Fatalf("the unreadable file was not kept aside: %q %v", b, err)
	}
	r.g.Close()
	// one damaged record (a priority that is no number) loses only itself
	bad := `{"campaigns":{"bench-v20":{"class":"bench","set_at":"2026-12-06T20:00:00Z","set_by":"a"},` +
		`"t27":{"class":"trial","priority":"high","set_at":"2026-12-06T20:00:00Z","set_by":"a"}}}`
	if err := os.WriteFile(filepath.Join(dir, "priorities-prove2me.json"), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	r = prioRig(t, dir, nil)
	r.wantQueue("loose", "t27-a", "t27-b", "t27-sub", "bench-v20-a", "bench-v20-b")
}

// A write that does not reach the disk answers 503 and changes nothing.
func TestCampaignPriorityWriteFails(t *testing.T) {
	t.Parallel()
	r := prioRig(t, t.TempDir(), nil)
	r.postTonight()
	r.g.tasks.mu.Lock()
	r.g.tasks.write = func(string, []byte) error { return os.ErrPermission }
	r.g.tasks.mu.Unlock()
	r.want(http.StatusServiceUnavailable, "PUT", prioPath+"bench-v20/priority", testProjectKey, map[string]any{"by": "a"})
	r.g.tasks.mu.Lock()
	r.g.tasks.write = writeFileAtomic
	r.g.tasks.mu.Unlock()
	r.wantQueue("loose", "bench-v20-a", "bench-v20-b", "t27-a", "t27-b", "t27-sub")
}

// A task's order changes while it is open: the claim order follows, the task has an "order" event,
// a repeated create with the order it was posted with is the same task (200), a finished task 409,
// and a cancelled task that never ran can still be posted again.
func TestTaskOrderChange(t *testing.T) {
	t.Parallel()
	r := prioRig(t, t.TempDir(), nil)
	r.postTonight()
	out := r.want(200, "POST", p2mTasks+"/t27-b/order", testProjectKey, map[string]any{"order": -1, "by": "agent-1", "reason": "the long leaf first"})
	if out["order"] != -1.0 || out["state"] != "queued" {
		t.Fatalf("order: %v", out)
	}
	r.wantQueue("t27-b", "loose", "bench-v20-a", "bench-v20-b", "t27-a", "t27-sub")
	task := r.want(200, "GET", p2mTasks+"/t27-b", testProjectKey, nil)["task"].(map[string]any)
	ev := task["events"].([]any)
	if last := ev[len(ev)-1].(map[string]any); last["what"] != "order" || last["note"] != "27002 -> -1 by agent-1: the long leaf first" ||
		task["posted_order"] != 27002.0 {
		t.Fatalf("task after the order change: %v", task)
	}
	// the research tool's create, repeated with the order it posted
	r.want(200, "POST", p2mTasks, testProjectKey, map[string]any{"id": "t27-b", "kind": "other", "title": "t27-b",
		"created_by": "owner", "order": 27002, "spec": map[string]any{"leaf": "t27-b"}, "labels": map[string]string{"trial": "t27"}})
	r.want(409, "POST", p2mTasks, testProjectKey, map[string]any{"id": "t27-b", "kind": "other", "title": "t27-b",
		"created_by": "owner", "order": -1, "spec": map[string]any{"leaf": "t27-b"}, "labels": map[string]string{"trial": "t27"}})
	// the same order again: nothing changes
	before := len(ev)
	r.want(200, "POST", p2mTasks+"/t27-b/order", testProjectKey, map[string]any{"order": -1, "by": "agent-1"})
	if n := len(r.want(200, "GET", p2mTasks+"/t27-b", testProjectKey, nil)["task"].(map[string]any)["events"].([]any)); n != before {
		t.Fatalf("an unchanged order added an event: %d, was %d", n, before)
	}
	r.want(400, "POST", p2mTasks+"/t27-b/order", testProjectKey, map[string]any{"by": "agent-1"})
	r.want(400, "POST", p2mTasks+"/t27-b/order", testProjectKey, map[string]any{"order": maxTaskOrder + 1, "by": "agent-1"})
	r.want(400, "POST", p2mTasks+"/t27-b/order", testProjectKey, map[string]any{"order": 3})
	r.want(404, "POST", p2mTasks+"/nosuch/order", testProjectKey, map[string]any{"order": 3, "by": "agent-1"})
	r.done("prove2me", "loose")
	r.want(409, "POST", p2mTasks+"/loose/order", testProjectKey, map[string]any{"order": 3, "by": "agent-1"})
	// cancelled after an order change, never ran: posted again
	r.want(200, "POST", p2mTasks+"/t27-a/order", testProjectKey, map[string]any{"order": 5, "by": "agent-1"})
	r.want(200, "POST", p2mTasks+"/t27-a/cancel", testProjectKey, map[string]any{"reason": "withdrawn"})
	r.want(201, "POST", p2mTasks, testProjectKey, map[string]any{"id": "t27-a", "kind": "other", "title": "t27-a",
		"created_by": "owner", "order": 27001, "spec": map[string]any{"leaf": "t27-a"}, "labels": map[string]string{"trial": "t27"},
		"repost_cancelled": true})
}

// campaign_labels is checked with the config.
func TestCampaignLabelsConfig(t *testing.T) {
	t.Parallel()
	for _, labels := range [][]string{{}, {"Trial"}, {"trial", "trial"}, {"a", "b", "c", "d", "e"}} {
		_, err := newProjectTable([]Project{{ID: "p", KeySHA256: []string{keyHash(testProjectKey)}, CampaignLabels: labels}})
		if err == nil || !strings.Contains(err.Error(), "campaign_labels") {
			t.Errorf("campaign_labels %q: %v", labels, err)
		}
	}
	tbl, err := newProjectTable([]Project{{ID: "p", KeySHA256: []string{keyHash(testProjectKey)}, CampaignLabels: []string{"trial"}}})
	if err != nil || !slices.Equal(tbl.byID["p"].CampaignLabels, []string{"trial"}) {
		t.Fatalf("campaign_labels [trial]: %v", err)
	}
	// without campaign_labels, campaign_auto_finish's labels name the campaign
	g := newTestGateway(t, Config{Projects: []Project{{ID: "p", KeySHA256: []string{keyHash(testProjectKey)}, CampaignAutoFinish: p2mAuto()}}})
	defer g.Close()
	if got := g.sciAPI.campaignLabels("p"); !slices.Equal(got, []string{"trial", "campaign"}) {
		t.Fatalf("labels from campaign_auto_finish: %v", got)
	}
}

func w2s(v map[string]any) string { return string(statusJSON(v)) }
