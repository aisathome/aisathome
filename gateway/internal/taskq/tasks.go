// Package taskq is the science task queue: a project's task queue lives in
// the gateway. The project's tools submit tasks; workers claim the next queued task of their kinds
// with a lease, renew it with heartbeats, and report a result or a failure. A lease that is not
// renewed in time returns the task to the queue (or fails it after max_tries tries), so a worker
// that dies never holds a task for ever. The gateway is the single source of truth for the queue
// and its state; what a result means (the next task, a review, a ledger) is the project's business,
// outside it: the gateway acts on no project's workflow (TauCeti's review loop, which once ran
// here, was removed).
//
// Tries and interruptions (2026-10-29: a spot interruption does not count as a try): a claim
// starts a try, unless it continues one that was interrupted. A lease
// ends in an interruption when its worker gives the task back (`fail` with `requeue`: the
// runner's SIGTERM path on a spot stop) — the next claim, by any worker, continues that try — or
// when it expires and the same worker takes the task back within its hold (a stop without
// SIGTERM, a gateway outage). Each continued try counts one interruption; at MaxInterruptions a
// further give-back or expiry fails the task. A lease that expired on the last try waits for its
// worker for the hold and fails if it does not come back.
//
// Endpoints, all with the project's own key (401 without one, 403 with another project's):
//
//	POST /v1/projects/{id}/tasks                    create (idempotent by the client's task id; repost_cancelled replaces a cancelled task that never ran)
//	GET  /v1/projects/{id}/tasks?state=&kind=&role= list (summaries; also an admin's session)
//	GET  /v1/projects/{id}/tasks/{task}             one task with its spec and result (same)
//	POST /v1/projects/{id}/tasks/claim              take the next task of the given kinds and a lease (204: none)
//	POST /v1/projects/{id}/tasks/{task}/heartbeat   extend the lease
//	POST /v1/projects/{id}/tasks/{task}/complete    the result (state done), with closed_by when no work was needed
//	POST /v1/projects/{id}/tasks/{task}/fail        give the task up: failed, or with requeue given back
//	POST /v1/projects/{id}/tasks/{task}/cancel      queued or leased -> cancelled (closed_by: what made it unnecessary)
//	POST /v1/projects/{id}/tasks/{task}/max_tries   change an open task's max_tries (1-10, ≥ tries)
//	POST /v1/projects/{id}/tasks/{task}/exported    a finished task is in the project's snapshot (optional)
//	POST /v1/projects/{id}/tasks/{task}/order       change an open task's order (priority.go)
//
// And without a key, the public fields of the projects that publish their queue (queue.go,
// public.go): GET /v1/projects/{id}/queue and GET /v1/tasks.
//
// The task schema: a task carries, written at its creation, its `kind` (the
// claim key: one scaffold generation of a project, "p2m-v7", from the project's declared kinds, or
// "other", which every project may use), its `role` in the project's pipeline (outline, hole, ...),
// its relations to other tasks of the project (`parent`, `needs`, `retry_of`, `replaces`: names only;
// the gateway schedules nothing by them), a `labels` map of short public strings (trial, leaf, ...)
// and a `hole_id`. `closed_by` comes with a task's end, when the task ended without work because
// something else closed it (another task's id, or "reuse:<by>"). All of these are public. A task made
// before them has none; its spec still says what the public views read for it (queue.go).
//
// Claim order (the operator's work priority, 2026-10-29; campaign priority 2026-12-06,
// priority.go): tasks that were leased before and came back (an expired lease, a worker's
// requeue) first, then by the priority of the task's campaign (higher first; 0 without one), then by
// the task's `order` (lower first, default 0;
// a project that runs its tasks in a planned sequence, such as prove2me's calibration leaves before
// its comparison set), then oldest first. A claim names the kinds its worker runs
// (`kinds`; none: any), so a worker never takes a task of a scaffold generation it does not have. A
// task that came back is held for its last worker for the lease's hold (AffinityWindow unless the
// claim set hold_seconds; it has the checkpoint), then anyone may
// claim it. A claim may name one task (`task`): a worker takes back the task whose lease it lost, to
// resume from its own checkpoint. A claim with `waiting` (the worker only) takes nothing and answers
// 204: the worker would claim but waits at its runner's slot gate for a model slot, and counts as an
// active worker for the connector demand (the gateway's connector_demand.go) as a claim would make it.
//
// Retention (replacing the export gate of 2026-10-27): the gateway keeps every
// task. A finished task is never dropped and never makes create refuse a new one; `exported` is an
// optional mark for a project's own snapshots and gates nothing. A task that ended at least the
// project's task_compact_days ago (default 30) is compacted: its spec, events, lease, error and live
// counts go, and what the public views show (public.go, queue.go) and the result stay.
// A compacted task keeps the spec's SHA-256 (spec_sha256), its title and creator, so a repeated
// create of it is still recognised; a task made before the typed fields keeps the part of its spec
// the public views read (legacySpecRef). finished tasks not yet compacted that hold more than
// maxFullBytes are compacted early, oldest first, so memory stays bounded either way.
//
// Re-creating a cancelled task: a create with repost_cancelled of the id of a cancelled task that
// never ran (no worker ever claimed it: tries 0, no start, lease, result, interruption, hold, live
// count or node, and not compacted; cancelledUnrun in store.go) replaces that task with the new
// one, whatever its content: queued, a new place in creation order, nothing of the cancel kept, 201
// as for a new task (and, for campaign_auto_finish, a new task: it reopens its finished campaign). A
// project that withdrew queued work can post it again under its own ids, as it was or changed; only
// on purpose, so a repeated create of withdrawn work never brings it back. Without the flag, and for
// any other existing task, a create answers as before: 200 for the same content, 409 for other.
//
// Private: the spec, the title, prompts, workers, leases, errors and events stay with the project
// key and the admins. Each task is one file under state_dir/tasks-<project>/, written atomically
// on every change, so the queue survives a restart; the open tasks and the bytes of finished tasks
// not yet compacted are bounded per project.
//
// A failed write (a full disk, a read-only directory) is treated as a crash of that project's
// queue, and recovers the same way. What is on disk is the truth: a call whose
// change did not reach the disk answers 503 and changes nothing, so it may be repeated, and the
// project's memory is dropped and read again at the next call or sweep, with no rollback to get
// wrong. Two exceptions, information only: the classes of the nodes that served a running task's
// requests (node_classes) and the live counts of its model calls (live, live.go) are noted in
// memory and reach the disk with the task's next save (a heartbeat or its end).
//
// SPDX-License-Identifier: Apache-2.0
package taskq

