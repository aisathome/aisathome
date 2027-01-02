// The task queue's storage and state changes (tasks.go): one queue per project, in memory and in
// state_dir, with the claims, leases and ends of tasks.
//
// SPDX-License-Identifier: Apache-2.0
package taskq

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aisathome/aisathome/internal/atomicfile"
)

// projectTasks is one project's queue.
type projectTasks struct {
	byID map[string]*Task
	seq  int64
	// prio: the campaign priority records (priority.go), replaced whole on a change.
	prio map[string]*campaignPriority
	// stale: a write failed, so this memory may be ahead of the disk; load replaces it.
	stale bool
}

// Store keeps every project's tasks in memory and in state_dir.
type Store struct {
	mu   sync.Mutex
	dir  string // state dir; "" = memory only
	now  func() time.Time
	log  *slog.Logger
	byPr map[string]*projectTasks
	// write stores one file; a test stops it to crash between two writes (SetWrite).
	write func(path string, raw []byte) error
	// validProject: the name is a project id, so it may be part of a file name (Options.ValidProject).
	validProject func(project string) bool
	// compactAge: how long after its end a project's finished task is compacted (the project's
	// task_compact_days; tasks.go, Retention).
	compactAge func(project string) time.Duration
	// campaignLabels: the task labels that name a project's campaign (priority.go); nil: none.
	campaignLabels func(project string) []string
	// nodeClasses: the node classes the public list shows (Options.NodeClasses).
	nodeClasses []string
	// maxFull: maxFullBytes; a test lowers it.
	maxFull int
	// workers: when each project's workers last claimed (a task or none), renewed a lease or said
	// they wait at their runner's slot gate (a claim with waiting), in memory: how many runner
	// workers can feed science now (connector demand).
	workers map[string]map[string]workerSeen
	// inflight: per project and task, the model calls in flight that named it (live.go), under
	// liveMu alone: a request's start never waits for mu.
	liveMu   sync.Mutex
	inflight map[liveKey]int64
}

// Options is what a Store asks of the gateway around it. Each field may be left out.
type Options struct {
	// Now is the queue's clock (leases, holds, compaction); nil: time.Now.
	Now func() time.Time
	// ValidProject reports whether a name is a project id. Only such a project's queue is read from
	// state_dir (the id is part of its file names); nil: none is.
	ValidProject func(project string) bool
	// CompactAge is how long after its end a project's finished task is compacted (tasks.go,
	// Retention); nil: DefaultCompactDays for every project.
	CompactAge func(project string) time.Duration
	// CampaignLabels are the task labels that name a project's campaign (priority.go); nil: none.
	CampaignLabels func(project string) []string
	// NodeClasses are the classes of nodes that GET /v1/tasks shows in a task's node_classes; a
	// class a task holds that is not among them is left out there.
	NodeClasses []string
}

// New returns the store of the task queues under dir, the gateway's state_dir ("": in memory only).
// Nothing is read until a project's queue is first used.
func New(dir string, log *slog.Logger, o Options) *Store {
	s := &Store{dir: dir, now: o.Now, log: log, byPr: map[string]*projectTasks{}, write: writeFileAtomic, maxFull: maxFullBytes,
		workers:        map[string]map[string]workerSeen{},
		inflight:       map[liveKey]int64{},
		validProject:   o.ValidProject,
		compactAge:     o.CompactAge,
		campaignLabels: o.CampaignLabels,
		nodeClasses:    slices.Clone(o.NodeClasses)}
	if s.now == nil {
		s.now = time.Now
	}
	if s.validProject == nil {
		s.validProject = func(string) bool { return false }
	}
	if s.compactAge == nil {
		s.compactAge = func(string) time.Duration { return DefaultCompactDays * 24 * time.Hour }
	}
	return s
}

// writeFileAtomic replaces a file so that a reader, and a crash, sees the old or the new file, never
// a partial one (internal/atomicfile).
func writeFileAtomic(path string, data []byte) error { return atomicfile.Write(path, data, 0o600) }

// Now is the queue's clock (Options.Now).
func (s *Store) Now() time.Time { return s.now() }

func (s *Store) pdir(project string) string { return filepath.Join(s.dir, "tasks-"+project) }

// load returns a project's queue as the disk has it: read the first time and after a failed write.
// Holds s.mu.
func (s *Store) load(project string) (*projectTasks, error) {
	if p, ok := s.byPr[project]; ok && !p.stale {
		return p, nil
	}
	p, err := s.read(project)
	if err != nil {
		s.log.Error("task queue unreadable", "project", project, "err", err)
		return nil, errf(http.StatusServiceUnavailable, "the task queue cannot be read; try again shortly")
	}
	s.byPr[project] = p
	return p, nil
}

