// The public view of a project's task queue (2026-11-13: the prove2me page lagged behind its
// trial because it showed a list made when the site was built). GET /v1/projects/{id}/queue, without
// a key, for a project with public_queue on; any other project answers 404.
//
// The tasks themselves stay private (internal/taskq: specs, prompts, diffs, workers, leases and errors are
// for the project key and the admins). The view copies only fields that are public anyway, each
// checked against a strict pattern and left out when it does not match:
//
//   - the task's id (t5-F01-h03, as the trial's pages name it), its state, when it was made and last
//     changed, and when its lease began while it runs;
//   - from the result: a short outcome word ("proved", "outline"), the steps, the token counts (the
//     prompt tokens computed, those re-read from the cache, and those written) and model minutes;
//   - while it runs, `live`: the gateway's own count of its model calls so far (tasks_live.go);
//   - the trial, the leaf and its group, the theorem's name, and for a hole task its role, outline
//     generation and hole number: from the task's typed fields (its role and its labels:
//     trial, leaf, group, theorem, outline and hole) when it has them, else, for a task made before
//     them, from its spec (prove2me's scaffold v5: spec.trial, .leaf, .group, .theorem, .v5).
//
// Never in it: the spec beyond those fields, the title, the worker, the lease id, the error text, the
// events, reviews, decisions and the raw evidence's location. The answer is built at most every
// publicQueueTTL per project and served from memory in between, so a burst of page loads costs one
// pass over the queue.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/taskq"
)

// publicQueueTTL: how long a built view is served before the next request builds it again.
const publicQueueTTL = 15 * time.Second

// publicQueues caches each project's built view.
type publicQueues struct {
	mu   sync.Mutex
	byID map[string]publicQueueBuilt
}

type publicQueueBuilt struct {
	at   time.Time
	body []byte
}

func (g *Gateway) handlePublicQueue(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t := g.projects.Load()
	if t == nil || t.byID[id] == nil || !t.byID[id].PublicQueue {
		apiError(w, http.StatusNotFound, "no public queue for this project")
		return
	}
	now := time.Now()
	// One build at a time: concurrent requests wait for it and share it. The lock covers only the
	// build, never the write: a client that reads slowly must not hold every other reader up.
	g.pubq.mu.Lock()
	b, ok := g.pubq.byID[id]
	if !ok || now.Sub(b.at) >= publicQueueTTL || now.Before(b.at) {
		tasks, counts, err := g.tasks.PublicList(id)
		if err != nil {
			g.pubq.mu.Unlock()
			taskError(w, err) // an unreadable queue is a 503, never an empty one
			return
		}
		for _, s := range taskq.States { // every state, 0 included, so a reader need not guess
			counts[s] += 0
		}
		body, err := json.Marshal(map[string]any{"project": id, "updated": now.UTC().Truncate(time.Second),
			"counts": counts, "tasks": tasks})
		if err != nil {
			g.pubq.mu.Unlock()
			apiError(w, http.StatusInternalServerError, "could not build the view")
			return
		}
		b = publicQueueBuilt{now, body}
		if g.pubq.byID == nil {
			g.pubq.byID = map[string]publicQueueBuilt{}
		}
		g.pubq.byID[id] = b
	}
	g.pubq.mu.Unlock()
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "public, max-age=15")
	h.Set("X-Content-Type-Options", "nosniff")
	w.Write(b.body)
}
