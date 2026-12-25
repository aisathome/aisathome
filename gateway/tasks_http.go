// The task queue's HTTP endpoints (internal/taskq, whose tasks.go lists them).
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/fieldcheck"
	"github.com/aisathome/aisathome/gateway/internal/heartbeat"
	"github.com/aisathome/aisathome/gateway/internal/routes"
	"github.com/aisathome/aisathome/gateway/internal/taskq"
)

// The bounds of the task endpoints' requests.
const (
	maxTaskCreateBody   = 128 << 10 // a create request (its spec is bounded by the queue)
	maxTaskControlBody  = 8 << 10   // claim, heartbeat, fail, cancel
	maxTaskCompleteBody = 64 << 10  // a result: the score and the counts

	defaultLeaseSec = 600
	minLeaseSec     = 30
	maxLeaseSec     = 3600
	// legacyMaxClass: a claim's max_class, from before the typed task schema removed the claim classes, is
	// still taken (older clients) and means nothing now; its range is the old one.
	legacyMaxClass    = 6
	maxTaskClaimKinds = 32 // kinds in one claim
)

// scienceAPI serves the projects' science endpoints: their task queues (internal/taskq), campaign
// priorities (tasks_priority.go), campaigns and external results (campaigns.go, campaigns_auto.go),
// the public list of tasks (tasks_public.go), the live counts of running tasks (tasks_live.go) and the
// projects' heartbeats (campaigns_http.go). It
// holds what they use and nothing else of the gateway: New wires it once setup has opened the stores,
// and the rest of the gateway reaches it through Gateway.sciAPI. It takes no routing lock.
type scienceAPI struct {
	host     scienceHost
	log      *slog.Logger
	projects *atomic.Pointer[projectTable] // the gateway's project table, replaced on reload
	acfg     *AccountsConfig               // the gateway's: its admins and session secret
	accounts *AccountStore                 // nil without accounts
	tasks    *taskq.Store
	sci      *scienceDB
	served   *servedIndex   // who served each task; the relay adds to it (tasks_served.go)
	ptasks   publicTaskList // the built list of GET /v1/tasks (tasks_public.go)
	campMu   sync.Mutex     // serialises the campaign sweep with a new task's reopen (campaigns_auto.go)
	beats    *heartbeat.Store
	// notice mails a heartbeat incident's event (campaigns_http.go); nil without outgoing mail
	notice func(ctx context.Context, e heartbeat.Event) error
}

// scienceHost is what scienceAPI asks of the rest of the gateway (Gateway implements it).
type scienceHost interface {
	// projectFor checks that the request's key is project id's, writing 401 or 403 (projstatus.go).
	projectFor(w http.ResponseWriter, r *http.Request, id string) bool
	// session is the signed-in account of the request, if any (account_http.go).
	session(r *http.Request) (string, bool)
	// publicNames are the accounts with a public username (credit_http.go).
	publicNames() map[string]publicAccount
	// pseudonym is an account's pseudonym in the usage log (accounts.go).
	pseudonym(id string) string
}

// routes registers the science endpoints.
func (a *scienceAPI) routes(rt *routes.Table) {
	a.taskRoutes(rt)
	a.campaignRoutes(rt)
	a.priorityRoutes(rt)
}

// projectKinds is a project's declared task kinds (none: only "other").
func (a *scienceAPI) projectKinds(project string) []string {
	if t := a.projects.Load(); t != nil && t.byID[project] != nil {
		return t.byID[project].Kinds
	}
	return nil
}

// decodeTaskBody reads a JSON body of at most limit bytes into v: unknown fields, trailing data
// and other content types are refused. It writes the error and returns false on failure.
func decodeTaskBody(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		apiError(w, http.StatusUnsupportedMediaType, "send application/json")
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		apiError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("at most %d bytes", limit))
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		apiError(w, http.StatusBadRequest, "not a valid request: "+err.Error())
		return false
	}
	if dec.More() {
		apiError(w, http.StatusBadRequest, "not a valid request: data after the object")
		return false
	}
	return true
}

// taskErr is an error of the science records with its HTTP status (the task queue's own is
// taskq.Error).
type taskErr struct {
	code int
	msg  string
}

func (e *taskErr) Error() string { return e.msg }

func terr(code int, format string, a ...any) error { return &taskErr{code, fmt.Sprintf(format, a...)} }