// read reads a project's queue from state_dir. A file that does not parse is left out, as at every
// start; a disk that does not answer is an error, not an empty queue.
func (s *Store) read(project string) (*projectTasks, error) {
	prio, err := s.readPriorities(project)
	if err != nil {
		return nil, err
	}
	p := &projectTasks{byID: map[string]*Task{}, prio: prio}
	if s.dir == "" || !s.validProject(project) {
		return p, nil
	}
	ents, err := os.ReadDir(s.pdir(project))
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.pdir(project), name))
		if err != nil {
			return nil, err
		}
		var t Task
		err = json.Unmarshal(raw, &t)
		if err == nil && (t.ID+".json" != name || t.Project != project || !slices.Contains(States, t.State)) {
			err = errors.New("does not match its file name, project or a state")
		}
		if err != nil {
			s.log.Warn("task file unreadable, ignoring it", "project", project, "file", name, "err", err)
			continue
		}
		t.size = len(raw)
		p.byID[t.ID] = &t
		p.seq = max(p.seq, t.Seq)
	}
	return p, nil
}

// put writes one file of a project's queue, or marks the project stale and says why not, for a 503.
// Holds s.mu.
func (s *Store) put(project, dir, name string, v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err == nil && s.dir != "" {
		if err = os.MkdirAll(dir, 0o700); err == nil {
			err = s.write(filepath.Join(dir, name+".json"), raw)
		}
	}
	if err != nil {
		s.byPr[project].stale = true
		s.log.Error("task queue write failed", "project", project, "file", name, "err", err)
		return nil, errf(http.StatusServiceUnavailable, "the task queue could not save this; nothing changed, try again shortly")
	}
	return raw, nil
}

// save writes one task. On an error the caller stops: see the top of the file. Holds s.mu.
func (s *Store) save(t *Task) error {
	raw, err := s.put(t.Project, s.pdir(t.Project), t.ID, t)
	if err == nil {
		t.size = len(raw)
	}
	return err
}

// How a lease ended when the next claim may continue its try (Task.Interrupted).
const (
	interruptGivenBack = "given_back" // the worker gave it back: any next claim continues the try
	interruptExpired   = "expired"    // the lease expired: only its worker's take-back within the window
)

// giveBack returns a leased task to the queue, held for its worker for the lease's hold (default
// AffinityWindow; hold_seconds at the claim): given
// back by the worker (fail with requeue, kind interruptGivenBack) or expired (interruptExpired).
// Neither uses up the try yet (claim decides); a task interrupted MaxInterruptions times fails.
// Holds s.mu.
func (s *Store) giveBack(p *projectTasks, t *Task, now time.Time, kind, reason string) error {
	worker, hold := t.Lease.Worker, t.Lease.hold()
	what := map[string]string{interruptGivenBack: "requeued", interruptExpired: "expired"}[kind]
	t.Error = reason
	if t.Interruptions >= MaxInterruptions {
		t.State, t.Interrupted = TaskFailed, ""
		t.event(now, what, worker, fmt.Sprintf("%s; failed after %d interruptions", reason, t.Interruptions))
	} else if kind == interruptExpired && t.Tries >= t.MaxTries && hold <= 0 {
		// held for nobody: the wait for its worker (the sweep below) is over at once
		t.State, t.Interrupted, t.Lease = TaskFailed, "", nil
		t.Error = fmt.Sprintf("lease expired on try %d of %d (no hold for its worker)", t.Tries, t.MaxTries)
		t.event(now, "failed", worker, t.Error)
	} else {
		t.State, t.Requeued, t.Interrupted = TaskQueued, true, kind
		t.Lease = nil
		// a hold of 0 (the worker's checkpoints are shared) holds it for nobody: until is now, so the task
		// is free at once (an expiry on the last try failed above)
		until := now.Add(hold)
		t.PreferWorker, t.PreferUntil = worker, &until
		note := reason + "; back in the queue"
		if kind == interruptExpired && t.Tries >= t.MaxTries {
			note += fmt.Sprintf(" for %s only (try %d of %d): failed unless it takes it back by %s", worker, t.Tries, t.MaxTries, until.UTC().Format(time.RFC3339))
		}
		t.event(now, what, worker, note)
	}
	if err := s.save(t); err != nil {
		return err
	}
	s.log.Info("task given back", "project", t.Project, "task", t.ID, "worker", worker, "why", what, "state", t.State,
		"tries", t.Tries, "interruptions", t.Interruptions)
	return nil
}

