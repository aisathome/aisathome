// A write that fails is a crash of that project's queue (store.go): these tests inject a full disk
// and a read-only directory and hold the store to it, through the store's own calls. What the
// gateway answers over HTTP for such a call is tested in package gateway.
//
// SPDX-License-Identifier: Apache-2.0
package taskq

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// rig is a store in dir ("": in memory only) with a clock the test moves. Nothing in a Store runs on
// its own goroutine, so the clock needs no lock.
type rig struct {
	t   *testing.T
	dir string
	now time.Time
	s   *Store
}

func newRig(t *testing.T, dir string) *rig {
	t.Helper()
	r := &rig{t: t, dir: dir, now: time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)}
	r.s = r.store()
	return r
}

// store opens a new store on the rig's directory and clock, as a restart of the gateway does.
func (r *rig) store() *Store {
	return New(r.dir, slog.New(slog.DiscardHandler), Options{
		Now:          func() time.Time { return r.now },
		ValidProject: func(string) bool { return true },
	})
}

func (r *rig) advance(d time.Duration) { r.now = r.now.Add(d) }

func newTask(id string) *NewTask {
	return &NewTask{ID: id, Kind: "p2m-v7", Title: "Task " + id, CreatedBy: "owner",
		Spec: json.RawMessage(`{"task":"` + id + `","target":"Lab.Foo","notes":["x"]}`)}
}

func (r *rig) create(project, id string) {
	r.t.Helper()
	if _, created, err := r.s.Create(project, newTask(id)); err != nil || !created {
		r.t.Fatalf("create %s: created %v, %v", id, created, err)
	}
}

// claim leases task id to worker for ttl seconds and returns the lease id.
func (r *rig) claim(project, worker, id string, ttl int) string {
	r.t.Helper()
	tk, err := r.s.Claim(project, worker, ttl, nil, id, nil)
	if err != nil || tk == nil {
		r.t.Fatalf("claim %s: %+v, %v", id, tk, err)
	}
	return tk.Lease.ID
}

// okResult is a new result each time: Complete writes its finished_at into the one it is given.
func okResult(outcome string) *TaskResult {
	passed := true
	return &TaskResult{Outcome: outcome, ChecksPassed: &passed, Steps: 12, PromptTokens: 1000, CompletionTokens: 100,
		ModelMin: 3.5, AwakeMin: 9, Score: json.RawMessage(`{"lake_build":"pass"}`), RawRef: "raw/T-A"}
}

// diskFull fails every write of the store with what a full disk gives; diskBack puts the real
// write back.
func (r *rig) diskFull() { r.s.SetWrite(func(string, []byte) error { return syscall.ENOSPC }) }
func (r *rig) diskBack() { r.s.SetWrite(nil) }