import (
	"encoding/json"
	"regexp"
	"slices"
	"time"
)

const (
	MaxTaskSpec  = 64 << 10 // the opaque spec the worker needs
	MaxTaskScore = 16 << 10

	// MaxOpenTasks bounds queued plus leased tasks per project; create refuses beyond it.
	MaxOpenTasks = 500
	// Compaction of finished tasks (see Retention above): after the project's task_compact_days
	// (default DefaultCompactDays, at most MaxCompactDays); earlier, oldest first, while the
	// finished tasks not yet compacted hold more than maxFullBytes. At most MaxCompactPerPass tasks
	// a pass, so one call never waits for a long rewrite; the next sweep goes on.
	DefaultCompactDays = 30
	MaxCompactDays     = 3650
	maxFullBytes       = 64 << 20
	MaxCompactPerPass  = 200

	// DefaultMaxTries is a task's max_tries when its create names none (the runner's own), and
	// MaxMaxTries the most a task may have.
	DefaultMaxTries = 3
	MaxMaxTries     = 10
	// MaxInterruptions: a task interrupted this often fails at its next give-back or expiry, so
	// a task that keeps stopping its worker still ends.
	MaxInterruptions = 50
	maxTaskEvents    = 20
	// SweepEvery: expired leases return to the queue at least this often, and on every call.
	SweepEvery = 30 * time.Second
	// AffinityWindow: a task that came back from a lease waits this long for its last worker,
	// which holds its checkpoint (2026-10-27: about 10 minutes).
	AffinityWindow = 10 * time.Minute
	// MaxTaskOrder bounds a task's order (Task.Order) either way.
	MaxTaskOrder = 1_000_000

	// The typed fields' bounds.
	MaxTaskNeeds       = 64  // ids in needs
	MaxTaskLabels      = 16  // entries in labels
	MaxTaskLabelValue  = 200 // bytes per label value
	MaxProjectKinds    = 32  // kinds a project declares
	maxTaskNodeClasses = 4   // node_classes kept per task
	// KindOther: the kind every project may use without declaring it; the kind of every task made
	// before the typed task schema by prove2me.
	KindOther = "other"
)