// taskError answers with the status and the text of an error of the task queue or the science
// records, a 503 with Retry-After; any other error is a 500.
func taskError(w http.ResponseWriter, err error) {
	code, msg := 0, ""
	var te *taskErr
	var qe *taskq.Error
	switch {
	case errors.As(err, &te):
		code, msg = te.code, te.msg
	case errors.As(err, &qe):
		code, msg = qe.Code, qe.Msg
	default:
		apiError(w, http.StatusInternalServerError, "task store error")
		return
	}
	if code == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "30")
	}
	apiError(w, code, msg)
}

// tasksReader allows the project's own key or an admin's session (the operations view).
func (a *scienceAPI) tasksReader(w http.ResponseWriter, r *http.Request, id string) bool {
	if bearer(r) == "" && a.accounts != nil {
		if acct, ok := a.host.session(r); ok && slices.Contains(a.acfg.Admins, acct) && a.accounts.active(acct) {
			if t := a.projects.Load(); t == nil || t.byID[id] == nil {
				apiError(w, http.StatusNotFound, "no such project")
				return false
			}
			return true
		}
	}
	return a.host.projectFor(w, r, id)
}

func (a *scienceAPI) handleTaskCreate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.host.projectFor(w, r, id) {
		return
	}
	var n taskq.NewTask
	if !decodeTaskBody(w, r, maxTaskCreateBody, &n) {
		return
	}
	if err := n.Validate(a.projectKinds(id)); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	t, created, err := a.tasks.Create(id, &n)
	if err != nil {
		taskError(w, err)
		return
	}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
		a.campaignTaskCreated(id, t.Role, t.Labels) // a finished campaign it belongs to is running again (unless a kept role)
	}
	writeJSON(w, code, map[string]any{"created": created, "task": t})
}

func splitList(v string) []string {
	if v == "" {
		return nil
	}
	return strings.Split(v, ",")
}

func (a *scienceAPI) handleTaskList(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.tasksReader(w, r, id) {
		return
	}
	if err := a.tasks.Ready(id); err != nil {
		taskError(w, err)
		return
	}
	q := r.URL.Query()
	states, kinds, roles := splitList(q.Get("state")), splitList(q.Get("kind")), splitList(q.Get("role"))
	exported := q.Get("exported")
	if exported != "" && exported != "true" && exported != "false" {
		apiError(w, http.StatusBadRequest, "exported: true or false")
		return
	}
	for _, s := range states {
		if !slices.Contains(taskq.States, s) {
			apiError(w, http.StatusBadRequest, "state: "+strings.Join(taskq.States, ", "))
			return
		}
	}
	for _, k := range append(slices.Clone(kinds), roles...) {
		if err := taskq.CheckKind("kind and role", k); err != nil {
			apiError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	ts, counts := a.tasks.List(id, states, kinds, roles, exported)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"project": id, "counts": counts, "tasks": ts})
}

func (a *scienceAPI) handleTaskGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.tasksReader(w, r, id) {
		return
	}
	if err := a.tasks.Ready(id); err != nil {
		taskError(w, err)
		return
	}
	t := a.tasks.Get(id, r.PathValue("task"))
	if t == nil {
		apiError(w, http.StatusNotFound, "no such task")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"task": t})
}

