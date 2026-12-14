// The network's tasks in one public schema, GET /v1/tasks (the gateway's tasks_public.go, which says
// what the schema holds): the copy of a task's public fields and the list across projects.
//
// SPDX-License-Identifier: Apache-2.0
package taskq

import (
	"slices"
	"sort"
	"strconv"
	"time"
)

// PublicServer is one row of a task's served_by: who served its model calls, by public name only
// (the gateway's tasks_served.go builds the rows).
type PublicServer struct {
	Name     *string `json:"name"`
	Class    string  `json:"class"`
	Nodes    int     `json:"nodes"`
	Requests int64   `json:"requests"`
}

// PublicTaskV1 is one task in GET /v1/tasks.
type PublicTaskV1 struct {
	Project          string            `json:"project"`
	ID               string            `json:"id"`
	Kind             string            `json:"kind"`
	Role             *string           `json:"role"`
	State            string            `json:"state"`
	Outcome          *string           `json:"outcome"`
	Try              *int              `json:"try"`
	Parent           *string           `json:"parent"`
	Needs            []string          `json:"needs"`
	RetryOf          *string           `json:"retry_of"`
	Replaces         *string           `json:"replaces"`
	ClosedBy         *string           `json:"closed_by"`
	Labels           map[string]string `json:"labels"`
	HoleID           *string           `json:"hole_id"`
	Steps            *int              `json:"steps"`
	ModelMin         *float64          `json:"model_min"`
	Tokens           *int64            `json:"tokens"`
	PromptTokens     *int64            `json:"prompt_tokens"`
	CachedTokens     *int64            `json:"cached_tokens"`
	CompletionTokens *int64            `json:"completion_tokens"`
	// The explicit counts (audit 2026-11-17, tokens): known only for a result that reported
	// cached_tokens, else null. UncachedPromptTokens: prompt tokens the model computed;
	// TokensComputed: those plus completion_tokens (what the GPU did); TokensWithCache: also the
	// prompt tokens re-read from the cache.
	UncachedPromptTokens *int64     `json:"uncached_prompt_tokens"`
	TokensComputed       *int64     `json:"tokens_computed"`
	TokensWithCache      *int64     `json:"tokens_with_cache"`
	CreatedAt            time.Time  `json:"created_at"`
	StartedAt            *time.Time `json:"started_at"`
	FinishedAt           *time.Time `json:"finished_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
	NodeClasses          []string   `json:"node_classes"`
	// ServedBy: who served its model calls (the gateway's tasks_served.go); null when the log names none of them.
	ServedBy []PublicServer `json:"served_by"`
	Live     *PublicLive    `json:"live"`
}

func strOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// publicLabels are a task's labels as GET /v1/tasks shows them: its own, checked again, or for a
// task made before them, what its spec says on the public queue.
func (t *Task) publicLabels() map[string]string {
	out := map[string]string{}
	if t.typed() {
		for k, v := range t.Labels {
			if CheckLabels(map[string]string{k: v}) == nil {
				out[k] = v
			}
		}
		return out
	}
	ref := readSpecRef(t.Spec)
	for k, v := range map[string]string{"trial": ref.Trial, "leaf": ref.Leaf, "group": ref.Group, "theorem": ref.Theorem} {
		if v != "" {
			out[k] = v
		}
	}
	if ref.Gen > 0 {
		out["outline"] = strconv.Itoa(ref.Gen)
	}
	if ref.Hole > 0 {
		out["hole"] = strconv.Itoa(ref.Hole)
	}
	return out
}

// publicV1 copies the public fields of a task (see the top of the file).
func (t *Task) publicV1(inFlight int64, nodeClasses []string) PublicTaskV1 {
	p := PublicTaskV1{Project: t.Project, ID: t.ID, Kind: keepPublic(t.Kind, KindRe), State: t.State,
		Parent: strOrNil(t.Parent), Needs: []string{}, RetryOf: strOrNil(t.RetryOf), Replaces: strOrNil(t.Replaces),
		ClosedBy: strOrNil(t.ClosedBy), Labels: t.publicLabels(), HoleID: strOrNil(t.HoleID),
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, NodeClasses: []string{}, Live: t.publicLive(inFlight)}
	if p.Kind == "" { // an older kind with a character today's pattern refuses
		p.Kind = KindOther
	}
	if role := t.ref().Role; role != "" {
		p.Role = &role
	}
	if t.Try > 0 {
		try := t.Try
		p.Try = &try
	}
	for _, id := range t.Needs {
		if PublicIDRe.MatchString(id) {
			p.Needs = append(p.Needs, id)
		}
	}
	for _, c := range t.NodeClasses {
		if slices.Contains(nodeClasses, c) {
			p.NodeClasses = append(p.NodeClasses, c)
		}
	}
	switch {
	case t.StartedAt != nil:
		at := *t.StartedAt
		p.StartedAt = &at
	case t.Lease != nil: // a task from before started_at: its last lease
		at := t.Lease.Since
		p.StartedAt = &at
	}
	if r := t.Result; r != nil {
		out := "other"
		if pubOutcomeRe.MatchString(r.Outcome) {
			out = r.Outcome
		}
		p.Outcome = &out
		steps, mm := min(max(r.Steps, 0), 100000), min(max(r.ModelMin, 0), 1e6)
		prompt, compl := max(r.PromptTokens, 0), max(r.CompletionTokens, 0)
		tok := prompt + compl
		p.Steps, p.ModelMin, p.PromptTokens, p.CompletionTokens, p.Tokens = &steps, &mm, &prompt, &compl, &tok
		if r.CachedTokens != nil { // the result's prompt_tokens leave the cached ones out
			c := max(*r.CachedTokens, 0)
			computed, withCache := prompt+compl, prompt+c+compl
			p.CachedTokens, p.UncachedPromptTokens, p.TokensComputed, p.TokensWithCache = &c, &prompt, &computed, &withCache
		}
		fin := r.FinishedAt
		p.FinishedAt = &fin
	} else if Finished(t.State) {
		fin := t.UpdatedAt
		p.FinishedAt = &fin
	}
	return p
}

// PublicTasks returns the public view of the given projects' tasks, newest first; served, if set,
// gives a task's served_by (taken under s.mu: it must not take it). An unreadable queue is an error
// (a 503), not an empty one.
func (s *Store) PublicTasks(projects []string, served func(project, task string) []PublicServer) ([]PublicTaskV1, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []PublicTaskV1
	for _, project := range projects {
		p, err := s.load(project) // load, not open: a public read never sweeps, so never writes
		if err != nil {
			return nil, err
		}
		for _, t := range p.byID {
			if PublicIDRe.MatchString(t.ID) && t.Project == project {
				p := t.publicV1(s.inFlight(t), s.nodeClasses)
				if served != nil {
					p.ServedBy = served(project, t.ID)
				}
				out = append(out, p)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(&out[j]) })
	return out, nil
}

// Before: a comes before b in GET /v1/tasks (newest first, then project, then id).
func (a *PublicTaskV1) Before(b *PublicTaskV1) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	if a.Project != b.Project {
		return a.Project < b.Project
	}
	return a.ID < b.ID
}