// Task states.
const (
	TaskQueued    = "queued"
	TaskLeased    = "leased"
	TaskDone      = "done"
	TaskFailed    = "failed"
	TaskCancelled = "cancelled"
)

var (
	// States lists every state, in the order the views count them.
	States = []string{TaskQueued, TaskLeased, TaskDone, TaskFailed, TaskCancelled}
	// KindRe: a kind ("p2m-v7", "other") or a role ("outline", "hole"), also a label's key.
	KindRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	// LabelKeyRe: a label's name.
	LabelKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	// taskHoleRe: a hole's id (prove2me writes "h-" and 12 hex of its ledger key).
	taskHoleRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,63}$`)
	// taskClosedByRe: what closed a task's work: a task's id, or "reuse:<by>" with a library and a
	// Lean declaration's name (letters of any script, digits, subscripts and _ . ' ! ? -).
	taskClosedByRe = regexp.MustCompile(`^[\p{L}\p{N}_][\p{L}\p{N}_.:'!?/\x{2080}-\x{2089}-]{0,199}$`)
)

// Task is one unit of work in a project's queue.
type Task struct {
	ID      string `json:"id"` // the client's id, unique per project
	Project string `json:"project"`
	// Kind is the claim key: one of the project's declared kinds (a scaffold generation, p2m-v7), or
	// "other". Tasks from before the typed schema may carry an old kind (attempt, fix_round, ...).
	Kind string `json:"kind"`
	// Role: the task's part in its project's pipeline (outline, hole, rest, assembly), public.
	Role string `json:"role,omitempty"`
	// The relations to other tasks of the project, written at creation: Parent
	// (the task that defined this one's place), Needs (the tasks whose results it uses; information
	// only), RetryOf (the try before this one), Replaces (the task this one supersedes). ClosedBy:
	// set at the task's end when it ended without work, what closed it.
	Parent   string   `json:"parent,omitempty"`
	Needs    []string `json:"needs,omitempty"`
	RetryOf  string   `json:"retry_of,omitempty"`
	Replaces string   `json:"replaces,omitempty"`
	ClosedBy string   `json:"closed_by,omitempty"`
	// Try: 1 for a first try, else one more than the try of RetryOf (2 when that task is gone).
	Try int `json:"try,omitempty"`
	// Labels: the project's own public names for the task (trial, leaf, ...): short strings.
	Labels map[string]string `json:"labels,omitempty"`
	// HoleID: the hole a hole task works on (prove2me's ledger), public.
	HoleID    string          `json:"hole_id,omitempty"`
	Title     string          `json:"title,omitempty"`
	Spec      json.RawMessage `json:"spec,omitempty"` // opaque to the gateway: what the worker needs
	CreatedBy string          `json:"created_by"`
	State     string          `json:"state"`
	Tries     int             `json:"tries"` // tries started; a claim that continues an interrupted try does not count
	MaxTries  int             `json:"max_tries"`
	// Interruptions: leases that ended without using up their try (see the top of the file).
	Interruptions int `json:"interruptions,omitempty"`
	// Interrupted: how the last lease ended while the next claim may continue its try:
	// "given_back" (any claim continues it) or "expired" (only PreferWorker's, until PreferUntil).
	Interrupted string `json:"interrupted,omitempty"`
	// Requeued: the task was leased before and came back to the queue; it is claimed first.
	Requeued bool `json:"requeued,omitempty"`
	// Order: the client's place for the task, lower first (claimOrder); 0 by default. It may be changed
	// while the task is open (priority.go); PostedOrder then keeps the one it was created with,
	// which a repeated create compares.
	Order       int  `json:"order,omitempty"`
	PostedOrder *int `json:"posted_order,omitempty"`
	// Priority: the priority of the task's campaign (priority.go), higher claimed first. In the
	// list and get answers only; never stored.
	Priority  int        `json:"priority,omitempty"`
	Seq       int64      `json:"seq"` // creation order within the project
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	StartedAt *time.Time `json:"started_at,omitempty"` // the first claim
	// NodeClasses: the classes (volunteer, pilot; trusted before 2026-11-20) of the nodes that served the task's model
	// requests, as far as its worker named the task (X-Aisathome-Task, the gateway's nodework.go).
	NodeClasses []string `json:"node_classes,omitempty"`
	// Live: the gateway's own count of the model calls its worker named the task in, this try
	// (live.go); the result's numbers, from the worker, stay the authoritative ones.
	Live   *Live       `json:"live,omitempty"`
	Lease  *Lease      `json:"lease,omitempty"` // the current lease, or the last one when finished
	Result *TaskResult `json:"result,omitempty"`
	Error  string      `json:"error,omitempty"` // the last failure, expiry or cancel reason
	Events []Event     `json:"events,omitempty"`
	// PreferWorker holds a task that came back for its last worker until PreferUntil.
	PreferWorker string     `json:"prefer_worker,omitempty"`
	PreferUntil  *time.Time `json:"prefer_until,omitempty"`
	// ExportedAt: the operator's export took the task as it was at that UpdatedAt; nil = not (again).
	ExportedAt *time.Time `json:"exported_at,omitempty"`
	// CompactedAt: when the task was compacted (see Retention above); SpecSHA256: the SHA-256 (hex)
	// of its spec as created, for a repeated create.
	CompactedAt *time.Time `json:"compacted_at,omitempty"`
	SpecSHA256  string     `json:"spec_sha256,omitempty"`

	size int // bytes on disk, for maxFullBytes
}