func (a *scienceAPI) handleTaskClaim(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.host.projectFor(w, r, id) {
		return
	}
	var c taskq.Control
	if !decodeTaskBody(w, r, maxTaskControlBody, &c) {
		return
	}
	if err := fieldcheck.ID("worker", c.Worker); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	if c.Waiting { // a wait at the runner's slot gate: seen, nothing leased
		if c.Lease != "" || c.LeaseSec != 0 || len(c.Kinds) > 0 || c.MaxClass != 0 || c.Task != "" || c.HoldSec != nil ||
			c.Result != nil || c.Reason != "" || c.Requeue || c.ClosedBy != "" {
			apiError(w, http.StatusBadRequest, "a claim with waiting takes worker only")
			return
		}
		if err := a.tasks.Waiting(id, c.Worker); err != nil {
			taskError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if c.LeaseSec == 0 {
		c.LeaseSec = defaultLeaseSec
	}
	if c.LeaseSec < minLeaseSec || c.LeaseSec > maxLeaseSec {
		apiError(w, http.StatusBadRequest, fmt.Sprintf("lease_seconds: %d to %d", minLeaseSec, maxLeaseSec))
		return
	}
	if len(c.Kinds) > maxTaskClaimKinds {
		apiError(w, http.StatusBadRequest, fmt.Sprintf("kinds: at most %d", maxTaskClaimKinds))
		return
	}
	for _, k := range c.Kinds {
		if err := taskq.CheckKind("kinds", k); err != nil {
			apiError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if c.Lease != "" || c.Result != nil || c.Reason != "" || c.Requeue || c.ClosedBy != "" {
		apiError(w, http.StatusBadRequest, "claim takes worker, lease_seconds, kinds, max_class, task, hold_seconds and waiting only")
		return
	}
	if c.HoldSec != nil && (*c.HoldSec < 0 || *c.HoldSec > int(taskq.AffinityWindow/time.Second)) {
		apiError(w, http.StatusBadRequest, fmt.Sprintf("hold_seconds: 0 to %d", int(taskq.AffinityWindow/time.Second)))
		return
	}
	if c.MaxClass < 0 || c.MaxClass > legacyMaxClass { // an older client's; the classes are gone
		apiError(w, http.StatusBadRequest, fmt.Sprintf("max_class: 1 to %d (ignored)", legacyMaxClass))
		return
	}
	if c.Task != "" {
		if err := fieldcheck.ID("task", c.Task); err != nil || len(c.Kinds) > 0 || c.MaxClass != 0 {
			apiError(w, http.StatusBadRequest, "task: one task id, without kinds or max_class")
			return
		}
	}
	t, err := a.tasks.Claim(id, c.Worker, c.LeaseSec, c.Kinds, c.Task, c.HoldSec)
	if err != nil {
		taskError(w, err)
		return
	}
	if t == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": t, "lease": map[string]any{
		"id": t.Lease.ID, "expires_at": t.Lease.ExpiresAt, "ttl_seconds": t.Lease.TTLSec}})
}

// leaseRequest decodes and checks a heartbeat, complete or fail body.
func (a *scienceAPI) leaseRequest(w http.ResponseWriter, r *http.Request, limit int64) (string, *taskq.Control, bool) {
	id := r.PathValue("id")
	if !a.host.projectFor(w, r, id) {
		return "", nil, false
	}
	var c taskq.Control
	if !decodeTaskBody(w, r, limit, &c) {
		return "", nil, false
	}
	err := fieldcheck.ID("worker", c.Worker)
	if err == nil && (len(c.Lease) != 32 || strings.Trim(c.Lease, "0123456789abcdef") != "") {
		err = errors.New("lease: the id the claim returned")
	}
	if err == nil && (c.LeaseSec != 0 || len(c.Kinds) > 0 || c.MaxClass != 0 || c.Task != "" || c.HoldSec != nil || c.Waiting) {
		err = errors.New("lease_seconds, kinds, max_class, task, hold_seconds and waiting belong to a claim")
	}
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return "", nil, false
	}
	return id, &c, true
}

func (a *scienceAPI) handleTaskHeartbeat(w http.ResponseWriter, r *http.Request) {
	id, c, ok := a.leaseRequest(w, r, maxTaskControlBody)
	if !ok {
		return
	}
	if c.Result != nil || c.Reason != "" || c.Requeue || c.ClosedBy != "" {
		apiError(w, http.StatusBadRequest, "heartbeat takes worker and lease only")
		return
	}
	t, err := a.tasks.Heartbeat(id, r.PathValue("task"), c.Worker, c.Lease)
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": t.State, "expires_at": t.Lease.ExpiresAt})
}

func (a *scienceAPI) handleTaskComplete(w http.ResponseWriter, r *http.Request) {
	id, c, ok := a.leaseRequest(w, r, maxTaskCompleteBody)
	if !ok {
		return
	}
	if c.Result == nil || c.Reason != "" || c.Requeue {
		apiError(w, http.StatusBadRequest, "complete takes worker, lease, result and closed_by")
		return
	}
	err := c.Result.Validate()
	if c.ClosedBy != "" {
		err = errors.Join(err, taskq.CheckClosedBy(c.ClosedBy))
	}
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	t, err := a.tasks.Complete(id, r.PathValue("task"), c.Worker, c.Lease, c.Result, c.ClosedBy)
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": t.State})
}