// continues: a claim by worker now continues the task's interrupted try instead of starting one.
func continues(t *Task, worker string, now time.Time) bool {
	switch t.Interrupted {
	case interruptGivenBack:
		return true
	case interruptExpired:
		return t.PreferWorker == worker && t.PreferUntil != nil && now.Before(*t.PreferUntil)
	}
	return false
}

// sweep returns the project's expired leases to the queue, and fails a task whose lease expired on
// its last try when its worker has not taken it back within the hold. It stops at a failed write,
// leaving p stale. Holds s.mu.
func (s *Store) sweep(p *projectTasks, now time.Time) {
	for _, t := range p.byID {
		if p.stale {
			return
		}
		switch {
		case t.State == TaskLeased && !now.Before(t.Lease.ExpiresAt):
			s.giveBack(p, t, now, interruptExpired, "lease expired (no heartbeat)")
		case t.State == TaskQueued && t.Interrupted == interruptExpired && t.Tries >= t.MaxTries &&
			t.PreferUntil != nil && !now.Before(*t.PreferUntil):
			worker := t.PreferWorker
			t.State, t.Interrupted, t.PreferWorker, t.PreferUntil = TaskFailed, "", "", nil
			t.Error = fmt.Sprintf("lease expired on try %d of %d and %s did not take it back in time", t.Tries, t.MaxTries, worker)
			t.event(now, "failed", worker, t.Error)
			if s.save(t) == nil {
				s.log.Info("task failed", "project", t.Project, "task", t.ID, "worker", worker, "why", "expired on the last try")
			}
		}
	}
}

// SweepAll sweeps every loaded project (the background check), so that an expired lease does not
// wait for a call.
func (s *Store) SweepAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for project := range s.byPr {
		s.open(project)
	}
}

// open loads, sweeps and compacts a project's queue, and gives the memory that matches the disk even
// when the sweep or the compaction could not write. The caller holds s.mu.
func (s *Store) open(project string) (*projectTasks, time.Time, error) {
	now := s.now()
	p, err := s.load(project)
	if err == nil {
		s.sweep(p, now)
		s.compact(project, p, now)
		p, err = s.load(project)
	}
	return p, now, err
}

// Ready: the project's queue can be read; a 503 otherwise. For the calls that only read, which
// would show an unreadable queue as an empty one.
func (s *Store) Ready(project string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _, err := s.open(project)
	return err
}

// compact compacts the project's finished tasks that ended (their updated_at) at least compactAge
// ago and, while the finished tasks not yet compacted hold more than maxFullBytes, the oldest of
// them; at most MaxCompactPerPass a pass (tasks.go, Retention). No task is ever dropped. It stops at
// a failed write, leaving p stale. Holds s.mu.
func (s *Store) compact(project string, p *projectTasks, now time.Time) {
	if p.stale {
		return
	}
	cut := now.Add(-s.compactAge(project))
	full, due := 0, false
	for _, t := range p.byID {
		if Finished(t.State) && t.CompactedAt == nil {
			full += t.size
			due = due || !t.UpdatedAt.After(cut)
		}
	}
	if !due && full <= s.maxFull {
		return // the common case: nothing to do, and no sort
	}
	var fin []*Task
	for _, t := range p.byID {
		if Finished(t.State) && t.CompactedAt == nil {
			fin = append(fin, t)
		}
	}
	sort.Slice(fin, func(i, j int) bool { return fin[i].UpdatedAt.Before(fin[j].UpdatedAt) })
	n := 0
	for _, t := range fin {
		if n == MaxCompactPerPass || (t.UpdatedAt.After(cut) && full <= s.maxFull) {
			break // oldest first: the rest are newer
		}
		size := t.size
		if s.compactTask(t, now) != nil {
			return
		}
		full -= size
		n++
	}
	if n > 0 {
		s.log.Info("tasks compacted", "project", project, "tasks", n)
	}
}

// compactTask slims one finished task to its public fields, its result and what a repeated create
// compares (tasks.go, Retention), and saves it; its updated_at stays (the end the age counts from,
// and what an export marked). Holds s.mu.
func (s *Store) compactTask(t *Task, now time.Time) error {
	if t.StartedAt == nil && t.Lease != nil { // the public started_at of a task from before started_at
		at := t.Lease.Since
		t.StartedAt = &at
	}
	if len(t.Spec) > 0 && t.SpecSHA256 == "" {
		sum := sha256.Sum256(t.Spec)
		t.SpecSHA256 = hex.EncodeToString(sum[:])
	}
	if t.typed() {
		t.Spec = nil
	} else {
		t.Spec = legacySpecRef(t.Spec)
	}
	t.Events, t.Lease, t.Live, t.Error = nil, nil, nil, ""
	t.Interrupted, t.PreferWorker, t.PreferUntil = "", "", nil
	at := now.UTC()
	t.CompactedAt = &at
	return s.save(t)
}

