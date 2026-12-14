// The network's tasks in one public schema: GET /v1/tasks,
// without a key, across every project with public_queue on (project.go), for the site's task tables
// and the "All tasks" page. A project without public_queue is never in it.
//
// One schema for every project, with only fields that are public anyway:
//
//	project, id, kind, role, state, outcome, try,
//	parent, needs, retry_of, replaces, closed_by,   the relations (internal/taskq)
//	labels, hole_id,                                the project's own public names
//	steps, model_min, tokens (prompt + completion), prompt_tokens, cached_tokens, completion_tokens,
//	uncached_prompt_tokens, tokens_computed, tokens_with_cache      explicit counts (below)
//	created_at, started_at, finished_at, updated_at,
//	node_classes                                    volunteer or pilot (trusted before 2026-11-20): the nodes that served it
//	served_by                                       who served its model calls, by public name only, from the usage
//	                                                log (tasks_served.go): [{name, class, nodes, requests}], or null
//	live                                            while it runs: the gateway's own count of its
//	                                                model calls so far (tasks_live.go), else null
//
// Token counts: the result's prompt_tokens and tokens are what they always were (the worker's prompt
// count, which leaves cache re-reads out when it reports cached_tokens, and an incomplete count of
// unknown meaning when it does not). Read the explicit ones instead: uncached_prompt_tokens (prompt
// tokens the model computed), tokens_computed (those plus completion_tokens) and tokens_with_cache
// (plus cached_tokens), all null unless the result reported cached_tokens. `live` has the same three.
//
// A field the task does not have is null (labels {}, needs and node_classes []; served_by null when
// the usage log names none of its calls): a task made before
// the typed fields has no relations, and its role and labels come from its spec as on the public
// queue (queue_public.go: trial, leaf, group, theorem, outline, hole). Never in it: the spec, the
// title, prompts or model text, the worker, the lease, the error text, the events, who created it,
// node ids or their operators. Labels were checked at creation (public strings only) and are checked
// again here; a task whose id does not match pubTaskIDRe is left out.
//
// Query: project, state, kind, role (each a comma-separated list; none: all), limit (1-500, default
// 100) and after (the `next` of the page before). Newest first by creation, then project and id; the
// cursor names the last task of a page, so a page never repeats or skips a task that existed when
// the one before was read. The list is built at most every publicQueueTTL and served from memory in
// between.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/taskq"
)

const (
	publicTasksDefault = 100
	publicTasksMax     = 500
)

func strOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// publicCursor names a task's place in the order: "<unix nanoseconds>~<project>~<id>" ('~' is in
// no project or task id).
func publicCursor(t *taskq.PublicTaskV1) string {
	return fmt.Sprintf("%d~%s~%s", t.CreatedAt.UnixNano(), t.Project, t.ID)
}

func parseCursor(c string) (*taskq.PublicTaskV1, bool) {
	parts := strings.Split(c, "~")
	if len(parts) != 3 {
		return nil, false
	}
	ns, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || !projectID.MatchString(parts[1]) || !taskq.PublicIDRe.MatchString(parts[2]) {
		return nil, false
	}
	return &taskq.PublicTaskV1{CreatedAt: time.Unix(0, ns), Project: parts[1], ID: parts[2]}, true
}

// publicTaskList caches the built list of GET /v1/tasks.
type publicTaskList struct {
	mu   sync.Mutex
	at   time.Time
	key  string // the public projects it was built for
	list []taskq.PublicTaskV1
}

// publicProjects are the projects whose tasks are public, in the config's order.
func (a *scienceAPI) publicProjects() []string {
	t := a.projects.Load()
	if t == nil {
		return nil
	}
	var out []string
	for _, id := range t.ids {
		if t.byID[id].PublicQueue {
			out = append(out, id)
		}
	}
	return out
}

func (a *scienceAPI) handlePublicTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	projects, states, kinds, roles := splitList(q.Get("project")), splitList(q.Get("state")), splitList(q.Get("kind")), splitList(q.Get("role"))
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
	for _, p := range projects {
		if !projectID.MatchString(p) {
			apiError(w, http.StatusBadRequest, "project: a project id")
			return
		}
	}
	limit := publicTasksDefault
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > publicTasksMax {
			apiError(w, http.StatusBadRequest, fmt.Sprintf("limit: 1 to %d", publicTasksMax))
			return
		}
		limit = n
	}
	var after *taskq.PublicTaskV1
	if v := q.Get("after"); v != "" {
		var ok bool
		if after, ok = parseCursor(v); !ok {
			apiError(w, http.StatusBadRequest, "after: the next of the page before")
			return
		}
	}
	pub := a.publicProjects()
	if pub == nil {
		pub = []string{}
	}
	now := time.Now()
	key := strings.Join(pub, ",")
	c := &a.ptasks
	c.mu.Lock()
	if c.list == nil || c.key != key || now.Sub(c.at) >= publicQueueTTL || now.Before(c.at) {
		names := a.servedNames() // read now: a username cleared since the last build is off this one
		list, err := a.tasks.PublicTasks(pub, func(project, task string) []taskq.PublicServer { return a.served.rows(project, task, names) })
		if err != nil {
			c.mu.Unlock()
			taskError(w, err)
			return
		}
		if list == nil {
			list = []taskq.PublicTaskV1{}
		}
		c.list, c.at, c.key = list, now, key
	}
	list, built := c.list, c.at
	c.mu.Unlock()
	page := []taskq.PublicTaskV1{}
	var next *string
	for i := range list {
		t := &list[i]
		if (after != nil && !after.Before(t)) || (len(projects) > 0 && !slices.Contains(projects, t.Project)) ||
			(len(states) > 0 && !slices.Contains(states, t.State)) || (len(kinds) > 0 && !slices.Contains(kinds, t.Kind)) ||
			(len(roles) > 0 && (t.Role == nil || !slices.Contains(roles, *t.Role))) {
			continue
		}
		if len(page) == limit {
			cur := publicCursor(&page[len(page)-1])
			next = &cur
			break
		}
		page = append(page, *t)
	}
	body, err := json.Marshal(map[string]any{"updated": built.UTC().Truncate(time.Second), "projects": pub, "tasks": page, "next": next})
	if err != nil {
		apiError(w, http.StatusInternalServerError, "could not build the view")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "public, max-age=15")
	h.Set("X-Content-Type-Options", "nosniff")
	w.Write(body)
}