// Size is the task's size on disk in bytes, as its last save or read left it.
func (t *Task) Size() int { return t.size }

// Lease is a worker's hold on a task: from its claim until it reports, gives the task back or stops
// renewing it.
type Lease struct {
	ID          string    `json:"id,omitempty"` // only the claimer gets it; views leave it out
	Worker      string    `json:"worker"`
	TTLSec      int       `json:"ttl_seconds"`
	Since       time.Time `json:"since"`
	HeartbeatAt time.Time `json:"heartbeat_at"`
	ExpiresAt   time.Time `json:"expires_at"`
	HoldSec     *int      `json:"hold_seconds,omitempty"` // the claim's hold_seconds; absent: AffinityWindow
}

// hold: how long a task that came back from this lease waits for its worker.
func (l *Lease) hold() time.Duration {
	if l == nil || l.HoldSec == nil {
		return AffinityWindow
	}
	return time.Duration(*l.HoldSec) * time.Second
}

// Event is one entry of a task's history, the last maxTaskEvents of which it keeps.
type Event struct {
	At     time.Time `json:"at"`
	What   string    `json:"what"` // created, claimed, expired, done, failed, requeued, cancelled, max_tries
	Worker string    `json:"worker,omitempty"`
	Note   string    `json:"note,omitempty"`
}

// TaskResult is what a worker reports when it finishes a task. The raw evidence (sessions,
// logs, the sandbox) stays on the worker; RawRef names where.
type TaskResult struct {
	Outcome          string          `json:"outcome"` // short, the project's word: "proved", "outline", "closed", ...
	ChecksPassed     *bool           `json:"checks_passed,omitempty"`
	Score            json.RawMessage `json:"score,omitempty"` // a summary object, opaque
	Steps            int             `json:"steps"`
	PromptTokens     int64           `json:"prompt_tokens"`
	CachedTokens     *int64          `json:"cached_tokens,omitempty"` // re-read from the cache, not in PromptTokens; nil: not reported
	CompletionTokens int64           `json:"completion_tokens"`
	ModelMin         float64         `json:"model_min"`
	AwakeMin         float64         `json:"awake_min"`
	RawRef           string          `json:"raw_ref,omitempty"` // e.g. raw/2026-11-14/t5-F01 on the runner
	FinishedAt       time.Time       `json:"finished_at"`
}