// Error is what a call of the queue refuses with: the HTTP status and the text for the client.
type Error struct {
	Code int
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

func errf(code int, format string, a ...any) error { return &Error{code, fmt.Sprintf(format, a...)} }

// sameNew: an existing task was made by this create request (its content, not its state). A
// compacted task compares the spec by its SHA-256.
func sameNew(t *Task, n *NewTask, spec json.RawMessage, maxTries int) bool {
	sameSpec := bytes.Equal(t.Spec, spec)
	if t.SpecSHA256 != "" {
		sum := sha256.Sum256(spec)
		sameSpec = hex.EncodeToString(sum[:]) == t.SpecSHA256
	}
	return t.Kind == n.Kind && t.Title == n.Title && sameSpec && t.CreatedBy == n.CreatedBy &&
		t.MaxTries == maxTries && postedOrder(t) == n.Order && t.Role == n.Role && t.Parent == n.Parent &&
		slices.Equal(t.Needs, n.Needs) && t.RetryOf == n.RetryOf && t.Replaces == n.Replaces &&
		t.HoleID == n.HoleID && maps.Equal(t.Labels, n.Labels)
}

// postedOrder is the order a task was created with (Task.PostedOrder).
func postedOrder(t *Task) int {
	if t.PostedOrder != nil {
		return *t.PostedOrder
	}
	return t.Order
}

// cancelledUnrun: a cancelled task that no worker ever took, so a create may replace it (tasks.go,
// Re-creating a cancelled task): no try, no start, no lease, no result, no interruption or hold, no
// live count or node, no event but created, max_tries, order and cancelled, and not compacted (a compacted
// task no longer has its events to show it).
func cancelledUnrun(t *Task) bool {
	if t.State != TaskCancelled || t.CompactedAt != nil || t.Tries != 0 || t.StartedAt != nil || t.Lease != nil ||
		t.Result != nil || t.Interruptions != 0 || t.Interrupted != "" || t.Requeued || t.PreferWorker != "" ||
		t.PreferUntil != nil || t.Live != nil || len(t.NodeClasses) > 0 {
		return false
	}
	for _, e := range t.Events {
		if (e.What != "created" && e.What != "max_tries" && e.What != "order" && e.What != "cancelled") || e.Worker != "" {
			return false
		}
	}
	return true
}

// Create adds a task, or returns the existing one with the same id and content (created false). With
// repost_cancelled, a cancelled task that never ran (cancelledUnrun) is replaced by the new one, as a
// new task (created true).
func (s *Store) Create(project string, n *NewTask) (*Task, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, now, err := s.open(project)
	if err != nil {
		return nil, false, err
	}
	spec, err := canonicalJSON(n.Spec)
	if err != nil {
		return nil, false, errf(http.StatusBadRequest, "spec: %v", err)
	}
	maxTries := n.MaxTries
	if maxTries == 0 {
		maxTries = DefaultMaxTries
	}
	if len(n.Needs) == 0 {
		n.Needs = nil
	}
	if len(n.Labels) == 0 {
		n.Labels = nil
	}
	old := p.byID[n.ID]
	if t := old; t != nil && !(n.RepostCancelled && cancelledUnrun(t)) {
		if !sameNew(t, n, spec, maxTries) {
			return nil, false, errf(http.StatusConflict, "task %s exists with other content; a new task needs a new id", n.ID)
		}
		return t.view(true), false, nil
	}
	if err := admit(p); err != nil {
		return nil, false, err
	}
	p.seq++
	t := &Task{ID: n.ID, Project: project, Kind: n.Kind, Title: n.Title, Spec: spec, CreatedBy: n.CreatedBy,
		State: TaskQueued, MaxTries: maxTries, Seq: p.seq, CreatedAt: now, Order: n.Order, Role: n.Role,
		Parent: n.Parent, Needs: slices.Clone(n.Needs), RetryOf: n.RetryOf, Replaces: n.Replaces, HoleID: n.HoleID,
		Labels: maps.Clone(n.Labels), Try: 1}
	if n.RetryOf != "" { // one more than the try before; that task may be gone (dropped before 2026-11-17)
		t.Try = 2
		if prev := p.byID[n.RetryOf]; prev != nil && prev.Try > 0 {
			t.Try = prev.Try + 1
		}
	}
	note := n.CreatedBy
	if old != nil {
		note += "; replaces the cancelled task of this id, which never ran"
	}
	t.event(now, "created", "", note)
	// on a failed save the project goes stale and is read again: the cancelled task, as on disk
	p.byID[t.ID] = t
	if err := s.save(t); err != nil {
		return nil, false, err
	}
	s.log.Info("task created", "project", project, "task", t.ID, "kind", t.Kind, "role", t.Role, "by", t.CreatedBy,
		"replaced_cancelled", old != nil)
	return t.view(true), true, nil
}

// admit: the queue may take one more task (429). Only open tasks count: finished ones are kept for
// good and never refuse a new one.
func admit(p *projectTasks) error {
	open := 0
	for _, t := range p.byID {
		if !Finished(t.State) {
			open++
		}
	}
	if open >= MaxOpenTasks {
		return errf(http.StatusTooManyRequests, "at most %d open tasks per project", MaxOpenTasks)
	}
	return nil
}

// HeldFor: a task that came back waits for its last worker until PreferUntil.
func HeldFor(t *Task, worker string, now time.Time) bool {
	return t.PreferWorker != "" && t.PreferWorker != worker && t.PreferUntil != nil && now.Before(*t.PreferUntil)
}

// Claim leases the next queued task of the given kinds (none: any) to worker, or returns nil when
// none is queued. With only, it leases that task if it is queued and not held for another worker
// (404 or 409 otherwise).
func (s *Store) Claim(project, worker string, ttl int, kinds []string, only string, hold *int) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, now, err := s.open(project)
	if err != nil {
		return nil, err
	}
	s.sawWorker(project, worker, now)
	var t *Task
	if only != "" {
		t = p.byID[only]
		switch {
		case t == nil:
			return nil, errf(http.StatusNotFound, "no task %s", only)
		case t.State != TaskQueued:
			return nil, errf(http.StatusConflict, "task %s is %s", only, t.State)
		case HeldFor(t, worker, now):
			return nil, errf(http.StatusConflict, "task %s is held for %s until %s", only, t.PreferWorker, t.PreferUntil.UTC().Format(time.RFC3339))
		}
	} else {
		var q []*Task
		for _, t := range p.byID {
			if t.State == TaskQueued && (len(kinds) == 0 || slices.Contains(kinds, t.Kind)) && !HeldFor(t, worker, now) {
				q = append(q, t)
			}
		}
		if len(q) == 0 {
			return nil, nil
		}
		claimOrder(q, s.priorityOf(project, p))
		t = q[0]
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	note := ""
	if continues(t, worker, now) {
		t.Interruptions++
		note = fmt.Sprintf("try %d of %d continues after an interruption (%s; %d so far)", t.Tries, t.MaxTries, t.Interrupted, t.Interruptions)
	} else {
		t.Tries++
		t.Live = nil // a new try counts its own model calls (live.go)
		note = fmt.Sprintf("try %d of %d", t.Tries, t.MaxTries)
	}
	t.PreferWorker, t.PreferUntil, t.Interrupted = "", nil, ""
	t.State, t.Error = TaskLeased, ""
	if t.StartedAt == nil {
		at := now.UTC()
		t.StartedAt = &at
	}
	t.Lease = &Lease{ID: hex.EncodeToString(id[:]), Worker: worker, TTLSec: ttl, Since: now, HeartbeatAt: now,
		ExpiresAt: now.Add(time.Duration(ttl) * time.Second), HoldSec: hold}
	t.event(now, "claimed", worker, note)
	if err := s.save(t); err != nil {
		return nil, err
	}
	s.log.Info("task claimed", "project", project, "task", t.ID, "worker", worker, "try", t.Tries, "interruptions", t.Interruptions)
	out := t.view(true)
	out.Lease.ID = t.Lease.ID // only the claimer sees it
	return out, nil
}

// leased finds a task held by worker with lease id, or explains why not (409, 404).
func (s *Store) leased(p *projectTasks, id, worker, lease string) (*Task, error) {
	t, ok := p.byID[id]
	if !ok {
		return nil, errf(http.StatusNotFound, "no task %s", id)
	}
	if t.State != TaskLeased || t.Lease == nil || t.Lease.ID != lease || t.Lease.Worker != worker {
		return t, errf(http.StatusConflict, "task %s is %s; this lease is no longer valid", id, t.State)
	}
	return t, nil
}

// sameLease: a repeated complete or fail by the lease that finished the task.
func sameLease(t *Task, worker, lease string) bool {
	return t != nil && t.Lease != nil && t.Lease.ID == lease && t.Lease.Worker == worker
}

// Heartbeat extends the lease a worker holds on a task by its TTL.
func (s *Store) Heartbeat(project, id, worker, lease string) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, now, err := s.open(project)
	if err != nil {
		return nil, err
	}
	s.sawWorker(project, worker, now)
	t, err := s.leased(p, id, worker, lease)
	if err != nil {
		return nil, err
	}
	t.Lease.HeartbeatAt = now
	t.Lease.ExpiresAt = now.Add(time.Duration(t.Lease.TTLSec) * time.Second)
	t.UpdatedAt = now
	if err := s.save(t); err != nil {
		return nil, err
	}
	return t.view(false), nil
}

