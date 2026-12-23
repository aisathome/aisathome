// A write that fails is a crash of that project's queue (internal/taskq): these tests inject a full disk
// and hold the gateway's answers to it. What the store holds after a failed write, in memory and on
// disk, is tested in internal/taskq.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/taskq"
)

func anyFile(string) bool { return true }

func taskFile(dir, id string) string { return filepath.Join(dir, "tasks-lab", id+".json") }

// diskFull fails the writes of the files that match, with what a full disk gives.
func (r *taskRig) diskFull(match func(path string) bool) {
	r.g.tasks.SetWrite(func(path string, raw []byte) error {
		if match(path) {
			return syscall.ENOSPC
		}
		return writeFileAtomic(path, raw)
	})
}

func (r *taskRig) diskBack() { r.g.tasks.SetWrite(nil) }

func unavailable(t *testing.T, code int, what string) {
	t.Helper()
	if code != http.StatusServiceUnavailable {
		t.Fatalf("%s: HTTP %d, want 503", what, code)
	}
}

// Every call that changes a task answers 503 when its write fails, and works when repeated once the
// disk is back. That such a call changes nothing, in memory or on disk, also with a read-only
// directory, is internal/taskq's TestFailedWriteChangesNothing.
func TestEveryCallReportsAFailedWrite(t *testing.T) {
	t.Parallel()
	calls := []struct {
		name string
		do   func(r *taskRig, lease string) int
	}{
		{"create", func(r *taskRig, _ string) int {
			w, _ := r.call("POST", tasksPath, testProjectKey, newTask("N", "p2m-v7"))
			return w.Code
		}},
		{"claim", func(r *taskRig, _ string) int {
			w, _ := r.call("POST", tasksPath+"/claim", testProjectKey, map[string]any{"worker": "w2"})
			return w.Code
		}},
		{"heartbeat", func(r *taskRig, lease string) int { return r.lease("L", "heartbeat", "w1", lease, nil).Code }},
		{"complete", func(r *taskRig, lease string) int {
			return r.lease("L", "complete", "w1", lease, map[string]any{"result": okResult}).Code
		}},
		{"fail", func(r *taskRig, lease string) int {
			return r.lease("L", "fail", "w1", lease, map[string]any{"reason": "boom"}).Code
		}},
		{"give back", func(r *taskRig, lease string) int {
			return r.lease("L", "fail", "w1", lease, map[string]any{"reason": "spot stop", "requeue": true}).Code
		}},
		{"cancel", func(r *taskRig, _ string) int {
			w, _ := r.call("POST", tasksPath+"/Q/cancel", testProjectKey, map[string]any{"reason": "no"})
			return w.Code
		}},
		{"max_tries", func(r *taskRig, _ string) int {
			w, _ := r.call("POST", tasksPath+"/Q/max_tries", testProjectKey, map[string]any{"max_tries": 7})
			return w.Code
		}},
		{"complete, closed by another", func(r *taskRig, lease string) int {
			return r.lease("L", "complete", "w1", lease, map[string]any{"result": map[string]any{"outcome": "closed"}, "closed_by": "reuse:formalpedia:foo"}).Code
		}},
		{"cancel, closed by another", func(r *taskRig, _ string) int {
			w, _ := r.call("POST", tasksPath+"/Q/cancel", testProjectKey, map[string]any{"reason": "hole closed", "closed_by": "t6-x-h01"})
			return w.Code
		}},
		{"exported", func(r *taskRig, _ string) int {
			seen := r.g.tasks.Get("lab", "D").UpdatedAt
			w, _ := r.call("POST", tasksPath+"/D/exported", testProjectKey, map[string]any{"seen": seen})
			return w.Code
		}},
	}
	for _, c := range calls {
		t.Run(c.name, func(t *testing.T) {
			r := newTaskRig(t, t.TempDir())
			r.create("D", "p2m-v7")
			r.lease("D", "complete", "w1", r.claimID("w1", "D"), map[string]any{"result": okResult})
			r.create("L", "p2m-v7")
			lease := r.claimID("w1", "L")
			r.create("Q", "p2m-v7")
			r.diskFull(anyFile)
			unavailable(t, c.do(r, lease), c.name)
			r.diskBack()
			if code := c.do(r, lease); code >= 300 {
				t.Fatalf("repeated: HTTP %d", code)
			}
		})
	}
}

// The answer of a refused write says to come back; the runner reads any 5xx that way and keeps its
// result.
func TestFailedWriteAnswer(t *testing.T) {
	t.Parallel()
	r := newTaskRig(t, t.TempDir())
	r.diskFull(anyFile)
	w, out := r.call("POST", tasksPath, testProjectKey, newTask("N", "p2m-v7"))
	unavailable(t, w.Code, "create")
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
	msg := out["error"].(map[string]any)["message"].(string)
	if !strings.Contains(msg, "nothing changed") || strings.Contains(msg, "no space") || strings.Contains(msg, "tasks-") {
		t.Fatalf("message %q", msg)
	}
}

// A disk that does not answer is a 503, never an empty queue, and comes back by itself.
func TestUnreadableQueueIsNotEmpty(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	dir := t.TempDir()
	r := newTaskRig(t, dir)
	r.create("T-A", "p2m-v7")
	r.g.Close()
	r = newTaskRig(t, dir)
	tasks := filepath.Join(dir, "tasks-lab")
	if err := os.Chmod(tasks, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(tasks, 0o700) })
	for _, c := range []struct{ method, path string }{{"GET", tasksPath}, {"GET", tasksPath + "/T-A"}} {
		w, _ := r.call(c.method, c.path, testProjectKey, nil)
		unavailable(t, w.Code, c.method+" "+c.path)
	}
	w, _ := r.call("POST", tasksPath, testProjectKey, newTask("T-A", "p2m-v7"))
	unavailable(t, w.Code, "create over a task it cannot see")
	var d opsData
	r.g.opsTasks(&d, "lab", r.now)
	if !strings.Contains(d.TaskCounts, "cannot be read") {
		t.Fatalf("the ops card says %q", d.TaskCounts)
	}
	if err := os.Chmod(tasks, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := r.state("T-A"); got != taskq.TaskQueued {
		t.Fatalf("state %q", got)
	}
}

// A list during a fault tries a failing write once per sweep, not once per chain: each try after a
// failed write reads the whole queue again.
func TestListDuringAFaultStaysCheap(t *testing.T) {
	t.Parallel()
	r := newTaskRig(t, t.TempDir())
	r.create("T1.a-A", "p2m-v7")
	r.create("T2.a-A", "p2m-v7")
	r.create("T3.a-A", "p2m-v7")
	r.create("T4.a-A", "p2m-v7")
	r.claim("w1", 60)
	r.advance(2 * time.Minute) // an expired lease: every sweep tries to write
	tries := 0
	r.g.tasks.SetWrite(func(string, []byte) error {
		tries++
		return syscall.ENOSPC
	})
	if w, out := r.call("GET", tasksPath, testProjectKey, nil); w.Code != 200 || len(out["tasks"].([]any)) != 4 {
		t.Fatalf("list: HTTP %d %s", w.Code, w.Body)
	}
	if tries > 2 {
		t.Fatalf("%d tries for one list", tries)
	}
}