func (a *scienceAPI) handleTaskFail(w http.ResponseWriter, r *http.Request) {
	id, c, ok := a.leaseRequest(w, r, maxTaskControlBody)
	if !ok {
		return
	}
	if c.Result != nil || c.ClosedBy != "" {
		apiError(w, http.StatusBadRequest, "fail takes worker, lease, reason and requeue")
		return
	}
	if err := fieldcheck.Text("reason", c.Reason, 500); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	t, err := a.tasks.Fail(id, r.PathValue("task"), c.Worker, c.Lease, c.Reason, c.Requeue)
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": t.State, "tries": t.Tries, "max_tries": t.MaxTries, "interruptions": t.Interruptions})
}

// handleTaskMaxTries changes an open task's max_tries (project key only).
func (a *scienceAPI) handleTaskMaxTries(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.host.projectFor(w, r, id) {
		return
	}
	var body struct {
		MaxTries int `json:"max_tries"`
	}
	if !decodeTaskBody(w, r, maxTaskControlBody, &body) {
		return
	}
	if body.MaxTries < 1 || body.MaxTries > taskq.MaxMaxTries {
		apiError(w, http.StatusBadRequest, fmt.Sprintf("max_tries: 1 to %d", taskq.MaxMaxTries))
		return
	}
	t, err := a.tasks.SetMaxTries(id, r.PathValue("task"), body.MaxTries)
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": t.State, "tries": t.Tries, "max_tries": t.MaxTries, "interruptions": t.Interruptions})
}

func (a *scienceAPI) handleTaskCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.host.projectFor(w, r, id) {
		return
	}
	var c taskq.Control
	if !decodeTaskBody(w, r, maxTaskControlBody, &c) {
		return
	}
	if c.Worker != "" || c.Lease != "" || c.LeaseSec != 0 || len(c.Kinds) > 0 || c.MaxClass != 0 || c.Result != nil || c.Requeue || c.Task != "" || c.HoldSec != nil || c.Waiting {
		apiError(w, http.StatusBadRequest, "cancel takes a reason and closed_by only")
		return
	}
	err := fieldcheck.Text("reason", c.Reason, 500)
	if c.ClosedBy != "" {
		err = errors.Join(err, taskq.CheckClosedBy(c.ClosedBy))
	}
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	t, err := a.tasks.Cancel(id, r.PathValue("task"), c.Reason, c.ClosedBy)
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": t.State})
}

// handleTaskExported marks a finished task as exported to a project snapshot (project key only; optional).
func (a *scienceAPI) handleTaskExported(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.host.projectFor(w, r, id) {
		return
	}
	var body struct {
		Seen time.Time `json:"seen"` // the task's updated_at as the export read it
	}
	if !decodeTaskBody(w, r, maxTaskControlBody, &body) {
		return
	}
	if body.Seen.IsZero() {
		apiError(w, http.StatusBadRequest, "seen: the task's updated_at as the export read it")
		return
	}
	t, err := a.tasks.Exported(id, r.PathValue("task"), body.Seen)
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": t.State, "exported_at": t.ExportedAt})
}

func (a *scienceAPI) taskRoutes(rt *routes.Table) {
	rt.Handle("POST /v1/projects/{id}/tasks", routes.ProjectKey, a.handleTaskCreate)
	rt.Handle("GET /v1/projects/{id}/tasks", routes.ProjectKey, a.handleTaskList)
	rt.Handle("POST /v1/projects/{id}/tasks/claim", routes.ProjectKey, a.handleTaskClaim)
	rt.Handle("GET /v1/projects/{id}/tasks/{task}", routes.ProjectKey, a.handleTaskGet)
	rt.Handle("POST /v1/projects/{id}/tasks/{task}/heartbeat", routes.ProjectKey, a.handleTaskHeartbeat)
	rt.Handle("POST /v1/projects/{id}/tasks/{task}/complete", routes.ProjectKey, a.handleTaskComplete)
	rt.Handle("POST /v1/projects/{id}/tasks/{task}/fail", routes.ProjectKey, a.handleTaskFail)
	rt.Handle("POST /v1/projects/{id}/tasks/{task}/cancel", routes.ProjectKey, a.handleTaskCancel)
	rt.Handle("POST /v1/projects/{id}/tasks/{task}/max_tries", routes.ProjectKey, a.handleTaskMaxTries)
	rt.Handle("POST /v1/projects/{id}/tasks/{task}/exported", routes.ProjectKey, a.handleTaskExported)
	rt.Handle("GET /v1/tasks", routes.Open, a.handlePublicTasks)
}