// Complete ends a leased task as done with its worker's result (checked by the caller); closedBy
// names what made its work unnecessary, if anything. A repeated report by the same lease answers as
// the first.
func (s *Store) Complete(project, id, worker, lease string, r *TaskResult, closedBy string) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, now, err := s.open(project)
	if err != nil {
		return nil, err
	}
	t, err := s.leased(p, id, worker, lease)
	if err != nil {
		if t != nil && t.State == TaskDone && sameLease(t, worker, lease) {
			return t.view(false), nil // a retry of the same report
		}
		return nil, err
	}
	r.FinishedAt = now.UTC()
	if r.Score != nil {
		if b, err := canonicalJSON(r.Score); err == nil {
			r.Score = b
		}
	}
	t.State, t.Result, t.Error, t.Requeued = TaskDone, r, "", false
	t.ClosedBy = closedBy
	note := r.Outcome
	if closedBy != "" {
		note += "; closed by " + closedBy
	}
	t.event(now, "done", worker, note)
	if err := s.save(t); err != nil {
		return nil, err
	}
	s.log.Info("task done", "project", project, "task", id, "worker", worker, "outcome", r.Outcome)
	return t.view(false), nil
}

// Fail ends a leased task as failed, or with requeue gives it back to the queue (an interruption:
// its try continues). A repeated report by the same lease answers as the first.
func (s *Store) Fail(project, id, worker, lease, reason string, requeue bool) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, now, err := s.open(project)
	if err != nil {
		return nil, err
	}
	t, err := s.leased(p, id, worker, lease)
	if err != nil {
		if t != nil && t.State == TaskFailed && sameLease(t, worker, lease) {
			return t.view(false), nil
		}
		return nil, err
	}
	if reason == "" {
		reason = "failed by the worker"
	}
	if requeue {
		if err := s.giveBack(p, t, now, interruptGivenBack, reason); err != nil {
			return nil, err
		}
	} else {
		t.State, t.Error = TaskFailed, reason
		t.event(now, "failed", worker, reason)
		if err := s.save(t); err != nil {
			return nil, err
		}
		s.log.Info("task failed", "project", project, "task", id, "worker", worker)
	}
	return t.view(false), nil
}