// code is the HTTP status a call's error carries (Error): 0 for no error, -1 for an error of
// another type.
func code(err error) int {
	if err == nil {
		return 0
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return -1
}

func unavailable(t *testing.T, err error, what string) {
	t.Helper()
	if code(err) != http.StatusServiceUnavailable {
		t.Fatalf("%s: %v (status %d), want 503", what, err, code(err))
	}
}

// readOnly makes a queue's directories read-only until the returned call; root ignores that.
func readOnly(t *testing.T, dirs ...string) func() {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	back := func() {
		for _, d := range dirs {
			if err := os.Chmod(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, d := range dirs {
		if err := os.Chmod(d, 0o500); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(back)
	return back
}

// snapshot is a project's tasks by id as JSON, whole, as a task file holds them.
func snapshot(p *projectTasks) map[string]json.RawMessage {
	tasks := make(map[string]json.RawMessage, len(p.byID))
	for id, tk := range p.byID {
		raw, err := json.Marshal(tk)
		if err != nil {
			panic(err) // a Task always marshals
		}
		tasks[id] = raw
	}
	return tasks
}

// memory is what the store holds of a project in memory, without reading the disk: whether it is
// loaded, whether a failed write left it stale, and its tasks as snapshot gives them.
func memory(s *Store, project string) (loaded, stale bool, tasks map[string]json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.byPr[project]
	if p == nil {
		return false, false, nil
	}
	return true, p.stale, snapshot(p)
}

// opened loads, sweeps and compacts a project's queue once, as every call does first (one
// compaction pass), and returns what memory then holds.
func opened(t *testing.T, s *Store, project string) map[string]json.RawMessage {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	p, _, err := s.open(project)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot(p)
}

// memoryIsDisk: after the next open, memory holds exactly what the files hold, every field.
func memoryIsDisk(t *testing.T, s *Store, dir, project string) {
	t.Helper()
	have := opened(t, s, project)
	files, _ := filepath.Glob(filepath.Join(dir, "tasks-"+project, "*.json"))
	if len(files) != len(have) {
		t.Fatalf("%d tasks in memory, %d on disk", len(have), len(files))
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".json")
		mem, ok := have[name]
		if !ok {
			t.Fatalf("task %s on disk, not in memory", name)
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if string(mem) != string(raw) {
			t.Fatalf("task %s\nin memory %s\non disk   %s", name, mem, raw)
		}
	}
}

// A failed write leaves the project stale, and the background sweep replaces the stale memory by
// itself: nothing waits for a call.
func TestSweepReadsAgainAfterAFailedWrite(t *testing.T) {
	t.Parallel()
	r := newRig(t, t.TempDir())
	r.create("lab", "T-A")
	r.diskFull()
	_, _, err := r.s.Create("lab", newTask("T-B"))
	unavailable(t, err, "create")
	if loaded, stale, _ := memory(r.s, "lab"); !loaded || !stale {
		t.Fatalf("after the failed write: loaded %v, stale %v", loaded, stale)
	}
	r.s.SweepAll()
	if loaded, stale, tasks := memory(r.s, "lab"); !loaded || stale || tasks["T-B"] != nil {
		t.Fatalf("after the sweep: loaded %v, stale %v, %d tasks", loaded, stale, len(tasks))
	}
}

// Every call that changes a task: with a full disk or a read-only directory it returns a 503 error,
// changes nothing, not in memory and not on disk, and works when repeated afterwards.
func TestFailedWriteChangesNothing(t *testing.T) {
	t.Parallel()
	calls := []struct {
		name string
		do   func(s *Store, lease string) error
	}{
		{"create", func(s *Store, _ string) error { _, _, err := s.Create("lab", newTask("N")); return err }},
		{"claim", func(s *Store, _ string) error {
			if t, err := s.Claim("lab", "w2", 600, nil, "", nil); err != nil || t == nil || t.ID != "Q" {
				return errors.Join(err, errors.New("claim did not take the queued task"))
			}
			return nil
		}},
		{"heartbeat", func(s *Store, lease string) error { _, err := s.Heartbeat("lab", "L", "w1", lease); return err }},
		{"complete", func(s *Store, lease string) error {
			_, err := s.Complete("lab", "L", "w1", lease, okResult("proved"), "")
			return err
		}},
		{"fail", func(s *Store, lease string) error {
			_, err := s.Fail("lab", "L", "w1", lease, "boom", false)
			return err
		}},
		{"give back", func(s *Store, lease string) error {
			_, err := s.Fail("lab", "L", "w1", lease, "spot stop", true)
			return err
		}},
		{"cancel", func(s *Store, _ string) error { _, err := s.Cancel("lab", "Q", "no", ""); return err }},
		{"max_tries", func(s *Store, _ string) error { _, err := s.SetMaxTries("lab", "Q", 7); return err }},
		{"complete, closed by another", func(s *Store, lease string) error {
			_, err := s.Complete("lab", "L", "w1", lease, okResult("closed"), "reuse:formalpedia:foo")
			return err
		}},
		{"cancel, closed by another", func(s *Store, _ string) error {
			_, err := s.Cancel("lab", "Q", "hole closed", "t6-x-h01")
			return err
		}},
		{"exported", func(s *Store, _ string) error {
			_, err := s.Exported("lab", "D", s.Get("lab", "D").UpdatedAt)
			return err
		}},
	}
	for _, fault := range []string{"full disk", "read-only dir"} {
		for _, c := range calls {
			t.Run(fault+"/"+c.name, func(t *testing.T) {
				dir := t.TempDir()
				r := newRig(t, dir)
				r.create("lab", "D")
				if _, err := r.s.Complete("lab", "D", "w1", r.claim("lab", "w1", "D", 60), okResult("proved"), ""); err != nil {
					t.Fatal(err)
				}
				r.create("lab", "L")
				lease := r.claim("lab", "w1", "L", 60)
				r.create("lab", "Q")
				_, _, mem := memory(r.s, "lab")
				before, _ := json.Marshal(mem)
				r.advance(10 * time.Second) // a call that wrote anyway would leave a new timestamp

				heal := r.diskBack
				if fault == "full disk" {
					r.diskFull()
				} else {
					heal = readOnly(t, filepath.Join(dir, "tasks-lab"))
				}
				unavailable(t, c.do(r.s, lease), c.name)
				memoryIsDisk(t, r.s, dir, "lab")
				_, _, mem = memory(r.s, "lab")
				after, _ := json.Marshal(mem)
				if string(after) != string(before) {
					t.Fatalf("a refused call changed the queue\n%s\nwant\n%s", after, before)
				}
				heal()
				if err := c.do(r.s, lease); err != nil {
					t.Fatalf("repeated: %v", err)
				}
				memoryIsDisk(t, r.s, dir, "lab")
			})
		}
	}
}

// A lease that expires while nothing can be written stays as the disk has it; when the disk is back
// the sweep gives it back, and its worker takes it back without losing the try.
func TestLeaseExpiresDuringFailedWrites(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r := newRig(t, dir)
	r.create("lab", "T-A")
	lease := r.claim("lab", "w1", "T-A", 60)
	r.diskFull()
	r.advance(2 * time.Minute)
	_, err := r.s.Heartbeat("lab", "T-A", "w1", lease)
	unavailable(t, err, "heartbeat")
	if got := r.s.Get("lab", "T-A"); got.State != TaskLeased || !got.Lease.ExpiresAt.Before(r.now) {
		t.Fatalf("task %+v", got)
	}
	memoryIsDisk(t, r.s, dir, "lab")
	r.diskBack()
	if _, err := r.s.Heartbeat("lab", "T-A", "w1", lease); code(err) != http.StatusConflict {
		t.Fatalf("heartbeat after the disk came back: %v", err)
	}
	if _, err := r.s.Claim("lab", "w1", 60, nil, "T-A", nil); err != nil {
		t.Fatalf("take back: %v", err)
	}
	if got := r.s.Get("lab", "T-A"); got.Tries != 1 || got.Interruptions != 1 {
		t.Fatalf("task %+v", got)
	}
}

// A list during a fault tries the failing write once, not once per task: the sweep stops at the
// first failed write, and the list then reads the whole queue again, as the disk has it.
func TestListDuringAFaultTriesOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t, t.TempDir())
	for _, id := range []string{"T1.a-A", "T2.a-A", "T3.a-A", "T4.a-A"} {
		r.create("lab", id)
	}
	r.claim("lab", "w1", "T1.a-A", 60)
	r.claim("lab", "w1", "T2.a-A", 60)
	r.advance(2 * time.Minute) // two expired leases: the sweep tries to write both
	tries := 0
	r.s.SetWrite(func(string, []byte) error {
		tries++
		return syscall.ENOSPC
	})
	tasks, counts := r.s.List("lab", nil, nil, nil, "")
	if len(tasks) != 4 || counts[TaskLeased] != 2 || tries != 1 {
		t.Fatalf("%d tasks, counts %v, %d tries for one list", len(tasks), counts, tries)
	}
}

// A repost that cannot be written leaves the cancelled task as it was; the one that is written is
// on disk, and after a restart the task has its new content, queued, and is claimed first.
func TestRepostFailedWrite(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r := newRig(t, dir)
	r.create("lab", "T-A")
	r.create("lab", "T-B")
	if _, err := r.s.Cancel("lab", "T-A", "withdrawn", "T-X"); err != nil {
		t.Fatal(err)
	}
	again := func() *NewTask {
		n := newTask("T-A")
		n.Kind, n.Title, n.Order, n.MaxTries, n.Role = KindOther, "Again T-A", -3, 5, "outline"
		n.Spec = json.RawMessage(`{"task":"T-A","scaffold":"v2"}`)
		n.Labels = map[string]string{"trial": "t9"}
		n.RepostCancelled = true
		return n
	}
	r.diskFull()
	_, _, err := r.s.Create("lab", again())
	unavailable(t, err, "repost on a full disk")
	r.diskBack()
	if a := r.s.Get("lab", "T-A"); a.State != TaskCancelled || a.Title != "Task T-A" {
		t.Fatalf("after a failed repost: %s %q", a.State, a.Title)
	}
	if _, created, err := r.s.Create("lab", again()); err != nil || !created {
		t.Fatalf("repost: created %v, %v", created, err)
	}
	memoryIsDisk(t, r.s, dir, "lab")

	r.advance(time.Minute)
	s2 := r.store()
	a := s2.Get("lab", "T-A")
	if a == nil || a.State != TaskQueued || string(a.Spec) != `{"scaffold":"v2","task":"T-A"}` || a.Error != "" {
		t.Fatalf("after restart: %+v", a)
	}
	if tk, err := s2.Claim("lab", "w1", 60, nil, "", nil); err != nil || tk == nil || tk.ID != "T-A" {
		t.Fatalf("claimed %+v, %v; want T-A", tk, err)
	}
}