// NewTask is a create request.
type NewTask struct {
	ID        string          `json:"id"`
	Kind      string          `json:"kind"`
	Title     string          `json:"title,omitempty"`
	Spec      json.RawMessage `json:"spec"`
	CreatedBy string          `json:"created_by"`
	MaxTries  int             `json:"max_tries,omitempty"`
	Order     int             `json:"order,omitempty"` // Task's
	// The typed fields: Task's.
	Role     string            `json:"role,omitempty"`
	Parent   string            `json:"parent,omitempty"`
	Needs    []string          `json:"needs,omitempty"`
	RetryOf  string            `json:"retry_of,omitempty"`
	Replaces string            `json:"replaces,omitempty"`
	Labels   map[string]string `json:"labels,omitempty"`
	HoleID   string            `json:"hole_id,omitempty"`
	// RepostCancelled: replace a cancelled task of this id that never ran (Re-creating a cancelled
	// task, above). Not stored.
	RepostCancelled bool `json:"repost_cancelled,omitempty"`
}

// Control is the body of claim, heartbeat, complete, fail and cancel (the fields each needs).
type Control struct {
	Worker   string      `json:"worker,omitempty"`
	Lease    string      `json:"lease,omitempty"`
	LeaseSec int         `json:"lease_seconds,omitempty"` // claim: the lease's TTL
	Kinds    []string    `json:"kinds,omitempty"`         // claim: only these kinds
	MaxClass int         `json:"max_class,omitempty"`     // claim: taken from older clients, ignored (legacyMaxClass)
	Result   *TaskResult `json:"result,omitempty"`        // complete
	Reason   string      `json:"reason,omitempty"`        // fail, cancel
	Requeue  bool        `json:"requeue,omitempty"`       // fail: give the task back (an interruption: its try continues)
	Task     string      `json:"task,omitempty"`          // claim: this task only (a worker taking its own back)
	ClosedBy string      `json:"closed_by,omitempty"`     // complete, cancel: what made the task's work unnecessary
	// HoldSec (claim): how long the task waits for this worker after its lease ends in a give-back or
	// an expiry, 0 to AffinityWindow seconds; absent: AffinityWindow. 0 for a worker whose checkpoints
	// any worker can resume (the stateless spot runner keeps them in S3, 2026-11-12).
	HoldSec *int `json:"hold_seconds,omitempty"`
	// Waiting (claim): the worker would claim now but waits at its runner's slot gate for a model
	// slot. Nothing is leased (204); the worker counts as active for the connector demand
	// (the gateway's connector_demand.go). Takes worker only. An older gateway refuses the field (400).
	Waiting bool `json:"waiting,omitempty"`
}

func (t *Task) event(at time.Time, what, worker, note string) {
	t.Events = append(t.Events, Event{At: at, What: what, Worker: worker, Note: note})
	if n := len(t.Events) - maxTaskEvents; n > 0 {
		t.Events = slices.Delete(t.Events, 0, n)
	}
	t.UpdatedAt = at
}

// Finished reports whether a state is one a task ends in: done, failed or cancelled.
func Finished(state string) bool {
	return state == TaskDone || state == TaskFailed || state == TaskCancelled
}

// view copies a task for a response, without the lease id; full keeps the spec.
func (t *Task) view(full bool) *Task {
	c := *t
	c.Events = slices.Clone(t.Events)
	c.Needs = slices.Clone(t.Needs)
	c.NodeClasses = slices.Clone(t.NodeClasses)
	if t.Live != nil {
		l := *t.Live
		l.Calls = slices.Clone(t.Live.Calls)
		c.Live = &l
	}
	if t.Labels != nil {
		c.Labels = make(map[string]string, len(t.Labels))
		for k, v := range t.Labels {
			c.Labels[k] = v
		}
	}
	if !full {
		c.Spec = nil
	}
	if t.Lease != nil {
		l := *t.Lease
		l.ID = ""
		c.Lease = &l
	}
	if t.Result != nil {
		r := *t.Result
		c.Result = &r
	}
	return &c
}

// summary is a list entry: no spec, score or events.
func (t *Task) summary() *Task {
	c := t.view(false)
	c.Events = nil
	if c.Live != nil {
		c.Live.Calls = nil // the task's own view lists them (live.go)
	}
	if c.Result != nil {
		c.Result.Score = nil
	}
	return c
}