// Cancel ends an open task; closedBy names what made its work unnecessary, if anything.
func (s *Store) Cancel(project, id, reason, closedBy string) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, now, err := s.open(project)
	if err != nil {
		return nil, err
	}
	t, ok := p.byID[id]
	switch {
	case !ok:
		return nil, errf(http.StatusNotFound, "no task %s", id)
	case t.State == TaskCancelled:
		return t.view(false), nil
	case Finished(t.State):
		return nil, errf(http.StatusConflict, "task %s is %s already", id, t.State)
	}
	if reason == "" {
		reason = "cancelled"
	}
	worker := ""
	if t.Lease != nil {
		worker = t.Lease.Worker
	}
	t.State, t.Error, t.ClosedBy = TaskCancelled, reason, closedBy
	note := reason
	if closedBy != "" {
		note += "; closed by " + closedBy
	}
	t.event(now, "cancelled", worker, note)
	if err := s.save(t); err != nil {
		return nil, err
	}
	s.log.Info("task cancelled", "project", t.Project, "task", t.ID, "worker", worker)
	return t.view(false), nil
}

// SetMaxTries changes an open task's max_tries (n is 1 to MaxMaxTries): not below the tries it
// has started (409), and not on a finished task (409).
func (s *Store) SetMaxTries(project, id string, n int) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, now, err := s.open(project)
	if err != nil {
		return nil, err
	}
	t, ok := p.byID[id]
	switch {
	case !ok:
		return nil, errf(http.StatusNotFound, "no task %s", id)
	case Finished(t.State):
		return nil, errf(http.StatusConflict, "task %s is %s already", id, t.State)
	case n < t.Tries:
		return nil, errf(http.StatusConflict, "task %s has started %d tries; max_tries cannot be lower", id, t.Tries)
	}
	if n != t.MaxTries {
		t.event(now, "max_tries", "", fmt.Sprintf("%d -> %d", t.MaxTries, n))
		t.MaxTries = n
		if err := s.save(t); err != nil {
			return nil, err
		}
		s.log.Info("task max_tries", "project", project, "task", id, "max_tries", n)
	}
	return t.view(false), nil
}

