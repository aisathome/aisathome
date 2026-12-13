// Campaign priority over the real HTTP stack: the claim order of trials and benches before and after
// an operator sets a priority, a change in the middle of the queue, a task's order changed after
// posting, who may read and write, and a restart.
//
// SPDX-License-Identifier: Apache-2.0
package e2e

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/aisathome/aisathome/gateway"
)

// withPriorityProjects: sciproj names its campaigns by the trial and campaign labels, in state.
func withPriorityProjects(state string) func(*gateway.Config) {
	return func(c *gateway.Config) {
		withProjects(c)
		c.Projects[0].CampaignLabels = []string{"trial", "campaign"}
		c.StateDir = state
	}
}

func TestCampaignPriorityE2E(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	a := newAcctRigWith(t, 100, nil, withPriorityProjects(state))
	const tasks = "/v1/projects/sciproj/tasks"
	const camps = "/v1/projects/sciproj/campaigns/"
	post := func(id string, order int, trial string) {
		t.Helper()
		body := map[string]any{"id": id, "kind": "p2m-v7", "created_by": "owner", "order": order, "spec": map[string]any{"task": id},
			"labels": map[string]string{"trial": trial}}
		if code, out := taskCall(t, a, "POST", tasks, projectKey, body); code != 201 {
			t.Fatalf("create %s: HTTP %d %v", id, code, out)
		}
	}
	claim := func(worker string) string {
		t.Helper()
		code, out := taskCall(t, a, "POST", tasks+"/claim", projectKey, map[string]any{"worker": worker})
		if code != 200 {
			t.Fatalf("claim: HTTP %d %v", code, out)
		}
		return out["task"].(map[string]any)["id"].(string)
	}
	queue := func() []string {
		t.Helper()
		code, out := taskCall(t, a, "GET", tasks+"?state=queued", projectKey, nil)
		if code != 200 {
			t.Fatalf("list: HTTP %d %v", code, out)
		}
		var ids []string
		for _, x := range out["tasks"].([]any) {
			ids = append(ids, x.(map[string]any)["id"].(string))
		}
		return ids
	}
	wantQueue := func(want ...string) {
		t.Helper()
		if got := queue(); !slices.Equal(got, want) {
			t.Fatalf("claim order %v, want %v", got, want)
		}
	}
	put := func(campaign string, body map[string]any, key string, want int) map[string]any {
		t.Helper()
		code, out := taskCall(t, a, "PUT", camps+campaign+"/priority", key, body)
		if code != want {
			t.Fatalf("PUT %s priority %v: HTTP %d %v, want %d", campaign, body, code, out, want)
		}
		return out
	}

	// tonight's queue: the bench's orders sit below the trial's band, so today it goes first
	for i := range 3 {
		post(fmt.Sprintf("bench-v20-%d", i), 23903+i, "bench-v20")
		post(fmt.Sprintf("t27-%d", i), 27001+i, "t27")
	}
	wantQueue("bench-v20-0", "bench-v20-1", "bench-v20-2", "t27-0", "t27-1", "t27-2")
	if id := claim("runner-1"); id != "bench-v20-0" {
		t.Fatalf("before any priority the bench goes first, as today: %s", id)
	}

	// the default policy, one command: the bench's class (from its id) ranks it after the trial
	out := put("bench-v20", map[string]any{"by": "agent-1", "reason": "D1: trials first"}, projectKey, 200)
	if p := out["priority"].(map[string]any); p["class"] != "bench" || p["priority"] != -100.0 || p["queued"] != 2.0 {
		t.Fatalf("bench-v20: %v", out)
	}
	if id := claim("runner-2"); id != "t27-0" {
		t.Fatalf("after the policy the trial goes first: %s", id)
	}
	// mid-queue: the bench back in front, then a task's own order within the trial
	put("bench-v20", map[string]any{"by": "agent-1", "priority": 10}, projectKey, 200)
	wantQueue("bench-v20-1", "bench-v20-2", "t27-1", "t27-2")
	if code, out := taskCall(t, a, "POST", tasks+"/t27-2/order", projectKey, map[string]any{"order": 1, "by": "agent-1"}); code != 200 {
		t.Fatalf("order: HTTP %d %v", code, out)
	}
	put("bench-v20", map[string]any{"by": "agent-1", "priority": nil}, projectKey, 200)
	wantQueue("t27-2", "t27-1", "bench-v20-1", "bench-v20-2")

	// who: another project's key and an admin session write nothing; the admin reads
	put("bench-v20", map[string]any{"by": "x", "priority": 999}, unlimitedKey, 403)
	put("bench-v20", map[string]any{"by": "x", "priority": 999}, "", 401)
	admin, _ := a.signIn(t, 1)
	req, _ := http.NewRequest("PUT", a.gw.URL+camps+"bench-v20/priority", strings.NewReader(`{"by":"x","priority":999}`))
	req.Header.Set("Cookie", admin)
	req.Header.Set("Content-Type", "application/json")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 401 {
		t.Fatalf("an admin session writes a priority: %v %v", err, resp.StatusCode)
	}
	if resp, page := a.get(t, "/v1/projects/sciproj/priorities", admin); resp.StatusCode != 200 || !strings.Contains(page, `"bench-v20"`) {
		t.Fatalf("admin reads the priorities: HTTP %d %s", resp.StatusCode, page)
	}
	if code, _ := taskCall(t, a, "GET", "/v1/projects/sciproj/priorities", unlimitedKey, nil); code != 403 {
		t.Fatalf("another project reads the priorities: HTTP %d", code)
	}
	wantQueue("t27-2", "t27-1", "bench-v20-1", "bench-v20-2")

	// a restart keeps the record and the changed order
	a.gw.Close()
	if err := a.g.Close(); err != nil {
		t.Fatal(err)
	}
	a = newAcctRigWith(t, 100, nil, withPriorityProjects(state))
	wantQueue("t27-2", "t27-1", "bench-v20-1", "bench-v20-2")
	if code, out := taskCall(t, a, "DELETE", camps+"bench-v20/priority", projectKey, map[string]any{"by": "agent-1"}); code != 200 {
		t.Fatalf("delete: HTTP %d %v", code, out)
	}
	wantQueue("t27-2", "bench-v20-1", "bench-v20-2", "t27-1") // no record: by order again (t27-2 now has order 1)
}