// Exported marks a finished task as taken into the project's own snapshot as it was at seen (its
// updated_at when the export read it): a task changed since gives 409, so the next export takes the
// change. Optional: it gates nothing (tasks.go, Retention). It does not change updated_at (the end
// the compaction age counts from).
func (s *Store) Exported(project, id string, seen time.Time) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, now, err := s.open(project)
	if err != nil {
		return nil, err
	}
	t, ok := p.byID[id]
	switch {
	case !ok:
		return nil, errf(http.StatusNotFound, "no task %s", id)
	case !Finished(t.State):
		return nil, errf(http.StatusConflict, "task %s is %s, not finished", id, t.State)
	case !t.UpdatedAt.Equal(seen):
		return nil, errf(http.StatusConflict, "task %s changed at %s after the export read it; export it again", id, t.UpdatedAt.UTC().Format(time.RFC3339Nano))
	}
	if t.ExportedAt == nil {
		at := now.UTC()
		t.ExportedAt = &at
		if err := s.save(t); err != nil {
			return nil, err
		}
	}
	return t.view(false), nil
}

// Get returns one task in full (without the lease id), or nil.
func (s *Store) Get(project, id string) *Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, _, err := s.open(project)
	if err != nil {
		return nil
	}
	if t, ok := p.byID[id]; ok {
		v := s.withInFlight(t.view(true))
		v.Priority = s.priorityOf(project, p)(t)
		return v
	}
	return nil
}

// List returns summaries of a project's tasks in the given states, kinds and roles (empty: all), and
// with exported "true" or "false" only the finished tasks exported or not: open tasks in claim
// order first, then finished ones, newest first; and the count per state.
func (s *Store) List(project string, states, kinds, roles []string, exported string) ([]*Task, map[string]int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	counts := map[string]int{}
	p, _, err := s.open(project)
	if err != nil {
		return nil, counts
	}
	var queued, leased, fin []*Task
	for _, t := range p.byID {
		counts[t.State]++
		if (len(states) > 0 && !slices.Contains(states, t.State)) || (len(kinds) > 0 && !slices.Contains(kinds, t.Kind)) ||
			(len(roles) > 0 && !slices.Contains(roles, t.Role)) {
			continue
		}
		if exported != "" && (!Finished(t.State) || (t.ExportedAt != nil) != (exported == "true")) {
			continue
		}
		switch t.State {
		case TaskQueued:
			queued = append(queued, t)
		case TaskLeased:
			leased = append(leased, t)
		default:
			fin = append(fin, t)
		}
	}
	prio := s.priorityOf(project, p)
	claimOrder(queued, prio)
	sort.Slice(leased, func(i, j int) bool { return leased[i].Lease.Since.Before(leased[j].Lease.Since) })
	sort.Slice(fin, func(i, j int) bool { return fin[i].UpdatedAt.After(fin[j].UpdatedAt) })
	out := make([]*Task, 0, len(queued)+len(leased)+len(fin))
	for _, ts := range [][]*Task{queued, leased, fin} {
		for _, t := range ts {
			v := s.withInFlight(t.summary())
			v.Priority = prio(t)
			out = append(out, v)
		}
	}
	return out, counts
}

// NoteNode records that a node of class (volunteer, pilot) served a request of a project's running
// task, the task its worker named (the gateway's nodework.go). In memory only: it reaches the disk with the task's
// next save (a heartbeat, its end), and a task not loaded or not running is left alone. Information
// for the public views, never a reason to refuse anything.
func (s *Store) NoteNode(project, id, class string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.byPr[project]
	if p == nil || p.stale {
		return
	}
	t := p.byID[id]
	if t == nil || t.State != TaskLeased || slices.Contains(t.NodeClasses, class) || len(t.NodeClasses) >= maxTaskNodeClasses {
		return
	}
	t.NodeClasses = append(t.NodeClasses, class)
	slices.Sort(t.NodeClasses)
}

// WorkerFresh: a worker that claimed, renewed or said it waits at the slot gate within this long
// counts as running (workers poll for a task every minute when idle, their slot gate says it waits
// at most every minute, and they renew leases every minute).
const WorkerFresh = 5 * time.Minute

// maxWorkersSeen bounds the workers remembered per project (names come from the project's key).
const maxWorkersSeen = 1024

// workerSeen is when a worker was last active, and whether that was a wait at its runner's slot
// gate (waiting) rather than a claim or a renewal.
type workerSeen struct {
	at      time.Time
	waiting bool
}

// sawWorker records that worker of project was active at now (a claim or a renewal). Holds s.mu.
func (s *Store) sawWorker(project, worker string, now time.Time) {
	s.seen(project, worker, workerSeen{at: now})
}

// seen records a worker's activity. Holds s.mu.
func (s *Store) seen(project, worker string, at workerSeen) {
	m := s.workers[project]
	if m == nil {
		m = map[string]workerSeen{}
		s.workers[project] = m
	}
	if _, ok := m[worker]; !ok && len(m) >= maxWorkersSeen {
		for w, ws := range m {
			if at.at.Sub(ws.at) > WorkerFresh {
				delete(m, w)
			}
		}
		if len(m) >= maxWorkersSeen {
			return
		}
	}
	m[worker] = at
}

// Waiting records that worker of project would claim a task now but waits at its runner's slot
// gate for a model slot (a claim with waiting: true). It leases nothing; the worker counts as
// active, as a claim would make it, so the connector demand sees the sessions the slots hold back.
func (s *Store) Waiting(project, worker string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, now, err := s.open(project)
	if err != nil {
		return err
	}
	s.seen(project, worker, workerSeen{at: now, waiting: true})
	return nil
}

// Load is a project's science load now (ScienceLoad, split): its tasks queued and leased, the workers that
// can run them, of those the ones that hold a lease (Leasing) and the ones that last said they wait at their
// slot gate and hold none (Waiting). Workers − Leasing − Waiting claimed lately and got nothing.
type Load struct {
	Queued, Leased            int
	Workers, Leasing, Waiting int
}

// LoadOf is a project's Load: workers are those active within WorkerFresh (a claim, a renewal or a wait at
// the slot gate), and at least the distinct workers holding a lease (after a restart, before they renew).
func (s *Store) LoadOf(project string) Load {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadOfLocked(project, nil)
}

// loadOfLocked is LoadOf, and when byModel is not nil, it counts there the open tasks (queued or leased) by
// their label "model" ("" for none). Caller holds s.mu.
func (s *Store) loadOfLocked(project string, byModel map[string]int) Load {
	var l Load
	p, err := s.load(project)
	if err != nil {
		return l
	}
	now := s.now()
	leasing := map[string]bool{}
	for _, t := range p.byID {
		switch t.State {
		case TaskQueued:
			l.Queued++
		case TaskLeased:
			l.Leased++
			if t.Lease != nil {
				leasing[t.Lease.Worker] = true
			}
		default:
			continue
		}
		if byModel != nil {
			byModel[t.Labels["model"]]++
		}
	}
	l.Leasing = len(leasing)
	for w, ws := range s.workers[project] {
		if now.Sub(ws.at) > WorkerFresh {
			continue
		}
		if ws.waiting && !leasing[w] {
			l.Waiting++
		}
		leasing[w] = true
	}
	l.Workers = len(leasing)
	return l
}

// ScienceLoad is a project's open tasks (queued or leased) and the workers that can run them now
// (LoadOf); waiting is how many of those workers last said they wait at the slot gate and hold no lease.
func (s *Store) ScienceLoad(project string) (open, workers, waiting int) {
	l := s.LoadOf(project)
	return l.Queued + l.Leased, l.Workers, l.Waiting
}

// ScienceLoadByModel is ScienceLoad with the open tasks split by the model their label "model" asks for
// ("" for none: the runner's default, or either model): byModel sums to ScienceLoad's open.
func (s *Store) ScienceLoadByModel(project string) (byModel map[string]int, workers, waiting int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	byModel = map[string]int{}
	l := s.loadOfLocked(project, byModel)
	return byModel, l.Workers, l.Waiting
}

// OpenCount is the number of a project's tasks queued or running; its queue is read from the disk
// if no call loaded it yet, so a project with no worker running still shows its demand.
func (s *Store) OpenCount(project string) int {
	open, _, _ := s.ScienceLoad(project) // the same count as connector demand's
	return open
}
